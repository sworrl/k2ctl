// Desktop build: same app, panel in memory. With --shots DIR it waits for live data from
// Moonraker and k2ctl (the real ones, or tools/fake_printer.py), walks every screen by
// tapping the navigation bar through the same touch path as the printer, and writes PNGs.
//   k2screen-sim [--moonraker host:port] [--k2ctl host:port] [--shots DIR] [--rotation N]
//                [--case done]   (with fake_printer.py --done: finished job, faults, SIGCONT)
//                [--case sleep]  (idle power-down: backlight commands, nothing drawn while
//                                 dark, wake-only first touch, wake on print state and faults)
//                [--case unclog] (with fake_printer.py --idle: Heat & unclog from the home quick
//                                 actions; every button tapped through the touch path and the
//                                 call checked at the fake k2core (method and arguments);
//                                 greyed buttons send nothing and say why; pull out's prompts,
//                                 a prompt waking the panel, slipping with its offers, Unlock
//                                 head here and on Move, a refused and an unanswered call shown
//                                 on the screen, the Nozzle hot chip, paused and printing
//                                 limits; --extra adds more PNGs)
//                [--case emptyhead] (with fake_printer.py --emptyhead: k2core paused a print for an
//                                 empty toolhead; "Load T1A and resume" on home and in the
//                                 fault dialog, tapped and checked at the fake k2core; the
//                                 file start goes to k2core_print_start even before k2core's
//                                 first status, and Stop to k2core_print_cancel)
//                [--case guide]  (with fake_printer.py --idle: the hand-clearing guide, every
//                                 step and button, the wait for under 50 C, no frames while
//                                 dark; writes guide.png, --extra one PNG per step)
#include "ui.h"
#include "hal.h"
#include "k2core.h"
#include "moon.h"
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
    int bw = (r.w - 8 - 4 * (SCR_NAV_COUNT - 1)) / SCR_NAV_COUNT;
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

// ---- --case unclog and --case guide ----
// Every button is pressed through the touch path (tap at its centre), and the fake printer's
// k2core is asked what it received (fake_calls): the method and the arguments must match.
// A greyed button must send nothing and say why on the screen.
static bool extra_shots;

static void xshot(const char *name)
{
    if (extra_shots) shot(name, false);
}

static bool uc_ready(void)
{
    printer_t p;
    state_get(&p);
    return p.moon_up && !strcmp(p.klippy, "ready") && p.k2core_seen && p.uc_seen && p.nbox > 0;
}
static bool uc_hot(void) { printer_t p; state_get(&p); return p.ext_t >= p.ext_target - 3 && p.ext_target > 0; }
static bool uc_cool50(void) { printer_t p; state_get(&p); return p.ext_t < 50; }
static bool uc_homed(void) { printer_t p; state_get(&p); return strchr(p.homed, 'z') != NULL && !p.uc_running; }
static bool uc_unhomed(void) { printer_t p; state_get(&p); return !p.homed[0]; }
static bool uc_idle(void) { printer_t p; state_get(&p); return !p.uc_running; }
static bool uc_running(void) { printer_t p; state_get(&p); return p.uc_running; }
static bool uc_pulling(void) { printer_t p; state_get(&p); return p.uc_running && !strcmp(p.uc_step, "pull") && p.uc_prompt_id[0]; }
static bool uc_waiting(void) { printer_t p; state_get(&p); return p.uc_running && p.uc_waiting; }
static bool uc_cancelled(void) { printer_t p; state_get(&p); return !strcmp(p.uc_state, "cancelled"); }
static bool uc_slipped(void) { printer_t p; state_get(&p); return !strcmp(p.uc_state, "failed") && p.uc_slipping && p.uc_offer_unlock && p.uc_offer_guide; }
static bool uc_done(void) { printer_t p; state_get(&p); return !strcmp(p.uc_state, "done"); }
static char want_state[16];
static bool uc_pstate(void) { printer_t p; state_get(&p); return !strcmp(p.pstate, want_state); }

