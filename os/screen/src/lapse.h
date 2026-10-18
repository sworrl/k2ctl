// Timelapse so far: the frames k2cam has kept for the running print, played as a loop in
// the model area's Lapse view.
#ifndef K2_LAPSE_H
#define K2_LAPSE_H

#include "app.h"

void lapse_poll(const printer_t *p);              // every UI tick: fetches new frames while a job runs
void lapse_set_active(bool on, int w, int h);     // the view is on screen: play the loop at this size
bool lapse_take(uint32_t *dst, int w, int h);     // copies the current playback frame if it changed
void lapse_status(char *out, size_t n);           // "Timelapse: 23 layers so far" / why there is none
int lapse_frames(void);                           // frames kept

#endif
