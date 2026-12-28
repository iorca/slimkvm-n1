//go:build linux

package audio

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

const (
	sndrvPcmHwParamAccess     = 0
	sndrvPcmHwParamFormat     = 1
	sndrvPcmHwParamSubformat  = 2
	sndrvPcmHwParamFirstInt   = 8
	sndrvPcmHwParamChannels   = 10
	sndrvPcmHwParamRate       = 11
	sndrvPcmHwParamPeriodSize = 13
	sndrvPcmHwParamPeriods    = 15
	sndrvPcmHwParamBufferSize = 17

	sndrvPcmAccessRWInterleaved = 3
	sndrvPcmFormatS16LE         = 2
	sndrvPcmSubformatStd        = 0

	sndrvPcmIoctlPrepare = 0x4140
	sndrvPcmIoctlStart   = 0x4142
	sndrvPcmIoctlDrop    = 0x4143
)

type sndMask struct {
	Bits [8]uint32
}

type sndInterval struct {
	Min   uint32
	Max   uint32
	Flags uint32
}

type sndPcmHwParams struct {
	Flags     uint32
	Masks     [8]sndMask
	Intervals [21]sndInterval
	Rmask     uint32
	Cmask     uint32
	Info      uint32
	Msbits    uint32
	RateNum   uint32
	RateDen   uint32
	FifoSize  uintptr
	Reserved  [64]byte
}

type sndPcmSwParams struct {
	TstampMode       int32
	PeriodStep       uint32
	SleepMin         uint32
	AvailMin         uintptr
	XferAlign        uintptr
	StartThreshold   uintptr
	StopThreshold    uintptr
	SilenceThreshold uintptr
	SilenceSize      uintptr
	Boundary         uintptr
	Proto            uint32
	TstampType       uint32
	Reserved         [56]byte
}

type sndXferi struct {
	Result int
	Buf    unsafe.Pointer
	Frames uintptr
}

func ioctlIOWR(typ, nr, size uintptr) uintptr {
	return (3 << 30) | (size << 16) | (typ << 8) | nr
}

func ioctlIOR(typ, nr, size uintptr) uintptr {
	return (2 << 30) | (size << 16) | (typ << 8) | nr
}

var (
	sndrvPcmIoctlHwParams    = ioctlIOWR('A', 0x11, unsafe.Sizeof(sndPcmHwParams{}))
	sndrvPcmIoctlSwParams    = ioctlIOWR('A', 0x13, unsafe.Sizeof(sndPcmSwParams{}))
	sndrvPcmIoctlReadiFrames = ioctlIOR('A', 0x51, unsafe.Sizeof(sndXferi{}))
)