// a fake-only method on the fake k2core (fake_print_state, fake_set, fake_calls)
static cJSON *fake_res;
static bool fake_done;
static void fake_cb(void *ud, const cJSON *res, const char *err)
{
    cJSON_Delete(fake_res);
    fake_res = res ? cJSON_Duplicate(res, 1) : NULL;
    fake_done = true;
}
static bool fake_answered(void) { return fake_done; }
static cJSON *fake(const char *method, const char *args)
{
    cJSON *p = cJSON_CreateObject();
    cJSON_AddStringToObject(p, "agent", "k2core");
    cJSON_AddStringToObject(p, "method", method);
    cJSON_AddItemToObject(p, "arguments", args ? cJSON_Parse(args) : cJSON_CreateObject());
    fake_done = false;
    moon_call("server.extensions.request", p, fake_cb, NULL);
    wait_for(fake_answered, 3000, method);
    return fake_res;
}

static void fake_state(const char *st)
{
    char a[64];
    snprintf(a, sizeof a, "{\"state\":\"%s\"}", st);
    fake("fake_print_state", a);
    copy_str(want_state, sizeof want_state, st);
    wait_for(uc_pstate, 5000, st);
}

// expected arguments are a subset: every key given must be there with the same value
static bool args_match(const cJSON *got, const cJSON *want)
{
    const cJSON *w;
    cJSON_ArrayForEach(w, want) {
        const cJSON *g = cJSON_GetObjectItemCaseSensitive(got, w->string);
        if (!g || !cJSON_Compare(g, w, true)) return false;
    }
    return true;
}

// what reached the fake k2core since the last look; prints it
static void calls_seen(char *out, size_t n, const char *method, const char *args, bool *found)
{
    run_ms(400);
    cJSON *c = fake("fake_calls", NULL);
    cJSON *want = args ? cJSON_Parse(args) : cJSON_CreateObject();
    *found = false;
    out[0] = 0;
    const cJSON *e;
    cJSON_ArrayForEach(e, c) {
        const char *m = jstr(e, "method", "");
        if (strncmp(m, "k2core_unclog_", 14)) continue;
        char *t = cJSON_PrintUnformatted(cJSON_GetObjectItemCaseSensitive(e, "arguments"));
        size_t l = strlen(out);
        snprintf(out + l, n - l, "%s%s %s", l ? ", " : "", m, t ? t : "null");
        free(t);
        const cJSON *a = cJSON_GetObjectItemCaseSensitive(e, "arguments");
        if (method && !strcmp(m, method) && args_match(cJSON_IsObject(a) ? a : NULL, want)) *found = true;
    }
    cJSON_Delete(want);
}

static void expect_call(const char *what, const char *method, const char *args)
{
    char got[600], msg[800];
    bool found;
    calls_seen(got, sizeof got, method, args, &found);
    snprintf(msg, sizeof msg, "%s -> %s %s (k2core got: %s)", what, method, args ? args : "{}", got[0] ? got : "nothing");
    check(found, msg);
}

static void expect_refused(const char *what, const char *why_part)
{
    char got[600], msg[800];
    bool found;
    calls_seen(got, sizeof got, NULL, NULL, &found);
    const char *err = nozzle_last_error();
    snprintf(msg, sizeof msg, "%s sends nothing and says why (k2core got: %s; screen: %s)", what, got[0] ? got : "nothing", err);
    check(!got[0] && strstr(err, why_part) != NULL, msg);
}

// tap an object at its centre, through the same touch path as the panel
static bool tap_obj(lv_obj_t *o, const char *name)
{
    if (!o || lv_obj_has_flag(o, LV_OBJ_FLAG_HIDDEN)) {
        fprintf(stderr, "sim: FAILED: %s is not on the screen\n", name);
        failures++;
        return false;
    }
    lv_area_t a;
    lv_obj_get_coords(o, &a);
    tap((a.x1 + a.x2) / 2, (a.y1 + a.y2) / 2);
    return true;
}

static void press(const char *id) { tap_obj(nozzle_obj(id), id); }

