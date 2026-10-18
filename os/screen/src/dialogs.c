// Shared dialogs: number entry, text entry, and the CFS bay profile picker.
#include "ui.h"
#include "k2ctl.h"
#include "k2core.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// ---- number / text entry: a text area with LVGL's on-screen keyboard ----
typedef struct {
    lv_obj_t *bg, *ta, *err;
    double min, max;
    int dec;
    number_cb ncb;
    void (*tcb)(void *, const char *);
    void *ud;
} entry_t;

static void entry_free(lv_event_t *e) { free(lv_event_get_user_data(e)); }

static void entry_ready(lv_event_t *e)
{
    entry_t *d = lv_event_get_user_data(e);
    const char *txt = lv_textarea_get_text(d->ta);
    if (d->tcb) {
        d->tcb(d->ud, txt);
        ui_modal_close(d->bg);
        return;
    }
    char *end;
    double v = strtod(txt, &end);
    if (end == txt || v < d->min || v > d->max) {
        lbl_setf(d->err, "Enter a number from %.*f to %.*f", d->dec, d->min, d->dec, d->max);
        return;
    }
    number_cb cb = d->ncb;
    void *ud = d->ud;
    ui_modal_close(d->bg);
    cb(ud, v);
}

static void entry_cancel(lv_event_t *e)
{
    entry_t *d = lv_event_get_user_data(e);
    ui_modal_close(d->bg);
}

static entry_t *entry_open(const char *title, const char *text, bool numeric)
{
    entry_t *d = calloc(1, sizeof *d);
    lv_obj_t *body;
    int sw = lv_display_get_horizontal_resolution(NULL), sh = lv_display_get_vertical_resolution(NULL);
    d->bg = ui_modal(title, sw - 40, sh - 30, &body);
    lv_obj_add_event_cb(d->bg, entry_free, LV_EVENT_DELETE, d);
    d->ta = lv_textarea_create(body);
    lv_textarea_set_one_line(d->ta, true);
    lv_textarea_set_text(d->ta, text);
    lv_obj_set_width(d->ta, LV_PCT(100));
    lv_obj_set_style_text_font(d->ta, F24, 0);
    if (numeric) lv_textarea_set_accepted_chars(d->ta, "0123456789.");
    d->err = mk_label(body, F14, C_WARN, "");
    lv_obj_align(d->err, LV_ALIGN_TOP_LEFT, 0, 56);
    lv_obj_t *kb = lv_keyboard_create(body);
    lv_keyboard_set_mode(kb, numeric ? LV_KEYBOARD_MODE_NUMBER : LV_KEYBOARD_MODE_TEXT_LOWER);
    lv_keyboard_set_textarea(kb, d->ta);
    lv_obj_set_size(kb, LV_PCT(100), lv_obj_get_height(body) > 0 ? LV_PCT(70) : 240);
    lv_obj_align(kb, LV_ALIGN_BOTTOM_MID, 0, 0);
    lv_obj_add_event_cb(kb, entry_ready, LV_EVENT_READY, d);
    lv_obj_add_event_cb(kb, entry_cancel, LV_EVENT_CANCEL, d);
    return d;
}

void ui_edit_number(const char *title, double value, double min, double max, int decimals, number_cb cb, void *ud)
{
    char t[32];
    snprintf(t, sizeof t, "%.*f", decimals, value);
    entry_t *d = entry_open(title, t, true);
    d->min = min; d->max = max; d->dec = decimals; d->ncb = cb; d->ud = ud;
}

void ui_edit_text(const char *title, const char *value, void (*cb)(void *, const char *), void *ud)
{
    entry_t *d = entry_open(title, value, false);
    d->tcb = cb;
    d->ud = ud;
}

// ---- CFS bay profile picker ----
typedef struct { int box, slot; char label[8]; char profile[96]; lv_obj_t *bg, *list, *msg; } pick_t;
static pick_t *picking;   // one picker at a time

static void pick_gone(lv_event_t *e) { free(picking); picking = NULL; }

static void set_done(void *ud, cJSON *json, const char *err);

static void send_material(const char *profile, bool force)
{
    if (!picking) return;
    cJSON *o = cJSON_CreateObject();
    cJSON_AddStringToObject(o, "profile", profile);
    if (force) cJSON_AddTrueToObject(o, "force");
    char *b = cJSON_PrintUnformatted(o);
    cJSON_Delete(o);
    char path[64];
    snprintf(path, sizeof path, "/api/cfs/%d/%d/material", picking->box, picking->slot);
    copy_str(picking->profile, sizeof picking->profile, profile);
    k2ctl_request("POST", path, b, set_done, NULL);
    free(b);
}

static void force_it(void *ud) { send_material((const char *)ud, true); free(ud); }

static void set_done(void *ud, cJSON *json, const char *err)
{
    if (!picking) return;
    if (!err) {
        ui_toast_fmt(false, "%s set", picking->label);
        ui_modal_close(picking->bg);
        return;
    }
    if (k2ctl_status == 409 && strstr(err, "CFS-compatible")) {
        ui_confirm("Not CFS-compatible", err, "Set it anyway", true, force_it, str_dup(picking->profile));
        return;
    }
    lbl_set(picking->msg, err);
}

static void prof_cb(lv_event_t *e)
{
    const char *id = lv_event_get_user_data(e);
    send_material(id, false);
}

static void free_id(lv_event_t *e) { free(lv_event_get_user_data(e)); }

