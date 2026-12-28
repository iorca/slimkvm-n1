import { useEffect, useState, useCallback, useMemo, useRef } from 'react'
import { Select, Space, Tooltip, message } from 'antd'
import { useTranslation } from 'react-i18next'
import client from '../api/client'
import { subscribeServerEvent, emitLocalEvent } from '../api/events'
import type { VideoCapabilities, ResolutionCap, StreamMode } from '../types'

interface Props {
  streamMode?: StreamMode
  onChanged?: () => void
}

// 根据 RK3506G2 (3核 Cortex-A7 NEON ~32MP/s H.264 软编上限) 计算 H.264 / WebRTC 模式下各分辨率的最大帧率
function maxH264FpsForRes(w: number, h: number): number {
  const px = w * h
  if (px >= 1800000) return 15 // 1920x1080, 1600x1200 -> 最高 15 fps
  if (px >= 1100000) return 25 // 1280x1024, 1280x960  -> 最高 25 fps
  if (px >= 450000) return 30  // 1280x720, 1024x768, 800x600, 1360x768 -> 最高 30 fps
  return 60                    // 640x480, 720x480, 720x576 -> 最高 60 fps
}

function allowedFpsList(rawList: number[] | undefined, w: number, h: number, mode: StreamMode): number[] {
  const base = rawList && rawList.length > 0 ? [...rawList] : [15, 24, 30, 60]
  if (mode === 'mjpeg') {
    return base
  }
  const maxFps = maxH264FpsForRes(w, h)
  // 若硬件离散列表缺少 15fps（如 MS2109 1080p 原生枚举 [5,10,20,25,30]），补齐 15fps 供 StreamManager 精准限频
  if (maxFps === 15 && !base.includes(15)) {
    base.push(15)
  }
  const filtered = base.filter(v => v <= maxFps).sort((a, b) => a - b)
  return filtered.length > 0 ? filtered : [maxFps]
}

