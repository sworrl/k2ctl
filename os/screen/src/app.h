// k2screen: touchscreen app for the Creality K2, LVGL 9 on the Linux framebuffer.
// Shared types and helpers. Every module includes this.
#ifndef K2_APP_H
#define K2_APP_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include "lvgl.h"
#include "cJSON.h"

#define K2SCREEN_VERSION "0.1.0"

// ---- settings (conf.c) -------------------------------------------------------------
// Plain key=value file. Defaults are written back the first time anything is saved.
typedef struct {
    char path[256];          // where the file lives
    char moonraker[96];      // host:port of Moonraker
    char k2ctl[96];          // host:port of k2ctl
    char fb[64];             // framebuffer device
    char touch[64];          // evdev touch device
    int rotation;            // 0, 90, 180, 270: how the UI is turned onto the panel
    int touch_swap_xy;       // extra touch fixes on top of rotation, 0 or 1
    int touch_invert_x;
    int touch_invert_y;
    int brightness;          // 0..100
    int sleep_min;           // blank the panel after this many idle minutes, 0 = never
    int view_top;            // model view: 0 iso, 1 top
    int nozzle_max;          // highest target the temps screen will send
    int bed_max;
    int use_k2core;          // try the k2core agent methods before the fallbacks
    char brightness_cmd[128];// printf format, %d = 0..100
    char screen_on_cmd[128]; // empty: brightness_cmd with `brightness`
    char screen_off_cmd[128];// empty: brightness_cmd with 0
    char revert_cmd[128];
    char k2ctl_https[128];   // k2ctl's HTTPS name, e.g. https://k2ctl.example.com (k2ctl has no API for it)
    char camera[96];         // host:port of k2cam's screen feed
    char cam_mode[8];        // key (1 picture a second, cheap) or smooth (k2cam caps its CPU)
    int fx_level;            // 2 full, 1 lite, 0 basic
    int overlay;             // FPS/CPU overlay
    int ambient_s;           // ambient effects run this long after a touch or state change, 0 = always
    int view_cycle_s;        // model area cycles live/model/camera every N s, 0 = off
    // locale (locale.h): "auto" and 0 mean "as the locale does"; clocks are 24-hour only
    char locale[16];         // "auto" or a code like en_US, de_DE, ja_JP
    char currency[8];        // "auto" (k2ctl's symbol read in the locale) or ISO 4217
    int number_style;        // NUM_*
    int date_style;          // DATE_*
    int clock_style;         // CLOCK_* (every one 24-hour)
    int clock_seconds;       // status bar clock shows seconds
    int temp_unit;           // 0 °C, 1 °F
    int length_unit;         // 0 mm, 1 in
    int weight_unit;         // 0 g, 1 oz
    char assets[128];        // folder with currency/<iso>/*.png (the bundle's share/)
} settings_t;

extern settings_t g_set;
void conf_defaults(settings_t *s);
int conf_load(settings_t *s, const char *path);
int conf_save(const settings_t *s);

// ---- printer state (state.c) -------------------------------------------------------
// Written by the network threads, read by the UI through state_get() under a lock.
#define CFS_MAX_BOX 5
#define CFS_SLOTS 4

typedef struct {
    int id;                  // slot id k2ctl uses in /api/cfs/{box}/{slot}
    char label[8];           // T1A .. T4D, or EXT
    char type[24];
    char name[48];
    char vendor[32];
    uint32_t color;          // 0xRRGGBB
    int percent;             // -1 unknown
    int state;               // 0 empty, other = loaded (k2ctl's meaning)
    bool selected;
} cfs_slot_t;

typedef struct {
    int id;
    int type;                // 0 CFS unit, 1 external holder
    int state;
    float temp, humidity;
    int nslots;
    cfs_slot_t slot[CFS_SLOTS];
} cfs_box_t;

// one k2core fault record (os/core/API.md "Fault record"), the fields the screen shows
#define FAULT_MAX 6
typedef struct {
    char id[40];
    char message[160];
    char when_txt[32];       // "time" as k2core sent it (ISO 8601, UTC)
    int64_t when;            // the same as Unix seconds, 0 when it did not parse
    int code;
    bool error;              // severity error (else warning)
    bool printing;           // it happened while a print ran
} fault_t;

