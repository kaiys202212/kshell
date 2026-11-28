//go:build windows

package desktop

import (
	"encoding/base64"
	"sync"
	"testing"
)

// editTestApp 构造带事件记录的 App：capture:edit / capture:status 断言用。
func editTestApp(t *testing.T) (*App, *[]string, *sync.Mutex) {
	t.Helper()
	return captureTestApp(t, t.TempDir())
}

func TestBeginScreenshotEditStoresPending(t *testing.T) {
	a, events, mu := editTestApp(t)
	png := []byte{0x89, 'P', 'N', 'G'}
	seq := a.beginScreenshotEdit(png, 100, 50)
	if seq == 0 {
		t.Fatal("seq 必须从 1 开始")
	}
	a.captureMu.Lock()
	p, state := a.pendingShot, a.captureState
	a.captureMu.Unlock()
	if p == nil || p.seq != seq || p.width != 100 || p.height != 50 {
		t.Fatalf("pending 不符: %+v", p)
	}
	if state != CaptureStateEditing {
		t.Fatalf("state=%q want editing", state)
	}
	mu.Lock()
	defer mu.Unlock()
	var edit, status int
	for _, e := range *events {
		switch e {
		case "capture:edit":
			edit++
		case "capture:status":
			status++
		}
	}
	if edit != 1 || status != 1 {
		t.Fatalf("事件 capture:edit=%d capture:status=%d, want 1/1", edit, status)
	}
}

func TestBeginScreenshotEditReplacesPrevious(t *testing.T) {
	a, _, _ := editTestApp(t)
	first := a.beginScreenshotEdit([]byte{1}, 10, 10)
	second := a.beginScreenshotEdit([]byte{2}, 20, 20)
	if second == first {
		t.Fatal("seq 必须递增")
	}
	a.captureMu.Lock()
	p := a.pendingShot
	a.captureMu.Unlock()
	if p == nil || p.seq != second || p.png[0] != 2 {
		t.Fatalf("旧 pending 未被覆盖: %+v", p)
	}
	if _, err := a.GetScreenshotEdit(first); err == nil {
		t.Fatal("旧 seq 必须拒绝")
	}
}

func TestGetScreenshotEditReturnsBase64(t *testing.T) {
	a, _, _ := editTestApp(t)
	seq := a.beginScreenshotEdit([]byte("hello"), 3, 2)
	view, err := a.GetScreenshotEdit(seq)
	if err != nil {
		t.Fatalf("GetScreenshotEdit: %v", err)
	}
	if view.Width != 3 || view.Height != 2 || view.Seq != seq {
		t.Fatalf("view=%+v", view)
	}
	if want := base64.StdEncoding.EncodeToString([]byte("hello")); view.PNG != want {
		t.Fatalf("base64=%q want %q", view.PNG, want)
	}
}

func TestGetScreenshotEditRejectsNotEditing(t *testing.T) {
	a, _, _ := editTestApp(t)
	seq := a.beginScreenshotEdit([]byte("x"), 1, 1)
	a.setCaptureStateForTest(CaptureStateIdle)
	if _, err := a.GetScreenshotEdit(seq); err == nil {
		t.Fatal("非 editing 必须拒绝")
	}
}

func TestCancelScreenshotEditReleasesPending(t *testing.T) {
	a, events, mu := editTestApp(t)
	seq := a.beginScreenshotEdit([]byte("x"), 1, 1)
	if err := a.CancelScreenshotEdit(seq); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	a.captureMu.Lock()
	p, state := a.pendingShot, a.captureState
	a.captureMu.Unlock()
	if p != nil {
		t.Fatal("pending 未释放")
	}
	if state != CaptureStateIdle {
		t.Fatalf("state=%q want idle", state)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, e := range *events {
		if e == "capture:done" || e == "capture:error" {
			t.Fatalf("取消不得发结果事件: %s", e)
		}
	}
}

func TestCancelScreenshotEditRejectsStale(t *testing.T) {
	a, _, _ := editTestApp(t)
	first := a.beginScreenshotEdit([]byte("x"), 1, 1)
	a.beginScreenshotEdit([]byte("y"), 1, 1)
	if err := a.CancelScreenshotEdit(first); err == nil {
		t.Fatal("旧 seq 必须拒绝")
	}
}

// setCaptureStateForTest 直接改状态（不同步推送），用于构造前置条件。
func (a *App) setCaptureStateForTest(s string) {
	a.captureMu.Lock()
	a.captureState = s
	a.captureMu.Unlock()
}
