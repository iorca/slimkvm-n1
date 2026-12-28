import { useState, useEffect, useCallback, useContext, createContext, useMemo } from 'react'
import client, {
  MAIN_TOKEN_KEY,
  SHARE_TOKEN_KEY,
  SHARE_STREAM_MODE_KEY,
  getActiveToken,
  isShareTabSession,
  clearShareTabSession,
} from '../api/client'

export interface MeInfo {
  username: string
  auth_kind: 'jwt' | 'apikey' | 'share'
  permissions: string[] | null // null = full access
  streams: string[] | null     // null = all video stream modes allowed
  server_now?: number
}

interface AuthContextType {
  token: string | null
  tokenExp: number | null // JWT exp 声明（已校准到本地时钟 unix 秒）
  me: MeInfo | null
  hasPerm: (name: string) => boolean
  isFullUser: boolean
  isShareSession: boolean
  allowedStreams: string[] | null
  login: (username: string, password: string) => Promise<string>
  logout: () => void
  setToken: (t: string) => void
  setShareToken: (t: string, streams?: string[]) => void
  refreshMe: () => Promise<void>
}

function decodeJWTExp(token: string | null): number | null {
  if (!token) return null
  try {
    const seg = token.split('.')[1]
    if (!seg) return null
    const json = JSON.parse(atob(seg.replace(/-/g, '+').replace(/_/g, '/')))
    return typeof json.exp === 'number' ? json.exp : null
  } catch {
    return null
  }
}

const AuthContext = createContext<AuthContextType>(null!)

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [token, setTokenState] = useState<string | null>(() => getActiveToken())
  const [me, setMe] = useState<MeInfo | null>(null)
  const [clockOffsetSec, setClockOffsetSec] = useState<number>(0)

  const refreshMe = useCallback(async () => {
    const activeTok = getActiveToken()
    if (!activeTok) {
      setMe(null)
      return
    }
    try {
      const res = await client.get<MeInfo>('/api/auth/me')
      if (typeof res.data.server_now === 'number' && res.data.server_now > 0) {
        setClockOffsetSec(Math.floor(Date.now() / 1000) - res.data.server_now)
      }
      // 若历史遗留把 share token 存进了 localStorage，自动迁移到当前标签页 sessionStorage，避免污染主账户
      if (!isShareTabSession() && res.data.auth_kind === 'share') {
        sessionStorage.setItem(SHARE_TOKEN_KEY, activeTok)
        localStorage.removeItem(MAIN_TOKEN_KEY)
        localStorage.removeItem('slimkvm_auth_kind')
      } else if (!isShareTabSession()) {
        localStorage.setItem('slimkvm_auth_kind', res.data.auth_kind)
      }
      setMe(res.data)
    } catch {
      setMe(null)
    }
  }, [])

  useEffect(() => {
    refreshMe()
  }, [token, refreshMe])

  const setToken = useCallback((t: string) => {
    clearShareTabSession()
    localStorage.setItem(MAIN_TOKEN_KEY, t)
    setTokenState(t)
  }, [])

  // 分享链接会话严格写入当前标签页 sessionStorage，与主账户 localStorage 彻底隔离
  const setShareToken = useCallback((t: string, streams?: string[]) => {
    try {
      sessionStorage.setItem(SHARE_TOKEN_KEY, t)
      const list = Array.isArray(streams) && streams.length > 0 ? streams : ['h264', 'webrtc']
      const defMode = list.includes('h264') ? 'h264' : list[0]
      sessionStorage.setItem(SHARE_STREAM_MODE_KEY, defMode)
    } catch {
      // ignore
    }
    setTokenState(t)
  }, [])

  const login = useCallback(async (username: string, password: string) => {
    const res = await client.post('/api/auth/login', { username, password })
    const t = res.data.token
    setToken(t)
    return t
  }, [setToken])

  const logout = useCallback(() => {
    if (isShareTabSession()) {
      // 分享标签页退出：只清当前标签页 sessionStorage 并回登录页，绝不踢掉同浏览器主账户
      clearShareTabSession()
      setTokenState(null)
      setMe(null)
      return
    }
    localStorage.removeItem(MAIN_TOKEN_KEY)
    localStorage.removeItem('slimkvm_auth_kind')
    setTokenState(null)
    setMe(null)
  }, [])

  const isShareSession = isShareTabSession() || me?.auth_kind === 'share' || (me != null && me.permissions != null)
  const isFullUser = !isShareSession && me?.permissions == null
  const allowedStreams = isShareSession
    ? (me?.streams && me.streams.length > 0 ? me.streams : ['h264', 'webrtc'])
    : null

  const hasPerm = useCallback((name: string) => {
    if (!me) return false
    if (me.permissions == null) return true
    return me.permissions.includes(name) || me.permissions.includes('*')
  }, [me])

  const tokenExp = useMemo(() => {
    const rawExp = decodeJWTExp(token)
    if (rawExp == null) return null
    return rawExp + clockOffsetSec
  }, [token, clockOffsetSec])

  const value = useMemo(() => ({
    token,
    tokenExp,
    me,
    hasPerm,
    isFullUser,
    isShareSession,
    allowedStreams,
    login,
    logout,
    setToken,
    setShareToken,
    refreshMe,
  }), [token, tokenExp, me, hasPerm, isFullUser, isShareSession, allowedStreams, login, logout, setToken, setShareToken, refreshMe])

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useAuth() {
  return useContext(AuthContext)
}
