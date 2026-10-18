// Move: home, jog, and Unlock head (k2core_unclog_unlock, M84 without k2core). Jogging an
// axis needs it homed first (toolhead.homed_axes) and is
// locked while a print runs. Moves are relative: G91, G1, G90, the same as Fluidd sends.
#include "ui.h"
#include "moon.h"
#include <stdio.h>
#include <string.h>

static const float STEPS[] = { 0.1f, 1, 10, 50 };
static int step_i = 2;
static lv_obj_t *jog[6], *stepb[4], *pos, *homed, *b_home, *b_homexy, *b_off, *b_estop;

lv_obj_t *move_unlock_obj(void) { return b_off; }   // desktop test
enum { J_YP, J_XM, J_XP, J_YM, J_ZP, J_ZM };

static void jog_cb(lv_event_t *e)
{
    int j = (int)(intptr_t)lv_event_get_user_data(e);
    const char axis[] = { 'Y', 'X', 'X', 'Y', 'Z', 'Z' };
    const int sign[] = { 1, -1, 1, -1, 1, -1 };
    float d = STEPS[step_i] * sign[j];
    if (axis[j] == 'Z' && STEPS[step_i] > 10) d = 10.0f * sign[j];   // Z never jumps more than 10 mm
    char g[96];
    snprintf(g, sizeof g, "G91\nG1 %c%.2f F%d\nG90", axis[j], (double)d, axis[j] == 'Z' ? 600 : 6000);
    moon_gcode(g);
}

static void step_cb(lv_event_t *e) { step_i = (int)(intptr_t)lv_event_get_user_data(e); }
static void unclog_cb(lv_event_t *e) { ui_show(SCR_NOZZLE); }
// Unlock head (was "Motors off"): the same confirm and k2core call as the unclog screen
static void unlock_cb(lv_event_t *e)
{
    const char *why = btn_gated(lv_event_get_current_target_obj(e));
    if (why) { fprintf(stderr, "k2screen: move: Unlock head not sent: %s\n", why); ui_toast_quiet(true, "Unlock head: %s", why); return; }
    nozzle_unlock_ask();
}
static void home_cb(lv_event_t *e) { moon_gcode((const char *)lv_event_get_user_data(e)); }
static void do_estop(void *ud) { (void)ud; moon_estop(); }
static void estop_cb(lv_event_t *e)
{
    ui_confirm("Emergency stop?", "Klipper shuts down at once: heaters and motors off, the print is lost. "
               "Restart the firmware afterwards.", "Emergency stop", true, do_estop, NULL);
}

static lv_obj_t *pad_btn(lv_obj_t *p, const char *t, int j, int col, int row, int sz)
{
    lv_obj_t *b = mk_btn(p, t, NULL, BTN_NORMAL);
    lv_obj_set_size(b, sz, sz);
    lv_obj_set_pos(b, col * (sz + 8), row * (sz + 8) + 26);
    lv_obj_set_style_text_font(b, F24, 0);
    lv_obj_add_event_cb(b, jog_cb, LV_EVENT_CLICKED, (void *)(intptr_t)j);
    jog[j] = b;
    return b;
}

