package video

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"time"
)

// SplitAnnexBNALs 将 Annex-B H.264 字节流切分为不含起始码的 NAL 单元列表
func SplitAnnexBNALs(data []byte) [][]byte {
	var nals [][]byte
	n := len(data)
	start := -1

	i := 0
	for i < n {
		if i+3 <= n && data[i] == 0 && data[i+1] == 0 {
			if data[i+2] == 1 {
				if start >= 0 && start < i {
					nals = append(nals, trimTrailingZeros(data[start:i]))
				}
				start = i + 3
				i += 3
				continue
			}
			if i+4 <= n && data[i+2] == 0 && data[i+3] == 1 {
				if start >= 0 && start < i {
					nals = append(nals, trimTrailingZeros(data[start:i]))
				}
				start = i + 4
				i += 4
				continue
			}
		}
		i++
	}
	if start >= 0 && start < n {
		nals = append(nals, trimTrailingZeros(data[start:n]))
	}
	return nals
}

func trimTrailingZeros(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return b
}

// ParseSPSDimensions 从 H.264 SPS NAL 单元解析实际宽高
func ParseSPSDimensions(sps []byte) (int, int, bool) {
	if len(sps) < 4 || (sps[0]&0x1f) != 7 {
		return 0, 0, false
	}
	// 去除防竞争字节 0x00 0x00 0x03 -> 0x00 0x00
	rbsp := make([]byte, 0, len(sps)-1)
	for i := 1; i < len(sps); i++ {
		if i+2 < len(sps) && sps[i] == 0 && sps[i+1] == 0 && sps[i+2] == 3 {
			rbsp = append(rbsp, 0, 0)
			i += 2
			continue
		}
		rbsp = append(rbsp, sps[i])
	}
	br := &bitReader{data: rbsp}
	profileIDC := br.readBits(8)
	_ = br.readBits(8) // constraint flags
	_ = br.readBits(8) // level_idc
	_ = br.readUE()    // seq_parameter_set_id

	chromaFormatIDC := uint32(1)
	switch profileIDC {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		chromaFormatIDC = br.readUE()
		if chromaFormatIDC == 3 {
			_ = br.readBits(1)
		}
		_ = br.readUE()
		_ = br.readUE()
		_ = br.readBits(1)
		if br.readBits(1) == 1 {
			cnt := 8
			if chromaFormatIDC == 3 {
				cnt = 12
			}
			for i := 0; i < cnt; i++ {
				if br.readBits(1) == 1 {
					size := 16
					if i >= 6 {
						size = 64
					}
					skipScalingList(br, size)
				}
			}
		}
	}

	_ = br.readUE() // log2_max_frame_num_minus4
	picOrderCntType := br.readUE()
	if picOrderCntType == 0 {
		_ = br.readUE()
	} else if picOrderCntType == 1 {
		_ = br.readBits(1)
		_ = br.readSE()
		_ = br.readSE()
		n := br.readUE()
		for i := uint32(0); i < n && !br.err; i++ {
			_ = br.readSE()
		}
	}
	_ = br.readUE()    // max_num_ref_frames
	_ = br.readBits(1) // gaps_in_frame_num_value_allowed_flag

	picWidthMbsMinus1 := br.readUE()
	picHeightMapUnitsMinus1 := br.readUE()
	frameMbsOnlyFlag := br.readBits(1)
	if frameMbsOnlyFlag == 0 {
		_ = br.readBits(1)
	}
	_ = br.readBits(1) // direct_8x8_inference_flag

	cropLeft, cropRight, cropTop, cropBottom := uint32(0), uint32(0), uint32(0), uint32(0)
	if br.readBits(1) == 1 {
		cropLeft = br.readUE()
		cropRight = br.readUE()
		cropTop = br.readUE()
		cropBottom = br.readUE()
	}
	if br.err {
		return 0, 0, false
	}

	cropUnitX := uint32(1)
	cropUnitY := 2 - frameMbsOnlyFlag
	if chromaFormatIDC == 1 {
		cropUnitX = 2
		cropUnitY = 2 * (2 - frameMbsOnlyFlag)
	} else if chromaFormatIDC == 2 {
		cropUnitX = 2
		cropUnitY = 2 - frameMbsOnlyFlag
	}

	w := int((picWidthMbsMinus1+1)*16 - (cropLeft+cropRight)*cropUnitX)
	h := int((2-frameMbsOnlyFlag)*(picHeightMapUnitsMinus1+1)*16 - (cropTop+cropBottom)*cropUnitY)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

type bitReader struct {
	data []byte
	bit  int
	err  bool
}

func (b *bitReader) readBits(n int) uint32 {
	var v uint32
	for i := 0; i < n; i++ {
		byteIdx := b.bit >> 3
		if byteIdx >= len(b.data) {
			b.err = true
			return 0
		}
		shift := 7 - (b.bit & 7)
		v = (v << 1) | uint32((b.data[byteIdx]>>shift)&1)
		b.bit++
	}
	return v
}

func (b *bitReader) readUE() uint32 {
	zeros := 0
	for !b.err && b.readBits(1) == 0 {
		zeros++
		if zeros > 31 {
			b.err = true
			return 0
		}
	}
	if zeros == 0 {
		return 0
	}
	return (1 << zeros) - 1 + b.readBits(zeros)
}

func (b *bitReader) readSE() int32 {
	ue := b.readUE()
	if ue&1 == 1 {
		return int32((ue + 1) >> 1)
	}
	return -int32(ue >> 1)
}

func skipScalingList(b *bitReader, size int) {
	lastScale, nextScale := int32(8), int32(8)
	for j := 0; j < size; j++ {
		if nextScale != 0 {
			delta := b.readSE()
			nextScale = (lastScale + delta + 256) % 256
		}
		if nextScale != 0 {
			lastScale = nextScale
		}
	}
}

// AVCCRecord 返回当前 SPS/PPS 对应的 ISO 14496-15 AVCDecoderConfigurationRecord（供浏览器 WebCodecs VideoDecoder 直接零缓冲硬解）
func (m *FMP4Muxer) AVCCRecord() []byte {
	if len(m.sps) < 4 || len(m.pps) == 0 {
		return nil
	}
	return buildAVCCRecord(m.sps, m.pps)
}

func buildAVCCRecord(sps, pps []byte) []byte {
	avccData := make([]byte, 0, 11+len(sps)+len(pps))
	avccData = append(avccData,
		1,      // configurationVersion
		sps[1], // AVCProfileIndication
		sps[2], // profile_compatibility
		sps[3], // AVCLevelIndication
		0xff,   // lengthSizeMinusOne = 3 (4 bytes)
		0xe1,   // numOfSequenceParameterSets = 1
		byte(len(sps)>>8), byte(len(sps)),
	)
	avccData = append(avccData, sps...)
	avccData = append(avccData,
		1, // numOfPictureParameterSets = 1
		byte(len(pps)>>8), byte(len(pps)),
	)
	avccData = append(avccData, pps...)
	return avccData
}
type FMP4Muxer struct {
	sps      []byte
	pps      []byte
	width    int
	height   int
	seq      uint32
	dts      uint64
	lastTime time.Time
	inited   bool
}

func NewFMP4Muxer() *FMP4Muxer {
	return &FMP4Muxer{}
}

// PushAccessUnit 输入一帧 Annex-B H.264 数据，若 SPS/PPS 初始化或变更同时返回 initSegment 与 MIME
func (m *FMP4Muxer) PushAccessUnit(au []byte, isKey bool) (initSeg []byte, mime string, mediaSeg []byte) {
	nals := SplitAnnexBNALs(au)
	var vcl [][]byte
	needReinit := false

	for _, nal := range nals {
		if len(nal) == 0 {
			continue
		}
		switch nal[0] & 0x1f {
		case 7: // SPS
			if !bytes.Equal(m.sps, nal) {
				m.sps = append([]byte(nil), nal...)
				if w, h, ok := ParseSPSDimensions(m.sps); ok {
					m.width = w
					m.height = h
				}
				needReinit = true
			}
		case 8: // PPS
			if !bytes.Equal(m.pps, nal) {
				m.pps = append([]byte(nil), nal...)
				needReinit = true
			}
		case 5: // IDR slice
			isKey = true
			vcl = append(vcl, nal)
		case 1: // Non-IDR slice
			vcl = append(vcl, nal)
		}
	}

	if len(vcl) == 0 || len(m.sps) < 4 || len(m.pps) == 0 {
		return nil, "", nil
	}
	if !m.inited && !isKey {
		// 等待首个 IDR 关键帧再初始化 MSE
		return nil, "", nil
	}

	if !m.inited || needReinit {
		w, h := m.width, m.height
		if w <= 0 || h <= 0 {
			w, h = 1280, 720
		}
		m.inited = true
		m.seq = 0
		m.dts = 0
		m.lastTime = time.Time{}
		mime = fmt.Sprintf(`video/mp4; codecs="avc1.%02X%02X%02X"`, m.sps[1], m.sps[2], m.sps[3])
		initSeg = buildFMP4Init(uint16(w), uint16(h), m.sps, m.pps)
	}

	// 将本帧全部 Slice NAL 组装为 AVCC 4字节长度前缀格式
	sampleLen := 0
	for _, s := range vcl {
		sampleLen += 4 + len(s)
	}
	avcc := make([]byte, 0, sampleLen)
	var lenBuf [4]byte
	for _, s := range vcl {
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(s)))
		avcc = append(avcc, lenBuf[:]...)
		avcc = append(avcc, s...)
	}

	now := time.Now()
	dur := uint32(3000) // 默认 ~33.3ms
	if !m.lastTime.IsZero() {
		ticks := int64(now.Sub(m.lastTime).Seconds() * 90000)
		if ticks < 1500 {
			ticks = 1500
		} else if ticks > 9000 {
			// 单帧最大持续时间限制在 100ms 以内，避免偶发慢帧把 MSE buffered.end 虚抬 200ms 误触发前端跳帧
			ticks = 9000
		}
		dur = uint32(ticks)
	}
	m.lastTime = now

	m.seq++
	sampleDTS := m.dts
	m.dts += uint64(dur)

	mediaSeg = buildFMP4Fragment(m.seq, sampleDTS, dur, isKey, avcc)
	return initSeg, mime, mediaSeg
}

