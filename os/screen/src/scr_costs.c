// Costs: every past print from k2ctl's ledger (GET /api/jobs) with filament and
// electricity cost, totals on top, details per job.
#include "ui.h"
#include "k2ctl.h"
#include "net.h"
#include "fx.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#define MAX_JOBS 60

static lv_obj_t *tot_all, *tot_fil, *tot_en, *tot_waste, *tot_head, *list, *msg;
static cJSON *ledger;                       // last /api/jobs answer
static lv_image_dsc_t *thumbs[MAX_JOBS];
static lv_obj_t *imgs[MAX_JOBS];
static int gen;
static uint32_t loaded_at;
static bool loading;

static const char *status_word(const char *s)
{
    if (!strcmp(s, "completed")) return "done";
    if (!strcmp(s, "in_progress")) return "printing";
    if (!strcmp(s, "klippy_shutdown")) return "shutdown";
    if (!strcmp(s, "klippy_disconnect")) return "disconnect";
    return s;
}

static void day(char *out, size_t n, double t)
{
    time_t tt = (time_t)t;
    struct tm tm;
    localtime_r(&tt, &tm);
    snprintf(out, n, "%04d-%02d-%02d %02d:%02d", tm.tm_year + 1900, tm.tm_mon + 1, tm.tm_mday, tm.tm_hour, tm.tm_min);
}

static void thumb_cb(void *ud, lv_image_dsc_t *img)
{
    intptr_t u = (intptr_t)ud;
    int g = (int)(u >> 8), i = (int)(u & 255);
    if (g != gen || !img || i >= MAX_JOBS || !imgs[i]) { img_free(img); return; }
    img_free(thumbs[i]);
    thumbs[i] = img;
    lv_image_set_src(imgs[i], img);
}

static void open_job(int i);
static void row_cb(lv_event_t *e) { open_job((int)(intptr_t)lv_event_get_user_data(e)); }

