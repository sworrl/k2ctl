// Filament: what is in the toolhead now, the external spool holder with its guided load
// and unload, the CFS-printing switch, and every bay of every CFS unit. Bays come from
// k2core's state events when k2core runs, from k2ctl's /api/status until then. Tapping a
// bay opens the profile picker (k2ctl's /api/cfs/{box}/{slot}/material) with k2core's
// load/unload actions; the spool holder's tile opens the step-by-step guide.
#include "ui.h"
#include "k2core.h"
#include <stdio.h>
#include <string.h>

static lv_obj_t *grid, *src, *empty;
static lv_obj_t *boxcard[CFS_MAX_BOX], *boxhead[CFS_MAX_BOX];
static lv_obj_t *tile[CFS_MAX_BOX][CFS_SLOTS], *sw[CFS_MAX_BOX][CFS_SLOTS], *t_lbl[CFS_MAX_BOX][CFS_SLOTS];
static lv_obj_t *t_type[CFS_MAX_BOX][CFS_SLOTS], *t_pct[CFS_MAX_BOX][CFS_SLOTS], *t_load[CFS_MAX_BOX][CFS_SLOTS];
static lv_obj_t *b_reread[CFS_MAX_BOX], *b_clear[CFS_MAX_BOX], *b_retry[CFS_MAX_BOX];
// the toolhead card
static lv_obj_t *head, *h_sw, *h_what, *h_line, *h_load, *h_unload, *h_eject, *h_cfs, *h_check, *h_op, *h_stop;
static printer_t shown;

// CFS unit number 1..4 from the first slot's T<n><A..D> label, or the box id.
static int box_unit(const cfs_box_t *bx)
{
    if (bx->nslots > 0 && bx->slot[0].label[0] == 'T' && bx->slot[0].label[1] >= '1' && bx->slot[0].label[1] <= '4')
        return bx->slot[0].label[1] - '0';
    return bx->id >= 1 ? bx->id : bx->id + 1;
}

// the k2core label for a box: T1 for unit 1 (slot "" = every bay), EXT for the holder
static const char *box_label(int b, char *buf)
{
    if (b >= shown.nbox || shown.box[b].type == 1) return "EXT";
    snprintf(buf, 8, "T%d", box_unit(&shown.box[b]));
    return buf;
}

static void unit_act_cb(lv_event_t *e)
{
    intptr_t u = (intptr_t)lv_event_get_user_data(e);
    int b = (int)(u >> 4), which = (int)(u & 15);
    char lb[8];
    const char *label = box_label(b, lb);
    static const char *acts[] = { "refresh", "clear_error", "retry" };
    k2core_cfs_action(label, acts[which]);
    ui_toast_fmt(false, "%s: %s", label, which == 0 ? "re-reading the tags" : which == 1 ? "clearing the error" : "retrying");
}

static void load_go(void *ud)
{
    intptr_t u = (intptr_t)ud;
    int b = (int)(u >> 4), s = (int)(u & 15);
    if (b >= shown.nbox || s >= shown.box[b].nslots) return;
    k2core_cfs_action(shown.box[b].slot[s].label, "load");
}

static void tile_load_cb(lv_event_t *e)
{
    intptr_t u = (intptr_t)lv_event_get_user_data(e);
    int b = (int)(u >> 4), s = (int)(u & 15);
    if (b >= shown.nbox || s >= shown.box[b].nslots) return;
    if (shown.box[b].type == 1) { ui_load_guide(); return; }
    const cfs_slot_t *sl = &shown.box[b].slot[s];
    char t[64], body[240], d[64];
    if (sl->name[0] && strstr(sl->name, sl->type)) snprintf(d, sizeof d, "%s", sl->name);
    else snprintf(d, sizeof d, "%s %s", sl->type, sl->name);
    snprintf(t, sizeof t, "Load %s (%s)?", sl->label, d);
    snprintf(body, sizeof body, "The printer heats, cuts and retracts whatever is in the toolhead, feeds bay %s to the "
             "toolhead and purges until the colour is clean. About two minutes; progress shows on the toolhead card.", sl->label);
    ui_confirm(t, body, "Load", false, load_go, (void *)u);
}

