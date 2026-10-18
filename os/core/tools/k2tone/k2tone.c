// k2tone: play clean notes on the Creality K2's buzzer with the SoC's hardware PWM.
//
// The buzzer sits on PF4 (GPIO 164) of the sun8iw20 (T113-S3) SoC. The stock beep.sh and
// k2core drive it as a sysfs GPIO; a bit-banged square wave from user space wobbles. PF4 is
// also the PWM6 output (pin function 5), and the printer's device tree already describes
// that: the pwm6 device has an "active" pinctrl state (PF4 = pwm6) and a "sleep" state
// (PF4 = gpio_in, pull-down). Enabling pwm6 makes the kernel's pinctrl driver apply the
// active state, so no register is touched from here. The only obstacle is that the sysfs
// GPIO export owns PF4 and pinctrl refuses to hand it to pwm6 ("pin PF4 already requested
// by pio:164"), so the sequence is:
//
//   1. unexport gpio164 (remember that it was exported),
//   2. export pwm6 if needed, polarity normal,
//   3. per note: duty 0, period, duty, enable 1, wait, enable 0,
//   4. re-export gpio164 and write "out" to its direction, which muxes PF4 back to GPIO
//      output and drives it low, exactly the state beep.sh leaves it in.
//
// Step 4 also runs from a signal handler (Ctrl-C, SIGTERM, a crash), with nothing but
// open/write/close, so the pin is never left on PWM or floating.
//
// This kernel has no /dev/mem (CONFIG_DEVMEM unset), and it needs none for this.
//
// Build (static, from a Mac with zig):
//   zig cc -target arm-linux-musleabihf -mcpu=cortex_a7 -static -Os -o k2tone k2tone.c -lm
//
// Usage:
//   k2tone [--vol N] [--gap MS] [--shift SEMITONES] NOTE:MS ...
//   k2tone [--vol N] --sweep LO HI [--secs S]
//
// Notes use k2core's notation: C D E F G A B with # or b, octave 0..8, R for a rest,
// then the length in ms (A4 = 440 Hz). --vol is the duty cycle in percent (1..50, 50 is
// a square wave and the loudest); --gap is the silence between notes (default 12 ms);
// --shift transposes by semitones (k2core shifts tunes into the piezo's 1.8..4.8 kHz band;
// try --shift 12 or 24). --sweep glides from LO to HI Hz over --secs seconds (default 6),
// logging the frequency every 250 ms so the resonance can be found by ear.

#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <math.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <time.h>
#include <unistd.h>

#define GPIO_N "164"
#define GPIO_DIR "/sys/class/gpio/gpio" GPIO_N
#define GPIO_EXPORT "/sys/class/gpio/export"
#define GPIO_UNEXPORT "/sys/class/gpio/unexport"
#define PWM_N "6"
#define PWM_CHIP "/sys/class/pwm/pwmchip0"
#define PWM_DIR PWM_CHIP "/pwm" PWM_N
#define PIN_DBG "/sys/kernel/debug/sunxi_pinctrl"
#define PIN_NAME "PF4"

static volatile sig_atomic_t stop_sig;
static volatile sig_atomic_t had_gpio; // gpio164 was exported when we started

// wr writes a string to a sysfs file. Async-signal-safe (open/write/close only).
static int wr(const char *path, const char *s)
{
	int fd = open(path, O_WRONLY | O_CLOEXEC);
	if (fd < 0)
		return -1;
	ssize_t n = write(fd, s, strlen(s));
	int e = errno;
	close(fd);
	errno = e;
	return n < 0 ? -1 : 0;
}

// restore puts the buzzer back the way beep.sh and k2core expect it: PWM off, PF4 a GPIO
// output driven low. Safe to call more than once and from a signal handler.
static void restore(void)
{
	wr(PWM_DIR "/enable", "0");
	if (had_gpio) {
		wr(GPIO_EXPORT, GPIO_N); // EBUSY if already exported: fine
		wr(GPIO_DIR "/direction", "out"); // re-muxes PF4 to GPIO out, low
		wr(GPIO_DIR "/value", "0");
	}
}

static void on_stop(int sig)
{
	(void)sig;
	stop_sig = 1; // the main loop's nanosleep returns EINTR and it restores
}

static void on_fatal(int sig)
{
	restore();
	signal(sig, SIG_DFL);
	raise(sig);
}

static void die(const char *what)
{
	int e = errno;
	restore();
	fprintf(stderr, "k2tone: %s: %s\n", what, strerror(e));
	exit(1);
}

