package vmedia

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/slimkvm/slimkvm/internal/api"
	"github.com/slimkvm/slimkvm/internal/share"
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  256 * 1024,
	WriteBufferSize: 16 * 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// safeWSConn 封装带写互斥锁的 WebSocket 连接，防止 NBD 并发读请求与状态推送触发 gorilla/websocket 并发写 panic
type safeWSConn struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
}

func (sc *safeWSConn) WriteText(b []byte) error {
	sc.writeMu.Lock()
	defer sc.writeMu.Unlock()
	_ = sc.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return sc.conn.WriteMessage(websocket.TextMessage, b)
}

func (sc *safeWSConn) WriteBinary(b []byte) error {
	sc.writeMu.Lock()
	defer sc.writeMu.Unlock()
	_ = sc.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return sc.conn.WriteMessage(websocket.BinaryMessage, b)
}

func (sc *safeWSConn) Close() error {
	return sc.conn.Close()
}

// WSMessage 是浏览器和后端之间的通信消息
type WSMessage struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type MountRequest struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type ReadReq struct {
	ID     string `json:"id"`
	NumID  uint32 `json:"num_id"`
	Offset int64  `json:"offset"`
	Length int    `json:"length"`
}

type ReadResp struct {
	ID   string `json:"id"`
	Data []byte `json:"data"`
}

type StatusMsg struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Device  string `json:"device,omitempty"`
}

// VMediaHandler 管理在线挂载的WebSocket连接
type VMediaHandler struct {
	nbd         *NBDServer
	mu          sync.Mutex
	wsConn      *safeWSConn
	mountedName string
	onChange    func(mounted bool, name, device string)
	pending     sync.Map // string id ("r123") -> chan []byte
	pendingNum  sync.Map // uint32 num_id -> chan []byte
	requestID   atomic.Uint32
}

func NewVMediaHandler(nbd *NBDServer) *VMediaHandler {
	return &VMediaHandler{nbd: nbd}
}

func (h *VMediaHandler) SetOnChange(fn func(mounted bool, name, device string)) {
	h.mu.Lock()
	h.onChange = fn
	h.mu.Unlock()
}

func (h *VMediaHandler) notifyChange(mounted bool, name, device string) {
	h.mu.Lock()
	if mounted {
		h.mountedName = name
	} else {
		h.mountedName = ""
	}
	cb := h.onChange
	h.mu.Unlock()
	if cb != nil {
		cb(mounted, name, device)
	}
}

func (h *VMediaHandler) CurrentStatus() (bool, string, string) {
	running := h.nbd.IsRunning()
	dev := h.nbd.Device()
	h.mu.Lock()
	name := h.mountedName
	h.mu.Unlock()
	if !running {
		name = ""
		dev = ""
	}
	return running, name, dev
}

// HandleWS 处理在线挂载的WebSocket连接
func (h *VMediaHandler) HandleWS() gin.HandlerFunc {
	return func(c *gin.Context) {
		rawConn, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		if tc, ok := rawConn.UnderlyingConn().(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		sc := &safeWSConn{conn: rawConn}

		h.mu.Lock()
		if h.wsConn != nil {
			_ = h.wsConn.Close()
		}
		h.wsConn = sc
		h.mu.Unlock()

		defer func() {
			h.mu.Lock()
			isActive := h.wsConn == sc
			if isActive {
				h.wsConn = nil
			}
			h.mu.Unlock()
			if isActive {
				wasRunning := h.nbd.IsRunning()
				_ = h.nbd.Stop()
				if wasRunning {
					h.notifyChange(false, "", "")
				}
			}
			_ = sc.Close()
		}()

		rev, _ := c.Value("share_revocations").(*share.Revocations)
		cleanup := share.WatchConn(c.GetString("share_id"), rev, rawConn)
		defer cleanup()

		// 读取消息循环（同时支持二进制极速 read_response 与 JSON 控制消息）
		for {
			msgType, raw, err := rawConn.ReadMessage()
			if err != nil {
				return
			}

			if msgType == websocket.BinaryMessage {
				// 二进制帧格式: [4字节大端 uint32 num_id] + [原始扇区字节]，零 JSON 膨胀
				if len(raw) >= 4 {
					numID := binary.BigEndian.Uint32(raw[0:4])
					payload := make([]byte, len(raw)-4)
					copy(payload, raw[4:])
					if ch, ok := h.pendingNum.Load(numID); ok {
						select {
						case ch.(chan []byte) <- payload:
						default:
						}
					}
				}
				continue
			}

			var msg WSMessage
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}

			switch msg.Type {
			case "mount":
				// 异步启动挂载，防止内核 udev/mass_storage 在挂载瞬间读第 0 扇区时阻塞本 ReadMessage 循环导致 10s 超时死锁
				dataCopy := append(json.RawMessage(nil), msg.Data...)
				go h.handleMount(sc, dataCopy)
			case "read_response":
				h.handleReadResponse(msg.Data)
			case "unmount":
				go func() {
					_ = h.nbd.Stop()
					h.notifyChange(false, "", "")
					h.sendStatus(sc, "unmounted", "", "")
				}()
			}
		}
	}
}

