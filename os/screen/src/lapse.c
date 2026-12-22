// Timelapse so far. k2cam keeps one keyframe per layer of the running print and serves them
// (os/media/README.md, "Timelapse"):
//   GET /timelapse/frames               {"active", "name", "frames", "missed", ...}
//   GET /timelapse/frame/<n>.jpg?w=W    frame n (0-based) as JPEG, scaled to W wide
// A fetch thread (nice 10) asks for the count every few seconds while a job runs and pulls
// each new frame once, as JPEG, at most one every 700 ms. When k2cam's unique run `name`
// changes (including re-prints of the same filename) or the count drops, kept frames are
// dropped immediately. On prints with more than MAX_FRAMES layers, stored frames are
// decimated in-place (every 2nd frame kept, stride doubled) so playback always spans from
// layer 0 right up to the latest captured layer without exceeding RAM bounds.
#include "lapse.h"
#include "camera.h"
#include "net.h"
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#ifdef __linux__
#include <sys/resource.h>
#include <sys/syscall.h>
#endif

#define MAX_FRAMES 400
#define FRAME_MS 166           // playback: 6 fps
#define HOLD_MS 1500           // on the newest frame before the loop restarts
#define POLL_MS 4000           // how often the count is asked for
#define FETCH_GAP_MS 700       // between frame fetches

static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t cv = PTHREAD_COND_INITIALIZER;
static bool started, active, job_on;
static int want_w, want_h;
static char job_file[256];     // Moonraker's file name for the print
static char remote_name[128];  // k2cam's unique timestamped run name
static struct { uint8_t *jpg; size_t len; int idx; } frames[MAX_FRAMES];
static int nframes;            // kept here (<= MAX_FRAMES)
static int remote;             // k2cam's total captured frames
static int stride = 1;         // sampling stride into remote frame indices
static int fetch_w;            // width the kept JPEGs were asked at
static uint32_t *front;        // decoded playback frame, want_w x want_h
static int fw, fh, shown;      // front size and the frame slot index it holds
static bool fresh;
static char status[96] = "no timelapse yet";
static int gen;                // bumps on new job start or file change

static void set_status(const char *s)
{
    pthread_mutex_lock(&mu);
    copy_str(status, sizeof status, s);
    pthread_mutex_unlock(&mu);
}

static void drop_frames_locked(void)
{
    for (int i = 0; i < nframes; i++) free(frames[i].jpg);
    nframes = 0;
    remote = 0;
    stride = 1;
    shown = -1;
    fetch_w = 0;
    fresh = false;
}

// Keep every even-indexed entry and double stride so long prints (> MAX_FRAMES layers)
// stay bounded in memory while continuing to follow the newest layer.
static void decimate_locked(void)
{
    int keep = 0;
    for (int i = 0; i < nframes; i++) {
        if ((i & 1) == 0) {
            frames[keep++] = frames[i];
        } else {
            free(frames[i].jpg);
        }
    }
    nframes = keep;
    stride *= 2;
    if (shown >= 0) shown /= 2;
}

// the count and name k2cam reports; -1 when it does not answer, -2 if 404
static int ask_count(char *name, size_t nn)
{
    http_resp_t r;
    int s = http_request(g_set.camera, "GET", "/timelapse/frames", NULL, NULL, 0, NULL, 4096, &r);
    int n = -1;
    if (s == 200 && r.body) {
        cJSON *j = cJSON_Parse(r.body);
        if (j) {
            n = (int)jnum(j, "frames", 0);
            copy_str(name, nn, jstr(j, "name", ""));
            cJSON_Delete(j);
        }
    } else if (s == 404) {
        n = -2;                                    // an older k2cam without the endpoint
    }
    http_free(&r);
    return n;
}

static bool fetch_frame(int remote_idx, int w)
{
    char path[96];
    snprintf(path, sizeof path, "/timelapse/frame/%d.jpg?w=%d", remote_idx, w);
    http_resp_t r;
    int s = http_request(g_set.camera, "GET", path, NULL, NULL, 0, NULL, 512 << 10, &r);
    bool ok = false;
    if (s == 200 && r.len > 100) {
        uint8_t *copy = malloc(r.len);
        if (copy) {
            memcpy(copy, r.body, r.len);
            pthread_mutex_lock(&mu);
            if (nframes == MAX_FRAMES) decimate_locked();
            if (nframes == 0 || remote_idx > frames[nframes - 1].idx) {
                frames[nframes].jpg = copy;
                frames[nframes].len = r.len;
                frames[nframes].idx = remote_idx;
                nframes++;
                ok = true;
            } else {
                free(copy);
            }
            pthread_mutex_unlock(&mu);
        }
    }
    http_free(&r);
    return ok;
}

static void decode_into_front(int i)
{
    // the JPEG is copied under the lock: a job change frees the list while this decodes
    pthread_mutex_lock(&mu);
    if (i < 0 || i >= nframes || !front) { pthread_mutex_unlock(&mu); return; }
    size_t len = frames[i].len;
    uint8_t *jpg = malloc(len);
    if (jpg) memcpy(jpg, frames[i].jpg, len);
    int w = fw, h = fh;
    pthread_mutex_unlock(&mu);
    if (!jpg) return;
    int sw, sh;
    uint8_t *rgb = jpeg_decode(jpg, len, &sw, &sh);
    free(jpg);
    if (!rgb) return;
    uint32_t *tmp = malloc((size_t)w * h * 4);
    if (tmp) {
        fit_bgr(rgb, sw, sh, tmp, w, h, 0xff03050au);
        pthread_mutex_lock(&mu);
        if (front && fw == w && fh == h) { memcpy(front, tmp, (size_t)w * h * 4); shown = i; fresh = true; }
        pthread_mutex_unlock(&mu);
        free(tmp);
    }
    free(rgb);
}

