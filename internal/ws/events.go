package ws

import (
	"encoding/json"
	"net"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/slimkvm/slimkvm/internal/share"
)

type EventMessage struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// EventHub 向所有打开的标签页/浏览器广播全局状态变更（分辨率、帧率、镜像挂载状态等）
type EventHub struct {
	mu      sync.RWMutex
	clients map[int]chan []byte
	nextID  int
	initFn  func() map[string]any
}

func NewEventHub(initFn func() map[string]any) *EventHub {
	return &EventHub{
		clients: make(map[int]chan []byte),
		initFn:  initFn,
	}
}

func (h *EventHub) Broadcast(eventType string, data any) {
	raw, err := json.Marshal(EventMessage{
		Type: eventType,
		Data: data,
	})
	if err != nil {
		return
	}
	h.mu.RLock()
	for _, ch := range h.clients {
		select {
		case ch <- raw:
		default:
			// 若某标签页长期挂起未消费，丢弃最旧一条保留最新状态
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- raw:
			default:
			}
		}
	}
	h.mu.RUnlock()
}

func (h *EventHub) Handler() gin.HandlerFunc {
	return func(c *gin.Context) {
		conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if tc, ok := conn.UnderlyingConn().(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}

		rev, _ := c.Value("share_revocations").(*share.Revocations)
		cleanup := share.WatchConn(c.GetString("share_id"), rev, conn)
		defer cleanup()

		ch := make(chan []byte, 16)
		h.mu.Lock()
		h.nextID++
		id := h.nextID
		h.clients[id] = ch
		h.mu.Unlock()

		defer func() {
			h.mu.Lock()
			delete(h.clients, id)
			h.mu.Unlock()
		}()

		if h.initFn != nil {
			if snap := h.initFn(); snap != nil {
				if raw, err := json.Marshal(EventMessage{Type: "init", Data: snap}); err == nil {
					ch <- raw
				}
			}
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
			case msg := <-ch:
				_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
				if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
					return
				}
			}
		}
	}
}