static void eject_go(void *ud) { (void)ud; k2core_cfs_action("T1", "unload"); }

static void eject_cb(lv_event_t *e)
{
    (void)e;
    ui_confirm("Unload the toolhead to the CFS?", "The printer heats, cuts the filament at the toolhead and retracts it back "
               "to its CFS bay. For the spool holder use its own Unload guide.", "Unload", false, eject_go, NULL);
}

static void check_cb(lv_event_t *e)
{
    (void)e;
    int n = 0;
    for (int b = 0; b < shown.nbox; b++) {
        if (shown.box[b].type == 1 || !shown.box[b].state) continue;
        char lb[8];
        k2core_cfs_action(box_label(b, lb), "refresh");
        n++;
    }
    k2core_refresh_status();
    ui_toast_fmt(false, n ? "Re-reading every bay of %d CFS unit%s and k2core's state" : "Asking k2core for its state", n, n == 1 ? "" : "s");
}

static void tile_cb(lv_event_t *e)
{
    intptr_t u = (intptr_t)lv_event_get_user_data(e);
    int b = (int)(u >> 4), s = (int)(u & 15);
    if (b >= shown.nbox || s >= shown.box[b].nslots) return;
    if (shown.box[b].type == 1) { ui_load_guide(); return; }
    if (!shown.k2ctl_up) { ui_toast_fmt(true, "Setting a bay's filament goes through k2ctl, which is not reachable"); return; }
    ui_pick_profile(shown.box[b].id, shown.box[b].slot[s].id, shown.box[b].slot[s].label);
}

static void load_cb(lv_event_t *e) { (void)e; ui_load_guide(); }
static void unload_cb(lv_event_t *e) { (void)e; ui_unload_guide(); }
static void stop_cb(lv_event_t *e) { (void)e; k2core_cfs_action("EXT", "cancel"); }

static void cfs_toggle_do(void *ud) { k2core_cfs_action("EXT", ud ? "disable" : "enable"); }

static void cfs_toggle_cb(lv_event_t *e)
{
    (void)e;
    if (ui_busy(&shown)) { ui_toast_fmt(true, "Not while printing"); return; }
    if (shown.cfs_enable == 0) cfs_toggle_do(NULL);
    else ui_confirm("Print from the spool holder only?",
                    "Prints then feed from the external spool holder and the CFS bays stay out of it until "
                    "CFS printing is switched back on. k2core does this by itself for a TPU job; set it here "
                    "to keep it that way.", "Spool holder only", false, cfs_toggle_do, (void *)1);
}

