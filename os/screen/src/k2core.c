// k2core client (os/core/API.md). k2core is a Moonraker agent; its methods are called with
// server.extensions.request {agent: "k2core", method, arguments}, and it pushes
// k2core:state ({reason, status}) and k2core:fault (a fault record) as agent events.
// Without k2core the screen still works on plain Moonraker: print start falls back to
// printer.print.start, the CFS bays come from k2ctl.
#include "k2core.h"
#include "moon.h"
#include "ui.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static void call(const char *method, cJSON *args, moon_cb cb, void *ud)
{
    cJSON *p = cJSON_CreateObject();
    cJSON_AddStringToObject(p, "agent", "k2core");
    cJSON_AddStringToObject(p, "method", method);
    cJSON_AddItemToObject(p, "arguments", args ? args : cJSON_CreateObject());
    moon_call("server.extensions.request", p, cb, ud);
}

// Moonraker's answer when no agent of that name is connected, or an old Moonraker
// without the extensions API.
static bool no_k2core(const char *err)
{
    return moon_err_code == -32601 || (err && (strstr(err, "not found") || strstr(err, "Not Found")) &&
                                       (strstr(err, "gent") || strstr(err, "ethod")));
}

// ---- k2core_status -> printer state ----
static void apply_cfs(printer_t *p, const cJSON *cfs)
{
    if (!cJSON_IsObject(cfs) || !jbool(cfs, "present", true)) return;
    p->nbox = 0;
    p->cfs_connected = false;
    const cJSON *u;
    cJSON_ArrayForEach(u, cJSON_GetObjectItemCaseSensitive(cfs, "units")) {
        if (p->nbox >= CFS_MAX_BOX) break;
        cfs_box_t *b = &p->box[p->nbox++];
        memset(b, 0, sizeof *b);
        b->id = (int)jnum(u, "id", p->nbox) - 1;      // k2core counts units from 1
        b->type = 0;
        b->state = jbool(u, "connected", false);
        if (b->state) p->cfs_connected = true;
        b->temp = (float)jnum(u, "temp_c", 0);
        b->humidity = (float)jnum(u, "humidity", 0);
        const cJSON *s;
        cJSON_ArrayForEach(s, cJSON_GetObjectItemCaseSensitive(u, "slots")) {
            if (b->nslots >= CFS_SLOTS) break;
            cfs_slot_t *sl = &b->slot[b->nslots];
            sl->id = b->nslots++;
            copy_str(sl->label, sizeof sl->label, jstr(s, "name", "?"));
            copy_str(sl->type, sizeof sl->type, jstr(s, "material_type", ""));
            copy_str(sl->vendor, sizeof sl->vendor, jstr(s, "vendor", ""));
            sl->name[0] = 0;
            sl->color = parse_hex_color(jstr(s, "color", NULL), C_DIM);
            const char *rem = jstr(s, "remain", NULL);
            sl->percent = rem && rem[0] ? atoi(rem) : -1;
            sl->state = jbool(s, "loaded", false);
            sl->selected = false;
        }
    }
    const cJSON *rack = cJSON_GetObjectItemCaseSensitive(cfs, "rack");
    if (cJSON_IsObject(rack) && p->nbox < CFS_MAX_BOX) {
        cfs_box_t *b = &p->box[p->nbox++];
        memset(b, 0, sizeof *b);
        b->type = 1;
        b->nslots = 1;
        copy_str(b->slot[0].label, sizeof b->slot[0].label, "EXT");
        b->slot[0].color = parse_hex_color(jstr(rack, "color", NULL), C_DIM);
        b->slot[0].state = 1;
        b->slot[0].percent = -1;
    }
    copy_str(p->cfs_source, sizeof p->cfs_source, "k2core");
}

