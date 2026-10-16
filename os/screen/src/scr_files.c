// Files: gcode files on the printer (Moonraker server.files.list), newest first, with
// slicer thumbnails and metadata (server.files.metadata). Picking one shows its details
// and asks k2ctl what it will cost before the print is started.
#include "ui.h"
#include "moon.h"
#include "k2ctl.h"
#include "k2core.h"
#include "net.h"
#include "fx.h"
#include "camera.h"
#include "gcodehead.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>
#include <time.h>

#define MAX_FILES 80

typedef struct {
    char path[256];
    double size, modified;
    double est_s, grams, layer_h, height;
    char slicer[32];
    char thumb_small[256], thumb_large[256];   // paths relative to the gcodes root
    bool meta_asked, meta_done, head_asked;
    lv_obj_t *row, *img, *sub;
    lv_image_dsc_t *thumb, *thumb_big;    // thumb_big: from the file's own header
} entry_t;

static entry_t files[MAX_FILES];
static int nfiles, sel = -1;
static int gen;                         // bumps when the list is rebuilt
static uint32_t seen_seq = (uint32_t)-1;
static bool listing, moon_was_up;
static lv_obj_t *list, *empty;
static lv_obj_t *d_img, *d_name, *d_info, *d_cost, *d_warn, *d_print, *d_preview, *d_hint;
static lv_image_dsc_t *d_thumb;
static int est_gen;
static char est_text[400];
static cJSON *estimate;                 // last estimate for the selected file

static void *pack(int g, int i) { return (void *)(intptr_t)((g << 12) | (i & 0xfff)); }
static int unpack(void *u, int *i) { intptr_t v = (intptr_t)u; *i = (int)(v & 0xfff); return (int)(v >> 12); }

static void detail_show(int i);

// ---- thumbnails ----
static void thumb_path(char *out, size_t n, const entry_t *e, const char *rel)
{
    char dir[256], full[600], esc[700];
    copy_str(dir, sizeof dir, e->path);
    char *sl = strrchr(dir, '/');
    if (sl) { sl[1] = 0; snprintf(full, sizeof full, "%s%s", dir, rel); }
    else snprintf(full, sizeof full, "%s", rel);
    url_path_escape(esc, sizeof esc, full);
    snprintf(out, n, "/server/files/gcodes/%s", esc);
}

static void row_thumb_cb(void *ud, lv_image_dsc_t *img)
{
    int i, g = unpack(ud, &i);
    if (g != gen || !img) { img_free(img); return; }
    img_free(files[i].thumb);
    files[i].thumb = img;
    lv_image_set_src(files[i].img, img);
}

static void ask_head(int i);

static void sub_line(entry_t *e)
{
    char sz[24], d[24], gr[24], line[160];
    fmt_bytes(sz, sizeof sz, e->size);
    fmt_dur(d, sizeof d, e->est_s);
    fmt_grams(gr, sizeof gr, e->grams);
    snprintf(line, sizeof line, "%s   %s   %s", sz, e->est_s > 0 ? d : "-", e->grams > 0 ? gr : "-");
    lbl_set(e->sub, line);
}