static void fill(void)
{
    prof_mark("costs list");
    gen++;
    lv_obj_clean(list);
    for (int i = 0; i < MAX_JOBS; i++) { img_free(thumbs[i]); thumbs[i] = NULL; imgs[i] = NULL; }
    const cJSON *set = cJSON_GetObjectItemCaseSensitive(ledger, "settings");
    const cJSON *tot = cJSON_GetObjectItemCaseSensitive(ledger, "totals");
    const cJSON *jobs = cJSON_GetObjectItemCaseSensitive(ledger, "jobs");
    const char *cur = jstr(set, "currency", "$");
    char a[32], b[32], c[160];
    fmt_money(a, sizeof a, cur, jnum(tot, "cost", 0));
    lbl_set(tot_all, a);
    fmt_money(a, sizeof a, cur, jnum(tot, "filament_cost", 0));
    fmt_grams(b, sizeof b, jnum(tot, "g", 0));
    snprintf(c, sizeof c, "%s  (%s)", a, b);
    lbl_set(tot_fil, c);
    fmt_money(a, sizeof a, cur, jnum(tot, "energy_cost", 0));
    snprintf(c, sizeof c, "%s  (%.1f kWh)", a, jnum(tot, "kwh", 0));
    lbl_set(tot_en, c);
    double waste = 0;
    const cJSON *j;
    cJSON_ArrayForEach(j, jobs) {
        const char *s = jstr(j, "status", "");
        if (strcmp(s, "completed") && strcmp(s, "in_progress")) waste += jnum(j, "cost", 0);
    }
    fmt_money(a, sizeof a, cur, waste);
    lbl_set(tot_waste, a);
    snprintf(c, sizeof c, "ALL PRINTS   %d jobs, %.0f h on the printer", (int)jnum(tot, "jobs", 0), jnum(tot, "hours", 0));
    lbl_set(tot_head, c);

    // newest first (the ledger is already sorted by k2ctl, sort again to be sure)
    int n = cJSON_GetArraySize(jobs);
    int *order = malloc(sizeof(int) * (size_t)(n ? n : 1));
    for (int i = 0; i < n; i++) order[i] = i;
    for (int i = 1; i < n; i++) {
        int k = order[i], m = i;
        double sk = jnum(cJSON_GetArrayItem(jobs, k), "start", 0);
        while (m > 0 && jnum(cJSON_GetArrayItem(jobs, order[m - 1]), "start", 0) < sk) { order[m] = order[m - 1]; m--; }
        order[m] = k;
    }
    int shown = n < MAX_JOBS ? n : MAX_JOBS;
    bool narrow = layout_portrait();
    for (int r = 0; r < shown; r++) {
        int idx = order[r];
        j = cJSON_GetArrayItem(jobs, idx);
        lv_obj_t *row = lv_button_create(list);
        lv_obj_remove_style_all(row);
        lv_obj_set_size(row, LV_PCT(100), 64);
        lv_obj_set_style_radius(row, 9, 0);
        lv_obj_set_style_bg_opa(row, LV_OPA_COVER, 0);
        lv_obj_set_style_bg_color(row, lv_color_hex(C_PANEL), 0);
        lv_obj_set_style_bg_color(row, lv_color_hex(C_PANEL3), LV_STATE_PRESSED);
        lv_obj_set_style_border_width(row, 1, 0);
        lv_obj_set_style_border_color(row, lv_color_white(), 0);
        lv_obj_set_style_border_opa(row, OPA_LINE, 0);
        lv_obj_add_event_cb(row, row_cb, LV_EVENT_CLICKED, (void *)(intptr_t)idx);
        lv_obj_t *fr = mk_box(row);
        lv_obj_set_size(fr, 52, 52);
        lv_obj_set_pos(fr, 6, 6);
        lv_obj_set_style_radius(fr, 7, 0);
        lv_obj_set_style_bg_opa(fr, LV_OPA_COVER, 0);
        // no thumbnail: a tile in the first filament's color, like the dashboard
        const cJSON *m0 = cJSON_GetArrayItem(cJSON_GetObjectItemCaseSensitive(j, "materials"), 0);
        lv_obj_set_style_bg_color(fr, lv_color_hex(m0 ? parse_hex_color(jstr(m0, "color", NULL), C_PANEL3) : C_PANEL3), 0);
        lv_obj_set_style_bg_opa(fr, m0 ? 120 : LV_OPA_COVER, 0);
        imgs[r] = lv_image_create(fr);
        lv_obj_center(imgs[r]);
        if (jbool(j, "thumb", false)) {
            char path[200], esc[160];
            url_path_escape(esc, sizeof esc, jstr(j, "id", ""));
            snprintf(path, sizeof path, "/api/jobs/%s/thumb", esc);
            fetch_png(g_set.k2ctl, path, 52, 52, thumb_cb, (void *)(intptr_t)(gen << 8 | r));
        }
        const char *title = jstr(j, "title", "");
        lv_obj_t *t = mk_label(row, F16, C_TEXT, title[0] ? title : base_name(jstr(j, "file", "")));
        lv_obj_set_pos(t, 68, 8);
        label_clip(t, narrow ? 230 : 500);
        // line 2: types, weight, time, day
        char types[64] = "", g[24], d[24], dd[24], line[200];
        const cJSON *m;
        cJSON_ArrayForEach(m, cJSON_GetObjectItemCaseSensitive(j, "materials")) {
            const char *ty = jstr(m, "type", "");
            if (!strstr(types, ty) && strlen(types) + strlen(ty) + 4 < sizeof types)
                snprintf(types + strlen(types), sizeof types - strlen(types), "%s%s", types[0] ? " + " : "", ty);
        }
        fmt_grams(g, sizeof g, jnum(j, "g", 0));
        fmt_dur(d, sizeof d, jnum(j, "total_s", 0));
        day(dd, sizeof dd, jnum(j, "start", 0));
        if (narrow) snprintf(line, sizeof line, "%s  %s  %s", types, g, d);
        else snprintf(line, sizeof line, "%s   %s   %s   %s   %.2f kWh", dd, types, g, d, jnum(j, "kwh", 0));
        lv_obj_t *l2 = mk_label(row, F12, C_MUTED, line);
        lv_obj_set_pos(l2, 68, 36);
        label_clip(l2, narrow ? 230 : 520);
        fx_button(row);
        lv_obj_t *pill = mk_pill(row);
        pill_set(pill, status_word(jstr(j, "status", "")));
        lv_obj_align(pill, LV_ALIGN_RIGHT_MID, narrow ? -88 : -110, 0);
        fmt_money(a, sizeof a, cur, jnum(j, "cost", 0));
        lv_obj_t *cost = mk_label(row, F20, C_TEXT, a);
        lv_obj_align(cost, LV_ALIGN_RIGHT_MID, -10, 0);
    }
    free(order);
    lbl_set(msg, n ? "" : "No prints in the ledger yet.");
}

