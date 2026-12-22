// Effects. Cost notes for the K2 (2x Cortex-A7): every effect here only invalidates a
// small area, except screen transitions (the content area for ~200 ms). Shadows are kept
// to a few small objects and LVGL's shadow cache holds them.
#include "fx.h"
#include "ui.h"
#include "hal.h"
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

static int level = FX_FULL;
static uint32_t active_ms;             // time in this window that effects wanted frames
static uint32_t active_total;          // all of it since start (bench)
uint32_t fx_active_total(void) { return active_total + active_ms; }
static int dropped_from = -1;          // level before an auto-drop, -1 none
static int forced;                     // -1 ambient off, 0 automatic, 1 on (bench)
static bool printing_now;
static uint32_t woke_at;
static lv_timer_t *frame_timer, *stats_timer;
static uint32_t last_frame;
static fx_frame_cb frame_cbs[4];
static int nframe_cbs;
static bool demanded;
static int shed;                       // 0 all effects, 1 ambient extras off, 2 only the essentials
static uint32_t shed_good_since;
int fx_shed(void) { return shed; }

// ---- levels and the ambient window ----
const char *fx_level_name(int l) { return l >= FX_FULL ? "full" : l == FX_LITE ? "lite" : "basic"; }
int fx_level(void) { return level; }


void fx_wake(void) { woke_at = now_ms(); }
void fx_force_ambient(int mode) { forced = mode; }

bool fx_ambient(void)
{
    if (level == FX_BASIC || hal_blanked()) return false;
    if (forced) return forced > 0;
    if (g_set.ambient_s <= 0) return true;
    uint32_t last = hal_last_input_ms();
    if (woke_at && (int32_t)(woke_at - last) > 0) last = woke_at;
    return now_ms() - last < (uint32_t)g_set.ambient_s * 1000u;
}

// ---- particles ----
#define MAXP 32
typedef struct { lv_obj_t *o; float x, y, vx, vy; int ix, iy; } part_t;
static part_t parts[MAXP];
static int nparts;
static int pw, ph;

void fx_build(lv_obj_t *root)
{
    nparts = 0;
    pw = lv_display_get_horizontal_resolution(NULL);
    ph = lv_display_get_vertical_resolution(NULL);
    // always built (28 tiny objects), hidden below full: a level change never rebuilds
    const uint32_t cols[3] = { C_ACCENT, C_SPEC4, C_SPEC5 };
    srand(7);
    for (int i = 0; i < 28 && nparts < MAXP; i++) {
        part_t *p = &parts[nparts++];
        p->o = mk_box(root);
        int sz = 2 + rand() % 3;
        lv_obj_set_size(p->o, sz, sz);
        lv_obj_set_style_radius(p->o, LV_RADIUS_CIRCLE, 0);
        lv_obj_set_style_bg_opa(p->o, (lv_opa_t)(60 + rand() % 110), 0);
        lv_obj_set_style_bg_color(p->o, lv_color_hex(cols[rand() % 3]), 0);
        lv_obj_add_flag(p->o, LV_OBJ_FLAG_IGNORE_LAYOUT | LV_OBJ_FLAG_FLOATING);
        p->x = (float)(rand() % pw);
        p->y = (float)(rand() % ph);
        float a = (float)(rand() % 628) / 100.0f, sp = 5.0f + (float)(rand() % 120) / 10.0f;
        p->vx = cosf(a) * sp;
        p->vy = sinf(a) * sp - 3.0f;   // a slow upward drift overall
        p->ix = p->iy = -1;
        vis(p->o, level >= FX_FULL);
    }
}

static void particles_step(float dt)
{
    if (shed >= 1 || level < FX_FULL) return;
    for (int i = 0; i < nparts; i++) {
        part_t *p = &parts[i];
        p->x += p->vx * dt;
        p->y += p->vy * dt;
        if (p->x < -4) p->x += (float)pw + 8;
        if (p->x > pw + 4) p->x -= (float)pw + 8;
        if (p->y < -4) p->y += (float)ph + 8;
        if (p->y > ph + 4) p->y -= (float)ph + 8;
        int ix = (int)p->x, iy = (int)p->y;
        // only touch LVGL when the dot moved a whole pixel
        if (ix != p->ix || iy != p->iy) {
            p->ix = ix;
            p->iy = iy;
            lv_obj_set_pos(p->o, ix, iy);
            demanded = true;
        }
    }
}

// ---- spectrum stripe ----
static lv_obj_t *stripe_box, *stripe_a, *stripe_b;
static int stripe_w;
static float stripe_x;

lv_obj_t *fx_stripe(lv_obj_t *parent, int x, int y, int w)
{
    static lv_grad_dsc_t g;
    memset(&g, 0, sizeof g);
    g.dir = LV_GRAD_DIR_HOR;
    g.stops_count = 6;
    const uint32_t cs[6] = { C_SPEC1, C_SPEC2, C_SPEC3, C_SPEC4, C_SPEC5, C_SPEC1 };
    for (int i = 0; i < 6; i++) { g.stops[i].color = lv_color_hex(cs[i]); g.stops[i].opa = LV_OPA_COVER; g.stops[i].frac = (uint8_t)(i * 51); }
    stripe_box = mk_box(parent);
    lv_obj_set_pos(stripe_box, x, y);
    lv_obj_set_size(stripe_box, w, 2);
    stripe_a = mk_box(stripe_box);
    stripe_b = mk_box(stripe_box);
    lv_obj_t *s[2] = { stripe_a, stripe_b };
    for (int i = 0; i < 2; i++) {
        lv_obj_set_size(s[i], w, 2);
        lv_obj_set_style_bg_grad(s[i], &g, 0);
        lv_obj_set_style_bg_opa(s[i], 200, 0);
    }
    stripe_w = w;
    stripe_x = 0;
    lv_obj_set_x(stripe_a, 0);
    lv_obj_set_x(stripe_b, w);
    return stripe_box;
}

void fx_stripe_run(bool printing) { printing_now = printing; }

static void stripe_step(float dt)
{
    if (shed >= 2) return;
    // the dashboard sweeps the stripe while printing (6 s per loop)
    if (!stripe_a || !printing_now) return;
    stripe_x -= dt * (float)stripe_w / 6.0f;
    if (stripe_x <= -stripe_w) stripe_x += (float)stripe_w;
    int x = (int)stripe_x;
    if (lv_obj_get_x(stripe_a) != x) {
        lv_obj_set_x(stripe_a, x);
        lv_obj_set_x(stripe_b, x + stripe_w);
        demanded = true;
    }
}

// ---- ring ----
typedef struct {
    lv_obj_t *track, *glow, *ind, *orb1, *orb2, *head, *lbl, *note;
    int size, r;
    float shown, target;
    roll_t roll;
    bool active;
} ring_t;
static ring_t *rings[4];
static int nrings;
static lv_image_dsc_t grad_img;

