import { sortTerminalPaneCells, type TerminalPaneLayout } from './terminalPaneLayout.ts';

/** 会话对象（宽松形状，来自连接状态） */
export interface SessionLike {
  id?: string;
  isLocal?: boolean;
  shellPath?: string;
  terminals?: Array<{ id?: string; label?: string }>;
  pendingMcpTerminals?: Array<{ id: string; title: string; fallbackLabel: string }>;
  [key: string]: unknown;
}

function computeNextTerminalLabel(session: SessionLike, fallbackLabel: string): string {
  const baseName = String(session.serverName || fallbackLabel);
  let maxNum = 1n;
  for (const term of session.terminals || []) {
    const label = String(term.label || '').trim();
    // 去掉服务器名前缀再找编号，兼容旧标签且不把服务器名自带的数字当作编号。
    const suffix = label.startsWith(baseName)
      ? label.slice(baseName.length).match(/^\s*(\d+)$/)?.[1]
      : label.match(/(\d+)$/)?.[1];
    if (suffix) {
      const number = BigInt(suffix);
      if (number > maxNum) maxNum = number;
    }
  }
  return `${baseName} ${maxNum + 1n}`;
}

export function appendSessionTerminal(
  sessions: SessionLike[],
  sessionId: string,
  terminalId: string,
  fallbackLabel: string,
  { title = '', activate = false } = {},
): SessionLike[] {
  const session = sessions.find((s) => s.id === sessionId)
    || sessions.find((s) => s.terminals?.some((term) => term.id === sessionId));
  if (!session) return sessions;
  // MCP 可在前端收到连接结果前建好通道；等恢复完成后再分配标签。
  if (session.status === 'connecting' && !activate) {
    const pending = session.pendingMcpTerminals || [];
    if (pending.some((term) => term.id === terminalId)) return sessions;
    return sessions.map((s) => s === session
      ? { ...s, pendingMcpTerminals: [...pending, { id: terminalId, title, fallbackLabel }] }
      : s);
  }
  if (session.status !== 'connected') return sessions;
  const terminals = session.terminals || [];
  if (terminals.some((term) => term.id === terminalId)) return sessions;

  const label = title && !terminals.some((term) => String(term.label || '').trim() === title)
    ? title
    : computeNextTerminalLabel(session, fallbackLabel);
  const next: SessionLike = { ...session, terminals: [...terminals, { id: terminalId, label }] };
  if (activate) {
    next.activeTerminalId = terminalId;
    next.activeTerminalLabel = label;
  }
  return sessions.map((s) => s === session ? next : s);
}

export function finishSessionConnect(sessions: SessionLike[], sessionId: string, restored?: Partial<SessionLike>): SessionLike[] {
  const session = sessions.find((s) => s.id === sessionId);
  if (session?.status !== 'connecting') return sessions;
  let next: SessionLike[] = [{ ...session, ...restored, status: 'connected', pendingMcpTerminals: undefined }];
  for (const { id, title, fallbackLabel } of session.pendingMcpTerminals || []) {
    next = appendSessionTerminal(next, sessionId, id, fallbackLabel, { title });
  }
  return sessions.map((s) => s === session ? next[0] : s);
}

/** 会话级后端接口（监控/进程/网络/端口转发/Git）可接受的最小会话形状 */
interface LiveTerminalSessionLike {
  id?: string;
  terminals?: Array<{ id?: string; label?: string }>;
}

/**
 * 会话级后端接口按 terminalId 查共享 SSH 连接，要求该终端仍存活。
 * 根终端（id === session.id）被单独关闭后，回退到会话内任一存活终端；
 * 它们共享同一条连接，数据等价。
 */
export function resolveSessionLiveTerminalId(session: LiveTerminalSessionLike | null | undefined): string {
  const sessionId = typeof session?.id === 'string' ? session.id.trim() : '';
  if (!sessionId) {
    return '';
  }
  const terminals = Array.isArray(session?.terminals) ? session.terminals : [];
  if (terminals.length === 0 || terminals.some((terminal) => terminal?.id === sessionId)) {
    return sessionId;
  }
  const fallback = terminals.find((terminal) => typeof terminal?.id === 'string' && terminal.id.trim());
  return fallback?.id?.trim() || sessionId;
}

