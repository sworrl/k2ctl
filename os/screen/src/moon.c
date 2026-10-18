// Moonraker websocket client. One thread owns the socket: it connects, identifies as a
// display client, waits for Klippy, subscribes to the printer objects the screen shows,
// and folds every notify_status_update into the shared printer state. Replies to
// requests made with moon_call are matched by id and handed to the UI thread.
#include "moon.h"
#include "net.h"
#include "ui.h"
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static char host[96];
static ws_t *sock;                          // guarded by mu
static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER;
static int next_id = 1;
static moon_event_cb agent_cb;

typedef struct pend { int id; moon_cb cb; void *ud; uint32_t t, timeout; struct pend *next; } pend_t;
static pend_t *pending;                     // guarded by mu

typedef struct { moon_cb cb; void *ud; cJSON *msg; char *err; int code; } reply_t;

int moon_err_code;
uint32_t moon_agent_timeout_ms = 45000;

static void reply_ui(void *arg)
{
    reply_t *r = arg;
    const cJSON *res = r->msg ? cJSON_GetObjectItemCaseSensitive(r->msg, "result") : NULL;
    moon_err_code = r->code;
    if (r->cb) r->cb(r->ud, r->err ? NULL : res, r->err);
    cJSON_Delete(r->msg);
    free(r->err);
    free(r);
}

static void post_reply(moon_cb cb, void *ud, cJSON *msg, const char *err, int code)
{
    reply_t *r = calloc(1, sizeof *r);
    if (!r) { cJSON_Delete(msg); return; }
    r->cb = cb; r->ud = ud; r->msg = msg; r->err = str_dup(err); r->code = code;
    uiq_post(reply_ui, r);
}

// Sends a request from any thread. Without a socket the callback gets an error.
void moon_call(const char *method, cJSON *params, moon_cb cb, void *ud)
{
    cJSON *req = cJSON_CreateObject();
    cJSON_AddStringToObject(req, "jsonrpc", "2.0");
    cJSON_AddStringToObject(req, "method", method);
    if (params) cJSON_AddItemToObject(req, "params", params);
    pthread_mutex_lock(&mu);
    int id = next_id++;
    cJSON_AddNumberToObject(req, "id", id);
    char *txt = cJSON_PrintUnformatted(req);
    cJSON_Delete(req);
    int rc = -1;
    if (sock && txt) {
        pend_t *p = calloc(1, sizeof *p);
        if (p) {
            p->id = id; p->cb = cb; p->ud = ud; p->t = now_ms();
            // Moonraker waits for an agent's answer without a limit, so a call k2core never
            // answers would never come back; k2core's own calls give up after 30 s
            p->timeout = !strcmp(method, "server.extensions.request") ? moon_agent_timeout_ms : 0;
            p->next = pending;
            pending = p;
        }
        rc = ws_send_text(sock, txt, strlen(txt));
        if (rc && p) { pending = p->next; free(p); }
    }
    pthread_mutex_unlock(&mu);
    free(txt);
    if (rc) post_reply(cb, ud, NULL, "Moonraker is not connected", -1);
}

static pend_t *take_pending(int id)
{
    pthread_mutex_lock(&mu);
    pend_t **pp = &pending, *p;
    while ((p = *pp) && p->id != id) pp = &p->next;
    if (p) *pp = p->next;
    pthread_mutex_unlock(&mu);
    return p;
}

// Fails every outstanding request (used when the socket drops).
static void fail_all(const char *why)
{
    pthread_mutex_lock(&mu);
    pend_t *p = pending;
    pending = NULL;
    pthread_mutex_unlock(&mu);
    while (p) {
        pend_t *n = p->next;
        post_reply(p->cb, p->ud, NULL, why, -1);
        free(p);
        p = n;
    }
}

// Fails requests that have waited past their timeout (UI thread, k2core_tick).
void moon_sweep(void)
{
    uint32_t now = now_ms();
    pend_t *gone = NULL;
    pthread_mutex_lock(&mu);
    for (pend_t **pp = &pending; *pp;) {
        pend_t *p = *pp;
        if (p->timeout && now - p->t > p->timeout) { *pp = p->next; p->next = gone; gone = p; }
        else pp = &p->next;
    }
    pthread_mutex_unlock(&mu);
    while (gone) {
        pend_t *n = gone->next;
        char why[64];
        snprintf(why, sizeof why, "no answer in %u s", (unsigned)(gone->timeout / 1000));
        post_reply(gone->cb, gone->ud, NULL, why, MOON_TIMEOUT);
        free(gone);
        gone = n;
    }
}

