import { useRef, useEffect, useCallback, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useVideoStream } from '../hooks/useVideoStream'
import { useHid } from '../hooks/useHid'
import { useAuth } from '../hooks/useAuth'
import client from '../api/client'
import { emitLocalEvent, subscribeServerEvent } from '../api/events'
import type { StreamMode } from '../types'

export type CursorMode = 'dot' | 'remote'

interface Props {
  mode: StreamMode
  cursorMode?: CursorMode
}

const DOT_CURSOR = `url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='16' height='16' viewBox='0 0 16 16'%3E%3Ccircle cx='8' cy='8' r='5' fill='none' stroke='%23000' stroke-width='2.5'/%3E%3Ccircle cx='8' cy='8' r='5' fill='none' stroke='%23fff' stroke-width='1.5'/%3E%3Ccircle cx='8' cy='8' r='1.5' fill='%23ff4d4f'/%3E%3C/svg%3E") 8 8, crosshair`

export default function VideoCanvas({ mode, cursorMode = 'dot' }: Props) {
  const { canvasRef, videoRef, connected, useCanvas } = useVideoStream(mode)
  const { hasPerm } = useAuth()
  const canControl = hasPerm('control')
  const { handleKeyDown, handleKeyUp, handleMouseMove, handleMouseButton, handleScroll } = useHid(canControl)
  const containerRef = useRef<HTMLDivElement>(null)
  const [captured, setCaptured] = useState(false)
  const [hasSignal, setHasSignal] = useState(true)
  const noiseCanvasRef = useRef<HTMLCanvasElement>(null)
  const pendingMoveRef = useRef<{ x: number; y: number; buttons: number } | null>(null)
  const moveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const lastMoveSentRef = useRef<number>(0)
  const buttonsRef = useRef<number>(0)
  const { t } = useTranslation()

  // 查询信号状态（同时将分辨率与帧率兜底同步给 VideoSettings）
  useEffect(() => {
    const check = async () => {
      try {
        const res = await client.get('/api/video/params')
        setHasSignal(res.data.signal === true)
        if (res.data.width > 0 && res.data.height > 0) {
          emitLocalEvent('video_params', res.data, false)
        }
      } catch {
        // ignore
      }
    }
    check()
    const unsub = subscribeServerEvent('video_params', (data) => {
      if (data && typeof data.signal === 'boolean') {
        setHasSignal(data.signal)
      }
    })
    const timer = setInterval(check, 5000)
    return () => {
      unsub()
      clearInterval(timer)
    }
  }, [])

  const showNoSignal = !connected || (connected && !hasSignal)

  useEffect(() => {
    if (showNoSignal) setCaptured(false)
  }, [showNoSignal])

  // 雪花噪点 canvas 动画
  useEffect(() => {
    if (!showNoSignal) return
    const canvas = noiseCanvasRef.current
    if (!canvas) return
    const ctx = canvas.getContext('2d')
    if (!ctx) return

    let animId: number
    const draw = () => {
      const w = canvas.offsetWidth
      const h = canvas.offsetHeight
      if (w <= 0 || h <= 0) {
        animId = requestAnimationFrame(draw)
        return
      }
      canvas.width = w
      canvas.height = h
      const imageData = ctx.createImageData(w, h)
      const data = imageData.data
      for (let i = 0; i < data.length; i += 4) {
        const v = Math.random() * 100 | 0
        data[i] = v
        data[i + 1] = v
        data[i + 2] = v
        data[i + 3] = 255
      }
      ctx.putImageData(imageData, 0, 0)
      animId = requestAnimationFrame(draw)
    }
    draw()
    return () => cancelAnimationFrame(animId)
  }, [showNoSignal])

  const mapCoords = useCallback((clientX: number, clientY: number) => {
    const mediaEl = useCanvas ? canvasRef.current : videoRef.current
    const rect = (mediaEl || containerRef.current)?.getBoundingClientRect()
    if (!rect || rect.width <= 0 || rect.height <= 0) {
      return { x: 0, y: 0 }
    }

    let srcW = 0
    let srcH = 0
    if (useCanvas && canvasRef.current) {
      srcW = canvasRef.current.width
      srcH = canvasRef.current.height
    } else if (videoRef.current) {
      srcW = videoRef.current.videoWidth
      srcH = videoRef.current.videoHeight
    }

    let drawX = rect.left
    let drawY = rect.top
    let drawW = rect.width
    let drawH = rect.height
    if (srcW > 0 && srcH > 0) {
      const boxRatio = rect.width / rect.height
      const vidRatio = srcW / srcH
      if (boxRatio > vidRatio) {
        drawW = rect.height * vidRatio
        drawX = rect.left + (rect.width - drawW) / 2
      } else {
        drawH = rect.width / vidRatio
        drawY = rect.top + (rect.height - drawH) / 2
      }
    }

    const x = Math.round(((clientX - drawX) / drawW) * 32767)
    const y = Math.round(((clientY - drawY) / drawH) * 32767)
    return { x: Math.max(0, Math.min(32767, x)), y: Math.max(0, Math.min(32767, y)) }
  }, [useCanvas, canvasRef, videoRef])

  const flushPendingMove = useCallback(() => {
    if (moveTimerRef.current !== null) {
      clearTimeout(moveTimerRef.current)
      moveTimerRef.current = null
    }
    if (pendingMoveRef.current) {
      const m = pendingMoveRef.current
      pendingMoveRef.current = null
      lastMoveSentRef.current = performance.now()
      handleMouseMove(m.x, m.y, m.buttons)
    }
  }, [handleMouseMove])

  useEffect(() => {
    if (!captured) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.code === 'Escape' && e.shiftKey) {
        e.preventDefault()
        // 释放之前已按下的 Shift 等修饰键，避免被控端卡住 Shift
        handleKeyUp(e)
        setCaptured(false)
        return
      }
      handleKeyDown(e)
    }
    const onKeyUp = (e: KeyboardEvent) => handleKeyUp(e)
    const onWindowMouseUp = (e: MouseEvent) => {
      if (buttonsRef.current === 0) return
      flushPendingMove()
      const { x, y } = mapCoords(e.clientX, e.clientY)
      const nextButtons = e.buttons & 0x07
      buttonsRef.current = nextButtons
      handleMouseButton(e.button, false, x, y, nextButtons)
    }
    const onWindowBlur = () => {
      if (buttonsRef.current !== 0) {
        buttonsRef.current = 0
        handleMouseButton(0, false, undefined, undefined, 0)
      }
    }

    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('keyup', onKeyUp)
    window.addEventListener('mouseup', onWindowMouseUp)
    window.addEventListener('blur', onWindowBlur)
    return () => {
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('keyup', onKeyUp)
      window.removeEventListener('mouseup', onWindowMouseUp)
      window.removeEventListener('blur', onWindowBlur)
      if (moveTimerRef.current !== null) {
        clearTimeout(moveTimerRef.current)
        moveTimerRef.current = null
      }
    }
  }, [captured, handleKeyDown, handleKeyUp, handleMouseButton, mapCoords, flushPendingMove])

  const onMouseMove = useCallback((e: React.MouseEvent<HTMLElement>) => {
    if (!captured) return
    const { x, y } = mapCoords(e.clientX, e.clientY)
    const buttons = e.buttons & 0x07
    buttonsRef.current = buttons

    // 首包零延迟立即发送 + 8ms (125Hz) 节流合并，匹配 USB HID 轮询率且消除 rAF 排队延迟
    const now = performance.now()
    const elapsed = now - lastMoveSentRef.current
    if (elapsed >= 8 && moveTimerRef.current === null) {
      lastMoveSentRef.current = now
      pendingMoveRef.current = null
      handleMouseMove(x, y, buttons)
      return
    }
    pendingMoveRef.current = { x, y, buttons }
    if (moveTimerRef.current === null) {
      moveTimerRef.current = setTimeout(() => {
        moveTimerRef.current = null
        const m = pendingMoveRef.current
        if (m) {
          pendingMoveRef.current = null
          lastMoveSentRef.current = performance.now()
          handleMouseMove(m.x, m.y, m.buttons)
        }
      }, Math.max(1, 8 - elapsed))
    }
  }, [captured, mapCoords, handleMouseMove])

  const onMouseDown = useCallback((e: React.MouseEvent<HTMLElement>) => {
    if (showNoSignal) return
    if (!canControl) return
    if (!captured) {
      setCaptured(true)
      return
    }
    e.preventDefault()
    flushPendingMove()
    const { x, y } = mapCoords(e.clientX, e.clientY)
    const buttons = e.buttons & 0x07
    buttonsRef.current = buttons
    handleMouseButton(e.button, true, x, y, buttons)
  }, [showNoSignal, captured, canControl, flushPendingMove, mapCoords, handleMouseButton])

  const onMouseUp = useCallback((e: React.MouseEvent<HTMLElement>) => {
    if (!captured) return
    e.preventDefault()
    flushPendingMove()
    const { x, y } = mapCoords(e.clientX, e.clientY)
    const buttons = e.buttons & 0x07
    buttonsRef.current = buttons
    handleMouseButton(e.button, false, x, y, buttons)
  }, [captured, flushPendingMove, mapCoords, handleMouseButton])

  // 使用非被动原生 wheel 监听器，避免 React 被动事件下 preventDefault 控制台告警
  useEffect(() => {
    const el = containerRef.current
    if (!el || !captured) return
    const onNativeWheel = (e: WheelEvent) => {
      e.preventDefault()
      if (e.deltaY === 0) return
      flushPendingMove()
      const { x, y } = mapCoords(e.clientX, e.clientY)
      handleScroll(e.deltaY > 0 ? -1 : 1, x, y)
    }
    el.addEventListener('wheel', onNativeWheel, { passive: false })
    return () => el.removeEventListener('wheel', onNativeWheel)
  }, [captured, flushPendingMove, mapCoords, handleScroll])

  const onContextMenu = useCallback((e: React.MouseEvent) => {
    if (captured) e.preventDefault()
  }, [captured])

  const mediaStyle: React.CSSProperties = {
    width: '100%',
    height: '100%',
    objectFit: 'contain',
    display: (connected && hasSignal) ? 'block' : 'none',
    userSelect: 'none',
  }

  return (
    <div
      ref={containerRef}
      style={{
        position: 'relative',
        width: '100%',
        height: '100%',
        background: '#000',
        cursor: showNoSignal
          ? 'default'
          : !captured
            ? 'pointer'
            : cursorMode === 'remote'
              ? 'none'
              : DOT_CURSOR,
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        overflow: 'hidden',
      }}
      onMouseMove={onMouseMove}
      onMouseDown={onMouseDown}
      onMouseUp={onMouseUp}
      onContextMenu={onContextMenu}
      onDragStart={(e) => e.preventDefault()}
      tabIndex={0}
    >
      {/* 无信号覆盖层 */}
      {showNoSignal && (
        <div style={{
          position: 'absolute',
          inset: 0,
          zIndex: 10,
          display: 'flex',
          flexDirection: 'column',
          alignItems: 'center',
          justifyContent: 'center',
          background: '#0a0a0a',
          overflow: 'hidden',
        }}>
          {/* 雪花噪点层 */}
          <canvas
            ref={noiseCanvasRef}
            style={{ position: 'absolute', inset: 0, width: '100%', height: '100%', opacity: 0.4 }}
          />
          {/* 顶部彩条 */}
          <div style={{
            position: 'absolute',
            top: 0,
            left: 0,
            right: 0,
            height: '15%',
            display: 'flex',
            zIndex: 1,
          }}>
            {['#c0c0c0','#c0c000','#00c0c0','#00c000','#c000c0','#c00000','#0000c0'].map((c, i) => (
              <div key={i} style={{ flex: 1, background: c }} />
            ))}
          </div>
          {/* 无信号文字 */}
          <div style={{
            background: 'rgba(0,0,0,0.65)',
            padding: '14px 40px',
            borderRadius: 6,
            border: '1px solid rgba(255,255,255,0.15)',
            zIndex: 2,
          }}>
            <div style={{ color: '#fff', fontSize: 28, fontWeight: 700, letterSpacing: 6, textAlign: 'center' }}>
              {t('kvm.noSignal')}
            </div>
            <div style={{ color: '#888', fontSize: 12, textAlign: 'center', marginTop: 6 }}>
              {!connected ? t('kvm.connectingVideo') : t('kvm.noSignal')}
            </div>
          </div>
        </div>
      )}

      {!captured && connected && hasSignal && (
        <div style={{
          position: 'absolute',
          bottom: 16,
          left: '50%',
          transform: 'translateX(-50%)',
          color: '#fff',
          background: 'rgba(0,0,0,0.7)',
          padding: '6px 16px',
          borderRadius: 4,
          fontSize: 13,
          zIndex: 10,
        }}>
          {canControl ? t('kvm.captureHint') : t('kvm.viewOnly')}
        </div>
      )}

      {/* MJPEG 及 WebCodecs 零缓冲硬解 H.264 使用 canvas 低延迟直绘 */}
      {useCanvas && (
        <canvas ref={canvasRef} style={mediaStyle} />
      )}

      {/* MSE H.264 和 WebRTC 模式使用 video 标签 */}
      {!useCanvas && (
        <video ref={videoRef} autoPlay muted playsInline style={mediaStyle} />
      )}
    </div>
  )
}
