// k2ctl client. Status is polled on its own thread and folded into the printer state;
// everything else runs on the worker pool and answers on the UI thread.
#include "k2ctl.h"
#include "net.h"
#include "ui.h"
#include "libs/lodepng/lodepng.h"
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static char host[96];

// ---- status polling ----
static void apply_cfs(printer_t *p, const cJSON *cfs)
{
    p->cfs_connected = jbool(cfs, "connected", false);
    copy_str(p->cfs_active, sizeof p->cfs_active, jstr(cfs, "active", ""));
    memset(p->cfs_map, 0, sizeof p->cfs_map);
    const cJSON *tmap = cJSON_GetObjectItemCaseSensitive(cfs, "tool_map");
    if (cJSON_IsObject(tmap)) {
        for (int t = 0; t < 16; t++) {
            char key[8];
            snprintf(key, sizeof key, "T%d%c", 1 + t / 4, 'A' + (t % 4));
            const char *v = jstr(tmap, key, NULL);
            if (v && v[0]) copy_str(p->cfs_map[t], sizeof p->cfs_map[t], v);
        }
    }
    const cJSON *boxes = cJSON_GetObjectItemCaseSensitive(cfs, "boxes");
    p->nbox = 0;
    const cJSON *b;
    cJSON_ArrayForEach(b, boxes) {
        if (p->nbox >= CFS_MAX_BOX) break;
        cfs_box_t *bx = &p->box[p->nbox++];
        memset(bx, 0, sizeof *bx);
        bx->id = (int)jnum(b, "id", 0);
        bx->type = (int)jnum(b, "type", 0);
        bx->state = (int)jnum(b, "state", 0);
        bx->temp = (float)jnum(b, "temp", 0);
        bx->humidity = (float)jnum(b, "humidity", 0);
        const cJSON *s;
        cJSON_ArrayForEach(s, cJSON_GetObjectItemCaseSensitive(b, "slots")) {
            if (bx->nslots >= CFS_SLOTS) break;
            cfs_slot_t *sl = &bx->slot[bx->nslots++];
            sl->id = (int)jnum(s, "id", bx->nslots - 1);
            copy_str(sl->label, sizeof sl->label, jstr(s, "label", "?"));
            copy_str(sl->type, sizeof sl->type, jstr(s, "type", ""));
            copy_str(sl->name, sizeof sl->name, jstr(s, "name", ""));
            copy_str(sl->vendor, sizeof sl->vendor, jstr(s, "vendor", ""));
            sl->color = parse_hex_color(jstr(s, "color", NULL), 0x5d7188);
            sl->percent = (int)jnum(s, "percent", -1);
            sl->state = (int)jnum(s, "state", 0);
            sl->selected = jbool(s, "selected", false);
        }
    }
}

static void apply_status(const cJSON *j)
{
    printer_t *p = state_lock();
    p->k2ctl_up = true;
    p->light = jbool(j, "light", p->light);
    const cJSON *pr = cJSON_GetObjectItemCaseSensitive(j, "printer");
    if (cJSON_IsObject(pr)) {
        const char *m = jstr(pr, "model", NULL);
        if (m && m[0]) copy_str(p->model, sizeof p->model, m);
    }
    const cJSON *fc = cJSON_GetObjectItemCaseSensitive(j, "fan_ctrl");
    if (cJSON_IsObject(fc)) {
        const cJSON *f;
        if ((f = cJSON_GetObjectItemCaseSensitive(fc, "part"))) p->fan_part = jbool(f, "on", true) ? (int)jnum(f, "pct", 0) : 0;
        if ((f = cJSON_GetObjectItemCaseSensitive(fc, "aux"))) p->fan_aux = jbool(f, "on", true) ? (int)jnum(f, "pct", 0) : 0;
        if ((f = cJSON_GetObjectItemCaseSensitive(fc, "chamber"))) p->fan_chamber = jbool(f, "on", true) ? (int)jnum(f, "pct", 0) : 0;
    }
    const cJSON *ch = cJSON_GetObjectItemCaseSensitive(j, "chamber");
    if (cJSON_IsObject(ch)) p->chamber_threshold = (float)jnum(ch, "fan_target", p->chamber_threshold);
    if (cJSON_IsObject(ch) && !p->has_chamber && jnum(ch, "temp", 0) > 0) {
        p->chamber_t = (float)jnum(ch, "temp", 0);
        p->has_chamber = true;
    }
    // k2ctl's bay report is used whenever k2ctl is up: the profile picker posts to k2ctl with
    // k2ctl's own box and slot ids. k2core's report fills in while k2ctl is down.
    const cJSON *cfs = cJSON_GetObjectItemCaseSensitive(j, "cfs");
    if (cJSON_IsObject(cfs)) {
        apply_cfs(p, cfs);
        copy_str(p->cfs_source, sizeof p->cfs_source, "k2ctl");
    }
    state_unlock();
}

