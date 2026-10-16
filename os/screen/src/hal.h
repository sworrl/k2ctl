// Display and touch. LVGL draws in "logical" coordinates (what the user sees) into one
// full-size buffer; the panel is the physical framebuffer. Each frame only the dirty areas
// are copied (and rotated) into the hidden framebuffer page, which is then flipped in.
#ifndef K2_HAL_H
#define K2_HAL_H

#include "app.h"

typedef struct {
    uint8_t *page[2];         // the two framebuffer pages; page[1] NULL = single buffer
    int w, h;                 // panel pixels (480 x 800 on the K2)
    int stride;               // bytes per row
    int bpp;                  // 32 or 16
    int rofs;                 // bit offset of red in a 32-bit pixel (16 = BGRA in memory)
    int shown;                // page on screen
} panel_t;

// Backend (hal_fbdev.c or hal_sim.c)
int backend_open(panel_t *p);
void backend_flip(int page);                 // show page, wait for vsync when possible
const char *backend_vsync_mode(void);
bool backend_touch(int *x, int *y);          // panel pixels; true while pressed

// Common (hal.c)
int hal_init(void);
void hal_set_rotation(int deg);
void hal_redraw_all(void);                    // full repaint of both pages (start-up, SIGCONT)
void hal_brightness(int pct);
void hal_sleep_check(bool keep_awake);       // blanks after g_set.sleep_min idle minutes
void hal_blank(void);                        // backlight off, no drawing until hal_wake
void hal_wake(void);                         // backlight on, full repaint, idle timer restarts
bool hal_blanked(void);
void hal_logical_to_panel(int lx, int ly, int *px, int *py);
uint32_t hal_frames(void);                   // frames shown since start
uint32_t hal_copy_px(void);                  // pixels copied to the panel since start
uint32_t hal_last_input_ms(void);            // now_ms() of the last touch
void hal_grab(int x, int y, int w, int h, uint32_t *dst);   // copy of what is on screen
extern panel_t g_panel;

// Desktop only (hal_sim.c)
int hal_sim_save_png(const char *path, bool panel_raw);
void hal_sim_touch(int lx, int ly, bool pressed);   // logical coordinates
extern bool g_sim_vsync;                            // emulate a 60 Hz panel

#endif
