import { useState, useEffect, useCallback, useRef } from 'react'
import { Button, Tag, Tooltip, message, Popconfirm, Progress, Divider, Typography } from 'antd'
import {
  CloudServerOutlined,
  DisconnectOutlined,
  UploadOutlined,
  DeleteOutlined,
  PlayCircleOutlined,
  StopOutlined,
} from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { createWS } from '../api/ws'
import { subscribeServerEvent } from '../api/events'
import client from '../api/client'
import { useAuth } from '../hooks/useAuth'

interface StorageMode {
  mode: string
  local: boolean
  online: boolean
}

interface ISOInfo {
  name: string
  size: number
}

// 模块级在线挂载会话单例：切换网页全屏 / 显示器全屏 / 收起悬浮控制面板时保持 WebSocket NBD 不断开
interface OnlineMountSnapshot {
  mounted: boolean
  mounting: boolean
  name: string
}

const onlineSession: {
  ws: WebSocket | null
  file: File | null
  state: OnlineMountSnapshot
  listeners: Set<() => void>
} = {
  ws: null,
  file: null,
  state: { mounted: false, mounting: false, name: '' },
  listeners: new Set(),
}

function setOnlineSessionState(patch: Partial<OnlineMountSnapshot>) {
  onlineSession.state = { ...onlineSession.state, ...patch }
  onlineSession.listeners.forEach((fn) => fn())
}

export function closeOnlineMountSession() {
  const ws = onlineSession.ws
  onlineSession.ws = null
  onlineSession.file = null
  setOnlineSessionState({ mounted: false, mounting: false, name: '' })
  if (ws) {
    ws.onclose = null
    ws.close()
  }
}

