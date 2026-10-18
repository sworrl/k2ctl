// Heat & unclog: the nozzle screen (STATUS.md change request 2026-10-17). Everything that
// heats or moves goes through k2core's k2core_unclog_* methods (os/core/API.md), which hold
// the rules: nothing while printing, only heat, jogs and the purge chute while paused, jogs
// refused below min_extrude_temp, positions only when homed. The screen mirrors those rules so
// the buttons are greyed before k2core would refuse.
//
// Layout (layout.c): nozzle.temp (live temperature, target, heating bar, sensor, Off),
// nozzle.mats (material chips), nozzle.ext (extrude/retract, length and speed chips, Stop),
// nozzle.pos (purge chute, unlock head, access, home), nozzle.rout (routines, hand guide). A
// routine's steps, progress, prompts and a small animation of the step show in nozzle.panel
// over the right half, Cancel always there.
//
// Nothing here fails silently (STATUS.md, first use on the printer 2026-10-18): a button that
// cannot act now is greyed but still takes the tap and says why (btn_gate), every call to
// k2core logs one line with its answer, and an error shows as a toast and in the extruder
// card's note for 20 s.
#include "ui.h"
#include "k2core.h"
#include "moon.h"
#include "uca.h"
#include <ctype.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static const int LENGTHS[] = { 5, 10, 25, 50, 100 };
static const struct { const char *name; float mms; } SPEEDS[] = { { "Slow", 1 }, { "Normal", 3 }, { "Fast", 6 } };
#define NLEN 5
#define NSPD 3
#define NMAT 6

static int len_i = 1, spd_i = 1, mat_i = 0;
static lv_obj_t *t_val, *t_tgt, *t_bar, *t_state, *t_sensor, *t_dot, *b_off;
static lv_obj_t *mat_btn[NMAT], *mats_card;
static lv_obj_t *b_extrude, *b_retract, *len_btn[NLEN], *spd_btn[NSPD], *e_note, *b_stop;
static lv_obj_t *pos_card, *b_chute, *b_unlock, *b_access, *b_home, *pos_note;
static lv_obj_t *rout_card, *rout_title, *r_btn[5], *b_guide, *rout_note;
static lv_obj_t *panel, *p_title, *p_step, *p_bar, *p_detail, *p_prompt, *p_btn[3], *p_cancel, *p_close;
static uca_t *p_anim;
static char last_err[200];      // the last error or refusal, shown in e_note for a while
static uint32_t last_err_at;
static bool panel_dismissed = true;
static uint32_t done_at;        // when a routine finished well; the panel closes itself 6 s later
static char last_running_started[16];
static uint32_t last_poll;
// set when this screen heats the nozzle; the status bar chip follows it until the nozzle is cold
static bool heated_here;

static const char *ROUTINES[5] = { "pull_out", "purge", "cold_pull", "cut", "cool_down" };
static const char *ROUT_TXT[5] = { "Pull out", "Purge", "Cold pull", "Cut", "Cool down" };

// the default presets until k2core reports its own (core.json unclog.materials)
static const struct { const char *name; int hot, pull; } DEF_MATS[NMAT] = {
    { "PLA", 210, 90 }, { "PETG", 240, 110 }, { "ABS/ASA", 250, 130 }, { "PC", 270, 150 }, { "Nylon", 250, 140 }, { "TPU", 230, 0 },
};

static int nmats(const printer_t *p) { return p->uc_nmat > 0 ? (p->uc_nmat < NMAT ? p->uc_nmat : NMAT) : NMAT; }
static const char *mat_name(const printer_t *p, int i) { return p->uc_nmat > 0 ? p->uc_mat[i].name : DEF_MATS[i].name; }
static int mat_hot(const printer_t *p, int i) { return p->uc_nmat > 0 ? p->uc_mat[i].hot : DEF_MATS[i].hot; }
static int mat_pull(const printer_t *p, int i) { return p->uc_nmat > 0 ? p->uc_mat[i].pull : DEF_MATS[i].pull; }

static void set_chk(lv_obj_t *b, bool on)
{
    if (on) lv_obj_add_state(b, LV_STATE_CHECKED);
    else lv_obj_remove_state(b, LV_STATE_CHECKED);
}

// ---- errors and refusals ----
void nozzle_note_error(const char *what, const char *err)
{
    snprintf(last_err, sizeof last_err, LV_SYMBOL_CLOSE " %s: %s", what, err);
    last_err_at = now_ms();
}

const char *nozzle_last_error(void) { return last_err; }

// A tap on a greyed button: say why, on the screen and in the log. True when refused.
static bool refused(lv_event_t *e, const char *what)
{
    lv_obj_t *b = lv_event_get_current_target_obj(e);
    const char *why = btn_gated(b);
    if (!why) return false;
    fprintf(stderr, "k2screen: unclog: %s not sent: %s\n", what, why);
    ui_toast_quiet(true, "%s: %s", what, why);
    nozzle_note_error(what, why);
    return true;
}

