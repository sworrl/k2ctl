// LVGL display and input on top of the panel. Shared by the framebuffer build and the
// desktop PNG build, so the rotation, page flipping and touch mapping tested on the
// desktop is the code that runs on the printer.
//
// LVGL renders in DIRECT mode into one full logical buffer, which therefore always holds
// the whole current frame. At the end of a frame the dirty areas are copied (rotated if
// needed) into the hidden framebuffer page and that page is panned in. The hidden page is
// two frames old, so the areas of the previous frame are copied too.
#include "hal.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#if defined(__ARM_NEON) || defined(__ARM_NEON__)
#include <arm_neon.h>
#define HAVE_NEON 1
#endif

panel_t g_panel;
static lv_display_t *disp;
static lv_indev_t *indev;
static int rot;               // 0, 90, 180, 270
static int lw, lh;            // logical size
static uint32_t *lbuf;        // LVGL's full frame, lw x lh ARGB8888
static bool blanked, swallow;
static int back;              // page being written
static uint32_t frames, copied, last_input;

#define MAX_AREAS 48
static lv_area_t cur[MAX_AREAS], prev[MAX_AREAS];
static int ncur, nprev;
static bool cur_full, prev_full;

bool hal_blanked(void) { return blanked; }
uint32_t hal_frames(void) { return frames; }
uint32_t hal_copy_px(void) { return copied; }
uint32_t hal_last_input_ms(void) { return last_input; }

// Logical -> panel. 90 turns the picture clockwise onto the panel: the UI's top edge
// lands on the panel's right edge (verified upright on the printer, 2026-10-16).
void hal_logical_to_panel(int x, int y, int *px, int *py)
{
    switch (rot) {
    case 90:  *px = lh - 1 - y; *py = x; break;
    case 180: *px = lw - 1 - x; *py = lh - 1 - y; break;
    case 270: *px = y; *py = lw - 1 - x; break;
    default:  *px = x; *py = y; break;
    }
}

static void panel_to_logical(int px, int py, int *x, int *y)
{
    switch (rot) {
    case 90:  *x = py; *y = lh - 1 - px; break;
    case 180: *x = lw - 1 - px; *y = lh - 1 - py; break;
    case 270: *x = lw - 1 - py; *y = px; break;
    default:  *x = px; *y = py; break;
    }
}

// ---- copying an area to the panel ----
static inline uint32_t conv(uint32_t c) { return c | 0xff000000u; }

static void put_generic(uint8_t *page, int px, int py, uint32_t c)
{
    uint8_t *row = page + (size_t)py * g_panel.stride;
    if (g_panel.bpp == 32) {
        if (g_panel.rofs == 0) c = (c & 0xff00ff00u) | (c >> 16 & 0xff) | (c & 0xff) << 16;
        ((uint32_t *)row)[px] = c | 0xff000000u;
    } else {
        ((uint16_t *)row)[px] = (uint16_t)(((c >> 19) & 0x1f) << 11 | ((c >> 10) & 0x3f) << 5 | ((c >> 3) & 0x1f));
    }
}

// 4x4 block: rows a..d are four consecutive logical rows (4 pixels each). Writes the
// transposed block (column i of a..d becomes destination row i).
#ifdef HAVE_NEON
static bool use_neon = true;          // cleared if the start-up check disagrees
#endif

static inline void block4(const uint32_t *a, const uint32_t *b, const uint32_t *c, const uint32_t *d,
                          uint32_t *o0, uint32_t *o1, uint32_t *o2, uint32_t *o3)
{
#ifdef HAVE_NEON
    if (!use_neon) {
        uint32_t *o[4] = { o0, o1, o2, o3 };
        for (int i = 0; i < 4; i++) { o[i][0] = a[i]; o[i][1] = b[i]; o[i][2] = c[i]; o[i][3] = d[i]; }
        return;
    }
    uint32x4_t ra = vld1q_u32(a), rb = vld1q_u32(b), rc = vld1q_u32(c), rd = vld1q_u32(d);
    uint32x4x2_t t0 = vtrnq_u32(ra, rb), t1 = vtrnq_u32(rc, rd);
    vst1q_u32(o0, vcombine_u32(vget_low_u32(t0.val[0]), vget_low_u32(t1.val[0])));
    vst1q_u32(o1, vcombine_u32(vget_low_u32(t0.val[1]), vget_low_u32(t1.val[1])));
    vst1q_u32(o2, vcombine_u32(vget_high_u32(t0.val[0]), vget_high_u32(t1.val[0])));
    vst1q_u32(o3, vcombine_u32(vget_high_u32(t0.val[1]), vget_high_u32(t1.val[1])));
#else
    uint32_t *o[4] = { o0, o1, o2, o3 };
    for (int i = 0; i < 4; i++) { o[i][0] = a[i]; o[i][1] = b[i]; o[i][2] = c[i]; o[i][3] = d[i]; }
#endif
}

