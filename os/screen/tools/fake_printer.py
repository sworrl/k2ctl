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
ap.add_argument("--real-k2core", action="store_true",
                help="forward server.extensions.request for agent k2core to a real k2core that connects as an "
                     "agent (os/core, run with a config pointing at this port), like Moonraker does")
ap.add_argument("--idle", action="store_true",
                help="no job running (standby): the heat-and-unclog screen has its full controls; the nozzle heats and cools for real-ish")
ap.add_argument("--emptyhead", action="store_true",
                help="a print k2core did not start, paused by k2core for an empty toolhead (fault 9010, empty_head); "
                     "k2core_print_load_resume loads T1A and resumes")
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
] if args.done else [
    {"id": "f-%d-9" % int(T0 * 1000), "time": iso(T0 - 5), "code": 9010, "key": "", "source": "k2core",
     "severity": "error", "message": "No filament in the toolhead: load T1A and resume", "raw_msg": "", "values": ["T1A", JOB],
     "printing": True, "action": "k2core_paused", "acknowledged": False},
] if args.emptyhead else []
# --emptyhead: k2core_status.empty_head and the print state it drives
EH = {"active": bool(args.emptyhead), "slot": "T1A", "file": "falcon_vase.gcode", "stage": "paused", "error": "",
      "fault_id": "f-%d-9" % int(T0 * 1000), "method": "k2core_print_load_resume", "pstate": "paused"}
CLIENTS = []          # (sock, lock) of every websocket, for k2core events
CALLS = []            # k2core agent calls (method, arguments) since the last fake_calls
AGENT = {}            # --real-k2core: the connected agent's sock, lock and pending replies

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
    if args.idle:
        return UC["pstate"]
    if args.emptyhead:
        return EH["pstate"]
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
        "toolhead": {"homed_axes": UC["homed"] if args.idle else "xyz"},
        "gcode_move": {"speed_factor": 1.0, "extrude_factor": 1.0},
        "extruder": uc_extruder() if args.idle else {"temperature": 219.6 + 0.4 * ((t * 7) % 2 - 1), "target": 220, "power": 0.42},
        "heater_bed": {"temperature": 59.8, "target": 60, "power": 0.18},
        "fan": {"speed": 0.6},
        # the filament path: the toolhead's switch, the box module's flags, the spool holder
        "filament_switch_sensor filament_sensor": {"filament_detected": PATH["detected"], "enabled": False},
        "box": {"enable": PATH["cfs_enable"], "filament": 1 if PATH["detected"] else 0},
        "filament_rack": {"material_type": PATH["rack_code"], "color_value": "0" + PATH["rack_color"], "vender": "-1"},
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
                if meth is None:
                    # a reply from the agent to a request we forwarded
                    w = AGENT.get("pending", {}).pop(pid, None)
                    if w:
                        w["reply"] = req
                        w["ev"].set()
                    continue
                if agent_side(sock, lock, meth, pid, params):
                    continue
                if meth.startswith("printer.print") or meth == "printer.gcode.script" or (
                        meth == "server.extensions.request" and params.get("method") != "k2core_status"):
                    print("call", meth, json.dumps(params), flush=True)
                res = "ok"
                if meth == "server.connection.identify":
                    res = {"connection_id": 1}
                    if params.get("type") == "agent" and args.real_k2core:
                        AGENT.update(sock=sock, lock=lock, pending={}, name=params.get("client_name"))
                        if (sock, lock) in CLIENTS: CLIENTS.remove((sock, lock))
                        print("agent", params.get("client_name"), "connected", flush=True)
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
                    km = params.get("method") or ""
                    if km == "fake_calls":
                        # the sim's check that a tap reached k2core: every agent call since the last ask
                        with UC_LOCK:
                            res, CALLS[:] = list(CALLS), []
                        ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "result": res}))
                        continue
                    if km != "k2core_status" and not km.startswith("fake_"):
                        with UC_LOCK:
                            CALLS.append({"method": km, "arguments": params.get("arguments")})
                    if km.startswith("k2core_unclog_") and UC["hang_next"]:
                        UC["hang_next"] = False
                        print("fake: not answering", km, flush=True)
                        continue
                    if args.real_k2core and not km.startswith("fake_"):
                        threading.Thread(target=forward, args=(sock, lock, pid, km, params.get("arguments")), daemon=True).start()
                        continue
                    res = k2core(km, params.get("arguments") or {})
                    if isinstance(res, dict) and "__error__" in res:
                        ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "error": res["__error__"]}))
                        continue
                elif meth.startswith("k2core_"):
                    ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "error": {"code": -32601, "message": f"Method not found: {meth}"}}))
                    continue
                ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "result": res}))
        except (ConnectionError, OSError):
            pass
        alive[0] = False
        if (sock, lock) in CLIENTS: CLIENTS.remove((sock, lock))
        self.close_connection = True


