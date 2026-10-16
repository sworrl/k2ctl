#!/usr/bin/env python3
"""Stand-ins for Moonraker and k2ctl so k2screen's desktop build can be driven without a
printer. Not a simulator of the K2: it serves the public API shapes k2screen uses.

Moonraker (--moon port): websocket JSON-RPC at /websocket (server.connection.identify,
server.info, printer.objects.subscribe with notify_status_update pushes,
server.files.list, server.files.metadata, printer.print.*, printer.gcode.script) and
GET /server/files/gcodes/<path> with Range. A print of the first sample is "running":
file_position advances and motion_report.live_position follows the gcode.

k2ctl (--k2ctl port): /api/status, /api/version, /api/jobs, /api/jobs/{id}/thumb,
/api/costs/settings, /api/costs/estimate, /api/fans, /api/fans/recommended, /api/light,
/api/chamber, /api/profiles, /api/profiles/reload, /api/cfs/{box}/{slot}/material.
Standard library only."""
import argparse, base64, bisect, hashlib, json, os, re, socket, struct, threading, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ap = argparse.ArgumentParser()
ap.add_argument("--samples", default="tools/samples")
ap.add_argument("--moon", type=int, default=17125)
ap.add_argument("--k2ctl", type=int, default=18085)
ap.add_argument("--cam", type=int, default=18000, help="fake k2cam screen feed port")
ap.add_argument("--no-k2core", action="store_true", help="answer as if k2core is not installed")
ap.add_argument("--start", type=float, default=0.46, help="progress of the running print at start")
ap.add_argument("--done", action="store_true",
                help="the job has completed (100 %%) with two k2core faults from its end; k2core_print_start starts it again")
args = ap.parse_args()
ROOT = os.path.abspath(args.samples)
JOB = "falcon_vase.gcode"
T0 = time.time()
# --done: when the finished job ended, and when a new one was started (0 = not yet)
ENDED = T0 - 90
RESTARTED = [0.0]


def iso(t):
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(t))


# k2core's active faults in --done mode: a false runout at the end of the finished print and
# an RFID warning from earlier in it (codes from os/core/internal/faults/codes.json)
FAULTS = [
    {"id": "f-%d-1" % int(ENDED * 1000), "time": iso(ENDED - 20), "code": 9002, "key": "", "source": "k2core",
     "severity": "error", "message": "Filament runout detected at the toolhead.", "raw_msg": "", "values": [],
     "printing": True, "action": "k2core_paused", "acknowledged": False},
    {"id": "f-%d-2" % int(ENDED * 1000), "time": iso(ENDED - 3600), "code": 2843, "key": "key843", "source": "box",
     "severity": "warning", "message": "CFS: RFID read error.", "raw_msg": "", "values": [1, "B"],
     "printing": True, "action": "none", "acknowledged": False},
] if args.done else []
CLIENTS = []          # (sock, lock) of every websocket, for k2core events

# ---- the running job: byte offset -> toolhead position, from the gcode itself ----
track_off, track_pos = [], []
with open(os.path.join(ROOT, JOB), "rb") as f:
    data = f.read()
SIZE = len(data)
x = y = z = 0.0
off = 0
for line in data.split(b"\n"):
    if line.startswith(b"G1"):
        for k, v in re.findall(rb"([XYZ])(-?[\d.]+)", line):
            if k == b"X": x = float(v)
            elif k == b"Y": y = float(v)
            else: z = float(v)
        track_off.append(off)
        track_pos.append((x, y, z))
    off += len(line) + 1


def job_state():
    return "complete" if args.done and not RESTARTED[0] else "printing"


def progress():
    if job_state() == "complete":
        return 1.0
    if RESTARTED[0]:
        return min(0.999, 0.02 + (time.time() - RESTARTED[0]) * 0.004)
    # about 0.4 % of the file per second so the screenshots catch it mid-move
    return min(0.999, args.start + (time.time() - T0) * 0.004)


