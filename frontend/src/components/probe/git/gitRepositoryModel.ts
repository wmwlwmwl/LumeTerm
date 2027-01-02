export type GitFile = {
  status: string;
  file: string;
  paths?: string[];
  rowKey?: string;
  deletedPlaceholder?: boolean;
};

export type GitLog = {
  hash: string;
  shortHash: string;
  author: string;
  date: string;
  subject: string;
  files: GitFile[];
  rowKey?: string;
  deletedPlaceholder?: boolean;
};

type GitRowEffect = {
  effect: 'added' | 'changed' | 'removed';
  startedAt: number;
  durationMs: number;
};

export type GitRowDrawer = 'staged' | 'unstaged' | 'logs';

export type GitRowCleanup = {
  drawer: GitRowDrawer;
  rowKey: string;
  removePlaceholder: boolean;
};

export type GitVisualDiff = {
  stagedRows: GitFile[];
  unstagedRows: GitFile[];
  logRows: GitLog[];
  rowEffects: Record<string, GitRowEffect>;
  cleanup: GitRowCleanup[];
};

export type GitRepoState = {
  loading: boolean;
  busy: boolean;
  loaded: boolean;
  isRepository: boolean | null;
  error: string;
  /** 服务器连接通道被占满，刷新等操作暂时无法建立 exec 通道 */
  channelBusy: boolean;
  branchName: string;
  branches: string[];
  hasRemote: boolean;
  upstreamName: string;
  remoteSyncStatus: string;
  files: GitFile[];
  logs: GitLog[];
  stagedRows: GitFile[];
  unstagedRows: GitFile[];
  logRows: GitLog[];
  rowEffects: Record<string, GitRowEffect>;
  logsLoadFailed: boolean;
  commitMessage: string;
  stagedExpanded: boolean;
  unstagedExpanded: boolean;
  logsExpanded: boolean;
  expandedLogHash: string;
  selectedStaged: string[];
  selectedUnstaged: string[];
};

export type GitResult = {
  success?: boolean;
  output?: string;
  error?: string;
  exitCode?: number;
  timedOut?: boolean;
  channelBusy?: boolean;
};

export type GitSnapshotResult = {
  success?: boolean;
  error?: string;
  channelBusy?: boolean;
  isRepository?: boolean;
  checkOutput?: string;
  status?: string;
  statusFailed?: boolean;
  branch?: string;
  branches?: string[];
  remotes?: string;
  upstream?: string;
  head?: string;
  upstreamHead?: string;
  configLocal?: string;
  configGlobal?: string;
  logs?: string;
  logsFailed?: boolean;
};

export type GitTerminalCandidate = {
  sessionId: string;
  busy: boolean;
  cwd: string;
  current: boolean;
  recommended: boolean;
};

export type GitFileContentCacheEntry = {
  mtime: number;
  size: number;
  content: string;
};

type GitCommitActionMode = 'staged' | 'autostage' | 'disabled';

export const REPOSITORY_STORAGE_PREFIX = 'lumin.git.repository-paths.';
const GIT_AUTO_REFRESH_STORAGE_PREFIX = 'lumin.git.auto-refresh.';
export const GIT_ROW_EFFECT_DURATION_MS = 1200;
export const GIT_LOG_ARGS = ['log', '--name-status', '--pretty=format:%H%x1f%h%x1f%an%x1f%ad%x1f%s', '--date=format:%Y-%m-%d %H:%M', '-n', '200'];
export const CONFIRM_KEYS = {
  discard: 'skipGitDiscardConfirm',
  forcePush: 'skipGitForcePushConfirm',
  untrack: 'skipGitUntrackConfirm',
} as const;

export function createEmptyRepoState(): GitRepoState {
  return {
    loading: false,
    busy: false,
    loaded: false,
    isRepository: null,
    error: '',
    channelBusy: false,
    branchName: '',
    branches: [],
    hasRemote: false,
    upstreamName: '',
    remoteSyncStatus: 'no-remote',
    files: [],
    logs: [],
    stagedRows: [],
    unstagedRows: [],
    logRows: [],
    rowEffects: {},
    logsLoadFailed: false,
    commitMessage: '',
    stagedExpanded: true,
    unstagedExpanded: true,
    logsExpanded: true,
    expandedLogHash: '',
    selectedStaged: [],
    selectedUnstaged: [],
  };
}