# ---- --real-k2core: the Moonraker side of an agent (extensions component) ----
FWD_ID = [1 << 40]   # Moonraker uses id(future), a large number


def forward(sock, lock, pid, method, arguments):
    """server.extensions.request -> a JSON-RPC request on the agent's socket, its reply back."""
    if not AGENT.get("sock"):
        ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "error": {"code": 503, "message": "Agent k2core not connected"}}))
        return
    FWD_ID[0] += 1
    fid = FWD_ID[0]
    w = {"ev": threading.Event(), "reply": None}
    AGENT["pending"][fid] = w
    msg = {"jsonrpc": "2.0", "method": method, "id": fid}
    if arguments:
        msg["params"] = arguments
    try:
        ws_send(AGENT["sock"], AGENT["lock"], json.dumps(msg))
    except OSError:
        pass
    if not w["ev"].wait(30):
        AGENT["pending"].pop(fid, None)
        print("agent", method, "no reply in 30 s", flush=True)
        return              # Moonraker would keep waiting; the screen must time out by itself
    r = w["reply"]
    out = {"jsonrpc": "2.0", "id": pid}
    if r.get("error"):
        out["error"] = r["error"]
    else:
        out["result"] = r.get("result")
    if method != "k2core_status":
        print("agent reply", method, json.dumps(out.get("error") or out.get("result"))[:200], flush=True)
    ws_send(sock, lock, json.dumps(out))


def agent_side(sock, lock, meth, pid, params):
    """Requests the agent itself makes. Returns True when handled."""
    if not (args.real_k2core and AGENT.get("sock") is sock):
        return False
    res = "ok"
    if meth == "connection.register_remote_method":
        # the stock K2 Moonraker answers this way (os/core/internal/moon/client.go)
        ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "error": {"code": -32601, "message": "Method not found"}}))
        return True
    if meth == "connection.send_event":
        ev = {"agent": AGENT.get("name") or "k2core", "event": params.get("event"), "data": params.get("data")}
        msg = json.dumps({"jsonrpc": "2.0", "method": "notify_agent_event", "params": [ev]})
        for s2, l2 in list(CLIENTS):
            try:
                ws_send(s2, l2, msg)
            except OSError:
                pass
        return True
    if meth == "server.info":
        res = {"klippy_connected": True, "klippy_state": "ready"}
    elif meth == "printer.objects.list":
        res = {"objects": list(job_status().keys()) + ["output_pin fan0"]}
    elif meth in ("printer.objects.subscribe", "printer.objects.query"):
        st = job_status()
        st["output_pin fan0"] = {"value": 1.0 if UC["fan"] else 0.0}
        res = {"eventtime": time.time(), "status": st}
        if meth == "printer.objects.subscribe" and not AGENT.get("pushing"):
            AGENT["pushing"] = True

            def push():
                while AGENT.get("sock") is sock:
                    time.sleep(0.25)
                    st = job_status()
                    st["output_pin fan0"] = {"value": 1.0 if UC["fan"] else 0.0}
                    try:
                        ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "method": "notify_status_update", "params": [st, time.time()]}))
                    except OSError:
                        return
            threading.Thread(target=push, daemon=True).start()
    elif meth == "printer.gcode.script":
        script = params.get("script", "")
        print("agent gcode", json.dumps(script), flush=True)
        for line in script.splitlines():
            w = line.split()
            if not w:
                continue
            if w[0] == "M104":
                uc_heat(float(next((x[1:] for x in w if x.startswith("S")), 0)))
            elif w[0] == "G28":
                time.sleep(1)
                UC["homed"] = "xyz"
            elif w[0] in ("M84", "M18"):
                UC["homed"] = ""
            elif w[0] == "SET_PIN" and "PIN=fan0" in line:
                UC["fan"] = float(next((x[6:] for x in w if x.startswith("VALUE=")), 0)) > 0
            elif w[0] == "G1" and any(x.startswith("E") for x in w):
                e = float(next(x[1:] for x in w if x.startswith("E")))
                f = float(next((x[1:] for x in w if x.startswith("F")), 180)) / 60
                time.sleep(min(abs(e) / max(f, 0.1), 5) / 4)
    elif meth.startswith("printer.print."):
        pass
    else:
        res = {}
    ws_send(sock, lock, json.dumps({"jsonrpc": "2.0", "id": pid, "result": res}))
    return True


