// Small drawn animations for heat and unclog: a cut-away toolhead (extruder gears, the
// filament through them, heater block, nozzle and its glow), a hand, the cover and its
// screws, a padlock, and a top view of the printer for moving the head. LVGL objects and
// one lv_anim only, no images: each frame moves a handful of small objects, so the redrawn
// area stays a few thousand pixels. The animation stops while the panel is dark, at the
// basic effects level, and while the effects governor sheds everything but the essentials;
// the picture then holds a still pose that still says what to do.
#include "uca.h"
#include "fx.h"
#include "hal.h"
#include <stdlib.h>
#include <string.h>

#define C_FIL   0x3ddc84        // filament
#define C_HAND  0xc9b8a6
#define NTICK   4

struct uca {
    lv_obj_t *root, *side, *top;
    // side view
    lv_obj_t *glow, *head, *gear[2], *teeth[2], *fil, *tick[NTICK], *block, *nozzle, *drip;
    lv_obj_t *cover, *screw[2], *tangle[3], *hand, *air[3], *lock, *shackle, *arrows, *bang;
    // top view
    lv_obj_t *bed, *thead, *front, *homei;
    int mode, w, h, sc;         // sc: scale, 1/100
    float temp;
    bool running;
    int still;                  // the pose shown without animation (0..1000)
};

static int S(const uca_t *a, int v) { return v * a->sc / 100; }

