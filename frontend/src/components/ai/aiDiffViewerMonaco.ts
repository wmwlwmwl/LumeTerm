import {
  ensureMonacoConfigured,
  monaco,
  normalizeText,
  resolveLanguageFromPath,
  resolveMonacoThemeName,
} from '../../utils/monacoSetup.ts';

export {
  ensureMonacoConfigured,
  monaco,
  normalizeText,
  resolveLanguageFromPath,
  resolveMonacoThemeName,
};
export { LANGUAGE_BY_EXTENSION } from '../../utils/monacoSetup.ts';

export const DIFF_EDITOR_BASE_OPTIONS: monaco.editor.IDiffEditorConstructionOptions & { tabSize?: number } = {
  automaticLayout: true,
  readOnly: true,
  domReadOnly: true,
  originalEditable: false,
  renderSideBySide: true,
  useInlineViewWhenSpaceIsLimited: false,
  enableSplitViewResizing: true,
  renderIndicators: true,
  renderOverviewRuler: true,
  renderMarginRevertIcon: false,
  diffAlgorithm: 'advanced',
  ignoreTrimWhitespace: false,
  minimap: { enabled: false },
  glyphMargin: false,
  folding: false,
  lineNumbers: 'on',
  lineNumbersMinChars: 4,
  lineDecorationsWidth: 10,
  scrollBeyondLastLine: false,
  roundedSelection: false,
  overviewRulerBorder: false,
  wordWrap: 'off',
  renderWhitespace: 'selection',
  fontFamily: 'var(--font-mono)',
  fontSize: 12,
  lineHeight: 20,
  tabSize: 2,
  padding: { top: 8, bottom: 8 },
  smoothScrolling: true,
  stickyScroll: { enabled: false },
  guides: { indentation: false, bracketPairs: false },
  bracketPairColorization: { enabled: false },
  hideUnchangedRegions: {
    enabled: false,
    contextLineCount: 4,
    minimumLineCount: 2,
    revealLineCount: 4,
  },
};

export function buildModelPath(path: string, reviewId: string, index: number, side: string) {
  const normalizedPath = String(path || '').trim().replace(/\\/g, '/').replace(/^\/+/, '');
  const fallbackPath = `review-${reviewId || 'current'}-${index || 0}.txt`;
  const relativePath = normalizedPath || fallbackPath;
  const encodedPath = relativePath.split('/').filter(Boolean).map((segment) => encodeURIComponent(segment)).join('/');
  return `file:///ai-change-review/${encodeURIComponent(String(reviewId || 'current'))}/${index || 0}/${side}/${encodedPath}`;
}
