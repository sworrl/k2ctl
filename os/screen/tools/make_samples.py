#!/usr/bin/env python3
"""Writes a few sliced-looking gcode files for the desktop screenshots: a two-color
twisted vase, a gear and a bracket. Headers follow OrcaSlicer's comment style (thumbnail
block, estimated time, filament used, filament_colour) so k2screen and the fake k2ctl
read them the same way they read real files. Standard library only."""
import base64, math, os, struct, sys, zlib

OUT = sys.argv[1] if len(sys.argv) > 1 else "tools/samples"
LH = 0.2


def png(w, h, rgba):
    def chunk(t, d):
        return struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d) & 0xFFFFFFFF)
    raw = b"".join(b"\x00" + bytes(rgba[y * w * 4:(y + 1) * w * 4]) for y in range(h))
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(raw, 9)) + chunk(b"IEND", b""))


def thumb(segs, colors, size):
    """Iso view of the segments, slicer-thumbnail style (transparent background)."""
    buf = bytearray(size * size * 4)
    xs = [p for s in segs for p in (s[0], s[2])]
    ys = [p for s in segs for p in (s[1], s[3])]
    zs = [s[4] for s in segs]
    cx, cy = (min(xs) + max(xs)) / 2, (min(ys) + max(ys)) / 2
    z0 = min(zs)
    c30, s30 = math.cos(math.pi / 6), 0.5

    def proj(x, y, z):
        return ((x - cx) - (y - cy)) * c30, -((x - cx) + (y - cy)) * s30 - (z - z0)
    pts = [proj(x, y, z) for x in (min(xs), max(xs)) for y in (min(ys), max(ys)) for z in (z0, max(zs))]
    mnx, mxx = min(p[0] for p in pts), max(p[0] for p in pts)
    mny, mxy = min(p[1] for p in pts), max(p[1] for p in pts)
    k = (size - 16) / max(mxx - mnx, mxy - mny)
    ox, oy = size / 2 - k * (mnx + mxx) / 2, size / 2 - k * (mny + mxy) / 2
    zr = max(zs) - z0 or 1
    for (x0, y0, x1, y1, z, tool) in segs:
        r, g, b = colors[tool]
        dx, dy = x1 - x0, y1 - y0
        ln = math.hypot(dx, dy) or 1
        shade = (0.45 + 0.55 * abs(-dy / ln * 0.62 + dx / ln * 0.30) * 0.75) * (0.8 + 0.2 * (z - z0) / zr) * 1.15
        col = (min(255, int(r * shade)), min(255, int(g * shade)), min(255, int(b * shade)))
        ax, ay = proj(x0, y0, z)
        bx, by = proj(x1, y1, z)
        ax, ay, bx, by = ox + k * ax, oy + k * ay, ox + k * bx, oy + k * by
        n = int(max(abs(bx - ax), abs(by - ay))) + 1
        for i in range(n + 1):
            px, py = int(ax + (bx - ax) * i / n), int(ay + (by - ay) * i / n)
            if 0 <= px < size and 0 <= py < size:
                o = (py * size + px) * 4
                buf[o:o + 4] = bytes((*col, 255))
    return png(size, size, buf)


def ring(cx, cy, pts):
    return [(cx + x, cy + y) for x, y in pts] + [(cx + pts[0][0], cy + pts[0][1])]


def offset_poly(pts, d):
    """Shrinks a convex-ish closed outline toward its centroid by d mm (good enough here)."""
    mx = sum(p[0] for p in pts) / len(pts)
    my = sum(p[1] for p in pts) / len(pts)
    out = []
    for x, y in pts:
        r = math.hypot(x - mx, y - my) or 1
        out.append((mx + (x - mx) * (r - d) / r, my + (y - my) * (r - d) / r))
    return out


