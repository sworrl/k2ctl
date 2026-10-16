// k2core agent methods (os/core/API.md), with fallbacks while k2core is not running.
#ifndef K2_K2CORE_H
#define K2_K2CORE_H

#include "app.h"

void k2core_init(void);
void k2core_tick(void);                       // UI timer: power-loss prompt
void k2core_print_start(const char *filename);
void k2core_cfs_action(const char *label, const char *action);   // "refresh", "clear_error", ...
void k2core_faults_dialog(void);

#endif
