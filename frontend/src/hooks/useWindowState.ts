import { useCallback, useEffect } from 'react';
import { System, Window } from '@wailsio/runtime';
import * as AppGo from '../../bindings/lumeterm/internal/wailsapp/app';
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

  // 最大化时禁用边缘缩放，还原后恢复。
  // Linux GTK4 下在最大化状态调用 SetResizable(false) 会把窗口尺寸锁定为当前尺寸，
  // 导致最大化仍停留在还原尺寸且无法再次最大化；Linux 下保持 resizable 为 true，
  // 由 WindowResizeBorders 在最大化时隐藏热区来禁止边缘缩放。
  useEffect(() => {
    if (System.IsLinux()) return;
    void Window.SetResizable(!maximized).catch(() => {});
  }, [maximized]);

  // 窗口由 Go 侧隐藏创建：SetSize/Show/Maximise 在一次主线程调用内连续执行，
  // 避免先闪默认/还原尺寸；不用 rAF，隐藏窗口的 rAF 会被 WebView 暂停。
  useEffect(() => {
    let cancelled = false;
    const saved = shouldRememberWindowSize() ? readSavedWindowSize() : null;
    void AppGo.RestoreMainWindow(saved?.w ?? 0, saved?.h ?? 0, Boolean(saved?.maximized)).catch(() => {
      if (!cancelled) void Window.Show().catch(() => {});
    });
    return () => { cancelled = true; };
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