func (h *VMediaHandler) handleMount(sc *safeWSConn, data json.RawMessage) {
	var req MountRequest
	if err := json.Unmarshal(data, &req); err != nil {
		h.sendStatus(sc, "error", "invalid mount request", "")
		return
	}

	_ = h.nbd.Stop()

	readFunc := func(offset int64, length int) ([]byte, error) {
		numID := h.requestID.Add(1)
		id := fmt.Sprintf("r%d", numID)

		ch := make(chan []byte, 1)
		h.pending.Store(id, ch)
		h.pendingNum.Store(numID, ch)
		defer func() {
			h.pending.Delete(id)
			h.pendingNum.Delete(numID)
		}()

		readReq := ReadReq{ID: id, NumID: numID, Offset: offset, Length: length}
		reqData, _ := json.Marshal(readReq)

		h.mu.Lock()
		ws := h.wsConn
		h.mu.Unlock()
		if ws == nil {
			return nil, fmt.Errorf("no websocket connection")
		}

		msgBytes, _ := json.Marshal(WSMessage{
			Type: "read_request",
			Data: reqData,
		})
		if err := ws.WriteText(msgBytes); err != nil {
			return nil, err
		}

		select {
		case respData := <-ch:
			if respData == nil {
				return nil, fmt.Errorf("read error from browser")
			}
			return respData, nil
		case <-time.After(15 * time.Second):
			return nil, fmt.Errorf("read timeout from browser")
		}
	}

	dev, err := h.nbd.Start(req.Name, req.Size, readFunc)
	if err != nil {
		log.Printf("vmedia: nbd start failed: %v", err)
		h.notifyChange(false, "", "")
		h.sendStatus(sc, "error", err.Error(), "")
		return
	}

	log.Printf("vmedia: 在线镜像已挂载 %s (%d bytes) -> %s", req.Name, req.Size, dev)
	h.notifyChange(true, req.Name, dev)
	h.sendStatus(sc, "mounted", req.Name, dev)
}

func (h *VMediaHandler) handleReadResponse(data json.RawMessage) {
	var resp ReadResp
	if err := json.Unmarshal(data, &resp); err != nil {
		return
	}
	if ch, ok := h.pending.Load(resp.ID); ok {
		select {
		case ch.(chan []byte) <- resp.Data:
		default:
		}
	}
}

func (h *VMediaHandler) sendStatus(sc *safeWSConn, status, message, device string) {
	statusMsg := StatusMsg{Status: status, Message: message, Device: device}
	data, _ := json.Marshal(statusMsg)
	msg, _ := json.Marshal(WSMessage{Type: "status", Data: data})
	_ = sc.WriteText(msg)
}

// GetStatus 返回当前状态的 REST handler
func (h *VMediaHandler) GetStatus() gin.HandlerFunc {
	return func(c *gin.Context) {
		running, name, dev := h.CurrentStatus()
		api.OK(c, gin.H{
			"online_mounted": running,
			"name":           name,
			"device":         dev,
		})
	}
}

// HandleUnmount 允许任意有权限的标签页通过 REST 触发在线镜像卸载，并同步通知持有文件的标签页
func (h *VMediaHandler) HandleUnmount() gin.HandlerFunc {
	return func(c *gin.Context) {
		_ = h.nbd.Stop()
		h.mu.Lock()
		ws := h.wsConn
		h.mu.Unlock()
		h.notifyChange(false, "", "")
		if ws != nil {
			h.sendStatus(ws, "unmounted", "", "")
		}
		api.OK(c, gin.H{"ok": true})
	}
}
