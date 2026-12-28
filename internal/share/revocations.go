package share

import "sync"

// Revocations 分享撤销事件广播。WS 处理器可订阅某个 share_id，
// 当该分享被删除/撤销时收到关闭信号。
type Revocations struct {
	mu      sync.Mutex
	subs    map[string]map[int]chan struct{}
	nextID  int
}

func NewRevocations() *Revocations {
	return &Revocations{subs: make(map[string]map[int]chan struct{})}
}

// Subscribe 订阅指定 share_id 的撤销事件。
// 返回只读 chan（撤销时关闭）和 unsub 函数。
func (r *Revocations) Subscribe(shareID string) (<-chan struct{}, func()) {
	if shareID == "" {
		ch := make(chan struct{})
		return ch, func() {}
	}
	ch := make(chan struct{})
	r.mu.Lock()
	m, ok := r.subs[shareID]
	if !ok {
		m = make(map[int]chan struct{})
		r.subs[shareID] = m
	}
	r.nextID++
	id := r.nextID
	m[id] = ch
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if m, ok := r.subs[shareID]; ok {
			delete(m, id)
			if len(m) == 0 {
				delete(r.subs, shareID)
			}
		}
	}
}

// Revoke 广播撤销事件。
func (r *Revocations) Revoke(shareID string) {
	r.mu.Lock()
	m := r.subs[shareID]
	delete(r.subs, shareID)
	r.mu.Unlock()
	for _, ch := range m {
		close(ch)
	}
}
