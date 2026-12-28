package video

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/pion/webrtc/v3"
	"github.com/pion/webrtc/v3/pkg/media"
)

type SDPRequest struct {
	SDP  string `json:"sdp"`
	Type string `json:"type"`
}

type SDPResponse struct {
	SDP  string `json:"sdp"`
	Type string `json:"type"`
}

type ICECandidate struct {
	Candidate     string `json:"candidate"`
	SDPMid        string `json:"sdpMid"`
	SDPMLineIndex uint16 `json:"sdpMLineIndex"`
}

// WebRTCManager 基于共享 H264Broadcaster 提供真 H.264 WebRTC 实时流（离线局域网秒连）
type WebRTCManager struct {
	h264 *H264Broadcaster
}

func NewWebRTCManager(h264 *H264Broadcaster) *WebRTCManager {
	return &WebRTCManager{h264: h264}
}

func (wm *WebRTCManager) HandleOffer() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req SDPRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid SDP"})
			return
		}

		// 不依赖外网 STUN，确保内网/无外网环境下毫秒级完成 ICE gathering
		pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		videoTrack, err := webrtc.NewTrackLocalStaticSample(
			webrtc.RTPCodecCapability{
				MimeType:    webrtc.MimeTypeH264,
				ClockRate:   90000,
				SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42c01f",
			},
			"video", "slimkvm",
		)
		if err != nil {
			pc.Close()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		if _, err = pc.AddTrack(videoTrack); err != nil {
			pc.Close()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		offer := webrtc.SessionDescription{
			Type: webrtc.SDPTypeOffer,
			SDP:  req.SDP,
		}
		if err := pc.SetRemoteDescription(offer); err != nil {
			pc.Close()
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		answer, err := pc.CreateAnswer(nil)
		if err != nil {
			pc.Close()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		gatherComplete := webrtc.GatheringCompletePromise(pc)
		if err := pc.SetLocalDescription(answer); err != nil {
			pc.Close()
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		<-gatherComplete

		_, cl, unsub := wm.h264.Subscribe()
		ctx, cancel := context.WithCancel(context.Background())
		var closeOnce sync.Once
		cleanup := func() {
			closeOnce.Do(func() {
				cancel()
				unsub()
				_ = pc.Close()
			})
		}

		pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
			log.Printf("WebRTC连接状态: %s", state.String())
			switch state {
			case webrtc.PeerConnectionStateConnected:
				// DTLS/SRTP 握手完成后立即强制补发一帧 IDR，消除握手期间丢首帧导致的数秒黑屏等待
				cl.needsIDR.Store(true)
				wm.h264.RequestIDR()
			case webrtc.PeerConnectionStateClosed,
				webrtc.PeerConnectionStateFailed,
				webrtc.PeerConnectionStateDisconnected:
				cleanup()
			}
		})

		go wm.pushFrames(ctx, cl, videoTrack, cleanup)

		c.JSON(http.StatusOK, SDPResponse{
			SDP:  pc.LocalDescription().SDP,
			Type: pc.LocalDescription().Type.String(),
		})
	}
}

func (wm *WebRTCManager) pushFrames(ctx context.Context, cl *h264Client, track *webrtc.TrackLocalStaticSample, cleanup func()) {
	defer cleanup()

	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-cl.ch:
			if err := track.WriteSample(media.Sample{
				Data:     frame.AU,
				Duration: frame.Duration,
			}); err != nil {
				return
			}
		}
	}
}

func (wm *WebRTCManager) HandleCandidate() gin.HandlerFunc {
	return func(c *gin.Context) {
		var candidate ICECandidate
		if err := json.NewDecoder(c.Request.Body).Decode(&candidate); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid candidate"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}
