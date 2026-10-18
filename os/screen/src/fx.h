// Visual effects in the k2ctl dashboard's style, in three levels like the dashboard's
// effects tier: full, lite, basic. Ambient effects (particles, the moving spectrum stripe,
// the ring orbit, the printhead pulse) share one frame clock that only runs for a while
// after a touch or a print state change, so a printer nobody looks at costs no frames.
#ifndef K2_FX_H
#define K2_FX_H

#include "app.h"

enum { FX_BASIC = 0, FX_LITE = 1, FX_FULL = 2 };

void fx_init(void);
int fx_level(void);                          // in effect now (after any auto-drop)
const char *fx_level_name(int level);
void fx_set_level(int level);                // from settings: rebuilds the UI
bool fx_ambient(void);                       // ambient effects running now
void fx_wake(void);                          // restart the ambient window (state change)
void fx_force_ambient(int mode);             // bench: -1 off, 0 automatic, 1 on
void fx_tick(const printer_t *p);            // 200 ms UI tick

void fx_build(lv_obj_t *root);               // particle field, behind everything else
void fx_overlay(void);                       // FPS/CPU overlay on the system layer
lv_obj_t *fx_stripe(lv_obj_t *parent, int x, int y, int w);
void fx_stripe_run(bool printing);
void fx_transition(lv_obj_t *oldp, lv_obj_t *newp, int dir);  // instant swap + accent wipe
int fx_shed(void);
void fx_shed_reset(void);                    // bench: start each phase clean
uint32_t fx_active_total(void);              // ms effects wanted frames since start
void fx_apply_level(void);                           // governor: 0 all effects, 1 extras off, 2 essentials only
void fx_button(lv_obj_t *btn);               // ripple + glow on press
void fx_ripple(lv_obj_t *btn, int x, int y); // logical screen coordinates
void fx_shine(lv_obj_t *card);               // light band sweeping across a card
void fx_marker(lv_obj_t *marker);            // pulse this while ambient (NULL to stop)

// progress ring: gradient arc with a glow, orbit dashes and a head dot
lv_obj_t *fx_ring_create(lv_obj_t *parent, int size);
void fx_ring_set(lv_obj_t *ring, float pct, bool active);
void fx_ring_note(lv_obj_t *ring, const char *text);   // small line under the percent ("" hides it)
// Money leaving: n coins or notes drift up out of the ring's note, sway, turn over once and
// fade. img is the real coin or note (NULL: the glyph text instead). big is a whole unit
// going: larger, slower, and the note flinches.
void fx_money(lv_obj_t *ring, const lv_image_dsc_t *img, const char *glyph, int n, bool big);
void fx_coins(lv_obj_t *ring, int n, bool big);        // fx_money with a "$"

// numbers that roll to a new value instead of jumping
typedef struct {
    lv_obj_t *lbl;
    double shown, target;
    char fmt[24];
    bool valid;
} roll_t;
void roll_bind(roll_t *r, lv_obj_t *lbl, const char *fmt);   // fmt has one %f-style conversion
void roll_to(roll_t *r, double v);
void roll_text(roll_t *r, const char *text);                 // non-numeric ("--")

// per-frame work for other modules (the model view's growth), called while ambient
typedef void (*fx_frame_cb)(uint32_t dt_ms);
void fx_on_frame(fx_frame_cb cb);
void fx_demand(void);                        // "I changed something this frame"

// measurements, also used by --bench
typedef struct { float fps, cpu, active; } fx_stats_t;
fx_stats_t fx_stats(void);                   // last full second
double fx_cpu_seconds(void);                 // process CPU time

#endif