def job_status():
    p = progress()
    fp = int(SIZE * p)
    i = max(0, bisect.bisect_right(track_off, fp) - 1)
    lx, ly, lz = track_pos[i]
    layers = int(40 / 0.2)
    pd = 8040 * p
    total = pd + 480
    if RESTARTED[0]:
        pd = total = time.time() - RESTARTED[0]       # a new job counts from its own start
    t = time.time()
    return {
        "webhooks": {"state": "ready", "state_message": "Printer is ready"},
        "print_stats": {"filename": JOB, "state": job_state(), "print_duration": pd, "total_duration": total,
                        "filament_used": 4200 * p, "message": "", "info": {"current_layer": int(lz / 0.2), "total_layer": layers}},
        "virtual_sdcard": {"progress": p, "file_position": fp, "file_size": SIZE, "is_active": job_state() == "printing"},
        "display_status": {"progress": p, "message": None},
        "motion_report": {"live_position": [lx, ly, lz, 0], "live_velocity": 180.0},
        "toolhead": {"homed_axes": "xyz"},
        "gcode_move": {"speed_factor": 1.0, "extrude_factor": 1.0},
        "extruder": {"temperature": 219.6 + 0.4 * ((t * 7) % 2 - 1), "target": 220, "power": 0.42},
        "heater_bed": {"temperature": 59.8, "target": 60, "power": 0.18},
        "fan": {"speed": 0.6},
        "temperature_sensor chamber_temp": {"temperature": 38.4},
    }


def metadata(name):
    path = os.path.join(ROOT, name)
    head = open(path, "rb").read(4096).decode(errors="replace")
    tail = open(path, "rb").read()[-4096:].decode(errors="replace")
    est = re.search(r"estimated printing time \(normal mode\) = (.*)", head)
    secs = 0
    if est:
        for v, u in re.findall(r"(\d+)([dhms])", est.group(1)):
            secs += int(v) * {"d": 86400, "h": 3600, "m": 60, "s": 1}[u]
    g = re.search(r"total filament used \[g\] = ([\d.]+)", tail)
    stem = name[:-6]
    st = os.stat(path)
    return {"filename": name, "size": st.st_size, "modified": st.st_mtime, "slicer": "OrcaSlicer", "slicer_version": "2.2.0",
            "estimated_time": secs, "filament_weight_total": float(g.group(1)) if g else 0, "layer_height": 0.2,
            "object_height": {"falcon_vase": 40, "gear_14t": 8, "cable_bracket": 30}.get(stem, 10),
            "thumbnails": [{"width": 96, "height": 96, "size": 0, "relative_path": f".thumbs/{stem}-96x96.png"},
                           {"width": 300, "height": 300, "size": 0, "relative_path": f".thumbs/{stem}-300x300.png"}]}


def file_list():
    out = []
    for i, n in enumerate(sorted(os.listdir(ROOT))):
        if n.endswith(".gcode"):
            st = os.stat(os.path.join(ROOT, n))
            # newest first in the list: the running job is the newest
            mod = time.time() + 60 if n.startswith("creality_") else time.time() - (0 if n == JOB else 3600 * (i + 2))
            out.append({"path": n, "modified": mod, "size": st.st_size, "permissions": "rw"})
    return out


# ---- websocket framing (RFC 6455, server side) ----
def ws_send(sock, lock, text):
    b = text.encode()
    hdr = bytearray([0x81])
    if len(b) < 126: hdr.append(len(b))
    elif len(b) < 65536: hdr += bytes([126]) + struct.pack(">H", len(b))
    else: hdr += bytes([127]) + struct.pack(">Q", len(b))
    with lock:
        sock.sendall(bytes(hdr) + b)


def ws_recv(sock):
    def exact(n):
        b = b""
        while len(b) < n:
            c = sock.recv(n - len(b))
            if not c: raise ConnectionError
            b += c
        return b
    h = exact(2)
    op, n = h[0] & 15, h[1] & 127
    if n == 126: n = struct.unpack(">H", exact(2))[0]
    elif n == 127: n = struct.unpack(">Q", exact(8))[0]
    mask = exact(4) if h[1] & 128 else b"\0\0\0\0"
    d = bytes(c ^ mask[i % 4] for i, c in enumerate(exact(n)))
    return op, d