def k2core_event(event, data):
    msg = json.dumps({"jsonrpc": "2.0", "method": "notify_agent_event", "params": [{"agent": "k2core", "event": event, "data": data}]})
    for sock, lock in list(CLIENTS):
        try:
            ws_send(sock, lock, msg)
        except OSError:
            pass


# ---- k2core (os/core/API.md shapes) ----
# the filament path and k2core's load/unload (k2core_status.cfs_op), so the loading guide can
# be walked on the desktop: a load takes 6 s and ends with filament at the toolhead, an
# unload 4 s and ends with it gone
PATH = {"detected": not args.emptyhead, "cfs_enable": 1, "rack_code": "-1", "rack_color": "5d7188"}
CFS_OP = {"running": False, "action": "", "slot": "", "step": "", "stage": "", "error": "", "steps": []}


def push_status():
    msg = json.dumps({"jsonrpc": "2.0", "method": "notify_status_update", "params": [job_status(), time.time()]})
    for sock, lock in list(CLIENTS):
        try:
            ws_send(sock, lock, msg)
        except OSError:
            pass


def cfs_op_run(action, box, then=None):
    steps = ["LOAD_MATERIAL"] if action == "load" and box == 0 else \
        ["QUIT_MATERIAL"] if action == "unload" and box == 0 else \
        ["BOX_QUIT_MATERIAL"] if action == "unload" else \
        ["BOX_LOAD_MATERIAL_HEATING", "BOX_LOAD_MATERIAL_CUT_MATERIAL", "BOX_LOAD_MATERIAL_RETRUDE_MATERIAL",
         "BOX_LOAD_MATERIAL_EXTRUDE_MATERIAL TNN=T1A", "BOX_LOAD_MATERIAL_MATERIAL_FLUSH TNN=T1A", "BOX_LOAD_MATERIAL_END"]
    CFS_OP.update(running=True, action=action, slot="rack" if box == 0 else "T1A", step=steps[0], stage="running", error="", steps=steps)
    k2core_event("state", {"reason": "cfs_op", "status": k2core("k2core_status", {})})
    per = (6.0 if action == "load" else 4.0) / len(steps)

    def advance(i):
        if not CFS_OP["running"]:
            return
        if i < len(steps):
            CFS_OP["step"] = steps[i]
            k2core_event("state", {"reason": "cfs_op", "status": k2core("k2core_status", {})})
            threading.Timer(per, advance, (i + 1,)).start()
            return
        CFS_OP.update(running=False, step="", stage="done")
        PATH["detected"] = action == "load"
        if then:
            then()
        push_status()
        k2core_event("state", {"reason": "cfs_op", "status": k2core("k2core_status", {})})
    threading.Timer(per, advance, (1,)).start()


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
                "power_loss": {"pending": False, "filename": "", "resume_supported": False}, "confirms": [],
                "cfs_op": dict(CFS_OP), "unclog": uc_status(),
                "empty_head": {k: v for k, v in EH.items() if k != "pstate"},
                "toolhead": {"filament": PATH["detected"], "sensor_enabled": False, "slot": "T1A" if PATH["detected"] and args.emptyhead else ""}}
    if method == "k2core_print_start":
        if args.done and not RESTARTED[0]:
            # the faults of the finished job stay active in k2core; the screen should stop showing them
            RESTARTED[0] = time.time()
            threading.Timer(0.3, lambda: k2core_event("state", {"reason": "print_state", "status": k2core("k2core_status", {})})).start()
        return {"started": True, "filename": a.get("filename"), "mode": "macro", "steps": ["start"], "problems": []}
    if method == "k2core_print_load_resume":
        if job_state() != "paused":
            return {"__error__": {"code": 409, "message": "only while a print is paused"}}
        if CFS_OP["running"]:
            return {"__error__": {"code": 409, "message": "busy: a print start, load or unload is running"}}
        EH["stage"] = "loading"

        def resumed():
            EH.update(active=False, stage="", pstate="printing")
            for f in FAULTS:
                if f["code"] == 9010:
                    f["acknowledged"] = True
            push_status()
            k2core_event("state", {"reason": "empty_head", "status": k2core("k2core_status", {})})
        cfs_op_run("load", 1, resumed)
        return {"started": True, "action": "load", "slot": a.get("slot") or EH["slot"], "steps": CFS_OP["steps"], "resume_after": True}
    if method == "k2core_print_cancel":
        return {"cancelled": True, "what": "print", "state": job_state(), "heaters_off_after_s": 60}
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
        act, box = a.get("action"), int(a.get("box", 0))
        if act in ("load", "unload"):
            if CFS_OP["running"]:
                return {"__error__": {"code": 409, "message": "busy: a print start, load or unload is running"}}
            cfs_op_run(act, box)
            return {"started": True, "action": act, "slot": CFS_OP["slot"], "steps": CFS_OP["steps"]}
        if act == "cancel":
            CFS_OP.update(running=False, step="", stage="aborted", error="aborted")
            k2core_event("state", {"reason": "cfs_op", "status": k2core("k2core_status", {})})
            return {"ok": True}
        if act in ("enable", "disable"):
            PATH["cfs_enable"] = 1 if act == "enable" else 0
            push_status()
            return {"ok": True, "sent": ["BOX_ENABLE_CFS_PRINT ENABLE=%d" % PATH["cfs_enable"]]}
        return {"ok": True, "sent": []}
    if method.startswith("k2core_unclog_") and UC["fail_next"]:
        e, UC["fail_next"] = UC["fail_next"], None
        return {"__error__": e}
    if method.startswith("k2core_unclog_") or method in ("fake_print_state", "fake_set"):
        return uc_method(method, a)
    if method == "k2core_tunes":
        return {"names": ["axelf", "boingo", "charge", "done", "encounters", "granvals", "ode", "tetris", "wahwah", "williamtell", "zarathustra"],
                "complete": SOUND["complete_tune"], "tunes": {}}
    if method == "k2core_sound":
        SOUND.update({k: v for k, v in a.items() if k in ("complete_tune", "on_complete", "on_fault", "enabled")})
        return {"ok": True, "sound": SOUND}
    if method == "k2core_beep":
        return {"ok": True, "tune": a.get("tune", "")}
    return {"ok": True}


