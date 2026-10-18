// Start-up shared by the printer build and the desktop build.
#include "ui.h"
#include "hal.h"
#include "moon.h"
#include "k2ctl.h"
#include "k2core.h"
#include <signal.h>
#include <stdio.h>
#include <string.h>
#ifdef __linux__
#include <sys/resource.h>
#endif

static uint32_t tick_cb(void) { return now_ms(); }

// SIGCONT: we were stopped (for a --bench run on the same framebuffer), so the panel holds
// someone else's pixels. The handler only sets a flag; app_step repaints.
static volatile sig_atomic_t continued;
static void on_cont(int sig) { (void)sig; continued = 1; }

int app_init(const char *conf_path, const char *moon, const char *k2ctl, bool offline)
{
    signal(SIGPIPE, SIG_IGN);
    conf_defaults(&g_set);
    if (conf_load(&g_set, conf_path) != 0)
        fprintf(stderr, "k2screen: no settings at %s, using defaults\n", conf_path);
    if (moon) copy_str(g_set.moonraker, sizeof g_set.moonraker, moon);
    if (k2ctl) copy_str(g_set.k2ctl, sizeof g_set.k2ctl, k2ctl);
    loc_init();
#ifdef __linux__
    // below Klipper: the UI and everything it starts run at nice 5 (threads inherit it),
    // the workers drop to nice 10 (uiq.c)
    setpriority(PRIO_PROCESS, 0, 5);
#endif
    state_init();
    uiq_init();
    work_init(3);
    lv_init();
    lv_tick_set_cb(tick_cb);
    if (hal_init()) { fprintf(stderr, "k2screen: display init failed\n"); return -1; }
    ui_init();
    hal_redraw_all();                   // whatever was on the panel before us goes, both pages
    k2core_init();
    struct sigaction sa;
    memset(&sa, 0, sizeof sa);
    sa.sa_handler = on_cont;
    sa.sa_flags = SA_RESTART;
    sigemptyset(&sa.sa_mask);
    sigaction(SIGCONT, &sa, NULL);
    if (offline) return 0;              // bench: no network, state comes from the bench
    moon_start(g_set.moonraker);
    k2ctl_start(g_set.k2ctl);
    return 0;
}

// One main-loop pass. Returns how long the caller may sleep (ms) before the next LVGL
// timer is due, so an idle screen sleeps instead of polling.
uint32_t app_step(void)
{
    if (continued) {
        continued = 0;
        hal_redraw_all();
    }
    uiq_drain();
    uint32_t next = lv_timer_handler();
    return next;
}