static bool have_version;

static void poll_version(void)
{
    http_resp_t r;
    http_request(host, "GET", "/api/version", NULL, NULL, 0, NULL, 4096, &r);
    cJSON *j = r.status == 200 ? cJSON_Parse(r.body) : NULL;
    printer_t *p = state_lock();
    copy_str(p->k2ctl_version, sizeof p->k2ctl_version, j ? jstr(j, "version", "?") : "");
    have_version = j != NULL;
    state_unlock();
    cJSON_Delete(j);
    http_free(&r);
}

// The running job's cost so far: the ledger's newest in_progress entry for the file the
// printer is on. Two samples give the rate, which the home card uses to keep the figure
// (and the coins) moving between polls.
static void poll_job_cost(void)
{
    char file[256];
    printer_t *p = state_lock();
    copy_str(file, sizeof file, p->filename);
    bool busy = !strcmp(p->pstate, "printing") || !strcmp(p->pstate, "paused");
    state_unlock();
    if (!file[0] || !busy) return;
    http_resp_t r;
    http_request(host, "GET", "/api/jobs", NULL, NULL, 0, NULL, 4 << 20, &r);
    cJSON *j = r.status == 200 ? cJSON_Parse(r.body) : NULL;
    const cJSON *best = NULL, *job;
    cJSON_ArrayForEach(job, cJSON_GetObjectItemCaseSensitive(j, "jobs")) {
        if (strcmp(jstr(job, "status", ""), "in_progress") || strcmp(jstr(job, "file", ""), file)) continue;
        if (!best || jnum(job, "start", 0) > jnum(best, "start", 0)) best = job;
    }
    if (best) {
        double cost = jnum(best, "cost", 0);
        uint32_t now = now_ms();
        p = state_lock();
        copy_str(p->currency, sizeof p->currency, jstr(cJSON_GetObjectItemCaseSensitive(j, "settings"), "currency", "$"));
        bool same = !strcmp(p->job_cost_file, file) && p->job_cost_at;
        double dt = same ? (double)(now - p->job_cost_at) / 1000.0 : 0;
        if (same && dt > 1 && cost >= p->job_cost) p->job_cost_rate = (float)((cost - p->job_cost) / dt);
        else if (!same) p->job_cost_rate = (float)(jnum(best, "total_s", 0) > 60 ? cost / jnum(best, "total_s", 0) : 0);
        p->job_cost = (float)cost;
        p->job_cost_at = now;
        copy_str(p->job_cost_file, sizeof p->job_cost_file, file);
        state_unlock();
    }
    cJSON_Delete(j);
    http_free(&r);
}

static void *poll_main(void *u)
{
    (void)u;
    for (int n = 0;; n++) {
        if (!have_version || n % 30 == 0) poll_version();   // until known, then once a minute
        http_resp_t r;
        http_request(host, "GET", "/api/status", NULL, NULL, 0, NULL, 4 << 20, &r);
        cJSON *j = r.status == 200 ? cJSON_Parse(r.body) : NULL;
        if (j) apply_status(j);
        else {
            printer_t *p = state_lock();
            p->k2ctl_up = false;
            state_unlock();
        }
        cJSON_Delete(j);
        http_free(&r);
        if (j && n % 5 == 0) poll_job_cost();                // every 10 s while a job runs
        sleep(2);
    }
    return NULL;
}

void k2ctl_start(const char *hostport)
{
    copy_str(host, sizeof host, hostport);
    pthread_t t;
    pthread_create(&t, NULL, poll_main, NULL);
    pthread_detach(t);
}


// ---- requests on the worker pool ----
typedef struct {
    char method[8];
    char path[512];
    char *body;
    k2ctl_cb cb;
    void *ud;
    cJSON *json;
    int status;
    char err[160];
    char moon[96];
    char file[256];
} req_t;

int k2ctl_status;

static void req_done(void *arg)
{
    req_t *q = arg;
    k2ctl_status = q->status;
    if (q->cb) q->cb(q->ud, q->json, q->json ? NULL : q->err);
    cJSON_Delete(q->json);
    free(q->body);
    free(q);
}

