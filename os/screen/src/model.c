// The model area on the home screen, three views in one image object:
//   Live:   the job's toolpath, finished moves in the filament colors, the rest a ghost.
//           New moves are drawn bright and fade into their color as the print grows, the
//           printhead is a pulsing marker at motion_report's position.
//   Model:  the whole toolpath, turning slowly (auto-orbit) or dragged by hand.
//   Camera: frames from k2cam (camera.c).
// Tap the picture or use the tabs to switch views; swipe left/right on Live and Camera.
//
// Cost: only the image's own area redraws. Gcode parsing, full redraws and orbit frames
// run on the worker threads (nice 10) into separate buffers that are swapped in; the UI
// thread only paints the few newest moves per frame and copies camera frames.
#include "ui.h"
#include "fx.h"
#include "net.h"
#include "camera.h"
#include "lapse.h"
#include "toolpath.h"
#include "hal.h"
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

enum { MV_ATTRACT, MV_LIVE, MV_MODEL, MV_CAM, MV_LAPSE, MV_COUNT };
static const char *VIEW_NAME[MV_COUNT] = { "STATUS", "LIVE PRINT", "FINISHED MODEL", "CAMERA", "TIMELAPSE SO FAR" };
static const char *TAB_NAME[MV_COUNT] = { "Info", "Live", "Model", "Cam", "Lapse" };

static lv_obj_t *card, *img, *marker, *lbl_head, *lbl_title, *lbl_info, *lbl_pos, *lbl_msg, *btn_proj, *tabs[MV_COUNT];
static lv_obj_t *cover, *edge;
static lv_image_dsc_t dsc;
static int vw, vh;
static int view = MV_ATTRACT;     // idle default: the status slides, not the last model
static uint32_t view_since;

static uint32_t *blank;               // shown while a view has nothing yet

// ---- loaded file ----
static toolpath_t *tp;
static char tp_path[256], req_path[256], preview_path[256];
static int load_gen;
static bool loading;
static volatile long load_bytes, load_total;
static char load_err[160];
static uint32_t load_failed_at;
static bool reveal_pending;

// ---- live view ----
static view_t live;                   // live.px is what the Live view shows
static int render_gen;
static bool rendering, render_again;
static uint32_t drawn, trail_start, target;   // segments in color, start of the bright trail, wanted
static int drawn_layer = -1;
static bool job_active;
static uint32_t last_growth;
#define TRAIL 90

// ---- orbit view ----
static view_t orb;                    // orb.px is what the Model view shows
static float az = 45, az0;
static bool orb_busy, orb_detail_done;
static uint32_t drag_until;
static int orb_gen;

// ---- camera and timelapse views ----
static uint32_t *cam_px, *lapse_px;
static lv_timer_t *cam_timer, *anim_timer, *lapse_timer;

// ---- marker ----
static float mk_x, mk_y, mk_tx, mk_ty;
static bool mk_on;

static printer_t last;

bool model_ready(void) { return tp && !loading && !rendering && live.px; }

static void show_buffer(uint32_t *px)
{
    if (!img) return;
    if (!px) px = blank;
    dsc.data = (const uint8_t *)px;
    lv_image_cache_drop(&dsc);
    lv_image_set_src(img, &dsc);
    lv_obj_invalidate(img);
}

// ---- loading ----
typedef struct { int gen; char path[256]; char host[96]; gparse_t *g; toolpath_t *tp; char err[160]; } load_t;

static int load_sink(void *u, const char *buf, size_t n)
{
    load_t *l = u;
    tp_parse_feed(l->g, buf, (uint32_t)n);
    load_bytes += (long)n;
    return l->gen != load_gen;
}

static void request_render(void);
static void request_orbit(void);

// Resolve each tool's color through the live CFS tool_map (e.g. T1A -> T1B) so the screen
// shows the filaments actually loaded/printed rather than the slicer's original model colors.
static bool sync_tool_colors(toolpath_t *t, const printer_t *p, bool active)
{
    if (!t) return false;
    uint32_t resolved[TP_MAX_TOOLS];
    memcpy(resolved, t->gcode_color, sizeof resolved);
    int ntool = t->ngcode_color;

    if (active) {
        if (p->cfs_connected && p->cfs_enable != 0) {
            for (int i = 0; i < TP_MAX_TOOLS; i++) {
                char vlabel[8];
                snprintf(vlabel, sizeof vlabel, "T%d%c", 1 + i / 4, 'A' + (i % 4));
                const char *phys = p->cfs_map[i][0] ? p->cfs_map[i] : vlabel;
                bool found = false;
                uint32_t col = 0;
                for (int bi = 0; bi < p->nbox && !found; bi++) {
                    const cfs_box_t *bx = &p->box[bi];
                    for (int si = 0; si < bx->nslots; si++) {
                        const cfs_slot_t *sl = &bx->slot[si];
                        if (sl->state != 0 && !strcmp(sl->label, phys)) {
                            col = sl->color;
                            found = true;
                            break;
                        }
                    }
                }
                if (found) {
                    resolved[i] = col;
                    if (i + 1 > ntool) ntool = i + 1;
                }
            }
        } else if (p->cfs_enable == 0 && p->rack_known) {
            resolved[0] = p->rack_color;
            if (ntool < 1) ntool = 1;
        }
    }

    if (ntool == t->ntool_color && !memcmp(resolved, t->tool_color, sizeof resolved))
        return false;
    memcpy(t->tool_color, resolved, sizeof t->tool_color);
    t->ntool_color = ntool;
    return true;
}

