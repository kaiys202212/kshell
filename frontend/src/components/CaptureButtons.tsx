// CaptureButtons：AgentHub 发送按钮左侧的截图 / 录制入口。
// 与热键、托盘共用同一后端服务；Supported=false（非 Windows）时不渲染。
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Camera, Square, Video } from 'lucide-react';
import * as api from '../lib/api';
import type { CaptureSettingsView } from '../lib/api';
import { backendError } from '../lib/errors';
import { useAppStore } from '../state/store';
import { Button } from './ui/button';

export default function CaptureButtons() {
  const { t } = useTranslation();
  const notify = useAppStore((s) => s.notify);
  const [view, setView] = useState<CaptureSettingsView | null>(null);

  useEffect(() => {
    let alive = true;
    // 测试/浏览器环境可能整体 mock 掉 lib/api（缺少抓取导出）：缺失时静默不渲染，
    // 不影响调用方（Home / AgentHub 面板）的其它用例。
    if (typeof api.getCaptureSettings !== 'function') return;
    void api.getCaptureSettings().then((v) => alive && setView(v));
    const off = typeof api.onCaptureStatus === 'function' ? api.onCaptureStatus((v) => alive && setView(v)) : () => {};
    return () => {
      alive = false;
      off();
    };
  }, []);

  if (!view?.Supported || !view.Enabled) return null;

  const state = view.State;
  const recording = state === 'recording';
  const selecting = state === 'selecting';
  const busy = state !== 'idle';

  const shot = async () => {
    try {
      // 框选中再次点击截图：取消当前框选（与热键一致），否则启动区域截图。
      if (selecting && typeof api.cancelCaptureSelection === 'function') {
        await api.cancelCaptureSelection();
      } else if (typeof api.captureScreenshotRegion === 'function') {
        await api.captureScreenshotRegion();
      }
    } catch (e) {
      notify(backendError(e), 'error');
    }
  };

  const toggleGif = async () => {
    try {
      if (recording && typeof api.stopGifRecording === 'function') {
        await api.stopGifRecording();
      } else if (selecting && typeof api.cancelGifRegion === 'function') {
        await api.cancelGifRegion();
      } else if (!recording && !selecting && typeof api.captureGifRegion === 'function') {
        await api.captureGifRegion();
      }
    } catch (e) {
      notify(backendError(e), 'error');
    }
  };

  return (
    <>
      <Button
        size="sm"
        variant="secondary"
        data-testid="hub-capture-shot"
        disabled={busy && !selecting}
        title={t('ui.hub.capture_shot_tip')}
        onClick={() => void shot()}
      >
        <Camera size={14} />
        <span className="ml-1 sr-only">{t('ui.hub.capture_shot')}</span>
      </Button>
      <Button
        size="sm"
        variant={recording ? 'destructive' : 'secondary'}
        data-testid="hub-capture-gif"
        title={t('ui.hub.capture_gif_tip')}
        aria-pressed={recording}
        disabled={state === 'finalizing'}
        onClick={() => void toggleGif()}
      >
        {recording ? <Square size={14} /> : <Video size={14} />}
        <span className="ml-1">{recording ? t('ui.hub.capture_stop') : t('ui.hub.capture_gif')}</span>
      </Button>
    </>
  );
}