static void copy_area(uint8_t *page, const lv_area_t *ar)
{
    // grow to 4-pixel blocks (the logical buffer is complete, so extra pixels are valid)
    int x1 = ar->x1 & ~3, y1 = ar->y1 & ~3, x2 = ar->x2 | 3, y2 = ar->y2 | 3;
    if (x1 < 0) x1 = 0;
    if (y1 < 0) y1 = 0;
    if (x2 >= lw) x2 = lw - 1;
    if (y2 >= lh) y2 = lh - 1;
    if (x2 < x1 || y2 < y1) return;
    copied += (uint32_t)((x2 - x1 + 1) * (y2 - y1 + 1));
    bool native = g_panel.bpp == 32 && g_panel.rofs == 16;
    bool aligned = ((x2 - x1 + 1) & 3) == 0 && ((y2 - y1 + 1) & 3) == 0;
    int pstride = g_panel.stride / 4;
    if (native && rot == 0) {
        for (int y = y1; y <= y2; y++)
            memcpy(page + (size_t)y * g_panel.stride + (size_t)x1 * 4, lbuf + (size_t)y * lw + x1, (size_t)(x2 - x1 + 1) * 4);
        return;
    }
    if (native && aligned && (rot == 90 || rot == 270)) {
        uint32_t *dst = (uint32_t *)page;
        // tiles of 16 logical columns keep the source rows in cache
        for (int xt = x1; xt <= x2; xt += 16) {
            int xe = xt + 15 < x2 ? xt + 15 : x2;
            for (int y0 = y1; y0 <= y2; y0 += 4) {
                const uint32_t *r0 = lbuf + (size_t)y0 * lw, *r1 = r0 + lw, *r2 = r1 + lw, *r3 = r2 + lw;
                for (int x0 = xt; x0 <= xe; x0 += 4) {
                    if (rot == 90) {
                        // panel row x, columns lh-1-(y0+3) .. lh-1-y0, rows reversed
                        uint32_t *o = dst + (size_t)x0 * pstride + (lh - 4 - y0);
                        block4(r3 + x0, r2 + x0, r1 + x0, r0 + x0, o, o + pstride, o + 2 * pstride, o + 3 * pstride);
                    } else {
                        // panel row lw-1-x, columns y0 .. y0+3
                        uint32_t *o = dst + (size_t)(lw - 1 - x0) * pstride + y0;
                        block4(r0 + x0, r1 + x0, r2 + x0, r3 + x0, o, o - pstride, o - 2 * pstride, o - 3 * pstride);
                    }
                }
            }
        }
        return;
    }
    if (native && rot == 180) {
        for (int y = y1; y <= y2; y++) {
            uint32_t *d = (uint32_t *)(page + (size_t)(lh - 1 - y) * g_panel.stride);
            const uint32_t *s = lbuf + (size_t)y * lw;
            for (int x = x1; x <= x2; x++) d[lw - 1 - x] = s[x];
        }
        return;
    }
    for (int y = y1; y <= y2; y++)
        for (int x = x1; x <= x2; x++) {
            int px, py;
            hal_logical_to_panel(x, y, &px, &py);
            put_generic(page, px, py, conv(lbuf[(size_t)y * lw + x]));
        }
}

static void copy_list(uint8_t *page, const lv_area_t *a, int n, bool full)
{
    if (full) {
        lv_area_t all = { 0, 0, lw - 1, lh - 1 };
        copy_area(page, &all);
        return;
    }
    for (int i = 0; i < n; i++) copy_area(page, &a[i]);
}