// ---- applying status ----
static void set_f(float *dst, const cJSON *o, const char *k)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, k);
    if (cJSON_IsNumber(v)) *dst = (float)v->valuedouble;
}

static void apply_status(const cJSON *status)
{
    printer_t *p = state_lock();
    const cJSON *o;
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "webhooks"))) {
        const char *s = jstr(o, "state", NULL);
        if (s) copy_str(p->klippy, sizeof p->klippy, s);
        s = jstr(o, "state_message", NULL);
        if (s) copy_str(p->klippy_msg, sizeof p->klippy_msg, s);
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "extruder"))) {
        set_f(&p->ext_t, o, "temperature"); set_f(&p->ext_target, o, "target"); set_f(&p->ext_power, o, "power");
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "heater_bed"))) {
        set_f(&p->bed_t, o, "temperature"); set_f(&p->bed_target, o, "target"); set_f(&p->bed_power, o, "power");
    }
    // chamber: the K2 names seen in core-ui.md section 4
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "temperature_sensor chamber_temp")) ||
        (o = cJSON_GetObjectItemCaseSensitive(status, "temperature_fan chamber_fan"))) {
        if (cJSON_GetObjectItemCaseSensitive(o, "temperature")) { set_f(&p->chamber_t, o, "temperature"); p->has_chamber = true; }
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "print_stats"))) {
        const char *s = jstr(o, "filename", NULL);
        if (s) copy_str(p->filename, sizeof p->filename, s);
        s = jstr(o, "state", NULL);
        if (s) copy_str(p->pstate, sizeof p->pstate, s);
        s = jstr(o, "message", NULL);
        if (s) copy_str(p->pmessage, sizeof p->pmessage, s);
        set_f(&p->print_duration, o, "print_duration");
        set_f(&p->total_duration, o, "total_duration");
        set_f(&p->filament_used, o, "filament_used");
        const cJSON *info = cJSON_GetObjectItemCaseSensitive(o, "info");
        if (cJSON_IsObject(info)) {
            const cJSON *v = cJSON_GetObjectItemCaseSensitive(info, "current_layer");
            if (cJSON_IsNumber(v)) p->cur_layer = v->valueint;
            else if (cJSON_IsNull(v)) p->cur_layer = 0;
            v = cJSON_GetObjectItemCaseSensitive(info, "total_layer");
            if (cJSON_IsNumber(v)) p->total_layer = v->valueint;
            else if (cJSON_IsNull(v)) p->total_layer = 0;
        }
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "virtual_sdcard"))) {
        set_f(&p->progress, o, "progress");
        const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, "file_position");
        if (cJSON_IsNumber(v)) p->file_position = (uint32_t)v->valuedouble;
        v = cJSON_GetObjectItemCaseSensitive(o, "file_size");
        if (cJSON_IsNumber(v)) p->file_size = (uint32_t)v->valuedouble;
        // Creality's Klipper carries the file's metadata with the running print
        const cJSON *cur = cJSON_GetObjectItemCaseSensitive(o, "cur_print_data");
        const cJSON *meta = cJSON_IsObject(cur) ? cJSON_GetObjectItemCaseSensitive(cur, "metadata") : NULL;
        if (cJSON_IsObject(meta)) p->job_est_s = (float)jnum(meta, "estimated_time", 0);
        else if (cJSON_IsObject(cur)) p->job_est_s = 0;
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "display_status"))) set_f(&p->disp_progress, o, "progress");
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "motion_report"))) {
        const cJSON *lp = cJSON_GetObjectItemCaseSensitive(o, "live_position");
        if (cJSON_IsArray(lp)) {
            for (int i = 0; i < 4 && i < cJSON_GetArraySize(lp); i++) {
                const cJSON *v = cJSON_GetArrayItem(lp, i);
                if (cJSON_IsNumber(v)) p->live[i] = (float)v->valuedouble;
            }
            p->motion_seq++;
        }
        set_f(&p->live_velocity, o, "live_velocity");
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "toolhead"))) {
        const char *s = jstr(o, "homed_axes", NULL);
        if (s) copy_str(p->homed, sizeof p->homed, s);
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "gcode_move"))) {
        set_f(&p->speed_factor, o, "speed_factor");
        set_f(&p->extrude_factor, o, "extrude_factor");
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "fan"))) set_f(&p->part_fan, o, "speed");
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "filament_switch_sensor filament_sensor"))) {
        const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, "filament_detected");
        if (cJSON_IsBool(v)) p->fil_detected = cJSON_IsTrue(v);
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "box"))) {
        const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, "enable");
        if (cJSON_IsNumber(v)) p->cfs_enable = (int)v->valuedouble;
        v = cJSON_GetObjectItemCaseSensitive(o, "filament");
        if (cJSON_IsNumber(v)) p->box_filament = (int)v->valuedouble;
    }
    if ((o = cJSON_GetObjectItemCaseSensitive(status, "filament_rack"))) {
        const char *c = jstr(o, "material_type", NULL);
        if (c) {
            copy_str(p->rack_code, sizeof p->rack_code, c);
            p->rack_known = strlen(c) >= 5 && c[0] != '-';
        }
        c = jstr(o, "color_value", NULL);
        // "0ff1e1e": a leading digit then rrggbb
        if (c && strlen(c) == 7) p->rack_color = parse_hex_color(c + 1, p->rack_color);
    }
    state_unlock();
}

