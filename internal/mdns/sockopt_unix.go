//go:build linux || darwin || freebsd || netbsd || openbsd

package mdns

import "syscall"

func setSocketReuse(network, address string, c syscall.RawConn) error {
	var sockErr error
	err := c.Control(func(fd uintptr) {
		_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
		// SO_REUSEPORT (15 on Linux/ARM/x86_64; safe best-effort ignore if unsupported)
		const soReusePort = 15
		_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort, 1)
	})
	if err != nil {
		return err
	}
	return sockErr
}