SOUND = {"enabled": True, "on_fault": True, "on_complete": True, "complete_tune": "done"}


# ---- k2core heat and unclog (k2core_status.unclog, k2core_unclog_*) ----
# The nozzle heats at about 12 C/s and cools at 3 C/s (8 with the part fan); jogs and routines
# run on timers and report steps, progress and prompts the way k2core does.
UC_MATS = [{"name": "PLA", "hot_c": 210, "pull_c": 90, "slow_mm_s": 2}, {"name": "PETG", "hot_c": 240, "pull_c": 110, "slow_mm_s": 2},
           {"name": "ABS/ASA", "hot_c": 250, "pull_c": 130, "slow_mm_s": 2}, {"name": "PC", "hot_c": 270, "pull_c": 150, "slow_mm_s": 1.5},
           {"name": "Nylon", "hot_c": 250, "pull_c": 140, "slow_mm_s": 1.5}, {"name": "TPU", "hot_c": 230, "pull_c": 0, "slow_mm_s": 0.8}]
UC = {"temp": 31.0, "target": 0.0, "at": time.time(), "fan": False, "homed": "", "pstate": "standby", "armed_at": 0.0,
      "op": {"state": "idle", "kind": "", "name": "", "material": "", "step": "", "steps": [], "progress": 0, "detail": "",
             "prompt": None, "error": "", "moved_mm": 0, "fan_on": False, "slipping": False, "offer": []},
      "gen": 0, "answer": None, "seq": 0,
      # test switches (fake_* methods): pull out slips; the next k2core call fails or is never answered
      "slip": False, "fail_next": None, "hang_next": False}
