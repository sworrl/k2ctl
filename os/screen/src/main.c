// k2screen on the printer: framebuffer and touch, runs until killed.
//   k2screen [-c settings.conf] [--moonraker host:port] [--k2ctl host:port]
#include "ui.h"
#include <stdio.h>
#include <string.h>
#include <stdlib.h>
#include <unistd.h>
#include <fcntl.h>

int main(int argc, char **argv)
{
    const char *conf = "/mnt/UDISK/openk2/screen.conf", *moon = NULL, *k2 = NULL;
    int bench = 0;
    for (int i = 1; i < argc; i++) {
        if (!strcmp(argv[i], "-c") && i + 1 < argc) conf = argv[++i];
        else if (!strcmp(argv[i], "--moonraker") && i + 1 < argc) moon = argv[++i];
        else if (!strcmp(argv[i], "--k2ctl") && i + 1 < argc) k2 = argv[++i];
        else if (!strcmp(argv[i], "--version")) { puts("k2screen " K2SCREEN_VERSION); return 0; }
        else if (!strcmp(argv[i], "--bench")) bench = i + 1 < argc && argv[i + 1][0] != '-' ? atoi(argv[++i]) : 20;
        else { fprintf(stderr, "usage: %s [-c conf] [--moonraker host:port] [--k2ctl host:port] [--bench [seconds]]\n", argv[0]); return 2; }
    }
    if (app_init(conf, moon, k2, bench > 0)) return 1;
    if (bench > 0) return bench_run(bench);
    // "UI is up, stop the boot animation" (core-ui.md section 2.6)
    int fd = open("/tmp/load_done", O_WRONLY | O_CREAT, 0644);
    if (fd >= 0) close(fd);
    for (;;) {
        uint32_t next = app_step();
        // sleep until LVGL has work (its timers tick at 5 ms; frames are paced by the vsync wait)
        if (next > 5) next = 5;
        if (next < 1) next = 1;
        usleep(next * 1000);
    }
}
