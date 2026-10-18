// Home: model view, job card, temperatures and quick controls. Positions come from the
// layout table (home.model, home.job, home.temps, home.quick).
#include "ui.h"
#include "moon.h"
#include "k2ctl.h"
#include "k2core.h"
#include "fx.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <math.h>

static lv_obj_t *job_card, *job_file, *job_pill, *job_ring, *job_eta, *job_sub, *job_mini;
static roll_t r_temp[3];
static uint32_t last_shine;
static lv_obj_t *t_val[3], *t_tgt[3];
static lv_obj_t *q_pause, *q_stop, *q_light, *q_unclog, *q_files, *q_move;

// ---- quick controls ----
static void do_cancel(void *ud) { (void)ud; k2core_print_cancel(); }

// k2core paused the print because the toolhead was empty with the CFS on: the play button
// loads the slot k2core named and resumes (k2core_print_load_resume)
static bool load_offer(const printer_t *p)
{
    return p->eh_active && p->eh_slot[0] && !strcmp(p->pstate, "paused") && p->k2core_seen;
}

static void q_pause_cb(lv_event_t *e)
{
    printer_t p;
    state_get(&p);
    if (!strcmp(p.pstate, "printing")) moon_print_pause();
    else if (load_offer(&p)) { if (!p.op_running) k2core_print_load_resume(p.eh_slot); }
    else if (!strcmp(p.pstate, "paused")) moon_print_resume();
    else ui_show(SCR_FILES);
}

static bool job_ended(const printer_t *p)
{
    return !ui_busy(p) && p->filename[0] && (!strcmp(p->pstate, "cancelled") || !strcmp(p->pstate, "error"));
}

static void q_stop_cb(lv_event_t *e)
{
    printer_t p;
    state_get(&p);
    if (ui_busy(&p))
        ui_confirm("Stop the print?", "The print is cancelled and cannot be resumed. Klipper runs CANCEL_PRINT.",
                   "Stop print", true, do_cancel, NULL);
    else if (job_ended(&p))
        k2core_print_cancel();
    else
        ui_show(SCR_TEMPS);
}

static void q_light_cb(lv_event_t *e)
{
    printer_t p;
    state_get(&p);
    k2ctl_set_light(!p.light);
    printer_t *s = state_lock();      // show the change now, the next poll confirms it
    s->light = !p.light;
    state_unlock();
}

static void nav_to(lv_event_t *e) { ui_show((scr_id_t)(intptr_t)lv_event_get_user_data(e)); }