def infill(pts, spacing, angle):
    """Zig-zag lines clipped to a polygon (scanline), rotated by angle."""
    ca, sa = math.cos(angle), math.sin(angle)
    rot = [(x * ca + y * sa, -x * sa + y * ca) for x, y in pts]
    ymin, ymax = min(p[1] for p in rot), max(p[1] for p in rot)
    lines = []
    y = ymin + spacing / 2
    flip = False
    while y < ymax:
        xs = []
        for i in range(len(rot) - 1):
            (x1, y1), (x2, y2) = rot[i], rot[i + 1]
            if (y1 <= y < y2) or (y2 <= y < y1):
                xs.append(x1 + (y - y1) * (x2 - x1) / (y2 - y1))
        xs.sort()
        for i in range(0, len(xs) - 1, 2):
            a, b = (xs[i], xs[i + 1]) if not flip else (xs[i + 1], xs[i])
            lines.append(((a * ca - y * sa, a * sa + y * ca), (b * ca - y * sa, b * sa + y * ca)))
        flip = not flip
        y += spacing
    return lines


class Writer:
    def __init__(self):
        self.lines, self.segs = [], []
        self.x = self.y = self.z = 0.0
        self.e = 0.0
        self.tool = 0
        self.mm = [0.0, 0.0]

    def g(self, s):
        self.lines.append(s)

    def travel(self, x, y):
        self.g(f"G1 X{x:.3f} Y{y:.3f} F18000")
        self.x, self.y = x, y

    def extrude(self, x, y, w=0.45):
        d = math.hypot(x - self.x, y - self.y)
        e = d * w * LH / (math.pi * 0.875 ** 2)
        self.e += e
        self.mm[self.tool] += e
        self.g(f"G1 X{x:.3f} Y{y:.3f} E{e:.5f} F6000")
        self.segs.append((self.x, self.y, x, y, self.z, self.tool))
        self.x, self.y = x, y

    def path(self, pts):
        self.travel(*pts[0])
        for p in pts[1:]:
            self.extrude(*p)


def outline_vase(z, cx, cy):
    t = z / 40 * math.radians(60)
    r = 22 + 4 * math.sin(z / 40 * math.pi)
    pts = []
    for i in range(72):
        a = i / 72 * 2 * math.pi
        # rounded hexagon: radius pulled in between the corners
        rr = r * (0.9 + 0.1 * math.cos(6 * a))
        pts.append((rr * math.cos(a + t), rr * math.sin(a + t)))
    return ring(cx, cy, pts)


def outline_gear(z, cx, cy):
    pts = []
    n = 14
    for i in range(n * 8):
        a = i / (n * 8) * 2 * math.pi
        ph = (i % 8)
        r = 24 if 2 <= ph <= 5 else 20
        pts.append((r * math.cos(a), r * math.sin(a)))
    return ring(cx, cy, pts)


def outline_bracket(z, cx, cy):
    if z < 6:
        pts = [(-40, -12), (40, -12), (40, 12), (-40, 12)]
    else:
        pts = [(-40, -12), (-30, -12), (-30, 12), (-40, 12)]
    return ring(cx, cy, pts)


