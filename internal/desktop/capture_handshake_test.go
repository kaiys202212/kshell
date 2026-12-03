//go:build windows

package desktop

import (
	"context"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/capture"
)

func stubHandshakeTestSeams(t *testing.T) *fakeCaptureOpener {
	t.Helper()
	origLoad, origSave, origMonitors := editorPlacementsLoad, editorPlacementsSave, captureSystem
	origHide, origShow := windowHide, windowShow
	origUnmin := windowUnminimise
	fake := &fakeCaptureOpener{openOK: true, showOK: true}
	origOpener := captureNative
	captureNative = fake
	editorPlacementsLoad = func() map[string]imgPoint { return nil }
	editorPlacementsSave = func(map[string]imgPoint) error { return nil }
	captureSystem = singleMonitor
	windowShow = func(context.Context) {}
	windowHide = func(context.Context) {}
	windowUnminimise = func(context.Context) {}
	t.Cleanup(func() {
		captureNative = origOpener
		editorPlacementsLoad, editorPlacementsSave = origLoad, origSave
		captureSystem = origMonitors
		windowHide, windowShow, windowUnminimise = origHide, origShow, origUnmin
	})
	return fake
}

// 握手兜底：原生窗一直未 ready 时，关窗并把 overlay 复位回 idle（不留永久隐藏的窗口）。
func TestHandshakeWatchdogResetsStuckEditing(t *testing.T) {
	a, events, mu := editTestApp(t)
	fake := stubHandshakeTestSeams(t)

	a.editorWindow = &captureWindowSnapshot{}
	a.editorOverlay = false
	a.editorShown = false
	a.captureMu.Lock()
	a.pendingOverlay = &pendingScreenshotOverlay{seq: 1, width: 1, height: 1}
	a.captureState = CaptureStateOverlay
	a.captureMu.Unlock()

	a.failCaptureWindowHandshake()

	if fake.closed != 1 {
		t.Fatalf("兜底应关闭原生窗一次，实际 %d", fake.closed)
	}
	a.mu.Lock()
	win := a.editorWindow
	a.mu.Unlock()
	if win != nil {
		t.Fatal("兜底后应清空 editorWindow")
	}
	a.captureMu.Lock()
	st := a.captureState
	pending := a.pendingOverlay
	a.captureMu.Unlock()
	if st != CaptureStateIdle || pending != nil {
		t.Fatalf("兜底后应回 idle 且清 pending：state=%q pending=%v", st, pending)
	}
	var errEmitted bool
	mu.Lock()
	for _, e := range *events {
		if e == "capture:error" {
			errEmitted = true
		}
	}
	mu.Unlock()
	if !errEmitted {
		t.Fatal("兜底应推送 capture:error，让用户知道截图窗口未能显示")
	}
}

// 兜底同样收口 gifpreview 状态。
func TestHandshakeWatchdogResetsStuckGifPreview(t *testing.T) {
	a, _, _ := editTestApp(t)
	stubHandshakeTestSeams(t)

	a.captureMu.Lock()
	a.pendingGifPreview = &gifPreview{res: CaptureResult{Path: "x.gif"}}
	a.captureState = CaptureStateGifPreview
	a.captureMu.Unlock()
	a.editorWindow = &captureWindowSnapshot{}

	a.failCaptureWindowHandshake()

	a.captureMu.Lock()
	st, p := a.captureState, a.pendingGifPreview
	a.captureMu.Unlock()
	if st != CaptureStateIdle || p != nil {
		t.Fatalf("兜底后 gifpreview 应回 idle 且清槽：state=%q pending=%v", st, p)
	}
}

// 前端已就绪（editorShown=true）后兜底不应误伤已显示的窗口：arm 后超时触发，
// 但窗口已显示，兜底应直接跳过、不关窗。
func TestWatchdogSkipsWhenAlreadyShown(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubHandshakeTestSeams(t)
	origTimeout := captureReadyTimeout
	captureReadyTimeout = 50 * time.Millisecond
	t.Cleanup(func() { captureReadyTimeout = origTimeout })

	a.editorWindow = &captureWindowSnapshot{}
	a.editorShown = true

	captureWinTokenMu.Lock()
	captureWinToken++
	token := captureWinToken
	captureWinTokenMu.Unlock()
	a.armCaptureReadyWatchdog(token)

	time.Sleep(150 * time.Millisecond)
	if fake.closed != 0 {
		t.Fatalf("已显示窗口不应被兜底关闭: %d", fake.closed)
	}
}

// 迟到的旧 token 不得误伤新会话：旧定时器触发时 token 已变，应跳过。
func TestWatchdogIgnoresStaleToken(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubHandshakeTestSeams(t)
	origTimeout := captureReadyTimeout
	captureReadyTimeout = 50 * time.Millisecond
	t.Cleanup(func() { captureReadyTimeout = origTimeout })

	// 新会话处于待就绪。
	a.editorWindow = &captureWindowSnapshot{}
	a.editorShown = false
	captureWinTokenMu.Lock()
	captureWinToken++
	newToken := captureWinToken
	captureWinTokenMu.Unlock()

	// 用「旧 token」arm，应被识别为过期而跳过。
	a.armCaptureReadyWatchdog(newToken - 1)
	time.Sleep(150 * time.Millisecond)
	if fake.closed != 0 {
		t.Fatalf("过期 token 不应触发兜底关窗: %d", fake.closed)
	}

	// 用新 token arm，应生效。
	a.armCaptureReadyWatchdog(newToken)
	time.Sleep(150 * time.Millisecond)
	if fake.closed != 1 {
		t.Fatalf("有效 token 应触发兜底关窗一次: %d", fake.closed)
	}
}

var _ = capture.Rect{}