// ---- actions ----
static void heat(double c)
{
    cJSON *a = cJSON_CreateObject();
    cJSON_AddNumberToObject(a, "temp_c", c);
    k2core_unclog("k2core_unclog_heat", a, "Heat");
    if (c > 0) heated_here = true;
}

static void off_cb(lv_event_t *e) { if (!refused(e, "Off")) heat(0); }

void nozzle_pick_material(int i)
{
    printer_t p;
    state_get(&p);
    if (i < 0 || i >= nmats(&p)) return;
    mat_i = i;
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "material", mat_name(&p, i));
    k2core_unclog("k2core_unclog_heat", a, "Heat");
    heated_here = true;
}

static void mat_cb(lv_event_t *e) { if (!refused(e, "Heat")) nozzle_pick_material((int)(intptr_t)lv_event_get_user_data(e)); }

const char *nozzle_material(int *hot_c, int *pull_c)
{
    printer_t p;
    state_get(&p);
    int i = mat_i < nmats(&p) ? mat_i : 0;
    if (hot_c) *hot_c = mat_hot(&p, i);
    if (pull_c) *pull_c = mat_pull(&p, i);
    static char name[16];
    copy_str(name, sizeof name, mat_name(&p, i));
    return name;
}

static void custom_set(void *ud, double v) { (void)ud; heat(v); }

static void tgt_cb(lv_event_t *e)
{
    if (refused(e, "Nozzle target")) return;
    printer_t p;
    state_get(&p);
    ui_edit_number("Nozzle target, " DEG "C (0 = off)", p.ext_target, 0, p.uc_max_c > 0 ? p.uc_max_c : g_set.nozzle_max, 0, custom_set, NULL);
}

static void jog_cb(lv_event_t *e)
{
    const char *act = lv_event_get_user_data(e);
    if (refused(e, !strcmp(act, "extrude") ? "Extrude" : "Retract")) return;
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "action", act);
    cJSON_AddNumberToObject(a, "mm", LENGTHS[len_i]);
    cJSON_AddNumberToObject(a, "speed", SPEEDS[spd_i].mms);
    k2core_unclog("k2core_unclog_jog", a, !strcmp(act, "extrude") ? "Extrude" : "Retract");
}

static void len_cb(lv_event_t *e) { if (!refused(e, "Length")) len_i = (int)(intptr_t)lv_event_get_user_data(e); }
static void spd_cb(lv_event_t *e) { if (!refused(e, "Speed")) spd_i = (int)(intptr_t)lv_event_get_user_data(e); }
static void stop_cb(lv_event_t *e) { k2core_unclog("k2core_unclog_stop", NULL, "Stop"); }

static void move_cb(lv_event_t *e)
{
    if (refused(e, !strcmp(lv_event_get_user_data(e), "purge") ? "Purge chute" : "Access")) return;
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "to", lv_event_get_user_data(e));
    k2core_unclog("k2core_unclog_move", a, "Move");
}

static void home_cb(lv_event_t *e) { if (!refused(e, "Home")) k2core_unclog("k2core_unclog_home", NULL, "Home"); }

// ---- unlock head ----
static void unlocked(void *ud, const cJSON *res, const char *err)
{
    (void)ud;
    if (err) return;                    // k2core.c showed and logged it
    const char *warn = jstr(res, "warning", NULL);
    if (warn) ui_toast_quiet(true, "Head unlocked. Careful: %s", warn);
    else ui_toast_quiet(false, "Head unlocked: move it by hand. Home before the next print.");
}

static void unlock_go(void *ud)
{
    (void)ud;
    printer_t p;
    state_get(&p);
    if (!p.k2core_seen) {
        // without k2core the plain gcode does the same (Klipper forgets the position itself)
        fprintf(stderr, "k2screen: unclog: unlock head without k2core: M84 through Moonraker\n");
        moon_gcode("M84");
        return;
    }
    cJSON *a = cJSON_CreateObject();
    cJSON_AddBoolToObject(a, "confirm", true);
    k2core_unclog_cb("k2core_unclog_unlock", a, "Unlock head", unlocked, NULL);
}

void nozzle_unlock_ask(void)
{
    printer_t p;
    state_get(&p);
    float warn = p.uc_unlock_warn_c > 0 ? p.uc_unlock_warn_c : 50;
    char b[320], t[24];
    fmt_temp(t, sizeof t, (double)p.ext_t, 0);
    int n = snprintf(b, sizeof b, "The motors let go: the head moves freely by hand and the printer forgets where it is. "
                                  "Home it again before printing.");
    if (p.ext_t >= warn)
        snprintf(b + n, sizeof b - n, "\n\n" LV_SYMBOL_WARNING " The nozzle is %s. Do not touch the hotend or the heater block.", t);
    ui_confirm("Unlock the head?", b, "Unlock head", p.ext_t >= warn, unlock_go, NULL);
}

static void unlock_cb(lv_event_t *e) { if (!refused(e, "Unlock head")) nozzle_unlock_ask(); }
static void guide_cb(lv_event_t *e) { ui_hand_guide(0); }