static void profiles_cb(void *ud, cJSON *json, const char *err)
{
    if (!picking) return;
    if (!json) { lbl_set(picking->msg, err); return; }
    lbl_set(picking->msg, "");
    const cJSON *p;
    int n = 0;
    cJSON_ArrayForEach(p, json) {
        if (n++ > 300) break;
        const cJSON *cfs = cJSON_GetObjectItemCaseSensitive(p, "cfs");
        bool ok = !cfs || jbool(cfs, "ok", true);
        char t[160];
        snprintf(t, sizeof t, "%s %s", jstr(p, "vendor", ""), jstr(p, "name", ""));
        lv_obj_t *b = mk_btn(picking->list, NULL, NULL, BTN_NORMAL);
        lv_obj_set_size(b, LV_PCT(100), 48);
        lv_obj_t *l = lv_obj_get_child(b, 0);
        lbl_set(l, t);
        lv_obj_align(l, LV_ALIGN_LEFT_MID, 30, 0);
        lv_obj_set_style_text_font(l, F14, 0);
        lv_obj_t *s = mk_swatch(b, 20, parse_hex_color(jstr(p, "color", NULL), C_DIM));
        lv_obj_align(s, LV_ALIGN_LEFT_MID, 0, 0);
        snprintf(t, sizeof t, "%s  %d-%d" DEG "%s", jstr(p, "type", ""), (int)jnum(p, "min_temp", 0), (int)jnum(p, "max_temp", 0),
                 ok ? "" : "  not for CFS");
        lv_obj_t *r = mk_label(b, F12, ok ? C_MUTED : C_WARN, t);
        lv_obj_align(r, LV_ALIGN_RIGHT_MID, 0, 0);
        char *id = str_dup(jstr(p, "id", ""));
        lv_obj_add_event_cb(b, prof_cb, LV_EVENT_CLICKED, id);
        lv_obj_add_event_cb(b, free_id, LV_EVENT_DELETE, id);
    }
    if (!n) lbl_set(picking->msg, "k2ctl has no filament profiles.");
}

static void action_cb(lv_event_t *e)
{
    if (!picking) return;
    k2core_cfs_action(picking->label, (const char *)lv_event_get_user_data(e));
}

// load/unload move the toolhead and heat: ask first, then close the picker; progress shows
// on the Filament page's toolhead card
static void op_go(void *ud)
{
    if (!picking) return;
    k2core_cfs_action(picking->label, (const char *)ud);
    ui_modal_close(picking->bg);
}

static void op_cb(lv_event_t *e)
{
    if (!picking) return;
    const char *action = lv_event_get_user_data(e);
    char t[64], b[220];
    if (!strcmp(action, "load")) {
        snprintf(t, sizeof t, "Load bay %s into the toolhead?", picking->label);
        snprintf(b, sizeof b, "The printer heats, cuts and retracts whatever is loaded now, feeds bay %s to the toolhead "
                 "and purges until the colour is clean. About two minutes.", picking->label);
    } else {
        snprintf(t, sizeof t, "Unload the toolhead?");
        snprintf(b, sizeof b, "The printer heats, cuts the filament at the toolhead and retracts it back to its CFS bay.");
    }
    ui_confirm(t, b, !strcmp(action, "load") ? "Load" : "Unload", false, op_go, (void *)action);
}

void ui_pick_profile(int box, int slot, const char *label)
{
    if (picking) return;
    picking = calloc(1, sizeof *picking);
    picking->box = box;
    picking->slot = slot;
    copy_str(picking->label, sizeof picking->label, label);
    char t[64];
    snprintf(t, sizeof t, "Bay %s: filament", label);
    lv_obj_t *body;
    picking->bg = ui_modal(t, 620, 440, &body);
    lv_obj_add_event_cb(picking->bg, pick_gone, LV_EVENT_DELETE, NULL);
    // k2core actions: load this bay, unload the toolhead, re-read the RFID tag, clear a bay error
    lv_obj_t *load = mk_btn(body, LV_SYMBOL_DOWNLOAD, "Load", BTN_PRIMARY);
    lv_obj_t *unload = mk_btn(body, LV_SYMBOL_UPLOAD, "Unload", BTN_NORMAL);
    lv_obj_t *refresh = mk_btn(body, LV_SYMBOL_REFRESH, "Re-read tag", BTN_NORMAL);
    lv_obj_t *clear = mk_btn(body, LV_SYMBOL_OK, "Clear error", BTN_NORMAL);
    lv_obj_t *bs[] = { load, unload, refresh, clear };
    for (int i = 0; i < 4; i++) {
        lv_obj_set_size(bs[i], 138, 44);
        lv_obj_set_pos(bs[i], i * 146, 0);
        lv_obj_set_style_text_font(bs[i], F14, 0);
    }
    lv_obj_add_event_cb(load, op_cb, LV_EVENT_CLICKED, "load");
    lv_obj_add_event_cb(unload, op_cb, LV_EVENT_CLICKED, "unload");
    lv_obj_add_event_cb(refresh, action_cb, LV_EVENT_CLICKED, "refresh");
    lv_obj_add_event_cb(clear, action_cb, LV_EVENT_CLICKED, "clear_error");
    picking->msg = mk_label(body, F14, C_WARN, "Loading profiles from k2ctl...");
    lv_obj_set_pos(picking->msg, 0, 52);
    lv_obj_set_width(picking->msg, LV_PCT(100));
    lv_label_set_long_mode(picking->msg, LV_LABEL_LONG_WRAP);
    picking->list = mk_box(body);
    lv_obj_set_pos(picking->list, 0, 76);
    lv_obj_set_size(picking->list, LV_PCT(100), lv_obj_get_height(body) - 76);
    lv_obj_update_layout(body);
    lv_obj_set_height(picking->list, lv_obj_get_height(body) - 76);
    lv_obj_add_flag(picking->list, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_flex_flow(picking->list, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(picking->list, 4, 0);
    k2ctl_request("GET", "/api/profiles", NULL, profiles_cb, NULL);
}
