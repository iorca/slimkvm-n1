//go:build !linux

package vmedia

import "fmt"

type ReadFunc func(offset int64, length int) ([]byte, error)
type WriteFunc func(offset int64, data []byte) error
type FlushFunc func() error

type NBDServer struct{}

func NewNBDServer(gadgetLun string) *NBDServer { return &NBDServer{} }
func (s *NBDServer) Start(name string, size int64, readFunc ReadFunc) (string, error) {
	return "", fmt.Errorf("NBD not supported on this platform")
}
func (s *NBDServer) StartReadWrite(size int64, readFunc ReadFunc, writeFunc WriteFunc, flushFunc FlushFunc) (string, error) {
	return "", fmt.Errorf("NBD not supported on this platform")
}
func (s *NBDServer) RefreshMedia() error { return fmt.Errorf("NBD not supported on this platform") }
func (s *NBDServer) SyncCache()          {}
func (s *NBDServer) Stop() error         { return nil }
func (s *NBDServer) IsRunning() bool     { return false }
func (s *NBDServer) Device() string      { return "" }
