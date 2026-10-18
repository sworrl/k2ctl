// Camera frames from k2cam for the model area's camera view.
#ifndef K2_CAMERA_H
#define K2_CAMERA_H

#include "app.h"

void cam_set_active(bool on, int w, int h);   // fetch only while the view is shown
void cam_restart(void);                       // reconnect (mode changed)
bool cam_take(uint32_t *dst, int w, int h);   // copies the newest frame (XRGB8888) if there is one
void cam_status(char *out, size_t n);         // "camera: live frames, 14 fps"
lv_image_dsc_t *jpg_to_dsc(const uint8_t *data, size_t len, int w, int h);   // thumbnails
void cam_inject(const uint32_t *px, int w, int h);   // bench
// JPEG to B,G,R bytes (caller frees), and letterboxing those into an XRGB8888 buffer;
// shared with the timelapse view (lapse.c)
uint8_t *jpeg_decode(const uint8_t *data, size_t len, int *w, int *h);
void fit_bgr(const uint8_t *rgb, int sw, int sh, uint32_t *dst, int w, int h, uint32_t bg);

#endif
