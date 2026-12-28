//go:build linux

package vmedia

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// NBD 协议常量与 Linux 块设备 ioctl 常量
const (
	NBD_REQUEST_MAGIC = 0x25609513
	NBD_REPLY_MAGIC   = 0x67446698

	NBD_CMD_READ  = 0
	NBD_CMD_WRITE = 1
	NBD_CMD_DISC  = 2
	NBD_CMD_FLUSH = 3
	NBD_CMD_TRIM  = 4

	NBD_FLAG_HAS_FLAGS  = (1 << 0)
	NBD_FLAG_READ_ONLY  = (1 << 1)
	NBD_FLAG_SEND_FLUSH = (1 << 2)

	NBD_SET_SOCK        = 0xab00
	NBD_SET_BLKSIZE     = 0xab01
	NBD_DO_IT           = 0xab03
	NBD_CLEAR_SOCK      = 0xab04
	NBD_SET_SIZE_BLOCKS = 0xab07
	NBD_DISCONNECT      = 0xab08
	NBD_SET_TIMEOUT     = 0xab09
	NBD_SET_FLAGS       = 0xab0a

	BLKROSET  = 0x125d
	BLKFLSBUF = 0x1261

	// Linux drivers/usb/gadget/function/storage_common.c (fsg_lun_open):
	// CD-ROM (cdrom=1) 要求最小 300 个 2048B 扇区 (600 KiB)，否则内核返回 -ETOOSMALL (errno 525)
	minCDROMBlocks = 300
)

var (
	nbdPoolMu  sync.Mutex
	claimedNBD = map[string]bool{}
)

func acquireFreeNBD() string {
	nbdPoolMu.Lock()
	defer nbdPoolMu.Unlock()

	scan := func() string {
		for i := 0; i < 16; i++ {
			dev := fmt.Sprintf("/dev/nbd%d", i)
			if claimedNBD[dev] {
				continue
			}
			if _, err := os.Stat(dev); err == nil {
				sizeFile := fmt.Sprintf("/sys/block/nbd%d/size", i)
				data, err := os.ReadFile(sizeFile)
				if err == nil && strings.TrimSpace(string(data)) == "0" {
					claimedNBD[dev] = true
					return dev
				}
			}
		}
		return ""
	}

	if dev := scan(); dev != "" {
		return dev
	}
	_ = exec.Command("modprobe", "nbd", "max_part=0", "nbds_max=16").Run()
	time.Sleep(400 * time.Millisecond)
	return scan()
}

func releaseClaimedNBD(dev string) {
	if dev == "" {
		return
	}
	nbdPoolMu.Lock()
	delete(claimedNBD, dev)
	nbdPoolMu.Unlock()
}

// NBDRequest 是内核发来的读写请求
type NBDRequest struct {
	Magic  uint32
	Type   uint32
	Handle [8]byte
	Offset uint64
	Length uint32
}

// ReadRequest 发给浏览器的读请求
type ReadRequest struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
	Length int    `json:"length"`
}

// ReadResponse 浏览器返回的数据
type ReadResponse struct {
	ID   string `json:"id"`
	Data []byte `json:"data"`
}

// ReadFunc / WriteFunc / FlushFunc 是与浏览器交互的块设备回调
type ReadFunc func(offset int64, length int) ([]byte, error)
type WriteFunc func(offset int64, data []byte) error
type FlushFunc func() error

// NBDServer 管理 NBD 设备，通过原生 Linux NBD ioctl 直接对接内核（支持只读 ISO/IMG 与可读写双向虚拟 U 盘）
type NBDServer struct {
	mu         sync.Mutex
	size       int64
	nbdDevice  string
	nbdFile    *os.File
	clientSock *os.File
	conn       net.Conn
	doItDone   chan struct{}
	readFunc   ReadFunc
	writeFunc  WriteFunc
	flushFunc  FlushFunc
	writable   bool
	isISO      bool
	running    bool
	gadgetLun  string
}