static void stamp(void)
{
	struct timeval tv;
	struct tm tm;
	char buf[32];
	gettimeofday(&tv, NULL);
	localtime_r(&tv.tv_sec, &tm);
	strftime(buf, sizeof buf, "%H:%M:%S", &tm);
	printf("%s.%03ld ", buf, (long)tv.tv_usec / 1000);
}

// wait_ms sleeps, returning early (nonzero) if a stop signal arrived.
static int wait_ms(double ms)
{
	struct timespec ts;
	ts.tv_sec = (time_t)(ms / 1000);
	ts.tv_nsec = (long)((ms - ts.tv_sec * 1000.0) * 1e6);
	while (nanosleep(&ts, &ts) != 0 && errno == EINTR) {
		if (stop_sig)
			return 1;
	}
	return stop_sig;
}

static int set_hz(double hz, int vol)
{
	char p[32], d[32];
	long period = lround(1e9 / hz);
	long duty = period * vol / 100;
	snprintf(p, sizeof p, "%ld", period);
	snprintf(d, sizeof d, "%ld", duty);
	// duty first to 0 so a shorter period is never rejected for duty > period
	if (wr(PWM_DIR "/duty_cycle", "0") || wr(PWM_DIR "/period", p) || wr(PWM_DIR "/duty_cycle", d))
		return -1;
	return 0;
}

struct note {
	double hz; // 0 = rest
	int ms;
	char name[8];
};

static const int semis[] = {9, 11, 0, 2, 4, 5, 7}; // A B C D E F G

// parse_note reads NAME:MS in k2core's notation.
static int parse_note(const char *tok, struct note *n)
{
	const char *colon = strchr(tok, ':');
	if (!colon || colon == tok)
		return -1;
	char *end;
	long ms = strtol(colon + 1, &end, 10);
	if (*end || ms < 10 || ms > 4000)
		return -1;
	n->ms = (int)ms;
	n->hz = 0;
	size_t len = (size_t)(colon - tok);
	if (len >= sizeof n->name)
		return -1;
	memcpy(n->name, tok, len);
	n->name[len] = 0;
	char c = tok[0] & ~0x20; // upper-case
	if (c == 'R')
		return len == 1 ? 0 : -1;
	if (c < 'A' || c > 'G')
		return -1;
	int semi = semis[c - 'A'];
	const char *rest = tok + 1;
	if (*rest == '#') {
		semi++;
		rest++;
	} else if ((*rest == 'b' || *rest == 'B') && rest + 1 < colon) {
		semi--;
		rest++;
	}
	if (rest + 1 != colon || *rest < '0' || *rest > '8')
		return -1;
	int midi = (*rest - '0' + 1) * 12 + semi;
	n->hz = 440.0 * pow(2, (midi - 69) / 12.0);
	return 0;
}

static void usage(void)
{
	fprintf(stderr,
		"usage: k2tone [--vol 1..50] [--gap MS] [--shift SEMITONES] NOTE:MS ...\n"
		"       k2tone [--vol 1..50] --sweep LO_HZ HI_HZ [--secs S]\n"
		"notes: C D E F G A B with # or b, octave 0..8, R for rest; e.g. C5:300 R:60 Eb5:150\n");
	exit(2);
}

