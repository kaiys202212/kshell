// 文件预览类型测试（CM6 语言映射见 codeLanguages.test.ts）。
import { describe, expect, it } from 'vitest';
import { isEditableKind, previewKind } from './fileKind';

describe('previewKind', () => {
  it.each([
    ['src/a.ts', 'text'],
    ['README.md', 'markdown'],
    ['assets/x.PNG', 'image'],
    ['doc.pdf', 'pdf'],
    ['foo.unknown', 'text'],
    ['Dockerfile', 'text'],
    ['path/Makefile', 'text'],
    ['CMakeLists.txt', 'text'],
  ])('%s → %s', (path, kind) => {
    expect(previewKind(path)).toBe(kind);
  });
});

describe('isEditableKind', () => {
  it('文本与 Markdown 可编辑，图/PDF 不可', () => {
    expect(isEditableKind('text')).toBe(true);
    expect(isEditableKind('markdown')).toBe(true);
    expect(isEditableKind('image')).toBe(false);
    expect(isEditableKind('pdf')).toBe(false);
    expect(isEditableKind('binary')).toBe(false);
  });
});
