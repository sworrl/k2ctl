// Temperatures: nozzle and bed targets with step buttons and material presets.
// Targets go out as M104 / M140 a moment after the last tap, clamped to the settings'
// limits. Presets are locked while a print runs; step buttons are not (tuning mid-print).
#include "ui.h"
#include "moon.h"
#include <stdio.h>
#include <string.h>

typedef struct {
    const char *name;
    const char *gcode;     // M104 or M140
    int *max;
    lv_obj_t *val, *tgt, *bar, *btns[5];
    int pending;           // target waiting to be sent, -1 none
    uint32_t pend_t;
} heater_t;

static heater_t H[2] = {
    { "Nozzle", "M104", &g_set.nozzle_max, NULL, NULL, NULL, {0}, -1, 0 },
    { "Bed", "M140", &g_set.bed_max, NULL, NULL, NULL, {0}, -1, 0 },
};

typedef struct { const char *name; int nozzle, bed; } preset_t;
static const preset_t PRESETS[] = {
    { "PLA", 220, 60 }, { "PETG", 240, 70 }, { "ABS", 260, 100 }, { "ASA", 260, 100 }, { "TPU", 230, 40 }, { "PC", 280, 110 },
};
static lv_obj_t *preset_btn[8], *cool_btn;
static float cur_target[2];

static void send(int i, int v)
{
    if (v < 0) v = 0;
    if (v > *H[i].max) v = *H[i].max;
    char g[48];
    snprintf(g, sizeof g, "%s S%d", H[i].gcode, v);
    moon_gcode(g);
}

static void step_cb(lv_event_t *e)
{
    intptr_t u = (intptr_t)lv_event_get_user_data(e);
    int i = (int)(u & 1), step = (int)(u >> 1);
    int base = H[i].pending >= 0 ? H[i].pending : (int)(cur_target[i] + 0.5f);
    int v = step == 0 ? 0 : base + step;
    if (v < 0) v = 0;
    if (v > *H[i].max) v = *H[i].max;
    H[i].pending = v;
    H[i].pend_t = now_ms();
}

static void set_num(void *ud, double v)
{
    int i = (int)(intptr_t)ud;
    H[i].pending = (int)(v + 0.5);
    H[i].pend_t = 0;
}

static void tgt_cb(lv_event_t *e)
{
    int i = (int)(intptr_t)lv_event_get_user_data(e);
    char t[48];
    snprintf(t, sizeof t, "%s target, " DEG "C", H[i].name);
    ui_edit_number(t, cur_target[i], 0, *H[i].max, 0, set_num, (void *)(intptr_t)i);
}

static void preset_cb(lv_event_t *e)
{
    int k = (int)(intptr_t)lv_event_get_user_data(e);
    if (k < 0) { send(0, 0); send(1, 0); return; }
    send(0, PRESETS[k].nozzle);
    send(1, PRESETS[k].bed);
}