export function buildAIWorkspaceTerminalPanelKey(sessionId: string, terminalId: string): string {
  const normalizedSessionId = typeof sessionId === 'string' ? sessionId.trim() : '';
  const normalizedTerminalId = typeof terminalId === 'string' ? terminalId.trim() : '';
  if (!normalizedSessionId || !normalizedTerminalId) {
    return '';
  }
  return `${normalizedSessionId}::${normalizedTerminalId}`;
}

export function buildAIWorkspaceTabPanelKey(sessionId: string, terminalId: string, tabId: string): string {
  const panelKey = buildAIWorkspaceTerminalPanelKey(sessionId, terminalId);
  const normalizedTabId = typeof tabId === 'string' ? tabId.trim() : '';
  return panelKey && normalizedTabId ? `${panelKey}::${normalizedTabId}` : '';
}

export function formatAIQuotedSelection(text: string): string {
  const normalizedText = typeof text === 'string' ? text.trim() : '';
  if (!normalizedText) {
    return '';
  }
  return `[引用]>\`${normalizedText}\`\n----\n`;
}

/** 按终端 id（根终端或子终端）解析所属会话 id；找不到返回空串。 */
export function resolveSessionIdByTerminalId(sessions: unknown, terminalId: string): string {
  const normalizedTerminalId = typeof terminalId === 'string' ? terminalId.trim() : '';
  if (!normalizedTerminalId) {
    return '';
  }
  const list = Array.isArray(sessions) ? sessions as SessionLike[] : [];
  const exactSession = list.find((session) => session?.id === normalizedTerminalId);
  if (exactSession?.id) {
    return exactSession.id;
  }
  const parentSession = list.find((session) => Array.isArray(session?.terminals)
    && session.terminals!.some((terminal) => terminal?.id === normalizedTerminalId));
  return parentSession?.id || '';
}

export function resolveAIWorkspaceTerminalBindingByTerminalId(
  sessions: unknown,
  terminalId: string,
): { sessionId: string; terminalId: string } | null {
  const normalizedTerminalId = typeof terminalId === 'string' ? terminalId.trim() : '';
  const sessionId = resolveSessionIdByTerminalId(sessions, normalizedTerminalId);
  return sessionId ? { sessionId, terminalId: normalizedTerminalId } : null;
}



export function remapSessionFileManagerWorkspaceMap(
  workspaces: Record<string, unknown> | null | undefined,
  idMap: Record<string, string> | null | undefined,
): Record<string, unknown> {
  const sourceMap = idMap && typeof idMap === 'object' ? idMap : {};
  const next: Record<string, unknown> = {};
  Object.entries(workspaces || {}).forEach(([terminalId, workspace]) => {
    next[sourceMap[terminalId] || terminalId] = workspace;
  });
  return next;
}

/** 文件管理器面板状态（宽松形状） */
interface FileManagerPaneState {
  tabId: string;
  path: string;
  sortField: string;
  sortDir: 'asc' | 'desc';
  selectedPaths: string[];
  scrollTop: number;
}

/** 文件管理器工作区状态（宽松形状） */
export interface FileManagerWorkspaceState {
  activeTabId: string;
  activePane: 'left' | 'right';
  panes: {
    left: FileManagerPaneState;
    right: FileManagerPaneState;
  };
  tabs: Array<{ selectedPaths?: string[]; [key: string]: unknown }>;
}