class Moon(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *a): pass

    def do_GET(self):
        if self.path == "/websocket":
            return self.websocket()
        m = re.match(r"/server/files/gcodes/(.+)", self.path)
        if not m:
            return self.send_error(404)
        from urllib.parse import unquote
        p = os.path.join(ROOT, unquote(m.group(1)))
        if not os.path.isfile(p):
            return self.send_error(404)
        body = open(p, "rb").read()
        total = len(body)
        rng = self.headers.get("Range")
        code = 200
        if rng:
            a, b = rng.split("=")[1].split("-")
            if a == "": a, b = max(0, total - int(b)), total - 1
            else: a, b = int(a), min(total - 1, int(b) if b else total - 1)
            body, code = body[a:b + 1], 206
            hdr = f"bytes {a}-{b}/{total}"
        self.send_response(code)
        if code == 206: self.send_header("Content-Range", hdr)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Content-Type", "image/png" if p.endswith(".png") else "text/plain")
        self.end_headers()
        self.wfile.write(body)

    def websocket(self):
        key = self.headers["Sec-WebSocket-Key"]
        acc = base64.b64encode(hashlib.sha1((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()).digest()).decode()
        self.send_response(101)
        self.send_header("Upgrade", "websocket")
        self.send_header("Connection", "Upgrade")
        self.send_header("Sec-WebSocket-Accept", acc)
        self.end_headers()
        sock, lock = self.connection, threading.Lock()
        alive = [True]
        CLIENTS.append((sock, lock))

        def pusher():
            while alive[0]:
                time.sleep(0.25)
                try:
                    ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "method": "notify_status_update", "params": [job_status(), time.time()]}))
                except OSError:
                    alive[0] = False
        subscribed = False
        try:
            while True:
                op, d = ws_recv(sock)
                if op == 8: break
                if op != 1: continue
                req = json.loads(d)
                meth, pid, params = req.get("method"), req.get("id"), req.get("params") or {}
                if meth.startswith("printer.print") or meth == "printer.gcode.script" or (
                        meth == "server.extensions.request" and params.get("method") != "k2core_status"):
                    print("call", meth, json.dumps(params), flush=True)
                res = "ok"
                if meth == "server.connection.identify": res = {"connection_id": 1}
                elif meth == "server.info": res = {"klippy_connected": True, "klippy_state": "ready"}
                elif meth == "printer.objects.subscribe":
                    res = {"eventtime": time.time(), "status": job_status()}
                    if not subscribed:
                        subscribed = True
                        threading.Thread(target=pusher, daemon=True).start()
                elif meth == "server.files.list": res = file_list()
                elif meth == "server.files.metadata":
                    if params["filename"].startswith("creality_"):
                        # what Moonraker does for files its metadata parser can't read
                        ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "error": {"code": 404, "message": "Metadata not available"}}))
                        continue
                    res = metadata(params["filename"])
                elif meth == "server.extensions.request":
                    if args.no_k2core or params.get("agent") != "k2core":
                        ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "error": {"code": 404, "message": f"Agent {params.get('agent')} not found"}}))
                        continue
                    res = k2core(params.get("method"), params.get("arguments") or {})
                elif meth.startswith("k2core_"):
                    ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "error": {"code": -32601, "message": f"Method not found: {meth}"}}))
                    continue
                ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "result": res}))
        except (ConnectionError, OSError):
            pass
        alive[0] = False
        if (sock, lock) in CLIENTS: CLIENTS.remove((sock, lock))
        self.close_connection = True


def k2core_event(event, data):
    msg = json.dumps({"jsonrpc": "2.0", "method": "notify_agent_event", "params": [{"agent": "k2core", "event": event, "data": data}]})
    for sock, lock in list(CLIENTS):
        try:
            ws_send(sock, lock, msg)
        except OSError:
            pass


