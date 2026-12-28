import { useState, useCallback, useEffect, useRef, useMemo } from 'react'
import { Layout, Select, Badge, Button, Space, Typography, Collapse, Tooltip, Tag } from 'antd'
import {
  LogoutOutlined,
  FullscreenOutlined,
  FullscreenExitOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  ThunderboltOutlined,
  SaveOutlined,
  SnippetsOutlined,
  GlobalOutlined,
  ShareAltOutlined,
  SoundOutlined,
  PushpinOutlined,
  PushpinFilled,
  CloseOutlined,
  UsbOutlined,
  UserOutlined,
} from '@ant-design/icons'
import Icon from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { LANGUAGES } from '../i18n'
import VideoCanvas, { type CursorMode } from '../components/VideoCanvas'
import VirtualKeyboard from '../components/VirtualKeyboard'
import AtxControl from '../components/AtxControl'
import StoragePanel, { closeOnlineMountSession } from '../components/StoragePanel'
import SharedDrivePanel, { closeSharedDriveSession } from '../components/SharedDrivePanel'
import ClipboardPanel from '../components/ClipboardPanel'
import VideoSettings from '../components/VideoSettings'
import ShareManager from '../components/ShareManager'
import AccountManager from '../components/AccountManager'
import { useAuth } from '../hooks/useAuth'
import { useHid } from '../hooks/useHid'
import { useAudioStream } from '../hooks/useAudioStream'
import client, {
  isShareTabSession,
  SHARE_STREAM_MODE_KEY,
  SHARE_CURSOR_MODE_KEY,
} from '../api/client'
import { ensureEventsConnected, closeServerEvents } from '../api/events'
import type { StreamMode } from '../types'
import './KVM.css'

const { Header, Content, Sider } = Layout

const KeyboardSvg = () => (
  <svg viewBox="0 0 1024 1024" width="1em" height="1em" fill="currentColor">
    <path d="M896 128H128c-35.3 0-64 28.7-64 64v512c0 35.3 28.7 64 64 64h768c35.3 0 64-28.7 64-64V192c0-35.3-28.7-64-64-64zM128 704V192h768v512H128zm96-384h64v64h-64zm0 128h64v64h-64zm128-128h64v64h-64zm0 128h64v64h-64zm128-128h64v64h-64zm0 128h64v64h-64zm128-128h64v64h-64zm0 128h64v64h-64zm128-128h64v64h-64zm0 128h64v64h-64zm-384 128h256v64H352z" />
  </svg>
)
const KeyboardIcon = (props: Record<string, unknown>) => <Icon component={KeyboardSvg} {...props} />

const SpeakerMutedSvg = () => (
  <svg viewBox="0 0 24 24" width="1em" height="1em" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
    <polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5" />
    <line x1="23" y1="9" x2="17" y2="15" />
    <line x1="17" y1="9" x2="23" y2="15" />
  </svg>
)
const SpeakerMutedIcon = (props: Record<string, unknown>) => <Icon component={SpeakerMutedSvg} {...props} />

const WebFullscreenSvg = () => (
  <svg viewBox="0 0 24 24" width="1em" height="1em" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
    <rect x="2" y="3" width="20" height="18" rx="2.5" />
    <line x1="2" y1="8" x2="22" y2="8" />
    <polyline points="15 12 18 12 18 15" />
    <polyline points="9 17 6 17 6 14" />
  </svg>
)
const WebFullscreenIcon = (props: Record<string, unknown>) => <Icon component={WebFullscreenSvg} {...props} />

const WebFullscreenExitSvg = () => (
  <svg viewBox="0 0 24 24" width="1em" height="1em" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
    <rect x="2" y="3" width="20" height="18" rx="2.5" />
    <line x1="2" y1="8" x2="22" y2="8" />
    <polyline points="18 14 15 14 15 11" />
    <polyline points="6 15 9 15 9 18" />
  </svg>
)
const WebFullscreenExitIcon = (props: Record<string, unknown>) => <Icon component={WebFullscreenExitSvg} {...props} />

const STREAM_MODE_KEY = 'slimkvm_stream_mode'
const CURSOR_MODE_KEY = 'slimkvm_cursor_mode'