static void took_toolpath(toolpath_t *t, const char *path)
{
    prof_mark("toolpath loaded");
    tp_free(tp);
    tp = t;
    copy_str(tp_path, sizeof tp_path, path);
    bool active = last.filename[0] && strcmp(last.pstate, "standby") != 0 && !strcmp(path, last.filename);
    sync_tool_colors(tp, &last, active);
    load_err[0] = 0;
    drawn = trail_start = 0;
    drawn_layer = -1;
    orb_detail_done = false;
    reveal_pending = fx_level() == FX_FULL;
    request_render();
    request_orbit();
}

static void load_done(void *arg)
{
    load_t *l = arg;
    if (l->gen != load_gen) { tp_free(l->tp); free(l); return; }
    loading = false;
    if (!l->tp) {
        copy_str(load_err, sizeof load_err, l->err);
        load_failed_at = now_ms();
    } else {
        took_toolpath(l->tp, l->path);
    }
    free(l);
}

static void load_job(void *arg)
{
    load_t *l = arg;
    char esc[600], path[700];
    url_path_escape(esc, sizeof esc, l->path);
    snprintf(path, sizeof path, "/server/files/gcodes/%s", esc);
    l->g = tp_parse_begin();
    long total = -1;
    load_bytes = 0;
    int st = http_stream(l->host, path, load_sink, l, &total);
    load_total = total;
    toolpath_t *t = tp_parse_end(l->g);
    if (st != 200) {
        snprintf(l->err, sizeof l->err, st < 0 ? "Moonraker not reachable" : "Moonraker answered %d", st);
        tp_free(t);
    } else if (!t || !t->n) {
        snprintf(l->err, sizeof l->err, "no extrusion moves in this file");
        tp_free(t);
    } else {
        l->tp = t;
    }
    uiq_post(load_done, l);
}

static void start_load(const char *path)
{
    load_t *l = calloc(1, sizeof *l);
    if (!l) return;
    l->gen = ++load_gen;
    copy_str(l->path, sizeof l->path, path);
    copy_str(l->host, sizeof l->host, g_set.moonraker);
    copy_str(req_path, sizeof req_path, path);
    loading = true;
    load_bytes = 0;
    load_total = -1;
    load_err[0] = 0;
    work_submit(load_job, l);
}

void model_preview(const char *path) { copy_str(preview_path, sizeof preview_path, path ? path : ""); }

// Bench: a toolpath built in memory instead of loaded from Moonraker.
void model_bench_load(toolpath_t *t, const char *name)
{
    load_gen++;
    loading = false;
    copy_str(req_path, sizeof req_path, name);
    copy_str(preview_path, sizeof preview_path, name);
    took_toolpath(t, name);
}

// ---- live rendering ----
typedef struct { int gen; view_t v; const toolpath_t *tp; uint32_t printed; int layer; } render_t;

static uint32_t printed_now(const printer_t *p)
{
    if (!tp) return 0;
    if (!job_active) return tp->n;
    if (!strcmp(p->pstate, "complete")) return tp->n;
    return tp_index_at(tp, p->file_position);
}

static void reveal(void);

static void render_done(void *arg)
{
    prof_mark("model full render swap");
    render_t *r = arg;
    rendering = false;
    if (r->gen != render_gen || r->tp != tp || r->v.w != vw || r->v.h != vh) {
        free(r->v.px);
        free(r);
        if (tp) request_render();
        return;
    }
    free(live.px);
    live = r->v;
    drawn = trail_start = r->printed;
    drawn_layer = r->layer;
    if (view == MV_LIVE) show_buffer(live.px);
    free(r);
    if (reveal_pending) { reveal_pending = false; reveal(); }
    if (render_again) { render_again = false; request_render(); }
}

