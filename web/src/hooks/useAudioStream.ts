import { useState, useRef, useCallback, useEffect } from 'react'
import { createWS } from '../api/ws'

export function useAudioStream() {
  const [enabled, setEnabled] = useState(false)
  const [connected, setConnected] = useState(false)
  const wantEnabledRef = useRef(false)
  const wsRef = useRef<WebSocket | null>(null)
  const ctxRef = useRef<AudioContext | null>(null)
  const reconnectTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const nextTimeRef = useRef<number>(0)
  const rateRef = useRef<number>(48000)
  const channelsRef = useRef<number>(2)

  const clearReconnect = () => {
    if (reconnectTimerRef.current !== null) {
      clearTimeout(reconnectTimerRef.current)
      reconnectTimerRef.current = null
    }
  }

  const stop = useCallback(() => {
    wantEnabledRef.current = false
    clearReconnect()
    if (wsRef.current) {
      wsRef.current.onclose = null
      wsRef.current.close()
      wsRef.current = null
    }
    if (ctxRef.current) {
      ctxRef.current.close().catch(() => {})
      ctxRef.current = null
    }
    nextTimeRef.current = 0
    setConnected(false)
    setEnabled(false)
  }, [])

  const connectWS = useCallback(() => {
    if (!wantEnabledRef.current) return
    clearReconnect()
    if (wsRef.current) {
      wsRef.current.onclose = null
      wsRef.current.close()
      wsRef.current = null
    }

    const ws = createWS('/ws/audio')
    ws.binaryType = 'arraybuffer'
    wsRef.current = ws

    ws.onopen = () => {
      nextTimeRef.current = 0
      setConnected(true)
    }
    ws.onclose = () => {
      setConnected(false)
      // 服务重启或网络闪断时自动重连音频流
      if (wantEnabledRef.current) {
        reconnectTimerRef.current = setTimeout(connectWS, 1500)
      }
    }
    ws.onmessage = (event) => {
      if (typeof event.data === 'string') {
        try {
          const meta = JSON.parse(event.data)
          if (meta.sample_rate) rateRef.current = meta.sample_rate
          if (meta.channels) channelsRef.current = meta.channels
        } catch {
          // ignore
        }
        return
      }
      if (!(event.data instanceof ArrayBuffer) || !ctxRef.current) return

      const audioCtx = ctxRef.current
      if (audioCtx.state === 'suspended') {
        audioCtx.resume().catch(() => {})
      }

      const channels = channelsRef.current || 2
      const sampleRate = rateRef.current || 48000
      const samples = new Int16Array(event.data)
      const frameCount = Math.floor(samples.length / channels)
      if (frameCount <= 0) return

      const buffer = audioCtx.createBuffer(channels, frameCount, sampleRate)
      for (let ch = 0; ch < channels; ch++) {
        const out = buffer.getChannelData(ch)
        for (let i = 0; i < frameCount; i++) {
          out[i] = samples[i * channels + ch] / 32768
        }
      }

      const now = audioCtx.currentTime
      // 限制播放缓冲在 15ms~110ms 之间，避免音频累积漂移延迟
      if (nextTimeRef.current < now + 0.01 || nextTimeRef.current > now + 0.11) {
        nextTimeRef.current = now + 0.025
      }

      const src = audioCtx.createBufferSource()
      src.buffer = buffer
      src.connect(audioCtx.destination)
      src.start(nextTimeRef.current)
      nextTimeRef.current += buffer.duration
    }
  }, [])

  const start = useCallback(() => {
    stop()
    wantEnabledRef.current = true
    const AudioCtx = window.AudioContext || (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext
    const ctx = new AudioCtx({ sampleRate: 48000, latencyHint: 'interactive' })
    ctx.resume().catch(() => {})
    ctxRef.current = ctx
    nextTimeRef.current = 0
    setEnabled(true)
    connectWS()
  }, [stop, connectWS])

  const toggle = useCallback(() => {
    if (enabled) {
      stop()
    } else {
      start()
    }
  }, [enabled, start, stop])

  useEffect(() => stop, [stop])

  return { enabled, connected, toggle, stop }
}
