// k2ctl on localhost:8085: CFS bays, fans and light until k2core has them, the print
// cost ledger, and cost estimates.
#ifndef K2_K2CTL_H
#define K2_K2CTL_H

#include "app.h"

void k2ctl_start(const char *hostport);  // polls GET /api/status every 2 s

// Results are delivered on the UI thread. json is NULL on error (err says why).
// json is freed after the callback.
typedef void (*k2ctl_cb)(void *ud, cJSON *json, const char *err);

// Any k2ctl JSON endpoint. body may be NULL. k2ctl_status holds the HTTP status of the
// reply while the callback runs (409 = conflict, e.g. a profile the CFS can't feed).
void k2ctl_request(const char *method, const char *path, const char *body, k2ctl_cb cb, void *ud);
extern int k2ctl_status;
void k2ctl_jobs(k2ctl_cb cb, void *ud);                     // GET /api/jobs
// Reads the head and tail of a gcode file from Moonraker and asks k2ctl to price it:
// POST /api/costs/estimate {name, head, tail}.
void k2ctl_estimate(const char *moon_hostport, const char *file, k2ctl_cb cb, void *ud);
void k2ctl_set_fan(const char *which, int pct);              // POST /api/fans {"part": n}
void k2ctl_set_light(bool on);                               // POST /api/light {"on": b}

// Fetches a PNG over HTTP, decodes and scales it to fit w x h (keeps aspect) and hands
// back an ARGB8888 image descriptor (NULL on failure). Caller owns it: img_free().
typedef void (*img_cb)(void *ud, lv_image_dsc_t *img);
void fetch_png(const char *hostport, const char *path, int w, int h, img_cb cb, void *ud);
lv_image_dsc_t *png_to_dsc(const unsigned char *png, size_t len, int w, int h);
void img_free(lv_image_dsc_t *d);

#endif
