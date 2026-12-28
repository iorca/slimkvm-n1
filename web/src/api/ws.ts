import { getActiveToken } from './client'

export type WSMessageType = 'keydown' | 'keyup' | 'mousemove' | 'mousemoverel' | 'mousebutton' | 'scroll' | 'clipboard'

export interface WSMessage {
  type: WSMessageType
  data: Record<string, unknown>
}

export function createWS(path: string): WebSocket {
  const token = getActiveToken() || ''
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  const host = window.location.host
  return new WebSocket(`${proto}//${host}${path}?token=${token}`)
}