func NewNBDServer(gadgetLun string) *NBDServer {
	return &NBDServer{
		gadgetLun: gadgetLun,
	}
}

func nbdIoctl(fd uintptr, req uintptr, arg uintptr) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg)
	if errno != 0 {
		return errno
	}
	return nil
}

// Start 启动只读 NBD 设备（用于在线 ISO / IMG 挂载）
func (s *NBDServer) Start(name string, size int64, readFunc ReadFunc) (string, error) {
	isISO := !strings.HasSuffix(strings.ToLower(name), ".img")
	return s.startInternal(size, isISO, false, readFunc, nil, nil)
}

// StartReadWrite 启动可读写 512B 扇区 NBD 设备（用于双向共享虚拟 U 盘 lun.1）
func (s *NBDServer) StartReadWrite(size int64, readFunc ReadFunc, writeFunc WriteFunc, flushFunc FlushFunc) (string, error) {
	return s.startInternal(size, false, true, readFunc, writeFunc, flushFunc)
}

func (s *NBDServer) startInternal(size int64, isISO, writable bool, readFunc ReadFunc, writeFunc WriteFunc, flushFunc FlushFunc) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running || s.nbdFile != nil {
		s.cleanupLocked()
	}

	nbdDev := acquireFreeNBD()
	if nbdDev == "" {
		return "", fmt.Errorf("no available nbd device found")
	}

	nbdFile, err := os.OpenFile(nbdDev, os.O_RDWR, 0)
	if err != nil {
		releaseClaimedNBD(nbdDev)
		return "", fmt.Errorf("open %s: %w", nbdDev, err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		nbdFile.Close()
		releaseClaimedNBD(nbdDev)
		return "", fmt.Errorf("listen: %w", err)
	}

	type acceptRes struct {
		conn net.Conn
		err  error
	}
	accCh := make(chan acceptRes, 1)
	go func() {
		c, aerr := listener.Accept()
		listener.Close()
		accCh <- acceptRes{conn: c, err: aerr}
	}()

	clientConn, err := net.DialTimeout("tcp", listener.Addr().String(), 2*time.Second)
	if err != nil {
		listener.Close()
		nbdFile.Close()
		releaseClaimedNBD(nbdDev)
		return "", fmt.Errorf("dial loopback: %w", err)
	}
	acc := <-accCh
	if acc.err != nil {
		clientConn.Close()
		nbdFile.Close()
		releaseClaimedNBD(nbdDev)
		return "", fmt.Errorf("accept loopback: %w", acc.err)
	}

	tcpClient, ok := clientConn.(*net.TCPConn)
	if !ok {
		clientConn.Close()
		acc.conn.Close()
		nbdFile.Close()
		releaseClaimedNBD(nbdDev)
		return "", fmt.Errorf("unexpected conn type")
	}
	_ = tcpClient.SetNoDelay(true)
	if tcpServer, ok := acc.conn.(*net.TCPConn); ok {
		_ = tcpServer.SetNoDelay(true)
	}

	clientSock, err := tcpClient.File()
	clientConn.Close()
	if err != nil {
		acc.conn.Close()
		nbdFile.Close()
		releaseClaimedNBD(nbdDev)
		return "", fmt.Errorf("dup socket fd: %w", err)
	}

	blkSize := int64(512)
	if isISO {
		blkSize = 2048
	}
	blocks := (size + blkSize - 1) / blkSize
	if isISO && blocks < minCDROMBlocks {
		blocks = minCDROMBlocks
	} else if blocks <= 0 {
		blocks = 1
	}

	fd := nbdFile.Fd()
	_ = nbdIoctl(fd, NBD_CLEAR_SOCK, 0)
	if err := nbdIoctl(fd, NBD_SET_BLKSIZE, uintptr(blkSize)); err != nil {
		clientSock.Close()
		acc.conn.Close()
		nbdFile.Close()
		releaseClaimedNBD(nbdDev)
		return "", fmt.Errorf("NBD_SET_BLKSIZE: %w", err)
	}
	if err := nbdIoctl(fd, NBD_SET_SIZE_BLOCKS, uintptr(blocks)); err != nil {
		clientSock.Close()
		acc.conn.Close()
		nbdFile.Close()
		releaseClaimedNBD(nbdDev)
		return "", fmt.Errorf("NBD_SET_SIZE_BLOCKS: %w", err)
	}

	if writable {
		var roFlag int32 = 0
		_ = nbdIoctl(fd, BLKROSET, uintptr(unsafe.Pointer(&roFlag)))
		_ = nbdIoctl(fd, NBD_SET_FLAGS, NBD_FLAG_HAS_FLAGS|NBD_FLAG_SEND_FLUSH)
	} else {
		var roFlag int32 = 1
		_ = nbdIoctl(fd, BLKROSET, uintptr(unsafe.Pointer(&roFlag)))
		_ = nbdIoctl(fd, NBD_SET_FLAGS, NBD_FLAG_HAS_FLAGS|NBD_FLAG_READ_ONLY)
	}
	_ = nbdIoctl(fd, NBD_SET_TIMEOUT, 30)
	if err := nbdIoctl(fd, NBD_SET_SOCK, clientSock.Fd()); err != nil {
		clientSock.Close()
		acc.conn.Close()
		nbdFile.Close()
		releaseClaimedNBD(nbdDev)
		return "", fmt.Errorf("NBD_SET_SOCK: %w", err)
	}

	doItDone := make(chan struct{})
	s.size = size
	s.readFunc = readFunc
	s.writeFunc = writeFunc
	s.flushFunc = flushFunc
	s.writable = writable
	s.isISO = isISO
	s.nbdDevice = nbdDev
	s.nbdFile = nbdFile
	s.clientSock = clientSock
	s.conn = acc.conn
	s.doItDone = doItDone

	go s.serveRequests(acc.conn, size, writable, readFunc, writeFunc, flushFunc)
	go func(nbdFd uintptr, dev string, done chan struct{}) {
		defer close(done)
		if err := nbdIoctl(nbdFd, NBD_DO_IT, 0); err != nil {
			log.Printf("NBD_DO_IT exited (%s): %v", dev, err)
		}
	}(fd, nbdDev, doItDone)

	sizeFile := fmt.Sprintf("/sys/block/%s/size", strings.TrimPrefix(nbdDev, "/dev/"))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(sizeFile); err == nil && strings.TrimSpace(string(data)) != "0" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	// 清理复用块设备上可能残留的内核旧页缓存
	_ = nbdIoctl(fd, BLKFLSBUF, 0)

	if s.gadgetLun != "" {
		lunDir := filepath.Dir(s.gadgetLun)
		if _, stErr := os.Stat(lunDir); stErr != nil {
			s.cleanupLocked()
			return "", fmt.Errorf("USB gadget LUN %s not initialized", lunDir)
		}
		_ = os.WriteFile(filepath.Join(lunDir, "forced_eject"), []byte("1"), 0644)
		_ = os.WriteFile(s.gadgetLun, []byte(""), 0644)
		_ = os.WriteFile(filepath.Join(lunDir, "removable"), []byte("1"), 0644)
		if isISO {
			_ = os.WriteFile(filepath.Join(lunDir, "cdrom"), []byte("1"), 0644)
		} else {
			_ = os.WriteFile(filepath.Join(lunDir, "cdrom"), []byte("0"), 0644)
		}
		if writable {
			_ = os.WriteFile(filepath.Join(lunDir, "ro"), []byte("0"), 0644)
			_ = os.WriteFile(filepath.Join(lunDir, "nofua"), []byte("0"), 0644)
		} else {
			_ = os.WriteFile(filepath.Join(lunDir, "ro"), []byte("1"), 0644)
		}

		if err := os.WriteFile(s.gadgetLun, []byte(nbdDev), 0644); err != nil {
			log.Printf("vmedia: mount %s to gadget %s failed: %v", nbdDev, s.gadgetLun, err)
			s.cleanupLocked()
			return "", fmt.Errorf("mount to USB gadget failed: %w", err)
		}
	}

	s.running = true
	return nbdDev, nil
}

