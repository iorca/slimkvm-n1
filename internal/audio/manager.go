package audio

import (
	"encoding/json"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/slimkvm/slimkvm/internal/share"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 16 * 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// Manager 按需管理 MS2109 USB 音频采集与 WebSocket 广播
// 使用两把独立锁彻底消除 AB-BA 死锁：
// - opMu 串行化 ALSA 设备的启停/挂起（等待旧 captureLoop 完全关闭释放 fd 后再打开新实例）
// - clientsMu 仅保护客户端 map 与参数快照，captureLoop 广播仅持 RLock，绝不阻塞 opMu
type Manager struct {
	opMu      sync.Mutex
	preferred string
	stopCh    chan struct{}
	loopDone  chan struct{}
	running   bool
	suspended bool

	clientsMu  sync.RWMutex
	device     string
	sampleRate int
	channels   int
	clients    map[int]chan []byte
	nextID     int
}

func NewManager(preferredDevice string) *Manager {
	dev := DetectAudioDevice(preferredDevice)
	if dev != "" {
		log.Printf("检测到音频采集设备: %s", dev)
	} else {
		log.Printf("未检测到音频采集设备，音频流将不可用")
	}
	return &Manager{
		preferred:  preferredDevice,
		device:     dev,
		sampleRate: 48000,
		channels:   2,
		clients:    make(map[int]chan []byte),
	}
}

func (m *Manager) Status() map[string]any {
	m.clientsMu.Lock()
	if m.device == "" {
		m.device = DetectAudioDevice(m.preferred)
	}
	dev := m.device
	rate := m.sampleRate
	ch := m.channels
	m.clientsMu.Unlock()

	return map[string]any{
		"available":   dev != "",
		"device":      dev,
		"sample_rate": rate,
		"channels":    ch,
		"format":      "s16le",
	}
}

// startLocked 需在持 opMu 时调用
func (m *Manager) startLocked() error {
	if m.running || m.suspended {
		return nil
	}
	m.clientsMu.Lock()
	if m.device == "" {
		m.device = DetectAudioDevice(m.preferred)
	}
	dev := m.device
	rate := m.sampleRate
	channels := m.channels
	m.clientsMu.Unlock()

	if dev == "" {
		return http.ErrNotSupported
	}

	var capDev *PCMCapture
	var err error
	for retry := 0; retry < 5; retry++ {
		capDev, err = OpenCapture(dev, rate, channels, 960)
		if err == nil {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if err != nil {
		return err
	}

	m.clientsMu.Lock()
	m.sampleRate = capDev.SampleRate()
	m.channels = capDev.Channels()
	m.clientsMu.Unlock()

	stopCh := make(chan struct{})
	loopDone := make(chan struct{})
	m.stopCh = stopCh
	m.loopDone = loopDone
	m.running = true
	go m.captureLoop(capDev, stopCh, loopDone)
	return nil
}

// stopLocked 需在持 opMu 时调用；等待 captureLoop 完全退出并关闭 ALSA fd 后才返回
func (m *Manager) stopLocked() {
	if !m.running {
		return
	}
	stopCh := m.stopCh
	done := m.loopDone
	m.running = false
	close(stopCh)
	if done != nil {
		<-done
	}
}

func (m *Manager) subscribe() (int, chan []byte, int, int, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if err := m.startLocked(); err != nil {
		return 0, nil, 0, 0, err
	}

	m.clientsMu.Lock()
	m.nextID++
	id := m.nextID
	ch := make(chan []byte, 6)
	m.clients[id] = ch
	rate := m.sampleRate
	channels := m.channels
	m.clientsMu.Unlock()

	return id, ch, rate, channels, nil
}

func (m *Manager) unsubscribe(id int) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.clientsMu.Lock()
	delete(m.clients, id)
	remaining := len(m.clients)
	m.clientsMu.Unlock()

	if remaining == 0 {
		m.stopLocked()
	}
}

// Suspend 在切换视频分辨率期间短暂释放 ALSA USB 音频等时带宽，完成后自动恢复
func (m *Manager) Suspend(fn func() error) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.suspended = true
	m.stopLocked()

	err := fn()

	m.suspended = false
	m.clientsMu.RLock()
	hasClients := len(m.clients) > 0
	m.clientsMu.RUnlock()

	if hasClients {
		if startErr := m.startLocked(); startErr != nil {
			log.Printf("恢复音频采集失败: %v", startErr)
		}
	}
	return err
}

func (m *Manager) captureLoop(capDev *PCMCapture, stopCh chan struct{}, loopDone chan struct{}) {
	defer close(loopDone)
	defer func() {
		if capDev != nil {
			_ = capDev.Close()
		}
	}()

	frames := 960 // 20ms @ 48kHz
	frameBytes := capDev.Channels() * 2
	raw := make([]byte, frames*frameBytes)
	log.Printf("音频采集已启动: %s (%dHz, %dch, S16_LE)", capDev.device, capDev.SampleRate(), capDev.Channels())

	for {
		select {
		case <-stopCh:
			log.Printf("音频采集已停止")
			return
		default:
		}

		if capDev == nil {
			// USB 重置（如 dwc2 usb 1-1 reset）后自动重探测并重开 ALSA 设备
			dev := DetectAudioDevice(m.preferred)
			if dev != "" {
				if reopened, err := OpenCapture(dev, 48000, 2, 960); err == nil {
					capDev = reopened
					frameBytes = capDev.Channels() * 2
					if len(raw) < frames*frameBytes {
						raw = make([]byte, frames*frameBytes)
					}
					m.clientsMu.Lock()
					m.device = dev
					m.sampleRate = capDev.SampleRate()
					m.channels = capDev.Channels()
					m.clientsMu.Unlock()
					log.Printf("音频采集已自动恢复: %s", dev)
					continue
				}
			}
			select {
			case <-stopCh:
				return
			case <-time.After(300 * time.Millisecond):
				continue
			}
		}

		n, err := capDev.ReadFrames(raw, frames)
		if err != nil {
			select {
			case <-stopCh:
				return
			default:
				log.Printf("音频采集异常 (%v)，尝试自动重连 ALSA 设备...", err)
				_ = capDev.Close()
				capDev = nil
				continue
			}
		}
		if n <= 0 {
			continue
		}

		pkt := make([]byte, n*frameBytes)
		copy(pkt, raw[:n*frameBytes])

		m.clientsMu.RLock()
		for _, ch := range m.clients {
			select {
			case ch <- pkt:
			default:
				select {
				case <-ch:
				default:
				}
				select {
				case ch <- pkt:
				default:
				}
			}
		}
		m.clientsMu.RUnlock()
	}
}

// WSHandler 处理 /ws/audio WebSocket 实时 PCM 音频流
func (m *Manager) WSHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		if tc, ok := conn.UnderlyingConn().(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetWriteBuffer(32 * 1024)
		}

		rev, _ := c.Value("share_revocations").(*share.Revocations)
		cleanup := share.WatchConn(c.GetString("share_id"), rev, conn)
		defer cleanup()

		id, ch, rate, channels, err := m.subscribe()
		if err != nil {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"error":"audio unavailable"}`))
			return
		}
		defer m.unsubscribe(id)

		meta, _ := json.Marshal(map[string]any{
			"sample_rate": rate,
			"channels":    channels,
			"format":      "s16le",
		})
		if err := conn.WriteMessage(websocket.TextMessage, meta); err != nil {
			return
		}

		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}()

		for {
			select {
			case <-done:
				return
			case pkt := <-ch:
				_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if err := conn.WriteMessage(websocket.BinaryMessage, pkt); err != nil {
					return
				}
			}
		}
	}
}