func alsaIoctl(fd int, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

func hwParamsAny(p *sndPcmHwParams) {
	*p = sndPcmHwParams{}
	for i := range p.Masks {
		for j := range p.Masks[i].Bits {
			p.Masks[i].Bits[j] = 0xffffffff
		}
	}
	for i := range p.Intervals {
		p.Intervals[i].Min = 0
		p.Intervals[i].Max = 0xffffffff
		p.Intervals[i].Flags = 0
	}
	p.Rmask = 0xffffffff
}

func setMask(p *sndPcmHwParams, param int, val uint32) {
	p.Masks[param] = sndMask{}
	p.Masks[param].Bits[val/32] = 1 << (val % 32)
}

func setInterval(p *sndPcmHwParams, param int, minVal, maxVal uint32) {
	idx := param - sndrvPcmHwParamFirstInt
	p.Intervals[idx] = sndInterval{
		Min:   minVal,
		Max:   maxVal,
		Flags: 0,
	}
}

// DetectAudioDevice 自动查找 MS2109 / SlimKVM / USB-Audio 采集设备节点（排除板载未接线的 rockchip,acodec）
func DetectAudioDevice(preferred string) string {
	if preferred != "" {
		if _, err := os.Stat(preferred); err == nil {
			return preferred
		}
	}
	data, err := os.ReadFile("/proc/asound/cards")
	if err == nil {
		reCard := regexp.MustCompile(`^\s*(\d+)\s+\[`)
		lines := strings.Split(string(data), "\n")
		var fallback string
		for i := 0; i < len(lines); i++ {
			m := reCard.FindStringSubmatch(lines[i])
			if m == nil {
				continue
			}
			cardNum := m[1]
			dev := fmt.Sprintf("/dev/snd/pcmC%sD0c", cardNum)
			if _, statErr := os.Stat(dev); statErr != nil {
				continue
			}
			block := lines[i]
			if i+1 < len(lines) {
				block += " " + lines[i+1]
			}
			low := strings.ToLower(block)
			if strings.Contains(low, "ms2109") || strings.Contains(low, "slimkvm") || strings.Contains(low, "usb-audio") || strings.Contains(low, "usb audio") {
				return dev
			}
			if !strings.Contains(low, "rockchip,acodec") && fallback == "" {
				fallback = dev
			}
		}
		if fallback != "" {
			return fallback
		}
	}
	return ""
}

// PCMCapture 纯 Go 原生非阻塞 Linux ALSA PCM 采集器（避免 open/read 在内核态永久阻塞死锁）
type PCMCapture struct {
	fd         int
	epfd       int
	device     string
	sampleRate int
	channels   int
	periodSize int
}

func OpenCapture(device string, sampleRate, channels, periodFrames int) (*PCMCapture, error) {
	// 必须带 O_NONBLOCK 打开 ALSA PCM，防止子流尚未释放时 snd_pcm_open 在内核态无限挂起
	fd, err := syscall.Open(device, syscall.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", device, err)
	}

	var hw sndPcmHwParams
	hwParamsAny(&hw)
	setMask(&hw, sndrvPcmHwParamAccess, sndrvPcmAccessRWInterleaved)
	setMask(&hw, sndrvPcmHwParamFormat, sndrvPcmFormatS16LE)
	setMask(&hw, sndrvPcmHwParamSubformat, sndrvPcmSubformatStd)
	setInterval(&hw, sndrvPcmHwParamChannels, uint32(channels), uint32(channels))
	setInterval(&hw, sndrvPcmHwParamRate, uint32(sampleRate), uint32(sampleRate))
	setInterval(&hw, sndrvPcmHwParamPeriodSize, uint32(periodFrames), uint32(periodFrames*2))
	setInterval(&hw, sndrvPcmHwParamPeriods, 2, 4)

	if err := alsaIoctl(fd, sndrvPcmIoctlHwParams, unsafe.Pointer(&hw)); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("SNDRV_PCM_IOCTL_HW_PARAMS: %w", err)
	}

	actualRate := int(hw.Intervals[sndrvPcmHwParamRate-sndrvPcmHwParamFirstInt].Min)
	if actualRate == 0 {
		actualRate = sampleRate
	}
	actualCh := int(hw.Intervals[sndrvPcmHwParamChannels-sndrvPcmHwParamFirstInt].Min)
	if actualCh == 0 {
		actualCh = channels
	}
	actualPeriod := int(hw.Intervals[sndrvPcmHwParamPeriodSize-sndrvPcmHwParamFirstInt].Min)
	if actualPeriod <= 0 {
		actualPeriod = periodFrames
	}
	actualBuf := int(hw.Intervals[sndrvPcmHwParamBufferSize-sndrvPcmHwParamFirstInt].Min)
	if actualBuf < actualPeriod*2 {
		actualBuf = actualPeriod * 2
	}

	sw := sndPcmSwParams{
		PeriodStep:     1,
		AvailMin:       uintptr(actualPeriod),
		XferAlign:      1,
		StartThreshold: 1,
		StopThreshold:  uintptr(actualBuf),
	}
	if err := alsaIoctl(fd, sndrvPcmIoctlSwParams, unsafe.Pointer(&sw)); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("SNDRV_PCM_IOCTL_SW_PARAMS: %w", err)
	}

	if err := alsaIoctl(fd, sndrvPcmIoctlPrepare, nil); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("SNDRV_PCM_IOCTL_PREPARE: %w", err)
	}
	// 非阻塞模式下显式启动 PCM 采集流，确保 epoll 能立即收到 EPOLLIN
	_ = alsaIoctl(fd, sndrvPcmIoctlStart, nil)

	epfd, err := syscall.EpollCreate1(0)
	if err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("epoll_create1: %w", err)
	}
	ev := syscall.EpollEvent{Events: syscall.EPOLLIN | syscall.EPOLLERR | syscall.EPOLLHUP, Fd: int32(fd)}
	if err := syscall.EpollCtl(epfd, syscall.EPOLL_CTL_ADD, fd, &ev); err != nil {
		syscall.Close(epfd)
		syscall.Close(fd)
		return nil, fmt.Errorf("epoll_ctl: %w", err)
	}

	return &PCMCapture{
		fd:         fd,
		epfd:       epfd,
		device:     device,
		sampleRate: actualRate,
		channels:   actualCh,
		periodSize: actualPeriod,
	}, nil
}

func (c *PCMCapture) SampleRate() int { return c.sampleRate }
func (c *PCMCapture) Channels() int   { return c.channels }
func (c *PCMCapture) PeriodSize() int { return c.periodSize }

// ReadFrames 带 80ms 超时等待并读取最多 frames 帧 S16_LE PCM 数据；超时无数据返回 (0, nil) 以便上层及时响应 stopCh
func (c *PCMCapture) ReadFrames(buf []byte, frames int) (int, error) {
	var events [1]syscall.EpollEvent
	n, err := syscall.EpollWait(c.epfd, events[:], 80)
	if err != nil {
		if err == syscall.EINTR {
			return 0, nil
		}
		return 0, err
	}
	if n == 0 {
		return 0, nil
	}

	x := sndXferi{
		Buf:    unsafe.Pointer(&buf[0]),
		Frames: uintptr(frames),
	}
	err = alsaIoctl(c.fd, sndrvPcmIoctlReadiFrames, unsafe.Pointer(&x))
	if err == syscall.EAGAIN {
		return 0, nil
	}
	if err == syscall.EPIPE || err == syscall.ESTRPIPE {
		// Overrun 或挂起恢复：重新 prepare + start
		_ = alsaIoctl(c.fd, sndrvPcmIoctlPrepare, nil)
		_ = alsaIoctl(c.fd, sndrvPcmIoctlStart, nil)
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return x.Result, nil
}

func (c *PCMCapture) Close() error {
	if c.epfd > 0 {
		_ = syscall.Close(c.epfd)
		c.epfd = -1
	}
	_ = alsaIoctl(c.fd, sndrvPcmIoctlDrop, nil)
	return syscall.Close(c.fd)
}
