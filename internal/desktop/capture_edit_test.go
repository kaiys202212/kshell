//go:build windows

package desktop

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/capture"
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

// mustPNG 生成指定尺寸的合法 PNG（全透明），供提交校验用。
func mustPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	data, err := encodePNGBestSpeed(img)
	if err != nil {
		t.Fatalf("编码测试 PNG: %v", err)
	}
	return data
}

func TestCommitScreenshotEditSavesAndCopies(t *testing.T) {
	var bundle ClipboardBundle
	var toasts []string
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, &toasts)
	dir := t.TempDir()
	a, events, mu := captureTestApp(t, dir)

	pngBytes := mustPNG(t, 4, 3)
	seq := a.beginScreenshotEdit(pngBytes, 4, 3)
	res, err := a.CommitScreenshotEdit(seq, base64.StdEncoding.EncodeToString(pngBytes), DeliverCopy)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if res.Path == "" || res.Width != 4 || res.Height != 3 || !res.Copied {
		t.Fatalf("res=%+v", res)
	}
	if _, err := os.Stat(res.Path); err != nil {
		t.Fatalf("落盘文件不存在: %v", err)
	}
	data, err := os.ReadFile(res.Path)
	if err != nil || !bytes.Equal(data, pngBytes) {
		t.Fatalf("落盘内容不一致: %v", err)
	}
	if !bytes.Equal(bundle.PNG, pngBytes) {
		t.Fatal("剪贴板内容不一致")
	}
	if len(toasts) != 1 {
		t.Fatalf("成功应弹一次 toast: %v", toasts)
	}
	if got := a.currentCaptureState(); got != CaptureStateIdle {
		t.Fatalf("state=%q want idle", got)
	}
	a.captureMu.Lock()
	pending := a.pendingShot
	a.captureMu.Unlock()
	if pending != nil {
		t.Fatal("pending 应释放")
	}
	mu.Lock()
	defer mu.Unlock()
	done := 0
	for _, e := range *events {
		if e == "capture:done" {
			done++
		}
	}
	if done != 1 {
		t.Fatalf("capture:done=%d want 1", done)
	}
}

// attach 才主动显示主窗；copy 保持「为截图隐藏过」的状态，不弹回前台。
func TestCommitScreenshotEditWindowVisibilityByDeliver(t *testing.T) {
	cases := []struct {
		name      string
		deliver   string
		wantShows int
		wantHides int
	}{
		{"attach", DeliverAttach, 1, 0},
		{"copy", DeliverCopy, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bundle ClipboardBundle
			stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
			a, _, _ := editTestApp(t)
			a.ctx = context.Background()
			stubEditorSeams(t)
			windowSetMinSize = func(context.Context, int, int) {}
			var shows, hides int
			windowShow = func(context.Context) { shows++ }
			windowHide = func(context.Context) { hides++ }
			// 快照 hidden=true 模拟「截图前已隐藏/为截图隐藏过」。
			a.editorWindow = &captureWindowSnapshot{hidden: true, minW: 960, minH: 640}

			png := mustPNG(t, 4, 3)
			seq := a.beginScreenshotEdit(png, 4, 3)
			if _, err := a.CommitScreenshotEdit(seq, base64.StdEncoding.EncodeToString(png), tc.deliver); err != nil {
				t.Fatalf("CommitScreenshotEdit: %v", err)
			}
			if shows != tc.wantShows || hides != tc.wantHides {
				t.Fatalf("deliver=%s: show=%d hide=%d, want show=%d hide=%d",
					tc.deliver, shows, hides, tc.wantShows, tc.wantHides)
			}
		})
	}
}

func TestCommitScreenshotEditRejectsSizeMismatch(t *testing.T) {
	a, _, _ := editTestApp(t)
	seq := a.beginScreenshotEdit(mustPNG(t, 4, 3), 100, 100)
	_, err := a.CommitScreenshotEdit(seq, base64.StdEncoding.EncodeToString(mustPNG(t, 4, 3)), DeliverCopy)
	if !errors.Is(err, errCaptureEditInvalidImage) {
		t.Fatalf("err=%v want edit_invalid_image", err)
	}
	if got := a.currentCaptureState(); got != CaptureStateEditing {
		t.Fatalf("校验失败应保持 editing，实际 %q", got)
	}
	a.captureMu.Lock()
	p := a.pendingShot
	a.captureMu.Unlock()
	if p == nil {
		t.Fatal("校验失败应保留 pending 供重试")
	}
}

func TestCommitScreenshotEditRejectsBadBase64(t *testing.T) {
	a, _, _ := editTestApp(t)
	seq := a.beginScreenshotEdit(mustPNG(t, 2, 2), 2, 2)
	if _, err := a.CommitScreenshotEdit(seq, "!!!not-base64!!!", DeliverCopy); !errors.Is(err, errCaptureEditInvalidImage) {
		t.Fatalf("err=%v want edit_invalid_image", err)
	}
	if got := a.currentCaptureState(); got != CaptureStateEditing {
		t.Fatalf("state=%q want editing", got)
	}
}

