// 语言注册表：路径 → 语言 id、语言 id → CodeMirror 扩展的唯一事实源。
// 新增语言只改这一张表，避免 codeLanguage 与编辑器 switch 再次漂移。
// 未登记的扩展回退 plaintext（不着色但不报错）。
import type { Extension } from '@codemirror/state';
import { StreamLanguage } from '@codemirror/language';
import { cpp } from '@codemirror/lang-cpp';
import { css } from '@codemirror/lang-css';
import { go } from '@codemirror/lang-go';
import { html } from '@codemirror/lang-html';
import { java } from '@codemirror/lang-java';
import { javascript } from '@codemirror/lang-javascript';
import { json } from '@codemirror/lang-json';
import { less } from '@codemirror/lang-less';
import { markdown } from '@codemirror/lang-markdown';
import { php } from '@codemirror/lang-php';
import { python } from '@codemirror/lang-python';
import { rust } from '@codemirror/lang-rust';
import { sass } from '@codemirror/lang-sass';
import { sql } from '@codemirror/lang-sql';
import { xml } from '@codemirror/lang-xml';
import { yaml } from '@codemirror/lang-yaml';
import { csharp, dart, kotlin, scala } from '@codemirror/legacy-modes/mode/clike';
import { cmake } from '@codemirror/legacy-modes/mode/cmake';
import { dockerFile } from '@codemirror/legacy-modes/mode/dockerfile';
import { haskell } from '@codemirror/legacy-modes/mode/haskell';
import { lua } from '@codemirror/legacy-modes/mode/lua';
import { perl } from '@codemirror/legacy-modes/mode/perl';
import { powerShell } from '@codemirror/legacy-modes/mode/powershell';
import { properties } from '@codemirror/legacy-modes/mode/properties';
import { protobuf } from '@codemirror/legacy-modes/mode/protobuf';
import { r } from '@codemirror/legacy-modes/mode/r';
import { ruby } from '@codemirror/legacy-modes/mode/ruby';
import { shell } from '@codemirror/legacy-modes/mode/shell';
import { swift } from '@codemirror/legacy-modes/mode/swift';
import { toml } from '@codemirror/legacy-modes/mode/toml';

export type LanguageId =
  | 'javascript'
  | 'jsx'
  | 'typescript'
  | 'tsx'
  | 'json'
  | 'markdown'
  | 'html'
  | 'vue'
  | 'svelte'
  | 'css'
  | 'scss'
  | 'sass'
  | 'less'
  | 'python'
  | 'go'
  | 'java'
  | 'c'
  | 'cpp'
  | 'csharp'
  | 'rust'
  | 'ruby'
  | 'php'
  | 'sql'
  | 'xml'
  | 'yaml'
  | 'toml'
  | 'shell'
  | 'powershell'
  | 'dockerfile'
  | 'cmake'
  | 'properties'
  | 'kotlin'
  | 'scala'
  | 'dart'
  | 'lua'
  | 'swift'
  | 'r'
  | 'perl'
  | 'haskell'
  | 'protobuf'
  | 'plaintext';

interface LanguageDef {
  /** 小写扩展名（不含点）；点开头的隐藏文件取点后的名。 */
  extensions: string[];
  /** 小写文件基名，优先于扩展名匹配。 */
  basenames?: string[];
  /** 构造语言扩展；返回空数组表示纯文本。 */
  make: () => Extension[];
}

