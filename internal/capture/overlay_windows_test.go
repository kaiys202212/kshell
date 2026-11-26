//go:build windows

package capture

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

const testWMQuit = 0x0012

// fakeOverlayNative 用确定性消息队列替代 Win32 消息泵；所有取消点都由
// 钩子/channel 精确控制，不依赖真实窗口或 Sleep 时序。
type fakeOverlayNative struct {
	mu           sync.Mutex
	nextHwnd     uintptr
	activeHwnd   uintptr
	messages     chan uint32
	pumpStarted  chan uintptr
	callbackDone chan struct{}
	pumps        int
	closes       int
	quits        int
	shows        int
	posts        []uintptr
	onCreate     func()
	beforeShow   func()
	onShow       func()
}

func installFakeOverlayNative(t *testing.T) *fakeOverlayNative {
	t.Helper()
	f := &fakeOverlayNative{
		messages:     make(chan uint32, 16),
		pumpStarted:  make(chan uintptr, 16),
		callbackDone: make(chan struct{}, 16),
	}
	origEnum, origCreate, origShow := overlayEnumMonitors, overlayCreateWindow, overlayShowWindow
	origDestroy, origQuit, origRun := overlayDestroyWindow, overlayPostQuit, overlayRunLoop
	origAfterFunc, origBeforeShow, origBeforeCancel := overlayAfterFunc, overlayBeforeShow, overlayBeforeCancel
	origPost := postWindowClose
	overlayEnumMonitors = func() ([]Monitor, error) {
		return []Monitor{{Bounds: Rect{X: 0, Y: 0, W: 100, H: 100}, Primary: true}}, nil
	}
	overlayCreateWindow = f.create
	overlayShowWindow = f.show
	overlayDestroyWindow = f.destroy
	overlayPostQuit = f.postQuit
	overlayRunLoop = f.run
	overlayBeforeShow = func() {
		if f.beforeShow != nil {
			f.beforeShow()
		}
	}
	overlayBeforeCancel = func() {}
	overlayAfterFunc = func(ctx context.Context, fn func()) func() bool {
		var once sync.Once
		resolve := func() {
			once.Do(func() { f.callbackDone <- struct{}{} })
		}
		stop := context.AfterFunc(ctx, func() {
			fn()
			resolve()
		})
		return func() bool {
			stopped := stop()
			if stopped {
				resolve()
			}
			return stopped
		}
	}
	postWindowClose = f.postClose
	t.Cleanup(func() {
		overlayEnumMonitors, overlayCreateWindow, overlayShowWindow = origEnum, origCreate, origShow
		overlayDestroyWindow, overlayPostQuit, overlayRunLoop = origDestroy, origQuit, origRun
		overlayAfterFunc, overlayBeforeShow, overlayBeforeCancel = origAfterFunc, origBeforeShow, origBeforeCancel
		postWindowClose = origPost
	})
	return f
}

func (f *fakeOverlayNative) create(Rect) (uintptr, error) {
	f.mu.Lock()
	f.nextHwnd++
	f.activeHwnd = f.nextHwnd
	hwnd := f.activeHwnd
	f.mu.Unlock()
	if f.onCreate != nil {
		f.onCreate()
	}
	return hwnd, nil
}

func (f *fakeOverlayNative) show(uintptr) {
	f.mu.Lock()
	f.shows++
	f.mu.Unlock()
	if f.onShow != nil {
		f.onShow()
	}
}

func (f *fakeOverlayNative) destroy(hwnd uintptr) {
	// 与 DestroyWindow 一致：同步派发 WM_DESTROY，由被测窗口过程投递 WM_QUIT。
	overlayWndProc(hwnd, wmDestroy, 0, 0)
}

func (f *fakeOverlayNative) postQuit() { f.messages <- testWMQuit }

func (f *fakeOverlayNative) postClose(hwnd uintptr) {
	f.mu.Lock()
	f.posts = append(f.posts, hwnd)
	f.mu.Unlock()
	f.messages <- wmClose
}

func (f *fakeOverlayNative) run() {
	f.mu.Lock()
	hwnd := f.activeHwnd
	f.pumps++
	f.mu.Unlock()
	f.pumpStarted <- hwnd
	for msg := range f.messages {
		if msg == testWMQuit {
			f.mu.Lock()
			f.quits++
			f.mu.Unlock()
			return
		}
		if msg == wmClose {
			f.mu.Lock()
			f.closes++
			f.mu.Unlock()
		}
		overlayWndProc(hwnd, msg, 0, 0)
	}
}

