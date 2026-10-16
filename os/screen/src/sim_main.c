// Desktop build: same app, panel in memory. With --shots DIR it waits for live data from
// Moonraker and k2ctl (the real ones, or tools/fake_printer.py), walks every screen by
// tapping the navigation bar through the same touch path as the printer, and writes PNGs.
//   k2screen-sim [--moonraker host:port] [--k2ctl host:port] [--shots DIR] [--rotation N]
//                [--case done]   (with fake_printer.py --done: finished job, faults, SIGCONT)
//                [--case sleep]  (idle power-down: backlight commands, nothing drawn while
//                                 dark, wake-only first touch, wake on print state and faults)
#include "ui.h"
#include "hal.h"
#include "k2core.h"
#include "camera.h"
#include <signal.h>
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

static void tap_nav_only(scr_id_t i)
{
    rect_t r = layout("navbar");
    int bw = (r.w - 8 - 4 * (SCR_COUNT - 1)) / SCR_COUNT;
    tap(r.x + 4 + (int)i * (bw + 4) + bw / 2, r.y + r.h / 2);
}

static void tap_nav(scr_id_t i)
{
    tap_nav_only(i);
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
static bool done_ok(void)
{
    printer_t p;
    state_get(&p);
    return live_ok() && !strcmp(p.pstate, "complete") && p.nfaults > 0;
}
static bool printing_ok(void)
{
    printer_t p;
    state_get(&p);
    return !strcmp(p.pstate, "printing");
}

static int magenta(int page)
{
    int n = 0;
    for (int i = 0; i < g_panel.w * g_panel.h; i++)
        if ((((uint32_t *)g_panel.page[page])[i] & 0xffffff) == 0xff00ff) n++;
    return n;
}

// fake_printer.py --done: the finished job (full ring), the fault banner and its dialog,
// Clear, a new print hiding the old job's fault, and the SIGCONT repaint after a bench.
static int case_done(void)
{
    wait_for(done_ok, 15000, "the finished job and its faults");
    run_ms(2500);                       // the ring animates to 100 % in 900 ms
    shot("home-complete", false);
    rect_t sb = layout("statusbar");
    tap(sb.x + sb.w / 2, sb.y + sb.h / 2);
    run_ms(300);
    shot("fault-dialog", false);
    k2core_fault_clear_shown();         // what the dialog's Clear button does
    run_ms(1500);
    shot("fault-cleared", false);       // the next active fault (the RFID warning) shows

    // a bench run on the same framebuffer while k2screen was stopped: both pages full of
    // someone else's pixels, then SIGCONT
    for (int pg = 0; pg < 2; pg++)
        for (int i = 0; i < g_panel.w * g_panel.h; i++) ((uint32_t *)g_panel.page[pg])[i] = 0xffff00ff;
    raise(SIGCONT);
    run_ms(300);
    shot("sigcont-repaint", false);
    int shown = magenta(g_panel.shown);
    lv_obj_invalidate(lv_layer_top());  // one more frame: the other page gets its full copy
    run_ms(300);
    fprintf(stderr, "sim: after SIGCONT %d stale px on the shown page, %d on the other after one more frame\n",
            shown, magenta(g_panel.shown ^ 1) + magenta(g_panel.shown));
    if (shown || magenta(0) || magenta(1)) failures++;

    k2core_print_start("falcon_vase.gcode");   // the fake keeps both faults active in k2core
    wait_for(printing_ok, 5000, "the new print");
    run_ms(2500);
    shot("home-new-print", false);
    fprintf(stderr, "sim: done, %d problem(s)\n", failures);
    return failures ? 1 : 0;
}

// ---- --case sleep ----
#define POWER_LOG "build/sim/power.log"

static void check(bool ok, const char *what)
{
    fprintf(stderr, "sim: %s: %s\n", ok ? "ok" : "FAILED", what);
    if (!ok) failures++;
}

// the last line the panel commands wrote (they run detached, so give them a moment)
static void last_power(char *out, size_t n)
{
    run_ms(400);
    out[0] = 0;
    FILE *f = fopen(POWER_LOG, "r");
    if (!f) return;
    char line[64];
    while (fgets(line, sizeof line, f)) {
        line[strcspn(line, "\n")] = 0;
        copy_str(out, n, line);
    }
    fclose(f);
}

static bool k2core_ok(void)
{
    printer_t p;
    state_get(&p);
    return p.k2core_seen;
}

static bool conf_case(const char *text, const char *off, const char *on)
{
    const char *path = "build/sim/legacy.conf";
    FILE *f = fopen(path, "w");
    if (!f) return false;
    fputs(text, f);
    fclose(f);
    settings_t s;
    conf_defaults(&s);
    conf_load(&s, path);
    remove(path);
    return !strcmp(s.screen_off_cmd, off) && !strcmp(s.screen_on_cmd, on);
}

static int case_sleep(void)
{
    // settings files: old defaults become the backlight, custom commands stay as written
    check(conf_case("screen_off_cmd = screen.sh off\nscreen_on_cmd = screen.sh on\n", "", ""), "old screen.sh defaults read as the backlight");
    check(conf_case("screen_off_cmd = brightness.sh 0\nscreen_on_cmd = brightness.sh 80\n", "brightness.sh 0", "brightness.sh 80"), "custom commands kept as written");

    // the backlight path, logged instead of run
    remove(POWER_LOG);
    copy_str(g_set.brightness_cmd, sizeof g_set.brightness_cmd, "echo bl %d >> " POWER_LOG);
    g_set.screen_off_cmd[0] = g_set.screen_on_cmd[0] = 0;
    g_set.brightness = 55;
    wait_for(live_ok, 15000, "Moonraker + k2ctl data");
    wait_for(model_ok, 20000, "the toolpath");
    wait_for(k2core_ok, 15000, "k2core");
    model_set_view(2);
    run_ms(2500);
    char buf[96];
    cam_status(buf, sizeof buf);
    check(strcmp(buf, "camera off") != 0, "camera runs while lit");

    char bl[64];
    hal_blank();
    last_power(bl, sizeof bl);
    check(!strcmp(bl, "bl 0"), "blank sets the backlight to 0");
    run_ms(300);
    uint32_t f0 = hal_frames();
    run_ms(2000);                       // the fake job keeps printing and moving meanwhile
    check(hal_frames() == f0, "no frames drawn while dark");
    cam_status(buf, sizeof buf);
    check(!strcmp(buf, "camera off"), "camera off while dark");

    // first touch on a dark panel: wakes, presses nothing
    tap_nav_only(SCR_FILES);
    run_ms(350);
    check(!hal_blanked(), "touch wakes the panel");
    check(ui_current() == SCR_HOME, "the waking touch pressed nothing");
    last_power(bl, sizeof bl);
    check(!strcmp(bl, "bl 55"), "wake restores the configured brightness");
    run_ms(500);
    check(hal_frames() > f0, "frames drawn again after wake");
    cam_status(buf, sizeof buf);
    check(strcmp(buf, "camera off") != 0, "camera back after wake");
    tap_nav(SCR_FILES);                 // lit now: the same tap switches screens
    check(ui_current() == SCR_FILES, "a touch on a lit panel works");
    tap_nav(SCR_HOME);

    // wake by itself: print finished
    hal_blank();
    run_ms(500);
    printer_t *ps = state_lock();
    copy_str(ps->pstate, sizeof ps->pstate, "complete");
    state_unlock();
    run_ms(500);
    check(!hal_blanked(), "a finished print wakes the panel");

    // wake by itself: a new fault
    hal_blank();
    run_ms(500);
    ps = state_lock();
    memmove(&ps->faults[1], &ps->faults[0], sizeof ps->faults[0] * (FAULT_MAX - 1));
    memset(&ps->faults[0], 0, sizeof ps->faults[0]);
    copy_str(ps->faults[0].id, sizeof ps->faults[0].id, "sim-sleep-fault");
    copy_str(ps->faults[0].message, sizeof ps->faults[0].message, "test fault");
    ps->faults[0].error = true;
    if (ps->nfaults < FAULT_MAX) ps->nfaults++;
    state_unlock();
    run_ms(500);
    check(!hal_blanked(), "a new fault wakes the panel");

    // custom commands are run as written
    copy_str(g_set.screen_off_cmd, sizeof g_set.screen_off_cmd, "echo custom off >> " POWER_LOG);
    copy_str(g_set.screen_on_cmd, sizeof g_set.screen_on_cmd, "echo custom on >> " POWER_LOG);
    hal_blank();
    last_power(bl, sizeof bl);
    check(!strcmp(bl, "custom off"), "custom off command used");
    hal_wake();
    last_power(bl, sizeof bl);
    check(!strcmp(bl, "custom on"), "custom on command used");

    fprintf(stderr, "sim: sleep, %d problem(s)\n", failures);
    return failures ? 1 : 0;
}

int main(int argc, char **argv)
{
    const char *moon = "127.0.0.1:7125", *k2 = "127.0.0.1:8085";
    int rot = 90, bench = 0;
    const char *scase = "";
    const char *cam = NULL;
    for (int i = 1; i < argc; i++) {
        if (!strcmp(argv[i], "--moonraker") && i + 1 < argc) moon = argv[++i];
        else if (!strcmp(argv[i], "--k2ctl") && i + 1 < argc) k2 = argv[++i];
        else if (!strcmp(argv[i], "--shots") && i + 1 < argc) dir = argv[++i];
        else if (!strcmp(argv[i], "--rotation") && i + 1 < argc) rot = atoi(argv[++i]);
        else if (!strcmp(argv[i], "--novsync")) g_sim_vsync = false;
        else if (!strcmp(argv[i], "--camera") && i + 1 < argc) cam = argv[++i];
        else if (!strcmp(argv[i], "--case") && i + 1 < argc) scase = argv[++i];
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

    if (!strcmp(scase, "done")) return case_done();
    if (!strcmp(scase, "sleep")) return case_sleep();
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
