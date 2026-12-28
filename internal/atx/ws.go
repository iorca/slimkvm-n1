package atx

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/slimkvm/slimkvm/internal/share"
)

var wsUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

type LEDState struct {
	PowerLED bool `json:"power_led"`
	HddLED   bool `json:"hdd_led"`
}

// LEDReader 是读取 LED 状态的函数类型
type LEDReader func() (power bool, hdd bool, err error)

// WSHandler 通过 WebSocket 实时推送 LED 状态
func WSHandler(readLED LEDReader, intervalMs int) gin.HandlerFunc {
	return func(c *gin.Context) {
		conn, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		// 分享 token：订阅撤销事件，撤销时立即关闭连接
		rev, _ := c.Value("share_revocations").(*share.Revocations)
		cleanup := share.WatchConn(c.GetString("share_id"), rev, conn)
		defer cleanup()

		var mu sync.Mutex
		done := make(chan struct{})

		// 读取客户端消息（检测断开）
		go func() {
			defer close(done)
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}()

		var lastState LEDState
		first := true
		ticker := time.NewTicker(time.Duration(intervalMs) * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				power, hdd, err := readLED()
				if err != nil {
					continue
				}

				state := LEDState{PowerLED: power, HddLED: hdd}

				// 只在状态变化时推送（首次必推）
				if !first && state == lastState {
					continue
				}
				first = false
				lastState = state

				data, _ := json.Marshal(state)
				mu.Lock()
				err = conn.WriteMessage(websocket.TextMessage, data)
				mu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}
}