// a button with this text somewhere under root (the confirm dialog's OK)
static lv_obj_t *find_btn(lv_obj_t *root, const char *text)
{
    for (uint32_t i = 0; i < lv_obj_get_child_count(root); i++) {
        lv_obj_t *c = lv_obj_get_child(root, (int32_t)i);
        if (lv_obj_check_type(c, &lv_button_class) && lv_obj_get_child_count(c) > 0 &&
            lv_obj_check_type(lv_obj_get_child(c, 0), &lv_label_class) && strstr(lv_label_get_text(lv_obj_get_child(c, 0)), text))
            return c;
        lv_obj_t *f = find_btn(c, text);
        if (f) return f;
    }
    return NULL;
}

static void confirm_unlock(const char *what)
{
    run_ms(300);
    // the newest dialog is the top layer's last child (the guide may be open under it)
    uint32_t n = lv_obj_get_child_count(lv_layer_top());
    lv_obj_t *ok = n ? find_btn(lv_obj_get_child(lv_layer_top(), (int32_t)n - 1), "Unlock head") : NULL;
    check(ok != NULL, "Unlock head asks to confirm first");
    if (!ok) return;
    xshot("unclog-unlock-confirm");
    tap_obj(ok, "the confirm's Unlock head");
    expect_call(what, "k2core_unclog_unlock", "{\"confirm\":true}");
}

static void open_from_home_and_move(void)
{
    rect_t qr = layout("home.quick"), cr = layout("content");
    int bw = (qr.w - 16 - 16 - 2) / 3, bh = (qr.h - 16 - 8 - 2) / 2;
    tap(cr.x + qr.x + 9 + bw / 2, cr.y + qr.y + 9 + bh + 8 + bh / 2);
    run_ms(400);
    check(ui_current() == SCR_NOZZLE, "home quick action opens Heat & unclog");
    ui_show(SCR_MOVE);
    run_ms(300);
    rect_t ms = layout("move.side");
    for (int y = 120; y < ms.h - 40 && ui_current() != SCR_NOZZLE; y += 10) {
        lv_obj_t *o = lv_indev_search_obj(lv_screen_active(), &(lv_point_t){ cr.x + ms.x + ms.w / 2, cr.y + ms.y + y });
        while (o && !lv_obj_check_type(o, &lv_button_class)) o = lv_obj_get_parent(o);
        if (o && lv_obj_get_child_count(o) > 0 && strstr(lv_label_get_text(lv_obj_get_child(o, 0)), "unclog"))
            tap(cr.x + ms.x + ms.w / 2, cr.y + ms.y + y);
    }
    run_ms(400);
    check(ui_current() == SCR_NOZZLE, "Move's Heat & unclog button opens it");
}

