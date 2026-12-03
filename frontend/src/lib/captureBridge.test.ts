import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// 用动态 import 拿到「干净」的模块实例：模块内有 installed 单例与全局 Map，
// 每个用例需重置，避免相互污染。
async function freshModule() {
  vi.resetModules();
  return await import('./captureBridge');
}

type Posted = { type: string; id?: number; method?: string; args?: unknown[] };

// Go 侧 edge.MessageCallback 用 TryGetWebMessageAsString 取值，前端必须发 JSON 字符串；
// 这里还原成对象便于断言。
function installFakeWebview(): { posted: Posted[] } {
  const posted: Posted[] = [];
  (window as unknown as { chrome?: { webview?: { postMessage: (m: unknown) => void } } }).chrome = {
    webview: {
      postMessage: (m: unknown) => {
        if (typeof m !== 'string') throw new Error('captureBridge 必须发送 JSON 字符串消息');
        posted.push(JSON.parse(m) as Posted);
      },
    },
  };
  return { posted };
}

describe('captureBridge', () => {
  beforeEach(() => {
    delete (window as unknown as { chrome?: unknown }).chrome;
    delete (window as unknown as { runtime?: unknown }).runtime;
    delete (window as unknown as { go?: unknown }).go;
    window.history.replaceState({}, '', '/');
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('isCaptureEditorRoute 识别 ?mode=capture-editor', async () => {
    const { isCaptureEditorRoute } = await freshModule();
    expect(isCaptureEditorRoute()).toBe(false);
    window.history.replaceState({}, '', '/?mode=capture-editor');
    expect(isCaptureEditorRoute()).toBe(true);
  });

  it('installCaptureBridge 暴露 window.runtime 与 window.go.desktop.App', async () => {
    installFakeWebview();
    const { installCaptureBridge } = await freshModule();
    installCaptureBridge();
    const w = window as unknown as { runtime?: Record<string, unknown>; go?: { desktop?: { App?: Record<string, unknown> } } };
    expect(typeof w.runtime?.EventsOn).toBe('function');
    expect(typeof w.go?.desktop?.App?.GetScreenshotOverlay).toBe('function');
    expect(typeof w.go?.desktop?.App?.CaptureStartDrag).toBe('function');
  });

  it('invoke 发送 RPC 并由 captureResult 回填 resolve/reject', async () => {
    const { posted } = installFakeWebview();
    const { installCaptureBridge, captureResult } = await freshModule();
    installCaptureBridge();
    const app = (window as unknown as { go: { desktop: { App: Record<string, (...a: unknown[]) => Promise<unknown>> } } })
      .go.desktop.App;

    const ok = app.GetScreenshotOverlay(7);
    const okMsg = posted.find((m) => m.method === 'GetScreenshotOverlay');
    expect(okMsg?.type).toBe('invoke');
    expect(okMsg?.args).toEqual([7]);
    captureResult(okMsg!.id!, true, { Seq: 7 });
    await expect(ok).resolves.toEqual({ Seq: 7 });

    const bad = app.CommitScreenshotOverlay(1, 'x', 'copy');
    const badMsg = posted.find((m) => m.method === 'CommitScreenshotOverlay');
    captureResult(badMsg!.id!, false, 'err.capture.edit_expired');
    await expect(bad).rejects.toThrow('err.capture.edit_expired');
  });

  it('captureDispatch 把事件回送给 EventsOn 订阅者并能取消订阅', async () => {
    installFakeWebview();
    const { installCaptureBridge, captureDispatch } = await freshModule();
    installCaptureBridge();
    const runtime = (window as unknown as { runtime: { EventsOn: (n: string, cb: (p: unknown) => void) => () => void } }).runtime;

    const seen: unknown[] = [];
    const off = runtime.EventsOn('capture:overlay', (p) => seen.push(p));
    captureDispatch('capture:overlay', { Seq: 3 });
    expect(seen).toEqual([{ Seq: 3 }]);
    off();
    captureDispatch('capture:overlay', { Seq: 4 });
    expect(seen).toEqual([{ Seq: 3 }]);
  });

  it('无 chrome.webview 时 invoke 明确拒绝（不悬挂）', async () => {
    const { installCaptureBridge } = await freshModule();
    installCaptureBridge();
    const app = (window as unknown as { go: { desktop: { App: Record<string, (...a: unknown[]) => Promise<unknown>> } } })
      .go.desktop.App;
    await expect(app.CaptureEditorReady()).rejects.toThrow();
  });
});
