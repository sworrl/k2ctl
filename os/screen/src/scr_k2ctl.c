// k2ctl: where to open its web UI (address and a QR code for a phone), whether it is
// running and which version, and k2ctl's own settings changed through its API:
// cost settings (GET/POST /api/costs/settings), chamber exhaust threshold
// (POST /api/chamber), fans (/api/fans, /api/fans/recommended), light (/api/light),
// CFS bay profiles (/api/profiles, /api/cfs/{box}/{slot}/material).
#include "ui.h"
#include "k2ctl.h"
#include <ifaddrs.h>
#include <netinet/in.h>
#include <arpa/inet.h>
#include <net/if.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

void fans_recommended(void);
void costs_invalidate(void);

static lv_obj_t *qr, *url_lbl, *https_lbl, *dot, *state_lbl, *thr_val, *light_sw, *ctl_btns[6];
static char url[128];

// First IPv4 address that isn't loopback; wlan and eth first.
static void local_ip(char *out, size_t n)
{
    copy_str(out, n, "");
    struct ifaddrs *ifs, *i;
    if (getifaddrs(&ifs) != 0) return;
    int best = 0;
    for (i = ifs; i; i = i->ifa_next) {
        if (!i->ifa_addr || i->ifa_addr->sa_family != AF_INET || (i->ifa_flags & IFF_LOOPBACK)) continue;
        int score = !strncmp(i->ifa_name, "wlan", 4) || !strncmp(i->ifa_name, "eth", 3) || !strncmp(i->ifa_name, "en", 2) ? 2 : 1;
        if (score <= best) continue;
        best = score;
        inet_ntop(AF_INET, &((struct sockaddr_in *)i->ifa_addr)->sin_addr, out, (socklen_t)n);
    }
    freeifaddrs(ifs);
}

static void make_url(void)
{
    char ip[64];
    const char *port = strrchr(g_set.k2ctl, ':');
    local_ip(ip, sizeof ip);
    snprintf(url, sizeof url, "http://%s%s", ip[0] ? ip : "printer", port ? port : ":8085");
}

// ---- chamber threshold ----
static void thr_done(void *ud, cJSON *json, const char *err)
{
    if (err) ui_toast_fmt(true, "Exhaust threshold: %s", err);
    else ui_toast_fmt(false, "Exhaust fan now runs above %d" DEG "C", (int)(intptr_t)ud);
}

static void thr_set(void *ud, double v)
{
    char b[48];
    snprintf(b, sizeof b, "{\"fan_threshold\":%d}", (int)v);
    k2ctl_request("POST", "/api/chamber", b, thr_done, (void *)(intptr_t)(int)v);
    printer_t *p = state_lock();
    p->chamber_threshold = (float)v;
    state_unlock();
}

static void thr_cb(lv_event_t *e)
{
    printer_t p;
    state_get(&p);
    ui_edit_number("Chamber exhaust above, " DEG "C (0 = off)", p.chamber_threshold, 0, 80, 0, thr_set, NULL);
}

// ---- cost settings editor ----
typedef struct { const char *key, *label; double max; int dec; } costfield_t;
static const costfield_t CF[] = {
    { "kwh_price",  "Electricity per kWh",            100, 3 },
    { "default_kg", "Spool price per kg, fallback",   500, 2 },
    { "hotend_w",   "Hotend heater, W",               500, 0 },
    { "bed_w",      "Bed heater, W at full power",   2000, 0 },
    { "base_w",     "Base load, W",                   500, 0 },
    { "ambient_c",  "Room temperature, " DEG "C",      50, 0 },
};
static cJSON *costset;            // last GET /api/costs/settings
static lv_obj_t *cost_modal;

static void costs_fill(void);

static void cost_saved(void *ud, cJSON *json, const char *err)
{
    if (err) { ui_toast_fmt(true, "Prices: %s", err); return; }
    cJSON_Delete(costset);
    costset = cJSON_Duplicate(json, 1);
    ui_toast_fmt(false, "Saved. k2ctl repriced every past job.");
    costs_invalidate();
    costs_fill();
}