// Diagonal cyan -> blue -> violet, the dashboard's ring gradient, as an image the arcs
// are masked from.
static const lv_image_dsc_t *ring_gradient(int size)
{
    if (grad_img.data && (int)grad_img.header.w == size) return &grad_img;
    free((void *)grad_img.data);
    uint32_t *px = malloc((size_t)size * size * 4);
    const uint32_t c[3] = { C_ACCENT, C_SPEC4, C_SPEC5 };
    for (int y = 0; y < size; y++)
        for (int x = 0; x < size; x++) {
            float t = (float)(x + y) / (float)(2 * size - 2) * 2;
            int k = t >= 1 ? 1 : 0;
            float f = t - (float)k;
            uint32_t a = c[k], b = c[k + 1];
            int r = (int)(((a >> 16) & 255) * (1 - f) + ((b >> 16) & 255) * f);
            int g = (int)(((a >> 8) & 255) * (1 - f) + ((b >> 8) & 255) * f);
            int bl = (int)((a & 255) * (1 - f) + (b & 255) * f);
            px[y * size + x] = 0xff000000u | (uint32_t)(r << 16 | g << 8 | bl);
        }
    memset(&grad_img, 0, sizeof grad_img);
    grad_img.header.magic = LV_IMAGE_HEADER_MAGIC;
    grad_img.header.cf = LV_COLOR_FORMAT_ARGB8888;
    grad_img.header.w = (uint32_t)size;
    grad_img.header.h = (uint32_t)size;
    grad_img.header.stride = (uint32_t)size * 4;
    grad_img.data_size = (uint32_t)size * size * 4;
    grad_img.data = (const uint8_t *)px;
    return &grad_img;
}

static lv_obj_t *mk_arc(lv_obj_t *parent, int size, int width)
{
    lv_obj_t *a = lv_arc_create(parent);
    lv_obj_remove_style_all(a);
    lv_obj_set_size(a, size, size);
    lv_obj_center(a);
    lv_obj_remove_flag(a, LV_OBJ_FLAG_CLICKABLE);
    // the indicator is drawn inside the background's angle range: keep it a full circle
    // and hide the background part instead
    lv_arc_set_bg_angles(a, 0, 360);
    lv_obj_set_style_arc_opa(a, LV_OPA_TRANSP, LV_PART_MAIN);
    lv_arc_set_rotation(a, 270);
    lv_arc_set_range(a, 0, 1000);
    lv_obj_set_style_arc_width(a, width, LV_PART_INDICATOR);
    lv_obj_set_style_arc_rounded(a, true, LV_PART_INDICATOR);
    lv_obj_set_style_arc_width(a, width, LV_PART_MAIN);
    return a;
}

static void ring_anim_cb(void *var, int32_t v);
static void roll_anim_cb(void *var, int32_t v);

static void ring_free(lv_event_t *e)
{
    ring_t *r = lv_event_get_user_data(e);
    lv_anim_delete(r, ring_anim_cb);         // animations on plain structs are not cleaned up by LVGL
    lv_anim_delete(&r->roll, roll_anim_cb);
    for (int i = 0; i < nrings; i++)
        if (rings[i] == r) { rings[i] = rings[--nrings]; break; }
    free(r);
}