const ALL_STREAM_OPTIONS: { label: string; value: StreamMode }[] = [
  { label: 'MJPEG', value: 'mjpeg' },
  { label: 'H.264', value: 'h264' },
  { label: 'WebRTC', value: 'webrtc' },
]

function loadSavedStreamMode(): StreamMode {
  if (isShareTabSession()) {
    try {
      const sv = sessionStorage.getItem(SHARE_STREAM_MODE_KEY)
      if (sv === 'mjpeg' || sv === 'h264' || sv === 'webrtc') return sv
    } catch {
      // ignore
    }
    return 'h264'
  }
  try {
    const v = localStorage.getItem(STREAM_MODE_KEY)
    if (v === 'mjpeg' || v === 'h264' || v === 'webrtc') return v
  } catch {
    // ignore
  }
  return 'mjpeg'
}

function loadSavedCursorMode(): CursorMode {
  if (isShareTabSession()) {
    try {
      const sv = sessionStorage.getItem(SHARE_CURSOR_MODE_KEY)
      if (sv === 'dot' || sv === 'remote') return sv
    } catch {
      // ignore
    }
    return 'dot'
  }
  try {
    const v = localStorage.getItem(CURSOR_MODE_KEY)
    if (v === 'dot' || v === 'remote') return v
  } catch {
    // ignore
  }
  return 'dot'
}

