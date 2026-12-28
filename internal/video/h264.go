package video

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"strconv"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/slimkvm/slimkvm/internal/share"
)

// H264Frame 表示一帧完整的 Annex-B H.264 Access Unit
type H264Frame struct {
	AU       []byte
	IsKey    bool
	Duration time.Duration
}

type h264Client struct {
	ch       chan H264Frame
	needsIDR atomic.Bool
}

// H264Broadcaster 按需启动单个共享 slimkvm-h264 NEON 编码进程，向所有 H.264 / WebRTC 客户端广播
type H264Broadcaster struct {
	sm          *StreamManager
	binPath     string
	threads     int
	mu          sync.Mutex
	clients     map[int]*h264Client
	nextID      int
	running     bool
	stopCh      chan struct{}
	forceIDR    atomic.Bool
	idrInFlight atomic.Bool
}

func findEncoderBinary() string {
	candidates := []string{
		"/opt/slimkvm/slimkvm-h264",
		"./slimkvm-h264",
		"./bin/slimkvm-h264",
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append([]string{filepath.Join(dir, "slimkvm-h264")}, candidates...)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return "/opt/slimkvm/slimkvm-h264"
}

func NewH264Broadcaster(sm *StreamManager, threads int) *H264Broadcaster {
	if threads <= 0 {
		threads = 3 // default: RK3506G2 3-core safe baseline
	}
	return &H264Broadcaster{
		sm:      sm,
		binPath: findEncoderBinary(),
		threads: threads,
		clients: make(map[int]*h264Client),
	}
}

func (b *H264Broadcaster) RequestIDR() {
	b.forceIDR.Store(true)
}

func (b *H264Broadcaster) Subscribe() (int, *h264Client, func()) {
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	// 保持 8 帧弹性缓冲（~260ms 抗瞬时突发余量），防止偶发大帧触发丢 P 帧 + 强制 IDR 风暴造成画面抽搐丢帧
	cl := &h264Client{
		ch: make(chan H264Frame, 8),
	}
	cl.needsIDR.Store(true)
	b.clients[id] = cl
	b.forceIDR.Store(true)

	if !b.running {
		b.stopCh = make(chan struct{})
		b.running = true
		go b.runEncoderLoop(b.stopCh)
	}
	b.mu.Unlock()

	cancel := func() {
		b.mu.Lock()
		delete(b.clients, id)
		if len(b.clients) == 0 && b.running {
			close(b.stopCh)
			b.running = false
		}
		b.mu.Unlock()
	}
	return id, cl, cancel
}

func setPerformanceGovernor() {
	_ = os.WriteFile("/sys/devices/system/cpu/cpu0/cpufreq/scaling_governor", []byte("performance\n"), 0644)
}

// jpegDimensions 极速解析 JPEG SOF 帧头宽高（仅扫描前几百字节，零分配、无锁）
func jpegDimensions(data []byte) (int, int) {
	n := len(data)
	if n < 11 || data[0] != 0xFF || data[1] != 0xD8 {
		return 0, 0
	}
	i := 2
	for i+1 < n {
		if data[i] != 0xFF {
			i++
			continue
		}
		for i < n && data[i] == 0xFF {
			i++
		}
		if i >= n {
			break
		}
		marker := data[i]
		i++
		if marker == 0xD8 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 {
			continue
		}
		if marker == 0xD9 || marker == 0xDA {
			break
		}
		if i+2 > n {
			break
		}
		segLen := int(binary.BigEndian.Uint16(data[i : i+2]))
		if segLen < 2 || i+segLen > n {
			break
		}
		if marker == 0xC0 || marker == 0xC1 || marker == 0xC2 {
			if segLen >= 7 && i+7 <= n {
				h := int(binary.BigEndian.Uint16(data[i+3 : i+5]))
				w := int(binary.BigEndian.Uint16(data[i+5 : i+7]))
				return w, h
			}
			break
		}
		i += segLen
	}
	return 0, 0
}

// maxH264FPSForRes 返回 RK3506G2 在各分辨率下 H.264 / WebRTC 流的独立帧率上限
func maxH264FPSForRes(w, h int) int {
	px := w * h
	if px <= 0 {
		return 30
	}
	if px >= 1800000 {
		return 15 // 1920x1080, 1600x1200 -> 最高 15 fps
	}
	if px >= 1100000 {
		return 25 // 1280x1024, 1280x960  -> 最高 25 fps
	}
	if px >= 450000 {
		return 30 // 1280x720, 1024x768, 800x600 -> 最高 30 fps
	}
	return 60 // 640x480 等低分辨率 -> 最高 60 fps
}

func (b *H264Broadcaster) runEncoderLoop(stopCh chan struct{}) {
	setPerformanceGovernor()

	for {
		select {
		case <-stopCh:
			return
		default:
		}

		// 参数: fps=30, base_qp=25, threads=<board cores>（双线程并行JPEG解码 + NEON切片编码 + 16.5ms预算稳锁30fps + 原准色彩）
		cmd := exec.Command(b.binPath, "30", "25", strconv.Itoa(b.threads))
		cmd.Stderr = os.Stderr
		stdin, err := cmd.StdinPipe()
		if err != nil {
			log.Printf("h264: stdin pipe error: %v", err)
			time.Sleep(time.Second)
			continue
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			log.Printf("h264: stdout pipe error: %v", err)
			_ = stdin.Close()
			time.Sleep(time.Second)
			continue
		}
		if err := cmd.Start(); err != nil {
			log.Printf("h264: 启动编码器 %s 失败: %v", b.binPath, err)
			time.Sleep(2 * time.Second)
			continue
		}
		log.Printf("h264: 零排队 NEON 编码器已启动 (%s)", b.binPath)

		procDone := make(chan struct{})
		feedDone := make(chan struct{})
		go func() {
			select {
			case <-stopCh:
			case <-procDone:
			}
			close(feedDone)
		}()

		creditCh := make(chan struct{}, 3)
		creditCh <- struct{}{}
		creditCh <- struct{}{}
		creditCh <- struct{}{}
		// 编码进程首帧会自动编为 IDR，标记 idrInFlight=true 防止首帧出炉前重复连塞多个 IDR
		b.forceIDR.Store(false)
		b.idrInFlight.Store(true)

		go func() {
			defer stdin.Close()
			var lastSeq uint64
			var hdr [4]byte
			lastCapFPS := 0
			lastSrcFPS := 0
			acc := 0

			for {
				select {
				case <-feedDone:
					return
				case <-creditCh:
				}

				// 持有编码信用后，若全局源处于高刷模式（如主号看 MJPEG 720p@60 / 1080p@30、分享端看 H.264），
				// 直接基于 StreamManager 已锁相的帧序号增量做 Bresenham 整数比抽帧（如 60->30 严格 2 抽 1），
				// 彻底消除协程唤醒时间抖动造成的误丢偶数帧（25fps/12.5fps 掉帧）。
				var frame []byte
				for {
					prevSeq := lastSeq
					f, seq, ok := b.sm.WaitNextFrame(feedDone, lastSeq)
					if !ok {
						return
					}
					lastSeq = seq
					if len(f) == 0 || len(f) > 0x7fffffff {
						continue
					}

					w, h := jpegDimensions(f)
					capFPS := maxH264FPSForRes(w, h)
					srcFPS := b.sm.GetFPS()
					if srcFPS <= 0 {
						srcFPS = 60
					}
					reset := prevSeq == 0 || capFPS != lastCapFPS || srcFPS != lastSrcFPS
					if reset {
						lastCapFPS = capFPS
						lastSrcFPS = srcFPS
						acc = srcFPS // 首帧及切换参数后首帧立即放行
					}

					if srcFPS > capFPS {
						if !reset {
							delta := int(seq - prevSeq)
							if delta <= 0 {
								delta = 1
							}
							acc += delta * capFPS
						}
						if acc < srcFPS {
							continue
						}
						acc -= srcFPS
						if acc >= srcFPS {
							acc = 0
						}
					}

					frame = f
					break
				}

				rawLen := uint32(len(frame))
				if b.forceIDR.Swap(false) {
					if b.idrInFlight.CompareAndSwap(false, true) {
						rawLen |= 0x80000000
					}
				}
				binary.BigEndian.PutUint32(hdr[:], rawLen)
				if _, err := stdin.Write(hdr[:]); err != nil {
					return
				}
				if _, err := stdin.Write(frame); err != nil {
					return
				}
			}
		}()

		// 读流广播循环
		br := bufio.NewReaderSize(stdout, 128*1024)
		var outHdr [5]byte
		lastOut := time.Now()
		var lastOverflowIDR time.Time

		readErr := func() error {
			for {
				select {
				case <-stopCh:
					return nil
				default:
				}
				if _, err := io.ReadFull(br, outHdr[:]); err != nil {
					return err
				}
				auLen := binary.BigEndian.Uint32(outHdr[0:4])
				isKey := outHdr[4] != 0
				if auLen == 0 || auLen > 4*1024*1024 {
					return io.ErrUnexpectedEOF
				}
				au := make([]byte, auLen)
				if _, err := io.ReadFull(br, au); err != nil {
					return err
				}
				if isKey {
					b.idrInFlight.Store(false)
				}

				// 立即归还唯一直通信用槽，唤醒喂帧协程抓取此刻最新的 V4L2 帧
				select {
				case creditCh <- struct{}{}:
				default:
				}

				now := time.Now()
				dur := now.Sub(lastOut)
				if dur < 10*time.Millisecond || dur > 250*time.Millisecond {
					dur = 33 * time.Millisecond
				}
				lastOut = now

				pkt := H264Frame{AU: au, IsKey: isKey, Duration: dur}

				b.mu.Lock()
				for _, cl := range b.clients {
					if cl.needsIDR.Load() {
						if !isKey {
							if !b.idrInFlight.Load() {
								b.forceIDR.Store(true)
							}
							continue
						}
						cl.needsIDR.Store(false)
					}
					select {
					case cl.ch <- pkt:
					default:
						// 慢客户端积压超过 8 帧：仅清空该慢客户端队列，至少间隔 600ms 才请求一次 IDR，防止拖累健康观看端
						for {
							select {
							case <-cl.ch:
							default:
								goto drained
							}
						}
					drained:
						cl.needsIDR.Store(true)
						if now.Sub(lastOverflowIDR) > 600*time.Millisecond && !b.idrInFlight.Load() {
							lastOverflowIDR = now
							b.forceIDR.Store(true)
						}
					}
				}
				b.mu.Unlock()
			}
		}()

		close(procDone)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		log.Printf("h264: 编码器已退出 (err=%v)", readErr)

		select {
		case <-stopCh:
			return
		default:
			time.Sleep(300 * time.Millisecond)
		}
	}
}

// H264Handler 处理 H.264 (单帧零延迟 fMP4 / WebCodecs over WebSocket) 连接
func H264Handler(b *H264Broadcaster) gin.HandlerFunc {
	return func(c *gin.Context) {
		conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		if tc, ok := conn.UnderlyingConn().(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetWriteBuffer(256 * 1024)
		}

		rev, _ := c.Value("share_revocations").(*share.Revocations)
		cleanup := share.WatchConn(c.GetString("share_id"), rev, conn)
		defer cleanup()

		_, cl, unsub := b.Subscribe()
		defer unsub()

		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}()

		muxer := NewFMP4Muxer()

		for {
			select {
			case <-done:
				return
			case frame := <-cl.ch:
				initSeg, mime, mediaSeg := muxer.PushAccessUnit(frame.AU, frame.IsKey)
				if initSeg != nil {
					avccB64 := ""
					if avcc := muxer.AVCCRecord(); len(avcc) > 0 {
						avccB64 = base64.StdEncoding.EncodeToString(avcc)
					}
					meta, _ := json.Marshal(map[string]any{
						"type":   "init",
						"mime":   mime,
						"width":  muxer.width,
						"height": muxer.height,
						"avcc":   avccB64,
					})
					_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
					if err := conn.WriteMessage(websocket.TextMessage, meta); err != nil {
						return
					}
					_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
					if err := conn.WriteMessage(websocket.BinaryMessage, initSeg); err != nil {
						return
					}
				}
				if mediaSeg != nil {
					_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
					if err := conn.WriteMessage(websocket.BinaryMessage, mediaSeg); err != nil {
						return
					}
				}
			}
		}
	}
}