UC_LOCK = threading.RLock()


def uc_temp():
    with UC_LOCK:
        now = time.time()
        dt, UC["at"] = now - UC["at"], now
        t, tg = UC["temp"], UC["target"]
        if tg > t:
            t = min(tg, t + 12 * dt)
        else:
            t = max(max(tg, 26), t - (8 if UC["fan"] else 3) * dt)
        UC["temp"] = t
        return t


def uc_extruder():
    t = uc_temp()
    return {"temperature": round(t, 1), "target": UC["target"], "power": 0.6 if UC["target"] > t + 2 else (0.3 if UC["target"] > 0 else 0),
            "can_extrude": t >= 170}


def uc_status():
    t = uc_temp()
    with UC_LOCK:
        op = dict(UC["op"])
        left = None
        if UC["armed_at"] and UC["target"] > 0:
            left = max(0, int(15 * 60 - (time.time() - UC["armed_at"])))
        allowed = {"printing": "none", "paused": "heat_jog"}.get(UC["pstate"], "all")
        return {"op": op, "nozzle": {"temp_c": round(t, 1), "target_c": UC["target"], "min_extrude_c": 170, "max_c": 350, "can_extrude": t >= 170},
                "slip_mm": 60, "unlock_warn_c": 50, "cool_down_c": 60,
                "filament": PATH["detected"], "homed": UC["homed"] == "xyz", "allowed": allowed, "idle_off_min": 15, "idle_off_s": left,
                "materials": UC_MATS, "part_fan": 1.0 if UC["fan"] else 0.0, "routines": ["pull_out", "purge", "cold_pull", "cut", "cool_down"]}


def uc_push():
    k2core_event("state", {"reason": "unclog", "status": k2core("k2core_status", {})})
    push_status()


def uc_err(code, msg):
    return {"__error__": {"code": code, "message": msg}}


def uc_heat(c):
    with UC_LOCK:
        UC["target"] = float(c)
        UC["armed_at"] = time.time() if c > 0 else 0.0


def uc_run(kind, name, material, steps, body):
    with UC_LOCK:
        UC["gen"] += 1
        gen = UC["gen"]
        UC["op"] = {"state": "running", "kind": kind, "name": name, "material": material, "step": steps[0], "steps": steps,
                    "progress": 0, "detail": "", "prompt": None, "error": "", "moved_mm": 0, "fan_on": False,
                    "slipping": False, "offer": []}
        UC["answer"] = None

    class Stop(Exception):
        pass

    class Slip(Exception):
        pass

    def alive():
        if UC["gen"] != gen:
            raise Stop()

    def step(n, detail="", progress=None):
        alive()
        with UC_LOCK:
            UC["op"].update(step=n, detail=detail)
            if progress is not None:
                UC["op"]["progress"] = progress
        uc_push()

    def sleep(sec):
        end = time.time() + sec
        while time.time() < end:
            alive()
            time.sleep(0.1)

    def prompt(text, buttons, waiting):
        with UC_LOCK:
            UC["seq"] += 1
            UC["op"]["prompt"] = {"id": "p-%d" % UC["seq"], "text": text, "buttons": buttons, "waiting": waiting}
            UC["answer"] = None
        uc_push()
        if not waiting:
            return None
        while True:
            alive()
            if UC["answer"]:
                with UC_LOCK:
                    UC["op"]["prompt"] = None
                uc_push()
                return UC["answer"]
            time.sleep(0.1)

    def heat_wait(c, p0, p1):
        uc_heat(c)
        while uc_temp() < c - 3:
            step("heat", "heating to %d C: nozzle %d C" % (c, uc_temp()), p0 + (p1 - p0) * uc_temp() / c)
            sleep(0.5)

    def fan(on):
        with UC_LOCK:
            UC["fan"] = on
            UC["op"]["fan_on"] = on

    def runner():
        try:
            body(step, sleep, prompt, heat_wait, fan)
            with UC_LOCK:
                UC["op"].update(state="done", step="", progress=1, prompt=None)
        except Stop:
            pass
        except Exception as e:
            if str(e) != "slip":
                raise
            # k2core: ErrSlipping ends pull out as failed and offers unlock and the hand guide
            with UC_LOCK:
                UC["op"].update(state="failed", prompt=None, slipping=True, offer=["unlock_head", "hand_guide"],
                                error="extruder slipping: the toolhead sensor still sees filament after 60 mm of retract; "
                                      "the gears turn but the filament does not move. Unlock the head and clear it by hand")
        fan(False)
        uc_push()
    threading.Thread(target=runner, daemon=True).start()
    uc_push()


