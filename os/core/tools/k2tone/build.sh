#!/bin/sh
# Static ARMv7 build of k2tone for the K2 (Cortex-A7, musl, no libc on the printer needed).
set -e
cd "$(dirname "$0")"
ZIG="${ZIG:-$HOME/.local/opt/zig/zig}"
"$ZIG" cc -target arm-linux-musleabihf -mcpu=cortex_a7 -static -Os -Wall -Wextra \
	-o k2tone k2tone.c -lm
ls -l k2tone