func TestCommitScreenshotEditRejectsStaleSeq(t *testing.T) {
	a, _, _ := editTestApp(t)
	first := a.beginScreenshotEdit(mustPNG(t, 2, 2), 2, 2)
	a.beginScreenshotEdit(mustPNG(t, 3, 3), 3, 3)
	if _, err := a.CommitScreenshotEdit(first, base64.StdEncoding.EncodeToString(mustPNG(t, 2, 2)), DeliverCopy); !errors.Is(err, errCaptureEditExpired) {
		t.Fatalf("err=%v want edit_expired", err)
	}
}

// deliver=attach/copy 的产物与剪贴板行为一致，只有结果字段不同。
func TestCommitScreenshotEditDeliverAttach(t *testing.T) {
	var bundle ClipboardBundle
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
	a, _, _ := captureTestApp(t, t.TempDir())
	pngBytes := mustPNG(t, 4, 3)
	seq := a.beginScreenshotEdit(pngBytes, 4, 3)
	res, err := a.CommitScreenshotEdit(seq, base64.StdEncoding.EncodeToString(pngBytes), DeliverAttach)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if res.Deliver != DeliverAttach {
		t.Fatalf("Deliver=%q want attach", res.Deliver)
	}
	if !res.Copied || res.Path == "" {
		t.Fatalf("attach 仍应落盘并写剪贴板: %+v", res)
	}
	if !bytes.Equal(bundle.PNG, pngBytes) {
		t.Fatal("剪贴板内容不一致")
	}
}

func TestCommitScreenshotEditDeliverCopy(t *testing.T) {
	var bundle ClipboardBundle
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
	a, _, _ := captureTestApp(t, t.TempDir())
	pngBytes := mustPNG(t, 4, 3)
	seq := a.beginScreenshotEdit(pngBytes, 4, 3)
	res, err := a.CommitScreenshotEdit(seq, base64.StdEncoding.EncodeToString(pngBytes), DeliverCopy)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if res.Deliver != DeliverCopy {
		t.Fatalf("Deliver=%q want copy", res.Deliver)
	}
	if !res.Copied || res.Path == "" {
		t.Fatalf("copy 仍应落盘并写剪贴板: %+v", res)
	}
}

// 非法 deliver 直接拒绝，不落盘、不改变状态。
func TestCommitScreenshotEditRejectsInvalidDeliver(t *testing.T) {
	var bundle ClipboardBundle
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
	a, _, _ := captureTestApp(t, t.TempDir())
	pngBytes := mustPNG(t, 4, 3)
	seq := a.beginScreenshotEdit(pngBytes, 4, 3)
	if _, err := a.CommitScreenshotEdit(seq, base64.StdEncoding.EncodeToString(pngBytes), "bogus"); !errors.Is(err, errCaptureDeliverInvalid) {
		t.Fatalf("err=%v want deliver_invalid", err)
	}
	if len(bundle.PNG) != 0 {
		t.Fatal("非法 deliver 不应写剪贴板")
	}
	if got := a.currentCaptureState(); got != CaptureStateEditing {
		t.Fatalf("非法 deliver 应保持 editing，实际 %q", got)
	}
}

func TestScreenshotHotkeyInEditingStartsNewSelection(t *testing.T) {
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, nil, nil)
	a, _, _ := editTestApp(t)
	a.beginScreenshotEdit(mustPNG(t, 4, 3), 4, 3)

	entered := make(chan struct{})
	release := make(chan struct{})
	origSel := captureSelectRegion
	captureSelectRegion = func(ctx context.Context, initial capture.Rect, hint string) (capture.Rect, bool, error) {
		close(entered)
		<-release
		return capture.Rect{}, false, ctx.Err()
	}
	t.Cleanup(func() { captureSelectRegion = origSel })

	a.onScreenshotHotkey()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("editing 时热键未重新进入框选")
	}
	if got := a.currentCaptureState(); got != CaptureStateSelecting {
		t.Fatalf("state=%q want selecting", got)
	}
	a.captureMu.Lock()
	p := a.pendingShot
	a.captureMu.Unlock()
	if p != nil {
		t.Fatal("重新框选应丢弃待编辑截图")
	}
	close(release)
	waitState(t, a, CaptureStateIdle, 2*time.Second)
}

func TestEnsureMainWindowVisibleShowsAndUnminimises(t *testing.T) {
	a, _, _ := editTestApp(t)
	a.ctx = context.Background()
	var shows, unmin int
	origShow, origUnmin := windowShow, windowUnminimise
	windowShow = func(context.Context) { shows++ }
	windowUnminimise = func(context.Context) { unmin++ }
	t.Cleanup(func() { windowShow, windowUnminimise = origShow, origUnmin })
	a.setWindowHidden(true)

	a.ensureMainWindowVisible()
	if shows != 1 || unmin != 1 {
		t.Fatalf("show=%d unminimise=%d, want 1/1", shows, unmin)
	}
	if a.windowHidden {
		t.Fatal("应同步清除 windowHidden 标记")
	}
}
