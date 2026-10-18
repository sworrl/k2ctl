// Attract view: the model area's idle default. Four slides cycle on their own with a fade and
// a pulsing status dot, and they show live printer data (filament bays, temperatures, clock,
// health), not the last model printed. Shown whenever no print is running.
#include "ui.h"
#include "fx.h"
#include <math.h>
#include <stdio.h>
#include <string.h>
#include <time.h>

#define SLIDE_MS 9000
#define N_SLIDES 4
#define N_BAYS 8
#define HEAD_H 34

enum { SL_FILAMENT, SL_PRINTER, SL_CLOCK, SL_HEALTH };
static const char *SLIDE_TITLE[N_SLIDES] = { "FILAMENT", "PRINTER", "CLOCK", "HEALTH" };

static lv_obj_t *root, *slides[N_SLIDES], *head, *pulse, *pips[N_SLIDES];
static int cur = -1;
static uint32_t since;

// filament slide: one tile per CFS slot (up to N_BAYS)
static lv_obj_t *bay_tile[N_BAYS], *bay_swatch[N_BAYS], *bay_type[N_BAYS], *bay_name[N_BAYS],
    *bay_pct[N_BAYS], *bay_fill[N_BAYS], *bay_label[N_BAYS];
static int bay_w;   // width of the bar that the fill is drawn against

// printer slide
static lv_obj_t *t_val[3], *t_tgt[3], *t_klip, *t_light;

// clock slide: the digits are drawn twice, 2 px apart, for a bold look (LVGL ships no bold face)
static lv_obj_t *clk_hm, *clk_hm_b, *clk_date, *clk_sub;
static int clk_sec = -1;

// health slide
static lv_obj_t *h_faults, *h_fans, *h_ver;

static lv_obj_t *box_at(lv_obj_t *p, int x, int y, int w, int h)
{
    lv_obj_t *o = mk_box(p);
    lv_obj_set_pos(o, x, y);
    lv_obj_set_size(o, w, h);
    return o;
}

static lv_obj_t *text_at(lv_obj_t *p, const lv_font_t *f, uint32_t c, int x, int y, const char *s)
{
    lv_obj_t *l = mk_label(p, f, c, s);
    lv_obj_set_pos(l, x, y);
    return l;
}

