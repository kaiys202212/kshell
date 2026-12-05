//go:build windows

package desktop

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/wails/v2/pkg/assetserver"
	"golang.org/x/sys/windows"

	"github.com/yangk/kshell/internal/config"
)

// 截图/预览的「原生独立窗口」：一个 WS_POPUP 置顶无框窗口，内嵌独立 WebView2 实例，
// 加载前端专用入口（?mode=capture-editor）。与 Wails 主窗彻底解耦——主窗全程不被
// 移动/缩放/显隐，只有收尾 attach 才主动把主窗带回前台。
//
// 关键点：
//   - 独立消息循环线程（LockOSThread），WebView2 的 Embed() 会自跑消息泵，必须与窗口
//     创建同线程；窗口线程还用 GetMessage 泵本窗口的请求/销毁消息。
//   - 双 WebView2 必须用独立 user-data 目录（DataPath），否则与主窗争用同一环境。
//   - 前端资源经 WebResourceRequestedCallback 从嵌入 FS 内存供；无需起 HTTP 服务。
//   - 前端 ↔ Go：前端 chrome.webview.postMessage 发 {type:'invoke',id,method,args}；
//     Go 经 window.__captureResult / window.__captureDispatch 回送（在窗口线程 Eval）。
//   - 冷启动预热：窗口创建后先以「可见但不激活」状态停在虚拟屏外，WebView2 在可见
//     窗口上完成加载与首帧合成；ready 后再 SetWindowPos 移入目标矩形。避免长时间
//     闲置后首次显示只有一张空白合成表面（用户看到整块不透明页，操作后才重绘）。

const (
	captureStageClassName = "KShellCaptureStage"
	captureStageURL       = "http://kshell.capture/index.html?mode=capture-editor"

	// captureDiagScript 在文档创建最早阶段注入：把页面 console.error/warn、未捕获异常、
	// 未处理 Promise rejection 以 {type:'diag'} 回送 Go（onMessage 记入 desktop.log）。
	// 隐藏窗的失败（脚本报错、资源断裂导致页面不渲染）否则完全不可观测。低噪常驻探针。
	captureDiagScript = `(function(){try{
  var post=function(lvl,msg){try{if(window.chrome&&window.chrome.webview){window.chrome.webview.postMessage(JSON.stringify({type:'diag',level:lvl,msg:String(msg)}));}}catch(e){}};
  var ce=console.error.bind(console);console.error=function(){post('error',Array.prototype.join.call(arguments,' '));ce.apply(console,arguments);};
  var cw=console.warn.bind(console);console.warn=function(){post('warn',Array.prototype.join.call(arguments,' '));cw.apply(console,arguments);};
  window.onerror=function(m,s,l,c,e){post('onerror',m+' @'+(s||'')+':'+(l||'')+':'+(c||'')+(e&&e.stack?('\n'+e.stack):''));};
  window.addEventListener('unhandledrejection',function(ev){post('rejection',ev&&ev.reason?((ev.reason.stack)||ev.reason):'unknown');});
}catch(e){}})();`

	wmApp            = 0x8000
	wmCaptureRunJobs = wmApp + 1 // 投递到窗口线程执行的作业队列（Show/Resize/Eval/Dispatch）
	swShowNoActivate = 8         // SW_SHOWNOACTIVATE
	swHide           = 0         // SW_HIDE
	swpNoMove        = 0x0002
	swpNoZOrder      = 0x0004
	swpShowWindow    = 0x0040
	wmNCLButtonDown  = 0x00A1
	htCaption        = 2

	// GetSystemMetrics 索引：虚拟屏并集（含负坐标多屏）。
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCxVirtualScreen = 78
	smCyVirtualScreen = 79
)

var (
	procGetWindowRect    = user32.NewProc("GetWindowRect")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procReleaseCapture   = user32.NewProc("ReleaseCapture")
	procSendMessageW     = user32.NewProc("SendMessageW")
	procSetForegroundWin = user32.NewProc("SetForegroundWindow")
	user32PostMessageW   = user32.NewProc("PostMessageW")

	// gCaptureStage 是当前窗口的全局引用，供 WndProc 回调（无上下文）取用。单例语义：
	// 同一时刻最多一个截图窗口。
	gCaptureStage atomic.Pointer[captureStage]
)

