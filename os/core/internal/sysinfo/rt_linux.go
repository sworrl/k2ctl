package sysinfo

import (
	"syscall"
	"unsafe"
)

// realtime puts the calling OS thread on SCHED_FIFO for the length of a tune, so the
// bit-banged square wave is not pre-empted by Klipper, Moonraker or the camera. Returns
// the function that puts it back. Needs root, which k2core has on the printer; without it
// the call fails quietly and the tune just plays at normal priority.
func realtime() func() {
	type schedParam struct{ prio int32 }
	fifo := schedParam{prio: 40}
	_, _, e := syscall.Syscall(syscall.SYS_SCHED_SETSCHEDULER, 0, 1 /* SCHED_FIFO */, uintptr(unsafe.Pointer(&fifo)))
	if e != 0 {
		return func() {}
	}
	return func() {
		normal := schedParam{}
		syscall.Syscall(syscall.SYS_SCHED_SETSCHEDULER, 0, 0 /* SCHED_OTHER */, uintptr(unsafe.Pointer(&normal)))
	}
}
