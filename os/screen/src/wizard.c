// Guided filament loading and unloading for the external spool holder: one step at a
// time, Next when the printer confirms the step (the toolhead's filament switch, k2core's
// load/unload progress), with a small animated picture of what to do. The K2 feeds the
// spool holder through the same hub as the CFS, so the CFS filament has to be out of the
// toolhead first, the printer has to know what is on the holder (that sets the load
// temperature), and k2core switches CFS printing off for jobs that need the holder.
//
// The steps send only k2core_cfs_action (load, unload, cancel, enable, disable) and open
// the profile picker; everything the printer does is Creality's own LOAD_MATERIAL /
// QUIT_MATERIAL macros, run by k2core one step at a time (os/core/API.md).
#include "ui.h"
#include "k2core.h"
#include "moon.h"
#include "fx.h"
#include <ctype.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

enum { W_LOAD, W_UNLOAD };

// load steps
enum { L_INTRO, L_HANG, L_FEED, L_MATERIAL, L_LOAD, L_DONE, L_COUNT };
// unload steps
enum { U_INTRO, U_RELEASE, U_PULL, U_DONE, U_COUNT };

typedef struct {
    int kind, step, nsteps;
    lv_obj_t *bg, *body, *dots[L_COUNT], *title, *text, *status, *act, *back, *next, *stop;
    // the picture
    lv_obj_t *scene, *printer, *hub, *tube, *tube2, *head, *nozzle, *glow, *drip, *spool, *spoke, *bead, *cfs, *caption;
    lv_point_precise_t path[4];     // spool -> inlet -> hub -> toolhead
    lv_point_precise_t path2[2];    // hub -> toolhead (drawn as its own line so it can light up)
    lv_timer_t *tick;
    uint32_t step_at;               // when the step opened
    bool op_sent;                   // we started k2core's op in this step
    bool op_finished;               // it reported done since
    bool unload_done;               // the intro's unload finished
    bool fil_at_open;               // sensor state when the step opened
    bool heated;                    // the feed step heated the nozzle (cooled again on close unless a load ran)
    int anim_mode;                  // 0 none, 1 spool turning, 2 bead travelling, 3 purging, 4 bead leaving
    float bead_t;
} wiz_t;

// a loading temperature for what is on the holder: the type decides, TPU and the like a
// little hotter than their middle so soft filament feeds; LOAD_MATERIAL sets its own later
static int load_temp(const printer_t *p)
{
    const char *t = "";
    for (int i = 0; i < p->nbox; i++)
        if (p->box[i].type == 1 && p->box[i].nslots) t = p->box[i].slot[0].type;
    char u[24];
    copy_str(u, sizeof u, t);
    for (char *c = u; *c; c++) *c = (char)toupper((unsigned char)*c);
    if (strstr(u, "TPU") || strstr(u, "TPE") || strstr(u, "FLEX")) return 230;
    if (strstr(u, "PETG") || strstr(u, "PET")) return 240;
    if (strstr(u, "ABS") || strstr(u, "ASA")) return 250;
    if (strstr(u, "PA") || strstr(u, "PC") || strstr(u, "NYLON")) return 270;
    return 215;
}

static wiz_t *wiz;   // one at a time

// ---- the picture --------------------------------------------------------------------

