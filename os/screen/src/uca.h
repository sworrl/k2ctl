// Drawn step animations for heat and unclog (uca.c): the routine panels and the
// hand-clearing guide. LVGL shapes and one animation, no image or video files.
#ifndef K2_UCA_H
#define K2_UCA_H

#include "ui.h"

enum {
    UCA_IDLE,       // the toolhead, still
    UCA_HEAT,       // the nozzle glows and pulses
    UCA_COOL,       // the glow turns blue and fades, air rises off the nozzle
    UCA_UP,         // filament backs out: marks go up, the gears turn
    UCA_DOWN,       // filament goes in: marks go down, a strand grows under the nozzle
    UCA_PULL,       // UP with a hand pulling from the top
    UCA_SLIP,       // the gears turn, the filament does not move
    UCA_UNLOCK,     // a padlock opens, the head moves freely
    UCA_SLIDE,      // top view: the head comes to the front
    UCA_HOME,       // top view: the head goes to the homing corner and back
    UCA_COVER,      // the cover comes off
    UCA_SCREWS,     // the screws come out
    UCA_GEARS,      // wound filament comes off the gears
    UCA_ASSEMBLE,   // cover and screws go back
};

typedef struct uca uca_t;

uca_t *uca_create(lv_obj_t *parent, int x, int y, int w, int h);   // freed with its object
lv_obj_t *uca_obj(uca_t *a);
void uca_set(uca_t *a, int mode);
void uca_temp(uca_t *a, float nozzle_c);    // the glow follows the real nozzle
void uca_tick(uca_t *a);                    // a few times a second: stop/start with blanking and fx
int uca_mode(const uca_t *a);

#endif