static int case_unclog(void)
{
    wait_for(uc_ready, 15000, "Moonraker, k2ctl and k2core with its unclog block");
    run_ms(800);
    open_from_home_and_move();
    run_ms(600);
    fake("fake_calls", NULL);           // start counting here
    xshot("unclog-cold");

    // cold and not homed: greyed buttons take the tap and say why, nothing is sent
    press("extrude");
    expect_refused("Extrude while cold", "heat to");
    press("chute");
    expect_refused("Purge chute while not homed", "home the printer first");
    press("rout1");
    expect_refused("Purge while not homed", "home the printer first");

    press("mat5");
    expect_call("TPU chip", "k2core_unclog_heat", "{\"material\":\"TPU\"}");
    press("off");
    expect_call("Off", "k2core_unclog_heat", "{\"temp_c\":0}");
    press("home");
    expect_call("Home", "k2core_unclog_home", NULL);
    wait_for(uc_homed, 10000, "homed");
    press("mat0");
    expect_call("PLA chip", "k2core_unclog_heat", "{\"material\":\"PLA\"}");
    run_ms(1500);
    xshot("unclog-heating");
    wait_for(uc_hot, 30000, "the nozzle at 210");
    run_ms(600);
    shot("unclog", false);

    press("len2");
    press("spd0");
    press("extrude");
    expect_call("Extrude 25 mm slow", "k2core_unclog_jog", "{\"action\":\"extrude\",\"mm\":25,\"speed\":1}");
    wait_for(uc_running, 3000, "the jog");
    run_ms(500);
    xshot("unclog-jog-stop");
    press("stop");
    expect_call("Stop", "k2core_unclog_stop", NULL);
    wait_for(uc_idle, 5000, "the stop");
    press("retract");
    expect_call("Retract 25 mm slow", "k2core_unclog_jog", "{\"action\":\"retract\",\"mm\":25,\"speed\":1}");
    wait_for(uc_running, 3000, "the retract");
    press("stop");
    expect_call("Stop", "k2core_unclog_stop", NULL);
    wait_for(uc_idle, 5000, "the stop");
    press("len1");
    press("spd1");

    press("chute");
    expect_call("Purge chute", "k2core_unclog_move", "{\"to\":\"purge\"}");
    wait_for(uc_running, 3000, "the move");
    wait_for(uc_idle, 5000, "the move done");
    press("access");
    expect_call("Access", "k2core_unclog_move", "{\"to\":\"access\"}");
    wait_for(uc_running, 3000, "the move");
    wait_for(uc_idle, 5000, "the move done");

    // pull out with its two prompts, the second waking a dark panel
    press("rout0");
    expect_call("Pull out", "k2core_unclog_routine", "{\"name\":\"pull_out\",\"material\":\"PLA\"}");
    wait_for(uc_pulling, 15000, "pull out's pull step");
    run_ms(1200);
    xshot("unclog-pull-guiding");
    press("prompt0");
    expect_call("Pull out's Done while pulling", "k2core_unclog_answer", "{\"answer\":\"done\"}");
    hal_blank();
    run_ms(300);
    wait_for(uc_waiting, 15000, "pull out's check prompt");
    run_ms(500);
    check(!hal_blanked(), "a routine prompt wakes the panel");
    run_ms(400);
    shot("unclog-routine", false);
    press("prompt0");
    expect_call("Pull out's Done at the check", "k2core_unclog_answer", "{\"answer\":\"done\"}");
    wait_for(uc_idle, 5000, "pull out done");
    run_ms(500);
    xshot("unclog-routine-done");
    press("close");

    // the other routines; Cancel from the panel
    const char *names[] = { "purge", "cold_pull", "cool_down" }, *ids[] = { "rout1", "rout2", "rout4" };
    for (int i = 0; i < 3; i++) {
        char a[96], w[64];
        snprintf(a, sizeof a, "{\"name\":\"%s\",\"material\":\"PLA\"}", names[i]);
        snprintf(w, sizeof w, "Routine %s", names[i]);
        press(ids[i]);
        expect_call(w, "k2core_unclog_routine", a);
        wait_for(uc_running, 3000, names[i]);
        run_ms(800);
        press("cancel");
        snprintf(w, sizeof w, "Cancel %s", names[i]);
        expect_call(w, "k2core_unclog_cancel", NULL);
        wait_for(uc_cancelled, 5000, "the cancel");
        run_ms(400);
        press("close");
        run_ms(400);
    }
    press("rout3");
    expect_call("Cut", "k2core_unclog_routine", "{\"name\":\"cut\",\"material\":\"PLA\"}");
    wait_for(uc_waiting, 5000, "the cut confirm");
    run_ms(400);
    xshot("unclog-cut-confirm");
    press("prompt0");
    expect_call("Cut's Cut", "k2core_unclog_answer", "{\"answer\":\"cut\"}");
    wait_for(uc_done, 8000, "the cut");
    run_ms(500);
    press("close");
    run_ms(300);

    // Unlock head: from this screen and from Move, both confirm first
    press("unlock");
    confirm_unlock("Unlock head (unclog screen)");
    wait_for(uc_unhomed, 3000, "unhomed after unlock");
    ui_show(SCR_MOVE);
    run_ms(400);
    tap_obj(move_unlock_obj(), "Move's Unlock head");
    confirm_unlock("Unlock head (Move)");
    ui_show(SCR_NOZZLE);
    run_ms(400);

    // the hand guide button
    close_dialogs();
    press("guide");
    run_ms(500);
    check(ui_hand_guide_open() && ui_hand_guide_step() == 0, "Hand guide opens the guide at its first step");
    ui_hand_guide_close();
    run_ms(300);

    // pull out that slips: stops, says so, offers Unlock head and the guide
    fake("fake_set", "{\"slip\":true,\"filament\":true}");
    press("rout0");
    expect_call("Pull out (slipping)", "k2core_unclog_routine", "{\"name\":\"pull_out\",\"material\":\"PLA\"}");
    wait_for(uc_slipped, 20000, "pull out to report slipping");
    run_ms(800);
    xshot("unclog-slipping");
    lv_obj_t *b0 = nozzle_obj("prompt0"), *b1 = nozzle_obj("prompt1");
    check(b0 && strstr(lv_label_get_text(lv_obj_get_child(b0, 0)), "Unlock head") &&
          b1 && strstr(lv_label_get_text(lv_obj_get_child(b1, 0)), "Hand guide"), "slipping offers Unlock head and Hand guide");
    press("prompt0");
    confirm_unlock("Unlock head (slipping offer)");
    press("prompt1");
    run_ms(500);
    check(ui_hand_guide_open() && ui_hand_guide_step() == 1, "slipping's Hand guide opens the guide at Unlock the head");
    ui_hand_guide_close();
    run_ms(300);
    fake("fake_set", "{\"slip\":false}");
    press("close");

    // a refused call and a call nobody answers both show on the screen
    fake("fake_set", "{\"fail_next\":{\"code\":409,\"message\":\"refused by the fake for the test\"}}");
    press("off");
    expect_call("Off (refused)", "k2core_unclog_heat", "{\"temp_c\":0}");
    run_ms(300);
    check(strstr(nozzle_last_error(), "refused by the fake") != NULL, "a refused call shows its error on the screen");
    xshot("unclog-error");
    uint32_t keep = moon_agent_timeout_ms;
    moon_agent_timeout_ms = 2500;
    fake("fake_set", "{\"hang_next\":true}");
    press("off");
    run_ms(3500);
    expect_call("Off (never answered)", "k2core_unclog_heat", "{\"temp_c\":0}");
    check(strstr(nozzle_last_error(), "did not answer") != NULL, "a call nobody answers times out on the screen");
    moon_agent_timeout_ms = keep;

    // heat again for the chip and the paused/printing views
    press("mat0");
    expect_call("PLA chip", "k2core_unclog_heat", "{\"material\":\"PLA\"}");
    run_ms(1500);
    ui_show(SCR_HOME);
    run_ms(600);
    printer_t p;
    state_get(&p);
    char chip[48];
    check(nozzle_hot_chip(&p, chip, sizeof chip), "Nozzle hot chip after leaving the screen");
    xshot("unclog-hot-chip");

    fake_state("paused");
    ui_show(SCR_NOZZLE);
    run_ms(800);
    xshot("unclog-paused");
    fake_state("printing");
    run_ms(800);
    xshot("unclog-printing");
    press("mat1");
    expect_refused("PETG chip while printing", "not while printing");
    fake_state("standby");
    run_ms(500);

    cJSON *off = cJSON_CreateObject();
    cJSON_AddNumberToObject(off, "temp_c", 0);
    k2core_unclog("k2core_unclog_heat", off, "Off");
    run_ms(500);
    fprintf(stderr, "sim: unclog, %d problem(s)\n", failures);
    return failures ? 1 : 0;
}

