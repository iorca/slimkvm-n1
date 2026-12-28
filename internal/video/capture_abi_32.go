//go:build linux && (arm || 386 || mips || mipsle)

package video

import "syscall"

// 32-bit Linux UAPI V4L2 ioctl numbers and struct layouts (verified against RK3506 armv7l Linux 6.1 headers).
const (
	VIDIOC_S_FMT    = 0xc0cc5605 // sizeof(struct v4l2_format) == 204
	VIDIOC_QUERYBUF = 0xc0445609 // sizeof(struct v4l2_buffer) == 68
	VIDIOC_QBUF     = 0xc044560f // sizeof(struct v4l2_buffer) == 68
	VIDIOC_DQBUF    = 0xc0445611 // sizeof(struct v4l2_buffer) == 68
)

type v4l2Format struct {
	Type uint32
	Fmt  v4l2PixFormat
	_raw [152]byte // 4 + 48 + 152 = 204
}

type v4l2Buffer struct {
	Index     uint32
	Type      uint32
	BytesUsed uint32
	Flags     uint32
	Field     uint32
	Timestamp syscall.Timeval // 8 bytes on 32-bit Linux
	Timecode  [16]byte
	Sequence  uint32
	Memory    uint32
	Offset    uint32 // union m (4 bytes on 32-bit Linux)
	Length    uint32
	Reserved2 uint32
	RequestFD int32
} // total = 68 bytes
