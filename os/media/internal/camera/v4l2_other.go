//go:build !linux

package camera

import (
	"errors"
	"time"
)

var errNoV4L2 = errors.New("V4L2 capture needs Linux; use -source file:<path.h264> to test elsewhere")

type v4l2Device struct{}

func probeDevice(string) (DeviceInfo, error)                { return DeviceInfo{}, errNoV4L2 }
func openDevice(string, int, int, int) (*v4l2Device, error) { return nil, errNoV4L2 }
func (d *v4l2Device) Read(time.Duration) ([]byte, error)    { return nil, errNoV4L2 }
func (d *v4l2Device) Info() DeviceInfo                      { return DeviceInfo{} }
func (d *v4l2Device) Close() error                          { return nil }
func v4l2Supported() bool                                   { return false }

var errStall = errors.New("no frame from camera")
