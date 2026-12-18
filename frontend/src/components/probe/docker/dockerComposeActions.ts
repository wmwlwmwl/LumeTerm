import { useMemo, useSyncExternalStore } from 'react';

// Compose 操作可能因为拉取镜像持续较久，而且页签切换会卸载组件。
// 把“进行中”状态放在模块级，返回页面后仍能看到转圈，也能拦住重复点击。

type Listener = () => void;

const pendingBySession = new Map<string, Set<string>>();
const listeners = new Set<Listener>();

function notify(): void {
  for (const listener of listeners) listener();
}

function namesOf(sessionId: string): Set<string> | undefined {
  return pendingBySession.get(sessionId);
}

function snapshotOf(sessionId: string): string {
  const names = namesOf(sessionId);
  if (!names || names.size === 0) return '';
  return Array.from(names).sort().join('\u0000');
}

export function subscribeDockerComposeActions(listener: Listener): () => void {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export function dockerComposeActionsSnapshot(sessionId: string): string {
  return snapshotOf(sessionId);
}

export function dockerComposeActionsServerSnapshot(): string {
  return '';
}

export function useDockerComposeActionNames(sessionId: string): Set<string> {
  const snapshot = useSyncExternalStore(
    subscribeDockerComposeActions,
    () => dockerComposeActionsSnapshot(sessionId),
    dockerComposeActionsServerSnapshot,
  );
  return useMemo(() => new Set(snapshot ? snapshot.split('\u0000') : []), [snapshot]);
}

export function beginDockerComposeAction(sessionId: string, name: string): (() => void) | null {
  const key = name || '*';
  let names = namesOf(sessionId);
  if (!names) {
    names = new Set();
    pendingBySession.set(sessionId, names);
  }
  if (names.has(key)) return null;
  names.add(key);
  notify();
  let released = false;
  return () => {
    if (released) return;
    released = true;
    const current = namesOf(sessionId);
    if (!current) return;
    current.delete(key);
    if (current.size === 0) pendingBySession.delete(sessionId);
    notify();
  };
}

export function clearDockerComposeActions(sessionId: string): void {
  if (!pendingBySession.delete(sessionId)) return;
  notify();
}

