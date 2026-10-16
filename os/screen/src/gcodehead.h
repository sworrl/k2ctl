// Gcode header and config block reader (for files Moonraker has no metadata for).
#ifndef K2_GCODEHEAD_H
#define K2_GCODEHEAD_H

#include <stdbool.h>
#include <stddef.h>

typedef struct {
    char slicer[48];
    float layer_h, est_s, grams, height;
    int layers;
    unsigned char *img;       // largest embedded thumbnail (PNG or JPEG bytes)
    size_t img_len;
    int img_w;
    bool img_jpg;
} ghead_t;

// Call for the head and the tail of the file; fields already found are kept.
void ghead_parse(const char *text, size_t len, ghead_t *h);
void ghead_free(ghead_t *h);

#endif
