// Locale: how numbers, money, dates, clocks, temperatures, lengths and weights are written,
// and which currency's coins and notes the job card shows. Picked by the owner in Settings,
// or worked out from the printer's time zone ("auto"). Clocks are always 24-hour: every
// 24-hour style the world uses is here, AM/PM is not.
#ifndef K2_LOCALE_H
#define K2_LOCALE_H

#include <stdbool.h>
#include <stddef.h>
#include <time.h>

enum { NUM_AUTO, NUM_DOT, NUM_COMMA, NUM_SPACE, NUM_APOS, NUM_INDIAN, NUM_COUNT };
enum { DATE_AUTO, DATE_YMD, DATE_DMY_SLASH, DATE_DMY_DOT, DATE_MDY, DATE_YMD_SLASH, DATE_DMY_DASH, DATE_YMD_DOT, DATE_COUNT };
enum { CLOCK_AUTO, CLOCK_COLON, CLOCK_DOT, CLOCK_H, CLOCK_NOZERO, CLOCK_COUNT };
enum { TEMP_C, TEMP_F };
enum { LEN_MM, LEN_IN };
enum { WT_G, WT_OZ };

typedef struct {
    const char *code;        // "en_US"
    const char *name;        // "English (US)"
    const char *currency;    // ISO 4217
    int number, date, clock; // the styles above (never AUTO)
} locale_def_t;

typedef struct { int minor; char kind; } denom_t;   // value in minor units; 'c' coin, 'n' note

typedef struct {
    const char *iso, *symbol, *name;
    int per_major;           // minor units in one major unit: 100, or 1 (yen, won, forint)
    int decimals;            // digits after the point when written
    bool suffix;             // "1,20 €" rather than "$1.20"
    bool space;              // a space between symbol and number
    const denom_t *denoms;   // smallest first
    int ndenoms;
} currency_def_t;

void loc_init(void);                            // from g_set and the system time zone
const char *loc_detected(void);                 // locale code the time zone suggested
const locale_def_t *loc_current(void);          // the one in use
int loc_count(void);
const locale_def_t *loc_at(int i);
int loc_currency_count(void);
const currency_def_t *loc_currency_at(int i);
const currency_def_t *loc_currency_by_iso(const char *iso);
// The currency the job card shows: the setting, or for "auto" the one k2ctl's symbol means
// in this locale ("$" is dollars of the locale's country, "¥" yen or yuan).
const currency_def_t *loc_currency(const char *k2ctl_symbol);
int loc_number_style(void);
int loc_date_style(void);
int loc_clock_style(void);
const char *loc_style_names(int which);         // '\n'-joined option lists for dropdowns: 0 number, 1 date, 2 clock

void fmt_num(char *out, size_t n, double v, int decimals);
void fmt_minor(char *out, size_t n, const currency_def_t *c, long minor);   // exact money from minor units
void fmt_clock(char *out, size_t n, const struct tm *tm, bool seconds);
void fmt_date(char *out, size_t n, const struct tm *tm);
void fmt_datetime(char *out, size_t n, time_t t);
void fmt_temp(char *out, size_t n, double celsius, int decimals);   // "222°" or "432°F"
double loc_temp_shown(double celsius);          // the number alone, in the chosen unit
const char *loc_temp_suffix(void);              // "°" or "°F"
void fmt_mm(char *out, size_t n, double mm, int decimals);          // "0.20 mm" or "0.008 in"

#endif
