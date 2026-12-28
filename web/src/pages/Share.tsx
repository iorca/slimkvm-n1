import { useEffect, useState } from 'react'
import { useParams, useSearchParams, useNavigate } from 'react-router-dom'
import { Card, Spin, Typography, Result, Button } from 'antd'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../hooks/useAuth'
import client from '../api/client'

export default function Share() {
  const { id } = useParams<{ id: string }>()
  const [params] = useSearchParams()
  const key = params.get('key') || ''
  const { setShareToken } = useAuth()
  const navigate = useNavigate()
  const { t } = useTranslation()
  const [error, setError] = useState<string>('')
  const [loading, setLoading] = useState(true)
  const [countdown, setCountdown] = useState(10)

  useEffect(() => {
    if (!id || !key) {
      setError(t('share.claimMissing'))
      setLoading(false)
      return
    }
    let cancelled = false
    ;(async () => {
      try {
        const res = await client.post(`/api/shares/${id}/claim`, { key })
        if (cancelled) return
        setShareToken(res.data.token, res.data.streams)
        navigate('/', { replace: true })
      } catch (err: any) {
        if (cancelled) return
        const raw = String(err?.message || '').toLowerCase()
        let localized = t('share.claimFailed')
        if (raw.includes('exhausted')) localized = t('share.exhaustedMsg')
        else if (raw.includes('expired')) localized = t('share.expiredMsg')
        else if (raw.includes('not found')) localized = t('share.notFoundMsg')
        else if (raw.includes('invalid share key') || raw.includes('invalid api key') || raw.includes('invalid share format')) localized = t('share.invalidKeyMsg')
        setError(localized)
        setLoading(false)
      }
    })()
    return () => { cancelled = true }
  }, [id, key, setShareToken, navigate, t])

  // 错误态：10 秒倒计时后自动跳转登录页
  useEffect(() => {
    if (loading) return
    if (countdown <= 0) {
      navigate('/login', { replace: true })
      return
    }
    const timer = setTimeout(() => setCountdown(c => c - 1), 1000)
    return () => clearTimeout(timer)
  }, [loading, countdown, navigate])

  if (loading) {
    return (
      <div style={{ height: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center', background: '#141414' }}>
        <Card style={{ width: 360, textAlign: 'center' }}>
          <Spin size="large" />
          <Typography.Paragraph style={{ marginTop: 16 }}>{t('share.claiming')}</Typography.Paragraph>
        </Card>
      </div>
    )
  }
  return (
    <div style={{ height: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center', background: '#141414' }}>
      <Result
        status="error"
        title={t('share.claimErrorTitle')}
        subTitle={<>{error}<div style={{ marginTop: 8, fontSize: 12, opacity: 0.7 }}>{t('share.redirectIn', { sec: countdown })}</div></>}
        extra={
          <Button
            onClick={() => navigate('/login', { replace: true })}
            style={{ height: 32, fontSize: 13, minWidth: 160 }}
          >
            {t('share.goToLogin')}
          </Button>
        }
      />
    </div>
  )
}
