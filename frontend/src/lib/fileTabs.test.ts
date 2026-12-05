import { describe, expect, it } from 'vitest';
import { tt } from '../test/i18n';
import {
  activateTab,
  browserTabPath,
  closeTab,
  commitDiffTabPath,
  diffTabPath,
  emptyFileTabs,
  fileTabLabel,
  openPinned,
  openPreview,
  parseBrowserTabPath,
  parseCommitDiffTabPath,
  parseDiffTabPath,
  pinTab,
  revealableDiffSource,
  revealableFilePath,
} from './fileTabs';

describe('fileTabLabel', () => {
  it('取路径最后一段', () => {
    expect(fileTabLabel('D:\\proj\\src\\main.ts')).toBe('main.ts');
    expect(fileTabLabel('/tmp/a.md')).toBe('a.md');
  });

  it('diff 页签显示文件名，暂存侧带后缀', () => {
    expect(fileTabLabel(diffTabPath('working', '', 'src/a.ts'))).toBe('a.ts');
    expect(fileTabLabel(diffTabPath('staged', 'ext/lib', 'a.ts'))).toBe(
      `a.ts ${tt('ui.files.staged_suffix')}`,
    );
  });

  it('commit diff 页签显示短 hash', () => {
    const key = commitDiffTabPath('ext/lib', 'abcdef1234567890');
    expect(fileTabLabel(key)).toBe(tt('ui.files.commit_diff_tab').replace('{{hash}}', 'abcdef1'));
  });
});

describe('commitDiffTabPath / parseCommitDiffTabPath', () => {
  it('编码 repo 与 hash，且与 working/staged 解析互不干扰', () => {
    const key = commitDiffTabPath('a/b', 'deadbeefcafebabe');
    expect(key).toBe('diff:commit:a%2Fb:deadbeefcafebabe');
    expect(parseCommitDiffTabPath(key)).toEqual({ repoRel: 'a/b', hash: 'deadbeefcafebabe' });
    expect(parseDiffTabPath(key)).toBeNull();
    expect(parseCommitDiffTabPath(diffTabPath('working', '', 'x.ts'))).toBeNull();
  });
});

describe('openPreview', () => {
  it('空态新建预览页签', () => {
    const s = openPreview(emptyFileTabs(), 'a.ts');
    expect(s.tabs).toEqual([{ path: 'a.ts', preview: true, kind: 'file' }]);
    expect(s.activePath).toBe('a.ts');
  });

  it('单击另一文件替换预览页签', () => {
    const s = openPreview(openPreview(emptyFileTabs(), 'a.ts'), 'b.ts');
    expect(s.tabs).toEqual([{ path: 'b.ts', preview: true, kind: 'file' }]);
    expect(s.activePath).toBe('b.ts');
  });

  it('已打开的固定页签只激活、不新建', () => {
    const pinned = openPinned(emptyFileTabs(), 'a.ts');
    const s = openPreview(pinned, 'a.ts');
    expect(s.tabs).toEqual([{ path: 'a.ts', preview: false, kind: 'file' }]);
    expect(s.activePath).toBe('a.ts');
  });

  it('不挤掉已固定页签', () => {
    const s = openPreview(openPinned(emptyFileTabs(), 'a.ts'), 'b.ts');
    expect(s.tabs).toEqual([
      { path: 'a.ts', preview: false, kind: 'file' },
      { path: 'b.ts', preview: true, kind: 'file' },
    ]);
  });
});

describe('openPinned / pinTab', () => {
  it('双击未打开文件新开固定页签', () => {
    const s = openPinned(emptyFileTabs(), 'a.ts');
    expect(s.tabs).toEqual([{ path: 'a.ts', preview: false, kind: 'file' }]);
  });

  it('双击预览页签将其固定', () => {
    const s = openPinned(openPreview(emptyFileTabs(), 'a.ts'), 'a.ts');
    expect(s.tabs).toEqual([{ path: 'a.ts', preview: false, kind: 'file' }]);
  });

  it('pinTab 与双击相同', () => {
    expect(pinTab(openPreview(emptyFileTabs(), 'a.ts'), 'a.ts').tabs[0].preview).toBe(false);
  });
});

