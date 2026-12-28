import { useEffect, useRef, useCallback } from 'react'
import { createWS, type WSMessage } from '../api/ws'
import { KEY_MAP, getModifiers, getMouseButton } from '../types/keymap'

export function useHid(enabled = true) {
  const wsRef = useRef<WebSocket | null>(null)

  useEffect(() => {
    if (!enabled) {
      wsRef.current?.close()
      wsRef.current = null
      return
    }
    let closed = false

    const connect = () => {
      if (closed) return
      const ws = createWS('/ws/hid')
      wsRef.current = ws

      ws.onclose = () => {
        if (!closed) setTimeout(connect, 2000)
      }
    }

    connect()

    return () => {
      closed = true
      wsRef.current?.close()
      wsRef.current = null
    }
  }, [enabled])

  const send = useCallback((msg: WSMessage) => {
    if (wsRef.current?.readyState === WebSocket.OPEN) {
      wsRef.current.send(JSON.stringify(msg))
    }
  }, [])

  const handleKeyDown = useCallback((e: KeyboardEvent) => {
    e.preventDefault()
    const scancode = KEY_MAP[e.code]
    if (scancode === undefined) return
    send({
      type: 'keydown',
      data: { modifiers: getModifiers(e), key: scancode },
    })
  }, [send])

  const handleKeyUp = useCallback((e: KeyboardEvent) => {
    e.preventDefault()
    send({ type: 'keyup', data: {} })
  }, [send])

  const handleMouseMove = useCallback((x: number, y: number, buttons: number) => {
    send({
      type: 'mousemove',
      data: { x, y, buttons },
    })
  }, [send])

  const handleMouseButton = useCallback((button: number, pressed: boolean, x?: number, y?: number, buttons?: number) => {
    send({
      type: 'mousebutton',
      data: { button: getMouseButton(button), pressed, x, y, buttons },
    })
  }, [send])

  const handleScroll = useCallback((delta: number, x?: number, y?: number) => {
    send({
      type: 'scroll',
      data: { delta, x, y },
    })
  }, [send])

  const sendClipboard = useCallback((text: string) => {
    send({
      type: 'clipboard',
      data: { text },
    })
  }, [send])

  const sendRawKey = useCallback((modifiers: number, scancode: number) => {
    send({
      type: 'keydown',
      data: { modifiers, key: scancode },
    })
  }, [send])

  const sendRawRelease = useCallback(() => {
    send({ type: 'keyup', data: {} })
  }, [send])

  return {
    handleKeyDown,
    handleKeyUp,
    handleMouseMove,
    handleMouseButton,
    handleScroll,
    sendClipboard,
    sendRawKey,
    sendRawRelease,
  }
}