# ---- k2core (os/core/API.md shapes) ----
def k2core(method, a):
    if method == "k2core_status":
        return {"version": "0.1.0", "klippy_state": "ready", "hook_installed": False,
                "job": {"state": job_state(), "filename": JOB, "owner": "k2core"},
                "prep": {"running": False, "filename": JOB, "mode": "macro", "stage": "done", "error": "",
                         "steps": [{"name": "cfs_enable", "state": "done"}, {"name": "start", "state": "done"}],
                         "started": iso(RESTARTED[0] or ENDED - 8520)},
                "cfs": {"present": True, "enable": 1, "auto_refill": 1, "map": {},
                        "units": [{"id": 1, "connected": True, "temp_c": 27, "humidity": 31,
                                   "slots": [{"slot": "A", "name": "T1A", "material_code": "001001", "material_type": "PLA",
                                              "color": "#22d3ee", "vendor": "Falcon", "remain": "72", "loaded": True}]}],
                        "rack": {"material_code": "001001", "color": "#1a1a1a", "vendor": "-1"}},
                "chamber": {"temp_c": 38.4, "target_c": 0, "fan_target_c": 35}, "faults": [f for f in FAULTS if not f["acknowledged"]],
                "power_loss": {"pending": False, "filename": "", "resume_supported": False}, "confirms": []}
    if method == "k2core_print_start":
        if args.done and not RESTARTED[0]:
            # the faults of the finished job stay active in k2core; the screen should stop showing them
            RESTARTED[0] = time.time()
            threading.Timer(0.3, lambda: k2core_event("state", {"reason": "print_state", "status": k2core("k2core_status", {})})).start()
        return {"started": True, "filename": a.get("filename"), "mode": "macro", "steps": ["start"], "problems": []}
    if method == "k2core_fault_clear":
        n = 0
        for f in FAULTS:
            if not f["acknowledged"] and (a.get("all") or f["id"] == a.get("id")):
                f["acknowledged"] = True
                n += 1
        if n:
            threading.Timer(0.2, lambda: k2core_event("state", {"reason": "fault_cleared", "status": k2core("k2core_status", {})})).start()
        return {"cleared": n}
    if method == "k2core_cfs_action":
        return {"ok": True, "sent": []}
    return {"ok": True}


# ---- k2ctl ----
SETTINGS = {"currency": "$", "kwh_price": 0.16, "hotend_w": 70, "bed_w": 350, "base_w": 30, "ambient_c": 22, "default_kg": 20,
            "price_per_kg": {"PLA": 19.99, "PETG": 21.5, "ABS": 22, "ASA": 26, "PC": 32, "TPU": 34}}
PROFILES = [
    {"id": "falcon-pla-cyan", "vendor": "Falcon", "name": "PLA Cyan", "type": "PLA", "min_temp": 190, "max_temp": 230, "color": "#22D3EE", "cfs": {"ok": True}},
    {"id": "polymaker-pc", "vendor": "Polymaker", "name": "PC Black", "type": "PC", "min_temp": 250, "max_temp": 300, "color": "#1A1A1A", "cfs": {"ok": True}},
    {"id": "elegoo-petg-red", "vendor": "Elegoo", "name": "PETG Red", "type": "PETG", "min_temp": 230, "max_temp": 260, "color": "#E0312C", "cfs": {"ok": True}},
    {"id": "sunlu-pla-rainbow", "vendor": "Sunlu", "name": "PLA Rainbow", "type": "PLA", "min_temp": 200, "max_temp": 230, "color": "#FFB000", "cfs": {"ok": True}},
    {"id": "creality-hyper-pla-white", "vendor": "Creality", "name": "Hyper PLA White", "type": "PLA", "min_temp": 190, "max_temp": 240, "color": "#FFFFFF", "cfs": {"ok": True}},
    {"id": "overture-tpu-95a", "vendor": "Overture", "name": "TPU 95A", "type": "TPU", "min_temp": 210, "max_temp": 240, "color": "#3DDC84", "cfs": {"ok": False, "reason": "flexible filament bends in the CFS tubes"}},
    {"id": "bambu-asa-gray", "vendor": "Bambu", "name": "ASA Gray", "type": "ASA", "min_temp": 240, "max_temp": 270, "color": "#8D98AA", "cfs": {"ok": True}},
]
SLOTS = [("T1A", "PLA", "PLA Cyan", "#22D3EE", 72, True), ("T1B", "PLA", "PLA Ember", "#FF7A3D", 40, False),
         ("T1C", "PETG", "PETG Red", "#E0312C", 91, False), ("T1D", "", "", "", -1, False)]