describe('closeTab / activateTab', () => {
  it('关闭当前页签激活右侧邻居', () => {
    let s = openPinned(emptyFileTabs(), 'a.ts');
    s = openPinned(s, 'b.ts');
    s = openPinned(s, 'c.ts');
    s = activateTab(s, 'b.ts');
    s = closeTab(s, 'b.ts');
    expect(s.tabs.map((t) => t.path)).toEqual(['a.ts', 'c.ts']);
    expect(s.activePath).toBe('c.ts');
  });

  it('关掉最后一个页签后 active 为空', () => {
    const s = closeTab(openPreview(emptyFileTabs(), 'a.ts'), 'a.ts');
    expect(s.tabs).toEqual([]);
    expect(s.activePath).toBeNull();
  });

  it('同一文件的 file 与 diff 页签互不挤掉', () => {
    const file = openPinned(emptyFileTabs(), 'D:/ws/a.ts');
    const s = openPreview(file, diffTabPath('working', '', 'a.ts'), 'diff');
    expect(s.tabs).toHaveLength(2);
    expect(s.tabs[1].kind).toBe('diff');
  });

  it('browser 页签：path 键带 html: 前缀，标签取文件名，与文件页签互不挤掉', () => {
    const key = browserTabPath('report/index.html');
    expect(key).toBe('html:' + encodeURIComponent('report/index.html'));
    expect(parseBrowserTabPath(key)).toBe('report/index.html');
    expect(parseBrowserTabPath('plain.ts')).toBeNull();
    expect(fileTabLabel(key)).toBe('index.html');

    const file = openPinned(emptyFileTabs(), 'D:/ws/other.ts');
    const s = openPreview(file, key, 'browser');
    expect(s.tabs).toHaveLength(2);
    expect(s.tabs[1].kind).toBe('browser');
  });
});

describe('revealableFilePath', () => {
  it('普通文件页签返回原路径，空返回 null', () => {
    expect(revealableFilePath('D:/p/src/a.ts')).toBe('D:/p/src/a.ts');
    expect(revealableFilePath(null)).toBeNull();
  });

  it('diff / commit diff / browser 页签不参与文件树联动', () => {
    expect(revealableFilePath(diffTabPath('working', 'r', 'a.ts'))).toBeNull();
    expect(revealableFilePath(commitDiffTabPath('r', 'abcdef1234'))).toBeNull();
    expect(revealableFilePath(browserTabPath('a.html'))).toBeNull();
  });
});

describe('revealableDiffSource', () => {
  it('working/staged diff 页签返回源文件定位信息（编码往返解码）', () => {
    expect(revealableDiffSource(diffTabPath('working', 'r', 'src/a b.ts'))).toEqual({
      repoRel: 'r',
      path: 'src/a b.ts',
    });
    expect(revealableDiffSource(diffTabPath('staged', '', 'a.ts'))).toEqual({
      repoRel: '',
      path: 'a.ts',
    });
    expect(revealableDiffSource(diffTabPath('staged', 'ext/lib', '中文.md'))).toEqual({
      repoRel: 'ext/lib',
      path: '中文.md',
    });
  });

  it('文件名本义含 %20 时只解码一次、不二次还原', () => {
    expect(revealableDiffSource(diffTabPath('working', 'r', 'a%20b.ts'))).toEqual({
      repoRel: 'r',
      path: 'a%20b.ts',
    });
  });

  it('commit diff / browser / 普通文件 / 空页签返回 null', () => {
    expect(revealableDiffSource(commitDiffTabPath('r', 'abcdef1234'))).toBeNull();
    expect(revealableDiffSource(browserTabPath('a.html'))).toBeNull();
    expect(revealableDiffSource('D:/p/src/a.ts')).toBeNull();
    expect(revealableDiffSource(null)).toBeNull();
  });
});