typedef struct {
    // Moonraker link and Klipper state
    bool moon_up;            // websocket connected
    char model[32];          // e.g. "Creality K2", "Creality K2 Pro", "Creality K2 Plus"
    char klippy[16];         // ready, startup, shutdown, error, disconnected
    char klippy_msg[160];
    // temperatures
    float ext_t, ext_target, ext_power;
    float bed_t, bed_target, bed_power;
    float chamber_t;
    bool has_chamber;
    // job (print_stats, virtual_sdcard, display_status)
    char filename[256];
    char pstate[16];         // standby printing paused complete cancelled error
    char pmessage[160];
    float print_duration, total_duration, filament_used;
    float progress;          // 0..1, virtual_sdcard (bytes of the file read)
    float disp_progress;     // 0..1, display_status: the slicer's M73 progress while printing, else bytes
    float job_est_s;         // the slicer's estimate for the running file from virtual_sdcard.cur_print_data
                             // (Creality's Klipper), 0 on stock Klipper; job.c fills the gap
    uint32_t file_position;
    uint32_t file_size;
    int cur_layer, total_layer;
    // what the running job has cost so far, from k2ctl's ledger (polled every 10 s while
    // busy): filament plus metered electricity, and the rate it was climbing at
    float job_cost;          // currency units
    float job_cost_rate;     // per second, from the last two ledger samples
    uint32_t job_cost_at;    // now_ms() of the sample, 0 none
    char job_cost_file[256]; // the file that cost belongs to
    char currency[8];        // k2ctl's currency symbol, "$"
    // motion
    float live[4];           // motion_report.live_position
    float live_velocity;
    char homed[8];           // toolhead.homed_axes, e.g. "xyz"
    float speed_factor, extrude_factor;
    float part_fan;          // fan.speed 0..1
    uint32_t motion_seq;     // bumps on every live_position update
    // k2ctl (polled)
    bool k2ctl_up;
    bool light;
    float chamber_threshold; // exhaust fan runs above this, M141 (k2ctl chamber.fan_target)
    char k2ctl_version[32];
    int fan_part, fan_aux, fan_chamber;     // percent, -1 unknown
    bool cfs_connected;
    char cfs_source[16];     // "k2ctl" or "k2core"
    char cfs_active[8];
    char cfs_map[16][8];     // virtual T1A..T4D (0..15) -> physical slot label (e.g. "T1B")
    int nbox;
    cfs_box_t box[CFS_MAX_BOX];
    // the filament path, straight from Klipper (moon.c): the toolhead's runout switch, the
    // box module's "print from the CFS" flag and whether it thinks filament is in the path,
    // and the external spool holder's material code and colour (filament_rack)
    bool fil_detected;       // filament_switch_sensor filament_sensor.filament_detected
    int cfs_enable;          // box.enable: 1 prints feed from the CFS, 0 from the spool holder, -1 unknown
    int box_filament;        // box.filament, -1 unknown
    char rack_code[12];      // filament_rack.material_type ("001001", "-1" none)
    uint32_t rack_color;     // 0xRRGGBB, from color_value
    bool rack_known;         // the code names a material
    // k2core's load/unload in progress (k2core_status.cfs_op)
    bool op_running;
    char op_action[12];      // load, unload
    char op_slot[8];         // T1A.., rack
    char op_step[56];        // the gcode step running now
    char op_stage[12];       // running, done, failed, aborted, "" never ran
    char op_error[120];
    int op_steps, op_done;
    bool op_offer_retry;     // a failed load/unload offers clear_error + retry (cfs_op.offer)
    // k2core paused a print because the toolhead was empty with the CFS on
    // (k2core_status.empty_head): "Load <slot> and resume" calls k2core_print_load_resume
    bool eh_active;
    char eh_slot[8];         // T1A..T4D
    char eh_stage[12];       // pausing, paused, loading, resuming, failed
    // k2core agent (os/core/API.md)
    bool k2core_seen;        // k2core answered k2core_status
    char k2core_version[16];
    fault_t faults[FAULT_MAX];   // active (unacknowledged) faults, newest first
    int nfaults;
    bool prep_running;       // k2core print prep in progress
    char prep_stage[32];
    int64_t prep_started;    // prep.started as Unix seconds, 0 unknown
    int prep_done, prep_total;
    bool power_loss_pending;
    bool power_loss_resume_ok;
    char power_loss_file[128];
    uint32_t files_seq;      // bumps on notify_filelist_changed
    // k2core heat and unclog (k2core_status.unclog, os/core/API.md)
    bool uc_seen;            // k2core sent an unclog block
    bool uc_running;         // an operation (jog, move, home, routine) runs
    char uc_state[12];       // idle running done failed cancelled
    char uc_kind[12];        // jog move home routine
    char uc_name[16];        // extrude retract purge access home pull_out purge cold_pull cut cool_down
    char uc_material[16];
    char uc_step[24];
    char uc_detail[96];
    char uc_error[120];
    int uc_nsteps, uc_stepi; // steps in the operation, index of the running one
    float uc_progress;       // 0..1
    char uc_prompt_id[16];   // "" no prompt
    char uc_prompt[160];
    char uc_buttons[4][12];
    int uc_nbuttons;
    bool uc_waiting;         // the routine waits for the answer
    bool uc_fan;             // the routine has the part fan on
    int uc_idle_off_s;       // nozzle watchdog seconds left, -1 not armed
    char uc_allowed[12];     // all, heat_jog, none
    float uc_min_c, uc_max_c;// min_extrude_temp mirror, nozzle limit
    bool uc_can_extrude;
    bool uc_fil_known;
    struct { char name[16]; int hot, pull; } uc_mat[8];
    int uc_nmat;
    bool uc_slipping;        // pull out stopped: the sensor never cleared (extruder slipping)
    bool uc_offer_unlock;    // op.offer has "unlock_head"
    bool uc_offer_guide;     // op.offer has "hand_guide"
    float uc_unlock_warn_c;  // Unlock head warns at or above this nozzle temperature
} printer_t;

