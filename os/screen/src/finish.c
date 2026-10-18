// The finish screen: when a print goes from printing to complete the whole panel celebrates
// for as long as the finish tune plays and a bit more. Confetti in the spectrum colours
// drifts down and sways, a big check pops in a ring, the job's name, time and cost sit under
// it, and the one useful button is right there: when the job fed from the spool holder,
// "Unload the spool holder" opens that guide; otherwise "Done". A tap anywhere else or 25 s
// closes it. Opened only on a live transition, never for a job that was already finished
// when the screen started.
#include "ui.h"
#include "fx.h"
#include "hal.h"
#include "locale.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <math.h>

#define CONFETTI 46

typedef struct {
    lv_obj_t *o;
    float x, y, vy, sway, phase, w;
} flake_t;

typedef struct {
    lv_obj_t *bg, *ring, *check, *title, *name, *line, *btn, *skip;
    flake_t fl[CONFETTI];
    lv_timer_t *tick, *close;
    uint32_t t0;
    int sw, sh;
    bool from_rack;
} finish_t;

static finish_t *fin;

static const uint32_t SPEC[5] = { C_SPEC1, C_SPEC2, C_SPEC3, C_SPEC4, C_SPEC5 };

static void finish_close(void)
{
    if (!fin) return;
    lv_obj_delete(fin->bg);   // the delete event frees the rest
}

static void gone_cb(lv_event_t *e)
{
    (void)e;
    if (!fin) return;
    lv_timer_delete(fin->tick);
    if (fin->close) lv_timer_delete(fin->close);
    lv_anim_delete(fin, NULL);
    free(fin);
    fin = NULL;
}

static void tap_close_cb(lv_event_t *e) { (void)e; finish_close(); }

static void unload_cb(lv_event_t *e)
{
    (void)e;
    finish_close();
    ui_show(SCR_CFS);
    ui_unload_guide();
}

static void close_timer_cb(lv_timer_t *t) { (void)t; if (fin) { fin->close = NULL; finish_close(); } }

// the confetti: each flake falls at its own speed and sways; one that leaves the bottom comes
// back in at the top so the fall never ends while the screen is up
static void tick_cb(lv_timer_t *t)
{
    (void)t;
    finish_t *f = fin;
    if (!f) return;
    float dt = 0.05f;
    for (int i = 0; i < CONFETTI; i++) {
        flake_t *k = &f->fl[i];
        k->y += k->vy * dt;
        k->phase += dt * (1.5f + k->w * 0.02f);
        float x = k->x + sinf(k->phase) * k->sway;
        if (k->y > f->sh + 12) { k->y = -14 - (float)(rand() % 60); k->x = (float)(rand() % f->sw); }
        lv_obj_set_pos(k->o, (int)x, (int)k->y);
        // a flake "turns over": its height breathes with the sway
        int h = 4 + (int)(fabsf(cosf(k->phase * 1.3f)) * k->w * 0.6f);
        lv_obj_set_height(k->o, h < 3 ? 3 : h);
    }
    fx_demand();
}

static void ring_anim(void *var, int32_t v)
{
    finish_t *f = var;
    // the ring pops: scales from 0.2 to 1.1 and settles at 1.0 (v 0..1000)
    float s = v < 700 ? 0.2f + 0.9f * (v / 700.0f) : 1.1f - 0.1f * ((v - 700) / 300.0f);
    int d = (int)(132 * s);
    lv_obj_set_size(f->ring, d, d);
    lv_obj_set_style_radius(f->ring, d / 2, 0);
    lv_obj_set_style_border_width(f->ring, 5 + (int)(3 * s), 0);
    lv_obj_align(f->ring, LV_ALIGN_TOP_MID, 0, f->sh / 7 - (d - 132) / 2);
    lv_obj_align_to(f->check, f->ring, LV_ALIGN_CENTER, 0, 0);
    lv_obj_set_style_opa(f->check, (lv_opa_t)(v < 400 ? 0 : (v - 400) * 255 / 600), 0);
}

