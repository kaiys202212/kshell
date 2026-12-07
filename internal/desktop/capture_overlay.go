package desktop

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"log"
	"strings"
)

// captureSnapshotResource 是原生浮层取快照的资源路径：前端 fetch 该路径，
// 由 WebView2 资源拦截从 pending 直接返回 PNG 字节。全屏快照经 JSON-RPC 传 base64
// 在 4K/8K 下可达数十 MB，资源响应避免大字符串过 ExecuteScript。
const captureSnapshotResource = "capture-snapshot.png"

// captureSnapshotURL 返回当前 pending 快照的资源地址（相对页面根）。
func captureSnapshotURL(seq uint64) string {
	return fmt.Sprintf("/%s?seq=%d", captureSnapshotResource, seq)
}

// pendingScreenshotOverlay 是一次「已抓全屏快照、未确认」的截图。确认前不落盘、
// 不写剪贴板；确认时前端只回传裁剪后的选区图，因此 pending 保存的是整屏快照
// （供资源响应与尺寸上界校验），不是最终产物。
type pendingScreenshotOverlay struct {
	seq    uint64
	png    []byte
	width  int
	height int
}

// ScreenshotOverlayView 是浮层拉取的元数据。图片本身经 URL 资源响应获取。
type ScreenshotOverlayView struct {
	Seq    uint64 `json:"Seq"`
	Width  int    `json:"Width"`
	Height int    `json:"Height"`
	URL    string `json:"URL"`
}

// beginScreenshotOverlay 把全屏快照放进单槽并进入 overlay，返回新 seq。
// 已有 pending 时直接覆盖：旧浮层会因 seq 不匹配在取图/提交时被拒绝。
// 状态与 pending 一起在锁内落地，锁外推送（Emit 不得持锁）。
func (a *App) beginScreenshotOverlay(png []byte, width, height int) uint64 {
	a.captureMu.Lock()
	a.pendingOverlaySeq++
	seq := a.pendingOverlaySeq
	replaced := a.pendingOverlay
	a.pendingOverlay = &pendingScreenshotOverlay{
		seq:    seq,
		png:    png,
		width:  width,
		height: height,
	}
	a.captureState = CaptureStateOverlay
	a.captureMu.Unlock()
	if replaced != nil {
		log.Printf("截图浮层：新快照覆盖未确认的旧结果 seq=%d", replaced.seq)
	}
	a.emitCaptureStatus()
	a.Emit("capture:overlay", map[string]any{"Seq": seq, "Width": width, "Height": height})
	return seq
}

// GetScreenshotOverlay 返回当前 pending 快照的元数据；seq 不匹配或不在 overlay
// 时拒绝。幂等：同一 seq 可重复拉取（前端重挂/重试不会丢图），直到提交或取消。
func (a *App) GetScreenshotOverlay(seq uint64) (ScreenshotOverlayView, error) {
	a.captureMu.Lock()
	p := a.pendingOverlay
	state := a.captureState
	a.captureMu.Unlock()
	if p == nil || p.seq != seq || state != CaptureStateOverlay {
		return ScreenshotOverlayView{}, errCaptureOverlayExpired
	}
	return ScreenshotOverlayView{
		Seq:    p.seq,
		Width:  p.width,
		Height: p.height,
		URL:    captureSnapshotURL(p.seq),
	}, nil
}

// pendingOverlayPNG 返回指定 seq 的全屏快照字节；供原生窗资源响应使用。
// 不在 overlay 或 seq 不匹配时返回 nil（资源响应转 404）。
func (a *App) pendingOverlayPNG(seq uint64) []byte {
	a.captureMu.Lock()
	defer a.captureMu.Unlock()
	if a.captureState != CaptureStateOverlay || a.pendingOverlay == nil || a.pendingOverlay.seq != seq {
		return nil
	}
	return a.pendingOverlay.png
}

