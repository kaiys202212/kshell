// WindowResizeGrips：无框浮窗的 8 向自绘缩放手柄。
// wails 的 Frameless+DisableFramelessWindowDecorations 会把客户区撑满整窗，系统不处理
// 边缘拖拽，缩放必须前端自绘 grip + 调后端 SetWindowPos。组件只负责算目标逻辑尺寸
// （CSS px，等于窗口内容尺寸），实际改窗口由 onResize 回调注入。
import { useCallback, useRef } from 'react';

export type ResizeDirection = 'n' | 's' | 'e' | 'w' | 'ne' | 'nw' | 'se' | 'sw';

interface WindowResizeGripsProps {
  onResize: (width: number, height: number) => void;
  minWidth?: number;
  minHeight?: number;
}

// 边 6px、角 12px（Tailwind 类直接写死，避免动态拼字符串被 purge）。
const HANDLES: { dir: ResizeDirection; className: string }[] = [
  { dir: 'n', className: 'left-3 right-3 top-0 h-1.5 cursor-ns-resize' },
  { dir: 's', className: 'left-3 right-3 bottom-0 h-1.5 cursor-ns-resize' },
  { dir: 'w', className: 'top-3 bottom-3 left-0 w-1.5 cursor-ew-resize' },
  { dir: 'e', className: 'top-3 bottom-3 right-0 w-1.5 cursor-ew-resize' },
  { dir: 'nw', className: 'left-0 top-0 h-3 w-3 cursor-nwse-resize' },
  { dir: 'ne', className: 'right-0 top-0 h-3 w-3 cursor-nesw-resize' },
  { dir: 'sw', className: 'left-0 bottom-0 h-3 w-3 cursor-nesw-resize' },
  { dir: 'se', className: 'right-0 bottom-0 h-3 w-3 cursor-nwse-resize' },
];

interface DragState {
  dir: ResizeDirection;
  startX: number;
  startY: number;
  startW: number;
  startH: number;
  lastW: number;
  lastH: number;
  raf: number | null;
}

export default function WindowResizeGrips({ onResize, minWidth = 320, minHeight = 240 }: WindowResizeGripsProps) {
  const drag = useRef<DragState | null>(null);

  // rAF 节流：拖动中每帧最多调一次后端，避免 SetWindowPos 洪水。
  const flush = useCallback(() => {
    const d = drag.current;
    if (!d) return;
    d.raf = null;
    if (d.lastW !== d.startW || d.lastH !== d.startH) {
      onResize(d.lastW, d.lastH);
      d.startW = d.lastW;
      d.startH = d.lastH;
    }
  }, [onResize]);

  const onPointerDown = (dir: ResizeDirection) => (e: React.PointerEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.stopPropagation();
    e.currentTarget.setPointerCapture?.(e.pointerId);
    drag.current = {
      dir,
      startX: e.clientX,
      startY: e.clientY,
      startW: window.innerWidth,
      startH: window.innerHeight,
      lastW: window.innerWidth,
      lastH: window.innerHeight,
      raf: null,
    };
  };

  const onPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    const d = drag.current;
    if (!d) return;
    const dx = e.clientX - d.startX;
    const dy = e.clientY - d.startY;
    let w = d.startW;
    let h = d.startH;
    if (d.dir.includes('e')) w = d.startW + dx;
    if (d.dir.includes('w')) w = d.startW - dx;
    if (d.dir.includes('s')) h = d.startH + dy;
    if (d.dir.includes('n')) h = d.startH - dy;
    d.lastW = Math.max(minWidth, Math.round(w));
    d.lastH = Math.max(minHeight, Math.round(h));
    if (d.raf == null) d.raf = requestAnimationFrame(flush);
  };

  const onPointerUp = () => {
    const d = drag.current;
    if (!d) return;
    if (d.raf != null) cancelAnimationFrame(d.raf);
    drag.current = null;
    if (d.lastW !== d.startW || d.lastH !== d.startH) onResize(d.lastW, d.lastH);
  };

  return (
    <>
      {HANDLES.map((hd) => (
        <div
          key={hd.dir}
          data-testid={`capture-resize-${hd.dir}`}
          className={`kshell-no-drag absolute z-10 ${hd.className}`}
          onPointerDown={onPointerDown(hd.dir)}
          onPointerMove={onPointerMove}
          onPointerUp={onPointerUp}
          onPointerCancel={onPointerUp}
        />
      ))}
    </>
  );
}
