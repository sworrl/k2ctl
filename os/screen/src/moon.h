// Moonraker client over its websocket JSON-RPC API (moonraker.readthedocs.io,
// "Websocket API" and "Printer Administration").
#ifndef K2_MOON_H
#define K2_MOON_H

#include "app.h"

// Called on the UI thread. result is NULL on error, err is NULL on success.
// Both are freed after the callback returns.
typedef void (*moon_cb)(void *ud, const cJSON *result, const char *err);

// JSON-RPC error code of the reply whose callback is running (0 on success, -1 no link,
// MOON_TIMEOUT no answer in time).
extern int moon_err_code;
#define MOON_TIMEOUT (-2)
// server.extensions.request calls fail with MOON_TIMEOUT after this long (default 45 s)
extern uint32_t moon_agent_timeout_ms;
void moon_sweep(void);                      // UI thread, a few times a second

void moon_start(const char *hostport);
// Sends a request. params is consumed (may be NULL). cb may be NULL.
void moon_call(const char *method, cJSON *params, moon_cb cb, void *ud);

// Convenience wrappers
void moon_gcode(const char *script);                 // printer.gcode.script, errors to a toast
void moon_print_start(const char *filename);
void moon_print_pause(void);
void moon_print_resume(void);
void moon_print_cancel(void);
void moon_estop(void);

// Agent events that are not plain status (k2core), delivered on the UI thread.
typedef void (*moon_event_cb)(const char *agent, const char *event, const cJSON *data);
void moon_on_agent_event(moon_event_cb cb);

#endif