function formatSize(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

function formatSpeed(bytesPerSec: number): string {
  return `${formatSize(Math.max(0, bytesPerSec))}/s`
}

export default function StoragePanel() {
  const { t } = useTranslation()
  const { hasPerm } = useAuth()
  const canVMedia = hasPerm('vmedia')
  const canLocalStorage = hasPerm('storage')

  const [mode, setMode] = useState<StorageMode | null>(null)

  // ---------- online ----------
  const [onlineSnap, setOnlineSnap] = useState<OnlineMountSnapshot>(() => onlineSession.state)
  const onlineFileInputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const sync = () => setOnlineSnap(onlineSession.state)
    onlineSession.listeners.add(sync)
    sync()
    return () => {
      onlineSession.listeners.delete(sync)
    }
  }, [])

  // ---------- local ----------
  const [files, setFiles] = useState<ISOInfo[]>([])
  const [localMounted, setLocalMounted] = useState('')
  const [mountLoading, setMountLoading] = useState<string>('')
  const [uploading, setUploading] = useState(false)
  const [uploadProgress, setUploadProgress] = useState(0)
  const [uploadName, setUploadName] = useState('')
  const [uploadSpeed, setUploadSpeed] = useState(0)
  const speedRef = useRef<{ lastTime: number; lastLoaded: number }>({ lastTime: 0, lastLoaded: 0 })
  const localFileInputRef = useRef<HTMLInputElement>(null)

  const reloadLocal = useCallback(async () => {
    try {
      const res = await client.get<{ files: ISOInfo[], mounted: string }>('/api/storage/list')
      setFiles(res.data.files || [])
      setLocalMounted(res.data.mounted || '')
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    client.get<StorageMode>('/api/storage/mode').then((res) => {
      setMode(res.data)
      if (res.data?.online && canVMedia && !onlineSession.ws) {
        client.get<{ online_mounted: boolean; name?: string }>('/api/vmedia/status').then((st) => {
          if (!onlineSession.ws) {
            setOnlineSessionState({
              mounted: !!st.data.online_mounted,
              mounting: false,
              name: st.data.name || (st.data.online_mounted ? 'ISO' : ''),
            })
          }
        }).catch(() => {})
      }
    }).catch(() => {})
  }, [])

  useEffect(() => {
    const unsubVmedia = subscribeServerEvent('vmedia_status', (data) => {
      if (!data || typeof data !== 'object') return
      // 若当前标签页自己正持有活跃挂载连接，状态以自身 WS 为准；否则同步其他标签页的挂载/卸载状态
      if (!onlineSession.ws) {
        setOnlineSessionState({
          mounted: !!data.online_mounted,
          mounting: false,
          name: data.name || (data.online_mounted ? 'ISO' : ''),
        })
      } else if (!data.online_mounted && onlineSession.state.mounted) {
        const ws = onlineSession.ws
        onlineSession.ws = null
        onlineSession.file = null
        setOnlineSessionState({ mounted: false, mounting: false, name: '' })
        ws.onclose = null
        ws.close()
      }
    })
    const unsubStorage = subscribeServerEvent('storage_changed', () => {
      if (mode?.local && canLocalStorage) reloadLocal()
    })
    return () => {
      unsubVmedia()
      unsubStorage()
    }
  }, [mode, reloadLocal])

  useEffect(() => {
    if (mode?.local && canLocalStorage) reloadLocal()
  }, [mode, canLocalStorage, reloadLocal])

  // ===== online =====
  const handleOnlineFileSelect = useCallback(() => {
    onlineFileInputRef.current?.click()
  }, [])

  const startOnlineMount = useCallback((file: File) => {
    if (onlineSession.ws) {
      const prev = onlineSession.ws
      onlineSession.ws = null
      prev.onclose = null
      prev.close()
    }

    onlineSession.file = file
    setOnlineSessionState({ mounting: true, mounted: false, name: file.name })

    const ws = createWS('/ws/vmedia')
    ws.binaryType = 'arraybuffer'
    onlineSession.ws = ws

    ws.onopen = () => {
      if (onlineSession.ws !== ws) return
      ws.send(JSON.stringify({ type: 'mount', data: { name: file.name, size: file.size } }))
    }

    ws.onmessage = async (event) => {
      if (onlineSession.ws !== ws || typeof event.data !== 'string') return
      const parsed = JSON.parse(event.data)
      if (parsed.type === 'read_request') {
        const req = parsed.data
        const currentFile = onlineSession.file
        if (!currentFile || ws.readyState !== WebSocket.OPEN) return
        const blob = currentFile.slice(req.offset, req.offset + req.length)
        const arrayBuf = await blob.arrayBuffer()
        if (typeof req.num_id === 'number') {
          // 二进制零拷贝回传: [4字节大端 num_id] + [原始扇区字节]，避免 4 倍 JSON 数组膨胀
          const pkt = new Uint8Array(4 + arrayBuf.byteLength)
          new DataView(pkt.buffer).setUint32(0, req.num_id, false)
          pkt.set(new Uint8Array(arrayBuf), 4)
          if (ws.readyState === WebSocket.OPEN) {
            ws.send(pkt.buffer)
          }
        } else {
          const bytes = Array.from(new Uint8Array(arrayBuf))
          if (ws.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify({ type: 'read_response', data: { id: req.id, data: bytes } }))
          }
        }
      } else if (parsed.type === 'status') {
        const status = parsed.data
        if (status.status === 'mounted') {
          setOnlineSessionState({ mounted: true, mounting: false, name: file.name })
          message.success(t('storage.mountSuccess', { name: file.name }))
        } else if (status.status === 'unmounted') {
          onlineSession.file = null
          setOnlineSessionState({ mounted: false, mounting: false, name: '' })
          if (onlineSession.ws === ws) {
            onlineSession.ws = null
            ws.onclose = null
            ws.close()
          }
        } else if (status.status === 'error') {
          const errMsg = status.message?.includes('not supported')
            ? t('storage.nbdNotSupported')
            : t('storage.mountError', { msg: status.message })
          message.error(errMsg)
          onlineSession.file = null
          setOnlineSessionState({ mounted: false, mounting: false, name: '' })
          if (onlineSession.ws === ws) {
            onlineSession.ws = null
            ws.onclose = null
            ws.close()
          }
        }
      }
    }

    ws.onerror = () => {
      if (onlineSession.ws !== ws) return
      if (onlineSession.state.mounting) {
        message.error(t('storage.mountError', { msg: 'WebSocket connection error' }))
      }
    }

    ws.onclose = () => {
      if (onlineSession.ws !== ws) return
      onlineSession.ws = null
      onlineSession.file = null
      setOnlineSessionState({ mounted: false, mounting: false, name: '' })
    }
  }, [t])

  const handleOnlineFileChange = useCallback((e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    if (!file) return
    startOnlineMount(file)
    e.target.value = ''
  }, [startOnlineMount])

  const handleOnlineUnmount = useCallback(async () => {
    const ws = onlineSession.ws
    onlineSession.ws = null
    onlineSession.file = null
    setOnlineSessionState({ mounted: false, mounting: false, name: '' })
    if (ws) {
      ws.onclose = null
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'unmount', data: {} }))
        setTimeout(() => ws.close(), 150)
      } else {
        ws.close()
      }
      message.success(t('storage.unmountSuccess'))
    } else {
      try {
        await client.post('/api/vmedia/unmount', {})
        message.success(t('storage.unmountSuccess'))
      } catch (err: any) {
        message.error(t('storage.unmountFailed') + ': ' + (err?.response?.data?.error || err?.message || ''))
      }
    }
  }, [t])

  // ===== local =====
  const handleLocalUploadClick = useCallback(() => {
    localFileInputRef.current?.click()
  }, [])

  const handleLocalFileChange = useCallback(async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    if (!file) return
    e.target.value = ''

    const form = new FormData()
    form.append('file', file)

    setUploading(true)
    setUploadName(file.name)
    setUploadProgress(0)
    setUploadSpeed(0)
    speedRef.current = { lastTime: Date.now(), lastLoaded: 0 }
    try {
      await client.post('/api/storage/upload', form, {
        headers: { 'Content-Type': 'multipart/form-data' },
        timeout: 0,
        onUploadProgress: (evt) => {
          const now = Date.now()
          const dt = now - speedRef.current.lastTime
          if (dt >= 300) {
            const dBytes = evt.loaded - speedRef.current.lastLoaded
            setUploadSpeed((dBytes * 1000) / dt)
            speedRef.current = { lastTime: now, lastLoaded: evt.loaded }
          }
          if (evt.total) {
            setUploadProgress(Math.round((evt.loaded / evt.total) * 100))
          }
        },
      })
      message.success(t('storage.uploadSuccess', { name: file.name }))
      await reloadLocal()
    } catch (err: any) {
      message.error(t('storage.uploadFailed', { name: file.name }) + ': ' + (err?.response?.data?.error || err?.message || ''))
    } finally {
      setUploading(false)
      setUploadProgress(0)
      setUploadName('')
      setUploadSpeed(0)
    }
  }, [reloadLocal, t])

  const handleMount = useCallback(async (name: string) => {
    setMountLoading(name)
    try {
      await client.post('/api/storage/mount', { filename: name })
      message.success(t('storage.mountSuccess', { name }))
      await reloadLocal()
    } catch (err: any) {
      message.error(t('storage.mountFailed') + ': ' + (err?.response?.data?.error || err?.message || ''))
    } finally {
      setMountLoading('')
    }
  }, [reloadLocal, t])

  const handleUnmount = useCallback(async () => {
    setMountLoading('__unmount__')
    try {
      await client.post('/api/storage/unmount', {})
      message.success(t('storage.unmountSuccess'))
      await reloadLocal()
    } catch (err: any) {
      message.error(t('storage.unmountFailed') + ': ' + (err?.response?.data?.error || err?.message || ''))
    } finally {
      setMountLoading('')
    }
  }, [reloadLocal, t])

  const handleDelete = useCallback(async (name: string) => {
    try {
      await client.post('/api/storage/delete', { filename: name })
      message.success(t('storage.deleteSuccess', { name }))
      await reloadLocal()
    } catch (err: any) {
      message.error(t('storage.deleteFailed') + ': ' + (err?.response?.data?.error || err?.message || ''))
    }
  }, [reloadLocal, t])

  const btnStyle: React.CSSProperties = { flex: 1, height: 32, fontSize: 13, padding: '0 8px' }
  const iconBtnStyle: React.CSSProperties = { width: 32, height: 32, padding: 0, flexShrink: 0 }

  if (!mode) return null

  return (
    <div style={{ padding: '8px 0' }}>
      {mode.online && canVMedia && (
        <div>
          <div style={{ display: 'flex', gap: 8 }}>
            {!onlineSnap.mounted ? (
              <Button
                icon={<CloudServerOutlined />}
                loading={onlineSnap.mounting}
                disabled={onlineSnap.mounting}
                onClick={handleOnlineFileSelect}
                style={{ ...btnStyle, width: '100%' }}
              >
                {t('storage.onlineMount')}
              </Button>
            ) : (
              <>
                <Tag color="cyan" style={{ flex: 1, textAlign: 'center', margin: 0, lineHeight: '30px', height: 32, fontSize: 12, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={onlineSnap.name}>
                  {onlineSnap.name}
                </Tag>
                <Button icon={<DisconnectOutlined />} onClick={handleOnlineUnmount} danger style={btnStyle}>
                  {t('storage.onlineUnmount')}
                </Button>
              </>
            )}
          </div>
          <input
            ref={onlineFileInputRef}
            data-testid="online-mount-input"
            type="file"
            accept=".iso,.img"
            style={{ display: 'none' }}
            onChange={handleOnlineFileChange}
          />
        </div>
      )}

      {mode.online && canVMedia && mode.local && canLocalStorage && <Divider style={{ margin: '12px 0' }} />}

      {mode.local && canLocalStorage && (
        <div>
          <Button
            icon={<UploadOutlined />}
            onClick={handleLocalUploadClick}
            loading={uploading}
            disabled={uploading}
            style={{ ...btnStyle, width: '100%' }}
          >
            {uploading ? `${t('storage.uploading')} ${uploadProgress}%` : t('storage.upload')}
          </Button>
          {uploading && (
            <div style={{ marginTop: 6 }}>
              <Progress percent={uploadProgress} size="small" status="active" />
              <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                <Typography.Text
                  type="secondary"
                  style={{ fontSize: 11, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
                  title={uploadName}
                >
                  {uploadName}
                </Typography.Text>
                <Typography.Text type="secondary" style={{ fontSize: 11, flexShrink: 0 }}>
                  {formatSpeed(uploadSpeed)}
                </Typography.Text>
              </div>
            </div>
          )}

          <div style={{ marginTop: 8, display: 'flex', flexDirection: 'column', gap: 6 }}>
            {files.length === 0 && (
              <Typography.Text type="secondary" style={{ fontSize: 12, textAlign: 'center', padding: '8px 0' }}>
                {t('storage.noFiles')}
              </Typography.Text>
            )}
            {files.map((f) => {
              const mounted = f.name === localMounted
              return (
                <div key={f.name} style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
                  <Tooltip title={`${f.name} · ${formatSize(f.size)}`} mouseEnterDelay={0.3}>
                    <Tag
                      color={mounted ? 'green' : 'default'}
                      style={{
                        flex: 1,
                        minWidth: 0,
                        margin: 0,
                        lineHeight: '30px',
                        height: 32,
                        fontSize: 12,
                        padding: '0 8px',
                        overflow: 'hidden',
                        textOverflow: 'ellipsis',
                        whiteSpace: 'nowrap',
                        color: mounted ? undefined : '#bbb',
                      }}
                    >
                      {f.name}
                    </Tag>
                  </Tooltip>
                  {mounted ? (
                    <Tooltip title={t('storage.unmount')}>
                      <Button
                        icon={<StopOutlined />}
                        loading={mountLoading === '__unmount__'}
                        onClick={handleUnmount}
                        danger
                        style={iconBtnStyle}
                      />
                    </Tooltip>
                  ) : (
                    <Tooltip title={t('storage.mount')}>
                      <Button
                        icon={<PlayCircleOutlined />}
                        loading={mountLoading === f.name}
                        onClick={() => handleMount(f.name)}
                        style={iconBtnStyle}
                      />
                    </Tooltip>
                  )}
                  <Popconfirm
                    title={t('storage.deleteConfirm')}
                    okText={t('common.ok')}
                    cancelText={t('common.cancel')}
                    onConfirm={() => handleDelete(f.name)}
                    disabled={mounted}
                  >
                    <Tooltip title={t('storage.delete')}>
                      <Button
                        icon={<DeleteOutlined />}
                        danger
                        disabled={mounted}
                        style={iconBtnStyle}
                      />
                    </Tooltip>
                  </Popconfirm>
                </div>
              )
            })}
          </div>
          <input ref={localFileInputRef} type="file" accept=".iso,.img" style={{ display: 'none' }} onChange={handleLocalFileChange} />
        </div>
      )}
    </div>
  )
}
