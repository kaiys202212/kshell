// captureBridge：截图/预览「原生独立窗口」用的极简 IPC 桥。
//
// 背景：截图编辑器/GIF 预览不再借用 kshell 主窗，而是由一个原生 Win32 窗口内嵌
// 独立 WebView2 承载（见 docs/plans/2026-12-02-capture-native-window-design.md）。
// 该 WebView2 与 Wails 主窗不共享运行时，因此没有 window.runtime / window.go，
// 由本模块在启动早期装一个「同构 shim」：
//
//   - window.go.desktop.App[method](...args) → JSON 经 chrome.webview.postMessage 发给 Go
//   - window.runtime.EventsOn(name, cb)       ← Go 经 ExecuteScript 调 window.__captureDispatch 回送
//
// 复用层的 lib/api.ts 与 wailsjs/runtime 都只依赖上面两个全局对象，故 CaptureOverlay /
// GifPreview / captureEditor 绘图库无需改动即可在此窗口内工作。
//
// 说明：本文件不得依赖 lib/api.ts（否则形成循环），保持零内部依赖，便于单测。

/** 该窗口是否为「截图编辑器」独立入口（main.tsx 据此渲染 CaptureStage 而非 App）。 */
export function isCaptureEditorRoute(): boolean {
  if (typeof window === 'undefined') return false;
  try {
    const params = new URLSearchParams(window.location.search);
    return params.get('mode') === 'capture-editor';
  } catch {
    return false;
  }
}

// ---- IPC 原语 ----

interface CaptureHost {
  postMessage(message: unknown): void;
}

// resolveCaptureHost 取当前窗口的 WebView2 宿主（window.chrome.webview）。纯浏览器
// 调试时不存在，返回 null。
export function resolveCaptureHost(): CaptureHost | null {
  if (typeof window === 'undefined') return null;
  const wv = (window as unknown as { chrome?: { webview?: CaptureHost } }).chrome?.webview;
  return wv && typeof wv.postMessage === 'function' ? wv : null;
}

/** 发送一条 RPC 请求包（Go 端按 Envelope 解析）。 */
export function postRpc(method: string, args: unknown[]): void {
  const host = resolveCaptureHost();
  if (!host) return;
  // 必须发字符串：Go 侧 edge.MessageCallback 用 TryGetWebMessageAsString 取值，
  // 传对象会被 WebView2 拒绝（HRESULT 失败 → 空串），RPC 全挂。
  host.postMessage(JSON.stringify({ type: 'invoke', method, args }));
}

// ---- 事件分发（Go → 前端） ----

type EventCallback = (...data: unknown[]) => void;

// eventHandlers 以事件名为键保存回调集合；Go 侧 ExecuteScript 调
// window.__captureDispatch(name, payload) 时广播给订阅者。
const eventHandlers = new Map<string, Set<EventCallback>>();

/** 供 Go 端 ExecuteScript 调用的全局分发入口（安装 shim 后生效）。 */
export function captureDispatch(eventName: string, payload: unknown): void {
  const set = eventHandlers.get(eventName);
  if (!set) return;
  for (const cb of Array.from(set)) {
    try {
      cb(payload);
    } catch (e) {
      // 单个订阅者抛错不应影响其它订阅者（与 Wails EventsOn 语义一致）。
      console.warn('[captureBridge] event handler error', eventName, e);
    }
  }
}

function addHandler(eventName: string, cb: EventCallback): () => void {
  let set = eventHandlers.get(eventName);
  if (!set) {
    set = new Set();
    eventHandlers.set(eventName, set);
  }
  set.add(cb);
  return () => {
    const cur = eventHandlers.get(eventName);
    if (cur) {
      cur.delete(cb);
      if (cur.size === 0) eventHandlers.delete(eventName);
    }
  };
}

// ---- shim 安装 ----

type GoMethod = (...args: unknown[]) => Promise<unknown>;

// invoke 把一次方法调用转成 RPC；返回值由 CaptureStage 轮询结果表补全（见下方
// resultResolvers）。Go 端处理完经 __captureResult(id, ok, value|error) 回填。
let rpcId = 0;
const resultResolvers = new Map<number, { resolve: (v: unknown) => void; reject: (e: Error) => void }>();

