// HotkeyInput：全局热键录入框。聚焦后按下组合键即写入，规范顺序 Ctrl+Alt+Shift+Win+Key。
// 只做展示与规范化，合法性由后端校验并返回稳定 key（避免两套规则）。
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { cn } from '../lib/cn';

const MODIFIER_KEYS = new Set(['Control', 'Alt', 'Shift', 'Meta', 'OS']);

// normalizeKeyEvent 把 KeyboardEvent 转成 kshell 组合字符串；纯修饰键返回空串。
export function normalizeKeyEvent(e: {
  ctrlKey: boolean;
  altKey: boolean;
  shiftKey: boolean;
  metaKey: boolean;
  key: string;
}): string {
  const key = e.key;
  if (!key || MODIFIER_KEYS.has(key)) return '';
  let main = '';
  if (key.length === 1) {
    main = key.toUpperCase();
  } else if (/^F([1-9]|1[0-9]|2[0-4])$/.test(key)) {
    main = key;
  } else {
    return ''; // 其它特殊键（方向键/Enter 等）不支持
  }
  const parts: string[] = [];
  if (e.ctrlKey) parts.push('Ctrl');
  if (e.altKey) parts.push('Alt');
  if (e.shiftKey) parts.push('Shift');
  if (e.metaKey) parts.push('Win');
  parts.push(main);
  return parts.join('+');
}

interface Props {
  value: string;
  onChange: (combo: string) => void;
  ariaLabel: string;
  testId?: string;
  disabled?: boolean;
}

export default function HotkeyInput({ value, onChange, ariaLabel, testId, disabled }: Props) {
  const { t } = useTranslation();
  const [recording, setRecording] = useState(false);

  return (
    <div className="flex items-center gap-2">
      <input
        data-testid={testId}
        aria-label={ariaLabel}
        readOnly
        disabled={disabled}
        value={recording ? t('ui.settings.capture.hotkey_recording') : value}
        onFocus={() => setRecording(true)}
        onBlur={() => setRecording(false)}
        onKeyDown={(e) => {
          if (e.key === 'Escape') {
            setRecording(false);
            (e.currentTarget as HTMLInputElement).blur();
            return;
          }
          e.preventDefault();
          e.stopPropagation();
          const combo = normalizeKeyEvent(e);
          if (combo) {
            onChange(combo);
            setRecording(false);
            (e.currentTarget as HTMLInputElement).blur();
          }
        }}
        className={cn(
          'w-40 cursor-pointer rounded border border-border bg-background px-2 py-1 text-sm tabular-nums',
          recording && 'border-primary text-muted-foreground',
        )}
      />
      <button
        type="button"
        className="text-xs text-muted-foreground hover:text-foreground disabled:opacity-50"
        disabled={disabled}
        onClick={() => onChange('')}
      >
        {t('ui.settings.capture.hotkey_clear')}
      </button>
    </div>
  );
}