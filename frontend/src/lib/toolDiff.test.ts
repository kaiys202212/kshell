import { describe, expect, it } from 'vitest';
import { diffLines, diffStats, resolveToolDiffs, toolDiffs } from './toolDiff';

describe('toolDiffs', () => {
  it('提取 content 中的 diff 块，忽略文本块', () => {
    const content = [
      { type: 'content', content: { type: 'text', text: 'hi' } },
      { type: 'diff', path: 'src/a.ts', oldText: 'a\nb', newText: 'a\nc' },
    ];
    expect(toolDiffs(content)).toEqual([{ path: 'src/a.ts', oldText: 'a\nb', newText: 'a\nc' }]);
  });

  it('缺省 oldText 按空串，非数组/非 diff 忽略', () => {
    expect(toolDiffs([{ type: 'diff', path: 'x.ts', newText: 'n' }])).toEqual([
      { path: 'x.ts', oldText: '', newText: 'n' },
    ]);
    expect(toolDiffs(undefined)).toEqual([]);
    expect(toolDiffs([{ type: 'content' }, { type: 'diff' }])).toEqual([]);
  });

  it('缺 path 但有内容的 diff 块保留，避免内容静默丢失', () => {
    expect(toolDiffs([{ type: 'diff', newText: 'n' }])).toEqual([
      { path: '', oldText: '', newText: 'n' },
    ]);
  });
});

describe('resolveToolDiffs', () => {
  it('content 含 diff 块时优先使用 content', () => {
    expect(
      resolveToolDiffs({
        ToolCallID: '1',
        Name: 'edit',
        Kind: 'edit',
        RawInput: { file_path: 'b.ts', old_string: 'o', new_string: 'n' },
        Content: [{ type: 'diff', path: 'a.ts', oldText: 'x', newText: 'y' }],
      }),
    ).toEqual([{ path: 'a.ts', oldText: 'x', newText: 'y' }]);
  });

  it('edit 工具无 diff 块时从 RawInput old_string/new_string 推导', () => {
    expect(
      resolveToolDiffs({
        ToolCallID: '1',
        Name: 'edit',
        Kind: 'edit',
        RawInput: { file_path: 'src/a.ts', old_string: 'a', new_string: 'b' },
      }),
    ).toEqual([{ path: 'src/a.ts', oldText: 'a', newText: 'b' }]);
  });

  it('仅 Name 为 Edit 也识别，并支持 old_text/new_text 与 before/after', () => {
    expect(
      resolveToolDiffs({
        ToolCallID: '1',
        Name: 'Edit',
        RawInput: { path: 'a.ts', old_text: 'o', new_text: 'n' },
      }),
    ).toEqual([{ path: 'a.ts', oldText: 'o', newText: 'n' }]);
    expect(
      resolveToolDiffs({
        ToolCallID: '1',
        Name: 'str_replace_editor',
        RawInput: { filePath: 'b.ts', before: 'o', after: 'n' },
      }),
    ).toEqual([{ path: 'b.ts', oldText: 'o', newText: 'n' }]);
  });

  it('整文件写入 content 视为全新增', () => {
    expect(
      resolveToolDiffs({
        ToolCallID: '1',
        Name: 'write',
        Kind: 'edit',
        RawInput: { file_path: 'new.ts', content: 'hello\nworld' },
      }),
    ).toEqual([{ path: 'new.ts', oldText: '', newText: 'hello\nworld' }]);
  });

  it('RawInput 为 JSON 字符串时解析后推导', () => {
    expect(
      resolveToolDiffs({
        ToolCallID: '1',
        Name: 'edit',
        RawInput: JSON.stringify({ file_path: 'a.ts', old_string: 'o', new_string: 'n' }),
      }),
    ).toEqual([{ path: 'a.ts', oldText: 'o', newText: 'n' }]);
  });

  it('非编辑工具不回退，避免 shell 等误判', () => {
    expect(
      resolveToolDiffs({
        ToolCallID: '1',
        Name: 'shell',
        Kind: 'execute',
        RawInput: { old_string: 'o', new_string: 'n' },
      }),
    ).toEqual([]);
  });

  it('无可用差异内容时不生成空 diff', () => {
    expect(
      resolveToolDiffs({
        ToolCallID: '1',
        Name: 'edit',
        Kind: 'edit',
        RawInput: { file_path: 'a.ts' },
      }),
    ).toEqual([]);
    expect(
      resolveToolDiffs({
        ToolCallID: '1',
        Name: 'edit',
        RawInput: '{not json',
      }),
    ).toEqual([]);
  });
});

describe('diffLines', () => {
  it('相同文本全部为上下文行', () => {
    expect(diffLines('a\nb', 'a\nb')).toEqual([
      { kind: 'ctx', text: 'a' },
      { kind: 'ctx', text: 'b' },
    ]);
  });

  it('空 oldText 全部为新增行', () => {
    expect(diffLines('', 'a\nb')).toEqual([
      { kind: 'add', text: 'a' },
      { kind: 'add', text: 'b' },
    ]);
  });

  it('空 newText 全部为删除行', () => {
    expect(diffLines('a\nb', '')).toEqual([
      { kind: 'del', text: 'a' },
      { kind: 'del', text: 'b' },
    ]);
  });

  it('中间修改为删除后新增', () => {
    expect(diffLines('a\nb\nc', 'a\nx\nc')).toEqual([
      { kind: 'ctx', text: 'a' },
      { kind: 'del', text: 'b' },
      { kind: 'add', text: 'x' },
      { kind: 'ctx', text: 'c' },
    ]);
  });

  it('纯追加保留前文上下文', () => {
    expect(diffLines('a', 'a\nb')).toEqual([
      { kind: 'ctx', text: 'a' },
      { kind: 'add', text: 'b' },
    ]);
  });

  it('大输入退化为先删后增，不卡死', () => {
    const oldText = Array.from({ length: 2001 }, (_, i) => `o${i}`).join('\n');
    const newText = Array.from({ length: 2001 }, (_, i) => `n${i}`).join('\n');
    const lines = diffLines(oldText, newText);
    expect(lines).toHaveLength(4002);
    expect(lines[0]).toEqual({ kind: 'del', text: 'o0' });
    expect(lines[2001]).toEqual({ kind: 'add', text: 'n0' });
  });

  it('大文件只改几行：裁剪公共前后缀后只输出变化段', () => {
    const oldLines = Array.from({ length: 3000 }, (_, i) => `line ${i}`);
    const newLines = [...oldLines];
    newLines[1500] = 'changed';
    const lines = diffLines(oldLines.join('\n'), newLines.join('\n'));
    expect(lines).toHaveLength(3001);
    expect(lines[1500]).toEqual({ kind: 'del', text: 'line 1500' });
    expect(lines[1501]).toEqual({ kind: 'add', text: 'changed' });
  });

  it('忽略末尾换行差异', () => {
    expect(diffLines('a\nb\n', 'a\nb')).toEqual([
      { kind: 'ctx', text: 'a' },
      { kind: 'ctx', text: 'b' },
    ]);
  });
});

describe('diffStats', () => {
  it('统计增删行数', () => {
    expect(
      diffStats([
        { kind: 'ctx', text: 'a' },
        { kind: 'del', text: 'b' },
        { kind: 'add', text: 'x' },
        { kind: 'add', text: 'y' },
      ]),
    ).toEqual({ added: 2, removed: 1 });
  });
});
