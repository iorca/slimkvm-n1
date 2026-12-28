//go:build !linux

package audio

import "fmt"

func DetectAudioDevice(preferred string) string {
	return ""
}

type PCMCapture struct{}

func OpenCapture(device string, sampleRate, channels, periodFrames int) (*PCMCapture, error) {
	return nil, fmt.Errorf("ALSA audio capture is only supported on Linux")
}

func (c *PCMCapture) SampleRate() int                    { return 48000 }
func (c *PCMCapture) Channels() int                      { return 2 }
func (c *PCMCapture) PeriodSize() int                    { return 960 }
func (c *PCMCapture) ReadFrames(buf []byte, n int) (int, error) { return 0, fmt.Errorf("unsupported") }
func (c *PCMCapture) Close() error                       { return nil }
