//go:build linux

package video

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	VIDIOC_QUERYCAP            = 0x80685600
	VIDIOC_ENUM_FMT            = 0xc0405602
	VIDIOC_G_PARM              = 0xc0cc5615
	VIDIOC_S_PARM              = 0xc0cc5616
	VIDIOC_REQBUFS             = 0xc0145608
	VIDIOC_STREAMON            = 0x40045612
	VIDIOC_STREAMOFF           = 0x40045613
	VIDIOC_G_CTRL              = 0xc008561b
	VIDIOC_S_CTRL              = 0xc008561c
	VIDIOC_ENUM_FRAMESIZES     = 0xc02c564a
	VIDIOC_ENUM_FRAMEINTERVALS = 0xc034564b

	V4L2_CID_BRIGHTNESS = 0x00980900
	V4L2_CID_CONTRAST   = 0x00980901
	V4L2_CID_SATURATION = 0x00980902
	V4L2_CID_HUE        = 0x00980903

	// MS2109 (534d:2109) 硬件实测校准值（基于 63 色块标准 sRGB 色卡闭环拟合）：
	// MS2109 出厂默认 Brightness=-11/Contrast=148/Saturation=180 会导致黑位抬升(+7)、高光裁切与饱和度偏高(+18%)；
	// 校准至 (-18, 149, 152, 0) 后 63 色块平均绝对误差从 6.62 降至 0.80 (<1 LSB)，且零 CPU 开销。
	ms2109CalibBrightness = -18
	ms2109CalibContrast   = 149
	ms2109CalibSaturation = 152
	ms2109CalibHue        = 0

	V4L2_BUF_TYPE_VIDEO_CAPTURE = 1
	V4L2_MEMORY_MMAP            = 1
	V4L2_PIX_FMT_MJPEG          = 0x47504A4D

	V4L2_FRMSIZE_TYPE_DISCRETE   = 1
	V4L2_FRMSIZE_TYPE_CONTINUOUS = 2
	V4L2_FRMSIZE_TYPE_STEPWISE   = 3

	V4L2_FRMIVAL_TYPE_DISCRETE   = 1
	V4L2_FRMIVAL_TYPE_CONTINUOUS = 2
	V4L2_FRMIVAL_TYPE_STEPWISE   = 3

	V4L2_CAP_VIDEO_CAPTURE = 0x00000001
	V4L2_CAP_DEVICE_CAPS   = 0x80000000
	V4L2_CAP_TIMEPERFRAME  = 0x1000

	NUM_BUFFERS = 2
)

type v4l2Capability struct {
	Driver       [16]byte
	Card         [32]byte
	BusInfo      [32]byte
	Version      uint32
	Capabilities uint32
	DeviceCaps   uint32
	Reserved     [3]uint32
}

type v4l2PixFormat struct {
	Width        uint32
	Height       uint32
	PixelFormat  uint32
	Field        uint32
	BytesPerLine uint32
	SizeImage    uint32
	Colorspace   uint32
	Priv         uint32
	Flags        uint32
	YcbcrEnc     uint32
	Quantization uint32
	XferFunc     uint32
}

type v4l2Fract struct {
	Numerator   uint32
	Denominator uint32
}

type v4l2CaptureParm struct {
	Capability   uint32
	CaptureMode  uint32
	TimePerFrame v4l2Fract
	ExtendedMode uint32
	ReadBuffers  uint32
	Reserved     [4]uint32
}

type v4l2StreamParm struct {
	Type uint32
	Parm [200]byte // union，足够容纳 capture parm + 填充
}

type v4l2RequestBuffers struct {
	Count        uint32
	Type         uint32
	Memory       uint32
	Capabilities uint32
	Flags        uint8
	Reserved     [3]uint8
}

type v4l2FrmSizeDiscrete struct {
	Width  uint32
	Height uint32
}

type v4l2FrmSizeStepwise struct {
	MinWidth   uint32
	MaxWidth   uint32
	StepWidth  uint32
	MinHeight  uint32
	MaxHeight  uint32
	StepHeight uint32
}

type v4l2FrmSizeEnum struct {
	Index       uint32
	PixelFormat uint32
	Type        uint32
	Union       [24]byte // discrete(8) 或 stepwise(24)
	Reserved    [2]uint32
}