static void meta_cb(void *ud, const cJSON *res, const char *err)
{
    int i, g = unpack(ud, &i);
    if (g != gen) return;
    entry_t *e = &files[i];
    e->meta_done = true;
    if (!res) { ask_head(i); return; }      // Moonraker has nothing for this file
    e->est_s = jnum(res, "estimated_time", 0);
    e->grams = jnum(res, "filament_weight_total", 0);
    e->layer_h = jnum(res, "layer_height", 0);
    e->height = jnum(res, "object_height", 0);
    copy_str(e->slicer, sizeof e->slicer, jstr(res, "slicer", ""));
    if (!strcasecmp(e->slicer, "unknown")) e->slicer[0] = 0;
    // smallest thumbnail at least 64 px wide for the list, the largest for the detail
    int best_small = 1 << 30, best_large = 0;
    const cJSON *t;
    cJSON_ArrayForEach(t, cJSON_GetObjectItemCaseSensitive(res, "thumbnails")) {
        int w = (int)jnum(t, "width", 0);
        const char *rel = jstr(t, "relative_path", NULL);
        if (!rel) continue;
        if (w >= 48 && w < best_small) { best_small = w; copy_str(e->thumb_small, sizeof e->thumb_small, rel); }
        if (w > best_large) { best_large = w; copy_str(e->thumb_large, sizeof e->thumb_large, rel); }
    }
    if (!e->thumb_small[0]) copy_str(e->thumb_small, sizeof e->thumb_small, e->thumb_large);
    sub_line(e);
    // Creality Print files: Moonraker knows the file but not its slicer data
    if (!e->thumb_small[0] || !e->slicer[0] || e->layer_h <= 0) ask_head(i);
    if (e->thumb_small[0]) {
        char path[800];
        thumb_path(path, sizeof path, e, e->thumb_small);
        fetch_png(g_set.moonraker, path, 56, 56, row_thumb_cb, pack(gen, i));
    }
    if (i == sel) detail_show(i);
}

// ---- reading the file's own header ----
typedef struct { int gen, i; char path[256]; ghead_t h; lv_image_dsc_t *small, *big; } head_t;

static lv_image_dsc_t *thumb_dsc(const ghead_t *h, int w)
{
    if (!h->img) return NULL;
    return h->img_jpg ? jpg_to_dsc(h->img, h->img_len, w, w) : png_to_dsc(h->img, h->img_len, w, w);
}

static void head_done(void *arg)
{
    head_t *q = arg;
    if (q->gen == gen && q->i < nfiles) {
        entry_t *e = &files[q->i];
        if (!e->slicer[0]) copy_str(e->slicer, sizeof e->slicer, q->h.slicer);
        if (e->layer_h <= 0) e->layer_h = q->h.layer_h;
        if (e->height <= 0) e->height = q->h.height;
        if (e->est_s <= 0) e->est_s = q->h.est_s;
        if (e->grams <= 0) e->grams = q->h.grams;
        sub_line(e);
        if (q->small && !e->thumb) { e->thumb = q->small; q->small = NULL; lv_image_set_src(e->img, e->thumb); }
        if (q->big) { img_free(e->thumb_big); e->thumb_big = q->big; q->big = NULL; }
        if (q->i == sel) detail_show(q->i);
    }
    img_free(q->small);
    img_free(q->big);
    ghead_free(&q->h);
    free(q);
}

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
    if (http_request(g_set.moonraker, "GET", path, NULL, NULL, 0, "bytes=-65536", 65536, &r) / 100 == 2)
        ghead_parse(r.body, r.len, &q->h);
    http_free(&r);
    q->small = thumb_dsc(&q->h, 56);
    q->big = thumb_dsc(&q->h, 112);
    uiq_post(head_done, q);
}

static void ask_head(int i)
{
    entry_t *e = &files[i];
    if (e->head_asked) return;
    e->head_asked = true;
    head_t *q = calloc(1, sizeof *q);
    if (!q) return;
    q->gen = gen;
    q->i = i;
    copy_str(q->path, sizeof q->path, e->path);
    work_submit(head_job, q);
}

static void ask_meta(int i)
{
    entry_t *e = &files[i];
    if (e->meta_asked) return;
    e->meta_asked = true;
    cJSON *p = cJSON_CreateObject();
    cJSON_AddStringToObject(p, "filename", e->path);
    moon_call("server.files.metadata", p, meta_cb, pack(gen, i));
}

// ---- list ----
static void row_cb(lv_event_t *e)
{
    int i, g = unpack(lv_event_get_user_data(e), &i);
    if (g != gen) return;
    sel = i;
    for (int k = 0; k < nfiles; k++) {
        if (k == i) lv_obj_add_state(files[k].row, LV_STATE_CHECKED);
        else lv_obj_remove_state(files[k].row, LV_STATE_CHECKED);
    }
    detail_show(i);
}

static int by_modified(const void *a, const void *b)
{
    const entry_t *x = a, *y = b;
    return x->modified < y->modified ? 1 : x->modified > y->modified ? -1 : 0;
}

