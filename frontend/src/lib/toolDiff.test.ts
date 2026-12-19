import { describe, expect, it } from 'vitest';
import { diffLines, diffStats, toolDiffs } from './toolDiff';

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
