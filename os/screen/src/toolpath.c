// Gcode toolpath parser and rasterizer. The parser is streaming (the file never sits in
// memory) and keeps only extrusion moves. Short consecutive moves are merged into one
// chord up to merge_len, which is below one screen pixel at the K2's bed size, so curves
// and arc-fitted paths stay cheap without visible change.
#include "toolpath.h"
#include <math.h>
#include <stdlib.h>
#include <string.h>
#include <ctype.h>
#include <strings.h>

#ifndef M_PI
#define M_PI 3.14159265358979323846
#endif

#define SEG_SOFT_CAP 1500000u   // above this the merge length grows
#define SEG_HARD_CAP 3000000u   // above this the rest of the file is skipped

struct gparse {
    toolpath_t *tp;
    char line[512];
    int ll;
    uint64_t off;             // offset of the current line's first byte
    uint64_t pos;
    bool abs_xyz, abs_e;
    double x, y, z, e;
    int tool, type;
    bool pend;
    float px0, py0, px1, py1;
    uint32_t poff;
    int ptool, ptype;
    float merge_len;
    bool layer_open;
    float layer_z;
    float bb[6], bball[6];
    bool bbset, bballset;
    int custom_type;
    char fil_colors[256], ext_colors[256];
};

gparse_t *tp_parse_begin(void)
{
    gparse_t *g = calloc(1, sizeof *g);
    toolpath_t *tp = calloc(1, sizeof *tp);
    if (!g || !tp) { free(g); free(tp); return NULL; }
    g->tp = tp;
    g->abs_xyz = g->abs_e = true;
    g->merge_len = 0.8f;
    g->custom_type = -1;
    strcpy(tp->type_name[0], "");
    tp->ntypes = 1;
    return g;
}

static int16_t q(double v)
{
    double s = v * 100.0;
    if (s > 32767) s = 32767;
    if (s < -32768) s = -32768;
    return (int16_t)lrint(s);
}

static void bb_add(float *bb, bool *set, float x, float y, float z)
{
    if (!*set) { bb[0] = bb[3] = x; bb[1] = bb[4] = y; bb[2] = bb[5] = z; *set = true; return; }
    if (x < bb[0]) bb[0] = x;
    if (y < bb[1]) bb[1] = y;
    if (z < bb[2]) bb[2] = z;
    if (x > bb[3]) bb[3] = x;
    if (y > bb[4]) bb[4] = y;
    if (z > bb[5]) bb[5] = z;
}

static void flush(gparse_t *g)
{
    if (!g->pend) return;
    g->pend = false;
    toolpath_t *tp = g->tp;
    if (tp->n >= SEG_HARD_CAP) { tp->truncated = true; return; }
    if (tp->n == tp->cap) {
        uint32_t nc = tp->cap ? tp->cap * 2 : 65536;
        seg_t *ns = realloc(tp->seg, (size_t)nc * sizeof *ns);
        if (!ns) { tp->truncated = true; return; }
        tp->seg = ns;
        tp->cap = nc;
    }
    seg_t *s = &tp->seg[tp->n++];
    s->x0 = q(g->px0); s->y0 = q(g->py0); s->x1 = q(g->px1); s->y1 = q(g->py1);
    s->layer = (uint16_t)(tp->nl ? tp->nl - 1 : 0);
    s->tool = (uint8_t)g->ptool;
    s->type = (uint8_t)g->ptype;
    s->off = g->poff;
    if (tp->n > SEG_SOFT_CAP && g->merge_len < 3.0f && tp->n % 250000 == 0) g->merge_len *= 1.5f;
}

static void new_layer(gparse_t *g, float z)
{
    toolpath_t *tp = g->tp;
    flush(g);
    if (tp->nl >= 65535) return;
    if (tp->nl == tp->lcap) {
        uint32_t nc = tp->lcap ? tp->lcap * 2 : 1024;
        float *nz = realloc(tp->lz, nc * sizeof *nz);
        if (nz) tp->lz = nz;
        uint32_t *ns = realloc(tp->lstart, nc * sizeof *ns);
        if (ns) tp->lstart = ns;
        if (!nz || !ns) return;
        tp->lcap = nc;
    }
    tp->lz[tp->nl] = z;
    tp->lstart[tp->nl] = tp->n;
    tp->nl++;
    g->layer_open = true;
    g->layer_z = z;
}

