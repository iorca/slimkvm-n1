//go:build linux

package hid

import (
	"os"
	"syscall"
)

func openHIDDevice(device string) (*os.File, error) {
	return os.OpenFile(device, os.O_WRONLY|syscall.O_NONBLOCK, 0)
}