static void flush_cb(lv_display_t *d, const lv_area_t *a, uint8_t *px_map)
{
    (void)px_map;
    if (ncur < MAX_AREAS) cur[ncur++] = *a;
    else cur_full = true;
    if (!lv_display_flush_is_last(d)) { lv_display_flush_ready(d); return; }
    // K2SCREEN_AREAS=1 prints every frame's dirty areas (to find what keeps redrawing)
    static int dbg = -1;
    if (dbg < 0) dbg = getenv("K2SCREEN_AREAS") != NULL;
    if (dbg) {
        fprintf(stderr, "frame %u:", frames);
        for (int i = 0; i < ncur; i++) fprintf(stderr, " (%d,%d %dx%d)", cur[i].x1, cur[i].y1, lv_area_get_width(&cur[i]), lv_area_get_height(&cur[i]));
        fprintf(stderr, "\n");
    }

    // lots of small areas: one big copy is cheaper than many
    long px = 0;
    for (int i = 0; i < ncur; i++) px += (long)lv_area_get_width(&cur[i]) * lv_area_get_height(&cur[i]);
    if (px > (long)lw * lh * 7 / 10) cur_full = true;

    bool dbl = g_panel.page[1] != NULL;
    uint8_t *page = g_panel.page[dbl ? back : 0];
    if (cur_full || (dbl && prev_full)) {
        copy_list(page, NULL, 0, true);   // one full copy covers both frames' areas
    } else {
        copy_list(page, cur, ncur, false);
        // last frame's areas, minus those this frame already copied
        if (dbl)
            for (int i = 0; i < nprev; i++) {
                bool inside = false;
                for (int j = 0; j < ncur && !inside; j++)
                    inside = prev[i].x1 >= cur[j].x1 && prev[i].y1 >= cur[j].y1 && prev[i].x2 <= cur[j].x2 && prev[i].y2 <= cur[j].y2;
                if (!inside) copy_area(page, &prev[i]);
            }
    }
    if (dbl) {
        backend_flip(back);
        g_panel.shown = back;
        back ^= 1;
        memcpy(prev, cur, sizeof cur);
        nprev = ncur;
        prev_full = cur_full;
    }
    prof_mark(cur_full || prev_full ? "frame (full copy)" : "frame");
    ncur = 0;
    cur_full = false;
    frames++;
    lv_display_flush_ready(d);
}

// Panel power. On this kernel `screen.sh off` leaves the backlight lit (core-ui.md
// section 5), so an empty command means the backlight: 0 blanks, the configured brightness
// wakes, and a brightness change in settings survives a sleep. A command set in the
// settings file is run as written. One command either way, so two shells never race over
// the level.
static void panel_power(bool on)
{
    const char *cmd = on ? g_set.screen_on_cmd : g_set.screen_off_cmd;
    if (cmd[0]) run_detached(cmd);
    else hal_brightness(on ? g_set.brightness : 0);
}

static void read_cb(lv_indev_t *in, lv_indev_data_t *data)
{
    (void)in;
    int px, py;
    bool down = backend_touch(&px, &py);
    if (down) last_input = now_ms();
    if (blanked && down) {
        // first touch only wakes the panel, it never presses a button
        hal_wake();
        swallow = true;
    }
    if (swallow) {
        if (!down) swallow = false;
        data->state = LV_INDEV_STATE_RELEASED;
        return;
    }
    if (g_set.touch_swap_xy) {
        int nx = py * g_panel.w / g_panel.h, ny = px * g_panel.h / g_panel.w;
        px = nx; py = ny;
    }
    if (g_set.touch_invert_x) px = g_panel.w - 1 - px;
    if (g_set.touch_invert_y) py = g_panel.h - 1 - py;
    int x, y;
    panel_to_logical(px, py, &x, &y);
    if (x < 0) x = 0;
    if (y < 0) y = 0;
    if (x >= lw) x = lw - 1;
    if (y >= lh) y = lh - 1;
    data->point.x = x;
    data->point.y = y;
    data->state = down ? LV_INDEV_STATE_PRESSED : LV_INDEV_STATE_RELEASED;
}

static void apply_rotation(int deg)
{
    rot = deg;
    if (rot == 90 || rot == 270) { lw = g_panel.h; lh = g_panel.w; }
    else { lw = g_panel.w; lh = g_panel.h; }
}

static void set_buffers(void)
{
    lv_display_set_buffers(disp, lbuf, NULL, (uint32_t)((size_t)lw * lh * 4), LV_DISPLAY_RENDER_MODE_DIRECT);
    prev_full = true;         // both pages need everything once
    cur_full = true;
}

