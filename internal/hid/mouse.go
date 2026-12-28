package hid

import (
	"encoding/binary"
	"fmt"
	"os"
	"sync"
)

// Mouse 通过USB HID Gadget模拟鼠标
// 绝对模式报文（6字节）: [buttons, x_lo, x_hi, y_lo, y_hi, wheel]
// 相对模式报文（4字节）: [buttons, dx, dy, wheel]
type Mouse struct {
	mu       sync.Mutex
	fd       *os.File
	absolute bool
}

func NewMouse(device string, absolute bool) (*Mouse, error) {
	fd, err := openHIDDevice(device)
	if err != nil {
		return nil, fmt.Errorf("open mouse device %s: %w", device, err)
	}
	return &Mouse{fd: fd, absolute: absolute}, nil
}

// MoveAbsolute 绝对坐标移动，x/y范围0-32767
func (m *Mouse) MoveAbsolute(buttons byte, x, y int, wheel int8) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	report := make([]byte, 6)
	report[0] = buttons
	binary.LittleEndian.PutUint16(report[1:3], uint16(x))
	binary.LittleEndian.PutUint16(report[3:5], uint16(y))
	report[5] = byte(wheel)

	_, err := m.fd.Write(report)
	return err
}

// MoveRelative 相对坐标移动
func (m *Mouse) MoveRelative(buttons byte, dx, dy int, wheel int8) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	report := make([]byte, 4)
	report[0] = buttons
	report[1] = byte(int8(clamp(dx, -127, 127)))
	report[2] = byte(int8(clamp(dy, -127, 127)))
	report[3] = byte(wheel)

	_, err := m.fd.Write(report)
	return err
}

func (m *Mouse) IsAbsolute() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.absolute
}

func (m *Mouse) SetAbsolute(abs bool) {
	m.mu.Lock()
	m.absolute = abs
	m.mu.Unlock()
}

func (m *Mouse) Close() error {
	return m.fd.Close()
}

func clamp(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
