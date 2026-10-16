// Small formatting and JSON helpers.
#include "app.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
#include <signal.h>
#include <sys/types.h>

uint32_t now_ms(void)
{
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (uint32_t)(ts.tv_sec * 1000ull + ts.tv_nsec / 1000000);
}

void copy_str(char *dst, size_t n, const char *src)
{
    if (!n) return;
    if (!src) src = "";
    size_t l = strlen(src);
    if (l >= n) l = n - 1;
    memcpy(dst, src, l);
    dst[l] = 0;
}

char *str_dup(const char *s)
{
    if (!s) return NULL;
    size_t l = strlen(s) + 1;
    char *d = malloc(l);
    if (d) memcpy(d, s, l);
    return d;
}

void fmt_dur(char *out, size_t n, double secs)
{
    if (!(secs >= 0) || secs > 1e8) { snprintf(out, n, "-"); return; }
    long s = (long)(secs + 0.5);
    if (s >= 3600) snprintf(out, n, "%ldh %02ldm", s / 3600, (s / 60) % 60);
    else if (s >= 60) snprintf(out, n, "%ldm %02lds", s / 60, s % 60);
    else snprintf(out, n, "%lds", s);
}

void fmt_bytes(char *out, size_t n, double b)
{
    if (b >= 1048576) snprintf(out, n, "%.1f MB", b / 1048576);
    else if (b >= 1024) snprintf(out, n, "%.0f kB", b / 1024);
    else snprintf(out, n, "%.0f B", b);
}

// Same rule as k2ctl's dashboard: three decimals under one unit, two above.
void fmt_money(char *out, size_t n, const char *cur, double v)
{
    if (!cur) cur = "$";
    if (v > 0 && v < 1) snprintf(out, n, "%s%.3f", cur, v);
    else snprintf(out, n, "%s%.2f", cur, v);
}

void fmt_grams(char *out, size_t n, double g)
{
    if (g >= 1000) snprintf(out, n, "%.2f kg", g / 1000);
    else if (g < 10) snprintf(out, n, "%.1f g", g);
    else snprintf(out, n, "%.0f g", g);
}

const char *base_name(const char *p)
{
    if (!p) return "";
    const char *s = strrchr(p, '/');
    return s ? s + 1 : p;
}

uint32_t parse_hex_color(const char *s, uint32_t fallback)
{
    if (!s) return fallback;
    while (*s == ' ') s++;
    if (*s != '#') return fallback;
    s++;
    size_t l = 0;
    while (s[l] && ((s[l] >= '0' && s[l] <= '9') || ((s[l] | 32) >= 'a' && (s[l] | 32) <= 'f'))) l++;
    if (l == 7) s++, l = 6;        // Creality's "#0RRGGBB"
    if (l == 8) l = 6;             // #RRGGBBAA: drop alpha
    if (l != 6) return fallback;
    char buf[7];
    memcpy(buf, s, 6);
    buf[6] = 0;
    return (uint32_t)strtoul(buf, NULL, 16);
}

double jnum(const cJSON *o, const char *key, double def)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, key);
    if (cJSON_IsNumber(v)) return v->valuedouble;
    if (cJSON_IsBool(v)) return cJSON_IsTrue(v) ? 1 : 0;
    if (cJSON_IsString(v) && v->valuestring[0]) return atof(v->valuestring);
    return def;
}

const char *jstr(const cJSON *o, const char *key, const char *def)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, key);
    return cJSON_IsString(v) ? v->valuestring : def;
}

bool jbool(const cJSON *o, const char *key, bool def)
{
    const cJSON *v = cJSON_GetObjectItemCaseSensitive(o, key);
    if (cJSON_IsBool(v)) return cJSON_IsTrue(v);
    if (cJSON_IsNumber(v)) return v->valuedouble != 0;
    return def;
}

// Runs a shell command in its own session so it outlives k2screen (the revert command
// stops k2screen itself).
void run_detached(const char *cmd)
{
    signal(SIGCHLD, SIG_IGN);
    pid_t p = fork();
    if (p != 0) return;
    setsid();
    if (fork() != 0) _exit(0);
    execl("/bin/sh", "sh", "-c", cmd, (char *)NULL);
    _exit(127);
}
