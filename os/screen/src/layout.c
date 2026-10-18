// Screen layout, in one place. Each row is a named rectangle: x, y, width, height in
// pixels. "statusbar", "content" and "navbar" are on the whole screen; the rest are
// inside the content area. Change a number here and rebuild, nothing else needs to move.
// There is one table per orientation; the settings screen's rotation picks which one.
#include "ui.h"
#include <string.h>

typedef struct { const char *id; rect_t r; } slot_t;

// Landscape, 800 x 480 (rotation 90 or 270, the K2's normal way)
static const slot_t LAND[] = {
    { "statusbar",      {   0,   0, 800,  44 } },
    { "content",        {   0,  44, 800, 372 } },
    { "navbar",         {   0, 416, 800,  64 } },

    { "home.model",     {   8,   6, 452, 360 } },
    { "home.job",       { 468,   6, 324, 142 } },
    { "home.temps",     { 468, 154, 324,  92 } },
    { "home.quick",     { 468, 252, 324, 114 } },

    { "files.list",     {   8,   6, 430, 360 } },
    { "files.detail",   { 446,   6, 346, 360 } },

    { "costs.totals",   {   8,   6, 784,  74 } },
    { "costs.list",     {   8,  86, 784, 280 } },

    { "temps.nozzle",   {   8,   6, 388, 250 } },
    { "temps.bed",      { 404,   6, 388, 250 } },
    { "temps.presets",  {   8, 262, 784, 104 } },

    { "move.pad",       {   8,   6, 388, 360 } },
    { "move.side",      { 404,   6, 388, 360 } },

    { "nozzle.temp",    {   8,   6, 260, 172 } },
    { "nozzle.mats",    {   8, 184, 260, 182 } },
    { "nozzle.ext",     { 276,   6, 268, 360 } },
    { "nozzle.pos",     { 552,   6, 240, 144 } },
    { "nozzle.rout",    { 552, 156, 240, 210 } },
    { "nozzle.panel",   { 276,   6, 516, 360 } },

    { "cfs.grid",       {   8,   6, 784, 360 } },
    { "fans.list",      {   8,   6, 784, 360 } },
    { "settings.list",  {   8,   6, 784, 360 } },
    { "k2ctl.link",     {   8,   6, 300, 360 } },
    { "k2ctl.ctrl",     { 316,   6, 476, 360 } },
};

// Portrait, 480 x 800 (rotation 0 or 180)
static const slot_t PORT[] = {
    { "statusbar",      {   0,   0, 480,  44 } },
    { "content",        {   0,  44, 480, 680 } },
    { "navbar",         {   0, 724, 480,  76 } },

    { "home.model",     {   8,   6, 464, 314 } },
    { "home.job",       {   8, 326, 464, 146 } },
    { "home.temps",     {   8, 478, 464,  98 } },
    { "home.quick",     {   8, 582, 464,  92 } },

    { "files.list",     {   8,   6, 464, 380 } },
    { "files.detail",   {   8, 392, 464, 282 } },

    { "costs.totals",   {   8,   6, 464, 112 } },
    { "costs.list",     {   8, 124, 464, 550 } },

    { "temps.nozzle",   {   8,   6, 464, 240 } },
    { "temps.bed",      {   8, 252, 464, 240 } },
    { "temps.presets",  {   8, 498, 464, 176 } },

    { "move.pad",       {   8,   6, 464, 380 } },
    { "move.side",      {   8, 392, 464, 282 } },

    { "nozzle.temp",    {   8,   6, 464, 172 } },
    { "nozzle.mats",    {   8, 184, 464, 120 } },
    { "nozzle.ext",     {   8, 310, 228, 364 } },
    { "nozzle.pos",     { 244, 310, 228, 144 } },
    { "nozzle.rout",    { 244, 460, 228, 214 } },
    { "nozzle.panel",   {   8, 310, 464, 364 } },

    { "cfs.grid",       {   8,   6, 464, 668 } },
    { "fans.list",      {   8,   6, 464, 668 } },
    { "settings.list",  {   8,   6, 464, 668 } },
    { "k2ctl.link",     {   8,   6, 464, 300 } },
    { "k2ctl.ctrl",     {   8, 312, 464, 362 } },
};

bool layout_portrait(void) { return g_set.rotation == 0 || g_set.rotation == 180; }

rect_t layout(const char *id)
{
    const slot_t *t = layout_portrait() ? PORT : LAND;
    size_t n = layout_portrait() ? sizeof PORT / sizeof PORT[0] : sizeof LAND / sizeof LAND[0];
    for (size_t i = 0; i < n; i++)
        if (!strcmp(t[i].id, id)) return t[i].r;
    rect_t c = t[1].r;          // unknown id: fill the content area
    c.x = 8; c.y = 6; c.w -= 16; c.h -= 12;
    return c;
}

void place(lv_obj_t *o, const char *id)
{
    rect_t r = layout(id);
    lv_obj_set_pos(o, r.x, r.y);
    lv_obj_set_size(o, r.w, r.h);
}