// ---- the socket thread ----
// The subscribe reply holds the first full status; later changes come as notifications.
static void subscribed(void *ud, const cJSON *res, const char *err)
{
    (void)ud;
    if (err) { ui_toast_fmt(true, "Subscribe: %s", err); return; }
    const cJSON *st = cJSON_GetObjectItemCaseSensitive(res, "status");
    if (cJSON_IsObject(st)) apply_status(st);
}

typedef struct { char agent[48], event[64]; cJSON *data; } agent_ev_t;

static void deliver_agent_event(void *arg)
{
    agent_ev_t *a = arg;
    if (agent_cb) agent_cb(a->agent, a->event, a->data);
    cJSON_Delete(a->data);
    free(a);
}

static void send_noreply(const char *method, cJSON *params) { moon_call(method, params, NULL, NULL); }

static void subscribe(void)
{
    cJSON *objs = cJSON_CreateObject();
    const char *all[] = { "webhooks", "print_stats", "virtual_sdcard", "display_status", "toolhead",
                          "gcode_move", "extruder", "heater_bed", "fan",
                          "temperature_sensor chamber_temp", "temperature_fan chamber_fan",
                          "filament_switch_sensor filament_sensor", "filament_rack" };
    for (size_t i = 0; i < sizeof all / sizeof all[0]; i++) cJSON_AddNullToObject(objs, all[i]);
    cJSON *mr = cJSON_AddArrayToObject(objs, "motion_report");
    cJSON_AddItemToArray(mr, cJSON_CreateString("live_position"));
    cJSON_AddItemToArray(mr, cJSON_CreateString("live_velocity"));
    // the box module's whole status is large (every bay of every unit); only the flags
    cJSON *bx = cJSON_AddArrayToObject(objs, "box");
    cJSON_AddItemToArray(bx, cJSON_CreateString("enable"));
    cJSON_AddItemToArray(bx, cJSON_CreateString("filament"));
    cJSON *params = cJSON_CreateObject();
    cJSON_AddItemToObject(params, "objects", objs);
    moon_call("printer.objects.subscribe", params, subscribed, NULL);
}

static volatile int klippy_ready;

static void handle_notify(const char *method, const cJSON *params)
{
    if (!strcmp(method, "notify_status_update")) {
        const cJSON *st = cJSON_GetArrayItem(params, 0);
        if (cJSON_IsObject(st)) apply_status(st);
    } else if (!strcmp(method, "notify_klippy_ready")) {
        klippy_ready = 1;
        printer_t *p = state_lock();
        copy_str(p->klippy, sizeof p->klippy, "ready");
        state_unlock();
        subscribe();
    } else if (!strcmp(method, "notify_klippy_shutdown") || !strcmp(method, "notify_klippy_disconnected")) {
        klippy_ready = 0;
        printer_t *p = state_lock();
        copy_str(p->klippy, sizeof p->klippy, method[14] == 's' ? "shutdown" : "disconnected");
        state_unlock();
    } else if (!strcmp(method, "notify_filelist_changed")) {
        printer_t *p = state_lock();
        p->files_seq++;
        state_unlock();
    } else if (!strcmp(method, "notify_agent_event")) {
        // params: [{"agent": name, "event": name, "data": any}] (Moonraker agent API)
        const cJSON *ev = cJSON_GetArrayItem(params, 0);
        if (agent_cb && cJSON_IsObject(ev)) {
            agent_ev_t *a = calloc(1, sizeof *a);
            if (a) {
                copy_str(a->agent, sizeof a->agent, jstr(ev, "agent", ""));
                copy_str(a->event, sizeof a->event, jstr(ev, "event", ""));
                const cJSON *d = cJSON_GetObjectItemCaseSensitive(ev, "data");
                a->data = d ? cJSON_Duplicate(d, 1) : NULL;
                uiq_post(deliver_agent_event, a);
            }
        }
    }
}

void moon_on_agent_event(moon_event_cb cb) { agent_cb = cb; }