static void cost_field_set(void *ud, double v)
{
    intptr_t k = (intptr_t)ud;
    cJSON *o = cJSON_CreateObject();
    if (k >= 0) {
        cJSON_AddNumberToObject(o, CF[k].key, v);
    } else {
        // a spool price: k2ctl takes the whole table (0 removes a type)
        int t = (int)(-k - 1);
        const cJSON *tab = cJSON_GetObjectItemCaseSensitive(costset, "price_per_kg");
        cJSON *nt = cJSON_Duplicate(tab, 1);
        cJSON *item = cJSON_GetArrayItem(nt, t);
        if (item) cJSON_SetNumberValue(item, v);
        cJSON_AddItemToObject(o, "price_per_kg", nt);
    }
    char *b = cJSON_PrintUnformatted(o);
    cJSON_Delete(o);
    k2ctl_request("POST", "/api/costs/settings", b, cost_saved, NULL);
    free(b);
}

static void cost_row_cb(lv_event_t *e)
{
    intptr_t k = (intptr_t)lv_event_get_user_data(e);
    if (k >= 0) {
        ui_edit_number(CF[k].label, jnum(costset, CF[k].key, 0), 0, CF[k].max, CF[k].dec, cost_field_set, (void *)k);
    } else {
        const cJSON *it = cJSON_GetArrayItem(cJSON_GetObjectItemCaseSensitive(costset, "price_per_kg"), (int)(-k - 1));
        char t[64];
        snprintf(t, sizeof t, "%s spool price per kg (0 removes it)", it ? it->string : "?");
        ui_edit_number(t, it ? it->valuedouble : 0, 0, 500, 2, cost_field_set, (void *)k);
    }
}

static lv_obj_t *cost_body;

static void cost_row(lv_obj_t *parent, const char *label, const char *value, intptr_t key)
{
    lv_obj_t *r = mk_btn(parent, NULL, NULL, BTN_NORMAL);
    lv_obj_set_size(r, LV_PCT(100), 46);
    lv_obj_t *l = lv_obj_get_child(r, 0);
    lbl_set(l, label);
    lv_obj_align(l, LV_ALIGN_LEFT_MID, 0, 0);
    lv_obj_set_style_text_font(l, F14, 0);
    lv_obj_t *v = mk_label(r, F16, C_ACCENT, value);
    lv_obj_align(v, LV_ALIGN_RIGHT_MID, 0, 0);
    lv_obj_add_event_cb(r, cost_row_cb, LV_EVENT_CLICKED, (void *)key);
}

static void costs_fill(void)
{
    if (!cost_modal || !cost_body) return;
    lv_obj_clean(cost_body);
    const char *cur = jstr(costset, "currency", "$");
    char v[48];
    for (size_t k = 0; k < sizeof CF / sizeof CF[0]; k++) {
        double x = jnum(costset, CF[k].key, 0);
        if (!strcmp(CF[k].key, "kwh_price") || !strcmp(CF[k].key, "default_kg")) fmt_money(v, sizeof v, cur, x);
        else snprintf(v, sizeof v, "%.*f", CF[k].dec, x);
        cost_row(cost_body, CF[k].label, v, (intptr_t)k);
    }
    mk_micro(cost_body, "Spool price per kg by type");
    const cJSON *it;
    int t = 0;
    cJSON_ArrayForEach(it, cJSON_GetObjectItemCaseSensitive(costset, "price_per_kg")) {
        fmt_money(v, sizeof v, cur, it->valuedouble);
        cost_row(cost_body, it->string, v, -(intptr_t)(t + 1));
        t++;
    }
    lv_obj_t *n = mk_label(cost_body, F12, C_DIM, "Every past job is repriced when a value is saved. Currency and new "
                                                  "material types are set in k2ctl's web UI.");
    lv_obj_set_width(n, LV_PCT(100));
    lv_label_set_long_mode(n, LV_LABEL_LONG_WRAP);
}

static void cost_loaded(void *ud, cJSON *json, const char *err)
{
    if (!json) { ui_toast_fmt(true, "Prices: %s", err); return; }
    cJSON_Delete(costset);
    costset = cJSON_Duplicate(json, 1);
    costs_fill();
}

