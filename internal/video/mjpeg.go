package video

import (
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/slimkvm/slimkvm/internal/share"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 128 * 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// MJPEGHandler 处理MJPEG over WebSocket连接（支持零堆积 ACK 流控）
func MJPEGHandler(sm *StreamManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		// 降低 TCP 发送缓冲区大小并开启 TCP_NODELAY，避免内核队列积压过期视频帧
		if tc, ok := conn.UnderlyingConn().(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetWriteBuffer(64 * 1024)
		}

		rev, _ := c.Value("share_revocations").(*share.Revocations)
		cleanup := share.WatchConn(c.GetString("share_id"), rev, conn)
		defer cleanup()

		ackCh := make(chan struct{}, 1)
		var ackEnabled atomic.Bool

		// 读取客户端 ACK ('a')、握手 ('h') 及关闭消息的 goroutine
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				_, msg, err := conn.ReadMessage()
				if err != nil {
					return
				}
				ackEnabled.Store(true)
				// 'h' 仅启用流控但不预充信用，保证严格 1-in-flight 零积压
				if len(msg) > 0 && msg[0] == 'h' {
					continue
				}
				select {
				case ackCh <- struct{}{}:
				default:
				}
			}
		}()

		const ackTimeout = 120 * time.Millisecond
		var lastSeq uint64

		for {
			frame, seq, ok := sm.WaitNextFrame(done, lastSeq)
			if !ok {
				return
			}
			lastSeq = seq

			// 发帧前清空残留 ACK，保证等待的是本帧渲染完成后返回的 ACK
			select {
			case <-ackCh:
			default:
			}

			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				return
			}

			if ackEnabled.Load() {
				t := time.NewTimer(ackTimeout)
				select {
				case <-done:
					t.Stop()
					return
				case <-ackCh:
					t.Stop()
				case <-t.C:
				}
			}
		}
	}
}