type winRect struct{ Left, Top, Right, Bottom int32 }

// captureStage 是原生窗口 + WebView2 的运行时状态。created/closed 由 done channel 判定。
type captureStage struct {
	app   *App
	scale float64
	ready chan struct{} // WebView2 就绪或创建失败时关闭
	done  chan struct{} // 消息循环退出时关闭

	mu        sync.Mutex
	hwnd      windows.HWND
	tid       uint32
	rect      editorRect // 目标矩形（显示时从屏外预热位置移到这里）
	chromium  *edge.Chromium
	destroyed bool

	jobsMu sync.Mutex
	jobs   []func() // 待窗口线程执行的作业
}

// rpcEnvelope 是前端发来的 IPC 包（与 captureBridge.ts / CaptureStage.postRpc 对齐）。
type rpcEnvelope struct {
	Type   string            `json:"type"`
	ID     int               `json:"id"`
	Method string            `json:"method"`
	Args   []json.RawMessage `json:"args"`
}

func init() {
	editorPlacementsLoad = loadEditorPlacements
	editorPlacementsSave = saveEditorPlacements
	captureNative = &nativeCaptureOpener{}
}

// nativeCaptureOpener 是 captureOpener 的 Windows 实现（进程内单例）。
type nativeCaptureOpener struct {
	mu    sync.Mutex
	stage *captureStage
}

func (o *nativeCaptureOpener) current() *captureStage {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.stage
}

// Open 解析前端资源并启动窗口线程，阻塞到 WebView2 就绪（或失败）返回是否成功。
func (o *nativeCaptureOpener) Open(app *App, spec captureStageSpec) bool {
	if spec.Assets == nil {
		log.Printf("截图窗口：未注入前端资源（Options.Assets 为空），回退 overlay")
		return false
	}
	dir, err := assetserver.FindPathToFile(spec.Assets, "index.html")
	if err != nil {
		log.Printf("截图窗口：嵌入资源内找不到 index.html（dev 空 embed？）: %v", err)
		return false
	}
	sub, err := fs.Sub(spec.Assets, path.Clean(dir))
	if err != nil {
		log.Printf("截图窗口：定位前端资源根失败: %v", err)
		return false
	}
	spec.Assets = sub

	o.mu.Lock()
	if o.stage != nil {
		old := o.stage
		o.stage = nil
		o.mu.Unlock()
		old.close()
		o.mu.Lock()
	}
	st := &captureStage{
		app:   app,
		scale: spec.Scale,
		ready: make(chan struct{}),
		done:  make(chan struct{}),
	}
	o.stage = st
	o.mu.Unlock()

	goSafe("capture-stage", func() {
		defer func() {
			if v := recover(); v != nil {
				// run 的 defer 已关 done；这里补一次 close，避免 panic 落在 ready 之后
				// 留下一个有 WebView2、无消息泵的原生窗（就绪看门狗此时已失效）。
				st.close()
				panic(v)
			}
		}()
		st.run(spec)
	})
	// 有界等待就绪：正常几百毫秒内 Embed 完成；若 WebView2 环境创建失败，Embed 的内部
	// 消息泵可能拿不到 inited 而无限阻塞（主窗同样依赖 WebView2，实际极少发生），
	// 这里超时后主动关窗并回退 overlay，避免整个截图流程挂死。
	select {
	case <-st.ready:
	case <-time.After(15 * time.Second):
		log.Printf("截图窗口 WebView2 就绪超时，回退 overlay")
		st.close()
		return false
	}
	st.mu.Lock()
	ok := st.hwnd != 0 && st.chromium != nil
	st.mu.Unlock()
	if !ok {
		st.close()
		return false
	}
	return true
}

