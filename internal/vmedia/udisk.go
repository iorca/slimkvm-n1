package vmedia

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/slimkvm/slimkvm/internal/api"
	"github.com/slimkvm/slimkvm/internal/share"
)

const (
	udiskOpReadReq   byte = 0x01
	udiskOpWriteReq  byte = 0x02
	udiskOpFlushReq  byte = 0x03
	udiskOpReadResp  byte = 0x81
	udiskOpWriteAck  byte = 0x82
	udiskOpFlushAck  byte = 0x83
	maxUDiskSizeBytes     = 64 * 1024 * 1024 * 1024 // 最高支持 64 GiB 稀疏虚拟 U 盘
)

type udiskReply struct {
	status byte
	data   []byte
}

type UDiskMountReq struct {
	Label string `json:"label"`
	Size  int64  `json:"size"`
}

// UDiskHandler 管理在线双向共享虚拟 U 盘 (lun.1) 的二进制 NBD WebSocket 会话
type UDiskHandler struct {
	nbd       *NBDServer
	mu        sync.Mutex
	wsConn    *safeWSConn
	label     string
	size      int64
	onChange  func(mounted bool, label string, size int64, device string)
	pending   sync.Map // uint32 reqID -> chan udiskReply
	requestID atomic.Uint32
}

func NewUDiskHandler(nbd *NBDServer) *UDiskHandler {
	return &UDiskHandler{nbd: nbd}
}

func (h *UDiskHandler) SetOnChange(fn func(mounted bool, label string, size int64, device string)) {
	h.mu.Lock()
	h.onChange = fn
	h.mu.Unlock()
}

func (h *UDiskHandler) notifyChange(mounted bool, label string, size int64, device string) {
	h.mu.Lock()
	if mounted {
		h.label = label
		h.size = size
	} else {
		h.label = ""
		h.size = 0
	}
	cb := h.onChange
	h.mu.Unlock()
	if cb != nil {
		cb(mounted, label, size, device)
	}
}

func (h *UDiskHandler) CurrentStatus() (bool, string, int64, string) {
	running := h.nbd.IsRunning()
	dev := h.nbd.Device()
	h.mu.Lock()
	label := h.label
	size := h.size
	h.mu.Unlock()
	if !running {
		label = ""
		size = 0
		dev = ""
	}
	return running, label, size, dev
}

func (h *UDiskHandler) HandleWS() gin.HandlerFunc {
	return func(c *gin.Context) {
		rawConn, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		rawConn.SetReadLimit(16 * 1024 * 1024)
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

		stopSync := make(chan struct{})
		go func() {
			ticker := time.NewTicker(1500 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stopSync:
					return
				case <-ticker.C:
					// 定期触发 /dev/nbdX 脏页刷写，使被控端写入的文件在 1.5s 内实时浮现于前端列表
					h.nbd.SyncCache()
				}
			}
		}()

		defer func() {
			close(stopSync)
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
					h.notifyChange(false, "", 0, "")
				}
			}
			_ = sc.Close()
		}()

		rev, _ := c.Value("share_revocations").(*share.Revocations)
		cleanup := share.WatchConn(c.GetString("share_id"), rev, rawConn)
		defer cleanup()

		for {
			msgType, raw, err := rawConn.ReadMessage()
			if err != nil {
				return
			}

			if msgType == websocket.BinaryMessage {
				// 二进制响应头: [op:1][reqID:4][status:1][payload...]
				if len(raw) < 6 {
					continue
				}
				op := raw[0]
				if op != udiskOpReadResp && op != udiskOpWriteAck && op != udiskOpFlushAck {
					continue
				}
				reqID := binary.BigEndian.Uint32(raw[1:5])
				status := raw[5]
				var payload []byte
				if op == udiskOpReadResp && len(raw) > 6 {
					payload = make([]byte, len(raw)-6)
					copy(payload, raw[6:])
				}
				if ch, ok := h.pending.Load(reqID); ok {
					select {
					case ch.(chan udiskReply) <- udiskReply{status: status, data: payload}:
					default:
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
				dataCopy := append(json.RawMessage(nil), msg.Data...)
				go h.handleMount(sc, dataCopy)
			case "refresh":
				go func() {
					if err := h.nbd.RefreshMedia(); err != nil {
						h.sendStatus(sc, "error", err.Error(), "")
						return
					}
					h.sendStatus(sc, "refreshed", "", h.nbd.Device())
				}()
			case "sync":
				go func() {
					h.nbd.SyncCache()
					h.sendStatus(sc, "synced", "", h.nbd.Device())
				}()
			case "unmount":
				go func() {
					_ = h.nbd.Stop()
					h.notifyChange(false, "", 0, "")
					h.sendStatus(sc, "unmounted", "", "")
				}()
			}
		}
	}
}