static void handle_message(char *txt)
{
    cJSON *m = cJSON_Parse(txt);
    if (!m) return;
    const cJSON *idv = cJSON_GetObjectItemCaseSensitive(m, "id");
    const char *method = jstr(m, "method", NULL);
    if (cJSON_IsNumber(idv)) {
        pend_t *p = take_pending(idv->valueint);
        if (!p) { cJSON_Delete(m); return; }
        const cJSON *err = cJSON_GetObjectItemCaseSensitive(m, "error");
        char ebuf[256] = "";
        if (err) snprintf(ebuf, sizeof ebuf, "%s", jstr(err, "message", "request failed"));
        if (!p->cb) { cJSON_Delete(m); free(p); return; }
        post_reply(p->cb, p->ud, m, err ? ebuf : NULL, err ? (int)jnum(err, "code", 0) : 0);
        free(p);
        return;
    }
    if (method) handle_notify(method, cJSON_GetObjectItemCaseSensitive(m, "params"));
    cJSON_Delete(m);
}

// Klippy may still be starting when Moonraker answers; poll server.info until ready.
static void info_cb(void *ud, const cJSON *res, const char *err)
{
    (void)ud;
    if (err || !res) return;
    const char *ks = jstr(res, "klippy_state", "");
    printer_t *p = state_lock();
    copy_str(p->klippy, sizeof p->klippy, ks);
    state_unlock();
    if (!strcmp(ks, "ready") && !klippy_ready) {
        klippy_ready = 1;
        subscribe();
    }
}

static void *thread_main(void *u)
{
    (void)u;
    for (;;) {
        ws_t *w = ws_connect(host, "/websocket");
        if (!w) { sleep(2); continue; }
        pthread_mutex_lock(&mu);
        sock = w;
        pthread_mutex_unlock(&mu);
        klippy_ready = 0;
        printer_t *p = state_lock();
        p->moon_up = true;
        state_unlock();

        cJSON *id = cJSON_CreateObject();
        cJSON_AddStringToObject(id, "client_name", "k2screen");
        cJSON_AddStringToObject(id, "version", K2SCREEN_VERSION);
        cJSON_AddStringToObject(id, "type", "display");
        cJSON_AddStringToObject(id, "url", "https://github.com/sworrl/k2ctl");
        send_noreply("server.connection.identify", id);
        moon_call("server.info", NULL, info_cb, NULL);

        uint32_t last_info = now_ms();
        for (;;) {
            char *msg;
            size_t len;
            if (ws_recv(w, &msg, &len)) break;
            handle_message(msg);
            if (!klippy_ready && now_ms() - last_info > 2000) {
                last_info = now_ms();
                moon_call("server.info", NULL, info_cb, NULL);
            }
        }
        pthread_mutex_lock(&mu);
        sock = NULL;
        pthread_mutex_unlock(&mu);
        ws_close(w);
        p = state_lock();
        p->moon_up = false;
        copy_str(p->klippy, sizeof p->klippy, "disconnected");
        state_unlock();
        fail_all("Moonraker connection lost");
        sleep(1);
    }
    return NULL;
}

void moon_start(const char *hostport)
{
    copy_str(host, sizeof host, hostport);
    pthread_t t;
    pthread_create(&t, NULL, thread_main, NULL);
    pthread_detach(t);
}

// ---- wrappers ----
static void toast_err(void *ud, const cJSON *res, const char *err)
{
    (void)res;
    if (err) ui_toast_fmt(true, "%s: %s", ud ? (const char *)ud : "Printer", err);
}

void moon_gcode(const char *script)
{
    cJSON *p = cJSON_CreateObject();
    cJSON_AddStringToObject(p, "script", script);
    moon_call("printer.gcode.script", p, toast_err, "Gcode");
}

void moon_print_start(const char *filename)
{
    cJSON *p = cJSON_CreateObject();
    cJSON_AddStringToObject(p, "filename", filename);
    moon_call("printer.print.start", p, toast_err, "Start");
}

void moon_print_pause(void) { moon_call("printer.print.pause", NULL, toast_err, "Pause"); }
void moon_print_resume(void) { moon_call("printer.print.resume", NULL, toast_err, "Resume"); }
void moon_print_cancel(void)
{
    printer_t p;
    state_get(&p);
    if (!strcmp(p.pstate, "cancelled") || !strcmp(p.pstate, "error") || !strcmp(p.pstate, "complete"))
        moon_gcode("SDCARD_RESET_FILE");
    else
        moon_call("printer.print.cancel", NULL, toast_err, "Cancel");
}
void moon_estop(void) { moon_call("printer.emergency_stop", NULL, toast_err, "Emergency stop"); }
