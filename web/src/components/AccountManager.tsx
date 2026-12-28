import { useState, useEffect, useCallback } from 'react'
import {
  Modal,
  Tabs,
  Form,
  Input,
  Button,
  Space,
  Tag,
  Typography,
  Divider,
  Popconfirm,
  Alert,
  Tooltip,
  message,
} from 'antd'
import {
  UserOutlined,
  LockOutlined,
  KeyOutlined,
  PlusOutlined,
  DeleteOutlined,
  CopyOutlined,
  EditOutlined,
} from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import client from '../api/client'
import { useAuth } from '../hooks/useAuth'

interface Props {
  open: boolean
  onClose: () => void
}

interface APIKeyItem {
  id: string
  name: string
  username: string
  created_at: number
  last_used?: number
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

export default function AccountManager({ open, onClose }: Props) {
  const { t } = useTranslation()
  const { me, setToken, refreshMe } = useAuth()
  const [activeTab, setActiveTab] = useState('security')

  // Forms
  const [pwForm] = Form.useForm()
  const [renameForm] = Form.useForm()
  const [addUserForm] = Form.useForm()
  const [addKeyForm] = Form.useForm()

  // Loading states
  const [savingPw, setSavingPw] = useState(false)
  const [savingName, setSavingName] = useState(false)
  const [addingUser, setAddingUser] = useState(false)
  const [addingKey, setAddingKey] = useState(false)

  // Users state
  const [users, setUsers] = useState<string[]>([])
  const [resetTarget, setResetTarget] = useState<string | null>(null)
  const [resetPwValue, setResetPwValue] = useState('')
  const [resettingPw, setResettingPw] = useState(false)

  // API Keys state
  const [apiKeys, setApiKeys] = useState<APIKeyItem[]>([])
  const [createdKey, setCreatedKey] = useState<{ name: string; key: string } | null>(null)
  const [clockOffsetSec, setClockOffsetSec] = useState(0)

  const loadUsers = useCallback(async () => {
    try {
      const res = await client.get<{ users: string[] }>('/api/auth/users')
      setUsers(res.data.users || [])
    } catch {
      // ignore
    }
  }, [])

  const loadKeys = useCallback(async () => {
    try {
      const res = await client.get<{ keys: APIKeyItem[]; server_now?: number }>('/api/auth/apikeys')
      setApiKeys(res.data.keys || [])
      if (typeof res.data.server_now === 'number' && res.data.server_now > 0) {
        setClockOffsetSec(Math.floor(Date.now() / 1000) - res.data.server_now)
      }
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    if (!open) return
    loadUsers()
    loadKeys()
  }, [open, loadUsers, loadKeys])

  const localizeErr = useCallback(
    (err: any): string => {
      const raw = String(err?.message || '').toLowerCase()
      if (raw.includes('old password mismatch')) return t('account.wrongCurrentPw')
      if (raw.includes('already exists')) return t('account.userExists')
      if (raw.includes('cannot delete current')) return t('account.cannotDeleteSelf')
      if (raw.includes('invalid username')) return t('account.invalidUsername')
      return err?.message || t('video.applyFailed')
    },
    [t],
  )

  const handleChangePassword = useCallback(
    async (values: any) => {
      setSavingPw(true)
      try {
        await client.post('/api/auth/password', {
          old_password: values.old_password,
          new_password: values.new_password,
        })
        pwForm.resetFields()
        message.success(t('account.pwChanged'))
      } catch (err: any) {
        message.error(localizeErr(err))
      } finally {
        setSavingPw(false)
      }
    },
    [pwForm, localizeErr, t],
  )

  const handleChangeUsername = useCallback(
    async (values: any) => {
      const nextName = String(values.new_username || '').trim()
      if (!nextName) return
      setSavingName(true)
      try {
        const res = await client.post<{ token: string; username: string }>('/api/auth/username', {
          new_username: nextName,
          password: values.password,
        })
        if (res.data?.token) {
          setToken(res.data.token)
          await refreshMe()
        }
        renameForm.resetFields()
        await loadUsers()
        await loadKeys()
        message.success(t('account.usernameChanged', { name: res.data?.username || nextName }))
      } catch (err: any) {
        message.error(localizeErr(err))
      } finally {
        setSavingName(false)
      }
    },
    [renameForm, setToken, refreshMe, loadUsers, loadKeys, localizeErr, t],
  )

  const handleCreateUser = useCallback(
    async (values: any) => {
      setAddingUser(true)
      try {
        const uname = String(values.username || '').trim()
        await client.post('/api/auth/users', {
          username: uname,
          password: values.password,
        })
        addUserForm.resetFields()
        await loadUsers()
        message.success(t('account.userCreated', { name: uname }))
      } catch (err: any) {
        message.error(localizeErr(err))
      } finally {
        setAddingUser(false)
      }
    },
    [addUserForm, loadUsers, localizeErr, t],
  )

  const handleDeleteUser = useCallback(
    async (name: string) => {
      try {
        await client.delete(`/api/auth/users/${encodeURIComponent(name)}`)
        await loadUsers()
        message.success(t('account.userDeleted', { name }))
      } catch (err: any) {
        message.error(localizeErr(err))
      }
    },
    [loadUsers, localizeErr, t],
  )

  const handleResetOtherUserPw = useCallback(
    async (name: string) => {
      if (!resetPwValue || resetPwValue.length < 4) {
        message.warning(t('account.pwMinLen'))
        return
      }
      setResettingPw(true)
      try {
        await client.post(`/api/auth/users/${encodeURIComponent(name)}/password`, {
          new_password: resetPwValue,
        })
        setResetTarget(null)
        setResetPwValue('')
        message.success(t('account.userPwReset', { name }))
      } catch (err: any) {
        message.error(localizeErr(err))
      } finally {
        setResettingPw(false)
      }
    },
    [resetPwValue, localizeErr, t],
  )

  const handleCreateApiKey = useCallback(
    async (values: any) => {
      setAddingKey(true)
      try {
        const kname = String(values.name || '').trim()
        const res = await client.post<{ id: string; key: string }>('/api/auth/apikeys', { name: kname })
        setCreatedKey({ name: kname, key: res.data.key })
        addKeyForm.resetFields()
        try {
          await copyTextFallback(res.data.key)
          message.success(t('account.apiKeyCopied'))
        } catch {
          message.success(t('account.apiKeyCreated'))
        }
        await loadKeys()
      } catch (err: any) {
        message.error(localizeErr(err))
      } finally {
        setAddingKey(false)
      }
    },
    [addKeyForm, loadKeys, localizeErr, t],
  )

  const handleDeleteApiKey = useCallback(
    async (id: string) => {
      try {
        await client.delete(`/api/auth/apikeys/${encodeURIComponent(id)}`)
        await loadKeys()
        message.success(t('account.apiKeyRevoked'))
      } catch (err: any) {
        message.error(localizeErr(err))
      }
    },
    [loadKeys, localizeErr, t],
  )

  const formatTime = (sec?: number) => {
    if (!sec) return '-'
    const d = new Date((sec + clockOffsetSec) * 1000)
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
  }

  const inputStyle: React.CSSProperties = { height: 32 }
  const iconBtnStyle: React.CSSProperties = { width: 30, height: 30, padding: 0, flexShrink: 0 }

  return (
    <Modal
      title={
        <Space size={8}>
          <UserOutlined />
          <span>{t('account.title')}</span>
          {me?.username && (
            <Tag color="blue" style={{ margin: 0, fontSize: 12 }}>
              {me.username}
            </Tag>
          )}
        </Space>
      }
      open={open}
      onCancel={() => {
        setCreatedKey(null)
        setResetTarget(null)
        setResetPwValue('')
        onClose()
      }}
      footer={null}
      width={560}
      styles={{ body: { paddingTop: 4 } }}
    >
      <Tabs
        activeKey={activeTab}
        onChange={setActiveTab}
        size="small"
        items={[
          {
            key: 'security',
            label: (
              <span>
                <LockOutlined /> {t('account.tabPassword')}
              </span>
            ),
            children: (
              <div>
                <Form form={pwForm} layout="vertical" size="small" onFinish={handleChangePassword}>
                  <Form.Item
                    name="old_password"
                    label={t('account.currentPw')}
                    required={false}
                    rules={[{ required: true, message: t('account.currentPwRequired') }]}
                    style={{ marginBottom: 8 }}
                  >
                    <Input.Password
                      data-testid="account-old-pw"
                      placeholder={t('account.currentPwPlaceholder')}
                      style={inputStyle}
                    />
                  </Form.Item>
                  <div style={{ display: 'flex', gap: 8 }}>
                    <Form.Item
                      name="new_password"
                      label={t('account.newPw')}
                      required={false}
                      rules={[
                        { required: true, message: t('account.newPwRequired') },
                        { min: 4, message: t('account.pwMinLen') },
                      ]}
                      style={{ flex: 1, marginBottom: 10 }}
                    >
                      <Input.Password
                        data-testid="account-new-pw"
                        placeholder={t('account.newPwPlaceholder')}
                        style={inputStyle}
                      />
                    </Form.Item>
                    <Form.Item
                      name="confirm_password"
                      label={t('account.confirmPw')}
                      dependencies={['new_password']}
                      required={false}
                      rules={[
                        { required: true, message: t('account.confirmPwRequired') },
                        ({ getFieldValue }) => ({
                          validator(_, value) {
                            if (!value || getFieldValue('new_password') === value) {
                              return Promise.resolve()
                            }
                            return Promise.reject(new Error(t('account.pwMismatch')))
                          },
                        }),
                      ]}
                      style={{ flex: 1, marginBottom: 10 }}
                    >
                      <Input.Password
                        data-testid="account-confirm-pw"
                        placeholder={t('account.confirmPwPlaceholder')}
                        style={inputStyle}
                      />
                    </Form.Item>
                  </div>
                  <Button
                    type="primary"
                    htmlType="submit"
                    icon={<LockOutlined />}
                    loading={savingPw}
                    block
                    data-testid="account-save-pw-btn"
                    style={{ height: 32, fontSize: 13 }}
                  >
                    {t('account.savePwBtn')}
                  </Button>
                </Form>

                <Divider style={{ margin: '14px 0 10px' }} orientation="left" plain>
                  <span style={{ fontSize: 12 }}>{t('account.changeUsernameSection')}</span>
                </Divider>

                <Form form={renameForm} layout="vertical" size="small" onFinish={handleChangeUsername}>
                  <div style={{ display: 'flex', gap: 8, alignItems: 'flex-start' }}>
                    <Form.Item
                      name="new_username"
                      required={false}
                      rules={[
                        { required: true, message: t('login.usernameRequired') },
                        { min: 2, message: t('account.invalidUsername') },
                      ]}
                      style={{ flex: 1, marginBottom: 0 }}
                    >
                      <Input
                        placeholder={`${t('account.newUsernamePlaceholder')} (${me?.username || 'admin'})`}
                        style={inputStyle}
                      />
                    </Form.Item>
                    <Form.Item
                      name="password"
                      required={false}
                      rules={[{ required: true, message: t('account.currentPwRequired') }]}
                      style={{ flex: 1, marginBottom: 0 }}
                    >
                      <Input.Password placeholder={t('account.currentPwConfirm')} style={inputStyle} />
                    </Form.Item>
                    <Button
                      htmlType="submit"
                      icon={<EditOutlined />}
                      loading={savingName}
                      style={{ height: 32, fontSize: 13, flexShrink: 0 }}
                    >
                      {t('account.saveUsernameBtn')}
                    </Button>
                  </div>
                </Form>
              </div>
            ),
          },
          {
            key: 'users',
            label: (
              <span>
                <UserOutlined /> {t('account.tabUsers')}
              </span>
            ),
            children: (
              <div>
                <Form form={addUserForm} layout="vertical" size="small" onFinish={handleCreateUser}>
                  <div style={{ display: 'flex', gap: 8, alignItems: 'flex-start', marginBottom: 12 }}>
                    <Form.Item
                      name="username"
                      required={false}
                      rules={[
                        { required: true, message: t('login.usernameRequired') },
                        { min: 2, message: t('account.invalidUsername') },
                      ]}
                      style={{ flex: 1, marginBottom: 0 }}
                    >
                      <Input placeholder={t('login.usernamePlaceholder')} style={inputStyle} />
                    </Form.Item>
                    <Form.Item
                      name="password"
                      required={false}
                      rules={[
                        { required: true, message: t('login.passwordRequired') },
                        { min: 4, message: t('account.pwMinLen') },
                      ]}
                      style={{ flex: 1, marginBottom: 0 }}
                    >
                      <Input.Password placeholder={t('login.passwordPlaceholder')} style={inputStyle} />
                    </Form.Item>
                    <Button
                      type="primary"
                      htmlType="submit"
                      icon={<PlusOutlined />}
                      loading={addingUser}
                      style={{ height: 32, fontSize: 13, flexShrink: 0 }}
                    >
                      {t('account.addUserBtn')}
                    </Button>
                  </div>
                </Form>

                <div style={{ display: 'flex', flexDirection: 'column', gap: 6, maxHeight: 240, overflowY: 'auto' }}>
                  {users.map((u) => {
                    const isSelf = u === me?.username
                    const isEditing = resetTarget === u
                    return (
                      <div
                        key={u}
                        style={{
                          display: 'flex',
                          flexDirection: 'column',
                          gap: 6,
                          padding: '6px 10px',
                          border: '1px solid rgba(255,255,255,0.08)',
                          borderRadius: 4,
                          background: 'rgba(255,255,255,0.02)',
                        }}
                      >
                        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                          <Typography.Text strong style={{ flex: 1, fontSize: 13 }}>
                            {u}
                            {isSelf && (
                              <Tag color="green" style={{ marginLeft: 8, fontSize: 11 }}>
                                {t('account.currentTag')}
                              </Tag>
                            )}
                          </Typography.Text>
                          <Button
                            size="small"
                            onClick={() => {
                              setResetTarget(isEditing ? null : u)
                              setResetPwValue('')
                            }}
                            style={{ height: 28, fontSize: 12 }}
                          >
                            {t('account.resetPwBtn')}
                          </Button>
                          <Popconfirm
                            title={t('account.deleteUserConfirm', { name: u })}
                            okText={t('common.ok')}
                            cancelText={t('common.cancel')}
                            onConfirm={() => handleDeleteUser(u)}
                            disabled={isSelf}
                          >
                            <Tooltip title={isSelf ? t('account.cannotDeleteSelf') : t('storage.delete')}>
                              <Button
                                size="small"
                                danger
                                icon={<DeleteOutlined />}
                                disabled={isSelf}
                                style={iconBtnStyle}
                              />
                            </Tooltip>
                          </Popconfirm>
                        </div>
                        {isEditing && (
                          <div style={{ display: 'flex', gap: 6 }}>
                            <Input.Password
                              size="small"
                              value={resetPwValue}
                              onChange={(e) => setResetPwValue(e.target.value)}
                              placeholder={t('account.newPwPlaceholder')}
                              style={{ flex: 1, height: 28 }}
                            />
                            <Button
                              size="small"
                              type="primary"
                              loading={resettingPw}
                              onClick={() => handleResetOtherUserPw(u)}
                              style={{ height: 28, fontSize: 12 }}
                            >
                              {t('common.ok')}
                            </Button>
                            <Button
                              size="small"
                              onClick={() => {
                                setResetTarget(null)
                                setResetPwValue('')
                              }}
                              style={{ height: 28, fontSize: 12 }}
                            >
                              {t('common.cancel')}
                            </Button>
                          </div>
                        )}
                      </div>
                    )
                  })}
                </div>
              </div>
            ),
          },
          {
            key: 'apikeys',
            label: (
              <span>
                <KeyOutlined /> {t('account.tabApiKeys')}
              </span>
            ),
            children: (
              <div>
                {createdKey && (
                  <Alert
                    type="success"
                    showIcon
                    style={{ marginBottom: 10, fontSize: 12 }}
                    message={`${createdKey.name} · ${t('account.apiKeyCreated')}`}
                    description={
                      <div>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 6, marginTop: 4 }}>
                          <Typography.Text
                            code
                            style={{ fontSize: 12, wordBreak: 'break-all', flex: 1 }}
                          >
                            {createdKey.key}
                          </Typography.Text>
                          <Button
                            size="small"
                            icon={<CopyOutlined />}
                            onClick={() =>
                              copyTextFallback(createdKey.key)
                                .then(() => message.success(t('share.copied')))
                                .catch(() => message.warning(t('share.copyFailed')))
                            }
                          />
                        </div>
                        <Typography.Text type="warning" style={{ fontSize: 11 }}>
                          {t('account.apiKeyOnceWarn')}
                        </Typography.Text>
                      </div>
                    }
                  />
                )}

                <Form form={addKeyForm} layout="vertical" size="small" onFinish={handleCreateApiKey}>
                  <div style={{ display: 'flex', gap: 8, alignItems: 'flex-start', marginBottom: 12 }}>
                    <Form.Item
                      name="name"
                      required={false}
                      rules={[{ required: true, message: t('account.apiKeyNameRequired') }]}
                      style={{ flex: 1, marginBottom: 0 }}
                    >
                      <Input placeholder={t('account.apiKeyNamePlaceholder')} style={inputStyle} />
                    </Form.Item>
                    <Button
                      type="primary"
                      htmlType="submit"
                      icon={<PlusOutlined />}
                      loading={addingKey}
                      style={{ height: 32, fontSize: 13, flexShrink: 0 }}
                    >
                      {t('account.createApiKeyBtn')}
                    </Button>
                  </div>
                </Form>

                <div style={{ display: 'flex', flexDirection: 'column', gap: 6, maxHeight: 220, overflowY: 'auto' }}>
                  {apiKeys.length === 0 ? (
                    <Typography.Text type="secondary" style={{ fontSize: 12, textAlign: 'center', padding: '8px 0' }}>
                      {t('account.noApiKeys')}
                    </Typography.Text>
                  ) : (
                    apiKeys.map((k) => (
                      <div
                        key={k.id}
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          gap: 8,
                          padding: '6px 10px',
                          border: '1px solid rgba(255,255,255,0.08)',
                          borderRadius: 4,
                          background: 'rgba(255,255,255,0.02)',
                        }}
                      >
                        <div style={{ flex: 1, minWidth: 0 }}>
                          <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                            <Typography.Text strong style={{ fontSize: 13 }}>
                              {k.name}
                            </Typography.Text>
                            <Typography.Text code style={{ fontSize: 11 }}>
                              sk_{k.id}.***
                            </Typography.Text>
                          </div>
                          <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                            {t('account.createdAt')}: {formatTime(k.created_at)}
                            {k.last_used ? ` · ${t('account.lastUsed')}: ${formatTime(k.last_used)}` : ''}
                          </Typography.Text>
                        </div>
                        <Popconfirm
                          title={t('account.revokeApiKeyConfirm')}
                          okText={t('common.ok')}
                          cancelText={t('common.cancel')}
                          onConfirm={() => handleDeleteApiKey(k.id)}
                        >
                          <Tooltip title={t('share.revoke')}>
                            <Button size="small" danger icon={<DeleteOutlined />} style={iconBtnStyle} />
                          </Tooltip>
                        </Popconfirm>
                      </div>
                    ))
                  )}
                </div>
              </div>
            ),
          },
        ]}
      />
    </Modal>
  )
}
