//go:build !linux

package video

import (
	"context"
	"fmt"
)

// Capturer 在非Linux平台上不可用，返回错误以触发DummySource
type Capturer struct {
	width  int
	height int
	fps    int
}

func NewCapturer(device string, width, height, fps int) (*Capturer, error) {
	return nil, fmt.Errorf("V4L2 capture not supported on this platform")
}

func (c *Capturer) Start(ctx context.Context) error {
	return fmt.Errorf("not supported")
}

func (c *Capturer) FrameChan() <-chan []byte {
	return nil
}

func (c *Capturer) Resolution() (int, int) {
	if c == nil {
		return 0, 0
	}
	return c.width, c.height
}

func (c *Capturer) FPS() int {
	if c == nil {
		return 0
	}
	return c.fps
}

func (c *Capturer) Reconfigure(width, height, fps int) error {
	return fmt.Errorf("not supported")
}

func (c *Capturer) EnumCapabilities() []ResolutionCap {
	return nil
}

func (c *Capturer) Close() error {
	return nil
}