static void list_cb(void *ud, const cJSON *res, const char *err)
{
    prof_mark("files list");
    (void)ud;
    listing = false;
    if (err) { ui_toast_fmt(true, "Files: %s", err); return; }
    char keep[256] = "";
    if (sel >= 0 && sel < nfiles) copy_str(keep, sizeof keep, files[sel].path);
    for (int i = 0; i < nfiles; i++) { img_free(files[i].thumb); img_free(files[i].thumb_big); }
    memset(files, 0, sizeof files);
    nfiles = 0;
    gen++;
    // collect everything, sort, keep the newest MAX_FILES
    int cap = cJSON_GetArraySize(res);
    entry_t *all = calloc((size_t)(cap ? cap : 1), sizeof *all);
    int n = 0;
    const cJSON *f;
    cJSON_ArrayForEach(f, res) {
        const char *path = jstr(f, "path", jstr(f, "filename", NULL));
        if (!path || !all) continue;
        size_t l = strlen(path);
        if (l < 6 || strcasecmp(path + l - 6, ".gcode")) continue;
        if (!strncmp(path, ".", 1) || strstr(path, "/.")) continue;   // hidden dirs (.thumbs)
        copy_str(all[n].path, sizeof all[n].path, path);
        all[n].size = jnum(f, "size", 0);
        all[n].modified = jnum(f, "modified", 0);
        n++;
    }
    if (all) qsort(all, (size_t)n, sizeof *all, by_modified);
    nfiles = n < MAX_FILES ? n : MAX_FILES;
    if (all) memcpy(files, all, (size_t)nfiles * sizeof *all);
    free(all);

    lv_obj_clean(list);
    sel = -1;
    int tw = layout("files.list").w - 22 - 12 - 84, lh16 = lv_font_get_line_height(F16);
    for (int i = 0; i < nfiles; i++) {
        entry_t *e = &files[i];
        lv_obj_t *r = lv_button_create(list);
        lv_obj_remove_style_all(r);
        lv_obj_set_size(r, LV_PCT(100), 70);
        lv_obj_set_style_radius(r, 9, 0);
        lv_obj_set_style_bg_opa(r, LV_OPA_COVER, 0);
        lv_obj_set_style_bg_color(r, lv_color_hex(C_PANEL), 0);
        lv_obj_set_style_bg_color(r, lv_color_hex(0x10303a), LV_STATE_CHECKED);
        lv_obj_set_style_bg_color(r, lv_color_hex(C_PANEL3), LV_STATE_PRESSED);
        lv_obj_set_style_border_width(r, 1, 0);
        lv_obj_set_style_border_color(r, lv_color_white(), 0);
        lv_obj_set_style_border_opa(r, OPA_LINE, 0);
        lv_obj_set_style_border_color(r, lv_color_hex(C_ACCENT), LV_STATE_CHECKED);
        lv_obj_set_style_border_opa(r, LV_OPA_COVER, LV_STATE_CHECKED);
        lv_obj_add_event_cb(r, row_cb, LV_EVENT_CLICKED, pack(gen, i));
        lv_obj_t *frame = mk_box(r);
        lv_obj_set_size(frame, 56, 56);
        lv_obj_set_pos(frame, 7, 6);
        lv_obj_set_style_bg_color(frame, lv_color_hex(C_BG_DEEP), 0);
        lv_obj_set_style_bg_opa(frame, LV_OPA_COVER, 0);
        lv_obj_set_style_radius(frame, 7, 0);
        e->img = lv_image_create(frame);
        lv_obj_center(e->img);
        // name: at most two lines, the second ends in an ellipsis; the size line goes under
        // the name's real height. Every row stays 70 px, so the list scrolls the same.
        const char *name = base_name(e->path);
        lv_obj_t *nm = mk_label(r, F16, C_TEXT, name);
        lv_point_t ts;
        lv_text_get_size(&ts, name, F16, 0, 0, tw, LV_TEXT_FLAG_NONE);
        int two = ts.y > lh16;
        lv_obj_set_size(nm, tw, two ? 2 * lh16 : lh16);
        lv_label_set_long_mode(nm, LV_LABEL_LONG_DOT);
        lv_obj_set_pos(nm, 74, two ? 5 : 10);
        fx_button(r);
        char sz[24];
        fmt_bytes(sz, sizeof sz, e->size);
        e->sub = mk_label(r, F14, C_MUTED, sz);
        lv_obj_set_pos(e->sub, 74, two ? 5 + 2 * lh16 + 2 : 38);
        label_clip(e->sub, tw);
        e->row = r;
        if (keep[0] && !strcmp(keep, e->path)) sel = i;
    }
    if (nfiles == 0) lv_obj_remove_flag(empty, LV_OBJ_FLAG_HIDDEN);
    else lv_obj_add_flag(empty, LV_OBJ_FLAG_HIDDEN);
    // metadata for the first screenfuls; thumbnails follow from each answer
    for (int i = 0; i < nfiles && i < 40; i++) ask_meta(i);
    if (sel < 0 && nfiles) sel = 0;
    if (sel >= 0) { lv_obj_add_state(files[sel].row, LV_STATE_CHECKED); detail_show(sel); }
    else detail_show(-1);
    // the home view previews the newest file until something prints
    if (nfiles) model_preview(files[0].path);
}

