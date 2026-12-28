import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Form, Input, Button, Card, Typography, message, Space, Select } from 'antd'
import { UserOutlined, LockOutlined, GlobalOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { LANGUAGES } from '../i18n'
import { useAuth } from '../hooks/useAuth'
import './Login.css'

const { Title } = Typography

export default function Login() {
  const [loading, setLoading] = useState(false)
  const { login } = useAuth()
  const navigate = useNavigate()
  const { t, i18n } = useTranslation()

  const onFinish = async (values: { username: string; password: string }) => {
    setLoading(true)
    try {
      await login(values.username, values.password)
      navigate('/')
    } catch {
      message.error(t('login.loginFailed'))
    } finally {
      setLoading(false)
    }
  }

  return (
    <div style={{
      display: 'flex',
      justifyContent: 'center',
      alignItems: 'center',
      minHeight: '100vh',
      background: 'radial-gradient(ellipse at 50% 40%, #131c30 0%, #111827 50%, #0d1117 100%)',
      backgroundImage: `radial-gradient(ellipse at 50% 40%, #131c30 0%, #111827 50%, #0d1117 100%), radial-gradient(circle, rgba(255,255,255,0.04) 1px, transparent 1px)`,
      backgroundSize: '100% 100%, 24px 24px',
    }}>
      <Card style={{
        width: 400,
        background: 'rgba(255, 255, 255, 0.03)',
        backdropFilter: 'blur(10px)',
        WebkitBackdropFilter: 'blur(10px)',
        border: '1px solid rgba(255, 255, 255, 0.08)',
        boxShadow: 'inset 0 0 20px rgba(255, 255, 255, 0.02), 0 8px 32px rgba(0, 0, 0, 0.4)',
        borderRadius: 12,
      }}>
        <Space direction="vertical" size="large" style={{ width: '100%' }}>
          <div style={{ textAlign: 'center' }}>
            <Title level={2} style={{ margin: 0 }}>{t('login.title')}</Title>
            <Typography.Text type="secondary">{t('login.subtitle')}</Typography.Text>
          </div>
          <Form onFinish={onFinish} autoComplete="off" className="login-glass-input">
            <Form.Item name="username" rules={[{ required: true, message: t('login.usernameRequired') }]}>
              <Input prefix={<UserOutlined />} placeholder={t('login.usernamePlaceholder')} size="large" />
            </Form.Item>
            <Form.Item name="password" rules={[{ required: true, message: t('login.passwordRequired') }]}>
              <Input.Password prefix={<LockOutlined />} placeholder={t('login.passwordPlaceholder')} size="large" />
            </Form.Item>
            <Form.Item>
              <Button className="login-glass-btn" type="primary" htmlType="submit" loading={loading} block size="large">
                {t('login.loginButton')}
              </Button>
            </Form.Item>
          </Form>
          <div style={{ textAlign: 'center' }}>
            <Select
              className="login-glass-select"
              value={i18n.language.startsWith('zh') ? 'zh' : i18n.language.startsWith('ja') ? 'ja' : 'en'}
              onChange={(lang) => i18n.changeLanguage(lang)}
              style={{ width: 140 }}
              suffixIcon={<GlobalOutlined />}
              options={LANGUAGES.map((l) => ({ value: l.code, label: l.label }))}
            />
          </div>
        </Space>
      </Card>
    </div>
  )
}
