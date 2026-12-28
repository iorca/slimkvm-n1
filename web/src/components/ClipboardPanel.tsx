import { useState } from 'react'
import { Input, Button, Space, message } from 'antd'
import { SendOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import client from '../api/client'

const { TextArea } = Input

export default function ClipboardPanel() {
  const { t } = useTranslation()
  const [text, setText] = useState('')
  const [sending, setSending] = useState(false)

  const handleSend = async () => {
    if (!text.trim()) return
    setSending(true)
    try {
      await client.post('/api/hid/text', { text })
      if (/[^\x00-\x7F]/.test(text)) {
        message.warning('已发送（注：USB 模拟键盘仅支持英文/数字/符号，中文等非 ASCII 字符会被跳过）')
      } else {
        message.success(t('clipboard.sendSuccess'))
      }
    } catch {
      message.error(t('clipboard.sendFailed'))
    } finally {
      setSending(false)
    }
  }

  return (
    <div style={{ padding: '8px 0' }}>
      <Space direction="vertical" style={{ width: '100%' }}>
        <TextArea
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder={t('clipboard.placeholder')}
          rows={4}
          style={{ resize: 'none' }}
        />
        <Button
          icon={<SendOutlined />}
          loading={sending}
          onClick={handleSend}
          block
          style={{ height: 32, fontSize: 13 }}
        >
          {t('clipboard.send')}
        </Button>
      </Space>
    </div>
  )
}
