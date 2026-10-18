// The hand-clearing guide (STATUS.md, additions to the heat and unclog change request): what
// to do when Pull out cannot move a stuck filament, one step at a time with a drawn animation
// (uca.c), Back/Next, the live nozzle temperature on every step, and the buttons the step
// needs. Every button goes through k2core's heat-and-unclog methods (os/core/API.md), so the
// same rules and logging apply as on the unclog screen. Opened from the unclog screen's Hand
// guide button and offered when Pull out reports the extruder slipping.
//
// The wording is generic on purpose: no part numbers or screw counts that were not verified.
#include "ui.h"
#include "k2core.h"
#include "uca.h"
#include "fx.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

enum { G_HEAT, G_UNLOCK, G_FRONT, G_PULL, G_COOL, G_COVER, G_SCREWS, G_GEARS, G_BACK, G_HOME, G_PURGE, G_COUNT };

// what a step's buttons do
enum { A_NONE, A_HEAT, A_OFF, A_UNLOCK, A_RETRACT, A_CAME_OUT, A_COOL, A_HOME, A_PURGE };

typedef struct { const char *title, *text; int anim; int act[3]; } step_t;

static const step_t STEPS[G_COUNT] = {
    [G_HEAT] = { "Heat the nozzle",
        "Heat to the material's temperature so the filament in the hotend is soft and can slide. "
        "Wait until it is at temperature.", UCA_HEAT, { A_HEAT, A_OFF } },
    [G_UNLOCK] = { "Unlock the head",
        "Release the motors so the head can be moved by hand. The printer forgets where the head is "
        "and homes again near the end of this guide.", UCA_UNLOCK, { A_UNLOCK } },
    [G_FRONT] = { "Bring the head to the front",
        "Slide the head gently to the front so you can reach the top of the toolhead. Hold it by the "
        "body. Do not touch the nozzle or the heater block: they are hot.", UCA_SLIDE, { 0 } },
    [G_PULL] = { "Pull the filament out from the top",
        "Pull the filament up out of the top of the toolhead, gently and steadily, while the extruder "
        "backs it out: tap Retract 10 mm as often as needed. If it came out, skip ahead to Home.",
        UCA_PULL, { A_RETRACT, A_CAME_OUT } },
    [G_COOL] = { "Will not move? Let it cool",
        "Turn the nozzle off and wait until it is under 50" DEG "C before you open anything. Cool down "
        "runs the part fan to speed it up.", UCA_COOL, { A_OFF, A_COOL } },
    [G_COVER] = { "Open the toolhead cover",
        "Take the cover off the front of the toolhead. Put screws and small parts in a cup so none "
        "get lost.", UCA_COVER, { 0 } },
    [G_SCREWS] = { "Free the extruder",
        "Undo the screws that hold the extruder and hotend assembly, only as many as you need to "
        "reach the gears. Note where each one came from.", UCA_SCREWS, { 0 } },
    [G_GEARS] = { "Clear the gears",
        "Pull wound or chewed filament off the extruder gears with tweezers; cut it free if it is "
        "wrapped tight. Make sure nothing is left in the path above and below the gears.", UCA_GEARS, { 0 } },
    [G_BACK] = { "Put it back together",
        "Refit the extruder, its screws and the cover in reverse order. Snug, not overtight. Check "
        "that the head slides freely and no cable is pinched.", UCA_ASSEMBLE, { 0 } },
    [G_HOME] = { "Home the printer",
        "Homing finds the head's position again after it was unlocked. Keep hands out of the "
        "printer.", UCA_HOME, { A_HOME } },
    [G_PURGE] = { "Purge at the chute",
        "Load fresh filament to the gears, then purge: the printer heats, moves to the chute and "
        "pushes filament through until it comes out clean.", UCA_DOWN, { A_PURGE, A_OFF } },
};

typedef struct {
    int step;
    lv_obj_t *bg, *dots[G_COUNT], *temp, *title, *text, *status, *act[3], *back, *next;
    int act_kind[3];
    uca_t *anim;
    lv_timer_t *tick;
    char note[160];
    uint32_t note_at;
} guide_t;

static guide_t *G;

// ---- actions ----
static void note(guide_t *g, const char *s)
{
    copy_str(g->note, sizeof g->note, s);
    g->note_at = now_ms();
}

static void replied(void *ud, const cJSON *res, const char *err)
{
    (void)res;
    guide_t *g = ud;
    if (g != G) return;
    if (err) {
        char b[160];
        snprintf(b, sizeof b, LV_SYMBOL_CLOSE " %s", err);
        note(g, b);
    }
}

static void routine(const char *name)
{
    int hot;
    const char *mat = nozzle_material(&hot, NULL);
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "name", name);
    cJSON_AddStringToObject(a, "material", mat);
    k2core_unclog_cb("k2core_unclog_routine", a, !strcmp(name, "purge") ? "Purge" : "Cool down", replied, G);
}

