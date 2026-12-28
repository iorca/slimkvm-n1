import { useState, useEffect } from 'react'
import { useNavigate } from 'react-router-dom'
import { Result, Button } from 'antd'
import { useTranslation } from 'react-i18next'

export default function ShareExpired() {
  const navigate = useNavigate()
  const { t } = useTranslation()
  const [countdown, setCountdown] = useState(10)

  useEffect(() => {
    if (countdown <= 0) {
      navigate('/login', { replace: true })
      return
    }
    const timer = setTimeout(() => setCountdown(c => c - 1), 1000)
    return () => clearTimeout(timer)
  }, [countdown, navigate])

  return (
    <div style={{ height: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center', background: '#141414' }}>
      <Result
        status="warning"
        title={t('share.claimErrorTitle')}
        subTitle={
          <>
            {t('share.tokenExpiredMsg')}
            <div style={{ marginTop: 8, fontSize: 12, opacity: 0.7 }}>{t('share.redirectIn', { sec: countdown })}</div>
          </>
        }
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