static void extrude(gparse_t *g, double x0, double y0, double x1, double y1, double z)
{
    // a new layer starts when extrusion happens at a different height (vase mode climbs
    // continuously, so small rises are folded into the current layer)
    if (!g->layer_open || fabs(z - g->layer_z) > 0.04) new_layer(g, (float)z);
    float fx0 = (float)x0, fy0 = (float)y0, fx1 = (float)x1, fy1 = (float)y1;
    bool custom = g->type == g->custom_type;
    bb_add(g->bball, &g->bballset, fx1, fy1, (float)z);
    bb_add(g->bball, &g->bballset, fx0, fy0, (float)z);
    if (!custom) {
        bb_add(g->bb, &g->bbset, fx1, fy1, (float)z);
        bb_add(g->bb, &g->bbset, fx0, fy0, (float)z);
    }
    if (g->pend && g->ptool == g->tool && g->ptype == g->type &&
        fabsf(g->px1 - fx0) < 0.001f && fabsf(g->py1 - fy0) < 0.001f &&
        hypotf(fx1 - g->px0, fy1 - g->py0) <= g->merge_len) {
        g->px1 = fx1; g->py1 = fy1;
        g->poff = (uint32_t)g->off;
        return;
    }
    flush(g);
    g->pend = true;
    g->px0 = fx0; g->py0 = fy0; g->px1 = fx1; g->py1 = fy1;
    g->poff = (uint32_t)g->off;
    g->ptool = g->tool; g->ptype = g->type;
}

static int type_index(gparse_t *g, const char *name)
{
    toolpath_t *tp = g->tp;
    for (int i = 1; i < tp->ntypes; i++)
        if (!strcmp(tp->type_name[i], name)) return i;
    if (tp->ntypes >= TP_MAX_TYPES) return 0;
    strncpy(tp->type_name[tp->ntypes], name, sizeof tp->type_name[0] - 1);
    if (!strcasecmp(name, "Custom")) g->custom_type = tp->ntypes;
    return tp->ntypes++;
}

static const char *after_eq(const char *s)
{
    const char *e = strchr(s, '=');
    if (!e) e = strchr(s, ':');
    if (!e) return NULL;
    e++;
    while (*e == ' ') e++;
    return e;
}

// "1d 2h 3m 4s" style slicer times
static float parse_time(const char *s)
{
    float t = 0;
    while (*s) {
        char *end;
        double v = strtod(s, &end);
        if (end == s) { s++; continue; }
        while (*end == ' ') end++;
        switch (*end) {
        case 'd': t += (float)v * 86400; break;
        case 'h': t += (float)v * 3600; break;
        case 'm': t += (float)v * 60; break;
        case 's': t += (float)v; break;
        default: break;
        }
        s = *end ? end + 1 : end;
    }
    return t;
}

static void comment(gparse_t *g, const char *c)
{
    while (*c == ';' || *c == ' ') c++;
    if (!strncmp(c, "TYPE:", 5)) { g->type = type_index(g, c + 5); return; }
    if (!strncmp(c, "FEATURE:", 8)) { g->type = type_index(g, c + 8); return; }
    const char *v;
    if (!strncmp(c, "filament_colour", 15) && c[15] != '_' && (v = after_eq(c)))
        strncpy(g->fil_colors, v, sizeof g->fil_colors - 1);
    else if (!strncmp(c, "extruder_colour", 15) && (v = after_eq(c)))
        strncpy(g->ext_colors, v, sizeof g->ext_colors - 1);
    else if (!strncmp(c, "estimated printing time", 23) && (v = after_eq(c)))
        g->tp->est_s = parse_time(v);
}

// Reads the number after a parameter letter; returns false when the letter is absent.
static bool param(const char *s, char letter, double *out)
{
    for (const char *p = s; *p && *p != ';'; p++) {
        if ((*p == letter || *p == (letter | 32)) && (p == s || p[-1] == ' ' || p[-1] == '\t')) {
            char *end;
            double v = strtod(p + 1, &end);
            if (end == p + 1) return false;
            *out = v;
            return true;
        }
    }
    return false;
}

