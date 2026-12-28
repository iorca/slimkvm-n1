import { useState, useCallback } from 'react'
import { KEY_MAP } from '../types/keymap'

// 修饰键掩码
const MOD = {
  LCtrl: 0x01, LShift: 0x02, LAlt: 0x04, LMeta: 0x08,
  RCtrl: 0x10, RShift: 0x20, RAlt: 0x40, RMeta: 0x80,
}

interface KeyDef {
  label: string
  labelShift?: string
  code: string
  w?: number // 宽度倍数, 默认1
  mod?: number // 修饰键掩码
  toggle?: boolean // 是否为toggle类型修饰键
}

const ROWS: KeyDef[][] = [
  // 功能键行
  [
    { label: 'Esc', code: 'Escape' },
    { label: 'F1', code: 'F1' }, { label: 'F2', code: 'F2' }, { label: 'F3', code: 'F3' }, { label: 'F4', code: 'F4' },
    { label: 'F5', code: 'F5' }, { label: 'F6', code: 'F6' }, { label: 'F7', code: 'F7' }, { label: 'F8', code: 'F8' },
    { label: 'F9', code: 'F9' }, { label: 'F10', code: 'F10' }, { label: 'F11', code: 'F11' }, { label: 'F12', code: 'F12' },
    { label: 'Del', code: 'Delete' },
  ],
  // 数字行
  [
    { label: '`', labelShift: '~', code: 'Backquote' },
    { label: '1', labelShift: '!', code: 'Digit1' }, { label: '2', labelShift: '@', code: 'Digit2' },
    { label: '3', labelShift: '#', code: 'Digit3' }, { label: '4', labelShift: '$', code: 'Digit4' },
    { label: '5', labelShift: '%', code: 'Digit5' }, { label: '6', labelShift: '^', code: 'Digit6' },
    { label: '7', labelShift: '&', code: 'Digit7' }, { label: '8', labelShift: '*', code: 'Digit8' },
    { label: '9', labelShift: '(', code: 'Digit9' }, { label: '0', labelShift: ')', code: 'Digit0' },
    { label: '-', labelShift: '_', code: 'Minus' }, { label: '=', labelShift: '+', code: 'Equal' },
    { label: 'Backspace', code: 'Backspace', w: 1.5 },
  ],
  // QWERTY行
  [
    { label: 'Tab', code: 'Tab', w: 1.3 },
    { label: 'Q', code: 'KeyQ' }, { label: 'W', code: 'KeyW' }, { label: 'E', code: 'KeyE' },
    { label: 'R', code: 'KeyR' }, { label: 'T', code: 'KeyT' }, { label: 'Y', code: 'KeyY' },
    { label: 'U', code: 'KeyU' }, { label: 'I', code: 'KeyI' }, { label: 'O', code: 'KeyO' },
    { label: 'P', code: 'KeyP' },
    { label: '[', labelShift: '{', code: 'BracketLeft' }, { label: ']', labelShift: '}', code: 'BracketRight' },
    { label: '\\', labelShift: '|', code: 'Backslash', w: 1.2 },
  ],
  // ASDF行
  [
    { label: 'Caps', code: 'CapsLock', w: 1.5 },
    { label: 'A', code: 'KeyA' }, { label: 'S', code: 'KeyS' }, { label: 'D', code: 'KeyD' },
    { label: 'F', code: 'KeyF' }, { label: 'G', code: 'KeyG' }, { label: 'H', code: 'KeyH' },
    { label: 'J', code: 'KeyJ' }, { label: 'K', code: 'KeyK' }, { label: 'L', code: 'KeyL' },
    { label: ';', labelShift: ':', code: 'Semicolon' }, { label: "'", labelShift: '"', code: 'Quote' },
    { label: 'Enter', code: 'Enter', w: 1.8 },
  ],
  // ZXCV行
  [
    { label: 'Shift', code: '_LShift', w: 2, mod: MOD.LShift, toggle: true },
    { label: 'Z', code: 'KeyZ' }, { label: 'X', code: 'KeyX' }, { label: 'C', code: 'KeyC' },
    { label: 'V', code: 'KeyV' }, { label: 'B', code: 'KeyB' }, { label: 'N', code: 'KeyN' },
    { label: 'M', code: 'KeyM' },
    { label: ',', labelShift: '<', code: 'Comma' }, { label: '.', labelShift: '>', code: 'Period' },
    { label: '/', labelShift: '?', code: 'Slash' },
    { label: 'Shift', code: '_RShift', w: 2, mod: MOD.RShift, toggle: true },
  ],
  // 底部行
  [
    { label: 'Ctrl', code: '_LCtrl', w: 1.5, mod: MOD.LCtrl, toggle: true },
    { label: 'Win', code: '_LMeta', w: 1.2, mod: MOD.LMeta, toggle: true },
    { label: 'Alt', code: '_LAlt', w: 1.2, mod: MOD.LAlt, toggle: true },
    { label: 'Space', code: 'Space', w: 5 },
    { label: 'Alt', code: '_RAlt', w: 1.2, mod: MOD.RAlt, toggle: true },
    { label: 'PrtSc', code: 'PrintScreen', w: 1.2 },
    { label: '\u2190', code: 'ArrowLeft' },
    { label: '\u2191', code: 'ArrowUp' },
    { label: '\u2193', code: 'ArrowDown' },
    { label: '\u2192', code: 'ArrowRight' },
  ],
]

