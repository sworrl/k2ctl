# Klipper host extras: closed modules (spec)

Clean-room behavior and interface spec for Creality's closed Klipper host modules on the K2 (F021).
Written for a team that will build compatible replacements without seeing Creality's code.
Read [README.md](README.md) first for the rules.

Printer: Creality K2, model F021, OpenWrt 21.02, armv7 (2 core ARMv7 rev 5), Python 3.9.12.
Klipper `09faed31-dirty`. All observations made 2026-10-15 unless the tag says otherwise.

## Contents

1. [Legend and sources](#1-legend-and-sources) (then the summary for the implementation team)
2. [Overview and stack](#2-overview-and-stack)
3. [RS-485 bus map and frame format](#3-rs-485-bus-map-and-frame-format)
4. [Startup sequence](#4-startup-sequence)
5. [serial_485 (bus host side)](#5-serial_485-bus-host-side)
6. [box (CFS multi-material unit)](#6-box-cfs-multi-material-unit)
7. [motor_control (closed-loop servo motors)](#7-motor_control-closed-loop-servo-motors)
8. [prtouch_v3 (strain-gauge probing, mesh, z offset)](#8-prtouch_v3-strain-gauge-probing-mesh-z-offset)
9. [prtouch_v1 and prtouch_v2 (not loaded on the K2)](#9-prtouch_v1-and-prtouch_v2-not-loaded-on-the-k2)
10. [filament_rack (external spool holder)](#10-filament_rack-external-spool-holder)
11. [mymovie (motion helper used by core Klipper)](#11-mymovie-motion-helper-used-by-core-klipper)
12. [auto_addr and load_ai (readable Python, not closed)](#12-auto_addr-and-load_ai-readable-python-not-closed)
13. [Error and key codes](#13-error-and-key-codes)
14. [Files the modules read and write](#14-files-the-modules-read-and-write)
15. [Open questions](#15-open-questions)
16. [Evidence log](#16-evidence-log)
17. [What a third-party slicer's G-code needs](#17-what-a-third-party-slicers-g-code-needs)
18. [Bugs to fix, not copy](#18-bugs-to-fix-not-copy)
19. [Test plan](#19-test-plan)

---

## 1. Legend and sources

Permission: the printer's owner authorized this clean-room rewrite of his own printer's software,
for interoperability and a FOSS replacement. Work stayed at the interface level: no G-code sent, no
Klipper restart, no secret material fetched.

Every fact carries a source tag, per the clean-room skill. All observations are dated 2026-10-15
unless the tag says otherwise.

| Tag | Meaning | Sources used here |
|---|---|---|
| [O] | Observed on the device | `klippy.log` and rotated `klippy.log.2026-10-10` to `-14`, Moonraker `gcode/help`, `objects/list`, `objects/query`, `master-server.log*` (commands the touchscreen stack sends to Klipper). [O notes 2026-09-2x] marks earlier session notes whose logs have rotated away. |
| [I] | Inferred from the closed binary | Symbol and string names in the `.so` files and in `/usr/bin/master-server`, plus a throwaway Python import of one wrapper per process to list `dir()`, class and method names, `inspect.signature` and module-level constants. No instantiation, no calls. |
| [F] | Read from a firmware or config file | `printer.cfg`, `box.cfg`, `motor_control.cfg`, `gcode_macro.cfg`, `printer_params.cfg`, the thin `.py` fronts, persisted JSON under `/mnt/UDISK/creality/userdata`, `/tmp/mcu_update.log`, G-code files under `printer_data/gcodes` |
| [M] | Mainline or open source | Upstream Klipper, the open Klipper files on the printer that call these modules (`toolhead.py`, `homing.py`, `virtual_sdcard.py`, `metadata.py`, ...), the readable `auto_addr_wrapper.py`, `load_ai.py`, `chelper/*.h`, and public files of `CrealityOfficial/K2_Series_Klipper` (`src/gd32/usart_transparent.c`, `src/prtouch_v3_compile.c`, `config/F021_*`) |
| (inferred) | A conclusion drawn from tagged facts, not seen directly | |

Redactions: device serial numbers are written `<device-id>`. RS-485 unique IDs (12 bytes for the CFS,
8 bytes for motors) are written `<uniid>`.

Public anchors for the implementation team:

- Upstream Klipper (Kevin O'Connor), the base this fork was made from. The host code layout, `msgproto`,
  `serialhdl`, `probe.py`, `bed_mesh.py`, `homing.py` and the MCU command protocol all follow upstream.
- Creality's GPL repo https://github.com/CrealityOfficial/K2_Series_Klipper. Its open files
  `src/gd32/usart_transparent.c` and `src/prtouch_v3_compile.c` declare the MCU side of two command sets
  used here. Its `config/F021_CR0CN200400C10/` holds the stock config.

## Summary for the implementation team

- Replace, in this order of risk: `serial_485` (bus transport), `filament_rack`, `box`, `motor_control`,
  `prtouch_v3`, `mymovie`. Keep the MCU firmware, the CFS and servo firmware, Moonraker and the open
  Klipper files.
- The interface that matters most is not the bus. It is the set of Python names, G-code names, status
  fields and JSON files that open Klipper files, the stock macros, master-server (touchscreen) and
  slicer G-code already depend on. Sections 6.x "Python attributes", 13 and 14 list them.
- The RS-485 frame and CRC are fully specified (3.2) and checked against live frames. The CFS and servo
  function codes are known by name and number. Payload layouts are known only for the commands seen
  on the wire.
- Biggest risks: the servo parameter upload at ready (unknown ID table, the stock module crashes Klipper
  when the E servo is slow, 7.7), prtouch_v3 probe accuracy (signal processing is not observable from
  outside), and `mymovie`, which sits in the core motion path.
- Run any replacement in shadow mode first (listen and compare, do not drive) as the folder README says.

## 2. Overview and stack

### 2.1 Which modules are closed

| Config section | Python front (open) | Closed part | Status object |
|---|---|---|---|
| `[serial_485 serial485]` | `extras/serial_485.py` (3 lines) | `extras/serial_485_wrapper.cpython-39.so`, `chelper/serial_485_queue.o`, `chelper/msgblock_485.o` | none |
| `[box]` | `extras/box.py` (4 lines) | `extras/box_wrapper.cpython-39.so` | `box` |
| `[motor_control]` | `extras/motor_control.py` (4 lines) | `extras/motor_control_wrapper.cpython-39.so` | `motor_control` |
| `[prtouch_v3]` | `extras/prtouch_v3.py` (18 lines) | `extras/prtouch_v3_wrapper.cpython-39.so`, MCU `src/prtouch_v3.o` | `prtouch_v3`, `axis_twist_compensation`, `probe` |
| `[prtouch_v2]` (not used on K2) | `extras/prtouch_v2.py` | `prtouch_v1_wrapper` and `prtouch_v2_wrapper` `.so`, MCU `src/prtouch_v2.o` | `prtouch_v2`, `probe` |
| `[filament_rack]` | `extras/filament_rack.py` (4 lines) | `extras/filament_rack_wrapper.cpython-39.so` | `filament_rack` |
| none (imported by core) | none | `mymodule/mymovie.cpython-39.so` | none |
| `[auto_addr]` | `extras/auto_addr.py` | none. `auto_addr_wrapper.py` is readable Python | none |
| `[load_ai]` | `extras/load_ai.py` | none. Readable Python | `load_ai` |

[M][I]. All `.so` files are Cython 3.9 extension modules for armv7 [I]. `chelper/filament_change.o`
(flush volume from two colours) also ships without source, header only [M]. It is outside this group.

### 2.2 How they stack

```
printer.cfg  [include box.cfg] [include motor_control.cfg]  [prtouch_v3] ...
   |
   v
extras/<name>.py  (thin front: load_config / load_config_prefix returns the wrapper object)
   |
   v
extras/<name>_wrapper.cpython-39.so  (all logic: G-code, status, webhooks, protocols)
   |                      |                               |
   |                      v                               v
   |        serial_485_wrapper.so  ->  chelper serial_485_queue (C thread)  ->  /dev/ttyS5 RS-485
   |              (box, motor_control, auto_addr, filament_rack, belt_mdl share it)
   |                                                         |
   |                                       CFS units 0x01..0x04, X/Y servo motors 0x81 0x82
   v
Klipper MCU protocol (mcu.py, serialhdl)
   mcu 'mcu'        /dev/ttyS2  gd32f303xe   (motor pins, query_gpio_status)
   mcu 'nozzle_mcu' /dev/ttyS3  gd32f303xb   (prtouch_v3 pressure + steps, transparent UART to the E servo)
   mcu 'rpi'        /tmp/klipper_host_mcu    (Linux host MCU)
```

[F][M][O]. The front files only import the wrapper class and return it. The fronts fix the
entry-point names a replacement must keep:

| Front | Entry point | Must return |
|---|---|---|
| `box.py` | `load_config(config)` | `box_wrapper.MultiColorMeterialBoxWrapper(config)` |
| `motor_control.py` | `load_config(config)` | `motor_control_wrapper.Motor_Control(config)` |
| `serial_485.py` | `load_config_prefix(config)` | `serial_485_wrapper.Serial_485_Wrapper(config)` |
| `filament_rack.py` | `load_config(config)` | `filament_rack_wrapper.FilamentRackWrapper(config)` |
| `prtouch_v3.py` | `load_config(config)` | `prtouch_v3_wrapper.PRTouchEndstopWrapper(config)`, also added as printer objects `axis_twist_compensation` and `probe` (the latter wrapped in `probe.PrinterProbe`) |
| `prtouch_v2.py` | `load_config(config)` | v1 or v2 `PRTouchEndstopWrapper(config)` by `pr_version`, also object `probe` |

[M]

### 2.3 Cross-module imports a replacement must keep

Other open files import names straight out of the closed modules [M]:

- `extras/belt_mdl.py` does `from .box_wrapper import BoxAction`.
- `motor_control_wrapper` imports `ParseData` from `extras.box_wrapper` [I].
- `prtouch_v3_wrapper` imports `mymodule.mymovie` [I].
- Core files import `mymodule.mymovie` (see section 11).

So a replacement `box_wrapper` must export `BoxAction`, `ParseData` and `MultiColorMeterialBoxWrapper` at
module level, even if they are thin.

### 2.4 Import side effects

Importing each wrapper in a separate throwaway process opened no device and no socket. strace showed
only `/dev/null` (from the `chelper` module's compiler check, which prints "GCC compiler not found.
Skipping compilation.") [I]. No `__pycache__` was written (run with `-B`).

---

## 3. RS-485 bus map and frame format

### 3.1 Physical

- Host UART `/dev/ttyS5`, 230400 baud, opened by `[serial_485 serial485]` [F].
- One shared half-duplex bus, one request in flight at a time ("ask and answer interchangeably",
  `MAX_PENDING_BLOCKS_485 = 1`) [M `msgblock_485.h`].
- Separate from the bus, the E (extruder) servo is reached through a UART inside `nozzle_mcu` using the
  Klipper commands `transparent_send` / `transparent_response` (section 7.5) [I][M][O].

### 3.2 Frame

Same frame both directions [M `msgblock_485.h`, `auto_addr_wrapper.py`][O]:

| Byte | Name | Notes |
|---|---|---|
| 0 | HEAD | always `0xF7` |
| 1 | ADDR | slave address |
| 2 | LEN | number of bytes that follow LEN, including CRC. Minimum 3. |
| 3 | STATUS | requests: `0xFF` for box commands, `0x00` for motor and auto_addr commands. Responses: `0x00` = OK, else an error code (6.8). |
| 4 | FUNC | function code |
| 5.. | DATA | `LEN - 3` bytes |
| last | CRC | CRC-8 |

CRC: CRC-8, polynomial `0x07`, initial value `0x00`, no reflection, no final XOR. Computed over
LEN, STATUS, FUNC and DATA. HEAD and ADDR are NOT covered. [M `auto_addr_wrapper.py`] Checked
against observed frames, all match [O]:

| Frame (hex) | CRC check |
|---|---|
| `F7 81 04 00 11 01 1D` | CRC(04 00 11 01) = 1D |
| `F7 01 09 00 0A 1B 23 00 00 00 00 83` | CRC(09 00 0A 1B 23 00 00 00 00) = 83 |
| `F7 01 07 00 03 FF FF FF 00 98` | CRC(07 00 03 FF FF FF 00) = 98 |
| `F7 81 04 00 0C 0B 95` (via transparent) | CRC(04 00 0C 0B) = 95 |

Sizes: receive buffer 4096, message max 255, per-queue message buffer 512 [M `serial_485_queue.h`].
The host logs requests without HEAD and CRC (`cmd = 0x1 0x3 0xff 0xa` is ADDR LEN STATUS FUNC) [O].

### 3.3 Address map

| Address | Device | Source |
|---|---|---|
| `0x01`..`0x04` | CFS units T1..T4 (dev type MB = 1). Only `0x01` present on this printer. | [M auto_addr table][O][O] |
| `0x81` | X servo motor ('x', motor num 1) | [I `Motor_Addr`, `MOTOR_NAME_TO_NUM`][O] |
| `0x82` | Y servo motor ('y', num 2) | [I][O] |
| `0x83`, `0x84` | Z and Z1 servo (defined, commented out in `motor_control.cfg`) | [I][F] |
| `0x85` | E servo ('e', num 5) per `Motor_Addr['5']` | [I][O notes 2026-09-2x] |
| `0x86`..`0x88` | defined in `Motor_Addr`, use unknown | [I] |
| `0x91`, `0x92` | belt tension motors (auto_addr table, commented out) | [M] |
| `0xFF` | broadcast (all) | [M][I `Motor_Addr['9']`] |
| `0xFE` | broadcast to CFS (MB) and CFS-Pro types | [M] |
| `0xFD` | broadcast to closed-loop motors | [M] |
| `0xFC` | broadcast to belt motors | [M] |

`/tmp/mcu_update.log` (written by a pre-Klipper updater at boot) reports `addr: [85], dev: motor`,
`addr: [86], dev: motor` and `addr: [01], dev: cfs` with firmware `mot2_023_C30-mot2_002_081` and
`cfs0_050_G32-cfs0_000_153` [F]. Whether those 85/86 are the same numbering as Klipper's `0x81`/`0x82`
is open (Q3).

### 3.4 Bus traffic when idle and printing

Observed rates [O]:

| Traffic | Period | Notes |
|---|---|---|
| auto_addr `GET_SLAVE_INFO` broadcast `0xFE`, FUNC `0xA1`, DATA `FE FE` | every ~2 s idle | 1 s timeout, no reply expected once all units have addresses. Logged as `cmd_485_send_data_with_response timeout`. |
| auto_addr `ONLINE_CHECK` to `0x01`, FUNC `0xA2` | every ~2 s idle, 10 s when printing or paused | reply carries dev type, mode and `<uniid>` |
| box `GET_BOX_STATE` to `0x01`, FUNC `0x0A` | every ~4 s | runs all the time |
| box `GET_REMAIN_LEN` to `0x01`, FUNC `0x03`, DATA `0F` | every ~40 to 60 s | |
| box `MEASURING_WHEEL` FUNC `0x0E`, DATA `01` | every ~3 s while printing | driven from `statistics_ext` |

Over 5.9 days of rotated logs: 124463 `GET_BOX_STATE`, 12446 `GET_REMAIN_LEN`, 4463 `MEASURING_WHEEL`
requests [O].

Request retries: box requests log `retries = 4`, auto_addr requests log `retries = 0` (auto_addr passes
`retries_en=False`) [O][M]. Each response produces a `Serial_485: got {'#msgid': N, '#msg': ..., '#name':
'#unknown'}` warning line and a `buf_len = 0x0` error line from the chelper log callback. These are normal [O].

---

## 4. Startup sequence

No Klipper boot is in the surviving logs. The printer had been up 8 days, and the rotated logs from
2026-10-10 on start with a log rollover, not a boot [O]. The sequence below joins the updater log, the
event wiring in readable files, and earlier notes. Treat timings marked [O notes 2026-09-2x] as approximate.

| Step | What happens | Evidence |
|---|---|---|
| T+13 s | Boot updater handshakes `/dev/ttyS2` (mcu) and `/dev/ttyS3` (nozzle mcu). | [F mcu_update.log] |
| T+16 s | Updater enters "transparent mode" and scans the RS-485 slaves: `send ADDR_MOTOR`, `ADDR_BELT`, `ADDR_RFID`, `ADDR_CFS` (each with a 1 s timeout). Finds motors 85 and 86 and CFS 01 in boot mode, sets their addresses, reads firmware versions, decides "update: none", sends them to app mode. Logs "duplicate uuid, skip!" twice for the CFS. | [F] |
| T+30 s | Updater exits transparent mode, reads `mcu0_120_G32-mcu0_001_000`, `noz0_130_G30-noz0_021_000`, extruder `mot2_022_C30-mot2_002_081`, "startup app success". | [F] |
| Klipper config load | `serial_485` constructed. Its `klippy:connect` handler opens `/dev/ttyS5` (inferred from registered handlers `klippy:connect`, `klippy:disconnect`, `klippy:shutdown`, `klippy:firmware_restart`). | [I][I] |
| | `auto_addr` loads saved CFS IDs from `#*# [auto_addr] mb_addr_table_uniids` in printer.cfg. Because `[motor_control] switch: 1`, it waits for event `auto_addr:start` instead of `klippy:ready`. | [M][F] |
| | `toolhead.py` registers `motor_control.set_motor_pin` as a `klippy:ready` handler when `[motor_control] switch == 1`. | [M] |
| MCU connect | "Loaded MCU 'mcu' 111 commands", "Loaded MCU 'nozzle_mcu' 111 commands", "Loaded MCU 'rpi' 110 commands". | [O] |
| klippy:ready | `motor_control.set_motor_pin` runs. It checks motor pins (`check_motor_pin_io`), pushes servo parameters, and on success logs "All motors are normal" (or "All motors are normal and init params done."), then sends `auto_addr:start`. About 10 s after MCU load on a good boot. | [I][O notes 2026-09-2x] |
| | `auto_addr` sets the address table (`SET_SLAVE_ADDR` to known IDs), reads it back, sends `auto_addr:set_finished`, then runs its 1 s loop (`GET_SLAVE_INFO`, `SET_SLAVE_ADDR` for new units, `ONLINE_CHECK`, loader check). | [M] |
| | `box` reports `state: "disconnect"` until the CFS answers, then `"connect"`. About 2.5 min after boot. Timers `box_start_get_connect` and `box_start_get_rfid_and_remain_len` drive this. Event `box:ready` exists. | [O notes 2026-09-2x][I][I] |
| ready + 2 s | `[delayed_gcode STARTUP_READ_FILAMENT_RACK_RFID]` runs `FILAMENT_RACK` once. | [F gcode_macro.cfg] |

Known failure on a host restart (RESTART or FIRMWARE_RESTART) [O notes 2026-09-23, 2026-09-24]: about 25 s
after "ready" the E servo times out on parameter upload ("Updata param"). The module raises key798
"Motor connection failed, exceeding maximum retry count". The `set_motor_pin` ready callback then fails
("No active exception to reraise") and Klipper goes to shutdown. Once, a following FIRMWARE_RESTART hung
the G-code queue until a power cycle. A replacement must not reproduce this. See section 7.7.

---

## 5. serial_485 (bus host side)

### Purpose

Owns `/dev/ttyS5`. Gives other modules one request/response call over the shared RS-485 bus, plus
unsolicited-message callbacks and a periodic send list.

### Config

Section is a prefix section: `[serial_485 <name>]`. The K2 uses `[serial_485 serial485]`. Other modules
look it up as `"serial_485 serial485"` [M belt_mdl.py, auto_addr_wrapper.py][F].

| Option | Value on K2 | Notes |
|---|---|---|
| `serial` | `/dev/ttyS5` | required (inferred) |
| `baud` | `230400` | |

[F]. Other options: none seen. `rts` is a parameter of `connect_uart(serialport, baud, rts=True)` [I].

### G-code commands

The class has `cmd_485_send_data(self, gcmd)` [I]. The command name is not in `gcode/help` (no help
text) and was not seen in logs. The string `SERIAL_SEND_STR` is in the binary and is likely its name or
parameter (inferred, Q5).

### Status fields

None. `serial_485` is not in `objects/list` [O].

### Webhooks

None seen [I].

### Python interface other modules call

Classes in `serial_485_wrapper` [I]:

`Serial_485_Wrapper(config)`

| Method | Signature | Behavior |
|---|---|---|
| `cmd_send_data_with_response` | `(data, timeout, retries_en=True)` | `data` is bytes ADDR LEN STATUS FUNC DATA (no HEAD, no CRC, the wrapper adds both). Blocks the caller (reactor-friendly wait) until a frame from ADDR with the same FUNC arrives or `timeout` seconds pass. Returns the full response frame as bytes including HEAD and CRC, or `None` on timeout. With `retries_en=True` it retries (box logs show 4). Used by box, auto_addr, belt_mdl, filament_rack (inferred for the last). |
| `register_response` | `(cb, notifications_addr, notifications_cmd)` | Calls `cb` for frames matching ADDR and FUNC. |
| `add_send_data` | `(*args)` | Adds an entry to a periodic send list processed by timer `send_queue_process(eventtime)`. |
| `remove_send_data` | `(args)` | Removes it. |
| `is_exist_in_send_list` | `(data, timeout)` | Membership test. |
| `handle_callback` | `(params)` | Internal dispatch. |
| `_connect`, `_disconnect`, `_shutdown`, `_firmware_restart` | `()` | Event handlers. |

`Serialhdl_485(reactor, warn_prefix='')` (the transport, modeled on upstream `serialhdl.SerialReader`):
`connect_uart(serialport, baud, rts=True)`, `_start_session(serial_dev, serial_fd_type=b'u')`,
`_bg_thread()`, `get_response(cmd, timeout, notifications_addr, notifications_cmd, retries_en=True)`,
`raw_send(cmd)`, `raw_send_wait_ack(cmd, notifications, timeout)`, `register_response(...)`,
`handle_default(params)`, `stats(eventtime)`, `disconnect()`.

Module constants: `HEAD_POS=0`, `ADDR_POS=1`, `LEN_POS=2`, `STATE_POS=3`, `CMD_POS=4`, `DATA_POS=5`,
`TIMEOUT_MAX=3600`, `DefaultMessages_485={'#addr': 0}` [I].

### chelper interface

Declared in open `chelper/__init__.py` and `serial_485_queue.h` [M]. The `.o` objects are prebuilt.

```
struct serial_485_queue *serial_485_queue_alloc(int serial_fd, char serial_fd_type);
void serial_485_queue_send(struct serial_485_queue *sq, uint8_t *msg, int len);
void serial_485_queue_pull(struct serial_485_queue *sq, struct pull_message *pqm);
void serial_485_queue_get_stats(struct serial_485_queue *sq, char *buf, int len);
void serial_485_queue_exit(struct serial_485_queue *sq);
void serial_485_queue_free(struct serial_485_queue *sq);
uint8_t msgblock_485_crc8(const uint8_t *data, uint32_t len);
int msgblock_485_check(uint8_t *need_sync, uint8_t *buf, int buf_len);
```

`struct pull_message { int len; uint8_t msg[512]; }`. The queue runs a reader thread on a pollreactor,
syncs on `0xF7`, validates length and CRC, and hands whole frames to `pull`. Stats: `bytes_write`,
`bytes_read`, `bytes_invalid` [M header]. The chelper logs `buf_len = 0x..` and `buf[N] = 0x..`
lines through the Klipper log callback [O].

### Behavior and timings

- One request at a time. Many callers share the bus (auto_addr loop, box state poll, motor commands from
  G-code) and their requests interleave in the log without collisions [O].
- Typical round trip 3 to 20 ms for short commands [O timestamps].

### Errors

On timeout the caller decides. Box raises key831 "serial_485 communication timeout" [I]. Motor control
raises key798 after its retries [I].

### What a drop-in replacement must do

1. Accept `[serial_485 <name>]` with `serial` and `baud`, register as `serial_485 <name>`.
2. Open the port on `klippy:connect`, close on disconnect, shutdown and firmware_restart.
3. Provide `cmd_send_data_with_response(data, timeout, retries_en=True)` with the exact frame rules of 3.2
   and return the full response bytes or `None`. Never block the reactor.
4. Provide `register_response`, `add_send_data`, `remove_send_data`, `is_exist_in_send_list`.
5. Serialise all requests. Drop frames with bad CRC and resync on `0xF7`.

### Open questions

Q5 (command name), Q6 (retry count and spacing).

---

## 6. box (CFS multi-material unit)

### Purpose

Drives the CFS (Creality Filament System): up to 4 units of 4 slots each (T1A..T4D). Loads and unloads
filament, cuts at the toolhead, flushes on colour change, keeps slot data (RFID, colour, material,
remaining length), runs drying and humidity control, and handles errors and retries during prints.
Also owns cutter position data used by `stepper_x` limits.

### Config `[box]`

From live `box.cfg` and the repo copy [F]. Defaults are not observable unless listed.

| Option | K2 value | Meaning (from config comments) |
|---|---|---|
| `bus` | `serial485` | name of the `serial_485` section |
| `filament_sensor` | `filament_sensor` | name of the toolhead `filament_switch_sensor` |
| `pre_cut_pos_x`, `pre_cut_pos_y` | 10, 150 | pre-cut position, so the cutter is hit square |
| `cut_pos_x` | commented out, saved value `-7.30` in `#*# [box]` | cutter strike X, calibrated |
| `cut_pos_y` | 150 | cutter strike Y |
| `Tn_retrude` | -10 | length to pull filament out of the extruder gear after a cut |
| `Tn_retrude_velocity` | 600 | retract speed |
| `Tn_extrude_temp` | 220 | load temperature |
| `Tn_extrude` | 140 | preheat for the cutter when no target is set |
| `Tn_extrude_velocity` | 360 | load speed |
| `buffer_empty_len` | 30 | reserve in the buffer (cutter to gear) |
| `clean_left_pos_x/_y`, `clean_right_pos_x/_y` | 127/291.5, 137/291.5 | waste chute wiggle limits |
| `clean_velocity` | 12000 | |
| `box_need_clean_length` | 70 | |
| `cut_velocity` | 30000 | |
| `extrude_pos_x`, `extrude_pos_y` | 115, 291.5 | purge position |
| `has_extrude_pos` | 1 | purge position present (K1 Max vs F008 switch) |
| `safe_pos_x`, `safe_pos_y` | 205, 261 | |
| `clean_pos_left_x`, `clean_pos_right_x`, `clean_pos_middle_y` | 145, 155, 291.5 | silicone wiper |
| `pre_cut_cal_pos_x` | -5 | cutter calibration start |
| `check_cut_pos_x_max`, `check_cut_pos_x_min` | -5.5, -9.5 | allowed cutter X range |
| `switch_pin` | `!nozzle_mcu:PB9` | cutter switch (class `CutSensor(config, switch_pin)`) |
| `version` | 1 | |

Other option names present in the binary that may be read with defaults (inferred, not in K2 config):
`box_first_clean_length`, `box_need_clean_length_max`, `clean_offset_pos`, `clean_pos_min_x/_y`,
`clean_pos_max_x/_y`, `max_tube_length`, `diff_material_type_min_flush_len`, `extrude_material_velocity`,
`auto_retry_filament_sensor` [I].

`stepper_x.position_min` is overwritten with `box_action.boxcfg.cut_pos_x` whenever the box object exists
(open `stepper.py`) [M]. So `cut_pos_x` must be available on `box_action.boxcfg` after config load.

### G-code commands

None of the box commands has a help text, so none appears in `gcode/help` [O]. Names come from
the binary [I], usage from `box.cfg`, `gcode_macro.cfg` and master-server [F][O].
Parameter vocabulary seen in the binary: `ADDR NUM ACTION TNN LENGTH LEN VELOCITY TEMP ENABLE MODE
TARGET_TEMP TOTAL_TIME KEEP_DRY_BIN_CHOICE PART DATA POWER_ON COUNT TIMEOUT INTERVAL PERCENT TRIGGER
STAGE` [I].

Load, unload, flush (used by stock macros):

| Command | Params seen | Used by / meaning |
|---|---|---|
| `BOX_GO_TO_EXTRUDE_POS` | | move to the purge position |
| `BOX_SET_TEMP` | | heat to the load/flush temperature |
| `BOX_CUT_MATERIAL` | | cut at the toolhead |
| `BOX_SAVE_FAN`, `BOX_RESTORE_FAN` | | save and restore part fan state |
| `BOX_MODE_WAIT` | | wait for the CFS mode to settle |
| `BOX_RETRUDE_MATERIAL` | | unload back to the CFS |
| `BOX_RETRUDE_MATERIAL_WITH_TNN` | `TNN=T1A` | |
| `BOX_EXTRUDE_MATERIAL` | `TNN=T1A` | feed a slot to the toolhead |
| `BOX_EXTRUDER_EXTRUDE` | `TNN=` | push through the extruder |
| `BOX_MATERIAL_CHANGE_FLUSH` | | flush by colour pair |
| `BOX_MATERIAL_FLUSH` | `LEN= VELOCITY= TEMP=` | e.g. `LEN=140 VELOCITY=360 TEMP=%d` [O] |
| `BOX_MOVE_TO_SAFE_POS`, `BOX_MOVE_TO_CUT` | | |
| `BOX_NOZZLE_CLEAN` | | wipe on the silicone |
| `BOX_BLOW` | | |
| `BOX_START_PRINT`, `BOX_END`, `BOX_END_PRINT` | | print start and end hooks (START_PRINT, END_PRINT) |
| `BOX_ERROR_RESUME_PROCESS`, `BOX_ERROR_CLEAR` | | RESUME path, clear error |
| `BOX_TNN_RETRY_PROCESS` | | retry after a slot error [O] |
| `BOX_SET_CURRENT_BOX_IDLE_MODE` | | MOTOR_CANCEL_PRINT macro |
| `BOX_POWER_LOSS_RESTORE` | | run by `gcode_move` power-loss restore [M] |

Slicer tool change (M8200 macro in `box.cfg`) [F]:

| Command | Macro step |
|---|---|
| `CR_BOX_PRE_OPT` | `M8200 P` prepare |
| `CR_BOX_CUT` | `M8200 C` cut |
| `CR_BOX_RETRUDE` | `M8200 R [E=len]` unload, optional `LENGTH=` |
| `CR_BOX_EXTRUDE TNN=` | `M8200 L I<n>` load. Slot index n maps to `T{n/4+1}{A,B,C,D}[n%4]` |
| `CR_BOX_WASTE` | `M8200 W` waste chute check |
| `CR_BOX_FLUSH TNN=` | `M8200 F` flush |
| `CR_BOX_END_OPT` | `M8200 O` finish |
| `CR_BOX_PRE_OPT_EXTRA`, `CR_BOX_END_OPT_EXTRA` | extras |

Tool selection: the class has `generate_Tn_func(tn)`, `generate_Tnn_func(tnn)`, `Tn_action(vtnn)` and
`cmd_Tn_Extrude` [I]. It most likely registers `T0`..`T15` and/or `T1A`..`T4D` style commands that map
through the `map` table (inferred, Q7). `virtual_sdcard.py` skips lines from `M8200 P` to `M8200 O` when
`box_state.Tn_data["enable"] == 0` and the file is multicolour [M].

Slot data, mapping and settings:

| Command | Params | Notes |
|---|---|---|
| `BOX_MODIFY_TN_DATA` | `ADDR=%d NUM=%s PART=color_value DATA=%s` or `PART=material_type` | How the touchscreen sets a CFS slot's colour and material [O]. NUM is the slot letter (inferred). |
| `BOX_MODIFY_TN_INNER_DATA` | | inner data |
| `BOX_MODIFY_TN` | `T1A=T1C` | remap a logical tool to a physical slot (the `map` field) [O] |
| `BOX_SHOW_TNN_INNER_DATA` | | debug dump |
| `BOX_UPDATE_SAME_MATERIAL_LIST` | | rebuild `same_material` [O] |
| `BOX_ENABLE_CFS_PRINT` | `ENABLE=0/1` | CFS vs external spool printing [O] |
| `BOX_ENABLE_AUTO_REFILL` | `ENABLE=0/1` | [O] |
| `BOX_CHECK_MATERIAL_REFILL` | | |
| `BOX_SET_PRE_LOADING` | `ADDR= NUM= ACTION=RUN`, `ACTION=OPEN/CLOSE`, `POWER_ON=ENABLE/DISABLE` | preload [F][O] |
| `BOX_FIRST_POWER_ON_PRELOAD` | | |
| `BOX_GET_RFID`, `BOX_GET_REMAIN_LEN` | `ADDR= NUM=` | used by `BOX_INFO_REFRESH` macro |
| `BOX_GET_GCODE_USED_TNN` | | |
| `BOX_SHOW_FLUSH_LIST`, `BOX_GENERATE_FLUSH_ARRAY`, `BOX_GET_FLUSH_LEN`, `BOX_GET_FLUSH_VELOCITY_TEST` | | flush tables |
| `BOX_EXTRUSION_ALL_MATERIALS` | | |

Drying and humidity [O][I]:

| Command | Params |
|---|---|
| `BOX_SET_DRY_MODE` | `ADDR= MODE= NUM= TARGET_TEMP= TOTAL_TIME=` |
| `BOX_AUTO_SET_DRY_MODE` | `ADDR= ENABLE= KEEP_DRY_BIN_CHOICE=` |
| `BOX_SET_AUTO_HUMIDITY_MODE` | `ADDR= ENABLE= KEEP_DRY_BIN_CHOICE=` |
| `BOX_PAUSE_DRY`, `BOX_CONTINUE_DRY` | `ADDR= NUM=` |
| `BOX_GET_DRY_MODE` | |

The K2 standard CFS has no heater [O notes 2026-09-2x]. These target the CFS variant with a dryer (inferred from
`box_heater.json`, `DEV_TYPE_CFS_PRO = 10` and the dry error keys).

Low-level and diagnostics (one per protocol function): `BOX_CREATE_CONNECT`, `BOX_GET_BOX_STATE`,
`BOX_GET_BOX_MODE`, `BOX_SET_BOX_MODE`, `BOX_GET_BUFFER_STATE`, `BOX_GET_FILAMENT_SENSOR_STATE`,
`BOX_GET_HARDWARE_STATUS`, `BOX_GET_VERSION_SN`, `BOX_MEASURING_WHEEL`, `BOX_TIGHTEN_UP_ENABLE`,
`BOX_CTRL_CONNECTION_MOTOR_ACTION`, `BOX_EXTRUDE_PROCESS`, `BOX_EXTRUDE_2_PROCESS`,
`BOX_RETRUDE_PROCESS`, `BOX_TN_EXTRUDE`, `BOX_SEND_DATA`, `BOX_COMMUNICATION_TEST`
(`COUNT TIMEOUT INTERVAL ADDR NUM`), `BOX_CUT_STATE`, `BOX_CUT_HALL_TEST`, `BOX_CUT_HALL_ZERO`,
`BOX_ENABLE_HEART_PROCESS`, `BOX_DISABLE_HEART_PROCESS`, `BOX_SHOW_ERROR`, `BOX_TEST_MAKE_ERROR` [I][I].

The binary also runs these other commands internally: `M400`, `BED_MESH_CLEAR`, `SET_LIMITS`,
`RESTORE_LIMITS`, `PAUSE`, `RESUME`, `LOAD_AI_DETECT_WASTE`, `LOAD_AI_NOZZLE_CAM_POWER_ON/OFF` [I].

### Status fields (`box` object)

Sample [O], serial and IDs redacted:

```json
{
  "filament": 1, "state": "connect", "auto_refill": 1, "enable": 1, "filament_useup": 0,
  "same_material": [["006001","0ff1e1e",["T1A"],"PETG"], ["006002","03ddf57",["T1B"],"PETG"],
                    ["006001","01b04ae",["T1C"],"PETG"]],
  "map": {"T1A":"T1A", "T1B":"T1B", "...":"...", "T4D":"T4D"},
  "T1": {"state":"connect", "filament":"None", "temperature":"26", "dry_and_humidity":"36",
         "filament_detected":"None", "measuring_wheel":-55803.9765625, "version":"1.5.3",
         "sn":"<device-id>", "mode":"0", "vender":["unknown","unknown","unknown","none"],
         "remain_len":["0","0","0","0"], "color_value":["0ff1e1e","03ddf57","01b04ae","0000000"],
         "material_type":["006001","006002","006001","009001"], "uuid":[<uniid, 12 ints>],
         "change_color_num":[-1,-1,"0",-1], "type":"CFS", "slot_rfid_scrap":"0"},
  "T2": {"state":"None", "version":"-1", "sn":"-1", "mode":"-1", "vender":["-1","-1","-1","-1"],
         "uuid":"None", "change_color_num":[-1,-1,-1,-1], "type":"None", "...":"..."}
}
```

| Field | Type | Meaning |
|---|---|---|
| `state` | str | `connect` or `disconnect` (box level) |
| `filament` | int | 1 when CFS filament detection is on (inferred from `filamentDetect` in `material_box_config.json`) |
| `auto_refill` | int 0/1 | auto refill from a same-material slot |
| `enable` | int 0/1 | CFS printing enabled (also persisted in `tn_data.json`) |
| `filament_useup` | int | 0 normally |
| `same_material` | list of `[material_code, colour, [slots], type_name]` | groups slots with equal material and colour. Read by the material guard. |
| `map` | dict str to str | logical tool to physical slot, identity after boot [O notes 2026-09-2x] |
| `T1`..`T4` | dict | per unit, keys below |
| `Tn.state` | str | `connect`, `None` when absent |
| `Tn.temperature`, `Tn.dry_and_humidity` | str | degrees C and % RH, from `GET_BOX_STATE` |
| `Tn.measuring_wheel` | float or "None" | cumulative feed wheel count |
| `Tn.version`, `Tn.sn` | str | firmware version, serial |
| `Tn.mode` | str | box mode code (6.8) |
| `Tn.vender`, `Tn.remain_len`, `Tn.color_value`, `Tn.material_type` | list of 4 str | per slot A..D. Colour is `0` + RRGGBB. Material is a 6-digit code (`006001` PETG in this set, `009001` PLA here, `001001` Hyper PLA in the rack). `-1` when unit absent. |
| `Tn.uuid` | list of 12 int or "None" | unit unique ID |
| `Tn.change_color_num` | list of 4, mixed int and str | colour changes per slot in the current job |
| `Tn.type` | str | `CFS` |
| `Tn.slot_rfid_scrap` | str | |
| `Tn.filament`, `Tn.filament_detected` | str | "None" here |

Types are mixed (numbers as strings, `-1` as int or str, "None" as a string). Clients such as
master-server and our material guard parse these exact forms. A replacement must reproduce them
byte for byte, not normalise them.

### Python attributes other open code reads

[M]:

- `box.box_state.tn_save_data_path` (path of `tn_data.json`), read by `gcode_move.py` and `virtual_sdcard.py`.
- `box.box_state.is_continue_print` (set by `virtual_sdcard.py` from `ISCONTINUEPRINT`).
- `box.box_state.need_update_power_loss_info` (bool).
- `box.box_action.box_state.Tn_data["enable"]`, read by `filament_switch_sensor.py` (suppresses the
  runout key358 warning when the CFS is in use) and `virtual_sdcard.py`.
- `box.box_action.boxcfg.cut_pos_x`, read by `stepper.py`.
- `box.has_flushing_sign()`, read by `homing.py`.
- `box.flush_material()` (default `velocity=300`), called by `gcode_move.py` on power-loss restore.
- `box.box_action` is also read by `load_ai.py` and `filament_rack` [M][I].

### Webhooks (Klipper endpoints)

| Endpoint | Handler | Caller and params |
|---|---|---|
| `filament_state_get` | `box_filament_state_get(web_request)` | master-server [I][O] |
| `filament_conflict_check` | `filament_conflict_check(web_request)` | master-server, params `{"printing_method":"cfs"}`, sent ~6 s before a print starts [O] |

Response shapes were not logged (Q8). Moonraker exposes Klipper endpoints as `/printer/<name>`.
Do not probe them on a live printer.

### Events

Sends or handles: `box:ready`, `box:command_error`, `box:clear_box_color_count` (sent by `print_stats`
at print start [O]), `box:extrude_process_stage7`, `box:handle_motor_extruder_error` (from
motor_control), `v_sd:update_cut_used`, `klippy:ready`, `klippy:shutdown` [I][O].

### Bus protocol (CFS function codes)

All to the unit address, request STATUS `0xFF` [I `Box_cmd`, `cmd_timeout`][O].

| FUNC | Name | Host timeout (s) | Request DATA seen | Response DATA seen |
|---|---|---|---|---|
| `0x01` | CREATE_CONNECT | 2 | | |
| `0x02` | GET_RFID | 2 | slot mask | RFID data |
| `0x03` | GET_REMAIN_LEN | 2 | `0F` (all slots) | 4 bytes, one per slot. `FF` = unavailable, logged "likely means the data is unavailable, skip updating" |
| `0x04` | SET_BOX_MODE | 2 | `00 01`, `08 00`, `04 00` | none (STATUS only) |
| `0x05` | GET_BUFFER_STATE | 2 | none | 1 byte. `00` logged as "middle" |
| `0x06` | CTRL_MATERIAL_MOTOR_ACTION | 2 | | |
| `0x07` | CTRL_CONNECTION_MOTOR_ACTION | 2 | | |
| `0x08` | GET_FILAMENT_SENSOR_STATE / GET_FILAMENT_AND_BUFFER_STATE | 2 | `00` = slot sensors, `01` = connection sensors | 1 byte bitmask. `0F` = filament at all 4 slots, `00` = none in the connections |
| `0x09` | SET_MOTOR_SPEED | 2 | | |
| `0x0A` | GET_BOX_STATE | 3600 | none | 6 bytes: temperature C, humidity %, then 4 bytes (all `00` here) |
| `0x0C` | GET_BOX_MODE | 2 | | |
| `0x0D` | SET_PRE_LOADING | 300 | `0F 00` / `0F 01` (slot mask, off/on) | none |
| `0x0E` | MEASURING_WHEEL | 2 | `01` | 4 bytes, float32 big-endian (inferred: `C6 AE 70 93` = -22328.29) |
| `0x0F` | TIGHTEN_UP_ENABLE | 2 | `00` / `01` | none |
| `0x10` | EXTRUDE_PROCESS | 15 | slot mask, stage, arg | see sequence below |
| `0x11` | RETRUDE_PROCESS | 150 | `04 00`, `04 01` (slot mask, stage) | |
| `0x13` | EXTRUDE_PROCESS_MODEL2 | 150 | | |
| `0x14` | GET_VERSION_SN | 2 | | |
| `0x15` | GET_HARDWARE_STATUS | 2 | | |
| `0x18` | SET_DRY_MODE | 2 | | |
| `0x19` | GET_DRY_MODE | 2 | | |
| `0x1A` | PAUSE_DRY | 3600 | | |
| `0x1B` | CONTINUE_DRY | 3600 | | |
| `0x55` | COMMUNICATION_TEST | | | |

Slot mask: A=1, B=2, C=4, D=8 (`Material_str_to_num`) [I]. In `SET_BOX_MODE` the byte order of
mode and mask is not certain (Q9).

### Observed first load at print start (T1D, 2026-10-10 11:04) [O]

Times relative to the first CFS frame of the load. All requests to `0x01`.

| t (s) | Request FUNC DATA | Response | Log meaning |
|---|---|---|---|
| -34 | `0D 0F 00` | OK | SET_PRE_LOADING off, at print start |
| -34 | `0F 01` | OK | TIGHTEN_UP_ENABLE on |
| 0.0 | `08 01` | `00` | connection sensors empty |
| 0.4 | `08 00` | `0F` | all slots have filament |
| 0.4 | `04 00 01` | OK | SET_BOX_MODE |
| 0.4 | `08 00` | `0F` | |
| 0.6 | host computes flush speed and temp from material table, heats to 220 | | |
| 0.6 | `10 08 00 00` | `00` after 4.4 s | EXTRUDE_PROCESS stage 0 |
| 5.0 | `10 08 04 00` | OK | stage 4. Host logs `timeout = 90` |
| 5.0 to 17.5 | `10 08 05 00` every 2 s | float32 | stage 5 poll. Host counts down 90..78 |
| 17.2 | `10 08 06 00` | OK | stage 6, then event `extrude_process_stage7` |
| 17.5 | | | `extrude_process_stage7_ret: {'ret': True, 'extrude_process_ret_state': 'OK'}` |
| 21.6 | `10 08 07 03` | OK | stage 7 |
| 26.2 | `05` | `00` | buffer middle |
| 26.2 | `04 08 00` | OK | SET_BOX_MODE |
| 27 to 79 | host flush: extrude 160 mm at 360 mm/min in two parts (`length: [90, 70]`), temp raised to max 240, then restored | | |

Flush length and speed are computed on the host: "flush_volume: 60, nozzle_volume: 183, flush_len:
101.25", "flush_velocity: next=7.50 base=360.00 nozzle=0.40(base=0.40) scale=1.000 feed=360.0(mm/min)"
[O]. The method docstring says flush speed scales linearly with nozzle diameter against a 0.4 mm
baseline to keep volumetric flow, and nozzle diameter comes from `user_nozzle_diameter` first [I].
Material temps and speeds come from `material_database.json` (6.11).

Stage names exist as enums `ExtrudeStage` (EXTRUDE_STAGE_1..7) and `RetrudeStage` (RETRUDE_STAGE_1..5)
[I][I]. The stage numbers on the wire (0, 4, 5, 6, 7) do not map one to one to those names (Q10).

### Behavior and timings

- Background timers [I]: `heart_process`, `material_auto_refill`, `update_same_material_list`,
  `update_tn_save_data`, `box_start_get_connect`, `box_start_get_rfid_and_remain_len`,
  `filament_err_tighten_up_event`.
- `save data:` lines show `tn_data.json` rewritten after each `GET_REMAIN_LEN` (about once a minute) and
  after each slot change [O][F].
- Retries: many `*_retry_process` methods (`filament_err`, `extrude_err`, `retrude_err`, `flush_err`,
  `print_end_err`, `empty_print`, `cr_break_err`, `macro_err`) [I]. The touchscreen triggers a slot
  retry with `BOX_TNN_RETRY_PROCESS` [O].
- Errors during a print go through `BoxSave.recode_err(err, last_tnn, tnn, addr, vtnn, filament_sensor_enable)`,
  which saves fan and acceleration state for resume [I].

### Errors and codes

See 13.1. Response STATUS codes [I `state`]:

| Code | Name | Code | Name |
|---|---|---|---|
| 0 | OK | 19 | RETRUDE_ERR1 |
| 1 | PARAMS_ERR | 20 | RETRUDE_ERR2 |
| 2 | CRC_ERR | 21 | RETRUDE_ERR3 |
| 3 | STATE_ERR | 22 | RETRUDE_ERR4 |
| 4 | LENGTH_ERR | 23 | RETRUDE_ERR5 |
| 5 | EXTRUDE_ERR1 | 25 | RETRUDE_ERR6 |
| 8 | EXTRUDE_ERR4 | 26 | RETRUDE_ERR7 |
| 9 | EXTRUDE_ERR5 | 34 | MOTOR_LOAD_ERR |
| 10 | EXTRUDE_ERR6 | 48 | UPDATE_STATE |
| 11 | EXTRUDE_ERR7 | 80 | FILAMENT_ERR |
| 12 | EXTRUDE_ERR8 | 81 | SPEED_ERR |
| 13 | EXTRUDE_ERR10 | 82 | ENWIND_ERR |
| 14 | EXTRUDE_ERR9 | | |

Box modes [I `mode`]: IDLE `0`, PRELOADING `1`, PRINTING `2`, WRAPPERING `3`, ERR `4`, TEST `5`.
Device types: MB (standard CFS) `1`, CFS_PRO `10` [I][M].

### What a drop-in replacement must do

1. Load as `[box]` through `box.py`, export `MultiColorMeterialBoxWrapper`, `BoxAction`, `ParseData`.
2. Read every option above with the same names (case as written, `Tn_*` capitalised).
3. Register every G-code above with the same parameter names. The stock macros, M8200 and master-server
   call them.
4. Publish the `box` status with the exact field names and value types.
5. Expose `box_state` and `box_action` attributes used by open code (6, "Python attributes").
6. Register endpoints `filament_state_get` and `filament_conflict_check`.
7. Speak the CFS protocol over `serial_485` with the timeouts and retries above. Poll state every ~4 s.
8. Persist `tn_data.json` in the same JSON shape (14).
9. Raise errors as `!! {"code":"keyNNN", ...}` strings with the same codes and value lists (13.1).
   master-server maps them to fault codes.

### Open questions

Q7 to Q10, Q8, Q14.

---

## 7. motor_control (closed-loop servo motors)

### Purpose

Configures and supervises the closed-loop servo drivers on X, Y and E (Z and Z1 defined but off on
this printer). Uploads controller parameters at ready, switches the stall pin mode around homing,
reads error and warning codes, calibrates the cutter position by sensing the cutter with the X motor,
and retries the E motor on errors.

### Config `[motor_control]`

From `motor_control.cfg` (header: F021, 350x350x350, v1.0.0, 2025/08/26, FW `mot2_023_C30-mot2_002_071.bin`) [F].

| Option | K2 value | Meaning |
|---|---|---|
| `switch` | 1 | module on. Open files test `getint('switch') == 1` [M]. |
| `overcurrent_switch` | 0 | |
| `retries` | 4 | |
| `cut_pos_offset` | 0.4 | cutter position compensation, mm |
| `motor_closed_loop` | `x,y,e` | which axes are servo |
| `motor_x_dir`, `motor_x_step` | `PB9,0`, `PB10,0` | pin, flag. Main mcu. |
| `motor_x_stall` | `PB11` | stall input |
| `motor_y_dir`, `motor_y_step` | `!PB7,0`, `PB8,0` | |
| `motor_y_stall` | `PB12` | |
| `motor_z_*`, `motor_z1_*` | commented out | |
| `motor_e_stall` | `nozzle_mcu:PB12` | |
| `<axis>_<param>` | e.g. `x_controller_pos_loop_pid_param_kp: 300` | servo parameters, see below |

Servo parameter names set on X and Y in this config [F]:
`controller_pos_loop_pid_param_kp` (300), `controller_spd_loop_pid_param_kp` (0.028),
`controller_spd_loop_pid_param_ki` (6.0), `controller_cur_loop_pid_param_kp` (2.5),
`controller_cur_loop_pid_param_ki` (200.0), `controller_leso_param_b0k` (1.0), `controller_leso_param_z3k` (0),
`controller_leso_param_wp` (4000), `controller_leso_param_ws` (4000), `controller_leso_param_wd` (400),
`protection_param_prt_track_max_err` (0.3), `protection_param_prt_track_err_time` (0.1).

Commented names (accepted by the module, values are the firmware defaults per the comments): `param_stall_mode` 2,
`param_stall_cur_A` 0.70, `param_stall_pos_err_rad` 0.012, `param_ud_cal_set` 0.15, `param_motion_dir` 1.0,
`motor_param_R` 0.78, `motor_param_L` 0.0014, `motor_param_Ke` 0.098676, `protection_param_prt_continuous_cur_A` 4.0,
`protection_param_power_voltage_min` 20.0, `protection_param_mcu_temp_max` 115.0, `step_controller_param_subdivision` 16,
`zazen_param_*` and more [F]. The binary holds about 100 more parameter names (`chopper_param_*`,
`driver_board_param_*`, `encoder_param_*`, `controller_td_*`, `controller_fwc_param_*`, ...) [I]. Each
maps to a numeric ID used by `MOTOR_SYS_PARAM ID=` (Q11).

### G-code commands

All have help text [O]. `NUM` is the motor number (1=x, 2=y, 3=z, 4=z1, 5=e) [I `MOTOR_NUM_TO_NAME`].

| Command | Example from help | Meaning (from help text) |
|---|---|---|
| `MOTOR_CONTROL` | `NUM=1 DATA=4` | motor enable control. master-server sends `NUM=1/2 DATA=1/2` [O] |
| `MOTOR_VERSION` | `NUM=1 DATA=0` | firmware version |
| `MOTOR_GET` | `NUM=1 DATA=1` | print supported variables |
| `MOTOR_SYS_PARAM` | `NUM=1 DATA=1 ID=14 PARAMS=1.4 PARAMS_TYPE=float` | read/write a system parameter |
| `MOTOR_FLASH_PARAM` | `NUM=1 DATA=1` | read/write flash parameters |
| `MOTOR_AUTO_CHECK_PROTECTION` | `NUM=1 DATA=11` | query error and warning codes |
| `MOTOR_CHECK_PROTECTION_AFTER_HOME` | `DATA=11` | check error codes of the 4 motors after homing |
| `MOTOR_CLEAR_ERR_WARN_CODE` | `NUM=0 DATA=5` | clear error and warning codes. master-server sends exactly this [O] |
| `MOTOR_STALL_MODE` | `DATA=2` | stall pin mode: 1 = limit/stall signal, 2 = emergency protection output |
| `MOTOR_ELEC_OFFSET_CALIBRATE` | `NUM=1` | electrical zero calibration |
| `MOTOR_ELEC_OFFSET_CALIBRATE_ALL` | | same, all 4 motors |
| `MOTOR_ENCODER_CALIBRATE_OFFICIAL` | `NUM=1` | encoder field calibration |
| `MOTOR_READ_ADDR`, `MOTOR_SET_ADDR` | `NUM=1` | RS-485 address |
| `MOTOR_READ_PIN_IO` | `PIN=PB15` | read one pin |
| `MOTOR_READ_ALL_PIN_IO` | | dir and step pins of 4 motors |
| `MOTOR_BOOT` | `NUM=1` | enter bootloader |
| `MOTOR_REBOOT` | `NUM=1` | reboot motor firmware |
| `MOTOR_CHECK_CUT_POS` | | find the cutter with the X motor current/stall pin |
| `MOTOR_EXTRUDER_RETRY_PROCESS` | | E motor auto retry after an error |

Also present without help: `TRANSPARENT_SEND` (debug raw send), `ZDOWN_FORCE_STOP`, `MOTOR_M_UUID`
(name of `motor_uuid` handler, inferred) [I][I]. The module runs `CXSAVE_CONFIG`,
`BOX_GO_TO_EXTRUDE_POS`, `BOX_NOZZLE_CLEAN`, `BED_MESH_CLEAR`, `PAUSE`, `M400` internally [I].
`CALIBRATE_CUT_POS` macro calls `MOTOR_CHECK_CUT_POS` [F].

### Status fields (`motor_control` object)

```json
{"motor_ready": true, "is_homing": false,
 "cut": {"state": true, "pos_x": -7.3},
 "dev_uuid": {"x": [<uniid, 8 ints>], "y": [<uniid, 8 ints>], "z": [], "z1": [], "e": []}}
```

[O]. `cut.pos_x` equals the saved `[box] cut_pos_x` (-7.30) [F].

### Python attributes other open code uses

[M]: `is_ready` (bool, checked by `force_move`, `homing_override`, `virtual_sdcard` before moving or
printing), `is_homing` (set False by `homing.py`), `motor_error_code` (dict keyed `"1"`..`"4"`, nonzero
means error, `homing.py` returns MOTOR_PROTECT_ERROR), `force_stop()`, `set_motor_pin()` (the ready hook).
`homing.py` runs `MOTOR_STALL_MODE DATA=2` after a homing timeout or a Z no-trigger.

### Webhooks

| Endpoint | Handler | Notes |
|---|---|---|
| `motor_dev_uuid` | `motor_dev_uuid(web_request)` | master-server "dataTracking motor_dev_uuid" [I] |
| `motor_err_detail_data` | `motor_err_detail_data(web_request)` | logs `err_detail_data: %s` |
| `motor_cut_detail_data` | `motor_cut_detail_data(web_request)` | logs `cut_detail_data: %s` |
| (name unknown) | `web_force_stop(web_request)` | stops motors. Do not call. |

Endpoint names come from master-server strings matching the handler names [I]. Response shapes unknown (Q8).

### Events

Sends `auto_addr:start` (after ready), `motor_control:extruder_motor_err_state`,
`motor_control:extruder_motor_err_clear`, `motor_control:extruder_motor_retry`,
`box:handle_motor_extruder_error`, `v_sd:reset_cut_calibration_count`. Handles `klippy:ready` [I].

### MCU and bus interface

X and Y servos: RS-485 frames through `serial_485`, request STATUS `0x00` [O].

E servo: Klipper MCU commands on `nozzle_mcu` (inferred: USART2 PB10/PB11 is used for the transparent
UART per `usart_transparent.c`, and PB10/PB11 on the main mcu are taken by X step/stall pins):

| Command | Direction | Format |
|---|---|---|
| `config_transparent` | host to MCU | `oid=%c` [M] (host string `oid=%d`) |
| `transparent_send` | host to MCU | `oid=%c write=%*s timeout_ms=%u` [M] |
| `transparent_response` | MCU to host | `oid=%c read=%*s` [M] |

MCU behavior [M `usart_transparent.c`]: one transfer at a time. A new send while busy is ignored.
Max 60 bytes, longer makes the MCU shut down ("data is too long"). TX starts 200 us after the command.
The MCU always sends one `transparent_response` per send, empty on RX timeout. The write is a full
frame including HEAD and CRC [O].

Pin checks on the main mcu [I]: `query_gpio_status oid=%c gpio_pin=%c` and response
`gpio_status oid=%c status=%c` (not upstream Klipper).

Motor function codes [I `Motor_cmd`]:

| FUNC | Name | Seen on wire |
|---|---|---|
| `0x01` | reboot | |
| `0x03` | encoder_calibrate_official | |
| `0x04` | elec_offset_calibrate | |
| `0x05` | control | |
| `0x06` | sys_param | |
| `0x07` | flash_param | |
| `0x08` | get | |
| `0x0B` | boot | |
| `0x0C` | protection | `81 04 00 0C 0B` reply `0B 00 0C` + 8 zero bytes (no error, no warning) [O] |
| `0x0D` | systemid | |
| `0x0E` | read485_addr / set485_addr | |
| `0x0F` | version | |
| `0x11` | stall_mode | `81 04 00 11 01` reply echoes `01`. Then `02`. [O] |
| `0x12` | dev_uuid | |
| `0x13` | err_detail_data | |
| `0x14` | cut_detail_data | |
| `0x15` | pos_data_sample | |
| `0x16` | spd_data_sample | |

`NO_ERR_CODE_TO_GET = {'pos_fdb': 5, 'spd_fdb': 6, 'id_fdb': 7, 'iq_fdb': 8}` (variables read with `get`) [I].
Error detail payloads per error bit, little-endian [I `ERR_CODE_TO_UNION`]:

| Bit value | Format | Fields |
|---|---|---|
| 0 | `<f` | peak_overcurrent_A |
| 1 | `<ii` | upper_encoder_pulse, lower_encoder_pulse |
| 4 | `<f` | peak_overcurrent_A |
| 8 | `<ff` | continuous_overcurrent_A, time_s |
| 32 | `<ff` | speed_over_limit_rad_s, time_s |
| 64 | `<ff` | pos_over_limit_max_rad, pos_over_limit_min_rad |
| 128 | `<f` | pos_cmd_mutation_turns |
| 256 | `<ff` | pos_tracking_error_max_rad, time_s |

Timeouts [I]: `TIMEOUT_SHORT_TIME_MS=50`, `TIMEOUT_LONG_TIME_MS=2000`, `TIMEOUT_LONGER_TIME_MS=60000`,
`TIMEOUT_LONG_TIME=150`, `TIMEOUT_MAX=3600`.

### Behavior and timings

Homing and probing sequence, seen 10 times on 2026-10-15 [O]:

1. Before homing: stall mode 1 on X (`0x81`) then Y (`0x82`). Logged `stall mode change motor81: send:b'\x01' recv:b'\x01'`. About 50 ms for both.
2. Homing runs (sensorless on the stall pins).
3. After homing: stall mode 2 on X then Y.
4. Protection query `0x0C 0x0B` on X and Y over RS-485, then on E through `transparent_send`.
   Logged `data_send:b'\xf7\x81\x04\x00\x0c\x0b\x95' result:{'oid': 1, 'read': ..., '#name': 'transparent_response'}`.

The transparent reply carried address `0x81`. Either the E servo answers as `0x81` on its private UART,
or the module addresses it so (Q3).

### Errors and codes

See 13.2 (key781..key803, key854, key855, key866). Motor error bit N maps to `key(781+N)` for N = 0..13,
warning bit N maps to `key(795+N)` for N = 0..2 [I].

### What a drop-in replacement must do

1. Load as `[motor_control]`, read all options, accept any `<axis>_<param>` name and map it to the
   motor parameter ID table (Q11).
2. Provide `is_ready`, `is_homing`, `motor_error_code`, `force_stop()`, `set_motor_pin()`.
3. On ready: verify pins, upload parameters with bounded retries, then send `auto_addr:start`.
   Never take Klipper down from a ready callback. Report a failed motor as an error state and let
   prints refuse to start (7.7).
4. Register all G-code above with the same parameters and help texts.
5. Publish `motor_control` status with the same fields.
6. Register the endpoints above.
7. Switch stall modes around homing exactly as observed.

### 7.7 Known defect to fix, not copy

On host restart the E servo may not answer the parameter upload in time. The stock module then raises
key798 and an unhandled exception in its ready handler sends Klipper to shutdown about 25 s after ready
[O notes 2026-09-2x]. Correct behavior: keep Klipper running, mark `motor_ready` false, report key798 once, and retry the
E servo in the background. A power cycle cures it today [O notes 2026-09-2x].

### Open questions

Q3, Q11, Q12, Q13.

---

## 8. prtouch_v3 (strain-gauge probing, mesh, z offset)

### Purpose

Nozzle-contact probing with strain gauges in the toolhead. Provides the Z endstop
(`stepper_z endstop_pin: probe:z_virtual_endstop`), accurate Z home, bed mesh, nozzle wipe-and-probe,
platform (build plate) detection, temperature compensation of Z, and automatic pressure advance (APAX).

### Config `[prtouch_v3]`

Live values [F]:

| Option | Value |
|---|---|
| `z_offset` | 0 |
| `speed` | 5 |
| `samples` | 1 |
| `samples_result` | average |
| `samples_tolerance_retries` | 5 |
| `samples_tolerance` | 0.5 |
| `step_swap_pin` | `!PC7` |
| `pres_swap_pin` | `nozzle_mcu:PA15` |
| `prth_msg_show` | True |
| `temp_non_linaer_a`, `_b`, `_c` | -0.0, 0.0, 0.045 (spelling `linaer` as written) |
| `pres_cs0_pin` | `nozzle_mcu:PB13, nozzle_mcu:PB14` |
| `pres_tri_hold` | `4000, 10000, 500` |
| `enable_not_linear_comp` | True |
| `pres_cfg_regs` | 60 |
| `prth_max_chps` | 8 |
| `prth_tri_zacc` | 100 |
| `prth_min_fans` | 0.6 |
| `prth_clr_brush_pos` | `151, 291` |
| `prth_clr_probe_pos` | `85, 265.5` |
| `prth_clr_pose` | `160, 265.5, 10` |
| `need_steady_regional` | 0.8 |
| `horizontal_move_z_quick` | 1 |
| `slot_left_pos`, `slot_mid_pos` | 195, 170 |

Note the K2 config mixes `:` and ` = ` separators. Both are valid Klipper syntax.

Other option names in the binary (read with defaults, inferred) [I]: `lift_speed`, `sample_retract_dist`,
`horizontal_move_z`, `regional_prtouch_switch`, `regional_prtouch_percentage`, `prth_dbg_ippt`,
`prth_tmp_comp`, `prth_gas_calr`, `prth_clr_rhld`, `prth_clr_tnoz`, `prth_clr_zpre`, `prth_err_dead`,
`prth_err_rhld`, `prth_err_trys`, `prth_err_vari`, `prth_g28_ahig`, `prth_g28_prec`, `prth_nag_zend`,
`prth_nag_zpos`, `prth_nag_zspd`, `pres_acq_tkms`, `pres_cal_fter`, `pres_chk_hold`, `pres_ded_tkms`,
`pres_tri_fter`, `pres_use_hx711`, `step_acq_tkms`, `step_stp_base`, `apax_*` (13 names),
`enable_accu_g28`, `enable_bedmesh_offset`, `g28_retry_okthr`, `g28_retry_times`, `g28_retry_zthr`,
`platform_det_retry`, `probe_abnormal_retry`, `slot_depth`, `slot_height_range`, `slot_z_mid`,
`use_adcx`, `use_hx711`. Commented examples in the config: `prth_clr_probe_pos`, `prth_dbg_ippt`,
`prth_tmp_comp: 26,300,0,0.135`, `prth_gas_calr: 0.001`, `regional_prtouch_switch: False` (default True).

### G-code commands

[O] lists these with help text owned by prtouch_v3 (inferred from names in the binary [I]):

| Command | Help text / params |
|---|---|
| `BED_MESH_CALIBRATE` | "Perform Mesh Bed Leveling by prtouch." master-server adds `GCODE_FILE='<job>.gcode'` (regional mesh) [O] |
| `BED_MESH_PROFILE` | "Bed Mesh Persistent Storage management by prtouch." (replaces upstream) |
| `BED_MESH_CAL_LOOP` | "Test bed mesh calibration" |
| `TEST_BED_MESH_CAL` | "Test bed mesh calibration" |
| `NOZZLE_CLEAR` | "Clear the nozzle on bed." |
| `SAFE_MOVE_Z` | "Safe measurement and can be stopped at any time." master-server: `STA=1 DIS=-250 SPD=6 RDO=2`, `STA=0` [O] |
| `NEXT_HOMEZ_NACCU` | "next Z-axis reset, using accuracy detection mode.." (`NEXT_HOMEZ_UNACCU` also exists [I]) |
| `PRTOUCH_PLATFORM_DET` | "Use Prtouch to probe the platform panel" |
| `SET_TEMP_NOT_LINEAR` | "set temp not linear" |
| `TEST_REPROBE` | "Test after toolhead move xy,g28 z reprobe accuracy" |
| `TEST_SWAP` | "Test The Swap Pin." Log prints "---Swap Test Success---" [O] |
| `READ_PRES` | "Read the pres data." |
| `TEST_PRES` | "Test the pres for trigger." |
| `TEST_PRES_AMPLITUDE` | "Product mode test of pressure sensor amplitude, when open the E motor fan and the heating fan." |
| `PRES_CHECK` | "Dynamic detection of strain gauge." |
| `AUTO_APAX` | "The dynamic pa detection starts (RUN_TYPE=0:Stop, =1:Only run e before print, =2:Run xyze before print, =3:Run in printing)" |
| `TEST_APAX` | "Test the apax and save data!" |
| `WAVE_APAX` | "Real-time reading and drawing pressure waveform on the host computer." |

Without help text [I][I]: `TEST_PRTOUCH`, `SET_CUMULATIVE_HEATING_TIME`. Parameter names in the
binary: `PROBE_SPEED LIFT_SPEED SAMPLES SAMPLE_RETRACT_DIST RETRACT_DIST RUN_TYPE COUNT GCODE_FILE IS_SAVE
PROFILE ZMAX_DIST RDIST CHART DEBUG EXT_TEMP BED_TEMP NOZ_TEMP HEATING_TIME` [I]. The upstream probe
commands `PROBE`, `QUERY_PROBE`, `PROBE_ACCURACY`, `PROBE_CALIBRATE`, `Z_OFFSET_APPLY_PROBE` come from the
open `probe.PrinterProbe` wrapper [M][O].

### Status fields

Same object under three names: `prtouch_v3`, `axis_twist_compensation` [O][M]. Sample:

```json
{"on_turb": false, "pres_state": true, "pres_data": [0, 0, ... 20 ints], "g28_nacc": false}
```

| Field | Type | Meaning |
|---|---|---|
| `on_turb` | bool | disturbance control active (inferred from `disturb_ctl`) |
| `pres_state` | bool | strain gauge OK |
| `pres_data` | list of 20 int | last pressure samples |
| `g28_nacc` | bool | next Z home uses non-accurate mode. Read by `_HOME_Z` macro as `printer.axis_twist_compensation.g28_nacc` [O config dump] |

`probe` object: `last_query`, `last_z_result`, `z_offset` (upstream fields) [O].

### Python interface other open code uses

[M][I]:
- Endstop wrapper interface used by `probe.PrinterProbe` and `homing.py`: `probe_prepare(hmove)`,
  `probe_finish(hmove)`, `multi_probe_begin()`, `multi_probe_end()`, `query_endstop(...)`, plus the usual
  MCU endstop methods `get_steppers`, `home_start`, `home_wait`, `add_stepper`, `get_mcu` (inferred from
  upstream contract).
- `get_suspended_det_status()` (bool). `homing.py` and `probe.py` use it to tolerate a Z no-trigger and
  to limit probe depth.
- `z_full_movement_flag` (bool, set by `homing.py`).
- `bed_mesh.fade_target` (read by `gcode_move.py`).
- `calc_z(x, y)`, `get_z_now_comp()`, `get_temperature_compensate(noz_temp)` (also used by bed_mesh,
  inferred from "[WHY_DEBUG] get_z_now_comp now_comp:0.045 target_temp:225.00 G28_temp:140.72" [O]).
- Event handlers: `homing:home_rails_begin`, `homing:home_rails_end`, `homing:homing_move_begin`,
  `homing:homing_move_end`, `stepper_enable:motor_off`, `klippy:ready` [I].

### Webhooks

| Endpoint | Handler | Notes |
|---|---|---|
| `platform_board_state_get` | `platform_board_state_get(web_request)` | master-server, params `{}`, before G28 Z at print start. Result has `platform_det_status` and `platform_board_status` (master-server warns when either is missing) [O][I] |

### MCU interface (nozzle_mcu, not upstream)

Declared in the open `src/prtouch_v3_compile.c` [M]. Host format strings match [I].

Commands:

| Command | Format |
|---|---|
| `config_prtouch_pres` | `oid=%c idx=%c swp_pin=%u clk_pin=%u sdo_pin=%u` |
| `start_prtouch_pres` | `oid=%c cfg_regs=%c acq_tick=%u ned_tftr=%c ned_hftr=%c ned_lftr=%u min_hold=%i max_hold=%i add_hold=%i lmt_dead=%u` |
| `stop_prtouch_pres` | `oid=%c sta_swap=%c` |
| `read_prtouch_pres` | `oid=%c is_src=%c ch=%c idx=%c len=%c` |
| `config_prtouch_step` | `oid=%c oid_xstp=%u oid_ystp=%u oid_zstp=%u swp_pin=%u` |
| `start_prtouch_step` | `oid=%c aqc_tick=%u` |
| `stop_prtouch_step` | `oid=%c` |
| `read_prtouch_step` | `oid=%c idx=%c len=%c` |
| `cont_prtouch_step` | `oid=%c` |
| `config_prtouch_apax` | `oid=%c oid_estp=%c` |
| `start_prtouch_apax` | `oid=%c cfg_regs=%c acq_tick=%u` |
| `stop_prtouch_apax` | `oid=%c` |

Responses:

| Response | Format |
|---|---|
| `ack_prtouch` | `oid=%c err=%c expar0=%u expar1=%u` |
| `resault_prtouch_pres` | `oid=%c tri_chxs=%c buf_len=%c ch=%c idx=%c len=%c ticks=%.*s datas=%.*s` |
| `resault_prtouch_step` | `oid=%c buf_len=%c idx=%c len=%c ticks=%.*s datas=%.*s` |
| `resault_prtouch_step_cnt` | `oid=%c cnt_x=%i cnt_y=%i cnt_z=%i` |
| `resault_prtouch_apax` | `oid=%c ch=%c len=%c ticks=%.*s datas=%.*s espds=%.*s` |

(`resault` is Creality's spelling and is part of the wire dictionary.) Pres config uses two chip-select
pins from `pres_cs0_pin` (two channels, `idx`), clock and data pins, and the swap pin as a sync line
between `pres_swap_pin` (nozzle mcu) and `step_swap_pin` (main mcu) [F]. The steps object gets the
X, Y, Z stepper oids. `ticks` and `datas` are packed buffers. `unzip_data(data, signed=True)` unpacks them
on the host [I]. Version constant `PRTOUCH_V3_VERSION = 78` [I].

### Behavior and timings

Per probe [O]: `probe_prepare`, a G1 Z move with `[PRTOUCH_MOVE] Start Move`, then on
`_handle_homing_move_end` the module logs pressure arrays `PRES_TIME_CHN_SRC`, `PRES_TIME_CHN_FTR`,
`PRES_DATA_CHN_SRC_WAVE`, a best channel `PRES_BEST_CHN best_indx= best_time= tri_time=`, step arrays
`STEP_TIME`, `STEP_DATA`, then `PROBE_STEP_INFO step_bst_indx= step_bst_time= tri_pose= bst_pose= bst_zoft= POS=[x,y,z]`
and "probe at X,Y is z=Z z_compensation=C". The trigger time is refined from pressure and step
timestamps, then mapped to a Z position. Accurate home re-checks: `[G28_RE_CHECK] Try Times=N bst_z=...
bst_zps=[3 values] pro_zs=[...] pro_idxs=[...]`, up to `g28_retry_times`. A full check of 3 probes took
about 6 s [O 2026-10-10 11:03:18 to :24].

Files: writes debug captures under `/mnt/UDISK/creality/userdata/pres_test/` and
`/mnt/UDISK/creality/userdata/bed_mesh_cal_loop` [I]. Can send debug data to a UDP address
`prth_dbg_ippt` (`AF_INET`, `SOCK_DGRAM` in strings, inferred UDP) [I][F].

### Errors and codes

key761..key769 (13.3). They are raised with `check_reise(ck, title, err_code, vals)` [I].

### What a drop-in replacement must do

1. Load through `prtouch_v3.py`, register as `prtouch_v3`, `axis_twist_compensation` and `probe`.
2. Implement the upstream probe endstop interface plus `get_suspended_det_status`,
   `z_full_movement_flag`, `bed_mesh`.
3. Use the MCU commands above unchanged (the MCU firmware is kept).
4. Register the commands above, including the replaced `BED_MESH_CALIBRATE` and `BED_MESH_PROFILE`.
5. Publish the status fields and the `platform_board_state_get` endpoint.
6. Save calibration through `CXSAVE_CONFIG` like the stock module (it runs `SAVE_CONFIG`/`CXSAVE_CONFIG`
   [I]).

### Open questions

Q15, Q16.

---

## 9. prtouch_v1 and prtouch_v2 (not loaded on the K2)

`prtouch_v2.py` picks `prtouch_v1_wrapper` or `prtouch_v2_wrapper` by `pr_version` (default 1, 0..100)
[M]. The K2 config has no `[prtouch_v2]` section, so neither loads [F]. Open files still test for
`prtouch_v2` (`homing.py`, `probe.py`, `custom_macro.py` calls `prtouch.change_hot_min_temp`) [M].

MCU commands used by v1/v2 (object `src/prtouch_v2.o`) [I]: `config_pres_prtouch`, `add_pres_prtouch`,
`config_step_prtouch`, `add_step_prtouch`, `start_pres_prtouch`, `start_step_prtouch`,
`read_pres_prtouch`, `read_swap_prtouch`, `write_swap_prtouch`, `deal_avgs_prtouch`, `manual_get_pres`,
`manual_get_steps`, responses `resault_manual_get_pres`, `result_manual_get_steps`,
`result_deal_avgs_prtouch`, `result_read_swap_prtouch`, `resault_write_swap_prtouch`, `debug_prtouch`.
Error keys `PR_ERR_CODE_*` names exist, plus key555. Out of scope for a K2 replacement.

---

## 10. filament_rack (external spool holder)

### Purpose

The spool holder on the back for printing without the CFS. Tracks the loaded material and colour,
reads an RFID tag when present, flushes on material change, beeps, and drives a button.

### Config `[filament_rack]`

| Option | K2 value | Meaning |
|---|---|---|
| `not_pin` | `!PA5` | button or switch input (main mcu) |

[F]. Other names read (inferred): `beep_didi_param`, `sound_sw` [I].

### G-code commands

None has help text [O]. Names [I][I]:

| Command | Params | Notes |
|---|---|---|
| `FILAMENT_RACK` | | read rack state and RFID. Run 2 s after start by `STARTUP_READ_FILAMENT_RACK_RFID` [F] |
| `FILAMENT_RACK_MODIFY` | `COLOR_VALUE=0ffffff MATERIAL_TYPE=001001` (also `VENDER`) | set the rack material. Touchscreen sends this [O][O notes 2026-09-2x] |
| `FILAMENT_RACK_PRE_FLUSH`, `FILAMENT_RACK_FLUSH` | | used by `LOAD_MATERIAL_*` macros |
| `FILAMENT_RACK_SET_TEMP` | | heat for the rack material |
| `FILAMENT_RACK_SAVE_FAN`, `FILAMENT_RACK_RESTORE_FAN` | | |
| `SET_COOL_TEMP` | | |

### Status fields (`filament_rack` object)

```json
{"vender": "-1", "color_value": "0ffffff", "material_type": "001001",
 "remain_material_color": "01b04ae", "remain_material_type": "006001",
 "remain_material_velocity": 450.0}
```

[O]. `remain_material_*` is the material still in the toolhead path from the last job, persisted in
`remain_material_data.json` as `{"remain_material": {"color": "01b04ae", "type": "006001"}}` [F].

### Behavior

- Handles `klippy:ready` and `auto_addr:start` [I].
- Uses `box.box_action` helpers for flush length and temperature (`cal_flush_list`,
  `check_flush_temp_and_extrude`) and the `serial485` bus (`cmd_send_data_with_response` in strings)
  [I]. The bus target is probably the RFID reader (`ADDR_RFID` in the updater log), inferred (Q17).
- Beeps with `/usr/bin/beep.sh 0.2` and `/usr/bin/beep.sh %s` [I].
- Reads `system_config.json` (sound switch, inferred) and `material_database.json` [I].

### What a drop-in replacement must do

Register `filament_rack` with the status fields above, the commands above with `COLOR_VALUE`,
`MATERIAL_TYPE`, `VENDER`, persist `remain_material_data.json`, and run the button handler on `not_pin`.

---

## 11. mymovie (motion helper used by core Klipper)

### Purpose

A compiled helper that replaces hot paths of the toolhead move queue, kinematic limit checks, clock
conversion and bed mesh Z lookup. Not a config section. Core open files import it [M]:

| File | Calls |
|---|---|
| `reactor.py` | `self.monotonic = mymovie.Py_get_monotonic` |
| `clocksync.py` | `Py_fast_convert_to_int(value)` (float to int clock) |
| `toolhead.py` | `PyMove()`, `Py_move_queue_flush_cal(flush_count, lazy)` returns new flush_count, `Py_move_queue_del(count)`, `Py_set_cur_move_addr(ptr)`, `Py_set_extruder_info(ptr)`, `Py_get_moveq_only_data_buffer()` |
| `kinematics/corexy.py`, `cartesian.py` | `Py_set_corexykin_info(xmin, xmax, ymin, ymax, zmin, zmax, max_z_velocity, max_z_accel)` |
| `extras/bed_mesh.py` | `PyMoveSplitter(split_delta_z, move_check_distance)`, `Py_get_z_factor(array_ptr, z)`, `Py_zmesh_calc_c(x, y, info_array_ptr)` |

Module members [I]: `PyMove`, `PyMoveSplitter`, `Py_estimated_print_time`, `Py_fast_convert_to_int`,
`Py_get_monotonic`, `Py_get_moveq_only_data_buffer`, `Py_get_z_factor`, `Py_move_queue_add`,
`Py_move_queue_del`, `Py_move_queue_flush_cal`, `Py_set_corexykin_info`, `Py_set_cur_move_addr`,
`Py_set_extruder_info`, `Py_zmesh_calc_c`. No signatures are introspectable (builtins).

Data passes through shared numpy arrays whose addresses are handed over as integers
(`double_array.ctypes.data`, `info_array_addr_int`). The layout of those arrays is defined in the open
`toolhead.py`, `kinematics/extruder.py` and `bed_mesh.py` (for example `double_array[13]` is a result flag
and `double_array[7]` is the E position) [M].

### What a replacement must do

Provide the same names and call shapes. The cleanest route is to restore upstream Klipper's pure
Python `Move`, `LookAheadQueue.flush` and `bed_mesh.MoveSplitter`, and implement these functions as thin
shims over the shared arrays. This module needs its own spec of the array layouts before any
replacement (Q18).

---

## 12. auto_addr and load_ai (readable Python, not closed)

Both ship as readable `.py` on the printer and in the repo. They need no clean-room rewrite, only
porting. Listed here because they are part of the same bus and object set.

### auto_addr

[M `auto_addr_wrapper.py`]

- Config `[auto_addr]`, options `debug` (0/1) and saved `mb_addr_table_uniids` (4 rows of 12-byte IDs,
  written by the module into the `#*# [auto_addr]` block through `CXSAVE_CONFIG`) [F].
- G-code `PRINT_ADDR_TABLE`.
- Address manager table for CFS units `0x01`..`0x04`. Per entry: addr, uniid, mapped, online
  (0 offline, 1 online, 2 init, 3 wait for ack), acked, lost_cnt, mode (0 app, 1 loader), type.
- Function codes: `0xA0` SET_SLAVE_ADDR (data: new addr + uniid, sent to the broadcast address),
  `0xA1` GET_SLAVE_INFO (data: broadcast addr twice), `0xA2` ONLINE_CHECK, `0xA3` GET_ADDR_TABLE,
  `0x0B` LOADER_TO_APP (data `01`, to `0xFF`). Replies to A0..A3 carry dev_type, mode, uniid.
- Timeouts: 1.0 s for A1, 0.1 s for A2, 0.05 s for the others. No bus-level retries.
- Start: on `auto_addr:start` (sent by motor_control) when `[motor_control] switch == 1`, else on
  `klippy:ready`. Sets the saved table, reads it back, sends `auto_addr:set_finished`, then loops every
  1 s (10 s when printing or paused). A unit is offline after more than 3 missed online checks.
- CFS-Pro (dev type 10) shares the CFS address table.

### load_ai

[M `load_ai.py`]

- Config `[load_ai]`, option `path` (default `ai_image/flowdetect_img` under `/mnt/UDISK`).
- G-code: `LOAD_AI_T_CMD_TEST`, `LOAD_AI_NOZZLE_CAM_POWER_ON`, `LOAD_AI_NOZZLE_CAM_POWER_OFF`,
  `LOAD_AI_SET_AI_CONTROL_PREFER`, `LOAD_AI_DEAL`, `LOAD_AI_DETECT_WASTE`, `LOAD_AI_GET_STATUS`.
- Status `load_ai`: `ai_switch`, `ai_waste_switch`, `command_type`, `command`, `command_description`,
  `stderr`, `ai_results`, `max_re_prob`, `normalized_total_area`, `output_width`, `output_height` [O].
- Runs `nozzle_cam_power.sh on/off` and `ai_capture 1`. Contains an HTTP upload to a fixed private
  address `172.23.88.101:38765` (a factory test host, inferred). Box calls `LOAD_AI_DETECT_WASTE` after
  a load ("execute_toolhead_ai_waste_management start: ai_switch=1, ai_waste_switch=0") [O].

---

## 13. Error and key codes

Errors are reported as a G-code error or info line starting `!! ` followed by JSON
`{"code":"keyNNN", "msg":"...", "values":[...]}` [I]. master-server stores them in
`/mnt/UDISK/creality/userdata/fault_code/fault_code_info.json` as `code = 2000 + NNN` with `error: 1001`
and the `values` list as a string [F]. Examples seen: key839 as 2839 with values `[ 1, "D" ]`
(unit address, slot letter), key849 as 2849, key836 as 2836, key845 as 2845, key784 as 2784 with
`[ "e" ]` [F]. Messages in the table are the stock text, which the touchscreen may match.

### 13.1 box

| Key | Message | Values |
|---|---|---|
| key831 | serial_485 communication timeout | `[addr]` |
| key834 | params error, send data: %s | |
| key835 | extrude error, maybe it's blocked at the connections | `[addr, slot]` |
| key836 | extrude error, maybe there's a blockage between the connections and the filament sensor | `[addr, slot]` |
| key837 | extrude error, maybe there is a blockage between the filament sensor and the extrusion gear | `[addr, slot]` |
| key838 | extrude error, through the connections but not extrude | `[addr, slot]` |
| key839 | filament error, no filament detected at box extrude position | `[addr, slot]` |
| key840 | box switch state error, check it's current action, addr: %d, cmd: 0x%x | |
| key841 | cut error, cut sensor not detected, cutting not rebound | |
| key843 | rfid is error, get rfid: %s | `[addr, slot]` |
| key844 | the pneumatic joint is abnormal and may collapse | |
| key845 | the nozzle is blocked | |
| key846 | empty printing, box speed is smaller than extruder | |
| key847 | empty printing, material enwind | |
| key848 | material err, may break at connections | `[addr, slot]` |
| key849 | retrude error, failed to exit connections | `[addr, slot]` |
| key850 | retrude error, unspecified retrude, multiple connections triggered, addr: %d | |
| key851 | retrude error, retrude but not trigger buffer empty limit | |
| key852 | check extruder filament sensor and box sensor state | |
| key853 | humidity sensor error | `[addr]` |
| key855 | cut position error | `[x]` |
| key856 | no cutter | |
| key857 | motor load error | |
| key858 | errprom error | `[addr]` |
| key859 | measuring wheel error | `[addr]` |
| key860 | buffer error | |
| key861, key862 | left / right rfid card error | `[addr]` |
| key863 | retrude error, retrude success but filament sensor is detected | |
| key864 | extrude error, extrude but not trigger buffer full limit | |
| key865 | retrude error, failed to exit connections | `[addr, slot]` |
| key870..key875 | dry error: heating timeout, over temperature, heater component failed, ntc sensor fault, fan fault, heater ac not plugged | `[addr, ...]` |
| key890 | rfid slot | `[a, b, c, s]` |

Also seen in the fault log: code 528 "cfs empty print" (error 500), raised outside this module (Q14) [F].

### 13.2 motor_control

| Key | Name | Meaning (translated) |
|---|---|---|
| key781 | ERR_NUM_ENCODER_MUTATION | encoder jump |
| key782 | ERR_NUM_ENCODER_READ_ERR | encoder read error |
| key783 | ERR_NUM_SOFTWARE_PEAK_CURRENTOVER_LIMIT | software peak overcurrent |
| key784 | ERR_NUM_SOFTWARE_CONTINUE_CURRENT_OVER_LIMIT | software continuous overcurrent (seen 3 times on E, 2026-10-07 [F]) |
| key785 | ERR_NUM_HARDWARE_CURRENT_OVER_LIMIT | hardware overcurrent |
| key786 | ERR_NUM_SPEED_FDB_CONTINUE_OVER_LIMIT | speed over limit |
| key787 | ERR_NUM_POS_FDB_OVER_LIMIT | position over limit |
| key788 | ERR_NUM_POS_CMD_MUTATION | position command jump |
| key789 | ERR_NUM_EXCESSIVE_POS_TRACKING_ERROR | tracking error too large |
| key790 | ERR_NUM_MOTOR_CHECK_ValueAbnormal | resistance or inductance abnormal |
| key791 | ERR_NUM_MOTOR_CHECK_UnStable | step response not settled |
| key792 | ERR_NUM_MOTOR_CHECK_MotorPhaseNotConnected | motor not connected |
| key793 | ERR_NUM_MOTOR_CHECK_MotorPhaseResistanceDifferent | phase resistance mismatch (coil short) |
| key794 | ERR_NUM_MOTOR_CHECK_OtherErr | other resistance check error |
| key795 | ERR_NUM_COMMUNICATION_ERR (warning) | communication error |
| key796 | ERR_NUM_MOTOR_POWER_SUPPLY_TOO_LOW (warning) | supply voltage low |
| key797 | ERR_NUM_MCU_OVER_HEATING (warning) | driver MCU too hot |
| key798 | Motor connection failed, exceeding maximum retry count | values: list |
| key799 | Motor set pin init io status error | `["pin:state"]` |
| key800 | Motor set pin restore io status error | `["pin:state"]` |
| key801 | Motor %s set_z_stall_mode failed, exceeding maximum retry count | `["z"]` |
| key802 | Motor e set_e_stall_mode failed, exceeding maximum retry count | `["e"]` |
| key803 | %s motor parameter ID:%s setting failed, exceeding the maximum retry count | `["axis"]` |
| key854 | the presence of filament when cutting detected | |
| key855 | cut position error | `[a, b, c]` (3 floats here, 1 float in box) |
| key866 | no cutter | |

[I][I]

### 13.3 prtouch_v3

| Key | Name | Message |
|---|---|---|
| key761 | PR_ERR_CODE_SWAP_PIN_DETECTI | The synchronization pin test failed, pres_swap_pin={0}, step_swap_pin={1}. |
| key762 | PR_ERR_CODE_PRES_NOT_BE_SENSED | The pressure data in channel={0} cannot be properly sensed. |
| key763 | PR_ERR_CODE_REGION_G29 | Failed to read the file during area leveling. |
| key764 | PR_ERR_CODE_OUT_MAX_TILT | horizontal_move_z too small, or bed tilt too large |
| key765 | PR_ERR_CODE_G28_ACCU_FAILE | accurate Z home failed (sensor sensitivity or linearity, frame rigidity, dirty nozzle) |
| key766 | PR_ERR_CODE_NEED_RESET_XYZ | G28 XYZ FAIL, Need to Retry G28 |
| key768 | PR_ERR_CODE_G28_Z_DETECTION_TIMEOUT | G28 Z try probe out of times. |
| key769 | PR_ERR_CODE_PLATFORM_DETECTI | platform detection data insufficient, clean the nozzle and retry |

[I]. These are dicts `{'code','msg','values'}` in the module.

Related keys raised by open files around these modules [M]: key21 (communication timeout during
homing), key22 (no trigger after full movement), key96 (must home before probe), key358 (filament switch
sensor runout, suppressed when CFS enabled).

---

## 14. Files the modules read and write

Paths under `/mnt/UDISK` (`base_dir`) [I][I][F]:

| Path | Module | Contents |
|---|---|---|
| `creality/userdata/box/tn_data.json` | box | `{"base_data": {"T1": {"vender":[4], "remain_len":[4], "color_value":[4], "material_type":[4], "change_color_num":[4]}, "T2".."T4": {...}}, "enable": 1}`, all values strings, `-1` for absent units. Path exposed as `box_state.tn_save_data_path`. Read by `gcode_move.py` and `virtual_sdcard.py`. |
| `creality/userdata/box/material_database.json` | box, filament_rack | 370 KB material table (temps, speeds, codes). Shared with the touchscreen. |
| `creality/userdata/box/box_heater.json` | box | drying state (`DryRunInfo.to_dict`, inferred) |
| `creality/userdata/config/flushing_sign` | box | flag file behind `has_flushing_sign()` |
| `creality/userdata/box/remain_material_data.json` | filament_rack | `{"remain_material": {"color": "...", "type": "..."}}` |
| `creality/userdata/config/system_config.json` | filament_rack | read |
| `creality/userdata/pres_test/`, `creality/userdata/bed_mesh_cal_loop` | prtouch_v3 | debug captures |
| `printer_data/config/printer.cfg` `#*#` block | auto_addr, box, prtouch_v3 (through `CXSAVE_CONFIG`) | `[auto_addr] mb_addr_table_uniids`, `[box] cut_pos_x`, bed mesh |

Owned by master-server, not these modules: `material_box_info.json`, `material_modify_info.json`,
`material_box_config.json` (`filamentDetect`, `filamentCheckOnStart`, `filamentAutoRefill`) [F].

---

## 15. Open questions

Numbered so the implementation team can check them first. Items marked (user) need the owner.

1. (user) A Klipper boot log. The surviving logs hold no boot. The next time the printer is power
   cycled for another reason, copy `klippy.log` from the first 5 minutes. That gives the real startup
   order, the "Updata param" parameter upload frames (parameter ID table, Q11), and the MCU data
   dictionaries. Do not restart Klipper to get it.
2. Full MCU data dictionaries for `mcu` and `nozzle_mcu` (111 commands each). Upstream Klipper can dump
   them from a passive serial capture or from the log on a shutdown. Needed to list every non-upstream
   command, not only those named in the binaries.
3. E servo addressing. `Motor_Addr` says `0x85`, the transparent reply says `0x81`, the boot updater
   lists motors `85` and `86`. Which device is `86`? Is the E servo private UART addressed `0x81`?
4. Whether X and Y are also reachable through the transparent channel, or only over `/dev/ttyS5`.
5. Name and parameters of the `serial_485` G-code command (`cmd_485_send_data`).
6. Exact retry count and spacing in `cmd_send_data_with_response` (logs show `retries = 4` but no retry
   happened in the sample).
7. Exact T-command names the box registers (`T0`..`T15`, `T1A`.., or both) and how `map` applies.
8. Response JSON of endpoints `filament_state_get`, `filament_conflict_check`, `motor_dev_uuid`,
   `motor_err_detail_data`, `motor_cut_detail_data`, `platform_board_state_get`, and the name of the
   `web_force_stop` endpoint. Answer from a passive capture of the Klipper socket (master-server side),
   never by calling them.
9. Byte order of `SET_BOX_MODE` data (mode then mask, or mask then mode).
10. Meaning of EXTRUDE_PROCESS stage numbers 0, 4, 5, 6, 7 and the arg byte (`03` on stage 7), and of
    the 4 trailing `GET_BOX_STATE` bytes.
11. Motor parameter name to ID table used by `MOTOR_SYS_PARAM ID=` and by the ready-time upload.
12. Data layout of motor `get`, `version`, `dev_uuid`, `err_detail_data`, `cut_detail_data`, `pos/spd_data_sample` replies.
13. How `MOTOR_CHECK_CUT_POS` finds the cutter (X motor current via the stall pin per the help text) and
    how `cut_pos_offset` applies.
14. Who raises fault code 528 "cfs empty print" (error 500): box or master-server.
15. Defaults of the prtouch_v3 options not set in the K2 config.
16. The units and filters behind `pres_tri_hold`, `pres_cfg_regs` (comment: 60 = 1280/128, 44 = 640/128,
    56 = 1280/64, which reads like ADC rate and gain register settings) and the temperature compensation
    coefficients.
17. What the filament rack talks to on the RS-485 bus (RFID reader address).
18. A full layout of the shared arrays between `toolhead.py`, `bed_mesh.py`, `extruder.py` and `mymovie`.
19. (user) Whether the owner wants the CFS-Pro and drying paths specified further. This printer has a
    standard CFS with no heater.

Answered by this pass (was open in earlier notes): the CFS-side command to set a slot's material and
colour is `BOX_MODIFY_TN_DATA ADDR=<n> NUM=<slot> PART=material_type DATA=<code>` and
`PART=color_value DATA=<0rrggbb>` [O master-server strings]. It was never sent during the logged period.

---

## 16. Evidence log

All on 2026-10-15 unless noted. Nothing was written on the printer except throwaway files in `/tmp`
(an introspection script, strace output and grep results), all deleted afterwards. No G-code was sent,
Klipper was not restarted, no service was touched.

| Method | What |
|---|---|
| `ssh` read-only | `ls`, `cat` and `grep` of `/usr/share/klipper/klippy/extras/*.py`, `chelper/*.h`, `chelper/__init__.py`, core `.py` files that call these modules |
| `ssh` read-only | config files under `/mnt/UDISK/printer_data/config` |
| `ssh` read-only | `klippy.log` and `klippy.log.2026-10-10`..`-14` (grep, sed windows, pattern counts) |
| `ssh` read-only | `/tmp/mcu_update.log`, `/mnt/UDISK/creality/userdata/box/*.json`, `fault_code/fault_code_info.json` |
| `ssh` read-only | `master-server.log` and `.1.gz`..`.3.gz` ("send klipper cmd" lines), `strings /usr/bin/master-server` |
| `curl` Moonraker | `GET /printer/gcode/help`, `GET /printer/objects/list`, `GET /printer/objects/query?box`, `motor_control`, `filament_rack`, `load_ai`, `prtouch_v3`, `probe`, `axis_twist_compensation`, `extruder`, `mcu`, `mcu nozzle_mcu` |
| Python introspection on the printer | `/usr/share/klippy-env/bin/python3 -B` in a separate process, `sys.path` set to the klippy dir, one module per process: `serial_485_wrapper`, `filament_rack_wrapper`, `motor_control_wrapper`, `box_wrapper`, `prtouch_v3_wrapper`, `mymodule.mymovie`. `dir()`, class and method names, `inspect.signature`, module constants. Run under `strace -e openat,socket,connect`: only `/dev/null` opened. |
| `strings` on the Mac | snapshot of the six wrapper `.so` files and `mymovie.so` (names, format strings, key messages). Not executed. |
| GitHub API and raw | tree of `CrealityOfficial/K2_Series_Klipper`, `src/gd32/usart_transparent.c`, `src/prtouch_v3_compile.c`, `config/F021_CR0CN200400C10/box.cfg` and `printer.cfg` |
| CRC check | computed CRC-8/0x07 on observed frames (3.2) |
| [O notes 2026-09-2x] | session notes 2026-09-23 and 2026-09-24 on the key798 restart failure and CFS reconnect timing |

Short log lines quoted in this document are evidence only. Serial numbers and unique IDs are redacted.

---

## 17. What a third-party slicer's G-code needs

Goal: mainline OrcaSlicer (or another FOSS slicer) slices, uploads through Moonraker and starts the job
with `POST /printer/print/start`, including multi-colour CFS jobs. This section says what the stock stack
expects. It holds for the stock modules today and is the contract a replacement must keep.

### 17.1 Two tool-change styles the firmware accepts

The header line `; multicolor_method = N` selects the style. `extras/metadata.py` reads it from the first
3000 lines (regex `; multicolor_method = (.*)`). When the line is missing, `model_info.multicolor_method`
is set to 0 [M `metadata.py`].

| | `multicolor_method = 0` (default) | `multicolor_method = 1` |
|---|---|---|
| Who does the change | The box module, on a plain `Tn` line | The slicer, with an `M8200` sequence (prepare, cut, unload, load, flush, end) |
| `Tn` lines in the file | executed. Each one runs the full CFS change (cut, unload old, load new, flush, wipe) | skipped by `virtual_sdcard` (`T ignore code`) [M `virtual_sdcard.py ignore_t_code`] |
| `M8200 P` .. `M8200 O` block | executed if present | executed. Skipped entirely when the CFS is disabled (`Tn_data["enable"] == 0`), so the same file prints from the external rack [M] |
| Seen from Creality Print | Creality Print 7.0, 7.2.1 and 7.3.0 jobs on this printer: `multicolor_method = 0`, no `M8200` at all, bare `T0`..`T3` lines [F gcodes] | the profile's `change_filament_gcode` has an `{if multicolor_method}` branch with M8200 [F gcode footer] |

Recommendation for a FOSS slicer profile: use style 0. Emit `; multicolor_method = 0` (or nothing), and
put only `T[next_extruder]` in the change-filament G-code. The box then cuts, unloads, loads, flushes and
wipes by itself, which is what Creality Print 7.x does on this printer (inferred from the files above and
the observed load in 6, "Observed first load"). Do not emit Orca's wipe tower or ramming for these jobs
unless tested. The flush goes to the chute at the back.

Evidence that a bare `T0` drives the CFS [O 2026-10-10]: the file `sight housing_PLA_1h26m26s.gcode`
(Creality Print, single colour, `T0` after `START_PRINT`) loaded slot T1D with EXTRUDE_PROCESS, flushed
160 mm (`length: [90, 70]`) and called `LOAD_AI_DETECT_WASTE` before printing.

### 17.2 Tool number to CFS slot

1. Tool `Tn` maps to a logical slot name `T{n//4 + 1}{A,B,C,D}[n % 4]`: T0 = T1A, T1 = T1B, T3 = T1D,
   T4 = T2A (inferred: the same formula is written out in the stock `M8200` macro for `M8200 L I<n>`
   [F box.cfg], and the box class builds `Tn` handlers with `generate_Tn_func` and `generate_Tnn_func` [I]).
2. The logical name goes through the `box.map` table to a physical slot. `map` is identity after boot
   [O status] and the touchscreen rewrites it before each job it starts:
   `BOX_MODIFY_TN T1A=T1D` on 2026-10-10 (that job's T0 then loaded T1D), `BOX_MODIFY_TN T1A=T1C` on
   2026-10-15 [O master-server.log, klippy.log].
3. The map does not stay. On 2026-10-15 21:00, after both jobs, `map` read identity again [O status].
   So it is reset at print end or by the end-of-print box commands (inferred, Q20).

Consequences for a Moonraker-started job [O notes 2026-09-24, O 2026-10-15]:
- Nothing sets `map`, so T0 feeds T1A, T1 feeds T1B, and so on. The slicer's filament list must be in
  slot order, or the user must send `BOX_MODIFY_TN T1A=T1C` (one pair per command, as master-server does)
  before starting the job.
- `BOX_ENABLE_CFS_PRINT ENABLE=1` is sent by master-server before every screen-started job [O]. Its state
  lives in `box.enable` and `tn_data.json` and stays set (enable was 1 on the status read). A Moonraker
  client should check `box.enable == 1` and send the command if not (Q21: whether it persists across boots).
- master-server also calls endpoint `filament_conflict_check` with `{"printing_method":"cfs"}` before a
  screen job [O]. Moonraker jobs skip it. Our `MATERIAL_CHECK` macro fills that gap (17.4).

### 17.3 What the stock start and end macros expect

`START_PRINT` [F gcode_macro.cfg]:
- Parameters: `EXTRUDER_TEMP` and `BED_TEMP`. Both are effectively required: the macro has defaults
  (220, 60) for its own variables but also writes `M140 S{params.BED_TEMP}` and
  `M104 S{params.EXTRUDER_TEMP}` raw, which fail without them.
- Runs `BOX_START_PRINT` first.
- Variable `prepare`: master-server runs its own preparation then sends `PRINT_PREPARED`, which sets
  `prepare=1`, and `START_PRINT` then skips homing and cleaning (`PRINT_PREPARE_CLEAR` resets it).
  A Moonraker job has `prepare=0`, so `START_PRINT` does it all: fan off, heat bed, nozzle to 140,
  `G28`, `NOZZLE_CLEAR` (wipe on the bed edge with prtouch), wait temps, `BOX_NOZZLE_CLEAN`,
  `NEXT_HOMEZ_NACCU`, `G28 Z` (accurate Z home).
- Then heats to the print temps at `BOX_GO_TO_EXTRUDE_POS`, `BOX_NOZZLE_CLEAN`, resets E and turns on
  the extruder, board and chamber fans.
- It does NOT run a bed mesh. The screen flow runs `BED_MESH_CALIBRATE GCODE_FILE='<job>.gcode'`
  (regional mesh over the job's area) and `CXSAVE_CONFIG` before `PRINT_PREPARED` [O master-server
  2026-10-15 18:17]. A Moonraker job uses the saved `default` mesh unless the slicer start G-code calls
  `BED_MESH_CALIBRATE` itself (with or without `GCODE_FILE=`).

Full screen-started sequence on 2026-10-15 for reference [O master-server.log]: `BOX_MODIFY_TN T1A=T1C`,
`BOX_ENABLE_CFS_PRINT ENABLE=1`, endpoint `filament_conflict_check`, `SET_PIN PIN=LED VALUE=1`,
`WAIT_TEMP_END`, `M220 S100 SAVE1`, `M221 S100 SAVE1`, endpoint `pause_resume/cancel_continue_print`,
`M106 S0`, `G28 X Y`, `ZDOWN`, `SET_POSITION Z=270`, `BOX_MOVE_TO_SAFE_POS`, `SAFE_MOVE_Z STA=1 DIS=-250
SPD=6 RDO=2`, `SET_POSITION Z=20`, endpoint `platform_board_state_get`, `SET_CHAMBER_FAN`, `M104 S140`,
`M140 S75`, `PRINT_TEMP_SET EXTRUDER_TEMP=250 BED_TEMP=75`, `G28 Z`, `NOZZLE_CLEAR`, `PRINT_TEMP_SET ...`,
`NEXT_HOMEZ_NACCU`, `G28 Z`, `BED_MESH_CALIBRATE GCODE_FILE=...`, `CXSAVE_CONFIG`,
`SET_PRESSURE_ADVANCE ADVANCE=0.070`, `M221 S100`, `SET_PRESSURE_ADVANCE SMOOTH_TIME=0.04`,
`PRINT_PREPARED`, `SDCARD_PRINT_FILE FILENAME=...`. About 12 min from tap to first line.

`END_PRINT` takes no parameters [F]. It runs `RESTORE_LIMITS`, `END_PRINT_Z_SAFE`, `BOX_END`,
`BOX_END_PRINT`, `Qmode_exit`, `EXCLUDE_OBJECT_RESET`, `PRINT_PREPARE_CLEAR`, heaters off, park
(`END_PRINT_POINT`), fans and motors off.

Start G-code in the Creality Print profile on this printer (the user's copy adds the first two custom
lines) [F gcode footer `machine_start_gcode`]:

```
MATERIAL_CHECK CANCEL=1        ; user's material guard, not stock
M140 S0 / M104 S0 / M190 S[bed] / G4 P300000   ; user's plate soak, not stock
START_PRINT EXTRUDER_TEMP=[nozzle_temperature_initial_layer] BED_TEMP=[bed_temperature_initial_layer_single]
T[initial_no_support_extruder]
M104 S[nozzle_temperature_initial_layer]
... purge line at Y=-1
```

End G-code: `END_PRINT` (plus a lift for by-object jobs). Before `START_PRINT` the file has
`M141 S<chamber>` from the chamber temperature setting [F gcode]. The `Tn` right after `START_PRINT` is
what loads the first filament.

A minimal FOSS profile therefore needs: `START_PRINT EXTRUDER_TEMP=.. BED_TEMP=..`, then `T[initial_tool]`,
then its own purge line. Change-filament G-code: `T[next_extruder]`. End: `END_PRINT`. Optional:
`BED_MESH_CALIBRATE` after `START_PRINT` and before `Tn`, and `EXCLUDE_OBJECT_DEFINE` lines (supported).

### 17.4 Header and footer metadata the firmware reads

`virtual_sdcard` runs `extras/metadata.py` on the file at print start and keeps the result as
`gcode_metadata` [M]. Slicer detection by header text: OrcaSlicer, PrusaSlicer, SuperSlicer, BambuStudio
and others use the Prusa parser, Creality Print uses its own [M `metadata.py`].

| Key read | From (Orca/Prusa parser) | Used by |
|---|---|---|
| `multicolor_method` | `; multicolor_method = N` in the first 3000 lines | tool-change style (17.1), power-loss resume (`gcode_move.py`, `virtual_sdcard.getXYZET` finds the last `Tn` or `M8200 L I<n>`) [M] |
| `filament_type` | `; filament_type = PLA;PETG` in the footer | `model_info.MaterialType`. Our `MATERIAL_CHECK` reads `virtual_sdcard.cur_print_data.metadata.filament_type` [F material_guard.cfg] |
| `filament_name` | `; filament_settings_id = ...` | `model_info.MaterialName` |
| `flush_para` | `; flush_multiplier = ` and `; flush_volumes_matrix = ` in the footer | box flush lengths (`get_flush_length_from_gcode`), `SHOW_GCODE_FLUSH` [M][I] |
| `MINX`..`MAXZ` | `; MINX = ..` style lines | `model_info` (bounds, regional mesh) |
| layer markers | `;LAYER_CHANGE`, `;AFTER_LAYER_CHANGE`, `; layer #`, `;LAYER:` | layer count, power-loss info, first-layer pause [M `virtual_sdcard.py LAYER_KEYS`] |
| `first_layer_temperature`, `first_layer_bed_temperature`, `nozzle_diameter`, `estimated printing time`, `total layers count` | footer | history and UI |

OrcaSlicer writes all of the footer keys above in its config block (`; flush_volumes_matrix`,
`; flush_multiplier`, `; filament_type`) (inferred from the shared Prusa-family format, Q22 to confirm
with a real Orca file). Creality Print 7.3 writes the same names [F gcode footer].

Flush length when the box does the change: the box first looks at `flush_para` from the file
(`get_flush_length_from_gcode(last_tnn, current_tnn)`), else its colour-pair formula
(`filament_change.o get_flushing_volume`) and the material table [I][M chelper header]. The observed
first load used 160 mm [O]. Q23: which source wins when both exist.

### 17.5 Things that will bite a FOSS slicer

- Missing `BED_TEMP` or `EXTRUDER_TEMP` on `START_PRINT` aborts the start (17.3).
- A Moonraker job inherits whatever `map` is in place. After a screen job it is identity again (17.2),
  but during or right after a screen job it may not be.
- `T4` and above address unit 2+. With one CFS, a slicer with more than 4 filaments will ask for a slot
  that is not there (box raises a slot or timeout error, inferred).
- The external rack path: if the CFS is disabled, `Tn` lines go to the box anyway in style 0 (the skip
  rule only covers `M8200 P..O`). Single-colour rack jobs should not emit `Tn` (inferred from
  `virtual_sdcard.py`, Q24).
- No `RESPOND` and no `M117` on this firmware [O notes 2026-09-24]. Use `action_respond_info` in macros.

---

## 18. Bugs to fix, not copy

1. Ready-time E servo timeout takes Klipper to shutdown (key798 then an exception in the ready handler)
   [O notes 2026-09-23, 2026-09-24]. Correct: keep running, mark `motor_ready` false, retry in background (7.7).
2. Continuous log spam: every bus transaction logs at INFO/WARNING/ERROR (`buf_len = 0x0` as ERROR,
   `Serial_485: got ...` as WARNING), about 110 MB of `klippy.log` per day [O file sizes]. Correct: log
   errors only, keep a debug switch.
3. auto_addr broadcasts `GET_SLAVE_INFO` every 1 to 2 s forever and times out each time when fewer than
   4 CFS units exist [O][M]. Correct: back off once the table is stable.
4. Status values with mixed types (numbers as strings, `-1` as int or string, the string `"None"`) [O].
   A replacement must keep them for compatibility (6), but should also offer typed fields under new names.
5. `START_PRINT` uses `params.BED_TEMP` and `params.EXTRUDER_TEMP` without defaults in some lines [F].
   Macro, not module, but worth fixing in a shipped config.
6. `load_ai.py` contains an HTTP upload to a fixed private address [M]. Drop it.

## 19. Test plan

Run each step on the stock modules first as the baseline, then on the replacement. Read-only steps
can run on a live printer. Steps that move hardware need the owner present.

1. Load: Klipper reaches ready with no new warnings. `objects/list` contains `box`, `motor_control`,
   `prtouch_v3`, `axis_twist_compensation`, `probe`, `filament_rack`, `load_ai`. `gcode/help` lists the
   same commands with the same help texts.
2. Status diff: snapshot `objects/query` for each object every 5 s for 10 min. Field names and value
   types must match the stock snapshot exactly.
3. Bus passive compare: with a second RS-485 adapter in listen mode on the bus, record 10 min of idle
   traffic from both stacks. Same function codes, same rates within 20 %, zero CRC errors.
4. CFS read path: `BOX_INFO_REFRESH ADDR=1 NUM=15` and compare `T1` fields and `tn_data.json`.
5. Slot write: `BOX_MODIFY_TN_DATA ADDR=1 NUM=B PART=material_type DATA=<code>` changes `same_material`
   and survives a power cycle.
6. Homing: `G28` ten times. Stall mode 1 before and 2 after on X and Y, protection query clean, Z within
   the stock repeatability (`[G28_RE_CHECK]` spread).
7. Probe: `PROBE_ACCURACY` and a 5x5 `BED_MESH_CALIBRATE`, compared with stock values on the same plate.
8. Tool change: single-colour Moonraker job with `T0`, then a two-colour job (17.3 minimal profile).
   Log EXTRUDE_PROCESS and RETRUDE_PROCESS sequences and compare with 6.
9. Errors: pull filament from a slot during a load. Expect key839 with `[1, "D"]` style values and a
   resumable pause. Unplug the CFS bus: expect key831 and `state: disconnect`, no Klipper shutdown.
10. Ready with a slow E servo (power the toolhead late, owner only): Klipper must stay up (18.1).

Additional open questions from this section:

20. When and by what `box.map` returns to identity (print end, `BOX_END_PRINT`, or a timer).
21. Whether `BOX_ENABLE_CFS_PRINT` state persists across a power cycle (`tn_data.json` `enable` suggests yes).
22. Confirm with a real OrcaSlicer K2 file that `flush_volumes_matrix`, `flush_multiplier` and
    `filament_type` are parsed, and which slicer class `metadata.py` picks.
23. Flush length precedence between the file's `flush_para` and the box's own formula.
24. Behaviour of `Tn` lines when the CFS is disabled and the job prints from the rack.