export function cloneSessionFileManagerWorkspaceState(workspace: unknown): FileManagerWorkspaceState | null {
  if (!workspace || typeof workspace !== 'object') {
    return null;
  }
  const source = workspace as Record<string, unknown>;
  const clonePane = (pane: unknown): FileManagerPaneState => {
    const paneSource = (pane && typeof pane === 'object' ? pane : {}) as Record<string, unknown>;
    return {
      tabId: typeof paneSource.tabId === 'string' ? paneSource.tabId : '',
      path: typeof paneSource.path === 'string' ? paneSource.path : '',
      sortField: typeof paneSource.sortField === 'string' ? paneSource.sortField : 'name',
      sortDir: paneSource.sortDir === 'desc' ? 'desc' : 'asc',
      selectedPaths: Array.isArray(paneSource.selectedPaths) ? [...paneSource.selectedPaths as string[]] : [],
      scrollTop: Number.isFinite(Number(paneSource.scrollTop)) ? Number(paneSource.scrollTop) : 0,
    };
  };
  const panesSource = (source.panes && typeof source.panes === 'object' ? source.panes : {}) as Record<string, unknown>;
  return {
    activeTabId: typeof source.activeTabId === 'string' ? source.activeTabId : '',
    activePane: source.activePane === 'right' ? 'right' : 'left',
    panes: {
      left: clonePane(panesSource.left),
      right: clonePane(panesSource.right),
    },
    tabs: Array.isArray(source.tabs)
      ? source.tabs
        .filter((tab) => tab && typeof tab === 'object')
        .map((tab) => ({
          ...(tab as Record<string, unknown>),
          selectedPaths: Array.isArray((tab as { selectedPaths?: unknown }).selectedPaths) ? [...(tab as { selectedPaths: string[] }).selectedPaths] : [],
        }))
      : [],
  };
}