static void render_job(void *arg)
{
    render_t *r = arg;
    view_clear(&r->v);
    view_grid(&r->v, r->tp);
    view_draw(&r->v, r->tp, 0, r->tp->n, r->printed);
    uiq_post(render_done, r);
}

static void request_render(void)
{
    if (!tp || !vw) return;
    if (rendering) { render_again = true; return; }
    render_t *r = calloc(1, sizeof *r);
    if (!r) return;
    r->v.w = vw;
    r->v.h = vh;
    r->v.top = g_set.view_top;
    r->v.az = 45;
    r->v.px = malloc((size_t)vw * vh * 4);
    if (!r->v.px) { free(r); return; }
    view_fit(&r->v, tp);
    r->tp = tp;
    r->printed = printed_now(&last);
    r->layer = tp_layer_of(tp, r->printed ? r->printed - 1 : 0);
    r->gen = ++render_gen;
    rendering = true;
    work_submit(render_job, r);
}

// The print grows: new moves go on in the trail color, older trail moves get their own
// color back. Everything is drawn into the live image, which keeps the finished part, so a
// frame only paints the newest few moves. With effects on this runs every frame; otherwise
// in one step per status update. Only small boxes around the painted moves are redrawn.
#define MAX_BOXES 10

static int nbox;
static lv_area_t boxes[MAX_BOXES];

static void add_box(uint32_t from, uint32_t to)
{
    // chunks of 6 moves get their own box; past MAX_BOXES the last box grows
    for (uint32_t i = from; i < to; i += 6) {
        uint32_t e = i + 6 < to ? i + 6 : to;
        int x1, y1, x2, y2;
        if (!view_seg_box(&live, tp, i, e, &x1, &y1, &x2, &y2)) continue;
        lv_area_t a = { x1, y1, x2, y2 };
        if (nbox < MAX_BOXES) boxes[nbox++] = a;
        else {
            lv_area_t *u = &boxes[MAX_BOXES - 1];
            if (a.x1 < u->x1) u->x1 = a.x1;
            if (a.y1 < u->y1) u->y1 = a.y1;
            if (a.x2 > u->x2) u->x2 = a.x2;
            if (a.y2 > u->y2) u->y2 = a.y2;
        }
    }
}

static void flush_boxes(void)
{
    if (!nbox) return;
    if (view == MV_LIVE) {
        lv_area_t c;
        lv_obj_get_coords(img, &c);
        lv_image_cache_drop(&dsc);
        for (int i = 0; i < nbox; i++) {
            lv_area_t a = boxes[i];
            lv_area_move(&a, c.x1, c.y1);
            lv_obj_invalidate_area(img, &a);
        }
        fx_demand();
    }
    nbox = 0;
}

static void grow(bool smooth)
{
    if (!tp || !live.px || rendering || live.w != vw || live.h != vh) return;
    if (target < drawn) { request_render(); return; }   // the job went backwards: start over
    bool glow = smooth && fx_level() >= FX_LITE && fx_shed() == 0;
    if (target > drawn) {
        uint32_t n = target - drawn, step = smooth ? (n > 5 ? n / 5 : n) : n;
        if (step > 400) step = 400;                       // catch up over several frames
        if (glow) view_draw_ex(&live, tp, drawn, drawn + step, drawn + step, 1, true);
        else view_draw(&live, tp, drawn, drawn + step, drawn + step);
        add_box(drawn, drawn + step);
        drawn += step;
        if (!glow) trail_start = drawn > TRAIL && trail_start < drawn - TRAIL ? drawn - TRAIL : trail_start;
        last_growth = now_ms();
    }
    // the trail is TRAIL moves long; when growth stops it fades out too
    uint32_t keep = glow && now_ms() - last_growth <= 1500 ? TRAIL : 0;
    if (drawn - trail_start > keep) {
        uint32_t k = drawn - trail_start - keep;
        if (k > 24) k = 24;
        view_draw(&live, tp, trail_start, trail_start + k, drawn);
        add_box(trail_start, trail_start + k);
        trail_start += k;
    }
    flush_boxes();
}

// ---- orbit ----
typedef struct { int gen; view_t v; const toolpath_t *tp; uint32_t stride, ms; } orb_t;
static uint32_t orb_next;             // earliest start of the next orbit frame

static void orbit_done(void *arg)
{
    prof_mark("orbit frame swap");
    orb_t *o = arg;
    orb_busy = false;
    // keep the worker light: wait 2.5x the last frame's render time between frames, and
    // never more than 15 orbit frames a second (the UI around it still runs at 60)
    orb_next = now_ms() + (o->ms * 5 / 2 > 66 ? o->ms * 5 / 2 : 66);   // <= 15 fps, <= ~30 % of a core
    if (o->gen != orb_gen || o->tp != tp || o->v.w != vw || o->v.h != vh) {
        free(o->v.px);
        free(o);
        return;
    }
    free(orb.px);
    orb = o->v;
    if (o->stride == 1) orb_detail_done = true;
    if (view == MV_MODEL) show_buffer(orb.px);
    free(o);
}