func (o *nativeCaptureOpener) Show() bool {
	st := o.current()
	if st == nil {
		return false
	}
	return st.post(func() {
		st.mu.Lock()
		hwnd := st.hwnd
		target := st.rect
		c := st.chromium
		st.mu.Unlock()
		// 从屏幕外预热位置移到目标位置。窗口自创建起就是可见状态（见 run），
		// WebView2 已在上面连续产帧；移入屏幕时呈现的是已渲染好的表面，不再经历
		// 「隐藏 → 可见」的首次冷合成（长闲置后首帧可能只有空白表面）。
		if target.W > 0 && target.H > 0 {
			procSetWindowPos.Call(uintptr(hwnd), ^uintptr(0), // HWND_TOPMOST
				uintptr(int32(target.X)), uintptr(int32(target.Y)),
				uintptr(int32(target.W)), uintptr(int32(target.H)),
				swpShowWindow|swpNoactivate)
		}
		procSetForegroundWin.Call(uintptr(hwnd))
		if c != nil {
			if ctl := c.GetController(); ctl != nil {
				// 保证控制器可见：Embed 路径之外再次显式置位，防御 resize/重建时被覆盖。
				_ = ctl.PutIsVisible(true)
				_ = ctl.MoveFocus(edge.COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC)
			}
		}
	})
}

func (o *nativeCaptureOpener) Resize(w, h int, scale float64) bool {
	st := o.current()
	if st == nil {
		return false
	}
	return st.post(func() {
		st.mu.Lock()
		hwnd := st.hwnd
		c := st.chromium
		st.mu.Unlock()
		procSetWindowPos.Call(uintptr(hwnd), 0, 0, 0, uintptr(int32(w)), uintptr(int32(h)), swpNoMove|swpNoZOrder|swpNoactivate)
		resizeCaptureViewport(c, w, h, scale)
	})
}

func (o *nativeCaptureOpener) Rect() (editorRect, bool) {
	st := o.current()
	if st == nil {
		return editorRect{}, false
	}
	st.mu.Lock()
	hwnd := st.hwnd
	destroyed := st.destroyed
	st.mu.Unlock()
	if hwnd == 0 || destroyed {
		return editorRect{}, false
	}
	var r winRect
	if ret, _, _ := procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&r))); ret == 0 {
		return editorRect{}, false
	}
	return editorRect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}, true
}

func (o *nativeCaptureOpener) Close() {
	o.mu.Lock()
	st := o.stage
	o.stage = nil
	o.mu.Unlock()
	if st != nil {
		st.close()
	}
}

func (o *nativeCaptureOpener) Dispatch(name string, payload any) bool {
	st := o.current()
	if st == nil {
		return false
	}
	return st.dispatch(name, payload)
}

