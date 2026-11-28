package desktop

import (
	"encoding/base64"
	"log"
	"time"
)

// pendingScreenshotEdit 是一次「已抓帧、未确认」的截图。确认前不落盘、不写
// 剪贴板，因此没有任何产物路径；取消或覆盖时随内存释放。
type pendingScreenshotEdit struct {
	seq    uint64
	png    []byte
	width  int
	height int
	at     time.Time
}

// ScreenshotEditView 是编辑器拉取图片的载荷。PNG 用 base64 显式编码，避免
// Wails 对 []byte 的序列化歧义。
type ScreenshotEditView struct {
	Seq    uint64 `json:"Seq"`
	Width  int    `json:"Width"`
	Height int    `json:"Height"`
	PNG    string `json:"PNG"`
}

// beginScreenshotEdit 把刚抓到的图放进单槽并进入 editing，返回新 seq。
// 已有 pending 时直接覆盖：旧编辑页会因 seq 不匹配在取图/提交时被拒绝。
// 状态与 pending 一起在锁内落地，锁外推送（Emit 不得持锁）。
func (a *App) beginScreenshotEdit(png []byte, width, height int) uint64 {
	a.captureMu.Lock()
	a.pendingShotSeq++
	seq := a.pendingShotSeq
	replaced := a.pendingShot
	a.pendingShot = &pendingScreenshotEdit{
		seq:    seq,
		png:    png,
		width:  width,
		height: height,
		at:     captureNow(),
	}
	a.captureState = CaptureStateEditing
	a.captureMu.Unlock()
	if replaced != nil {
		log.Printf("截图编辑：新截图覆盖未确认的旧结果 seq=%d", replaced.seq)
	}
	a.emitCaptureStatus()
	a.Emit("capture:edit", map[string]any{"Seq": seq, "Width": width, "Height": height})
	return seq
}

// GetScreenshotEdit 返回当前 pending 截图；seq 不匹配或不在 editing 时拒绝。
// 幂等：同一 seq 可重复拉取（前端重挂/重试不会丢图），直到提交或取消。
func (a *App) GetScreenshotEdit(seq uint64) (ScreenshotEditView, error) {
	a.captureMu.Lock()
	p := a.pendingShot
	state := a.captureState
	a.captureMu.Unlock()
	if p == nil || p.seq != seq || state != CaptureStateEditing {
		return ScreenshotEditView{}, errCaptureEditExpired
	}
	return ScreenshotEditView{
		Seq:    p.seq,
		Width:  p.width,
		Height: p.height,
		PNG:    base64.StdEncoding.EncodeToString(p.png),
	}, nil
}

// ensureMainWindowVisible 在发布 editing 前确保主窗可见：截图时主窗可能被
// HideWindow 隐藏或已最小化，编辑器渲染在主窗内，窗口不可见等于什么都没发生。
func (a *App) ensureMainWindowVisible() {
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	if ctx == nil {
		return
	}
	windowShow(ctx)
	windowUnminimise(ctx)
	a.setWindowHidden(false)
}

// CancelScreenshotEdit 丢弃 pending 并回 idle。不产生文件、不写剪贴板、
// 不发结果事件（取消不是失败，用户已知自己取消了）。
func (a *App) CancelScreenshotEdit(seq uint64) error {
	a.captureMu.Lock()
	p := a.pendingShot
	if p == nil || p.seq != seq || a.captureState != CaptureStateEditing {
		a.captureMu.Unlock()
		return errCaptureEditExpired
	}
	a.pendingShot = nil
	a.captureState = CaptureStateIdle
	a.captureMu.Unlock()
	a.emitCaptureStatus()
	return nil
}