def build(name, outline, height, colors, bands, est, slicer="OrcaSlicer 2.2.0"):
    w = Writer()
    cx = cy = 131
    nl = int(height / LH)
    # purge line at the bed's front edge, as the K2's start gcode does
    w.g("; start of print")
    w.g("G90\nM83\nG92 E0")
    w.g(";TYPE:Custom")
    w.z = LH
    w.g(f"G1 Z{LH:.2f} F600")
    w.travel(20, 5)
    w.extrude(120, 5)
    for L in range(nl):
        z = round((L + 1) * LH, 3)
        w.z = z
        w.g(";LAYER_CHANGE")
        w.g(f";Z:{z}")
        w.g(f"G1 Z{z:.3f} F600")
        w.g(f"SET_PRINT_STATS_INFO CURRENT_LAYER={L + 1}")
        tool = 1 if any(a <= L < b for a, b in bands) else 0
        if tool != w.tool:
            w.g(f"T{tool}")
            w.tool = tool
        out = outline(z, cx, cy)
        w.g(";TYPE:Outer wall")
        w.path(out)
        w.g(";TYPE:Inner wall")
        w.path(ring(0, 0, offset_poly(out[:-1], 0.45)))
        inner = offset_poly(out[:-1], 0.9)
        solid = L < 3 or L >= nl - 3
        w.g(";TYPE:" + ("Internal solid infill" if solid else "Sparse infill"))
        for a, b in infill(inner + [inner[0]], 0.45 if solid else 3.5, math.radians(45 if L % 2 else -45)):
            w.travel(*a)
            w.extrude(*b)
    g = [m * 2.98 / 1000 * 1.24 for m in w.mm]   # 1.75 mm filament: 2.405 mm^2 * 1.24 g/cm3
    head = [
        "; HEADER_BLOCK_START",
        f"; generated by {slicer} on 2026-10-14 at 10:12:00",
        f"; total layer number: {nl}",
        f"; estimated printing time (normal mode) = {est}",
        "; HEADER_BLOCK_END",
        "",
    ]
    rgb = [tuple(int(c[i:i + 2], 16) for i in (1, 3, 5)) for c in colors]
    for size in (300, 96):
        b64 = base64.b64encode(thumb(w.segs[1:], rgb, size)).decode()
        head.append("; THUMBNAIL_BLOCK_START")
        head.append(f"; thumbnail begin {size}x{size} {len(b64)}")
        head += ["; " + b64[i:i + 78] for i in range(0, len(b64), 78)]
        head += ["; thumbnail end", "; THUMBNAIL_BLOCK_END", ""]
    used = [i for i in range(2) if w.mm[i] > 0]
    tail = [
        "; end of print", "M104 S0", "M140 S0",
        "; filament used [mm] = " + ", ".join(f"{w.mm[i]:.2f}" for i in used),
        "; filament used [g] = " + ", ".join(f"{g[i]:.2f}" for i in used),
        "; total filament used [g] = " + f"{sum(g):.2f}",
        "; CONFIG_BLOCK_START",
        "; filament_colour = " + ";".join(colors),
        "; filament_type = PLA;PLA",
        "; filament_settings_id = \"Falcon PLA Cyan\";\"Falcon PLA Ember\"",
        "; filament_density = 1.24;1.24",
        "; filament_cost = 20;24",
        "; nozzle_temperature = 220,220",
        "; hot_plate_temp = 60,60",
        "; curr_bed_type = Textured PEI Plate",
        "; textured_plate_temp = 60,60",
        f"; layer_height = {LH}",
        "; CONFIG_BLOCK_END",
    ]
    os.makedirs(os.path.join(OUT, ".thumbs"), exist_ok=True)
    with open(os.path.join(OUT, name + ".gcode"), "w") as f:
        f.write("\n".join(head + w.lines + tail) + "\n")
    with open(os.path.join(OUT, ".thumbs", f"{name}-300x300.png"), "wb") as f:
        f.write(thumb(w.segs[1:], rgb, 300))
    with open(os.path.join(OUT, ".thumbs", f"{name}-96x96.png"), "wb") as f:
        f.write(thumb(w.segs[1:], rgb, 96))
    print(f"{name}: {len(w.segs)} segments, {nl} layers, {sum(g):.1f} g")


if __name__ == "__main__":
    if os.path.exists(os.path.join(OUT, "case base round compact port_PLA_1h29m32s.gcode")):
        sys.exit(0)
    build("falcon_vase", outline_vase, 40, ["#22D3EE", "#FF7A3D"], [(70, 90), (150, 160)], "2h 14m 5s")
    build("gear_14t", outline_gear, 8, ["#B56CFF", "#FFFFFF"], [], "38m 12s")
    build("cable_bracket", outline_bracket, 30, ["#3DDC84", "#FFFFFF"], [], "1h 3m 40s")
    # a Creality Print file: Moonraker has no metadata for these (the fake answers 404),
    # so k2screen reads the header itself; the long name tests the one-line clipping
    build("creality_print_long_file_name_for_the_hinge_bracket_v3_PLA_0.2mm_2h", outline_gear, 12,
          ["#FFB000", "#FFFFFF"], [], "52m 30s", slicer="Creality Print V6.1.0")
    # a long name with spaces: two lines in the file list, then an ellipsis
    build("case base round compact port_PLA_1h29m32s", outline_bracket, 18, ["#FF4D6D", "#FFFFFF"], [], "1h 29m 32s")