// run 是窗口线程入口：创建窗口 → 内嵌 WebView2（阻塞自泵到就绪）→ 进入消息循环。
func (s *captureStage) run(spec captureStageSpec) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(s.done)

	s.tid = windows.GetCurrentThreadId()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		log.Printf("截图窗口 CoInitializeEx: %v", err)
	}

	target := spec.Rect
	// 预热位置：整窗停在虚拟屏左侧之外。窗口从创建起就保持可见（不激活），
	// 让 WebView2 在「可见窗口」上完成加载/解码/合成；ready 后再由 Show 移入目标位置。
	virt := virtualScreenRect()
	off := offscreenStageRect(target, virt)
	hwnd := createCaptureStageWindow(off)
	if hwnd == 0 {
		log.Printf("截图窗口 CreateWindowExW 失败")
		close(s.ready)
		return
	}
	s.mu.Lock()
	s.hwnd = hwnd
	s.rect = target
	s.mu.Unlock()
	gCaptureStage.Store(s)
	log.Printf("截图窗口预热：目标=%+v 屏外=%+v", target, off)
	procShowWindow.Call(uintptr(hwnd), swShowNoActivate)
	// 防御：个别窗口管理器/远程会话会把越界坐标夹回虚拟屏内。一旦预热窗可能落到
	// 屏内，立即隐藏，回退到「ready 再移入显示」的旧行为，绝不让用户看到空窗。
	var wr winRect
	procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&wr)))
	if virt.W > 0 && int(wr.Right) > virt.X && int(wr.Left) < virt.X+virt.W {
		procShowWindow.Call(uintptr(hwnd), swHide)
		log.Printf("截图窗口预热位置被系统夹回屏内，改为隐藏待就绪: rect=%+v", wr)
	}

	c := edge.NewChromium()
	// 独立 user-data 目录：与主窗 WebView2 隔离，避免环境争用。
	c.DataPath = captureStageDataPath()
	c.SetErrorCallback(func(err error) { log.Printf("截图窗口 WebView2 错误: %v", err) })
	c.WebResourceRequestedCallback = func(req *edge.ICoreWebView2WebResourceRequest, args *edge.ICoreWebView2WebResourceRequestedEventArgs) {
		s.serveResource(spec.Assets, req, args)
	}
	c.MessageCallback = func(message string, _ *edge.ICoreWebView2, _ *edge.ICoreWebView2WebMessageReceivedEventArgs) {
		s.onMessage(message)
	}
	c.NavigationCompletedCallback = func(_ *edge.ICoreWebView2, _ *edge.ICoreWebView2NavigationCompletedEventArgs) {
		log.Printf("截图窗口页面加载完成")
	}
	c.ProcessFailedCallback = func(_ *edge.ICoreWebView2, args *edge.ICoreWebView2ProcessFailedEventArgs) {
		kind := -1
		if args != nil {
			if k, err := args.GetProcessFailedKind(); err == nil {
				kind = int(k)
			}
		}
		log.Printf("截图窗口进程失败 kind=%d（渲染进程崩溃）", kind)
	}

	// Embed 阻塞自跑消息泵直到 WebView2 就绪（末尾会自动 Init window.external）。
	// 本窗口的 WndProc 在此期间接收并处理 WM_*（含我们的作业消息）。
	c.Embed(uintptr(hwnd))
	log.Printf("截图窗口 WebView2 就绪")

	// 诊断探针：在文档创建最早阶段捕获页面 console / 未捕获异常并回送 Go 日志。
	// 隐藏窗的失败（脚本报错、样式/资源断裂导致页面不渲染）否则无从观测——前端若不
	// 挂载就不会发起 CaptureEditorReady，窗口永远不显示。此探针为低噪常驻项。
	c.Init(captureDiagScript)

	c.AddWebResourceRequestedFilter("*", edge.COREWEBVIEW2_WEB_RESOURCE_CONTEXT_ALL)
	// 关键：go-webview2 的 Embed() 不会自动 PutIsVisible(true)（Wails 主窗由 runtime
	// WindowShow 路径负责置可见），若只调 ShowWindow(SW_SHOW) 而不置控制器可见，
	// Chrome_WidgetWin_0/1 与 Chrome_RenderWidgetHostHWND 全部 vis=0，窗口显示为纯黑。
	// 在 Embed 返回后立刻同线程置可见 + 设置一次 bounds。
	if ctl := c.GetController(); ctl != nil {
		_ = ctl.PutIsVisible(true)
		// 预热期窗口在屏幕外，用户看不见；把 WebView 默认背景设为浮层同款深色，
		// 万一移入瞬间还有一帧未上屏，也不会出现刺眼的白色块。
		c.SetBackgroundColour(0x10, 0x13, 0x18, 255)
	}
	resizeCaptureViewport(c, spec.Rect.W, spec.Rect.H, spec.Scale)
	c.Navigate(captureStageURL)

	s.mu.Lock()
	s.chromium = c
	s.mu.Unlock()
	close(s.ready)

	var m msgStruct
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	s.mu.Lock()
	s.destroyed = true
	s.mu.Unlock()
	gCaptureStage.Store(nil)
	log.Printf("截图窗口消息循环退出")
}

// post 把一个作业投递到窗口线程执行（跨线程安全，避免 Go 指针经 PostMessage 传递）。
func (s *captureStage) post(fn func()) bool {
	s.mu.Lock()
	hwnd, tid, destroyed := s.hwnd, s.tid, s.destroyed
	s.mu.Unlock()
	if hwnd == 0 || destroyed {
		return false
	}
	s.jobsMu.Lock()
	s.jobs = append(s.jobs, fn)
	s.jobsMu.Unlock()
	if ret, _, _ := user32PostMessageW.Call(uintptr(hwnd), wmCaptureRunJobs, 0, 0); ret == 0 {
		return false
	}
	procPostThreadMessageW.Call(uintptr(tid), wmNull, 0, 0)
	return true
}