// the hand-clearing guide: every step, its buttons, the cooling wait, nothing drawn while dark
static void gpress(const char *id) { tap_obj(ui_hand_guide_obj(id), id); }

static int case_guide(void)
{
    static const char *names[] = { "heat", "unlock", "front", "pull", "cool", "cover", "screws", "gears", "reassemble", "home", "purge" };
    wait_for(uc_ready, 15000, "Moonraker, k2ctl and k2core with its unclog block");
    run_ms(800);
    ui_show(SCR_NOZZLE);
    run_ms(500);
    fake("fake_calls", NULL);
    press("guide");
    run_ms(600);
    check(ui_hand_guide_open(), "Hand guide opens");
    char nm[48];
    // 1 heat
    gpress("act0");
    expect_call("Guide: Heat", "k2core_unclog_heat", "{\"material\":\"PLA\"}");
    run_ms(1200);
    snprintf(nm, sizeof nm, "guide-01-%s", names[0]);
    xshot(nm);
    wait_for(uc_hot, 30000, "the nozzle at 210");
    // 2 unlock
    gpress("next");
    run_ms(400);
    check(ui_hand_guide_step() == 1, "Next goes to Unlock the head");
    gpress("act0");
    confirm_unlock("Guide: Unlock head");
    run_ms(900);
    xshot("guide-02-unlock");
    // 3 front
    gpress("next");
    run_ms(1300);
    xshot("guide-03-front");
    // 4 pull: retract 10 mm, the live temperature on the step
    gpress("next");
    run_ms(600);
    gpress("act0");
    expect_call("Guide: Retract 10 mm", "k2core_unclog_jog", "{\"action\":\"retract\",\"mm\":10,\"speed\":2}");
    run_ms(6000);                       // the unlock warning's toast goes first
    shot("guide", false);
    wait_for(uc_idle, 6000, "the retract");
    // "It came out" jumps to Home; Back returns
    gpress("act1");
    run_ms(300);
    check(ui_hand_guide_step() == 9, "It came out skips to Home");
    ui_hand_guide(3);
    run_ms(200);
    // 5 cool: off and cool down; Next waits for under 50 C
    gpress("next");
    run_ms(300);
    gpress("act0");
    expect_call("Guide: Nozzle off", "k2core_unclog_heat", "{\"temp_c\":0}");
    gpress("act1");
    expect_call("Guide: Cool down", "k2core_unclog_routine", "{\"name\":\"cool_down\",\"material\":\"PLA\"}");
    run_ms(800);
    xshot("guide-05-cool");
    gpress("next");
    run_ms(300);
    check(ui_hand_guide_step() == 4, "Next waits while the nozzle is 50 C or more");
    // nothing is drawn while the panel is dark, the guide's animation included
    hal_blank();
    run_ms(300);
    uint32_t f0 = hal_frames();
    run_ms(1500);
    check(hal_frames() == f0, "no frames drawn while dark with the guide open");
    hal_wake();
    wait_for(uc_cool50, 40000, "the nozzle under 50 C");
    wait_for(uc_idle, 10000, "cool down done");
    run_ms(500);
    gpress("next");
    run_ms(400);
    check(ui_hand_guide_step() == 5, "Next goes on once under 50 C");
    for (int s = 5; s <= 8; s++) {
        run_ms(s == 5 ? 900 : 1300);
        snprintf(nm, sizeof nm, "guide-%02d-%s", s + 1, names[s]);
        xshot(nm);
        gpress("next");
        run_ms(300);
    }
    // 10 home
    check(ui_hand_guide_step() == 9, "the hand steps lead to Home");
    gpress("act0");
    expect_call("Guide: Home", "k2core_unclog_home", NULL);
    run_ms(900);
    xshot("guide-10-home");
    wait_for(uc_homed, 10000, "homed");
    // 11 purge
    gpress("next");
    run_ms(300);
    gpress("act0");
    expect_call("Guide: Purge", "k2core_unclog_routine", "{\"name\":\"purge\",\"material\":\"PLA\"}");
    run_ms(2500);
    xshot("guide-11-purge");
    wait_for(uc_done, 40000, "the purge");
    gpress("act1");
    expect_call("Guide: Nozzle off at the end", "k2core_unclog_heat", "{\"temp_c\":0}");
    gpress("next");
    run_ms(500);
    check(!ui_hand_guide_open(), "Finish closes the guide");
    fprintf(stderr, "sim: guide, %d problem(s)\n", failures);
    return failures ? 1 : 0;
}