type v4l2FrmIvalEnum struct {
	Index       uint32
	PixelFormat uint32
	Width       uint32
	Height      uint32
	Type        uint32
	Union       [24]byte
	Reserved    [2]uint32
}

type v4l2Control struct {
	ID    uint32
	Value int32
}

type mmapBuffer struct {
	data   []byte
	length uint32
}

type Capturer struct {
	mu         sync.Mutex
	fd         int
	preferred  string
	device     string
	width      int
	height     int
	fps        int
	buffers    []mmapBuffer
	frameCh    chan []byte
	paused     bool
	cachedCaps []ResolutionCap
}

func ioctl(fd int, request uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), request, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

// candidateVideoDevices 返回候选 /dev/video* 列表（优先尝试配置的节点，失败时自动扫描重枚举后的 /dev/video1 等）
func candidateVideoDevices(preferred string) []string {
	var list []string
	seen := map[string]bool{}
	if preferred != "" {
		list = append(list, preferred)
		seen[preferred] = true
	}
	matches, _ := filepath.Glob("/dev/video*")
	sort.Strings(matches)
	for _, m := range matches {
		if !seen[m] {
			seen[m] = true
			list = append(list, m)
		}
	}
	return list
}

func NewCapturer(device string, width, height, fps int) (*Capturer, error) {
	c := &Capturer{
		fd:        -1,
		preferred: device,
		width:     width,
		height:    height,
		fps:       fps,
		frameCh:   make(chan []byte, 1),
	}
	if err := c.openAndConfigure(width, height, fps); err != nil {
		return nil, err
	}
	return c, nil
}

// openAndConfigure 自动探测并打开可用的 V4L2 视频采集节点（跳过 metadata 节点或已失效节点）
func (c *Capturer) openAndConfigure(width, height, fps int) error {
	var lastErr error
	for _, dev := range candidateVideoDevices(c.preferred) {
		fd, err := syscall.Open(dev, syscall.O_RDWR|syscall.O_NONBLOCK, 0)
		if err != nil {
			lastErr = fmt.Errorf("open %s: %w", dev, err)
			continue
		}
		var cap v4l2Capability
		if err := ioctl(fd, VIDIOC_QUERYCAP, unsafe.Pointer(&cap)); err != nil {
			syscall.Close(fd)
			lastErr = fmt.Errorf("QUERYCAP %s: %w", dev, err)
			continue
		}
		effCaps := cap.Capabilities
		if (cap.Capabilities & V4L2_CAP_DEVICE_CAPS) != 0 {
			effCaps = cap.DeviceCaps
		}
		if (effCaps & V4L2_CAP_VIDEO_CAPTURE) == 0 {
			syscall.Close(fd)
			continue
		}

		c.fd = fd
		c.device = dev
		if err := c.applyFormat(width, height, fps); err != nil {
			syscall.Close(fd)
			c.fd = -1
			lastErr = fmt.Errorf("%s: %w", dev, err)
			continue
		}

		driverName := string(bytes.TrimRight(cap.Driver[:], "\x00"))
		cardName := string(bytes.TrimRight(cap.Card[:], "\x00"))
		log.Printf("V4L2 视频设备已打开: %s (%s / %s) %dx%d@%dfps", dev, driverName, cardName, c.width, c.height, c.fps)
		c.applyMS2109ColorCalibration()
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no V4L2 capture device found")
	}
	return lastErr
}

