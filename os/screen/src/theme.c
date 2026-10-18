// Widget helpers in the Falcon Technix look: near-black blue ground, hairline borders,
// one cyan accent, uppercase micro-labels, pill badges, spectrum progress bars.
#include "ui.h"
#include "fx.h"
#include <ctype.h>
#include <string.h>
#include <stdarg.h>
#include <stdio.h>

static lv_style_t st_card, st_btn, st_btn_pr, st_btn_primary, st_btn_danger, st_btn_ghost, st_btn_dis;
static lv_style_t st_pill, st_bar_bg, st_bar_ind;
static lv_grad_dsc_t spectrum;

void theme_init(lv_display_t *d)
{
    lv_theme_t *th = lv_theme_default_init(d, lv_color_hex(C_ACCENT), lv_color_hex(C_SPEC5), true, F16);
    lv_display_set_theme(d, th);

    lv_style_init(&st_card);
    lv_style_set_bg_color(&st_card, lv_color_hex(C_PANEL));
    lv_style_set_bg_opa(&st_card, LV_OPA_COVER);
    lv_style_set_border_color(&st_card, lv_color_white());
    lv_style_set_border_opa(&st_card, OPA_LINE);
    lv_style_set_border_width(&st_card, 1);
    lv_style_set_radius(&st_card, 12);
    lv_style_set_pad_all(&st_card, 10);
    lv_style_set_text_color(&st_card, lv_color_hex(C_TEXT));

    lv_style_init(&st_btn);
    lv_style_set_bg_color(&st_btn, lv_color_hex(C_PANEL3));
    lv_style_set_bg_opa(&st_btn, LV_OPA_COVER);
    lv_style_set_border_color(&st_btn, lv_color_white());
    lv_style_set_border_opa(&st_btn, OPA_LINE2);
    lv_style_set_border_width(&st_btn, 1);
    lv_style_set_radius(&st_btn, 9);
    lv_style_set_shadow_width(&st_btn, 0);
    lv_style_set_text_color(&st_btn, lv_color_hex(C_TEXT));
    lv_style_set_text_font(&st_btn, F16);
    lv_style_set_pad_hor(&st_btn, 10);
    lv_style_set_pad_ver(&st_btn, 8);

    lv_style_init(&st_btn_pr);
    lv_style_set_bg_color(&st_btn_pr, lv_color_hex(0x123344));
    lv_style_set_border_color(&st_btn_pr, lv_color_hex(C_ACCENT));
    lv_style_set_border_opa(&st_btn_pr, LV_OPA_COVER);

    lv_style_init(&st_btn_primary);
    lv_style_set_bg_color(&st_btn_primary, lv_color_hex(C_ACCENT));
    lv_style_set_border_color(&st_btn_primary, lv_color_hex(C_ACCENT));
    lv_style_set_text_color(&st_btn_primary, lv_color_hex(C_BG_DEEP));
    lv_style_set_shadow_color(&st_btn_primary, lv_color_hex(C_ACCENT));
    lv_style_set_shadow_width(&st_btn_primary, 14);
    lv_style_set_shadow_opa(&st_btn_primary, 70);

    lv_style_init(&st_btn_danger);
    lv_style_set_bg_color(&st_btn_danger, lv_color_hex(0x3a1418));
    lv_style_set_border_color(&st_btn_danger, lv_color_hex(C_BAD));
    lv_style_set_border_opa(&st_btn_danger, LV_OPA_COVER);
    lv_style_set_text_color(&st_btn_danger, lv_color_hex(C_BAD));

    lv_style_init(&st_btn_ghost);
    lv_style_set_bg_opa(&st_btn_ghost, LV_OPA_TRANSP);
    lv_style_set_border_opa(&st_btn_ghost, LV_OPA_TRANSP);
    lv_style_set_text_color(&st_btn_ghost, lv_color_hex(C_MUTED));

    lv_style_init(&st_btn_dis);
    lv_style_set_bg_color(&st_btn_dis, lv_color_hex(C_ELEV));
    lv_style_set_text_color(&st_btn_dis, lv_color_hex(C_DIM));
    lv_style_set_border_opa(&st_btn_dis, OPA_LINE);
    lv_style_set_shadow_width(&st_btn_dis, 0);

    lv_style_init(&st_pill);
    lv_style_set_radius(&st_pill, LV_RADIUS_CIRCLE);
    lv_style_set_border_width(&st_pill, 1);
    lv_style_set_pad_hor(&st_pill, 10);
    lv_style_set_pad_ver(&st_pill, 4);
    lv_style_set_text_font(&st_pill, F12);
    lv_style_set_text_letter_space(&st_pill, 2);
    lv_style_set_bg_opa(&st_pill, 30);

    // cyan -> blue -> violet, the dashboard's progress ring gradient
    memset(&spectrum, 0, sizeof spectrum);
    spectrum.dir = LV_GRAD_DIR_HOR;
    spectrum.stops_count = 3;
    spectrum.stops[0].color = lv_color_hex(C_ACCENT); spectrum.stops[0].frac = 0;   spectrum.stops[0].opa = LV_OPA_COVER;
    spectrum.stops[1].color = lv_color_hex(C_SPEC4);  spectrum.stops[1].frac = 128; spectrum.stops[1].opa = LV_OPA_COVER;
    spectrum.stops[2].color = lv_color_hex(C_SPEC5);  spectrum.stops[2].frac = 255; spectrum.stops[2].opa = LV_OPA_COVER;

    lv_style_init(&st_bar_bg);
    lv_style_set_bg_color(&st_bar_bg, lv_color_hex(C_PANEL3));
    lv_style_set_bg_opa(&st_bar_bg, LV_OPA_COVER);
    lv_style_set_radius(&st_bar_bg, 4);
    lv_style_init(&st_bar_ind);
    lv_style_set_bg_grad(&st_bar_ind, &spectrum);
    lv_style_set_bg_opa(&st_bar_ind, LV_OPA_COVER);
    lv_style_set_radius(&st_bar_ind, 4);
}