static void arc(gparse_t *g, const char *args, bool ccw, double tx, double ty, double tz, bool ext)
{
    double i = 0, j = 0;
    param(args, 'I', &i);
    param(args, 'J', &j);
    double cx = g->x + i, cy = g->y + j;
    double r = hypot(i, j);
    double a0 = atan2(g->y - cy, g->x - cx), a1 = atan2(ty - cy, tx - cx);
    double sweep = a1 - a0;
    if (ccw && sweep <= 0) sweep += 2 * M_PI;
    if (!ccw && sweep >= 0) sweep -= 2 * M_PI;
    int n = (int)(fabs(sweep) * r / 1.0) + 1;
    if (n > 256) n = 256;
    double px = g->x, py = g->y;
    for (int k = 1; k <= n; k++) {
        double a = a0 + sweep * k / n;
        double nx = k == n ? tx : cx + r * cos(a), ny = k == n ? ty : cy + r * sin(a);
        if (ext) extrude(g, px, py, nx, ny, tz);
        px = nx; py = ny;
    }
}

static void command(gparse_t *g, const char *s)
{
    while (*s == ' ' || *s == '\t') s++;
    char c = (char)toupper((unsigned char)s[0]);
    if (c == 'T' && isdigit((unsigned char)s[1])) {
        int t = atoi(s + 1);
        g->tool = t >= 0 && t < TP_MAX_TOOLS ? t : 0;
        return;
    }
    if (c != 'G' && c != 'M') return;
    char *end;
    long code = strtol(s + 1, &end, 10);
    if (end == s + 1) return;
    const char *args = end;
    if (c == 'M') {
        if (code == 82) g->abs_e = true;
        else if (code == 83) g->abs_e = false;
        return;
    }
    if (code == 90) { g->abs_xyz = true; g->abs_e = true; return; }
    if (code == 91) { g->abs_xyz = false; g->abs_e = false; return; }
    if (code == 92) {
        double v;
        if (param(args, 'E', &v)) g->e = v;
        if (param(args, 'X', &v)) g->x = v;
        if (param(args, 'Y', &v)) g->y = v;
        if (param(args, 'Z', &v)) g->z = v;
        return;
    }
    if (code < 0 || code > 3) return;
    double x = g->x, y = g->y, z = g->z, v;
    if (param(args, 'X', &v)) x = g->abs_xyz ? v : g->x + v;
    if (param(args, 'Y', &v)) y = g->abs_xyz ? v : g->y + v;
    if (param(args, 'Z', &v)) z = g->abs_xyz ? v : g->z + v;
    double de = 0;
    if (param(args, 'E', &v)) {
        de = g->abs_e ? v - g->e : v;
        g->e = g->abs_e ? v : g->e + v;
    }
    bool moves_xy = fabs(x - g->x) > 1e-4 || fabs(y - g->y) > 1e-4;
    bool ext = de > 1e-6 && code != 0;
    if (code >= 2) arc(g, args, code == 3, x, y, z, ext);
    else if (ext && moves_xy) extrude(g, g->x, g->y, x, y, z);
    g->x = x; g->y = y; g->z = z;
}

static void line(gparse_t *g, char *s)
{
    while (*s == ' ' || *s == '\t') s++;
    if (*s == ';') { comment(g, s); return; }
    if (!*s) return;
    command(g, s);
}

void tp_parse_feed(gparse_t *g, const char *buf, uint32_t n)
{
    for (uint32_t i = 0; i < n; i++) {
        char ch = buf[i];
        g->pos++;
        if (ch == '\n') {
            g->line[g->ll] = 0;
            if (g->ll && g->line[g->ll - 1] == '\r') g->line[g->ll - 1] = 0;
            if (!g->tp->truncated) line(g, g->line);
            else if (g->line[0] == ';') comment(g, g->line);
            g->ll = 0;
            g->off = g->pos;
        } else if (g->ll < (int)sizeof g->line - 1) {
            g->line[g->ll++] = ch;
        }
    }
}

static int parse_colors(const char *list, uint32_t *out, int max)
{
    int n = 0;
    const char *p = list;
    while (*p && n < max) {
        while (*p == ' ' || *p == ';' || *p == ',') p++;
        if (*p != '#') break;
        unsigned v = 0;
        int k = 0;
        p++;
        while (isxdigit((unsigned char)*p) && k < 8) { v = v * 16 + (unsigned)(isdigit((unsigned char)*p) ? *p - '0' : (tolower((unsigned char)*p) - 'a' + 10)); p++; k++; }
        if (k == 8) v >>= 8;                 // #RRGGBBAA
        out[n++] = v & 0xffffff;
        while (*p && *p != ';' && *p != ',') p++;
    }
    return n;
}