void ui_finish_show(const printer_t *p)
{
    if (fin) return;
    finish_t *f = calloc(1, sizeof *f);
    fin = f;
    f->sw = lv_display_get_horizontal_resolution(NULL);
    f->sh = lv_display_get_vertical_resolution(NULL);
    f->from_rack = p->cfs_enable == 0;
    f->t0 = now_ms();
    bool portrait = layout_portrait();

    f->bg = lv_obj_create(lv_layer_top());
    lv_obj_remove_style_all(f->bg);
    lv_obj_set_size(f->bg, LV_PCT(100), LV_PCT(100));
    lv_obj_set_style_bg_color(f->bg, lv_color_hex(C_BG_DEEP), 0);
    lv_obj_set_style_bg_opa(f->bg, 235, 0);
    lv_obj_add_flag(f->bg, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_remove_flag(f->bg, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_add_event_cb(f->bg, gone_cb, LV_EVENT_DELETE, NULL);
    lv_obj_add_event_cb(f->bg, tap_close_cb, LV_EVENT_CLICKED, NULL);

    // confetti behind the text
    for (int i = 0; i < CONFETTI; i++) {
        flake_t *k = &f->fl[i];
        k->w = 6 + (float)(rand() % 9);
        k->x = (float)(rand() % f->sw);
        k->y = -(float)(rand() % (f->sh + 40));
        k->vy = 70 + (float)(rand() % 90);
        k->sway = 8 + (float)(rand() % 18);
        k->phase = (float)(rand() % 628) / 100.0f;
        k->o = lv_obj_create(f->bg);
        lv_obj_remove_style_all(k->o);
        lv_obj_set_size(k->o, (int)k->w, 6);
        lv_obj_set_style_bg_opa(k->o, 230, 0);
        lv_obj_set_style_bg_color(k->o, lv_color_hex(SPEC[i % 5]), 0);
        lv_obj_set_style_radius(k->o, 2, 0);
        lv_obj_remove_flag(k->o, LV_OBJ_FLAG_CLICKABLE);
    }

    // the ring and the check
    f->ring = lv_obj_create(f->bg);
    lv_obj_remove_style_all(f->ring);
    lv_obj_set_style_border_color(f->ring, lv_color_hex(C_OK), 0);
    lv_obj_set_style_border_opa(f->ring, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(f->ring, lv_color_hex(C_OK), 0);
    lv_obj_set_style_bg_opa(f->ring, 40, 0);
    lv_obj_set_style_shadow_color(f->ring, lv_color_hex(C_OK), 0);
    lv_obj_set_style_shadow_width(f->ring, 40, 0);
    lv_obj_set_style_shadow_opa(f->ring, 110, 0);
    lv_obj_remove_flag(f->ring, LV_OBJ_FLAG_CLICKABLE);
    f->check = mk_label(f->bg, F48, C_OK, LV_SYMBOL_OK);
    lv_obj_remove_flag(f->check, LV_OBJ_FLAG_CLICKABLE);
    ring_anim(f, 0);
    lv_anim_t a;
    lv_anim_init(&a);
    lv_anim_set_var(&a, f);
    lv_anim_set_exec_cb(&a, ring_anim);
    lv_anim_set_values(&a, 0, 1000);
    lv_anim_set_duration(&a, 900);
    lv_anim_set_path_cb(&a, lv_anim_path_ease_out);
    lv_anim_start(&a);

    // the words
    int ty = f->sh / 7 + 132 + 18;
    f->title = mk_label(f->bg, portrait ? F28 : F40, C_TEXT, "Print finished");
    lv_obj_align(f->title, LV_ALIGN_TOP_MID, 0, ty);
    char b[160], dur[24], cost[32];
    fmt_dur(dur, sizeof dur, p->total_duration > 0 ? p->total_duration : p->print_duration);
    const char *fn = strrchr(p->filename, '/');
    fn = fn ? fn + 1 : p->filename;
    f->name = mk_label(f->bg, F20, C_ACCENT, fn[0] ? fn : "the job");
    lv_obj_set_width(f->name, f->sw - 60);
    lv_obj_set_style_text_align(f->name, LV_TEXT_ALIGN_CENTER, 0);
    lv_label_set_long_mode(f->name, LV_LABEL_LONG_DOT);
    lv_obj_align(f->title, LV_ALIGN_TOP_MID, 0, ty);
    lv_obj_align(f->name, LV_ALIGN_TOP_MID, 0, ty + (portrait ? 40 : 52));
    if (p->job_cost > 0) {
        fmt_money(cost, sizeof cost, p->currency, p->job_cost);
        snprintf(b, sizeof b, "%s   " LV_SYMBOL_BULLET "   %s   " LV_SYMBOL_BULLET "   %s", dur, cost,
                 f->from_rack ? "from the spool holder" : "from the CFS");
    } else {
        snprintf(b, sizeof b, "%s   " LV_SYMBOL_BULLET "   %s", dur, f->from_rack ? "from the spool holder" : "from the CFS");
    }
    f->line = mk_label(f->bg, F16, C_MUTED, b);
    lv_obj_align(f->line, LV_ALIGN_TOP_MID, 0, ty + (portrait ? 70 : 84));

    // the buttons
    f->btn = mk_btn(f->bg, f->from_rack ? LV_SYMBOL_UPLOAD : LV_SYMBOL_OK, f->from_rack ? "Unload the spool holder" : "Done", BTN_PRIMARY);
    lv_obj_set_size(f->btn, 300, 56);
    lv_obj_align(f->btn, LV_ALIGN_BOTTOM_MID, f->from_rack ? -90 : 0, -24);
    lv_obj_add_event_cb(f->btn, f->from_rack ? unload_cb : tap_close_cb, LV_EVENT_CLICKED, NULL);
    if (f->from_rack) {
        f->skip = mk_btn(f->bg, NULL, "Later", BTN_NORMAL);
        lv_obj_set_size(f->skip, 150, 56);
        lv_obj_align(f->skip, LV_ALIGN_BOTTOM_MID, 150, -24);
        lv_obj_add_event_cb(f->skip, tap_close_cb, LV_EVENT_CLICKED, NULL);
    }
    lv_obj_t *hint = mk_label(f->bg, F12, C_DIM, "tap anywhere to close");
    lv_obj_align(hint, LV_ALIGN_BOTTOM_MID, 0, -6);

    f->tick = lv_timer_create(tick_cb, 50, NULL);
    f->close = lv_timer_create(close_timer_cb, 25000, NULL);
    lv_timer_set_repeat_count(f->close, 1);
    hal_wake();
    fx_wake();
}

bool ui_finish_open(void) { return fin != NULL; }