// ---- --case emptyhead ----
static bool eh_ready(void)
{
    printer_t p;
    state_get(&p);
    return p.moon_up && p.k2core_seen && p.eh_active && !strcmp(p.pstate, "paused") && p.nfaults > 0;
}
static bool eh_resumed(void) { printer_t p; state_get(&p); return !p.eh_active && !strcmp(p.pstate, "printing"); }

// the k2core calls the fake received since the last look, any method
static bool called(const char *method, const char *args)
{
    run_ms(400);
    cJSON *c = fake("fake_calls", NULL);
    cJSON *want = args ? cJSON_Parse(args) : cJSON_CreateObject();
    bool found = false;
    const cJSON *e;
    cJSON_ArrayForEach(e, c) {
        const cJSON *a = cJSON_GetObjectItemCaseSensitive(e, "arguments");
        char *t = cJSON_PrintUnformatted(a);
        fprintf(stderr, "sim: fake k2core got %s %s\n", jstr(e, "method", ""), t ? t : "null");
        free(t);
        if (!strcmp(jstr(e, "method", ""), method) && args_match(cJSON_IsObject(a) ? a : NULL, want)) found = true;
    }
    cJSON_Delete(want);
    return found;
}

static const char *btn_text(lv_obj_t *b) { return b && lv_obj_get_child(b, 0) ? lv_label_get_text(lv_obj_get_child(b, 0)) : ""; }

