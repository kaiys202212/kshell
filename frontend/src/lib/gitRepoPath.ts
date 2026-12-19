// 把工具 diff 里的文件路径解析成打开 Git diff 页签所需的仓库坐标。
import type { GitSCMRepo } from './api';
import { relativeWorkspacePath } from './workspacePath';

function isAbsolutePath(p: string): boolean {
  return /^[A-Za-z]:[\\/]/.test(p) || p.startsWith('/') || p.startsWith('\\\\');
}

function normRel(rel: string | undefined): string {
  return (rel ?? '').replace(/\\/g, '/').replace(/\/+$/, '');
}

// 相对路径归一化：去掉 ./ 与空段；含 .. 的路径拒绝（可能越出工作区）。
function normalizeRelative(p: string): string | null {
  const out: string[] = [];
  for (const part of p.replace(/\\/g, '/').split('/')) {
    if (!part || part === '.') continue;
    if (part === '..') return null;
    out.push(part);
  }
  return out.join('/');
}

export function resolveToolDiffTarget(
  repos: GitSCMRepo[],
  wsPath: string,
  filePath: string,
): { repoRel: string; path: string } | null {
  const raw = filePath.trim();
  if (!raw) return null;
  let rel: string | null;
  if (isAbsolutePath(raw)) {
    const r = relativeWorkspacePath(wsPath, raw);
    rel = r ? normalizeRelative(r) : null;
  } else {
    rel = normalizeRelative(raw);
  }
  if (!rel) return null;

  // Windows 路径大小写可能漂移：匹配阶段统一小写，切片仍用原始 rel
  const relLower = rel.toLowerCase();
  let bestRel: string | null = null;
  for (const repo of repos) {
    const rr = normRel(repo.Rel);
    const rrLower = rr.toLowerCase();
    const match = rrLower === '' || relLower === rrLower || relLower.startsWith(`${rrLower}/`);
    if (!match) continue;
    if (bestRel === null || rr.length > bestRel.length) bestRel = rr;
  }
  if (bestRel === null) return null;
  const path =
    bestRel && relLower.startsWith(`${bestRel.toLowerCase()}/`)
      ? rel.slice(bestRel.length + 1)
      : rel;
  return { repoRel: bestRel, path };
}
