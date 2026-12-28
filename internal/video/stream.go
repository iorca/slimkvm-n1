package video

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// FrameSource 是视频帧的抽象接口
type FrameSource interface {
	Start(ctx context.Context) error
	FrameChan() <-chan []byte
	Close() error
}

// StreamManager 从一个FrameSource读帧，分发给多个订阅者
type StreamManager struct {
	source  FrameSource
	mu      sync.RWMutex
	clients map[string]chan []byte
	nextID  int
	quality int
	fps     int

	// 零队列最新帧广播（专供低延迟 MJPEG 拉取，彻底消除 channel 排队延迟）
	latestMu    sync.Mutex
	latestCond  *sync.Cond
	latestFrame []byte
	latestSeq   uint64
	closed      bool
}

func NewStreamManager(source FrameSource, fps int) *StreamManager {
	sm := &StreamManager{
		source:  source,
		clients: make(map[string]chan []byte),
		quality: 80,
		fps:     fps,
	}
	sm.latestCond = sync.NewCond(&sm.latestMu)
	return sm
}

func (sm *StreamManager) Start(ctx context.Context) error {
	if err := sm.source.Start(ctx); err != nil {
		return err
	}
	go sm.distribute(ctx)
	return nil
}

func (sm *StreamManager) distribute(ctx context.Context) {
	defer func() {
		sm.latestMu.Lock()
		sm.closed = true
		sm.latestCond.Broadcast()
		sm.latestMu.Unlock()
	}()

	frameCh := sm.source.FrameChan()
	nextDue := time.Time{}
	lastFPS := 0

	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-frameCh:
			if !ok {
				return
			}
			now := time.Now()
			sm.mu.RLock()
			fps := sm.fps
			sm.mu.RUnlock()
			if fps != lastFPS {
				nextDue = time.Time{}
				lastFPS = fps
			}
			// 锁相累加帧率限频（Phase-Locked Decimator）：
			// 1. 容差上限锁在 <=3ms（严格小于 60Hz 半周期 8.3ms），杜绝 CPU 负载下奇数帧延迟唤醒被误放行；
			// 2. nextDue 按固定周期步进而非 now+interval，彻底消除协程调度抖动引发的相位漂移与连丢双帧（24fps 抽帧现象）。
			if fps > 0 {
				interval := time.Second / time.Duration(fps)
				tolerance := interval / 6
				if tolerance > 3*time.Millisecond {
					tolerance = 3 * time.Millisecond
				}
				if !nextDue.IsZero() && now.Add(tolerance).Before(nextDue) {
					continue
				}
				if nextDue.IsZero() || now.Sub(nextDue) > interval {
					nextDue = now.Add(interval)
				} else {
					nextDue = nextDue.Add(interval)
				}
			}

			// 更新零队列最新帧并立即唤醒所有等待中的 MJPEG 连接
			sm.latestMu.Lock()
			sm.latestFrame = frame
			sm.latestSeq++
			sm.latestCond.Broadcast()
			sm.latestMu.Unlock()

			sm.mu.RLock()
			for _, ch := range sm.clients {
				select {
				case ch <- frame:
				default:
					// 客户端来不及消费，丢弃旧帧
					select {
					case <-ch:
					default:
					}
					select {
					case ch <- frame:
					default:
					}
				}
			}
			sm.mu.RUnlock()
		}
	}
}

// WaitNextFrame 阻塞直到有比 lastSeq 更新的视频帧到达（零缓冲队列，始终返回最新一帧）
func (sm *StreamManager) WaitNextFrame(done <-chan struct{}, lastSeq uint64) ([]byte, uint64, bool) {
	// 当 done 关闭时唤醒 Wait
	stopWake := make(chan struct{})
	go func() {
		select {
		case <-done:
			sm.latestMu.Lock()
			sm.latestCond.Broadcast()
			sm.latestMu.Unlock()
		case <-stopWake:
		}
	}()
	defer close(stopWake)

	sm.latestMu.Lock()
	defer sm.latestMu.Unlock()
	for sm.latestSeq == lastSeq && !sm.closed {
		select {
		case <-done:
			return nil, lastSeq, false
		default:
		}
		sm.latestCond.Wait()
	}
	if sm.closed {
		return nil, lastSeq, false
	}
	select {
	case <-done:
		return nil, lastSeq, false
	default:
	}
	return sm.latestFrame, sm.latestSeq, true
}

type Subscription struct {
	ID     string
	C      <-chan []byte
	cancel func()
}

func (sm *StreamManager) Subscribe() *Subscription {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	sm.nextID++
	id := fmt.Sprintf("client-%d", sm.nextID)
	ch := make(chan []byte, 1)
	sm.clients[id] = ch

	return &Subscription{
		ID: id,
		C:  ch,
		cancel: func() {
			sm.mu.Lock()
			delete(sm.clients, id)
			sm.mu.Unlock()
		},
	}
}

func (sm *StreamManager) SetFPS(fps int) {
	sm.mu.Lock()
	sm.fps = fps
	sm.mu.Unlock()
}

func (sm *StreamManager) GetFPS() int {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.fps
}

// Snapshot 抓取下一帧（JPEG 字节）。timeout 内拿不到帧返回错误。
func (sm *StreamManager) Snapshot(timeout time.Duration) ([]byte, error) {
	sub := sm.Subscribe()
	defer sub.cancel()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case f, ok := <-sub.C:
		if !ok {
			return nil, fmt.Errorf("stream closed")
		}
		return f, nil
	case <-t.C:
		return nil, fmt.Errorf("snapshot timeout")
	}
}

func (sm *StreamManager) Close() error {
	return sm.source.Close()
}