// SyncCache 触发内核将 /dev/nbdX 脏页刷写至 NBD（使被控端刚写入的文件立即经 NBD_CMD_WRITE 同步到前端）
func (s *NBDServer) SyncCache() {
	s.mu.Lock()
	var fd int = -1
	if s.running && s.writable && s.nbdFile != nil {
		fd = int(s.nbdFile.Fd())
	}
	s.mu.Unlock()
	if fd >= 0 {
		_ = syscall.Fsync(fd)
	}
}

// RefreshMedia 在前端增删虚拟 U 盘文件后执行安全热刷新：刷写脏页 -> 弹出介质 -> 清空 Linux 块缓存 -> 重新插入介质
func (s *NBDServer) RefreshMedia() error {
	s.mu.Lock()
	if !s.running || s.nbdFile == nil || s.gadgetLun == "" {
		s.mu.Unlock()
		return fmt.Errorf("device not mounted")
	}
	fd := s.nbdFile.Fd()
	dev := s.nbdDevice
	lunFile := s.gadgetLun
	writable := s.writable
	s.mu.Unlock()

	_ = syscall.Fsync(int(fd))

	lunDir := filepath.Dir(lunFile)
	_ = os.WriteFile(filepath.Join(lunDir, "forced_eject"), []byte("1"), 0644)
	_ = os.WriteFile(lunFile, []byte(""), 0644)

	// 关键：清除 Linux 内核对 /dev/nbdX 缓存的旧 FAT 表与目录扇区，确保被控端重读时直达浏览器最新 FAT32 表
	_ = nbdIoctl(fd, BLKFLSBUF, 0)

	// 留足 450ms 让 Windows USB 存储轮询 (TEST UNIT READY) 感知到介质拔出事件
	time.Sleep(450 * time.Millisecond)

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.nbdDevice != dev {
		return nil
	}
	_ = os.WriteFile(filepath.Join(lunDir, "cdrom"), []byte("0"), 0644)
	if writable {
		_ = os.WriteFile(filepath.Join(lunDir, "ro"), []byte("0"), 0644)
	}
	return os.WriteFile(lunFile, []byte(dev), 0644)
}

