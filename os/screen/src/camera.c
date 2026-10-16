// Camera feed for the model area, from k2cam's screen feed (os/media/README.md, "Screen feed"):
//   GET /screen/stream?w=W&h=H&fps=F&mode=key|smooth  frames, each a 16-byte little-endian
//       header ("K2SF", u16 width, u16 height, u32 payload length, u32 sequence) then
//       width*height*4 BGRA bytes
//   GET /screen/frame?w=W&h=H                          exactly W*H*4 BGRA bytes
// Mode key (default) is one keyframe a second, about 11 % of a core in k2cam; smooth decodes
// every frame under k2cam's CPU cap. Falls back to /snapshot.jpg once a second (decoded here
// with TJpgDec) if the feed isn't there. The fetch thread runs at nice 10 and only while the
// camera view is on screen.
#include "camera.h"
#include "net.h"
#include "libs/tjpgd/tjpgd.h"
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <math.h>
#ifdef __linux__
#include <sys/resource.h>
#include <sys/syscall.h>
#endif

static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t cv = PTHREAD_COND_INITIALIZER;
static bool active, started, fresh;
static int want_w, want_h;
static uint32_t *buf[3];               // [0] being filled, [1] newest complete frame
static int bw, bh;
static char status[96] = "camera off";
static uint32_t frame_times[16];
static int nft;

static void publish(void)
{
    pthread_mutex_lock(&mu);
    uint32_t *t = buf[0]; buf[0] = buf[1]; buf[1] = t;
    fresh = true;
    frame_times[nft++ & 15] = now_ms();
    pthread_mutex_unlock(&mu);
}

static void set_status(const char *s)
{
    pthread_mutex_lock(&mu);
    copy_str(status, sizeof status, s);
    pthread_mutex_unlock(&mu);
}

static int restart_gen, run_gen;

void cam_restart(void)
{
    pthread_mutex_lock(&mu);
    restart_gen++;
    pthread_mutex_unlock(&mu);
}

static bool still_wanted(int w, int h)
{
    pthread_mutex_lock(&mu);
    bool ok = active && w == want_w && h == want_h && run_gen == restart_gen;
    pthread_mutex_unlock(&mu);
    return ok;
}

// ---- K2SF stream ----
typedef struct {
    int w, h;
    uint8_t hdr[16];
    size_t hfill;          // header bytes collected
    size_t fill;           // payload bytes collected
    bool in_frame;
    uint32_t seq, skipped, bad;
    bool have_seq;
} stream_t;

static uint32_t le16(const uint8_t *p) { return (uint32_t)p[0] | (uint32_t)p[1] << 8; }
static uint32_t le32(const uint8_t *p) { return (uint32_t)p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 | (uint32_t)p[3] << 24; }

static int stream_sink(void *u, const char *b, size_t n)
{
    stream_t *s = u;
    size_t frame = (size_t)s->w * s->h * 4;
    while (n) {
        if (!s->in_frame) {
            // collect the 16-byte header; on a mismatch slide forward one byte until "K2SF"
            size_t k = 16 - s->hfill;
            if (k > n) k = n;
            memcpy(s->hdr + s->hfill, b, k);
            s->hfill += k; b += k; n -= k;
            if (s->hfill < 16) break;
            bool ok = !memcmp(s->hdr, "K2SF", 4) && le16(s->hdr + 4) == (uint32_t)s->w &&
                      le16(s->hdr + 6) == (uint32_t)s->h && le32(s->hdr + 8) == frame;
            if (!ok) {
                s->bad++;
                memmove(s->hdr, s->hdr + 1, 15);
                s->hfill = 15;
                if (s->bad > 64u * 1024 * 1024) return 1;   // nothing sane in 64 MB: reconnect
                continue;
            }
            uint32_t seq = le32(s->hdr + 12);
            if (s->have_seq && seq > s->seq + 1) s->skipped += seq - s->seq - 1;
            s->seq = seq;
            s->have_seq = true;
            s->in_frame = true;
            s->fill = 0;
            s->hfill = 0;
        }
        size_t k = frame - s->fill;
        if (k > n) k = n;
        memcpy((uint8_t *)buf[0] + s->fill, b, k);
        s->fill += k; b += k; n -= k;
        if (s->fill == frame) {
            for (size_t i = 0; i < frame / 4; i++) buf[0][i] |= 0xff000000u;
            publish();
            s->in_frame = false;
        }
    }
    return !still_wanted(s->w, s->h);
}

// ---- JPEG snapshot ----
typedef struct { const uint8_t *d; size_t len, pos; uint8_t *rgb; int w, h; } jpg_t;