func (s *captureStage) runJobs() {
	for {
		s.jobsMu.Lock()
		if len(s.jobs) == 0 {
			s.jobsMu.Unlock()
			return
		}
		fn := s.jobs[0]
		s.jobs = s.jobs[1:]
		s.jobsMu.Unlock()
		fn()
	}
}

// close 请求窗口线程销毁窗口并退出消息循环，有界等待（避免挂死调用方）。
func (s *captureStage) close() {
	s.mu.Lock()
	hwnd, tid := s.hwnd, s.tid
	s.mu.Unlock()
	if hwnd != 0 {
		if ret, _, _ := user32PostMessageW.Call(uintptr(hwnd), wmClose, 0, 0); ret == 0 && tid != 0 {
			procPostThreadMessageW.Call(uintptr(tid), wmClose, 0, 0)
		}
	}
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		log.Printf("截图窗口关闭超时（消息循环未退出）")
	}
}

// evalAsync 在窗口线程执行一段 JS。
func (s *captureStage) evalAsync(script string) bool {
	return s.post(func() {
		s.mu.Lock()
		c := s.chromium
		s.mu.Unlock()
		if c != nil {
			c.Eval(script)
		}
	})
}

// dispatch 把事件派发到前端 window.__captureDispatch(name, payload)。
func (s *captureStage) dispatch(name string, payload any) bool {
	pj, err := json.Marshal(payload)
	if err != nil {
		pj = []byte("null")
	}
	nj, _ := json.Marshal(name)
	script := "window.__captureDispatch&&window.__captureDispatch(" + string(nj) + "," + string(pj) + ")"
	return s.evalAsync(script)
}

// onMessage 处理前端 IPC（在窗口线程回调中执行）。带 id 的方法在独立 goroutine 执行并回送
// 结果（避免大图 base64 解码等阻塞窗口消息泵）；无 id 的（CaptureStartDrag）就地处理。
func (s *captureStage) onMessage(message string) {
	var env rpcEnvelope
	if err := json.Unmarshal([]byte(message), &env); err != nil {
		log.Printf("截图窗口 IPC 解析失败: %v 原文=%q", err, truncateForLog(message, 200))
		return
	}
	if env.Type == "diag" {
		var d struct{ Level, Msg string }
		_ = json.Unmarshal([]byte(message), &d)
		log.Printf("截图窗页面诊断[%s]: %s", d.Level, d.Msg)
		return
	}
	if env.Type != "invoke" {
		return
	}
	log.Printf("截图窗口 IPC: %s id=%d", env.Method, env.ID)
	if env.ID == 0 {
		s.handleNoResult(env.Method, env.Args)
		return
	}
	goSafe("capture-rpc", func() {
		// callSafe：captureRPC 是「截图完成」区间的主体（解码/落盘/剪贴板/emit），
		// panic 不能带走进程，也必须回包让前端退出等待态。
		value, err := callSafe("capture-rpc", func() (any, error) {
			return s.app.captureRPC(env.Method, env.Args)
		})
		s.complete(env.ID, value, err)
	})
}