static void orbit_job(void *arg)
{
    orb_t *o = arg;
    uint32_t t0 = now_ms();
    view_clear(&o->v);
    view_grid(&o->v, o->tp);
    view_draw_ex(&o->v, o->tp, 0, o->tp->n, o->tp->n, o->stride, false);
    o->ms = now_ms() - t0;
    uiq_post(orbit_done, o);
}

static bool orbiting(void)
{
    return view == MV_MODEL && (now_ms() < drag_until || (fx_ambient() && fx_level() >= FX_LITE && fx_shed() == 0));
}

// One frame of the Model view. While turning, big files are thinned so a frame stays
// cheap (the worker draws at most ~60k moves); when still, the full file is drawn once.
static void request_orbit(void)
{
    if (!tp || !vw || orb_busy) return;
    bool moving = orbiting();
    if (moving && now_ms() < orb_next) return;
    if (!moving && orb_detail_done && orb.px && fabsf(orb.az - az) < 0.01f) return;
    orb_t *o = calloc(1, sizeof *o);
    if (!o) return;
    o->v.w = vw;
    o->v.h = vh;
    o->v.az = az;
    o->v.px = malloc((size_t)vw * vh * 4);
    if (!o->v.px) { free(o); return; }
    view_fit_orbit(&o->v, tp);
    o->tp = tp;
    uint32_t budget = fx_level() >= FX_FULL ? 40000 : 20000;
    o->stride = moving && tp->n > budget ? (tp->n + budget - 1) / budget : 1;
    if (!moving) orb_detail_done = false;
    o->gen = ++orb_gen;
    orb_busy = true;
    work_submit(orbit_job, o);
}

static void orbit_frame(uint32_t dt)
{
    if (view != MV_MODEL || !tp) return;
    if (now_ms() >= drag_until && fx_ambient() && fx_shed() == 0) az += (float)dt * 0.018f;   // 18 degrees a second
    if (az >= 360) az -= 360;
    request_orbit();
}

// ---- camera ----
static void cam_tick(lv_timer_t *t)
{
    (void)t;
    if (view != MV_CAM || !cam_px || hal_blanked()) return;
    if (cam_take(cam_px, vw, vh)) {
        prof_mark("camera frame");
        if (dsc.data != (const uint8_t *)cam_px) show_buffer(cam_px);
        else { lv_image_cache_drop(&dsc); lv_obj_invalidate(img); }
    }
}

// ---- timelapse ----
static void lapse_tick(lv_timer_t *t)
{
    (void)t;
    if (view != MV_LAPSE || !lapse_px || hal_blanked()) return;
    if (lapse_take(lapse_px, vw, vh)) {
        if (dsc.data != (const uint8_t *)lapse_px) show_buffer(lapse_px);
        else { lv_image_cache_drop(&dsc); lv_obj_invalidate(img); }
    }
}

// ---- switching views ----
// The camera picture fades in when the camera view opens and fades out before any other view
// replaces it, so the light comes up and goes down softly.
static void img_opa(void *o, int32_t v) { lv_obj_set_style_opa((lv_obj_t *)o, (lv_opa_t)v, 0); }

static void cam_fade(lv_obj_t *o, int from, int to, uint32_t ms, lv_anim_ready_cb_t ready)
{
    lv_anim_t a;
    lv_anim_delete(o, img_opa);      // a new fade replaces one still running
    lv_anim_init(&a);
    lv_anim_set_var(&a, o);
    lv_anim_set_exec_cb(&a, img_opa);
    lv_anim_set_values(&a, from, to);
    lv_anim_set_duration(&a, ms);
    lv_anim_set_path_cb(&a, lv_anim_path_ease_in_out);
    if (ready) lv_anim_set_ready_cb(&a, ready);
    lv_anim_start(&a);
}

static int cam_leave_to = -1;        // view to switch to once the camera has faded out
static void set_view_now(int v, bool fade_in);

static void cam_leave_done(lv_anim_t *a)
{
    (void)a;
    int to = cam_leave_to;
    cam_leave_to = -1;
    set_view_now(to, true);
}

static void set_view(int v)
{
    if (v < 0) v = MV_COUNT - 1;
    if (v >= MV_COUNT) v = 0;
    if (cam_leave_to >= 0) { cam_leave_to = v; return; }        // already fading out: take the latest pick
    if (view == MV_CAM && v != MV_CAM) {
        cam_leave_to = v;
        cam_fade(img, 255, 0, 300, cam_leave_done);
        return;
    }
    set_view_now(v, false);
}

