# k2tone

Plays musical notes on the Creality K2's buzzer with the SoC's hardware PWM (PWM6 on
PF4 / GPIO 164) instead of bit-banging the GPIO. A prototype for k2core's tune player.

## How the pin gets to the PWM

- SoC: Allwinner sun8iw20 (T113-S3). PF4's pin functions, from the mainline
  `drivers/pinctrl/sunxi/pinctrl-sun20i-d1.c` (same silicon family): 0 gpio_in, 1 gpio_out,
  2 mmc0 D3, 3 uart0 RX, 4 i2c0 SDA, **5 pwm6**, 6 ir TX, 14 irq. The running kernel
  confirms it: `/sys/kernel/debug/sunxi_pinctrl/sunxi_pin_configure` reports
  `pin[PF4] funciton: 5` while pwm6 is enabled.
- The printer's device tree already wires it: `pwm6@2000c16` has pinctrl states
  `active` = `pwm6@0` (`pins = PF4, function = pwm6, bias-pull-up`) and `sleep` = `pwm6@1`
  (`gpio_in, bias-pull-down`). Enabling pwm6 through sysfs makes the pinctrl driver apply
  the active state; disabling applies sleep. No register is written by hand, and this
  kernel has no `/dev/mem` anyway (`CONFIG_DEVMEM` unset).
- The catch: while gpio164 is exported through sysfs, pinctrl refuses the hand-over
  (`pin PF4 already requested by pio:164; cannot claim for 2000c16.pwm6`) and
  `echo 1 > enable` fails with EINVAL. So k2tone unexports gpio164 first, plays, then
  re-exports it and writes `out` to its direction, which muxes PF4 back to GPIO output
  (function 1) driven low: the state beep.sh and k2core expect. That restore also runs on
  SIGINT/SIGTERM/SIGHUP and on a crash.

Register reference, for the record (not used): PIO base 0x02000000, port F = index 5,
0x30 per port, PF_CFG0 at 0x020000F0, PF4 in bits [19:16]. PWM controller at 0x02000c00.

## Build and install

    ./build.sh                       # needs zig (~/.local/opt/zig/zig)
    scp -O k2tone root@192.168.13.215:/mnt/UDISK/openk2/bin/
    ssh root@192.168.13.215 'ls -l /mnt/UDISK/openk2/bin/k2tone; md5sum /mnt/UDISK/openk2/bin/k2tone'

## Usage

    k2tone [--vol 1..50] [--gap MS] [--shift SEMITONES] NOTE:MS ...
    k2tone [--vol 1..50] --sweep LO_HZ HI_HZ [--secs S]

Notes are k2core's notation: `C D E F G A B` with `#` or `b`, octave 0..8, `R` for a
rest, `:` and the length in ms (10..4000). A4 = 440 Hz.

- `--vol N`: duty cycle in percent, 1..50. 50 is a square wave and the loudest; a piezo
  gets quieter as the pulse narrows.
- `--gap MS`: silence between notes so repeats are heard as two (default 12).
- `--shift N`: transpose by semitones. k2core moves tunes up into the piezo's loud band
  (1.8..4.8 kHz); `--shift 12` or `24` does the same by hand.
- `--sweep LO HI --secs S`: a logarithmic glide, frequency logged every 250 ms, to find
  the resonance by ear.

Examples:

    k2tone C5:300 D5:300 E5:300 F5:300 G5:300 A5:300 B5:300 C6:600
    k2tone --shift 12 F5:260 R:110 Ab5:260 F5:140 R:60 F5:140 Bb5:260 F5:260 Eb5:260 F5:260
    k2tone --sweep 500 5000 --secs 8
    k2tone --vol 10 A5:500

Every note is logged with a wall-clock timestamp so what was heard can be matched to
what was played. Afterwards `beep.sh 0.2` and k2core's GPIO player work as before.