const DEFS: Record<LanguageId, LanguageDef> = {
  javascript: { extensions: ['js', 'mjs', 'cjs'], make: () => [javascript()] },
  jsx: { extensions: ['jsx'], make: () => [javascript({ jsx: true })] },
  typescript: { extensions: ['ts', 'mts', 'cts'], make: () => [javascript({ typescript: true })] },
  tsx: { extensions: ['tsx'], make: () => [javascript({ typescript: true, jsx: true })] },
  json: { extensions: ['json', 'jsonc', 'json5'], make: () => [json()] },
  markdown: { extensions: ['md', 'markdown', 'mdx'], make: () => [markdown()] },
  html: { extensions: ['html', 'htm'], make: () => [html()] },
  // Vue/Svelte 的 SFC 外层按 HTML 处理，<script>/<style> 由 HTML 子语言继续着色。
  vue: { extensions: ['vue'], make: () => [html()] },
  svelte: { extensions: ['svelte'], make: () => [html()] },
  css: { extensions: ['css'], make: () => [css()] },
  scss: { extensions: ['scss'], make: () => [sass()] },
  sass: { extensions: ['sass'], make: () => [sass({ indented: true })] },
  less: { extensions: ['less'], make: () => [less()] },
  python: { extensions: ['py', 'pyw'], make: () => [python()] },
  go: { extensions: ['go'], make: () => [go()] },
  java: { extensions: ['java'], make: () => [java()] },
  c: { extensions: ['c', 'h'], make: () => [cpp()] },
  cpp: { extensions: ['cc', 'cpp', 'cxx', 'hh', 'hpp', 'hxx'], make: () => [cpp()] },
  csharp: { extensions: ['cs'], make: () => [StreamLanguage.define(csharp)] },
  rust: { extensions: ['rs'], make: () => [rust()] },
  ruby: { extensions: ['rb', 'rake', 'gemspec'], basenames: ['gemfile', 'rakefile'], make: () => [StreamLanguage.define(ruby)] },
  php: { extensions: ['php', 'phtml'], make: () => [php()] },
  sql: { extensions: ['sql'], make: () => [sql()] },
  xml: { extensions: ['xml', 'svg', 'xsd', 'xsl', 'xslt', 'plist'], make: () => [xml()] },
  yaml: { extensions: ['yaml', 'yml'], make: () => [yaml()] },
  toml: { extensions: ['toml'], make: () => [StreamLanguage.define(toml)] },
  shell: {
    extensions: ['sh', 'bash', 'zsh', 'ksh', 'fish', 'bat', 'cmd'],
    basenames: ['makefile'],
    make: () => [StreamLanguage.define(shell)],
  },
  powershell: { extensions: ['ps1', 'psm1', 'psd1'], make: () => [StreamLanguage.define(powerShell)] },
  dockerfile: { extensions: ['dockerfile'], basenames: ['dockerfile'], make: () => [StreamLanguage.define(dockerFile)] },
  cmake: { extensions: ['cmake'], basenames: ['cmakelists.txt'], make: () => [StreamLanguage.define(cmake)] },
  properties: {
    extensions: ['properties', 'ini', 'cfg', 'conf', 'env', 'gitignore', 'editorconfig'],
    make: () => [StreamLanguage.define(properties)],
  },
  kotlin: { extensions: ['kt', 'kts'], make: () => [StreamLanguage.define(kotlin)] },
  scala: { extensions: ['scala', 'sc'], make: () => [StreamLanguage.define(scala)] },
  dart: { extensions: ['dart'], make: () => [StreamLanguage.define(dart)] },
  lua: { extensions: ['lua'], make: () => [StreamLanguage.define(lua)] },
  swift: { extensions: ['swift'], make: () => [StreamLanguage.define(swift)] },
  r: { extensions: ['r'], make: () => [StreamLanguage.define(r)] },
  perl: { extensions: ['pl', 'pm'], make: () => [StreamLanguage.define(perl)] },
  haskell: { extensions: ['hs'], make: () => [StreamLanguage.define(haskell)] },
  protobuf: { extensions: ['proto'], make: () => [StreamLanguage.define(protobuf)] },
  plaintext: { extensions: [], make: () => [] },
};

const EXT_TO_ID = new Map<string, LanguageId>();
const BASENAME_TO_ID = new Map<string, LanguageId>();
for (const [id, def] of Object.entries(DEFS) as [LanguageId, LanguageDef][]) {
  for (const ext of def.extensions) EXT_TO_ID.set(ext, id);
  for (const base of def.basenames ?? []) BASENAME_TO_ID.set(base, id);
}

function pathBasename(path: string): string {
  const normalized = path.replace(/\\/g, '/');
  const parts = normalized.split('/');
  return parts[parts.length - 1] ?? '';
}

/** 小写扩展名；点开头的隐藏文件取点后的名（如 .gitignore → gitignore）。 */
function fileExtension(path: string): string {
  const base = pathBasename(path);
  const dot = base.lastIndexOf('.');
  if (dot === -1) return '';
  if (dot === 0) return base.slice(1).toLowerCase();
  return base.slice(dot + 1).toLowerCase();
}

/** 按路径推断 CodeMirror 语言 id；未识别为 plaintext。 */
export function codeLanguage(path: string): LanguageId {
  const basename = pathBasename(path).toLowerCase();
  const byBasename = BASENAME_TO_ID.get(basename);
  if (byBasename) return byBasename;
  return EXT_TO_ID.get(fileExtension(path)) ?? 'plaintext';
}

/** 语言 id 对应的 CodeMirror 扩展；plaintext 返回空数组。 */
export function languageExtensionsFor(id: LanguageId): Extension[] {
  return DEFS[id].make();
}