static void run_json(req_t *q)
{
    http_resp_t r;
    int st = http_request(host, q->method, q->path, "application/json", q->body,
                          q->body ? strlen(q->body) : 0, NULL, 32 << 20, &r);
    q->status = st;
    if (st == 200) {
        q->json = cJSON_Parse(r.body);
        if (!q->json) copy_str(q->err, sizeof q->err, "k2ctl sent bad JSON");
    } else if (st < 0) {
        copy_str(q->err, sizeof q->err, "k2ctl is not reachable");
    } else {
        // k2ctl errors are {"error": "..."}
        cJSON *e = cJSON_Parse(r.body ? r.body : "");
        snprintf(q->err, sizeof q->err, "k2ctl: %s", e ? jstr(e, "error", "request failed") : "request failed");
        cJSON_Delete(e);
    }
    http_free(&r);
}

static void job_json(void *arg)
{
    req_t *q = arg;
    run_json(q);
    uiq_post(req_done, q);
}

static req_t *new_req(const char *method, const char *path, char *body, k2ctl_cb cb, void *ud)
{
    req_t *q = calloc(1, sizeof *q);
    if (!q) { free(body); return NULL; }
    copy_str(q->method, sizeof q->method, method);
    copy_str(q->path, sizeof q->path, path);
    q->body = body;
    q->cb = cb;
    q->ud = ud;
    return q;
}

void k2ctl_request(const char *method, const char *path, const char *body, k2ctl_cb cb, void *ud)
{
    req_t *q = new_req(method, path, body ? str_dup(body) : NULL, cb, ud);
    if (q) work_submit(job_json, q);
}

void k2ctl_jobs(k2ctl_cb cb, void *ud)
{
    req_t *q = new_req("GET", "/api/jobs", NULL, cb, ud);
    if (q) work_submit(job_json, q);
}

static void fire_toast(void *ud, cJSON *json, const char *err)
{
    (void)json;
    if (err) ui_toast_fmt(true, "%s: %s", (const char *)ud, err);
}

void k2ctl_set_fan(const char *which, int pct)
{
    char *b = malloc(64);
    if (!b) return;
    snprintf(b, 64, "{\"%s\":%d}", which, pct);
    req_t *q = new_req("POST", "/api/fans", b, fire_toast, "Fan");
    if (q) work_submit(job_json, q);
}

void k2ctl_set_light(bool on)
{
    req_t *q = new_req("POST", "/api/light", str_dup(on ? "{\"on\":true}" : "{\"on\":false}"), fire_toast, "Light");
    if (q) work_submit(job_json, q);
}

// Same byte ranges k2ctl's own ledger reads: thumbnails and header in the first few
// hundred kB, the slicer's settings block in the last 80 kB.
#define EST_HEAD (300 * 1024)
#define EST_TAIL (96 * 1024)

static void job_estimate(void *arg)
{
    req_t *q = arg;
    char esc[600], path[700];
    url_path_escape(esc, sizeof esc, q->file);
    snprintf(path, sizeof path, "/server/files/gcodes/%s", esc);
    http_resp_t head, tail;
    char rng[48];
    snprintf(rng, sizeof rng, "bytes=0-%d", EST_HEAD - 1);
    http_request(q->moon, "GET", path, NULL, NULL, 0, rng, EST_HEAD, &head);
    snprintf(rng, sizeof rng, "bytes=-%d", EST_TAIL);
    http_request(q->moon, "GET", path, NULL, NULL, 0, rng, EST_TAIL, &tail);
    if (head.status / 100 != 2) {
        snprintf(q->err, sizeof q->err, "could not read the file from Moonraker (%d)", head.status);
    } else {
        cJSON *o = cJSON_CreateObject();
        cJSON_AddStringToObject(o, "name", q->file);
        cJSON_AddStringToObject(o, "head", head.body);
        cJSON_AddStringToObject(o, "tail", tail.status / 100 == 2 ? tail.body : "");
        q->body = cJSON_PrintUnformatted(o);
        cJSON_Delete(o);
        copy_str(q->method, sizeof q->method, "POST");
        copy_str(q->path, sizeof q->path, "/api/costs/estimate");
        run_json(q);
    }
    http_free(&head);
    http_free(&tail);
    uiq_post(req_done, q);
}

void k2ctl_estimate(const char *moon_hostport, const char *file, k2ctl_cb cb, void *ud)
{
    req_t *q = new_req("POST", "", NULL, cb, ud);
    if (!q) return;
    copy_str(q->moon, sizeof q->moon, moon_hostport);
    copy_str(q->file, sizeof q->file, file);
    work_submit(job_estimate, q);
}