static void act_cb(lv_event_t *e)
{
    guide_t *g = G;
    int i = (int)(intptr_t)lv_event_get_user_data(e);
    if (!g) return;
    int kind = g->act_kind[i];
    const char *why = btn_gated(g->act[i]);
    if (why) {
        fprintf(stderr, "k2screen: guide: step %d action %d not sent: %s\n", g->step + 1, kind, why);
        ui_toast_quiet(true, "%s", why);
        char b[160];
        snprintf(b, sizeof b, LV_SYMBOL_CLOSE " %s", why);
        note(g, b);
        return;
    }
    cJSON *a;
    int hot;
    const char *mat;
    switch (kind) {
    case A_HEAT:
        mat = nozzle_material(&hot, NULL);
        a = cJSON_CreateObject();
        cJSON_AddStringToObject(a, "material", mat);
        k2core_unclog_cb("k2core_unclog_heat", a, "Heat", replied, g);
        break;
    case A_OFF:
        a = cJSON_CreateObject();
        cJSON_AddNumberToObject(a, "temp_c", 0);
        k2core_unclog_cb("k2core_unclog_heat", a, "Off", replied, g);
        break;
    case A_UNLOCK:
        nozzle_unlock_ask();
        break;
    case A_RETRACT:
        a = cJSON_CreateObject();
        cJSON_AddStringToObject(a, "action", "retract");
        cJSON_AddNumberToObject(a, "mm", 10);
        cJSON_AddNumberToObject(a, "speed", 2);
        k2core_unclog_cb("k2core_unclog_jog", a, "Retract", replied, g);
        break;
    case A_CAME_OUT:
        ui_hand_guide(G_HOME);
        break;
    case A_COOL:
        routine("cool_down");
        break;
    case A_HOME:
        k2core_unclog_cb("k2core_unclog_home", NULL, "Home", replied, g);
        break;
    case A_PURGE:
        routine("purge");
        break;
    }
}

static const char *act_label(int kind, char *b, size_t n)
{
    int hot;
    const char *mat;
    switch (kind) {
    case A_HEAT: mat = nozzle_material(&hot, NULL); snprintf(b, n, LV_SYMBOL_UP " Heat %s %d" DEG, mat, hot); return b;
    case A_OFF: return LV_SYMBOL_POWER " Nozzle off";
    case A_UNLOCK: return LV_SYMBOL_SHUFFLE " Unlock head";
    case A_RETRACT: return LV_SYMBOL_UP " Retract 10 mm";
    case A_CAME_OUT: return LV_SYMBOL_OK " It came out";
    case A_COOL: return LV_SYMBOL_REFRESH " Cool down";
    case A_HOME: return LV_SYMBOL_HOME " Home";
    case A_PURGE: return LV_SYMBOL_DOWNLOAD " Purge";
    }
    return "";
}

// why an action cannot run now, NULL when it can
static const char *act_why(int kind, const printer_t *p, char *b, size_t n)
{
    bool ok = p->moon_up && !strcmp(p->klippy, "ready");
    bool homed = strchr(p->homed, 'x') && strchr(p->homed, 'y') && strchr(p->homed, 'z');
    if (!ok) return "the printer is not ready";
    if (ui_busy(p)) return "not during a print";
    if (kind == A_CAME_OUT) return NULL;
    if (kind == A_UNLOCK) return p->uc_running ? "something is moving: wait for it" : NULL;
    if (!p->k2core_seen) return "this needs k2core, which is not running";
    if (kind == A_OFF) return NULL;
    if (p->uc_running) return "something is running: wait for it";
    float minc = p->uc_min_c > 0 ? p->uc_min_c : 170;
    if (kind == A_RETRACT && p->ext_t < minc) { snprintf(b, n, "heat to %.0f" DEG " first (Back to step 1)", (double)minc); return b; }
    if (kind == A_HOME && homed) return "already homed";
    if (kind == A_PURGE && !homed) return "home the printer first";
    return NULL;
}