export default function VideoSettings({ streamMode = 'mjpeg', onChanged }: Props) {
  const { t } = useTranslation()
  const [caps, setCaps] = useState<VideoCapabilities | null>(null)
  const [width, setWidth] = useState<number>(0)
  const [height, setHeight] = useState<number>(0)
  const [fps, setFps] = useState<number>(0)
  const [busy, setBusy] = useState(false)
  const applyingRef = useRef(false)
  const prevStreamModeRef = useRef<StreamMode>(streamMode)

  const load = useCallback(async () => {
    try {
      const res = await client.get<VideoCapabilities>('/api/video/capabilities')
      setCaps(res.data)
      setWidth(res.data.current.width)
      setHeight(res.data.current.height)
      setFps(res.data.current.fps)
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => { load() }, [load])

  // 订阅其他标签页/浏览器修改分辨率或帧率的实时推送，同步更新当前下拉框（WebRTC 分辨率变更时自动重协商）
  useEffect(() => {
    return subscribeServerEvent('video_params', (data) => {
      if (!data || typeof data !== 'object') return
      const nextW = Number(data.width)
      const nextH = Number(data.height)
      const nextFps = Number(data.fps)
      if (nextW > 0 && nextH > 0) {
        setWidth((prevW) => {
          if (prevW && prevW !== nextW && !applyingRef.current && streamMode === 'webrtc') {
            onChanged?.()
          }
          return nextW
        })
        setHeight((prevH) => {
          if (prevH && prevH !== nextH && !applyingRef.current && streamMode === 'webrtc') {
            onChanged?.()
          }
          return nextH
        })
      }
      if (nextFps > 0) {
        setFps(nextFps)
      }
    })
  }, [streamMode, onChanged])

  const resList = useMemo(() => {
    return Array.isArray(caps?.resolutions) ? caps!.resolutions : []
  }, [caps])

  const resOptions = useMemo(() => {
    return resList.map((r: ResolutionCap) => ({
      label: `${r.width}×${r.height}`,
      value: `${r.width}x${r.height}`,
    }))
  }, [resList])

  const currentRes = width && height ? `${width}x${height}` : undefined

  const fpsList = useMemo(() => {
    if (!caps || !width || !height) return []
    const match = resList.find(r => r.width === width && r.height === height)
    return allowedFpsList(match?.fps, width, height, streamMode)
  }, [caps, resList, width, height, streamMode])

  const fpsOptions = useMemo(() => {
    const opts: { label: string; value: number; disabled?: boolean }[] = fpsList.map(v => ({ label: `${v} fps`, value: v }))
    if (fps > 0 && !fpsList.includes(fps)) {
      opts.push({ label: `${fps} fps`, value: fps, disabled: true })
    }
    return opts
  }, [fpsList, fps])

  const apply = useCallback(async (w: number, h: number, f: number, silent = false) => {
    setBusy(true)
    applyingRef.current = true
    const resChanged = w !== width || h !== height
    try {
      const res = await client.post('/api/video/params', { width: w, height: h, fps: f })
      const nw = res.data.width || w
      const nh = res.data.height || h
      const nf = res.data.fps || f
      setWidth(nw)
      setHeight(nh)
      setFps(nf)
      emitLocalEvent('video_params', { width: nw, height: nh, fps: nf, res_changed: resChanged }, true)
      if (!silent) {
        message.success(t('video.applied'))
        if (streamMode === 'webrtc' && resChanged) {
          onChanged?.()
        }
      }
    } catch (e: any) {
      if (!silent) {
        message.error(t('video.applyFailed') + ': ' + (e?.response?.data?.error || e?.message || ''))
      }
    } finally {
      applyingRef.current = false
      setBusy(false)
    }
  }, [width, height, streamMode, onChanged, t])

  // 仅当用户在当前标签页主动切换到 H.264 / WebRTC（或首次以 H.264 / WebRTC 加载）且当前帧率超限时自动降频，
  // 避免另一个 MJPEG 标签页调到 60fps 时被本标签页反向拉回 30fps
  const initialCheckedRef = useRef(false)
  useEffect(() => {
    if (!caps || !width || !height || !fps || fpsList.length === 0) return
    const modeChanged = prevStreamModeRef.current !== streamMode
    prevStreamModeRef.current = streamMode
    const shouldCheck = !initialCheckedRef.current || modeChanged
    initialCheckedRef.current = true

    if (!shouldCheck) return
    if (streamMode !== 'h264' && streamMode !== 'webrtc') return
    const maxAllowed = fpsList[fpsList.length - 1]
    if (fps > maxAllowed) {
      apply(width, height, maxAllowed, true)
    }
  }, [caps, width, height, fps, fpsList, streamMode, apply])

  const onResChange = (v: string) => {
    const [w, h] = v.split('x').map(Number)
    const match = resList.find(r => r.width === w && r.height === h)
    const validFps = allowedFpsList(match?.fps, w, h, streamMode)
    const nextFps = validFps.includes(fps) ? fps : validFps[validFps.length - 1]
    apply(w, h, nextFps)
  }

  const onFpsChange = (v: number) => {
    apply(width, height, v)
  }

  if (!caps || !caps.available) {
    return null
  }

  return (
    <Space size={4}>
      <Tooltip title={t('video.resolution')}>
        <Select
          size="small"
          style={{ width: 130 }}
          value={currentRes}
          onChange={onResChange}
          options={resOptions}
          disabled={busy || resOptions.length === 0}
          placeholder={t('video.resolution')}
        />
      </Tooltip>
      <Tooltip title={t('video.fps')}>
        <Select
          size="small"
          style={{ width: 95 }}
          value={fps || undefined}
          onChange={onFpsChange}
          options={fpsOptions}
          disabled={busy}
          placeholder={t('video.fps')}
        />
      </Tooltip>
    </Space>
  )
}