static void apply_status(const cJSON *st)
{
    printer_t *p = state_lock();
    p->k2core_seen = true;
    copy_str(p->k2core_version, sizeof p->k2core_version, jstr(st, "version", ""));
    const cJSON *prep = cJSON_GetObjectItemCaseSensitive(st, "prep");
    p->prep_running = jbool(prep, "running", false);
    copy_str(p->prep_stage, sizeof p->prep_stage, jstr(prep, "stage", ""));
    p->prep_done = p->prep_total = 0;
    const cJSON *step;
    cJSON_ArrayForEach(step, cJSON_GetObjectItemCaseSensitive(prep, "steps")) {
        p->prep_total++;
        const char *s = jstr(step, "state", "");
        if (!strcmp(s, "done") || !strcmp(s, "skipped")) p->prep_done++;
    }
    const cJSON *faults = cJSON_GetObjectItemCaseSensitive(st, "faults");
    p->nfaults = cJSON_GetArraySize(faults);
    const cJSON *f0 = cJSON_GetArrayItem(faults, 0);
    copy_str(p->fault, sizeof p->fault, f0 ? jstr(f0, "message", "printer fault") : "");
    const cJSON *pl = cJSON_GetObjectItemCaseSensitive(st, "power_loss");
    p->power_loss_pending = jbool(pl, "pending", false);
    p->power_loss_resume_ok = jbool(pl, "resume_supported", false);
    copy_str(p->power_loss_file, sizeof p->power_loss_file, jstr(pl, "filename", ""));
    const cJSON *ch = cJSON_GetObjectItemCaseSensitive(st, "chamber");
    if (cJSON_IsObject(ch) && !p->k2ctl_up) p->chamber_threshold = (float)jnum(ch, "fan_target_c", p->chamber_threshold);
    // bays from k2core only while k2ctl (whose ids the profile picker uses) is down
    if (!p->k2ctl_up) apply_cfs(p, cJSON_GetObjectItemCaseSensitive(st, "cfs"));
    state_unlock();
}

static void status_cb(void *ud, const cJSON *res, const char *err)
{
    (void)ud;
    if (res) { apply_status(res); return; }
    printer_t *p = state_lock();
    p->k2core_seen = false;
    state_unlock();
}

static void power_loss_prompt(void);

static void on_event(const char *agent, const char *event, const cJSON *data)
{
    const char *ev = event;
    if (!strncmp(ev, "k2core:", 7)) ev += 7;
    else if (strcmp(agent, "k2core") != 0) return;
    if (!strcmp(ev, "state")) {
        const cJSON *st = cJSON_GetObjectItemCaseSensitive(data, "status");
        if (cJSON_IsObject(st)) apply_status(st);
        if (!strcmp(jstr(data, "reason", ""), "power_loss")) power_loss_prompt();
    } else if (!strcmp(ev, "fault")) {
        const char *m = jstr(data, "message", "printer fault");
        printer_t *p = state_lock();
        copy_str(p->fault, sizeof p->fault, m);
        p->nfaults++;
        state_unlock();
        ui_toast_fmt(!strcmp(jstr(data, "severity", "error"), "error"), "Fault %d: %s", (int)jnum(data, "code", 0), m);
    }
}

// k2core may start after k2screen; ask every 10 s until it answers, then rely on events.
static void poll_timer(lv_timer_t *t)
{
    (void)t;
    printer_t p;
    state_get(&p);
    if (p.moon_up && (!p.k2core_seen || p.prep_running)) call("k2core_status", NULL, status_cb, NULL);
}

void k2core_init(void)
{
    moon_on_agent_event(on_event);
    lv_timer_create(poll_timer, 10000, NULL);
}

// ---- print start ----
typedef struct { char file[256]; } start_t;

static void start_cb(void *ud, const cJSON *res, const char *err)
{
    start_t *s = ud;
    if (err && no_k2core(err)) {
        moon_print_start(s->file);          // same path Fluidd and OrcaSlicer use
    } else if (err) {
        ui_toast_fmt(true, "Start: %s", err);
    } else if (!jbool(res, "started", false)) {
        // blocked by k2core's checks: nothing was sent to Klipper
        char body[600] = "";
        const cJSON *pr;
        cJSON_ArrayForEach(pr, cJSON_GetObjectItemCaseSensitive(res, "problems")) {
            size_t l = strlen(body);
            snprintf(body + l, sizeof body - l, "%s%s: %s", l ? "\n" : "", jstr(pr, "severity", ""), jstr(pr, "message", ""));
        }
        ui_confirm("Print not started", body[0] ? body : "k2core's checks blocked this file.", "OK", false, NULL, NULL);
    } else {
        ui_toast_fmt(false, "Preparing %s", base_name(s->file));
    }
    free(s);
}

