package video

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math/rand"
	"time"
)

// DummySource 在没有V4L2设备时生成经典电视无信号画面
type DummySource struct {
	fps     int
	frameCh chan []byte
}

func NewDummySource(fps int) *DummySource {
	return &DummySource{
		fps:     fps,
		frameCh: make(chan []byte, 2),
	}
}

func (d *DummySource) Start(ctx context.Context) error {
	go func() {
		defer close(d.frameCh)

		width, height := 640, 480
		ticker := time.NewTicker(time.Second / time.Duration(d.fps))
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				frame := d.renderNoSignal(width, height)
				select {
				case d.frameCh <- frame:
				default:
				}
			}
		}
	}()
	return nil
}

func (d *DummySource) renderNoSignal(width, height int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))

	// 黑色背景
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{20, 20, 20, 255}}, image.Point{}, draw.Src)

	// 雪花噪点（经典电视无信号效果）
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if rand.Intn(3) == 0 {
				v := uint8(rand.Intn(120))
				img.SetRGBA(x, y, color.RGBA{v, v, v, 255})
			}
		}
	}

	// 顶部彩条区域（占画面上方20%）
	barHeight := height / 5
	colors := []color.RGBA{
		{192, 192, 192, 255}, // 白
		{192, 192, 0, 255},   // 黄
		{0, 192, 192, 255},   // 青
		{0, 192, 0, 255},     // 绿
		{192, 0, 192, 255},   // 品红
		{192, 0, 0, 255},     // 红
		{0, 0, 192, 255},     // 蓝
	}
	barWidth := width / len(colors)
	for i, c := range colors {
		rect := image.Rect(i*barWidth, 0, (i+1)*barWidth, barHeight)
		draw.Draw(img, rect, &image.Uniform{c}, image.Point{}, draw.Src)
	}

	var buf bytes.Buffer
	jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70})
	return buf.Bytes()
}

func (d *DummySource) FrameChan() <-chan []byte {
	return d.frameCh
}

func (d *DummySource) Close() error {
	return nil
}