func mp4Box(typ string, payload ...[]byte) []byte {
	total := 8
	for _, p := range payload {
		total += len(p)
	}
	out := make([]byte, 8, total)
	binary.BigEndian.PutUint32(out[0:4], uint32(total))
	copy(out[4:8], typ)
	for _, p := range payload {
		out = append(out, p...)
	}
	return out
}

func mp4FullBox(typ string, version byte, flags uint32, payload ...[]byte) []byte {
	var vf [4]byte
	binary.BigEndian.PutUint32(vf[:], (uint32(version)<<24)|(flags&0x00ffffff))
	all := make([][]byte, 0, len(payload)+1)
	all = append(all, vf[:])
	all = append(all, payload...)
	return mp4Box(typ, all...)
}

func buildFMP4Init(width, height uint16, sps, pps []byte) []byte {
	const timescale = 90000

	// ftyp
	ftypPayload := []byte("isom\x00\x00\x02\x00isomiso5iso6avc1mp41")
	ftyp := mp4Box("ftyp", ftypPayload)

	// mvhd (version 0, 96 bytes payload)
	mvhdData := make([]byte, 96)
	binary.BigEndian.PutUint32(mvhdData[8:12], timescale)
	binary.BigEndian.PutUint32(mvhdData[16:20], 0x00010000) // rate 1.0
	binary.BigEndian.PutUint16(mvhdData[20:22], 0x0100)     // volume 1.0
	// identity matrix
	binary.BigEndian.PutUint32(mvhdData[32:36], 0x00010000)
	binary.BigEndian.PutUint32(mvhdData[48:52], 0x00010000)
	binary.BigEndian.PutUint32(mvhdData[64:68], 0x40000000)
	binary.BigEndian.PutUint32(mvhdData[92:96], 2) // next_track_ID
	mvhd := mp4FullBox("mvhd", 0, 0, mvhdData)

	// tkhd (version 0, flags 0x000003 = enabled | in_movie, 80 bytes payload)
	tkhdData := make([]byte, 80)
	binary.BigEndian.PutUint32(tkhdData[8:12], 1) // track_ID = 1
	binary.BigEndian.PutUint32(tkhdData[36:40], 0x00010000)
	binary.BigEndian.PutUint32(tkhdData[52:56], 0x00010000)
	binary.BigEndian.PutUint32(tkhdData[68:72], 0x40000000)
	binary.BigEndian.PutUint32(tkhdData[72:76], uint32(width)<<16)
	binary.BigEndian.PutUint32(tkhdData[76:80], uint32(height)<<16)
	tkhd := mp4FullBox("tkhd", 0, 0x000003, tkhdData)

	// mdhd (version 0, 20 bytes payload)
	mdhdData := make([]byte, 20)
	binary.BigEndian.PutUint32(mdhdData[8:12], timescale)
	binary.BigEndian.PutUint16(mdhdData[16:18], 0x55c4) // "und"
	mdhd := mp4FullBox("mdhd", 0, 0, mdhdData)

	// hdlr
	hdlrData := make([]byte, 20+len("VideoHandler\x00"))
	copy(hdlrData[4:8], "vide")
	copy(hdlrData[20:], "VideoHandler\x00")
	hdlr := mp4FullBox("hdlr", 0, 0, hdlrData)

	// vmhd
	vmhd := mp4FullBox("vmhd", 0, 0x000001, make([]byte, 8))

	// dinf -> dref -> url
	urlBox := mp4FullBox("url ", 0, 0x000001)
	var drefCount [4]byte
	binary.BigEndian.PutUint32(drefCount[:], 1)
	dref := mp4FullBox("dref", 0, 0, drefCount[:], urlBox)
	dinf := mp4Box("dinf", dref)

	// avcC
	avccData := make([]byte, 0, 11+len(sps)+len(pps))
	avccData = append(avccData,
		1,      // configurationVersion
		sps[1], // AVCProfileIndication
		sps[2], // profile_compatibility
		sps[3], // AVCLevelIndication
		0xff,   // lengthSizeMinusOne = 3 (4 bytes)
		0xe1,   // numOfSequenceParameterSets = 1
		byte(len(sps)>>8), byte(len(sps)),
	)
	avccData = append(avccData, sps...)
	avccData = append(avccData,
		1, // numOfPictureParameterSets = 1
		byte(len(pps)>>8), byte(len(pps)),
	)
	avccData = append(avccData, pps...)
	avcC := mp4Box("avcC", avccData)

	// avc1 visual sample entry (78 bytes header + avcC)
	avc1Hdr := make([]byte, 78)
	binary.BigEndian.PutUint16(avc1Hdr[6:8], 1) // data_reference_index = 1
	binary.BigEndian.PutUint16(avc1Hdr[24:26], width)
	binary.BigEndian.PutUint16(avc1Hdr[26:28], height)
	binary.BigEndian.PutUint32(avc1Hdr[28:32], 0x00480000) // 72 dpi
	binary.BigEndian.PutUint32(avc1Hdr[32:36], 0x00480000) // 72 dpi
	binary.BigEndian.PutUint16(avc1Hdr[40:42], 1)          // frame_count = 1
	binary.BigEndian.PutUint16(avc1Hdr[74:76], 0x0018)     // depth = 24
	binary.BigEndian.PutUint16(avc1Hdr[76:78], 0xffff)     // pre_defined = -1
	// colr box (ISO/IEC 14496-12 nclx): 与 x264 VUI 严格对齐，确保 MSE <video> 按 BT.601 Full-Range + sRGB 解码
	colrData := []byte{
		'n', 'c', 'l', 'x',
		0x00, 0x01, // colour_primaries = 1 (BT.709 / sRGB)
		0x00, 0x0D, // transfer_characteristics = 13 (IEC 61966-2-1 sRGB)
		0x00, 0x06, // matrix_coefficients = 6 (SMPTE 170M / BT.601)
		0x80,       // full_range_flag = 1 (Full Range 0..255)
	}
	colr := mp4Box("colr", colrData)
	avc1 := mp4Box("avc1", avc1Hdr, avcC, colr)

	var stsdCount [4]byte
	binary.BigEndian.PutUint32(stsdCount[:], 1)
	stsd := mp4FullBox("stsd", 0, 0, stsdCount[:], avc1)
	stts := mp4FullBox("stts", 0, 0, make([]byte, 4))
	stsc := mp4FullBox("stsc", 0, 0, make([]byte, 4))
	stsz := mp4FullBox("stsz", 0, 0, make([]byte, 8))
	stco := mp4FullBox("stco", 0, 0, make([]byte, 4))
	stbl := mp4Box("stbl", stsd, stts, stsc, stsz, stco)

	minf := mp4Box("minf", vmhd, dinf, stbl)
	mdia := mp4Box("mdia", mdhd, hdlr, minf)
	trak := mp4Box("trak", tkhd, mdia)

	// mvex -> trex
	trexData := make([]byte, 20)
	binary.BigEndian.PutUint32(trexData[0:4], 1) // track_ID = 1
	binary.BigEndian.PutUint32(trexData[4:8], 1) // default_sample_description_index = 1
	trex := mp4FullBox("trex", 0, 0, trexData)
	mvex := mp4Box("mvex", trex)

	moov := mp4Box("moov", mvhd, trak, mvex)
	out := make([]byte, 0, len(ftyp)+len(moov))
	out = append(out, ftyp...)
	out = append(out, moov...)
	return out
}