static void set_view_now(int v, bool fade_in)
{
    view = v;
    view_since = now_ms();
    for (int i = 0; i < MV_COUNT; i++) {
        if (i == v) lv_obj_add_state(tabs[i], LV_STATE_CHECKED);
        else lv_obj_remove_state(tabs[i], LV_STATE_CHECKED);
    }
    lbl_set(lbl_head, VIEW_NAME[v]);
    cam_set_active(v == MV_CAM, vw, vh);
    lapse_set_active(v == MV_LAPSE, vw, vh);
    if (cam_timer) { if (v == MV_CAM) lv_timer_resume(cam_timer); else lv_timer_pause(cam_timer); }
    if (lapse_timer) { if (v == MV_LAPSE) lv_timer_resume(lapse_timer); else lv_timer_pause(lapse_timer); }
    if (v == MV_LIVE) show_buffer(live.px);
    else if (v == MV_MODEL) { show_buffer(orb.px); request_orbit(); }
    else {
        show_buffer(blank);              // cam_tick / lapse_tick switch to their buffer on the first frame
    }
    vis(btn_proj, v == MV_LIVE);
    if (marker && v != MV_LIVE) { lv_obj_add_flag(marker, LV_OBJ_FLAG_HIDDEN); mk_on = false; }
    attract_show(v == MV_ATTRACT);
    vis(img, v != MV_ATTRACT);
    if (v == MV_CAM) {
        lv_obj_set_style_opa(img, 0, 0);
        cam_fade(img, 0, 255, 700, NULL);     // the camera light comes up
    } else if (fade_in) {
        lv_obj_set_style_opa(img, 0, 0);
        cam_fade(img, 0, 255, 400, NULL);
    } else {
        lv_obj_set_style_opa(img, LV_OPA_COVER, 0);
    }
}

// public numbers: 0 live, 1 finished model, 2 camera, 3 status, 4 timelapse (the internal
// order starts with status)
void model_set_view(int v)
{
    static const int internal[5] = { MV_LIVE, MV_MODEL, MV_CAM, MV_ATTRACT, MV_LAPSE };
    set_view(internal[v >= 0 && v < 5 ? v : 0]);
}
void model_view_size(int *w, int *h) { *w = vw; *h = vh; }

static void tab_cb(lv_event_t *e) { set_view((int)(intptr_t)lv_event_get_user_data(e)); }

static void proj_cb(lv_event_t *e)
{
    g_set.view_top = !g_set.view_top;
    conf_save(&g_set);
    request_render();
}

static lv_point_t press_pt;
static bool dragged;

static void img_event(lv_event_t *e)
{
    lv_event_code_t code = lv_event_get_code(e);
    lv_indev_t *in = lv_indev_active();
    if (!in) return;
    lv_point_t p;
    lv_indev_get_point(in, &p);
    if (code == LV_EVENT_PRESSED) {
        press_pt = p;
        az0 = az;
        dragged = false;
    } else if (code == LV_EVENT_PRESSING) {
        int dx = p.x - press_pt.x;
        if (abs(dx) > 12) dragged = true;
        if (view == MV_MODEL && dragged) {
            az = az0 - (float)dx * 0.5f;      // drag right turns the model toward you
            while (az < 0) az += 360;
            while (az >= 360) az -= 360;
            drag_until = now_ms() + 5000;
            request_orbit();
        }
    } else if (code == LV_EVENT_RELEASED) {
        int dx = p.x - press_pt.x, dy = p.y - press_pt.y;
        if (!dragged && abs(dy) < 12) set_view(view + 1);                // tap: next view
        else if (view != MV_MODEL && abs(dx) > 50) set_view(view + (dx < 0 ? 1 : -1));   // swipe
        if (view == MV_MODEL) request_orbit();
    }
}

// ---- reveal on load: a scan line uncovers the model from the bottom up ----
static void cover_cb(void *o, int32_t v)
{
    lv_obj_set_height(o, v);
    lv_obj_set_y(edge, v - 1);
}

static void cover_done(lv_anim_t *a)
{
    lv_obj_add_flag(cover, LV_OBJ_FLAG_HIDDEN);
    lv_obj_add_flag(edge, LV_OBJ_FLAG_HIDDEN);
}