func (h *UDiskHandler) roundTrip(op byte, offset int64, length int, payload []byte) (udiskReply, error) {
	reqID := h.requestID.Add(1)
	ch := make(chan udiskReply, 1)
	h.pending.Store(reqID, ch)
	defer h.pending.Delete(reqID)

	h.mu.Lock()
	ws := h.wsConn
	h.mu.Unlock()
	if ws == nil {
		return udiskReply{}, fmt.Errorf("no udisk websocket connection")
	}

	pkt := make([]byte, 17+len(payload))
	pkt[0] = op
	binary.BigEndian.PutUint32(pkt[1:5], reqID)
	binary.BigEndian.PutUint64(pkt[5:13], uint64(offset))
	binary.BigEndian.PutUint32(pkt[13:17], uint32(length))
	if len(payload) > 0 {
		copy(pkt[17:], payload)
	}

	if err := ws.WriteBinary(pkt); err != nil {
		return udiskReply{}, err
	}

	select {
	case rep := <-ch:
		if rep.status != 0 {
			return rep, fmt.Errorf("browser udisk error status=%d", rep.status)
		}
		return rep, nil
	case <-time.After(20 * time.Second):
		return udiskReply{}, fmt.Errorf("browser udisk timeout")
	}
}

func (h *UDiskHandler) handleMount(sc *safeWSConn, data json.RawMessage) {
	var req UDiskMountReq
	if err := json.Unmarshal(data, &req); err != nil {
		h.sendStatus(sc, "error", "invalid udisk mount request", "")
		return
	}
	if req.Size < 4*1024*1024 || req.Size > maxUDiskSizeBytes {
		h.sendStatus(sc, "error", "invalid udisk size", "")
		return
	}
	if req.Label == "" {
		req.Label = "SLIMKVM"
	}

	_ = h.nbd.Stop()

	readFunc := func(offset int64, length int) ([]byte, error) {
		rep, err := h.roundTrip(udiskOpReadReq, offset, length, nil)
		if err != nil {
			return nil, err
		}
		return rep.data, nil
	}

	writeFunc := func(offset int64, buf []byte) error {
		_, err := h.roundTrip(udiskOpWriteReq, offset, len(buf), buf)
		return err
	}

	flushFunc := func() error {
		_, err := h.roundTrip(udiskOpFlushReq, 0, 0, nil)
		return err
	}

	dev, err := h.nbd.StartReadWrite(req.Size, readFunc, writeFunc, flushFunc)
	if err != nil {
		log.Printf("udisk: nbd start failed: %v", err)
		h.notifyChange(false, "", 0, "")
		h.sendStatus(sc, "error", err.Error(), "")
		return
	}

	log.Printf("udisk: 双向共享虚拟U盘已挂载 %s (%d bytes) -> %s", req.Label, req.Size, dev)
	h.notifyChange(true, req.Label, req.Size, dev)
	h.sendStatus(sc, "mounted", req.Label, dev)
}

func (h *UDiskHandler) sendStatus(sc *safeWSConn, status, message, device string) {
	statusMsg := StatusMsg{Status: status, Message: message, Device: device}
	data, _ := json.Marshal(statusMsg)
	msg, _ := json.Marshal(WSMessage{Type: "status", Data: data})
	_ = sc.WriteText(msg)
}

func (h *UDiskHandler) GetStatus() gin.HandlerFunc {
	return func(c *gin.Context) {
		running, label, size, dev := h.CurrentStatus()
		api.OK(c, gin.H{
			"mounted": running,
			"label":   label,
			"size":    size,
			"device":  dev,
		})
	}
}

func (h *UDiskHandler) HandleUnmount() gin.HandlerFunc {
	return func(c *gin.Context) {
		_ = h.nbd.Stop()
		h.mu.Lock()
		ws := h.wsConn
		h.mu.Unlock()
		h.notifyChange(false, "", 0, "")
		if ws != nil {
			h.sendStatus(ws, "unmounted", "", "")
		}
		api.OK(c, gin.H{"ok": true})
	}
}
