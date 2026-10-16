// Fans and light, through k2ctl (it knows which fan index is which on the K2 and keeps
// its own record of the setting). Sliders send when released.
#include "ui.h"
#include "k2ctl.h"
#include <stdio.h>
#include <string.h>

static const char *KEYS[3] = { "part", "aux", "chamber" };
static const char *NAMES[3] = { "Part cooling", "Auxiliary (side)", "Chamber exhaust" };
static lv_obj_t *sl[3], *val[3], *offb[3], *fullb[3], *light_sw, *rec_btn, *note;
static uint32_t touched[3];

static void slider_cb(lv_event_t *e)
{
    int i = (int)(intptr_t)lv_event_get_user_data(e);
    int v = lv_slider_get_value(sl[i]);
    touched[i] = now_ms();
    lbl_setf(val[i], "%d %%", v);
    if (lv_event_get_code(e) == LV_EVENT_RELEASED) k2ctl_set_fan(KEYS[i], v);
}

static void preset_cb(lv_event_t *e)
{
    intptr_t u = (intptr_t)lv_event_get_user_data(e);
    int i = (int)(u & 3), v = (int)(u >> 2);
    lv_slider_set_value(sl[i], v, LV_ANIM_OFF);
    touched[i] = now_ms();
    k2ctl_set_fan(KEYS[i], v);
}

static void light_cb(lv_event_t *e)
{
    bool on = lv_obj_has_state(light_sw, LV_STATE_CHECKED);
    k2ctl_set_light(on);
    printer_t *p = state_lock();
    p->light = on;
    state_unlock();
}

static void rec_done(void *ud, cJSON *json, const char *err)
{
    if (err) { ui_toast_fmt(true, "Recommended fans: %s", err); return; }
    const cJSON *a = cJSON_GetObjectItemCaseSensitive(json, "applied");
    ui_toast_fmt(false, "Fans set for %s: part %d %%, aux %d %%, exhaust %d %%", jstr(a, "source", "the filament"),
                 (int)jnum(a, "part", 0), (int)jnum(a, "aux", 0), (int)jnum(a, "chamber", 0));
}

void fans_recommended(void) { k2ctl_request("POST", "/api/fans/recommended", "{}", rec_done, NULL); }
static void rec_cb(lv_event_t *e) { fans_recommended(); }

void fans_create(lv_obj_t *parent)
{
    lv_obj_t *c = mk_card(parent);
    place(c, "fans.list");
    lv_obj_set_flex_flow(c, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(c, 6, 0);
    lv_obj_set_style_pad_all(c, 14, 0);
    for (int i = 0; i < 3; i++) {
        lv_obj_t *row = mk_box(c);
        lv_obj_set_size(row, LV_PCT(100), layout_portrait() ? 120 : 70);
        lv_obj_t *n = mk_label(row, F16, C_TEXT, NAMES[i]);
        lv_obj_set_pos(n, 0, 0);
        val[i] = mk_label(row, F20, C_ACCENT, "-");
        lv_obj_align(val[i], LV_ALIGN_TOP_RIGHT, 0, -2);
        sl[i] = lv_slider_create(row);
        lv_slider_set_range(sl[i], 0, 100);
        int portrait = layout_portrait();
        lv_obj_set_width(sl[i], portrait ? LV_PCT(94) : LV_PCT(62));
        lv_obj_set_pos(sl[i], 10, 40);
        lv_obj_add_event_cb(sl[i], slider_cb, LV_EVENT_VALUE_CHANGED, (void *)(intptr_t)i);
        lv_obj_add_event_cb(sl[i], slider_cb, LV_EVENT_RELEASED, (void *)(intptr_t)i);
        offb[i] = mk_btn(row, NULL, "Off", BTN_NORMAL);
        fullb[i] = mk_btn(row, NULL, "100 %", BTN_NORMAL);
        lv_obj_set_size(offb[i], 100, 44);
        lv_obj_set_size(fullb[i], 100, 44);
        if (portrait) { lv_obj_align(offb[i], LV_ALIGN_BOTTOM_LEFT, 0, 0); lv_obj_align(fullb[i], LV_ALIGN_BOTTOM_LEFT, 110, 0); }
        else { lv_obj_align(fullb[i], LV_ALIGN_BOTTOM_RIGHT, 0, 0); lv_obj_align(offb[i], LV_ALIGN_BOTTOM_RIGHT, -110, 0); }
        lv_obj_add_event_cb(offb[i], preset_cb, LV_EVENT_CLICKED, (void *)(intptr_t)(0 << 2 | i));
        lv_obj_add_event_cb(fullb[i], preset_cb, LV_EVENT_CLICKED, (void *)(intptr_t)(100 << 2 | i));
    }
    lv_obj_t *row = mk_box(c);
    lv_obj_set_size(row, LV_PCT(100), 60);
    lv_obj_t *l = mk_label(row, F16, C_TEXT, LV_SYMBOL_EYE_OPEN "  Chamber light");
    lv_obj_align(l, LV_ALIGN_LEFT_MID, 0, 0);
    light_sw = lv_switch_create(row);
    lv_obj_set_size(light_sw, 70, 36);
    lv_obj_align(light_sw, LV_ALIGN_LEFT_MID, 200, 0);
    lv_obj_add_event_cb(light_sw, light_cb, LV_EVENT_VALUE_CHANGED, NULL);
    rec_btn = mk_btn(row, LV_SYMBOL_OK, "Recommended", BTN_NORMAL);
    lv_obj_set_size(rec_btn, 210, 48);
    lv_obj_align(rec_btn, LV_ALIGN_RIGHT_MID, 0, 0);
    lv_obj_add_event_cb(rec_btn, rec_cb, LV_EVENT_CLICKED, NULL);
    note = mk_label(c, F12, C_DIM, "");
    lv_obj_set_width(note, LV_PCT(100));
    lv_label_set_long_mode(note, LV_LABEL_LONG_WRAP);
}

void fans_update(const printer_t *p)
{
    int cur[3] = { p->fan_part, p->fan_aux, p->fan_chamber };
    for (int i = 0; i < 3; i++) {
        bool dragging = lv_obj_has_state(sl[i], LV_STATE_PRESSED) || now_ms() - touched[i] < 3000;
        if (!dragging && cur[i] >= 0) {
            lv_slider_set_value(sl[i], cur[i], LV_ANIM_OFF);
            lbl_setf(val[i], "%d %%", cur[i]);
        } else if (cur[i] < 0 && !dragging) {
            lbl_set(val[i], "-");
        }
        set_enabled(sl[i], p->k2ctl_up);
        set_enabled(offb[i], p->k2ctl_up);
        set_enabled(fullb[i], p->k2ctl_up);
    }
    if (p->light) lv_obj_add_state(light_sw, LV_STATE_CHECKED);
    else lv_obj_remove_state(light_sw, LV_STATE_CHECKED);
    set_enabled(light_sw, p->k2ctl_up);
    set_enabled(rec_btn, p->k2ctl_up);
    lbl_set(note, p->k2ctl_up ? "Recommended applies k2ctl's fan settings for the filament now feeding."
                                        : "Fans and light go through k2ctl, which is not reachable.");
}