void nozzle_start_routine(const char *name)
{
    printer_t p;
    state_get(&p);
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "name", name);
    cJSON_AddStringToObject(a, "material", mat_name(&p, mat_i < nmats(&p) ? mat_i : 0));
    k2core_unclog("k2core_unclog_routine", a, "Routine");
    panel_dismissed = false;
    heated_here = true;
}

static void rout_cb(lv_event_t *e)
{
    int i = (int)(intptr_t)lv_event_get_user_data(e);
    if (!refused(e, ROUT_TXT[i])) nozzle_start_routine(ROUTINES[i]);
}

void nozzle_answer(const char *answer)
{
    printer_t p;
    state_get(&p);
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "prompt_id", p.uc_prompt_id);
    cJSON_AddStringToObject(a, "answer", answer);
    k2core_unclog("k2core_unclog_answer", a, "Answer");
}

// panel button -> index in uc_buttons (Cancel has its own button, so they can differ), or
// one of the offers after the routine ended
#define PB_UNLOCK (-1)
#define PB_GUIDE  (-2)
static int pb_map[3];

static void prompt_cb(lv_event_t *e)
{
    int i = pb_map[(int)(intptr_t)lv_event_get_user_data(e)];
    if (i == PB_UNLOCK) { nozzle_unlock_ask(); return; }
    if (i == PB_GUIDE) { ui_hand_guide(1); return; }       // heat is on already: start at Unlock
    printer_t p;
    state_get(&p);
    if (i >= 0 && i < p.uc_nbuttons) nozzle_answer(p.uc_buttons[i]);
}

static void cancel_cb(lv_event_t *e) { k2core_unclog("k2core_unclog_cancel", NULL, "Cancel"); }
static void close_cb(lv_event_t *e) { panel_dismissed = true; }

// ---- build ----
static lv_obj_t *chip(lv_obj_t *parent, const char *txt, int w, int h)
{
    lv_obj_t *b = mk_btn(parent, NULL, txt, BTN_NORMAL);
    lv_obj_set_size(b, w, h);
    lv_obj_set_style_text_font(b, F14, 0);
    lv_obj_set_style_pad_hor(b, 2, 0);
    lv_obj_set_style_text_align(lv_obj_get_child(b, 0), LV_TEXT_ALIGN_CENTER, 0);
    return b;
}