STATE = {"light": True, "fans": {"part": 60, "aux": 30, "chamber": 0}, "threshold": 35}


def jobs():
    names = [("falcon_vase", "completed", 2.3, 38.2), ("gear_14t", "completed", 0.7, 9.1), ("cable_bracket", "cancelled", 0.4, 6.0),
             ("Benchy_0.2mm_PLA", "completed", 1.1, 14.6), ("PC_bracket_strong", "completed", 4.6, 61.3), ("vase_spiral", "completed", 3.2, 44.8),
             ("lid_test", "error", 0.2, 2.1), ("spool_holder", "completed", 5.9, 112.4), ("knob_x4", "completed", 0.9, 11.0),
             ("drive_bay_adapter", "completed", 3.8, 52.7), ("fan_duct", "completed", 1.6, 19.3), ("calibration_cube", "completed", 0.4, 7.9)]
    out, now = [], time.time()
    for i, (n, st, h, g) in enumerate(names):
        typ = "PC" if "PC" in n else "PLA"
        price = SETTINGS["price_per_kg"].get(typ, SETTINGS["default_kg"])
        kwh = h * 0.21
        fc, ec = g / 1000 * price, kwh * SETTINGS["kwh_price"]
        col = ["#22D3EE", "#B56CFF", "#3DDC84", "#FF7A3D", "#1A1A1A", "#FFB000"][i % 6]
        out.append({"id": f"job{i:03d}", "file": n + ".gcode", "title": n.replace("_", " "), "status": st,
                    "start": now - 86400 * (i * 1.7 + 0.3), "total_s": h * 3600, "print_s": h * 3500, "filament_mm": g / 2.98 * 1000,
                    "bed_c": 60, "nozzle_c": 220, "thumb": n in ("falcon_vase", "gear_14t", "cable_bracket"), "exists": True,
                    "materials": [{"type": typ, "name": "Falcon " + typ, "color": col, "density": 1.24, "mm": g / 2.98 * 1000, "g": g,
                                   "price_kg": price, "cost": fc, "source": "gcode"}],
                    "meter": {"secs": h * 3600, "bed_duty_s": 0, "hot_duty_s": 0},
                    "g": g, "kwh": kwh, "filament_cost": fc, "energy_cost": ec, "cost": fc + ec, "measured_pct": 100 if i % 3 else 0})
    tot = {"jobs": len(out), "g": sum(j["g"] for j in out), "kwh": sum(j["kwh"] for j in out),
           "filament_cost": sum(j["filament_cost"] for j in out), "energy_cost": sum(j["energy_cost"] for j in out),
           "cost": sum(j["cost"] for j in out), "hours": sum(j["total_s"] for j in out) / 3600}
    return {"settings": SETTINGS, "totals": tot, "jobs": out}


def estimate(body):
    text = body.get("head", "") + body.get("tail", "")
    g = [float(v) for v in re.findall(r"[\d.]+", (re.search(r"filament used \[g\] = (.*)", text) or [""])[0].split("=")[-1])]
    mm = [float(v) for v in re.findall(r"[\d.]+", (re.search(r"filament used \[mm\] = (.*)", text) or [""])[0].split("=")[-1])]
    cols = re.search(r"filament_colour = (.*)", text)
    cols = cols.group(1).split(";") if cols else []
    est = re.search(r"estimated printing time \(normal mode\) = (.*)", text)
    secs = sum(int(v) * {"d": 86400, "h": 3600, "m": 60, "s": 1}[u] for v, u in re.findall(r"(\d+)([dhms])", est.group(1))) if est else 0
    mats = []
    for i, gg in enumerate(g):
        price = SETTINGS["price_per_kg"]["PLA"]
        mats.append({"type": "PLA", "name": "Falcon PLA", "color": cols[i] if i < len(cols) else "", "density": 1.24,
                     "mm": mm[i] if i < len(mm) else 0, "g": gg, "price_kg": price, "cost": gg / 1000 * price, "source": "gcode"})
    fc = sum(m["cost"] for m in mats)
    total_s = secs * 1.08
    kwh = total_s / 3600 * 0.21
    ec = kwh * SETTINGS["kwh_price"]
    return {"name": body.get("name"), "title": body.get("name", "")[:-6], "materials": mats, "g": sum(g), "filament_cost": fc,
            "slicer_s": secs, "total_s": total_s, "time_factor": 1.08, "factor_jobs": 9, "kwh": kwh, "energy_cost": ec,
            "cost": fc + ec, "bed_c": 60, "nozzle_c": 220, "currency": SETTINGS["currency"], "warnings": []}