toolpath_t *tp_parse_end(gparse_t *g)
{
    if (!g) return NULL;
    if (g->ll) { g->line[g->ll] = 0; line(g, g->line); }
    flush(g);
    toolpath_t *tp = g->tp;
    tp->bytes = g->pos;
    if (g->bbset) memcpy(tp->bbox, g->bb, sizeof tp->bbox);
    else if (g->bballset) memcpy(tp->bbox, g->bball, sizeof tp->bbox);
    tp->ngcode_color = parse_colors(g->fil_colors, tp->gcode_color, TP_MAX_TOOLS);
    if (!tp->ngcode_color) tp->ngcode_color = parse_colors(g->ext_colors, tp->gcode_color, TP_MAX_TOOLS);
    memcpy(tp->tool_color, tp->gcode_color, sizeof tp->tool_color);
    tp->ntool_color = tp->ngcode_color;
    free(g);
    return tp;
}

void tp_free(toolpath_t *tp)
{
    if (!tp) return;
    free(tp->seg);
    free(tp->lz);
    free(tp->lstart);
    free(tp);
}

uint32_t tp_index_at(const toolpath_t *tp, uint32_t file_pos)
{
    uint32_t lo = 0, hi = tp->n;
    while (lo < hi) {
        uint32_t m = (lo + hi) / 2;
        if (tp->seg[m].off < file_pos) lo = m + 1;
        else hi = m;
    }
    return lo;
}

int tp_layer_of(const toolpath_t *tp, uint32_t i)
{
    if (!tp->n) return 0;
    if (i >= tp->n) i = tp->n - 1;
    return tp->seg[i].layer;
}

// ---- rasterizer ----
// Isometric at azimuth az: the bed turned by az, seen from 30 degrees up. At 45 degrees
// this is the classic iso view from the front-left corner (+X right and up, +Y left and up).
static const float K1 = 1.2247449f, K2 = 0.7071068f;   // sqrt2*cos30, sqrt2*sin30

static void set_az(view_t *v)
{
    float a = v->az * (float)M_PI / 180.0f;
    v->ca = cosf(a);
    v->sa = sinf(a);
}

void view_project(const view_t *v, float x, float y, float z, float *sx, float *sy)
{
    float px, py;
    if (v->top) { px = x - v->cx; py = v->cy - y; }
    else {
        float dx = x - v->cx, dy = y - v->cy;
        px = (dx * v->ca - dy * v->sa) * K1;
        py = -(dx * v->sa + dy * v->ca) * K2 - (z - v->z0);
    }
    *sx = v->ox + v->k * px;
    *sy = v->oy + v->k * py;
}

void view_fit_orbit(view_t *v, const toolpath_t *tp)
{
    float b[6] = { 0, 0, 0, 262, 262, 10 };
    if (tp && tp->n) memcpy(b, tp->bbox, sizeof b);
    set_az(v);
    v->top = 0;
    v->cx = (b[0] + b[3]) / 2;
    v->cy = (b[1] + b[4]) / 2;
    v->z0 = b[2];
    float r = hypotf(b[3] - b[0], b[4] - b[1]) / 2 + 10, hz = b[5] - b[2];
    const float pad = 14;
    float kx = (v->w - 2 * pad) / (2 * r * K1), ky = (v->h - 2 * pad) / (2 * r * K2 + hz);
    v->k = fminf(kx, ky);
    v->ox = v->w / 2.0f;
    // vertical extent runs from -(r*K2 + hz) to +r*K2
    v->oy = v->h / 2.0f - v->k * (-(r * K2 + hz) + r * K2) / 2;
}

void view_fit(view_t *v, const toolpath_t *tp)
{
    float b[6] = { 0, 0, 0, 262, 262, 10 };
    if (tp && tp->n) memcpy(b, tp->bbox, sizeof b);
    // the grid under the model reaches 10 mm past it; fit that too
    b[0] -= 10; b[1] -= 10; b[3] += 10; b[4] += 10;
    set_az(v);
    v->cx = (b[0] + b[3]) / 2;
    v->cy = (b[1] + b[4]) / 2;
    v->z0 = b[2];
    v->k = 1; v->ox = 0; v->oy = 0;
    float mnx = 1e9f, mny = 1e9f, mxx = -1e9f, mxy = -1e9f;
    for (int i = 0; i < 8; i++) {
        float px, py;
        view_project(v, b[i & 1 ? 3 : 0], b[i & 2 ? 4 : 1], b[i & 4 ? 5 : 2], &px, &py);
        if (px < mnx) mnx = px;
        if (px > mxx) mxx = px;
        if (py < mny) mny = py;
        if (py > mxy) mxy = py;
    }
    const float pad = 14;
    float kx = (v->w - 2 * pad) / fmaxf(1, mxx - mnx), ky = (v->h - 2 * pad) / fmaxf(1, mxy - mny);
    v->k = fminf(kx, ky);
    v->ox = v->w / 2.0f - v->k * (mnx + mxx) / 2;
    v->oy = v->h / 2.0f - v->k * (mny + mxy) / 2;
}

