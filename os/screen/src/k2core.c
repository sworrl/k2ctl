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
    memset(p->cfs_map, 0, sizeof p->cfs_map);
    const cJSON *tmap = cJSON_GetObjectItemCaseSensitive(cfs, "map");
    if (cJSON_IsObject(tmap)) {
        for (int t = 0; t < 16; t++) {
            char key[8];
            snprintf(key, sizeof key, "T%d%c", 1 + t / 4, 'A' + (t % 4));
            const char *v = jstr(tmap, key, NULL);
            if (v && v[0]) copy_str(p->cfs_map[t], sizeof p->cfs_map[t], v);
        }
    }
    const cJSON *u;
    cJSON_ArrayForEach(u, cJSON_GetObjectItemCaseSensitive(cfs, "units")) {
        if (p->nbox >= CFS_MAX_BOX) break;
        cfs_box_t *b = &p->box[p->nbox++];
        memset(b, 0, sizeof *b);
        b->id = (int)jnum(u, "id", p->nbox);          // 1..4 for CFS units, 0 for the rack (matches k2ctl)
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

// k2core_status.unclog: the operation, its prompt, the nozzle limits and the presets
static void apply_unclog(printer_t *p, const cJSON *u)
{
    if (!cJSON_IsObject(u)) { p->uc_seen = false; return; }
    p->uc_seen = true;
    const cJSON *op = cJSON_GetObjectItemCaseSensitive(u, "op");
    copy_str(p->uc_state, sizeof p->uc_state, jstr(op, "state", "idle"));
    p->uc_running = !strcmp(p->uc_state, "running");
    copy_str(p->uc_kind, sizeof p->uc_kind, jstr(op, "kind", ""));
    copy_str(p->uc_name, sizeof p->uc_name, jstr(op, "name", ""));
    copy_str(p->uc_material, sizeof p->uc_material, jstr(op, "material", ""));
    copy_str(p->uc_step, sizeof p->uc_step, jstr(op, "step", ""));
    copy_str(p->uc_detail, sizeof p->uc_detail, jstr(op, "detail", ""));
    copy_str(p->uc_error, sizeof p->uc_error, jstr(op, "error", ""));
    p->uc_progress = (float)jnum(op, "progress", 0);
    p->uc_fan = jbool(op, "fan_on", false);
    p->uc_slipping = jbool(op, "slipping", false);
    p->uc_offer_unlock = p->uc_offer_guide = false;
    const cJSON *of;
    cJSON_ArrayForEach(of, cJSON_GetObjectItemCaseSensitive(op, "offer")) {
        if (!cJSON_IsString(of)) continue;
        if (!strcmp(of->valuestring, "unlock_head")) p->uc_offer_unlock = true;
        if (!strcmp(of->valuestring, "hand_guide")) p->uc_offer_guide = true;
    }
    p->uc_nsteps = p->uc_stepi = 0;
    const cJSON *s;
    cJSON_ArrayForEach(s, cJSON_GetObjectItemCaseSensitive(op, "steps")) {
        if (cJSON_IsString(s) && !strcmp(s->valuestring, p->uc_step)) p->uc_stepi = p->uc_nsteps;
        p->uc_nsteps++;
    }
    const cJSON *pr = cJSON_GetObjectItemCaseSensitive(op, "prompt");
    p->uc_nbuttons = 0;
    p->uc_prompt_id[0] = p->uc_prompt[0] = 0;
    p->uc_waiting = false;
    if (cJSON_IsObject(pr)) {
        copy_str(p->uc_prompt_id, sizeof p->uc_prompt_id, jstr(pr, "id", ""));
        copy_str(p->uc_prompt, sizeof p->uc_prompt, jstr(pr, "text", ""));
        p->uc_waiting = jbool(pr, "waiting", false);
        cJSON_ArrayForEach(s, cJSON_GetObjectItemCaseSensitive(pr, "buttons")) {
            if (p->uc_nbuttons >= 4 || !cJSON_IsString(s)) break;
            copy_str(p->uc_buttons[p->uc_nbuttons++], sizeof p->uc_buttons[0], s->valuestring);
        }
    }
    const cJSON *noz = cJSON_GetObjectItemCaseSensitive(u, "nozzle");
    p->uc_min_c = (float)jnum(noz, "min_extrude_c", 170);
    p->uc_max_c = (float)jnum(noz, "max_c", 350);
    // without the nozzle block (an older k2core) the screen's own temperature decides, and
    // k2core still refuses a cold jog with its error
    p->uc_can_extrude = cJSON_IsObject(noz) ? jbool(noz, "can_extrude", true) : true;
    p->uc_unlock_warn_c = (float)jnum(u, "unlock_warn_c", 50);
    const cJSON *left = cJSON_GetObjectItemCaseSensitive(u, "idle_off_s");
    p->uc_idle_off_s = cJSON_IsNumber(left) ? (int)left->valuedouble : -1;
    copy_str(p->uc_allowed, sizeof p->uc_allowed, jstr(u, "allowed", "all"));
    const cJSON *fil = cJSON_GetObjectItemCaseSensitive(u, "filament");
    p->uc_fil_known = cJSON_IsBool(fil);
    if (p->uc_fil_known) p->fil_detected = cJSON_IsTrue(fil);
    p->uc_nmat = 0;
    const cJSON *m;
    cJSON_ArrayForEach(m, cJSON_GetObjectItemCaseSensitive(u, "materials")) {
        if (p->uc_nmat >= 8) break;
        copy_str(p->uc_mat[p->uc_nmat].name, sizeof p->uc_mat[0].name, jstr(m, "name", "?"));
        p->uc_mat[p->uc_nmat].hot = (int)jnum(m, "hot_c", 0);
        p->uc_mat[p->uc_nmat].pull = (int)jnum(m, "pull_c", 0);
        p->uc_nmat++;
    }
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
    // a load or unload k2core is running (or last ran)
    const cJSON *op = cJSON_GetObjectItemCaseSensitive(st, "cfs_op");
    if (cJSON_IsObject(op)) {
        p->op_running = jbool(op, "running", false);
        copy_str(p->op_action, sizeof p->op_action, jstr(op, "action", ""));
        copy_str(p->op_slot, sizeof p->op_slot, jstr(op, "slot", ""));
        copy_str(p->op_step, sizeof p->op_step, jstr(op, "step", ""));
        copy_str(p->op_stage, sizeof p->op_stage, jstr(op, "stage", ""));
        copy_str(p->op_error, sizeof p->op_error, jstr(op, "error", ""));
        p->op_steps = p->op_done = 0;
        const cJSON *s;
        cJSON_ArrayForEach(s, cJSON_GetObjectItemCaseSensitive(op, "steps")) {
            if (cJSON_IsString(s) && p->op_running && !strcmp(s->valuestring, p->op_step)) p->op_done = p->op_steps;
            p->op_steps++;
        }
        if (!p->op_running) p->op_done = p->op_steps;
        p->op_offer_retry = false;
        cJSON_ArrayForEach(s, cJSON_GetObjectItemCaseSensitive(op, "offer"))
            if (cJSON_IsString(s) && !strcmp(s->valuestring, "retry")) p->op_offer_retry = true;
    }
    const cJSON *eh = cJSON_GetObjectItemCaseSensitive(st, "empty_head");
    p->eh_active = jbool(eh, "active", false);
    copy_str(p->eh_slot, sizeof p->eh_slot, jstr(eh, "slot", ""));
    copy_str(p->eh_stage, sizeof p->eh_stage, jstr(eh, "stage", ""));
    const cJSON *pl = cJSON_GetObjectItemCaseSensitive(st, "power_loss");
    p->power_loss_pending = jbool(pl, "pending", false);
    p->power_loss_resume_ok = jbool(pl, "resume_supported", false);
    copy_str(p->power_loss_file, sizeof p->power_loss_file, jstr(pl, "filename", ""));
    const cJSON *ch = cJSON_GetObjectItemCaseSensitive(st, "chamber");
    if (cJSON_IsObject(ch) && !p->k2ctl_up) p->chamber_threshold = (float)jnum(ch, "fan_target_c", p->chamber_threshold);
    // bays from k2core only while k2ctl (whose ids the profile picker uses) is down
    if (!p->k2ctl_up) apply_cfs(p, cJSON_GetObjectItemCaseSensitive(st, "cfs"));
    apply_unclog(p, cJSON_GetObjectItemCaseSensitive(st, "unclog"));
    state_unlock();
}

static void status_cb(void *ud, const cJSON *res, const char *err)
{
    (void)ud;
    if (res) { apply_status(res); return; }
    // a slow or refused answer is not "k2core is gone": only no agent, or no Moonraker
    if (!no_k2core(err) && moon_err_code != -1) return;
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
    if (p.moon_up && (!p.k2core_seen || p.prep_running || p.op_running || p.uc_running)) call("k2core_status", NULL, status_cb, NULL);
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

// Every start goes to k2core first while Moonraker is up, even before k2core_status has
// answered (k2core_seen is false for the first seconds after k2screen starts, and after a
// slow status reply): only k2core runs the CFS map and load_slot, so a plain
// printer.print.start of a CFS file prints with an empty toolhead. start_cb falls back to
// printer.print.start only when Moonraker says there is no k2core agent.
void k2core_print_start(const char *filename)
{
    printer_t p;
    state_get(&p);
    if (!g_set.use_k2core || !p.moon_up) {
        fprintf(stderr, "k2screen: print %s via printer.print.start (%s)\n", filename, !g_set.use_k2core ? "use_k2core = 0" : "Moonraker down");
        moon_print_start(filename);
        return;
    }
    start_t *s = calloc(1, sizeof *s);
    if (!s) return;
    copy_str(s->file, sizeof s->file, filename);
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "filename", filename);
    call("k2core_print_start", a, start_cb, s);
}

// ---- cancel, load and resume ----
static void cancel_cb(void *ud, const cJSON *res, const char *err)
{
    (void)ud;
    if (err && no_k2core(err)) moon_print_cancel();
    else if (err) ui_toast_fmt(true, "Stop: %s", err);
    else if (jbool(res, "pending", false)) ui_toast_fmt(false, "Stop sent: Klipper runs it when the current step ends");
    call("k2core_status", NULL, status_cb, NULL);
}

void k2core_print_cancel(void)
{
    printer_t p;
    state_get(&p);
    if (!g_set.use_k2core || !p.moon_up) { moon_print_cancel(); return; }
    call("k2core_print_cancel", NULL, cancel_cb, NULL);
}

static void load_resume_cb(void *ud, const cJSON *res, const char *err)
{
    (void)ud;
    if (err) {
        ui_toast_fmt(true, "Load and resume: %s", no_k2core(err) ? "this needs k2core, which is not running" : err);
        fprintf(stderr, "k2screen: k2core_print_load_resume -> error %d: %s\n", moon_err_code, err);
    } else if (jbool(res, "resumed", false)) {
        ui_toast_fmt(false, "Resumed: %s", jstr(res, "reason", "filament already in the toolhead"));
    } else {
        ui_toast_fmt(false, "Loading %s, the print resumes after it", jstr(res, "slot", "the slot"));
    }
    call("k2core_status", NULL, status_cb, NULL);
}

void k2core_print_load_resume(const char *slot)
{
    cJSON *a = cJSON_CreateObject();
    if (slot && slot[0]) cJSON_AddStringToObject(a, "slot", slot);
    cJSON_AddBoolToObject(a, "clear_error", true);
    fprintf(stderr, "k2screen: k2core_print_load_resume slot %s\n", slot && slot[0] ? slot : "(k2core's)");
    call("k2core_print_load_resume", a, load_resume_cb, NULL);
}

// ---- CFS actions ----
typedef struct { k2core_done_cb cb; void *ud; } act_t;

static void act_cb(void *ud, const cJSON *res, const char *err)
{
    act_t *a = ud;
    if (err && no_k2core(err)) err = "This needs k2core, which is not running";
    if (a && a->cb) a->cb(a->ud, err);
    else if (err) ui_toast_fmt(true, "CFS: %s", err);
    else if (jbool(res, "started", false)) ui_toast_fmt(false, "CFS: %s started", jstr(res, "action", "action"));
    else ui_toast_fmt(false, "CFS: done");
    free(a);
}

void k2core_cfs_action_cb(const char *label, const char *action, k2core_done_cb cb, void *ud)
{
    // labels are T<unit><slot>, e.g. T2C -> box 2, slot C; anything else is the rack (box 0)
    cJSON *a = cJSON_CreateObject();
    int box = (label && label[0] == 'T' && label[1] >= '1' && label[1] <= '4') ? label[1] - '0' : 0;
    char slot[2] = { box ? label[2] : 0, 0 };
    cJSON_AddNumberToObject(a, "box", box);
    cJSON_AddStringToObject(a, "slot", slot);
    cJSON_AddStringToObject(a, "action", action);
    act_t *t = calloc(1, sizeof *t);
    t->cb = cb;
    t->ud = ud;
    // the status comes back by event, but ask once too in case the event is lost
    call("k2core_cfs_action", a, act_cb, t);
    if (!strcmp(action, "load") || !strcmp(action, "unload") || !strcmp(action, "cancel"))
        call("k2core_status", NULL, status_cb, NULL);
}

void k2core_cfs_action(const char *label, const char *action) { k2core_cfs_action_cb(label, action, NULL, NULL); }

void k2core_refresh_status(void) { call("k2core_status", NULL, status_cb, NULL); }

// ---- heat and unclog ----
// Every call logs one line when its answer (or the timeout) comes: method, arguments and the
// result or error. Errors also show on the screen: a toast and the nozzle screen's note.
typedef struct { const char *what; char method[40]; char args[160]; k2core_reply_cb cb; void *ud; } uc_call_t;

static void unclog_cb(void *ud, const cJSON *res, const char *err)
{
    uc_call_t *c = ud;
    char msg[200] = "";
    if (err) {
        snprintf(msg, sizeof msg, "%s", no_k2core(err) ? "this needs k2core, which is not running" :
                 moon_err_code == MOON_TIMEOUT ? "k2core did not answer (no reply in time); is it running?" : err);
        fprintf(stderr, "k2screen: unclog %s %s -> error %d: %s\n", c->method, c->args, moon_err_code, err);
        ui_toast_quiet(true, "%s: %s", c->what, msg);
        nozzle_note_error(c->what, msg);
    } else {
        char *t = res ? cJSON_PrintUnformatted(res) : NULL;
        fprintf(stderr, "k2screen: unclog %s %s -> %.200s\n", c->method, c->args, t ? t : "ok");
        free(t);
    }
    if (c->cb) c->cb(c->ud, res, err ? msg : NULL);
    free(c);
    call("k2core_status", NULL, status_cb, NULL);
}

void k2core_unclog_cb(const char *method, cJSON *args, const char *what, k2core_reply_cb cb, void *ud)
{
    uc_call_t *c = calloc(1, sizeof *c);
    if (!c) { cJSON_Delete(args); return; }
    c->what = what;
    c->cb = cb;
    c->ud = ud;
    copy_str(c->method, sizeof c->method, method);
    char *t = args ? cJSON_PrintUnformatted(args) : NULL;
    copy_str(c->args, sizeof c->args, t ? t : "{}");
    free(t);
    call(method, args, unclog_cb, c);
}

void k2core_unclog(const char *method, cJSON *args, const char *what) { k2core_unclog_cb(method, args, what, NULL, NULL); }

// ---- sounds ----
void k2core_tunes(moon_cb cb, void *ud) { call("k2core_tunes", NULL, cb, ud); }

static void sound_cb(void *ud, const cJSON *res, const char *err)
{
    (void)res;
    if (err) ui_toast_fmt(true, "%s: %s", (const char *)ud, no_k2core(err) ? "k2core is not running" : err);
}

void k2core_set_tune(const char *tune)
{
    cJSON *a = cJSON_CreateObject();
    cJSON_AddStringToObject(a, "complete_tune", tune ? tune : "");
    call("k2core_sound", a, sound_cb, "Finish tune");
}

void k2core_play_tune(const char *tune)
{
    cJSON *a = cJSON_CreateObject();
    if (tune && tune[0]) cJSON_AddStringToObject(a, "tune", tune);
    else cJSON_AddNumberToObject(a, "seconds", 0.3);
    call("k2core_beep", a, sound_cb, "Play");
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

static void fault_load_cb(lv_event_t *e)
{
    printer_t p;
    state_get(&p);
    k2core_print_load_resume(p.eh_slot);
    if (fault_dlg) ui_modal_close(fault_dlg);
}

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
        char mon[16], clk[16];
        strftime(mon, sizeof mon, "%b %d", &tm);
        fmt_clock(clk, sizeof clk, &tm, true);
        snprintf(when, sizeof when, "%s, %s", mon, clk);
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
    // the empty-toolhead pause (9010): loading the slot and resuming is the fix, and k2core
    // clears the fault itself when the print resumes
    if (f->code == 9010 && p.eh_active && p.eh_slot[0]) {
        char t[48];
        snprintf(t, sizeof t, "Load %s and resume", p.eh_slot);
        lv_obj_t *ld = mk_btn(b, NULL, t, BTN_PRIMARY);
        lv_obj_set_size(ld, 270, 52);
        lv_obj_align(ld, LV_ALIGN_BOTTOM_RIGHT, 0, 0);
        lv_obj_add_event_cb(ld, fault_load_cb, LV_EVENT_CLICKED, NULL);
        set_enabled(ld, p.k2core_seen && !strcmp(p.pstate, "paused") && !p.op_running);
        return;
    }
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

void k2core_tick(void)
{
    moon_sweep();
    power_loss_prompt();
}