// ---- images ----
void img_free(lv_image_dsc_t *d)
{
    if (!d) return;
    free((void *)d->data);
    free(d);
}

// Decodes a PNG and box-filters it down to fit w x h. Output is LVGL ARGB8888
// (B, G, R, A bytes in memory).
lv_image_dsc_t *png_to_dsc(const unsigned char *png, size_t len, int w, int h)
{
    // LVGL's bundled lodepng hands back an lv_draw_buf_t (RGBA bytes in ->data), not a
    // plain malloc'd buffer
    lv_draw_buf_t *db = NULL;
    unsigned sw, sh;
    if (lodepng_decode32((unsigned char **)&db, &sw, &sh, png, len) || !db || !sw || !sh) {
        if (db) lv_draw_buf_destroy(db);
        return NULL;
    }
    const unsigned char *rgba = db->data;
    size_t sstride = db->header.stride ? db->header.stride : sw * 4;
    double k = (double)w / sw < (double)h / sh ? (double)w / sw : (double)h / sh;
    if (k > 1) k = 1;
    int dw = (int)(sw * k + 0.5), dh = (int)(sh * k + 0.5);
    if (dw < 1) dw = 1;
    if (dh < 1) dh = 1;
    uint8_t *out = malloc((size_t)dw * dh * 4);
    lv_image_dsc_t *d = calloc(1, sizeof *d);
    if (!out || !d) { free(out); free(d); lv_draw_buf_destroy(db); return NULL; }
    for (int y = 0; y < dh; y++) {
        unsigned y0 = (unsigned)(y / k), y1 = (unsigned)((y + 1) / k);
        if (y1 <= y0) y1 = y0 + 1;
        if (y1 > sh) y1 = sh;
        for (int x = 0; x < dw; x++) {
            unsigned x0 = (unsigned)(x / k), x1 = (unsigned)((x + 1) / k);
            if (x1 <= x0) x1 = x0 + 1;
            if (x1 > sw) x1 = sw;
            unsigned r = 0, g = 0, b = 0, a = 0, n = 0;
            for (unsigned yy = y0; yy < y1; yy++)
                for (unsigned xx = x0; xx < x1; xx++) {
                    const unsigned char *s = rgba + (size_t)yy * sstride + (size_t)xx * 4;
                    // premultiply while averaging so transparent pixels don't bleed
                    r += s[0] * s[3]; g += s[1] * s[3]; b += s[2] * s[3]; a += s[3]; n++;
                }
            uint8_t *o = out + ((size_t)y * dw + x) * 4;
            if (a) { o[0] = (uint8_t)(b / a); o[1] = (uint8_t)(g / a); o[2] = (uint8_t)(r / a); }
            else o[0] = o[1] = o[2] = 0;
            o[3] = (uint8_t)(a / n);
        }
    }
    lv_draw_buf_destroy(db);
    d->header.magic = LV_IMAGE_HEADER_MAGIC;
    d->header.cf = LV_COLOR_FORMAT_ARGB8888;
    d->header.w = (uint32_t)dw;
    d->header.h = (uint32_t)dh;
    d->header.stride = (uint32_t)dw * 4;
    d->data_size = (uint32_t)dw * dh * 4;
    d->data = out;
    return d;
}

typedef struct {
    char host[96];
    char path[700];
    int w, h;
    img_cb cb;
    void *ud;
    lv_image_dsc_t *img;
} imgreq_t;

static void img_done(void *arg)
{
    imgreq_t *q = arg;
    if (q->cb) q->cb(q->ud, q->img);
    else img_free(q->img);
    free(q);
}

static void job_png(void *arg)
{
    imgreq_t *q = arg;
    http_resp_t r;
    if (http_request(q->host, "GET", q->path, NULL, NULL, 0, NULL, 4 << 20, &r) == 200 && r.len > 8)
        q->img = png_to_dsc((const unsigned char *)r.body, r.len, q->w, q->h);
    http_free(&r);
    uiq_post(img_done, q);
}

void fetch_png(const char *hostport, const char *path, int w, int h, img_cb cb, void *ud)
{
    imgreq_t *q = calloc(1, sizeof *q);
    if (!q) return;
    copy_str(q->host, sizeof q->host, hostport);
    copy_str(q->path, sizeof q->path, path);
    q->w = w; q->h = h; q->cb = cb; q->ud = ud;
    work_submit(job_png, q);
}