static lv_obj_t *temp_tile(lv_obj_t *parent, int i, const char *name, uint32_t color)
{
    lv_obj_t *t = mk_box(parent);
    lv_obj_set_flex_grow(t, 1);
    lv_obj_set_height(t, LV_PCT(100));
    lv_obj_add_flag(t, LV_OBJ_FLAG_CLICKABLE);
    lv_obj_add_event_cb(t, nav_to, LV_EVENT_CLICKED, (void *)SCR_TEMPS);
    lv_obj_t *bar = mk_box(t);
    lv_obj_set_size(bar, 3, LV_PCT(100));
    lv_obj_set_style_bg_opa(bar, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(bar, lv_color_hex(color), 0);
    lv_obj_set_style_radius(bar, 2, 0);
    lv_obj_t *n = mk_micro(t, name);
    lv_obj_set_pos(n, 10, 0);
    t_val[i] = mk_label(t, F28, C_TEXT, "--");
    lv_obj_set_pos(t_val[i], 10, 18);
    static char tfmt[3][12];
    snprintf(tfmt[i], sizeof tfmt[i], "%%.0f%s", loc_temp_suffix());
    roll_bind(&r_temp[i], t_val[i], tfmt[i]);
    t_tgt[i] = mk_label(t, F14, C_MUTED, "");
    lv_obj_set_pos(t_tgt[i], 10, 52);
    return t;
}

// ---- money leaving ----
// The cost so far sits under the percent in the ring. k2ctl's ledger is sampled every 10 s;
// between samples the figure climbs at the last measured rate, and every cent that ticks
// over sends a "$" floating up out of it (a burst, and a flinch, on each whole unit).
// What floats off is the real money: the largest coin or note of the locale's currency that
// the new total is a whole multiple of (every cent a cent, every fifth a nickel, every
// dollar the dollar bill), drawn from the bundle's share/currency/<iso>/ images. Without an
// image the currency's symbol floats instead.
static long spent_minor = -1;          // minor units shown so far, -1 none
static char spent_file[256];

#define IMG_CACHE 24
static struct { char key[40]; lv_image_dsc_t *img; } imgs[IMG_CACHE];
static int nimgs;

static lv_image_dsc_t *denom_image(const currency_def_t *c, const denom_t *d)
{
    char key[40];
    snprintf(key, sizeof key, "%s/%c%d", c->iso, d->kind, d->minor);
    for (int i = 0; i < nimgs; i++) if (!strcmp(imgs[i].key, key)) return imgs[i].img;
    lv_image_dsc_t *img = NULL;
    char path[300], iso[8];
    for (int i = 0; c->iso[i] && i < 7; i++) { iso[i] = (char)(c->iso[i] | 0x20); iso[i + 1] = 0; }
    snprintf(path, sizeof path, "%s/currency/%s/%s_%d_%d.png", g_set.assets, iso, d->kind == 'n' ? "note" : "coin",
             d->minor, d->kind == 'n' ? 96 : 32);
    FILE *f = fopen(path, "rb");
    if (f) {
        fseek(f, 0, SEEK_END);
        long len = ftell(f);
        fseek(f, 0, SEEK_SET);
        unsigned char *buf = len > 0 && len < (1 << 20) ? malloc((size_t)len) : NULL;
        if (buf && fread(buf, 1, (size_t)len, f) == (size_t)len && len > 24) {
            // the PNG header gives the aspect; coins show at 22 px, notes 34 px wide
            unsigned pw = ((unsigned)buf[16] << 24) | ((unsigned)buf[17] << 16) | ((unsigned)buf[18] << 8) | buf[19];
            unsigned ph = ((unsigned)buf[20] << 24) | ((unsigned)buf[21] << 16) | ((unsigned)buf[22] << 8) | buf[23];
            int w = d->kind == 'n' ? 34 : 22;
            int h = pw ? (int)((unsigned)w * ph / pw) : w;
            if (h < 1) h = 1;
            img = png_to_dsc(buf, (size_t)len, w, h);
        }
        free(buf);
        fclose(f);
    }
    if (nimgs < IMG_CACHE) { copy_str(imgs[nimgs].key, sizeof imgs[nimgs].key, key); imgs[nimgs].img = img; nimgs++; }
    return img;
}

static void spend_update(const printer_t *p, bool busy)
{
    if (!busy || !p->job_cost_at || strcmp(p->job_cost_file, p->filename)) {
        fx_ring_note(job_ring, "");
        spent_minor = -1;
        spent_file[0] = 0;
        return;
    }
    const currency_def_t *c = loc_currency(p->currency);
    double est = p->job_cost + p->job_cost_rate * (double)(now_ms() - p->job_cost_at) / 1000.0;
    if (est < 0) est = 0;
    long minor = (long)(est * (c ? c->per_major : 100));
    if (strcmp(spent_file, p->filename)) { copy_str(spent_file, sizeof spent_file, p->filename); spent_minor = -1; }
    if (spent_minor >= 0 && minor > spent_minor && c) {
        // every unit passed since the last look, newest last, so a quick run of cents all show
        long from = minor - spent_minor > 4 ? minor - 4 : spent_minor + 1;
        for (long m = from; m <= minor; m++) {
            const denom_t *best = NULL;
            for (int i = 0; i < c->ndenoms; i++) if (m % c->denoms[i].minor == 0) best = &c->denoms[i];
            if (!best) continue;
            bool big = best->minor >= c->per_major;
            fx_money(job_ring, denom_image(c, best), c->symbol, 1, big);
        }
    }
    if (spent_minor < 0 || minor != spent_minor) {
        char b[32];
        if (c) fmt_minor(b, sizeof b, c, minor);
        else snprintf(b, sizeof b, "%s%ld.%02ld", p->currency[0] ? p->currency : "$", minor / 100, minor % 100);
        fx_ring_note(job_ring, b);
    }
    spent_minor = minor;
}

void home_create(lv_obj_t *parent)
{
    rect_t m = layout("home.model");
    lv_obj_t *mw = mk_box(parent);
    place(mw, "home.model");
    model_create(mw, m.w, m.h);

    // job card: progress ring on the left, file and times on the right
    lv_obj_t *job = mk_card(parent);
    job_card = job;
    place(job, "home.job");
    rect_t jr = layout("home.job");
    int rs = jr.h - 20 - 18 > 100 ? 100 : jr.h - 20 - 18;
    lv_obj_t *hd = mk_micro(job, "Job");
    lv_obj_set_pos(hd, 0, 0);
    job_pill = mk_pill(job);
    lv_obj_align(job_pill, LV_ALIGN_TOP_RIGHT, 0, -3);
    job_ring = fx_ring_create(job, rs);
    lv_obj_set_pos(job_ring, -4, 16);
    int tx = rs + 6, tw = jr.w - 20 - tx;
    job_file = mk_label(job, F20, C_TEXT, "");
    lv_obj_set_pos(job_file, tx, 22);
    label_clip(job_file, tw);
    job_eta = mk_label(job, F14, C_TEXT, "");
    lv_obj_set_pos(job_eta, tx, 50);
    label_clip(job_eta, tw);
    job_sub = mk_label(job, F14, C_MUTED, "");
    lv_obj_set_pos(job_sub, tx, 70);
    label_clip(job_sub, tw);
    job_mini = mk_label(job, F14, C_MUTED, "");
    lv_obj_set_pos(job_mini, tx, 92);
    label_clip(job_mini, tw);

    // temperatures
    lv_obj_t *temps = mk_card(parent);
    place(temps, "home.temps");
    lv_obj_set_flex_flow(temps, LV_FLEX_FLOW_ROW);
    lv_obj_set_style_pad_column(temps, 8, 0);
    temp_tile(temps, 0, "Nozzle", C_NOZZLE);
    temp_tile(temps, 1, "Bed", C_BED);
    temp_tile(temps, 2, "Chamber", C_CHAMBER);

    // quick controls, two rows of three
    lv_obj_t *q = mk_card(parent);
    place(q, "home.quick");
    lv_obj_set_flex_flow(q, LV_FLEX_FLOW_ROW_WRAP);
    lv_obj_set_style_pad_all(q, 8, 0);
    lv_obj_set_style_pad_gap(q, 8, 0);
    rect_t qr = layout("home.quick");
    int bw = (qr.w - 16 - 16 - 2) / 3, bh = (qr.h - 16 - 8 - 2) / 2;
    q_pause = mk_btn(q, LV_SYMBOL_PLAY, "Print", BTN_PRIMARY);
    q_stop = mk_btn(q, LV_SYMBOL_STOP, "Stop", BTN_NORMAL);
    q_light = mk_btn(q, LV_SYMBOL_EYE_OPEN, "Light", BTN_NORMAL);
    q_unclog = mk_btn(q, LV_SYMBOL_DOWNLOAD, "Unclog", BTN_NORMAL);   // Heat & unclog (Fans is in the nav bar)
    q_move = mk_btn(q, LV_SYMBOL_GPS, "Move", BTN_NORMAL);
    q_files = mk_btn(q, LV_SYMBOL_DIRECTORY, "Files", BTN_NORMAL);
    lv_obj_t *all[] = { q_pause, q_stop, q_light, q_unclog, q_move, q_files };
    for (int i = 0; i < 6; i++) { lv_obj_set_size(all[i], bw, bh); lv_obj_set_style_text_font(all[i], F14, 0); }
    lv_obj_set_style_text_align(lv_obj_get_child(q_pause, 0), LV_TEXT_ALIGN_CENTER, 0);   // "Load T1A / and resume"
    lv_obj_add_flag(q_light, LV_OBJ_FLAG_CHECKABLE);
    lv_obj_add_event_cb(q_pause, q_pause_cb, LV_EVENT_CLICKED, NULL);
    lv_obj_add_event_cb(q_stop, q_stop_cb, LV_EVENT_CLICKED, NULL);
    lv_obj_add_event_cb(q_light, q_light_cb, LV_EVENT_CLICKED, NULL);
    lv_obj_add_event_cb(q_unclog, nav_to, LV_EVENT_CLICKED, (void *)SCR_NOZZLE);
    lv_obj_add_event_cb(q_move, nav_to, LV_EVENT_CLICKED, (void *)SCR_MOVE);
    lv_obj_add_event_cb(q_files, nav_to, LV_EVENT_CLICKED, (void *)SCR_FILES);
}

static void set_temp(int i, float actual, float target, bool known)
{
    char b[48];
    if (!known) { roll_text(&r_temp[i], "--"); lbl_set(t_tgt[i], ""); return; }
    roll_to(&r_temp[i], (double)lround(loc_temp_shown(actual)));
    if (target > 0) snprintf(b, sizeof b, LV_SYMBOL_RIGHT " %.0f%s", loc_temp_shown(target), loc_temp_suffix());
    else snprintf(b, sizeof b, "off");
    lbl_set(t_tgt[i], b);
    lbl_color(t_tgt[i], target > 0 ? C_WARN : C_DIM);
}

void home_update(const printer_t *p)
{
    bool ok = p->moon_up && !strcmp(p->klippy, "ready");
    set_temp(0, p->ext_t, p->ext_target, ok);
    set_temp(1, p->bed_t, p->bed_target, ok);
    // chamber: no target, the line says whether the exhaust fan is armed
    if (p->has_chamber) {
        roll_to(&r_temp[2], (double)lroundf(p->chamber_t));
        lbl_set(t_tgt[2], p->chamber_threshold > 0 ? "exhaust on" : "");
        lbl_color(t_tgt[2], C_DIM);
    } else {
        roll_text(&r_temp[2], "--");
        lbl_set(t_tgt[2], "");
    }

    char b[160], d1[32], d2[32];
    bool busy = ui_busy(p);
    bool idle = !p->filename[0] || !strcmp(p->pstate, "standby");
    pill_set(job_pill, p->moon_up ? p->pstate : "offline");
    if (idle) {
        lbl_set(job_file, "Nothing printing");
        lbl_set(job_eta, "Pick a file to start");
        lbl_set(job_sub, "");
        fx_ring_set(job_ring, 0, false);
        spend_update(p, false);
        snprintf(b, sizeof b, "Speed %.0f %%   Flow %.0f %%", (double)(p->speed_factor * 100), (double)(p->extrude_factor * 100));
        lbl_set(job_mini, b);
    } else {
        lbl_set(job_file, base_name(p->filename));
        job_track(p);
        float pr = job_progress(p);
        fx_ring_set(job_ring, pr * 100, busy);
        spend_update(p, busy);
        // time left: the slicer's estimate and progress, blended with the print's own pace (job.c)
        double left = job_time_left(p);
        if (left >= 0) {
            fmt_dur(d1, sizeof d1, left);
            time_t done = time(NULL) + (time_t)left;
            struct tm tm;
            localtime_r(&done, &tm);
            char clk[16];
            fmt_clock(clk, sizeof clk, &tm, false);
            snprintf(b, sizeof b, "%s left, done %s", d1, clk);
        } else {
            b[0] = 0;
        }
        lbl_set(job_eta, b);
        fmt_dur(d2, sizeof d2, p->print_duration);
        snprintf(b, sizeof b, "%s printing", d2);
        lbl_set(job_sub, b);
        if (p->total_layer > 0)
            snprintf(b, sizeof b, "Layer %d/%d   %.0f %% speed", p->cur_layer, p->total_layer, (double)(p->speed_factor * 100));
        else
            snprintf(b, sizeof b, "Speed %.0f %%   Flow %.0f %%", (double)(p->speed_factor * 100), (double)(p->extrude_factor * 100));
        lbl_set(job_mini, b);
        // a light sweep across the job card now and then while it prints
        if (busy && now_ms() - last_shine > 9000) { last_shine = now_ms(); fx_shine(job_card); }
    }

    // quick buttons follow the job state
    if (!strcmp(p->pstate, "printing")) { btn_set_text(q_pause, LV_SYMBOL_PAUSE, "Pause"); btn_set_kind(q_pause, BTN_NORMAL); }
    else if (load_offer(p)) {
        char t[40];
        if (p->op_running) snprintf(t, sizeof t, "Loading %s", p->eh_slot);
        else snprintf(t, sizeof t, "Load %s\nand resume", p->eh_slot);
        btn_set_text(q_pause, LV_SYMBOL_DOWNLOAD, t);
        btn_set_kind(q_pause, BTN_PRIMARY);
    }
    else if (!strcmp(p->pstate, "paused")) { btn_set_text(q_pause, LV_SYMBOL_PLAY, "Resume"); btn_set_kind(q_pause, BTN_PRIMARY); }
    else { btn_set_text(q_pause, LV_SYMBOL_PLAY, "Print"); btn_set_kind(q_pause, BTN_PRIMARY); }
    if (busy) { btn_set_text(q_stop, LV_SYMBOL_STOP, "Stop"); btn_set_kind(q_stop, BTN_DANGER); }
    else if (job_ended(p)) { btn_set_text(q_stop, LV_SYMBOL_CLOSE, "Clear"); btn_set_kind(q_stop, BTN_NORMAL); }
    else { btn_set_text(q_stop, LV_SYMBOL_CHARGE, "Heat"); btn_set_kind(q_stop, BTN_NORMAL); }
    set_enabled(q_pause, ok);
    set_enabled(q_stop, ok || !busy);
    set_enabled(q_light, p->k2ctl_up);
    if (p->light) lv_obj_add_state(q_light, LV_STATE_CHECKED);
    else lv_obj_remove_state(q_light, LV_STATE_CHECKED);
    set_enabled(q_move, !busy);
}

lv_obj_t *home_job_card(void) { return job_card; }
lv_obj_t *home_pause_btn(void) { return q_pause; }
