// Settings file: one "key = value" per line, # starts a comment. Unknown keys are ignored
// so an older k2screen can read a newer file.
#include "app.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <ctype.h>

settings_t g_set;

void conf_defaults(settings_t *s)
{
    memset(s, 0, sizeof(*s));
    copy_str(s->moonraker, sizeof s->moonraker, "127.0.0.1:7125");
    copy_str(s->k2ctl, sizeof s->k2ctl, "127.0.0.1:8085");
    copy_str(s->fb, sizeof s->fb, "/dev/fb0");
    copy_str(s->touch, sizeof s->touch, "/dev/input/event0");
    // The K2 panel is 480x800 portrait and the stock UI runs it turned to landscape
    // (core-ui.md section 5). Which way it is turned is not in the spec yet, so this is a
    // setting; 90 means the UI's top edge sits on the panel's right edge.
    s->rotation = 90;
    s->brightness = 80;
    s->sleep_min = 10;
    s->nozzle_max = 300;
    s->bed_max = 110;
    s->use_k2core = 1;
    // stock shell helper named in core-ui.md section 5. screen_on_cmd and screen_off_cmd
    // stay empty: empty means the backlight through brightness_cmd, because `screen.sh off`
    // does not darken the panel on this kernel (section 5, "Panel power on this kernel")
    copy_str(s->brightness_cmd, sizeof s->brightness_cmd, "brightness.sh %d");
    copy_str(s->revert_cmd, sizeof s->revert_cmd, "openk2 revert");
    copy_str(s->camera, sizeof s->camera, "127.0.0.1:8000");
    copy_str(s->cam_mode, sizeof s->cam_mode, "key");
    s->fx_level = 2;
    s->ambient_s = 60;
    copy_str(s->locale, sizeof s->locale, "auto");
    copy_str(s->currency, sizeof s->currency, "auto");
    s->clock_seconds = 1;
    copy_str(s->assets, sizeof s->assets, "/mnt/UDISK/openk2/share");
#ifdef K2_SIM
    // the desktop has no panel helpers; assets come from the source tree
    s->brightness_cmd[0] = s->screen_on_cmd[0] = s->screen_off_cmd[0] = 0;
    copy_str(s->assets, sizeof s->assets, "assets");
#endif
}

typedef enum { T_STR, T_INT } ktype_t;
typedef struct { const char *key; ktype_t t; size_t off; size_t len; } kdef_t;

#define S(k) { #k, T_STR, offsetof(settings_t, k), sizeof(((settings_t *)0)->k) }
#define I(k) { #k, T_INT, offsetof(settings_t, k), 0 }
static const kdef_t keys[] = {
    S(moonraker), S(k2ctl), S(fb), S(touch),
    I(rotation), I(touch_swap_xy), I(touch_invert_x), I(touch_invert_y),
    I(brightness), I(sleep_min), I(view_top), I(nozzle_max), I(bed_max), I(use_k2core),
    S(brightness_cmd), S(screen_on_cmd), S(screen_off_cmd), S(revert_cmd), S(k2ctl_https),
    S(camera), S(cam_mode), I(fx_level), I(overlay), I(ambient_s), I(view_cycle_s),
    S(locale), S(currency), I(number_style), I(date_style), I(clock_style), I(clock_seconds),
    I(temp_unit), I(length_unit), I(weight_unit), S(assets),
};
#undef S
#undef I

static char *trim(char *s)
{
    while (isspace((unsigned char)*s)) s++;
    char *e = s + strlen(s);
    while (e > s && isspace((unsigned char)e[-1])) *--e = 0;
    return s;
}

int conf_load(settings_t *s, const char *path)
{
    copy_str(s->path, sizeof s->path, path);
    FILE *f = fopen(path, "r");
    if (!f) return -1;
    char line[512];
    while (fgets(line, sizeof line, f)) {
        char *p = trim(line);
        if (!*p || *p == '#') continue;
        char *eq = strchr(p, '=');
        if (!eq) continue;
        *eq = 0;
        char *k = trim(p), *v = trim(eq + 1);
        for (size_t i = 0; i < sizeof keys / sizeof keys[0]; i++) {
            if (strcmp(keys[i].key, k)) continue;
            char *dst = (char *)s + keys[i].off;
            if (keys[i].t == T_STR) copy_str(dst, keys[i].len, v);
            else *(int *)dst = atoi(v);
        }
    }
    fclose(f);
    // keep values sane whatever the file says
    if (s->rotation != 0 && s->rotation != 90 && s->rotation != 180 && s->rotation != 270) s->rotation = 90;
    if (s->brightness < 5) s->brightness = 5;
    if (s->brightness > 100) s->brightness = 100;
    // the old defaults, written by earlier builds; they never blanked the panel, so they
    // mean "use the backlight" now. Anything else the owner typed is run as written.
    if (!strcmp(s->screen_off_cmd, "screen.sh off")) s->screen_off_cmd[0] = 0;
    if (!strcmp(s->screen_on_cmd, "screen.sh on")) s->screen_on_cmd[0] = 0;
    if (s->nozzle_max > 350) s->nozzle_max = 350;
    if (s->bed_max > 115) s->bed_max = 115;
    if (strcmp(s->cam_mode, "smooth")) copy_str(s->cam_mode, sizeof s->cam_mode, "key");  // K2 bed limit, core-ui.md section 3
    return 0;
}

int conf_save(const settings_t *s)
{
    if (!s->path[0]) return -1;
    char tmp[300];
    snprintf(tmp, sizeof tmp, "%s.tmp", s->path);
    FILE *f = fopen(tmp, "w");
    if (!f) return -1;
    fprintf(f, "# k2screen settings, written by the settings screen\n");
    for (size_t i = 0; i < sizeof keys / sizeof keys[0]; i++) {
        const char *src = (const char *)s + keys[i].off;
        if (keys[i].t == T_STR) fprintf(f, "%s = %s\n", keys[i].key, src);
        else fprintf(f, "%s = %d\n", keys[i].key, *(const int *)src);
    }
    if (fclose(f) != 0) return -1;
    return rename(tmp, s->path);
}
