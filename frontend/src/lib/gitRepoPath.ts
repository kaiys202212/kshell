// 把工具 diff 里的文件路径解析成打开 Git diff 页签所需的仓库坐标。
import type { GitSCMRepo } from './api';
import { relativeWorkspacePath } from './workspacePath';

function isAbsolutePath(p: string): boolean {
  return /^[A-Za-z]:[\\/]/.test(p) || p.startsWith('/') || p.startsWith('\\\\');
}

function normRel(rel: string | undefined): string {
  return (rel ?? '').replace(/\\/g, '/').replace(/\/+$/, '');
}

export function resolveToolDiffTarget(
  repos: GitSCMRepo[],
  wsPath: string,
  filePath: string,
): { repoRel: string; path: string } | null {
  const raw = filePath.trim();
  if (!raw) return null;
  const rel = isAbsolutePath(raw)
    ? relativeWorkspacePath(wsPath, raw)
    : raw.replace(/\\/g, '/').replace(/^\.\//, '');
  if (rel === null) return null;

  let bestRel: string | null = null;
  for (const repo of repos) {
    const rr = normRel(repo.Rel);
    const match = rr === '' || rel === rr || rel.startsWith(`${rr}/`);
    if (!match) continue;
    if (bestRel === null || rr.length > bestRel.length) bestRel = rr;
  }
  if (bestRel === null) return null;
  const path = bestRel && rel.startsWith(`${bestRel}/`) ? rel.slice(bestRel.length + 1) : rel;
  return { repoRel: bestRel, path };
}
