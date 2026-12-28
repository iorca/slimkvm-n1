package hid

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
)

// USB HID键盘报文格式（8字节）:
// [modifier, reserved, key1, key2, key3, key4, key5, key6]

type Keyboard struct {
	mu sync.Mutex
	fd *os.File
}

func NewKeyboard(device string) (*Keyboard, error) {
	fd, err := openHIDDevice(device)
	if err != nil {
		return nil, fmt.Errorf("open keyboard device %s: %w", device, err)
	}
	return &Keyboard{fd: fd}, nil
}

func (k *Keyboard) writeReport(report []byte) error {
	for attempt := 0; attempt < 25; attempt++ {
		_, err := k.fd.Write(report)
		if err == nil {
			return nil
		}
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		return err
	}
	return syscall.EAGAIN
}

// SendKey 发送按键，modifiers为修饰键位掩码，keys为USB HID scancode列表
func (k *Keyboard) SendKey(modifiers byte, keys []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	report := make([]byte, 8)
	report[0] = modifiers
	for i, key := range keys {
		if i >= 6 {
			break
		}
		report[2+i] = key
	}

	return k.writeReport(report)
}

// Release 释放所有按键
func (k *Keyboard) Release() error {
	return k.SendKey(0, nil)
}

// SendText 通过模拟键盘逐字符输入文本（用于剪贴板粘贴）
// 每次按下/释放之间保留 12ms 间隔，避免 O_NONBLOCK 触发 EAGAIN 或被控端丢键
func (k *Keyboard) SendText(text string) error {
	defer k.Release()

	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		// 合并 Windows CRLF 换行，避免敲两次回车
		if ch == '\r' && i+1 < len(runes) && runes[i+1] == '\n' {
			continue
		}
		scancode, mod, ok := charToHID(ch)
		if !ok {
			continue
		}
		if err := k.SendKey(mod, []byte{scancode}); err != nil {
			return err
		}
		time.Sleep(12 * time.Millisecond)
		if err := k.Release(); err != nil {
			return err
		}
		time.Sleep(12 * time.Millisecond)
	}
	return nil
}

func (k *Keyboard) Close() error {
	return k.fd.Close()
}

// charToHID 将字符转换为USB HID scancode和修饰键
func charToHID(ch rune) (scancode byte, modifier byte, ok bool) {
	if ch >= 'a' && ch <= 'z' {
		return byte(ch-'a') + 0x04, 0, true
	}
	if ch >= 'A' && ch <= 'Z' {
		return byte(ch-'A') + 0x04, 0x02, true // Left Shift
	}
	if ch >= '1' && ch <= '9' {
		return byte(ch-'1') + 0x1E, 0, true
	}
	if ch == '0' {
		return 0x27, 0, true
	}

	switch ch {
	case '\n', '\r':
		return 0x28, 0, true // Enter
	case '\t':
		return 0x2B, 0, true // Tab
	case ' ':
		return 0x2C, 0, true // Space
	case '-':
		return 0x2D, 0, true
	case '=':
		return 0x2E, 0, true
	case '[':
		return 0x2F, 0, true
	case ']':
		return 0x30, 0, true
	case '\\':
		return 0x31, 0, true
	case ';':
		return 0x33, 0, true
	case '\'':
		return 0x34, 0, true
	case '`':
		return 0x35, 0, true
	case ',':
		return 0x36, 0, true
	case '.':
		return 0x37, 0, true
	case '/':
		return 0x38, 0, true
	// Shift + 符号
	case '!':
		return 0x1E, 0x02, true
	case '@':
		return 0x1F, 0x02, true
	case '#':
		return 0x20, 0x02, true
	case '$':
		return 0x21, 0x02, true
	case '%':
		return 0x22, 0x02, true
	case '^':
		return 0x23, 0x02, true
	case '&':
		return 0x24, 0x02, true
	case '*':
		return 0x25, 0x02, true
	case '(':
		return 0x26, 0x02, true
	case ')':
		return 0x27, 0x02, true
	case '_':
		return 0x2D, 0x02, true
	case '+':
		return 0x2E, 0x02, true
	case '{':
		return 0x2F, 0x02, true
	case '}':
		return 0x30, 0x02, true
	case '|':
		return 0x31, 0x02, true
	case ':':
		return 0x33, 0x02, true
	case '"':
		return 0x34, 0x02, true
	case '~':
		return 0x35, 0x02, true
	case '<':
		return 0x36, 0x02, true
	case '>':
		return 0x37, 0x02, true
	case '?':
		return 0x38, 0x02, true
	}

	return 0, 0, false
}