class K2(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *a): pass

    def reply(self, code, obj, ctype="application/json"):
        b = obj if isinstance(obj, bytes) else json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def body(self):
        n = int(self.headers.get("Content-Length") or 0)
        return json.loads(self.rfile.read(n) or b"{}")

    def fanctrl(self):
        f = STATE["fans"]
        return {k: {"on": f[k] > 0, "pct": f[k]} for k in f} | {"recommended": {"part": 100, "aux": 40, "chamber": 0, "source": "Falcon PLA Cyan (T1A)"}}

    def do_GET(self):
        p = self.path
        if p == "/api/status":
            boxes = [{"id": 0, "name": "CFS 1", "type": 0, "state": 1, "temp": 27.5, "humidity": 31,
                      "slots": [{"id": i, "label": l, "vendor": "Falcon" if t else "", "type": t, "name": n, "color": c, "percent": pc,
                                 "selected": sel, "state": 1 if t else 0} for i, (l, t, n, c, pc, sel) in enumerate(SLOTS)]},
                     {"id": 1, "name": "EXT", "type": 1, "state": 1, "temp": 0, "humidity": 0,
                      "slots": [{"id": 0, "label": "EXT", "vendor": "Polymaker", "type": "PC", "name": "PC Black", "color": "#1A1A1A", "percent": -1, "selected": False, "state": 1}]}]
            return self.reply(200, {"light": STATE["light"], "cfs": {"connected": True, "enabled": True, "boxes": boxes, "active": "T1A"},
                                    "fan_ctrl": self.fanctrl(), "chamber": {"temp": 38.4, "fan_target": STATE["threshold"]}})
        if p == "/api/version": return self.reply(200, {"version": "1.9.2"})
        if p == "/api/jobs": return self.reply(200, jobs())
        if p == "/api/costs/settings": return self.reply(200, SETTINGS)
        if p == "/api/fans": return self.reply(200, self.fanctrl())
        if p == "/api/profiles": return self.reply(200, PROFILES)
        m = re.match(r"/api/jobs/job(\d+)/thumb", p)
        if m:
            n = ["falcon_vase", "gear_14t", "cable_bracket"]
            i = int(m.group(1))
            if i < 3:
                return self.reply(200, open(os.path.join(ROOT, ".thumbs", f"{n[i]}-96x96.png"), "rb").read(), "image/png")
        self.reply(404, {"error": "not found"})

    def do_POST(self):
        p, b = self.path, self.body()
        if p == "/api/costs/estimate": return self.reply(200, estimate(b))
        if p == "/api/costs/settings":
            for k, v in b.items():
                if k == "price_per_kg": SETTINGS[k] = {t: x for t, x in v.items() if x > 0}
                elif v: SETTINGS[k] = v
            return self.reply(200, SETTINGS)
        if p == "/api/light": STATE["light"] = bool(b.get("on")); return self.reply(200, {"ok": True})
        if p == "/api/chamber": STATE["threshold"] = b.get("fan_threshold", STATE["threshold"]); return self.reply(200, {"ok": True, "sent": []})
        if p == "/api/fans":
            for k in ("part", "aux", "chamber"):
                if k in b: STATE["fans"][k] = b[k]
            return self.reply(200, self.fanctrl())
        if p == "/api/fans/recommended":
            STATE["fans"] = {"part": 100, "aux": 40, "chamber": 0}
            return self.reply(200, {"ok": True, "applied": self.fanctrl()["recommended"], "fans": self.fanctrl()})
        if p == "/api/profiles/reload": return self.reply(200, {"count": len(PROFILES)})
        m = re.match(r"/api/cfs/(\d+)/(\d+)/material", p)
        if m:
            prof = next((x for x in PROFILES if x["id"] == b.get("profile")), None)
            if not prof: return self.reply(404, {"error": "unknown profile"})
            if not prof["cfs"]["ok"] and not b.get("force") and m.group(1) == "0":
                return self.reply(409, {"error": f"{prof['vendor']} {prof['name']} is not CFS-compatible: {prof['cfs']['reason']}", "cfs_incompatible": True})
            return self.reply(200, {"ok": True})
        self.reply(404, {"error": "not found"})