static void build_temp(lv_obj_t *parent)
{
    lv_obj_t *c = mk_card(parent);
    place(c, "nozzle.temp");
    rect_t r = layout("nozzle.temp");
    lv_obj_t *stripe = mk_box(c);
    lv_obj_set_size(stripe, 40, 3);
    lv_obj_set_style_bg_opa(stripe, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(stripe, lv_color_hex(C_NOZZLE), 0);
    lv_obj_t *m = mk_micro(c, "Nozzle");
    lv_obj_set_pos(m, 0, 10);
    t_val = mk_label(c, F48, C_TEXT, "--");
    lv_obj_set_pos(t_val, 0, 30);
    b_off = mk_btn(c, LV_SYMBOL_POWER, "Off", BTN_DANGER);
    lv_obj_set_size(b_off, 92, 48);
    lv_obj_align(b_off, LV_ALIGN_TOP_RIGHT, 0, 0);
    lv_obj_add_event_cb(b_off, off_cb, LV_EVENT_CLICKED, NULL);
    t_tgt = lv_button_create(c);
    lv_obj_remove_style_all(t_tgt);
    mk_label(t_tgt, F20, C_WARN, "");
    lv_obj_set_size(t_tgt, LV_SIZE_CONTENT, LV_SIZE_CONTENT);
    lv_obj_set_ext_click_area(t_tgt, 12);
    lv_obj_align(t_tgt, LV_ALIGN_TOP_RIGHT, 0, 66);
    lv_obj_add_event_cb(t_tgt, tgt_cb, LV_EVENT_CLICKED, NULL);
    t_bar = mk_bar(c);
    lv_obj_set_width(t_bar, r.w - 22);
    lv_obj_set_pos(t_bar, 0, 100);
    lv_obj_set_style_bg_color(t_bar, lv_color_hex(C_NOZZLE), LV_PART_INDICATOR);
    lv_obj_set_style_bg_grad_dir(t_bar, LV_GRAD_DIR_NONE, LV_PART_INDICATOR);
    t_state = mk_label(c, F14, C_MUTED, "");
    lv_obj_set_pos(t_state, 0, 114);
    label_clip(t_state, r.w - 22);
    t_dot = mk_dot(c);
    lv_obj_set_pos(t_dot, 0, 142);
    t_sensor = mk_label(c, F14, C_MUTED, "");
    lv_obj_set_pos(t_sensor, 14, 136);
    label_clip(t_sensor, r.w - 36);
}

static void build_mats(lv_obj_t *parent)
{
    mats_card = mk_card(parent);
    lv_obj_t *c = mats_card;
    place(c, "nozzle.mats");
    rect_t r = layout("nozzle.mats");
    lv_obj_t *m = mk_micro(c, "Heat for");
    lv_obj_set_pos(m, 0, 0);
    int cols = 3, rows = 2;
    int bw = (r.w - 22 - (cols - 1) * 6) / cols, bh = (r.h - 22 - 22 - (rows - 1) * 6) / rows;
    for (int i = 0; i < NMAT; i++) {
        char t[32];
        snprintf(t, sizeof t, "%s\n%.0f%s", DEF_MATS[i].name, loc_temp_shown(DEF_MATS[i].hot), loc_temp_suffix());
        mat_btn[i] = chip(c, t, bw, bh);
        lv_obj_set_pos(mat_btn[i], (i % cols) * (bw + 6), 22 + (i / cols) * (bh + 6));
        lv_obj_add_event_cb(mat_btn[i], mat_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
    }
}

static void build_ext(lv_obj_t *parent)
{
    lv_obj_t *c = mk_card(parent);
    place(c, "nozzle.ext");
    rect_t r = layout("nozzle.ext");
    int w = r.w - 22;
    lv_obj_t *m = mk_micro(c, "Extruder");
    lv_obj_set_pos(m, 0, 0);
    int hw = (w - 8) / 2;
    b_extrude = mk_btn(c, LV_SYMBOL_DOWN, "Extrude", BTN_PRIMARY);
    lv_obj_set_size(b_extrude, hw, 58);
    lv_obj_set_pos(b_extrude, 0, 22);
    lv_obj_add_event_cb(b_extrude, jog_cb, LV_EVENT_CLICKED, "extrude");
    b_retract = mk_btn(c, LV_SYMBOL_UP, "Retract", BTN_NORMAL);
    lv_obj_set_size(b_retract, hw, 58);
    lv_obj_set_pos(b_retract, hw + 8, 22);
    lv_obj_add_event_cb(b_retract, jog_cb, LV_EVENT_CLICKED, "retract");
    lv_obj_t *ml = mk_micro(c, "Length, mm");
    lv_obj_set_pos(ml, 0, 90);
    int lw = (w - (NLEN - 1) * 5) / NLEN;
    for (int i = 0; i < NLEN; i++) {
        char t[8];
        snprintf(t, sizeof t, "%d", LENGTHS[i]);
        len_btn[i] = chip(c, t, lw, 44);
        lv_obj_set_pos(len_btn[i], i * (lw + 5), 110);
        lv_obj_add_event_cb(len_btn[i], len_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
    }
    lv_obj_t *ms = mk_micro(c, "Speed, mm/s");
    lv_obj_set_pos(ms, 0, 164);
    int sw = (w - (NSPD - 1) * 5) / NSPD;
    for (int i = 0; i < NSPD; i++) {
        char t[24];
        snprintf(t, sizeof t, "%s %g", SPEEDS[i].name, (double)SPEEDS[i].mms);
        spd_btn[i] = chip(c, t, sw, 44);
        lv_obj_set_pos(spd_btn[i], i * (sw + 5), 184);
        lv_obj_add_event_cb(spd_btn[i], spd_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
    }
    e_note = mk_label(c, F14, C_WARN, "");
    lv_obj_set_pos(e_note, 0, 238);
    lv_obj_set_width(e_note, w);
    lv_label_set_long_mode(e_note, LV_LABEL_LONG_WRAP);
    b_stop = mk_btn(c, LV_SYMBOL_STOP, "Stop", BTN_DANGER);
    lv_obj_set_size(b_stop, w, 56);
    lv_obj_align(b_stop, LV_ALIGN_BOTTOM_LEFT, 0, 0);
    lv_obj_add_event_cb(b_stop, stop_cb, LV_EVENT_CLICKED, NULL);
}

static void build_pos(lv_obj_t *parent)
{
    pos_card = mk_card(parent);
    lv_obj_t *c = pos_card;
    place(c, "nozzle.pos");
    rect_t r = layout("nozzle.pos");
    int w = r.w - 22, hw = (w - 6) / 2;
    lv_obj_t *m = mk_micro(c, "Position");
    lv_obj_set_pos(m, 0, 0);
    b_chute = chip(c, LV_SYMBOL_DOWNLOAD " Purge chute", hw, 44);
    lv_obj_set_pos(b_chute, 0, 22);
    lv_obj_add_event_cb(b_chute, move_cb, LV_EVENT_CLICKED, "purge");
    b_unlock = chip(c, LV_SYMBOL_SHUFFLE " Unlock head", hw, 44);
    lv_obj_set_pos(b_unlock, hw + 6, 22);
    lv_obj_add_event_cb(b_unlock, unlock_cb, LV_EVENT_CLICKED, NULL);
    b_access = chip(c, "Access (front)", hw, 44);
    lv_obj_set_pos(b_access, 0, 72);
    lv_obj_add_event_cb(b_access, move_cb, LV_EVENT_CLICKED, "access");
    b_home = chip(c, LV_SYMBOL_HOME " Home", hw, 44);
    lv_obj_set_pos(b_home, hw + 6, 72);
    lv_obj_add_event_cb(b_home, home_cb, LV_EVENT_CLICKED, NULL);
    pos_note = mk_label(c, F12, C_DIM, "");
    lv_obj_set_pos(pos_note, 0, 72);
    lv_obj_set_width(pos_note, w);
    lv_label_set_long_mode(pos_note, LV_LABEL_LONG_WRAP);
}

static void build_rout(lv_obj_t *parent)
{
    rout_card = mk_card(parent);
    lv_obj_t *c = rout_card;
    place(c, "nozzle.rout");
    rect_t r = layout("nozzle.rout");
    int w = r.w - 22, hw = (w - 6) / 2;
    rout_title = mk_micro(c, "Routines");
    lv_obj_set_pos(rout_title, 0, 0);
    for (int i = 0; i < 5; i++) {
        r_btn[i] = chip(c, ROUT_TXT[i], hw, 44);
        lv_obj_set_pos(r_btn[i], (i % 2) * (hw + 6), 22 + (i / 2) * 50);
        lv_obj_add_event_cb(r_btn[i], rout_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
    }
    // the animated hand-clearing guide, for when nothing else moves it
    b_guide = chip(c, LV_SYMBOL_EYE_OPEN " Hand guide", hw, 44);
    lv_obj_set_pos(b_guide, hw + 6, 22 + 2 * 50);
    lv_obj_add_event_cb(b_guide, guide_cb, LV_EVENT_CLICKED, NULL);
    rout_note = mk_label(c, F14, C_WARN, "");
    lv_obj_set_pos(rout_note, 0, 22);
    lv_obj_set_width(rout_note, w);
    lv_label_set_long_mode(rout_note, LV_LABEL_LONG_WRAP);
}

static void build_panel(lv_obj_t *parent)
{
    panel = mk_card(parent);
    place(panel, "nozzle.panel");
    rect_t r = layout("nozzle.panel");
    int w = r.w - 22;
    lv_obj_set_style_bg_color(panel, lv_color_hex(C_ELEV), 0);
    lv_obj_set_style_bg_opa(panel, LV_OPA_COVER, 0);
    lv_obj_set_style_border_color(panel, lv_color_hex(C_ACCENT), 0);
    lv_obj_set_style_border_opa(panel, 90, 0);
    // the step's picture, top right; the text to its left
    int aw = 132, ah = 106, tw = w - aw - 10;
    p_anim = uca_create(panel, w - aw, 0, aw, ah);
    p_title = mk_label(panel, F24, C_TEXT, "");
    lv_obj_set_pos(p_title, 0, 0);
    label_clip(p_title, tw);
    p_step = mk_label(panel, F16, C_ACCENT, "");
    lv_obj_set_pos(p_step, 0, 36);
    label_clip(p_step, tw);
    p_bar = mk_bar(panel);
    lv_obj_set_width(p_bar, tw);
    lv_obj_set_pos(p_bar, 0, 64);
    p_detail = mk_label(panel, F14, C_MUTED, "");
    lv_obj_set_pos(p_detail, 0, 80);
    label_clip(p_detail, tw);
    p_prompt = mk_label(panel, F24, C_WARN, "");
    lv_obj_set_pos(p_prompt, 0, 114);
    lv_obj_set_width(p_prompt, w);
    lv_label_set_long_mode(p_prompt, LV_LABEL_LONG_WRAP);
    int bw = (w - 2 * 8) / 3;
    for (int i = 0; i < 3; i++) {
        p_btn[i] = mk_btn(panel, NULL, "", i == 0 ? BTN_PRIMARY : BTN_NORMAL);
        lv_obj_set_size(p_btn[i], bw, 60);
        lv_obj_set_pos(p_btn[i], i * (bw + 8), r.h - 22 - 60 - 8 - 60);
        lv_obj_set_style_text_font(p_btn[i], F20, 0);
        lv_obj_add_event_cb(p_btn[i], prompt_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
    }
    p_cancel = mk_btn(panel, LV_SYMBOL_CLOSE, "Cancel routine", BTN_DANGER);
    lv_obj_set_size(p_cancel, w, 56);
    lv_obj_align(p_cancel, LV_ALIGN_BOTTOM_LEFT, 0, 0);
    lv_obj_add_event_cb(p_cancel, cancel_cb, LV_EVENT_CLICKED, NULL);
    p_close = mk_btn(panel, LV_SYMBOL_OK, "Close", BTN_PRIMARY);
    lv_obj_set_size(p_close, w, 56);
    lv_obj_align(p_close, LV_ALIGN_BOTTOM_LEFT, 0, 0);
    lv_obj_add_event_cb(p_close, close_cb, LV_EVENT_CLICKED, NULL);
    vis(panel, false);
}

void nozzle_create(lv_obj_t *parent)
{
    build_temp(parent);
    build_mats(parent);
    build_ext(parent);
    build_pos(parent);
    build_rout(parent);
    build_panel(parent);
}

void nozzle_show(void) { k2core_refresh_status(); }

// ---- update ----
static const char *button_text(const char *a)
{
    if (!strcmp(a, "done")) return "Done";
    if (!strcmp(a, "again")) return "Again";
    if (!strcmp(a, "cancel")) return "Cancel";
    if (!strcmp(a, "cut")) return "Cut";
    return a;
}

static const char *routine_text(const char *name)
{
    for (int i = 0; i < 5; i++) if (!strcmp(ROUTINES[i], name)) return ROUT_TXT[i];
    return name;
}

// the picture for a routine's step
static int step_anim(const printer_t *p)
{
    const char *n = p->uc_name, *st = p->uc_step;
    if (!strcmp(p->uc_state, "failed") && p->uc_slipping) return UCA_SLIP;
    if (!p->uc_running) return UCA_IDLE;
    if (!strcmp(st, "heat")) return UCA_HEAT;
    if (!strcmp(st, "cool") || !strcmp(st, "fan")) return UCA_COOL;
    if (!strcmp(st, "push") || !strcmp(st, "purge")) return UCA_DOWN;
    if (!strcmp(st, "pull")) return UCA_PULL;
    if (!strcmp(st, "check")) return !strcmp(n, "cold_pull") ? UCA_COOL : UCA_UP;
    if (!strcmp(st, "chute")) return UCA_HOME;
    return UCA_IDLE;
}

static void update_panel(const printer_t *p)
{
    bool routine = !strcmp(p->uc_kind, "routine");
    if (routine && p->uc_running && strcmp(last_running_started, p->uc_name)) {
        // a routine started (here or from another client): show it
        panel_dismissed = false;
        copy_str(last_running_started, sizeof last_running_started, p->uc_name);
    }
    if (!p->uc_running) last_running_started[0] = 0;
    if (routine && !strcmp(p->uc_state, "done") && !panel_dismissed) {
        if (!done_at) done_at = now_ms();
        else if (now_ms() - done_at > 6000) panel_dismissed = true;
    } else {
        done_at = 0;
    }
    bool show = routine && !panel_dismissed && p->uc_seen;
    vis(panel, show);
    if (!show) { uca_set(p_anim, UCA_IDLE); return; }
    uca_set(p_anim, step_anim(p));
    uca_temp(p_anim, p->ext_t);
    uca_tick(p_anim);
    char b[160];
    if (p->uc_material[0]) snprintf(b, sizeof b, "%s  " LV_SYMBOL_RIGHT "  %s", routine_text(p->uc_name), p->uc_material);
    else snprintf(b, sizeof b, "%s", routine_text(p->uc_name));
    lbl_set(p_title, b);
    if (p->uc_running) {
        snprintf(b, sizeof b, "Step %d of %d: %s%s", p->uc_stepi + 1, p->uc_nsteps > 0 ? p->uc_nsteps : 1, p->uc_step,
                 p->uc_fan ? "   (part fan on)" : "");
        lbl_color(p_step, C_ACCENT);
    } else if (!strcmp(p->uc_state, "done")) {
        snprintf(b, sizeof b, "Finished");
        lbl_color(p_step, C_OK);
    } else if (p->uc_slipping) {
        snprintf(b, sizeof b, LV_SYMBOL_WARNING " Extruder slipping");
        lbl_color(p_step, C_BAD);
    } else {
        snprintf(b, sizeof b, "%s%s%s", !strcmp(p->uc_state, "failed") ? "Failed" : "Cancelled",
                 p->uc_error[0] ? ": " : "", p->uc_error);
        lbl_color(p_step, !strcmp(p->uc_state, "failed") ? C_BAD : C_WARN);
    }
    lbl_set(p_step, b);
    lv_bar_set_value(p_bar, (int)(p->uc_progress * 1000), LV_ANIM_OFF);
    lbl_set(p_detail, p->uc_detail);
    bool offer = !p->uc_running && (p->uc_offer_unlock || p->uc_offer_guide);
    if (offer) lbl_set(p_prompt, "The gears turn but the filament does not move. Unlock the head and clear it by hand.");
    else lbl_set(p_prompt, p->uc_running ? p->uc_prompt : "");
    lbl_color(p_prompt, offer ? C_BAD : C_WARN);
    int nb = 0;
    if (offer && p->uc_offer_unlock) { btn_set_text(p_btn[nb], LV_SYMBOL_SHUFFLE, "Unlock head"); pb_map[nb] = PB_UNLOCK; vis(p_btn[nb], true); nb++; }
    if (offer && p->uc_offer_guide) { btn_set_text(p_btn[nb], LV_SYMBOL_EYE_OPEN, "Hand guide"); pb_map[nb] = PB_GUIDE; vis(p_btn[nb], true); nb++; }
    for (int i = 0; i < p->uc_nbuttons && p->uc_running; i++) {
        if (!strcmp(p->uc_buttons[i], "cancel")) continue;      // Cancel is the button below
        if (nb >= 3) break;
        btn_set_text(p_btn[nb], NULL, button_text(p->uc_buttons[i]));
        pb_map[nb] = i;
        vis(p_btn[nb], true);
        nb++;
    }
    for (int i = nb; i < 3; i++) vis(p_btn[i], false);
    vis(p_cancel, p->uc_running);
    vis(p_close, !p->uc_running);
}

void nozzle_update(const printer_t *p)
{
    bool ok = p->moon_up && !strcmp(p->klippy, "ready");
    bool k2 = ok && p->k2core_seen;
    bool printing = !strcmp(p->pstate, "printing"), paused = !strcmp(p->pstate, "paused");
    bool moving = p->uc_running;
    char b[160], t1[24];

    // nozzle
    if (ok) fmt_temp(b, sizeof b, (double)p->ext_t, 0); else snprintf(b, sizeof b, "--");
    lbl_set(t_val, b);
    if (p->ext_target > 0) { fmt_temp(t1, sizeof t1, p->ext_target, 0); snprintf(b, sizeof b, LV_SYMBOL_RIGHT " %s " LV_SYMBOL_EDIT, t1); }
    else snprintf(b, sizeof b, "off " LV_SYMBOL_EDIT);
    lbl_set(lv_obj_get_child(t_tgt, 0), b);
    lbl_color(lv_obj_get_child(t_tgt, 0), p->ext_target > 0 ? C_WARN : C_DIM);
    int bar = p->ext_target > 0 ? (int)(p->ext_t / p->ext_target * 1000) : 0;
    lv_bar_set_value(t_bar, bar > 1000 ? 1000 : bar < 0 ? 0 : bar, LV_ANIM_OFF);
    float minc = p->uc_min_c > 0 ? p->uc_min_c : 170;
    // the live temperature decides. k2core_status.unclog.nozzle.can_extrude is a snapshot from
    // the last status answer or event, and heating sends no unclog event: on the printer
    // (2026-10-18) it stayed false after the nozzle was at 230, so Extrude and Retract stayed
    // greyed and every tap on them was dropped without a word. k2core still refuses a cold jog.
    bool cold = p->ext_t < minc;
    if (!ok) snprintf(b, sizeof b, "Printer not ready");
    else if (p->ext_target <= 0) snprintf(b, sizeof b, p->ext_t >= 50 ? "Off, cooling" : "Off");
    else if (p->ext_t < p->ext_target - 3) snprintf(b, sizeof b, "Heating, %.0f%%", (double)(bar / 10));
    else snprintf(b, sizeof b, "At temperature");
    if (ok && p->uc_idle_off_s >= 0 && p->ext_target > 0) {
        size_t l = strlen(b);
        snprintf(b + l, sizeof b - l, ", idle off %d min", (p->uc_idle_off_s + 59) / 60);
    }
    lbl_set(t_state, b);
    if (!ok || (!p->uc_fil_known && !p->k2core_seen && !p->moon_up)) lbl_set(t_sensor, "Toolhead sensor: unknown");
    else lbl_set(t_sensor, p->fil_detected ? "Filament in the toolhead" : "No filament in the toolhead");
    dot_set(t_dot, ok && p->fil_detected);
    const char *why_k2 = !ok ? "the printer is not ready" : !p->k2core_seen ? "k2core is not running" : NULL;
    const char *why_print = printing ? "not while printing" : NULL;
    btn_gate(b_off, why_k2 ? why_k2 : why_print);
    btn_gate(t_tgt, why_k2 ? why_k2 : why_print);

    // material chips: label from k2core's presets, checked when the target matches
    int n = nmats(p);
    for (int i = 0; i < NMAT; i++) {
        vis(mat_btn[i], i < n);
        if (i >= n) continue;
        snprintf(b, sizeof b, "%s\n%.0f%s", mat_name(p, i), loc_temp_shown(mat_hot(p, i)), loc_temp_suffix());
        btn_set_text(mat_btn[i], NULL, b);
        set_chk(mat_btn[i], p->ext_target > 0 && (int)(p->ext_target + 0.5f) == mat_hot(p, i) && i == mat_i);
        btn_gate(mat_btn[i], why_k2 ? why_k2 : why_print);
    }

    // extruder
    char why_cold[48];
    fmt_temp(t1, sizeof t1, minc, 0);
    snprintf(why_cold, sizeof why_cold, "heat to %s first", t1);
    const char *why_jog = why_k2 ? why_k2 : why_print ? why_print : cold ? why_cold :
                          moving ? "something is moving: Stop it first" : NULL;
    btn_gate(b_extrude, why_jog);
    btn_gate(b_retract, why_jog);
    for (int i = 0; i < NLEN; i++) { set_chk(len_btn[i], i == len_i); btn_gate(len_btn[i], why_k2 ? why_k2 : why_print); }
    for (int i = 0; i < NSPD; i++) { set_chk(spd_btn[i], i == spd_i); btn_gate(spd_btn[i], why_k2 ? why_k2 : why_print); }
    if (!p->k2core_seen) snprintf(b, sizeof b, "k2core is not running: these controls need it.");
    else if (printing) snprintf(b, sizeof b, "Printing: read only.");
    else if (cold && ok) { fmt_temp(t1, sizeof t1, minc, 0); snprintf(b, sizeof b, "Heat to %s first.", t1); }
    else if (moving && strcmp(p->uc_kind, "routine")) {
        const char *what = !strcmp(p->uc_kind, "home") ? "Homing" : !strcmp(p->uc_name, "extrude") ? "Extruding" :
                           !strcmp(p->uc_name, "retract") ? "Retracting" : !strcmp(p->uc_name, "purge") ? "Moving to the purge chute" :
                           "Moving to the front";
        snprintf(b, sizeof b, "%s%s%s", what, p->uc_detail[0] ? ": " : "...", p->uc_detail);
    }
    else b[0] = 0;
    // a recent error or refusal wins for 20 s
    bool err = last_err[0] && now_ms() - last_err_at < 20000;
    lbl_set(e_note, err ? last_err : b);
    lbl_color(e_note, err ? C_BAD : C_WARN);
    vis(b_stop, moving);

    // positions: purge chute while paused too; access and home only when idle
    bool homed = strchr(p->homed, 'x') && strchr(p->homed, 'y') && strchr(p->homed, 'z');
    bool idle = k2 && !printing && !paused;
    const char *why_busy = moving ? "something is moving: Stop it first" : NULL;
    const char *why_idle = why_k2 ? why_k2 : printing ? "not while printing" : paused ? "not while paused" : why_busy;
    btn_gate(b_chute, why_k2 ? why_k2 : why_print ? why_print : !homed ? "home the printer first" : why_busy);
    vis(b_access, !paused && !printing);
    vis(b_home, !paused && !printing);
    vis(b_unlock, !paused && !printing);
    btn_gate(b_access, why_idle ? why_idle : !homed ? "home the printer first" : NULL);
    btn_gate(b_home, why_idle ? why_idle : homed ? "already homed" : NULL);
    // Unlock head works without k2core too (plain M84), never during a print
    btn_gate(b_unlock, !ok ? "the printer is not ready" : printing || paused ? "not during a print" : why_busy);
    if (paused) lbl_set(pos_note, "Paused: the head stays put except the purge chute.");
    else if (printing) lbl_set(pos_note, "Locked while printing.");
    else lbl_set(pos_note, "");
    vis(pos_note, paused || printing);

    // routines: idle only
    snprintf(b, sizeof b, "Routines  " LV_SYMBOL_RIGHT "  %s", n > 0 ? mat_name(p, mat_i < n ? mat_i : 0) : "");
    for (char *c = b; *c; c++) *c = (char)toupper((unsigned char)*c);
    lbl_set(rout_title, b);
    for (int i = 0; i < 5; i++) {
        vis(r_btn[i], idle || !k2);
        const char *why = why_idle;
        if (!why && (i == 1 || i == 3) && !homed) why = "home the printer first";              // purge and cut move the head
        if (!why && i == 2 && mat_pull(p, mat_i < n ? mat_i : 0) <= 0) why = "no cold pull for this material (it stretches): use Pull out";
        btn_gate(r_btn[i], why);
    }
    vis(b_guide, idle || !k2);
    if (printing) lbl_set(rout_note, "Printing: this screen is read only. Tune the nozzle from Temps.");
    else if (paused) lbl_set(rout_note, "Paused: only heat and extruder jogs (at the purge chute) until you resume or cancel.");
    else lbl_set(rout_note, "");
    vis(rout_note, k2 && (printing || paused));

    update_panel(p);

    // events carry progress; ask once a second while something runs in case one is lost
    if (moving && now_ms() - last_poll > 1000) { last_poll = now_ms(); k2core_refresh_status(); }
}

// "Nozzle hot, 214°" in the status bar after leaving this screen with the nozzle hot.
bool nozzle_hot_chip(const printer_t *p, char *out, size_t n)
{
    bool hot = p->ext_target > 0 || p->ext_t >= 50;
    if (!hot) heated_here = false;
    if (!hot || !p->moon_up || ui_busy(p) || ui_current() == SCR_NOZZLE) return false;
    if (!heated_here && p->uc_idle_off_s < 0 && !p->uc_running) return false;
    char t[24];
    fmt_temp(t, sizeof t, (double)p->ext_t, 0);
    snprintf(out, n, LV_SYMBOL_WARNING " Nozzle hot, %s", t);
    return true;
}

// for the desktop test: the screen's buttons by name, so it can tap them through the touch path
lv_obj_t *nozzle_obj(const char *id)
{
    static const struct { const char *id; lv_obj_t **o; } T[] = {
        { "off", &b_off }, { "target", &t_tgt }, { "extrude", &b_extrude }, { "retract", &b_retract }, { "stop", &b_stop },
        { "chute", &b_chute }, { "access", &b_access }, { "home", &b_home }, { "cancel", &p_cancel }, { "close", &p_close },
        { "unlock", &b_unlock }, { "guide", &b_guide },
    };
    for (size_t i = 0; i < sizeof T / sizeof T[0]; i++) if (!strcmp(T[i].id, id)) return *T[i].o;
    int n = id[0] ? atoi(id + strcspn(id, "0123456789")) : 0;
    if (!strncmp(id, "mat", 3) && n < NMAT) return mat_btn[n];
    if (!strncmp(id, "len", 3) && n < NLEN) return len_btn[n];
    if (!strncmp(id, "spd", 3) && n < NSPD) return spd_btn[n];
    if (!strncmp(id, "rout", 4) && n < 5) return r_btn[n];
    if (!strncmp(id, "prompt", 6) && n < 3) return p_btn[n];
    return NULL;
}
