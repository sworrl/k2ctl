// The shell around every screen: status bar on top, navigation at the bottom, screens in
// between. Screens are built once and hidden; a 200 ms timer feeds the visible one the
// latest printer state.
#include "ui.h"
#include "hal.h"
#include "k2core.h"
#include "k2ctl.h"
#include "fx.h"
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>
#include <time.h>

typedef struct {
    const char *name;
    const char *icon;
    void (*create)(lv_obj_t *parent);
    void (*update)(const printer_t *p);
    void (*show)(void);
} scr_def_t;

static const scr_def_t SCREENS[SCR_COUNT] = {
    [SCR_HOME]     = { "Home",     LV_SYMBOL_HOME,      home_create,     home_update,     NULL },
    [SCR_FILES]    = { "Files",    LV_SYMBOL_DIRECTORY, files_create,    files_update,    files_show },
    [SCR_TEMPS]    = { "Temps",    LV_SYMBOL_CHARGE,    temps_create,    temps_update,    NULL },
    [SCR_MOVE]     = { "Move",     LV_SYMBOL_GPS,       move_create,     move_update,     NULL },
    [SCR_CFS]      = { "CFS",      LV_SYMBOL_LIST,      cfs_create,      cfs_update,      NULL },
    [SCR_FANS]     = { "Fans",     LV_SYMBOL_REFRESH,   fans_create,     fans_update,     NULL },
    [SCR_COSTS]    = { "Costs",    LV_SYMBOL_FILE,      costs_create,    costs_update,    costs_show },
    [SCR_K2CTL]    = { "k2ctl",    LV_SYMBOL_WIFI,      k2ctl_create,    k2ctl_update,    k2ctl_show },
    [SCR_SETTINGS] = { "Settings", LV_SYMBOL_SETTINGS,  settings_create, settings_update, NULL },
    [SCR_NOZZLE]   = { "Nozzle",   LV_SYMBOL_DOWNLOAD,  nozzle_create,   nozzle_update,   nozzle_show },
};

static lv_obj_t *root, *content, *pages[SCR_COUNT], *navbtn[SCR_COUNT];
static lv_obj_t *sb_mark, *sb_icon, *sb_title, *sb_pill, *sb_msg, *sb_hot, *sb_moon, *sb_k2, *sb_clock, *toast;
static char sb_model_key[16];
static struct { char key[24]; lv_image_dsc_t *img; } sb_icons[4];
static int n_sb_icons;
static scr_id_t cur = SCR_HOME;
static lv_timer_t *tick;
static lv_timer_t *toast_timer;

bool ui_busy(const printer_t *p) { return !strcmp(p->pstate, "printing") || !strcmp(p->pstate, "paused"); }
scr_id_t ui_current(void) { return cur; }

// ---- status bar ----
static void fault_cb(lv_event_t *e) { k2core_faults_dialog(); }
static void hot_cb(lv_event_t *e) { ui_show(SCR_NOZZLE); }

static const char *model_icon_key(const char *model)
{
    if (!model || !model[0]) return "k2";
    if (strcasestr(model, "plus") || strcasestr(model, "f008")) return "k2-plus";
    if (strcasestr(model, "pro") || strcasestr(model, "f012")) return "k2-pro";
    return "k2";
}

static lv_image_dsc_t *load_brand_icon(const char *name)
{
    for (int i = 0; i < n_sb_icons; i++)
        if (!strcmp(sb_icons[i].key, name)) return sb_icons[i].img;
    lv_image_dsc_t *img = NULL;
    char path[320];
    snprintf(path, sizeof path, "%s/brand/%s.png", g_set.assets, name);
    FILE *f = fopen(path, "rb");
    if (f) {
        fseek(f, 0, SEEK_END);
        long len = ftell(f);
        fseek(f, 0, SEEK_SET);
        unsigned char *buf = len > 0 && len < (1 << 20) ? malloc((size_t)len) : NULL;
        if (buf && fread(buf, 1, (size_t)len, f) == (size_t)len)
            img = png_to_dsc(buf, (size_t)len, 30, 30);
        free(buf);
        fclose(f);
    }
    if (n_sb_icons < 4) {
        copy_str(sb_icons[n_sb_icons].key, sizeof sb_icons[n_sb_icons].key, name);
        sb_icons[n_sb_icons].img = img;
        n_sb_icons++;
    }
    return img;
}

