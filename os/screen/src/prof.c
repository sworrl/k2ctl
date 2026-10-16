// Cheap stall tracing for --bench: heavy UI-thread work calls prof_mark("what"); the bench
// prints the marks of any main-loop pass that took over 100 ms.
#include "app.h"
#include <stdio.h>
#include <string.h>

#define NMARK 24
static const char *mark[NMARK];
static uint32_t at[NMARK];
static int n;

void prof_mark(const char *what)
{
    if (n < NMARK) { mark[n] = what; at[n] = now_ms(); n++; }
}

void prof_take(char *out, size_t len, uint32_t t0)
{
    size_t o = 0;
    out[0] = 0;
    for (int i = 0; i < n && o + 32 < len; i++)
        o += (size_t)snprintf(out + o, len - o, "%s%s@%u", i ? ", " : "", mark[i], at[i] - t0);
    n = 0;
}