int main(int argc, char **argv)
{
	int vol = 50, gap = 12, shift = 0;
	double sweep_lo = 0, sweep_hi = 0, secs = 6;
	struct note notes[256];
	int nnotes = 0;

	for (int i = 1; i < argc; i++) {
		if (!strcmp(argv[i], "--vol") && i + 1 < argc) {
			vol = atoi(argv[++i]);
			if (vol < 1 || vol > 50)
				usage();
		} else if (!strcmp(argv[i], "--gap") && i + 1 < argc) {
			gap = atoi(argv[++i]);
			if (gap < 0 || gap > 1000)
				usage();
		} else if (!strcmp(argv[i], "--shift") && i + 1 < argc) {
			shift = atoi(argv[++i]);
			if (shift < -48 || shift > 48)
				usage();
		} else if (!strcmp(argv[i], "--sweep") && i + 2 < argc) {
			sweep_lo = atof(argv[++i]);
			sweep_hi = atof(argv[++i]);
			if (sweep_lo < 20 || sweep_hi > 20000 || sweep_hi <= sweep_lo)
				usage();
		} else if (!strcmp(argv[i], "--secs") && i + 1 < argc) {
			secs = atof(argv[++i]);
			if (secs < 0.5 || secs > 60)
				usage();
		} else if (argv[i][0] == '-' && argv[i][1] == '-') {
			usage();
		} else {
			if (nnotes == 256 || parse_note(argv[i], &notes[nnotes])) {
				fprintf(stderr, "k2tone: bad note %s\n", argv[i]);
				usage();
			}
			nnotes++;
		}
	}
	if (!nnotes && !sweep_lo)
		usage();
	if (nnotes && sweep_lo)
		usage();

	struct stat st;
	if (stat(PWM_CHIP, &st))
		die(PWM_CHIP);

	// Hand PF4 from the sysfs GPIO to the pwm6 device. The restore paths from here on.
	had_gpio = stat(GPIO_DIR, &st) == 0;
	struct sigaction sa = {0};
	sa.sa_handler = on_stop; // no SA_RESTART: nanosleep must return EINTR
	sigaction(SIGINT, &sa, NULL);
	sigaction(SIGTERM, &sa, NULL);
	sigaction(SIGHUP, &sa, NULL);
	sa.sa_handler = on_fatal;
	sigaction(SIGSEGV, &sa, NULL);
	sigaction(SIGBUS, &sa, NULL);
	sigaction(SIGABRT, &sa, NULL);
	atexit(restore);

	if (had_gpio && wr(GPIO_UNEXPORT, GPIO_N))
		die("unexport gpio" GPIO_N);
	if (stat(PWM_DIR, &st) && wr(PWM_CHIP "/export", PWM_N))
		die("export pwm" PWM_N);
	wr(PWM_DIR "/enable", "0");
	wr(PWM_DIR "/polarity", "normal"); // so --vol is the high time; may be refused, harmless

	stamp();
	printf("k2tone start: gpio%s %s, pwm%s vol %d%% gap %d ms shift %d\n", GPIO_N,
	       had_gpio ? "was exported (will restore)" : "not exported", PWM_N, vol, gap, shift);

	if (sweep_lo) {
		const double step_ms = 15;
		int steps = (int)(secs * 1000 / step_ms);
		if (set_hz(sweep_lo, vol) || wr(PWM_DIR "/enable", "1"))
			die("pwm enable");
		stamp();
		printf("sweep %.0f -> %.0f Hz over %.1f s\n", sweep_lo, sweep_hi, secs);
		for (int i = 0; i <= steps && !stop_sig; i++) {
			double f = sweep_lo * pow(sweep_hi / sweep_lo, (double)i / steps);
			if (set_hz(f, vol))
				die("pwm period");
			if (i % (int)(250 / step_ms) == 0) {
				stamp();
				printf("  %.0f Hz\n", f);
				fflush(stdout);
			}
			if (wait_ms(step_ms))
				break;
		}
		wr(PWM_DIR "/enable", "0");
	} else {
		double k = pow(2, shift / 12.0);
		for (int i = 0; i < nnotes && !stop_sig; i++) {
			struct note *n = &notes[i];
			double hz = n->hz * k;
			stamp();
			if (hz <= 0) {
				printf("  %-4s rest %d ms\n", n->name, n->ms);
				fflush(stdout);
				if (wait_ms(n->ms))
					break;
				continue;
			}
			long period = lround(1e9 / hz);
			printf("  %-4s %7.1f Hz %4d ms  period %ld ns duty %ld ns\n", n->name, hz, n->ms,
			       period, period * vol / 100);
			fflush(stdout);
			if (set_hz(hz, vol) || wr(PWM_DIR "/enable", "1"))
				die("pwm enable");
			int on = n->ms > gap ? n->ms - gap : n->ms;
			int stopped = wait_ms(on);
			wr(PWM_DIR "/enable", "0");
			if (stopped || (n->ms > gap && wait_ms(gap)))
				break;
		}
	}

	restore();
	stamp();
	printf("%s\n", stop_sig ? "stopped by signal, pin restored" : "done, pin restored");

	// Show the pin's mux as the running kernel reports it (1 = GPIO output), when debugfs
	// is there. Purely informational.
	if (wr(PIN_DBG "/sunxi_pin", PIN_NAME) == 0) {
		FILE *f = fopen(PIN_DBG "/sunxi_pin_configure", "r");
		char line[128];
		if (f) {
			if (fgets(line, sizeof line, f))
				printf("  %s", line);
			fclose(f);
		}
	}
	return stop_sig ? 130 : 0;
}
