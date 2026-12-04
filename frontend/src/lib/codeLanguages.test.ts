// 语言注册表单测：路径→语言 id、语言 id→CodeMirror 扩展必须一一对应。
import { describe, expect, it } from 'vitest';
import {
  codeLanguage,
  languageExtensionsFor,
  type LanguageId,
} from './codeLanguages';

describe('codeLanguage', () => {
  it.each([
    ['D:\\proj\\src\\App.java', 'java'],
    ['src/main.c', 'c'],
    ['include/api.h', 'c'],
    ['main.cpp', 'cpp'],
    ['main.cc', 'cpp'],
    ['api.hpp', 'cpp'],
    ['Program.cs', 'csharp'],
    ['lib.rs', 'rust'],
    ['app.rb', 'ruby'],
    ['index.php', 'php'],
    ['config.yaml', 'yaml'],
    ['config.yml', 'yaml'],
    ['Cargo.toml', 'toml'],
    ['pom.xml', 'xml'],
    ['icon.svg', 'xml'],
    ['schema.sql', 'sql'],
    ['App.vue', 'vue'],
    ['App.svelte', 'svelte'],
    ['Main.kt', 'kotlin'],
    ['script.kts', 'kotlin'],
    ['Main.scala', 'scala'],
    ['main.dart', 'dart'],
    ['init.lua', 'lua'],
    ['App.swift', 'swift'],
    ['analysis.r', 'r'],
    ['run.pl', 'perl'],
    ['Main.hs', 'haskell'],
    ['api.proto', 'protobuf'],
    ['vars.scss', 'scss'],
    ['vars.sass', 'sass'],
    ['vars.less', 'less'],
    ['index.mjs', 'javascript'],
    ['index.cjs', 'javascript'],
    ['index.mts', 'typescript'],
    ['index.cts', 'typescript'],
    ['Dockerfile', 'dockerfile'],
    ['CMakeLists.txt', 'cmake'],
    ['.env', 'properties'],
    ['.gitignore', 'properties'],
    ['app.ini', 'properties'],
    ['.editorconfig', 'properties'],
    ['notes.unknown', 'plaintext'],
    ['a.ts', 'typescript'],
    ['README.md', 'markdown'],
    ['build.ps1', 'powershell'],
    ['setup.sh', 'shell'],
    ['run.bat', 'shell'],
    ['Makefile', 'shell'],
  ])('%s → %s', (path, id) => {
    expect(codeLanguage(path)).toBe(id);
  });
});

describe('languageExtensionsFor', () => {
  const ids: LanguageId[] = [
    'javascript',
    'typescript',
    'tsx',
    'json',
    'markdown',
    'html',
    'vue',
    'svelte',
    'css',
    'scss',
    'sass',
    'less',
    'python',
    'go',
    'java',
    'c',
    'cpp',
    'csharp',
    'rust',
    'ruby',
    'php',
    'sql',
    'xml',
    'yaml',
    'toml',
    'shell',
    'powershell',
    'dockerfile',
    'cmake',
    'properties',
    'kotlin',
    'scala',
    'dart',
    'lua',
    'swift',
    'r',
    'perl',
    'haskell',
    'protobuf',
  ];

  it('plaintext 不挂任何语言扩展', () => {
    expect(languageExtensionsFor('plaintext')).toEqual([]);
  });

  it.each(ids)('%s 有语言扩展', (id) => {
    expect(languageExtensionsFor(id).length).toBeGreaterThan(0);
  });

  it('所有可识别源码路径都能拿到语言扩展', () => {
    const samples = [
      'A.java',
      'a.yaml',
      'a.toml',
      'a.rs',
      'a.php',
      'a.sql',
      'a.xml',
      'a.cs',
      'a.rb',
      'a.lua',
      'a.kt',
      'a.c',
      'a.cpp',
      'a.vue',
      'a.svelte',
      'a.mjs',
      'Dockerfile',
      'CMakeLists.txt',
      '.env',
    ];
    for (const path of samples) {
      const id = codeLanguage(path);
      expect(id, path).not.toBe('plaintext');
      expect(languageExtensionsFor(id).length, path).toBeGreaterThan(0);
    }
  });
});