export function captureResult(id: number, ok: boolean, value: unknown): void {
  const entry = resultResolvers.get(id);
  if (!entry) return;
  resultResolvers.delete(id);
  if (ok) entry.resolve(value);
  else entry.reject(new Error(typeof value === 'string' ? value : String(value)));
}

function makeInvoker(method: string): GoMethod {
  return (...args: unknown[]) => {
    const host = resolveCaptureHost();
    if (!host) return Promise.reject(new Error('err.backend.binding_missing'));
    const id = ++rpcId;
    return new Promise<unknown>((resolve, reject) => {
      resultResolvers.set(id, { resolve, reject });
      // 同 postRpc：必须发字符串（Go 侧 TryGetWebMessageAsString）。
      host.postMessage(JSON.stringify({ type: 'invoke', id, method, args }));
    });
  };
}

// 仅暴露截图/预览链路实际用到的方法；其它方法调用会因 undefined 而抛错，
// 但本入口不会触达（CaptureStage 只挂 Capture* 组件）。
const BRIDGE_METHODS = [
  'GetLanguage',
  'GetCaptureSnapshot',
  'GetScreenshotOverlay',
  'CommitScreenshotOverlay',
  'CancelScreenshotOverlay',
  'ResizeCaptureEditorWindow',
  'CaptureEditorReady',
  'GetGifPreview',
  'CommitGifPreview',
  'CloseGifPreview',
  'CaptureStartDrag',
] as const;

let installed = false;

/**
 * installCaptureBridge 在当前无 Wails 运行时的窗口里安装 shim。
 * 若已存在真实 Wails 桥（window.runtime 是函数对象且 window.go 存在），不覆盖。
 */
export function installCaptureBridge(): void {
  if (installed || typeof window === 'undefined') return;
  installed = true;

  const w = window as unknown as {
    runtime?: Record<string, unknown>;
    go?: { desktop?: { App?: Record<string, GoMethod> } };
    __captureDispatch?: (name: string, payload: unknown) => void;
    __captureResult?: (id: number, ok: boolean, value: unknown) => void;
  };

  // 事件/结果回送入口（Go ExecuteScript 调）。
  w.__captureDispatch = captureDispatch;
  w.__captureResult = captureResult;

  // window.runtime：wailsjs/runtime/runtime.js 会把同名函数转发到 window.runtime.*，
  // 这里只实现复用层用到的事件订阅（EventsOnMultiple/EventsOn/EventsOff/EventsEmit）。
  if (!w.runtime) {
    // wailsjs/runtime 的 EventsOn → EventsOnMultiple(eventName, cb, -1)；
    // EventsOnce → EventsOnMultiple(eventName, cb, 1)。maxCallbacks>0 时达到次数后自动退订。
    const eventsOnMultiple = (eventName: string, cb: EventCallback, maxCallbacks = -1) => {
      if (maxCallbacks <= 0) return addHandler(eventName, cb);
      let left = maxCallbacks;
      let off: () => void = () => undefined;
      off = addHandler(eventName, (...data: unknown[]) => {
        cb(...data);
        left -= 1;
        if (left <= 0) off();
      });
      return off;
    };
    w.runtime = {
      EventsOnMultiple: eventsOnMultiple,
      EventsOn: (eventName: string, cb: EventCallback) => eventsOnMultiple(eventName, cb, -1),
      EventsOnce: (eventName: string, cb: EventCallback) => eventsOnMultiple(eventName, cb, 1),
      EventsOff: (eventName: string, ...more: string[]) => {
        for (const name of [eventName, ...more]) eventHandlers.delete(name);
      },
      EventsOffAll: () => eventHandlers.clear(),
      EventsEmit: () => undefined,
      // 复用层可能被动调用但不影响编辑器的日志类：空实现。
      LogPrint: () => undefined,
      LogTrace: () => undefined,
      LogDebug: () => undefined,
      LogInfo: () => undefined,
      LogWarning: () => undefined,
      LogError: () => undefined,
      LogFatal: () => undefined,
    };
  }

  // window.go.desktop.App：lib/api.ts 通过 window.go.desktop.App[method] 调用。
  if (!w.go) {
    const App: Record<string, GoMethod> = {};
    for (const m of BRIDGE_METHODS) App[m] = makeInvoker(m);
    w.go = { desktop: { App } };
  }
}
