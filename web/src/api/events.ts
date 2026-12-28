import { createWS } from './ws'
import { isShareTabSession } from './client'

type EventCallback = (data: any) => void

const listeners = new Map<string, Set<EventCallback>>()
let eventsWs: WebSocket | null = null
let reconnectTimer: ReturnType<typeof setTimeout> | null = null
let active = false

const broadcastCh: BroadcastChannel | null =
  typeof BroadcastChannel !== 'undefined' ? new BroadcastChannel('slimkvm-sync') : null

function dispatch(type: string, data: any) {
  if (type === 'init' && data && typeof data === 'object') {
    if (data.video_params) dispatch('video_params', data.video_params)
    if (data.vmedia_status) dispatch('vmedia_status', data.vmedia_status)
    return
  }
  const set = listeners.get(type)
  if (set) {
    set.forEach((cb) => {
      try {
        cb(data)
      } catch {
        // ignore listener error
      }
    })
  }
}

if (broadcastCh) {
  broadcastCh.onmessage = (evt) => {
    if (isShareTabSession()) return
    const msg = evt.data
    if (msg && typeof msg.type === 'string') {
      dispatch(msg.type, msg.data)
    }
  }
}

function connect() {
  if (!active || eventsWs) return
  try {
    const ws = createWS('/ws/events')
    eventsWs = ws
    ws.onmessage = (evt) => {
      if (typeof evt.data !== 'string') return
      try {
        const msg = JSON.parse(evt.data)
        if (msg && typeof msg.type === 'string') {
          dispatch(msg.type, msg.data)
        }
      } catch {
        // ignore
      }
    }
    ws.onclose = () => {
      if (eventsWs === ws) {
        eventsWs = null
      }
      if (active && !reconnectTimer) {
        reconnectTimer = setTimeout(() => {
          reconnectTimer = null
          connect()
        }, 2000)
      }
    }
  } catch {
    if (active && !reconnectTimer) {
      reconnectTimer = setTimeout(() => {
        reconnectTimer = null
        connect()
      }, 2000)
    }
  }
}

export function ensureEventsConnected() {
  active = true
  connect()
}

export function closeServerEvents() {
  active = false
  if (reconnectTimer) {
    clearTimeout(reconnectTimer)
    reconnectTimer = null
  }
  if (eventsWs) {
    const ws = eventsWs
    eventsWs = null
    ws.onclose = null
    ws.close()
  }
}

export function subscribeServerEvent(type: string, cb: EventCallback): () => void {
  let set = listeners.get(type)
  if (!set) {
    set = new Set()
    listeners.set(type, set)
  }
  set.add(cb)
  return () => {
    set?.delete(cb)
  }
}

export function emitLocalEvent(type: string, data: any, crossTab = false) {
  dispatch(type, data)
  if (crossTab && broadcastCh && !isShareTabSession()) {
    try {
      broadcastCh.postMessage({ type, data })
    } catch {
      // ignore
    }
  }
}