// applyFormat 需在持锁（或构造时）调用，仅设置 fmt+parm，不分配 buffer
func (c *Capturer) applyFormat(width, height, fps int) error {
	var format v4l2Format
	format.Type = V4L2_BUF_TYPE_VIDEO_CAPTURE
	format.Fmt.Width = uint32(width)
	format.Fmt.Height = uint32(height)
	format.Fmt.PixelFormat = V4L2_PIX_FMT_MJPEG
	if err := ioctl(c.fd, VIDIOC_S_FMT, unsafe.Pointer(&format)); err != nil {
		return fmt.Errorf("S_FMT: %w", err)
	}
	c.width = int(format.Fmt.Width)
	c.height = int(format.Fmt.Height)

	if fps > 0 {
		var parm v4l2StreamParm
		parm.Type = V4L2_BUF_TYPE_VIDEO_CAPTURE
		cp := (*v4l2CaptureParm)(unsafe.Pointer(&parm.Parm[0]))
		cp.TimePerFrame.Numerator = 1
		cp.TimePerFrame.Denominator = uint32(fps)
		// 忽略错误（部分设备不支持 S_PARM）
		_ = ioctl(c.fd, VIDIOC_S_PARM, unsafe.Pointer(&parm))
		// 回读实际 fps
		var gparm v4l2StreamParm
		gparm.Type = V4L2_BUF_TYPE_VIDEO_CAPTURE
		if err := ioctl(c.fd, VIDIOC_G_PARM, unsafe.Pointer(&gparm)); err == nil {
			gcp := (*v4l2CaptureParm)(unsafe.Pointer(&gparm.Parm[0]))
			if gcp.TimePerFrame.Numerator > 0 && gcp.TimePerFrame.Denominator > 0 {
				c.fps = int(gcp.TimePerFrame.Denominator / gcp.TimePerFrame.Numerator)
			} else {
				c.fps = fps
			}
		} else {
			c.fps = fps
		}
	}
	c.applyMS2109ColorCalibration()
	return nil
}

// isMS2109Device 通过 sysfs 精确识别 MacroSilicon MS2109 (534d:2109)，避免误改其他型号采集卡的 UVC 寄存器
func isMS2109Device(devPath string) bool {
	if devPath == "" {
		return false
	}
	base := filepath.Base(devPath)
	realDev, err := filepath.EvalSymlinks(filepath.Join("/sys/class/video4linux", base, "device"))
	if err != nil {
		return false
	}
	usbDevDir := filepath.Dir(realDev)
	vidBytes, err1 := os.ReadFile(filepath.Join(usbDevDir, "idVendor"))
	pidBytes, err2 := os.ReadFile(filepath.Join(usbDevDir, "idProduct"))
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(string(vidBytes)), "534d") &&
		strings.EqualFold(strings.TrimSpace(string(pidBytes)), "2109")
}

// applyMS2109ColorCalibration 在硬件源头写入 MS2109 校准后的 UVC Processing Unit 参数
func (c *Capturer) applyMS2109ColorCalibration() {
	if c.fd < 0 || !isMS2109Device(c.device) {
		return
	}
	ctrls := []v4l2Control{
		{ID: V4L2_CID_BRIGHTNESS, Value: ms2109CalibBrightness},
		{ID: V4L2_CID_CONTRAST, Value: ms2109CalibContrast},
		{ID: V4L2_CID_SATURATION, Value: ms2109CalibSaturation},
		{ID: V4L2_CID_HUE, Value: ms2109CalibHue},
	}
	applied := 0
	for _, ctrl := range ctrls {
		if err := ioctl(c.fd, VIDIOC_S_CTRL, unsafe.Pointer(&ctrl)); err == nil {
			applied++
		}
	}
	if applied == len(ctrls) {
		log.Printf("已应用 MS2109 硬件色彩校准 (V4L2): Brightness=%d Contrast=%d Saturation=%d Hue=%d",
			ms2109CalibBrightness, ms2109CalibContrast, ms2109CalibSaturation, ms2109CalibHue)
	}
}