// The NEON transpose can't be run where it is built; check it against the plain version
// once at start and fall back if they ever disagree.
static void neon_selftest(void)
{
#ifdef HAVE_NEON
    uint32_t in[16], out[16];
    for (int i = 0; i < 16; i++) in[i] = 0x01000000u * (uint32_t)i + 0x00102030u * (uint32_t)(i + 1);
    block4(in, in + 4, in + 8, in + 12, out, out + 4, out + 8, out + 12);
    for (int r = 0; r < 4; r++)
        for (int c = 0; c < 4; c++)
            if (out[r * 4 + c] != in[c * 4 + r]) {
                use_neon = false;
                fprintf(stderr, "k2screen: NEON rotation self-test failed, using the plain copy\n");
                return;
            }
    fprintf(stderr, "k2screen: NEON rotation ok\n");
#endif
}

// Copies a logical rectangle of the current frame (what is on screen) into dst (XRGB8888).
void hal_grab(int x, int y, int w, int h, uint32_t *dst)
{
    for (int r = 0; r < h; r++) {
        int ly = y + r;
        if (ly < 0 || ly >= lh) { memset(dst + (size_t)r * w, 0, (size_t)w * 4); continue; }
        memcpy(dst + (size_t)r * w, lbuf + (size_t)ly * lw + x, (size_t)w * 4);
    }
}

int hal_init(void)
{
    neon_selftest();
    if (backend_open(&g_panel)) return -1;
    apply_rotation(g_set.rotation);
    lbuf = calloc((size_t)g_panel.w * g_panel.h, 4);
    if (!lbuf) return -1;
    back = g_panel.page[1] ? g_panel.shown ^ 1 : 0;
    disp = lv_display_create(lw, lh);
    lv_display_set_color_format(disp, LV_COLOR_FORMAT_ARGB8888);
    set_buffers();
    lv_display_set_flush_cb(disp, flush_cb);
    indev = lv_indev_create();
    lv_indev_set_type(indev, LV_INDEV_TYPE_POINTER);
    lv_indev_set_read_cb(indev, read_cb);
    lv_indev_set_display(indev, disp);
    // LVGL's timers tick at 5 ms so a frame is always ready when the vsync wait returns;
    // touch doesn't need that, 10 ms is plenty
    lv_timer_set_period(lv_indev_get_read_timer(indev), 10);
    panel_power(true);                  // also lights a panel a killed instance left dark
    last_input = now_ms();
    // LVGL's tick is time since boot, and a fresh display's "last activity" is tick 0, so
    // without this the idle timer is already hours over and blanks the panel on the first
    // tick after a restart. 2026-10-17: it did, on the printer.
    lv_display_trigger_activity(disp);
    fprintf(stderr, "k2screen: %dx%d logical, rotation %d, %s, vsync: %s\n", lw, lh, rot,
            g_panel.page[1] ? "two pages" : "single buffer", backend_vsync_mode());
    return 0;
}

void hal_set_rotation(int deg)
{
    apply_rotation(deg);
    lv_display_set_resolution(disp, lw, lh);
    set_buffers();
    hal_redraw_all();
}

// Someone else drew on the panel (a --bench run while this one was stopped): render the
// whole frame again and copy all of it into both pages, the shown one and the hidden one.
void hal_redraw_all(void)
{
    if (!disp) return;
    cur_full = prev_full = true;
    lv_obj_invalidate(lv_screen_active());
    lv_obj_invalidate(lv_layer_top());
    lv_obj_invalidate(lv_layer_sys());
}

void hal_brightness(int pct)
{
    if (!g_set.brightness_cmd[0]) return;
    char cmd[160];
    snprintf(cmd, sizeof cmd, g_set.brightness_cmd, pct);
    run_detached(cmd);
}

// Dark: invalidation is off, so widgets and state keep updating but LVGL draws nothing,
// copies nothing and never waits for a vsync. Touch is still read (that is the wake).
void hal_blank(void)
{
    if (blanked || !disp) return;
    blanked = true;
    lv_display_enable_invalidation(disp, false);
    panel_power(false);
}

// Touch, or something the owner should see (ui.c). Awake already: the idle timer starts again.
void hal_wake(void)
{
    if (!disp) return;
    lv_display_trigger_activity(disp);
    if (!blanked) return;
    blanked = false;
    lv_display_enable_invalidation(disp, true);
    hal_redraw_all();                   // the pages still hold the frame from before the blank
    panel_power(true);
}

void hal_sleep_check(bool keep_awake)
{
    if (blanked || g_set.sleep_min <= 0) return;
    if (keep_awake) { lv_display_trigger_activity(disp); return; }
    if (lv_display_get_inactive_time(disp) > (uint32_t)g_set.sleep_min * 60000u) hal_blank();
}