export function normalizeRepositoryPaths(value: unknown): string[] {
  if (!Array.isArray(value)) {
    return [];
  }
  const seen = new Set<string>();
  return value
    .map((item) => typeof item === 'string' ? item.trim() : '')
    .filter((item) => {
      if (!item || seen.has(item)) {
        return false;
      }
      seen.add(item);
      return true;
    });
}

export function readRepositoryPaths(serverId: string): string[] {
  if (!serverId || typeof window === 'undefined') {
    return [];
  }
  try {
    return normalizeRepositoryPaths(JSON.parse(window.localStorage.getItem(`${REPOSITORY_STORAGE_PREFIX}${serverId}`) || '[]'));
  } catch {
    return [];
  }
}

function getGitAutoRefreshStorageKey(serverId: string, repoPath: string): string {
  return `${GIT_AUTO_REFRESH_STORAGE_PREFIX}${encodeURIComponent(serverId)}.${encodeURIComponent(repoPath)}`;
}

export function readGitAutoRefreshInterval(serverId: string, repoPath: string): string {
  if (typeof window === 'undefined') {
    return '0';
  }
  const value = Number(window.localStorage.getItem(getGitAutoRefreshStorageKey(serverId, repoPath)) || 0);
  return Number.isFinite(value) && value > 0 ? String(Math.floor(value)) : '0';
}

export function writeGitAutoRefreshInterval(serverId: string, repoPath: string, value: string): void {
  if (typeof window === 'undefined') {
    return;
  }
  const next = Number(value);
  if (!Number.isFinite(next) || next <= 0) {
    window.localStorage.removeItem(getGitAutoRefreshStorageKey(serverId, repoPath));
    return;
  }
  window.localStorage.setItem(getGitAutoRefreshStorageKey(serverId, repoPath), String(Math.floor(next)));
}

