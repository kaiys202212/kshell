package desktop

import (
	"encoding/json"
	"fmt"
)

// captureSnapshot 是原生窗前端挂载后主动拉取的当前态：用于补发在监听注册前可能已
// 派发（丢失）的打开型事件（capture:overlay / capture:gifpreview）。原生窗每次新建、
// Navigate 异步、React 挂载后 __captureDispatch 才注册，事件与挂载存在竞态，靠此补齐。
type captureSnapshot struct {
	State         string         `json:"state"`
	OverlaySeq    uint64         `json:"overlaySeq"`
	OverlayWidth  int            `json:"overlayWidth"`
	OverlayHeight int            `json:"overlayHeight"`
	GifPreview    *CaptureResult `json:"gifPreview"`
}

// GetCaptureSnapshot 返回原生窗前端启动时需要补发的打开型事件所需信息。
func (a *App) GetCaptureSnapshot() captureSnapshot {
	var snap captureSnapshot
	a.captureMu.Lock()
	snap.State = a.captureState
	if a.pendingOverlay != nil {
		snap.OverlaySeq = a.pendingOverlay.seq
		snap.OverlayWidth = a.pendingOverlay.width
		snap.OverlayHeight = a.pendingOverlay.height
	}
	if a.pendingGifPreview != nil && a.captureState == CaptureStateGifPreview {
		res := a.pendingGifPreview.res
		snap.GifPreview = &res
	}
	a.captureMu.Unlock()
	return snap
}

// captureRPC 处理原生截图窗口前端发来的方法调用（JSON-RPC，方法名与 Wails 绑定同名）。
// 返回 (value, error)：value 会被序列化回前端 __captureResult，error 转为 reject。
// 复用既有 App 方法（落盘/剪贴板/状态机不变），只是传输层从 Wails 换成 WebView2 IPC。
func (a *App) captureRPC(method string, args []json.RawMessage) (any, error) {
	switch method {
	case "GetLanguage":
		return a.GetLanguage(), nil
	case "GetCaptureSnapshot":
		return a.GetCaptureSnapshot(), nil
	case "CaptureEditorReady":
		a.CaptureEditorReady()
		return nil, nil
	case "CaptureStartDrag":
		// 无返回值的即时动作，由窗口线程就地处理（见 handleNoResult）；正常不会走这里。
		return nil, nil
	case "GetScreenshotOverlay":
		seq, err := argUint64(args, 0)
		if err != nil {
			return nil, err
		}
		return a.GetScreenshotOverlay(seq)
	case "CommitScreenshotOverlay":
		seq, err := argUint64(args, 0)
		if err != nil {
			return nil, err
		}
		png, err := argString(args, 1)
		if err != nil {
			return nil, err
		}
		deliver, err := argString(args, 2)
		if err != nil {
			return nil, err
		}
		return a.CommitScreenshotOverlay(seq, png, deliver)
	case "CancelScreenshotOverlay":
		seq, err := argUint64(args, 0)
		if err != nil {
			return nil, err
		}
		return nil, a.CancelScreenshotOverlay(seq)
	case "ResizeCaptureEditorWindow":
		w, err := argInt(args, 0)
		if err != nil {
			return nil, err
		}
		h, err := argInt(args, 1)
		if err != nil {
			return nil, err
		}
		return nil, a.ResizeCaptureEditorWindow(w, h)
	case "GetGifPreview":
		return a.GetGifPreview()
	case "CommitGifPreview":
		deliver, err := argString(args, 0)
		if err != nil {
			return nil, err
		}
		return a.CommitGifPreview(deliver)
	case "CloseGifPreview":
		return nil, a.CloseGifPreview()
	}
	return nil, fmt.Errorf("err.capture.rpc_unknown|未知方法 %s", method)
}

// captureWindowEvents 是需要派发到原生截图窗口前端的事件（打开浮层/预览）。
// 其余事件（capture:status/done/error）仍走主窗：hub 附件 chip 依赖主窗收 capture:done，
// 状态与错误提示也由主窗渲染。
var captureWindowEvents = map[string]bool{
	"capture:overlay":    true,
	"capture:gifpreview": true,
}

// captureNativeActive 表示当前是否由原生独立窗承载编辑器/预览（非 overlay 回退）。
func (a *App) captureNativeActive() bool {
	if captureNative == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.editorWindow != nil && !a.editorOverlay
}

// dispatchToNative 把一条事件派发到原生截图窗口前端。
func (a *App) dispatchToNative(name string, data ...any) {
	if captureNative == nil {
		return
	}
	var payload any
	if len(data) == 1 {
		payload = data[0]
	} else if len(data) > 1 {
		payload = data
	}
	captureNative.Dispatch(name, payload)
}

func argUint64(args []json.RawMessage, i int) (uint64, error) {
	if i >= len(args) {
		return 0, fmt.Errorf("err.capture.rpc_arity|参数缺失 #%d", i)
	}
	var f float64
	if err := json.Unmarshal(args[i], &f); err != nil {
		return 0, fmt.Errorf("err.capture.rpc_arity|参数 #%d 非法: %v", i, err)
	}
	return uint64(f), nil
}

func argInt(args []json.RawMessage, i int) (int, error) {
	if i >= len(args) {
		return 0, fmt.Errorf("err.capture.rpc_arity|参数缺失 #%d", i)
	}
	var f float64
	if err := json.Unmarshal(args[i], &f); err != nil {
		return 0, fmt.Errorf("err.capture.rpc_arity|参数 #%d 非法: %v", i, err)
	}
	return int(f), nil
}

func argString(args []json.RawMessage, i int) (string, error) {
	if i >= len(args) {
		return "", fmt.Errorf("err.capture.rpc_arity|参数缺失 #%d", i)
	}
	var s string
	if err := json.Unmarshal(args[i], &s); err != nil {
		return "", fmt.Errorf("err.capture.rpc_arity|参数 #%d 非法: %v", i, err)
	}
	return s, nil
}
