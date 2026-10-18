// Linux backend: /dev/fb0 (mmap) and an evdev touchscreen. Standard kernel interfaces,
// see linux/fb.h and linux/input.h.
#include "hal.h"
#include <errno.h>
#include <fcntl.h>
#include <linux/fb.h>
#include <linux/input.h>
#include <stdio.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <unistd.h>
#include <time.h>

static int tfd = -1;
static int ax_min, ax_max, ay_min, ay_max;
static int raw_x, raw_y;
static bool raw_down;

static void touch_open(void)
{
    tfd = open(g_set.touch, O_RDONLY | O_NONBLOCK | O_CLOEXEC);
    if (tfd < 0) { fprintf(stderr, "k2screen: touch %s: %s\n", g_set.touch, strerror(errno)); return; }
    struct input_absinfo ai;
    // multitouch axes first, plain ABS_X/ABS_Y as fallback
    if (ioctl(tfd, EVIOCGABS(ABS_MT_POSITION_X), &ai) == 0 && ai.maximum > ai.minimum) { ax_min = ai.minimum; ax_max = ai.maximum; }
    else if (ioctl(tfd, EVIOCGABS(ABS_X), &ai) == 0 && ai.maximum > ai.minimum) { ax_min = ai.minimum; ax_max = ai.maximum; }
    if (ioctl(tfd, EVIOCGABS(ABS_MT_POSITION_Y), &ai) == 0 && ai.maximum > ai.minimum) { ay_min = ai.minimum; ay_max = ai.maximum; }
    else if (ioctl(tfd, EVIOCGABS(ABS_Y), &ai) == 0 && ai.maximum > ai.minimum) { ay_min = ai.minimum; ay_max = ai.maximum; }
    // The K2's gt9xxnew_ts driver reports no range at all (0..0 on both axes) and sends panel
    // pixels; a range of zero would divide every touch to nothing, so raw values are used as
    // they are. 2026-10-17: this was why taps did nothing on the printer.
    fprintf(stderr, "k2screen: touch x %d..%d y %d..%d%s\n", ax_min, ax_max, ay_min, ay_max,
            ax_max > ax_min && ay_max > ay_min ? "" : " (no range: raw values are panel pixels)");
}

static int scale_axis(int raw, int lo, int hi, int span)
{
    if (hi <= lo) return raw;                                // no range: already pixels
    return (int)((long)(raw - lo) * (span - 1) / (hi - lo));
}

static int fbfd = -1;
static struct fb_var_screeninfo var;
static int vsync = 1;        // 1 ioctl works, 0 not supported (pan only)