static void apply_brand_icon(const char *key)
{
    char file[32];
    snprintf(file, sizeof file, "%s-32", key);
    lv_image_dsc_t *img = load_brand_icon(file);
    if (!img) img = load_brand_icon("k2ctl-icon-32");
    if (img && sb_icon) {
        lv_image_set_src(sb_icon, img);
        vis(sb_icon, true);
        if (sb_mark) vis(sb_mark, false);
    } else {
        if (sb_icon) vis(sb_icon, false);
        if (sb_mark) vis(sb_mark, true);
    }
}

static void build_statusbar(void)
{
    lv_obj_t *sb = mk_box(root);
    place(sb, "statusbar");
    lv_obj_set_style_bg_color(sb, lv_color_hex(C_BG), 0);
    lv_obj_set_style_bg_opa(sb, LV_OPA_COVER, 0);
    lv_obj_set_style_pad_hor(sb, 12, 0);
    lv_obj_set_flex_flow(sb, LV_FLEX_FLOW_ROW);
    lv_obj_set_flex_align(sb, LV_FLEX_ALIGN_START, LV_FLEX_ALIGN_CENTER, LV_FLEX_ALIGN_CENTER);
    lv_obj_set_style_pad_column(sb, 10, 0);

    // bespoke model icon from share/brand/<model>-32.png (fallback to rounded spectrum badge)
    sb_icon = lv_image_create(sb);
    lv_obj_set_size(sb_icon, 30, 30);
    lv_obj_add_flag(sb_icon, LV_OBJ_FLAG_HIDDEN);

    sb_mark = mk_box(sb);
    lv_obj_set_size(sb_mark, 26, 26);
    lv_obj_set_style_radius(sb_mark, 7, 0);
    lv_obj_set_style_bg_opa(sb_mark, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(sb_mark, lv_color_hex(C_ACCENT), 0);
    lv_obj_set_style_bg_grad_color(sb_mark, lv_color_hex(C_SPEC5), 0);
    lv_obj_set_style_bg_grad_dir(sb_mark, LV_GRAD_DIR_VER, 0);
    lv_obj_t *k = mk_label(sb_mark, F12, C_BG_DEEP, "K2");
    lv_obj_center(k);

    sb_model_key[0] = 0;
    apply_brand_icon("k2");
    copy_str(sb_model_key, sizeof sb_model_key, "k2");

    sb_title = mk_label(sb, F20, C_TEXT, "Creality K2");
    sb_pill = mk_pill(sb);
    sb_msg = mk_label(sb, F14, C_MUTED, "");
    lv_obj_set_flex_grow(sb_msg, 1);
    lv_obj_add_flag(sb_msg, LV_OBJ_FLAG_CLICKABLE);       // tap a fault to see and clear it
    lv_obj_add_event_cb(sb_msg, fault_cb, LV_EVENT_CLICKED, NULL);
    lv_obj_set_ext_click_area(sb_msg, 14);                // the line is short, the finger is not
    lv_label_set_long_mode(sb_msg, LV_LABEL_LONG_DOT);
    if (layout_portrait()) lv_obj_add_flag(sb_title, LV_OBJ_FLAG_HIDDEN);

    // "Nozzle hot" chip: after leaving Heat & unclog with the nozzle hot, back to it in one tap
    sb_hot = lv_label_create(sb);
    lv_obj_set_style_text_font(sb_hot, F14, 0);
    lv_obj_set_style_text_color(sb_hot, lv_color_hex(C_NOZZLE), 0);
    lv_obj_set_style_bg_color(sb_hot, lv_color_hex(0x2a1018), 0);
    lv_obj_set_style_bg_opa(sb_hot, LV_OPA_COVER, 0);
    lv_obj_set_style_border_color(sb_hot, lv_color_hex(C_NOZZLE), 0);
    lv_obj_set_style_border_width(sb_hot, 1, 0);
    lv_obj_set_style_radius(sb_hot, 12, 0);
    lv_obj_set_style_pad_hor(sb_hot, 10, 0);
    lv_obj_set_style_pad_ver(sb_hot, 4, 0);
    lv_obj_add_flag(sb_hot, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_set_ext_click_area(sb_hot, 10);
    lv_obj_add_event_cb(sb_hot, hot_cb, LV_EVENT_CLICKED, NULL);
    lv_label_set_text(sb_hot, "");
    lv_obj_add_flag(sb_hot, LV_OBJ_FLAG_HIDDEN);

    sb_moon = mk_dot(sb);
    mk_label(sb, F12, C_MUTED, "MOONRAKER");
    sb_k2 = mk_dot(sb);
    mk_label(sb, F12, C_MUTED, "K2CTL");
    sb_clock = mk_label(sb, F24, C_TEXT, "--:--");

    // spectrum hairline under the bar, k2ctl's mark; it sweeps while printing
    rect_t r = layout("statusbar");
    fx_stripe(root, r.x, r.y + r.h - 2, r.w);
}

static void update_statusbar(const printer_t *p)
{
    const char *st = !p->moon_up ? "offline" : strcmp(p->klippy, "ready") ? p->klippy : p->pstate;
    const char *mkey = model_icon_key(p->model);
    if (strcmp(mkey, sb_model_key)) {
        copy_str(sb_model_key, sizeof sb_model_key, mkey);
        apply_brand_icon(mkey);
    }
    if (p->model[0]) lbl_set(sb_title, p->model);
    pill_set(sb_pill, st);
    dot_set(sb_moon, p->moon_up);
    dot_set(sb_k2, p->k2ctl_up);
    char msg[200] = "";
    const fault_t *f = k2core_fault_shown(p);
    if (f) snprintf(msg, sizeof msg, LV_SYMBOL_WARNING " %s", f->message);
    else if (p->prep_running) snprintf(msg, sizeof msg, "Preparing: %s (%d/%d)", p->prep_stage, p->prep_done, p->prep_total);
    else if (p->moon_up && strcmp(p->klippy, "ready") && p->klippy_msg[0]) snprintf(msg, sizeof msg, "%s", p->klippy_msg);
    else if (p->pmessage[0]) snprintf(msg, sizeof msg, "%s", p->pmessage);
    char *nl = strchr(msg, '\n');
    if (nl) *nl = 0;
    lbl_set(sb_msg, msg);
    lbl_color(sb_msg, !f ? C_MUTED : f->error ? C_BAD : C_WARN);
    char hot[48];
    bool show_hot = nozzle_hot_chip(p, hot, sizeof hot);
    if (show_hot) lbl_set(sb_hot, hot);
    vis(sb_hot, show_hot);
    time_t t = time(NULL);
    struct tm tm;
    localtime_r(&t, &tm);
    // the colour changes once a second, the same colour as the status clock slide
    static int clk_sec = -1;
    if (tm.tm_sec != clk_sec) {
        clk_sec = tm.tm_sec;
        char clk[16];
        fmt_clock(clk, sizeof clk, &tm, g_set.clock_seconds != 0);
        lbl_set(sb_clock, clk);
        lv_obj_set_style_text_color(sb_clock,
            lv_color_hex(clock_color(tm.tm_hour * 3600 + tm.tm_min * 60 + tm.tm_sec)), 0);
    }
}

// ---- navigation ----
static void nav_cb(lv_event_t *e) { ui_show((scr_id_t)(intptr_t)lv_event_get_user_data(e)); }

static void build_navbar(void)
{
    lv_obj_t *nb = mk_box(root);
    place(nb, "navbar");
    lv_obj_set_style_bg_color(nb, lv_color_hex(C_BG_DEEP), 0);
    lv_obj_set_style_bg_opa(nb, LV_OPA_COVER, 0);
    lv_obj_set_style_border_side(nb, LV_BORDER_SIDE_TOP, 0);
    lv_obj_set_style_border_width(nb, 1, 0);
    lv_obj_set_style_border_color(nb, lv_color_white(), 0);
    lv_obj_set_style_border_opa(nb, OPA_LINE, 0);
    lv_obj_set_style_pad_all(nb, 4, 0);
    lv_obj_set_style_pad_column(nb, 4, 0);
    lv_obj_set_flex_flow(nb, LV_FLEX_FLOW_ROW);
    for (int i = 0; i < SCR_NAV_COUNT; i++) {
        lv_obj_t *b = lv_button_create(nb);
        lv_obj_remove_style_all(b);
        lv_obj_set_flex_grow(b, 1);
        lv_obj_set_height(b, LV_PCT(100));
        lv_obj_set_style_radius(b, 9, 0);
        lv_obj_set_style_bg_color(b, lv_color_hex(0x10303a), LV_STATE_CHECKED);
        lv_obj_set_style_bg_opa(b, LV_OPA_COVER, LV_STATE_CHECKED);
        lv_obj_set_style_bg_color(b, lv_color_hex(C_PANEL3), LV_STATE_PRESSED);
        lv_obj_set_style_bg_opa(b, LV_OPA_COVER, LV_STATE_PRESSED);
        lbl_color(b, C_MUTED);
        lv_obj_set_style_text_color(b, lv_color_hex(C_ACCENT), LV_STATE_CHECKED);
        lv_obj_set_flex_flow(b, LV_FLEX_FLOW_COLUMN);
        lv_obj_set_flex_align(b, LV_FLEX_ALIGN_CENTER, LV_FLEX_ALIGN_CENTER, LV_FLEX_ALIGN_CENTER);
        lv_obj_set_style_pad_row(b, 3, 0);
        lv_obj_t *ic = lv_label_create(b);
        lv_obj_set_style_text_font(ic, F20, 0);
        lbl_set(ic, SCREENS[i].icon);
        lv_obj_t *tx = lv_label_create(b);
        lv_obj_set_style_text_font(tx, F12, 0);
        lbl_set(tx, SCREENS[i].name);
        lv_obj_add_event_cb(b, nav_cb, LV_EVENT_CLICKED, (void *)(intptr_t)i);
        fx_button(b);
        navbtn[i] = b;
    }
}

void ui_show(scr_id_t id)
{
    if (id >= SCR_COUNT) return;
    prof_mark("ui_show");
    scr_id_t from = cur;
    cur = id;
    for (int i = 0; i < SCR_NAV_COUNT; i++) {
        if (i == (int)id) lv_obj_add_state(navbtn[i], LV_STATE_CHECKED);
        else lv_obj_remove_state(navbtn[i], LV_STATE_CHECKED);
    }
    // fresh data first, so the slide shows the page as it will look
    if (SCREENS[id].show) SCREENS[id].show();
    printer_t p;
    state_get(&p);
    if (SCREENS[id].update) SCREENS[id].update(&p);
    for (int i = 0; i < SCR_COUNT; i++)
        if (i != (int)id && i != (int)from) vis(pages[i], false);
    if (from != id && !lv_obj_has_flag(pages[from], LV_OBJ_FLAG_HIDDEN))
        fx_transition(pages[from], pages[id], id > from ? 1 : -1);
    else
        vis(pages[id], true);
}

// The panel wakes by itself for what the owner should see: a new fault, and a print that
// starts, finishes, ends in an error or is cancelled. The idle timer then runs again.
// The first state seen and the faults k2core already had when it first answered are the
// baseline, not news.
#define SEEN_MAX 16
static void wake_watch(const printer_t *p)
{
    static char seen[SEEN_MAX][40], was[16];
    static int nseen;
    static bool armed, prep_was;
    const char *why = NULL;
    bool was_armed = armed;
    for (int i = 0; i < p->nfaults; i++) {
        int n = nseen < SEEN_MAX ? nseen : SEEN_MAX, k = 0;
        while (k < n && strcmp(seen[k], p->faults[i].id)) k++;
        if (k < n) continue;
        copy_str(seen[nseen++ % SEEN_MAX], sizeof seen[0], p->faults[i].id);
        if (was_armed) why = "a new fault";
    }
    if (p->k2core_seen) armed = true;
    // print_stats.state; a Moonraker gap keeps the last state, so a reconnect is no change
    if (p->moon_up && p->pstate[0] && strcmp(p->pstate, was)) {
        bool start = !strcmp(p->pstate, "printing") && strcmp(was, "paused");
        bool end = !strcmp(p->pstate, "complete") || !strcmp(p->pstate, "cancelled") || !strcmp(p->pstate, "error");
        if (was[0] && (start || end)) why = start ? "print start" : p->pstate;
        // a print that finished while we watched: the celebration, over whatever is open
        if (!strcmp(was, "printing") && !strcmp(p->pstate, "complete")) ui_finish_show(p);
        copy_str(was, sizeof was, p->pstate);
    }
    // k2core's print prep (heating, CFS) comes before print_stats says printing
    if (p->prep_running && !prep_was && was_armed) why = "print prep";
    prep_was = p->prep_running;
    // a heat-and-unclog routine asking the user something
    static char prompt_was[16];
    if (p->uc_prompt_id[0] && strcmp(p->uc_prompt_id, prompt_was)) why = "unclog prompt";
    copy_str(prompt_was, sizeof prompt_was, p->uc_prompt_id);
    if (why) {
        if (hal_blanked()) fprintf(stderr, "k2screen: panel woken: %s\n", why);
        hal_wake();
        fx_wake();
    }
}

static void tick_cb(lv_timer_t *t)
{
    (void)t;
    printer_t p;
    state_get(&p);
    wake_watch(&p);                    // first, so this tick's updates are drawn
    update_statusbar(&p);
    // the model view keeps tracking the print while other screens are open
    fx_tick(&p);
    model_update(&p);
    files_poll(&p);
    k2core_tick();
    if (SCREENS[cur].update) SCREENS[cur].update(&p);
    hal_sleep_check(false);
}

static void build(void)
{
    root = lv_obj_create(NULL);
    lv_obj_remove_style_all(root);
    lv_obj_set_style_bg_color(root, lv_color_hex(C_BG), 0);
    lv_obj_set_style_bg_opa(root, LV_OPA_COVER, 0);
    lbl_color(root, C_TEXT);
    lv_obj_set_style_text_font(root, F16, 0);
    // soft cyan glow in the top-left corner, like the dashboard's background
    lv_obj_set_style_bg_grad_color(root, lv_color_hex(0x071820), 0);
    lv_obj_set_style_bg_grad_dir(root, LV_GRAD_DIR_VER, 0);
    lv_obj_set_style_bg_main_stop(root, 255, 0);
    lv_obj_remove_flag(root, LV_OBJ_FLAG_SCROLLABLE);

    theme_level(fx_level());
    fx_build(root);                    // particle field first, so it sits behind everything
    build_statusbar();
    content = mk_box(root);
    place(content, "content");
    for (int i = 0; i < SCR_COUNT; i++) {
        pages[i] = mk_box(content);
        lv_obj_set_size(pages[i], LV_PCT(100), LV_PCT(100));
        SCREENS[i].create(pages[i]);
    }
    build_navbar();
    lv_screen_load(root);
    ui_show(cur);
}

void ui_init(void)
{
    theme_init(lv_display_get_default());
    fx_init();
    build();
    fx_overlay();
    tick = lv_timer_create(tick_cb, 200, NULL);
}

void ui_rebuild(void)
{
    prof_mark("ui_rebuild");
    lv_obj_t *old = root;
    toast = NULL;
    build();
    lv_obj_delete(old);
}

// ---- toast ----
static void toast_hide(lv_timer_t *t)
{
    (void)t;
    if (toast) lv_obj_add_flag(toast, LV_OBJ_FLAG_HIDDEN);
    toast_timer = NULL;
}

static void toast_show(bool error, const char *buf);

void ui_toast_fmt(bool error, const char *fmt, ...)
{
    char buf[256];
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(buf, sizeof buf, fmt, ap);
    va_end(ap);
    fprintf(stderr, "k2screen: %s\n", buf);
    toast_show(error, buf);
}

// the same without the log line (the caller logs its own, one line per event)
void ui_toast_quiet(bool error, const char *fmt, ...)
{
    char buf[256];
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(buf, sizeof buf, fmt, ap);
    va_end(ap);
    toast_show(error, buf);
}

// the toast lives on the top layer; whatever deletes it (a clean of the layer) must not leave
// the hide timer with a dangling pointer
static void toast_gone(lv_event_t *e)
{
    if (lv_event_get_target_obj(e) != toast) return;
    toast = NULL;
    if (toast_timer) { lv_timer_delete(toast_timer); toast_timer = NULL; }
}

static void toast_show(bool error, const char *buf)
{
    if (!root) return;
    if (!toast) {
        toast = lv_label_create(lv_layer_top());
        lv_obj_add_event_cb(toast, toast_gone, LV_EVENT_DELETE, NULL);
        lv_obj_set_style_bg_opa(toast, LV_OPA_COVER, 0);
        lv_obj_set_style_radius(toast, 9, 0);
        lv_obj_set_style_pad_hor(toast, 16, 0);
        lv_obj_set_style_pad_ver(toast, 10, 0);
        lv_obj_set_style_border_width(toast, 1, 0);
        lv_obj_set_style_text_font(toast, F16, 0);
        lv_obj_set_width(toast, LV_SIZE_CONTENT);
        lv_obj_set_style_max_width(toast, lv_display_get_horizontal_resolution(NULL) - 40, 0);
        lv_label_set_long_mode(toast, LV_LABEL_LONG_WRAP);
    }
    uint32_t c = error ? C_BAD : C_ACCENT;
    lv_obj_set_style_bg_color(toast, lv_color_hex(error ? 0x2a1015 : 0x0c2630), 0);
    lv_obj_set_style_border_color(toast, lv_color_hex(c), 0);
    lbl_color(toast, C_TEXT);
    lbl_set(toast, buf);
    lv_obj_remove_flag(toast, LV_OBJ_FLAG_HIDDEN);
    rect_t nb = layout("navbar");
    lv_obj_align(toast, LV_ALIGN_TOP_MID, 0, nb.y - 56);
    if (toast_timer) lv_timer_delete(toast_timer);
    toast_timer = lv_timer_create(toast_hide, error ? 6000 : 3000, NULL);
    lv_timer_set_repeat_count(toast_timer, 1);
}

// ---- modal dialogs ----
static void modal_close_cb(lv_event_t *e) { ui_modal_close((lv_obj_t *)lv_event_get_user_data(e)); }

lv_obj_t *ui_modal(const char *title, int w, int h, lv_obj_t **body)
{
    lv_obj_t *bg = lv_obj_create(lv_layer_top());
    lv_obj_remove_style_all(bg);
    lv_obj_set_size(bg, LV_PCT(100), LV_PCT(100));
    lv_obj_set_style_bg_color(bg, lv_color_hex(0x000000), 0);
    lv_obj_set_style_bg_opa(bg, 170, 0);
    lv_obj_add_flag(bg, LV_OBJ_FLAG_CLICKABLE);     // swallow taps behind the dialog
    int sw = lv_display_get_horizontal_resolution(NULL), sh = lv_display_get_vertical_resolution(NULL);
    if (w > sw - 16) w = sw - 16;
    if (h > sh - 16) h = sh - 16;
    lv_obj_t *box = mk_card(bg);
    lv_obj_set_size(box, w, h);
    lv_obj_center(box);
    lv_obj_set_style_bg_color(box, lv_color_hex(C_ELEV), 0);
    lv_obj_set_style_border_opa(box, OPA_LINE2, 0);
    lv_obj_set_style_pad_all(box, 14, 0);
    lv_obj_t *hd = mk_box(box);
    lv_obj_set_size(hd, LV_PCT(100), 36);
    lv_obj_t *t = mk_label(hd, F20, C_TEXT, title);
    lv_obj_align(t, LV_ALIGN_LEFT_MID, 0, 0);
    lv_obj_set_width(t, w - 100);
    lv_label_set_long_mode(t, LV_LABEL_LONG_DOT);
    lv_obj_t *x = mk_btn(hd, LV_SYMBOL_CLOSE, NULL, BTN_GHOST);
    lv_obj_align(x, LV_ALIGN_RIGHT_MID, 6, 0);
    lv_obj_add_event_cb(x, modal_close_cb, LV_EVENT_CLICKED, bg);
    lv_obj_t *b = mk_box(box);
    lv_obj_set_pos(b, 0, 42);
    lv_obj_set_size(b, w - 30, h - 30 - 42);
    *body = b;
    return bg;
}

void ui_modal_close(lv_obj_t *bg)
{
    if (bg) lv_obj_delete_async(bg);
}

typedef struct { confirm_cb cb; void *ud; lv_obj_t *bg; } confirm_t;

static void confirm_ok(lv_event_t *e)
{
    confirm_t *c = lv_event_get_user_data(e);
    confirm_cb cb = c->cb;
    void *ud = c->ud;
    ui_modal_close(c->bg);
    if (cb) cb(ud);
}

static void confirm_free(lv_event_t *e) { lv_free(lv_event_get_user_data(e)); }

void ui_confirm(const char *title, const char *body, const char *ok, bool danger, confirm_cb cb, void *ud)
{
    lv_obj_t *b;
    lv_obj_t *bg = ui_modal(title, 460, 270, &b);
    lv_obj_t *t = mk_label(b, F16, C_MUTED, body);
    lv_obj_set_width(t, LV_PCT(100));
    lv_label_set_long_mode(t, LV_LABEL_LONG_WRAP);
    confirm_t *c = lv_malloc(sizeof *c);
    c->cb = cb; c->ud = ud; c->bg = bg;
    lv_obj_add_event_cb(bg, confirm_free, LV_EVENT_DELETE, c);
    lv_obj_t *cancel = mk_btn(b, NULL, "Cancel", BTN_NORMAL);
    lv_obj_set_size(cancel, 150, 52);
    lv_obj_align(cancel, LV_ALIGN_BOTTOM_LEFT, 0, 0);
    lv_obj_add_event_cb(cancel, modal_close_cb, LV_EVENT_CLICKED, bg);
    lv_obj_t *go = mk_btn(b, NULL, ok, danger ? BTN_DANGER : BTN_PRIMARY);
    lv_obj_set_size(go, 200, 52);
    lv_obj_align(go, LV_ALIGN_BOTTOM_RIGHT, 0, 0);
    lv_obj_add_event_cb(go, confirm_ok, LV_EVENT_CLICKED, c);
}
