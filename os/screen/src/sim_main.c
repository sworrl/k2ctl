// Desktop build: same app, panel in memory. With --shots DIR it waits for live data from
// Moonraker and k2ctl (the real ones, or tools/fake_printer.py), walks every screen by
// tapping the navigation bar through the same touch path as the printer, and writes PNGs.
//   k2screen-sim [--moonraker host:port] [--k2ctl host:port] [--shots DIR] [--rotation N]
#include "ui.h"
#include "hal.h"
#include "k2core.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

void settings_ask_revert(void);

static void run_ms(uint32_t ms)
{
    uint32_t end = now_ms() + ms;
    while ((int32_t)(end - now_ms()) > 0) {
        app_step();
        usleep(3000);
    }
}

// Taps a logical point: press, hold a few frames, release.
static void tap(int x, int y)
{
    hal_sim_touch(x, y, true);
    run_ms(120);
    hal_sim_touch(x, y, false);
    run_ms(150);
}

static void tap_nav(scr_id_t i)
{
    rect_t r = layout("navbar");
    int bw = (r.w - 8 - 4 * (SCR_COUNT - 1)) / SCR_COUNT;
    tap(r.x + 4 + (int)i * (bw + 4) + bw / 2, r.y + r.h / 2);
    run_ms(350);                        // the slide between screens takes 180 ms
    if (ui_current() != i) fprintf(stderr, "sim: tap on nav %d did not switch screens (touch mapping?)\n", (int)i);
}

static const char *dir;
static int failures;

static void shot(const char *name, bool raw)
{
    char p[512];
    snprintf(p, sizeof p, "%s/%s.png", dir, name);
    if (hal_sim_save_png(p, raw)) { fprintf(stderr, "sim: could not write %s\n", p); failures++; }
    else fprintf(stderr, "sim: wrote %s\n", p);
}

static void close_dialogs(void)
{
    lv_obj_clean(lv_layer_top());
    run_ms(100);
}

static bool wait_for(bool (*ok)(void), uint32_t ms, const char *what)
{
    uint32_t end = now_ms() + ms;
    while ((int32_t)(end - now_ms()) > 0) {
        if (ok()) return true;
        run_ms(50);
    }
    fprintf(stderr, "sim: timed out waiting for %s\n", what);
    failures++;
    return false;
}

static bool live_ok(void)
{
    printer_t p;
    state_get(&p);
    return p.moon_up && !strcmp(p.klippy, "ready") && p.k2ctl_up && p.nbox > 0 && p.filename[0];
}
static bool model_ok(void) { return model_ready(); }

