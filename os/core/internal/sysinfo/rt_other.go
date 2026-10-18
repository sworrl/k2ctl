//go:build !linux

package sysinfo

// realtime is a no-op off Linux (tests on the desktop).
func realtime() func() { return func() {} }
