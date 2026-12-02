// CaptureEditorHost：订阅 capture:edit，拉取待编辑截图并挂载全屏编辑器。
// 放在 App 根节点，保证热键/托盘/AgentHub 任一路径触发的截图都能弹出编辑页。
import { useCallback, useEffect, useState } from 'react';
import {
  cancelScreenshotEdit,
  captureEditorReady,
  commitScreenshotEdit,
  getCaptureSnapshot,
  getScreenshotEdit,
  onCaptureEdit,
  resizeCaptureEditorWindow,
  type ScreenshotEditView,
} from '../lib/api';
import { base64ToBytes } from '../lib/base64';
import { backendError } from '../lib/errors';
import { useAppStore } from '../state/store';
import CaptureEditor from './CaptureEditor';

interface EditingState {
  view: ScreenshotEditView;
  image: CanvasImageSource;
}

// decodeImage 优先 createImageBitmap（WebView2 原生支持），失败时提示内容无效。
async function decodeImage(pngBase64: string): Promise<CanvasImageSource> {
  const bytes = base64ToBytes(pngBase64);
  // base64ToBytes 返回独立缓冲区；TS 5.7 的 BlobPart 只接受 ArrayBuffer（非 Shared）。
  const blob = new Blob([bytes.buffer as ArrayBuffer], { type: 'image/png' });
  if (typeof createImageBitmap === 'function') {
    return await createImageBitmap(blob);
  }
  throw new Error('err.capture.edit_invalid_image');
}

// 待编辑结果已被新截图覆盖或已提交：编辑器再留着也无法提交，只能收起。
function isExpired(e: unknown): boolean {
  const raw = e instanceof Error ? e.message : typeof e === 'string' ? e : '';
  return raw.includes('err.capture.edit_expired');
}

export default function CaptureEditorHost() {
  const notify = useAppStore((s) => s.notify);
  const [editing, setEditing] = useState<EditingState | null>(null);

  const load = useCallback(
    async (seq: number) => {
      try {
        const view = await getScreenshotEdit(seq);
        const image = await decodeImage(view.PNG);
        setEditing((prev) => {
          // 连续截图时释放上一张 bitmap，避免大图内存堆积。
          const old = prev?.image as ImageBitmap | undefined;
          old?.close?.();
          return { view, image };
        });
      } catch (e) {
        notify(backendError(e), 'error');
        // 拉图/解码失败时后端仍停在 editing，不取消会让后续截图全部 busy。
        void cancelScreenshotEdit(seq).catch(() => {});
      }
    },
    [notify],
  );

  useEffect(() => {
    if (typeof onCaptureEdit !== 'function') return undefined;
    return onCaptureEdit((p) => {
      if (p && typeof p.Seq === 'number') void load(p.Seq);
    });
  }, [load]);

  // 原生独立窗口每次新建，capture:edit 可能在本监听注册前就已派发（丢失）：
  // 挂载后主动拉一次当前态补发。主窗 overlay 路径下该值通常为空，等价无操作。
  useEffect(() => {
    let cancelled = false;
    void getCaptureSnapshot()
      .then((snap) => {
        if (cancelled || !snap) return;
        if (snap.state === 'editing' && snap.editSeq > 0) void load(snap.editSeq);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [load]);

  // 编辑器已挂载（canvas 在子组件 effect 里画好）后再让后端显示浮窗：
  // 进入浮窗时主窗保持隐藏，等到这一刻才显示，用户不会看到旧界面的中间态。
  useEffect(() => {
    if (!editing) return undefined;
    void captureEditorReady();
    return undefined;
  }, [editing]);

  const close = useCallback(() => {
    setEditing((prev) => {
      const img = prev?.image as ImageBitmap | undefined;
      img?.close?.();
      return null;
    });
  }, []);

  if (!editing) return null;
  const { view, image } = editing;

  return (
    <CaptureEditor
      // 每次截图都是新编辑：seq 变则重置标注栈与画布，避免旧标注落进新图。
      key={view.Seq}
      width={view.Width}
      height={view.Height}
      image={image}
      onCancel={() => {
        void cancelScreenshotEdit(view.Seq).catch((e: unknown) => notify(backendError(e), 'error'));
        close();
      }}
      onCommit={async (pngBase64, deliver) => {
        // 抛错时组件保持打开可重试；成功由后端推 capture:done 生成附件 chip。
        try {
          await commitScreenshotEdit(view.Seq, pngBase64, deliver);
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
      onResize={(w, h) => {
        void resizeCaptureEditorWindow(w, h).catch(() => {});
      }}
    />
  );
}
