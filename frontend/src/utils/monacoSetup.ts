// Monaco 共享初始化：语言包（由调用方先 ensureMonacoNls）、语言注册、Worker 配置、主题解析。
// 供 AI 差异审阅与内置文件编辑器复用，避免两套 Monaco 配置。
import * as monaco from 'monaco-editor/editor/editor.api.js';
// editor.api 是瘦身入口，不含编辑器贡献；按需引入文件编辑器所需能力
// （查找替换、右键菜单、折叠、多光标、括号匹配、选中词高亮、跳转行等）
import 'monaco-editor/editor/browser/coreCommands.js';
import 'monaco-editor/editor/contrib/bracketMatching/browser/bracketMatching.js';
import 'monaco-editor/editor/contrib/clipboard/browser/clipboard.js';
import 'monaco-editor/editor/contrib/comment/browser/comment.js';
import 'monaco-editor/editor/contrib/contextmenu/browser/contextmenu.js';
import 'monaco-editor/editor/contrib/cursorUndo/browser/cursorUndo.js';
import 'monaco-editor/editor/contrib/find/browser/findController.js';
import 'monaco-editor/editor/contrib/folding/browser/folding.js';
import 'monaco-editor/editor/contrib/indentation/browser/indentation.js';
import 'monaco-editor/editor/contrib/linesOperations/browser/linesOperations.js';
import 'monaco-editor/editor/contrib/multicursor/browser/multicursor.js';
import 'monaco-editor/editor/contrib/snippet/browser/snippetController2.js';
import 'monaco-editor/editor/contrib/suggest/browser/suggestController.js';
import 'monaco-editor/editor/contrib/wordHighlighter/browser/wordHighlighter.js';
import 'monaco-editor/editor/contrib/wordOperations/browser/wordOperations.js';
import 'monaco-editor/editor/contrib/wordPartOperations/browser/wordPartOperations.js';
import 'monaco-editor/editor/standalone/browser/quickAccess/standaloneGotoLineQuickAccess.js';
import 'monaco-editor/languages/definitions/bat/register.js';
import 'monaco-editor/languages/definitions/cpp/register.js';
import 'monaco-editor/languages/definitions/csharp/register.js';
import 'monaco-editor/languages/definitions/css/register.js';
import 'monaco-editor/languages/definitions/dockerfile/register.js';
import 'monaco-editor/languages/definitions/go/register.js';
import 'monaco-editor/languages/definitions/graphql/register.js';
import 'monaco-editor/languages/definitions/hcl/register.js';
import 'monaco-editor/languages/definitions/html/register.js';
import 'monaco-editor/languages/definitions/ini/register.js';
import 'monaco-editor/languages/definitions/java/register.js';
import 'monaco-editor/languages/definitions/javascript/register.js';
import 'monaco-editor/languages/definitions/kotlin/register.js';
import 'monaco-editor/languages/definitions/less/register.js';
import 'monaco-editor/languages/definitions/lua/register.js';
import 'monaco-editor/languages/definitions/markdown/register.js';
import 'monaco-editor/languages/definitions/mysql/register.js';
import 'monaco-editor/languages/definitions/objective-c/register.js';
import 'monaco-editor/languages/definitions/perl/register.js';
import 'monaco-editor/languages/definitions/pgsql/register.js';
import 'monaco-editor/languages/definitions/php/register.js';
import 'monaco-editor/languages/definitions/powershell/register.js';
import 'monaco-editor/languages/definitions/protobuf/register.js';
import 'monaco-editor/languages/definitions/python/register.js';
import 'monaco-editor/languages/definitions/r/register.js';
import 'monaco-editor/languages/definitions/ruby/register.js';
import 'monaco-editor/languages/definitions/rust/register.js';
import 'monaco-editor/languages/definitions/scss/register.js';
import 'monaco-editor/languages/definitions/shell/register.js';
import 'monaco-editor/languages/definitions/sql/register.js';
import 'monaco-editor/languages/definitions/swift/register.js';
import 'monaco-editor/languages/definitions/systemverilog/register.js';
import 'monaco-editor/languages/definitions/vb/register.js';
import 'monaco-editor/languages/definitions/xml/register.js';
import 'monaco-editor/languages/definitions/yaml/register.js';
import 'monaco-editor/languages/features/json/register.js';
import 'monaco-editor/languages/features/typescript/register.js';
import 'monaco-editor/editor/contrib/documentSymbols/browser/outlineModel.js';
import 'monaco-editor/editor/contrib/codelens/browser/codeLensCache.js';
import 'monaco-editor/editor/contrib/inlayHints/browser/inlayHintsController.js';
import 'monaco-editor/editor/contrib/suggest/browser/suggestMemory.js';
import 'monaco-editor/editor/common/services/treeViewsDndService.js';
import 'monaco-editor/platform/actionWidget/browser/actionWidget.js';