export function normalizeGitStatusPath(value: string): string {
  return String(value || '')
    .trim()
    .replace(/^"(.*)"$/, '$1')
    .replace(/\\"/g, '"')
    .replace(/\\\\/g, '\\');
}

export function getGitFilePaths(file: GitFile): string[] {
  const paths = Array.isArray(file.paths) && file.paths.length > 0
    ? file.paths
    : [file.file];
  return Array.from(new Set(paths.map(normalizeGitStatusPath).filter(Boolean)));
}

export function parseStatusOutput(output: string): GitFile[] {
  return String(output || '')
    .split(/\r?\n/)
    .filter((line) => line.trim())
    .map((line) => {
      const rawFile = line.slice(3).trim();
      const paths = rawFile.includes(' -> ')
        ? rawFile.split(' -> ').map(normalizeGitStatusPath).filter(Boolean)
        : [normalizeGitStatusPath(rawFile)].filter(Boolean);
      return {
        status: line.slice(0, 2),
        file: paths.join(' -> '),
        paths,
      };
    })
    .filter((item) => item.file);
}

function getGitFileIdentity(file: GitFile): string {
  return getGitFilePaths(file).join(' -> ') || String(file.file || '');
}

function getGitFileRowKey(drawer: Exclude<GitRowDrawer, 'logs'>, file: GitFile): string {
  return `${drawer}:${getGitFileIdentity(file)}`;
}

function getGitLogRowKey(log: GitLog): string {
  return `logs:${String(log.hash || '').trim() || `${log.subject}:${log.date}`}`;
}

function isGitDeletedPlaceholder(item: GitFile | GitLog): boolean {
  return item.deletedPlaceholder === true;
}

function areGitFilesEqual(previous: GitFile, next: GitFile): boolean {
  return previous.status === next.status
    && previous.file === next.file
    && JSON.stringify(previous.paths || []) === JSON.stringify(next.paths || []);
}

function areGitLogsEqual(previous: GitLog, next: GitLog): boolean {
  return previous.hash === next.hash
    && previous.shortHash === next.shortHash
    && previous.author === next.author
    && previous.date === next.date
    && previous.subject === next.subject
    && JSON.stringify(previous.files || []) === JSON.stringify(next.files || []);
}

function buildGitFileDrawerRows(drawer: Exclude<GitRowDrawer, 'logs'>, previousRows: GitFile[], nextItems: GitFile[], now: number) {
  const previousItems = (Array.isArray(previousRows) ? previousRows : []).filter((item) => !isGitDeletedPlaceholder(item));
  const previousPlaceholders = (Array.isArray(previousRows) ? previousRows : []).filter((item) => isGitDeletedPlaceholder(item));
  const normalizedItems: GitFile[] = (Array.isArray(nextItems) ? nextItems : []).map((item) => ({
    ...item,
    rowKey: getGitFileRowKey(drawer, item),
    deletedPlaceholder: false,
  }));
  const previousByIdentity = new Map(previousItems.map((item) => [getGitFileIdentity(item), item]));
  const nextIdentities = new Set(normalizedItems.map(getGitFileIdentity));
  const rowEffects: Record<string, GitRowEffect> = {};
  const cleanup: GitRowCleanup[] = [];
  normalizedItems.forEach((item) => {
    const rowKey = item.rowKey || getGitFileRowKey(drawer, item);
    const previous = previousByIdentity.get(getGitFileIdentity(item));
    if (!previous) {
      rowEffects[rowKey] = { effect: 'added', startedAt: now, durationMs: GIT_ROW_EFFECT_DURATION_MS };
      cleanup.push({ drawer, rowKey, removePlaceholder: false });
    } else if (!areGitFilesEqual(previous, item)) {
      rowEffects[rowKey] = { effect: 'changed', startedAt: now, durationMs: GIT_ROW_EFFECT_DURATION_MS };
      cleanup.push({ drawer, rowKey, removePlaceholder: false });
    }
  });
  previousItems.forEach((item) => {
    const identity = getGitFileIdentity(item);
    if (nextIdentities.has(identity)) {
      return;
    }
    const rowKey = `${drawer}:removed:${identity}`;
    const existingPlaceholder = previousPlaceholders.find((entry) => entry.rowKey === rowKey);
    normalizedItems.push(existingPlaceholder || {
      ...item,
      rowKey,
      deletedPlaceholder: true,
    });
    if (!existingPlaceholder) {
      rowEffects[rowKey] = { effect: 'removed', startedAt: now, durationMs: GIT_ROW_EFFECT_DURATION_MS };
      cleanup.push({ drawer, rowKey, removePlaceholder: true });
    }
  });
  return { rows: normalizedItems, rowEffects, cleanup };
}

function buildGitLogDrawerRows(previousRows: GitLog[], nextLogs: GitLog[], now: number) {
  const previousItems = (Array.isArray(previousRows) ? previousRows : []).filter((item) => !isGitDeletedPlaceholder(item));
  const previousPlaceholders = (Array.isArray(previousRows) ? previousRows : []).filter((item) => isGitDeletedPlaceholder(item));
  const normalizedItems: GitLog[] = (Array.isArray(nextLogs) ? nextLogs : []).map((item) => ({
    ...item,
    rowKey: getGitLogRowKey(item),
    deletedPlaceholder: false,
  }));
  const previousByHash = new Map(previousItems.map((item) => [item.hash, item]));
  const nextHashes = new Set(normalizedItems.map((item) => item.hash));
  const rowEffects: Record<string, GitRowEffect> = {};
  const cleanup: GitRowCleanup[] = [];
  normalizedItems.forEach((item) => {
    const rowKey = item.rowKey || getGitLogRowKey(item);
    const previous = previousByHash.get(item.hash);
    if (!previous) {
      rowEffects[rowKey] = { effect: 'added', startedAt: now, durationMs: GIT_ROW_EFFECT_DURATION_MS };
      cleanup.push({ drawer: 'logs', rowKey, removePlaceholder: false });
    } else if (!areGitLogsEqual(previous, item)) {
      rowEffects[rowKey] = { effect: 'changed', startedAt: now, durationMs: GIT_ROW_EFFECT_DURATION_MS };
      cleanup.push({ drawer: 'logs', rowKey, removePlaceholder: false });
    }
  });
  previousItems.forEach((item) => {
    if (nextHashes.has(item.hash)) {
      return;
    }
    const rowKey = `logs:removed:${item.hash}`;
    const existingPlaceholder = previousPlaceholders.find((entry) => entry.rowKey === rowKey);
    normalizedItems.push(existingPlaceholder || {
      ...item,
      rowKey,
      deletedPlaceholder: true,
    });
    if (!existingPlaceholder) {
      rowEffects[rowKey] = { effect: 'removed', startedAt: now, durationMs: GIT_ROW_EFFECT_DURATION_MS };
      cleanup.push({ drawer: 'logs', rowKey, removePlaceholder: true });
    }
  });
  return { rows: normalizedItems, rowEffects, cleanup };
}

export function buildGitInitialVisualRows(nextFiles: GitFile[], nextLogs: GitLog[]): GitVisualDiff {
  return {
    stagedRows: nextFiles.filter(isStagedFile).map((item) => ({ ...item, rowKey: getGitFileRowKey('staged', item) })),
    unstagedRows: nextFiles.filter(isUnstagedFile).map((item) => ({ ...item, rowKey: getGitFileRowKey('unstaged', item) })),
    logRows: nextLogs.map((item) => ({ ...item, rowKey: getGitLogRowKey(item) })),
    rowEffects: {},
    cleanup: [],
  };
}

export function buildGitVisualDiff(previousState: GitRepoState, nextFiles: GitFile[], nextLogs: GitLog[], includeLogs: boolean, now: number): GitVisualDiff {
  const stagedDiff = buildGitFileDrawerRows('staged', previousState.stagedRows, nextFiles.filter(isStagedFile), now);
  const unstagedDiff = buildGitFileDrawerRows('unstaged', previousState.unstagedRows, nextFiles.filter(isUnstagedFile), now);
  const logsDiff = includeLogs ? buildGitLogDrawerRows(previousState.logRows, nextLogs, now) : null;
  return {
    stagedRows: stagedDiff.rows,
    unstagedRows: unstagedDiff.rows,
    logRows: logsDiff ? logsDiff.rows : previousState.logRows,
    rowEffects: {
      ...previousState.rowEffects,
      ...stagedDiff.rowEffects,
      ...unstagedDiff.rowEffects,
      ...(logsDiff ? logsDiff.rowEffects : {}),
    },
    cleanup: logsDiff
      ? [...stagedDiff.cleanup, ...unstagedDiff.cleanup, ...logsDiff.cleanup]
      : [...stagedDiff.cleanup, ...unstagedDiff.cleanup],
  };
}

export function parseGitConfigTemplateOutput(output: unknown): { origin: string; template: string } {
  const line = String(output || '').trim().split(/\r?\n/).filter(Boolean).pop() || '';
  const separator = line.indexOf('\t');
  if (separator < 0) {
    return { origin: '', template: normalizeGitStatusPath(line) };
  }
  return {
    origin: normalizeGitStatusPath(line.slice(0, separator).replace(/^file:/, '')),
    template: normalizeGitStatusPath(line.slice(separator + 1)),
  };
}

function normalizeRemoteGitPath(value: string): string {
  const normalized = String(value || '').trim().replace(/\\/g, '/');
  if (!normalized) {
    return '';
  }
  const parts: string[] = [];
  normalized.split('/').forEach((part) => {
    if (!part || part === '.') {
      return;
    }
    if (part === '..') {
      if (parts.length > 0) {
        parts.pop();
      }
      return;
    }
    parts.push(part);
  });
  return `/${parts.join('/')}`;
}

export function resolveRemoteGitTemplatePath(template: string, origin: string, repoPath: string): string {
  const normalizedTemplate = normalizeGitStatusPath(template);
  if (!normalizedTemplate) {
    return '';
  }
  if (normalizedTemplate.startsWith('/')) {
    return normalizeRemoteGitPath(normalizedTemplate);
  }
  const normalizedOrigin = normalizeRemoteGitPath(origin);
  const originDir = normalizedOrigin.includes('/') ? normalizedOrigin.slice(0, normalizedOrigin.lastIndexOf('/')) : '';
  const originIsRepositoryConfig = normalizedOrigin.endsWith('/.git/config') || normalizedOrigin.endsWith('/.git/config.worktree');
  return normalizeRemoteGitPath(`${originIsRepositoryConfig ? repoPath : (originDir || repoPath)}/${normalizedTemplate}`);
}

export function getGitRowAnimationStyle(effect: GitRowEffect | undefined) {
  if (!effect) {
    return undefined;
  }
  const elapsed = Math.max(0, Date.now() - effect.startedAt);
  return {
    animationDuration: `${effect.durationMs}ms`,
    animationDelay: `-${Math.min(elapsed, Math.max(0, effect.durationMs - 16))}ms`,
  };
}

export function parseGitLogs(output: string): GitLog[] {
  const logs: GitLog[] = [];
  let current: GitLog | null = null;
  for (const rawLine of String(output || '').split(/\r?\n/)) {
    const line = rawLine.trimEnd();
    if (!line.trim()) {
      continue;
    }
    const header = line.match(/^([0-9a-f]{40})\x1f([0-9a-f]+)\x1f(.*?)\x1f(.*?)\x1f(.*)$/);
    if (header) {
      if (current) {
        logs.push(current);
      }
      current = {
        hash: header[1],
        shortHash: header[2],
        author: header[3],
        date: header[4],
        subject: header[5],
        files: [],
      };
      continue;
    }
    if (!current || !/^[MADRCU?]/.test(line)) {
      continue;
    }
    const parts = line.split('\t');
    const status = (parts[0] || '').trim();
    const file = (parts[parts.length - 1] || '').trim();
    if (status && file) {
      current.files.push({ status, file });
    }
  }
  if (current) {
    logs.push(current);
  }
  return logs;
}

export function getPrimaryStatus(status: string): string {
  const first = status?.[0] && status[0] !== ' ' ? status[0] : '';
  const second = status?.[1] && status[1] !== ' ' ? status[1] : '';
  return first === '?' || second === '?' ? '?' : first || second;
}

export function getStatusClass(status: string): string {
  const primary = getPrimaryStatus(status);
  if (primary === '?') {
    return 'text-warning';
  }
  if (primary === 'D' || primary === 'U') {
    return 'text-danger';
  }
  if (primary === 'A' || primary === 'R' || primary === 'C') {
    return 'text-success';
  }
  return primary === 'M' ? 'text-warning' : 'text-tertiary';
}

export function isStagedFile(file: GitFile): boolean {
  return Boolean(file.status?.[0] && file.status[0] !== ' ' && file.status[0] !== '?');
}

export function isUnstagedFile(file: GitFile): boolean {
  return file.status === '??' || Boolean(file.status?.[1] && file.status[1] !== ' ');
}

export function getGitCommitActionMode(state: GitRepoState, push: boolean): GitCommitActionMode {
  if (push && (!state.hasRemote || !state.upstreamName)) {
    return 'disabled';
  }
  if (state.files.some(isStagedFile)) {
    return 'staged';
  }
  if (state.files.some(isUnstagedFile)) {
    return 'autostage';
  }
  return 'disabled';
}

export function joinRemoteRepositoryPath(repositoryPath: string, filePath: string): string {
  return `${repositoryPath.replace(/\/+$/, '')}/${filePath.replace(/^\/+/, '')}`;
}

function quoteGitCommandArgument(value: string): string {
  return `'${String(value || '').replace(/'/g, `'\\''`)}'`;
}

export function isGitRepositoryError(error: unknown): boolean {
  const message = String(error || '').toLowerCase();
  return message.includes('not a git repository') || message.includes('not a git directory');
}

export function buildGitDiffCommand(repoPath: string, type: 'staged' | 'unstaged' | 'commit', filePaths: string[], hash = ''): string {
  const args = type === 'commit'
    ? ['show', '--format=fuller', '--patch', '--find-renames', '--find-copies', '--binary', hash]
    : type === 'staged'
      ? ['diff', '--cached', '--patch', '--find-renames', '--find-copies', '--binary']
      : ['diff', '--patch', '--find-renames', '--find-copies', '--binary'];
  if (filePaths.length > 0) {
    args.push('--', ...filePaths);
  }
  return `git -C ${quoteGitCommandArgument(repoPath)} -c core.quotePath=false ${args.map(quoteGitCommandArgument).join(' ')}`;
}
