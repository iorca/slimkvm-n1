// JS KeyboardEvent.code -> USB HID Scancode 映射表
export const KEY_MAP: Record<string, number> = {
  KeyA: 0x04, KeyB: 0x05, KeyC: 0x06, KeyD: 0x07, KeyE: 0x08, KeyF: 0x09,
  KeyG: 0x0A, KeyH: 0x0B, KeyI: 0x0C, KeyJ: 0x0D, KeyK: 0x0E, KeyL: 0x0F,
  KeyM: 0x10, KeyN: 0x11, KeyO: 0x12, KeyP: 0x13, KeyQ: 0x14, KeyR: 0x15,
  KeyS: 0x16, KeyT: 0x17, KeyU: 0x18, KeyV: 0x19, KeyW: 0x1A, KeyX: 0x1B,
  KeyY: 0x1C, KeyZ: 0x1D,

  Digit1: 0x1E, Digit2: 0x1F, Digit3: 0x20, Digit4: 0x21, Digit5: 0x22,
  Digit6: 0x23, Digit7: 0x24, Digit8: 0x25, Digit9: 0x26, Digit0: 0x27,

  Enter: 0x28, Escape: 0x29, Backspace: 0x2A, Tab: 0x2B, Space: 0x2C,
  Minus: 0x2D, Equal: 0x2E, BracketLeft: 0x2F, BracketRight: 0x30,
  Backslash: 0x31, Semicolon: 0x33, Quote: 0x34, Backquote: 0x35,
  Comma: 0x36, Period: 0x37, Slash: 0x38, CapsLock: 0x39,

  F1: 0x3A, F2: 0x3B, F3: 0x3C, F4: 0x3D, F5: 0x3E, F6: 0x3F,
  F7: 0x40, F8: 0x41, F9: 0x42, F10: 0x43, F11: 0x44, F12: 0x45,

  PrintScreen: 0x46, ScrollLock: 0x47, Pause: 0x48,
  Insert: 0x49, Home: 0x4A, PageUp: 0x4B, Delete: 0x4C,
  End: 0x4D, PageDown: 0x4E,

  ArrowRight: 0x4F, ArrowLeft: 0x50, ArrowDown: 0x51, ArrowUp: 0x52,

  NumLock: 0x53,
  NumpadDivide: 0x54, NumpadMultiply: 0x55, NumpadSubtract: 0x56,
  NumpadAdd: 0x57, NumpadEnter: 0x58,
  Numpad1: 0x59, Numpad2: 0x5A, Numpad3: 0x5B, Numpad4: 0x5C,
  Numpad5: 0x5D, Numpad6: 0x5E, Numpad7: 0x5F, Numpad8: 0x60,
  Numpad9: 0x61, Numpad0: 0x62, NumpadDecimal: 0x63,

  ContextMenu: 0x65,
}

// 修饰键掩码
export const MOD_LEFT_CTRL = 0x01
export const MOD_LEFT_SHIFT = 0x02
export const MOD_LEFT_ALT = 0x04
export const MOD_LEFT_META = 0x08
export const MOD_RIGHT_CTRL = 0x10
export const MOD_RIGHT_SHIFT = 0x20
export const MOD_RIGHT_ALT = 0x40
export const MOD_RIGHT_META = 0x80

export function getModifiers(e: KeyboardEvent): number {
  let mod = 0
  if (e.ctrlKey) mod |= e.location === 2 ? MOD_RIGHT_CTRL : MOD_LEFT_CTRL
  if (e.shiftKey) mod |= e.location === 2 ? MOD_RIGHT_SHIFT : MOD_LEFT_SHIFT
  if (e.altKey) mod |= e.location === 2 ? MOD_RIGHT_ALT : MOD_LEFT_ALT
  if (e.metaKey) mod |= e.location === 2 ? MOD_RIGHT_META : MOD_LEFT_META
  return mod
}

// 鼠标按键映射
export const MOUSE_BUTTON_LEFT = 0x01
export const MOUSE_BUTTON_RIGHT = 0x02
export const MOUSE_BUTTON_MIDDLE = 0x04

export function getMouseButton(button: number): number {
  switch (button) {
    case 0: return MOUSE_BUTTON_LEFT
    case 1: return MOUSE_BUTTON_MIDDLE
    case 2: return MOUSE_BUTTON_RIGHT
    default: return 0
  }
}