func (s *NBDServer) serveRequests(conn net.Conn, realSize int64, writable bool, readFunc ReadFunc, writeFunc WriteFunc, flushFunc FlushFunc) {
	defer conn.Close()
	for {
		var req NBDRequest
		if err := binary.Read(conn, binary.BigEndian, &req); err != nil {
			return
		}

		if req.Magic != NBD_REQUEST_MAGIC {
			log.Printf("bad nbd request magic: %x", req.Magic)
			return
		}

		cmdType := req.Type & 0xffff

		switch cmdType {
		case NBD_CMD_READ:
			reqLen := int(req.Length)
			if reqLen <= 0 {
				s.sendReply(conn, req.Handle, 0, nil)
				continue
			}
			offset := int64(req.Offset)
			if offset >= realSize {
				s.sendReply(conn, req.Handle, 0, make([]byte, reqLen))
				continue
			}
			readLen := reqLen
			if offset+int64(readLen) > realSize {
				readLen = int(realSize - offset)
			}
			data, err := readFunc(offset, readLen)
			if err != nil {
				s.sendReply(conn, req.Handle, 5, nil) // EIO
				continue
			}
			if len(data) < reqLen {
				padded := make([]byte, reqLen)
				copy(padded, data)
				data = padded
			} else if len(data) > reqLen {
				data = data[:reqLen]
			}
			s.sendReply(conn, req.Handle, 0, data)

		case NBD_CMD_WRITE:
			reqLen := int(req.Length)
			if !writable || writeFunc == nil {
				if reqLen > 0 {
					if _, err := io.CopyN(io.Discard, conn, int64(reqLen)); err != nil {
						return
					}
				}
				s.sendReply(conn, req.Handle, 1, nil) // EPERM
				continue
			}
			var buf []byte
			if reqLen > 0 {
				buf = make([]byte, reqLen)
				if _, err := io.ReadFull(conn, buf); err != nil {
					return
				}
			}
			offset := int64(req.Offset)
			if offset >= realSize {
				s.sendReply(conn, req.Handle, 28, nil) // ENOSPC
				continue
			}
			if offset+int64(len(buf)) > realSize {
				buf = buf[:realSize-offset]
			}
			if err := writeFunc(offset, buf); err != nil {
				s.sendReply(conn, req.Handle, 5, nil) // EIO
				continue
			}
			s.sendReply(conn, req.Handle, 0, nil)

		case NBD_CMD_FLUSH:
			if writable && flushFunc != nil {
				_ = flushFunc()
			}
			s.sendReply(conn, req.Handle, 0, nil)

		case NBD_CMD_TRIM:
			s.sendReply(conn, req.Handle, 0, nil)

		case NBD_CMD_DISC:
			return

		default:
			s.sendReply(conn, req.Handle, 22, nil) // EINVAL
		}
	}
}