lv_obj_t *fx_ring_create(lv_obj_t *parent, int size)
{
    ring_t *r = calloc(1, sizeof *r);
    lv_obj_t *box = mk_box(parent);
    lv_obj_set_size(box, size, size);
    r->size = size;
    int w = 7;
    r->r = (size - 16 - w) / 2;
    int inner = size - 16;
    const lv_image_dsc_t *gimg = ring_gradient(inner);
    r->track = mk_arc(box, inner, w);
    lv_obj_set_style_arc_color(r->track, lv_color_hex(C_PANEL3), LV_PART_MAIN);
    lv_obj_set_style_arc_opa(r->track, LV_OPA_COVER, LV_PART_MAIN);
    {
        r->glow = mk_arc(box, inner, w + 8);
        lv_obj_set_style_arc_image_src(r->glow, gimg, LV_PART_INDICATOR);
        lv_obj_set_style_arc_opa(r->glow, 60, LV_PART_INDICATOR);
    }
    r->ind = mk_arc(box, inner, w);
    lv_obj_set_style_arc_image_src(r->ind, gimg, LV_PART_INDICATOR);
    {
        r->orb1 = mk_arc(box, size - 2, 1);
        lv_obj_set_style_arc_color(r->orb1, lv_color_hex(C_ACCENT), LV_PART_INDICATOR);
        lv_obj_set_style_arc_opa(r->orb1, 140, LV_PART_INDICATOR);
        lv_arc_set_value(r->orb1, 90);
        r->orb2 = mk_arc(box, inner - 18, 1);
        lv_obj_set_style_arc_color(r->orb2, lv_color_hex(C_SPEC5), LV_PART_INDICATOR);
        lv_obj_set_style_arc_opa(r->orb2, 120, LV_PART_INDICATOR);
        lv_arc_set_value(r->orb2, 140);
    }
    r->head = mk_box(box);
    lv_obj_set_size(r->head, 9, 9);
    lv_obj_set_style_radius(r->head, LV_RADIUS_CIRCLE, 0);
    lv_obj_set_style_bg_opa(r->head, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(r->head, lv_color_white(), 0);
    {
        lv_obj_set_style_shadow_color(r->head, lv_color_hex(C_ACCENT), 0);
        lv_obj_set_style_shadow_width(r->head, 10, 0);
        lv_obj_set_style_shadow_opa(r->head, 200, 0);
    }
    lv_obj_add_flag(r->head, LV_OBJ_FLAG_HIDDEN);
    r->lbl = mk_label(box, size >= 90 ? F20 : F16, C_TEXT, "");
    lv_obj_center(r->lbl);
    roll_bind(&r->roll, r->lbl, "%.1f%%");
    r->note = mk_label(box, F12, C_MUTED, "");
    lv_obj_align(r->note, LV_ALIGN_CENTER, 0, size >= 90 ? 17 : 14);
    lv_obj_add_flag(r->note, LV_OBJ_FLAG_HIDDEN);
    lv_obj_set_user_data(box, r);
    lv_obj_add_event_cb(box, ring_free, LV_EVENT_DELETE, r);
    if (nrings < 4) rings[nrings++] = r;
    vis(r->glow, level >= FX_LITE);
    vis(r->orb1, level >= FX_FULL);
    vis(r->orb2, level >= FX_FULL);
    return box;
}

void fx_ring_note(lv_obj_t *box, const char *text)
{
    ring_t *r = lv_obj_get_user_data(box);
    if (!r) return;
    if (!text) text = "";
    if (strcmp(lv_label_get_text(r->note), text)) lv_label_set_text(r->note, text);
    vis(r->note, text[0] != 0);
    // the percent sits a little higher once there is a line under it
    lv_obj_align(r->lbl, LV_ALIGN_CENTER, 0, text[0] ? -6 : 0);
}

// ---- coins ----
// A "$" starts on the note, rises about a third of the ring, sways a little and turns over
// once (its width shrinks and grows back) while it fades. One animation per coin drives
// position, width and opacity from a 0..1024 parameter; each frame only redraws the glyph's
// own few pixels. The ring box clips it, so it never leaves the ring.
typedef struct { lv_obj_t *o; int x0, y0, rise, sway, phase; bool done; } coin_t;

static void coin_step(void *var, int32_t v)
{
    coin_t *c = var;
    float t = (float)v / 1024.0f;
    float ease = 1 - (1 - t) * (1 - t);                           // quick off the note, then drifting
    int y = c->y0 - (int)(ease * (float)c->rise);
    int x = c->x0 + (int)((float)c->sway * sinf(t * 2.0f * (float)M_PI + (float)c->phase));
    lv_obj_set_pos(c->o, x, y);
    int opa = t < 0.15f ? (int)(200 * t / 0.15f) : (int)(200 * (1 - (t - 0.15f) / 0.85f));
    lv_obj_set_style_opa(c->o, (lv_opa_t)(opa < 0 ? 0 : opa), 0);
    int sx = 256 - (int)(200 * fabsf(sinf(t * (float)M_PI)));   // one flip: thin at the middle
    lv_obj_set_style_transform_scale_x(c->o, sx < 40 ? 40 : sx, 0);
    demanded = true;
}

static void coin_done(lv_anim_t *a)
{
    coin_t *c = a->var;
    c->done = true;
    lv_obj_delete(c->o);                // coin_gone frees c
}

// The ring (and the coin with it) can go mid-flight, e.g. ui_rebuild on a rotation change:
// the animation must go with it, or its next frame writes to a deleted object.
static void coin_gone(lv_event_t *e)
{
    coin_t *c = lv_event_get_user_data(e);
    if (!c->done) lv_anim_delete(c, coin_step);
    free(c);
}

static void note_nudge_cb(void *var, int32_t v) { lv_obj_set_style_translate_y(var, v, 0); }

void fx_money(lv_obj_t *box, const lv_image_dsc_t *img, const char *glyph, int n, bool big)
{
    ring_t *r = lv_obj_get_user_data(box);
    if (!r || level == FX_BASIC || shed >= 1 || hal_blanked()) return;
    if (lv_obj_has_flag(r->note, LV_OBJ_FLAG_HIDDEN)) return;
    if (n > 4) n = 4;
    lv_obj_update_layout(box);
    int nx = lv_obj_get_x(r->note), ny = lv_obj_get_y(r->note), nw = lv_obj_get_width(r->note);
    for (int i = 0; i < n; i++) {
        coin_t *c = calloc(1, sizeof *c);
        if (!c) return;
        int w = 8, h = 14;
        if (img) {
            c->o = lv_image_create(box);
            lv_image_set_src(c->o, img);
            w = (int)img->header.w;
            h = (int)img->header.h;
        } else {
            c->o = mk_label(box, big ? F14 : F12, C_WARN, glyph ? glyph : "$");
        }
        lv_obj_add_flag(c->o, LV_OBJ_FLAG_IGNORE_LAYOUT | LV_OBJ_FLAG_FLOATING);
        lv_obj_remove_flag(c->o, LV_OBJ_FLAG_CLICKABLE);
        lv_obj_set_style_transform_pivot_x(c->o, w / 2, 0);
        lv_obj_set_style_transform_pivot_y(c->o, h / 2, 0);
        c->x0 = nx + nw / 2 - w / 2 + (rand() % 9) - 4;
        c->y0 = ny - (img ? h / 2 : 2);
        c->rise = r->size / 3 + rand() % 8;
        c->sway = 2 + rand() % 3;
        c->phase = rand() % 6;
        lv_obj_set_style_opa(c->o, 0, 0);
        lv_obj_add_event_cb(c->o, coin_gone, LV_EVENT_DELETE, c);
        lv_anim_t a;
        lv_anim_init(&a);
        lv_anim_set_var(&a, c);
        lv_anim_set_exec_cb(&a, coin_step);
        lv_anim_set_values(&a, 0, 1024);
        lv_anim_set_duration(&a, big ? 1500 : 1300);
        lv_anim_set_delay(&a, (uint32_t)i * (big ? 110 : 220));
        lv_anim_set_completed_cb(&a, coin_done);
        lv_anim_start(&a);
    }
    if (big) {
        // the note flinches: down two pixels and back, as the next whole unit leaves
        lv_anim_t a;
        lv_anim_init(&a);
        lv_anim_set_var(&a, r->note);
        lv_anim_set_exec_cb(&a, note_nudge_cb);
        lv_anim_set_values(&a, 0, 2);
        lv_anim_set_duration(&a, 120);
        lv_anim_set_playback_duration(&a, 220);
        lv_anim_set_path_cb(&a, lv_anim_path_ease_out);
        lv_anim_start(&a);
    }
}

void fx_coins(lv_obj_t *box, int n, bool big) { fx_money(box, NULL, "$", n, big); }

static void ring_apply(ring_t *r, float pct)
{
    r->shown = pct;
    // 1000 would be an end angle of 360, which LVGL folds back onto the start angle for an
    // image-filled arc and draws as a sliver; 999 ends at 359 and the round caps close it
    int v = (int)lroundf(pct * 10);
    if (v > 999) v = 999;
    lv_arc_set_value(r->ind, v);
    if (r->glow) lv_arc_set_value(r->glow, v);
    bool head = pct > 0.5f && pct < 99.5f;
    if (head) {
        float a = (270.0f + pct * 3.6f) * (float)M_PI / 180.0f;
        int c = r->size / 2;
        lv_obj_set_pos(r->head, c + (int)lroundf((float)r->r * cosf(a)) - 4, c + (int)lroundf((float)r->r * sinf(a)) - 4);
        lv_obj_remove_flag(r->head, LV_OBJ_FLAG_HIDDEN);
    } else {
        lv_obj_add_flag(r->head, LV_OBJ_FLAG_HIDDEN);
    }
}

static void ring_anim_cb(void *var, int32_t v) { ring_t *r = var; ring_apply(r, (float)v / 100.0f); }

void fx_ring_set(lv_obj_t *box, float pct, bool active)
{
    ring_t *r = lv_obj_get_user_data(box);
    if (!r) return;
    if (pct < 0) pct = 0;
    if (pct > 100) pct = 100;
    r->active = active;
    roll_to(&r->roll, pct);
    if (fabsf(pct - r->target) < 0.01f) return;      // same target: let a running animation finish
    r->target = pct;
    // a dark panel shows nothing, so the value jumps there instead of animating
    if (level == FX_BASIC || hal_blanked() || fabsf(pct - r->shown) < 0.05f) { ring_apply(r, pct); return; }
    lv_anim_delete(r, ring_anim_cb);
    lv_anim_t a;
    lv_anim_init(&a);
    lv_anim_set_var(&a, r);
    lv_anim_set_exec_cb(&a, ring_anim_cb);
    lv_anim_set_values(&a, (int32_t)(r->shown * 100), (int32_t)(pct * 100));
    lv_anim_set_duration(&a, 900);
    lv_anim_set_path_cb(&a, lv_anim_path_ease_out);
    lv_anim_start(&a);
}

static void rings_step(uint32_t t)
{
    // each orbit step redraws the whole ring, so it turns at 20 steps a second, not 60
    static uint32_t last;
    if (shed >= 1 || level < FX_FULL || t - last < 50) return;
    last = t;
    for (int i = 0; i < nrings; i++) {
        ring_t *r = rings[i];
        if (!r->orb1 || !r->active || !lv_obj_is_visible(lv_obj_get_parent(r->track))) continue;
        // the dashed orbits turn slowly in opposite directions
        int a1 = (int)((t / 25) % 360), a2 = 360 - (int)((t / 18) % 360);
        if ((int)lv_arc_get_rotation(r->orb1) != a1) { lv_arc_set_rotation(r->orb1, a1); demanded = true; }
        if ((int)lv_arc_get_rotation(r->orb2) != a2) { lv_arc_set_rotation(r->orb2, a2); demanded = true; }
    }
}

// ---- rolling numbers ----
static void roll_show(roll_t *r, double v)
{
    char b[48];
    snprintf(b, sizeof b, r->fmt, v);
    // the locale's decimal mark ("47,4%" where that is how it is written)
    int ns = loc_number_style();
    if (ns == NUM_COMMA || ns == NUM_SPACE) { char *dot = strchr(b, '.'); if (dot) *dot = ','; }
    if (strcmp(lv_label_get_text(r->lbl), b)) lv_label_set_text(r->lbl, b);
    r->shown = v;
}

static void roll_anim_cb(void *var, int32_t v)
{
    roll_t *r = var;
    roll_show(r, r->shown + (r->target - r->shown) * (double)v / 1024.0);
}

void roll_bind(roll_t *r, lv_obj_t *lbl, const char *fmt)
{
    lv_anim_delete(r, roll_anim_cb);         // a rebuilt screen reuses the same roll
    memset(r, 0, sizeof *r);
    r->lbl = lbl;
    copy_str(r->fmt, sizeof r->fmt, fmt);
}

void roll_to(roll_t *r, double v)
{
    if (!r->lbl) return;
    if (r->valid && fabs(v - r->target) < 1e-6) return;
    bool first = !r->valid;
    r->valid = true;
    r->target = v;
    lv_anim_delete(r, roll_anim_cb);
    if (first || level == FX_BASIC || shed >= 2 || hal_blanked()) { roll_show(r, v); return; }
    // each step covers its share of what is left, so the label lands on the target at the end
    lv_anim_t a;
    lv_anim_init(&a);
    lv_anim_set_var(&a, r);
    lv_anim_set_exec_cb(&a, roll_anim_cb);
    lv_anim_set_values(&a, 0, 1024);
    lv_anim_set_duration(&a, 450);
    lv_anim_set_path_cb(&a, lv_anim_path_ease_out);
    lv_anim_start(&a);
}

void roll_text(roll_t *r, const char *text)
{
    if (!r->lbl) return;
    lv_anim_delete(r, roll_anim_cb);
    r->valid = false;
    if (strcmp(lv_label_get_text(r->lbl), text)) lv_label_set_text(r->lbl, text);
}

// ---- printhead pulse ----
static lv_obj_t *marker;
void fx_marker(lv_obj_t *m) { marker = m; }

static void marker_step(uint32_t t)
{
    if (!marker || shed >= 1 || lv_obj_has_flag(marker, LV_OBJ_FLAG_HIDDEN)) return;
    // the glow pulses in brightness only: a fixed shadow size stays in LVGL's shadow cache
    float s = 0.5f + 0.5f * sinf((float)t * 2.0f * (float)M_PI / 1400.0f);
    int o = 60 + (int)(s * 180) / 12 * 12;   // 16 steps, so most frames change nothing
    if (lv_obj_get_style_shadow_opa(marker, 0) != o) {
        lv_obj_set_style_shadow_opa(marker, (lv_opa_t)o, 0);
        demanded = true;
    }
}

// ---- transitions ----
// True live organic transition: snapshots the old and new pages, generates two unique
// conjugate-symmetric 64-point IFFT waveforms per wipe, and sweeps an organic glowing
// boundary across the content area. One side shows the live new screen, the other side
// holds the old screen, and only the moving strip (prev_bx..cur_bx + glow) is repainted
// each frame so it stays fast on Cortex-A7.
#define FFT_N 64

typedef struct {
    lv_obj_t *img;
    lv_image_dsc_t dsc;
    uint32_t *old_px;
    uint32_t *new_px;
    uint32_t *comp_px;
    int16_t *prev_bx;
    int16_t *cur_bx;
    int w, h;
    int dir;
    int amp;
    int glow_r;
    float wave_a[FFT_N];
    float wave_b[FFT_N];
    uint32_t last_ms;
    bool cleaning;
} wipe_state_t;

static wipe_state_t *active_wipe;
static uint32_t wipe_seq;

static uint32_t xorshift32(uint32_t *s)
{
    uint32_t x = *s;
    x ^= x << 13;
    x ^= x >> 17;
    x ^= x << 5;
    *s = x;
    return x;
}

static float rand_f(uint32_t *s)
{
    return (float)(xorshift32(s) & 0x00ffffffu) / (float)0x01000000u;
}

// 64-point in-place radix-2 Cooley-Tukey inverse FFT.
static void ifft64(float *re, float *im)
{
    int j = 0;
    for (int i = 1; i < FFT_N; i++) {
        int bit = FFT_N >> 1;
        while (j & bit) { j ^= bit; bit >>= 1; }
        j ^= bit;
        if (i < j) {
            float tr = re[i]; re[i] = re[j]; re[j] = tr;
            float ti = im[i]; im[i] = im[j]; im[j] = ti;
        }
    }
    for (int len = 2; len <= FFT_N; len <<= 1) {
        float ang = 2.0f * (float)M_PI / (float)len;
        float wlen_r = cosf(ang), wlen_i = sinf(ang);
        for (int i = 0; i < FFT_N; i += len) {
            float wr = 1.0f, wi = 0.0f;
            int half = len >> 1;
            for (int k = 0; k < half; k++) {
                float ur = re[i + k], ui = im[i + k];
                float vr = re[i + k + half] * wr - im[i + k + half] * wi;
                float vi = re[i + k + half] * wi + im[i + k + half] * wr;
                re[i + k] = ur + vr;
                im[i + k] = ui + vi;
                re[i + k + half] = ur - vr;
                im[i + k + half] = ui - vi;
                float nwr = wr * wlen_r - wi * wlen_i;
                wi = wr * wlen_i + wi * wlen_r;
                wr = nwr;
            }
        }
    }
    for (int i = 0; i < FFT_N; i++) {
        re[i] /= (float)FFT_N;
        im[i] /= (float)FFT_N;
    }
}

// Synthesizes a smooth organic waveform from randomized conjugate-symmetric FFT bins
// with 1 / k^1.35 spectral decay, normalized to [-1, 1].
static void gen_fft_wave(float *out, uint32_t *rng)
{
    float re[FFT_N] = { 0 }, im[FFT_N] = { 0 };
    for (int k = 1; k <= 10; k++) {
        float amp = (0.35f + 0.65f * rand_f(rng)) / powf((float)k, 1.35f);
        float ph = rand_f(rng) * 2.0f * (float)M_PI;
        float cr = amp * cosf(ph);
        float ci = amp * sinf(ph);
        re[k] = cr;
        im[k] = ci;
        re[FFT_N - k] = cr;
        im[FFT_N - k] = -ci;
    }
    ifft64(re, im);
    float mean = 0.0f;
    for (int i = 0; i < FFT_N; i++) mean += re[i];
    mean /= (float)FFT_N;
    float peak = 0.001f;
    for (int i = 0; i < FFT_N; i++) {
        float v = re[i] - mean;
        if (fabsf(v) > peak) peak = fabsf(v);
    }
    for (int i = 0; i < FFT_N; i++)
        out[i] = (re[i] - mean) / peak;
}

static inline float sample_wave(const float *w, float pos)
{
    float x = pos * (float)FFT_N;
    int i0 = ((int)floorf(x)) & (FFT_N - 1);
    int i1 = (i0 + 1) & (FFT_N - 1);
    float f = x - floorf(x);
    return w[i0] * (1.0f - f) + w[i1] * f;
}

static inline uint32_t lerp_rgb(uint32_t a, uint32_t b, float t)
{
    int ar = (int)((a >> 16) & 255), ag = (int)((a >> 8) & 255), ab = (int)(a & 255);
    int br = (int)((b >> 16) & 255), bg = (int)((b >> 8) & 255), bb = (int)(b & 255);
    int r = ar + (int)((br - ar) * t);
    int g = ag + (int)((bg - ag) * t);
    int bl = ab + (int)((bb - ab) * t);
    return (uint32_t)((r << 16) | (g << 8) | bl);
}

static inline uint32_t edge_color(float yf, float phase)
{
    float u = yf * 1.4f + phase * 0.6f;
    u -= floorf(u);
    if (u < 0.333f) return lerp_rgb(C_ACCENT, C_SPEC5, u * 3.0f);
    if (u < 0.666f) return lerp_rgb(C_SPEC5, C_SPEC1, (u - 0.333f) * 3.0f);
    return lerp_rgb(C_SPEC1, C_ACCENT, (u - 0.666f) * 3.0f);
}

static inline uint32_t blend_rgb(uint32_t dst, uint32_t src, int alpha)
{
    if (alpha <= 0) return dst;
    if (alpha >= 256) return 0xff000000u | src;
    uint32_t rb = (((src & 0xff00ffu) * (uint32_t)alpha + (dst & 0xff00ffu) * (uint32_t)(256 - alpha)) >> 8) & 0xff00ffu;
    uint32_t gg = (((src & 0x00ff00u) * (uint32_t)alpha + (dst & 0x00ff00u) * (uint32_t)(256 - alpha)) >> 8) & 0x00ff00u;
    return 0xff000000u | rb | gg;
}

static uint32_t *snapshot_over_bg(lv_obj_t *obj, int w, int h)
{
    lv_draw_buf_t *db = lv_snapshot_take(obj, LV_COLOR_FORMAT_ARGB8888);
    if (!db || !db->data) {
        if (db) lv_draw_buf_destroy(db);
        return NULL;
    }
    uint32_t *out = malloc((size_t)w * (size_t)h * 4);
    if (!out) {
        lv_draw_buf_destroy(db);
        return NULL;
    }
    const uint32_t bg = 0xff000000u | C_BG;
    for (int i = 0; i < w * h; i++) out[i] = bg;
    int sw = (int)db->header.w < w ? (int)db->header.w : w;
    int sh = (int)db->header.h < h ? (int)db->header.h : h;
    int stride_px = (int)(db->header.stride / 4);
    const uint32_t *src = (const uint32_t *)db->data;
    for (int y = 0; y < sh; y++) {
        const uint32_t *srow = src + (size_t)y * (size_t)stride_px;
        uint32_t *drow = out + (size_t)y * (size_t)w;
        for (int x = 0; x < sw; x++) {
            uint32_t p = srow[x];
            int a = (int)((p >> 24) & 255);
            if (a == 255) drow[x] = p;
            else if (a > 0) drow[x] = blend_rgb(bg, p & 0x00ffffffu, a + 1);
        }
    }
    lv_draw_buf_destroy(db);
    return out;
}

static void wipe_free_data(wipe_state_t *ws)
{
    free(ws->old_px);
    free(ws->new_px);
    free(ws->comp_px);
    free(ws->prev_bx);
    free(ws->cur_bx);
    free(ws);
}

static void wipe_cb(void *var, int32_t v)
{
    wipe_state_t *ws = var;
    if (!ws || ws->cleaning || !ws->img) return;
    float t = (float)v / 1024.0f;
    float pad = (float)(ws->amp + ws->glow_r + 2);
    float cx = ws->dir >= 0
        ? (-pad + ((float)ws->w + 2.0f * pad) * t)
        : ((float)ws->w + pad - ((float)ws->w + 2.0f * pad) * t);
    float env = 0.35f + 0.65f * sinf(t * (float)M_PI);
    float inv_h = ws->h > 1 ? 1.0f / (float)(ws->h - 1) : 1.0f;
    float inv_gr = ws->glow_r > 0 ? 1.0f / (float)ws->glow_r : 1.0f;

    int x_lo = ws->w, x_hi = 0;
    for (int y = 0; y < ws->h; y++) {
        float yf = (float)y * inv_h;
        // Blend between the two FFT waveforms as the curve sweeps so the edge ripples organically.
        float wa = sample_wave(ws->wave_a, yf * 0.85f + t * 0.15f);
        float wb = sample_wave(ws->wave_b, yf * 0.85f - t * 0.20f + 1.0f);
        float disp = (float)ws->amp * env * (wa * (1.0f - t) + wb * t);
        int bx = (int)lroundf(cx + disp);
        ws->cur_bx[y] = (int16_t)bx;

        int lo = (bx < ws->prev_bx[y] ? bx : ws->prev_bx[y]) - ws->glow_r - 2;
        int hi = (bx > ws->prev_bx[y] ? bx : ws->prev_bx[y]) + ws->glow_r + 2;
        if (lo < 0) lo = 0;
        if (hi >= ws->w) hi = ws->w - 1;
        if (lo < x_lo) x_lo = lo;
        if (hi > x_hi) x_hi = hi;

        if (lo <= hi) {
            uint32_t *drow = ws->comp_px + (size_t)y * (size_t)ws->w;
            const uint32_t *orow = ws->old_px + (size_t)y * (size_t)ws->w;
            const uint32_t *nrow = ws->new_px + (size_t)y * (size_t)ws->w;
            uint32_t ecol = edge_color(yf, t);
            for (int x = lo; x <= hi; x++) {
                uint32_t base = ws->dir >= 0 ? (x < bx ? nrow[x] : orow[x]) : (x > bx ? nrow[x] : orow[x]);
                int d = abs(x - bx);
                if (d <= ws->glow_r) {
                    if (d <= 1) {
                        uint32_t core = lerp_rgb(ecol, 0xffffffu, d == 0 ? 0.72f : 0.35f);
                        drow[x] = 0xff000000u | core;
                    } else {
                        float fall = 1.0f - (float)d * inv_gr;
                        int a = (int)(fall * fall * (ws->glow_r >= 12 ? 210.0f : 155.0f));
                        drow[x] = blend_rgb(base, ecol, a);
                    }
                } else {
                    drow[x] = base;
                }
            }
        }
        ws->prev_bx[y] = (int16_t)bx;
    }

    if (x_lo <= x_hi) {
        lv_area_t coords, dirty;
        lv_obj_get_coords(ws->img, &coords);
        dirty.x1 = coords.x1 + x_lo;
        dirty.y1 = coords.y1;
        dirty.x2 = coords.x1 + x_hi;
        dirty.y2 = coords.y1 + ws->h - 1;
        lv_image_cache_drop(&ws->dsc);
        lv_obj_invalidate_area(ws->img, &dirty);
    }

    uint32_t now = now_ms();
    active_ms += now - ws->last_ms < 100 ? now - ws->last_ms : 0;
    ws->last_ms = now;
}

static void wipe_cancel(void)
{
    wipe_state_t *ws = active_wipe;
    if (!ws) return;
    active_wipe = NULL;
    ws->cleaning = true;
    lv_anim_delete(ws, wipe_cb);
    if (ws->img) {
        lv_image_cache_drop(&ws->dsc);
        lv_obj_t *img = ws->img;
        ws->img = NULL;
        lv_obj_delete(img);
    }
    wipe_free_data(ws);
}

static void wipe_deleted(lv_event_t *e)
{
    wipe_state_t *ws = lv_event_get_user_data(e);
    if (!ws || ws->cleaning) return;
    if (active_wipe == ws) active_wipe = NULL;
    ws->cleaning = true;
    lv_anim_delete(ws, wipe_cb);
    ws->img = NULL;
    wipe_free_data(ws);
}

static void wipe_done(lv_anim_t *a)
{
    wipe_state_t *ws = a->var;
    if (!ws || ws->cleaning) return;
    if (active_wipe == ws) active_wipe = NULL;
    ws->cleaning = true;
    if (ws->img) {
        lv_image_cache_drop(&ws->dsc);
        lv_obj_t *img = ws->img;
        ws->img = NULL;
        lv_obj_delete(img);
    }
    wipe_free_data(ws);
}

void fx_transition(lv_obj_t *oldp, lv_obj_t *newp, int dir)
{
    wipe_cancel();
    if (level == FX_BASIC || shed >= 2 || !oldp || oldp == newp || hal_blanked()) {
        if (oldp && oldp != newp) vis(oldp, false);
        vis(newp, true);
        return;
    }

    lv_obj_t *content = lv_obj_get_parent(newp);
    lv_obj_update_layout(content);
    int w = lv_obj_get_width(content), h = lv_obj_get_height(content);
    if (w <= 0 || h <= 0) {
        vis(oldp, false);
        vis(newp, true);
        return;
    }

    // Snapshot old screen before hiding it, then swap and snapshot new screen.
    uint32_t *old_px = snapshot_over_bg(oldp, w, h);
    vis(oldp, false);
    vis(newp, true);
    uint32_t *new_px = snapshot_over_bg(newp, w, h);
    uint32_t *comp_px = malloc((size_t)w * (size_t)h * 4);
    int16_t *prev_bx = malloc((size_t)h * sizeof(int16_t));
    int16_t *cur_bx = malloc((size_t)h * sizeof(int16_t));
    if (!old_px || !new_px || !comp_px || !prev_bx || !cur_bx) {
        free(old_px);
        free(new_px);
        free(comp_px);
        free(prev_bx);
        free(cur_bx);
        return;
    }

    memcpy(comp_px, old_px, (size_t)w * (size_t)h * 4);
    int init_x = dir >= 0 ? -1 : w;
    for (int y = 0; y < h; y++) prev_bx[y] = cur_bx[y] = (int16_t)init_x;

    wipe_state_t *ws = calloc(1, sizeof *ws);
    if (!ws) {
        free(old_px);
        free(new_px);
        free(comp_px);
        free(prev_bx);
        free(cur_bx);
        return;
    }
    ws->old_px = old_px;
    ws->new_px = new_px;
    ws->comp_px = comp_px;
    ws->prev_bx = prev_bx;
    ws->cur_bx = cur_bx;
    ws->w = w;
    ws->h = h;
    ws->dir = dir;
    ws->amp = level == FX_FULL ? 36 : 24;
    ws->glow_r = level == FX_FULL ? 14 : 8;
    ws->last_ms = now_ms();

    uint32_t seed = now_ms() ^ (++wipe_seq * 2654435761u) ^ 0x9e3779b9u;
    if (!seed) seed = 1;
    gen_fft_wave(ws->wave_a, &seed);
    gen_fft_wave(ws->wave_b, &seed);

    ws->dsc.header.magic = LV_IMAGE_HEADER_MAGIC;
    ws->dsc.header.cf = LV_COLOR_FORMAT_XRGB8888;
    ws->dsc.header.w = (uint32_t)w;
    ws->dsc.header.h = (uint32_t)h;
    ws->dsc.header.stride = (uint32_t)w * 4;
    ws->dsc.data_size = (uint32_t)w * (uint32_t)h * 4;
    ws->dsc.data = (const uint8_t *)ws->comp_px;

    ws->img = lv_image_create(content);
    lv_obj_add_flag(ws->img, LV_OBJ_FLAG_IGNORE_LAYOUT | LV_OBJ_FLAG_FLOATING);
    lv_obj_remove_flag(ws->img, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_set_pos(ws->img, 0, 0);
    lv_obj_set_size(ws->img, w, h);
    lv_image_set_src(ws->img, &ws->dsc);
    lv_obj_add_event_cb(ws->img, wipe_deleted, LV_EVENT_DELETE, ws);

    active_wipe = ws;
    lv_anim_t a;
    lv_anim_init(&a);
    lv_anim_set_var(&a, ws);
    lv_anim_set_exec_cb(&a, wipe_cb);
    lv_anim_set_values(&a, 0, 1024);
    lv_anim_set_duration(&a, level == FX_FULL ? 360 : 240);
    lv_anim_set_path_cb(&a, lv_anim_path_ease_in_out);
    lv_anim_set_completed_cb(&a, wipe_done);
    lv_anim_start(&a);
}

// ---- button ripple and glow ----
// The ripple's animation runs on the ripple object itself, so LVGL drops it if the button
// (and with it the ripple) is deleted mid-animation.
typedef struct { int cx, cy, max; } ripple_t;

static void ripple_cb(void *var, int32_t v)
{
    lv_obj_t *o = var;
    ripple_t *r = lv_obj_get_user_data(o);
    int d = r->max * v / 1024;
    lv_obj_set_size(o, d, d);
    lv_obj_set_pos(o, r->cx - d / 2, r->cy - d / 2);
    lv_obj_set_style_bg_opa(o, (lv_opa_t)(90 * (1024 - v) / 1024), 0);
}

static void ripple_done(lv_anim_t *a) { lv_obj_delete(a->var); }
static void ripple_free(lv_event_t *e) { free(lv_event_get_user_data(e)); }

void fx_ripple(lv_obj_t *btn, int x, int y)
{
    if (level == FX_BASIC || shed >= 2) return;
    lv_area_t c;
    lv_obj_get_coords(btn, &c);
    ripple_t *r = calloc(1, sizeof *r);
    if (!r) return;
    lv_obj_t *o = mk_box(btn);
    lv_obj_add_flag(o, LV_OBJ_FLAG_IGNORE_LAYOUT | LV_OBJ_FLAG_FLOATING);
    lv_obj_set_style_radius(o, LV_RADIUS_CIRCLE, 0);
    lv_obj_set_style_bg_color(o, lv_color_hex(C_ACCENT), 0);
    lv_obj_set_user_data(o, r);
    lv_obj_add_event_cb(o, ripple_free, LV_EVENT_DELETE, r);
    r->cx = x - c.x1;
    r->cy = y - c.y1;
    int w = lv_area_get_width(&c), h = lv_area_get_height(&c);
    r->max = 2 * (w > h ? w : h);
    if (r->max > 260) r->max = 260;
    lv_anim_t a;
    lv_anim_init(&a);
    lv_anim_set_var(&a, o);
    lv_anim_set_exec_cb(&a, ripple_cb);
    lv_anim_set_values(&a, 80, 1024);
    lv_anim_set_duration(&a, level == FX_FULL ? 420 : 300);
    lv_anim_set_path_cb(&a, lv_anim_path_ease_out);
    lv_anim_set_completed_cb(&a, ripple_done);
    lv_anim_start(&a);
}

static void press_cb(lv_event_t *e)
{
    if (level == FX_BASIC) return;
    lv_obj_t *b = lv_event_get_current_target_obj(e);
    lv_indev_t *in = lv_indev_active();
    if (!in) return;
    lv_point_t p;
    lv_indev_get_point(in, &p);
    fx_ripple(b, p.x, p.y);
}

void fx_button(lv_obj_t *btn)
{
    lv_obj_add_event_cb(btn, press_cb, LV_EVENT_PRESSED, NULL);
    // cyan glow while held: outline is cheap, the shadow only in full
    lv_obj_set_style_outline_color(btn, lv_color_hex(C_ACCENT), LV_STATE_PRESSED);
    lv_obj_set_style_outline_width(btn, 2, LV_STATE_PRESSED);
    lv_obj_set_style_outline_opa(btn, 140, LV_STATE_PRESSED);
    {
        lv_obj_set_style_shadow_color(btn, lv_color_hex(C_ACCENT), LV_STATE_PRESSED);
        lv_obj_set_style_shadow_width(btn, 16, LV_STATE_PRESSED);
        lv_obj_set_style_shadow_opa(btn, 110, LV_STATE_PRESSED);
    }
}

// ---- card shine ----
static void shine_x(void *o, int32_t v) { lv_obj_set_x(o, v); }
static void shine_done(lv_anim_t *a) { lv_obj_delete(a->var); }

void fx_shine(lv_obj_t *card)
{
    if (level < FX_FULL || shed >= 1 || !card || !fx_ambient()) return;
    static lv_grad_dsc_t g;
    if (!g.stops_count) {
        g.dir = LV_GRAD_DIR_HOR;
        g.stops_count = 3;
        for (int i = 0; i < 3; i++) { g.stops[i].color = lv_color_white(); g.stops[i].frac = (uint8_t)(i * 127); }
        g.stops[0].opa = 0; g.stops[1].opa = 38; g.stops[2].opa = 0;
    }
    lv_obj_update_layout(card);
    int w = lv_obj_get_width(card), h = lv_obj_get_height(card);
    lv_obj_t *band = mk_box(card);
    lv_obj_add_flag(band, LV_OBJ_FLAG_IGNORE_LAYOUT | LV_OBJ_FLAG_FLOATING);
    lv_obj_set_size(band, 70, h - 14);
    lv_obj_set_y(band, 7 - lv_obj_get_style_pad_top(card, 0));
    lv_obj_set_style_bg_grad(band, &g, 0);
    lv_obj_set_style_bg_opa(band, LV_OPA_COVER, 0);
    lv_anim_t a;
    lv_anim_init(&a);
    lv_anim_set_var(&a, band);
    lv_anim_set_exec_cb(&a, shine_x);
    lv_anim_set_values(&a, -90, w);
    lv_anim_set_duration(&a, 1000);
    lv_anim_set_path_cb(&a, lv_anim_path_ease_in_out);
    lv_anim_set_completed_cb(&a, shine_done);
    lv_anim_start(&a);
}

// ---- frame clock ----
void fx_on_frame(fx_frame_cb cb) { if (nframe_cbs < 4) frame_cbs[nframe_cbs++] = cb; }
void fx_demand(void) { demanded = true; }


static void frame_cb(lv_timer_t *t)
{
    (void)t;
    uint32_t now = now_ms(), dt = now - last_frame;
    last_frame = now;
    if (dt > 100) dt = 100;
    demanded = false;
    particles_step((float)dt / 1000.0f);
    stripe_step((float)dt / 1000.0f);
    rings_step(now);
    marker_step(now);
    for (int i = 0; i < nframe_cbs; i++) frame_cbs[i](dt);
    if (demanded) active_ms += dt;
}

// ---- measurement ----
double fx_cpu_seconds(void)
{
    struct timespec ts;
    clock_gettime(CLOCK_PROCESS_CPUTIME_ID, &ts);
    return (double)ts.tv_sec + (double)ts.tv_nsec / 1e9;
}

static fx_stats_t stats;
static lv_obj_t *ovl;
static uint32_t low_ms;

fx_stats_t fx_stats(void) { return stats; }

// Every 250 ms: frames and how much of the window effects wanted frames. Two busy windows
// in a row under 45 FPS shed the most expensive effects (governor, no rebuild); five calm
// seconds bring them back. If shedding everything still isn't enough for 3 s, the level
// drops (that one rebuilds the UI).
static void stats_cb(lv_timer_t *t)
{
    (void)t;
    static uint32_t t0, f0, s_t0, s_f0;
    static double s_c0;
    static float act_acc;
    static int nwin;
    uint32_t now = now_ms(), f = hal_frames();
    double c = fx_cpu_seconds();
    if (!t0) { t0 = s_t0 = now; f0 = s_f0 = f; s_c0 = c; return; }
    float dt = (float)(now - t0) / 1000.0f;
    float fps = (float)(f - f0) / dt, act = (float)active_ms / 1000.0f / dt;
    if (act > 1) act = 1;
    bool busy = act > 0.6f;
    static int quiet;
    quiet = act < 0.1f ? quiet + 1 : 0;
    if (quiet >= 4 && shed) { shed = 0; low_ms = 0; }   // nothing animating for a second
    if (forced >= 0 || g_set.fx_level >= 0) {
        static int bad;
        if (busy && fps < 45) bad++;
        else bad = 0;
        if (bad >= 2) {                       // two windows in a row: about half a second
            bad = 0;
            if (shed < 2) shed++;
            shed_good_since = now;
            if (shed == 2) low_ms += now - t0;
        } else {
            low_ms = 0;
            if (busy && fps < 55) shed_good_since = now;
            if (shed > 0 && now - shed_good_since > 5000) { shed--; shed_good_since = now; }
        }
        if (low_ms >= 3000 && level > FX_BASIC) {
            // last resort, and only flags: no rebuild (a rebuild stalls the UI for a moment)
            if (dropped_from < 0) dropped_from = level;
            level--;
            fx_apply_level();
            ui_toast_fmt(false, "Effects lowered to %s (%.0f FPS)", fx_level_name(level), (double)fps);
            shed = 0;
            low_ms = 0;
        }
    }
    t0 = now; f0 = f;
    active_total += active_ms;
    active_ms = 0;
    act_acc += act;
    // one-second figures for the overlay, settings and the bench
    if (++nwin >= 4) {
        float sdt = (float)(now - s_t0) / 1000.0f;
        stats.fps = (float)(f - s_f0) / sdt;
        stats.cpu = (float)((c - s_c0) / sdt * 100.0);
        stats.active = act_acc / (float)nwin;
        s_t0 = now; s_f0 = f; s_c0 = c;
        act_acc = 0;
        nwin = 0;
        if (ovl) {
            if (g_set.overlay) {
                char b[96];
                snprintf(b, sizeof b, "%2.0f fps  %4.1f%% cpu  %s%s%s", (double)stats.fps, (double)stats.cpu,
                         fx_level_name(level), dropped_from >= 0 ? " (auto)" : "", shed ? (shed > 1 ? " shed2" : " shed1") : "");
                if (strcmp(lv_label_get_text(ovl), b)) lv_label_set_text(ovl, b);
                vis(ovl, true);
            } else {
                vis(ovl, false);
            }
        }
    }
}

void fx_overlay(void)
{
    if (ovl) return;
    ovl = lv_label_create(lv_layer_sys());
    lv_obj_set_style_text_font(ovl, F12, 0);
    lv_obj_set_style_text_color(ovl, lv_color_hex(C_OK), 0);
    lv_obj_set_style_bg_color(ovl, lv_color_hex(0x000000), 0);
    lv_obj_set_style_bg_opa(ovl, 170, 0);
    lv_obj_set_style_pad_hor(ovl, 6, 0);
    lv_obj_set_style_pad_ver(ovl, 2, 0);
    lv_obj_align(ovl, LV_ALIGN_BOTTOM_LEFT, 4, -4);
    lv_label_set_text(ovl, "");
    lv_obj_add_flag(ovl, LV_OBJ_FLAG_HIDDEN);
}

void fx_init(void)
{
    level = g_set.fx_level;
    if (level < FX_BASIC || level > FX_FULL) level = FX_FULL;
    frame_timer = lv_timer_create(frame_cb, LV_DEF_REFR_PERIOD, NULL);   // motion is time based
    stats_timer = lv_timer_create(stats_cb, 250, NULL);
    last_frame = now_ms();
    fx_wake();
}

void fx_tick(const printer_t *p)
{
    static char last_state[16];
    if (strcmp(p->pstate, last_state)) { copy_str(last_state, sizeof last_state, p->pstate); fx_wake(); }
    fx_stripe_run(!strcmp(p->pstate, "printing"));
    // the clock only runs while there is something ambient to animate
    bool on = fx_ambient();
    if (on && lv_timer_get_paused(frame_timer)) { last_frame = now_ms(); lv_timer_resume(frame_timer); }
    if (!on && !lv_timer_get_paused(frame_timer)) lv_timer_pause(frame_timer);
}

// Applies the level to what is already built, without rebuilding: particles and ring orbits
// hide below full, cards go opaque.
void fx_apply_level(void)
{
    for (int i = 0; i < nparts; i++) vis(parts[i].o, level >= FX_FULL);
    for (int i = 0; i < nrings; i++) {
        vis(rings[i]->glow, level >= FX_LITE);
        vis(rings[i]->orb1, level >= FX_FULL);
        vis(rings[i]->orb2, level >= FX_FULL);
    }
    theme_level(level);
}

void fx_set_level(int l)
{
    if (l < FX_BASIC) l = FX_BASIC;
    if (l > FX_FULL) l = FX_FULL;
    dropped_from = -1;
    if (l == level) return;
    level = l;
    shed = 0;
    fx_apply_level();               // flags only, no rebuild
}

void fx_shed_reset(void) { shed = 0; }