static size_t jin(JDEC *jd, uint8_t *b, size_t n)
{
    jpg_t *j = jd->device;
    if (n > j->len - j->pos) n = j->len - j->pos;
    if (b) memcpy(b, j->d + j->pos, n);
    j->pos += n;
    return n;
}

static int jout(JDEC *jd, void *bitmap, JRECT *r)
{
    jpg_t *j = jd->device;
    const uint8_t *s = bitmap;    // LVGL's TJpgDec writes B, G, R
    for (int y = r->top; y <= r->bottom; y++)
        for (int x = r->left; x <= r->right; x++, s += 3) {
            uint8_t *o = j->rgb + ((size_t)y * j->w + x) * 3;
            o[0] = s[0]; o[1] = s[1]; o[2] = s[2];
        }
    return 1;
}

// Decodes a JPEG to B, G, R bytes. *w and *h get its size. Caller frees.
uint8_t *jpeg_decode(const uint8_t *data, size_t len, int *w, int *h)
{
    uint8_t *pool = malloc(32768);
    if (!pool) return NULL;
    JDEC jd;
    jpg_t j = { data, len, 0, NULL, 0, 0 };
    uint8_t *out = NULL;
    if (jd_prepare(&jd, jin, pool, 32768, &j) == JDR_OK) {
        j.w = jd.width; j.h = jd.height;
        j.rgb = malloc((size_t)j.w * j.h * 3);
        if (j.rgb && jd_decomp(&jd, jout, 0) == JDR_OK) { out = j.rgb; *w = j.w; *h = j.h; }
        else free(j.rgb);
    }
    free(pool);
    return out;
}

// Scales B,G,R pixels to fit w x h (letterboxed, nearest) into dst (XRGB8888).
static void fit_bgr(const uint8_t *rgb, int sw, int sh, uint32_t *dst, int w, int h, uint32_t bg)
{
    float k = fminf((float)w / sw, (float)h / sh);
    int dw = (int)(sw * k), dh = (int)(sh * k), ox = (w - dw) / 2, oy = (h - dh) / 2;
    for (int i = 0; i < w * h; i++) dst[i] = bg;
    for (int y = 0; y < dh; y++) {
        const uint8_t *row = rgb + (size_t)((int)(y / k)) * sw * 3;
        uint32_t *o = dst + (size_t)(y + oy) * w + ox;
        for (int x = 0; x < dw; x++) {
            const uint8_t *p = row + (size_t)((int)(x / k)) * 3;
            o[x] = 0xff000000u | (uint32_t)p[2] << 16 | (uint32_t)p[1] << 8 | p[0];
        }
    }
}

static bool jpeg_to(const uint8_t *data, size_t len, uint32_t *dst, int w, int h)
{
    int sw, sh;
    uint8_t *rgb = jpeg_decode(data, len, &sw, &sh);
    if (!rgb) return false;
    fit_bgr(rgb, sw, sh, dst, w, h, 0xff03050au);
    free(rgb);
    return true;
}

// JPEG thumbnail as an LVGL image no bigger than w x h (keeps aspect).
lv_image_dsc_t *jpg_to_dsc(const uint8_t *data, size_t len, int w, int h)
{
    int sw, sh;
    uint8_t *rgb = jpeg_decode(data, len, &sw, &sh);
    if (!rgb) return NULL;
    float k = fminf(fminf((float)w / sw, (float)h / sh), 1.0f);
    int dw = (int)(sw * k) > 0 ? (int)(sw * k) : 1, dh = (int)(sh * k) > 0 ? (int)(sh * k) : 1;
    uint32_t *px = malloc((size_t)dw * dh * 4);
    lv_image_dsc_t *d = calloc(1, sizeof *d);
    if (!px || !d) { free(px); free(d); free(rgb); return NULL; }
    fit_bgr(rgb, sw, sh, px, dw, dh, 0);
    free(rgb);
    d->header.magic = LV_IMAGE_HEADER_MAGIC;
    d->header.cf = LV_COLOR_FORMAT_XRGB8888;
    d->header.w = (uint32_t)dw;
    d->header.h = (uint32_t)dh;
    d->header.stride = (uint32_t)dw * 4;
    d->data_size = (uint32_t)dw * dh * 4;
    d->data = (const uint8_t *)px;
    return d;
}