void cfs_create(lv_obj_t *parent)
{
    grid = mk_box(parent);
    place(grid, "cfs.grid");
    lv_obj_add_flag(grid, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_scroll_dir(grid, LV_DIR_VER);
    lv_obj_set_flex_flow(grid, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(grid, 8, 0);
    bool portrait = layout_portrait();

    // what the toolhead holds, and the spool holder's two guides
    head = mk_card(grid);
    lv_obj_set_size(head, LV_PCT(100), LV_SIZE_CONTENT);
    lv_obj_set_style_pad_all(head, 10, 0);
    lv_obj_t *top = mk_box(head);
    lv_obj_set_size(top, LV_PCT(100), 40);
    h_sw = mk_swatch(top, 30, C_DIM);
    lv_obj_align(h_sw, LV_ALIGN_LEFT_MID, 0, 0);
    h_what = mk_label(top, F16, C_TEXT, "Toolhead");
    lv_obj_align(h_what, LV_ALIGN_LEFT_MID, 42, -10);
    lv_obj_set_width(h_what, LV_PCT(80));
    lv_label_set_long_mode(h_what, LV_LABEL_LONG_DOT);
    h_line = mk_label(top, F12, C_MUTED, "");
    lv_obj_align(h_line, LV_ALIGN_LEFT_MID, 42, 11);
    lv_obj_set_width(h_line, LV_PCT(80));
    lv_label_set_long_mode(h_line, LV_LABEL_LONG_DOT);
    lv_obj_t *row = mk_box(head);
    lv_obj_set_size(row, LV_PCT(100), LV_SIZE_CONTENT);
    lv_obj_set_pos(row, 0, 46);
    lv_obj_set_flex_flow(row, LV_FLEX_FLOW_ROW_WRAP);
    lv_obj_set_style_pad_gap(row, 8, 0);
    h_load = mk_btn(row, LV_SYMBOL_DOWNLOAD, "Load holder", BTN_PRIMARY);
    h_unload = mk_btn(row, LV_SYMBOL_UPLOAD, "Unload holder", BTN_NORMAL);
    h_eject = mk_btn(row, LV_SYMBOL_EJECT, "Unload toolhead", BTN_NORMAL);
    h_cfs = mk_btn(row, LV_SYMBOL_LIST, "CFS printing", BTN_NORMAL);
    h_check = mk_btn(row, LV_SYMBOL_REFRESH, "Check status", BTN_NORMAL);
    h_stop = mk_btn(row, LV_SYMBOL_STOP, "Stop", BTN_DANGER);
    lv_obj_t *btns[] = { h_load, h_unload, h_eject, h_cfs, h_check, h_stop };
    for (int i = 0; i < 6; i++) {
        lv_obj_set_size(btns[i], portrait ? LV_PCT(48) : 140, 44);
        lv_obj_set_style_text_font(btns[i], F14, 0);
    }
    lv_obj_add_event_cb(h_load, load_cb, LV_EVENT_CLICKED, NULL);
    lv_obj_add_event_cb(h_unload, unload_cb, LV_EVENT_CLICKED, NULL);
    lv_obj_add_event_cb(h_eject, eject_cb, LV_EVENT_CLICKED, NULL);
    lv_obj_add_event_cb(h_cfs, cfs_toggle_cb, LV_EVENT_CLICKED, NULL);
    lv_obj_add_event_cb(h_check, check_cb, LV_EVENT_CLICKED, NULL);
    lv_obj_add_event_cb(h_stop, stop_cb, LV_EVENT_CLICKED, NULL);
    h_op = mk_label(head, F14, C_ACCENT, "");
    lv_obj_set_width(h_op, LV_PCT(100));
    lv_label_set_long_mode(h_op, LV_LABEL_LONG_DOT);
    // the card is laid out by flex so the op line sits under the buttons
    lv_obj_set_flex_flow(head, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(head, 6, 0);

    src = mk_label(grid, F12, C_DIM, "");
    empty = mk_label(grid, F16, C_MUTED, "No CFS data yet. It comes from k2ctl (/api/status) until k2core runs.");
    lv_obj_set_width(empty, LV_PCT(100));
    lv_label_set_long_mode(empty, LV_LABEL_LONG_WRAP);
    for (int b = 0; b < CFS_MAX_BOX; b++) {
        lv_obj_t *c = mk_card(grid);
        lv_obj_set_size(c, LV_PCT(100), LV_SIZE_CONTENT);
        lv_obj_set_flex_flow(c, LV_FLEX_FLOW_ROW_WRAP);
        lv_obj_set_style_pad_gap(c, 8, 0);
        boxhead[b] = mk_label(c, F14, C_MUTED, "");
        lv_obj_set_width(boxhead[b], LV_PCT(100));
        // the unit's own actions (k2core) on a row of their own: re-read every tag, clear its
        // error, retry after a jam
        lv_obj_t *ar = mk_box(c);
        lv_obj_set_size(ar, LV_PCT(100), 36);
        lv_obj_set_flex_flow(ar, LV_FLEX_FLOW_ROW);
        lv_obj_set_style_pad_column(ar, 8, 0);
        b_reread[b] = mk_btn(ar, LV_SYMBOL_REFRESH, "Re-read tags", BTN_GHOST);
        b_clear[b] = mk_btn(ar, LV_SYMBOL_OK, "Clear error", BTN_GHOST);
        b_retry[b] = mk_btn(ar, LV_SYMBOL_PLAY, "Retry", BTN_GHOST);
        lv_obj_t *ub[] = { b_reread[b], b_clear[b], b_retry[b] };
        for (int i = 0; i < 3; i++) {
            lv_obj_set_size(ub[i], portrait ? LV_PCT(31) : 136, 36);
            lv_obj_set_style_text_font(ub[i], F12, 0);
            lv_obj_add_event_cb(ub[i], unit_act_cb, LV_EVENT_CLICKED, (void *)(intptr_t)(b << 4 | i));
        }
        for (int s = 0; s < CFS_SLOTS; s++) {
            lv_obj_t *t = lv_button_create(c);
            lv_obj_remove_style_all(t);
            lv_obj_set_size(t, portrait ? LV_PCT(48) : LV_PCT(24), 78);
            lv_obj_set_style_radius(t, 9, 0);
            lv_obj_set_style_bg_opa(t, LV_OPA_COVER, 0);
            lv_obj_set_style_bg_color(t, lv_color_hex(C_ELEV), 0);
            lv_obj_set_style_bg_color(t, lv_color_hex(C_PANEL3), LV_STATE_PRESSED);
            lv_obj_set_style_border_width(t, 1, 0);
            lv_obj_set_style_border_color(t, lv_color_white(), 0);
            lv_obj_set_style_border_opa(t, OPA_LINE, 0);
            lv_obj_set_style_border_color(t, lv_color_hex(C_ACCENT), LV_STATE_CHECKED);
            lv_obj_set_style_border_opa(t, LV_OPA_COVER, LV_STATE_CHECKED);
            lv_obj_set_style_border_width(t, 2, LV_STATE_CHECKED);
            lv_obj_add_event_cb(t, tile_cb, LV_EVENT_CLICKED, (void *)(intptr_t)(b << 4 | s));
            sw[b][s] = mk_swatch(t, 28, C_DIM);
            lv_obj_set_pos(sw[b][s], 8, 8);
            t_lbl[b][s] = mk_label(t, F16, C_TEXT, "");
            lv_obj_set_pos(t_lbl[b][s], 44, 6);
            t_type[b][s] = mk_label(t, F12, C_MUTED, "");
            lv_obj_set_pos(t_type[b][s], 44, 28);
            lv_obj_set_width(t_type[b][s], LV_PCT(52));
            lv_label_set_long_mode(t_type[b][s], LV_LABEL_LONG_DOT);
            t_pct[b][s] = mk_label(t, F12, C_DIM, "");
            lv_obj_set_pos(t_pct[b][s], 8, 54);
            // load this bay into the toolhead (the holder's says Guide)
            t_load[b][s] = mk_btn(t, LV_SYMBOL_DOWNLOAD, "Load", BTN_NORMAL);
            lv_obj_set_size(t_load[b][s], 68, 30);
            lv_obj_set_style_text_font(t_load[b][s], F12, 0);
            lv_obj_align(t_load[b][s], LV_ALIGN_TOP_RIGHT, -6, 6);
            lv_obj_add_event_cb(t_load[b][s], tile_load_cb, LV_EVENT_CLICKED, (void *)(intptr_t)(b << 4 | s));
            tile[b][s] = t;
        }
        boxcard[b] = c;
    }
}

// the slot feeding the toolhead, or NULL
static const cfs_slot_t *feeding(const printer_t *p, const cfs_box_t **bx)
{
    for (int i = 0; i < p->nbox; i++)
        for (int s = 0; s < p->box[i].nslots; s++) {
            const cfs_slot_t *sl = &p->box[i].slot[s];
            if (sl->selected || (p->cfs_active[0] && !strcmp(sl->label, p->cfs_active))) { *bx = &p->box[i]; return sl; }
        }
    return NULL;
}

static const char *slot_desc(const cfs_slot_t *sl, char *b, size_t n)
{
    if (!sl->state) return "empty";
    if (sl->name[0] && strstr(sl->name, sl->type)) snprintf(b, n, "%s", sl->name);
    else if (sl->name[0] || sl->type[0]) snprintf(b, n, "%s %s", sl->type, sl->name);
    else return "filament";
    return b;
}

static void head_update(const printer_t *p)
{
    char b[200], d[96];
    const cfs_box_t *bx = NULL;
    const cfs_slot_t *fs = feeding(p, &bx);
    const cfs_box_t *rack = NULL;
    for (int i = 0; i < p->nbox; i++) if (p->box[i].type == 1) rack = &p->box[i];
    uint32_t col = C_DIM;
    if (fs) {
        snprintf(b, sizeof b, "Toolhead: %s from %s", slot_desc(fs, d, sizeof d), bx->type == 1 ? "the spool holder" : fs->label);
        col = fs->color;
    } else if (p->cfs_enable == 0 && p->fil_detected) {
        const char *what = rack && rack->nslots ? slot_desc(&rack->slot[0], d, sizeof d) : NULL;
        if (!what || !strcmp(what, "empty")) what = p->rack_known ? "filament" : "unknown filament";
        snprintf(b, sizeof b, "Toolhead: %s from the spool holder", what);
        col = rack && rack->nslots && rack->slot[0].state ? rack->slot[0].color : p->rack_color;
    } else if (p->cfs_enable == 0) {
        snprintf(b, sizeof b, "Toolhead: empty (prints feed from the spool holder)");
    } else if (p->fil_detected) {
        snprintf(b, sizeof b, "Toolhead: filament in, no bay feeding");
    } else {
        snprintf(b, sizeof b, "Toolhead: empty");
    }
    lbl_set(h_what, b);
    { lv_color_t c_ = lv_color_hex(col); if (!lv_color_eq(lv_obj_get_style_bg_color(h_sw, 0), c_)) lv_obj_set_style_bg_color(h_sw, c_, 0); }
    const char *rd = rack && rack->nslots ? slot_desc(&rack->slot[0], d, sizeof d) : "?";
    if (!strcmp(rd, "empty") && p->rack_known) rd = p->rack_code;
    snprintf(b, sizeof b, "switch: %s     CFS printing: %s     spool holder: %s",
             p->fil_detected ? "filament" : "empty",
             p->cfs_enable == 0 ? "off (spool holder)" : p->cfs_enable == 1 ? "on" : "?", rd);
    lbl_set(h_line, b);
    btn_set_text(h_cfs, LV_SYMBOL_LIST, p->cfs_enable == 0 ? "CFS printing: off" : "CFS printing: on");
    btn_set_kind(h_cfs, p->cfs_enable == 0 ? BTN_PRIMARY : BTN_NORMAL);
    bool busy = ui_busy(p) || p->prep_running;
    set_enabled(h_load, !busy && !p->op_running);
    set_enabled(h_unload, !busy && !p->op_running);
    set_enabled(h_eject, !busy && !p->op_running && p->k2core_seen);
    set_enabled(h_cfs, !busy && !p->op_running && p->k2core_seen);
    set_enabled(h_check, p->k2core_seen);
    vis(h_stop, p->op_running);
    if (p->op_running) {
        const char *step = p->op_step[0] ? p->op_step : "starting";
        snprintf(b, sizeof b, LV_SYMBOL_LOOP "  %s %s: %s  (%d/%d)   nozzle %.0f" DEG, p->op_action,
                 !strcmp(p->op_slot, "rack") ? "spool holder" : p->op_slot, step, p->op_done + 1, p->op_steps, (double)p->ext_t);
        lbl_color(h_op, C_ACCENT);
    } else if (p->op_stage[0] && strcmp(p->op_stage, "done")) {
        snprintf(b, sizeof b, LV_SYMBOL_WARNING "  last %s %s: %s", p->op_action, p->op_stage, p->op_error);
        lbl_color(h_op, C_WARN);
    } else if (!strcmp(p->op_stage, "done")) {
        snprintf(b, sizeof b, LV_SYMBOL_OK "  last %s of %s done", p->op_action, !strcmp(p->op_slot, "rack") ? "the spool holder" : p->op_slot);
        lbl_color(h_op, C_MUTED);
    } else b[0] = 0;
    lbl_set(h_op, b);
    vis(h_op, b[0] != 0);
}

void cfs_update(const printer_t *p)
{
    shown = *p;
    head_update(p);
    char b[200];
    if (p->cfs_source[0])
        snprintf(b, sizeof b, "Source: %s%s.  Tap a bay to set its filament or load it; tap the spool holder for the guide.", p->cfs_source,
                 p->cfs_connected ? "" : " (CFS not connected)");
    else b[0] = 0;
    lbl_set(src, b);
    vis(empty, !p->nbox);
    for (int i = 0; i < CFS_MAX_BOX; i++) {
        vis(boxcard[i], i < p->nbox);
        if (i >= p->nbox) continue;
        const cfs_box_t *bx = &p->box[i];
        if (bx->type == 1) snprintf(b, sizeof b, "EXTERNAL SPOOL HOLDER     tap for the loading guide");
        else snprintf(b, sizeof b, "CFS %d     %.0f" DEG "C     %.0f %% humidity%s", box_unit(bx), (double)bx->temp, (double)bx->humidity,
                      bx->state ? "" : "     not connected");
        lbl_set(boxhead[i], b);
        bool idle = !ui_busy(p) && !p->prep_running && !p->op_running;
        bool paused = !strcmp(p->pstate, "paused");
        vis(b_reread[i], bx->type != 1);
        vis(b_clear[i], bx->type != 1);
        vis(b_retry[i], bx->type != 1 && paused);
        set_enabled(b_reread[i], idle && p->k2core_seen && bx->state);
        set_enabled(b_clear[i], (idle || paused) && p->k2core_seen);
        for (int s = 0; s < CFS_SLOTS; s++) {
            vis(tile[i][s], s < bx->nslots);
            if (s >= bx->nslots) continue;
            const cfs_slot_t *sl = &bx->slot[s];
            bool loaded = sl->state != 0;
            uint32_t col = loaded ? sl->color : C_PANEL3;
            if (bx->type == 1 && !loaded && p->rack_known) { col = p->rack_color; loaded = true; }
            { lv_color_t c_ = lv_color_hex(col); if (!lv_color_eq(lv_obj_get_style_bg_color(sw[i][s], 0), c_)) lv_obj_set_style_bg_color(sw[i][s], c_, 0); }
            lbl_set(t_lbl[i][s], bx->type == 1 ? "Holder" : sl->label);
            // k2ctl names often start with the type ("PLA Cyan"); don't say it twice
            if (!sl->state && bx->type == 1 && p->rack_known) snprintf(b, sizeof b, "code %s", p->rack_code);
            else if (!sl->state) snprintf(b, sizeof b, "empty");
            else if (sl->name[0] && strstr(sl->name, sl->type)) snprintf(b, sizeof b, "%s", sl->name);
            else snprintf(b, sizeof b, "%s %s", sl->type, sl->name);
            lbl_set(t_type[i][s], b);
            bool feeds = sl->selected || (p->cfs_active[0] && !strcmp(sl->label, p->cfs_active)) || (bx->type == 1 && p->cfs_enable == 0 && p->fil_detected);
            if (loaded && sl->percent >= 0 && bx->type != 1) snprintf(b, sizeof b, "%d %% left%s", sl->percent, feeds ? "   feeding" : "");
            else snprintf(b, sizeof b, "%s", feeds ? "feeding" : "");
            lbl_set(t_pct[i][s], b);
            if (feeds) lv_obj_add_state(tile[i][s], LV_STATE_CHECKED);
            else lv_obj_remove_state(tile[i][s], LV_STATE_CHECKED);
            if (bx->type == 1) btn_set_text(t_load[i][s], LV_SYMBOL_LIST, "Guide");
            else btn_set_text(t_load[i][s], LV_SYMBOL_DOWNLOAD, feeds ? "Feeding" : "Load");
            set_enabled(t_load[i][s], bx->type == 1 || (idle && p->k2core_seen && bx->state && sl->state && !feeds));
        }
    }
}