export default function KVM() {
  const { me, logout, hasPerm, isFullUser, isShareSession, allowedStreams, tokenExp } = useAuth()
  const { t, i18n } = useTranslation()
  const [streamMode, setStreamModeState] = useState<StreamMode>(loadSavedStreamMode)
  const [cursorMode, setCursorModeState] = useState<CursorMode>(loadSavedCursorMode)

  const streamOptions = useMemo(() => {
    if (!allowedStreams) return ALL_STREAM_OPTIONS
    const filtered = ALL_STREAM_OPTIONS.filter((o) => allowedStreams.includes(o.value))
    return filtered.length > 0 ? filtered : [{ label: 'H.264', value: 'h264' as StreamMode }]
  }, [allowedStreams])

  const setStreamMode = useCallback((m: StreamMode) => {
    setStreamModeState(m)
    try {
      if (isShareSession || isShareTabSession()) {
        sessionStorage.setItem(SHARE_STREAM_MODE_KEY, m)
      } else {
        localStorage.setItem(STREAM_MODE_KEY, m)
      }
    } catch {
      // ignore
    }
  }, [isShareSession])

  const setCursorMode = useCallback((m: CursorMode) => {
    setCursorModeState(m)
    try {
      if (isShareSession || isShareTabSession()) {
        sessionStorage.setItem(SHARE_CURSOR_MODE_KEY, m)
      } else {
        localStorage.setItem(CURSOR_MODE_KEY, m)
      }
    } catch {
      // ignore
    }
  }, [isShareSession])

  const handleLangChange = useCallback((lang: string) => {
    if (isShareSession || isShareTabSession()) {
      // 分享会话切换语言仅作用于本标签页，恢复主账户 localStorage 语言偏好，避免篡改主账户设置
      let savedMainLang: string | null = null
      try { savedMainLang = localStorage.getItem('slimkvm_lang') } catch { /* ignore */ }
      i18n.changeLanguage(lang).finally(() => {
        try {
          if (savedMainLang != null) localStorage.setItem('slimkvm_lang', savedMainLang)
          else localStorage.removeItem('slimkvm_lang')
        } catch { /* ignore */ }
      })
      return
    }
    i18n.changeLanguage(lang)
  }, [i18n, isShareSession])

  // 若当前选中的视频流不在分享允许列表中（例如默认未勾选 MJPEG），自动切回允许的流模式（优先 H.264）
  useEffect(() => {
    if (streamOptions.length > 0 && !streamOptions.some((o) => o.value === streamMode)) {
      const next = streamOptions.some((o) => o.value === 'h264') ? 'h264' : streamOptions[0].value
      setStreamMode(next)
    }
  }, [streamOptions, streamMode, setStreamMode])
  const [streamKey, setStreamKey] = useState(0)
  const [fullscreen, setFullscreen] = useState(false)
  const [webFullscreen, setWebFullscreen] = useState(false)
  const [fsBarExpanded, setFsBarExpanded] = useState(false)
  const [fsBarPinned, setFsBarPinned] = useState(false)
  const [fsDrawerOpen, setFsDrawerOpen] = useState(false)
  const fsLeaveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const [showKeyboard, setShowKeyboard] = useState(false)
  const [shareOpen, setShareOpen] = useState(false)
  const [accountOpen, setAccountOpen] = useState(false)
  const [now, setNow] = useState(() => Math.floor(Date.now() / 1000))
  const canControl = hasPerm('control')
  const canAudio = hasPerm('audio')
  const canClipboard = hasPerm('clipboard')
  const canATX = hasPerm('atx')
  const canStorage = hasPerm('storage')
  const canVMedia = hasPerm('vmedia')
  const canUDisk = hasPerm('udisk')
  const { sendRawKey, sendRawRelease } = useHid(canControl)
  const { enabled: audioEnabled, toggle: toggleAudio } = useAudioStream()

  const isImmersive = fullscreen || webFullscreen

  // 建立全局实时状态同步连接；分享会话完全独立，不与主账户的 localStorage 偏好联动
  useEffect(() => {
    ensureEventsConnected()
    const isShare = isShareSession || isShareTabSession()
    const onStorage = (e: StorageEvent) => {
      if (isShare) return
      if (e.key === CURSOR_MODE_KEY && (e.newValue === 'dot' || e.newValue === 'remote')) {
        setCursorModeState(e.newValue)
      } else if (e.key === 'slimkvm_lang' && e.newValue) {
        i18n.changeLanguage(e.newValue)
      }
    }
    if (!isShare) {
      window.addEventListener('storage', onStorage)
    }
    return () => {
      window.removeEventListener('storage', onStorage)
      closeServerEvents()
      closeOnlineMountSession()
      closeSharedDriveSession()
    }
  }, [i18n, isShareSession])

  // 同步浏览器原生全屏状态（兼容按 ESC / F11 退出全屏）
  useEffect(() => {
    const onFsChange = () => {
      const isFs = !!document.fullscreenElement
      setFullscreen(isFs)
      if (!isFs && !webFullscreen) {
        setFsBarExpanded(false)
        setFsDrawerOpen(false)
      }
    }
    document.addEventListener('fullscreenchange', onFsChange)
    return () => document.removeEventListener('fullscreenchange', onFsChange)
  }, [webFullscreen])

  const onFsDockEnter = useCallback(() => {
    if (fsLeaveTimerRef.current) {
      clearTimeout(fsLeaveTimerRef.current)
      fsLeaveTimerRef.current = null
    }
    setFsBarExpanded(true)
  }, [])

  const onFsDockLeave = useCallback(() => {
    if (fsBarPinned) return
    if (fsLeaveTimerRef.current) clearTimeout(fsLeaveTimerRef.current)
    fsLeaveTimerRef.current = setTimeout(() => {
      // 如果用户正在操作 Antd 下拉菜单，保持工具条展开不收起
      if (document.querySelector('.ant-select-dropdown:not(.ant-select-dropdown-hidden)')) {
        return
      }
      setFsBarExpanded(false)
    }, 320)
  }, [fsBarPinned])

  // 分享会话：每秒刷新，用于倒计时显示
  useEffect(() => {
    if (isFullUser || !tokenExp) return
    const t = setInterval(() => setNow(Math.floor(Date.now() / 1000)), 1000)
    return () => clearInterval(t)
  }, [isFullUser, tokenExp])

  const remaining = !isFullUser && tokenExp ? Math.max(0, tokenExp - now) : null
  const fmtRemaining = (sec: number) => {
    const h = Math.floor(sec / 3600)
    const m = Math.floor((sec % 3600) / 60)
    const s = sec % 60
    const pad = (n: number) => String(n).padStart(2, '0')
    return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`
  }

  const [storageMode, setStorageMode] = useState<{ local: boolean; online: boolean } | null>(null)
  useEffect(() => {
    client.get<{ local: boolean; online: boolean }>('/api/storage/mode')
      .then(res => setStorageMode({ local: !!res.data.local, online: !!res.data.online }))
      .catch(() => setStorageMode({ local: false, online: false }))
  }, [])
  const showStoragePanel = !!storageMode && (
    (storageMode.local && canStorage) || (storageMode.online && canVMedia)
  )

  const toggleFullscreen = () => {
    if (!document.fullscreenElement) {
      document.documentElement.requestFullscreen().catch(() => {})
    } else {
      setWebFullscreen(false)
      setFsBarExpanded(false)
      setFsDrawerOpen(false)
      document.exitFullscreen().catch(() => {})
    }
  }

  const enterWebFullscreen = () => {
    setWebFullscreen(true)
    setFsBarExpanded(false)
    setFsDrawerOpen(false)
  }

  const exitWebFullscreen = () => {
    setWebFullscreen(false)
    setFsBarExpanded(false)
    setFsDrawerOpen(false)
  }

  const handleVKey = useCallback((modifiers: number, scancode: number) => {
    sendRawKey(modifiers, scancode)
  }, [sendRawKey])

  const handleVRelease = useCallback(() => {
    sendRawRelease()
  }, [sendRawRelease])

  const controlCollapseItems = [
    ...(canATX ? [{
      key: 'atx',
      label: <span><ThunderboltOutlined /> {t('atx.title')}</span>,
      children: <AtxControl />,
    }] : []),
    ...((canStorage || canVMedia) && showStoragePanel ? [{
      key: 'storage',
      label: <span><SaveOutlined /> {t('storage.title')}</span>,
      children: <StoragePanel />,
    }] : []),
    ...(storageMode?.online && canUDisk ? [{
      key: 'udisk',
      label: <span><UsbOutlined /> {t('udisk.title')}</span>,
      children: <SharedDrivePanel />,
    }] : []),
    ...(canClipboard ? [{
      key: 'clipboard',
      label: <span><SnippetsOutlined /> {t('clipboard.title')}</span>,
      children: <ClipboardPanel />,
    }] : []),
  ]

  return (
    <Layout className="kvm-layout" style={{ height: '100vh' }}>
      {!isImmersive && (
        <Header className="kvm-header" style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          padding: '0 16px',
          height: 48,
          lineHeight: '48px',
        }}>
          <Space>
            <Typography.Text strong style={{ color: '#fff', fontSize: 16 }}>SlimKVM</Typography.Text>
            <Badge status="success" text={<span style={{ color: '#aaa', fontSize: 12 }}>{t('kvm.connected')}</span>} />
            {remaining != null && (
              <Tooltip title={t('share.sessionCountdownHint')}>
                <Tag
                  style={{
                    margin: 0,
                    fontSize: 12,
                    padding: '0 8px',
                    lineHeight: '22px',
                    backgroundColor: remaining < 60 ? 'rgba(255, 77, 79, 0.15)' : 'rgba(255, 255, 255, 0.08)',
                    borderColor: remaining < 60 ? '#ff4d4f' : 'rgba(255, 255, 255, 0.25)',
                    color: remaining < 60 ? '#ff4d4f' : '#fff',
                  }}
                >
                  {t('share.sessionCountdown', { time: fmtRemaining(remaining) })}
                </Tag>
              </Tooltip>
            )}
          </Space>
          <Space>
            <Select
              value={streamMode}
              onChange={setStreamMode}
              size="small"
              style={{ width: 120 }}
              options={streamOptions}
            />
            {isFullUser && !isShareSession && (
              <VideoSettings streamMode={streamMode} onChanged={() => setStreamKey(k => k + 1)} />
            )}
            <Tooltip title={t('kvm.cursorMode')}>
              <Select
                value={cursorMode}
                onChange={setCursorMode}
                size="small"
                style={{ width: 105 }}
                options={[
                  { label: t('kvm.cursorDot'), value: 'dot' },
                  { label: t('kvm.cursorRemote'), value: 'remote' },
                ]}
              />
            </Tooltip>
            {canAudio && (
              <Tooltip title={audioEnabled ? t('kvm.audioOff') : t('kvm.audioOn')}>
                <Button
                  size="small"
                  type={audioEnabled ? 'primary' : 'default'}
                  icon={audioEnabled ? <SoundOutlined /> : <SpeakerMutedIcon />}
                  onClick={toggleAudio}
                />
              </Tooltip>
            )}
            <Select
              value={i18n.language.startsWith('zh') ? 'zh' : i18n.language.startsWith('ja') ? 'ja' : 'en'}
              onChange={handleLangChange}
              size="small"
              style={{ width: 90 }}
              suffixIcon={<GlobalOutlined />}
              options={LANGUAGES.map((l) => ({ value: l.code, label: l.label }))}
            />
            {isFullUser && (
              <>
                <Tooltip title={t('share.title')}>
                  <Button size="small" icon={<ShareAltOutlined />} onClick={() => setShareOpen(true)} />
                </Tooltip>
                <Tooltip title={me?.username ? `${t('account.title')} (${me.username})` : t('account.title')}>
                  <Button
                    size="small"
                    icon={<UserOutlined />}
                    data-testid="account-settings-btn"
                    onClick={() => setAccountOpen(true)}
                  />
                </Tooltip>
              </>
            )}
            {canControl && (
              <Tooltip title={t('kvm.virtualKeyboard')}>
                <Button
                  size="small"
                  type={showKeyboard ? 'primary' : 'default'}
                  icon={<KeyboardIcon />}
                  onClick={() => setShowKeyboard(!showKeyboard)}
                />
              </Tooltip>
            )}
            <Tooltip title={t('kvm.webFullscreen')}>
              <Button
                size="small"
                icon={<WebFullscreenIcon />}
                onClick={enterWebFullscreen}
              />
            </Tooltip>
            <Tooltip title={t('kvm.fullscreen')}>
              <Button
                size="small"
                icon={<FullscreenOutlined />}
                onClick={toggleFullscreen}
              />
            </Tooltip>
            <Button size="small" icon={<LogoutOutlined />} onClick={logout}>
              {t('kvm.logout')}
            </Button>
          </Space>
        </Header>
      )}

      {/* 沉浸模式（网页全屏 / 显示器全屏共用）：RDP 风格顶部居中迷你悬浮胶囊 / 紧凑玻璃工具条 */}
      {isImmersive && (
        <div
          className="kvm-fs-dock"
          onMouseEnter={onFsDockEnter}
          onMouseLeave={onFsDockLeave}
        >
          {!(fsBarExpanded || fsBarPinned) ? (
            <div className="kvm-fs-pill" onClick={() => setFsBarExpanded(true)}>
              <Badge status="success" />
              <span>SlimKVM</span>
              <span className="kvm-fs-pill-handle" />
            </div>
          ) : (
            <div className="kvm-fs-bar">
              <Badge status="success" />
              <Typography.Text strong style={{ color: '#fff', fontSize: 13 }}>SlimKVM</Typography.Text>
              {remaining != null && (
                <Tag
                  style={{
                    margin: 0,
                    fontSize: 11,
                    padding: '0 6px',
                    lineHeight: '20px',
                    backgroundColor: remaining < 60 ? 'rgba(255, 77, 79, 0.15)' : 'rgba(255, 255, 255, 0.08)',
                    borderColor: remaining < 60 ? '#ff4d4f' : 'rgba(255, 255, 255, 0.2)',
                    color: remaining < 60 ? '#ff4d4f' : '#fff',
                  }}
                >
                  {fmtRemaining(remaining)}
                </Tag>
              )}
              <Tooltip title={fsBarPinned ? t('kvm.unpinBar') : t('kvm.pinBar')}>
                <Button
                  size="small"
                  type={fsBarPinned ? 'primary' : 'default'}
                  icon={fsBarPinned ? <PushpinFilled /> : <PushpinOutlined />}
                  onClick={() => setFsBarPinned(!fsBarPinned)}
                />
              </Tooltip>
              <Select
                value={streamMode}
                onChange={setStreamMode}
                size="small"
                style={{ width: 96 }}
                options={streamOptions}
              />
              {isFullUser && !isShareSession && (
                <VideoSettings streamMode={streamMode} onChanged={() => setStreamKey(k => k + 1)} />
              )}
              <Tooltip title={t('kvm.cursorMode')}>
                <Select
                  value={cursorMode}
                  onChange={setCursorMode}
                  size="small"
                  style={{ width: 100 }}
                  options={[
                    { label: t('kvm.cursorDot'), value: 'dot' },
                    { label: t('kvm.cursorRemote'), value: 'remote' },
                  ]}
                />
              </Tooltip>
              {canAudio && (
                <Tooltip title={audioEnabled ? t('kvm.audioOff') : t('kvm.audioOn')}>
                  <Button
                    size="small"
                    type={audioEnabled ? 'primary' : 'default'}
                    icon={audioEnabled ? <SoundOutlined /> : <SpeakerMutedIcon />}
                    onClick={toggleAudio}
                  />
                </Tooltip>
              )}
              {canControl && (
                <Tooltip title={t('kvm.virtualKeyboard')}>
                  <Button
                    size="small"
                    type={showKeyboard ? 'primary' : 'default'}
                    icon={<KeyboardIcon />}
                    onClick={() => setShowKeyboard(!showKeyboard)}
                  />
                </Tooltip>
              )}
              {isFullUser && (
                <Tooltip title={me?.username ? `${t('account.title')} (${me.username})` : t('account.title')}>
                  <Button
                    size="small"
                    icon={<UserOutlined />}
                    onClick={() => setAccountOpen(true)}
                  />
                </Tooltip>
              )}
              {controlCollapseItems.length > 0 && (
                <Tooltip title={t('kvm.controlPanel')}>
                  <Button
                    size="small"
                    type={fsDrawerOpen ? 'primary' : 'default'}
                    icon={fsDrawerOpen ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
                    onClick={() => setFsDrawerOpen(!fsDrawerOpen)}
                  />
                </Tooltip>
              )}
              {!fullscreen && (
                <Tooltip title={t('kvm.fullscreen')}>
                  <Button
                    size="small"
                    icon={<FullscreenOutlined />}
                    onClick={toggleFullscreen}
                  />
                </Tooltip>
              )}
              {fullscreen ? (
                <Tooltip title={t('kvm.exitFullscreen')}>
                  <Button
                    size="small"
                    icon={<FullscreenExitOutlined />}
                    onClick={toggleFullscreen}
                  />
                </Tooltip>
              ) : (
                <Tooltip title={t('kvm.exitWebFullscreen')}>
                  <Button
                    size="small"
                    icon={<WebFullscreenExitIcon />}
                    onClick={exitWebFullscreen}
                  />
                </Tooltip>
              )}
            </div>
          )}
        </div>
      )}

      {/* 沉浸模式（网页全屏 / 显示器全屏共用）：右侧半透明悬浮控制面板抽屉（不挤压画面） */}
      {isImmersive && fsDrawerOpen && controlCollapseItems.length > 0 && (
        <div className="kvm-fs-drawer">
          <div className="kvm-fs-drawer-header">
            <span>{t('kvm.controlPanel')}</span>
            <Button
              size="small"
              icon={<CloseOutlined />}
              onClick={() => setFsDrawerOpen(false)}
            />
          </div>
          <div className="kvm-fs-drawer-body">
            <Collapse
              defaultActiveKey={['atx', 'storage', 'udisk', 'clipboard']}
              ghost
              items={controlCollapseItems}
            />
          </div>
        </div>
      )}

      <Layout>
        <Layout style={{ display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
          <Content style={{ flex: 1, overflow: 'hidden' }}>
            <VideoCanvas key={`${streamMode}-${streamKey}`} mode={streamMode} cursorMode={cursorMode} />
          </Content>
          {showKeyboard && canControl && (
            <VirtualKeyboard onKey={handleVKey} onRelease={handleVRelease} />
          )}
        </Layout>
        {!isImmersive && controlCollapseItems.length > 0 && (
          <Sider
            className="kvm-sider"
            width={300}
            style={{
              overflow: 'auto',
            }}
          >
            <Collapse
              defaultActiveKey={['atx', 'storage', 'udisk', 'clipboard']}
              ghost
              items={controlCollapseItems}
            />
          </Sider>
        )}
      </Layout>
      {isFullUser && <ShareManager open={shareOpen} onClose={() => setShareOpen(false)} />}
      {isFullUser && <AccountManager open={accountOpen} onClose={() => setAccountOpen(false)} />}
    </Layout>
  )
}
