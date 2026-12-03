// CaptureOverlayHost：订阅 capture:overlay，拉取快照元数据与图片并挂载整屏浮层。
// 放在 App 根节点（主窗）与 CaptureStage（原生窗）各一份：事件只派发到当前
// 承载方（见 app.go Emit 的单一目标路由），因此同一时刻只有一处会挂载。
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  cancelScreenshotOverlay,
  captureEditorReady,
  commitScreenshotOverlay,
  getCaptureSnapshot,
  getScreenshotOverlay,
  onCaptureOverlay,
} from '../lib/api';
import { backendError } from '../lib/errors';
import type { CaptureDeliver } from '../lib/captureOverlay';
import { useAppStore } from '../state/store';
import CaptureOverlay from './CaptureOverlay';

interface OverlayState {
  seq: number;
  width: number;
  height: number;
  image: CanvasImageSource;
}

// 快照已过期（被新截图覆盖/已取消/已提交）：浮层无法再提交，只能收起。
function isExpired(e: unknown): boolean {
  const raw = e instanceof Error ? e.message : typeof e === 'string' ? e : '';
  return raw.includes('err.capture.edit_expired');
}

// decodeSnapshot 走资源地址取 PNG（全屏快照数十 MB，不走 IPC base64）。
async function decodeSnapshot(url: string): Promise<CanvasImageSource> {
  if (typeof fetch !== 'function') throw new Error('err.capture.edit_invalid_image');
  const res = await fetch(url, { cache: 'no-store' });
  if (!res.ok) throw new Error('err.capture.edit_invalid_image');
  const blob = await res.blob();
  if (typeof createImageBitmap === 'function') {
    return await createImageBitmap(blob);
  }
  throw new Error('err.capture.edit_invalid_image');
}

export default function CaptureOverlayHost() {
  const notify = useAppStore((s) => s.notify);
  const [state, setState] = useState<OverlayState | null>(null);
  // 最新 seq 的请求序号：连续截图时丢弃迟到的旧快照，避免把旧图挂到新会话上。
  const loadSeqRef = useRef(0);

  const load = useCallback(
    async (seq: number) => {
      const req = ++loadSeqRef.current;
      try {
        const view = await getScreenshotOverlay(seq);
        const image = await decodeSnapshot(view.URL);
        if (req !== loadSeqRef.current) {
          (image as ImageBitmap).close?.();
          return;
        }
        setState((prev) => {
          (prev?.image as ImageBitmap | undefined)?.close?.();
          return { seq: view.Seq, width: view.Width, height: view.Height, image };
        });
      } catch (e) {
        if (req !== loadSeqRef.current) return;
        notify(backendError(e), 'error');
        // 取不到图时后端仍停在 overlay，不取消会让后续截图全部 busy。
        void cancelScreenshotOverlay(seq).catch(() => {});
      }
    },
    [notify],
  );

  useEffect(() => {
    if (typeof onCaptureOverlay !== 'function') return undefined;
    return onCaptureOverlay((p) => {
      if (p && typeof p.Seq === 'number') void load(p.Seq);
    });
  }, [load]);

  // 原生窗每次新建，capture:overlay 可能在本监听注册前已派发（丢失）：挂载后补拉一次。
  useEffect(() => {
    let cancelled = false;
    void getCaptureSnapshot()
      .then((snap) => {
        if (cancelled || !snap) return;
        if (snap.state === 'overlay' && snap.overlaySeq > 0) void load(snap.overlaySeq);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [load]);

  // 快照解码完成、浮层挂载后再通知后端显示窗口：进入时后端保持隐藏，
  // 用户不会看到空窗/旧画面。
  useEffect(() => {
    if (!state) return undefined;
    void captureEditorReady();
    return undefined;
  }, [state]);

  const close = useCallback(() => {
    setState((prev) => {
      (prev?.image as ImageBitmap | undefined)?.close?.();
      return null;
    });
  }, []);

  if (!state) return null;

  return (
    <CaptureOverlay
      key={state.seq}
      width={state.width}
      height={state.height}
      image={state.image}
      onCancel={() => {
        void cancelScreenshotOverlay(state.seq).catch((e: unknown) => notify(backendError(e), 'error'));
        close();
      }}
      onCommit={async (pngBase64: string, deliver: CaptureDeliver) => {
        try {
          await commitScreenshotOverlay(state.seq, pngBase64, deliver);
          close();
        } catch (e) {
          if (isExpired(e)) {
            notify(backendError(e), 'error');
            close();
            return;
          }
          throw e;
        }
      }}
    />
  );
}
