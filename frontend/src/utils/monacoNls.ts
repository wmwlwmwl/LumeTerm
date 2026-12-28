// Monaco 界面语言包：跟随软件设置的语言，在 Monaco 首次加载前按需拉取。
// 说明：Monaco 的 NLS 文案在模块求值时就已确定；已加载过 Monaco 后再切换语言，
// 需要下次启动软件才能生效（首次打开编辑器前切换则直接使用新语言）。
type MonacoLocale =
  | 'cs'
  | 'de'
  | 'es'
  | 'fr'
  | 'it'
  | 'ja'
  | 'ko'
  | 'pl'
  | 'pt-br'
  | 'ru'
  | 'tr'
  | 'zh-cn'
  | 'zh-tw';

const LOCALE_BY_APP_LANGUAGE: Record<string, MonacoLocale> = {
  cs: 'cs',
  de: 'de',
  es: 'es',
  fr: 'fr',
  it: 'it',
  'ja-JP': 'ja',
  'ko-KR': 'ko',
  pl: 'pl',
  'pt-BR': 'pt-br',
  ru: 'ru',
  tr: 'tr',
  'zh-CN': 'zh-cn',
  'zh-TW': 'zh-tw',
  'zh-HK': 'zh-tw',
  'zh-MO': 'zh-tw',
  'zh-Hant': 'zh-tw',
};

const LOCALE_LOADERS: Record<MonacoLocale, () => Promise<unknown>> = {
  cs: () => import('monaco-editor/nls/lang/cs.js'),
  de: () => import('monaco-editor/nls/lang/de.js'),
  es: () => import('monaco-editor/nls/lang/es.js'),
  fr: () => import('monaco-editor/nls/lang/fr.js'),
  it: () => import('monaco-editor/nls/lang/it.js'),
  ja: () => import('monaco-editor/nls/lang/ja.js'),
  ko: () => import('monaco-editor/nls/lang/ko.js'),
  pl: () => import('monaco-editor/nls/lang/pl.js'),
  'pt-br': () => import('monaco-editor/nls/lang/pt-br.js'),
  ru: () => import('monaco-editor/nls/lang/ru.js'),
  tr: () => import('monaco-editor/nls/lang/tr.js'),
  'zh-cn': () => import('monaco-editor/nls/lang/zh-cn.js'),
  'zh-tw': () => import('monaco-editor/nls/lang/zh-tw.js'),
};

let nlsPromise: Promise<void> | null = null;
let loadedLocale: MonacoLocale | null = null;

/** 加载与当前应用语言匹配的 Monaco 语言包；不支持的语言回退英文（Monaco 默认）。 */
export function ensureMonacoNls(): Promise<void> {
  if (nlsPromise) return nlsPromise;
  let appLanguage = 'zh-CN';
  try {
    appLanguage = localStorage.getItem('appLanguage') || appLanguage;
  } catch (_) { /* 读取失败时按默认中文处理 */ }
  const locale = LOCALE_BY_APP_LANGUAGE[appLanguage] ?? null;
  loadedLocale = locale;
  nlsPromise = locale
    ? LOCALE_LOADERS[locale]().then(() => undefined).catch(() => undefined)
    : Promise.resolve();
  return nlsPromise;
}

/**
 * 应用语言切换后，Monaco 文案是否需要等下次启动才能生效。
 * Monaco 文案在模块加载时确定，已加载过 Monaco 后无法原地切换语言。
 */
export function monacoLanguageNeedsRestart(appLanguage: string): boolean {
  if (!nlsPromise) return false;
  return loadedLocale !== (LOCALE_BY_APP_LANGUAGE[appLanguage] ?? null);
}