func (c *Capturer) setupBuffers() error {
	req := v4l2RequestBuffers{
		Count:  NUM_BUFFERS,
		Type:   V4L2_BUF_TYPE_VIDEO_CAPTURE,
		Memory: V4L2_MEMORY_MMAP,
	}
	if err := ioctl(c.fd, VIDIOC_REQBUFS, unsafe.Pointer(&req)); err != nil {
		return fmt.Errorf("REQBUFS: %w", err)
	}

	c.buffers = make([]mmapBuffer, req.Count)
	for i := uint32(0); i < req.Count; i++ {
		buf := v4l2Buffer{
			Type:   V4L2_BUF_TYPE_VIDEO_CAPTURE,
			Memory: V4L2_MEMORY_MMAP,
			Index:  i,
		}
		if err := ioctl(c.fd, VIDIOC_QUERYBUF, unsafe.Pointer(&buf)); err != nil {
			return fmt.Errorf("QUERYBUF %d: %w", i, err)
		}

		data, err := syscall.Mmap(c.fd, int64(buf.Offset), int(buf.Length),
			syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
		if err != nil {
			return fmt.Errorf("mmap %d: %w", i, err)
		}
		c.buffers[i] = mmapBuffer{data: data, length: buf.Length}
	}

	for i := uint32(0); i < req.Count; i++ {
		buf := v4l2Buffer{
			Type:   V4L2_BUF_TYPE_VIDEO_CAPTURE,
			Memory: V4L2_MEMORY_MMAP,
			Index:  i,
		}
		if err := ioctl(c.fd, VIDIOC_QBUF, unsafe.Pointer(&buf)); err != nil {
			return fmt.Errorf("QBUF %d: %w", i, err)
		}
	}
	return nil
}

// releaseBuffers 需在持锁时调用。STREAMOFF + munmap + REQBUFS=0
func (c *Capturer) releaseBuffers() {
	bufType := uint32(V4L2_BUF_TYPE_VIDEO_CAPTURE)
	_ = ioctl(c.fd, VIDIOC_STREAMOFF, unsafe.Pointer(&bufType))
	for _, b := range c.buffers {
		if b.data != nil {
			syscall.Munmap(b.data)
		}
	}
	c.buffers = nil
	req := v4l2RequestBuffers{
		Count:  0,
		Type:   V4L2_BUF_TYPE_VIDEO_CAPTURE,
		Memory: V4L2_MEMORY_MMAP,
	}
	_ = ioctl(c.fd, VIDIOC_REQBUFS, unsafe.Pointer(&req))
}

func (c *Capturer) Start(ctx context.Context) error {
	c.mu.Lock()
	if err := c.setupBuffers(); err != nil {
		c.mu.Unlock()
		return err
	}

	bufType := uint32(V4L2_BUF_TYPE_VIDEO_CAPTURE)
	if err := ioctl(c.fd, VIDIOC_STREAMON, unsafe.Pointer(&bufType)); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("STREAMON: %w", err)
	}
	c.mu.Unlock()

	go c.captureLoop(ctx)
	return nil
}

// Reconfigure 在运行时切换分辨率/帧率。若切换失败自动回滚到原参数，避免画面卡死。
func (c *Capturer) Reconfigure(width, height, fps int) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	prevW, prevH, prevFPS := c.width, c.height, c.fps
	c.paused = true
	if c.fd >= 0 {
		c.releaseBuffers()
	} else {
		if err := c.openAndConfigure(width, height, fps); err != nil {
			c.paused = false
			return err
		}
	}

	rollback := func(origErr error) error {
		c.releaseBuffers()
		if err := c.applyFormat(prevW, prevH, prevFPS); err == nil {
			if err := c.setupBuffers(); err == nil {
				bufType := uint32(V4L2_BUF_TYPE_VIDEO_CAPTURE)
				_ = ioctl(c.fd, VIDIOC_STREAMON, unsafe.Pointer(&bufType))
			}
		}
		c.paused = false
		return origErr
	}

	if err := c.applyFormat(width, height, fps); err != nil {
		return rollback(err)
	}
	if err := c.setupBuffers(); err != nil {
		return rollback(err)
	}
	bufType := uint32(V4L2_BUF_TYPE_VIDEO_CAPTURE)
	if err := ioctl(c.fd, VIDIOC_STREAMON, unsafe.Pointer(&bufType)); err != nil {
		return rollback(fmt.Errorf("STREAMON: %w", err))
	}
	c.paused = false
	return nil
}

