import { Browser } from '@wailsio/runtime';

/** 打开外部链接：优先 Wails 原生 Browser.OpenURL，纯浏览器 dev 下回退 window.open。 */
export function openExternalUrl(url: string): Promise<void> {
  return Browser.OpenURL(url).catch((err) => {
    console.warn('[openExternalUrl] Browser.OpenURL failed, falling back to window.open:', err);
    window.open(url, '_blank', 'noopener,noreferrer');
  });
}
