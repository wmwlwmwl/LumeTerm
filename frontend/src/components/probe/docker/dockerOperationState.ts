import { useSyncExternalStore } from 'react';

// 与后端 dockerOperationMutates 保持一致。变更操作统一登记到模块级 pending，
// 这样切页签、切引擎导致组件卸载时也不会丢失“正在执行”的保护。
const MUTATING_ACTIONS = new Set([
  'container.start', 'container.stop', 'container.restart', 'container.pause', 'container.unpause', 'container.kill',
  'container.rename', 'container.remove', 'container.prune', 'container.create', 'container.update',
  'image.pull', 'image.remove', 'image.prune', 'image.export', 'image.import',
  'network.create', 'network.remove', 'network.prune',
  'volume.create', 'volume.remove', 'volume.prune',
  'compose.save', 'compose.up', 'compose.down', 'compose.remove',
  'registry.save',
]);

export function isMutatingDockerOperation(action: string): boolean {
  return MUTATING_ACTIONS.has(action);
}

const pendingBySession = new Map<string, number>();
const revisionBySession = new Map<string, number>();
const listeners = new Set<() => void>();

function notify(): void {
  listeners.forEach((listener) => listener());
}

function snapshotOf(sessionId: string): number {
  return pendingBySession.get(sessionId) || 0;
}

export function subscribeDockerOperations(listener: () => void): () => void {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}

export function dockerOperationPendingSnapshot(sessionId: string): number {
  return snapshotOf(sessionId);
}

export function dockerOperationRevisionSnapshot(sessionId: string): number {
  return revisionBySession.get(sessionId) || 0;
}

export function useDockerOperationPending(sessionId: string): boolean {
  return useSyncExternalStore(
    subscribeDockerOperations,
    () => dockerOperationPendingSnapshot(sessionId) > 0,
    () => false,
  );
}

// 每次变更请求结束（无论成功或部分失败）都递增。页签卸载期间完成的旧操作
// 仍会通知重新挂载的实例刷新，不能依赖已卸载组件的 reload 回调。
export function useDockerOperationRevision(sessionId: string): number {
  return useSyncExternalStore(
    subscribeDockerOperations,
    () => dockerOperationRevisionSnapshot(sessionId),
    () => 0,
  );
}

// 只有远端变更请求本身计入 pending；确认框阶段由各操作自己的 busy 标志处理。
export async function withDockerOperationPending<T>(
  sessionId: string,
  action: string,
  run: () => Promise<T>,
): Promise<T> {
  if (!sessionId || !isMutatingDockerOperation(action)) return run();
  pendingBySession.set(sessionId, snapshotOf(sessionId) + 1);
  notify();
  try {
    return await run();
  } finally {
    const next = snapshotOf(sessionId) - 1;
    if (next > 0) {
      pendingBySession.set(sessionId, next);
    } else {
      pendingBySession.delete(sessionId);
    }
    revisionBySession.set(sessionId, dockerOperationRevisionSnapshot(sessionId) + 1);
    notify();
  }
}
