package video

// FrameRate 帧率(分数形式 numerator/denominator)，fps = denominator/numerator
type FrameRate struct {
	FPS int `json:"fps"`
}

// ResolutionCap 设备支持的一种分辨率及其可用帧率列表
type ResolutionCap struct {
	Width  int   `json:"width"`
	Height int   `json:"height"`
	FPS    []int `json:"fps"`
}
