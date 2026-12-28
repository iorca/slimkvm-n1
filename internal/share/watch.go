package share

import "io"

// WatchConn 订阅指定 share_id 的撤销事件；收到后关闭 conn。
// 若 shareID == "" 或 rev == nil，返回空 cleanup，不做任何事。
// WS 处理器在升级成功后调用一次，并在退出循环时 defer cleanup()。
func WatchConn(shareID string, rev *Revocations, conn io.Closer) func() {
	if shareID == "" || rev == nil {
		return func() {}
	}
	ch, unsub := rev.Subscribe(shareID)
	done := make(chan struct{})
	go func() {
		select {
		case <-ch:
			_ = conn.Close()
		case <-done:
		}
	}()
	return func() {
		close(done)
		unsub()
	}
}