static void refresh(void)
{
    if (listing) return;
    listing = true;
    cJSON *p = cJSON_CreateObject();
    cJSON_AddStringToObject(p, "root", "gcodes");
    moon_call("server.files.list", p, list_cb, NULL);
}

// ---- detail ----
static void detail_thumb_cb(void *ud, lv_image_dsc_t *img)
{
    int i, g = unpack(ud, &i);
    if (g != gen || i != sel || !img) { img_free(img); return; }
    img_free(d_thumb);
    d_thumb = img;
    lv_image_set_src(d_img, img);
    lv_obj_remove_flag(d_img, LV_OBJ_FLAG_HIDDEN);
}

static void est_cb(void *ud, cJSON *json, const char *err)
{
    int i, g = unpack(ud, &i);
    if (g != est_gen || i != sel) return;
    cJSON_Delete(estimate);
    estimate = NULL;
    if (!json) {
        snprintf(est_text, sizeof est_text, "No estimate: %s", err);
        lbl_set(d_cost, est_text);
        lbl_color(d_cost, C_MUTED);
        lbl_set(d_warn, "");
        return;
    }
    estimate = cJSON_Duplicate(json, 1);
    const char *cur = jstr(json, "currency", "$");
    char tot[24], fil[24], en[24], gr[24], tm[24];
    fmt_money(tot, sizeof tot, cur, jnum(json, "cost", 0));
    fmt_money(fil, sizeof fil, cur, jnum(json, "filament_cost", 0));
    fmt_money(en, sizeof en, cur, jnum(json, "energy_cost", 0));
    fmt_grams(gr, sizeof gr, jnum(json, "g", 0));
    fmt_dur(tm, sizeof tm, jnum(json, "total_s", 0));
    snprintf(est_text, sizeof est_text, "%s\n" "filament %s (%s)\n" "power %s (%.2f kWh, %s)",
             tot, fil, gr, en, jnum(json, "kwh", 0), tm);
    lbl_set(d_cost, est_text);
    lbl_color(d_cost, C_TEXT);
    char w[300] = "";
    const cJSON *x;
    cJSON_ArrayForEach(x, cJSON_GetObjectItemCaseSensitive(json, "warnings")) {
        if (!cJSON_IsString(x)) continue;
        size_t l = strlen(w);
        snprintf(w + l, sizeof w - l, "%s%s", l ? "\n" : "", x->valuestring);
    }
    if (!w[0] && jnum(json, "factor_jobs", 0) > 0)
        snprintf(w, sizeof w, "time x%.2f from %d past prints", jnum(json, "time_factor", 1), (int)jnum(json, "factor_jobs", 0));
    lbl_set(d_warn, w);
}

