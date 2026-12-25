import { useCallback, useEffect } from 'react';
import { Window } from '@wailsio/runtime';
import useIsWindowMaximized, { refreshWindowMaximized } from './useIsWindowMaximized.ts';

interface SavedWindowSize {
  w: number;
  h: number;
  maximized: boolean;
}

/** 双击顶栏/遮罩拖动条切换最大化：记住还原尺寸 → 切换 → 刷新共享最大化状态 */
export async function toggleWindowMaximise(): Promise<void> {
  try {
    if (shouldRememberWindowSize()) {
      const [size, maximized] = await Promise.all([Window.Size(), Window.IsMaximised()]);
      if (!maximized && size?.width > 100 && size?.height > 100) {
        localStorage.setItem('windowSize', JSON.stringify({ w: size.width, h: size.height, maximized: true }));
      }
    }
  } catch { }
  void Window.ToggleMaximise().catch(() => {});
  // 切换后稍候刷新共享最大化状态，驱动热区层显隐
  setTimeout(() => refreshWindowMaximized(), 100);
}

export default function useWindowState(): () => Promise<void> {
  // 最大化状态来自共享单例轮询，避免多处各自 setInterval 调 Wails IPC
  const maximized = useIsWindowMaximized();

  // 最大化时禁用边缘缩放，还原后恢复
  useEffect(() => {
    void Window.SetResizable(!maximized).catch(() => {});
  }, [maximized]);

  useEffect(() => {
    if (!shouldRememberWindowSize()) return undefined;
    const saved = readSavedWindowSize();
    if (!saved) return undefined;
    const frame = window.requestAnimationFrame(async () => {
      try {
        await Window.SetSize(saved.w, saved.h);
        if (saved.maximized) await Window.Maximise();
      } catch { }
    });
    return () => window.cancelAnimationFrame(frame);
  }, []);

  useEffect(() => {
    if (!shouldRememberWindowSize()) return undefined;
    const saved = readSavedWindowSize();
    let lastW = saved && saved.w > 100 ? saved.w : 0;
    let lastH = saved && saved.h > 100 ? saved.h : 0;
    let lastMaximized: boolean | null = null;
    let debounceTimer = 0;

    const persist = async () => {
      try {
        const [size, maximized] = await Promise.all([Window.Size(), Window.IsMaximised()]);
        if (maximized) {
          if (lastMaximized === true) return;
          lastMaximized = true;
          const w = lastW > 100 ? lastW : size?.width;
          const h = lastH > 100 ? lastH : size?.height;
          if (w > 100 && h > 100) {
            localStorage.setItem('windowSize', JSON.stringify({ w, h, maximized: true }));
          }
          return;
        }
        if (size?.width > 100 && size?.height > 100
          && (size.width !== lastW || size.height !== lastH || lastMaximized !== false)) {
          lastW = size.width;
          lastH = size.height;
          lastMaximized = false;
          localStorage.setItem('windowSize', JSON.stringify({ w: size.width, h: size.height, maximized: false }));
        }
      } catch { }
    };

    const onResize = () => {
      window.clearTimeout(debounceTimer);
      debounceTimer = window.setTimeout(persist, 150);
    };
    window.addEventListener('resize', onResize);
    const interval = window.setInterval(persist, 2000);
    return () => {
      window.clearTimeout(debounceTimer);
      window.removeEventListener('resize', onResize);
      window.clearInterval(interval);
    };
  }, []);

  return useCallback(() => toggleWindowMaximise(), []);
}

function shouldRememberWindowSize(): boolean {
  return typeof localStorage !== 'undefined'
    && localStorage.getItem('rememberWindowSize') !== 'false';
}

function readSavedWindowSize(): SavedWindowSize | null {
  try {
    const parsed = JSON.parse(localStorage.getItem('windowSize') || 'null') as unknown;
    const saved = parsed as SavedWindowSize | null;
    return saved && saved.w > 100 && saved.h > 100 ? saved : null;
  } catch {
    return null;
  }
}
