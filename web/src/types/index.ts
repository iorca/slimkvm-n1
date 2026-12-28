export type StreamMode = 'mjpeg' | 'h264' | 'webrtc'

export interface VideoParams {
  width: number
  height: number
  fps: number
}

export interface ResolutionCap {
  width: number
  height: number
  fps: number[]
}

export interface VideoCapabilities {
  available: boolean
  resolutions: ResolutionCap[]
  current: VideoParams
}

export interface LoginRequest {
  username: string
  password: string
}

export interface LoginResponse {
  token: string
}

export interface ATXState {
  power_led: boolean
  hdd_led: boolean
}

export interface ISOInfo {
  name: string
  size: number
}