#define BG 0xff03050au

void view_clear(view_t *v)
{
    for (int i = 0; i < v->w * v->h; i++) v->px[i] = BG;
}

static inline void plot(view_t *v, int x, int y, uint32_t c, int a)
{
    if ((unsigned)x >= (unsigned)v->w || (unsigned)y >= (unsigned)v->h || a <= 0) return;
    uint32_t *d = &v->px[y * v->w + x];
    if (a >= 256) { *d = c | 0xff000000u; return; }
    uint32_t s = *d;
    uint32_t rb = (((c & 0xff00ffu) * (uint32_t)a + (s & 0xff00ffu) * (uint32_t)(256 - a)) >> 8) & 0xff00ffu;
    uint32_t gg = (((c & 0x00ff00u) * (uint32_t)a + (s & 0x00ff00u) * (uint32_t)(256 - a)) >> 8) & 0x00ff00u;
    *d = 0xff000000u | rb | gg;
}

// Xiaolin Wu antialiased line, alpha 0..256 scaled by coverage
static void wu(view_t *v, float x0, float y0, float x1, float y1, uint32_t c, int alpha)
{
    bool steep = fabsf(y1 - y0) > fabsf(x1 - x0);
    if (steep) { float t = x0; x0 = y0; y0 = t; t = x1; x1 = y1; y1 = t; }
    if (x0 > x1) { float t = x0; x0 = x1; x1 = t; t = y0; y0 = y1; y1 = t; }
    float dx = x1 - x0, dy = y1 - y0;
    float grad = dx < 0.001f ? 1 : dy / dx;
    int xs = (int)floorf(x0 + 0.5f), xe = (int)floorf(x1 + 0.5f);
    float y = y0 + grad * (xs - x0);
    if (xe - xs > 4000) return;
    for (int x = xs; x <= xe; x++) {
        int yi = (int)floorf(y);
        float f = y - yi;
        int a1 = (int)(alpha * (1 - f)), a2 = (int)(alpha * f);
        if (steep) { plot(v, yi, x, c, a1); plot(v, yi + 1, x, c, a2); }
        else { plot(v, x, yi, c, a1); plot(v, x, yi + 1, c, a2); }
        y += grad;
    }
}

static const uint32_t TOOL_FALLBACK[8] = { 0x3ddc84, 0x2b8cff, 0xffb000, 0xff4d6d, 0xb56cff, 0x3dd6ff, 0xffffff, 0x8d98aa };

static uint32_t scale_rgb(uint32_t c, float s)
{
    int r = (int)(((c >> 16) & 255) * s), g = (int)(((c >> 8) & 255) * s), b = (int)((c & 255) * s);
    if (r > 255) r = 255;
    if (g > 255) g = 255;
    if (b > 255) b = 255;
    return (uint32_t)(r << 16 | g << 8 | b);
}

void view_grid(view_t *v, const toolpath_t *tp)
{
    if (!tp || !tp->n) return;
    float x0 = floorf((tp->bbox[0] - 10) / 10) * 10, x1 = ceilf((tp->bbox[3] + 10) / 10) * 10;
    float y0 = floorf((tp->bbox[1] - 10) / 10) * 10, y1 = ceilf((tp->bbox[4] + 10) / 10) * 10;
    float z = tp->bbox[2];
    float ax, ay, bx, by;
    for (float x = x0; x <= x1 + 0.01f; x += 10) {
        view_project(v, x, y0, z, &ax, &ay);
        view_project(v, x, y1, z, &bx, &by);
        wu(v, ax, ay, bx, by, 0x22d3ee, (x == x0 || x >= x1 - 0.01f) ? 110 : 34);
    }
    for (float y = y0; y <= y1 + 0.01f; y += 10) {
        view_project(v, x0, y, z, &ax, &ay);
        view_project(v, x1, y, z, &bx, &by);
        wu(v, ax, ay, bx, by, 0x22d3ee, (y == y0 || y >= y1 - 0.01f) ? 110 : 34);
    }
}