lv_obj_t *mk_box(lv_obj_t *parent)
{
    lv_obj_t *o = lv_obj_create(parent);
    lv_obj_remove_style_all(o);
    lv_obj_remove_flag(o, LV_OBJ_FLAG_SCROLLABLE);
    lv_obj_remove_flag(o, LV_OBJ_FLAG_CLICKABLE);
    return o;
}

void theme_level(int l)
{
    // full: cards slightly see-through so the particle field glimmers behind them
    lv_opa_t o = l >= FX_FULL ? 228 : LV_OPA_COVER;
    if (lv_style_get_prop(&st_card, LV_STYLE_BG_OPA, &(lv_style_value_t){0}) == LV_STYLE_RES_FOUND) {
        lv_style_value_t v;
        lv_style_get_prop(&st_card, LV_STYLE_BG_OPA, &v);
        if (v.num == o) return;
    }
    lv_style_set_bg_opa(&st_card, o);
    lv_obj_report_style_change(&st_card);
}

lv_obj_t *mk_card(lv_obj_t *parent)
{
    lv_obj_t *o = lv_obj_create(parent);
    lv_obj_remove_style_all(o);
    lv_obj_add_style(o, &st_card, 0);
    lv_obj_remove_flag(o, LV_OBJ_FLAG_SCROLLABLE);
    return o;
}

lv_obj_t *mk_label(lv_obj_t *parent, const lv_font_t *f, uint32_t color, const char *txt)
{
    lv_obj_t *l = lv_label_create(parent);
    lv_obj_set_style_text_font(l, f, 0);
    lv_obj_set_style_text_color(l, lv_color_hex(color), 0);
    lv_label_set_text(l, txt ? txt : "");
    return l;
}

lv_obj_t *mk_micro(lv_obj_t *parent, const char *txt)
{
    char up[96];
    size_t i = 0;
    for (; txt[i] && i < sizeof up - 1; i++) up[i] = (char)toupper((unsigned char)txt[i]);
    up[i] = 0;
    lv_obj_t *l = mk_label(parent, F12, C_DIM, up);
    lv_obj_set_style_text_letter_space(l, 2, 0);
    return l;
}

void btn_set_text(lv_obj_t *b, const char *icon, const char *txt)
{
    lv_obj_t *l = lv_obj_get_child(b, 0);
    if (!l) return;
    char t[160];
    if (icon && txt && *txt) snprintf(t, sizeof t, "%s  %s", icon, txt);
    else snprintf(t, sizeof t, "%s", icon ? icon : (txt ? txt : ""));
    lbl_set(l, t);
}

void lbl_set(lv_obj_t *l, const char *t)
{
    if (strcmp(lv_label_get_text(l), t)) lv_label_set_text(l, t);
}

