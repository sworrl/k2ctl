// Desktop backend: a 480x800 panel in memory, touches injected by the screenshot script,
// PNG output through lodepng (bundled with LVGL).
#include "hal.h"
#include "libs/lodepng/lodepng.h"
#include <stdio.h>
#include <stdlib.h>
#include <time.h>
#include <unistd.h>

static int sim_x, sim_y;
static bool sim_down;

bool g_sim_vsync = true;   // --novsync turns the 60 Hz emulation off (headroom runs)

// Same shape as the K2: 480x800, two pages in a 480x1600 virtual framebuffer
int backend_open(panel_t *p)
{
    p->w = 480;
    p->h = 800;
    p->bpp = 32;
    p->rofs = 16;
    p->stride = p->w * 4;
    uint8_t *mem = calloc((size_t)p->w * p->h * 2, 4);
    if (!mem) return -1;
    p->page[0] = mem;
    p->page[1] = mem + (size_t)p->stride * p->h;
    p->shown = 0;
    return 0;
}

// With g_sim_vsync the flip waits for the next tick of a fixed 60 Hz grid, like a panel's
// vertical blank does.
void backend_flip(int page)
{
    (void)page;
    if (!g_sim_vsync) return;
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    uint64_t now = (uint64_t)ts.tv_sec * 1000000ull + (uint64_t)ts.tv_nsec / 1000;
    uint64_t next = (now / 16667 + 1) * 16667;
    usleep((useconds_t)(next - now));
}

const char *backend_vsync_mode(void) { return g_sim_vsync ? "emulated 60 Hz" : "none (desktop)"; }

bool backend_touch(int *x, int *y)
{
    *x = sim_x;
    *y = sim_y;
    return sim_down;
}

void backend_power(bool on) { (void)on; }

// The script taps in logical coordinates; turn them into panel coordinates so the same
// inverse mapping as on the printer brings them back.
void hal_sim_touch(int lx, int ly, bool pressed)
{
    hal_logical_to_panel(lx, ly, &sim_x, &sim_y);
    sim_down = pressed;
}

// panel_raw: the framebuffer as the panel holds it. Otherwise the picture as the user
// sees it (read back through the rotation).
int hal_sim_save_png(const char *path, bool panel_raw)
{
    lv_display_t *d = lv_display_get_default();
    lv_refr_now(d);
    int w = panel_raw ? g_panel.w : lv_display_get_horizontal_resolution(d);
    int h = panel_raw ? g_panel.h : lv_display_get_vertical_resolution(d);
    unsigned char *rgba = malloc((size_t)w * h * 4);
    if (!rgba) return -1;
    for (int y = 0; y < h; y++)
        for (int x = 0; x < w; x++) {
            int px = x, py = y;
            if (!panel_raw) hal_logical_to_panel(x, y, &px, &py);
            uint32_t c = ((uint32_t *)(g_panel.page[g_panel.shown] + (size_t)py * g_panel.stride))[px];
            unsigned char *o = rgba + ((size_t)y * w + x) * 4;
            o[0] = (unsigned char)(c >> 16);
            o[1] = (unsigned char)(c >> 8);
            o[2] = (unsigned char)c;
            o[3] = 255;
        }
    unsigned char *png = NULL;
    size_t len = 0;
    unsigned err = lodepng_encode32(&png, &len, rgba, (unsigned)w, (unsigned)h);
    free(rgba);
    if (err) return -1;
    FILE *f = fopen(path, "wb");
    if (!f) { lv_free(png); return -1; }
    fwrite(png, 1, len, f);
    fclose(f);
    lv_free(png);
    return 0;
}