static void heater_card(lv_obj_t *parent, int i, const char *slot, uint32_t color)
{
    heater_t *h = &H[i];
    lv_obj_t *c = mk_card(parent);
    place(c, slot);
    rect_t r = layout(slot);
    lv_obj_t *stripe = mk_box(c);
    lv_obj_set_size(stripe, 40, 3);
    lv_obj_set_style_bg_opa(stripe, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(stripe, lv_color_hex(color), 0);
    lv_obj_t *m = mk_micro(c, h->name);
    lv_obj_set_pos(m, 0, 10);
    h->val = mk_label(c, F40, C_TEXT, "--");
    lv_obj_set_pos(h->val, 0, 30);
    h->tgt = lv_button_create(c);
    lv_obj_remove_style_all(h->tgt);
    lv_obj_t *tl = mk_label(h->tgt, F20, C_WARN, "");
    (void)tl;
    lv_obj_set_size(h->tgt, LV_SIZE_CONTENT, LV_SIZE_CONTENT);
    lv_obj_align(h->tgt, LV_ALIGN_TOP_RIGHT, 0, 40);
    lv_obj_add_event_cb(h->tgt, tgt_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
    h->bar = mk_bar(c);
    lv_obj_set_width(h->bar, LV_PCT(100));
    lv_obj_set_pos(h->bar, 0, 88);
    lv_obj_set_style_bg_color(h->bar, lv_color_hex(color), LV_PART_INDICATOR);
    lv_obj_set_style_bg_grad_dir(h->bar, LV_GRAD_DIR_NONE, LV_PART_INDICATOR);
    lv_obj_t *pw = mk_micro(c, "heater power");
    lv_obj_set_pos(pw, 0, 100);
    const int steps[5] = { -10, -1, 1, 10, 0 };
    const char *names[5] = { "-10", "-1", "+1", "+10", "Off" };
    int bw = (r.w - 22 - 4 * 8) / 5;
    for (int k = 0; k < 5; k++) {
        lv_obj_t *b = mk_btn(c, NULL, names[k], k == 4 ? BTN_DANGER : BTN_NORMAL);
        lv_obj_set_size(b, bw, 64);
        lv_obj_align(b, LV_ALIGN_BOTTOM_LEFT, k * (bw + 8), 0);
        lv_obj_set_style_text_font(b, F20, 0);
        lv_obj_add_event_cb(b, step_cb, LV_EVENT_CLICKED, (void *)(intptr_t)((steps[k] << 1) | i));
        h->btns[k] = b;
    }
}

void temps_create(lv_obj_t *parent)
{
    heater_card(parent, 0, "temps.nozzle", C_NOZZLE);
    heater_card(parent, 1, "temps.bed", C_BED);
    lv_obj_t *p = mk_card(parent);
    place(p, "temps.presets");
    lv_obj_set_flex_flow(p, LV_FLEX_FLOW_ROW_WRAP);
    lv_obj_set_style_pad_gap(p, 8, 0);
    rect_t r = layout("temps.presets");
    int n = (int)(sizeof PRESETS / sizeof PRESETS[0]);
    int per_row = layout_portrait() ? 4 : n + 1;
    int rows = (n + 1 + per_row - 1) / per_row;
    int bw = (r.w - 22 - (per_row - 1) * 8) / per_row, bh = (r.h - 22 - (rows - 1) * 8) / rows;
    for (int k = 0; k < n; k++) {
        char t[48];
        snprintf(t, sizeof t, "%s\n%.0f / %.0f%s", PRESETS[k].name, loc_temp_shown(PRESETS[k].nozzle),
                 loc_temp_shown(PRESETS[k].bed), loc_temp_suffix());
        lv_obj_t *b = mk_btn(p, NULL, t, BTN_NORMAL);
        lv_obj_set_size(b, bw, bh);
        lv_obj_set_style_text_font(b, F14, 0);
        lv_obj_set_style_text_align(lv_obj_get_child(b, 0), LV_TEXT_ALIGN_CENTER, 0);
        lv_obj_add_event_cb(b, preset_cb, LV_EVENT_CLICKED, (void *)(intptr_t)k);
        preset_btn[k] = b;
    }
    cool_btn = mk_btn(p, LV_SYMBOL_POWER, "Cool down", BTN_DANGER);
    lv_obj_set_size(cool_btn, bw, bh);
    lv_obj_set_style_text_font(cool_btn, F14, 0);
    lv_obj_add_event_cb(cool_btn, preset_cb, LV_EVENT_CLICKED, (void *)(intptr_t)-1);
}

void temps_update(const printer_t *p)
{
    bool ok = p->moon_up && !strcmp(p->klippy, "ready");
    float act[2] = { p->ext_t, p->bed_t }, pw[2] = { p->ext_power, p->bed_power };
    cur_target[0] = p->ext_target;
    cur_target[1] = p->bed_target;
    for (int i = 0; i < 2; i++) {
        heater_t *h = &H[i];
        // send a pending target 600 ms after the last tap
        if (h->pending >= 0 && now_ms() - h->pend_t > 600) { send(i, h->pending); h->pending = -1; }
        char b[48];
        if (ok) fmt_temp(b, sizeof b, (double)act[i], 1); else snprintf(b, sizeof b, "--");
        lbl_set(h->val, b);
        int shown = h->pending >= 0 ? h->pending : (int)(cur_target[i] + 0.5f);
        if (shown > 0) {
            char tt[24];
            fmt_temp(tt, sizeof tt, shown, 0);
            snprintf(b, sizeof b, "target %s " LV_SYMBOL_EDIT, tt);
        }
        else snprintf(b, sizeof b, "off " LV_SYMBOL_EDIT);
        lbl_set(lv_obj_get_child(h->tgt, 0), b);
        lv_bar_set_value(h->bar, (int)(pw[i] * 1000), LV_ANIM_OFF);
        for (int k = 0; k < 5; k++) set_enabled(h->btns[k], ok);
        set_enabled(h->tgt, ok);
    }
    bool can = ok && !ui_busy(p);
    for (size_t k = 0; k < sizeof PRESETS / sizeof PRESETS[0]; k++) set_enabled(preset_btn[k], can);
    set_enabled(cool_btn, ok);
}