void lbl_setf(lv_obj_t *l, const char *fmt, ...)
{
    char t[256];
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(t, sizeof t, fmt, ap);
    va_end(ap);
    lbl_set(l, t);
}

void lbl_color(lv_obj_t *l, uint32_t c)
{
    lv_color_t v = lv_color_hex(c);
    if (!lv_color_eq(lv_obj_get_style_text_color(l, 0), v)) lv_obj_set_style_text_color(l, v, 0);
}

// One line, clipped with an ellipsis at w pixels.
void label_clip(lv_obj_t *l, int w)
{
    lv_obj_set_width(l, w);
    lv_obj_set_height(l, lv_font_get_line_height(lv_obj_get_style_text_font(l, 0)));
    lv_label_set_long_mode(l, LV_LABEL_LONG_DOT);
}

void btn_set_kind(lv_obj_t *b, int kind)
{
    // the kind is kept in the button's user data (+1 so 0 means "not set yet")
    if ((intptr_t)lv_obj_get_user_data(b) == kind + 1) return;
    lv_obj_set_user_data(b, (void *)(intptr_t)(kind + 1));
    lv_obj_remove_style(b, &st_btn_primary, 0);
    lv_obj_remove_style(b, &st_btn_danger, 0);
    lv_obj_remove_style(b, &st_btn_ghost, 0);
    if (kind == BTN_PRIMARY) lv_obj_add_style(b, &st_btn_primary, 0);
    else if (kind == BTN_DANGER) lv_obj_add_style(b, &st_btn_danger, 0);
    else if (kind == BTN_GHOST) lv_obj_add_style(b, &st_btn_ghost, 0);
}

lv_obj_t *mk_btn(lv_obj_t *parent, const char *icon, const char *txt, int kind)
{
    lv_obj_t *b = lv_button_create(parent);
    lv_obj_remove_style_all(b);
    lv_obj_add_style(b, &st_btn, 0);
    lv_obj_add_style(b, &st_btn_pr, LV_STATE_PRESSED);
    lv_obj_add_style(b, &st_btn_pr, LV_STATE_CHECKED);
    btn_set_kind(b, kind);
    lv_obj_add_style(b, &st_btn_dis, LV_STATE_DISABLED);
    lv_obj_add_style(b, &st_btn_dis, LV_STATE_USER_1);   // btn_gate: greyed but still tappable
    fx_button(b);
    lv_obj_t *l = lv_label_create(b);
    lv_obj_center(l);
    btn_set_text(b, icon, txt);
    return b;
}

lv_obj_t *mk_pill(lv_obj_t *parent)
{
    lv_obj_t *l = lv_label_create(parent);
    lv_obj_add_style(l, &st_pill, 0);
    pill_set(l, "standby");
    return l;
}

void pill_set(lv_obj_t *pill, const char *state)
{
    const char *was = lv_obj_get_user_data(pill);
    if (was == state || (was && !strcmp(was, state))) return;
    static char words[16][24];      // a few distinct states; remember the last one per pill
    static int nw;
    const char *keep = NULL;
    for (int i = 0; i < nw; i++) if (!strcmp(words[i], state)) keep = words[i];
    if (!keep && nw < 16) { copy_str(words[nw], sizeof words[0], state); keep = words[nw++]; }
    lv_obj_set_user_data(pill, (void *)keep);
    uint32_t c = C_MUTED;
    if (!strcmp(state, "printing") || !strcmp(state, "ready") || !strcmp(state, "in_progress")) c = C_ACCENT;
    else if (!strcmp(state, "paused") || !strcmp(state, "startup") || !strcmp(state, "cancelled")) c = C_WARN;
    else if (!strcmp(state, "error") || !strcmp(state, "shutdown") || !strcmp(state, "offline") ||
             !strcmp(state, "disconnected") || !strncmp(state, "klippy", 6)) c = C_BAD;
    else if (!strcmp(state, "complete") || !strcmp(state, "completed") || !strcmp(state, "done")) c = C_OK;
    lv_obj_set_style_border_color(pill, lv_color_hex(c), 0);
    lv_obj_set_style_text_color(pill, lv_color_hex(c), 0);
    lv_obj_set_style_bg_color(pill, lv_color_hex(c), 0);
    char up[24];
    size_t i = 0;
    for (; state[i] && i < sizeof up - 1; i++) up[i] = (char)toupper((unsigned char)(state[i] == '_' ? ' ' : state[i]));
    up[i] = 0;
    lv_label_set_text(pill, up);
}

