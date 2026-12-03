//go:build windows

package desktop

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yangk/kshell/internal/capture"
)

// editTestApp 构造带事件记录的 App：capture:overlay / capture:status 断言用。
func editTestApp(t *testing.T) (*App, *[]string, *sync.Mutex) {
	t.Helper()
	return captureTestApp(t, t.TempDir())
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

func TestBeginScreenshotOverlayStoresPending(t *testing.T) {
	a, events, mu := editTestApp(t)
	png := []byte{0x89, 'P', 'N', 'G'}
	seq := a.beginScreenshotOverlay(png, 100, 50)
	if seq == 0 {
		t.Fatal("seq 必须从 1 开始")
	}
	a.captureMu.Lock()
	p, state := a.pendingOverlay, a.captureState
	a.captureMu.Unlock()
	if p == nil || p.seq != seq || p.width != 100 || p.height != 50 {
		t.Fatalf("pending 不符: %+v", p)
	}
	if state != CaptureStateOverlay {
		t.Fatalf("state=%q want overlay", state)
	}
	mu.Lock()
	defer mu.Unlock()
	var overlay, status int
	for _, e := range *events {
		switch e {
		case "capture:overlay":
			overlay++
		case "capture:status":
			status++
		}
	}
	if overlay != 1 || status != 1 {
		t.Fatalf("事件 capture:overlay=%d capture:status=%d, want 1/1", overlay, status)
	}
}

func TestBeginScreenshotOverlayReplacesPrevious(t *testing.T) {
	a, _, _ := editTestApp(t)
	first := a.beginScreenshotOverlay([]byte{1}, 10, 10)
	second := a.beginScreenshotOverlay([]byte{2}, 20, 20)
	if second == first {
		t.Fatal("seq 必须递增")
	}
	a.captureMu.Lock()
	p := a.pendingOverlay
	a.captureMu.Unlock()
	if p == nil || p.seq != second || p.png[0] != 2 {
		t.Fatalf("旧 pending 未被覆盖: %+v", p)
	}
	if _, err := a.GetScreenshotOverlay(first); err == nil {
		t.Fatal("旧 seq 必须拒绝")
	}
}

func TestGetScreenshotOverlayReturnsMetaAndURL(t *testing.T) {
	a, _, _ := editTestApp(t)
	seq := a.beginScreenshotOverlay([]byte("hello"), 3, 2)
	view, err := a.GetScreenshotOverlay(seq)
	if err != nil {
		t.Fatalf("GetScreenshotOverlay: %v", err)
	}
	if view.Width != 3 || view.Height != 2 || view.Seq != seq {
		t.Fatalf("view=%+v", view)
	}
	if !strings.Contains(view.URL, captureSnapshotResource) || !strings.Contains(view.URL, "seq=") {
		t.Fatalf("URL 应指向快照资源: %q", view.URL)
	}
	// 快照资源按 seq 可取到原始 PNG。
	if got := a.pendingOverlayPNG(seq); !bytes.Equal(got, []byte("hello")) {
		t.Fatalf("pendingOverlayPNG=%q", got)
	}
	if got := a.pendingOverlayPNG(seq + 1); got != nil {
		t.Fatalf("错误 seq 不应返回快照: %q", got)
	}
}

func TestGetScreenshotOverlayRejectsNotOverlay(t *testing.T) {
	a, _, _ := editTestApp(t)
	seq := a.beginScreenshotOverlay([]byte("x"), 1, 1)
	a.setCaptureStateForTest(CaptureStateIdle)
	if _, err := a.GetScreenshotOverlay(seq); err == nil {
		t.Fatal("非 overlay 必须拒绝")
	}
}

func TestCancelScreenshotOverlayReleasesPending(t *testing.T) {
	a, events, mu := editTestApp(t)
	seq := a.beginScreenshotOverlay([]byte("x"), 1, 1)
	if err := a.CancelScreenshotOverlay(seq); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	a.captureMu.Lock()
	p, state := a.pendingOverlay, a.captureState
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

func TestCancelScreenshotOverlayRejectsStale(t *testing.T) {
	a, _, _ := editTestApp(t)
	first := a.beginScreenshotOverlay([]byte("x"), 1, 1)
	a.beginScreenshotOverlay([]byte("y"), 1, 1)
	if err := a.CancelScreenshotOverlay(first); err == nil {
		t.Fatal("旧 seq 必须拒绝")
	}
}

// setCaptureStateForTest 直接改状态（不同步推送），用于构造前置条件。
func (a *App) setCaptureStateForTest(s string) {
	a.captureMu.Lock()
	a.captureState = s
	a.captureMu.Unlock()
}

// 关键新语义：提交的是「裁剪后的选区图」，尺寸小于快照合法。
func TestCommitScreenshotOverlayAcceptsCroppedImage(t *testing.T) {
	var bundle ClipboardBundle
	var toasts []string
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, &toasts)
	dir := t.TempDir()
	a, events, mu := captureTestApp(t, dir)

	snapshot := mustPNG(t, 100, 80)
	seq := a.beginScreenshotOverlay(snapshot, 100, 80)
	cropped := mustPNG(t, 40, 30)
	res, err := a.CommitScreenshotOverlay(seq, base64.StdEncoding.EncodeToString(cropped), DeliverCopy)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if res.Path == "" || res.Width != 40 || res.Height != 30 || !res.Copied {
		t.Fatalf("res=%+v", res)
	}
	if _, err := os.Stat(res.Path); err != nil {
		t.Fatalf("落盘文件不存在: %v", err)
	}
	data, err := os.ReadFile(res.Path)
	if err != nil || !bytes.Equal(data, cropped) {
		t.Fatalf("落盘内容应为裁剪图: %v", err)
	}
	if !bytes.Equal(bundle.PNG, cropped) {
		t.Fatal("剪贴板内容应为裁剪图")
	}
	if len(toasts) != 1 {
		t.Fatalf("成功应弹一次 toast: %v", toasts)
	}
	if got := a.currentCaptureState(); got != CaptureStateIdle {
		t.Fatalf("state=%q want idle", got)
	}
	a.captureMu.Lock()
	pending := a.pendingOverlay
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

func TestCommitScreenshotOverlayRejectsOversize(t *testing.T) {
	a, _, _ := editTestApp(t)
	seq := a.beginScreenshotOverlay(mustPNG(t, 20, 20), 20, 20)
	_, err := a.CommitScreenshotOverlay(seq, base64.StdEncoding.EncodeToString(mustPNG(t, 21, 20)), DeliverCopy)
	if !errors.Is(err, errCaptureOverlayInvalidImage) {
		t.Fatalf("err=%v want overlay_invalid_image", err)
	}
	if got := a.currentCaptureState(); got != CaptureStateOverlay {
		t.Fatalf("校验失败应保持 overlay，实际 %q", got)
	}
	a.captureMu.Lock()
	p := a.pendingOverlay
	a.captureMu.Unlock()
	if p == nil {
		t.Fatal("校验失败应保留 pending 供重试")
	}
}

func TestCommitScreenshotOverlayRejectsBadBase64(t *testing.T) {
	a, _, _ := editTestApp(t)
	seq := a.beginScreenshotOverlay(mustPNG(t, 20, 20), 20, 20)
	if _, err := a.CommitScreenshotOverlay(seq, "!!!not-base64!!!", DeliverCopy); !errors.Is(err, errCaptureOverlayInvalidImage) {
		t.Fatalf("err=%v want overlay_invalid_image", err)
	}
	if got := a.currentCaptureState(); got != CaptureStateOverlay {
		t.Fatalf("state=%q want overlay", got)
	}
}

func TestCommitScreenshotOverlayRejectsStaleSeq(t *testing.T) {
	a, _, _ := editTestApp(t)
	first := a.beginScreenshotOverlay(mustPNG(t, 2, 2), 2, 2)
	a.beginScreenshotOverlay(mustPNG(t, 3, 3), 3, 3)
	if _, err := a.CommitScreenshotOverlay(first, base64.StdEncoding.EncodeToString(mustPNG(t, 2, 2)), DeliverCopy); !errors.Is(err, errCaptureOverlayExpired) {
		t.Fatalf("err=%v want overlay_expired", err)
	}
}

// deliver=attach/copy 的产物与剪贴板行为一致，只有结果字段不同。
func TestCommitScreenshotOverlayDeliverAttach(t *testing.T) {
	var bundle ClipboardBundle
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
	a, _, _ := captureTestApp(t, t.TempDir())
	pngBytes := mustPNG(t, 40, 30)
	seq := a.beginScreenshotOverlay(mustPNG(t, 100, 80), 100, 80)
	res, err := a.CommitScreenshotOverlay(seq, base64.StdEncoding.EncodeToString(pngBytes), DeliverAttach)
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

func TestCommitScreenshotOverlayDeliverCopy(t *testing.T) {
	var bundle ClipboardBundle
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
	a, _, _ := captureTestApp(t, t.TempDir())
	pngBytes := mustPNG(t, 40, 30)
	seq := a.beginScreenshotOverlay(mustPNG(t, 100, 80), 100, 80)
	res, err := a.CommitScreenshotOverlay(seq, base64.StdEncoding.EncodeToString(pngBytes), DeliverCopy)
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

// 保存按钮强制写用户输出目录，即使 SaveScreenshots=false。
func TestCommitScreenshotOverlayDeliverSaveForcesOutputDir(t *testing.T) {
	var bundle ClipboardBundle
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
	dir := t.TempDir()
	a, _, _ := captureTestApp(t, dir)
	a.opts.Config.Capture.SaveScreenshots = false

	pngBytes := mustPNG(t, 40, 30)
	seq := a.beginScreenshotOverlay(mustPNG(t, 100, 80), 100, 80)
	res, err := a.CommitScreenshotOverlay(seq, base64.StdEncoding.EncodeToString(pngBytes), DeliverSave)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if res.Deliver != DeliverSave {
		t.Fatalf("Deliver=%q want save", res.Deliver)
	}
	if !underPath(dir, res.Path) {
		t.Fatalf("save 应写入输出目录: %q（dir=%q）", res.Path, dir)
	}
}

// 非法 deliver 直接拒绝，不落盘、不改变状态。
func TestCommitScreenshotOverlayRejectsInvalidDeliver(t *testing.T) {
	var bundle ClipboardBundle
	stubCapture(t, fakeCapturer{monitors: monPrimary(), pos: image.Pt(5, 5)}, &bundle, nil)
	a, _, _ := captureTestApp(t, t.TempDir())
	pngBytes := mustPNG(t, 40, 30)
	seq := a.beginScreenshotOverlay(mustPNG(t, 100, 80), 100, 80)
	if _, err := a.CommitScreenshotOverlay(seq, base64.StdEncoding.EncodeToString(pngBytes), "bogus"); !errors.Is(err, errCaptureDeliverInvalid) {
		t.Fatalf("err=%v want deliver_invalid", err)
	}
	if len(bundle.PNG) != 0 {
		t.Fatal("非法 deliver 不应写剪贴板")
	}
	if got := a.currentCaptureState(); got != CaptureStateOverlay {
		t.Fatalf("非法 deliver 应保持 overlay，实际 %q", got)
	}
}

// overlay 态按截图热键：丢弃当前快照并重新开始，新会话不会被旧收尾干扰。
func TestScreenshotHotkeyInOverlayStartsNewSelection(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	stubCapture(t, fakeCapturer{
		monitors:       monPrimary(),
		pos:            image.Pt(5, 5),
		captureEntered: entered,
		captureRelease: release,
	}, nil, nil)
	a, _, _ := editTestApp(t)
	stubEditorSeams(t)
	a.beginScreenshotOverlay(mustPNG(t, 100, 80), 100, 80)

	done := make(chan struct{})
	go func() {
		a.onScreenshotHotkey()
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("overlay 时热键未重新抓取")
	}
	a.captureMu.Lock()
	p := a.pendingOverlay
	state := a.captureState
	a.captureMu.Unlock()
	if p != nil {
		t.Fatal("重新截图应丢弃待确认快照")
	}
	if state != CaptureStateCapturing {
		t.Fatalf("state=%q want capturing", state)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("截图流程未结束")
	}
	waitState(t, a, CaptureStateOverlay, 2*time.Second)
}

// ensureMainWindowVisible 只负责让主窗可见，不得改变原尺寸/最大化状态。
func TestEnsureMainWindowVisibleShowsAndUnminimises(t *testing.T) {
	cases := []struct {
		name      string
		minimised bool
		wantShows int
		wantUnmin int
	}{
		{name: "maximised_not_minimised", minimised: false, wantShows: 1, wantUnmin: 0},
		{name: "minimised", minimised: true, wantShows: 0, wantUnmin: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _ := editTestApp(t)
			a.ctx = context.Background()
			var shows, unmin int
			origShow, origUnmin := windowShow, windowUnminimise
			origMin := windowIsMinimised
			windowShow = func(context.Context) { shows++ }
			windowUnminimise = func(context.Context) { unmin++ }
			windowIsMinimised = func(context.Context) bool { return tc.minimised }
			t.Cleanup(func() {
				windowShow, windowUnminimise = origShow, origUnmin
				windowIsMinimised = origMin
			})
			a.setWindowHidden(true)

			a.ensureMainWindowVisible()
			if shows != tc.wantShows || unmin != tc.wantUnmin {
				t.Fatalf("show=%d unminimise=%d, want %d/%d", shows, unmin, tc.wantShows, tc.wantUnmin)
			}
			if a.windowHidden {
				t.Fatal("应同步清除 windowHidden 标记")
			}
		})
	}
}

var _ = capture.Rect{}
var _ = filepath.Join