static void detail_show(int i)
{
    printer_t p;
    state_get(&p);
    if (i < 0 || i >= nfiles) {
        lbl_set(d_name, "No file selected");
        lbl_set(d_info, "");
        lbl_set(d_cost, "");
        lbl_set(d_warn, "");
        lv_obj_add_flag(d_img, LV_OBJ_FLAG_HIDDEN);
        set_enabled(d_print, false);
        set_enabled(d_preview, false);
        return;
    }
    entry_t *e = &files[i];
    lbl_set(d_name, base_name(e->path));
    char sz[24], d[24], gr[24], info[300];
    fmt_bytes(sz, sizeof sz, e->size);
    fmt_dur(d, sizeof d, e->est_s);
    fmt_grams(gr, sizeof gr, e->grams);
    time_t mt = (time_t)e->modified;
    struct tm tm;
    localtime_r(&mt, &tm);
    char lh[48] = "", ht[32] = "";
    if (e->layer_h > 0) snprintf(lh, sizeof lh, "%.2f mm layers", e->layer_h);
    if (e->height > 0) snprintf(ht, sizeof ht, "%s%.1f mm tall", lh[0] ? ", " : "", e->height);
    snprintf(info, sizeof info, "%s   %04d-%02d-%02d %02d:%02d\n%s%s%s, %s\n%s%s",
             sz, tm.tm_year + 1900, tm.tm_mon + 1, tm.tm_mday, tm.tm_hour, tm.tm_min,
             e->slicer[0] ? e->slicer : "slicer unknown", e->est_s > 0 ? ", " : "", e->est_s > 0 ? d : "",
             e->grams > 0 ? gr : "-", lh, ht);
    lbl_set(d_info, info);
    static int last_sel = -1, last_gen = -1;
    if (last_sel != i || last_gen != gen) {
        last_sel = i;
        last_gen = gen;
        lv_obj_add_flag(d_img, LV_OBJ_FLAG_HIDDEN);
        img_free(d_thumb);
        d_thumb = NULL;
        lbl_set(d_cost, "Asking k2ctl for an estimate...");
        lbl_color(d_cost, C_MUTED);
        lbl_set(d_warn, "");
        est_gen = gen;
        k2ctl_estimate(g_set.moonraker, e->path, est_cb, pack(gen, i));
    }
    if (e->thumb_big && !d_thumb) {
        lv_image_set_src(d_img, e->thumb_big);       // owned by the entry, not d_thumb
        lv_obj_remove_flag(d_img, LV_OBJ_FLAG_HIDDEN);
    } else if (e->thumb_large[0] && !d_thumb) {
        char path[800];
        thumb_path(path, sizeof path, e, e->thumb_large);
        fetch_png(g_set.moonraker, path, 112, 112, detail_thumb_cb, pack(gen, i));
    }
    bool can = p.moon_up && !strcmp(p.klippy, "ready") && !ui_busy(&p);
    set_enabled(d_print, can);
    set_enabled(d_preview, true);
}

static void do_print(void *ud)
{
    int i, g = unpack(ud, &i);
    if (g != gen || i >= nfiles) return;
    model_preview(files[i].path);
    k2core_print_start(files[i].path);
    ui_show(SCR_HOME);
}

static void print_cb(lv_event_t *ev)
{
    if (sel < 0) return;
    char body[700];
    const entry_t *e = &files[sel];
    if (estimate) {
        snprintf(body, sizeof body, "%s\n\nEstimated cost %s\n\nThe printer heats up and homes before it starts.",
                 base_name(e->path), est_text);
    } else {
        snprintf(body, sizeof body, "%s\n\nNo cost estimate (k2ctl not reachable).\n\nThe printer heats up and homes before it starts.",
                 base_name(e->path));
    }
    ui_confirm("Start this print?", body, "Start print", false, do_print, pack(gen, sel));
}

static void preview_cb(lv_event_t *ev)
{
    if (sel < 0) return;
    model_preview(files[sel].path);
    ui_show(SCR_HOME);
}