func (c *Capturer) captureLoop(ctx context.Context) {
	defer close(c.frameCh)

	epfd, err := syscall.EpollCreate1(0)
	if err != nil {
		return
	}
	defer syscall.Close(epfd)

	epAddedFd := -1
	syncEpoll := func(targetFd int) {
		if epAddedFd == targetFd {
			return
		}
		if epAddedFd >= 0 {
			_ = syscall.EpollCtl(epfd, syscall.EPOLL_CTL_DEL, epAddedFd, nil)
			epAddedFd = -1
		}
		if targetFd >= 0 {
			ev := syscall.EpollEvent{Events: syscall.EPOLLIN | syscall.EPOLLERR | syscall.EPOLLHUP, Fd: int32(targetFd)}
			_ = syscall.EpollCtl(epfd, syscall.EPOLL_CTL_ADD, targetFd, &ev)
			epAddedFd = targetFd
		}
	}

	c.mu.Lock()
	curFd := c.fd
	c.mu.Unlock()
	syncEpoll(curFd)
	events := make([]syscall.EpollEvent, 1)

	tryReopen := func() {
		c.mu.Lock()
		if c.paused {
			c.mu.Unlock()
			return
		}
		if c.fd >= 0 {
			syncEpoll(-1)
			c.releaseBuffers()
			_ = syscall.Close(c.fd)
			c.fd = -1
		}
		targetW, targetH, targetFPS := c.width, c.height, c.fps
		if err := c.openAndConfigure(targetW, targetH, targetFPS); err == nil {
			if err := c.setupBuffers(); err == nil {
				bufType := uint32(V4L2_BUF_TYPE_VIDEO_CAPTURE)
				if err := ioctl(c.fd, VIDIOC_STREAMON, unsafe.Pointer(&bufType)); err == nil {
					syncEpoll(c.fd)
					log.Printf("V4L2 视频流已在 USB 重枚举后自动恢复: %s", c.device)
					c.mu.Unlock()
					return
				}
			}
			c.releaseBuffers()
			_ = syscall.Close(c.fd)
			c.fd = -1
		}
		c.mu.Unlock()
		time.Sleep(500 * time.Millisecond)
	}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		c.mu.Lock()
		needReopen := !c.paused && c.fd < 0
		activeFd := c.fd
		c.mu.Unlock()
		if needReopen {
			tryReopen()
			continue
		}
		syncEpoll(activeFd)

		n, err := syscall.EpollWait(epfd, events, 100)
		if err != nil {
			if err == syscall.EINTR {
				continue
			}
			return
		}
		if n == 0 {
			continue
		}

		c.mu.Lock()
		if c.paused || c.buffers == nil || c.fd < 0 {
			c.mu.Unlock()
			continue
		}

		// 排空 V4L2 队列中已就绪的所有帧，只保留最新一帧以消除内核缓冲延迟
		var latestBuf v4l2Buffer
		hasLatest := false
		var dqErr error
		for {
			var buf v4l2Buffer
			buf.Type = V4L2_BUF_TYPE_VIDEO_CAPTURE
			buf.Memory = V4L2_MEMORY_MMAP
			if err := ioctl(c.fd, VIDIOC_DQBUF, unsafe.Pointer(&buf)); err != nil {
				dqErr = err
				break
			}
			if hasLatest {
				_ = ioctl(c.fd, VIDIOC_QBUF, unsafe.Pointer(&latestBuf))
			}
			latestBuf = buf
			hasLatest = true
		}
		if !hasLatest {
			// 仅在真正 USB 设备移除 (ENODEV) 时触发重开，避免 Reconfigure/STREAMOFF 期间的 EPOLLERR 误关闭 fd
			devLost := errors.Is(dqErr, syscall.ENODEV)
			c.mu.Unlock()
			if devLost {
				log.Printf("检测到 V4L2 设备物理断开 (%v)，准备自动重连...", dqErr)
				time.Sleep(300 * time.Millisecond)
				tryReopen()
			}
			continue
		}

		var frame []byte
		if latestBuf.BytesUsed > 0 && int(latestBuf.Index) < len(c.buffers) && int(latestBuf.BytesUsed) <= len(c.buffers[latestBuf.Index].data) {
			frame = make([]byte, latestBuf.BytesUsed)
			copy(frame, c.buffers[latestBuf.Index].data[:latestBuf.BytesUsed])
		}

		_ = ioctl(c.fd, VIDIOC_QBUF, unsafe.Pointer(&latestBuf))
		c.mu.Unlock()

		if len(frame) == 0 {
			continue
		}

		select {
		case c.frameCh <- frame:
		default:
			select {
			case <-c.frameCh:
			default:
			}
			c.frameCh <- frame
		}
	}
}