func (s *NBDServer) sendReply(conn net.Conn, handle [8]byte, errno uint32, data []byte) {
	var hdr [16]byte
	binary.BigEndian.PutUint32(hdr[0:4], NBD_REPLY_MAGIC)
	binary.BigEndian.PutUint32(hdr[4:8], errno)
	copy(hdr[8:16], handle[:])
	if len(data) > 0 {
		bufs := net.Buffers{hdr[:], data}
		_, _ = bufs.WriteTo(conn)
	} else {
		_, _ = conn.Write(hdr[:])
	}
}

func (s *NBDServer) cleanupLocked() {
	dev := s.nbdDevice
	if s.gadgetLun != "" {
		lunDir := filepath.Dir(s.gadgetLun)
		_ = os.WriteFile(filepath.Join(lunDir, "forced_eject"), []byte("1"), 0644)
		_ = os.WriteFile(s.gadgetLun, []byte(""), 0644)
		if s.isISO {
			_ = os.WriteFile(filepath.Join(lunDir, "cdrom"), []byte("1"), 0644)
		}
	}

	if s.nbdFile != nil {
		_ = nbdIoctl(s.nbdFile.Fd(), NBD_DISCONNECT, 0)
	}
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
	if s.clientSock != nil {
		_ = s.clientSock.Close()
		s.clientSock = nil
	}
	if s.doItDone != nil {
		select {
		case <-s.doItDone:
		case <-time.After(2 * time.Second):
			log.Printf("vmedia: timeout waiting for NBD_DO_IT exit (%s)", dev)
		}
		s.doItDone = nil
	}
	if s.nbdFile != nil {
		_ = nbdIoctl(s.nbdFile.Fd(), NBD_CLEAR_SOCK, 0)
		_ = s.nbdFile.Close()
		s.nbdFile = nil
	}
	if dev != "" {
		sizeFile := fmt.Sprintf("/sys/block/%s/size", strings.TrimPrefix(dev, "/dev/"))
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			if data, err := os.ReadFile(sizeFile); err == nil && strings.TrimSpace(string(data)) == "0" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	s.running = false
	s.nbdDevice = ""
	releaseClaimedNBD(dev)
}

// Stop 停止 NBD server，卸载设备
func (s *NBDServer) Stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.running && s.nbdFile == nil {
		return nil
	}
	s.cleanupLocked()
	return nil
}

func (s *NBDServer) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *NBDServer) Device() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nbdDevice
}
