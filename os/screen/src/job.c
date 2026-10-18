// The running job's progress and time left.
//
// Bytes of the file read (virtual_sdcard.progress) make a poor clock: the first layers of a
// solid part are slow and dense, and the file's start gcode on the K2 heats the bed and then
// waits five minutes before the first move, so an estimate of "elapsed / bytes done" starts
// at many hours and falls by minutes every second. The slicer knows better: Creality Print,
// Orca and Prusa write M73 P<percent> as the print goes (time based, Klipper shows it as
// display_status.progress while printing) and the total estimate in the file. The time
// left shown here is the slicer's estimate scaled by its own progress, blended towards the
// print's actual pace as it gets further along:
//
//     left = (1 - p) * ((1 - p) * estimate + elapsed)
//
// which is the slicer's number at the start and the measured pace near the end.
#include "app.h"
#include "ui.h"
#include "moon.h"
#include "gcodehead.h"
#include "net.h"
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static char tracked[256];       // the file the lookup below is for
static double looked_up;        // estimate found for it, seconds; 0 none (yet)
static int gen;                 // bumps per file so late answers are dropped
// The blend is taken when the progress changes (M73 comes every layer or so) and counts
// down with elapsed time in between; computed every second it would creep up by (1 - p)
// a second while the slicer's progress stood still.
static double cd_prog = -1, cd_elapsed, cd_left;

double job_blend(double progress, double elapsed, double estimate)
{
    if (progress < 0) progress = 0;
    if (progress > 1) progress = 1;
    if (estimate > 0) {
        if (progress < 0.01) return estimate;
        return (1 - progress) * ((1 - progress) * estimate + elapsed);
    }
    // no slicer estimate: the print's own pace once it has a percent to go on
    if (progress > 0.01 && elapsed > 60) return elapsed / progress - elapsed;
    return -1;
}

float job_progress(const printer_t *p)
{
    if (!strcmp(p->pstate, "complete")) return 1;
    // Creality Print's M73 is used only while it agrees with the file position within 20
    // points: on 2026-10-17 it said 45 % at 93 % of the file, 20 minutes from the end
    if (p->disp_progress > 0 && (p->progress <= 0 || fabsf(p->disp_progress - p->progress) <= 0.2f)) return p->disp_progress;
    return p->progress;
}

double job_time_left(const printer_t *p)
{
    if (!ui_busy(p)) return -1;
    double est = p->job_est_s > 0 ? p->job_est_s : looked_up;
    if (est > 0 && strcmp(tracked, p->filename)) est = p->job_est_s;   // lookup is for another file
    double prog = job_progress(p), elapsed = p->print_duration;
    if (prog != cd_prog || elapsed < cd_elapsed || cd_left < 0) {
        cd_prog = prog;
        cd_elapsed = elapsed;
        cd_left = job_blend(prog, elapsed, est);
    }
    if (cd_left < 0) return -1;
    double left = cd_left - (elapsed - cd_elapsed);
    return left > 0 ? left : 0;
}

// ---- finding the estimate when Klipper does not carry it ----
typedef struct { int gen; char path[256]; ghead_t h; } head_t;

static void head_done(void *arg)
{
    head_t *q = arg;
    if (q->gen == gen && q->h.est_s > 0) looked_up = q->h.est_s;
    ghead_free(&q->h);
    free(q);
}

// Slicers put the time estimate near the thumbnails at the top (Prusa, Orca) or just before
// the config block at the end (Creality Print 7); read both ends like the Files page does.
static void head_job(void *arg)
{
    head_t *q = arg;
    char esc[600], path[700];
    url_path_escape(esc, sizeof esc, q->path);
    snprintf(path, sizeof path, "/server/files/gcodes/%s", esc);
    http_resp_t r;
    if (http_request(g_set.moonraker, "GET", path, NULL, NULL, 0, "bytes=0-262143", 262144, &r) / 100 == 2)
        ghead_parse(r.body, r.len, &q->h);
    http_free(&r);
    if (q->h.est_s <= 0) {
        if (http_request(g_set.moonraker, "GET", path, NULL, NULL, 0, "bytes=-65536", 65536, &r) / 100 == 2)
            ghead_parse(r.body, r.len, &q->h);
        http_free(&r);
    }
    uiq_post(head_done, q);
}

static void meta_cb(void *ud, const cJSON *res, const char *err)
{
    (void)err;
    if ((int)(intptr_t)ud != gen) return;
    double est = res ? jnum(res, "estimated_time", 0) : 0;
    if (est > 0) { looked_up = est; return; }
    head_t *q = calloc(1, sizeof *q);        // Moonraker has nothing for this file
    if (!q) return;
    q->gen = gen;
    copy_str(q->path, sizeof q->path, tracked);
    work_submit(head_job, q);
}

void job_track(const printer_t *p)
{
    if (!p->filename[0] || !strcmp(tracked, p->filename)) return;
    copy_str(tracked, sizeof tracked, p->filename);
    looked_up = 0;
    cd_prog = -1;
    gen++;
    if (p->job_est_s > 0) return;            // Klipper already told us
    cJSON *params = cJSON_CreateObject();
    cJSON_AddStringToObject(params, "filename", p->filename);
    moon_call("server.files.metadata", params, meta_cb, (void *)(intptr_t)gen);
}