interface Props {
  onKey: (modifiers: number, scancode: number) => void
  onRelease: () => void
}

export default function VirtualKeyboard({ onKey, onRelease }: Props) {
  const [modifiers, setModifiers] = useState(0)
  const [activeKey, setActiveKey] = useState<string | null>(null)

  const isShift = (modifiers & (MOD.LShift | MOD.RShift)) !== 0

  const handleClick = useCallback((key: KeyDef) => {
    // 修饰键 toggle
    if (key.toggle && key.mod) {
      setModifiers(prev => prev ^ key.mod!)
      return
    }

    const scancode = KEY_MAP[key.code]
    if (scancode === undefined) return

    onKey(modifiers, scancode)

    setActiveKey(key.code)
    setTimeout(() => {
      onRelease()
      setActiveKey(null)
      // 按完普通键后清除修饰键
      setModifiers(0)
    }, 80)
  }, [modifiers, onKey, onRelease])

  // Ctrl+Alt+Del 快捷按钮
  const sendCtrlAltDel = useCallback(() => {
    const scancode = KEY_MAP['Delete']
    if (scancode === undefined) return
    onKey(MOD.LCtrl | MOD.LAlt, scancode)
    setTimeout(() => onRelease(), 80)
  }, [onKey, onRelease])

  return (
    <div style={{
      background: '#1a1a1a',
      borderTop: '1px solid #333',
      padding: '6px 4px',
      userSelect: 'none',
    }}
      onMouseDown={e => e.preventDefault()}
    >
      {/* 快捷键栏 */}
      <div style={{ display: 'flex', gap: 4, marginBottom: 4, paddingLeft: 2 }}>
        <button onClick={sendCtrlAltDel} style={comboStyle}>Ctrl+Alt+Del</button>
      </div>
      {/* 键盘主体 */}
      {ROWS.map((row, ri) => (
        <div key={ri} style={{ display: 'flex', gap: 2, marginBottom: 2, justifyContent: 'center' }}>
          {row.map((key) => {
            const isActive = key.toggle && key.mod ? (modifiers & key.mod) !== 0 : activeKey === key.code
            const label = isShift && key.labelShift ? key.labelShift : key.label
            return (
              <button
                key={key.code}
                onClick={() => handleClick(key)}
                style={{
                  flex: key.w ?? 1,
                  minWidth: 0,
                  height: 34,
                  background: isActive ? '#4096ff' : '#2a2a2a',
                  color: isActive ? '#fff' : '#ddd',
                  border: '1px solid ' + (isActive ? '#4096ff' : '#444'),
                  borderRadius: 4,
                  fontSize: 11,
                  fontFamily: 'inherit',
                  cursor: 'pointer',
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                  padding: '0 2px',
                  transition: 'background 0.1s',
                }}
              >
                {label}
              </button>
            )
          })}
        </div>
      ))}
    </div>
  )
}

const comboStyle: React.CSSProperties = {
  height: 24,
  background: '#333',
  color: '#ccc',
  border: '1px solid #555',
  borderRadius: 4,
  fontSize: 11,
  padding: '0 10px',
  cursor: 'pointer',
  fontFamily: 'inherit',
}
