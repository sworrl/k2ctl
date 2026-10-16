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
#include <time.h>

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

// ISO 8601 ("2026-10-15T21:00:00Z", fractions and +hh:mm allowed) -> Unix seconds, 0 if not
static int64_t parse_time(const char *s)
{
    struct tm tm = { 0 };
    double sec = 0;
    if (!s || sscanf(s, "%d-%d-%dT%d:%d:%lf", &tm.tm_year, &tm.tm_mon, &tm.tm_mday, &tm.tm_hour, &tm.tm_min, &sec) != 6) return 0;
    tm.tm_year -= 1900;
    tm.tm_mon -= 1;
    tm.tm_sec = (int)sec;
    int64_t t = (int64_t)timegm(&tm);
    const char *z = strpbrk(s + 10, "Z+-");
    if (z && *z != 'Z') {
        int oh = 0, om = 0;
        sscanf(z + 1, "%d:%d", &oh, &om);
        t -= (int64_t)(*z == '-' ? -1 : 1) * (oh * 3600 + om * 60);
    }
    return t;
}

static void parse_fault(fault_t *f, const cJSON *j)
{
    memset(f, 0, sizeof *f);
    copy_str(f->id, sizeof f->id, jstr(j, "id", ""));
    copy_str(f->message, sizeof f->message, jstr(j, "message", "printer fault"));
    copy_str(f->when_txt, sizeof f->when_txt, jstr(j, "time", ""));
    f->when = parse_time(f->when_txt);
    f->code = (int)jnum(j, "code", 0);
    f->error = strcmp(jstr(j, "severity", "error"), "warning") != 0;
    f->printing = jbool(j, "printing", false);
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
    p->prep_started = parse_time(jstr(prep, "started", ""));
    // active faults, newest first (k2core doesn't promise an order here)
    p->nfaults = 0;
    const cJSON *f;
    cJSON_ArrayForEach(f, cJSON_GetObjectItemCaseSensitive(st, "faults")) {
        if (p->nfaults >= FAULT_MAX) break;
        if (jbool(f, "acknowledged", false)) continue;
        fault_t n;
        parse_fault(&n, f);
        int k = p->nfaults++;
        while (k > 0 && p->faults[k - 1].when < n.when) { p->faults[k] = p->faults[k - 1]; k--; }
        p->faults[k] = n;
    }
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
        if (jbool(data, "acknowledged", false)) return;
        fault_t n;
        parse_fault(&n, data);
        // newest first; an id seen before (status and event racing) moves to the front
        printer_t *p = state_lock();
        int k = 0;
        while (k < p->nfaults && strcmp(p->faults[k].id, n.id)) k++;
        if (k == p->nfaults && k == FAULT_MAX) k--;
        else if (k == p->nfaults) p->nfaults++;
        memmove(&p->faults[1], &p->faults[0], (size_t)k * sizeof n);
        p->faults[0] = n;
        state_unlock();
        ui_toast_fmt(n.error, "Fault %d: %s", n.code, n.message);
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
// A fault from an earlier print stops showing in the status bar once a new print has
// started; it stays in k2core's list until cleared. The start of the newest print is
// latched from print_stats while one runs (total_duration counts from its start), or
// taken from k2core's prep.started.
static int64_t job_start;

const fault_t *k2core_fault_shown(const printer_t *p)
{
    if (ui_busy(p) && p->total_duration > 0) job_start = (int64_t)time(NULL) - (int64_t)p->total_duration;
    int64_t since = job_start > p->prep_started ? job_start : p->prep_started;
    for (int i = 0; i < p->nfaults; i++) {
        const fault_t *f = &p->faults[i];
        // 5 s of slack: total_duration arrives a little after the print starts
        if (f->printing && since > 0 && f->when < since - 5) continue;
        return f;
    }
    return NULL;
}

static void forget_fault(const char *id)
{
    printer_t *p = state_lock();
    for (int i = 0; i < p->nfaults; i++)
        if (!strcmp(p->faults[i].id, id)) {
            memmove(&p->faults[i], &p->faults[i + 1], (size_t)(p->nfaults - i - 1) * sizeof p->faults[0]);
            p->nfaults--;
            break;
        }
    state_unlock();
}

static void cleared_cb(void *ud, const cJSON *res, const char *err)
{
    char *id = ud;
    // 404: already gone (cleared from another client)
    if (err && moon_err_code != 404) ui_toast_fmt(true, "Clear fault: %s", err);
    else forget_fault(id);
    free(id);
    call("k2core_status", NULL, status_cb, NULL);
}

static lv_obj_t *fault_dlg;
static char fault_dlg_id[40];

static void fault_dlg_gone(lv_event_t *e) { fault_dlg = NULL; }
static void fault_close_cb(lv_event_t *e) { ui_modal_close(fault_dlg); }

void k2core_fault_clear_shown(void)
{
    if (!fault_dlg_id[0]) return;
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "id", fault_dlg_id);
    call("k2core_fault_clear", a, cleared_cb, str_dup(fault_dlg_id));
    if (fault_dlg) ui_modal_close(fault_dlg);
}

