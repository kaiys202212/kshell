// Package capture 的平台无关类型：屏幕矩形、显示器、抓帧结果与能力接口。
// 平台实现见 capture_windows.go / capture_other.go。
package capture

import (
	"errors"
	"image"
	"time"
)

// 抓取失败返回稳定 key：前端 translateBackend 翻译，日志保留 Detail。
var (
	ErrUnsupported   = errors.New("err.capture.unsupported_platform")
	ErrCaptureFailed = errors.New("err.capture.capture_failed")
	ErrNoMonitor     = errors.New("err.capture.no_monitor")
	ErrInvalidRegion = errors.New("err.capture.invalid_region")
)

// Rect 是虚拟屏坐标下的物理像素矩形（可为负坐标）。
type Rect struct {
	X int `json:"X"`
	Y int `json:"Y"`
	W int `json:"W"`
	H int `json:"H"`
}

// Right / Bottom 返回开区间边界（不含）。
func (r Rect) Right() int  { return r.X + r.W }
func (r Rect) Bottom() int { return r.Y + r.H }

// Empty 报告矩形是否无面积。
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

// Inside 报告内点 p 是否落在矩形内（含左上、不含右下）。
func (r Rect) Inside(p image.Point) bool {
	return p.X >= r.X && p.X < r.Right() && p.Y >= r.Y && p.Y < r.Bottom()
}

// Monitor 是一个显示器（物理像素）：Bounds 供抓帧，Scale 仅供展示。
// WorkArea 是排除任务栏等保留区后的可用区域，供浮窗定位/夹紧（Windows 取 RcWork；
// 其它平台无此信息时回落为 Bounds）。
type Monitor struct {
	ID       string  `json:"ID"`
	Bounds   Rect    `json:"Bounds"`
	WorkArea Rect    `json:"WorkArea"`
	Primary  bool    `json:"Primary"`
	Scale    float64 `json:"Scale"`
}

// Frame 是一帧抓取结果；Image 为 RGBA（不透明）。
type Frame struct {
	Image      *image.RGBA
	Bounds     Rect
	CapturedAt time.Time
}

// Capturer 抽象屏幕抓取：Windows 为 GDI 实现，其它平台返回 ErrUnsupported。
type Capturer interface {
	// Monitors 枚举当前显示器；顺序稳定（主屏在前）。
	Monitors() ([]Monitor, error)
	// CursorPosition 返回光标所在的虚拟屏物理坐标。
	CursorPosition() (image.Point, error)
	// Capture 抓取 rect 区域（必须与当前显示器几何一致）。
	Capture(rect Rect, includeCursor bool) (*Frame, error)
}

// System 返回当前平台的抓取实现。
func System() Capturer { return systemCapturer{} }
