package ws

import (
	"encoding/json"
	"log"
	"net"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/slimkvm/slimkvm/internal/hid"
	"github.com/slimkvm/slimkvm/internal/share"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

// Message 是WebSocket HID控制消息的通用格式
type Message struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type KeyEvent struct {
	Modifiers byte   `json:"modifiers"`
	Key       byte   `json:"key"`
	Keys      []byte `json:"keys,omitempty"`
}

type MouseMoveEvent struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	Buttons byte `json:"buttons"`
}

type MouseRelEvent struct {
	DX      int  `json:"dx"`
	DY      int  `json:"dy"`
	Buttons byte `json:"buttons"`
}

type MouseClickEvent struct {
	Button  byte  `json:"button"`
	Pressed bool  `json:"pressed"`
	X       *int  `json:"x,omitempty"`
	Y       *int  `json:"y,omitempty"`
	Buttons *byte `json:"buttons,omitempty"`
}

type ScrollEvent struct {
	Delta int  `json:"delta"`
	X     *int `json:"x,omitempty"`
	Y     *int `json:"y,omitempty"`
}

type ClipboardEvent struct {
	Text string `json:"text"`
}

// HIDHandler 处理HID WebSocket连接
func HIDHandler(kb *hid.Keyboard, mouse *hid.Mouse) gin.HandlerFunc {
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

		var currentButtons byte
		var lastX, lastY int

		// 连接断开时释放可能仍按住的鼠标按键，防止拖拽中断后按键卡死
		defer func() {
			if currentButtons != 0 && mouse != nil {
				if mouse.IsAbsolute() {
					_ = mouse.MoveAbsolute(0, lastX, lastY, 0)
				} else {
					_ = mouse.MoveRelative(0, 0, 0, 0)
				}
			}
		}()

		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}

			var msg Message
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}

			switch msg.Type {
			case "keydown":
				if kb == nil {
					continue
				}
				var evt KeyEvent
				if err := json.Unmarshal(msg.Data, &evt); err != nil {
					continue
				}
				keys := evt.Keys
				if len(keys) == 0 && evt.Key != 0 {
					keys = []byte{evt.Key}
				}
				if err := kb.SendKey(evt.Modifiers, keys); err != nil {
					log.Printf("keyboard send: %v", err)
				}

			case "keyup":
				if kb == nil {
					continue
				}
				if err := kb.Release(); err != nil {
					log.Printf("keyboard release: %v", err)
				}

			case "mousemove":
				if mouse == nil {
					continue
				}
				var evt MouseMoveEvent
				if err := json.Unmarshal(msg.Data, &evt); err != nil {
					continue
				}
				lastX = clamp(evt.X, 0, 32767)
				lastY = clamp(evt.Y, 0, 32767)
				currentButtons = evt.Buttons
				if mouse.IsAbsolute() {
					_ = mouse.MoveAbsolute(currentButtons, lastX, lastY, 0)
				}

			case "mousemoverel":
				if mouse == nil {
					continue
				}
				var evt MouseRelEvent
				if err := json.Unmarshal(msg.Data, &evt); err != nil {
					continue
				}
				currentButtons = evt.Buttons
				_ = mouse.MoveRelative(currentButtons, evt.DX, evt.DY, 0)

			case "mousebutton":
				if mouse == nil {
					continue
				}
				var evt MouseClickEvent
				if err := json.Unmarshal(msg.Data, &evt); err != nil {
					continue
				}
				if evt.X != nil {
					lastX = clamp(*evt.X, 0, 32767)
				}
				if evt.Y != nil {
					lastY = clamp(*evt.Y, 0, 32767)
				}
				if evt.Buttons != nil {
					currentButtons = *evt.Buttons
				} else if evt.Pressed {
					currentButtons |= evt.Button
				} else {
					currentButtons &^= evt.Button
				}
				if mouse.IsAbsolute() {
					_ = mouse.MoveAbsolute(currentButtons, lastX, lastY, 0)
				} else {
					_ = mouse.MoveRelative(currentButtons, 0, 0, 0)
				}

			case "scroll":
				if mouse == nil {
					continue
				}
				var evt ScrollEvent
				if err := json.Unmarshal(msg.Data, &evt); err != nil {
					continue
				}
				if evt.X != nil {
					lastX = clamp(*evt.X, 0, 32767)
				}
				if evt.Y != nil {
					lastY = clamp(*evt.Y, 0, 32767)
				}
				wheel := int8(clamp(evt.Delta, -127, 127))
				if mouse.IsAbsolute() {
					_ = mouse.MoveAbsolute(currentButtons, lastX, lastY, wheel)
				} else {
					_ = mouse.MoveRelative(currentButtons, 0, 0, wheel)
				}

			case "clipboard":
				if kb == nil {
					continue
				}
				var evt ClipboardEvent
				if err := json.Unmarshal(msg.Data, &evt); err != nil {
					continue
				}
				go func(text string) {
					if err := kb.SendText(text); err != nil {
						log.Printf("clipboard paste: %v", err)
					}
				}(evt.Text)
			}
		}
	}
}

func clamp(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
