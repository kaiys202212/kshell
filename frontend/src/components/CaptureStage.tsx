// CaptureStage：截图/预览「原生独立窗口」的前端根组件。
//
// main.tsx 检测到 ?mode=capture-editor 时渲染本组件（替代 App）。它只装载截图浮层/
// GIF 预览宿主与轻量 toast，不引入 App 外壳（会话/终端/文件树等），保证该窗口只做
// 「标注 + 交付」这一件事。见 docs/plans/2026-12-02-capture-native-window-design.md。
import { useEffect } from 'react';
import i18next from 'i18next';
import CaptureOverlayHost from './CaptureOverlayHost';
import CapturePreviewHost from './CapturePreviewHost';
import { Toaster } from './ui/toaster';
import { useAppStore } from '../state/store';
import { getLanguage } from '../lib/api';
import { postRpc } from '../lib/captureBridge';

// 原生窗口的无框拖拽：工具条区域标了 .kshell-drag（按钮另标 .kshell-no-drag 排除），
// 按下即请求后端进入系统级拖动（Go 侧 ReleaseCapture + WM_NCLBUTTONDOWN/HTCAPTION）。
// 与主窗用 CSS --wails-draggable 不同，这里由指针事件显式触发。
function useNativeWindowDrag(): void {
  useEffect(() => {
    const onPointerDown = (e: PointerEvent) => {
      const target = e.target as HTMLElement | null;
      if (!target) return;
      const draggable = target.closest('.kshell-drag');
      if (!draggable) return;
      if (target.closest('.kshell-no-drag')) return;
      // 只处理主键；避免右键/中键触发拖动。
      if (e.button !== 0) return;
      e.preventDefault();
      postRpc('CaptureStartDrag', []);
    };
    document.addEventListener('pointerdown', onPointerDown, true);
    return () => document.removeEventListener('pointerdown', onPointerDown, true);
  }, []);
}

export default function CaptureStage() {
  useNativeWindowDrag();

  useEffect(() => {
    // i18n 已在 bootstrapCaptureStage 内同步初始化；此处按 Go 侧 resolved 切换语言
    //（与主窗一致），失败保持内置默认。
    void getLanguage()
      .then((info) => {
        const resolved = info?.resolved;
        if (resolved && resolved !== i18next.language) void i18next.changeLanguage(resolved);
        // 同步外观主题（暗色更贴合编辑器，但仍尊重用户全局设置）。
        useAppStore.getState().setLanguage(info);
      })
      .catch(() => {});
  }, []);

  return (
    <>
      <CaptureOverlayHost />
      <CapturePreviewHost />
      <Toaster />
    </>
  );
}