// truncateForLog 截断过长字符串，避免把大 base64 灌进日志。
func truncateForLog(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (s *captureStage) complete(id int, value any, err error) {
	var payload any
	ok := err == nil
	if err != nil {
		payload = err.Error()
	} else {
		payload = value
	}
	b, _ := json.Marshal([]any{id, ok, payload})
	s.evalAsync("window.__captureResult&&window.__captureResult.apply(null," + string(b) + ")")
}

// handleNoResult 处理无返回值的即时动作（目前仅 CaptureStartDrag）。
func (s *captureStage) handleNoResult(method string, _ []json.RawMessage) {
	if method != "CaptureStartDrag" {
		return
	}
	s.post(func() {
		s.mu.Lock()
		hwnd := s.hwnd
		s.mu.Unlock()
		// 无框窗拖动：释放鼠标捕获并交给系统拖动标题栏（HTCAPTION）。
		procReleaseCapture.Call()
		procSendMessageW.Call(uintptr(hwnd), wmNCLButtonDown, uintptr(htCaption), 0)
	})
}

// serveResource 从嵌入 FS 读取前端资源并作为 WebResourceResponse 返回（内存供资源）。
func (s *captureStage) serveResource(assets fs.FS, req *edge.ICoreWebView2WebResourceRequest, args *edge.ICoreWebView2WebResourceRequestedEventArgs) {
	s.mu.Lock()
	c := s.chromium
	s.mu.Unlock()
	if c == nil || c.Environment() == nil {
		return
	}
	env := c.Environment()
	uri, err := req.GetUri()
	if err != nil {
		return
	}
	u, err := url.Parse(uri)
	if err != nil {
		return
	}
	rel := strings.TrimPrefix(path.Clean("/"+u.Path), "/")
	if rel == "" || rel == "." {
		rel = "index.html"
	}

	var data []byte
	status := 200
	if rel == captureSnapshotResource {
		// 截图浮层的全屏快照：按 seq 从 pending 直接返回 PNG 字节（不经 JSON-RPC
		// base64，避免大图过 ExecuteScript）。seq 失配/已收尾时 404。
		seq, _ := strconv.ParseUint(u.Query().Get("seq"), 10, 64)
		data = s.app.pendingOverlayPNG(seq)
		if data == nil {
			data = []byte("not found")
			status = 404
		}
	} else {
		var ferr error
		data, ferr = fs.ReadFile(assets, rel)
		if ferr != nil {
			log.Printf("截图窗口资源 404: %q (path=%q)", rel, u.Path)
			data = []byte("not found")
			status = 404
		}
	}
	// 按 Wails assetserver 的已验证写法：先用「空内容占位响应」PutResponse，再取 Deferral
	// 延迟完成，最后 PutStatusCode / 设 Content-Type / PutByteContent 填真内容。
	// 关键教训：直接给 CreateWebResourceResponse 传内容、且用 defer Release 在回调内提前
	// 释放，本 WebView2 运行时下拿不到 body（index.html 被解析成空 <html><head></head>
	// <body></body></html>）→ 前端 bundle 永不加载 → 无 RPC → 原生窗永远不显示
	//（表现为「Alt+X 截图无预览、无剪贴板，Alt+V 报 busy」）。必须走 deferral 两段式。
	resp, rerr := env.CreateWebResourceResponse(nil, 503, "Service Unavailable", "")
	if rerr != nil {
		log.Printf("截图窗口构造资源响应失败 (%s): %v", rel, rerr)
		return
	}
	if err := args.PutResponse(resp); err != nil {
		log.Printf("截图窗口 PutResponse 失败 (%s): %v", rel, err)
		resp.Release()
		return
	}
	def, derr := args.GetDeferral()
	if derr != nil {
		log.Printf("截图窗口 GetDeferral 失败 (%s): %v", rel, derr)
		resp.Release()
		return
	}
	// 先填内容与状态、再 Complete（defer 顺序：Release → Complete 会在 Complete 前释放，
	// 必须手动按序完成）。
	// Content-Type 头必须显式设置（占位响应未带 MIME）。html/js/css 的 MIME 决定
	// <script type="module"> 能否执行——错类型会让浏览器拒绝运行脚本。
	if hdrs, herr := resp.GetHeaders(); herr == nil {
		if ct := contentTypeForRel(rel); ct != "" {
			if err := hdrs.AppendHeader("Content-Type", ct); err != nil {
				log.Printf("截图窗口设置 Content-Type 失败 (%s): %v", rel, err)
			}
		}
		hdrs.Release()
	} else {
		log.Printf("截图窗口取响应头失败 (%s): %v", rel, herr)
	}
	if err := resp.PutStatusCode(status); err != nil {
		log.Printf("截图窗口 PutStatusCode 失败 (%s): %v", rel, err)
	}
	if err := resp.PutByteContent(data); err != nil {
		log.Printf("截图窗口 PutByteContent 失败 (%s): %v", rel, err)
	}
	_ = def.Complete()
	_ = def.Release()
	_ = resp.Release()
}

// contentTypeForRel 返回资源文件的 Content-Type（按扩展名，html/js/css 必须正确）。
func contentTypeForRel(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".ico":
		return "image/x-icon"
	}
	return ""
}

