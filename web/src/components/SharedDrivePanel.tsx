import { useState, useEffect, useCallback, useRef } from 'react'
import { Button, Tag, Tooltip, Typography, Popconfirm, message } from 'antd'
import {
  UsbOutlined,
  DisconnectOutlined,
  PlusOutlined,
  DownloadOutlined,
  DeleteOutlined,
  SyncOutlined,
} from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { createWS } from '../api/ws'
import { subscribeServerEvent } from '../api/events'
import client from '../api/client'
import { VirtualFat32Disk, DEFAULT_UDISK_SIZE, type SharedFileEntry } from '../utils/virtualFat32'

const OP_READ_REQ = 0x01
const OP_WRITE_REQ = 0x02
const OP_FLUSH_REQ = 0x03
const OP_READ_RESP = 0x81
const OP_WRITE_ACK = 0x82
const OP_FLUSH_ACK = 0x83

interface SharedDriveSnapshot {
  mounted: boolean
  mounting: boolean
  remoteTabMounted: boolean
  refreshing: boolean
  ioState: 'idle' | 'read' | 'write'
  files: SharedFileEntry[]
}

// 模块级单例会话：切换网页全屏 / 显示器全屏 / 收起悬浮控制抽屉时保持虚拟 U 盘不断开
const sharedDriveSession: {
  ws: WebSocket | null
  disk: VirtualFat32Disk | null
  ioQueue: Promise<void>
  lastRemoteWriteMs: number
  parseTimer: ReturnType<typeof setTimeout> | null
  ioIdleTimer: ReturnType<typeof setTimeout> | null
  state: SharedDriveSnapshot
  listeners: Set<() => void>
} = {
  ws: null,
  disk: null,
  ioQueue: Promise.resolve(),
  lastRemoteWriteMs: 0,
  parseTimer: null,
  ioIdleTimer: null,
  state: {
    mounted: false,
    mounting: false,
    remoteTabMounted: false,
    refreshing: false,
    ioState: 'idle',
    files: [],
  },
  listeners: new Set(),
}

function updateSessionState(patch: Partial<SharedDriveSnapshot>) {
  sharedDriveSession.state = { ...sharedDriveSession.state, ...patch }
  sharedDriveSession.listeners.forEach((fn) => fn())
}

function refreshFilesFromDisk() {
  if (!sharedDriveSession.disk) {
    updateSessionState({ files: [] })
    return
  }
  const list = sharedDriveSession.disk.listFiles()
  updateSessionState({ files: list })
}

function scheduleFilesParse(delayMs = 280) {
  if (sharedDriveSession.parseTimer) {
    clearTimeout(sharedDriveSession.parseTimer)
  }
  sharedDriveSession.parseTimer = setTimeout(() => {
    sharedDriveSession.parseTimer = null
    refreshFilesFromDisk()
  }, delayMs)
}

function markIoActivity(kind: 'read' | 'write') {
  if (sharedDriveSession.state.ioState !== kind) {
    updateSessionState({ ioState: kind })
  }
  if (sharedDriveSession.ioIdleTimer) {
    clearTimeout(sharedDriveSession.ioIdleTimer)
  }
  sharedDriveSession.ioIdleTimer = setTimeout(() => {
    sharedDriveSession.ioIdleTimer = null
    updateSessionState({ ioState: 'idle' })
  }, 600)
}