static lv_obj_t *box(lv_obj_t *p, int x, int y, int w, int h, uint32_t c, int r)
{
    lv_obj_t *o = mk_box(p);
    lv_obj_set_pos(o, x, y);
    lv_obj_set_size(o, w, h);
    lv_obj_set_style_bg_opa(o, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(o, lv_color_hex(c), 0);
    lv_obj_set_style_radius(o, r, 0);
    return o;
}

static lv_obj_t *arc(lv_obj_t *p, int cx, int cy, int r, int width, uint32_t c, int a0, int a1)
{
    lv_obj_t *o = lv_arc_create(p);
    lv_obj_remove_style_all(o);
    lv_obj_remove_flag(o, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_set_size(o, 2 * r, 2 * r);
    lv_obj_set_pos(o, cx - r, cy - r);
    lv_arc_set_bg_angles(o, 0, 0);
    lv_arc_set_angles(o, (lv_value_precise_t)a0, (lv_value_precise_t)a1);
    lv_obj_set_style_arc_width(o, width, LV_PART_INDICATOR);
    lv_obj_set_style_arc_color(o, lv_color_hex(c), LV_PART_INDICATOR);
    lv_obj_set_style_arc_rounded(o, true, LV_PART_INDICATOR);
    return o;
}

// ---- the frame --------------------------------------------------------------------

static void set_ticks(uca_t *a, int v, int dir)
{
    // marks on the filament travel with it: dir -1 up (retract), +1 down (extrude)
    int top = S(a, 4), len = S(a, 128), gap = len / NTICK;
    for (int i = 0; i < NTICK; i++) {
        int off = (i * gap + dir * v * gap / 1000) % len;
        if (off < 0) off += len;
        lv_obj_set_y(a->tick[i], top + off);
    }
}

static void spin(uca_t *a, int v, int dir)
{
    int ang = (dir * v * 360 / 1000) % 360;
    if (ang < 0) ang += 360;
    lv_arc_set_angles(a->teeth[0], (lv_value_precise_t)ang, (lv_value_precise_t)(ang + 60));
    int b = (360 - ang) % 360;
    lv_arc_set_angles(a->teeth[1], (lv_value_precise_t)b, (lv_value_precise_t)(b + 60));
}

static lv_opa_t glow_opa(const uca_t *a)
{
    float t = a->temp;
    float f = (t - 40) / 180;
    if (f < 0) f = 0;
    if (f > 1) f = 1;
    return (lv_opa_t)(f * 150);
}

static void frame(uca_t *a, int v)
{
    int tri = v < 500 ? v * 2 : (1000 - v) * 2;     // 0..1000..0
    switch (a->mode) {
    case UCA_HEAT:
        lv_obj_set_style_bg_opa(a->glow, (lv_opa_t)(40 + glow_opa(a) * 2 / 3 + tri * 50 / 1000), 0);
        break;
    case UCA_COOL:
        lv_obj_set_style_bg_opa(a->glow, (lv_opa_t)(glow_opa(a) / 2), 0);
        for (int i = 0; i < 3; i++) {
            int t = (v + i * 333) % 1000;
            lv_obj_set_pos(a->air[i], S(a, 82 + i * 14) + (t * S(a, 6) / 1000) * (i == 1 ? -1 : 1), S(a, 134) - t * S(a, 50) / 1000);
            lv_obj_set_style_bg_opa(a->air[i], (lv_opa_t)(220 - t * 200 / 1000), 0);
        }
        break;
    case UCA_UP:
    case UCA_PULL:
        set_ticks(a, v, -1);
        spin(a, v, -1);
        if (a->mode == UCA_PULL) lv_obj_set_y(a->hand, S(a, 2) - tri * S(a, 12) / 1000);
        break;
    case UCA_DOWN:
        set_ticks(a, v, 1);
        spin(a, v, 1);
        lv_obj_set_height(a->drip, S(a, 3) + v * S(a, 26) / 1000);
        break;
    case UCA_SLIP:
        spin(a, v, -1);                         // the gears turn, the marks stay put
        lv_obj_set_style_opa(a->bang, (lv_opa_t)(80 + tri * 175 / 1000), 0);
        break;
    case UCA_UNLOCK: {
        int up = v < 600 ? v * 1000 / 600 : 1000;  // the shackle lifts, then the arrows show
        lv_obj_set_y(a->shackle, S(a, 50) - up * S(a, 7) / 1000);
        lv_obj_set_style_opa(a->arrows, (lv_opa_t)(v < 600 ? 0 : (v - 600) * 255 / 400), 0);
        break;
    }
    case UCA_SLIDE: {
        // top view: the head goes from the back to the front, the hand behind it
        int y0 = S(a, 30), y1 = S(a, 112);
        int p = v < 700 ? v * 1000 / 700 : 1000;
        lv_obj_set_y(a->thead, y0 + (y1 - y0) * p / 1000);
        break;
    }
    case UCA_HOME: {
        // top view: to the homing corner and back to the middle
        int cx = S(a, 92), cy = S(a, 70), hx = S(a, 150), hy = S(a, 30);
        lv_obj_set_pos(a->thead, cx + (hx - cx) * tri / 1000, cy + (hy - cy) * tri / 1000);
        lv_obj_set_style_opa(a->homei, (lv_opa_t)(tri > 900 ? 255 : 90), 0);
        break;
    }
    case UCA_SCREWS:
        for (int i = 0; i < 2; i++) {
            int d = v * S(a, 12) / 1000;
            lv_obj_set_pos(a->screw[i], (i ? S(a, 130) + d : S(a, 62) - d), S(a, 22) - d);
            lv_obj_set_style_opa(a->screw[i], (lv_opa_t)(255 - v * 200 / 1000), 0);
        }
        break;
    case UCA_COVER:
        lv_obj_set_x(a->cover, S(a, 56) + v * S(a, 70) / 1000);
        lv_obj_set_style_opa(a->cover, (lv_opa_t)(240 - v * 200 / 1000), 0);
        break;
    case UCA_GEARS:
        spin(a, v / 4, 1);
        for (int i = 0; i < 3; i++) {
            int t = (v + i * 250) % 1000;
            lv_obj_set_style_opa(a->tangle[i], (lv_opa_t)(255 - t * 255 / 1000), 0);
        }
        break;
    case UCA_ASSEMBLE: {
        int p = v < 600 ? v * 1000 / 600 : 1000;
        lv_obj_set_x(a->cover, S(a, 126) - p * S(a, 70) / 1000);
        lv_obj_set_style_opa(a->cover, (lv_opa_t)(40 + p * 200 / 1000), 0);
        for (int i = 0; i < 2; i++) lv_obj_set_style_opa(a->screw[i], (lv_opa_t)(v < 600 ? 0 : (v - 600) * 255 / 400), 0);
        break;
    }
    default:
        break;
    }
}

static void anim_cb(void *var, int32_t v) { frame(var, (int)v); }

// ---- building ---------------------------------------------------------------------

static void build_side(uca_t *a)
{
    lv_obj_t *s = a->side;
    a->glow = box(s, S(a, 74), S(a, 96), S(a, 52), S(a, 52), C_NOZZLE, LV_RADIUS_CIRCLE);
    lv_obj_set_style_bg_opa(a->glow, 0, 0);
    a->head = box(s, S(a, 60), S(a, 20), S(a, 80), S(a, 90), C_ELEV, S(a, 8));
    lv_obj_set_style_border_width(a->head, 2, 0);
    lv_obj_set_style_border_color(a->head, lv_color_hex(C_GRID), 0);
    a->fil = box(s, S(a, 98), S(a, 4), S(a, 5) > 2 ? S(a, 5) : 3, S(a, 128), C_FIL, 2);
    for (int i = 0; i < NTICK; i++) a->tick[i] = box(s, S(a, 97), 0, S(a, 7) > 3 ? S(a, 7) : 4, 2, C_BG_DEEP, 0);
    for (int i = 0; i < 2; i++) {
        int cx = S(a, i ? 116 : 84), cy = S(a, 56), r = S(a, 12);
        a->gear[i] = box(s, cx - r, cy - r, 2 * r, 2 * r, C_PANEL3, LV_RADIUS_CIRCLE);
        lv_obj_set_style_border_width(a->gear[i], 2, 0);
        lv_obj_set_style_border_color(a->gear[i], lv_color_hex(C_MUTED), 0);
        a->teeth[i] = arc(s, cx, cy, r, S(a, 4) > 2 ? S(a, 4) : 2, C_TEXT, 0, 60);
    }
    a->block = box(s, S(a, 80), S(a, 108), S(a, 40), S(a, 16), C_PANEL3, 3);
    lv_obj_set_style_border_width(a->block, 1, 0);
    lv_obj_set_style_border_color(a->block, lv_color_hex(C_NOZZLE), 0);
    a->nozzle = box(s, S(a, 94), S(a, 124), S(a, 12), S(a, 10), C_MUTED, 2);
    a->drip = box(s, S(a, 99), S(a, 134), S(a, 3) > 1 ? S(a, 3) : 2, S(a, 3), C_FIL, 1);
    for (int i = 0; i < 3; i++) a->air[i] = box(s, 0, 0, S(a, 5), S(a, 5), C_CHAMBER, LV_RADIUS_CIRCLE);
    // tangles around the left gear: wound or chewed filament
    for (int i = 0; i < 3; i++) a->tangle[i] = arc(s, S(a, 84), S(a, 56), S(a, 15 + 3 * i), 2, C_FIL, 200 + i * 40, 320 + i * 40);
    // the cover over the gears, with its two screws
    a->cover = box(s, S(a, 56), S(a, 16), S(a, 88), S(a, 70), C_PANEL3, S(a, 8));
    lv_obj_set_style_border_width(a->cover, 2, 0);
    lv_obj_set_style_border_color(a->cover, lv_color_hex(C_MUTED), 0);
    for (int i = 0; i < 2; i++) {
        a->screw[i] = box(s, i ? S(a, 130) : S(a, 62), S(a, 22), S(a, 9), S(a, 9), C_MUTED, LV_RADIUS_CIRCLE);
        lv_obj_t *slot = box(a->screw[i], S(a, 4) - 1, 1, 2, S(a, 9) - 2, C_BG_DEEP, 0);
        (void)slot;
    }
    // the hand pulling the filament up from the top
    a->hand = mk_box(s);
    lv_obj_set_pos(a->hand, S(a, 86), S(a, 2));
    lv_obj_set_size(a->hand, S(a, 30), S(a, 22));
    box(a->hand, 0, S(a, 6), S(a, 30), S(a, 16), C_HAND, S(a, 7));
    for (int i = 0; i < 3; i++) box(a->hand, S(a, 4 + i * 8), 0, S(a, 6), S(a, 10), C_HAND, S(a, 3));
    // padlock: the motors hold the head; open, it moves freely
    a->lock = box(s, S(a, 148), S(a, 56), S(a, 24), S(a, 18), C_WARN, 4);
    a->shackle = arc(s, S(a, 160), S(a, 57), S(a, 9), S(a, 3) > 1 ? S(a, 3) : 2, C_WARN, 180, 360);
    a->arrows = mk_label(s, F14, C_WARN, LV_SYMBOL_LEFT " " LV_SYMBOL_RIGHT);
    lv_obj_set_pos(a->arrows, S(a, 144), S(a, 80));
    a->bang = mk_label(s, F24, C_BAD, "!");
    lv_obj_set_pos(a->bang, S(a, 148), S(a, 44));
}

static void build_top(uca_t *a)
{
    lv_obj_t *t = a->top;
    a->bed = box(t, S(a, 30), S(a, 18), S(a, 140), S(a, 120), C_BG_DEEP, 6);
    lv_obj_set_style_border_width(a->bed, 2, 0);
    lv_obj_set_style_border_color(a->bed, lv_color_hex(C_GRID), 0);
    a->front = mk_label(t, F12, C_DIM, "FRONT");
    lv_obj_set_pos(a->front, S(a, 80), S(a, 142));
    a->homei = mk_label(t, F14, C_ACCENT, LV_SYMBOL_HOME);
    lv_obj_set_pos(a->homei, S(a, 154), S(a, 2));
    a->thead = box(t, S(a, 92), S(a, 30), S(a, 18), S(a, 18), C_ELEV, 4);
    lv_obj_set_style_border_width(a->thead, 2, 0);
    lv_obj_set_style_border_color(a->thead, lv_color_hex(C_ACCENT), 0);
}

static void gone_cb(lv_event_t *e)
{
    uca_t *a = lv_event_get_user_data(e);
    lv_anim_delete(a, anim_cb);
    free(a);
}

uca_t *uca_create(lv_obj_t *parent, int x, int y, int w, int h)
{
    uca_t *a = calloc(1, sizeof *a);
    if (!a) return NULL;
    a->w = w;
    a->h = h;
    int sx = w * 100 / 200, sy = h * 100 / 160;
    a->sc = sx < sy ? sx : sy;
    a->root = mk_box(parent);
    lv_obj_set_pos(a->root, x, y);
    lv_obj_set_size(a->root, w, h);
    lv_obj_set_style_radius(a->root, 10, 0);
    lv_obj_set_style_bg_opa(a->root, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(a->root, lv_color_hex(C_BG_DEEP), 0);
    lv_obj_set_style_clip_corner(a->root, true, 0);
    // the 200 x 160 drawing, centred
    int dx = (w - S(a, 200)) / 2, dy = (h - S(a, 160)) / 2;
    a->side = mk_box(a->root);
    a->top = mk_box(a->root);
    lv_obj_set_pos(a->side, dx, dy);
    lv_obj_set_pos(a->top, dx, dy);
    lv_obj_set_size(a->side, S(a, 200), S(a, 160));
    lv_obj_set_size(a->top, S(a, 200), S(a, 160));
    build_side(a);
    build_top(a);
    lv_obj_add_event_cb(a->root, gone_cb, LV_EVENT_DELETE, a);
    a->mode = -1;
    uca_set(a, UCA_IDLE);
    return a;
}

lv_obj_t *uca_obj(uca_t *a) { return a ? a->root : NULL; }

static bool may_animate(void) { return fx_level() != FX_BASIC && fx_shed() < 2 && !hal_blanked(); }

static void run(uca_t *a, bool on)
{
    if (on == a->running) return;
    a->running = on;
    lv_anim_delete(a, anim_cb);
    if (!on) { frame(a, a->still); return; }
    lv_anim_t an;
    lv_anim_init(&an);
    lv_anim_set_var(&an, a);
    lv_anim_set_exec_cb(&an, anim_cb);
    lv_anim_set_values(&an, 0, 1000);
    uint32_t ms = a->mode == UCA_HEAT || a->mode == UCA_SLIP ? 1200 : a->mode == UCA_GEARS ? 2400 : 1800;
    lv_anim_set_duration(&an, ms);
    lv_anim_set_repeat_count(&an, LV_ANIM_REPEAT_INFINITE);
    if (a->mode == UCA_UNLOCK || a->mode == UCA_SLIDE || a->mode == UCA_COVER || a->mode == UCA_SCREWS || a->mode == UCA_ASSEMBLE)
        lv_anim_set_repeat_delay(&an, 700);
    lv_anim_start(&an);
}

void uca_set(uca_t *a, int mode)
{
    if (!a || mode == a->mode) return;
    a->mode = mode;
    bool top = mode == UCA_SLIDE || mode == UCA_HOME;
    vis(a->top, top);
    vis(a->side, !top);
    // what each picture shows
    bool cover = mode == UCA_COVER || mode == UCA_SCREWS || mode == UCA_ASSEMBLE;
    vis(a->cover, cover);
    for (int i = 0; i < 2; i++) { vis(a->screw[i], cover); lv_obj_set_style_opa(a->screw[i], LV_OPA_COVER, 0); }
    for (int i = 0; i < 3; i++) vis(a->tangle[i], mode == UCA_GEARS);
    for (int i = 0; i < 3; i++) vis(a->air[i], mode == UCA_COOL);
    vis(a->hand, mode == UCA_PULL);
    vis(a->drip, mode == UCA_DOWN);
    bool lock = mode == UCA_UNLOCK;
    vis(a->lock, lock);
    vis(a->shackle, lock);
    vis(a->arrows, lock);
    vis(a->bang, mode == UCA_SLIP);
    for (int i = 0; i < NTICK; i++) vis(a->tick[i], mode != UCA_COVER && mode != UCA_SCREWS && mode != UCA_ASSEMBLE);
    lv_obj_set_style_bg_color(a->glow, lv_color_hex(mode == UCA_COOL ? C_CHAMBER : C_NOZZLE), 0);
    lv_obj_set_style_bg_opa(a->glow, mode == UCA_COOL ? glow_opa(a) / 2 : glow_opa(a), 0);
    lv_obj_set_style_opa(a->cover, 240, 0);
    lv_obj_set_x(a->cover, S(a, 56));
    lv_obj_set_y(a->hand, S(a, 2));
    // the still pose: the middle of the motion, or its end where the end says it better
    a->still = mode == UCA_UNLOCK || mode == UCA_SLIDE || mode == UCA_ASSEMBLE ? 1000 : mode == UCA_HOME ? 500 :
               mode == UCA_SCREWS || mode == UCA_COVER ? 500 : 400;
    set_ticks(a, 0, 1);
    frame(a, a->still);
    a->running = false;
    lv_anim_delete(a, anim_cb);
    run(a, mode != UCA_IDLE && may_animate());
}

void uca_temp(uca_t *a, float t)
{
    if (!a) return;
    a->temp = t;
    if (a->mode != UCA_HEAT && a->mode != UCA_COOL) {
        lv_opa_t o = glow_opa(a);
        if (lv_obj_get_style_bg_opa(a->glow, 0) != o) lv_obj_set_style_bg_opa(a->glow, o, 0);
    }
}

void uca_tick(uca_t *a)
{
    if (!a) return;
    run(a, a->mode != UCA_IDLE && may_animate());
}

int uca_mode(const uca_t *a) { return a ? a->mode : UCA_IDLE; }