function escapeTerminalClonePosixPath(value: string): string {
  return String(value || '').replace(/'/g, "'\\''");
}

function escapeTerminalCloneWindowsPath(value: string): string {
  return String(value || '').replace(/"/g, '""');
}

export function buildTerminalCloneCwdCommand(cwd: string): string {
  const normalizedCwd = typeof cwd === 'string' ? cwd.trim() : '';
  if (!normalizedCwd) {
    return '';
  }
  const windowsDriveMatch = normalizedCwd.match(/^([A-Za-z]:)[\\/]/);
  if (windowsDriveMatch) {
    const drive = windowsDriveMatch[1];
    return `${drive}\r\ncd "${escapeTerminalCloneWindowsPath(normalizedCwd)}"\r\n`;
  }
  if (normalizedCwd.startsWith('\\\\')) {
    return `pushd "${escapeTerminalCloneWindowsPath(normalizedCwd)}"\r\n`;
  }
  return `cd -- '${escapeTerminalClonePosixPath(normalizedCwd)}'\r`;
}

export function getTerminalTabDoubleClickAction(): string {
  if (typeof localStorage === 'undefined') {
    return '';
  }
  const enabled = localStorage.getItem('terminalTabDoubleClickActionEnabled');
  const legacyDuplicateEnabled = localStorage.getItem('terminalTabDoubleClickDuplicate') === 'true';
  if (enabled === 'false') {
    return '';
  }
  if (enabled !== 'true' && !legacyDuplicateEnabled) {
    return '';
  }
  const action = localStorage.getItem('terminalTabDoubleClickAction');
  return action === 'close' ? 'close' : 'duplicate';
}


export type WorkspaceContentTab = 'terminal' | 'files' | 'process' | 'network' | 'history' | 'docker';

export function normalizeWorkspaceContentTab(value: unknown): WorkspaceContentTab {
  return value === 'files' || value === 'process' || value === 'network' || value === 'history' || value === 'docker'
    ? value
    : 'terminal';
}

// Windows-native local shells and serial sessions cannot run the POSIX probe backend.
export function isUnsupportedMonitorSession(session: SessionLike | null | undefined): boolean {
  if (!session) return false;
  if (session.isSerial) return true;
  if (!session.isLocal) return false;
  const shell = String(session.shellPath || '').toLowerCase();
  const name = String(session.serverName || '').toLowerCase();
  return (
    shell.includes('powershell')
    || shell.includes('pwsh')
    || shell.includes('cmd')
    || name.includes('powershell')
    || name.includes('pwsh')
    || name.includes('cmd')
  );
}

export function remapSessionWorkspaceLayouts(
  layouts: Record<string, TerminalPaneLayout> | null | undefined,
  idMap: Record<string, string> | null | undefined,
  targetSessionId: string,
): Record<string, TerminalPaneLayout> {
  const sourceMap = idMap && typeof idMap === 'object' ? idMap : {};
  const next: Record<string, TerminalPaneLayout> = {};
  Object.entries(layouts || {}).forEach(([layoutId, layout]) => {
    const mappedLayoutId = sourceMap[layoutId] || layoutId;
    const mappedRootTerminalId = sourceMap[layout?.rootTerminalId || layoutId]
      || layout?.rootTerminalId || layoutId;
    next[mappedLayoutId] = {
      ...layout,
      sessionId: targetSessionId,
      rootTerminalId: mappedRootTerminalId,
      panes: (layout?.panes || []).map((pane) => ({
        ...pane,
        terminalId: sourceMap[pane.terminalId] || pane.terminalId,
        cells: sortTerminalPaneCells(pane.cells),
      })),
    };
  });
  return next;
}

function runSessionWorkspaceSelfCheck(): void {
  const assert = (condition: unknown, message: string) => {
    if (!condition) throw new Error(`会话工具自检失败：${message}`);
  };

  const sessions = [{ id: 'session', terminals: [{ id: 'child' }] }];
  assert(resolveAIWorkspaceTerminalBindingByTerminalId(sessions, 'session')?.sessionId === 'session', '必须识别根终端');
  assert(resolveAIWorkspaceTerminalBindingByTerminalId(sessions, 'child')?.sessionId === 'session', '必须识别子终端');

  const connected = [{ id: 'root', status: 'connected', serverName: '主机 7', terminals: [{ id: 'child', label: '终端1' }], activeTerminalId: 'child' }];
  const fromMCP = appendSessionTerminal(connected, 'child', 'mcp', '终端');
  const fromUI = appendSessionTerminal(fromMCP, 'root', 'ui', '终端', { activate: true });
  const custom = appendSessionTerminal(fromUI, 'root', 'custom', '终端', { title: '专用' });
  const repeated = appendSessionTerminal(custom, 'root', 'next', '终端', { title: '专用' });
  assert(fromMCP[0].activeTerminalId === 'child' && fromUI[0].activeTerminalId === 'ui', 'MCP 不应抢焦点，手动新建应选中新标签');
  assert(repeated[0].terminals?.map((term) => term.label).join(',') === '终端1,主机 7 2,主机 7 3,专用,主机 7 4', '并发新建应按最新标签分配且保留不重名的标题');
  assert(appendSessionTerminal(repeated, 'root', 'mcp', '终端') === repeated, '重复事件不得添加相同终端');
  const closed = [{ ...connected[0], status: 'closed' }];
  assert(appendSessionTerminal(closed, 'root', 'late', '终端', { activate: true }) === closed, '迟到的新标签不得覆盖断线状态');

  const workspace = {
    activeTabId: 'tab',
    activePane: 'left',
    panes: { left: { selectedPaths: ['/a'] }, right: {} },
    tabs: [{ id: 'tab', selectedPaths: ['/b'] }],
  };
  const clonedWorkspace = cloneSessionFileManagerWorkspaceState(workspace);
  clonedWorkspace!.panes.left.selectedPaths.push('/changed');
  clonedWorkspace!.tabs[0].selectedPaths!.push('/changed');
  assert(workspace.panes.left.selectedPaths.length === 1, '面板选择必须深复制');
  assert(workspace.tabs[0].selectedPaths.length === 1, '标签选择必须深复制');

  assert(buildTerminalCloneCwdCommand("/tmp/a'b") === "cd -- '/tmp/a'\\''b'\r", 'POSIX 路径必须安全转义');
  assert(buildTerminalCloneCwdCommand('C:\\work') === 'C:\r\ncd "C:\\work"\r\n', 'Windows 路径必须切换盘符');

  const remapped = remapSessionWorkspaceLayouts({
    root: { rootTerminalId: 'root', panes: [{ terminalId: 'child', cells: ['br', 'tl'] }] },
  }, { root: 'next-root', child: 'next-child' }, 'next-session');
  assert(remapped['next-root']?.sessionId === 'next-session', '布局必须更新会话 ID');
  assert(remapped['next-root']?.panes?.[0]?.terminalId === 'next-child', '布局必须更新子终端 ID');
  assert(remapped['next-root']?.panes?.[0]?.cells?.join(',') === 'tl,br', '布局必须规范化单元格顺序');
}

if (import.meta.env.DEV) runSessionWorkspaceSelfCheck();