static void fill_color(lv_obj_t *o, uint32_t c)
{
    lv_obj_set_style_bg_opa(o, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(o, lv_color_hex(c), 0);
}

static void build_filament(lv_obj_t *s, int w, int h)
{
    int cols = 4, rows = 2, gap = 6;
    int tw = (w - 16 - gap * (cols - 1)) / cols;
    int th = (h - HEAD_H - gap * (rows - 1)) / rows;
    bay_w = tw - 28;
    for (int i = 0; i < N_BAYS; i++) {
        int c = i % cols, r = i / cols;
        int x = 8 + c * (tw + gap), y = HEAD_H + r * (th + gap);
        bay_tile[i] = box_at(s, x, y, tw, th);
        lv_obj_set_style_radius(bay_tile[i], 8, 0);
        fill_color(bay_tile[i], 0x0b1424);
        bay_swatch[i] = box_at(bay_tile[i], 0, 0, 6, th);
        lv_obj_set_style_radius(bay_swatch[i], 3, 0);
        bay_label[i] = text_at(bay_tile[i], F14, C_MUTED, 14, 6, "");
        bay_type[i] = text_at(bay_tile[i], F16, C_TEXT, 14, 22, "");
        bay_name[i] = text_at(bay_tile[i], F12, C_MUTED, 14, 46, "");
        bay_pct[i] = text_at(bay_tile[i], F14, C_DIM, 14, th - 44, "");
        box_at(bay_tile[i], 14, th - 18, bay_w, 6);
        bay_fill[i] = box_at(bay_tile[i], 14, th - 18, 0, 6);
        fill_color(bay_fill[i], C_ACCENT);
        lv_obj_set_style_radius(bay_fill[i], 3, 0);
    }
}

static void build_printer(lv_obj_t *s, int w, int h)
{
    static const char *names[3] = { "NOZZLE", "BED", "CHAMBER" };
    static const uint32_t cols[3] = { C_NOZZLE, C_BED, C_CHAMBER };
    int cw = w / 3;
    for (int i = 0; i < 3; i++) {
        int x = i * cw + 14;
        text_at(s, F12, cols[i], x, HEAD_H + 10, names[i]);
        t_val[i] = text_at(s, F40, C_TEXT, x, HEAD_H + 34, "--");
        t_tgt[i] = text_at(s, F14, C_MUTED, x, HEAD_H + 96, "");
    }
    t_klip = text_at(s, F16, C_TEXT, 14, h - 110, "");
    t_light = text_at(s, F14, C_MUTED, 14, h - 80, "");
}

static void build_clock(lv_obj_t *s, int w, int h)
{
    (void)w;
    clk_hm_b = text_at(s, F48, C_TEXT, 16, HEAD_H + 30, "--:--:--");
    clk_hm = text_at(s, F48, C_TEXT, 14, HEAD_H + 28, "--:--:--");
    clk_date = text_at(s, F16, C_MUTED, 14, HEAD_H + 110, "");
    clk_sub = text_at(s, F14, C_ACCENT, 14, h - 90, "");
}

// One colour per second of the day, all bright (value never below 0.8, so it stays visible on the
// dark background). Hue steps with the second, saturation with the hour and value with the
// minute, so neighbouring seconds differ in more than the 8-bit rounding can hide.
uint32_t clock_color(int sod)
{
    int sm = sod % 60, mm = (sod / 60) % 60, hh = sod / 3600;
    float h = sm / 60.0f * 360.0f;
    float s = 0.55f + 0.45f * hh / 23.0f;
    float v = 0.80f + 0.20f * mm / 59.0f;
    float c = v * s, x = c * (1.0f - fabsf(fmodf(h / 60.0f, 2.0f) - 1.0f)), m = v - c;
    float r = 0, g = 0, b = 0;
    if (h < 60)       { r = c; g = x; }
    else if (h < 120) { r = x; g = c; }
    else if (h < 180) { g = c; b = x; }
    else if (h < 240) { g = x; b = c; }
    else if (h < 300) { r = x; b = c; }
    else              { r = c; b = x; }
    uint32_t R = (uint32_t)lroundf((r + m) * 255.0f);
    uint32_t G = (uint32_t)lroundf((g + m) * 255.0f);
    uint32_t B = (uint32_t)lroundf((b + m) * 255.0f);
    return (R << 16) | (G << 8) | B;
}

static void build_health(lv_obj_t *s, int w, int h)
{
    (void)w;
    h_faults = text_at(s, F28, C_OK, 14, HEAD_H + 16, "");
    h_fans = text_at(s, F16, C_TEXT, 14, HEAD_H + 70, "");
    h_ver = text_at(s, F14, C_MUTED, 14, h - 90, "");
}

lv_obj_t *attract_create(lv_obj_t *parent, int w, int h)
{
    root = box_at(parent, 0, 50, w, h - 96);
    lv_obj_set_style_bg_opa(root, LV_OPA_TRANSP, 0);
    lv_obj_add_flag(root, LV_OBJ_FLAG_HIDDEN);
    int rw = w, rh = h - 96;

    for (int i = 0; i < N_SLIDES; i++) {
        slides[i] = box_at(root, 0, 0, rw, rh);
        lv_obj_set_style_bg_opa(slides[i], LV_OPA_TRANSP, 0);
        lv_obj_add_flag(slides[i], LV_OBJ_FLAG_HIDDEN);
    }
    build_filament(slides[SL_FILAMENT], rw, rh);
    build_printer(slides[SL_PRINTER], rw, rh);
    build_clock(slides[SL_CLOCK], rw, rh);
    build_health(slides[SL_HEALTH], rw, rh);

    // header: pulsing dot and the slide name
    pulse = box_at(root, 8, 14, 10, 10);
    lv_obj_set_style_radius(pulse, LV_RADIUS_CIRCLE, 0);
    fill_color(pulse, C_ACCENT);
    lv_obj_set_style_shadow_color(pulse, lv_color_hex(C_ACCENT), 0);
    lv_obj_set_style_shadow_width(pulse, 12, 0);
    head = text_at(root, F14, C_MUTED, 26, 10, "");

    // slide dots, bottom centre
    for (int i = 0; i < N_SLIDES; i++) {
        pips[i] = box_at(root, rw / 2 - 2 * 18 + i * 18, rh - 14, 8, 8);
        lv_obj_set_style_radius(pips[i], LV_RADIUS_CIRCLE, 0);
        fill_color(pips[i], C_DIM);
    }
    return root;
}

static void show_slide(int i)
{
    if (cur >= 0) vis(slides[cur], false);
    cur = i;
    since = now_ms();
    vis(slides[i], true);
    lv_obj_fade_in(slides[i], 450, 0);
    for (int k = 0; k < N_SLIDES; k++)
        fill_color(pips[k], k == i ? C_ACCENT : C_DIM);
    lbl_setf(head, "K2  %s", SLIDE_TITLE[i]);
}

void attract_show(bool on)
{
    if (!root) return;
    vis(root, on);
    if (on) show_slide(cur < 0 ? SL_FILAMENT : cur);
}

static void update_filament(const printer_t *p)
{
    int n = 0;
    for (int b = 0; b < p->nbox && n < N_BAYS; b++) {
        const cfs_box_t *bx = &p->box[b];
        for (int s = 0; s < bx->nslots && n < N_BAYS; s++, n++) {
            const cfs_slot_t *sl = &bx->slot[s];
            bool loaded = sl->state != 0 && sl->type[0];
            fill_color(bay_swatch[n], loaded && sl->color ? sl->color : 0x2a3a52);
            lbl_set(bay_label[n], sl->label[0] ? sl->label : "?");
            lbl_set(bay_type[n], loaded ? sl->type : "EMPTY");
            lbl_set(bay_name[n], loaded ? sl->name : "no filament");
            if (loaded && sl->percent >= 0) {
                lbl_setf(bay_pct[n], "%d %%", sl->percent);
                int fw = bay_w * sl->percent / 100;
                lv_obj_set_width(bay_fill[n], fw);
            } else {
                lbl_set(bay_pct[n], "");
                lv_obj_set_width(bay_fill[n], 0);
            }
            if (sl->selected) lv_obj_set_style_border_color(bay_tile[n], lv_color_hex(C_ACCENT), 0);
            lv_obj_set_style_border_width(bay_tile[n], sl->selected ? 2 : 0, 0);
            lv_obj_set_style_border_color(bay_tile[n], lv_color_hex(C_ACCENT), 0);
            vis(bay_tile[n], true);
        }
    }
    for (; n < N_BAYS; n++) vis(bay_tile[n], false);
}

static void update_printer(const printer_t *p)
{
    lbl_setf(t_val[0], "%.0f" DEG, (double)p->ext_t);
    lbl_setf(t_tgt[0], "target %.0f" DEG, (double)p->ext_target);
    lbl_setf(t_val[1], "%.0f" DEG, (double)p->bed_t);
    lbl_setf(t_tgt[1], "target %.0f" DEG, (double)p->bed_target);
    if (p->has_chamber) {
        lbl_setf(t_val[2], "%.0f" DEG, (double)p->chamber_t);
        lbl_setf(t_tgt[2], "exhaust at %.0f" DEG, (double)p->chamber_threshold);
    } else {
        lbl_set(t_val[2], "--");
        lbl_set(t_tgt[2], "no sensor");
    }
    char buf[96];
    snprintf(buf, sizeof buf, "Klipper: %s", p->klippy[0] ? p->klippy : "unknown");
    lbl_set(t_klip, buf);
    lbl_setf(t_light, "Light %s   Moonraker %s", p->light ? "on" : "off", p->moon_up ? "up" : "down");
}

static void update_clock(const printer_t *p)
{
    time_t t = time(NULL);
    struct tm tm;
    localtime_r(&t, &tm);
    // the digits and the colour change once a second; the rest only when the day changes
    if (tm.tm_sec != clk_sec) {
        clk_sec = tm.tm_sec;
        char hms[16];
        fmt_clock(hms, sizeof hms, &tm, true);
        lbl_set(clk_hm, hms);
        lbl_set(clk_hm_b, hms);
        uint32_t c = clock_color(tm.tm_hour * 3600 + tm.tm_min * 60 + tm.tm_sec);
        lv_obj_set_style_text_color(clk_hm, lv_color_hex(c), 0);
        lv_obj_set_style_text_color(clk_hm_b, lv_color_hex(c), 0);
    }
    static int dt_day = -1;
    if (tm.tm_yday != dt_day) {
        dt_day = tm.tm_yday;
        char wd[24], dt[48], day[24];
        strftime(wd, sizeof wd, "%A", &tm);
        fmt_date(day, sizeof day, &tm);
        snprintf(dt, sizeof dt, "%s %s", wd, day);
        lbl_set(clk_date, dt);
    }
    lbl_set(clk_sub, !strcmp(p->pstate, "standby") ? "Ready for a print" : p->pstate);
}

static void update_health(const printer_t *p)
{
    if (p->nfaults > 0) lbl_setf(h_faults, "%d fault%s", p->nfaults, p->nfaults == 1 ? "" : "s");
    else lbl_set(h_faults, "No faults");
    char fans[96];
    snprintf(fans, sizeof fans, "Part %d%%   Aux %d%%   Chamber %d%%",
             p->fan_part, p->fan_aux, p->fan_chamber);
    lbl_set(h_fans, fans);
    char ver[96];
    snprintf(ver, sizeof ver, "k2ctl %s   k2core %s",
             p->k2ctl_version[0] ? p->k2ctl_version : "-",
             p->k2core_version[0] ? p->k2core_version : "-");
    lbl_set(h_ver, ver);
}

void attract_update(const printer_t *p)
{
    if (!root) return;
    if (cur < 0 || now_ms() - since > SLIDE_MS) show_slide(cur < 0 ? SL_FILAMENT : (cur + 1) % N_SLIDES);

    // the dot breathes at about one beat a second
    int opa = 140 + (int)(115.0 * (0.5 + 0.5 * sin(now_ms() / 300.0)));
    lv_obj_set_style_opa(pulse, (lv_opa_t)opa, 0);
    lv_obj_set_style_shadow_opa(pulse, (lv_opa_t)opa, 0);

    switch (cur) {
    case SL_FILAMENT: update_filament(p); break;
    case SL_PRINTER: update_printer(p); break;
    case SL_CLOCK: update_clock(p); break;
    case SL_HEALTH: update_health(p); break;
    }
}
