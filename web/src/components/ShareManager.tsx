import { useState, useEffect, useCallback, useMemo } from 'react'
import {
  Modal, Button, Form, Input, InputNumber, message, Popconfirm, Tag, Space, Typography, Alert, Divider, Tooltip, Pagination,
} from 'antd'
import { CopyOutlined, ShareAltOutlined, DeleteOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import client from '../api/client'

interface PermToggleProps {
  value?: string[]
  onChange?: (v: string[]) => void
  options: string[]
  labelOf: (p: string) => string
}

function PermToggle({ value = [], onChange, options, labelOf }: PermToggleProps) {
  const toggle = (p: string) => {
    const next = value.includes(p) ? value.filter(v => v !== p) : [...value, p]
    onChange?.(next)
  }
  return (
    <Space size={6} wrap>
      {options.map(p => {
        const on = value.includes(p)
        return (
          <Button
            key={p}
            onClick={() => toggle(p)}
            style={{
              height: 32,
              fontSize: 13,
              opacity: on ? 1 : 0.55,
              ...(on ? {
                backgroundColor: 'rgba(255, 255, 255, 0.1)',
                borderColor: 'rgba(255, 255, 255, 0.45)',
                color: '#fff',
              } : {}),
            }}
          >
            {labelOf(p)}
          </Button>
        )
      })}
    </Space>
  )
}

interface ShareItem {
  id: string
  name: string
  creator: string
  permissions: string[]
  streams?: string[]
  created_at: number
  expires_at: number
  max_uses: number
  used_count: number
  token_ttl_sec: number
  expired: boolean
  exhausted: boolean
}

interface CreateResp {
  id: string
  key: string
  path: string
  share: ShareItem
}

interface Props {
  open: boolean
  onClose: () => void
}

function copyTextFallback(text: string): Promise<void> {
  if (navigator.clipboard && window.isSecureContext) {
    return navigator.clipboard.writeText(text)
  }
  return new Promise((resolve, reject) => {
    try {
      const ta = document.createElement('textarea')
      ta.value = text
      ta.style.position = 'fixed'
      ta.style.left = '-9999px'
      ta.style.top = '0'
      document.body.appendChild(ta)
      ta.focus()
      ta.select()
      const ok = document.execCommand('copy')
      document.body.removeChild(ta)
      if (ok) resolve()
      else reject(new Error('execCommand copy failed'))
    } catch (e) {
      reject(e)
    }
  })
}

export default function ShareManager({ open, onClose }: Props) {
  const { t } = useTranslation()
  const [shares, setShares] = useState<ShareItem[]>([])
  const [availablePerms, setAvailablePerms] = useState<string[]>([])
  const [availableStreams, setAvailableStreams] = useState<string[]>(['h264', 'webrtc', 'mjpeg'])
  const [clockOffsetSec, setClockOffsetSec] = useState<number>(0)
  const [created, setCreated] = useState<CreateResp | null>(null)
  const [creating, setCreating] = useState(false)
  const [page, setPage] = useState(1)
  const pageSize = 3
  const [form] = Form.useForm()
  const linkTtl = Form.useWatch('ttl_min', form) as number | undefined

  const reload = useCallback(async () => {
    try {
      const res = await client.get<{
        shares: ShareItem[]
        available_permissions: string[]
        available_streams?: string[]
        server_now?: number
      }>('/api/shares')
      setShares(res.data.shares || [])
      setAvailablePerms(res.data.available_permissions || [])
      if (Array.isArray(res.data.available_streams) && res.data.available_streams.length > 0) {
        setAvailableStreams(res.data.available_streams)
      }
      if (typeof res.data.server_now === 'number' && res.data.server_now > 0) {
        setClockOffsetSec(Math.floor(Date.now() / 1000) - res.data.server_now)
      }
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    if (!open) return
    reload()
    const timer = setInterval(reload, 5000)
    return () => clearInterval(timer)
  }, [open, reload])

  const handleCreate = useCallback(async (values: any) => {
    setCreating(true)
    try {
      const res = await client.post<CreateResp>('/api/shares', {
        name: values.name || '',
        permissions: values.permissions,
        streams: values.streams,
        ttl_sec: values.ttl_min ? values.ttl_min * 60 : 3600,
        max_uses: values.max_uses ?? 1,
        token_ttl_sec: values.token_ttl_min ? values.token_ttl_min * 60 : (values.ttl_min || 60) * 60,
      })
      setCreated(res.data)
      form.resetFields()
      const url = fullURL(res.data.path)
      try {
        await copyTextFallback(url)
        message.success(t('share.autoCopied'))
      } catch {
        message.warning(t('share.copyFailed'))
      }
      await reload()
    } catch (err: any) {
      message.error(t('share.createFailed') + ': ' + (err?.message || ''))
    } finally {
      setCreating(false)
    }
  }, [form, reload, t])

  const handleDelete = useCallback(async (id: string) => {
    try {
      await client.delete(`/api/shares/${id}`)
      message.success(t('share.revoked'))
      await reload()
    } catch (err: any) {
      message.error(t('share.revokeFailed') + ': ' + (err?.message || ''))
    }
  }, [reload, t])

  const fullURL = (path: string) => `${window.location.origin}${path}`

  const handleCopy = useCallback(async (id: string) => {
    try {
      const res = await client.post<CreateResp>(`/api/shares/${id}/rotate`)
      const url = fullURL(res.data.path)
      await copyTextFallback(url)
      message.success(t('share.rotatedCopied'))
      await reload()
    } catch (err: any) {
      message.error(t('share.copyFailed') + ': ' + (err?.message || ''))
    }
  }, [reload, t])

  const iconBtnStyle: React.CSSProperties = { width: 32, height: 32, padding: 0, flexShrink: 0 }
  const inputStyle: React.CSSProperties = { height: 32 }

  const formatTime = (sec: number) => {
    const d = new Date((sec + clockOffsetSec) * 1000)
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
  }

  const statusTag = (s: ShareItem) =>
    s.expired ? <Tag color="red" style={{ margin: 0 }}>{t('share.expired')}</Tag>
      : s.exhausted ? <Tag color="orange" style={{ margin: 0 }}>{t('share.exhausted')}</Tag>
        : <Tag color="green" style={{ margin: 0 }}>{t('share.active')}</Tag>

  const rank = (s: ShareItem) => s.expired || s.exhausted ? 1 : 0
  const sortedShares = useMemo(() => {
    return [...shares].sort((a, b) => {
      const r = rank(a) - rank(b)
      if (r !== 0) return r
      return b.created_at - a.created_at // 同组内按创建时间新→旧
    })
  }, [shares])
  const total = sortedShares.length
  const pageShares = sortedShares.slice((page - 1) * pageSize, page * pageSize)
  useEffect(() => {
    const maxPage = Math.max(1, Math.ceil(total / pageSize))
    if (page > maxPage) setPage(maxPage)
  }, [total, page])

  return (
    <Modal
      title={<Space size={8}><ShareAltOutlined /> {t('share.title')}</Space>}
      open={open}
      onCancel={() => { setCreated(null); onClose() }}
      footer={null}
      width={640}
      styles={{ body: { paddingTop: 12 } }}
    >
      {created && (
        <Alert
          type="success"
          showIcon
          style={{ marginBottom: 12, fontSize: 12 }}
          message={`${created.share.name || `#${created.id}`} · ${t('share.createdTitle')}`}
          description={
            <div>
              <div style={{ marginBottom: 6 }}>
                <Typography.Text code copyable={{ text: fullURL(created.path) }} style={{ fontSize: 12 }}>
                  {fullURL(created.path)}
                </Typography.Text>
              </div>
              <Typography.Text type="warning" style={{ fontSize: 11 }}>
                {t('share.warnOnceShown')}
              </Typography.Text>
            </div>
          }
        />
      )}

      <Form
        form={form}
        layout="vertical"
        onFinish={handleCreate}
        size="small"
        initialValues={{ permissions: ['view'], streams: ['h264', 'webrtc'], ttl_min: 60, max_uses: 1, token_ttl_min: 60 }}
        onValuesChange={(_, all) => {
          // token_ttl_min 不得大于 ttl_min
          const link = Number(all.ttl_min) || 0
          const tok = Number(all.token_ttl_min) || 0
          if (link > 0 && tok > link) {
            form.setFieldValue('token_ttl_min', link)
          }
        }}
      >
        <Form.Item name="name" label={t('share.name')} style={{ marginBottom: 8 }}>
          <Input placeholder={t('share.namePlaceholder')} style={inputStyle} />
        </Form.Item>
        <Form.Item
          name="permissions"
          label={t('share.permissions')}
          required={false}
          rules={[{ required: true, message: t('share.permRequired') }]}
          style={{ marginBottom: 8 }}
        >
          <PermToggle options={availablePerms} labelOf={(p) => t(`share.perm.${p}`, p)} />
        </Form.Item>
        <Form.Item
          name="streams"
          label={t('share.streams')}
          tooltip={t('share.streamsHint')}
          required={false}
          rules={[{ required: true, message: t('share.streamRequired') }]}
          style={{ marginBottom: 8 }}
        >
          <PermToggle options={availableStreams} labelOf={(s) => t(`share.stream.${s}`, s.toUpperCase())} />
        </Form.Item>
        <div style={{ display: 'flex', gap: 8, marginBottom: 12 }}>
          <Form.Item
            name="ttl_min"
            label={t('share.linkTtlMin')}
            tooltip={t('share.linkTtlHint')}
            style={{ flex: 1, marginBottom: 0 }}
          >
            <InputNumber
              size="middle"
              min={1}
              max={10080}
              addonAfter={t('share.unitMin')}
              style={{ width: '100%' }}
              controls={false}
            />
          </Form.Item>
          <Form.Item
            name="token_ttl_min"
            label={t('share.tokenTtlMin')}
            tooltip={t('share.tokenTtlHint')}
            style={{ flex: 1, marginBottom: 0 }}
          >
            <InputNumber
              size="middle"
              min={1}
              max={linkTtl || 10080}
              addonAfter={t('share.unitMin')}
              style={{ width: '100%' }}
              controls={false}
            />
          </Form.Item>
          <Form.Item
            name="max_uses"
            label={t('share.maxUses')}
            tooltip={t('share.maxUsesHint')}
            style={{ width: 120, marginBottom: 0 }}
          >
            <InputNumber
              size="middle"
              min={0}
              style={{ width: '100%' }}
              controls={false}
            />
          </Form.Item>
        </div>
        <Form.Item style={{ marginBottom: 0 }}>
          <Button
            htmlType="submit"
            icon={<ShareAltOutlined />}
            loading={creating}
            block
            style={{ height: 32, fontSize: 13 }}
          >
            {t('share.createButton')}
          </Button>
        </Form.Item>
      </Form>

      <Divider style={{ margin: '12px 0 8px' }} orientation="left" plain>
        <span style={{ fontSize: 12 }}>{t('share.existing')}</span>
      </Divider>

      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
        {total === 0 && (
          <Typography.Text type="secondary" style={{ fontSize: 12, textAlign: 'center', padding: '8px 0' }}>
            {t('share.empty')}
          </Typography.Text>
        )}
        {pageShares.map(s => (
          <div
            key={s.id}
            style={{
              display: 'flex',
              gap: 8,
              alignItems: 'center',
              padding: '6px 8px',
              border: '1px solid rgba(255,255,255,0.08)',
              borderRadius: 4,
              background: 'rgba(255,255,255,0.02)',
            }}
          >
            <div style={{ flex: 1, minWidth: 0 }}>
              <div style={{ display: 'flex', gap: 6, alignItems: 'center', marginBottom: 2 }}>
                <Typography.Text
                  strong
                  style={{ fontSize: 13, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
                  title={s.name || s.id}
                >
                  {s.name || <Typography.Text type="secondary">#{s.id}</Typography.Text>}
                </Typography.Text>
                {statusTag(s)}
              </div>
              <Space size={4} wrap style={{ marginBottom: 2 }}>
                {s.permissions.map(p => (
                  <Tag
                    key={p}
                    style={{
                      margin: 0,
                      fontSize: 11,
                      lineHeight: '18px',
                      backgroundColor: 'rgba(255, 255, 255, 0.08)',
                      borderColor: 'rgba(255, 255, 255, 0.25)',
                      color: '#fff',
                    }}
                  >
                    {t(`share.perm.${p}`, p)}
                  </Tag>
                ))}
                {(s.streams && s.streams.length > 0 ? s.streams : ['h264', 'webrtc']).map(st => (
                  <Tag
                    key={`stream-${st}`}
                    style={{
                      margin: 0,
                      fontSize: 11,
                      lineHeight: '18px',
                      backgroundColor: st === 'mjpeg' ? 'rgba(250, 173, 20, 0.14)' : 'rgba(22, 119, 255, 0.14)',
                      borderColor: st === 'mjpeg' ? 'rgba(250, 173, 20, 0.45)' : 'rgba(22, 119, 255, 0.45)',
                      color: st === 'mjpeg' ? '#ffd666' : '#91caff',
                    }}
                  >
                    {t(`share.stream.${st}`, st.toUpperCase())}
                  </Tag>
                ))}
              </Space>
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                  {t('share.uses')}: {s.used_count}/{s.max_uses === 0 ? '∞' : s.max_uses}
                  {' · '}
                  {t('share.expires')}: {formatTime(s.expires_at)}
                </Typography.Text>
              </div>
            </div>
            <Popconfirm
              title={t('share.rotateConfirm')}
              okText={t('common.ok')}
              cancelText={t('common.cancel')}
              onConfirm={() => handleCopy(s.id)}
              disabled={s.expired || s.exhausted}
            >
              <Tooltip title={t('share.copyRotate')}>
                <Button
                  icon={<CopyOutlined />}
                  disabled={s.expired || s.exhausted}
                  style={iconBtnStyle}
                />
              </Tooltip>
            </Popconfirm>
            <Popconfirm
              title={t('share.revokeConfirm')}
              okText={t('common.ok')}
              cancelText={t('common.cancel')}
              onConfirm={() => handleDelete(s.id)}
            >
              <Tooltip title={t('share.revoke')}>
                <Button danger icon={<DeleteOutlined />} style={iconBtnStyle} />
              </Tooltip>
            </Popconfirm>
          </div>
        ))}
      </div>
      {total > pageSize && (
        <div style={{ display: 'flex', justifyContent: 'center', marginTop: 10 }}>
          <Pagination
            size="small"
            current={page}
            pageSize={pageSize}
            total={total}
            onChange={setPage}
            showSizeChanger={false}
          />
        </div>
      )}
    </Modal>
  )
}