int main(int argc, char **argv)
{
    const char *moon = "127.0.0.1:7125", *k2 = "127.0.0.1:8085";
    int rot = 90, bench = 0;
    const char *cam = NULL;
    for (int i = 1; i < argc; i++) {
        if (!strcmp(argv[i], "--moonraker") && i + 1 < argc) moon = argv[++i];
        else if (!strcmp(argv[i], "--k2ctl") && i + 1 < argc) k2 = argv[++i];
        else if (!strcmp(argv[i], "--shots") && i + 1 < argc) dir = argv[++i];
        else if (!strcmp(argv[i], "--rotation") && i + 1 < argc) rot = atoi(argv[++i]);
        else if (!strcmp(argv[i], "--novsync")) g_sim_vsync = false;
        else if (!strcmp(argv[i], "--camera") && i + 1 < argc) cam = argv[++i];
        else if (!strcmp(argv[i], "--bench")) bench = i + 1 < argc && argv[i + 1][0] != '-' ? atoi(argv[++i]) : 20;
    }
    // fresh settings each run so the shots don't depend on an earlier session
    const char *conf = "build/sim/screen.conf";
    remove(conf);
    if (app_init(conf, moon, k2, bench > 0)) return 1;
    if (bench > 0) return bench_run(bench);
    g_set.brightness_cmd[0] = g_set.screen_on_cmd[0] = g_set.screen_off_cmd[0] = 0;
    copy_str(g_set.revert_cmd, sizeof g_set.revert_cmd, "openk2 revert");
    copy_str(g_set.k2ctl_https, sizeof g_set.k2ctl_https, "https://k2ctl.example.net");
    if (cam) copy_str(g_set.camera, sizeof g_set.camera, cam);
    if (rot != g_set.rotation) { g_set.rotation = rot; hal_set_rotation(rot); ui_rebuild(); }
    if (!dir) {
        // no script: just run (useful under a debugger)
        for (;;) run_ms(1000);
    }

    wait_for(live_ok, 15000, "Moonraker + k2ctl data");
    wait_for(model_ok, 20000, "the toolpath");
    run_ms(1500);                       // a few motion updates so the marker settles
    shot("home", false);
    shot("panel-raw-rot90", true);      // what /dev/fb0 holds: the same picture turned
    // the other two model views: tap the picture to step through them
    rect_t mr = layout("home.model"), cr = layout("content");
    tap(cr.x + mr.x + mr.w / 2, cr.y + mr.y + mr.h / 2);
    run_ms(2500);                       // orbit frames from the worker
    shot("home-model-view", false);
    tap(cr.x + mr.x + mr.w / 2, cr.y + mr.y + mr.h / 2);
    run_ms(4000);                       // camera frames from the fake k2cam
    shot("home-camera-view", false);
    tap(cr.x + mr.x + mr.w / 2, cr.y + mr.y + mr.h / 2);
    run_ms(500);

    tap_nav(SCR_FILES);
    run_ms(2500);                       // metadata, thumbnails, cost estimate
    shot("files", false);
    files_select_index(0);              // newest: the Creality Print file, no Moonraker metadata
    run_ms(2000);
    shot("files-creality-print", false);
    files_select_index(1);
    run_ms(1500);
    tap_nav(SCR_TEMPS);
    shot("temps", false);
    tap_nav(SCR_MOVE);
    shot("move", false);
    tap_nav(SCR_CFS);
    shot("cfs", false);
    ui_pick_profile(0, 0, "T1A");
    run_ms(800);
    shot("cfs-profile-picker", false);
    close_dialogs();
    tap_nav(SCR_FANS);
    shot("fans", false);
    tap_nav(SCR_COSTS);
    run_ms(1500);
    shot("costs", false);
    costs_open_index(0);
    run_ms(300);
    shot("costs-job-detail", false);
    close_dialogs();
    tap_nav(SCR_K2CTL);
    run_ms(300);
    shot("k2ctl", false);
    k2ctl_open_costs();
    run_ms(800);
    shot("k2ctl-prices", false);
    close_dialogs();
    ui_edit_number("Chamber exhaust above, " DEG "C (0 = off)", 35, 0, 80, 0, NULL, NULL);
    run_ms(200);
    shot("number-entry", false);
    close_dialogs();
    tap_nav(SCR_SETTINGS);
    shot("settings", false);
    // the fake job is always printing, and revert refuses then; show the idle-printer dialog
    printer_t *ps = state_lock();
    copy_str(ps->pstate, sizeof ps->pstate, "standby");
    state_unlock();
    settings_ask_revert();
    run_ms(200);
    shot("settings-revert", false);
    close_dialogs();

    // portrait layout table, then the top view
    g_set.rotation = 0;
    hal_set_rotation(0);
    ui_rebuild();
    ui_show(SCR_HOME);
    wait_for(model_ok, 10000, "the portrait toolpath");
    run_ms(800);
    shot("home-portrait", false);
    g_set.rotation = 90;
    g_set.view_top = 1;
    hal_set_rotation(90);
    ui_rebuild();
    ui_show(SCR_HOME);
    run_ms(300);
    wait_for(model_ok, 10000, "the top view");
    run_ms(800);
    shot("home-top-view", false);

    // print start: through k2core when it answers, plain printer.print.start otherwise
    // (the fake printer logs which one it got)
    run_ms(10500);                      // k2core status poll runs every 10 s
    k2core_print_start("gear_14t.gcode");
    run_ms(500);

    fprintf(stderr, "sim: done, %d problem(s)\n", failures);
    return failures ? 1 : 0;
}