import editorWorker from '../../node_modules/monaco-editor/esm/vs/editor/editor.worker.js?worker';
import jsonWorker from '../../node_modules/monaco-editor/esm/vs/language/json/json.worker.js?worker';
import tsWorker from '../../node_modules/monaco-editor/esm/vs/language/typescript/ts.worker.js?worker';
import { getAppThemeMode } from './theme.ts';
import { LANGUAGE_BY_EXTENSION, resolveLanguageFromPath } from './editorLanguage.ts';

export { LANGUAGE_BY_EXTENSION, resolveLanguageFromPath };

// 服务器运维场景的自定义 Monarch 语言（Monaco 未内置 nginx / Debian 源列表）
monaco.languages.register({ id: 'nginx' });
monaco.languages.setMonarchTokensProvider('nginx', {
  tokenizer: {
    root: [
      [/#.*$/, 'comment'],
      [/\b(?:http|server|location|upstream|events|stream|if|include|listen|server_name|root|index|proxy_pass|proxy_set_header|rewrite|return|ssl_certificate|ssl_certificate_key|access_log|error_log|try_files|resolver|worker_processes)\b/, 'keyword'],
      [/\$[A-Za-z0-9_]+/, 'variable'],
      [/"(?:[^"\\]|\\.)*"/, 'string'],
      [/'(?:[^'\\]|\\.)*'/, 'string'],
      [/\b\d+(?:\.\d+)?[kKmMgG]?\b/, 'number'],
      [/[{};]/, 'delimiter'],
    ],
  },
});

monaco.languages.register({ id: 'debian-sources' });
monaco.languages.setMonarchTokensProvider('debian-sources', {
  tokenizer: {
    root: [
      [/#.*$/, 'comment'],
      [/\b(?:deb-src|deb)\b/, 'keyword'],
      [/\b(?:https?|ftp):\/\/\S+/, 'string'],
      [/\b[a-z-]+=/, 'attribute'],
    ],
  },
});

let monacoConfigured = false;

function createMonacoWorker(kind: 'editor' | 'json' | 'ts'): Worker {
  if (import.meta.env.DEV) {
    return new Worker(`/node_modules/.cache/monaco-workers/${kind}.worker.js`);
  }
  if (kind === 'json') {
    return new jsonWorker();
  }
  if (kind === 'ts') {
    return new tsWorker();
  }
  return new editorWorker();
}

export function ensureMonacoConfigured() {
  if (monacoConfigured || typeof globalThis === 'undefined') {
    return;
  }
  globalThis.MonacoEnvironment = {
    getWorker(_workerId: string, label: string): Worker {
      if (label === 'json') {
        return createMonacoWorker('json');
      }
      if (label === 'typescript' || label === 'javascript') {
        return createMonacoWorker('ts');
      }
      return createMonacoWorker('editor');
    },
  };
  monacoConfigured = true;
}

export function normalizeText(value: unknown) {
  return String(value || '').replace(/\r\n/g, '\n');
}

export function resolveMonacoThemeName() {
  return getAppThemeMode() === 'light' ? 'vs' : 'vs-dark';
}

export { monaco };
