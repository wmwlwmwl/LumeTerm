import { useMemo, useSyncExternalStore } from 'react';

// Compose 操作可能因为拉取镜像持续较久，而且页签切换会卸载组件。
// 把“进行中”状态放在模块级，返回页面后仍能看到转圈，也能拦住重复点击。

type Listener = () => void;

const pendingBySession = new Map<string, Set<string>>();
const listRevisionBySession = new Map<string, number>();
const projectRevisionByKey = new Map<string, number>();
const listeners = new Set<Listener>();

export interface PendingDockerComposeRecord {
  name: string;
  dir: string;
  content: string;
}

// 新建 Compose 时文件已写入但位置登记失败，需要在组件卸载/弹窗关闭后仍保留补登记快照。
// 仅保存在当前前端进程内，不上传草稿；同名再次失败会以最新快照替换。
const recordRetryBySession = new Map<string, Map<string, PendingDockerComposeRecord>>();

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

export function dockerComposeRevisionSnapshot(sessionId: string): number {
  return listRevisionBySession.get(sessionId) || 0;
}

function projectRevisionKey(sessionId: string, projectName: string): string {
  return `${sessionId}\u0000${projectName}`;
}

export function dockerComposeProjectRevisionSnapshot(sessionId: string, projectName: string): number {
  return projectRevisionByKey.get(projectRevisionKey(sessionId, projectName)) || 0;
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

// 列表 revision：仅在某个项目的 Compose 操作真正改变了状态后递增，
// 当前挂载的 Compose 列表借此重新拉取。单纯 release busy（取消确认、失败）
// 不会触发重载，避免清空用户未保存的草稿。
export function useDockerComposeRevision(sessionId: string): number {
  return useSyncExternalStore(
    subscribeDockerComposeActions,
    () => dockerComposeRevisionSnapshot(sessionId),
    () => 0,
  );
}

// 项目 revision：详情弹窗只订阅自己项目的变更，别的项目完成操作不会
// 触发当前详情 reload；仍由详情自行判断 dirty/saving 状态。
export function useDockerComposeProjectRevision(sessionId: string, projectName: string): number {
  return useSyncExternalStore(
    subscribeDockerComposeActions,
    () => dockerComposeProjectRevisionSnapshot(sessionId, projectName),
    () => 0,
  );
}

// 只有确认某项目状态已经发生变化（操作成功或已实际执行）后才调用。
// 返回新 revision，供已经自行刷新完成的发起组件同步 seen 值以跳过重复加载。
export function markDockerComposeChanged(
  sessionId: string,
  projectName: string,
): { listRevision: number; projectRevision: number } {
  const listRevision = (listRevisionBySession.get(sessionId) || 0) + 1;
  listRevisionBySession.set(sessionId, listRevision);
  let projectRevision = 0;
  if (projectName) {
    const key = projectRevisionKey(sessionId, projectName);
    projectRevision = (projectRevisionByKey.get(key) || 0) + 1;
    projectRevisionByKey.set(key, projectRevision);
  }
  notify();
  return { listRevision, projectRevision };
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
    // 只释放本次 begin 创建的 Set；clear 后重新 begin 会建立新 Set，
    // 旧操作的 release 不能删除新操作的 busy 标记（ABA）。
    if (namesOf(sessionId) === names) {
      names.delete(key);
      if (names.size === 0) pendingBySession.delete(sessionId);
    }
    notify();
  };
}

export function clearDockerComposeActions(sessionId: string): void {
  if (!pendingBySession.delete(sessionId)) return;
  notify();
}

export function savePendingDockerComposeRecord(sessionId: string, record: PendingDockerComposeRecord): void {
  let records = recordRetryBySession.get(sessionId);
  if (!records) {
    records = new Map();
    recordRetryBySession.set(sessionId, records);
  }
  // 重新插入让最近失败的项目成为下一次打开表单时恢复的首选。
  records.delete(record.name);
  records.set(record.name, { ...record });
}

// 当前前端进程内最近一次待补登记的项目快照；没有时返回 null。
export function latestPendingDockerComposeRecord(sessionId: string): PendingDockerComposeRecord | null {
  const records = recordRetryBySession.get(sessionId);
  if (!records || records.size === 0) return null;
  let latest: PendingDockerComposeRecord | null = null;
  for (const record of records.values()) latest = record;
  return latest ? { ...latest } : null;
}

export function clearPendingDockerComposeRecord(sessionId: string, name: string): void {
  const records = recordRetryBySession.get(sessionId);
  if (!records) return;
  records.delete(name);
  if (records.size === 0) recordRetryBySession.delete(sessionId);
}
