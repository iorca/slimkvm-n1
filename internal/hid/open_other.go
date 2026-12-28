//go:build !linux

package hid

import "os"

func openHIDDevice(device string) (*os.File, error) {
	return os.OpenFile(device, os.O_WRONLY, 0)
}