static void *lapse_main(void *u)
{
    (void)u;
#ifdef __linux__
    setpriority(PRIO_PROCESS, (id_t)syscall(SYS_gettid), 10);
#endif
    uint32_t last_poll = 0, last_fetch = 0, next_step = 0;
    int play = 0, my_gen = -1;
    for (;;) {
        pthread_mutex_lock(&mu);
        while (!active && !job_on) pthread_cond_wait(&cv, &mu);
        bool on = active, job = job_on;
        int w = want_w, h = want_h, g = gen;
        if (g != my_gen) {
            my_gen = g;
            drop_frames_locked();
            remote_name[0] = 0;
            play = 0;
            last_poll = 0;
        }
        if (on && (w != fw || h != fh)) {
            free(front);
            front = calloc((size_t)w * h, 4);
            fw = w; fh = h; shown = -1;
        }
        int have = nframes, rem = remote, cur_stride = stride;
        int last_idx = have > 0 ? frames[have - 1].idx : -1;
        pthread_mutex_unlock(&mu);

        uint32_t now = now_ms();
        if ((job || on) && (last_poll == 0 || now - last_poll > POLL_MS)) {
            last_poll = now;
            char name[128] = "";
            int n = ask_count(name, sizeof name);
            char msg[96];
            if (n == -2) set_status("Timelapse: k2cam has no frame feed (update k2cam)");
            else if (n < 0) set_status("Timelapse: k2cam not reachable");
            else {
                pthread_mutex_lock(&mu);
                bool new_run = (name[0] && remote_name[0] && strcmp(name, remote_name) != 0) ||
                               (n < remote);
                if (new_run) {
                    drop_frames_locked();
                    play = 0;
                    have = 0;
                    cur_stride = 1;
                    last_idx = -1;
                }
                if (name[0]) copy_str(remote_name, sizeof remote_name, name);
                remote = n;
                rem = n;
                pthread_mutex_unlock(&mu);
                if (n == 0) snprintf(msg, sizeof msg, "Timelapse: no frames yet (one per layer)");
                else snprintf(msg, sizeof msg, "Timelapse: %d layer%s so far", n, n == 1 ? "" : "s");
                set_status(msg);
            }
        }
        // Always advance toward the newest remote frame index, decimating in-place at MAX_FRAMES.
        if (rem > 0 && last_idx < rem - 1 && now - last_fetch > FETCH_GAP_MS) {
            last_fetch = now;
            int next_idx = have == 0 ? 0 : last_idx + cur_stride;
            if (next_idx >= rem) next_idx = rem - 1;
            int fwidth = w > 0 ? w : 480;
            if (have == 0) fetch_w = fwidth;
            fetch_frame(next_idx, fetch_w);
            pthread_mutex_lock(&mu);
            have = nframes;
            pthread_mutex_unlock(&mu);
        }
        // playback while the view is on screen
        if (on && have > 0 && now >= next_step) {
            if (play >= have) play = have - 1;
            decode_into_front(play);
            if (play == have - 1) { next_step = now + HOLD_MS; play = 0; }
            else { next_step = now + FRAME_MS; play++; }
        }
        usleep(40 * 1000);
    }
    return NULL;
}

static void start_thread_locked(void)
{
    if (started) return;
    started = true;
    pthread_t t;
    pthread_create(&t, NULL, lapse_main, NULL);
    pthread_detach(t);
}

void lapse_poll(const printer_t *p)
{
    bool on = p->filename[0] && (!strcmp(p->pstate, "printing") || !strcmp(p->pstate, "paused"));
    pthread_mutex_lock(&mu);
    // Reset on filename change OR on a new print starting with the exact same filename.
    if ((on && !job_on) || (on && strcmp(job_file, p->filename))) {
        copy_str(job_file, sizeof job_file, p->filename);
        gen++;
    }
    if (!on && !p->filename[0] && job_file[0]) { job_file[0] = 0; }
    if (on != job_on) { job_on = on; if (on) start_thread_locked(); pthread_cond_signal(&cv); }
    pthread_mutex_unlock(&mu);
}

void lapse_set_active(bool on, int w, int h)
{
    pthread_mutex_lock(&mu);
    active = on;
    want_w = w;
    want_h = h;
    if (on) start_thread_locked();
    pthread_cond_signal(&cv);
    pthread_mutex_unlock(&mu);
}

bool lapse_take(uint32_t *dst, int w, int h)
{
    bool got = false;
    pthread_mutex_lock(&mu);
    if (fresh && front && fw == w && fh == h) {
        memcpy(dst, front, (size_t)w * h * 4);
        fresh = false;
        got = true;
    }
    pthread_mutex_unlock(&mu);
    return got;
}

int lapse_frames(void)
{
    pthread_mutex_lock(&mu);
    int n = nframes;
    pthread_mutex_unlock(&mu);
    return n;
}

void lapse_status(char *out, size_t n)
{
    pthread_mutex_lock(&mu);
    if (nframes > 0 && shown >= 0)
        snprintf(out, n, "%s   frame %d / %d", status, frames[shown].idx + 1, remote > 0 ? remote : nframes);
    else
        snprintf(out, n, "%s", status);
    pthread_mutex_unlock(&mu);
}