static int case_emptyhead(void)
{
    wait_for(eh_ready, 15000, "the empty-toolhead pause from k2core");
    ui_show(SCR_HOME);
    run_ms(800);
    shot("home-empty-head", false);
    // the home play button: first of the quick buttons
    rect_t q = layout("home.quick"), cr = layout("content");
    int bw = (q.w - 16 - 16 - 2) / 3, bh = (q.h - 16 - 8 - 2) / 2;
    lv_obj_t *qb = home_pause_btn();
    check(qb && strstr(btn_text(qb), "Load T1A") && strstr(btn_text(qb), "and resume"), "home shows Load T1A and resume");
    // the fault dialog offers the same instead of Clear
    rect_t sb = layout("statusbar");
    tap(sb.x + sb.w / 2, sb.y + sb.h / 2);
    run_ms(300);
    shot("fault-empty-head", false);
    close_dialogs();
    fake("fake_calls", NULL);           // start counting here
    tap(cr.x + q.x + 8 + bw / 2, cr.y + q.y + 8 + bh / 2);
    check(called("k2core_print_load_resume", "{\"slot\":\"T1A\",\"clear_error\":true}"), "the tap calls k2core_print_load_resume for T1A");
    run_ms(1500);
    shot("home-empty-head-loading", false);
    wait_for(eh_resumed, 12000, "the load and the resume");
    run_ms(500);
    check(!strstr(btn_text(qb), "Load"), "the offer is gone after the resume");
    // Stop goes to k2core_print_cancel (k2core cancels a prep or the print)
    k2core_print_cancel();
    check(called("k2core_print_cancel", NULL), "Stop calls k2core_print_cancel");
    // a file start before k2core's first status still goes to k2core
    printer_t *ps = state_lock();
    ps->k2core_seen = false;
    state_unlock();
    k2core_print_start("gear_14t.gcode");
    check(called("k2core_print_start", "{\"filename\":\"gear_14t.gcode\"}"), "file start goes to k2core_print_start before k2core_seen");
    fprintf(stderr, "sim: emptyhead, %d problem(s)\n", failures);
    return failures ? 1 : 0;
}