lv_obj_t *mk_bar(lv_obj_t *parent)
{
    lv_obj_t *b = lv_bar_create(parent);
    lv_obj_remove_style_all(b);
    lv_obj_add_style(b, &st_bar_bg, LV_PART_MAIN);
    lv_obj_add_style(b, &st_bar_ind, LV_PART_INDICATOR);
    lv_bar_set_range(b, 0, 1000);
    lv_obj_set_height(b, 8);
    return b;
}

lv_obj_t *mk_dot(lv_obj_t *parent)
{
    lv_obj_t *d = mk_box(parent);
    lv_obj_set_size(d, 8, 8);
    lv_obj_set_style_radius(d, LV_RADIUS_CIRCLE, 0);
    lv_obj_set_style_bg_opa(d, LV_OPA_COVER, 0);
    lv_obj_set_style_shadow_width(d, 8, 0);
    lv_obj_set_style_shadow_opa(d, 150, 0);
    dot_set(d, false);
    return d;
}

void dot_set(lv_obj_t *d, bool on)
{
    lv_color_t c = lv_color_hex(on ? C_OK : C_BAD);
    if (lv_color_eq(lv_obj_get_style_bg_color(d, 0), c)) return;
    lv_obj_set_style_bg_color(d, c, 0);
    lv_obj_set_style_shadow_color(d, c, 0);
}

lv_obj_t *mk_swatch(lv_obj_t *parent, int size, uint32_t color)
{
    lv_obj_t *s = mk_box(parent);
    lv_obj_set_size(s, size, size);
    lv_obj_set_style_radius(s, LV_RADIUS_CIRCLE, 0);
    lv_obj_set_style_bg_opa(s, LV_OPA_COVER, 0);
    lv_obj_set_style_bg_color(s, lv_color_hex(color), 0);
    lv_obj_set_style_border_width(s, 1, 0);
    lv_obj_set_style_border_color(s, lv_color_white(), 0);
    lv_obj_set_style_border_opa(s, OPA_LINE2, 0);
    return s;
}

void vis(lv_obj_t *o, bool on)
{
    bool hidden = lv_obj_has_flag(o, LV_OBJ_FLAG_HIDDEN);
    if (on && hidden) lv_obj_remove_flag(o, LV_OBJ_FLAG_HIDDEN);
    else if (!on && !hidden) lv_obj_add_flag(o, LV_OBJ_FLAG_HIDDEN);
}

// ---- gated buttons ----
// A greyed button that LVGL disables ignores taps without a word, and the owner cannot tell
// a dead button from a broken one. A gated button looks the same (LV_STATE_USER_1 carries
// the disabled style) but still gets its click, so the handler can say why nothing was sent.
#define GATE_MAX 64
static struct { lv_obj_t *o; char why[112]; } gates[GATE_MAX];

static void gate_gone(lv_event_t *e)
{
    lv_obj_t *o = lv_event_get_target_obj(e);
    for (int i = 0; i < GATE_MAX; i++) if (gates[i].o == o) gates[i].o = NULL;
}

void btn_gate(lv_obj_t *b, const char *why)
{
    int k = -1, free_i = -1;
    for (int i = 0; i < GATE_MAX; i++) {
        if (gates[i].o == b) k = i;
        else if (!gates[i].o && free_i < 0) free_i = i;
    }
    if (k < 0) {
        if (free_i < 0) { set_enabled(b, !why || !why[0]); return; }
        k = free_i;
        gates[k].o = b;
        gates[k].why[0] = 0;
        lv_obj_add_event_cb(b, gate_gone, LV_EVENT_DELETE, NULL);
    }
    bool on = !why || !why[0];
    copy_str(gates[k].why, sizeof gates[k].why, on ? "" : why);
    if (on) lv_obj_remove_state(b, LV_STATE_USER_1);
    else lv_obj_add_state(b, LV_STATE_USER_1);
    lv_obj_remove_state(b, LV_STATE_DISABLED);
}

const char *btn_gated(lv_obj_t *b)
{
    for (int i = 0; i < GATE_MAX; i++)
        if (gates[i].o == b) return gates[i].why[0] ? gates[i].why : NULL;
    return lv_obj_has_state(b, LV_STATE_DISABLED) ? "not available now" : NULL;
}

void set_enabled(lv_obj_t *o, bool on)
{
    if (on) lv_obj_remove_state(o, LV_STATE_DISABLED);
    else lv_obj_add_state(o, LV_STATE_DISABLED);
}
