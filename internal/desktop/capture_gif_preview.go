package desktop

import (
	"fmt"
	"image/gif"
	"log"
	"os"
	"path/filepath"

	"github.com/yangk/kshell/internal/applang"
	"github.com/yangk/kshell/internal/capture"
)

// gifPreview 是已落盘、等待用户选择去向的 GIF（内存单槽）。GIF 数据不在内存常驻，
// 预览/提交时按 res.Path 从磁盘读取。
type gifPreview struct {
	res CaptureResult
}

// errCapturePreviewExpired：GIF 预览槽已失效（被新录制覆盖/已提交/已关闭）。
var errCapturePreviewExpired = fmt.Errorf("err.capture.preview_expired|GIF 预览已失效")

// enterGifPreview 把主窗改造为贴合 GIF 尺寸的预览浮窗，进入 gifpreview 状态并推送
// capture:gifpreview。返回是否成功进入（调用方据此决定是否复位 idle）。
// restoreVisible 是预览关闭/复制（非 attach）后是否恢复主窗可见：为录制隐藏过或
// 录制前已在托盘的主窗保持隐藏；attach 由提交出口强制显示。
// 取不到窗口时 enterCaptureEditorWindow 会回退全屏 overlay，此时浮窗由前端全屏渲染。
func (a *App) enterGifPreview(res CaptureResult, region capture.Rect, restoreVisible bool) bool {
	snap := a.captureWindowState()
	// 快照的 hidden 反映的是「预览关闭后主窗是否该保持隐藏」，不是当前隐藏状态
	//（录制期间一律隐藏）。进入浮窗期间保持隐藏，等前端就绪再显示。
	snap.hidden = !restoreVisible
	a.captureMu.Lock()
	a.pendingGifPreview = &gifPreview{res: res}
	a.captureState = CaptureStateGifPreview
	// 授权 ReadCaptureData（前端可能走它做定位/再次预览）。
	a.lastCapturePath = res.Path
	a.recentCapturePaths = pushRecentCapture(a.recentCapturePaths, res.Path)
	a.captureMu.Unlock()

	// 先进入浮窗（定位并置「待就绪」），再推送 capture:gifpreview（打开型事件，此时
	// editorWindow 已置，Emit 会路由到原生窗或主窗其一），最后推状态。
	// 顺序颠倒会让前端先回来调 CaptureEditorReady 时还没有 pending，窗口不显示。
	// 返回值只表示「已进入 gifpreview 状态」——浮窗取不到窗口时回退全屏 overlay，
	// 预览仍由前端渲染，状态不能回 idle。
	a.enterCaptureEditorWindow(snap, res.Width, res.Height, region)
	a.Emit("capture:gifpreview", res)
	a.emitCaptureStatus()
	return true
}

// GetGifPreview 读取当前待选 GIF 的字节（base64+mime）供 <img> 播放动画。
// 单槽授权：只在 gifpreview 状态且槽存在时放行。
func (a *App) GetGifPreview() (FileBytes, error) {
	a.captureMu.Lock()
	p := a.pendingGifPreview
	state := a.captureState
	a.captureMu.Unlock()
	if p == nil || state != CaptureStateGifPreview {
		return FileBytes{}, errCapturePreviewExpired
	}
	return readFileBytesLimited(p.res.Path, maxPreviewBytes)
}

// CommitGifPreview 提交预览去向：写剪贴板 → capture:done（带 Deliver）→ toast，
// 随后清槽、退浮窗、回 idle。attach 与 copy 的产物/剪贴板行为一致，仅事件字段不同。
func (a *App) CommitGifPreview(deliver string) (CaptureResult, error) {
	if !validDeliver(deliver) {
		return CaptureResult{}, errCaptureDeliverInvalid
	}
	a.captureMu.Lock()
	p := a.pendingGifPreview
	if p == nil || a.captureState != CaptureStateGifPreview {
		a.captureMu.Unlock()
		return CaptureResult{}, errCapturePreviewExpired
	}
	// 先占位到 capturing，阻止提交期间的并发入口；槽留到成功后释放。
	a.captureState = CaptureStateCapturing
	res := p.res
	a.captureMu.Unlock()
	a.emitCaptureStatus()

	bundle := gifClipboardBundle(res.Path)
	if err := clipboardWrite(bundle); err != nil {
		log.Printf("GIF 写剪贴板失败（文件已保留）: %v", err)
	} else {
		res.Copied = true
	}
	res.Deliver = deliver

	// 成功路径统一经 emitCaptureDone：校验路径 + 记录最近结果 + 推 capture:done。
	if err := a.emitCaptureDone(res); err != nil {
		// 路径异常：回滚到 gifpreview，让用户仍可关闭/重试。
		a.captureMu.Lock()
		if a.pendingGifPreview == p {
			a.captureState = CaptureStateGifPreview
		}
		a.captureMu.Unlock()
		a.emitCaptureStatus()
		return CaptureResult{}, err
	}
	a.captureMu.Lock()
	if a.pendingGifPreview == p {
		a.pendingGifPreview = nil
	}
	a.captureState = CaptureStateIdle
	a.captureMu.Unlock()
	// 只有 attach 才把主窗带回前台；copy 保持录制期间「为抓取隐藏」的状态。
	a.exitCaptureEditorWindowAfterDeliver(deliver)
	a.emitCaptureStatus()
	// 通知放在关窗之后：toast 是旁路，不能夹在交付与关窗之间。
	safeToast(applang.T("toast.gif_saved"), filepath.Base(res.Path))
	return res, nil
}

// CloseGifPreview 放弃本次预览：文件已落盘，用户主动关掉不算失败——不发 done、
// 不发 toast，仅清槽、退浮窗、回 idle。
func (a *App) CloseGifPreview() error {
	a.captureMu.Lock()
	p := a.pendingGifPreview
	if p == nil || a.captureState != CaptureStateGifPreview {
		a.captureMu.Unlock()
		return errCapturePreviewExpired
	}
	a.pendingGifPreview = nil
	a.captureState = CaptureStateIdle
	a.captureMu.Unlock()
	a.exitCaptureEditorWindow()
	a.emitCaptureStatus()
	return nil
}

// discardGifPreview 是热键路径的静默丢弃（不发 done/toast），与 CloseGifPreview 等价但不校验调用方。
func (a *App) discardGifPreview(reason string) {
	a.captureMu.Lock()
	p := a.pendingGifPreview
	if p == nil || a.captureState != CaptureStateGifPreview {
		a.captureMu.Unlock()
		return
	}
	a.pendingGifPreview = nil
	a.captureState = CaptureStateIdle
	a.captureMu.Unlock()
	log.Printf("%s：丢弃未提交的 GIF 预览", reason)
	a.exitCaptureEditorWindow()
	a.emitCaptureStatus()
}

// gifClipboardBundle 从已落盘的 GIF 构造剪贴板包：文件列表 + 首帧 PNG/DIB（解码失败时
// 仅写文件列表，保证至少能粘贴文件本身）。
func gifClipboardBundle(path string) ClipboardBundle {
	bundle := ClipboardBundle{Files: []string{path}}
	f, err := os.Open(path)
	if err != nil {
		return bundle
	}
	defer f.Close()
	img, derr := gif.Decode(f)
	if derr != nil {
		return bundle
	}
	if pm, e := encodePNGBestSpeed(img); e == nil {
		bundle.PNG = pm
		bundle.DIB = buildDIB(img)
	}
	return bundle
}
