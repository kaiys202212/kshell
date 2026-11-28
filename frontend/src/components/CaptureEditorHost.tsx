// CaptureEditorHost：订阅 capture:edit，拉取待编辑截图并挂载全屏编辑器。
// 放在 App 根节点，保证热键/托盘/AgentHub 任一路径触发的截图都能弹出编辑页。
import { useCallback, useEffect, useState } from 'react';
import {
  cancelScreenshotEdit,
  commitScreenshotEdit,
  getScreenshotEdit,
  onCaptureEdit,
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
      width={view.Width}
      height={view.Height}
      image={image}
      onCancel={() => {
        void cancelScreenshotEdit(view.Seq).catch((e: unknown) => notify(backendError(e), 'error'));
        close();
      }}
      onCommit={async (pngBase64) => {
        // 抛错时组件保持打开可重试；成功由后端推 capture:done 生成附件 chip。
        await commitScreenshotEdit(view.Seq, pngBase64);
        close();
      }}
    />
  );
}
