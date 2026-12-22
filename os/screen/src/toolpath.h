// Toolpath from a gcode file: the extrusion moves as short 2D segments per layer, each
// tagged with the file offset of its gcode line so the printed part can be told apart
// from Klipper's virtual_sdcard.file_position. Plus a software rasterizer for the iso
// and top views (the same projections as k2ctl's FlatView).
#ifndef K2_TOOLPATH_H
#define K2_TOOLPATH_H

#include <stdbool.h>
#include <stdint.h>

#define TP_MAX_TOOLS 16
#define TP_MAX_TYPES 32

typedef struct {
    int16_t x0, y0, x1, y1;   // 0.01 mm
    uint16_t layer;
    uint8_t tool, type;
    uint32_t off;             // byte offset of the gcode line that ends the segment
} seg_t;

typedef struct {
    seg_t *seg;
    uint32_t n, cap;
    float *lz;                // Z of each layer
    uint32_t *lstart;         // first segment of each layer
    uint32_t nl, lcap;
    float bbox[6];            // x0 y0 z0 x1 y1 z1 of the model (purge lines left out)
    uint32_t gcode_color[TP_MAX_TOOLS];
    int ngcode_color;
    uint32_t tool_color[TP_MAX_TOOLS];
    int ntool_color;
    char type_name[TP_MAX_TYPES][28];
    int ntypes;
    uint64_t bytes;           // file bytes parsed
    float est_s;              // slicer time estimate, 0 if none
    bool truncated;           // hit the segment cap: rest of the file not drawn
} toolpath_t;

typedef struct gparse gparse_t;
gparse_t *tp_parse_begin(void);
void tp_parse_feed(gparse_t *g, const char *buf, uint32_t n);
toolpath_t *tp_parse_end(gparse_t *g);     // frees g
void tp_free(toolpath_t *tp);
uint32_t tp_index_at(const toolpath_t *tp, uint32_t file_pos);   // segments before file_pos
int tp_layer_of(const toolpath_t *tp, uint32_t seg_index);

typedef struct {
    int w, h;
    uint32_t *px;             // XRGB8888, w*h
    int top;                  // 0 iso, 1 top
    float az;                 // iso view: azimuth in degrees, 45 = from the front-left corner
    float k, ox, oy, cx, cy, z0, ca, sa;
} view_t;

void view_fit(view_t *v, const toolpath_t *tp);
// Fit that stays the same at every azimuth, for orbiting.
void view_fit_orbit(view_t *v, const toolpath_t *tp);
void view_project(const view_t *v, float x, float y, float z, float *sx, float *sy);
void view_clear(view_t *v);
void view_grid(view_t *v, const toolpath_t *tp);
// Draws segments [from, to). Those below `printed` get the tool color, the rest a ghost.
void view_draw(view_t *v, const toolpath_t *tp, uint32_t from, uint32_t to, uint32_t printed);
// stride > 1 draws every n-th segment (orbit frames); hot draws in the trail color.
void view_draw_ex(view_t *v, const toolpath_t *tp, uint32_t from, uint32_t to, uint32_t printed, uint32_t stride, bool hot);
// Screen box of segments [from, to), clipped to the view. false when empty.
bool view_seg_box(const view_t *v, const toolpath_t *tp, uint32_t from, uint32_t to, int *x1, int *y1, int *x2, int *y2);

#endif
