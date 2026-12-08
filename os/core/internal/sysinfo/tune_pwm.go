package sysinfo

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/sworrl/k2ctl/os/core/internal/config"
)

// The buzzer pin PF4 is also the SoC's pwm6 output (sun20i pinctrl function 5), and the
// printer's device tree already wires pwm6 to it: enabling pwm6 muxes the pin to the PWM
// block, disabling it muxes it back. The one thing in the way is Creality's beep.sh, which
// keeps the pin exported as GPIO 164 and so holds the pinctrl claim ("pin PF4 already
// requested by pio:164"). So a tune played this way unexports the GPIO, plays every note as
// a hardware square wave with the exact period and no CPU in the loop, and puts the GPIO
// back (exported, output, low) when it is done. tools/k2tone is the standalone proof.
//
// Volume is the duty cycle: 50 % is the loudest square wave, smaller is quieter.

var (
	// PWMChip is the sysfs PWM controller; PWMChannel the channel on the buzzer pin.
	PWMChip    = "/sys/class/pwm/pwmchip0"
	PWMChannel = "6"
	// GPIOClass is the sysfs GPIO root; GPIONum the buzzer's GPIO number there.
	GPIOClass = "/sys/class/gpio"
	GPIONum   = "164"
)

var errNoPWM = errors.New("no hardware pwm on the buzzer pin")

func sysWrite(path, v string) error {
	return os.WriteFile(path, []byte(v), 0)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// tunePWM plays notes through the hardware PWM. errNoPWM means the fallback should play.
func tunePWM(cfg config.SoundConfig, notes []Note) error {
	if !exists(PWMChip) {
		return errNoPWM
	}
	vol := cfg.TuneVolume
	if vol <= 0 || vol > 50 {
		vol = 50
	}
	gpioDir := filepath.Join(GPIOClass, "gpio"+GPIONum)
	pwmDir := filepath.Join(PWMChip, "pwm"+PWMChannel)
	if exists(gpioDir) {
		if err := sysWrite(filepath.Join(GPIOClass, "unexport"), GPIONum); err != nil {
			return fmt.Errorf("%w: unexport gpio%s: %v", errNoPWM, GPIONum, err)
		}
	}
	// The pin goes back to beep.sh's state whatever happens: exported, output, low.
	defer func() {
		sysWrite(filepath.Join(pwmDir, "enable"), "0")
		sysWrite(filepath.Join(GPIOClass, "export"), GPIONum) // EBUSY when still exported: fine
		sysWrite(filepath.Join(gpioDir, "direction"), "out")
		sysWrite(filepath.Join(gpioDir, "value"), "0")
	}()
	if !exists(pwmDir) {
		if err := sysWrite(filepath.Join(PWMChip, "export"), PWMChannel); err != nil {
			return fmt.Errorf("%w: export pwm%s: %v", errNoPWM, PWMChannel, err)
		}
	}
	enable := filepath.Join(pwmDir, "enable")
	period := filepath.Join(pwmDir, "period")
	duty := filepath.Join(pwmDir, "duty_cycle")
	sysWrite(enable, "0")
	sysWrite(filepath.Join(pwmDir, "polarity"), "normal") // may be refused while idle; harmless
	for i, n := range notes {
		end := time.Now().Add(time.Duration(n.Ms) * time.Millisecond)
		if n.Hz <= 0 {
			time.Sleep(time.Until(end))
			continue
		}
		p := int64(1e9/n.Hz + 0.5)
		// duty to 0 first so a shorter period is never rejected for duty > period;
		// on a freshly exported channel period is 0 and writing duty_cycle returns EINVAL.
		_ = sysWrite(duty, "0")
		if err := sysWrite(period, strconv.FormatInt(p, 10)); err != nil {
			return fmt.Errorf("pwm period %d ns: %w", p, err)
		}
		if err := sysWrite(duty, strconv.FormatInt(p*int64(vol)/100, 10)); err != nil {
			return fmt.Errorf("pwm duty: %w", err)
		}
		if err := sysWrite(enable, "1"); err != nil {
			if i == 0 {
				return fmt.Errorf("%w: enable: %v", errNoPWM, err)
			}
			return fmt.Errorf("pwm enable: %w", err)
		}
		// a hair of silence between notes so repeated notes are heard as two
		time.Sleep(time.Until(end.Add(-12 * time.Millisecond)))
		sysWrite(enable, "0")
		time.Sleep(time.Until(end))
	}
	return nil
}
