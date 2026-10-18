# k2screen build.
#   make            static ARMv7 binary for the K2 (zig cc), build/arm/k2screen
#   make sim        desktop build that renders to PNG, build/sim/k2screen-sim
#   make shots      sim + fake printer -> PNG screenshots in shots/
#   make deps       fetch LVGL and cJSON into third_party/ (pinned versions)
#   make clean

LVGL_TAG  := v9.2.2
CJSON_TAG := v1.7.18
ZIG       ?= $(shell command -v zig 2>/dev/null || echo $(HOME)/.local/opt/zig/zig)
HOSTCC    ?= cc
PYTHON    ?= python3

# Cortex-A7 is the oldest core this is meant for; it runs on any ARMv7-A with VFPv4.
ARM_TARGET := -target arm-linux-musleabihf -mcpu=cortex_a7

LVGL_DIR  := third_party/lvgl
CJSON_DIR := third_party/cjson

APP_SRC := $(filter-out src/hal_fbdev.c src/hal_sim.c src/sim_main.c src/main.c,$(wildcard src/*.c))
LVGL_SRC = $(shell find $(LVGL_DIR)/src -name '*.c')
LIB_SRC  = $(LVGL_SRC) $(CJSON_DIR)/cJSON.c
# LVGL's NEON blend routines are written for the GNU assembler (.altmacro, .qn/.dn aliases),
# which zig's clang assembler can't read. Pass GNU_AS=arm-linux-gnueabihf-as (or
# arm-none-eabi-as) to assemble and use them; without it LVGL's C blend code is compiled -O2
# and clang vectorizes it for NEON.
GNU_AS   ?=
NEON_ASM = $(LVGL_DIR)/src/draw/sw/blend/neon/lv_blend_neon.S
ifneq ($(GNU_AS),)
ASM_DEFS := -DK2_NEON_ASM
ASM_OBJ  := build/arm/neon/lv_blend_neon.o
endif

INCS   := -Isrc -I$(LVGL_DIR) -I$(LVGL_DIR)/src -I$(CJSON_DIR) -DLV_CONF_INCLUDE_SIMPLE
CWARN  := -Wall -Wextra -Wno-unused-parameter -Wno-missing-field-initializers -Wno-sign-compare
CFLAGS_ARM := $(ARM_TARGET) -O2 -ffunction-sections -fdata-sections $(INCS) -D_GNU_SOURCE $(ASM_DEFS)
CFLAGS_SIM := -O2 -g $(INCS) -D_GNU_SOURCE -DK2_SIM

ARM_OBJ = $(patsubst %.c,build/arm/%.o,$(APP_SRC) src/hal_fbdev.c src/main.c) $(patsubst %.c,build/arm/%.o,$(LIB_SRC)) $(ASM_OBJ)
SIM_OBJ = $(patsubst %.c,build/sim/%.o,$(APP_SRC) src/hal_sim.c src/sim_main.c) $(patsubst %.c,build/sim/%.o,$(LIB_SRC))

.PHONY: all arm sim shots deps clean
all: arm
arm: deps build/arm/k2screen
sim: deps build/sim/k2screen-sim

deps: $(LVGL_DIR)/lvgl.h $(CJSON_DIR)/cJSON.c
$(LVGL_DIR)/lvgl.h:
	git clone -q --depth 1 --branch $(LVGL_TAG) https://github.com/lvgl/lvgl.git $(LVGL_DIR)
$(CJSON_DIR)/cJSON.c:
	git clone -q --depth 1 --branch $(CJSON_TAG) https://github.com/DaveGamble/cJSON.git $(CJSON_DIR)

build/arm/k2screen: $(ARM_OBJ)
	$(ZIG) cc $(ARM_TARGET) -static -s -Wl,--gc-sections -o $@ $^ -lm -lpthread
	@ls -l $@

build/sim/k2screen-sim: $(SIM_OBJ)
	$(HOSTCC) -o $@ $^ -lm -lpthread

# app sources get warnings, library sources don't
build/arm/src/%.o: src/%.c src/*.h src/lv_conf.h
	@mkdir -p $(dir $@)
	$(ZIG) cc $(CFLAGS_ARM) $(CWARN) -c $< -o $@
build/arm/third_party/%.o: third_party/%.c src/lv_conf.h
	@mkdir -p $(dir $@)
	@$(ZIG) cc $(CFLAGS_ARM) -w -c $< -o $@
build/arm/neon/lv_blend_neon.o: $(NEON_ASM) src/lv_conf.h
	@mkdir -p $(dir $@)
	$(ZIG) cc $(CFLAGS_ARM) -E -x assembler-with-cpp $< -o build/arm/neon/lv_blend_neon.s
	$(GNU_AS) -march=armv7-a -mfpu=neon-vfpv4 -mfloat-abi=hard build/arm/neon/lv_blend_neon.s -o $@
build/sim/src/%.o: src/%.c src/*.h src/lv_conf.h
	@mkdir -p $(dir $@)
	$(HOSTCC) $(CFLAGS_SIM) $(CWARN) -c $< -o $@
build/sim/third_party/%.o: third_party/%.c src/lv_conf.h
	@mkdir -p $(dir $@)
	@$(HOSTCC) $(CFLAGS_SIM) -w -c $< -o $@

# Screenshots: start the fake printer (Moonraker + k2ctl stand-ins on 127.0.0.1), run the
# sim's scripted walk through every screen, stop the fake printer.
shots: sim
	$(PYTHON) tools/make_samples.py tools/samples
	$(PYTHON) tools/run_shots.py

clean:
	rm -rf build