static void *cam_main(void *u)
{
    (void)u;
#ifdef __linux__
    setpriority(PRIO_PROCESS, (id_t)syscall(SYS_gettid), 10);
#endif
    for (;;) {
        pthread_mutex_lock(&mu);
        while (!active) pthread_cond_wait(&cv, &mu);
        int w = want_w, h = want_h;
        run_gen = restart_gen;
        if (w != bw || h != bh) {
            for (int i = 0; i < 3; i++) { free(buf[i]); buf[i] = calloc((size_t)w * h, 4); }
            bw = w; bh = h;
            fresh = false;
        }
        pthread_mutex_unlock(&mu);

        bool smooth = !strcmp(g_set.cam_mode, "smooth");
        char path[128], msg[96];
        snprintf(path, sizeof path, "/screen/stream?w=%d&h=%d&fps=15&mode=%s", w, h, smooth ? "smooth" : "key");
        stream_t st = { 0 };
        st.w = w;
        st.h = h;
        snprintf(msg, sizeof msg, "camera: %s mode", smooth ? "smooth" : "key frame");
        set_status(msg);
        int rc = http_stream(g_set.camera, path, stream_sink, &st, NULL);
        if (!still_wanted(w, h)) continue;
        if (rc == 200) continue;                     // stream ended, reconnect

        // single frames: once a second (key frames only change that often), 15 fps in smooth
        snprintf(path, sizeof path, "/screen/frame?w=%d&h=%d", w, h);
        uint32_t period = smooth ? 66 : 1000;
        bool frames_ok = false;
        while (still_wanted(w, h)) {
            uint32_t t0 = now_ms();
            http_resp_t r;
            int s = http_request(g_set.camera, "GET", path, NULL, NULL, 0, NULL, (size_t)w * h * 4, &r);
            if (s == 200 && r.len == (size_t)w * h * 4) {
                memcpy(buf[0], r.body, r.len);
                for (int i = 0; i < w * h; i++) buf[0][i] |= 0xff000000u;
                publish();
                frames_ok = true;
                set_status("camera: polling frames");
            }
            http_free(&r);
            if (s != 200) break;
            uint32_t dt = now_ms() - t0;
            if (dt < period) usleep((period - dt) * 1000);
        }
        if (frames_ok || !still_wanted(w, h)) continue;

        // snapshot fallback, once a second
        bool any = false;
        while (still_wanted(w, h)) {
            http_resp_t r;
            int s = http_request(g_set.camera, "GET", "/snapshot.jpg", NULL, NULL, 0, NULL, 4 << 20, &r);
            if (s == 200 && r.len > 100 && jpeg_to((const uint8_t *)r.body, r.len, buf[0], w, h)) {
                publish();
                any = true;
                set_status("camera: snapshot every 1 s (no screen feed)");
            } else if (!any) {
                set_status(s < 0 ? "camera: k2cam not reachable" : "camera: no picture from k2cam");
            }
            http_free(&r);
            sleep(1);
            if (!any && s != 200) { sleep(4); break; }   // try the feed again in a bit
        }
    }
    return NULL;
}

void cam_set_active(bool on, int w, int h)
{
    pthread_mutex_lock(&mu);
    active = on;
    want_w = w;
    want_h = h;
    if (on && !started) {
        started = true;
        pthread_t t;
        pthread_create(&t, NULL, cam_main, NULL);
        pthread_detach(t);
    }
    if (!on) copy_str(status, sizeof status, "camera off");
    pthread_cond_signal(&cv);
    pthread_mutex_unlock(&mu);
}

// Copies the newest frame into dst (the UI's own buffer, so a resize here can't leave the
// screen pointing at freed memory). About 1 ms for a 450x330 frame on the K2.
bool cam_take(uint32_t *dst, int w, int h)
{
    bool got = false;
    pthread_mutex_lock(&mu);
    if (fresh && bw == w && bh == h && buf[1]) {
        memcpy(dst, buf[1], (size_t)w * h * 4);
        fresh = false;
        got = true;
    }
    pthread_mutex_unlock(&mu);
    return got;
}

void cam_status(char *out, size_t n)
{
    pthread_mutex_lock(&mu);
    float fps = 0;
    if (nft >= 2) {
        int k = nft < 16 ? nft : 16;
        uint32_t newest = frame_times[(nft - 1) & 15], oldest = frame_times[(nft - k) & 15];
        if (now_ms() - newest < 3000 && newest > oldest) fps = (float)(k - 1) * 1000.0f / (float)(newest - oldest);
    }
    if (fps > 0) snprintf(out, n, "%s, %.1f fps", status, (double)fps);
    else snprintf(out, n, "%s", status);
    pthread_mutex_unlock(&mu);
}

// Bench: frames from a generator instead of the network.
void cam_inject(const uint32_t *px, int w, int h)
{
    pthread_mutex_lock(&mu);
    if (w != bw || h != bh) {
        for (int i = 0; i < 3; i++) { free(buf[i]); buf[i] = calloc((size_t)w * h, 4); }
        bw = w; bh = h;
    }
    memcpy(buf[1], px, (size_t)w * h * 4);
    fresh = true;
    frame_times[nft++ & 15] = now_ms();
    copy_str(status, sizeof status, "camera: bench pattern");
    pthread_mutex_unlock(&mu);
}
