export type DockerComposeState =
  | 'running'
  | 'partial'
  | 'paused'
  | 'restarting'
  | 'transitioning'
  | 'stopped'
  | 'unbuilt'
  | 'unknown';

type ComposeContainerState = { State?: string };

const STOPPED_STATES = new Set(['exited', 'dead', 'created', 'stopped']);

function normalizedState(row: ComposeContainerState): string {
  return String(row.State || '').toLowerCase();
}

export function dockerComposeState(
  containers: ComposeContainerState[],
  rawStatus?: string,
  containersKnown = true,
): DockerComposeState {
  if (!containersKnown) return 'unknown';
  const total = containers.length;
  const running = containers.filter((row) => normalizedState(row) === 'running').length;
  if (total === 0) {
    const status = String(rawStatus || '').toLowerCase();
    return status.includes('exited') || status.includes('stopped') ? 'stopped' : 'unbuilt';
  }
  if (running === total) return 'running';
  if (running > 0) return 'partial';
  const states = containers.map(normalizedState);
  if (states.every((state) => STOPPED_STATES.has(state))) return 'stopped';
  if (states.some((state) => state === 'paused' || state === 'pausing')) return 'paused';
  if (states.some((state) => state === 'restarting')) return 'restarting';
  // removing 等过渡状态既不是 running 也不是 stopped，不能伪装成可启动的已停止项目。
  return 'transitioning';
}

// 外部项目只允许在容器确实静止（exited/dead/created/stopped）时编辑配置。
// paused/restarting 等状态虽然不算 running，但容器并未真正停止，不能放行保存。
export function dockerComposeStoppedForEdit(
  containers: ComposeContainerState[],
  rawStatus?: string,
  containersKnown = true,
): boolean {
  if (!containersKnown) return false;
  const notStopped = (state: unknown) => {
    const normalized = String(state || '').toLowerCase();
    return !STOPPED_STATES.has(normalized);
  };
  if (containers.some((row) => notStopped(row.State))) return false;
  if (containers.length > 0) return true;
  const status = String(rawStatus || '').trim();
  if (!status) return false;
  const entries = status.split(/[\s,]+/).filter(Boolean);
  for (const entry of entries) {
    const match = entry.match(/^([a-z]+)\((\d+)\)$/i);
    if (!match) return false;
    if (!STOPPED_STATES.has(match[1].toLowerCase())) return false;
  }
  return entries.length > 0;
}

type ComposeStatusRow = { Name?: string; Path?: string; Status?: string; ConfigConflict?: boolean };

// 详情弹窗打开时保存的状态是快照：在弹窗内停止项目后容器列表会刷新，但快照不会。
// 列表刷新出同名同目录的最新行时以列表状态为准，让“停止后编辑外部项目”立即生效；
// 列表里找不到该行或列表刷新失败时保留原快照，未知状态仍由 dockerComposeStoppedForEdit 拒绝。
export function dockerComposeDetailStatus(
  rows: ComposeStatusRow[],
  detail: { name: string; path: string; status?: string } | null,
): string | undefined {
  if (!detail) return undefined;
  const trimDir = (value: unknown) => String(value || '').replace(/\/+$/, '');
  const path = trimDir(detail.path);
  const row = rows.find((item) => String(item.Name || '') === detail.name && trimDir(item.Path) === path);
  return row ? String(row.Status || '') : detail.status;
}

// Podman 标签回退发现冲突后会把外部项目行的 Path 清空并设置 ConfigConflict。详情弹窗
// 可能早在冲突出现前就已打开并保存了旧路径，因此要按“同名 + 原路径或冲突行的空路径”
// 重新匹配当前列表，不能只信任打开弹窗时的快照。
export function dockerComposeDetailConfigConflict(
  rows: ComposeStatusRow[],
  detail: { name: string; path: string } | null,
  previouslyObserved = false,
): boolean {
  if (!detail) return false;
  const trimDir = (value: unknown) => String(value || '').replace(/\/+$/, '');
  const path = trimDir(detail.path);
  let matched = false;
  for (const item of rows) {
    if (String(item.Name || '') !== detail.name) continue;
    const rowPath = trimDir(item.Path);
    if (rowPath !== '' && path !== '' && rowPath !== path) continue;
    matched = true;
    if (item.ConfigConflict === true) return true;
  }
  // 已观察到冲突后，刷新失败可能把 rows 置空或暂时不返回该项目；只有拿到匹配行且明确
  // 不再冲突时才解除只读，不能在列表状态未知时恢复旧快照里的操作按钮。
  return previouslyObserved && !matched;
}
