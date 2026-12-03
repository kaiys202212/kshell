//go:build windows

package desktop

import "testing"

// 预热窗口在 ready 之前还停在屏幕外；此时收尾（取消/握手失败）不能把屏外坐标
// 记进位置记忆，否则下一次 GIF 预览会把窗口定位到屏幕外。
func TestExitSkipsPlacementWhenNeverShown(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor
	fake.rect = editorRect{X: 100, Y: 120, W: 800, H: 600}

	saved := 0
	editorPlacementsSave = func(map[string]imgPoint) error { saved++; return nil }

	a.editorWindow = &captureWindowSnapshot{}
	a.editorOverlay = false
	a.editorShown = false

	a.exitCaptureEditorWindow()

	if saved != 0 {
		t.Fatalf("未显示过的窗口不应记录位置，实际落盘 %d 次", saved)
	}
	if fake.closed != 1 {
		t.Fatalf("收尾仍应关闭原生窗，实际 %d", fake.closed)
	}
}

// 正常显示过的窗口收尾时仍按当前位置记录。
func TestExitRecordsPlacementAfterShown(t *testing.T) {
	a, _, _ := editTestApp(t)
	fake := stubEditorSeams(t)
	captureSystem = singleMonitor
	fake.rect = editorRect{X: 100, Y: 120, W: 800, H: 600}

	saved := 0
	editorPlacementsSave = func(map[string]imgPoint) error { saved++; return nil }

	a.editorWindow = &captureWindowSnapshot{}
	a.editorOverlay = false
	a.editorShown = true

	a.exitCaptureEditorWindow()

	if saved != 1 {
		t.Fatalf("已显示过的窗口应记录一次位置，实际 %d", saved)
	}
}