static void reveal(void)
{
    if (!cover || view != MV_LIVE || !fx_ambient()) return;
    lv_obj_remove_flag(cover, LV_OBJ_FLAG_HIDDEN);
    lv_obj_remove_flag(edge, LV_OBJ_FLAG_HIDDEN);
    lv_anim_t a;
    lv_anim_init(&a);
    lv_anim_set_var(&a, cover);
    lv_anim_set_exec_cb(&a, cover_cb);
    lv_anim_set_values(&a, vh, 0);
    lv_anim_set_duration(&a, 1300);
    lv_anim_set_path_cb(&a, lv_anim_path_ease_in_out);
    lv_anim_set_completed_cb(&a, cover_done);
    lv_anim_start(&a);
}

// ---- marker glide (frame clock while ambient, 30 Hz timer otherwise) ----
static void marker_glide(void)
{
    if (!marker || !mk_on) return;
    float nx = mk_x + (mk_tx - mk_x) * 0.35f, ny = mk_y + (mk_ty - mk_y) * 0.35f;
    int ox = (int)lroundf(mk_x), oy = (int)lroundf(mk_y);
    mk_x = nx; mk_y = ny;
    int ix = (int)lroundf(mk_x), iy = (int)lroundf(mk_y);
    if (ix != ox || iy != oy || lv_obj_get_x(marker) != ix - 8) {
        lv_obj_set_pos(marker, ix - 8, iy - 8);
        fx_demand();
    }
}

static void anim_tick(lv_timer_t *t)
{
    (void)t;
    if (fx_ambient() || hal_blanked()) return;   // the frame clock does it, or nobody sees it
    marker_glide();
}

static void frame_cb(uint32_t dt)
{
    if (hal_blanked()) return;         // the clock pauses on its next tick; until then, nothing
    grow(true);
    marker_glide();
    orbit_frame(dt);
}