func (f *fakeOverlayNative) waitPump(t *testing.T) uintptr {
	t.Helper()
	select {
	case hwnd := <-f.pumpStarted:
		return hwnd
	case <-time.After(2 * time.Second):
		t.Fatal("等待原生消息泵超时")
		return 0
	}
}

func (f *fakeOverlayNative) waitCallback(t *testing.T) {
	t.Helper()
	select {
	case <-f.callbackDone:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 context.AfterFunc 回调超时")
	}
}

func (f *fakeOverlayNative) counts() (pumps, closes, quits, shows int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pumps, f.closes, f.quits, f.shows
}

func (f *fakeOverlayNative) posted() []uintptr {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uintptr(nil), f.posts...)
}

type selectRegionOutcome struct {
	region Rect
	ok     bool
	err    error
}

func selectRegionAsync(ctx context.Context) <-chan selectRegionOutcome {
	done := make(chan selectRegionOutcome, 1)
	go func() {
		region, ok, err := SelectRegion(ctx, Rect{W: 100, H: 100}, "")
		done <- selectRegionOutcome{region: region, ok: ok, err: err}
	}()
	return done
}

func waitSelectRegion(t *testing.T, done <-chan selectRegionOutcome) selectRegionOutcome {
	t.Helper()
	select {
	case got := <-done:
		return got
	case <-time.After(2 * time.Second):
		t.Fatal("等待 SelectRegion 返回超时")
		return selectRegionOutcome{}
	}
}

func TestSelectRegionOldCancelCannotCloseNewGeneration(t *testing.T) {
	f := installFakeOverlayNative(t)
	oldCancelStarted := make(chan struct{})
	releaseOldCancel := make(chan struct{})
	var once sync.Once
	overlayBeforeCancel = func() {
		once.Do(func() {
			close(oldCancelStarted)
			<-releaseOldCancel
		})
	}

	oldCtx, cancelOld := context.WithCancel(context.Background())
	oldDone := selectRegionAsync(oldCtx)
	if hwnd := f.waitPump(t); hwnd != 1 {
		t.Fatalf("旧会话 hwnd = %d, want 1", hwnd)
	}
	cancelOld()
	select {
	case <-oldCancelStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("旧 context.AfterFunc 未进入受控取消回调")
	}

	// 旧取消回调被卡住时，让用户通过右键正常结束旧会话；SelectRegion
	// 返回后 stopCancel 不会等待该已启动回调。
	f.messages <- wmRButtonUp
	oldResult := waitSelectRegion(t, oldDone)

	newCtx, cancelNew := context.WithCancel(context.Background())
	defer cancelNew()
	newDone := selectRegionAsync(newCtx)
	if hwnd := f.waitPump(t); hwnd != 2 {
		t.Fatalf("新会话 hwnd = %d, want 2", hwnd)
	}
	// 此刻才放行旧回调：它不得把新会话的 hwnd=2 当作自己的窗口关闭。
	close(releaseOldCancel)
	f.waitCallback(t)
	posted := f.posted()

	// 无论断言结果如何都先清理新会话，避免 RED 时遗留消息泵 goroutine。
	var newResult selectRegionOutcome
	select {
	case newResult = <-newDone:
	default:
		f.messages <- wmRButtonUp
		newResult = waitSelectRegion(t, newDone)
	}
	for _, hwnd := range posted {
		if hwnd == 2 {
			t.Fatalf("旧取消回调向新会话发送了 WM_CLOSE: posts=%v", posted)
		}
	}
	if !errors.Is(oldResult.err, context.Canceled) {
		t.Fatalf("旧会话错误 = %v, want context.Canceled", oldResult.err)
	}
	if newResult.err != nil || newResult.ok {
		t.Fatalf("新会话被旧回调干扰: %+v", newResult)
	}
}