void state_init(void);
void state_get(printer_t *out);
printer_t *state_lock(void);
void state_unlock(void);

// ---- UI-thread queue and worker pool (uiq.c) ---------------------------------------
// LVGL is single-threaded. Threads hand results back with uiq_post; the main loop runs
// them between lv_timer_handler calls.
typedef void (*task_fn)(void *arg);
void uiq_init(void);
void uiq_post(task_fn fn, void *arg);
void uiq_drain(void);
void work_init(int threads);
void work_submit(task_fn fn, void *arg);

// ---- helpers (util.c) --------------------------------------------------------------
uint32_t now_ms(void);
void fmt_dur(char *out, size_t n, double secs);      // "1h 23m", "4m 05s"
void fmt_bytes(char *out, size_t n, double bytes);
void fmt_money(char *out, size_t n, const char *cur, double v);
void fmt_grams(char *out, size_t n, double g);
const char *base_name(const char *path);
uint32_t parse_hex_color(const char *s, uint32_t fallback);  // "#RRGGBB" or "#0RRGGBB"
char *str_dup(const char *s);
double jnum(const cJSON *o, const char *key, double def);
const char *jstr(const cJSON *o, const char *key, const char *def);
bool jbool(const cJSON *o, const char *key, bool def);
void run_detached(const char *cmd);                  // fork, setsid, sh -c cmd
void copy_str(char *dst, size_t n, const char *src);
void prof_mark(const char *what);                  // prof.c: stall tracing for --bench
void prof_take(char *out, size_t len, uint32_t t0);

#include "locale.h"    // fmt_clock, fmt_date, fmt_temp, fmt_mm and the currency tables

// ---- running job (job.c) -----------------------------------------------------------
// UI thread only. job_track looks up the slicer's estimate for a new file (Moonraker metadata,
// then the file's own trailer); job_progress is the slicer's progress when it sends M73, else
// bytes; job_time_left blends the slicer's estimate with the print's own pace, -1 when unknown.
void job_track(const printer_t *p);
float job_progress(const printer_t *p);
double job_time_left(const printer_t *p);
double job_blend(double progress, double elapsed, double estimate);   // the formula, for tests

#endif
