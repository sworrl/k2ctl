//go:build !linux

package screen

import "time"

func cpuTime(int) (time.Duration, bool) { return 0, false }
func lowPriority(int)                   {}