static void cost_modal_gone(lv_event_t *e) { cost_modal = NULL; cost_body = NULL; }

void k2ctl_open_costs(void)
{
    cost_modal = ui_modal("Prices and power (k2ctl)", 560, 440, &cost_body);
    lv_obj_add_event_cb(cost_modal, cost_modal_gone, LV_EVENT_DELETE, NULL);
    lv_obj_add_flag(cost_body, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_flex_flow(cost_body, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(cost_body, 6, 0);
    if (costset) costs_fill();
    else mk_label(cost_body, F16, C_MUTED, "Loading...");
    k2ctl_request("GET", "/api/costs/settings", NULL, cost_loaded, NULL);
}

// ---- other controls ----
static void light_cb(lv_event_t *e)
{
    bool on = lv_obj_has_state(light_sw, LV_STATE_CHECKED);
    k2ctl_set_light(on);
    printer_t *p = state_lock();
    p->light = on;
    state_unlock();
}

static void reload_done(void *ud, cJSON *json, const char *err)
{
    if (err) ui_toast_fmt(true, "Profiles: %s", err);
    else ui_toast_fmt(false, "Profile catalog reloaded: %d profiles", (int)jnum(json, "count", 0));
}

static void act_cb(lv_event_t *e)
{
    switch ((int)(intptr_t)lv_event_get_user_data(e)) {
    case 0: k2ctl_open_costs(); break;
    case 1: ui_show(SCR_FANS); break;
    case 2: fans_recommended(); break;
    case 3: ui_show(SCR_CFS); break;
    case 4: k2ctl_request("POST", "/api/profiles/reload", "{}", reload_done, NULL); break;
    default: break;
    }
}

void k2ctl_create(lv_obj_t *parent)
{
    lv_obj_t *l = mk_card(parent);
    place(l, "k2ctl.link");
    rect_t r = layout("k2ctl.link");
    bool narrow = layout_portrait();
    mk_micro(l, "Open k2ctl on a phone");
    int qs = narrow ? 170 : 200;
    lv_obj_t *qbg = mk_box(l);
    lv_obj_set_size(qbg, qs + 16, qs + 16);
    lv_obj_set_style_bg_opa(qbg, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(qbg, lv_color_white(), 0);
    lv_obj_set_style_radius(qbg, 9, 0);
    if (narrow) lv_obj_set_pos(qbg, 0, 22);
    else lv_obj_align(qbg, LV_ALIGN_TOP_MID, 0, 22);
    qr = lv_qrcode_create(qbg);
    lv_qrcode_set_size(qr, qs);
    lv_qrcode_set_dark_color(qr, lv_color_hex(C_BG_DEEP));
    lv_qrcode_set_light_color(qr, lv_color_white());
    lv_obj_center(qr);
    int tx = narrow ? qs + 30 : 0, ty = narrow ? 30 : qs + 48, tw = narrow ? r.w - 22 - tx : r.w - 22;
    url_lbl = mk_label(l, F20, C_ACCENT, "");
    lv_obj_set_pos(url_lbl, tx, ty);
    lv_obj_set_width(url_lbl, tw);
    lv_label_set_long_mode(url_lbl, LV_LABEL_LONG_WRAP);
    https_lbl = mk_label(l, F14, C_MUTED, "");
    lv_obj_set_pos(https_lbl, tx, ty + 30);
    lv_obj_set_width(https_lbl, tw);
    lv_label_set_long_mode(https_lbl, LV_LABEL_LONG_WRAP);
    dot = mk_dot(l);
    lv_obj_set_pos(dot, tx, ty + 60);
    state_lbl = mk_label(l, F14, C_TEXT, "");
    lv_obj_set_pos(state_lbl, tx + 16, ty + 55);
    url[0] = 0;

    lv_obj_t *c = mk_card(parent);
    place(c, "k2ctl.ctrl");
    lv_obj_set_flex_flow(c, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(c, 6, 0);
    mk_micro(c, "k2ctl settings");
    lv_obj_t *row = mk_box(c);
    lv_obj_set_size(row, LV_PCT(100), 48);
    lv_obj_t *ll = mk_label(row, F16, C_TEXT, "Chamber exhaust above");
    lv_obj_align(ll, LV_ALIGN_LEFT_MID, 0, 0);
    lv_obj_t *tb = mk_btn(row, NULL, NULL, BTN_NORMAL);
    lv_obj_set_size(tb, 120, 44);
    lv_obj_align(tb, LV_ALIGN_RIGHT_MID, 0, 0);
    thr_val = lv_obj_get_child(tb, 0);
    lv_obj_add_event_cb(tb, thr_cb, LV_EVENT_CLICKED, NULL);
    ctl_btns[5] = tb;
    row = mk_box(c);
    lv_obj_set_size(row, LV_PCT(100), 44);
    ll = mk_label(row, F16, C_TEXT, "Chamber light");
    lv_obj_align(ll, LV_ALIGN_LEFT_MID, 0, 0);
    light_sw = lv_switch_create(row);
    lv_obj_set_size(light_sw, 70, 36);
    lv_obj_align(light_sw, LV_ALIGN_RIGHT_MID, -25, 0);
    lv_obj_add_event_cb(light_sw, light_cb, LV_EVENT_VALUE_CHANGED, NULL);

    lv_obj_t *grid = mk_box(c);
    lv_obj_set_size(grid, LV_PCT(100), LV_SIZE_CONTENT);
    lv_obj_set_flex_flow(grid, LV_FLEX_FLOW_ROW_WRAP);
    lv_obj_set_style_pad_gap(grid, 8, 0);
    const char *names[5] = { "Prices and power", "Fans", "Recommended fans", "CFS bay profiles", "Reload profiles" };
    const char *icons[5] = { LV_SYMBOL_EDIT, LV_SYMBOL_REFRESH, LV_SYMBOL_OK, LV_SYMBOL_LIST, LV_SYMBOL_LOOP };
    for (int i = 0; i < 5; i++) {
        lv_obj_t *b = mk_btn(grid, icons[i], names[i], i == 0 ? BTN_PRIMARY : BTN_NORMAL);
        lv_obj_set_size(b, LV_PCT(48), 52);
        lv_obj_set_style_text_font(b, F14, 0);
        lv_obj_add_event_cb(b, act_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
        ctl_btns[i] = b;
    }
}

void k2ctl_show(void)
{
    // the QR code is only regenerated when the address changed
    static char shown[128];
    static lv_obj_t *for_qr;
    make_url();
    if (strcmp(shown, url) || for_qr != qr) {
        copy_str(shown, sizeof shown, url);
        for_qr = qr;
        prof_mark("qr code");
        lv_qrcode_update(qr, url, (uint32_t)strlen(url));
    }
}

void k2ctl_update(const printer_t *p)
{
    if (!url[0]) k2ctl_show();
    lbl_set(url_lbl, url);
    char b[200];
    if (g_set.k2ctl_https[0]) snprintf(b, sizeof b, "also %s", g_set.k2ctl_https);
    else snprintf(b, sizeof b, "HTTPS name: none set (Settings)");
    lbl_set(https_lbl, b);
    dot_set(dot, p->k2ctl_up);
    if (p->k2ctl_up) snprintf(b, sizeof b, "running, version %s", p->k2ctl_version[0] ? p->k2ctl_version : "?");
    else snprintf(b, sizeof b, "not reachable on %s", g_set.k2ctl);
    lbl_set(state_lbl, b);
    if (p->chamber_threshold > 0) snprintf(b, sizeof b, "%.0f" DEG "C " LV_SYMBOL_EDIT, (double)p->chamber_threshold);
    else snprintf(b, sizeof b, "off " LV_SYMBOL_EDIT);
    lbl_set(thr_val, b);
    if (p->light) lv_obj_add_state(light_sw, LV_STATE_CHECKED);
    else lv_obj_remove_state(light_sw, LV_STATE_CHECKED);
    set_enabled(light_sw, p->k2ctl_up);
    for (int i = 0; i < 6; i++) if (ctl_btns[i] && i != 1 && i != 3) set_enabled(ctl_btns[i], p->k2ctl_up);
}
