import { useState, useEffect, useRef, useCallback } from 'react'
import { Button, Tag, Tooltip, Popconfirm, message } from 'antd'
import { PoweroffOutlined, ReloadOutlined, ThunderboltOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { createWS } from '../api/ws'
import client from '../api/client'

export default function AtxControl() {
  const { t } = useTranslation()
  const [powerLed, setPowerLed] = useState(false)
  const [hddLed, setHddLed] = useState(false)
  const [loading, setLoading] = useState<string | null>(null)
  const wsRef = useRef<WebSocket | null>(null)

  useEffect(() => {
    let closed = false
    let timer: ReturnType<typeof setTimeout>

    const connect = () => {
      if (closed) return
      const ws = createWS('/ws/atx')
      wsRef.current = ws

      ws.onmessage = (event) => {
        const data = JSON.parse(event.data)
        setPowerLed(data.power_led)
        setHddLed(data.hdd_led)
      }

      ws.onclose = () => {
        if (!closed) timer = setTimeout(connect, 2000)
      }
    }

    connect()
    return () => {
      closed = true
      clearTimeout(timer)
      wsRef.current?.close()
    }
  }, [])

  const doAction = useCallback(async (action: string) => {
    setLoading(action)
    try {
      if (action === 'reset') {
        await client.post('/api/atx/reset')
      } else {
        await client.post('/api/atx/power', { action })
      }
      message.success(t('atx.actionSuccess'))
    } catch {
      message.error(t('atx.actionFailed'))
    } finally {
      setLoading(null)
    }
  }, [t])

  const btnStyle: React.CSSProperties = { flex: 1, minWidth: 0, minHeight: 32, height: 'auto', fontSize: 12, padding: '4px 4px', whiteSpace: 'normal', lineHeight: 1.3, wordBreak: 'break-word' }

  const ledIcon = (on: boolean, onColor: string) => (
    <span style={{
      display: 'inline-block',
      width: 8,
      height: 8,
      borderRadius: '50%',
      backgroundColor: on ? onColor : '#555',
      border: on ? `1px solid ${onColor}` : '1px solid #555',
      boxShadow: on ? `0 0 6px ${onColor}` : 'none',
      marginRight: 6,
      verticalAlign: 'middle',
      position: 'relative',
      top: -1,
      transition: 'all 0.05s',
    }} />
  )

  const tagStyle = (on: boolean): React.CSSProperties => ({
    flex: 1,
    textAlign: 'center',
    margin: 0,
    lineHeight: '30px',
    height: 32,
    fontSize: 13,
    color: on ? undefined : '#555',
  })

  return (
    <div style={{ padding: '8px 0' }}>
      <div style={{ display: 'flex', gap: 8, marginBottom: 8 }}>
          <Tag color={powerLed ? 'green' : 'default'} style={tagStyle(powerLed)}>{ledIcon(powerLed, '#52c41a')}{t('atx.powerLed')}</Tag>
          <Tag color={hddLed ? 'orange' : 'default'} style={tagStyle(hddLed)}>{ledIcon(hddLed, '#fa8c16')}{t('atx.hddLed')}</Tag>
      </div>
      <div style={{ display: 'flex', gap: 8 }}>
        <Popconfirm
          title={t('atx.powerShortConfirm')}
          okText={t('common.ok')}
          cancelText={t('common.cancel')}
          onConfirm={() => doAction('short')}
        >
          <Tooltip title={t('atx.powerShortTip')}>
            <Button
              icon={<PoweroffOutlined />}
              loading={loading === 'short'}
              style={btnStyle}
            >
              {t('atx.powerShort')}
            </Button>
          </Tooltip>
        </Popconfirm>
        <Popconfirm
          title={t('atx.resetConfirm')}
          okText={t('common.ok')}
          cancelText={t('common.cancel')}
          onConfirm={() => doAction('reset')}
        >
          <Tooltip title={t('atx.resetTip')}>
            <Button
              icon={<ReloadOutlined />}
              loading={loading === 'reset'}
              style={btnStyle}
            >
              {t('atx.reset')}
            </Button>
          </Tooltip>
        </Popconfirm>
        <Popconfirm
          title={t('atx.powerLongConfirm')}
          okText={t('common.ok')}
          cancelText={t('common.cancel')}
          onConfirm={() => doAction('long')}
        >
          <Tooltip title={t('atx.powerLongTip')}>
            <Button
              danger
              icon={<ThunderboltOutlined />}
              loading={loading === 'long'}
              style={btnStyle}
            >
              {t('atx.powerLong')}
            </Button>
          </Tooltip>
        </Popconfirm>
      </div>
    </div>
  )
}
