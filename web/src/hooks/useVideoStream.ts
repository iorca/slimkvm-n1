import { useEffect, useRef, useState, useCallback } from 'react'
import { createWS } from '../api/ws'
import client from '../api/client'
import type { StreamMode } from '../types'

function base64ToUint8Array(b64: string): Uint8Array {
  const bin = atob(b64)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i)
  }
  return out
}

function applyZeroPlayoutDelay(receiver: RTCRtpReceiver) {
  const r = receiver as RTCRtpReceiver & { playoutDelayHint?: number; jitterBufferTarget?: number }
  try {
    if ('playoutDelayHint' in r) r.playoutDelayHint = 0
    if ('jitterBufferTarget' in r) r.jitterBufferTarget = 0
  } catch {
    // ignore
  }
}

export function useVideoStream(mode: StreamMode) {
  const [connected, setConnected] = useState(false)
  const [useCanvas, setUseCanvas] = useState(mode === 'mjpeg')
  const wsRef = useRef<WebSocket | null>(null)
  const pcRef = useRef<RTCPeerConnection | null>(null)
  const canvasRef = useRef<HTMLCanvasElement | null>(null)
  const videoRef = useRef<HTMLVideoElement | null>(null)
  const closedRef = useRef(false)
  const timerRef = useRef<ReturnType<typeof setTimeout>>()

  const cleanup = useCallback(() => {
    closedRef.current = true
    clearTimeout(timerRef.current)
    if (wsRef.current) {
      wsRef.current.close()
      wsRef.current = null
    }
    if (pcRef.current) {
      pcRef.current.close()
      pcRef.current = null
    }
    setConnected(false)
  }, [])

  const connectMJPEG = useCallback(() => {
    if (closedRef.current) return
    setUseCanvas(true)
    const ws = createWS('/ws/video/mjpeg')
    ws.binaryType = 'arraybuffer'
    wsRef.current = ws

    let decoding = false
    let pendingData: ArrayBuffer | null = null
    let cachedCtx: CanvasRenderingContext2D | null = null
    let cachedCanvas: HTMLCanvasElement | null = null

    const sendAck = () => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send('a')
      }
    }

    const decodeNext = (data: ArrayBuffer) => {
      decoding = true
      const blob = new Blob([data], { type: 'image/jpeg' })
      createImageBitmap(blob)
        .then((bitmap) => {
          const canvas = canvasRef.current
          if (canvas && !closedRef.current) {
            if (canvas.width !== bitmap.width || canvas.height !== bitmap.height) {
              canvas.width = bitmap.width
              canvas.height = bitmap.height
            }
            if (cachedCanvas !== canvas) {
              cachedCanvas = canvas
              cachedCtx = canvas.getContext('2d', { alpha: false, desynchronized: true })
            }
            if (cachedCtx) {
              cachedCtx.drawImage(bitmap, 0, 0)
            }
          }
          bitmap.close()
        })
        .catch(() => {
          // 忽略偶发残帧
        })
        .finally(() => {
          decoding = false
          if (pendingData && !closedRef.current) {
            const next = pendingData
            pendingData = null
            decodeNext(next)
          } else {
            // 绘制完成后立刻回发 ACK，保证严格 1-in-flight 零排队延迟
            sendAck()
          }
        })
    }

    ws.onopen = () => {
      setConnected(true)
      // 发送 'h' 启用零堆积流控，不预充 token（避免 2 帧在途）
      if (ws.readyState === WebSocket.OPEN) {
        ws.send('h')
      }
    }
    ws.onclose = () => {
      setConnected(false)
      if (!closedRef.current) timerRef.current = setTimeout(connectMJPEG, 2000)
    }
    ws.onmessage = (event) => {
      if (!(event.data instanceof ArrayBuffer)) return
      if (decoding) {
        pendingData = event.data
        return
      }
      decodeNext(event.data)
    }
  }, [])

  const connectH264 = useCallback(() => {
    if (closedRef.current) return
    const canWebCodecs = typeof window !== 'undefined' && typeof (window as any).VideoDecoder === 'function'
    setUseCanvas(canWebCodecs)

    const ws = createWS('/ws/video/h264')
    ws.binaryType = 'arraybuffer'
    wsRef.current = ws

    // ---------- 路径 A: WebCodecs 零缓冲硬解直绘 <canvas>（HTTPS / localhost 下彻底消除 <video> MSE 缓冲延迟） ----------
    let wcActive = canWebCodecs
    let wcDecoder: any = null
    let wcNeedsKey = true
    let wcTimestampUs = 0
    let wcCtx: CanvasRenderingContext2D | null = null
    let wcCanvas: HTMLCanvasElement | null = null

    const closeWebCodecs = () => {
      if (wcDecoder) {
        try {
          if (wcDecoder.state !== 'closed') wcDecoder.close()
        } catch {
          // ignore
        }
        wcDecoder = null
      }
    }

    const initWebCodecs = async (codecMime: string, width: number, height: number, avccB64: string) => {
      const VD = (window as any).VideoDecoder
      if (!VD) return false
      const match = /codecs="([^"]+)"/.exec(codecMime)
      const codec = match ? match[1] : 'avc1.42C01F'
      const desc = base64ToUint8Array(avccB64)
      const cfg = {
        codec,
        codedWidth: width || 1280,
        codedHeight: height || 720,
        description: desc,
        optimizeForLatency: true,
        hardwareAcceleration: 'prefer-hardware',
      }
      try {
        const sup = await VD.isConfigSupported(cfg)
        if (!sup?.supported) return false
        closeWebCodecs()
        const dec = new VD({
          output: (frame: any) => {
            try {
              const canvas = canvasRef.current
              if (canvas && !closedRef.current) {
                const fw = frame.displayWidth || frame.codedWidth
                const fh = frame.displayHeight || frame.codedHeight
                if (fw > 0 && fh > 0 && (canvas.width !== fw || canvas.height !== fh)) {
                  canvas.width = fw
                  canvas.height = fh
                }
                if (wcCanvas !== canvas) {
                  wcCanvas = canvas
                  wcCtx = canvas.getContext('2d', { alpha: false, desynchronized: true })
                }
                if (wcCtx) {
                  wcCtx.drawImage(frame, 0, 0)
                }
              }
            } finally {
              frame.close()
            }
          },
          error: () => {
            // 硬解异常时无缝降级回零延迟 MSE
            wcActive = false
            closeWebCodecs()
            setUseCanvas(false)
          },
        })
        dec.configure(cfg)
        wcDecoder = dec
        wcNeedsKey = true
        return true
      } catch {
        return false
      }
    }

    // ---------- 路径 B: 零积压紧贴实时边缘的 MSE fMP4（纯 HTTP 局域网默认路径） ----------
    let mediaSource: MediaSource | null = null
    let sourceBuffer: SourceBuffer | null = null
    let objectUrl = ''
    let queue: ArrayBuffer[] = []
    let lastGcTime = 0
    let syncedLive = false
    let lastPacketMs = 0
    let estFrameDurSec = 0.033

    const resetMSE = (mime: string) => {
      queue = []
      sourceBuffer = null
      syncedLive = false
      if (objectUrl) {
        URL.revokeObjectURL(objectUrl)
        objectUrl = ''
      }
      if (!videoRef.current || typeof MediaSource === 'undefined') return
      if (!MediaSource.isTypeSupported(mime)) {
        console.warn('MSE unsupported mime, fallback:', mime)
      }

      const ms = new MediaSource()
      mediaSource = ms
      objectUrl = URL.createObjectURL(ms)
      if (videoRef.current.srcObject) {
        videoRef.current.srcObject = null
      }
      videoRef.current.src = objectUrl

      ms.addEventListener('sourceopen', () => {
        if (mediaSource !== ms || closedRef.current) return
        try {
          const sb = ms.addSourceBuffer(mime)
          sb.mode = 'segments'
          sourceBuffer = sb

          const pump = () => {
            if (!sourceBuffer || sourceBuffer.updating) return
            if (queue.length > 0) {
              // 若队列出现多帧积压且尾部含新数据，合并为一个 Uint8Array 一次性 append，减少 updateend 往返开销
              let chunk: BufferSource
              if (queue.length === 1) {
                chunk = queue.shift()!
              } else {
                let total = 0
                for (let i = 0; i < queue.length; i++) total += queue[i].byteLength
                const merged = new Uint8Array(total)
                let off = 0
                while (queue.length > 0) {
                  const b = new Uint8Array(queue.shift()!)
                  merged.set(b, off)
                  off += b.byteLength
                }
                chunk = merged
              }
              try {
                sourceBuffer.appendBuffer(chunk)
              } catch (e) {
                console.error('MSE append error:', e)
              }
              return
            }

            // 防欠载低延迟追帧：
            // 注意 fMP4 中 buffered.end = 最新帧 PTS + 最新帧持续时间 (1 * frameDur)，即 lag == 1 * frameDur 时画面已处于 0 排队实时帧！
            // 若继续把 lag 压到 15ms (< 1 * frameDur)，下一帧稍微晚到几毫秒就会撞上 currentTime == end 触发 Chromium MSE 欠载 waiting 冻结 (300~800ms)。
            // 因此保持 ~1.8 帧安全垫避免欠载；仅当真实积压 >3 帧 (>120ms) 时用 1.04x 温和消化，仅后台切回 (>450ms) 才跳转。
            const v = videoRef.current
            if (v) {
              if (v.paused) {
                v.play().catch(() => {})
              }
              if (v.buffered.length > 0) {
                const end = v.buffered.end(v.buffered.length - 1)
                const lag = end - v.currentTime
                const safeEdge = Math.max(0.065, estFrameDurSec * 1.8)
                const accelThresh = Math.max(0.125, estFrameDurSec * 3.0)
                const settleThresh = Math.max(0.075, estFrameDurSec * 2.0)

                if (!syncedLive && v.readyState >= 2 && end > safeEdge + 0.02) {
                  syncedLive = true
                  if (lag > accelThresh) {
                    v.currentTime = Math.max(0, end - safeEdge)
                  }
                } else if (lag > 0.45) {
                  v.currentTime = Math.max(0, end - safeEdge)
                  if (v.playbackRate !== 1) v.playbackRate = 1
                } else if (lag > accelThresh) {
                  if (v.playbackRate !== 1.04) v.playbackRate = 1.04
                } else if (lag <= settleThresh && v.playbackRate !== 1) {
                  v.playbackRate = 1
                }

                // 定期回收历史缓冲：编码端 GOP 为 2s（15fps 下最长 4s），此处保留最近 12 秒（至少 3~6 个完整 GOP），
                // 彻底杜绝 MSE Coded Frame Removal 误删当前正在播放的 GOP 关键帧造成 1~3 秒画面冻结！
                const now = performance.now()
                const start = v.buffered.start(0)
                if (now - lastGcTime > 15000 && v.currentTime - start > 30) {
                  lastGcTime = now
                  try {
                    sourceBuffer.remove(start, v.currentTime - 12)
                  } catch {
                    // ignore
                  }
                }
              }
            }
          }

          sb.addEventListener('updateend', pump)
          pump()
        } catch (e) {
          console.error('H264 MSE setup error:', e)
        }
      })
    }

    let lastInitMime = 'video/mp4; codecs="avc1.42C01F"'

    ws.onopen = () => setConnected(true)
    ws.onclose = () => {
      setConnected(false)
      closeWebCodecs()
      if (objectUrl) {
        URL.revokeObjectURL(objectUrl)
        objectUrl = ''
      }
      if (!closedRef.current) timerRef.current = setTimeout(connectH264, 2000)
    }

    ws.onmessage = async (event) => {
      if (closedRef.current) return

      if (typeof event.data === 'string') {
        try {
          const msg = JSON.parse(event.data)
          if (msg.type === 'init' && msg.mime) {
            lastInitMime = msg.mime
            if (wcActive && msg.avcc) {
              const ok = await initWebCodecs(msg.mime, Number(msg.width) || 1280, Number(msg.height) || 720, msg.avcc)
              if (ok) return
              wcActive = false
              setUseCanvas(false)
            } else if (wcActive) {
              wcActive = false
              setUseCanvas(false)
            }
            resetMSE(msg.mime)
          }
        } catch {
          // ignore
        }
        return
      }

      if (!(event.data instanceof ArrayBuffer)) return
      const buf = event.data

      // 动态追踪真实帧间隔（兼容 30fps 与 1080p@15fps）
      const nowMs = performance.now()
      if (lastPacketMs > 0) {
        const dtSec = (nowMs - lastPacketMs) / 1000
        if (dtSec >= 0.014 && dtSec <= 0.12) {
          estFrameDurSec = estFrameDurSec * 0.8 + dtSec * 0.2
        }
      }
      lastPacketMs = nowMs

      if (wcActive && wcDecoder && wcDecoder.state === 'configured') {
        // 识别 fMP4 initSegment (ftyp = 0x66747970) 与单帧 mediaSegment ([100B moof][8B mdat][AVCC])
        if (buf.byteLength > 108) {
          const dv = new DataView(buf)
          const firstBox = dv.getUint32(4, false)
          if (firstBox === 0x66747970) {
            // ftyp+moov init segment，WebCodecs 已由 avcc 初始化，直接跳过
            return
          }
          if (firstBox === 0x6d6f6f66 && dv.getUint32(104, false) === 0x6d646174) {
            const sampleFlags = dv.getUint32(96, false)
            const isKey = sampleFlags === 0x02000000
            if (wcNeedsKey && !isKey) return
            wcNeedsKey = false
            const ChunkCtor = (window as any).EncodedVideoChunk
            const chunk = new ChunkCtor({
              type: isKey ? 'key' : 'delta',
              timestamp: wcTimestampUs,
              data: new Uint8Array(buf, 108),
            })
            wcTimestampUs += Math.round(estFrameDurSec * 1_000_000)
            try {
              wcDecoder.decode(chunk)
              return
            } catch {
              wcActive = false
              closeWebCodecs()
              setUseCanvas(false)
              resetMSE(lastInitMime)
            }
          }
        } else {
          return
        }
      }

      if (!videoRef.current) return
      if (!mediaSource) {
        resetMSE(lastInitMime)
      }

      if (sourceBuffer && !sourceBuffer.updating && queue.length === 0) {
        try {
          sourceBuffer.appendBuffer(buf)
        } catch {
          queue.push(buf)
        }
      } else {
        queue.push(buf)
      }
    }
  }, [])

  const connectWebRTC = useCallback(async () => {
    if (closedRef.current) return
    setUseCanvas(false)
    try {
      const pc = new RTCPeerConnection({ iceServers: [] })
      pcRef.current = pc

      // 在首包 RTP 到达前即锁定零抖动缓冲直出模式
      const transceiver = pc.addTransceiver('video', { direction: 'recvonly' })
      if (transceiver?.receiver) {
        applyZeroPlayoutDelay(transceiver.receiver)
      }

      pc.ontrack = (event) => {
        applyZeroPlayoutDelay(event.receiver)
        if (videoRef.current && event.streams[0]) {
          videoRef.current.src = ''
          videoRef.current.srcObject = event.streams[0]
          videoRef.current.play().catch(() => {})
          setConnected(true)
        }
      }

      pc.oniceconnectionstatechange = () => {
        if (pc.iceConnectionState === 'disconnected' || pc.iceConnectionState === 'failed') {
          setConnected(false)
          pc.close()
          if (!closedRef.current) timerRef.current = setTimeout(connectWebRTC, 2000)
        }
      }

      const offer = await pc.createOffer()
      await pc.setLocalDescription(offer)

      const res = await client.post('/api/webrtc/offer', {
        sdp: offer.sdp,
        type: offer.type,
      })

      await pc.setRemoteDescription(new RTCSessionDescription({
        sdp: res.data.sdp,
        type: res.data.type as RTCSdpType,
      }))
    } catch (e) {
      console.error('WebRTC connection error:', e)
      setConnected(false)
      if (!closedRef.current) timerRef.current = setTimeout(connectWebRTC, 3000)
    }
  }, [])

  useEffect(() => {
    cleanup()
    closedRef.current = false

    switch (mode) {
      case 'mjpeg':
        connectMJPEG()
        break
      case 'h264':
        connectH264()
        break
      case 'webrtc':
        connectWebRTC()
        break
    }

    return cleanup
  }, [mode, cleanup, connectMJPEG, connectH264, connectWebRTC])

  return { canvasRef, videoRef, connected, mode, useCanvas }
}