// ---- widgets ----
void model_create(lv_obj_t *parent, int w, int h)
{
    static bool hooked;
    if (!hooked) { hooked = true; fx_on_frame(frame_cb); }
    card = mk_card(parent);
    lv_obj_set_size(card, w, h);
    lv_obj_set_style_pad_all(card, 0, 0);
    lv_obj_set_style_bg_color(card, lv_color_hex(C_BG_DEEP), 0);
    lv_obj_set_style_bg_opa(card, LV_OPA_COVER, 0);

    // the image sits under the header and footer rows
    int nw = w - 2, nh = h - 2;
    if (nw != vw || nh != vh) {
        free(live.px); free(orb.px); free(cam_px); free(lapse_px); free(blank);
        memset(&live, 0, sizeof live);
        memset(&orb, 0, sizeof orb);
        vw = nw; vh = nh;
        cam_px = malloc((size_t)vw * vh * 4);
        lapse_px = malloc((size_t)vw * vh * 4);
        blank = malloc((size_t)vw * vh * 4);
        for (int i = 0; i < vw * vh; i++) blank[i] = 0xff03050au;
        orb_detail_done = false;
    }
    memset(&dsc, 0, sizeof dsc);
    dsc.header.magic = LV_IMAGE_HEADER_MAGIC;
    dsc.header.cf = LV_COLOR_FORMAT_XRGB8888;
    dsc.header.w = (uint32_t)vw;
    dsc.header.h = (uint32_t)vh;
    dsc.header.stride = (uint32_t)vw * 4;
    dsc.data_size = (uint32_t)vw * vh * 4;
    dsc.data = (const uint8_t *)blank;
    img = lv_image_create(card);
    lv_image_set_src(img, &dsc);
    lv_obj_set_pos(img, 0, 0);
    lv_obj_add_flag(img, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_add_event_cb(img, img_event, LV_EVENT_PRESSED, NULL);
    lv_obj_add_event_cb(img, img_event, LV_EVENT_PRESSING, NULL);
    lv_obj_add_event_cb(img, img_event, LV_EVENT_RELEASED, NULL);

    cover = mk_box(card);
    lv_obj_set_size(cover, vw, vh);
    lv_obj_set_style_bg_opa(cover, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(cover, lv_color_hex(C_BG_DEEP), 0);
    edge = mk_box(card);
    lv_obj_set_size(edge, vw, 2);
    lv_obj_set_style_bg_opa(edge, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(edge, lv_color_hex(C_ACCENT), 0);
    lv_obj_set_style_shadow_color(edge, lv_color_hex(C_ACCENT), 0);
    lv_obj_set_style_shadow_width(edge, 14, 0);
    lv_obj_set_style_shadow_opa(edge, 220, 0);
    lv_obj_add_flag(cover, LV_OBJ_FLAG_HIDDEN);
    lv_obj_add_flag(edge, LV_OBJ_FLAG_HIDDEN);

    // printhead marker: cyan ring with a pulsing glow and a white center
    marker = mk_box(card);
    lv_obj_set_size(marker, 17, 17);
    lv_obj_set_style_radius(marker, LV_RADIUS_CIRCLE, 0);
    lv_obj_set_style_border_width(marker, 2, 0);
    lv_obj_set_style_border_color(marker, lv_color_hex(C_ACCENT), 0);
    lv_obj_set_style_shadow_color(marker, lv_color_hex(C_ACCENT), 0);
    lv_obj_set_style_shadow_width(marker, 14, 0);
    lv_obj_set_style_shadow_opa(marker, 200, 0);
    lv_obj_set_style_bg_opa(marker, 40, 0);
    lv_obj_set_style_bg_color(marker, lv_color_hex(C_ACCENT), 0);
    lv_obj_t *dot = mk_box(marker);
    lv_obj_set_size(dot, 5, 5);
    lv_obj_set_style_radius(dot, LV_RADIUS_CIRCLE, 0);
    lv_obj_set_style_bg_opa(dot, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(dot, lv_color_white(), 0);
    lv_obj_center(dot);
    lv_obj_add_flag(marker, LV_OBJ_FLAG_HIDDEN);
    fx_marker(marker);
    mk_on = false;

    lbl_head = mk_micro(card, VIEW_NAME[view]);
    lv_obj_set_pos(lbl_head, 12, 10);
    lbl_title = mk_label(card, F16, C_TEXT, "");
    lv_obj_set_pos(lbl_title, 12, 26);
    // five tabs, 52 px at a 56 px pitch, leave the title the left third of the header
    label_clip(lbl_title, w - 20 - MV_COUNT * 56);

    for (int i = MV_COUNT - 1; i >= 0; i--) {
        tabs[i] = mk_btn(card, NULL, TAB_NAME[i], BTN_NORMAL);
        lv_obj_set_size(tabs[i], 52, 32);
        lv_obj_set_style_text_font(tabs[i], F14, 0);
        lv_obj_set_style_pad_hor(tabs[i], 2, 0);
        lv_obj_align(tabs[i], LV_ALIGN_TOP_RIGHT, -10 - (MV_COUNT - 1 - i) * 56, 10);
        lv_obj_add_event_cb(tabs[i], tab_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
    }
    btn_proj = mk_btn(card, NULL, "", BTN_NORMAL);
    lv_obj_set_size(btn_proj, 52, 30);
    lv_obj_set_style_text_font(btn_proj, F14, 0);
    lv_obj_align(btn_proj, LV_ALIGN_BOTTOM_RIGHT, -8, -8);
    lv_obj_add_event_cb(btn_proj, proj_cb, LV_EVENT_CLICKED, NULL);

    lbl_info = mk_label(card, F14, C_MUTED, "");
    lv_obj_align(lbl_info, LV_ALIGN_BOTTOM_LEFT, 12, -12);
    lbl_pos = mk_label(card, F14, C_DIM, "");
    lv_obj_align(lbl_pos, LV_ALIGN_BOTTOM_RIGHT, -70, -12);
    lbl_msg = mk_label(card, F16, C_MUTED, "");
    lv_obj_set_width(lbl_msg, vw - 40);
    lv_obj_set_style_text_align(lbl_msg, LV_TEXT_ALIGN_CENTER, 0);
    lv_obj_center(lbl_msg);

    attract_create(card, w, h);

    if (!cam_timer) cam_timer = lv_timer_create(cam_tick, 33, NULL);
    if (!lapse_timer) lapse_timer = lv_timer_create(lapse_tick, 80, NULL);
    if (!anim_timer) anim_timer = lv_timer_create(anim_tick, 33, NULL);
    drawn_layer = -1;
    set_view(view);
    if (tp) { request_render(); request_orbit(); }
}

void model_update(const printer_t *p)
{
    static bool dark;
    if (!card) return;
    last = *p;

    // dark panel: no camera fetch or decode, no gcode load, no drawing. On wake the view is
    // set up again (the camera reconnects) and one full render catches the live view up.
    lapse_poll(p);                      // keeps collecting frames while a job runs, view or no view
    if (hal_blanked()) {
        dark = true;
        cam_set_active(false, vw, vh);  // every tick: a rebuild while dark would turn it back on
        lapse_set_active(false, vw, vh);
        return;
    }
    if (dark) {
        dark = false;
        set_view(view);
        request_render();
    }

    bool has_job = p->filename[0] && strcmp(p->pstate, "standby") != 0;
    const char *want = has_job ? p->filename : preview_path;
    job_active = has_job && tp && !strcmp(want, tp_path);
    if (want[0] && strcmp(want, req_path) != 0)
        start_load(want);
    else if (load_err[0] && want[0] && !loading && now_ms() - load_failed_at >= 10000)
        start_load(want);

    // a print starting brings up the live view; a print ending returns to the status slides
    static bool was_job;
    if (has_job && !was_job) set_view(MV_LIVE);
    if (!has_job && was_job) set_view(MV_ATTRACT);
    was_job = has_job;

    if (view == MV_ATTRACT) {
        attract_update(p);
        lbl_set(lbl_info, "");
        lbl_set(lbl_pos, "");
        lbl_set(lbl_msg, "");
        lbl_set(lbl_title, "");
        vis(marker, false);
        mk_on = false;
        return;
    }

    // auto-cycle between the views, only while printing (idle shows the status slides)
    if (g_set.view_cycle_s > 0 && has_job && now_ms() - view_since > (uint32_t)g_set.view_cycle_s * 1000u &&
        now_ms() - hal_last_input_ms() > 3000)
        set_view(view + 1 == MV_COUNT ? MV_LIVE : view + 1);

    lbl_set(lv_obj_get_child(btn_proj, 0), g_set.view_top ? "top" : "iso");

    char buf[160];
    if (view == MV_CAM) {
        // bottom line: mode and the frame rate actually received; centre text until a picture
        cam_status(buf, sizeof buf);
        lbl_set(lbl_info, buf);
        lbl_set(lbl_msg, dsc.data == (const uint8_t *)cam_px ? "" : buf);
    } else if (view == MV_LAPSE) {
        lapse_status(buf, sizeof buf);
        lbl_set(lbl_info, buf);
        lbl_set(lbl_msg, dsc.data == (const uint8_t *)lapse_px ? "" : buf);
    } else if (loading) {
        if (load_total > 0) snprintf(buf, sizeof buf, "Reading gcode %ld%%", load_bytes * 100 / load_total);
        else snprintf(buf, sizeof buf, "Reading gcode %.1f MB", load_bytes / 1048576.0);
        lbl_set(lbl_msg, buf);
    } else if (load_err[0]) {
        snprintf(buf, sizeof buf, "Could not load: %s", load_err);
        lbl_set(lbl_msg, buf);
    } else {
        lbl_set(lbl_msg, want[0] ? "" : "No file to show");
    }
    lbl_set(lbl_title, want[0] ? base_name(want) : "");

    if (view == MV_CAM || view == MV_LAPSE) { vis(marker, false); mk_on = false; lbl_set(lbl_pos, ""); return; }
    if (!tp || loading) {
        lbl_set(lbl_info, "");
        lbl_set(lbl_pos, "");
        vis(marker, false);
        mk_on = false;
        return;
    }

    if (!rendering && !orb_busy && sync_tool_colors(tp, p, job_active)) {
        orb_detail_done = false;
        request_render();
        request_orbit();
    }

    // growth: the frame clock paints it smoothly while effects run, else here in one step
    target = printed_now(p);
    int layer = tp_layer_of(tp, target ? target - 1 : 0);
    (void)drawn_layer;
    // new layers are painted on like any other move (no full redraw: that costs ~0.6 s of
    // CPU on the K2); the full redraw happens only on load, view or size change
    if (!fx_ambient()) grow(false);

    int shown_layer = job_active ? (p->cur_layer > 0 ? p->cur_layer : layer + 1) : (int)tp->nl;
    int total = job_active && p->total_layer > 0 ? p->total_layer : (int)tp->nl;
    if (view == MV_CAM) buf[0] = 0;
    else if (job_active) snprintf(buf, sizeof buf, "Layer %d / %d   Z %.2f", shown_layer, total, (double)p->live[2]);
    else snprintf(buf, sizeof buf, "%u layers%s", tp->nl, tp->truncated ? " (trimmed)" : "");
    lbl_set(lbl_info, buf);

    bool live_head = view == MV_LIVE && job_active && (!strcmp(p->pstate, "printing") || !strcmp(p->pstate, "paused"));
    if (live_head) {
        snprintf(buf, sizeof buf, "X %.1f  Y %.1f", (double)p->live[0], (double)p->live[1]);
        lbl_set(lbl_pos, buf);
        view_t v = live;
        v.w = vw; v.h = vh;
        v.top = g_set.view_top;
        v.az = 45;
        view_fit(&v, tp);
        float sx, sy;
        view_project(&v, p->live[0], p->live[1], p->live[2], &sx, &sy);
        mk_tx = sx;
        mk_ty = sy;
        if (!mk_on) { mk_x = sx; mk_y = sy; mk_on = true; lv_obj_set_pos(marker, (int)sx - 8, (int)sy - 8); }
        vis(marker, true);
    } else {
        lbl_set(lbl_pos, "");
        vis(marker, false);
        mk_on = false;
    }
}