# ---- k2cam screen feed (the agreed interface: raw BGRA frames sized for the screen) ----
CAMF = {}


def cam_frames(w, h):
    """A few synthetic 'camera' frames: dark chamber, lit bed, a moving nozzle glint.
    Built once per size, row by row (pure Python)."""
    key = (w, h)
    if key in CAMF:
        return CAMF[key]
    base = []
    for y in range(h):
        fy = y / h
        v = 18 + int(30 * fy)
        row = bytearray(bytes((v + 8, v + 4, v, 255)) * w)
        if fy > 0.55:
            half = int(w * (0.25 + 0.2 * (fy - 0.55)))
            x0, x1 = w // 2 - half, w // 2 + half
            shade = (70, 60, 52) if int(fy * 40) % 2 else (62, 54, 47)
            row[x0 * 4:x1 * 4] = bytes((*shade, 255)) * (x1 - x0)
        base.append(row)
    frames = []
    for f in range(4):
        rows = [bytearray(r) for r in base]
        gx, gy = int(w * (0.3 + 0.4 * f / 3)), int(h * 0.45)
        for y in range(max(0, gy - 20), min(h, gy + 20)):
            for x in range(max(0, gx - 20), min(w, gx + 20)):
                d = (x - gx) ** 2 + (y - gy) ** 2
                if d < 400:
                    k = 1 - d / 400
                    o = x * 4
                    rows[y][o] = min(255, rows[y][o] + int(200 * k))
                    rows[y][o + 1] = min(255, rows[y][o + 1] + int(220 * k))
                    rows[y][o + 2] = min(255, rows[y][o + 2] + int(120 * k))
        frames.append(b"".join(rows))
    CAMF[key] = frames
    return frames


class Cam(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *a): pass

    def do_GET(self):
        from urllib.parse import urlparse, parse_qs
        u = urlparse(self.path)
        q = parse_qs(u.query)
        w, h = int(q.get("w", ["320"])[0]), int(q.get("h", ["240"])[0])
        if u.path == "/screen/frame":
            b = cam_frames(w, h)[int(time.time() * 6) % 4]
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(len(b)))
            self.end_headers()
            self.wfile.write(b)
        elif u.path == "/screen/stream":
            fr = cam_frames(w, h)
            smooth = q.get("mode", ["key"])[0] == "smooth"
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.end_headers()
            try:
                i = 0
                # garbage first, to exercise k2screen's resync
                self.wfile.write(b"xx")
                while True:
                    # K2SF header: magic, u16 w, u16 h, u32 len, u32 seq (little-endian)
                    self.wfile.write(b"K2SF" + struct.pack("<HHII", w, h, w * h * 4, i) + fr[i % 4])
                    i += 1
                    time.sleep(1 / 12 if smooth else 1.0)
            except OSError:
                pass
            self.close_connection = True
        else:
            self.send_error(404)


def serve(port, handler):
    s = ThreadingHTTPServer(("127.0.0.1", port), handler)
    s.daemon_threads = True
    threading.Thread(target=s.serve_forever, daemon=True).start()


serve(args.moon, Moon)
serve(args.k2ctl, K2)
serve(args.cam, Cam)
print(f"fake Moonraker on :{args.moon}, fake k2ctl on :{args.k2ctl}, job {JOB} ({SIZE} bytes)", flush=True)
while True:
    time.sleep(3600)
