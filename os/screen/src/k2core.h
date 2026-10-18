// k2core agent methods (os/core/API.md), with fallbacks while k2core is not running.
#ifndef K2_K2CORE_H
#define K2_K2CORE_H

#include "app.h"
#include "moon.h"

void k2core_init(void);
void k2core_tick(void);                       // UI timer: power-loss prompt
void k2core_print_start(const char *filename);   // through k2core whenever Moonraker is up (falls back on "no agent")
void k2core_print_cancel(void);                   // a k2core prep or a running/paused print; printer.print.cancel without k2core
void k2core_print_load_resume(const char *slot);  // empty-toolhead pause: load slot ("" = k2core's choice), then resume
void k2core_cfs_action(const char *label, const char *action);   // "refresh", "clear_error", "load", "unload", "cancel", "enable", "disable"
// the same with the answer delivered to cb (err NULL on success) instead of a toast;
// load/unload progress then arrives in printer_t.op_* (k2core_status.cfs_op)
typedef void (*k2core_done_cb)(void *ud, const char *err);
void k2core_cfs_action_cb(const char *label, const char *action, k2core_done_cb cb, void *ud);
void k2core_refresh_status(void);            // ask k2core_status now (the wizard polls while an op runs)
void k2core_faults_dialog(void);            // details of the status bar's fault, Clear / Close
const fault_t *k2core_fault_shown(const printer_t *p);   // fault for the status bar, NULL if none
void k2core_fault_clear_shown(void);        // the dialog's Clear (also used by the screenshot script)
// sounds: the finish tune (k2core_tunes / k2core_sound / k2core_beep in os/core/API.md)
void k2core_tunes(moon_cb cb, void *ud);    // result: {"names": [...], "complete": "<current>"}
void k2core_set_tune(const char *tune);     // preset name, notes, or "" for the plain beep; saved by k2core
void k2core_play_tune(const char *tune);    // play it now

// heat and unclog (k2core_unclog_*): args is consumed; errors become a toast titled what,
// the status comes back by event and is asked once more after the call
void k2core_unclog(const char *method, cJSON *args, const char *what);
// the same with the answer handed to cb too (err is the message shown, NULL on success)
typedef void (*k2core_reply_cb)(void *ud, const cJSON *res, const char *err);
void k2core_unclog_cb(const char *method, cJSON *args, const char *what, k2core_reply_cb cb, void *ud);

#endif
