import { useSyncExternalStore } from 'react';
import { Events, Window } from '@wailsio/runtime';

let maximized = false;
let started = false;
let refCount = 0;
let resizeDebounce = 0;
let cleanup: (() => void) | null = null;
const listeners = new Set<() => void>();

function setMaximized(next: boolean): void {
  if (next === maximized) return;
  maximized = next;
  listeners.forEach((listener) => listener());
}

async function poll(): Promise<void> {
  try {
    setMaximized(await Window.IsMaximised());
  } catch { /* wails runtime 未就绪时静默，等待事件或下轮查询 */ }
}

function onWindowResize(): void {
  // 拖拽缩放过程中 resize 高频触发，防抖后再查询
  window.clearTimeout(resizeDebounce);
  resizeDebounce = window.setTimeout(() => void poll(), 120);
}

const MAXIMISE_EVENTS = ['windows:WindowMaximise', 'mac:WindowMaximise', 'common:WindowMaximise'];
const UNMAXIMISE_EVENTS = ['windows:WindowUnMaximise', 'mac:WindowUnMaximise', 'common:WindowUnMaximise'];
const RESTORE_EVENTS = ['windows:WindowRestore', 'common:WindowRestore'];
const RESIZE_EVENTS = ['windows:WindowDidResize', 'mac:WindowDidResize', 'linux:WindowDidResize', 'common:WindowDidResize'];

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  refCount += 1;
  if (!started) {
    started = true;
    void poll();
    const offs: Array<() => void> = [];
    MAXIMISE_EVENTS.forEach((name) => offs.push(Events.On(name, () => setMaximized(true))));
    UNMAXIMISE_EVENTS.forEach((name) => offs.push(Events.On(name, () => setMaximized(false))));
    RESTORE_EVENTS.forEach((name) => offs.push(Events.On(name, () => setMaximized(false))));
    RESIZE_EVENTS.forEach((name) => offs.push(Events.On(name, onWindowResize)));
    window.addEventListener('resize', onWindowResize);
    cleanup = () => {
      offs.forEach((off) => off?.());
      window.removeEventListener('resize', onWindowResize);
    };
  }
  return () => {
    listeners.delete(listener);
    refCount -= 1;
    if (refCount <= 0 && started) {
      started = false;
      window.clearTimeout(resizeDebounce);
      cleanup?.();
      cleanup = null;
    }
  };
}

/** 窗口最大化状态（全局单例，订阅 Wails 原生窗口事件，resize 时防抖兜底查询） */
export default function useIsWindowMaximized(): boolean {
  return useSyncExternalStore(subscribe, () => maximized);
}

/** 立即刷新一次最大化状态（如最大化/还原切换后） */
export function refreshWindowMaximized(): void {
  void poll();
}