int main(int argc, char **argv)
{
    const char *moon = "127.0.0.1:7125", *k2 = "127.0.0.1:8085";
    int rot = 90, bench = 0;
    const char *scase = "";
    const char *cam = NULL, *conf_in = NULL;
    for (int i = 1; i < argc; i++) {
        if (!strcmp(argv[i], "--moonraker") && i + 1 < argc) moon = argv[++i];
        else if (!strcmp(argv[i], "--conf") && i + 1 < argc) conf_in = argv[++i];   // settings to start from (locale checks)
        else if (!strcmp(argv[i], "--k2ctl") && i + 1 < argc) k2 = argv[++i];
        else if (!strcmp(argv[i], "--shots") && i + 1 < argc) dir = argv[++i];
        else if (!strcmp(argv[i], "--rotation") && i + 1 < argc) rot = atoi(argv[++i]);
        else if (!strcmp(argv[i], "--novsync")) g_sim_vsync = false;
        else if (!strcmp(argv[i], "--camera") && i + 1 < argc) cam = argv[++i];
        else if (!strcmp(argv[i], "--case") && i + 1 < argc) scase = argv[++i];
        else if (!strcmp(argv[i], "--extra")) extra_shots = true;
        else if (!strcmp(argv[i], "--bench")) bench = i + 1 < argc && argv[i + 1][0] != '-' ? atoi(argv[++i]) : 20;
    }
    // fresh settings each run so the shots don't depend on an earlier session
    const char *conf = "build/sim/screen.conf";
    remove(conf);
    if (conf_in) {
        FILE *in = fopen(conf_in, "r"), *out = fopen(conf, "w");
        char line[512];
        while (in && out && fgets(line, sizeof line, in)) fputs(line, out);
        if (in) fclose(in);
        if (out) fclose(out);
    }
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
    if (!strcmp(scase, "unclog")) return case_unclog();
    if (!strcmp(scase, "guide")) return case_guide();
    if (!strcmp(scase, "emptyhead")) return case_emptyhead();
    wait_for(live_ok, 15000, "Moonraker + k2ctl data");
    wait_for(model_ok, 20000, "the toolpath");
    run_ms(1500);                       // a few motion updates so the marker settles
    shot("home", false);
    shot("panel-raw-rot90", true);      // what /dev/fb0 holds: the same picture turned
    // the finish screen as it would come up when this job completes
    {
        printer_t p;
        state_get(&p);
        copy_str(p.pstate, sizeof p.pstate, "complete");
        p.cfs_enable = 0;
        ui_finish_show(&p);
        run_ms(1200);
        shot("finish", false);
        close_dialogs();
    }
    // the other two model views: tap the picture to step through them
    rect_t mr = layout("home.model"), cr = layout("content");
    tap(cr.x + mr.x + mr.w / 2, cr.y + mr.y + mr.h / 2);
    run_ms(2500);                       // orbit frames from the worker
    shot("home-model-view", false);
    tap(cr.x + mr.x + mr.w / 2, cr.y + mr.y + mr.h / 2);
    run_ms(4000);                       // camera frames from the fake k2cam
    shot("home-camera-view", false);
    tap(cr.x + mr.x + mr.w / 2, cr.y + mr.y + mr.h / 2);
    run_ms(6000);                       // timelapse frames from the fake k2cam, one every 0.7 s
    shot("home-timelapse-view", false);
    tap(cr.x + mr.x + mr.w / 2, cr.y + mr.y + mr.h / 2);
    run_ms(500);

    // the idle status slides (attract view), one shot per slide: they cycle every 9 s
    model_set_view(3);
    run_ms(600);
    shot("status-filament", false);
    run_ms(9500);
    shot("status-printer", false);
    run_ms(9500);
    shot("status-clock", false);
    run_ms(9500);
    shot("status-health", false);
    model_set_view(0);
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
    ui_pick_profile(1, 0, "T1A");
    run_ms(800);
    shot("cfs-profile-picker", false);
    close_dialogs();
    // the spool holder's guided load: the intro (the fake has CFS filament in the toolhead,
    // so it asks for an unload first), the feed step with its travelling bead, the material
    // step, the load running against the fake's 6 s LOAD_MATERIAL, and the finish
    ui_load_guide();
    run_ms(700);
    shot("load-guide-1-intro", false);
    ui_guide_act();                      // unload the CFS filament first
    run_ms(1500);
    shot("load-guide-1-unloading", false);
    run_ms(4000);
    ui_guide_step(1);
    run_ms(900);
    shot("load-guide-2-hang", false);
    ui_guide_step(2);
    run_ms(1300);
    shot("load-guide-3-feed", false);
    ui_guide_step(3);
    run_ms(400);
    shot("load-guide-4-material", false);
    ui_guide_step(4);
    run_ms(400);
    ui_guide_act();                      // start loading
    run_ms(2500);
    shot("load-guide-5-loading", false);
    run_ms(5000);
    shot("load-guide-5-loaded", false);
    ui_guide_step(5);
    run_ms(400);
    shot("load-guide-6-done", false);
    close_dialogs();
    ui_unload_guide();
    ui_guide_step(2);
    run_ms(1300);
    shot("unload-guide-3-pull", false);
    close_dialogs();
    run_ms(400);
    shot("cfs-after-guide", false);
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
