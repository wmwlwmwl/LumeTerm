// 文件路径 → Monaco 语言 id 的纯映射逻辑（不依赖编辑器运行时，便于单测）

export const LANGUAGE_BY_EXTENSION: Record<string, string> = {
  bat: 'bat',
  c: 'c',
  cc: 'cpp',
  cfg: 'ini',
  conf: 'ini',
  cpp: 'cpp',
  cs: 'csharp',
  css: 'css',
  cxx: 'cpp',
  dockerfile: 'dockerfile',
  env: 'ini',
  go: 'go',
  gql: 'graphql',
  graphql: 'graphql',
  h: 'c',
  hcl: 'hcl',
  hh: 'cpp',
  hpp: 'cpp',
  htm: 'html',
  html: 'html',
  xhtml: 'html',
  hxx: 'cpp',
  ini: 'ini',
  java: 'java',
  js: 'javascript',
  jsm: 'javascript',
  json: 'json',
  jsonc: 'json',
  jsx: 'javascript',
  kt: 'kotlin',
  kts: 'kotlin',
  less: 'less',
  list: 'debian-sources',
  lua: 'lua',
  m: 'objective-c',
  markdown: 'markdown',
  md: 'markdown',
  mjs: 'javascript',
  cjs: 'javascript',
  mm: 'objective-c',
  mysql: 'mysql',
  pgsql: 'pgsql',
  php: 'php',
  phtml: 'php',
  pl: 'perl',
  pm: 'perl',
  properties: 'ini',
  proto: 'proto',
  ps1: 'powershell',
  psd1: 'powershell',
  psm1: 'powershell',
  py: 'python',
  pyi: 'python',
  pyw: 'python',
  r: 'r',
  rb: 'ruby',
  rake: 'ruby',
  gemspec: 'ruby',
  repo: 'ini',
  rs: 'rust',
  sass: 'scss',
  scss: 'scss',
  sh: 'shell',
  bash: 'shell',
  zsh: 'shell',
  ksh: 'shell',
  sources: 'debian-sources',
  sql: 'sql',
  sv: 'systemverilog',
  svh: 'systemverilog',
  t: 'perl',
  v: 'verilog',
  vh: 'verilog',
  vb: 'vb',
  vbs: 'vb',
  vue: 'html',
  xml: 'xml',
  xsd: 'xml',
  xsl: 'xml',
  svg: 'xml',
  yaml: 'yaml',
  yml: 'yaml',
  tf: 'hcl',
  tfvars: 'hcl',
  toml: 'ini',
  ts: 'typescript',
  tsx: 'typescript',
  txt: 'plaintext',
};

/** nginx 配置路径识别 */
export function isNginxConfigPath(fullPath: string, baseName: string) {
  const path = String(fullPath || '').replace(/\\/g, '/').toLowerCase();
  const base = String(baseName || '').toLowerCase();
  if (!base) return false;
  if (base === 'nginx.conf' || base.endsWith('.nginx')) return true;
  if (base.endsWith('.conf') && (path.includes('/nginx/') || path.includes('/nginx-') || path.includes('nginx'))) {
    return true;
  }
  if ((base.endsWith('.conf') || base.endsWith('.vhost')) && /(^|\/)(sites-available|sites-enabled|conf\.d)(\/|$)/.test(path)) {
    return true;
  }
  return false;
}

/** 返回 Monaco 语言 id；未知类型返回 plaintext */
export function resolveLanguageFromPath(filePath: unknown): string {
  const normalized = String(filePath || '').trim().replace(/\\/g, '/');
  const base = (normalized.split('/').pop() || '').toLowerCase();
  if (!base) return 'plaintext';

  if (base === 'dockerfile' || base.startsWith('dockerfile.')) return 'dockerfile';
  if (base.endsWith('.d.ts')) return 'typescript';
  if (base === 'cmakelists.txt' || base.endsWith('.cmake')) return 'plaintext';
  if (base === 'sources.list') return 'debian-sources';
  if (isNginxConfigPath(normalized, base)) return 'nginx';

  const matched = base.match(/\.([a-z0-9_-]+)$/);
  if (!matched) return 'plaintext';
  return LANGUAGE_BY_EXTENSION[matched[1]] || 'plaintext';
}
