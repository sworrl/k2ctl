// UI shell: theme, layout table, status bar, navigation, dialogs, toasts, and the
// screens. Everything here runs on the UI thread.
#ifndef K2_UI_H
#define K2_UI_H

#include "app.h"

// ---- Falcon Technix palette (k2ctl web/src/styles.css) ----
#define C_BG        0x05070d
#define C_BG_DEEP   0x03050a
#define C_PANEL     0x0b1018
#define C_ELEV      0x111826
#define C_INPUT     0x0d131d
#define C_PANEL3    0x182132
#define C_GRID      0x243140
#define C_TEXT      0xe6edf5
#define C_MUTED     0x8fa4ba
#define C_DIM       0x5d7188
#define C_ACCENT    0x22d3ee
#define C_ACCENT_DK 0x0e7490
#define C_OK        0x34d399
#define C_WARN      0xfbbf24
#define C_BAD       0xf87171
#define C_INFO      0x60a5fa
#define C_NOZZLE    0xf5476a
#define C_BED       0xd99a12
#define C_CHAMBER   0x3b93ff
#define C_SPEC1     0xff4d6d
#define C_SPEC2     0xffb000
#define C_SPEC3     0x3ddc84
#define C_SPEC4     0x2b8cff
#define C_SPEC5     0xb56cff
#define OPA_LINE    23    // rgba(255,255,255,.09)
#define OPA_LINE2   46    // rgba(255,255,255,.18)

#define F12 (&lv_font_montserrat_12)
#define F14 (&lv_font_montserrat_14)
#define F16 (&lv_font_montserrat_16)
#define F20 (&lv_font_montserrat_20)
#define F24 (&lv_font_montserrat_24)
#define F28 (&lv_font_montserrat_28)
#define F40 (&lv_font_montserrat_40)
#define DEG "\xC2\xB0"

enum { BTN_NORMAL, BTN_PRIMARY, BTN_DANGER, BTN_GHOST };

// theme.c
void theme_init(lv_display_t *d);
lv_obj_t *mk_card(lv_obj_t *parent);
lv_obj_t *mk_box(lv_obj_t *parent);                 // bare container, no style, no scroll
lv_obj_t *mk_label(lv_obj_t *parent, const lv_font_t *f, uint32_t color, const char *txt);
lv_obj_t *mk_micro(lv_obj_t *parent, const char *txt);   // small uppercase muted label
lv_obj_t *mk_btn(lv_obj_t *parent, const char *icon, const char *txt, int kind);
void btn_set_text(lv_obj_t *b, const char *icon, const char *txt);
void btn_set_kind(lv_obj_t *b, int kind);
lv_obj_t *mk_pill(lv_obj_t *parent);
void pill_set(lv_obj_t *pill, const char *state);   // colors by printer state word
lv_obj_t *mk_bar(lv_obj_t *parent);                 // spectrum progress bar
lv_obj_t *mk_dot(lv_obj_t *parent);
void dot_set(lv_obj_t *dot, bool on);
lv_obj_t *mk_swatch(lv_obj_t *parent, int size, uint32_t color);
void set_enabled(lv_obj_t *o, bool on);
void vis(lv_obj_t *o, bool on);                      // show/hide without redrawing if unchanged
void theme_level(int level);
void lbl_set(lv_obj_t *l, const char *text);          // no redraw when the text is unchanged
void lbl_setf(lv_obj_t *l, const char *fmt, ...);
void lbl_color(lv_obj_t *l, uint32_t color);
void label_clip(lv_obj_t *l, int w);                   // one line, ellipsis at w pixels

// layout.c: every placed rectangle in one table per orientation
typedef struct { int16_t x, y, w, h; } rect_t;
rect_t layout(const char *id);                       // falls back to the content area
bool layout_portrait(void);
void place(lv_obj_t *o, const char *id);

// ui.c
typedef enum { SCR_HOME, SCR_FILES, SCR_TEMPS, SCR_MOVE, SCR_CFS, SCR_FANS, SCR_COSTS, SCR_K2CTL, SCR_SETTINGS, SCR_COUNT } scr_id_t;
void ui_init(void);
void ui_rebuild(void);                               // after a rotation change
void ui_show(scr_id_t id);
scr_id_t ui_current(void);
void ui_toast_fmt(bool error, const char *fmt, ...);
typedef void (*confirm_cb)(void *ud);
void ui_confirm(const char *title, const char *body, const char *ok, bool danger, confirm_cb cb, void *ud);
lv_obj_t *ui_modal(const char *title, int w, int h, lv_obj_t **body);   // returns the backdrop
void ui_modal_close(lv_obj_t *backdrop);
bool ui_busy(const printer_t *p);                     // printing or paused

// screens: create builds widgets inside parent (the content area); update runs ~5 Hz
// while the screen is shown; show runs when the user opens it.
void home_create(lv_obj_t *parent);    void home_update(const printer_t *p);
void files_create(lv_obj_t *parent);   void files_update(const printer_t *p);   void files_show(void);
void temps_create(lv_obj_t *parent);   void temps_update(const printer_t *p);
void move_create(lv_obj_t *parent);    void move_update(const printer_t *p);
void cfs_create(lv_obj_t *parent);     void cfs_update(const printer_t *p);
void fans_create(lv_obj_t *parent);    void fans_update(const printer_t *p);
void costs_create(lv_obj_t *parent);   void costs_update(const printer_t *p);   void costs_show(void);
void k2ctl_create(lv_obj_t *parent);  void k2ctl_update(const printer_t *p);   void k2ctl_show(void);
void settings_create(lv_obj_t *parent); void settings_update(const printer_t *p);

// dialogs.c: number entry and the CFS profile picker, shared by several screens
typedef void (*number_cb)(void *ud, double v);
void ui_edit_number(const char *title, double value, double min, double max, int decimals, number_cb cb, void *ud);
void ui_pick_profile(int box, int slot, const char *label);
void ui_edit_text(const char *title, const char *value, void (*cb)(void *, const char *), void *ud);
void files_poll(const printer_t *p);   // keeps the file list fresh from any screen

// boot.c
int app_init(const char *conf_path, const char *moon, const char *k2ctl, bool offline);
int bench_run(int secs_per_phase);     // bench.c: prints a table, returns 0
uint32_t app_step(void);               // one main-loop pass; returns ms until the next timer
void k2ctl_open_costs(void);    // cost settings editor, also used by the screenshot script

// model.c: the toolpath view on the home screen
void model_create(lv_obj_t *parent, int w, int h);
void model_update(const printer_t *p);
void model_preview(const char *path);                // show this file while idle
bool model_ready(void);
void model_set_view(int v);                          // 0 live, 1 finished model, 2 camera
void model_view_size(int *w, int *h);
lv_obj_t *home_job_card(void);

// files.c, used by the desktop screenshot script
void files_select_index(int i);
void costs_open_index(int i);

#endif
