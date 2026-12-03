package desktop

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"log"
	"strings"
)

// pendingScreenshotEdit 是一次「已抓帧、未确认」的截图。确认前不落盘、不写
// 剪贴板，因此没有任何产物路径；取消或覆盖时随内存释放。
type pendingScreenshotEdit struct {
	seq    uint64
	png    []byte
	width  int
	height int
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
// 只改可见性不改尺寸：最小化才走 SC_RESTORE（保留最大化状态），否则只前置——
// 无条件 unminimise 会把最大化窗口还原成普通大小。
func (a *App) ensureMainWindowVisible() {
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	if ctx == nil {
		return
	}
	if windowIsMinimised(ctx) {
		windowUnminimise(ctx)
	} else {
		windowShow(ctx)
	}
	a.setWindowHidden(false)
}

// CommitScreenshotEdit 校验并保存编辑器合成结果：落盘（或临时 PNG）+ 剪贴板 +
// capture:done。deliver 决定结果去向（attach/copy），产物与剪贴板行为一致，仅
// 事件里的 Deliver 字段不同。成功后释放 pending 回 idle；校验/保存失败保持
// editing，让用户在编辑器里重试，不丢已画的标注。
func (a *App) CommitScreenshotEdit(seq uint64, pngBase64 string, deliver string) (CaptureResult, error) {
	if !validDeliver(deliver) {
		return CaptureResult{}, errCaptureDeliverInvalid
	}
	cfg := a.snapshot().Config.Capture
	a.captureMu.Lock()
	p := a.pendingShot
	if p == nil || p.seq != seq || a.captureState != CaptureStateEditing {
		a.captureMu.Unlock()
		return CaptureResult{}, errCaptureEditExpired
	}
	// 先占位到 capturing，阻止保存期间的并发入口；pending 留到成功后再释放。
	a.captureState = CaptureStateCapturing
	width, height := p.width, p.height
	a.captureMu.Unlock()
	a.emitCaptureStatus()

	start := captureNow()
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pngBase64))
	if err != nil {
		return a.failScreenshotCommit(seq, fmt.Errorf("%w|base64 解码: %v", errCaptureEditInvalidImage, err))
	}
	img, derr := png.Decode(bytes.NewReader(data))
	if derr != nil {
		return a.failScreenshotCommit(seq, fmt.Errorf("%w|PNG 非法: %v", errCaptureEditInvalidImage, derr))
	}
	if img.Bounds().Dx() != width || img.Bounds().Dy() != height {
		return a.failScreenshotCommit(seq, fmt.Errorf("%w|尺寸不符: 提交 %dx%d 期望 %dx%d",
			errCaptureEditInvalidImage, img.Bounds().Dx(), img.Bounds().Dy(), width, height))
	}

	res, ferr := a.finishScreenshotDeliver(cfg, data, img, start, deliver)
	if ferr != nil {
		return a.failScreenshotCommit(seq, ferr)
	}

	a.captureMu.Lock()
	if a.pendingShot != nil && a.pendingShot.seq == seq {
		a.pendingShot = nil
	}
	a.captureState = CaptureStateIdle
	a.captureMu.Unlock()
	// 只有 attach 才把主窗带回前台（用户要看 hub 输入框里的附件）；
	// copy 保持截图期间「为抓取隐藏」的状态。
	a.exitCaptureEditorWindowAfterDeliver(deliver)
	a.emitCaptureStatus()
	return res, nil
}

// failScreenshotCommit 把状态回滚到 editing（pending 仍在时），让编辑器保持打开
// 可重试；pending 已被新截图覆盖时只能回 idle，旧页面会被 seq 校验挡下。
func (a *App) failScreenshotCommit(seq uint64, err error) (CaptureResult, error) {
	a.captureMu.Lock()
	reopen := a.pendingShot != nil && a.pendingShot.seq == seq
	if reopen {
		a.captureState = CaptureStateEditing
	} else {
		a.captureState = CaptureStateIdle
	}
	a.captureMu.Unlock()
	if !reopen {
		// pending 已被新截图覆盖，编辑器无法再提交：退出浮窗恢复主窗。
		a.exitCaptureEditorWindow()
	}
	a.emitCaptureStatus()
	return CaptureResult{}, err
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
	a.exitCaptureEditorWindow()
	a.emitCaptureStatus()
	return nil
}