def uc_routine(name, mat):
    hot, pull = mat["hot_c"], mat["pull_c"]
    if name == "pull_out":
        def body(step, sleep, prompt, heat_wait, fan):
            heat_wait(hot, 0, 0.15)
            step("push", "5 mm", 0.18)
            sleep(1.5)
            while True:
                step("pull", "", 0.2)
                prompt("Pull the filament gently from the top while it backs out.", ["done", "cancel"], False)
                for i in range(1, 9):
                    sleep(0.6)
                    if UC["slip"] and i == 6:
                        raise Exception("slip")
                    if i == 4 and not UC["slip"]:
                        PATH["detected"] = False
                    with UC_LOCK:
                        UC["op"]["moved_mm"] = -10 * i
                    step("pull", "%d mm, sensor clear at 40 mm" % (10 * i) if i >= 4 else "%d of 150 mm" % (10 * i), 0.2 + 0.7 * i / 8)
                step("check", "", 0.95)
                if prompt("Is the filament out of the toolhead?", ["done", "again", "cancel"], True) != "again":
                    return
        return ["heat", "push", "pull", "check"], body
    if name == "cold_pull":
        def body(step, sleep, prompt, heat_wait, fan):
            heat_wait(hot, 0, 0.2)
            step("push", "10 mm", 0.25)
            sleep(2)
            uc_heat(pull)
            fan(True)
            while uc_temp() > pull:
                step("cool", "cooling to %d C: nozzle %d C" % (pull, uc_temp()), 0.3 + 0.3 * (hot - uc_temp()) / max(1, hot - pull))
                sleep(0.5)
            fan(False)
            step("pull", "50 mm", 0.7)
            prompt("Pull firmly now.", ["cancel"], False)
            sleep(2)
            step("check", "", 0.95)
            prompt("Did the filament come out with a clean tip?", ["done", "again", "cancel"], True)
            uc_heat(0)
        return ["heat", "push", "cool", "pull", "check"], body
    if name == "purge":
        def body(step, sleep, prompt, heat_wait, fan):
            step("chute", "moving to the purge chute", 0.05)
            sleep(1)
            heat_wait(hot, 0.1, 0.2)
            for i in range(1, 11):
                step("purge", "%d of 50 mm" % (5 * i), 0.2 + 0.07 * i)
                sleep(0.5)
            step("wipe", "", 0.95)
            sleep(1)
        return ["chute", "heat", "purge", "wipe"], body
    if name == "cut":
        def body(step, sleep, prompt, heat_wait, fan):
            step("confirm", "")
            if prompt("Move the head to the cutter and cut the filament?", ["cut", "cancel"], True) != "cut":
                return
            step("cut", "moving to the cutter", 0.5)
            sleep(2)
        return ["confirm", "cut"], body

    def body(step, sleep, prompt, heat_wait, fan):
        uc_heat(0)
        fan(True)
        while uc_temp() >= 60:
            step("cool", "until under 60 C: nozzle %d C" % uc_temp(), 0.1 + 0.8 * (1 - (uc_temp() - 60) / 200))
            sleep(0.5)
        step("fan_off", "", 1)
        fan(False)
    return ["fan", "cool", "fan_off"], body