static void jobs_cb(void *ud, cJSON *json, const char *err)
{
    (void)ud;
    loading = false;
    if (!json) { lbl_set(msg, err); return; }
    cJSON_Delete(ledger);
    ledger = cJSON_Duplicate(json, 1);
    loaded_at = now_ms();
    fill();
}

static void reload(void)
{
    if (loading) return;
    loading = true;
    if (!ledger) lbl_set(msg, "Loading the print ledger from k2ctl...");
    k2ctl_jobs(jobs_cb, NULL);
}

static void open_job(int idx)
{
    const cJSON *j = cJSON_GetArrayItem(cJSON_GetObjectItemCaseSensitive(ledger, "jobs"), idx);
    if (!j) return;
    const char *cur = jstr(cJSON_GetObjectItemCaseSensitive(ledger, "settings"), "currency", "$");
    lv_obj_t *body;
    const char *title = jstr(j, "title", "");
    ui_modal(title[0] ? title : base_name(jstr(j, "file", "")), 640, 420, &body);
    lv_obj_add_flag(body, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_flex_flow(body, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(body, 4, 0);
    char a[32], b[32], c[32], d[32], line[300];
    fmt_money(a, sizeof a, cur, jnum(j, "cost", 0));
    lv_obj_t *big = mk_label(body, F28, C_ACCENT, a);
    (void)big;
    day(b, sizeof b, jnum(j, "start", 0));
    fmt_dur(c, sizeof c, jnum(j, "total_s", 0));
    snprintf(line, sizeof line, "%s, started %s, %s on the printer", status_word(jstr(j, "status", "")), b, c);
    mk_label(body, F14, C_TEXT, line);
    fmt_money(a, sizeof a, cur, jnum(j, "filament_cost", 0));
    fmt_grams(b, sizeof b, jnum(j, "g", 0));
    snprintf(line, sizeof line, "Filament: %.2f m, %s, %s", jnum(j, "filament_mm", 0) / 1000, b, a);
    mk_label(body, F14, C_TEXT, line);
    double kwh = jnum(j, "kwh", 0), ts = jnum(j, "total_s", 0);
    fmt_money(a, sizeof a, cur, jnum(j, "energy_cost", 0));
    fmt_money(d, sizeof d, cur, jnum(cJSON_GetObjectItemCaseSensitive(ledger, "settings"), "kwh_price", 0));
    snprintf(line, sizeof line, "Electricity: %.2f kWh at %s, %s (about %.0f W average)", kwh, d, a, ts > 0 ? kwh * 3.6e6 / ts : 0);
    mk_label(body, F14, C_TEXT, line);
    double mp = jnum(j, "measured_pct", 0);
    snprintf(line, sizeof line, "Power basis: %s", mp >= 99 ? "metered" : mp > 0 ? "partly metered, rest estimated" : "estimated from bed and nozzle temperatures");
    mk_label(body, F14, C_MUTED, line);
    snprintf(line, sizeof line, "Temperatures: nozzle %.0f" DEG ", bed %.0f" DEG, jnum(j, "nozzle_c", 0), jnum(j, "bed_c", 0));
    mk_label(body, F14, C_MUTED, line);
    snprintf(line, sizeof line, "File: %s%s", jstr(j, "file", ""), jbool(j, "exists", true) ? "" : " (deleted)");
    lv_obj_t *fl = mk_label(body, F12, C_DIM, line);
    lv_obj_set_width(fl, LV_PCT(100));
    lv_label_set_long_mode(fl, LV_LABEL_LONG_WRAP);
    mk_micro(body, "Materials");
    const cJSON *m;
    cJSON_ArrayForEach(m, cJSON_GetObjectItemCaseSensitive(j, "materials")) {
        lv_obj_t *r = mk_box(body);
        lv_obj_set_size(r, LV_PCT(100), 28);
        lv_obj_t *s = mk_swatch(r, 16, parse_hex_color(jstr(m, "color", NULL), C_DIM));
        lv_obj_align(s, LV_ALIGN_LEFT_MID, 0, 0);
        fmt_grams(b, sizeof b, jnum(m, "g", 0));
        fmt_money(c, sizeof c, cur, jnum(m, "price_kg", 0));
        fmt_money(d, sizeof d, cur, jnum(m, "cost", 0));
        snprintf(line, sizeof line, "%s %s   %s at %s/kg   %s", jstr(m, "type", ""), jstr(m, "name", ""), b, c, d);
        lv_obj_t *l = mk_label(r, F14, C_TEXT, line);
        lv_obj_align(l, LV_ALIGN_LEFT_MID, 24, 0);
    }
}

void costs_open_index(int r)
{
    // r-th row as shown (newest first)
    const cJSON *jobs = cJSON_GetObjectItemCaseSensitive(ledger, "jobs");
    int n = cJSON_GetArraySize(jobs), best = -1;
    double prev = 1e18;
    for (int k = 0; k <= r; k++) {
        double top = -1;
        best = -1;
        for (int i = 0; i < n; i++) {
            double s = jnum(cJSON_GetArrayItem(jobs, i), "start", 0);
            if (s < prev && s > top) { top = s; best = i; }
        }
        prev = top;
    }
    if (best >= 0) open_job(best);
}

static void prices_cb(lv_event_t *e) { k2ctl_open_costs(); }

void costs_create(lv_obj_t *parent)
{
    lv_obj_t *t = mk_card(parent);
    place(t, "costs.totals");
    bool narrow = layout_portrait();
    tot_head = mk_label(t, F12, C_DIM, "ALL PRINTS");
    lv_obj_set_style_text_letter_space(tot_head, 1, 0);
    lv_obj_set_pos(tot_head, 0, 0);
    tot_all = mk_label(t, F28, C_ACCENT, "-");
    lv_obj_set_pos(tot_all, 0, 18);
    const char *nm[3] = { "filament", "electricity", "failed prints" };
    lv_obj_t **v[3] = { &tot_fil, &tot_en, &tot_waste };
    for (int i = 0; i < 3; i++) {
        int x = narrow ? (i == 2 ? 0 : 150 + i * 150) : 170 + i * 165;
        int y = narrow && i == 2 ? 62 : 18;
        if (narrow && i < 2) x = 160 + i * 150, y = 18;
        lv_obj_t *l = mk_micro(t, nm[i]);
        lv_obj_set_pos(l, x, y);
        *v[i] = mk_label(t, F16, C_TEXT, "-");
        lv_obj_set_pos(*v[i], x, y + 16);
    }
    lv_obj_t *pb = mk_btn(t, LV_SYMBOL_EDIT, "Prices", BTN_NORMAL);
    lv_obj_set_size(pb, 110, 44);
    lv_obj_align(pb, narrow ? LV_ALIGN_BOTTOM_RIGHT : LV_ALIGN_RIGHT_MID, 0, 0);
    lv_obj_add_event_cb(pb, prices_cb, LV_EVENT_CLICKED, NULL);

    lv_obj_t *lc = mk_card(parent);
    place(lc, "costs.list");
    lv_obj_set_style_pad_all(lc, 6, 0);
    list = mk_box(lc);
    lv_obj_set_size(list, LV_PCT(100), LV_PCT(100));
    lv_obj_add_flag(list, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_scroll_dir(list, LV_DIR_VER);
    lv_obj_set_flex_flow(list, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(list, 6, 0);
    msg = mk_label(lc, F16, C_MUTED, "");
    lv_obj_center(msg);
    if (ledger) fill();
}

void costs_show(void) { reload(); }

void costs_update(const printer_t *p)
{
    // a running print changes the ledger; refresh every 30 s while this is open
    if (ledger && now_ms() - loaded_at > (ui_busy(p) ? 15000u : 60000u)) reload();
}

// After a price change, k2ctl reprices every job; show the new numbers.
void costs_invalidate(void) { loaded_at = 0; if (ledger) reload(); }