static void fault_clear_cb(lv_event_t *e) { k2core_fault_clear_shown(); }

// Tap on the status bar's fault: the whole message, when it happened, Clear and Close.
void k2core_faults_dialog(void)
{
    printer_t p;
    state_get(&p);
    const fault_t *f = k2core_fault_shown(&p);
    if (!f || fault_dlg) return;
    copy_str(fault_dlg_id, sizeof fault_dlg_id, f->id);
    char title[48], when[48], meta[200];
    snprintf(title, sizeof title, "%s %d", f->error ? "Fault" : "Warning", f->code);
    if (f->when > 0) {
        time_t t = (time_t)f->when;
        struct tm tm;
        localtime_r(&t, &tm);
        strftime(when, sizeof when, "%b %d, %H:%M:%S", &tm);
    } else {
        copy_str(when, sizeof when, f->when_txt[0] ? f->when_txt : "time unknown");
    }
    int more = p.nfaults - 1;
    snprintf(meta, sizeof meta, "%s%s", when, f->printing ? ", during a print" : "");
    if (more > 0) snprintf(meta + strlen(meta), sizeof meta - strlen(meta), "\n%d more active fault%s", more, more == 1 ? "" : "s");

    lv_obj_t *b;
    fault_dlg = ui_modal(title, 460, 290, &b);
    lv_obj_add_event_cb(fault_dlg, fault_dlg_gone, LV_EVENT_DELETE, NULL);
    lv_obj_t *col = mk_box(b);
    lv_obj_set_size(col, LV_PCT(100), LV_SIZE_CONTENT);
    lv_obj_set_flex_flow(col, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(col, 10, 0);
    lv_obj_t *m = mk_label(col, F16, C_TEXT, f->message);
    lv_obj_set_width(m, LV_PCT(100));
    lv_label_set_long_mode(m, LV_LABEL_LONG_WRAP);
    lv_obj_t *t = mk_label(col, F14, C_MUTED, meta);
    lv_obj_set_width(t, LV_PCT(100));
    lv_obj_t *close = mk_btn(b, NULL, "Close", BTN_NORMAL);
    lv_obj_set_size(close, 150, 52);
    lv_obj_align(close, LV_ALIGN_BOTTOM_LEFT, 0, 0);
    lv_obj_add_event_cb(close, fault_close_cb, LV_EVENT_CLICKED, NULL);
    // clearing acknowledges it in k2core; it does not fix the cause
    lv_obj_t *clr = mk_btn(b, NULL, "Clear", BTN_PRIMARY);
    lv_obj_set_size(clr, 200, 52);
    lv_obj_align(clr, LV_ALIGN_BOTTOM_RIGHT, 0, 0);
    lv_obj_add_event_cb(clr, fault_clear_cb, LV_EVENT_CLICKED, NULL);
    if (!p.k2core_seen) set_enabled(clr, false);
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