// CommitScreenshotOverlay 校验并保存浮层合成结果：落盘（或临时 PNG）+ 剪贴板 +
// capture:done。deliver 决定结果去向（attach/copy/save）；save 强制写入输出目录，
// 忽略 SaveScreenshots 配置。提交图是选区裁剪图，只要求非空且不超过快照尺寸。
// 成功后释放 pending 回 idle；校验/保存失败保持 overlay，让用户重试，不丢标注。
func (a *App) CommitScreenshotOverlay(seq uint64, pngBase64 string, deliver string) (CaptureResult, error) {
	if !validDeliver(deliver) {
		return CaptureResult{}, errCaptureDeliverInvalid
	}
	cfg := a.snapshot().Config.Capture
	a.captureMu.Lock()
	p := a.pendingOverlay
	if p == nil || p.seq != seq || a.captureState != CaptureStateOverlay {
		a.captureMu.Unlock()
		return CaptureResult{}, errCaptureOverlayExpired
	}
	// 先占位到 capturing，阻止保存期间的并发入口；pending 留到成功后再释放。
	a.captureState = CaptureStateCapturing
	maxW, maxH := p.width, p.height
	a.captureMu.Unlock()
	a.emitCaptureStatus()

	start := captureNow()
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pngBase64))
	if err != nil {
		return a.failScreenshotOverlayCommit(seq, fmt.Errorf("%w|base64 解码: %v", errCaptureOverlayInvalidImage, err))
	}
	img, derr := png.Decode(bytes.NewReader(data))
	if derr != nil {
		return a.failScreenshotOverlayCommit(seq, fmt.Errorf("%w|PNG 非法: %v", errCaptureOverlayInvalidImage, derr))
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 0 || h <= 0 || w > maxW || h > maxH {
		return a.failScreenshotOverlayCommit(seq, fmt.Errorf("%w|尺寸非法: 提交 %dx%d 快照上限 %dx%d",
			errCaptureOverlayInvalidImage, w, h, maxW, maxH))
	}
	if deliver == DeliverSave {
		cfg.SaveScreenshots = true
	}

	res, ferr := a.finishScreenshotDeliver(cfg, data, img, start, deliver)
	if ferr != nil {
		return a.failScreenshotOverlayCommit(seq, ferr)
	}

	a.captureMu.Lock()
	if a.pendingOverlay != nil && a.pendingOverlay.seq == seq {
		a.pendingOverlay = nil
	}
	a.captureState = CaptureStateIdle
	a.captureMu.Unlock()
	// 只有 attach 才把主窗带回前台（用户要看 hub 输入框里的附件）；
	// copy/save/关闭保持截图期间「为抓取隐藏」的状态。
	a.exitCaptureEditorWindowAfterDeliver(deliver)
	a.emitCaptureStatus()
	// 通知放在关窗与状态事件之后：toast 是旁路，不能挡住交付收尾。
	showCaptureSavedToast(res)
	// 收尾完成留痕：与「截图完成/关窗/发送事件」组成完整面包屑，进程若在
	// 任一步之后消失，最后一行日志即可定位到具体阶段。
	log.Printf("capture: 提交收尾完成（已返回前端）")
	return res, nil
}

// failScreenshotOverlayCommit 把状态回滚到 overlay（pending 仍在时），让浮层保持
// 打开可重试；pending 已被新截图覆盖时只能回 idle，旧页面会被 seq 校验挡下。
func (a *App) failScreenshotOverlayCommit(seq uint64, err error) (CaptureResult, error) {
	a.captureMu.Lock()
	reopen := a.pendingOverlay != nil && a.pendingOverlay.seq == seq
	if reopen {
		a.captureState = CaptureStateOverlay
	} else {
		a.captureState = CaptureStateIdle
	}
	a.captureMu.Unlock()
	if !reopen {
		// pending 已被新截图覆盖，浮层无法再提交：关窗。
		a.exitCaptureEditorWindow()
	}
	a.emitCaptureStatus()
	return CaptureResult{}, err
}

// CancelScreenshotOverlay 丢弃 pending 并回 idle。不产生文件、不写剪贴板、
// 不发结果事件（取消不是失败，用户已知自己取消了）。
func (a *App) CancelScreenshotOverlay(seq uint64) error {
	a.captureMu.Lock()
	p := a.pendingOverlay
	if p == nil || p.seq != seq || a.captureState != CaptureStateOverlay {
		a.captureMu.Unlock()
		return errCaptureOverlayExpired
	}
	a.pendingOverlay = nil
	a.captureState = CaptureStateIdle
	a.captureMu.Unlock()
	a.exitCaptureEditorWindow()
	a.emitCaptureStatus()
	return nil
}

// ensureMainWindowVisible 在需要把主窗带回前台时确保可见：截图时主窗可能被
// HideWindow 隐藏或已最小化（attach 后用户要看到 hub 输入框）。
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

// discardPendingOverlay 丢弃待确认快照并回 idle（不发结果事件、不弹通知）。
func (a *App) discardPendingOverlay(reason string) {
	a.captureMu.Lock()
	p := a.pendingOverlay
	if p == nil || a.captureState != CaptureStateOverlay {
		a.captureMu.Unlock()
		return
	}
	a.pendingOverlay = nil
	a.captureState = CaptureStateIdle
	a.captureMu.Unlock()
	log.Printf("%s：丢弃未确认的截图 seq=%d", reason, p.seq)
	a.exitCaptureEditorWindow()
	a.emitCaptureStatus()
}