func (c *Capturer) FrameChan() <-chan []byte {
	return c.frameCh
}

func (c *Capturer) Resolution() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.width, c.height
}

func (c *Capturer) FPS() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fps
}

// EnumCapabilities 枚举设备支持的 MJPEG 分辨率及每分辨率的帧率（永不返回 nil 切片）
func (c *Capturer) EnumCapabilities() []ResolutionCap {
	c.mu.Lock()
	defer c.mu.Unlock()

	caps := make([]ResolutionCap, 0)
	if c.fd < 0 {
		if len(c.cachedCaps) > 0 {
			return c.cachedCaps
		}
		return caps
	}
	for idx := uint32(0); idx < 64; idx++ {
		fs := v4l2FrmSizeEnum{
			Index:       idx,
			PixelFormat: V4L2_PIX_FMT_MJPEG,
		}
		if err := ioctl(c.fd, VIDIOC_ENUM_FRAMESIZES, unsafe.Pointer(&fs)); err != nil {
			break
		}
		switch fs.Type {
		case V4L2_FRMSIZE_TYPE_DISCRETE:
			d := (*v4l2FrmSizeDiscrete)(unsafe.Pointer(&fs.Union[0]))
			caps = append(caps, ResolutionCap{
				Width:  int(d.Width),
				Height: int(d.Height),
				FPS:    c.enumIntervals(d.Width, d.Height),
			})
		case V4L2_FRMSIZE_TYPE_STEPWISE, V4L2_FRMSIZE_TYPE_CONTINUOUS:
			s := (*v4l2FrmSizeStepwise)(unsafe.Pointer(&fs.Union[0]))
			// 给出几个典型分辨率候选
			candidates := [][2]uint32{
				{s.MinWidth, s.MinHeight},
				{s.MaxWidth, s.MaxHeight},
				{1280, 720},
				{1920, 1080},
			}
			seen := map[[2]uint32]bool{}
			for _, cd := range candidates {
				if cd[0] < s.MinWidth || cd[0] > s.MaxWidth {
					continue
				}
				if cd[1] < s.MinHeight || cd[1] > s.MaxHeight {
					continue
				}
				if seen[cd] {
					continue
				}
				seen[cd] = true
				caps = append(caps, ResolutionCap{
					Width:  int(cd[0]),
					Height: int(cd[1]),
					FPS:    c.enumIntervals(cd[0], cd[1]),
				})
			}
			return caps
		}
	}
	sort.Slice(caps, func(i, j int) bool {
		if caps[i].Width != caps[j].Width {
			return caps[i].Width < caps[j].Width
		}
		return caps[i].Height < caps[j].Height
	})
	if len(caps) > 0 {
		c.cachedCaps = caps
	} else if len(c.cachedCaps) > 0 {
		return c.cachedCaps
	}
	return caps
}

func (c *Capturer) enumIntervals(w, h uint32) []int {
	var fps []int
	seen := map[int]bool{}
	for idx := uint32(0); idx < 32; idx++ {
		fi := v4l2FrmIvalEnum{
			Index:       idx,
			PixelFormat: V4L2_PIX_FMT_MJPEG,
			Width:       w,
			Height:      h,
		}
		if err := ioctl(c.fd, VIDIOC_ENUM_FRAMEINTERVALS, unsafe.Pointer(&fi)); err != nil {
			break
		}
		if fi.Type == V4L2_FRMIVAL_TYPE_DISCRETE {
			f := (*v4l2Fract)(unsafe.Pointer(&fi.Union[0]))
			if f.Numerator > 0 {
				v := int(f.Denominator / f.Numerator)
				if v > 0 && !seen[v] {
					seen[v] = true
					fps = append(fps, v)
				}
			}
		} else {
			// 连续/步进：给出常用值
			for _, v := range []int{15, 24, 25, 30, 50, 60} {
				if !seen[v] {
					seen[v] = true
					fps = append(fps, v)
				}
			}
			break
		}
	}
	sort.Ints(fps)
	return fps
}

func (c *Capturer) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseBuffers()
	return syscall.Close(c.fd)
}