static lv_obj_t *rect(lv_obj_t *parent, int x, int y, int w, int h, uint32_t color, int radius)
{
    lv_obj_t *o = mk_box(parent);
    lv_obj_set_pos(o, x, y);
    lv_obj_set_size(o, w, h);
    lv_obj_set_style_bg_opa(o, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(o, lv_color_hex(color), 0);
    lv_obj_set_style_radius(o, radius, 0);
    return o;
}

static lv_obj_t *line(lv_obj_t *parent, lv_point_precise_t *pts, int n, uint32_t color, int w)
{
    lv_obj_t *l = lv_line_create(parent);
    lv_line_set_points(l, pts, (uint32_t)n);
    lv_obj_set_style_line_color(l, lv_color_hex(color), 0);
    lv_obj_set_style_line_width(l, w, 0);
    lv_obj_set_style_line_rounded(l, true, 0);
    return l;
}

static void bead_at(wiz_t *w, float t)
{
    // t 0..1 along path[0..3]
    float seg = t * 3;
    int i = (int)seg;
    if (i > 2) i = 2;
    float f = seg - i;
    float x = (float)w->path[i].x + ((float)w->path[i + 1].x - (float)w->path[i].x) * f;
    float y = (float)w->path[i].y + ((float)w->path[i + 1].y - (float)w->path[i].y) * f;
    lv_obj_set_pos(w->bead, (int)x - 6, (int)y - 6);
}

static void anim_cb(void *var, int32_t v)
{
    wiz_t *w = var;
    switch (w->anim_mode) {
    case 1:   // the spool turns: a short arc runs around it
        lv_arc_set_angles(w->spoke, (uint16_t)(v * 360 / 1000), (uint16_t)(v * 360 / 1000 + 70));
        break;
    case 2:   // filament travels spool -> toolhead
        bead_at(w, v / 1000.0f);
        lv_arc_set_angles(w->spoke, (uint16_t)(v * 360 / 1000), (uint16_t)(v * 360 / 1000 + 70));
        break;
    case 4:   // and back out
        bead_at(w, 1 - v / 1000.0f);
        lv_arc_set_angles(w->spoke, (uint16_t)(360 - v * 360 / 1000), (uint16_t)(360 - v * 360 / 1000 + 70));
        break;
    case 3: { // purge: the nozzle glows and a strand grows below it
        int o = v < 500 ? v / 2 : (1000 - v) / 2;   // 0..250
        lv_obj_set_style_bg_opa(w->glow, (lv_opa_t)(60 + o / 2), 0);
        lv_obj_set_height(w->drip, 4 + v * 40 / 1000);
        break;
    }
    default: break;
    }
}

static void set_anim(wiz_t *w, int mode, uint32_t ms)
{
    lv_anim_delete(w, anim_cb);
    w->anim_mode = mode;
    vis(w->bead, mode == 2 || mode == 4);
    vis(w->drip, mode == 3);
    if (mode == 3) {
        vis(w->glow, true);
    } else {
        vis(w->glow, false);
        lv_obj_set_style_bg_opa(w->glow, 60, 0);
    }
    if (!mode) return;
    lv_anim_t a;
    lv_anim_init(&a);
    lv_anim_set_var(&a, w);
    lv_anim_set_exec_cb(&a, anim_cb);
    lv_anim_set_values(&a, 0, 1000);
    lv_anim_set_duration(&a, ms);
    lv_anim_set_repeat_count(&a, LV_ANIM_REPEAT_INFINITE);
    lv_anim_set_repeat_delay(&a, mode == 2 || mode == 4 ? 500 : 0);
    lv_anim_start(&a);
}

// highlight a part: accent border on/off
static void mark(lv_obj_t *o, bool on)
{
    lv_obj_set_style_border_width(o, on ? 2 : 0, 0);
    lv_obj_set_style_border_color(o, lv_color_hex(C_ACCENT), 0);
}

static void scene_build(wiz_t *w, lv_obj_t *parent, int x, int y, int sw, int sh)
{
    // a back view of the printer: the CFS hub on top, the toolhead inside, the spool
    // holder on the right. Proportions, not a drawing.
    lv_obj_t *s = mk_box(parent);
    lv_obj_set_pos(s, x, y);
    lv_obj_set_size(s, sw, sh);
    lv_obj_set_style_radius(s, 12, 0);
    lv_obj_set_style_bg_opa(s, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(s, lv_color_hex(C_BG_DEEP), 0);
    w->scene = s;
    int px = 16, py = 54, pw = sw * 58 / 100, ph = sh - py - 14;
    w->printer = rect(s, px, py, pw, ph, C_PANEL3, 10);
    // the CFS unit sits on the printer
    w->cfs = rect(s, px + 8, py - 30, pw / 2 - 8, 28, C_ELEV, 6);
    for (int i = 0; i < 4; i++) rect(w->cfs, 6 + i * 11, 7, 7, 14, (uint32_t[]){ 0xff1e1e, 0x3ddf57, 0x1b04ae, 0x5d7188 }[i], 2);
    lv_obj_t *cl = mk_label(s, F12, C_DIM, "CFS");
    lv_obj_set_pos(cl, px + 8, py - 46);
    // the hub: where the CFS tubes and the spool holder's tube meet
    int hx = px + pw * 2 / 3, hy = py - 14;
    w->hub = rect(s, hx - 12, hy - 8, 24, 16, C_GRID, 4);
    lv_obj_t *hl = mk_label(s, F12, C_DIM, "inlet");
    lv_obj_set_pos(hl, hx - 14, hy - 26);
    // the toolhead and nozzle inside
    int tx = px + pw / 2, ty = py + ph / 2 - 10;
    w->head = rect(s, tx - 14, ty, 28, 30, C_ELEV, 4);
    w->nozzle = rect(s, tx - 4, ty + 30, 8, 10, C_MUTED, 1);
    w->glow = rect(s, tx - 16, ty + 22, 32, 26, C_NOZZLE, 13);
    lv_obj_set_style_bg_opa(w->glow, 60, 0);
    lv_obj_move_to_index(w->glow, lv_obj_get_index(w->head));
    w->drip = rect(s, tx - 2, ty + 40, 4, 4, C_ACCENT, 2);
    // the spool on its holder, outside on the right
    int cx = px + pw + (sw - px - pw) / 2, cy = py + 30, r = 26;
    w->spool = rect(s, cx - r, cy - r, 2 * r, 2 * r, C_ELEV, r);
    lv_obj_set_style_border_width(w->spool, 7, 0);
    lv_obj_set_style_border_color(w->spool, lv_color_hex(0x7c5cff), 0);
    lv_obj_set_style_border_opa(w->spool, LV_OPA_COVER, 0);
    rect(s, cx - 5, cy - 5, 10, 10, C_BG_DEEP, 5);
    w->spoke = lv_arc_create(s);
    lv_obj_remove_style_all(w->spoke);
    lv_obj_set_size(w->spoke, 2 * r, 2 * r);
    lv_obj_set_pos(w->spoke, cx - r, cy - r);
    lv_arc_set_bg_angles(w->spoke, 0, 0);
    lv_arc_set_angles(w->spoke, 0, 70);
    lv_obj_set_style_arc_width(w->spoke, 7, LV_PART_INDICATOR);
    lv_obj_set_style_arc_color(w->spoke, lv_color_hex(0xc7b6ff), LV_PART_INDICATOR);
    lv_obj_set_style_arc_rounded(w->spoke, true, LV_PART_INDICATOR);
    lv_obj_remove_flag(w->spoke, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_t *sl = mk_label(s, F12, C_DIM, "spool holder");
    lv_obj_set_pos(sl, cx - 36, cy + r + 6);
    // the tube: spool -> inlet -> hub -> toolhead
    w->path[0] = (lv_point_precise_t){ cx, cy };
    w->path[1] = (lv_point_precise_t){ hx + 30, hy };
    w->path[2] = (lv_point_precise_t){ hx, hy };
    w->path[3] = (lv_point_precise_t){ tx, ty + 2 };
    w->tube = line(s, w->path, 3, C_GRID, 4);
    w->path2[0] = w->path[2];
    w->path2[1] = w->path[3];
    w->tube2 = line(s, w->path2, 2, C_GRID, 4);
    lv_obj_move_to_index(w->tube2, lv_obj_get_index(w->head));
    w->bead = rect(s, 0, 0, 12, 12, C_ACCENT, 6);
    w->caption = mk_label(s, F12, C_MUTED, "");
    lv_obj_set_pos(w->caption, 10, sh - 20);
    lv_obj_set_width(w->caption, sw - 20);
    lv_label_set_long_mode(w->caption, LV_LABEL_LONG_DOT);
    vis(w->bead, false);
    vis(w->drip, false);
    vis(w->glow, false);
}

// ---- the steps ----------------------------------------------------------------------

static const char *rack_desc(const printer_t *p, char *b, size_t n)
{
    // what the printer thinks is on the holder: k2ctl's bay first (it has names), then the
    // raw code Klipper reports
    for (int i = 0; i < p->nbox; i++) {
        if (p->box[i].type != 1 || !p->box[i].nslots) continue;
        const cfs_slot_t *s = &p->box[i].slot[0];
        if (s->type[0] || s->name[0]) {
            if (s->name[0] && strstr(s->name, s->type)) snprintf(b, n, "%s", s->name);
            else snprintf(b, n, "%s %s", s->type, s->name);
            return b;
        }
    }
    if (p->rack_known) { snprintf(b, n, "material code %s", p->rack_code); return b; }
    return NULL;
}

static bool cfs_in_head(const printer_t *p)
{
    // CFS filament is (probably) in the toolhead: a bay is feeding, or the box module
    // says so while CFS printing is on
    return p->cfs_active[0] || (p->box_filament == 1 && p->cfs_enable != 0 && p->fil_detected);
}

static void op_started(void *ud, const char *err)
{
    wiz_t *w = ud;
    if (w != wiz) return;
    if (err) {
        w->op_sent = false;
        lbl_set(w->status, err);
        lbl_color(w->status, C_BAD);
        set_enabled(w->act, true);
    }
}

static void act_cb(lv_event_t *e);
static void show_step(wiz_t *w);

static void set_text(wiz_t *w, const char *title, const char *text)
{
    lbl_set(w->title, title);
    lbl_set(w->text, text);
}

static void set_action(wiz_t *w, const char *icon, const char *label, int kind)
{
    vis(w->act, label != NULL);
    if (label) {
        btn_set_text(w->act, icon, label);
        btn_set_kind(w->act, kind);
        set_enabled(w->act, true);
    }
}

static void status_set(wiz_t *w, uint32_t color, const char *fmt, ...)
{
    char b[240];
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(b, sizeof b, fmt, ap);
    va_end(ap);
    lbl_set(w->status, b);
    lbl_color(w->status, color);
}

// per-tick: live checks decide the status line, Next, and the picture
static void refresh(wiz_t *w)
{
    printer_t p;
    state_get(&p);
    bool idle = !ui_busy(&p) && !p.prep_running;
    uint32_t age = now_ms() - w->step_at;
    bool op_ours = w->op_sent && (p.op_running || !strcmp(p.op_stage, "done") || !strcmp(p.op_stage, "failed") || !strcmp(p.op_stage, "aborted"));
    if (w->op_sent && !p.op_running && w->op_sent && op_ours && strcmp(p.op_stage, "running")) w->op_finished = true;
    bool next_ok = true;
    const char *next_label = "Next";
    char rb[96];

    // a running op: progress on the status line, Stop instead of Back
    if (w->op_sent && p.op_running) {
        const char *step = p.op_step[0] ? p.op_step : "starting";
        if (!strncmp(step, "BOX_LOAD_MATERIAL_", 18)) step += 18;
        else if (!strncmp(step, "BOX_QUIT_MATERIAL", 17)) step = "retracting to the CFS";
        else if (!strcmp(step, "LOAD_MATERIAL")) step = "heating, then pushing filament through";
        else if (!strcmp(step, "QUIT_MATERIAL")) step = "heating, cutting, pulling back";
        status_set(w, C_ACCENT, "%s  %d/%d   nozzle %.0f" DEG " / %.0f" DEG, step, p.op_done + 1, p.op_steps, (double)p.ext_t, (double)p.ext_target);
        set_enabled(w->act, false);
        vis(w->stop, true);
        vis(w->back, false);
        set_enabled(w->next, false);
        return;
    }
    vis(w->stop, false);
    vis(w->back, w->step > 0);

    if (w->kind == W_LOAD) switch (w->step) {
    case L_INTRO:
        if (!p.k2core_seen) { status_set(w, C_BAD, "k2core is not running on the printer: the guide can show the steps but not run them."); next_ok = true; break; }
        if (!idle) { status_set(w, C_WARN, "The printer is busy (%s). Wait for it to finish first.", p.pstate); next_ok = false; break; }
        if (w->op_finished && !strcmp(p.op_stage, "done")) { w->unload_done = true; }
        if (w->op_finished && strcmp(p.op_stage, "done")) { status_set(w, C_BAD, "Unload %s: %s", p.op_stage, p.op_error); w->op_sent = w->op_finished = false; set_enabled(w->act, true); next_ok = false; break; }
        if (cfs_in_head(&p) && !w->unload_done) {
            status_set(w, C_WARN, "CFS filament is in the toolhead%s%s. It has to go back to the CFS first.",
                       p.cfs_active[0] ? ": bay " : "", p.cfs_active[0] ? p.cfs_active : "");
            set_action(w, LV_SYMBOL_UP, "Unload it to the CFS", BTN_PRIMARY);
            next_ok = false;
        } else {
            status_set(w, C_OK, LV_SYMBOL_OK "  The toolhead is clear%s. Ready to go.", p.fil_detected ? " of CFS filament" : "");
            set_action(w, NULL, NULL, 0);
        }
        break;
    case L_HANG:
        break;
    case L_FEED: {
        int want = load_temp(&p);
        if (p.fil_detected && !w->fil_at_open) {
            status_set(w, C_OK, LV_SYMBOL_OK "  The toolhead sees the filament.");
            set_action(w, NULL, NULL, 0);
            if (w->anim_mode != 0) { set_anim(w, 0, 0); bead_at(w, 1); vis(w->bead, true); lv_obj_set_style_line_color(w->tube, lv_color_hex(C_ACCENT), 0); lv_obj_set_style_line_color(w->tube2, lv_color_hex(C_ACCENT), 0); }
        } else if (p.fil_detected) {
            status_set(w, C_WARN, "The toolhead switch already reads filament. Push the new filament until it stops, then go on.");
            set_action(w, NULL, NULL, 0);
        } else {
            // the switch sits behind the extruder gears: when the end stops at the gears it is
            // not seen yet, and the extruder has to pull it the last bit (hot, slowly)
            if (p.ext_t < 185 && p.ext_target < 180) {
                status_set(w, C_MUTED, "Waiting for the toolhead switch...   %lu s.   Stopped short at the extruder? "
                           "Heat the nozzle, then let the extruder pull it in.", (unsigned long)(age / 1000));
                char lbl[48];
                snprintf(lbl, sizeof lbl, "Heat the nozzle to %d" DEG, want);
                set_action(w, LV_SYMBOL_CHARGE, lbl, BTN_NORMAL);
            } else if (p.ext_t < 185) {
                status_set(w, C_MUTED, "Heating: %.0f" DEG " of %.0f" DEG "...  then the extruder can pull the filament in.", (double)p.ext_t, (double)p.ext_target);
                set_action(w, LV_SYMBOL_CHARGE, "Heating...", BTN_NORMAL);
                set_enabled(w->act, false);
            } else {
                status_set(w, C_MUTED, "Nozzle %.0f" DEG ". Hold the filament against the gears and tap: the extruder pulls 20 mm, slowly. "
                           "Repeat until the switch sees it.", (double)p.ext_t);
                set_action(w, LV_SYMBOL_DOWN, "Pull 20 mm in with the extruder", BTN_PRIMARY);
            }
            next_ok = age > 20000;
            if (next_ok) next_label = "Next anyway";
            if (w->anim_mode != 2) { set_anim(w, 2, 2600); lv_obj_set_style_line_color(w->tube, lv_color_hex(C_GRID), 0); lv_obj_set_style_line_color(w->tube2, lv_color_hex(C_GRID), 0); }
        }
        break;
    }
    case L_MATERIAL:
        if (rack_desc(&p, rb, sizeof rb)) status_set(w, C_OK, LV_SYMBOL_OK "  Spool holder: %s", rb);
        else { status_set(w, C_WARN, "The printer does not know what is on the holder. It will heat for the last material it saw."); }
        lv_obj_set_style_border_color(w->spool, lv_color_hex(p.rack_color ? p.rack_color : 0x7c5cff), 0);
        break;
    case L_LOAD:
        if (w->op_finished && !strcmp(p.op_stage, "done")) {
            status_set(w, C_OK, LV_SYMBOL_OK "  Loaded. Fresh filament came out of the nozzle.");
            set_action(w, NULL, NULL, 0);
            if (w->anim_mode != 0) set_anim(w, 0, 0);
        } else if (w->op_finished) {
            status_set(w, C_BAD, "Load %s: %s", p.op_stage, p.op_error[0] ? p.op_error : "stopped");
            set_action(w, LV_SYMBOL_REFRESH, "Try again", BTN_PRIMARY);
            w->op_sent = w->op_finished = false;
            next_ok = false;
            if (w->anim_mode != 0) set_anim(w, 0, 0);
        } else {
            // LOAD_MATERIAL does nothing at all when the switch is empty (it "finishes" in
            // seconds without heating), so the button waits for the switch
            if (!p.fil_detected) {
                status_set(w, C_WARN, "The toolhead switch reads no filament, and the printer only loads what its switch sees. "
                           "Go back a step and let the extruder pull it in.");
                set_enabled(w->act, false);
            } else {
                status_set(w, C_MUTED, "Heats the nozzle for the holder's material, then pushes filament through until the old colour is gone.");
                if (!w->op_sent) set_enabled(w->act, true);
            }
            next_ok = false;
        }
        break;
    case L_DONE:
        if (p.cfs_enable == 0) { status_set(w, C_OK, LV_SYMBOL_OK "  Prints feed from the spool holder until CFS printing is switched back on."); set_action(w, LV_SYMBOL_LIST, "Switch CFS printing back on", BTN_NORMAL); }
        else { status_set(w, C_MUTED, "CFS printing is on: k2core turns it off by itself for a TPU job and on again after. Or switch it off now for every print."); set_action(w, LV_SYMBOL_LIST, "Print from the spool holder only", BTN_NORMAL); }
        next_label = "Finish";
        break;
    }
    else switch (w->step) {
    case U_INTRO:
        if (!p.k2core_seen) { status_set(w, C_BAD, "k2core is not running on the printer: the guide can show the steps but not run them."); break; }
        if (!idle) { status_set(w, C_WARN, "The printer is busy (%s). Wait for it to finish first.", p.pstate); next_ok = false; break; }
        if (rack_desc(&p, rb, sizeof rb)) status_set(w, C_MUTED, "On the holder: %s.  Toolhead switch: %s.", rb, p.fil_detected ? "filament" : "empty");
        else status_set(w, C_MUTED, "Toolhead switch: %s.", p.fil_detected ? "filament" : "empty");
        break;
    case U_RELEASE:
        if (w->op_finished && !strcmp(p.op_stage, "done")) { status_set(w, C_OK, LV_SYMBOL_OK "  Cut and released. The filament is free to pull."); set_action(w, NULL, NULL, 0); if (w->anim_mode != 0) set_anim(w, 0, 0); }
        else if (w->op_finished) { status_set(w, C_BAD, "Unload %s: %s", p.op_stage, p.op_error[0] ? p.op_error : "stopped"); set_action(w, LV_SYMBOL_REFRESH, "Try again", BTN_PRIMARY); w->op_sent = w->op_finished = false; next_ok = false; if (w->anim_mode != 0) set_anim(w, 0, 0); }
        else { status_set(w, C_MUTED, "Heats the nozzle, cuts the filament at the toolhead and pulls the end back out of the extruder."); next_ok = false; }
        break;
    case U_PULL:
        if (!p.fil_detected) { status_set(w, C_OK, LV_SYMBOL_OK "  The toolhead switch is clear."); if (w->anim_mode != 0) { set_anim(w, 0, 0); } }
        else { status_set(w, C_MUTED, "Waiting for the toolhead switch to clear...   %lu s", (unsigned long)(age / 1000)); next_ok = age > 20000; if (next_ok) next_label = "Next anyway"; if (w->anim_mode != 4) set_anim(w, 4, 2600); }
        break;
    case U_DONE:
        if (p.cfs_enable == 0) { status_set(w, C_WARN, "CFS printing is off. Switch it on again to print from the CFS bays."); set_action(w, LV_SYMBOL_LIST, "Switch CFS printing on", BTN_PRIMARY); }
        else { status_set(w, C_OK, LV_SYMBOL_OK "  CFS printing is on."); set_action(w, NULL, NULL, 0); }
        next_label = "Finish";
        break;
    }
    set_enabled(w->next, next_ok);
    btn_set_text(w->next, NULL, next_label);
    char cap[64];
    snprintf(cap, sizeof cap, "nozzle %.0f" DEG "    switch: %s    CFS printing: %s", (double)p.ext_t,
             p.fil_detected ? "filament" : "empty", p.cfs_enable == 0 ? "off" : p.cfs_enable == 1 ? "on" : "?");
    lbl_set(w->caption, cap);
}

static void tick_cb(lv_timer_t *t)
{
    wiz_t *w = lv_timer_get_user_data(t);
    refresh(w);
    // k2core sends events, but a lost one would leave the guide waiting
    static uint32_t last_ask;
    if (w->op_sent && !w->op_finished && now_ms() - last_ask > 3000) { last_ask = now_ms(); k2core_refresh_status(); }
}

static void show_step(wiz_t *w)
{
    w->step_at = now_ms();
    w->op_sent = w->op_finished = false;
    printer_t p;
    state_get(&p);
    w->fil_at_open = p.fil_detected;
    for (int i = 0; i < w->nsteps; i++) {
        lv_obj_set_style_bg_color(w->dots[i], lv_color_hex(i < w->step ? C_OK : i == w->step ? C_ACCENT : C_GRID), 0);
    }
    mark(w->spool, false); mark(w->hub, false); mark(w->head, false); mark(w->cfs, false);
    lv_obj_set_style_line_color(w->tube, lv_color_hex(C_GRID), 0);
    lv_obj_set_style_line_color(w->tube2, lv_color_hex(C_GRID), 0);
    set_action(w, NULL, NULL, 0);
    set_anim(w, 0, 0);
    char step[24];
    snprintf(step, sizeof step, "Step %d of %d", w->step + 1, w->nsteps);
    if (w->kind == W_LOAD) switch (w->step) {
    case L_INTRO:
        set_text(w, "Load from the spool holder",
                 "The spool holder on the back feeds the toolhead through the CFS hub, bypassing the CFS bays. "
                 "Use it for TPU and anything else the CFS cannot feed. Only one filament fits in the toolhead, "
                 "so any CFS filament goes back to its bay first.");
        mark(w->cfs, true); mark(w->hub, true);
        break;
    case L_HANG:
        set_text(w, "Hang the spool",
                 "Put the spool on the holder at the back so the filament comes off the top of the spool and "
                 "runs straight into the inlet tube without crossing itself. Snip the end at an angle.");
        mark(w->spool, true);
        set_anim(w, 1, 2400);
        break;
    case L_FEED:
        set_text(w, "Push the filament in",
                 "Push the end into the spool holder's inlet tube and keep pushing, through the hub on top "
                 "and down to the toolhead, about an arm's length, until it stops at the extruder gears. "
                 "The switch is behind the gears, so if it is not seen yet, heat and let the extruder pull it in. "
                 "TPU: push slowly so it does not fold.");
        mark(w->hub, true); mark(w->head, true);
        set_anim(w, 2, 2600);
        break;
    case L_MATERIAL:
        set_text(w, "Tell the printer what it is",
                 "The holder's material sets the loading temperature and what the print checks against. "
                 "Pick the spool from the profiles (a TPU profile for TPU).");
        set_action(w, LV_SYMBOL_EDIT, "Choose the filament", BTN_PRIMARY);
        mark(w->spool, true);
        break;
    case L_LOAD:
        set_text(w, "Load it",
                 "The printer heats the nozzle for the holder's material, moves to the purge spot and pushes "
                 "filament through until the new colour comes out clean. Keep hands away from the nozzle.");
        set_action(w, LV_SYMBOL_PLAY, "Start loading", BTN_PRIMARY);
        mark(w->head, true);
        break;
    case L_DONE:
        set_text(w, "Ready to print",
                 "The spool holder is loaded. A job sliced for TPU prints from it automatically: k2core turns "
                 "CFS printing off for that job (BOX_ENABLE_CFS_PRINT) and back on afterwards. To unload, open "
                 "this guide's other half from the CFS page.");
        break;
    }
    else switch (w->step) {
    case U_INTRO:
        set_text(w, "Unload the spool holder",
                 "Takes the spool holder's filament back out: the printer heats, cuts at the toolhead and "
                 "releases the end, then you pull the rest out through the tube by hand.");
        mark(w->spool, true); mark(w->head, true);
        break;
    case U_RELEASE:
        set_text(w, "Heat, cut and release",
                 "The toolhead heats for the loaded material, the cutter snips the filament and the extruder "
                 "backs the end out of its gears. Nothing to do but wait.");
        set_action(w, LV_SYMBOL_PLAY, "Release it", BTN_PRIMARY);
        mark(w->head, true);
        break;
    case U_PULL:
        set_text(w, "Pull it out",
                 "Pull the filament back out of the inlet tube from the spool side, steadily, and wind it onto "
                 "the spool. A short stub stays in the toolhead's cutter and purges with the next load.");
        mark(w->spool, true);
        break;
    case U_DONE:
        set_text(w, "Done",
                 "The holder is empty. If CFS printing was switched off for the holder, switch it back on so "
                 "the next job feeds from the bays.");
        mark(w->cfs, true);
        break;
    }
    (void)step;
    refresh(w);
}

// for the desktop screenshot script: jump to a step, press its action button
void ui_guide_step(int step)
{
    if (!wiz || step < 0 || step >= wiz->nsteps) return;
    wiz->step = step;
    show_step(wiz);
}

void ui_guide_act(void)
{
    if (!wiz || lv_obj_has_flag(wiz->act, LV_OBJ_FLAG_HIDDEN)) return;
    lv_obj_send_event(wiz->act, LV_EVENT_CLICKED, NULL);
}

static void on_act_done(void *ud, const char *err)
{
    wiz_t *w = ud;
    if (w != wiz) return;
    if (err) { status_set(w, C_BAD, "%s", err); set_enabled(w->act, true); }
    else k2core_refresh_status();
}

static void act_cb(lv_event_t *e)
{
    wiz_t *w = lv_event_get_user_data(e);
    printer_t p;
    state_get(&p);
    set_enabled(w->act, false);
    if (w->kind == W_LOAD) switch (w->step) {
    case L_INTRO:  w->op_sent = true; w->op_finished = false; k2core_cfs_action_cb("EXT", "unload", op_started, w); break;
    case L_FEED: {
        char g[160];
        if (p.ext_t < 185 && p.ext_target < 180) {
            snprintf(g, sizeof g, "M104 S%d", load_temp(&p));
            w->heated = true;
        } else {
            // relative extrude, slow (4 mm/s) so soft filament is not folded by the gears
            snprintf(g, sizeof g, "SAVE_GCODE_STATE NAME=k2feed\nM83\nG1 E20 F240\nRESTORE_GCODE_STATE NAME=k2feed");
        }
        moon_gcode(g);
        set_enabled(w->act, true);
        break;
    }
    case L_MATERIAL: {
        set_enabled(w->act, true);
        // the external holder as k2ctl lists it (box type 1), so the picker posts to the right ids
        int box = 0, slot = 0;
        for (int i = 0; i < p.nbox; i++) if (p.box[i].type == 1) { box = p.box[i].id; slot = p.box[i].nslots ? p.box[i].slot[0].id : 0; }
        if (!p.k2ctl_up) { status_set(w, C_BAD, "Choosing a profile goes through k2ctl, which is not reachable."); break; }
        ui_pick_profile(box, slot, "EXT");
        break;
    }
    case L_LOAD:   w->op_sent = true; w->op_finished = false; w->heated = false; set_anim(w, 3, 1800); k2core_cfs_action_cb("EXT", "load", op_started, w); break;
    case L_DONE:   k2core_cfs_action_cb("EXT", p.cfs_enable == 0 ? "enable" : "disable", on_act_done, w); break;
    }
    else switch (w->step) {
    case U_RELEASE: w->op_sent = true; w->op_finished = false; set_anim(w, 3, 1800); k2core_cfs_action_cb("EXT", "unload", op_started, w); break;
    case U_DONE:    k2core_cfs_action_cb("EXT", "enable", on_act_done, w); break;
    }
}

static void stop_cb(lv_event_t *e)
{
    wiz_t *w = lv_event_get_user_data(e);
    k2core_cfs_action("EXT", "cancel");
    status_set(w, C_WARN, "Stopping after the current step and turning the heaters off...");
}

static void next_cb(lv_event_t *e)
{
    wiz_t *w = lv_event_get_user_data(e);
    if (w->step + 1 >= w->nsteps) { ui_modal_close(w->bg); return; }
    w->step++;
    show_step(w);
}

static void back_cb(lv_event_t *e)
{
    wiz_t *w = lv_event_get_user_data(e);
    if (w->step > 0) { w->step--; show_step(w); }
}

static void wiz_gone(lv_event_t *e)
{
    (void)e;
    if (!wiz) return;
    lv_anim_delete(wiz, anim_cb);
    lv_timer_delete(wiz->tick);
    // the feed step's heat is ours to turn off; a load that ran cools down by itself
    if (wiz->heated) moon_gcode("M104 S0");
    free(wiz);
    wiz = NULL;
}

static void open_guide(int kind)
{
    if (wiz) return;
    wiz_t *w = calloc(1, sizeof *w);
    wiz = w;
    w->kind = kind;
    w->nsteps = kind == W_LOAD ? L_COUNT : U_COUNT;
    int sw = lv_display_get_horizontal_resolution(NULL), sh = lv_display_get_vertical_resolution(NULL);
    bool portrait = layout_portrait();
    w->bg = ui_modal(kind == W_LOAD ? "Spool holder: load" : "Spool holder: unload", sw - 16, sh - 16, &w->body);
    lv_obj_add_event_cb(w->bg, wiz_gone, LV_EVENT_DELETE, NULL);
    lv_obj_t *b = w->body;
    lv_obj_update_layout(b);
    int bw = lv_obj_get_width(b), bh = lv_obj_get_height(b);
    if (bw <= 0) bw = sw - 46;
    if (bh <= 0) bh = sh - 88;
    // step dots
    for (int i = 0; i < w->nsteps; i++) {
        w->dots[i] = rect(b, i * 18, 4, 12, 6, C_GRID, 3);
    }
    int scene_w = portrait ? bw : bw * 44 / 100, scene_h = portrait ? bh * 36 / 100 : bh - 80;
    scene_build(w, b, 0, 18, scene_w, scene_h);
    int tx = portrait ? 0 : scene_w + 16, ty = portrait ? 18 + scene_h + 8 : 18, tw = portrait ? bw : bw - scene_w - 16;
    w->title = mk_label(b, F20, C_TEXT, "");
    lv_obj_set_pos(w->title, tx, ty);
    lv_obj_set_width(w->title, tw);
    lv_label_set_long_mode(w->title, LV_LABEL_LONG_DOT);
    w->text = mk_label(b, F14, C_MUTED, "");
    lv_obj_set_pos(w->text, tx, ty + 30);
    lv_obj_set_width(w->text, tw);
    lv_label_set_long_mode(w->text, LV_LABEL_LONG_WRAP);
    int sy = portrait ? bh - 118 : ty + (bh - 80) - 70;
    w->status = mk_label(b, F14, C_OK, "");
    lv_obj_set_pos(w->status, tx, sy);
    lv_obj_set_width(w->status, tw);
    lv_label_set_long_mode(w->status, LV_LABEL_LONG_WRAP);
    w->act = mk_btn(b, NULL, "", BTN_PRIMARY);
    lv_obj_set_size(w->act, portrait ? tw : 260, 46);
    lv_obj_set_pos(w->act, tx, sy - 54);
    lv_obj_set_style_text_font(w->act, F14, 0);
    lv_obj_add_event_cb(w->act, act_cb, LV_EVENT_CLICKED, w);
    // bottom row: Back, Stop (while an op runs), Next
    w->back = mk_btn(b, LV_SYMBOL_LEFT, "Back", BTN_NORMAL);
    lv_obj_set_size(w->back, 130, 50);
    lv_obj_align(w->back, LV_ALIGN_BOTTOM_LEFT, 0, 0);
    lv_obj_add_event_cb(w->back, back_cb, LV_EVENT_CLICKED, w);
    w->stop = mk_btn(b, LV_SYMBOL_STOP, "Stop", BTN_DANGER);
    lv_obj_set_size(w->stop, 130, 50);
    lv_obj_align(w->stop, LV_ALIGN_BOTTOM_LEFT, 0, 0);
    lv_obj_add_event_cb(w->stop, stop_cb, LV_EVENT_CLICKED, w);
    w->next = mk_btn(b, NULL, "Next", BTN_PRIMARY);
    lv_obj_set_size(w->next, 190, 50);
    lv_obj_align(w->next, LV_ALIGN_BOTTOM_RIGHT, 0, 0);
    lv_obj_add_event_cb(w->next, next_cb, LV_EVENT_CLICKED, w);
    w->tick = lv_timer_create(tick_cb, 250, w);
    w->step = 0;
    show_step(w);
    fx_wake();
}

void ui_load_guide(void) { open_guide(W_LOAD); }
void ui_unload_guide(void) { open_guide(W_UNLOAD); }
bool ui_guide_open(void) { return wiz != NULL; }
