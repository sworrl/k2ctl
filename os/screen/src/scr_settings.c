// Settings: screen rotation, brightness, sleep, model view, touch fixes, k2ctl's HTTPS
// name, and the way back to the stock screen (openk2 revert).
#include "ui.h"
#include "hal.h"
#include "fx.h"
#include "camera.h"
#include <stdio.h>
#include <string.h>

static lv_obj_t *rot_dd, *sleep_dd, *bright, *sw_swap, *sw_ix, *sw_iy, *revert_btn, *info, *https_btn;
static const int SLEEP_MIN[] = { 0, 2, 5, 10, 30, 60 };
static const int CYCLE_S[] = { 0, 10, 20, 30, 60 };
static lv_obj_t *fx_dd, *ovl_sw, *cycle_dd, *fx_note, *cam_dd;

static void cam_cb(lv_event_t *e)
{
    copy_str(g_set.cam_mode, sizeof g_set.cam_mode, lv_dropdown_get_selected(cam_dd) ? "smooth" : "key");
    conf_save(&g_set);
    cam_restart();
}

static void fx_cb(lv_event_t *e)
{
    // dropdown order: full, lite, basic
    g_set.fx_level = 2 - (int)lv_dropdown_get_selected(fx_dd);
    conf_save(&g_set);
    fx_set_level(g_set.fx_level);
}

static void ovl_cb(lv_event_t *e)
{
    g_set.overlay = lv_obj_has_state(ovl_sw, LV_STATE_CHECKED);
    conf_save(&g_set);
}

static void cycle_cb(lv_event_t *e)
{
    g_set.view_cycle_s = CYCLE_S[lv_dropdown_get_selected(cycle_dd)];
    conf_save(&g_set);
}

static void save(void) { if (conf_save(&g_set)) ui_toast_fmt(true, "Could not save %s", g_set.path); }

static void rebuild_later(void *ud) { (void)ud; ui_rebuild(); ui_show(SCR_SETTINGS); }

static void rot_cb(lv_event_t *e)
{
    int deg = (int)lv_dropdown_get_selected(rot_dd) * 90;
    if (deg == g_set.rotation) return;
    g_set.rotation = deg;
    save();
    hal_set_rotation(deg);
    // the dropdown that fired this is deleted by the rebuild, so do it after the event
    uiq_post(rebuild_later, NULL);
}

static void sleep_cb(lv_event_t *e)
{
    g_set.sleep_min = SLEEP_MIN[lv_dropdown_get_selected(sleep_dd)];
    save();
}

static void bright_cb(lv_event_t *e)
{
    g_set.brightness = lv_slider_get_value(bright);
    if (lv_event_get_code(e) == LV_EVENT_RELEASED) { hal_brightness(g_set.brightness); save(); }
}

static void touch_cb(lv_event_t *e)
{
    g_set.touch_swap_xy = lv_obj_has_state(sw_swap, LV_STATE_CHECKED);
    g_set.touch_invert_x = lv_obj_has_state(sw_ix, LV_STATE_CHECKED);
    g_set.touch_invert_y = lv_obj_has_state(sw_iy, LV_STATE_CHECKED);
    save();
}

static void https_set(void *ud, const char *text)
{
    copy_str(g_set.k2ctl_https, sizeof g_set.k2ctl_https, text);
    save();
}

static void https_cb(lv_event_t *e) { ui_edit_text("k2ctl HTTPS address", g_set.k2ctl_https, https_set, NULL); }

static void do_revert(void *ud)
{
    (void)ud;
    ui_toast_fmt(false, "Switching back to the stock screen...");
    run_detached(g_set.revert_cmd);
}

static void revert_cb(lv_event_t *e)
{
    printer_t p;
    state_get(&p);
    if (ui_busy(&p)) { ui_toast_fmt(true, "Not while a print is running"); return; }
    char b[300];
    snprintf(b, sizeof b, "Runs \"%s\": the stock Creality screen and services come back and this app stops. "
             "Klipper and Moonraker keep running. Use openk2 switch to come back.", g_set.revert_cmd);
    ui_confirm("Back to the stock screen?", b, "Revert to stock", true, do_revert, NULL);
}

static lv_obj_t *row(lv_obj_t *parent, const char *label, int h)
{
    lv_obj_t *r = mk_box(parent);
    lv_obj_set_size(r, LV_PCT(100), h);
    lv_obj_t *l = mk_label(r, F16, C_TEXT, label);
    lv_obj_align(l, LV_ALIGN_LEFT_MID, 0, 0);
    return r;
}