// ---- the screen ----
static void refresh(guide_t *g)
{
    printer_t p;
    state_get(&p);
    // live nozzle temperature, on every step
    char b[160], t1[24], t2[24];
    fmt_temp(t1, sizeof t1, (double)p.ext_t, 0);
    if (p.ext_target > 0) { fmt_temp(t2, sizeof t2, (double)p.ext_target, 0); snprintf(b, sizeof b, "Nozzle %s " LV_SYMBOL_RIGHT " %s", t1, t2); }
    else snprintf(b, sizeof b, "Nozzle %s, off", t1);
    lbl_set(g->temp, p.moon_up ? b : "Nozzle --");
    lbl_color(g->temp, p.ext_t >= 50 ? C_NOZZLE : C_OK);
    uca_temp(g->anim, p.ext_t);
    uca_tick(g->anim);

    for (int i = 0; i < 3; i++) {
        int kind = g->act_kind[i];
        vis(g->act[i], kind != A_NONE);
        if (kind == A_NONE) continue;
        char lb[48], wb[64];
        btn_set_text(g->act[i], NULL, act_label(kind, lb, sizeof lb));
        btn_gate(g->act[i], act_why(kind, &p, wb, sizeof wb));
    }

    // status: an error for a while, else what the printer does for this step
    bool err = g->note[0] && now_ms() - g->note_at < 15000;
    if (err) { lbl_set(g->status, g->note); lbl_color(g->status, C_BAD); }
    else if (p.uc_running) {
        snprintf(b, sizeof b, LV_SYMBOL_LOOP " %s %s%s%s", p.uc_name, p.uc_step, p.uc_detail[0] ? ": " : "", p.uc_detail);
        lbl_set(g->status, b);
        lbl_color(g->status, C_ACCENT);
    } else {
        const char *s = "";
        bool good = false;
        bool homed = strchr(p.homed, 'x') && strchr(p.homed, 'y') && strchr(p.homed, 'z');
        switch (g->step) {
        case G_HEAT:
            good = p.ext_target > 0 && p.ext_t >= p.ext_target - 3;
            s = good ? LV_SYMBOL_OK " At temperature" : p.ext_target > 0 ? "Heating..." : "";
            break;
        case G_UNLOCK: good = !homed; s = good ? LV_SYMBOL_OK " Unlocked: the head moves by hand" : ""; break;
        case G_PULL: good = !p.fil_detected; s = good ? LV_SYMBOL_OK " Toolhead sensor: clear" : "Toolhead sensor: filament still there"; break;
        case G_COOL: good = p.ext_t < 50; s = good ? LV_SYMBOL_OK " Under 50" DEG "C: safe to open" : "Wait: too hot to touch"; break;
        case G_HOME: good = homed; s = good ? LV_SYMBOL_OK " Homed" : ""; break;
        case G_PURGE:
            good = !strcmp(p.uc_name, "purge") && !strcmp(p.uc_state, "done");
            s = good ? LV_SYMBOL_OK " Purged: done" : "";
            break;
        }
        lbl_set(g->status, s);
        lbl_color(g->status, good ? C_OK : C_WARN);
    }

    // Next: the cooling step waits for a safe temperature (the hot parts are opened next)
    bool last = g->step == G_COUNT - 1;
    if (g->step == G_COOL && p.ext_t >= 50 && p.moon_up) {
        fmt_temp(t1, sizeof t1, (double)p.ext_t, 0);
        snprintf(b, sizeof b, "Wait, %s", t1);
        btn_set_text(g->next, NULL, b);
        btn_gate(g->next, "wait until the nozzle is under 50" DEG "C before opening the toolhead");
    } else {
        btn_set_text(g->next, NULL, last ? LV_SYMBOL_OK " Finish" : "Next " LV_SYMBOL_RIGHT);
        btn_gate(g->next, NULL);
    }
    set_enabled(g->back, g->step > 0);
}

static void show_step(guide_t *g)
{
    const step_t *s = &STEPS[g->step];
    for (int i = 0; i < G_COUNT; i++)
        lv_obj_set_style_bg_color(g->dots[i], lv_color_hex(i < g->step ? C_OK : i == g->step ? C_ACCENT : C_GRID), 0);
    char b[64];
    snprintf(b, sizeof b, "%d/%d  %s", g->step + 1, G_COUNT, s->title);
    lbl_set(g->title, b);
    lbl_set(g->text, s->text);
    for (int i = 0; i < 3; i++) g->act_kind[i] = s->act[i];
    g->note[0] = 0;
    uca_set(g->anim, s->anim);
    fprintf(stderr, "k2screen: guide: step %d %s\n", g->step + 1, s->title);
    refresh(g);
}

static void tick_cb(lv_timer_t *t) { refresh(lv_timer_get_user_data(t)); }

static void next_cb(lv_event_t *e)
{
    guide_t *g = G;
    if (!g) return;
    const char *why = btn_gated(g->next);
    if (why) {
        fprintf(stderr, "k2screen: guide: Next refused: %s\n", why);
        char b[160];
        snprintf(b, sizeof b, LV_SYMBOL_CLOSE " %s", why);
        note(g, b);
        refresh(g);
        return;
    }
    if (g->step + 1 >= G_COUNT) { ui_modal_close(g->bg); return; }
    g->step++;
    show_step(g);
}

static void back_cb(lv_event_t *e)
{
    guide_t *g = G;
    if (g && g->step > 0) { g->step--; show_step(g); }
}

static void gone_cb(lv_event_t *e)
{
    (void)e;
    if (!G) return;
    lv_timer_delete(G->tick);
    free(G);
    G = NULL;
}