int backend_open(panel_t *p)
{
    int fd = open(g_set.fb, O_RDWR | O_CLOEXEC);
    if (fd < 0) { fprintf(stderr, "k2screen: %s: %s\n", g_set.fb, strerror(errno)); return -1; }
    struct fb_fix_screeninfo f;
    if (ioctl(fd, FBIOGET_VSCREENINFO, &var) || ioctl(fd, FBIOGET_FSCREENINFO, &f)) { close(fd); return -1; }
    if (var.bits_per_pixel != 32 && var.bits_per_pixel != 16) {
        fprintf(stderr, "k2screen: %d bpp framebuffer not supported\n", var.bits_per_pixel);
        close(fd);
        return -1;
    }
    // two pages need a virtual height of twice the panel; ask for it if the driver has less
    if (var.yres_virtual < 2 * var.yres) {
        struct fb_var_screeninfo v2 = var;
        v2.yres_virtual = 2 * var.yres;
        if (ioctl(fd, FBIOPUT_VSCREENINFO, &v2) == 0) {
            ioctl(fd, FBIOGET_VSCREENINFO, &var);
            ioctl(fd, FBIOGET_FSCREENINFO, &f);
        }
    }
    uint8_t *mem = mmap(NULL, f.smem_len, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
    if (mem == MAP_FAILED) { close(fd); return -1; }
    p->w = (int)var.xres;
    p->h = (int)var.yres;
    p->stride = (int)f.line_length;
    p->bpp = (int)var.bits_per_pixel;
    p->rofs = (int)var.red.offset;
    size_t page = (size_t)var.yres * f.line_length;
    uint8_t *base = mem + (size_t)var.xoffset * (var.bits_per_pixel / 8);
    p->page[0] = base;
    p->page[1] = var.yres_virtual >= 2 * var.yres && f.smem_len >= 2 * page ? base + page : NULL;
    p->shown = var.yoffset >= var.yres && p->page[1] ? 1 : 0;
    if (!p->page[1]) p->page[0] = base + (size_t)var.yoffset * f.line_length;
    fbfd = fd;
    fprintf(stderr, "k2screen: %s %dx%d (virtual %dx%d) %d bpp, red at bit %d\n", g_set.fb, p->w, p->h,
            var.xres_virtual, var.yres_virtual, p->bpp, p->rofs);
    touch_open();
    if (ax_max <= ax_min) { ax_min = 0; ax_max = p->w - 1; }   // the K2 reports 0..0: panel pixels
    if (ay_max <= ay_min) { ay_min = 0; ay_max = p->h - 1; }
    return 0;
}

// Pan to the page just drawn, then wait for the vertical blank so the old page is off
// screen before LVGL draws into it again. That wait also paces the UI at the panel rate.
static void pace(void)
{
    // no vsync from the driver: wait for the next tick of a 60 Hz grid instead
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    uint64_t now = (uint64_t)ts.tv_sec * 1000000ull + (uint64_t)ts.tv_nsec / 1000;
    uint64_t next = (now / 16667 + 1) * 16667;
    usleep((useconds_t)(next - now));
}

void backend_flip(int page)
{
    var.yoffset = (uint32_t)page * var.yres;
    var.xoffset = 0;
    ioctl(fbfd, FBIOPAN_DISPLAY, &var);
    if (vsync) {
        uint32_t zero = 0;
        if (ioctl(fbfd, FBIO_WAITFORVSYNC, &zero) != 0) {
            vsync = 0;
            fprintf(stderr, "k2screen: FBIO_WAITFORVSYNC not supported, pacing to 60 Hz in software\n");
        }
    }
    if (!vsync) pace();
}

const char *backend_vsync_mode(void)
{
    if (!g_panel.page[1]) return "single buffer, no vsync";
    return vsync ? "pan + FBIO_WAITFORVSYNC" : "pan only";
}

// A whole tap can arrive between two reads when the main loop was busy (a long frame): the
// events say down then up, and only the last state used to count, so the tap was lost. Such
// a tap is now reported as a press at its position on this read and the release on the next.
bool backend_touch(int *x, int *y)
{
    static bool last_ret;
    struct input_event ev[32];
    ssize_t n;
    bool saw_down = false;
    int down_x = raw_x, down_y = raw_y;
    while (tfd >= 0 && (n = read(tfd, ev, sizeof ev)) > 0) {
        for (size_t i = 0; i < (size_t)n / sizeof ev[0]; i++) {
            const struct input_event *e = &ev[i];
            if (e->type == EV_ABS) {
                if (e->code == ABS_X || e->code == ABS_MT_POSITION_X) raw_x = e->value;
                else if (e->code == ABS_Y || e->code == ABS_MT_POSITION_Y) raw_y = e->value;
                else if (e->code == ABS_MT_TRACKING_ID) raw_down = e->value >= 0;
            } else if (e->type == EV_KEY && e->code == BTN_TOUCH) {
                raw_down = e->value != 0;
            } else if (e->type == EV_SYN && e->code == SYN_REPORT && raw_down && !saw_down) {
                saw_down = true;
                down_x = raw_x;
                down_y = raw_y;
            }
        }
    }
    bool down = raw_down;
    int rx = raw_x, ry = raw_y;
    if (!down && saw_down && !last_ret) { down = true; rx = down_x; ry = down_y; }
    last_ret = down;
    *x = scale_axis(rx, ax_min, ax_max, g_panel.w);
    *y = scale_axis(ry, ay_min, ay_max, g_panel.h);
    return down;
}
