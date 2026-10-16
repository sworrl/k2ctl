// CFS: every bay of every unit with its filament, from k2core's state events when k2core
// runs, from k2ctl's /api/status until then. Tapping a bay opens the profile picker
// (k2ctl's /api/cfs/{box}/{slot}/material) and the load/unload actions (k2core).
#include "ui.h"
#include <stdio.h>
#include <string.h>

static lv_obj_t *grid, *src, *empty;
static lv_obj_t *boxcard[CFS_MAX_BOX], *boxhead[CFS_MAX_BOX];
static lv_obj_t *tile[CFS_MAX_BOX][CFS_SLOTS], *sw[CFS_MAX_BOX][CFS_SLOTS], *t_lbl[CFS_MAX_BOX][CFS_SLOTS];
static lv_obj_t *t_type[CFS_MAX_BOX][CFS_SLOTS], *t_pct[CFS_MAX_BOX][CFS_SLOTS];
static printer_t shown;

static void tile_cb(lv_event_t *e)
{
    intptr_t u = (intptr_t)lv_event_get_user_data(e);
    int b = (int)(u >> 4), s = (int)(u & 15);
    if (b >= shown.nbox || s >= shown.box[b].nslots) return;
    if (!shown.k2ctl_up) { ui_toast_fmt(true, "Setting a bay's filament goes through k2ctl, which is not reachable"); return; }
    ui_pick_profile(shown.box[b].id, shown.box[b].slot[s].id, shown.box[b].slot[s].label);
}

void cfs_create(lv_obj_t *parent)
{
    grid = mk_box(parent);
    place(grid, "cfs.grid");
    lv_obj_add_flag(grid, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_set_scroll_dir(grid, LV_DIR_VER);
    lv_obj_set_flex_flow(grid, LV_FLEX_FLOW_COLUMN);
    lv_obj_set_style_pad_row(grid, 8, 0);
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
        for (int s = 0; s < CFS_SLOTS; s++) {
            lv_obj_t *t = lv_button_create(c);
            lv_obj_remove_style_all(t);
            lv_obj_set_size(t, layout_portrait() ? LV_PCT(48) : LV_PCT(24), 74);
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
            lv_obj_set_width(t_type[b][s], LV_PCT(70));
            lv_label_set_long_mode(t_type[b][s], LV_LABEL_LONG_DOT);
            t_pct[b][s] = mk_label(t, F12, C_DIM, "");
            lv_obj_set_pos(t_pct[b][s], 8, 50);
            tile[b][s] = t;
        }
        boxcard[b] = c;
    }
}

void cfs_update(const printer_t *p)
{
    shown = *p;
    char b[200];
    if (p->cfs_source[0])
        snprintf(b, sizeof b, "Source: %s%s.  Tap a bay to set its filament.", p->cfs_source,
                 p->cfs_connected ? "" : " (CFS not connected)");
    else b[0] = 0;
    lbl_set(src, b);
    vis(empty, !p->nbox);
    for (int i = 0; i < CFS_MAX_BOX; i++) {
        vis(boxcard[i], i < p->nbox);
        if (i >= p->nbox) continue;
        const cfs_box_t *bx = &p->box[i];
        if (bx->type == 1) snprintf(b, sizeof b, "EXTERNAL SPOOL");
        else snprintf(b, sizeof b, "CFS %d     %.0f" DEG "C     %.0f %% humidity", bx->id + 1, (double)bx->temp, (double)bx->humidity);
        lbl_set(boxhead[i], b);
        for (int s = 0; s < CFS_SLOTS; s++) {
            vis(tile[i][s], s < bx->nslots);
            if (s >= bx->nslots) continue;
            const cfs_slot_t *sl = &bx->slot[s];
            bool loaded = sl->state != 0;
            { lv_color_t c_ = lv_color_hex(loaded ? sl->color : C_PANEL3); if (!lv_color_eq(lv_obj_get_style_bg_color(sw[i][s], 0), c_)) lv_obj_set_style_bg_color(sw[i][s], c_, 0); }
            lbl_set(t_lbl[i][s], sl->label);
            // k2ctl names often start with the type ("PLA Cyan"); don't say it twice
            if (!loaded) snprintf(b, sizeof b, "empty");
            else if (sl->name[0] && strstr(sl->name, sl->type)) snprintf(b, sizeof b, "%s", sl->name);
            else snprintf(b, sizeof b, "%s %s", sl->type, sl->name);
            lbl_set(t_type[i][s], b);
            if (loaded && sl->percent >= 0) snprintf(b, sizeof b, "%d %% left%s", sl->percent, sl->selected ? "   feeding" : "");
            else snprintf(b, sizeof b, "%s", sl->selected ? "feeding" : "");
            lbl_set(t_pct[i][s], b);
            if (sl->selected || !strcmp(sl->label, p->cfs_active)) lv_obj_add_state(tile[i][s], LV_STATE_CHECKED);
            else lv_obj_remove_state(tile[i][s], LV_STATE_CHECKED);
        }
    }
}
