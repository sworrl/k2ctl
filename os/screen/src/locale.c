// Locale tables and formatting. See locale.h.
#include "locale.h"
#include "app.h"
#include "ui.h"
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

// ---- currencies: symbol, how they are written at home, and what circulates ----
// Denominations are what people actually handle: the US $1 is a note, the Canadian one a coin.
static const denom_t D_USD[] = { {1,'c'},{5,'c'},{10,'c'},{25,'c'},{50,'c'},{100,'n'},{200,'n'},{500,'n'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'} };
static const denom_t D_EUR[] = { {1,'c'},{2,'c'},{5,'c'},{10,'c'},{20,'c'},{50,'c'},{100,'c'},{200,'c'},{500,'n'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'},{20000,'n'} };
static const denom_t D_GBP[] = { {1,'c'},{2,'c'},{5,'c'},{10,'c'},{20,'c'},{50,'c'},{100,'c'},{200,'c'},{500,'n'},{1000,'n'},{2000,'n'},{5000,'n'} };
static const denom_t D_JPY[] = { {1,'c'},{5,'c'},{10,'c'},{50,'c'},{100,'c'},{500,'c'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'} };
static const denom_t D_CAD[] = { {5,'c'},{10,'c'},{25,'c'},{100,'c'},{200,'c'},{500,'n'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'} };
static const denom_t D_AUD[] = { {5,'c'},{10,'c'},{20,'c'},{50,'c'},{100,'c'},{200,'c'},{500,'n'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'} };
static const denom_t D_NZD[] = { {10,'c'},{20,'c'},{50,'c'},{100,'c'},{200,'c'},{500,'n'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'} };
static const denom_t D_CHF[] = { {5,'c'},{10,'c'},{20,'c'},{50,'c'},{100,'c'},{200,'c'},{500,'c'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'},{20000,'n'},{100000,'n'} };
static const denom_t D_CNY[] = { {10,'c'},{50,'c'},{100,'c'},{100,'n'},{500,'n'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'} };
static const denom_t D_INR[] = { {100,'c'},{200,'c'},{500,'c'},{1000,'c'},{2000,'c'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'},{20000,'n'},{50000,'n'} };
static const denom_t D_KRW[] = { {10,'c'},{50,'c'},{100,'c'},{500,'c'},{1000,'n'},{5000,'n'},{10000,'n'},{50000,'n'} };
static const denom_t D_MXN[] = { {50,'c'},{100,'c'},{200,'c'},{500,'c'},{1000,'c'},{2000,'n'},{5000,'n'},{10000,'n'},{20000,'n'},{50000,'n'} };
static const denom_t D_BRL[] = { {5,'c'},{10,'c'},{25,'c'},{50,'c'},{100,'c'},{200,'n'},{500,'n'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'},{20000,'n'} };
static const denom_t D_SEK[] = { {100,'c'},{200,'c'},{500,'c'},{1000,'c'},{2000,'n'},{5000,'n'},{10000,'n'},{20000,'n'},{50000,'n'} };
static const denom_t D_NOK[] = { {100,'c'},{500,'c'},{1000,'c'},{2000,'c'},{5000,'n'},{10000,'n'},{20000,'n'},{50000,'n'} };
static const denom_t D_DKK[] = { {50,'c'},{100,'c'},{200,'c'},{500,'c'},{1000,'c'},{2000,'c'},{5000,'n'},{10000,'n'},{20000,'n'},{50000,'n'} };
static const denom_t D_PLN[] = { {1,'c'},{2,'c'},{5,'c'},{10,'c'},{20,'c'},{50,'c'},{100,'c'},{200,'c'},{500,'c'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'},{20000,'n'} };
static const denom_t D_CZK[] = { {100,'c'},{200,'c'},{500,'c'},{1000,'c'},{2000,'c'},{5000,'c'},{10000,'n'},{20000,'n'},{50000,'n'},{100000,'n'} };
static const denom_t D_HUF[] = { {5,'c'},{10,'c'},{20,'c'},{50,'c'},{100,'c'},{200,'c'},{500,'n'},{1000,'n'},{2000,'n'},{5000,'n'},{10000,'n'},{20000,'n'} };

#define CUR(iso, sym, name, per, dec, suf, sp, d) { iso, sym, name, per, dec, suf, sp, d, (int)(sizeof d / sizeof d[0]) }
static const currency_def_t CURRENCIES[] = {
    CUR("USD", "$",   "US dollar",          100, 2, false, false, D_USD),
    CUR("EUR", "\xE2\x82\xAC", "euro",      100, 2, true,  true,  D_EUR),
    CUR("GBP", "\xC2\xA3", "pound sterling",100, 2, false, false, D_GBP),
    CUR("JPY", "\xC2\xA5", "yen",             1, 0, false, false, D_JPY),
    CUR("CAD", "$",   "Canadian dollar",    100, 2, false, false, D_CAD),
    CUR("AUD", "$",   "Australian dollar",  100, 2, false, false, D_AUD),
    CUR("NZD", "$",   "New Zealand dollar", 100, 2, false, false, D_NZD),
    CUR("CHF", "CHF", "Swiss franc",        100, 2, false, true,  D_CHF),
    CUR("CNY", "\xC2\xA5", "yuan",          100, 2, false, false, D_CNY),
    CUR("INR", "\xE2\x82\xB9", "rupee",     100, 2, false, false, D_INR),
    CUR("KRW", "\xE2\x82\xA9", "won",         1, 0, false, false, D_KRW),
    CUR("MXN", "$",   "Mexican peso",       100, 2, false, false, D_MXN),
    CUR("BRL", "R$",  "real",               100, 2, false, true,  D_BRL),
    CUR("SEK", "kr",  "Swedish krona",      100, 2, true,  true,  D_SEK),
    CUR("NOK", "kr",  "Norwegian krone",    100, 2, false, true,  D_NOK),
    CUR("DKK", "kr.", "Danish krone",       100, 2, true,  true,  D_DKK),
    CUR("PLN", "z\xC5\x82", "z\xC5\x82oty", 100, 2, true,  true,  D_PLN),
    CUR("CZK", "K\xC4\x8D", "koruna",       100, 2, true,  true,  D_CZK),
    CUR("HUF", "Ft",  "forint",               1, 0, true,  true,  D_HUF),
};
#define NCUR ((int)(sizeof CURRENCIES / sizeof CURRENCIES[0]))

// ---- locales: how the country writes things ----
static const locale_def_t LOCALES[] = {
    { "en_US", "English (United States)", "USD", NUM_DOT,   DATE_MDY,       CLOCK_COLON },
    { "en_CA", "English (Canada)",        "CAD", NUM_DOT,   DATE_YMD,       CLOCK_COLON },
    { "fr_CA", "Fran\xC3\xA7" "ais (Canada)", "CAD", NUM_SPACE, DATE_YMD,   CLOCK_H },
    { "es_MX", "Espa\xC3\xB1ol (M\xC3\xA9xico)", "MXN", NUM_DOT, DATE_DMY_SLASH, CLOCK_COLON },
    { "pt_BR", "Portugu\xC3\xAAs (Brasil)", "BRL", NUM_COMMA, DATE_DMY_SLASH, CLOCK_COLON },
    { "en_GB", "English (United Kingdom)", "GBP", NUM_DOT,  DATE_DMY_SLASH, CLOCK_COLON },
    { "en_IE", "English (Ireland)",       "EUR", NUM_DOT,   DATE_DMY_SLASH, CLOCK_COLON },
    { "de_DE", "Deutsch (Deutschland)",   "EUR", NUM_COMMA, DATE_DMY_DOT,   CLOCK_COLON },
    { "de_AT", "Deutsch (\xC3\x96sterreich)", "EUR", NUM_SPACE, DATE_DMY_DOT, CLOCK_COLON },
    { "de_CH", "Deutsch (Schweiz)",       "CHF", NUM_APOS,  DATE_DMY_DOT,   CLOCK_COLON },
    { "fr_FR", "Fran\xC3\xA7" "ais (France)", "EUR", NUM_SPACE, DATE_DMY_SLASH, CLOCK_COLON },
    { "nl_NL", "Nederlands (Nederland)",  "EUR", NUM_COMMA, DATE_DMY_DASH,  CLOCK_COLON },
    { "nl_BE", "Nederlands (Belgi\xC3\xAB)", "EUR", NUM_COMMA, DATE_DMY_SLASH, CLOCK_COLON },
    { "es_ES", "Espa\xC3\xB1ol (Espa\xC3\xB1" "a)", "EUR", NUM_COMMA, DATE_DMY_SLASH, CLOCK_COLON },
    { "it_IT", "Italiano (Italia)",       "EUR", NUM_COMMA, DATE_DMY_SLASH, CLOCK_COLON },
    { "pt_PT", "Portugu\xC3\xAAs (Portugal)", "EUR", NUM_SPACE, DATE_DMY_SLASH, CLOCK_COLON },
    { "fi_FI", "Suomi (Suomi)",           "EUR", NUM_SPACE, DATE_DMY_DOT,   CLOCK_DOT },
    { "sv_SE", "Svenska (Sverige)",       "SEK", NUM_SPACE, DATE_YMD,       CLOCK_COLON },
    { "nb_NO", "Norsk (Norge)",           "NOK", NUM_SPACE, DATE_DMY_DOT,   CLOCK_COLON },
    { "da_DK", "Dansk (Danmark)",         "DKK", NUM_COMMA, DATE_DMY_DOT,   CLOCK_DOT },
    { "pl_PL", "Polski (Polska)",         "PLN", NUM_SPACE, DATE_DMY_DOT,   CLOCK_COLON },
    { "cs_CZ", "\xC4\x8C" "e\xC5\xA1tina (\xC4\x8C" "esko)", "CZK", NUM_SPACE, DATE_DMY_DOT, CLOCK_COLON },
    { "hu_HU", "Magyar (Magyarorsz\xC3\xA1g)", "HUF", NUM_SPACE, DATE_YMD_DOT, CLOCK_COLON },
    { "ja_JP", "\xE6\x97\xA5\xE6\x9C\xAC\xE8\xAA\x9E (\xE6\x97\xA5\xE6\x9C\xAC)", "JPY", NUM_DOT, DATE_YMD_SLASH, CLOCK_COLON },
    { "ko_KR", "\xED\x95\x9C\xEA\xB5\xAD\xEC\x96\xB4 (\xED\x95\x9C\xEA\xB5\xAD)", "KRW", NUM_DOT, DATE_YMD_DOT, CLOCK_COLON },
    { "zh_CN", "\xE4\xB8\xAD\xE6\x96\x87 (\xE4\xB8\xAD\xE5\x9B\xBD)", "CNY", NUM_DOT, DATE_YMD, CLOCK_COLON },
    { "en_IN", "English (India)",         "INR", NUM_INDIAN, DATE_DMY_SLASH, CLOCK_COLON },
    { "en_AU", "English (Australia)",     "AUD", NUM_DOT,   DATE_DMY_SLASH, CLOCK_COLON },
    { "en_NZ", "English (New Zealand)",   "NZD", NUM_DOT,   DATE_DMY_SLASH, CLOCK_COLON },
};
#define NLOC ((int)(sizeof LOCALES / sizeof LOCALES[0]))

// time zone (prefix) -> locale. First match wins, so cities come before their continents.
static const struct { const char *tz, *code; } TZ_MAP[] = {
    { "America/Toronto", "en_CA" }, { "America/Vancouver", "en_CA" }, { "America/Edmonton", "en_CA" },
    { "America/Winnipeg", "en_CA" }, { "America/Halifax", "en_CA" }, { "America/St_Johns", "en_CA" },
    { "America/Regina", "en_CA" }, { "America/Montreal", "fr_CA" },
    { "America/Mexico_City", "es_MX" }, { "America/Cancun", "es_MX" }, { "America/Monterrey", "es_MX" },
    { "America/Tijuana", "es_MX" }, { "America/Sao_Paulo", "pt_BR" }, { "America/Fortaleza", "pt_BR" },
    { "America/Manaus", "pt_BR" }, { "America/Bahia", "pt_BR" }, { "America/", "en_US" },
    { "US/", "en_US" }, { "Pacific/Honolulu", "en_US" }, { "Pacific/Auckland", "en_NZ" },
    { "Europe/London", "en_GB" }, { "Europe/Belfast", "en_GB" }, { "GB", "en_GB" }, { "Europe/Dublin", "en_IE" },
    { "Europe/Berlin", "de_DE" }, { "Europe/Vienna", "de_AT" }, { "Europe/Zurich", "de_CH" },
    { "Europe/Paris", "fr_FR" }, { "Europe/Amsterdam", "nl_NL" }, { "Europe/Brussels", "nl_BE" },
    { "Europe/Madrid", "es_ES" }, { "Europe/Rome", "it_IT" }, { "Europe/Lisbon", "pt_PT" },
    { "Europe/Helsinki", "fi_FI" }, { "Europe/Stockholm", "sv_SE" }, { "Europe/Oslo", "nb_NO" },
    { "Europe/Copenhagen", "da_DK" }, { "Europe/Warsaw", "pl_PL" }, { "Europe/Prague", "cs_CZ" },
    { "Europe/Budapest", "hu_HU" }, { "Europe/", "de_DE" },
    { "Asia/Tokyo", "ja_JP" }, { "Japan", "ja_JP" }, { "Asia/Seoul", "ko_KR" },
    { "Asia/Shanghai", "zh_CN" }, { "Asia/Chongqing", "zh_CN" }, { "Asia/Urumqi", "zh_CN" }, { "PRC", "zh_CN" },
    { "Asia/Kolkata", "en_IN" }, { "Asia/Calcutta", "en_IN" },
    { "Australia/", "en_AU" },
};

static char detected[16] = "en_US";
static const locale_def_t *cur_loc = &LOCALES[0];

static const locale_def_t *find_locale(const char *code)
{
    for (int i = 0; i < NLOC; i++) if (!strcmp(LOCALES[i].code, code)) return &LOCALES[i];
    return NULL;
}

// The zone name: the zoneinfo link, then $TZ, then OpenWrt's /etc/config/system.
static void system_zone(char *out, size_t n)
{
    out[0] = 0;
    const char *links[] = { "/etc/localtime", "/tmp/localtime" };
    for (int i = 0; i < 2 && !out[0]; i++) {
        char buf[256];
        ssize_t k = readlink(links[i], buf, sizeof buf - 1);
        if (k <= 0) continue;
        buf[k] = 0;
        const char *z = strstr(buf, "zoneinfo/");
        if (z) copy_str(out, n, z + 9);
    }
    if (!out[0]) {
        const char *tz = getenv("TZ");
        if (tz && strchr(tz, '/')) copy_str(out, n, tz[0] == ':' ? tz + 1 : tz);
    }
    if (!out[0]) {
        FILE *f = fopen("/etc/config/system", "r");
        char line[256];
        while (f && fgets(line, sizeof line, f)) {
            char *p = strstr(line, "option zonename");
            if (!p) continue;
            p += 15;
            while (*p == ' ' || *p == '\t' || *p == '\'' || *p == '"') p++;
            char *e = p + strcspn(p, "'\"\r\n");
            *e = 0;
            copy_str(out, n, p);
            break;
        }
        if (f) fclose(f);
    }
}

void loc_init(void)
{
    char zone[128];
    system_zone(zone, sizeof zone);
    copy_str(detected, sizeof detected, "en_US");
    for (size_t i = 0; i < sizeof TZ_MAP / sizeof TZ_MAP[0]; i++)
        if (zone[0] && !strncmp(zone, TZ_MAP[i].tz, strlen(TZ_MAP[i].tz))) { copy_str(detected, sizeof detected, TZ_MAP[i].code); break; }
    const locale_def_t *l = strcmp(g_set.locale, "auto") ? find_locale(g_set.locale) : NULL;
    cur_loc = l ? l : find_locale(detected);
    if (!cur_loc) cur_loc = &LOCALES[0];
}

const char *loc_detected(void) { return detected; }
const locale_def_t *loc_current(void) { return cur_loc; }
int loc_count(void) { return NLOC; }
const locale_def_t *loc_at(int i) { return i >= 0 && i < NLOC ? &LOCALES[i] : NULL; }
int loc_currency_count(void) { return NCUR; }
const currency_def_t *loc_currency_at(int i) { return i >= 0 && i < NCUR ? &CURRENCIES[i] : NULL; }

const currency_def_t *loc_currency_by_iso(const char *iso)
{
    if (!iso) return NULL;
    for (int i = 0; i < NCUR; i++) if (!strcasecmp(CURRENCIES[i].iso, iso)) return &CURRENCIES[i];
    return NULL;
}

const currency_def_t *loc_currency(const char *sym)
{
    const currency_def_t *c = strcmp(g_set.currency, "auto") ? loc_currency_by_iso(g_set.currency) : NULL;
    if (c) return c;
    const currency_def_t *home = loc_currency_by_iso(cur_loc->currency);
    if (!sym || !sym[0] || (home && !strcmp(home->symbol, sym))) return home;
    // k2ctl's symbol says something else: the first currency that writes with it
    for (int i = 0; i < NCUR; i++) if (!strcmp(CURRENCIES[i].symbol, sym)) return &CURRENCIES[i];
    for (int i = 0; i < NCUR; i++) if (!strcasecmp(CURRENCIES[i].iso, sym)) return &CURRENCIES[i];
    return home;
}

int loc_number_style(void) { return g_set.number_style > NUM_AUTO && g_set.number_style < NUM_COUNT ? g_set.number_style : cur_loc->number; }
int loc_date_style(void) { return g_set.date_style > DATE_AUTO && g_set.date_style < DATE_COUNT ? g_set.date_style : cur_loc->date; }
int loc_clock_style(void) { return g_set.clock_style > CLOCK_AUTO && g_set.clock_style < CLOCK_COUNT ? g_set.clock_style : cur_loc->clock; }

const char *loc_style_names(int which)
{
    switch (which) {
    case 0: return "automatic\n1,234.56\n1.234,56\n1 234,56\n1'234.56\n12,34,567.89";
    case 1: return "automatic\n2026-10-17\n17/10/2026\n17.10.2026\n10/17/2026\n2026/10/17\n17-10-2026\n2026. 10. 17.";
    default: return "automatic\n14:05\n14.05\n14h05\n9:05 (no leading zero)";
    }
}

// ---- numbers ----
static void group_int(char *out, size_t n, long long v, int style)
{
    char digits[32];
    snprintf(digits, sizeof digits, "%lld", v < 0 ? -v : v);
    const char *sep = style == NUM_COMMA ? "." : style == NUM_SPACE ? "\xE2\x80\xAF" : style == NUM_APOS ? "'" : ",";
    int len = (int)strlen(digits);
    size_t o = 0;
    if (v < 0 && o < n - 1) out[o++] = '-';
    for (int i = 0; i < len; i++) {
        int left = len - i;          // digits still to write, including this one
        bool boundary;
        if (style == NUM_INDIAN) boundary = i > 0 && (left == 3 || (left > 3 && (left - 3) % 2 == 0));
        else boundary = i > 0 && left % 3 == 0;
        if (boundary) { size_t sl = strlen(sep); if (o + sl < n) { memcpy(out + o, sep, sl); o += sl; } }
        if (o < n - 1) out[o++] = digits[i];
    }
    out[o] = 0;
}

void fmt_num(char *out, size_t n, double v, int decimals)
{
    int style = loc_number_style();
    double scale = pow(10, decimals);
    long long whole = (long long)floor(fabs(v) + 0.5 / scale);
    long long frac = llround((fabs(v) - (double)whole) * scale);
    if (frac >= (long long)scale) { whole++; frac = 0; }
    char ip[40];
    group_int(ip, sizeof ip, whole, style);
    const char *dec = (style == NUM_COMMA || style == NUM_SPACE) ? "," : ".";
    if (decimals > 0) snprintf(out, n, "%s%s%s%0*lld", v < 0 ? "-" : "", ip, dec, decimals, frac);
    else snprintf(out, n, "%s%s", v < 0 ? "-" : "", ip);
}

static void money(char *out, size_t n, const char *sym, bool suffix, bool space, double v, int decimals)
{
    char num[48];
    fmt_num(num, sizeof num, v, decimals);
    if (suffix) snprintf(out, n, "%s%s%s", num, space ? "\xE2\x80\xAF" : "", sym);
    else snprintf(out, n, "%s%s%s", sym, space ? "\xE2\x80\xAF" : "", num);
}

// k2ctl's amounts carry k2ctl's symbol; the locale decides how the number is written and
// where the symbol goes. Three decimals under one unit, as the dashboard does, so a few
// cents of electricity are not "0.00".
void fmt_money(char *out, size_t n, const char *cur, double v)
{
    const currency_def_t *c = loc_currency(cur);
    const char *sym = cur && cur[0] ? cur : c ? c->symbol : "$";
    int dec = c ? c->decimals : 2;
    if (dec > 0 && v > 0 && v < 1) dec = 3;
    money(out, n, sym, c ? c->suffix : false, c ? c->space : false, v, dec);
}

void fmt_minor(char *out, size_t n, const currency_def_t *c, long minor)
{
    if (!c) { snprintf(out, n, "%ld", minor); return; }
    money(out, n, c->symbol, c->suffix, c->space, (double)minor / c->per_major, c->decimals);
}

// ---- time ----
void fmt_clock(char *out, size_t n, const struct tm *tm, bool seconds)
{
    int st = loc_clock_style();
    const char *sep = st == CLOCK_DOT ? "." : st == CLOCK_H ? "h" : ":";
    if (st == CLOCK_NOZERO) snprintf(out, n, "%d:%02d", tm->tm_hour, tm->tm_min);
    else snprintf(out, n, "%02d%s%02d", tm->tm_hour, sep, tm->tm_min);
    if (seconds) {
        size_t l = strlen(out);
        snprintf(out + l, n > l ? n - l : 0, "%s%02d", st == CLOCK_H ? "m" : st == CLOCK_DOT ? "." : ":", tm->tm_sec);
    }
}

void fmt_date(char *out, size_t n, const struct tm *tm)
{
    int y = tm->tm_year + 1900, m = tm->tm_mon + 1, d = tm->tm_mday;
    switch (loc_date_style()) {
    case DATE_DMY_SLASH: snprintf(out, n, "%02d/%02d/%04d", d, m, y); break;
    case DATE_DMY_DOT:   snprintf(out, n, "%02d.%02d.%04d", d, m, y); break;
    case DATE_DMY_DASH:  snprintf(out, n, "%02d-%02d-%04d", d, m, y); break;
    case DATE_MDY:       snprintf(out, n, "%02d/%02d/%04d", m, d, y); break;
    case DATE_YMD_SLASH: snprintf(out, n, "%04d/%02d/%02d", y, m, d); break;
    case DATE_YMD_DOT:   snprintf(out, n, "%04d. %02d. %02d.", y, m, d); break;
    default:             snprintf(out, n, "%04d-%02d-%02d", y, m, d); break;
    }
}

void fmt_datetime(char *out, size_t n, time_t t)
{
    struct tm tm;
    localtime_r(&t, &tm);
    char d[24], c[16];
    fmt_date(d, sizeof d, &tm);
    fmt_clock(c, sizeof c, &tm, false);
    snprintf(out, n, "%s %s", d, c);
}

// ---- units ----
double loc_temp_shown(double c) { return g_set.temp_unit == TEMP_F ? c * 9 / 5 + 32 : c; }
const char *loc_temp_suffix(void) { return g_set.temp_unit == TEMP_F ? DEG "F" : DEG; }

void fmt_temp(char *out, size_t n, double c, int decimals)
{
    snprintf(out, n, "%.*f%s", decimals, loc_temp_shown(c), loc_temp_suffix());
}

void fmt_grams(char *out, size_t n, double g)
{
    char num[32];
    if (g_set.weight_unit == WT_OZ) {
        double oz = g / 28.349523125;
        fmt_num(num, sizeof num, oz, oz < 10 ? 2 : 1);
        snprintf(out, n, "%s oz", num);
    } else if (g >= 1000) {
        fmt_num(num, sizeof num, g / 1000, 2);
        snprintf(out, n, "%s kg", num);
    } else {
        fmt_num(num, sizeof num, g, g < 10 ? 1 : 0);
        snprintf(out, n, "%s g", num);
    }
}

void fmt_mm(char *out, size_t n, double mm, int decimals)
{
    char num[32];
    if (g_set.length_unit == LEN_IN) {
        fmt_num(num, sizeof num, mm / 25.4, decimals + 1);
        snprintf(out, n, "%s in", num);
    } else {
        fmt_num(num, sizeof num, mm, decimals);
        snprintf(out, n, "%s mm", num);
    }
}
