//go:build linux && (amd64 || arm64 || riscv64 || ppc64le || s390x || loong64)

package video

import "syscall"

// 64-bit Linux UAPI V4L2 ioctl numbers and struct layouts.
const (
	VIDIOC_S_FMT    = 0xc0d05605 // sizeof(struct v4l2_format) == 208
	VIDIOC_QUERYBUF = 0xc0585609 // sizeof(struct v4l2_buffer) == 88
	VIDIOC_QBUF     = 0xc058560f // sizeof(struct v4l2_buffer) == 88
	VIDIOC_DQBUF    = 0xc0585611 // sizeof(struct v4l2_buffer) == 88
)

type v4l2Format struct {
	Type uint32
	_pad [4]byte
	Fmt  v4l2PixFormat
	_raw [152]byte // 4 + 4 + 48 + 152 = 208
}

type v4l2Buffer struct {
	Index     uint32
	Type      uint32
	BytesUsed uint32
	Flags     uint32
	Field     uint32
	_pad0     uint32
	Timestamp syscall.Timeval // 16 bytes on 64-bit Linux
	Timecode  [16]byte
	Sequence  uint32
	Memory    uint32
	Offset    uint32 // union m (8 bytes on 64-bit Linux)
	_padM     uint32
	Length    uint32
	Reserved2 uint32
	RequestFD int32
	_padTail  uint32
} // total = 88 bytes