func TestSelectRegionPostCreateCancellationDrainsMessages(t *testing.T) {
	tests := []struct {
		name      string
		arm       func(*fakeOverlayNative, context.CancelFunc)
		wantShows int
	}{
		{name: "创建后发布前", arm: func(f *fakeOverlayNative, cancel context.CancelFunc) { f.onCreate = cancel }, wantShows: 0},
		{name: "发布后显示前", arm: func(f *fakeOverlayNative, cancel context.CancelFunc) { f.beforeShow = cancel }, wantShows: 0},
		{name: "显示后消息泵前", arm: func(f *fakeOverlayNative, cancel context.CancelFunc) { f.onShow = cancel }, wantShows: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := installFakeOverlayNative(t)
			// 连续两轮取消：第二轮必须消费自己的 WM_CLOSE/WM_QUIT，
			// 证明第一轮没有在消息队列里留下旧退出或旧关闭消息。
			for round := 1; round <= 2; round++ {
				ctx, cancel := context.WithCancel(context.Background())
				tt.arm(f, cancel)
				_, ok, err := SelectRegion(ctx, Rect{W: 100, H: 100}, "")
				cancel()
				f.waitCallback(t)
				if !errors.Is(err, context.Canceled) || ok {
					t.Fatalf("第 %d 轮 SelectRegion = ok %v, err %v", round, ok, err)
				}
				pumps, closes, quits, shows := f.counts()
				if pumps != round || closes != round || quits != round {
					t.Fatalf("第 %d 轮消息未在泵内清理: pumps=%d closes=%d quits=%d", round, pumps, closes, quits)
				}
				if shows != round*tt.wantShows {
					t.Fatalf("第 %d 轮 ShowWindow 次数 = %d, want %d", round, shows, round*tt.wantShows)
				}
				if got := len(f.messages); got != 0 {
					t.Fatalf("第 %d 轮遗留 %d 条原生消息", round, got)
				}
				if got := len(f.posted()); got != round {
					t.Fatalf("第 %d 轮 WM_CLOSE 发布数 = %d, want %d", round, got, round)
				}
			}
		})
	}
}

func TestSelectRegionCanceledBeforeNativeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	region, ok, err := SelectRegion(ctx, Rect{W: 100, H: 100}, "")
	if !errors.Is(err, context.Canceled) || ok || !region.Empty() {
		t.Fatalf("SelectRegion() = %+v, %v, %v, want empty, false, context.Canceled", region, ok, err)
	}
}

func TestStopBarCloseLifecycle(t *testing.T) {
	origPost := postWindowClose
	posts := 0
	postWindowClose = func(hwnd uintptr) { posts++ }
	t.Cleanup(func() { postWindowClose = origPost })
	closed := make(chan struct{})
	close(closed)

	bar := &stopBar{hwnd: 101, closed: closed}
	bar.Close()
	bar.Close()
	if posts != 1 {
		t.Fatalf("重复 Close 应只发送一次 WM_CLOSE，got %d", posts)
	}

	destroyed := &stopBar{hwnd: 202, closed: closed}
	stopBarMu.Lock()
	stopBars[202] = destroyed
	stopBarMu.Unlock()
	destroyed.clearHWND(202)
	destroyed.Close()
	if posts != 1 {
		t.Fatalf("已销毁 hwnd 不应再发送 WM_CLOSE，got %d", posts)
	}
	stopBarMu.Lock()
	_, mapped := stopBars[202]
	stopBarMu.Unlock()
	if mapped || destroyed.hwnd != 0 {
		t.Fatalf("WM_DESTROY 收尾未清句柄/映射: hwnd=%d mapped=%v", destroyed.hwnd, mapped)
	}
}

func TestRegionBorderCloseLifecycle(t *testing.T) {
	origPost := postWindowClose
	posts := 0
	postWindowClose = func(hwnd uintptr) { posts++ }
	t.Cleanup(func() { postWindowClose = origPost })
	closed := make(chan struct{})
	close(closed)

	border := &regionBorder{hwnd: 303, closed: closed}
	border.Close()
	border.Close()
	if posts != 1 {
		t.Fatalf("重复 Close 应只发送一次 WM_CLOSE，got %d", posts)
	}

	destroyed := &regionBorder{hwnd: 404, closed: closed}
	borderMu.Lock()
	borders[404] = destroyed
	borderMu.Unlock()
	destroyed.clearHWND(404)
	destroyed.Close()
	if posts != 1 {
		t.Fatalf("已销毁 hwnd 不应再发送 WM_CLOSE，got %d", posts)
	}
	borderMu.Lock()
	_, mapped := borders[404]
	borderMu.Unlock()
	if mapped || destroyed.hwnd != 0 {
		t.Fatalf("WM_DESTROY 收尾未清句柄/映射: hwnd=%d mapped=%v", destroyed.hwnd, mapped)
	}
}

func TestClockTextFormatting(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "00:00"},
		{7 * time.Second, "00:07"},
		{15 * time.Second, "00:15"},
		{75 * time.Second, "01:15"},
		{-3 * time.Second, "00:00"},
	}
	for _, c := range cases {
		if got := clockText(c.d); got != c.want {
			t.Fatalf("clockText(%v) = %q want %q", c.d, got, c.want)
		}
	}
}
