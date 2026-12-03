// CapturePreviewHost：订阅 capture:gifpreview，拉取待选 GIF 并挂载预览浮窗。
// 与 CaptureOverlayHost 并列放在 App 根节点，任何入口（热键/托盘/AgentHub）录完
// 都经此弹出预览，让用户选择「添加到输入框 / 仅复制 / 关闭」。
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  captureEditorReady,
  closeGifPreview,
  commitGifPreview,
  getCaptureSnapshot,
  getGifPreview,
  onCaptureGifPreview,
  resizeCaptureEditorWindow,
  type CaptureResult,
} from '../lib/api';
import { backendError } from '../lib/errors';
import { useAppStore } from '../state/store';
import GifPreview from './GifPreview';
import type { CaptureDeliver } from '../lib/captureOverlay';

interface PreviewState {
  res: CaptureResult;
  src: string | null;
}

// 预览失效（被新录制覆盖/已提交/已关闭）：浮窗无需再留。
function isExpired(e: unknown): boolean {
  const raw = e instanceof Error ? e.message : typeof e === 'string' ? e : '';
  return raw.includes('err.capture.preview_expired');
}

// preloadGif 预解码 GIF（data URL）：预览挂载时已有首帧可画，避免先亮出一帧空舞台。
// 解码失败不阻塞预览（后端兜底定时器仍会显示窗口）。
async function preloadGif(src: string): Promise<void> {
  if (typeof Image === 'undefined') return;
  const img = new Image();
  img.src = src;
  if (typeof img.decode === 'function') {
    await img.decode().catch(() => {});
  }
}

export default function CapturePreviewHost() {
  const notify = useAppStore((s) => s.notify);
  const [preview, setPreview] = useState<PreviewState | null>(null);
  const [committing, setCommitting] = useState(false);

  const load = useCallback(
    async (res: CaptureResult) => {
      try {
        const bytes = await getGifPreview();
        if (!bytes) {
          setPreview({ res, src: null });
          return;
        }
        const src = `data:${bytes.Mime};base64,${bytes.Base64}`;
        await preloadGif(src);
        setPreview({ res, src });
      } catch (e) {
        notify(backendError(e), 'error');
        // 拉不到数据时后端仍在 gifpreview，关掉避免卡住后续录制。
        void closeGifPreview().catch(() => {});
        setPreview(null);
      }
    },
    [notify],
  );

  useEffect(() => {
    if (typeof onCaptureGifPreview !== 'function') return undefined;
    return onCaptureGifPreview((res) => {
      if (!res || !res.Path) return;
      void load(res);
    });
  }, [load]);

  // 原生独立窗口每次新建，capture:gifpreview 可能在本监听注册前就已派发（丢失）：
  // 挂载后主动拉一次当前态补发。主窗 overlay 路径下该值通常为空，等价无操作。
  useEffect(() => {
    let cancelled = false;
    void getCaptureSnapshot()
      .then((snap) => {
        if (cancelled || !snap || !snap.gifPreview || !snap.gifPreview.Path) return;
        void load(snap.gifPreview);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [load]);

  // 预览已挂载后再让后端显示浮窗：进入预览时主窗保持隐藏，等到这一刻才显示，
  // 用户不会看到主窗在最大化几何上「闪一下变小」。
  useEffect(() => {
    if (!preview) return undefined;
    void captureEditorReady();
    return undefined;
  }, [preview]);

  // 用 ref 记住正在提交的预览，避免重复点击。
  const busyRef = useRef(false);

  const doClose = useCallback(() => {
    if (busyRef.current) return;
    setPreview(null);
    void closeGifPreview().catch((e: unknown) => {
      if (!isExpired(e)) notify(backendError(e), 'error');
    });
  }, [notify]);

  const doCommit = useCallback(
    async (deliver: CaptureDeliver) => {
      if (busyRef.current) return;
      busyRef.current = true;
      setCommitting(true);
      try {
        await commitGifPreview(deliver);
        setPreview(null);
      } catch (e) {
        if (isExpired(e)) {
          notify(backendError(e), 'error');
          setPreview(null);
        } else {
          notify(backendError(e), 'error');
        }
      } finally {
        busyRef.current = false;
        setCommitting(false);
      }
    },
    [notify],
  );

  if (!preview) return null;
  const { res, src } = preview;

  return (
    <GifPreview
      width={res.Width}
      height={res.Height}
      src={src}
      committing={committing}
      onClose={doClose}
      onCommit={doCommit}
      onResize={(w, h) => {
        void resizeCaptureEditorWindow(w, h).catch(() => {});
      }}
    />
  );
}