static lv_obj_t *switch_in(lv_obj_t *r, int x, const char *label, bool on)
{
    lv_obj_t *s = lv_switch_create(r);
    lv_obj_set_size(s, 60, 32);
    lv_obj_align(s, LV_ALIGN_LEFT_MID, x, 0);
    if (on) lv_obj_add_state(s, LV_STATE_CHECKED);
    lv_obj_add_event_cb(s, touch_cb, LV_EVENT_VALUE_CHANGED, NULL);
    lv_obj_t *l = mk_label(r, F14, C_MUTED, label);
    lv_obj_align_to(l, s, LV_ALIGN_OUT_RIGHT_MID, 6, 0);
    return s;
}

void settings_create(lv_obj_t *parent)
{
    lv_obj_t *c = mk_card(parent);
    place(c, "settings.list");
    lv_obj_add_flag(c, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_scroll_dir(c, LV_DIR_VER);
    lv_obj_set_flex_flow(c, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(c, 4, 0);
    lv_obj_set_style_pad_hor(c, 14, 0);
    bool narrow = layout_portrait();
    int ctl_x = narrow ? 200 : 260;

    lv_obj_t *r = row(c, "Screen rotation", 50);
    rot_dd = lv_dropdown_create(r);
    lv_dropdown_set_options(rot_dd, "0" DEG " portrait\n90" DEG " landscape\n180" DEG " portrait\n270" DEG " landscape");
    lv_dropdown_set_selected(rot_dd, (uint32_t)(g_set.rotation / 90));
    lv_obj_set_width(rot_dd, 220);
    lv_obj_align(rot_dd, LV_ALIGN_LEFT_MID, ctl_x, 0);
    lv_obj_add_event_cb(rot_dd, rot_cb, LV_EVENT_VALUE_CHANGED, NULL);

    r = row(c, "Brightness", 50);
    bright = lv_slider_create(r);
    lv_slider_set_range(bright, 5, 100);
    lv_slider_set_value(bright, g_set.brightness, LV_ANIM_OFF);
    lv_obj_set_width(bright, narrow ? 220 : 300);
    lv_obj_align(bright, LV_ALIGN_LEFT_MID, ctl_x + 10, 0);
    lv_obj_add_event_cb(bright, bright_cb, LV_EVENT_VALUE_CHANGED, NULL);
    lv_obj_add_event_cb(bright, bright_cb, LV_EVENT_RELEASED, NULL);

    r = row(c, "Screen off after", 50);
    sleep_dd = lv_dropdown_create(r);
    lv_dropdown_set_options(sleep_dd, "never\n2 minutes\n5 minutes\n10 minutes\n30 minutes\n60 minutes");
    for (uint32_t i = 0; i < sizeof SLEEP_MIN / sizeof SLEEP_MIN[0]; i++)
        if (SLEEP_MIN[i] == g_set.sleep_min) lv_dropdown_set_selected(sleep_dd, i);
    lv_obj_set_width(sleep_dd, 220);
    lv_obj_align(sleep_dd, LV_ALIGN_LEFT_MID, ctl_x, 0);
    lv_obj_add_event_cb(sleep_dd, sleep_cb, LV_EVENT_VALUE_CHANGED, NULL);

    r = row(c, "Effects", 50);
    fx_dd = lv_dropdown_create(r);
    lv_dropdown_set_options(fx_dd, "full\nlite\nbasic");
    lv_dropdown_set_selected(fx_dd, (uint32_t)(2 - g_set.fx_level));
    lv_obj_set_width(fx_dd, 140);
    lv_obj_align(fx_dd, LV_ALIGN_LEFT_MID, ctl_x, 0);
    lv_obj_add_event_cb(fx_dd, fx_cb, LV_EVENT_VALUE_CHANGED, NULL);
    fx_note = mk_label(r, F12, C_DIM, "");
    lv_obj_align(fx_note, LV_ALIGN_LEFT_MID, ctl_x + 150, 0);

    r = row(c, "FPS / CPU overlay", 50);
    ovl_sw = lv_switch_create(r);
    lv_obj_set_size(ovl_sw, 60, 32);
    lv_obj_align(ovl_sw, LV_ALIGN_LEFT_MID, ctl_x, 0);
    if (g_set.overlay) lv_obj_add_state(ovl_sw, LV_STATE_CHECKED);
    lv_obj_add_event_cb(ovl_sw, ovl_cb, LV_EVENT_VALUE_CHANGED, NULL);

    r = row(c, "Model view cycles", 50);
    cycle_dd = lv_dropdown_create(r);
    lv_dropdown_set_options(cycle_dd, "off\nevery 10 s\nevery 20 s\nevery 30 s\nevery 60 s");
    for (uint32_t i = 0; i < sizeof CYCLE_S / sizeof CYCLE_S[0]; i++)
        if (CYCLE_S[i] == g_set.view_cycle_s) lv_dropdown_set_selected(cycle_dd, i);
    lv_obj_set_width(cycle_dd, 220);
    lv_obj_align(cycle_dd, LV_ALIGN_LEFT_MID, ctl_x, 0);
    lv_obj_add_event_cb(cycle_dd, cycle_cb, LV_EVENT_VALUE_CHANGED, NULL);

    r = row(c, "Camera picture", 50);
    cam_dd = lv_dropdown_create(r);
    lv_dropdown_set_options(cam_dd, "1 a second (key)\nsmooth (more CPU)");
    lv_dropdown_set_selected(cam_dd, strcmp(g_set.cam_mode, "smooth") ? 0 : 1);
    lv_obj_set_width(cam_dd, 240);
    lv_obj_align(cam_dd, LV_ALIGN_LEFT_MID, ctl_x, 0);
    lv_obj_add_event_cb(cam_dd, cam_cb, LV_EVENT_VALUE_CHANGED, NULL);

    r = row(c, "Touch fixes", narrow ? 100 : 50);
    sw_swap = switch_in(r, ctl_x, "swap XY", g_set.touch_swap_xy);
    sw_ix = switch_in(r, ctl_x + (narrow ? 0 : 160), "flip X", g_set.touch_invert_x);
    sw_iy = switch_in(r, ctl_x + (narrow ? 0 : 300), "flip Y", g_set.touch_invert_y);
    if (narrow) { lv_obj_align(sw_swap, LV_ALIGN_TOP_LEFT, ctl_x, 0); lv_obj_align(sw_iy, LV_ALIGN_BOTTOM_LEFT, ctl_x, 0); }

    r = row(c, "k2ctl HTTPS address", 50);
    https_btn = mk_btn(r, LV_SYMBOL_EDIT, g_set.k2ctl_https[0] ? g_set.k2ctl_https : "not set", BTN_NORMAL);
    lv_obj_set_size(https_btn, narrow ? 240 : 360, 44);
    lv_obj_align(https_btn, LV_ALIGN_LEFT_MID, ctl_x - 40 + (narrow ? 40 : 0), 0);
    lv_label_set_long_mode(lv_obj_get_child(https_btn, 0), LV_LABEL_LONG_DOT);
    lv_obj_set_width(lv_obj_get_child(https_btn, 0), narrow ? 210 : 330);
    lv_obj_add_event_cb(https_btn, https_cb, LV_EVENT_CLICKED, NULL);

    info = mk_label(c, F12, C_DIM, "");
    lv_obj_set_width(info, LV_PCT(100));
    lv_label_set_long_mode(info, LV_LABEL_LONG_WRAP);

    revert_btn = mk_btn(c, LV_SYMBOL_LOOP, "Back to the stock screen", BTN_DANGER);
    lv_obj_set_size(revert_btn, LV_PCT(100), 56);
    lv_obj_add_event_cb(revert_btn, revert_cb, LV_EVENT_CLICKED, NULL);
}

void settings_update(const printer_t *p)
{
    char b[400];
    snprintf(b, sizeof b, "k2screen " K2SCREEN_VERSION "   Moonraker %s (%s)   k2ctl %s (%s)\n"
             "Display %dx%d, panel %dx%d %d bpp. Settings file %s",
             g_set.moonraker, p->moon_up ? "connected" : "offline", g_set.k2ctl, p->k2ctl_up ? "up" : "down",
             (int)lv_display_get_horizontal_resolution(NULL), (int)lv_display_get_vertical_resolution(NULL),
             g_panel.w, g_panel.h, g_panel.bpp, g_set.path);
    lbl_set(info, b);
    btn_set_text(https_btn, LV_SYMBOL_EDIT, g_set.k2ctl_https[0] ? g_set.k2ctl_https : "not set");
    set_enabled(revert_btn, !ui_busy(p));
    fx_stats_t st = fx_stats();
    if (fx_level() != g_set.fx_level) lbl_setf(fx_note, "running %s (lowered automatically)", fx_level_name(fx_level()));
    else lbl_setf(fx_note, "%.0f fps, %.0f%% cpu last second", (double)st.fps, (double)st.cpu);
}

void settings_ask_revert(void) { revert_cb(NULL); }