static lv_obj_t *dot(lv_obj_t *p, int x, int y)
{
    lv_obj_t *o = mk_box(p);
    lv_obj_set_pos(o, x, y);
    lv_obj_set_size(o, 14, 6);
    lv_obj_set_style_radius(o, 3, 0);
    lv_obj_set_style_bg_opa(o, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(o, lv_color_hex(C_GRID), 0);
    return o;
}

void ui_hand_guide(int step)
{
    if (step < 0 || step >= G_COUNT) step = 0;
    if (G) { G->step = step; show_step(G); return; }
    guide_t *g = calloc(1, sizeof *g);
    if (!g) return;
    G = g;
    int sw = lv_display_get_horizontal_resolution(NULL), sh = lv_display_get_vertical_resolution(NULL);
    bool portrait = layout_portrait();
    lv_obj_t *b;
    g->bg = ui_modal("Clear a stuck filament by hand", sw - 16, sh - 16, &b);
    lv_obj_add_event_cb(g->bg, gone_cb, LV_EVENT_DELETE, NULL);
    lv_obj_update_layout(b);
    int bw = lv_obj_get_width(b), bh = lv_obj_get_height(b);
    if (bw <= 0) bw = sw - 46;
    if (bh <= 0) bh = sh - 88;
    for (int i = 0; i < G_COUNT; i++) g->dots[i] = dot(b, i * 18, 8);
    // the live temperature sits on top, right of the dots, on every step
    g->temp = mk_label(b, F20, C_OK, "");
    lv_obj_align(g->temp, LV_ALIGN_TOP_RIGHT, 0, 0);
    int top = 32, foot = 56;
    int aw = portrait ? bw : bw * 42 / 100, ah = portrait ? (bh - top - foot) * 40 / 100 : bh - top - foot - 8;
    g->anim = uca_create(b, 0, top, aw, ah);
    int tx = portrait ? 0 : aw + 16, ty = portrait ? top + ah + 10 : top, tw = portrait ? bw : bw - aw - 16;
    g->title = mk_label(b, F20, C_TEXT, "");
    lv_obj_set_pos(g->title, tx, ty);
    label_clip(g->title, tw);
    g->text = mk_label(b, F16, C_MUTED, "");
    lv_obj_set_pos(g->text, tx, ty + 32);
    lv_obj_set_width(g->text, tw);
    lv_label_set_long_mode(g->text, LV_LABEL_LONG_WRAP);
    // the step's buttons, above the status line and the Back/Next row
    int abh = 48, ay = bh - foot - 8 - abh, cols = portrait ? 2 : 2;
    int abw = (tw - (cols - 1) * 8) / cols;
    for (int i = 0; i < 3; i++) {
        g->act[i] = mk_btn(b, NULL, "", i == 0 ? BTN_PRIMARY : BTN_NORMAL);
        lv_obj_set_size(g->act[i], abw, abh);
        lv_obj_set_style_text_font(g->act[i], F16, 0);
        lv_obj_set_pos(g->act[i], tx + (i % cols) * (abw + 8), ay - (i / cols) * (abh + 8));
        lv_obj_add_event_cb(g->act[i], act_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
    }
    g->status = mk_label(b, F14, C_WARN, "");
    lv_obj_set_pos(g->status, tx, ay - (portrait ? 30 : 30));
    label_clip(g->status, tw);
    g->back = mk_btn(b, LV_SYMBOL_LEFT, "Back", BTN_NORMAL);
    lv_obj_set_size(g->back, 140, 50);
    lv_obj_align(g->back, LV_ALIGN_BOTTOM_LEFT, 0, 0);
    lv_obj_add_event_cb(g->back, back_cb, LV_EVENT_CLICKED, NULL);
    g->next = mk_btn(b, NULL, "Next", BTN_PRIMARY);
    lv_obj_set_size(g->next, 220, 50);
    lv_obj_align(g->next, LV_ALIGN_BOTTOM_RIGHT, 0, 0);
    lv_obj_add_event_cb(g->next, next_cb, LV_EVENT_CLICKED, NULL);
    g->tick = lv_timer_create(tick_cb, 250, g);
    g->step = step;
    show_step(g);
    fx_wake();
}

bool ui_hand_guide_open(void) { return G != NULL; }

void ui_hand_guide_close(void)
{
    if (G) ui_modal_close(G->bg);
}

lv_obj_t *ui_hand_guide_obj(const char *id)
{
    if (!G) return NULL;
    if (!strcmp(id, "next")) return G->next;
    if (!strcmp(id, "back")) return G->back;
    if (!strncmp(id, "act", 3) && id[3] >= '0' && id[3] <= '2') return G->act[id[3] - '0'];
    return NULL;
}

int ui_hand_guide_step(void) { return G ? G->step : -1; }