// resizeCaptureViewport 按物理像素设置 WebView2 视口与光栅化比例（在窗口线程调用）。
// WS_POPUP 无边框，客户区即 w×h；PutBounds 用 raw pixels，CSS 宽 = w/scale。
func resizeCaptureViewport(c *edge.Chromium, w, h int, scale float64) {
	if c == nil {
		return
	}
	ctl := c.GetController()
	if ctl == nil {
		return
	}
	if scale > 0 {
		if c3 := ctl.GetICoreWebView2Controller3(); c3 != nil {
			_ = c3.PutRasterizationScale(scale)
		}
	}
	_ = ctl.PutBounds(edge.Rect{Left: 0, Top: 0, Right: int32(w), Bottom: int32(h)})
}

// virtualScreenRect 返回所有显示器并集（物理像素，含负坐标多屏）。
func virtualScreenRect() editorRect {
	x, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	y, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	w, _, _ := procGetSystemMetrics.Call(smCxVirtualScreen)
	h, _, _ := procGetSystemMetrics.Call(smCyVirtualScreen)
	return editorRect{X: int(int32(x)), Y: int(int32(y)), W: int(int32(w)), H: int(int32(h))}
}

// createCaptureStageWindow 创建隐藏的置顶无框窗口（WS_POPUP，无 WS_VISIBLE）。
func createCaptureStageWindow(r editorRect) windows.HWND {
	className, _ := windows.UTF16PtrFromString(captureStageClassName)
	cursor, _, _ := procLoadCursorW.Call(0, uintptr(idcArrow))

	var wc wndClassExW
	wc.size = uint32(unsafe.Sizeof(wc))
	wc.wndProc = syscall.NewCallback(captureStageWndProc)
	wc.cursor = windows.Handle(cursor)
	wc.className = className
	// 类已注册时再次 RegisterClassExW 失败，忽略即可（同一进程重复开窗）。
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolwindow), // 置顶 + 不进任务栏/Alt-Tab
		uintptr(unsafe.Pointer(className)),
		0,
		uintptr(wsPopup), // 纯无框、初始隐藏（无 WS_VISIBLE）
		uintptr(int32(r.X)), uintptr(int32(r.Y)),
		uintptr(int32(r.W)), uintptr(int32(r.H)),
		0, 0, 0, 0,
	)
	if hwnd == 0 {
		return 0
	}
	return windows.HWND(hwnd)
}

func captureStageWndProc(hwnd windows.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmCaptureRunJobs:
		if st := gCaptureStage.Load(); st != nil {
			st.runJobs()
		}
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return r
}

// captureStageDataPath 返回独立 WebView2 user-data 目录（与主窗隔离）。
func captureStageDataPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	p := filepath.Join(base, "kshell", "webview2-capture")
	_ = os.MkdirAll(p, 0o755)
	return p
}

// ---- 位置记忆落盘（原 capture_editor_window_windows.go 迁入）----

var editorPlacementsMu sync.Mutex

const (
	editorStateFile = "capture_editor_window.json"
)

// editorPlacementsPath 返回位置记忆落盘路径（~/.kshell/state/capture_editor_window.json）。
func editorPlacementsPath() string {
	layout, err := config.Paths()
	if err != nil || layout.State == "" {
		return ""
	}
	return filepath.Join(layout.State, editorStateFile)
}

type editorPlacementFile struct {
	Placements map[string]imgPoint `json:"placements"`
}

func loadEditorPlacements() map[string]imgPoint {
	p := editorPlacementsPath()
	if p == "" {
		return nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var f editorPlacementFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil
	}
	return f.Placements
}

func saveEditorPlacements(m map[string]imgPoint) error {
	p := editorPlacementsPath()
	if p == "" {
		return errors.New("err.capture.editor_no_state_dir")
	}
	editorPlacementsMu.Lock()
	defer editorPlacementsMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(editorPlacementFile{Placements: m}, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