// Line shading after k2ctl's ModelCard: brightness follows how a line's side faces a fixed
// light, a mild height ramp adds depth, infill sits darker than walls.
void view_draw(view_t *v, const toolpath_t *tp, uint32_t from, uint32_t to, uint32_t printed)
{
    view_draw_ex(v, tp, from, to, printed, 1, false);
}

bool view_seg_box(const view_t *v, const toolpath_t *tp, uint32_t from, uint32_t to, int *x1, int *y1, int *x2, int *y2)
{
    if (!tp || to > tp->n) to = tp ? tp->n : 0;
    float mnx = 1e9f, mny = 1e9f, mxx = -1e9f, mxy = -1e9f;
    for (uint32_t i = from; i < to; i++) {
        const seg_t *s = &tp->seg[i];
        float z = s->layer < tp->nl ? tp->lz[s->layer] : 0, ax, ay, bx, by;
        view_project(v, s->x0 * 0.01f, s->y0 * 0.01f, z, &ax, &ay);
        view_project(v, s->x1 * 0.01f, s->y1 * 0.01f, z, &bx, &by);
        mnx = fminf(mnx, fminf(ax, bx)); mxx = fmaxf(mxx, fmaxf(ax, bx));
        mny = fminf(mny, fminf(ay, by)); mxy = fmaxf(mxy, fmaxf(ay, by));
    }
    if (mnx > mxx) return false;
    *x1 = (int)fmaxf(0, floorf(mnx) - 2); *y1 = (int)fmaxf(0, floorf(mny) - 2);
    *x2 = (int)fminf((float)v->w - 1, ceilf(mxx) + 2); *y2 = (int)fminf((float)v->h - 1, ceilf(mxy) + 2);
    return *x1 <= *x2 && *y1 <= *y2;
}

void view_draw_ex(view_t *v, const toolpath_t *tp, uint32_t from, uint32_t to, uint32_t printed, uint32_t stride, bool hot)
{
    if (!tp || !tp->n) return;
    if (stride < 1) stride = 1;
    if (to > tp->n) to = tp->n;
    const float LX = 0.62f, LY = 0.30f;
    float z0 = tp->bbox[2], zr = fmaxf(1, tp->bbox[5] - z0);
    float lw_shade[TP_MAX_TYPES];
    for (int i = 0; i < TP_MAX_TYPES; i++) {
        const char *n = i < tp->ntypes ? tp->type_name[i] : "";
        lw_shade[i] = (strstr(n, "nfill") || strstr(n, "INFILL")) ? 0.72f : 1.0f;
    }
    for (uint32_t i = from; i < to; i += stride) {
        const seg_t *s = &tp->seg[i];
        float ax = s->x0 * 0.01f, ay = s->y0 * 0.01f, bx = s->x1 * 0.01f, by = s->y1 * 0.01f;
        float z = s->layer < tp->nl ? tp->lz[s->layer] : 0;
        float dx = bx - ax, dy = by - ay, len = hypotf(dx, dy);
        if (len < 1e-6f) continue;
        dx /= len; dy /= len;
        float facing = fabsf(-dy * LX + dx * LY) * 0.75f;
        float shade = (0.45f + 0.55f * facing) * (0.82f + 0.18f * (z - z0) / zr);
        float sx0, sy0, sx1, sy1;
        view_project(v, ax, ay, z, &sx0, &sy0);
        view_project(v, bx, by, z, &sx1, &sy1);
        if (hot) {
            // fresh extrusion: the filament color pushed halfway to white
            uint32_t base = s->tool < tp->ntool_color ? tp->tool_color[s->tool] : TOOL_FALLBACK[s->tool & 7];
            uint32_t c = scale_rgb(base, 1.25f);
            uint32_t r = ((c >> 16 & 255) + 255) / 2, g = ((c >> 8 & 255) + 255) / 2, b = ((c & 255) + 255) / 2;
            wu(v, sx0, sy0, sx1, sy1, r << 16 | g << 8 | b, 256);
        } else if (i < printed) {
            uint32_t base = s->tool < tp->ntool_color ? tp->tool_color[s->tool] : TOOL_FALLBACK[s->tool & 7];
            wu(v, sx0, sy0, sx1, sy1, scale_rgb(base, shade * lw_shade[s->type < TP_MAX_TYPES ? s->type : 0] * 1.1f), 256);
        } else {
            wu(v, sx0, sy0, sx1, sy1, scale_rgb(0x34465f, shade), 120);
        }
    }
}