void move_create(lv_obj_t *parent)
{
    lv_obj_t *c = mk_card(parent);
    place(c, "move.pad");
    rect_t r = layout("move.pad");
    lv_obj_t *m = mk_micro(c, "Jog, step size below");
    lv_obj_set_pos(m, 0, 0);
    int sz = (r.h - 22 - 26 - 60 - 16) / 3;
    if (sz > 84) sz = 84;
    pad_btn(c, LV_SYMBOL_UP, J_YP, 1, 0, sz);
    pad_btn(c, LV_SYMBOL_LEFT, J_XM, 0, 1, sz);
    pad_btn(c, LV_SYMBOL_RIGHT, J_XP, 2, 1, sz);
    pad_btn(c, LV_SYMBOL_DOWN, J_YM, 1, 2, sz);
    b_homexy = mk_btn(c, LV_SYMBOL_HOME, "XY", BTN_NORMAL);
    lv_obj_set_size(b_homexy, sz, sz);
    lv_obj_set_pos(b_homexy, sz + 8, sz + 8 + 26);
    lv_obj_add_event_cb(b_homexy, home_cb, LV_EVENT_CLICKED, "G28 X Y");
    // Z column: on the K2 the bed moves, Z+ lowers it
    lv_obj_t *zp = pad_btn(c, "Z+", J_ZP, 3, 0, sz);
    lv_obj_set_pos(zp, 3 * (sz + 8) + 16, 26);
    lv_obj_t *zm = pad_btn(c, "Z-", J_ZM, 3, 2, sz);
    lv_obj_set_pos(zm, 3 * (sz + 8) + 16, 2 * (sz + 8) + 26);
    lv_obj_t *zl = mk_label(c, F12, C_DIM, "bed\nZ+ down");
    lv_obj_set_pos(zl, 3 * (sz + 8) + 22, sz + 8 + 26 + sz / 2 - 14);
    int bw = (r.w - 22 - 3 * 8) / 4;
    for (int k = 0; k < 4; k++) {
        char t[16];
        snprintf(t, sizeof t, STEPS[k] < 1 ? "%.1f mm" : "%.0f mm", (double)STEPS[k]);
        stepb[k] = mk_btn(c, NULL, t, BTN_NORMAL);
        lv_obj_set_size(stepb[k], bw, 52);
        lv_obj_align(stepb[k], LV_ALIGN_BOTTOM_LEFT, k * (bw + 8), 0);
        lv_obj_add_event_cb(stepb[k], step_cb, LV_EVENT_CLICKED, (void *)(intptr_t)k);
    }

    lv_obj_t *s = mk_card(parent);
    place(s, "move.side");
    lv_obj_set_flex_flow(s, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(s, 8, 0);
    mk_micro(s, "Position");
    pos = mk_label(s, F24, C_TEXT, "");
    homed = mk_label(s, F14, C_MUTED, "");
    b_home = mk_btn(s, LV_SYMBOL_HOME, "Home all axes", BTN_PRIMARY);
    lv_obj_set_size(b_home, LV_PCT(100), 56);
    lv_obj_add_event_cb(b_home, home_cb, LV_EVENT_CLICKED, "G28");
    lv_obj_t *b_unclog = mk_btn(s, LV_SYMBOL_DOWNLOAD, "Heat & unclog", BTN_NORMAL);
    lv_obj_set_size(b_unclog, LV_PCT(100), 52);
    lv_obj_add_event_cb(b_unclog, unclog_cb, LV_EVENT_CLICKED, NULL);
    b_off = mk_btn(s, LV_SYMBOL_SHUFFLE, "Unlock head", BTN_NORMAL);
    lv_obj_set_size(b_off, LV_PCT(100), 52);
    lv_obj_add_event_cb(b_off, unlock_cb, LV_EVENT_CLICKED, NULL);
    b_estop = mk_btn(s, LV_SYMBOL_WARNING, "Emergency stop", BTN_DANGER);
    lv_obj_set_size(b_estop, LV_PCT(100), 52);
    lv_obj_add_event_cb(b_estop, estop_cb, LV_EVENT_CLICKED, NULL);
}

void move_update(const printer_t *p)
{
    bool ok = p->moon_up && !strcmp(p->klippy, "ready");
    bool free_ = ok && !ui_busy(p);
    char b[96];
    snprintf(b, sizeof b, "X %.1f  Y %.1f  Z %.2f", (double)p->live[0], (double)p->live[1], (double)p->live[2]);
    lbl_set(pos, ok ? b : "-");
    bool hx = strchr(p->homed, 'x'), hy = strchr(p->homed, 'y'), hz = strchr(p->homed, 'z');
    if (ui_busy(p)) lbl_set(homed, "Locked while printing");
    else if (!hx || !hy || !hz) { snprintf(b, sizeof b, "Homed: %s. Home an axis before jogging it.", p->homed[0] ? p->homed : "none"); lbl_set(homed, b); }
    else lbl_set(homed, "All axes homed");
    set_enabled(jog[J_XM], free_ && hx);
    set_enabled(jog[J_XP], free_ && hx);
    set_enabled(jog[J_YP], free_ && hy);
    set_enabled(jog[J_YM], free_ && hy);
    set_enabled(jog[J_ZP], free_ && hz);
    set_enabled(jog[J_ZM], free_ && hz);
    set_enabled(b_home, free_);
    set_enabled(b_homexy, free_);
    btn_gate(b_off, !ok ? "the printer is not ready" : ui_busy(p) ? "not during a print" : NULL);
    set_enabled(b_estop, p->moon_up);
    for (int k = 0; k < 4; k++) {
        if (k == step_i) lv_obj_add_state(stepb[k], LV_STATE_CHECKED);
        else lv_obj_remove_state(stepb[k], LV_STATE_CHECKED);
    }
}
