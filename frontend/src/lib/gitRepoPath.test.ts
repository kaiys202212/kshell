import { describe, expect, it } from 'vitest';
import { resolveToolDiffTarget } from './gitRepoPath';

const rootRepo = { Rel: '', Path: 'D:/proj', Branch: 'main' };
const nestedRepo = { Rel: 'sub/lib', Path: 'D:/proj/sub/lib', Branch: 'dev' };

describe('resolveToolDiffTarget', () => {
  it('根仓库相对路径直接使用', () => {
    expect(resolveToolDiffTarget([rootRepo], 'D:/proj', 'src/a.ts')).toEqual({
      repoRel: '',
      path: 'src/a.ts',
    });
  });

  it('绝对路径转工作区相对路径', () => {
    expect(resolveToolDiffTarget([rootRepo], 'D:\\proj', 'D:\\proj\\src\\a.ts')).toEqual({
      repoRel: '',
      path: 'src/a.ts',
    });
  });

  it('嵌套仓库取最长匹配并剥离前缀', () => {
    expect(resolveToolDiffTarget([rootRepo, nestedRepo], 'D:/proj', 'sub/lib/x.go')).toEqual({
      repoRel: 'sub/lib',
      path: 'x.go',
    });
  });

  it('Windows 大小写漂移仍匹配嵌套仓库', () => {
    expect(resolveToolDiffTarget([rootRepo, nestedRepo], 'D:/proj', 'Sub/Lib/x.go')).toEqual({
      repoRel: 'sub/lib',
      path: 'x.go',
    });
    expect(resolveToolDiffTarget([nestedRepo], 'D:\\proj', 'D:\\proj\\SUB\\LIB\\x.go')).toEqual({
      repoRel: 'sub/lib',
      path: 'x.go',
    });
  });

  it('相对路径归一化 ./ 并拒绝 .. 越界', () => {
    expect(resolveToolDiffTarget([rootRepo], 'D:/proj', './src/./a.ts')).toEqual({
      repoRel: '',
      path: 'src/a.ts',
    });
    expect(resolveToolDiffTarget([rootRepo], 'D:/proj', '../other/a.ts')).toBeNull();
  });

  it('工作区外绝对路径返回 null', () => {
    expect(resolveToolDiffTarget([rootRepo], 'D:/proj', 'D:/other/a.ts')).toBeNull();
  });

  it('不在任何仓库内返回 null', () => {
    expect(resolveToolDiffTarget([nestedRepo], 'D:/proj', 'src/a.ts')).toBeNull();
    expect(resolveToolDiffTarget([], 'D:/proj', 'src/a.ts')).toBeNull();
  });
});