void files_create(lv_obj_t *parent)
{
    lv_obj_t *lc = mk_card(parent);
    place(lc, "files.list");
    lv_obj_set_style_pad_all(lc, 6, 0);
    list = mk_box(lc);
    lv_obj_set_size(list, LV_PCT(100), LV_PCT(100));
    lv_obj_add_flag(list, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_scroll_dir(list, LV_DIR_VER);
    lv_obj_set_flex_flow(list, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(list, 6, 0);
    empty = mk_label(lc, F16, C_MUTED, "No gcode files on the printer");
    lv_obj_center(empty);

    lv_obj_t *dc = mk_card(parent);
    place(dc, "files.detail");
    rect_t r = layout("files.detail");
    lv_obj_t *frame = mk_box(dc);
    lv_obj_set_size(frame, 112, 112);
    lv_obj_set_style_bg_color(frame, lv_color_hex(C_BG_DEEP), 0);
    lv_obj_set_style_bg_opa(frame, LV_OPA_COVER, 0);
    lv_obj_set_style_radius(frame, 9, 0);
    d_img = lv_image_create(frame);
    lv_obj_center(d_img);
    d_name = mk_label(dc, F16, C_TEXT, "");
    lv_obj_set_pos(d_name, 122, 0);
    lv_obj_set_width(d_name, r.w - 22 - 122);
    lv_obj_set_height(d_name, 2 * lv_font_get_line_height(F16));   // two lines, then "..."
    lv_label_set_long_mode(d_name, LV_LABEL_LONG_DOT);
    d_info = mk_label(dc, F12, C_MUTED, "");
    lv_obj_set_pos(d_info, 122, 46);
    lv_obj_set_width(d_info, r.w - 22 - 122);
    lv_obj_t *ch = mk_micro(dc, "Cost estimate");
    lv_obj_set_pos(ch, 0, 122);
    d_cost = mk_label(dc, F16, C_TEXT, "");
    lv_obj_set_pos(d_cost, 0, 140);
    lv_obj_set_width(d_cost, r.w - 22);
    d_warn = mk_label(dc, F12, C_WARN, "");
    lv_obj_set_pos(d_warn, 0, 206);
    lv_obj_set_width(d_warn, r.w - 22);
    lv_label_set_long_mode(d_warn, LV_LABEL_LONG_DOT);
    lv_obj_set_height(d_warn, 32);
    d_preview = mk_btn(dc, LV_SYMBOL_EYE_OPEN, "Preview", BTN_NORMAL);
    lv_obj_set_size(d_preview, (r.w - 22 - 10) * 2 / 5, 56);
    lv_obj_align(d_preview, LV_ALIGN_BOTTOM_LEFT, 0, 0);
    lv_obj_add_event_cb(d_preview, preview_cb, LV_EVENT_CLICKED, NULL);
    d_print = mk_btn(dc, LV_SYMBOL_PLAY, "Print", BTN_PRIMARY);
    lv_obj_set_size(d_print, (r.w - 22 - 10) * 3 / 5, 56);
    lv_obj_align(d_print, LV_ALIGN_BOTTOM_RIGHT, 0, 0);
    lv_obj_add_event_cb(d_print, print_cb, LV_EVENT_CLICKED, NULL);
    d_hint = NULL;
    // rebuilt after a rotation change: ask again
    seen_seq = (uint32_t)-1;
    nfiles = 0;
    sel = -1;
    detail_show(-1);
}

void files_show(void) { refresh(); }

void files_update(const printer_t *p)
{
    if (sel >= 0) {
        bool can = p->moon_up && !strcmp(p->klippy, "ready") && !ui_busy(p);
        set_enabled(d_print, can);
    }
}

// Runs on every UI tick: keeps the list fresh so the home view has a file to preview.
void files_poll(const printer_t *p)
{
    if (p->moon_up && (!moon_was_up || p->files_seq != seen_seq)) {
        seen_seq = p->files_seq;
        refresh();
    }
    moon_was_up = p->moon_up;
}

void files_select_index(int i)
{
    if (i < 0 || i >= nfiles) return;
    sel = i;
    for (int k = 0; k < nfiles; k++) {
        if (k == i) lv_obj_add_state(files[k].row, LV_STATE_CHECKED);
        else lv_obj_remove_state(files[k].row, LV_STATE_CHECKED);
    }
    detail_show(i);
}