void k2core_print_start(const char *filename)
{
    printer_t p;
    state_get(&p);
    if (!g_set.use_k2core || !p.k2core_seen) { moon_print_start(filename); return; }
    start_t *s = calloc(1, sizeof *s);
    if (!s) return;
    copy_str(s->file, sizeof s->file, filename);
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "filename", filename);
    call("k2core_print_start", a, start_cb, s);
}

// ---- CFS actions ----
static void act_cb(void *ud, const cJSON *res, const char *err)
{
    (void)ud;
    if (err && no_k2core(err)) ui_toast_fmt(true, "This needs k2core, which is not running");
    else if (err) ui_toast_fmt(true, "CFS: %s", err);
    else ui_toast_fmt(false, "CFS: done");
}

void k2core_cfs_action(const char *label, const char *action)
{
    // labels are T<unit><slot>, e.g. T2C -> box 2, slot C
    cJSON *a = cJSON_CreateObject();
    int box = (label[0] == 'T' && label[1] >= '1' && label[1] <= '4') ? label[1] - '0' : 0;
    char slot[2] = { box ? label[2] : 0, 0 };
    cJSON_AddNumberToObject(a, "box", box);
    cJSON_AddStringToObject(a, "slot", slot);
    cJSON_AddStringToObject(a, "action", action);
    call("k2core_cfs_action", a, act_cb, NULL);
}

// ---- faults and power loss ----
static void cleared_cb(void *ud, const cJSON *res, const char *err)
{
    if (err) { ui_toast_fmt(true, "Faults: %s", err); return; }
    printer_t *p = state_lock();
    p->nfaults = 0;
    p->fault[0] = 0;
    state_unlock();
    call("k2core_status", NULL, status_cb, NULL);
}

static void do_clear(void *ud)
{
    (void)ud;
    cJSON *a = cJSON_CreateObject();
    cJSON_AddTrueToObject(a, "all");
    call("k2core_fault_clear", a, cleared_cb, NULL);
}

void k2core_faults_dialog(void)
{
    printer_t p;
    state_get(&p);
    if (!p.fault[0]) return;
    char b[320];
    snprintf(b, sizeof b, "%s\n\n%d active fault%s. Acknowledging clears them from the screen; it does not fix "
             "the cause.", p.fault, p.nfaults, p.nfaults == 1 ? "" : "s");
    if (p.k2core_seen) ui_confirm("Printer fault", b, "Acknowledge all", false, do_clear, NULL);
    else ui_confirm("Printer fault", b, "OK", false, NULL, NULL);
}

static void discard_cb(void *ud, const cJSON *res, const char *err)
{
    if (err) ui_toast_fmt(true, "Power loss: %s", err);
    else call("k2core_status", NULL, status_cb, NULL);
}

static void do_discard(void *ud)
{
    (void)ud;
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "action", "discard");
    call("k2core_power_loss", a, discard_cb, NULL);
}

// API.md: with resume off, the screen must say resume is not supported.
static void power_loss_prompt(void)
{
    static bool shown;
    printer_t p;
    state_get(&p);
    if (!p.power_loss_pending) { shown = false; return; }
    if (shown) return;
    shown = true;
    char b[300];
    snprintf(b, sizeof b, "%s was interrupted by a power loss.\n\nPower-loss resume is not supported. "
             "The print must be restarted.", p.power_loss_file[0] ? p.power_loss_file : "A print");
    ui_confirm("Power loss", b, "Discard and continue", false, do_discard, NULL);
}

void k2core_tick(void) { power_loss_prompt(); }