func buildFMP4Fragment(seq uint32, dts uint64, duration uint32, isKey bool, sample []byte) []byte {
	var seqBuf [4]byte
	binary.BigEndian.PutUint32(seqBuf[:], seq)
	mfhd := mp4FullBox("mfhd", 0, 0, seqBuf[:])

	// tfhd: flags 0x020000 = default-base-is-moof, track_ID = 1
	var trackBuf [4]byte
	binary.BigEndian.PutUint32(trackBuf[:], 1)
	tfhd := mp4FullBox("tfhd", 0, 0x020000, trackBuf[:])

	// tfdt version 1 (64-bit baseMediaDecodeTime)
	var dtsBuf [8]byte
	binary.BigEndian.PutUint64(dtsBuf[:], dts)
	tfdt := mp4FullBox("tfdt", 1, 0, dtsBuf[:])

	// trun: flags 0x000701 = data-offset(0x01) | duration(0x100) | size(0x200) | flags(0x400)
	sampleFlags := uint32(0x01010000) // non-sync P-frame
	if isKey {
		sampleFlags = 0x02000000 // sync IDR I-frame
	}
	// 先以占位 data_offset=0 计算 moof 精确长度
	trunData := make([]byte, 20)
	binary.BigEndian.PutUint32(trunData[0:4], 1) // sample_count = 1
	// trunData[4:8] = data_offset (稍后回填 = len(moof) + 8)
	binary.BigEndian.PutUint32(trunData[8:12], duration)
	binary.BigEndian.PutUint32(trunData[12:16], uint32(len(sample)))
	binary.BigEndian.PutUint32(trunData[16:20], sampleFlags)

	// moof 总长度固定：8(moof) + len(mfhd:16) + 8(traf) + len(tfhd:16) + len(tfdt:20) + len(trun:12+20) = 100 字节
	const moofLen = 8 + 16 + 8 + 16 + 20 + 32
	binary.BigEndian.PutUint32(trunData[4:8], uint32(moofLen+8))

	trun := mp4FullBox("trun", 0, 0x000701, trunData)
	traf := mp4Box("traf", tfhd, tfdt, trun)
	moof := mp4Box("moof", mfhd, traf)

	// 校验假定长度（防御性回填）
	if len(moof) != moofLen {
		binary.BigEndian.PutUint32(trunData[4:8], uint32(len(moof)+8))
		trun = mp4FullBox("trun", 0, 0x000701, trunData)
		traf = mp4Box("traf", tfhd, tfdt, trun)
		moof = mp4Box("moof", mfhd, traf)
	}

	mdat := mp4Box("mdat", sample)
	out := make([]byte, 0, len(moof)+len(mdat))
	out = append(out, moof...)
	out = append(out, mdat...)
	return out
}