export function closeSharedDriveSession() {
  if (sharedDriveSession.parseTimer) {
    clearTimeout(sharedDriveSession.parseTimer)
    sharedDriveSession.parseTimer = null
  }
  if (sharedDriveSession.ioIdleTimer) {
    clearTimeout(sharedDriveSession.ioIdleTimer)
    sharedDriveSession.ioIdleTimer = null
  }
  const ws = sharedDriveSession.ws
  sharedDriveSession.ws = null
  sharedDriveSession.disk = null
  updateSessionState({
    mounted: false,
    mounting: false,
    remoteTabMounted: false,
    refreshing: false,
    ioState: 'idle',
    files: [],
  })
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

function makeAckPacket(op: number, reqId: number, status: number): ArrayBuffer {
  const pkt = new Uint8Array(6)
  const dv = new DataView(pkt.buffer)
  pkt[0] = op
  dv.setUint32(1, reqId, false)
  pkt[5] = status
  return pkt.buffer
}

export default function SharedDrivePanel() {
  const { t } = useTranslation()
  const [snap, setSnap] = useState<SharedDriveSnapshot>(() => sharedDriveSession.state)
  const [dragOver, setDragOver] = useState(false)
  const fileInputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const sync = () => setSnap(sharedDriveSession.state)
    sharedDriveSession.listeners.add(sync)
    sync()
    return () => {
      sharedDriveSession.listeners.delete(sync)
    }
  }, [])

  // 查询初始状态 & 订阅跨标签页 udisk_status 广播
  useEffect(() => {
    if (!sharedDriveSession.ws) {
      client
        .get<{ mounted: boolean }>('/api/udisk/status')
        .then((res) => {
          if (!sharedDriveSession.ws) {
            updateSessionState({ remoteTabMounted: !!res.data?.mounted })
          }
        })
        .catch(() => {})
    }

    return subscribeServerEvent('udisk_status', (data) => {
      if (!data || typeof data !== 'object') return
      const isMounted = !!data.mounted
      if (!sharedDriveSession.ws) {
        updateSessionState({ remoteTabMounted: isMounted })
      } else if (!isMounted && sharedDriveSession.state.mounted) {
        const ws = sharedDriveSession.ws
        sharedDriveSession.ws = null
        sharedDriveSession.disk = null
        updateSessionState({
          mounted: false,
          mounting: false,
          remoteTabMounted: false,
          refreshing: false,
          ioState: 'idle',
          files: [],
        })
        ws.onclose = null
        ws.close()
      }
    })
  }, [])

  // 等待被控端写空闲（防止被控端正在往 U 盘拷贝一半时前端强制脉冲重插）
  const waitRemoteWriteIdle = useCallback(async () => {
    for (let i = 0; i < 12; i++) {
      const elapsed = Date.now() - sharedDriveSession.lastRemoteWriteMs
      if (elapsed >= 1200) return
      await new Promise((r) => setTimeout(r, Math.min(400, 1250 - elapsed)))
    }
  }, [])

  const startMount = useCallback(
    (initialFiles?: File[]) => {
      if (sharedDriveSession.ws) {
        const prev = sharedDriveSession.ws
        sharedDriveSession.ws = null
        prev.onclose = null
        prev.close()
      }

      const disk = new VirtualFat32Disk(DEFAULT_UDISK_SIZE, 'SLIMKVM')
      if (initialFiles && initialFiles.length > 0) {
        const res = disk.addFrontendFiles(initialFiles)
        if (res.skippedReason) {
          message.warning(res.skippedReason)
        }
      }
      sharedDriveSession.disk = disk
      sharedDriveSession.ioQueue = Promise.resolve()
      updateSessionState({
        mounting: true,
        mounted: false,
        remoteTabMounted: false,
        files: disk.listFiles(),
      })

      const ws = createWS('/ws/udisk')
      ws.binaryType = 'arraybuffer'
      sharedDriveSession.ws = ws

      ws.onopen = () => {
        if (sharedDriveSession.ws !== ws) return
        ws.send(
          JSON.stringify({
            type: 'mount',
            data: { label: disk.label, size: disk.totalBytes },
          }),
        )
      }

      ws.onmessage = (event) => {
        if (sharedDriveSession.ws !== ws) return

        if (event.data instanceof ArrayBuffer) {
          const buf = event.data
          if (buf.byteLength < 17) return
          const dv = new DataView(buf)
          const op = dv.getUint8(0)
          const reqId = dv.getUint32(1, false)
          const offHi = dv.getUint32(5, false)
          const offLo = dv.getUint32(9, false)
          const offset = offHi * 4294967296 + offLo
          const length = dv.getUint32(13, false)

          sharedDriveSession.ioQueue = sharedDriveSession.ioQueue
            .then(async () => {
              const activeDisk = sharedDriveSession.disk
              if (!activeDisk || ws.readyState !== WebSocket.OPEN) return

              if (op === OP_READ_REQ) {
                markIoActivity('read')
                const bytes = await activeDisk.readRange(offset, length)
                if (ws.readyState !== WebSocket.OPEN) return
                const pkt = new Uint8Array(6 + bytes.byteLength)
                const pdv = new DataView(pkt.buffer)
                pkt[0] = OP_READ_RESP
                pdv.setUint32(1, reqId, false)
                pkt[5] = 0
                pkt.set(bytes, 6)
                ws.send(pkt.buffer)
              } else if (op === OP_WRITE_REQ) {
                markIoActivity('write')
                sharedDriveSession.lastRemoteWriteMs = Date.now()
                const payloadLen = Math.min(length, buf.byteLength - 17)
                const payload = new Uint8Array(buf, 17, Math.max(0, payloadLen))
                await activeDisk.writeRange(offset, payload)
                if (ws.readyState === WebSocket.OPEN) {
                  ws.send(makeAckPacket(OP_WRITE_ACK, reqId, 0))
                }
                scheduleFilesParse(320)
              } else if (op === OP_FLUSH_REQ) {
                if (ws.readyState === WebSocket.OPEN) {
                  ws.send(makeAckPacket(OP_FLUSH_ACK, reqId, 0))
                }
                refreshFilesFromDisk()
              }
            })
            .catch(() => {
              if (ws.readyState === WebSocket.OPEN) {
                const errOp =
                  op === OP_READ_REQ ? OP_READ_RESP : op === OP_WRITE_REQ ? OP_WRITE_ACK : OP_FLUSH_ACK
                ws.send(makeAckPacket(errOp, reqId, 5))
              }
            })
          return
        }

        if (typeof event.data === 'string') {
          try {
            const parsed = JSON.parse(event.data)
            if (parsed.type === 'status' && parsed.data) {
              const st = parsed.data
              if (st.status === 'mounted') {
                updateSessionState({
                  mounted: true,
                  mounting: false,
                  remoteTabMounted: false,
                  files: sharedDriveSession.disk?.listFiles() || [],
                })
                message.success(t('udisk.mountSuccess'))
              } else if (st.status === 'refreshed') {
                updateSessionState({ refreshing: false })
              } else if (st.status === 'synced') {
                updateSessionState({ refreshing: false })
                refreshFilesFromDisk()
              } else if (st.status === 'unmounted') {
                sharedDriveSession.disk = null
                updateSessionState({
                  mounted: false,
                  mounting: false,
                  remoteTabMounted: false,
                  refreshing: false,
                  ioState: 'idle',
                  files: [],
                })
                if (sharedDriveSession.ws === ws) {
                  sharedDriveSession.ws = null
                  ws.onclose = null
                  ws.close()
                }
              } else if (st.status === 'error') {
                updateSessionState({ mounting: false, refreshing: false })
                message.error(t('udisk.mountError', { msg: st.message || 'error' }))
                if (!sharedDriveSession.state.mounted && sharedDriveSession.ws === ws) {
                  sharedDriveSession.ws = null
                  sharedDriveSession.disk = null
                  ws.onclose = null
                  ws.close()
                }
              }
            }
          } catch {
            // ignore
          }
        }
      }

      ws.onerror = () => {
        if (sharedDriveSession.ws !== ws) return
        if (sharedDriveSession.state.mounting) {
          message.error(t('udisk.mountError', { msg: 'WebSocket error' }))
        }
      }

      ws.onclose = () => {
        if (sharedDriveSession.ws !== ws) return
        sharedDriveSession.ws = null
        sharedDriveSession.disk = null
        updateSessionState({
          mounted: false,
          mounting: false,
          refreshing: false,
          ioState: 'idle',
          files: [],
        })
      }
    },
    [t],
  )

  const addFilesToDrive = useCallback(
    async (fileList: FileList | File[]) => {
      const arr = Array.from(fileList).filter((f) => f && f.name)
      if (arr.length === 0) return

      // 若尚未挂载，自动合成虚拟 U 盘并立即挂载上线
      if (!sharedDriveSession.state.mounted || !sharedDriveSession.disk || !sharedDriveSession.ws) {
        startMount(arr)
        return
      }

      updateSessionState({ refreshing: true })
      await waitRemoteWriteIdle()

      await (sharedDriveSession.ioQueue = sharedDriveSession.ioQueue.then(async () => {
        const disk = sharedDriveSession.disk
        const ws = sharedDriveSession.ws
        if (!disk || !ws) return
        const res = disk.addFrontendFiles(arr)
        if (res.skippedReason) {
          message.warning(res.skippedReason)
        }
        refreshFilesFromDisk()
        if (res.added > 0 && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'refresh', data: {} }))
          message.success(t('udisk.filesAdded', { count: res.added }))
        } else {
          updateSessionState({ refreshing: false })
        }
      }))
    },
    [startMount, waitRemoteWriteIdle, t],
  )

  const handleFileInputChange = useCallback(
    (e: React.ChangeEvent<HTMLInputElement>) => {
      if (e.target.files && e.target.files.length > 0) {
        void addFilesToDrive(e.target.files)
      }
      e.target.value = ''
    },
    [addFilesToDrive],
  )

  const handleDeleteFile = useCallback(
    async (entry: SharedFileEntry) => {
      if (!sharedDriveSession.disk || !sharedDriveSession.ws) return
      updateSessionState({ refreshing: true })
      await waitRemoteWriteIdle()

      await (sharedDriveSession.ioQueue = sharedDriveSession.ioQueue.then(async () => {
        const disk = sharedDriveSession.disk
        const ws = sharedDriveSession.ws
        if (!disk || !ws) return
        disk.deleteFile(entry)
        refreshFilesFromDisk()
        if (ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'refresh', data: {} }))
          message.success(t('udisk.deleted', { name: entry.name }))
        } else {
          updateSessionState({ refreshing: false })
        }
      }))
    },
    [waitRemoteWriteIdle, t],
  )

  const handleDownloadFile = useCallback(
    (entry: SharedFileEntry) => {
      const disk = sharedDriveSession.disk
      if (!disk) return
      try {
        const blob = disk.extractFileBlob(entry)
        const url = URL.createObjectURL(blob)
        const a = document.createElement('a')
        a.href = url
        a.download = entry.name
        document.body.appendChild(a)
        a.click()
        document.body.removeChild(a)
        setTimeout(() => URL.revokeObjectURL(url), 30000)
      } catch (err: any) {
        message.error(err?.message || 'Download failed')
      }
    },
    [],
  )

  const handleManualSync = useCallback(() => {
    const ws = sharedDriveSession.ws
    if (ws && ws.readyState === WebSocket.OPEN) {
      updateSessionState({ refreshing: true })
      ws.send(JSON.stringify({ type: 'sync', data: {} }))
    } else {
      refreshFilesFromDisk()
    }
  }, [])

  const handleUnmount = useCallback(async () => {
    const ws = sharedDriveSession.ws
    sharedDriveSession.ws = null
    sharedDriveSession.disk = null
    updateSessionState({
      mounted: false,
      mounting: false,
      remoteTabMounted: false,
      refreshing: false,
      ioState: 'idle',
      files: [],
    })
    if (ws) {
      ws.onclose = null
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'unmount', data: {} }))
        setTimeout(() => ws.close(), 150)
      } else {
        ws.close()
      }
      message.success(t('udisk.unmountSuccess'))
    } else {
      try {
        await client.post('/api/udisk/unmount', {})
        message.success(t('udisk.unmountSuccess'))
      } catch (err: any) {
        message.error(err?.response?.data?.error || err?.message || 'Unmount failed')
      }
    }
  }, [t])

  const onDrop = useCallback(
    (e: React.DragEvent<HTMLDivElement>) => {
      e.preventDefault()
      setDragOver(false)
      if (e.dataTransfer?.files && e.dataTransfer.files.length > 0) {
        void addFilesToDrive(e.dataTransfer.files)
      }
    },
    [addFilesToDrive],
  )

  const btnStyle: React.CSSProperties = { flex: 1, height: 32, fontSize: 13, padding: '0 8px' }
  const iconBtnStyle: React.CSSProperties = { width: 28, height: 28, padding: 0, flexShrink: 0 }

  return (
    <div
      style={{ padding: '8px 0' }}
      onDragOver={(e) => {
        e.preventDefault()
        if (!dragOver) setDragOver(true)
      }}
      onDragLeave={() => setDragOver(false)}
      onDrop={onDrop}
    >
      {/* 顶部挂载/断开状态栏 */}
      {!snap.mounted && !snap.remoteTabMounted ? (
        <div style={{ display: 'flex', gap: 8 }}>
          <Tooltip title={t('udisk.mountTip')}>
            <Button
              icon={<UsbOutlined />}
              loading={snap.mounting}
              disabled={snap.mounting}
              onClick={() => startMount()}
              style={btnStyle}
            >
              {t('udisk.mountEmpty')}
            </Button>
          </Tooltip>
          <Tooltip title={t('udisk.addAndMountTip')}>
            <Button
              type="primary"
              icon={<PlusOutlined />}
              disabled={snap.mounting}
              onClick={() => fileInputRef.current?.click()}
              style={btnStyle}
            >
              {t('udisk.addFiles')}
            </Button>
          </Tooltip>
        </div>
      ) : snap.remoteTabMounted && !snap.mounted ? (
        <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
          <Tag
            color="processing"
            style={{
              flex: 1,
              textAlign: 'center',
              margin: 0,
              lineHeight: '30px',
              height: 32,
              fontSize: 12,
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
            }}
          >
            {t('udisk.mountedOtherTab')}
          </Tag>
          <Button icon={<DisconnectOutlined />} danger onClick={handleUnmount} style={btnStyle}>
            {t('udisk.eject')}
          </Button>
        </div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
            <Tag
              color={snap.ioState === 'write' ? 'gold' : snap.ioState === 'read' ? 'cyan' : 'green'}
              style={{
                flex: 1,
                minWidth: 0,
                textAlign: 'center',
                margin: 0,
                lineHeight: '30px',
                height: 32,
                fontSize: 12,
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {snap.ioState === 'write'
                ? t('udisk.ioWriting')
                : snap.ioState === 'read'
                  ? t('udisk.ioReading')
                  : t('udisk.mountedActive')}
            </Tag>
            <Tooltip title={t('udisk.syncTip')}>
              <Button
                icon={<SyncOutlined spin={snap.refreshing} />}
                onClick={handleManualSync}
                style={{ width: 32, height: 32, padding: 0, flexShrink: 0 }}
              />
            </Tooltip>
            <Button
              icon={<DisconnectOutlined />}
              danger
              onClick={handleUnmount}
              style={{ height: 32, fontSize: 12, padding: '0 10px', flexShrink: 0 }}
            >
              {t('udisk.eject')}
            </Button>
          </div>

          <Button
            icon={<PlusOutlined />}
            loading={snap.refreshing}
            onClick={() => fileInputRef.current?.click()}
            style={{
              width: '100%',
              height: 32,
              fontSize: 12,
              borderStyle: 'dashed',
              borderColor: dragOver ? '#1677ff' : undefined,
            }}
          >
            {t('udisk.dropOrAdd')}
          </Button>
        </div>
      )}

      {/* 拖拽提示框（未挂载时也可直接拖入自动挂载） */}
      {!snap.mounted && !snap.remoteTabMounted && (
        <div
          onClick={() => fileInputRef.current?.click()}
          style={{
            marginTop: 8,
            padding: '8px 10px',
            borderRadius: 6,
            border: `1px dashed ${dragOver ? '#1677ff' : 'rgba(255,255,255,0.16)'}`,
            background: dragOver ? 'rgba(22,119,255,0.08)' : 'rgba(255,255,255,0.02)',
            cursor: 'pointer',
            textAlign: 'center',
          }}
        >
          <Typography.Text type="secondary" style={{ fontSize: 11 }}>
            {t('udisk.hint')}
          </Typography.Text>
        </div>
      )}

      {/* 共享 U 盘实时双向文件列表 */}
      {snap.mounted && (
        <div style={{ marginTop: 8, display: 'flex', flexDirection: 'column', gap: 6, maxHeight: 220, overflowY: 'auto' }}>
          {snap.files.length === 0 ? (
            <Typography.Text type="secondary" style={{ fontSize: 12, textAlign: 'center', padding: '8px 0' }}>
              {t('udisk.emptyFiles')}
            </Typography.Text>
          ) : (
            snap.files.map((item) => (
              <div
                key={item.id}
                style={{
                  display: 'flex',
                  gap: 5,
                  alignItems: 'center',
                  padding: '4px 6px',
                  borderRadius: 6,
                  background: 'rgba(255,255,255,0.04)',
                }}
              >
                <Tooltip title={`${item.path} · ${formatSize(item.size)}`} mouseEnterDelay={0.2}>
                  <div style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column' }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
                      <span
                        style={{
                          fontSize: 12,
                          color: '#e6e6e6',
                          overflow: 'hidden',
                          textOverflow: 'ellipsis',
                          whiteSpace: 'nowrap',
                        }}
                      >
                        {item.path}
                      </span>
                    </div>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                      <span style={{ fontSize: 10, color: '#8c8c8c' }}>{formatSize(item.size)}</span>
                      <span
                        style={{
                          fontSize: 10,
                          color: item.fromRemote ? '#faad14' : '#36cfc9',
                        }}
                      >
                        {item.fromRemote ? t('udisk.fromRemote') : t('udisk.fromLocal')}
                      </span>
                    </div>
                  </div>
                </Tooltip>
                <Tooltip title={t('udisk.download')}>
                  <Button
                    size="small"
                    type="primary"
                    ghost
                    icon={<DownloadOutlined />}
                    onClick={() => handleDownloadFile(item)}
                    style={iconBtnStyle}
                  />
                </Tooltip>
                <Popconfirm
                  title={t('udisk.deleteConfirm')}
                  okText={t('common.ok')}
                  cancelText={t('common.cancel')}
                  onConfirm={() => handleDeleteFile(item)}
                >
                  <Tooltip title={t('storage.delete')}>
                    <Button size="small" danger icon={<DeleteOutlined />} style={iconBtnStyle} />
                  </Tooltip>
                </Popconfirm>
              </div>
            ))
          )}
        </div>
      )}

      <input
        ref={fileInputRef}
        data-testid="udisk-file-input"
        type="file"
        multiple
        style={{ display: 'none' }}
        onChange={handleFileInputChange}
      />
    </div>
  )
}
