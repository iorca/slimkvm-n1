import axios from 'axios'

export const MAIN_TOKEN_KEY = 'slimkvm_token'
export const SHARE_TOKEN_KEY = 'slimkvm_share_token'
export const SHARE_STREAM_MODE_KEY = 'slimkvm_share.streamMode'
export const SHARE_CURSOR_MODE_KEY = 'slimkvm_share.cursorMode'

export function isShareTabSession(): boolean {
  try {
    return !!sessionStorage.getItem(SHARE_TOKEN_KEY)
  } catch {
    return false
  }
}

export function getActiveToken(): string | null {
  try {
    const shareTok = sessionStorage.getItem(SHARE_TOKEN_KEY)
    if (shareTok) return shareTok
  } catch {
    // ignore
  }
  try {
    return localStorage.getItem(MAIN_TOKEN_KEY)
  } catch {
    return null
  }
}

export function clearShareTabSession() {
  try {
    sessionStorage.removeItem(SHARE_TOKEN_KEY)
    sessionStorage.removeItem(SHARE_STREAM_MODE_KEY)
    sessionStorage.removeItem(SHARE_CURSOR_MODE_KEY)
  } catch {
    // ignore
  }
}

const client = axios.create({
  baseURL: '',
  timeout: 10000,
})

client.interceptors.request.use((config) => {
  const url: string = config.url || ''
  const isPublicClaim = /\/api\/shares\/[^/]+\/claim$/.test(url)
  if (!isPublicClaim) {
    const token = getActiveToken()
    if (token) {
      config.headers.Authorization = `Bearer ${token}`
    }
  }
  return config
})

client.interceptors.response.use(
  (response) => {
    // 自动解包统一响应 {code, message, data}
    const body = response.data
    if (body && typeof body === 'object' && 'code' in body && 'data' in body) {
      if (body.code !== 0) {
        const err: any = new Error(body.message || `API error ${body.code}`)
        err.code = body.code
        err.response = response
        return Promise.reject(err)
      }
      response.data = body.data
    }
    return response
  },
  (error) => {
    const url: string = error.config?.url || ''
    const isClaim = /\/api\/shares\/[^/]+\/claim$/.test(url)
    if (error.response?.status === 401 && !isClaim) {
      if (isShareTabSession()) {
        // 仅清理当前标签页的分享会话，绝不影响同浏览器主账户 localStorage 登录态
        clearShareTabSession()
        window.location.href = '/share-expired'
      } else {
        const kind = localStorage.getItem('slimkvm_auth_kind')
        localStorage.removeItem(MAIN_TOKEN_KEY)
        localStorage.removeItem('slimkvm_auth_kind')
        window.location.href = kind === 'share' ? '/share-expired' : '/login'
      }
    }
    // 解包错误信封 {code, message}
    const body = error.response?.data
    if (body && typeof body === 'object' && 'code' in body && 'message' in body) {
      error.message = body.message || error.message
      error.code = body.code
    }
    return Promise.reject(error)
  }
)

export default client