def uc_method(method, a):
    st = UC["pstate"]
    running = UC["op"]["state"] == "running"
    if method == "fake_print_state":
        UC["pstate"] = a.get("state", "standby")
        uc_push()
        return {"ok": True}
    if method == "fake_set":
        # test switches: {"slip": true}, {"fail_next": {"code": 409, "message": "..."}}, {"hang_next": true},
        # {"filament": true}
        for k in ("slip", "fail_next", "hang_next"):
            if k in a:
                UC[k] = a[k]
        if "filament" in a:
            PATH["detected"] = bool(a["filament"])
        uc_push()
        return {"ok": True}
    if method == "k2core_unclog_unlock":
        if st in ("printing", "paused"):
            return uc_err(409, "not while a print is %s: the head would lose its position" % st)
        if not a.get("confirm"):
            return uc_err(400, "confirm must be true")
        if running:
            return uc_err(409, "another heat-and-unclog operation is running: stop it first")
        UC["homed"] = ""
        uc_push()
        res = {"ok": True, "homed": False, "nozzle_c": round(uc_temp())}
        if uc_temp() >= 50:
            res["warning"] = "the nozzle is %d C: do not touch the hotend until it is under 50 C" % uc_temp()
        return res
    if method == "k2core_unclog_heat":
        if st == "printing":
            return uc_err(409, "not while printing")
        c = a.get("temp_c")
        if c is None:
            m = next((m for m in UC_MATS if m["name"].lower() == str(a.get("material", "")).lower()), None)
            if not m:
                return uc_err(400, "unknown material")
            c = m["hot_c"]
        c = min(float(c), 350.0)
        uc_heat(c)
        uc_push()
        return {"ok": True, "target_c": c, "clamped": False}
    if method in ("k2core_unclog_stop", "k2core_unclog_cancel"):
        with UC_LOCK:
            if UC["op"]["state"] == "running":
                UC["gen"] += 1
                UC["op"].update(state="cancelled", error="stopped: " + method, prompt=None, fan_on=False)
                UC["fan"] = False
        uc_push()
        return {"stopping": True}
    if method == "k2core_unclog_answer":
        if a.get("answer") == "cancel":
            return uc_method("k2core_unclog_cancel", {})
        UC["answer"] = a.get("answer")
        return {"ok": True}
    if st == "printing":
        return uc_err(409, "not while printing")
    if running:
        return uc_err(409, "another heat-and-unclog operation is running: stop it first")
    if method == "k2core_unclog_jog":
        if uc_temp() < 170:
            return uc_err(409, "nozzle is %d C: heat to 170 C first (min_extrude_temp)" % uc_temp())
        mm, sp = float(a.get("mm", 10)), float(a.get("speed", 3))

        def body(step, sleep, prompt, heat_wait, fan):
            done = 0.0
            while done < mm:
                d = min(sp * 5, mm - done)
                sleep(d / sp / 4)          # 4x quicker than the real thing
                done += d
                step(a["action"], "%d of %d mm" % (done, mm), done / mm)
        uc_run("jog", a["action"], "", [a["action"]], body)
        return {"started": True, "mm": mm, "speed": sp, "segments": int((mm + sp * 5 - 0.01) // (sp * 5))}
    if method == "k2core_unclog_move":
        if st == "paused" and a.get("to") != "purge":
            return uc_err(409, "while paused only heat, extruder jogs and the purge chute are allowed")
        if UC["homed"] != "xyz":
            return uc_err(409, "the printer is not homed: home it first")
        uc_run("move", a.get("to"), "", [a.get("to")], lambda step, sleep, *r: sleep(1.5))
        return {"started": True, "to": a.get("to")}
    if st == "paused":
        return uc_err(409, "while paused only heat, extruder jogs and the purge chute are allowed")
    if method == "k2core_unclog_home":
        def body(step, sleep, *r):
            sleep(3)
            UC["homed"] = "xyz"
        uc_run("home", "home", "", ["home"], body)
        return {"started": True}
    if method == "k2core_unclog_routine":
        m = next((m for m in UC_MATS if m["name"].lower() == str(a.get("material", "PLA")).lower()), UC_MATS[0])
        if a.get("name") == "cold_pull" and not m["pull_c"]:
            return uc_err(400, "%s has no cold pull (it stretches): use pull out" % m["name"])
        if a.get("name") in ("purge", "cut") and UC["homed"] != "xyz":
            return uc_err(409, "the printer is not homed: home it first")
        steps, body = uc_routine(a.get("name"), m)
        uc_run("routine", a.get("name"), m["name"], steps, body)
        return {"started": True, "name": a.get("name"), "material": m["name"], "steps": steps}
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
    if job_state() == "printing":
        # the running job, costing half a cent a second so the home card's coins show up
        el = time.time() - (RESTARTED[0] or T0)
        fc, ec = 0.38 + el * 0.004, 0.05 + el * 0.001
        out.insert(0, {"id": "job999", "file": JOB, "title": "falcon vase", "status": "in_progress", "start": now - el,
                       "total_s": el, "print_s": el, "filament_mm": 0, "bed_c": 60, "nozzle_c": 220, "thumb": True, "exists": True,
                       "materials": [], "meter": {"secs": el, "bed_duty_s": 0, "hot_duty_s": 0},
                       "g": fc / SETTINGS["default_kg"] * 1000, "kwh": ec / SETTINGS["kwh_price"], "filament_cost": fc, "energy_cost": ec,
                       "cost": fc + ec, "measured_pct": 100})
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
            boxes = [{"id": 1, "name": "CFS 1", "type": 0, "state": 1, "temp": 27.5, "humidity": 31,
                      "slots": [{"id": i, "label": l, "vendor": "Falcon" if t else "", "type": t, "name": n, "color": c, "percent": pc,
                                 "selected": sel, "state": 1 if t else 0} for i, (l, t, n, c, pc, sel) in enumerate(SLOTS)]},
                     {"id": 0, "name": "EXT", "type": 1, "state": 1, "temp": 0, "humidity": 0,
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
            if not prof["cfs"]["ok"] and not b.get("force") and m.group(1) != "0":
                return self.reply(409, {"error": f"{prof['vendor']} {prof['name']} is not CFS-compatible: {prof['cfs']['reason']}", "cfs_incompatible": True})
            return self.reply(200, {"ok": True})
        self.reply(404, {"error": "not found"})


# ---- k2cam screen feed (the agreed interface: raw BGRA frames sized for the screen) ----
CAMF = {}
# timelapse frames: tools/samples/lapse/NN.jpg, a part growing on the bed (make_samples.py)
LAPSE = []
_ld = os.path.join(args.samples, "lapse") if args.samples else ""
if _ld and os.path.isdir(_ld):
    for _f in sorted(os.listdir(_ld)):
        if _f.endswith(".jpg"):
            LAPSE.append(open(os.path.join(_ld, _f), "rb").read())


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
        elif u.path == "/timelapse/frames":
            # one frame per layer so far, like k2cam; the frames are JPEGs in tools/samples/lapse
            n = min(len(LAPSE), int(40 / 0.2 * progress()))
            body = json.dumps({"active": job_state() == "printing", "name": "job", "frames": n, "missed": 0,
                               "width": 640, "height": 360}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        elif u.path.startswith("/timelapse/frame/"):
            m = re.match(r"/timelapse/frame/(\d+|latest)\.jpg$", u.path)
            n = min(len(LAPSE), int(40 / 0.2 * progress()))
            if not m or n == 0:
                self.send_error(404)
                return
            i = n - 1 if m.group(1) == "latest" else int(m.group(1))
            if i >= n:
                self.send_error(404)
                return
            b = LAPSE[i * len(LAPSE) // max(n, 1)] if n > len(LAPSE) else LAPSE[i]
            self.send_response(200)
            self.send_header("Content-Type", "image/jpeg")
            self.send_header("Content-Length", str(len(b)))
            self.send_header("X-Frame-Index", str(i))
            self.send_header("X-Frame-Count", str(n))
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
