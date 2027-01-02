import { memo, useCallback, useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from 'react';
import {
  Check,
  ChevronDown,
  ChevronRight,
  Clipboard,
  CloudDownload,
  GitBranch,
  GitBranchPlus,
  GitCommit,
  Plus,
  RefreshCw,
  Send,
  Terminal,
  Trash2,
  X,
} from 'lucide-react';
import * as AppGo from '../../../bindings/lumeterm/internal/wailsapp/app';
import { t as strictTranslate } from '../../i18n.ts';
import { openGlobalContextMenu, type GlobalContextMenuItem } from '../../utils/contextMenu.ts';
const translate = strictTranslate as unknown as (key: string, vars?: Record<string, unknown>) => string;
import Tiptop from '../Tiptop.tsx';
import {
  GitFile,
  GitLog,
  GitRowDrawer,
  GitRowCleanup,
  GitVisualDiff,
  GitRepoState,
  GitResult,
  GitSnapshotResult,
  GitTerminalCandidate,
  GitFileContentCacheEntry,
  REPOSITORY_STORAGE_PREFIX,
  GIT_ROW_EFFECT_DURATION_MS,
  GIT_LOG_ARGS,
  CONFIRM_KEYS,
  createEmptyRepoState,
  normalizeRepositoryPaths,
  readRepositoryPaths,
  readGitAutoRefreshInterval,
  writeGitAutoRefreshInterval,
  getGitFilePaths,
  parseStatusOutput,
  buildGitInitialVisualRows,
  buildGitVisualDiff,
  parseGitConfigTemplateOutput,
  resolveRemoteGitTemplatePath,
  getGitRowAnimationStyle,
  parseGitLogs,
  getPrimaryStatus,
  getStatusClass,
  isStagedFile,
  isUnstagedFile,
  getGitCommitActionMode,
  joinRemoteRepositoryPath,
  isGitRepositoryError,
  buildGitDiffCommand,
} from './git/gitRepositoryModel.ts';
import GitBranchPickerModal from './git/GitBranchPickerModal.tsx';
import GitCreateBranchModal from './git/GitCreateBranchModal.tsx';

function getGitRemoteSyncTip(state: GitRepoState): string {
  const upstream = state.upstreamName ? ` (${state.upstreamName})` : '';
  if (state.remoteSyncStatus === 'synced') {
    return `${translate('本地与远端一致')}${upstream}`;
  }
  if (state.remoteSyncStatus === 'diverged') {
    return `${translate('本地与远端不一致')}${upstream}`;
  }
  if (state.remoteSyncStatus === 'no-upstream') {
    return translate('当前分支未关联远端分支');
  }
  return translate('当前仓库不存在远端');
}

function getCandidateLabel(candidate: GitTerminalCandidate, terminalLabels: Record<string, string>): string {
  if (terminalLabels[candidate.sessionId]) {
    return terminalLabels[candidate.sessionId];
  }
  if (candidate.current) {
    return translate('当前终端');
  }
  return `${translate('终端')} ${candidate.sessionId.slice(-8)}`;
}

function GitRepositoryPanel({
  serverId,
  sessionId,
  isConnected,
  terminals,
}: {
  serverId: string;
  sessionId: string;
  isConnected: boolean;
  language?: string;
  terminals?: Array<{ id?: string; label?: string }>;
}) {
  const normalizedServerId = String(serverId || sessionId || '').trim();
  const reviewTerminalId = String(sessionId || '').trim();
  const [repositoryPaths, setRepositoryPaths] = useState(() => readRepositoryPaths(normalizedServerId));
  const [repositoryInput, setRepositoryInput] = useState('');
  const [repoStates, setRepoStates] = useState<Record<string, GitRepoState>>({});
  const [autoRefreshIntervals, setAutoRefreshIntervals] = useState<Record<string, string>>(() => Object.fromEntries(repositoryPaths.map((repoPath) => [repoPath, readGitAutoRefreshInterval(normalizedServerId, repoPath)])));
  const repoStatesRef = useRef<Record<string, GitRepoState>>({});
  repoStatesRef.current = repoStates;
  const gitRowEffectTimersRef = useRef<Map<string, ReturnType<typeof setTimeout>>>(new Map());
  const [terminalCandidates, setTerminalCandidates] = useState<GitTerminalCandidate[]>([]);
  // 标签名来自前端会话状态，后端候选只有终端 id，这里补成与标签栏一致的显示名称。
  const terminalLabels = useMemo(() => {
    const labels: Record<string, string> = {};
    (terminals || []).forEach((term) => {
      const id = String(term?.id || '').trim();
      const label = String(term?.label || '').trim();
      if (id && label) labels[id] = label;
    });
    return labels;
  }, [terminals]);
  const [selectedTerminalId, setSelectedTerminalId] = useState(sessionId);
  // 按仓库记录打开态的终端选择器，避免多个仓库卡片同时展开菜单
  const [terminalPickerRepo, setTerminalPickerRepo] = useState('');
  const [branchPickerRepo, setBranchPickerRepo] = useState('');
  const [createBranchRepo, setCreateBranchRepo] = useState('');
  const terminalPickerRefsRef = useRef<Record<string, HTMLDivElement | null>>({});
  const [terminalLoading, setTerminalLoading] = useState(false);
  const [diffLoadingKey, setDiffLoadingKey] = useState('');
  const diffLoadingKeyRef = useRef('');
  diffLoadingKeyRef.current = diffLoadingKey;
  const [interactiveBusy, setInteractiveBusy] = useState(false);
  const interactiveBusyRef = useRef(false);
  const diffFileCacheRef = useRef<Map<string, GitFileContentCacheEntry>>(new Map());
  const gitDrawerScrollerRefs = useRef<Record<string, HTMLDivElement | null>>({});
  const gitDrawerPendingAnchorsRef = useRef<Record<string, { rowKey: string; offset: number; scrollTop: number }>>({});
  const [selectionAnchors, setSelectionAnchors] = useState({ staged: -1, unstaged: -1 });
  const [copiedRepositoryPath, setCopiedRepositoryPath] = useState('');
  const copiedRepositoryPathTimerRef = useRef(0);

  useEffect(() => {
    if (!terminalPickerRepo) {
      return undefined;
    }
    const closeOnOutsidePointer = (event: MouseEvent) => {
      const target = event.target as Node | null;
      if (target && terminalPickerRefsRef.current[terminalPickerRepo]?.contains(target)) {
        return;
      }
      setTerminalPickerRepo('');
    };
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setTerminalPickerRepo('');
      }
    };
    window.addEventListener('mousedown', closeOnOutsidePointer);
    window.addEventListener('keydown', closeOnEscape);
    return () => {
      window.removeEventListener('mousedown', closeOnOutsidePointer);
      window.removeEventListener('keydown', closeOnEscape);
    };
  }, [terminalPickerRepo]);

  useEffect(() => () => {
    if (copiedRepositoryPathTimerRef.current) {
      window.clearTimeout(copiedRepositoryPathTimerRef.current);
    }
  }, []);

  const persistRepositoryPaths = useCallback((paths: string[]) => {
    const nextPaths = normalizeRepositoryPaths(paths);
    setRepositoryPaths(nextPaths);
    if (typeof window !== 'undefined' && normalizedServerId) {
      window.localStorage.setItem(`${REPOSITORY_STORAGE_PREFIX}${normalizedServerId}`, JSON.stringify(nextPaths));
    }
  }, [normalizedServerId]);

  useEffect(() => {
    const nextPaths = readRepositoryPaths(normalizedServerId);
    setRepositoryPaths(nextPaths);
    setRepoStates({});
    setTerminalCandidates([]);
    setTerminalPickerRepo('');
    setBranchPickerRepo('');
    setCreateBranchRepo('');
    setSelectionAnchors({ staged: -1, unstaged: -1 });
    return () => {
      diffFileCacheRef.current.clear();
    };
  }, [normalizedServerId, sessionId]);

  useEffect(() => {
    if (isConnected) {
      return;
    }
    diffFileCacheRef.current.clear();
    setRepoStates((previous) => Object.fromEntries(Object.entries(previous).map(([repoPath, state]) => [
      repoPath,
      { ...state, loading: false, loaded: false },
    ])));
  }, [isConnected]);

  const updateRepoState = useCallback((repoPath: string, patch: Partial<GitRepoState>) => {
    setRepoStates((previous) => ({
      ...previous,
      [repoPath]: {
        ...createEmptyRepoState(),
        ...(previous[repoPath] || {}),
        ...patch,
      },
    }));
  }, []);

  const invokeGit = useCallback(async (targetSessionId: string, repoPath: string, args: string[], interactive: boolean): Promise<GitResult> => {
    const result = await AppGo.ExecuteGitCommand(targetSessionId, repoPath, args, interactive);
    return (result || {}) as GitResult;
  }, []);

  const invokeGitSnapshot = useCallback(async (targetSessionId: string, repoPath: string, includeLogs: boolean): Promise<GitSnapshotResult> => {
    const result = await AppGo.GetGitRepositorySnapshot(targetSessionId, repoPath, includeLogs);
    return (result || {}) as GitSnapshotResult;
  }, []);

  const readGitCommitMessage = useCallback(async (repoPath: string, localOutput: string, globalOutput: string) => {
    for (const output of [localOutput, globalOutput]) {
      const { origin, template } = parseGitConfigTemplateOutput(output);
      const templatePath = resolveRemoteGitTemplatePath(template, origin, repoPath);
      if (!templatePath) {
        continue;
      }
      try {
        const content = String(await AppGo.ReadFile(sessionId, templatePath) || '').trim();
        if (content) {
          return content;
        }
      } catch {}
    }
    return '';
  }, [sessionId]);

  const clearGitRowEffectTimer = useCallback((repoPath: string, rowKey: string) => {
    const timerKey = `${repoPath}::${rowKey}`;
    const timer = gitRowEffectTimersRef.current.get(timerKey);
    if (timer) {
      window.clearTimeout(timer);
      gitRowEffectTimersRef.current.delete(timerKey);
    }
  }, []);

  const cleanupGitRowEffect = useCallback((repoPath: string, cleanup: GitRowCleanup) => {
    setRepoStates((previous) => {
      const state = previous[repoPath];
      if (!state) {
        return previous;
      }
      const nextEffects = { ...state.rowEffects };
      delete nextEffects[cleanup.rowKey];
      const nextState: GitRepoState = {
        ...state,
        rowEffects: nextEffects,
      };
      if (cleanup.removePlaceholder) {
        if (cleanup.drawer === 'staged') {
          nextState.stagedRows = state.stagedRows.filter((item) => item.rowKey !== cleanup.rowKey);
        } else if (cleanup.drawer === 'unstaged') {
          nextState.unstagedRows = state.unstagedRows.filter((item) => item.rowKey !== cleanup.rowKey);
        } else {
          nextState.logRows = state.logRows.filter((item) => item.rowKey !== cleanup.rowKey);
        }
      }
      return { ...previous, [repoPath]: nextState };
    });
    gitRowEffectTimersRef.current.delete(`${repoPath}::${cleanup.rowKey}`);
  }, []);

  const scheduleGitVisualDiffCleanup = useCallback((repoPath: string, visualDiff: GitVisualDiff) => {
    visualDiff.cleanup.forEach((cleanup) => {
      clearGitRowEffectTimer(repoPath, cleanup.rowKey);
      const timerKey = `${repoPath}::${cleanup.rowKey}`;
      const timer = window.setTimeout(() => cleanupGitRowEffect(repoPath, cleanup), GIT_ROW_EFFECT_DURATION_MS);
      gitRowEffectTimersRef.current.set(timerKey, timer);
    });
  }, [clearGitRowEffectTimer, cleanupGitRowEffect]);

  useEffect(() => () => {
    gitRowEffectTimersRef.current.forEach((timer) => window.clearTimeout(timer));
    gitRowEffectTimersRef.current.clear();
  }, []);

  const captureGitDrawerAnchors = useCallback((repoPath: string) => {
    (['staged', 'unstaged', 'logs'] as GitRowDrawer[]).forEach((drawer) => {
      const key = `${repoPath}::${drawer}`;
      const listElement = gitDrawerScrollerRefs.current[key];
      if (!listElement) {
        return;
      }
      const viewportTop = listElement.getBoundingClientRect().top;
      const rows = Array.from(listElement.querySelectorAll<HTMLElement>('[data-git-row-key]'));
      const anchorRow = rows.find((row) => row.getBoundingClientRect().bottom > viewportTop + 1);
      const anchorRect = anchorRow?.getBoundingClientRect();
      gitDrawerPendingAnchorsRef.current[key] = {
        rowKey: anchorRow?.dataset.gitRowKey || '',
        offset: anchorRect ? anchorRect.top - viewportTop : 0,
        scrollTop: listElement.scrollTop,
      };
    });
  }, []);

  const restoreGitDrawerAnchors = useCallback((repoPath: string) => {
    window.requestAnimationFrame(() => {
      (['staged', 'unstaged', 'logs'] as GitRowDrawer[]).forEach((drawer) => {
        const key = `${repoPath}::${drawer}`;
        const pendingAnchor = gitDrawerPendingAnchorsRef.current[key];
        const listElement = gitDrawerScrollerRefs.current[key];
        if (!pendingAnchor || !listElement) {
          return;
        }
        const viewportTop = listElement.getBoundingClientRect().top;
        const rows = Array.from(listElement.querySelectorAll<HTMLElement>('[data-git-row-key]'));
        const anchorRow = rows.find((row) => row.dataset.gitRowKey === pendingAnchor.rowKey);
        if (anchorRow) {
          const delta = anchorRow.getBoundingClientRect().top - viewportTop - pendingAnchor.offset;
          if (delta !== 0) {
            listElement.scrollTop += delta;
          }
        } else {
          listElement.scrollTop = pendingAnchor.scrollTop;
        }
        delete gitDrawerPendingAnchorsRef.current[key];
      });
    });
  }, []);

  const loadTerminalCandidates = useCallback(async () => {
    if (!sessionId) {
      return [];
    }
    setTerminalLoading(true);
    try {
      const rawCandidates = await AppGo.ListGitTerminalCandidates(sessionId);
      const candidates = Array.isArray(rawCandidates)
        ? rawCandidates
          .filter((item): item is Record<string, unknown> => !!item && typeof item === 'object')
          .map((item) => ({
            sessionId: String(item.sessionId || '').trim(),
            busy: item.busy === true,
            cwd: String(item.cwd || '').trim(),
            current: item.current === true,
            recommended: item.recommended === true,
          }))
          .filter((item) => item.sessionId)
        : [];
      setTerminalCandidates(candidates);
      const recommended = candidates.find((item) => item.recommended && !item.busy)
        || candidates.find((item) => item.current && !item.busy)
        || candidates.find((item) => !item.busy);
      if (recommended) {
        setSelectedTerminalId((current) => {
          const selected = candidates.find((item) => item.sessionId === current);
          return selected && !selected.busy ? selected.sessionId : recommended.sessionId;
        });
      }
      return candidates;
    } catch {
      setTerminalCandidates([]);
      return [];
    } finally {
      setTerminalLoading(false);
    }
  }, [sessionId]);

  const resolveInteractiveTerminal = useCallback(async () => {
    const candidates = await loadTerminalCandidates();
    const selected = candidates.find((item) => item.sessionId === selectedTerminalId);
    if (selected && !selected.busy) {
      return selected.sessionId;
    }
    return candidates.find((item) => item.recommended && !item.busy)?.sessionId
      || candidates.find((item) => !item.busy)?.sessionId
      || '';
  }, [loadTerminalCandidates, selectedTerminalId]);

  const loadRepository = useCallback(async (repoPath: string, refreshCommitMessage = false, includeLogs = true) => {
    captureGitDrawerAnchors(repoPath);
    updateRepoState(repoPath, {
      loading: true,
      error: '',
      channelBusy: false,
      ...(includeLogs ? { logsLoadFailed: false } : null),
    });
    try {
      // 一次 exec 取回仓库概览，避免逐个命令排队导致高延迟链路刷新很慢
      const snapshot = await invokeGitSnapshot(sessionId, repoPath, includeLogs);
      if (snapshot.channelBusy) {
        // 通道被终端/上传占满：保留现有数据，通道释放后自动刷新会恢复
        updateRepoState(repoPath, { loading: false, channelBusy: true });
        return;
      }
      if (snapshot.success !== true) {
        throw new Error(snapshot.error || translate('加载 Git 状态失败'));
      }
      if (snapshot.isRepository !== true) {
        const checkOutput = String(snapshot.checkOutput || '').trim();
        if (checkOutput && !isGitRepositoryError(checkOutput)) {
          throw new Error(checkOutput);
        }
        updateRepoState(repoPath, {
          loading: false,
          loaded: true,
          isRepository: false,
          error: '',
          files: [],
          logs: [],
          stagedRows: [],
          unstagedRows: [],
          logRows: [],
          rowEffects: {},
          logsLoadFailed: false,
        });
        return;
      }
      if (snapshot.statusFailed) {
        throw new Error(String(snapshot.status || '').trim() || translate('加载 Git 状态失败'));
      }
      let logsOutput = String(snapshot.logs || '');
      let logsOk = includeLogs && snapshot.logsFailed !== true;
      if (includeLogs && !logsOk) {
        await new Promise<void>((resolve) => window.setTimeout(resolve, 160));
        const retry = await invokeGit(sessionId, repoPath, GIT_LOG_ARGS, false);
        if (retry.success === true) {
          logsOutput = String(retry.output || '');
          logsOk = true;
        }
      }
      const nextFiles = parseStatusOutput(String(snapshot.status || ''));
      const nextLogs = logsOk ? parseGitLogs(logsOutput) : [];
      const previousState = repoStatesRef.current[repoPath] || createEmptyRepoState();
      const visualDiff = previousState.loaded && previousState.isRepository === true
        ? buildGitVisualDiff(previousState, nextFiles, nextLogs, includeLogs, Date.now())
        : buildGitInitialVisualRows(nextFiles, nextLogs);
      const branchName = String(snapshot.branch || '');
      const upstreamName = String(snapshot.upstream || '').trim();
      const headHash = String(snapshot.head || '').trim();
      const upstreamHeadHash = String(snapshot.upstreamHead || '').trim();
      const hasRemote = Boolean(String(snapshot.remotes || '').trim());
      const remoteSyncStatus = !hasRemote
        ? 'no-remote'
        : !upstreamName
          ? 'no-upstream'
          : headHash && upstreamHeadHash && headHash === upstreamHeadHash
            ? 'synced'
            : 'diverged';
      const commitMessage = refreshCommitMessage
        ? await readGitCommitMessage(repoPath, String(snapshot.configLocal || ''), String(snapshot.configGlobal || ''))
        : previousState.commitMessage;
      const nextState: Partial<GitRepoState> = {
        loading: false,
        loaded: true,
        isRepository: true,
        error: '',
        channelBusy: false,
        branchName,
        branches: (Array.isArray(snapshot.branches) ? snapshot.branches : [])
          // - 开头会被当成选项；@ 会被解析为 HEAD，二者都无法用 checkout 正确切换
          .filter((branch) => !branch.startsWith('-') && branch !== '@'),
        hasRemote,
        upstreamName,
        remoteSyncStatus,
        files: nextFiles,
        stagedRows: visualDiff.stagedRows,
        unstagedRows: visualDiff.unstagedRows,
        rowEffects: visualDiff.rowEffects,
        commitMessage,
      };
      if (includeLogs) {
        nextState.logs = nextLogs;
        nextState.logRows = visualDiff.logRows;
        nextState.logsLoadFailed = !logsOk;
      }
      updateRepoState(repoPath, nextState);
      restoreGitDrawerAnchors(repoPath);
      scheduleGitVisualDiffCleanup(repoPath, visualDiff);
    } catch (error) {
      updateRepoState(repoPath, {
        loading: false,
        loaded: true,
        error: error instanceof Error ? error.message : String(error || translate('加载失败')),
      });
    }
  }, [captureGitDrawerAnchors, invokeGit, invokeGitSnapshot, readGitCommitMessage, restoreGitDrawerAnchors, scheduleGitVisualDiffCleanup, sessionId, updateRepoState]);

  useEffect(() => {
    if (!isConnected) {
      return;
    }
    repositoryPaths.forEach((repoPath) => {
      if (!repoStates[repoPath]?.loaded && !repoStates[repoPath]?.loading) {
        void loadRepository(repoPath, true);
      }
    });
  }, [isConnected, loadRepository, repoStates, repositoryPaths]);

  const executeQuietSequence = useCallback(async (repoPath: string, commands: string[][]) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    if (state.busy || interactiveBusyRef.current || commands.length === 0) {
      return false;
    }
    interactiveBusyRef.current = true;
    setInteractiveBusy(true);
    updateRepoState(repoPath, { busy: true, error: '' });
    try {
      for (const args of commands) {
        const result = await invokeGit(sessionId, repoPath, args, false);
        if (result.success !== true) {
          throw new Error(result.error || translate('操作失败'));
        }
      }
      await loadRepository(repoPath, false, false);
      return true;
    } catch (error) {
      updateRepoState(repoPath, {
        busy: false,
        error: error instanceof Error ? error.message : String(error || translate('操作失败')),
      });
      return false;
    } finally {
      updateRepoState(repoPath, { busy: false });
      interactiveBusyRef.current = false;
      setInteractiveBusy(false);
    }
  }, [invokeGit, loadRepository, repoStates, sessionId, updateRepoState]);

  const executeInteractiveSequence = useCallback(async (repoPath: string, commands: string[][], refreshCommitMessage = false, reloadOnFailure = false) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    if (state.busy || interactiveBusyRef.current || commands.length === 0) {
      return false;
    }
    interactiveBusyRef.current = true;
    setInteractiveBusy(true);
    const targetSessionId = await resolveInteractiveTerminal();
    if (!targetSessionId) {
      updateRepoState(repoPath, { error: translate('没有可用的终端') });
      interactiveBusyRef.current = false;
      setInteractiveBusy(false);
      return false;
    }
    updateRepoState(repoPath, { busy: true, error: '' });
    try {
      for (const args of commands) {
        const result = await invokeGit(targetSessionId, repoPath, args, true);
        if (result.success !== true) {
          throw new Error(result.error || translate('操作失败'));
        }
      }
      await loadRepository(repoPath, refreshCommitMessage);
      return true;
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error || translate('操作失败'));
      // pull 失败可能已留下冲突文件，刷新快照后再展示原始错误
      if (reloadOnFailure) {
        await loadRepository(repoPath);
      }
      updateRepoState(repoPath, {
        busy: false,
        error: message,
      });
      return false;
    } finally {
      updateRepoState(repoPath, { busy: false });
      interactiveBusyRef.current = false;
      setInteractiveBusy(false);
    }
  }, [invokeGit, loadRepository, repoStates, resolveInteractiveTerminal, updateRepoState]);

  const confirmDangerousAction = useCallback(async (key: keyof typeof CONFIRM_KEYS, message: string) => {
    if (typeof window !== 'undefined' && window.localStorage.getItem(CONFIRM_KEYS[key]) === 'true') {
      return true;
    }
    if (typeof window === 'undefined' || typeof window.lumeDialog?.confirm !== 'function') {
      return window.confirm(message);
    }
    const result = await window.lumeDialog.confirm(message, translate('操作确认'), translate('不再询问'));
    const confirmed = result === true || (typeof result === 'object' && result !== null && result.confirmed === true);
    if (confirmed && typeof result === 'object' && result.checked) {
      window.localStorage.setItem(CONFIRM_KEYS[key], 'true');
    }
    return confirmed;
  }, []);

  const handleAddRepository = useCallback(() => {
    const nextPath = repositoryInput.trim();
    if (!nextPath || repositoryPaths.includes(nextPath)) {
      return;
    }
    persistRepositoryPaths([...repositoryPaths, nextPath]);
    setAutoRefreshIntervals((current) => ({
      ...current,
      [nextPath]: readGitAutoRefreshInterval(normalizedServerId, nextPath),
    }));
    setRepositoryInput('');
    void loadRepository(nextPath, true);
  }, [loadRepository, normalizedServerId, persistRepositoryPaths, repositoryInput, repositoryPaths]);

  const handleRemoveRepository = useCallback((repoPath: string) => {
    persistRepositoryPaths(repositoryPaths.filter((item) => item !== repoPath));
    setRepoStates((previous) => {
      const next = { ...previous };
      delete next[repoPath];
      return next;
    });
  }, [persistRepositoryPaths, repositoryPaths]);

  const handleFileSelection = useCallback((
    repoPath: string,
    type: 'staged' | 'unstaged',
    items: GitFile[],
    index: number,
    event: { ctrlKey: boolean; metaKey: boolean; shiftKey: boolean },
  ) => {
    const target = items[index];
    if (!target) {
      return;
    }
    const state = repoStates[repoPath] || createEmptyRepoState();
    const selectedKey = type === 'staged' ? 'selectedStaged' : 'selectedUnstaged';
    const previous = state[selectedKey];
    const useMultiSelect = event.ctrlKey || event.metaKey;
    const anchor = selectionAnchors[type] >= 0 ? selectionAnchors[type] : index;
    let nextSelection: string[];
    if (event.shiftKey) {
      const start = Math.min(anchor, index);
      const end = Math.max(anchor, index);
      const range = items.slice(start, end + 1).map((item) => item.file);
      nextSelection = useMultiSelect
        ? Array.from(new Set([...previous, ...range]))
        : range;
    } else if (useMultiSelect) {
      nextSelection = previous.includes(target.file)
        ? previous.filter((item) => item !== target.file)
        : [...previous, target.file];
    } else {
      nextSelection = [target.file];
    }
    updateRepoState(repoPath, { [selectedKey]: nextSelection });
    setSelectionAnchors((current) => ({
      ...current,
      [type]: event.shiftKey ? anchor : index,
    }));
  }, [repoStates, selectionAnchors, updateRepoState]);

  const getContextSelectedItems = useCallback((repoPath: string, type: 'staged' | 'unstaged', items: GitFile[], index: number) => {
    const target = items[index];
    if (!target) {
      return [];
    }
    const state = repoStates[repoPath] || createEmptyRepoState();
    const selectedKey = type === 'staged' ? 'selectedStaged' : 'selectedUnstaged';
    const selected = state[selectedKey];
    const selectedItems = selected.includes(target.file)
      ? items.filter((item) => selected.includes(item.file))
      : [target];
    if (!selected.includes(target.file)) {
      updateRepoState(repoPath, { [selectedKey]: [target.file] });
      setSelectionAnchors((current) => ({ ...current, [type]: index }));
    }
    return selectedItems;
  }, [repoStates, updateRepoState]);

  const getActionFiles = useCallback((repoPath: string, type: 'staged' | 'unstaged', items: GitFile[], ignoreSelection = false) => {
    if (ignoreSelection) {
      return Array.from(new Set(items.flatMap(getGitFilePaths)));
    }
    const state = repoStates[repoPath] || createEmptyRepoState();
    const selected = type === 'staged' ? state.selectedStaged : state.selectedUnstaged;
    const selectedItems = selected.length > 0
      ? items.filter((item) => selected.includes(item.file))
      : items;
    return Array.from(new Set(selectedItems.flatMap(getGitFilePaths)));
  }, [repoStates]);

  const handleStage = useCallback(async (repoPath: string, items: GitFile[], ignoreSelection = false) => {
    const files = getActionFiles(repoPath, 'unstaged', items, ignoreSelection);
    if (files.length > 0) {
      await executeQuietSequence(repoPath, [['add', '--', ...files]]);
    }
  }, [executeQuietSequence, getActionFiles]);

  const handleUnstage = useCallback(async (repoPath: string, items: GitFile[], ignoreSelection = false) => {
    const files = getActionFiles(repoPath, 'staged', items, ignoreSelection);
    if (files.length > 0) {
      await executeQuietSequence(repoPath, [['reset', 'HEAD', '--', ...files]]);
    }
  }, [executeQuietSequence, getActionFiles]);

  const handleDiscard = useCallback(async (repoPath: string, items: GitFile[], ignoreSelection = false) => {
    const files = getActionFiles(repoPath, 'unstaged', items, ignoreSelection);
    if (files.length === 0 || !(await confirmDangerousAction('discard', translate('确认放弃所选 Git 更改？此操作不可撤销。')))) {
      return;
    }
    const targetItems = items.filter((item) => getGitFilePaths(item).some((path) => files.includes(path)));
    const trackedFiles = targetItems.filter((item) => item.status !== '??').flatMap(getGitFilePaths);
    const untrackedFiles = targetItems.filter((item) => item.status === '??').flatMap(getGitFilePaths);
    const commands: string[][] = [];
    if (trackedFiles.length > 0) {
      commands.push(['checkout', '--', ...trackedFiles]);
    }
    if (untrackedFiles.length > 0) {
      commands.push(['clean', '-fd', '--', ...untrackedFiles]);
    }
    await executeQuietSequence(repoPath, commands);
  }, [confirmDangerousAction, executeQuietSequence, getActionFiles]);

  const handleUntrack = useCallback(async (repoPath: string, items: GitFile[], ignoreSelection = false) => {
    const files = getActionFiles(repoPath, 'unstaged', items, ignoreSelection).filter((file) => items.some((item) => item.status !== '??' && getGitFilePaths(item).includes(file)));
    if (files.length === 0 || !(await confirmDangerousAction('untrack', translate('确认取消跟踪所选文件？本地文件不会被删除。')))) {
      return;
    }
    await executeQuietSequence(repoPath, [['rm', '--cached', '--', ...files]]);
  }, [confirmDangerousAction, executeQuietSequence, getActionFiles]);

  const handleIgnoreFiles = useCallback(async (repoPath: string, items: GitFile[]) => {
    const filePaths = Array.from(new Set(items.flatMap(getGitFilePaths)));
    if (filePaths.length === 0 || interactiveBusyRef.current) {
      return;
    }
    interactiveBusyRef.current = true;
    setInteractiveBusy(true);
    updateRepoState(repoPath, { busy: true, error: '' });
    try {
      await AppGo.AddGitIgnoreEntries(sessionId, repoPath, filePaths);
      updateRepoState(repoPath, { selectedUnstaged: [] });
      await loadRepository(repoPath, false, false);
    } catch (error) {
      updateRepoState(repoPath, {
        error: error instanceof Error ? error.message : translate('操作失败'),
      });
    } finally {
      updateRepoState(repoPath, { busy: false });
      interactiveBusyRef.current = false;
      setInteractiveBusy(false);
    }
  }, [loadRepository, sessionId, updateRepoState]);

  const handleCommit = useCallback(async (repoPath: string, amend = false, push = false) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    const mode = getGitCommitActionMode(state, push);
    if (mode === 'disabled') {
      return;
    }
    const message = state.commitMessage.trim();
    if (!message) {
      await window.lumeDialog?.alert?.(translate('请输入提交消息'));
      return;
    }
    const commands: string[][] = [];
    if (mode === 'autostage') {
      const unstagedFiles = Array.from(new Set(state.files.filter(isUnstagedFile).flatMap(getGitFilePaths)));
      if (unstagedFiles.length > 0) {
        commands.push(['add', '--', ...unstagedFiles]);
      }
    }
    commands.push(amend ? ['commit', '--amend', '-m', message] : ['commit', '-m', message]);
    if (push) {
      commands.push(['push']);
    }
    await executeInteractiveSequence(repoPath, commands, true);
  }, [executeInteractiveSequence, repoStates]);

  const handleToggleAmendMessage = useCallback(async (repoPath: string) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    if (state.busy || interactiveBusyRef.current) {
      return;
    }
    interactiveBusyRef.current = true;
    setInteractiveBusy(true);
    updateRepoState(repoPath, { busy: true, error: '' });
    try {
      const result = await invokeGit(sessionId, repoPath, ['log', '-1', '--pretty=%B'], false);
      if (result.success !== true) {
        throw new Error(result.error || translate('操作失败'));
      }
      const lastMessage = String(result.output || '').trim();
      updateRepoState(repoPath, {
        commitMessage: state.commitMessage.trim() === lastMessage ? '' : lastMessage,
      });
    } catch (error) {
      updateRepoState(repoPath, {
        error: error instanceof Error ? error.message : translate('操作失败'),
      });
    } finally {
      updateRepoState(repoPath, { busy: false });
      interactiveBusyRef.current = false;
      setInteractiveBusy(false);
    }
  }, [invokeGit, repoStates, sessionId, updateRepoState]);

  const handleInitializeRepository = useCallback(async (repoPath: string) => {
    await executeQuietSequence(repoPath, [['init']]);
  }, [executeQuietSequence]);

  const handleCreateBranch = useCallback(async (repoPath: string, branch: string) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    if (!branch || branch.startsWith('-') || branch === '@' || branch === state.branchName || state.branches.includes(branch)) {
      return;
    }
    await executeInteractiveSequence(repoPath, [['checkout', '-b', branch]]);
  }, [executeInteractiveSequence, repoStates]);

  const handleForcePush = useCallback(async (repoPath: string) => {
    if (await confirmDangerousAction('forcePush', translate('确认强制推送当前分支？远端历史可能被覆盖。'))) {
      await executeInteractiveSequence(repoPath, [['push', '--force']]);
    }
  }, [confirmDangerousAction, executeInteractiveSequence]);

  const handleSwitchBranch = useCallback(async (repoPath: string, branch: string) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    // - 开头会被 git 当成选项；@ 会被当成 HEAD，二者都不执行
    if (!branch || branch.startsWith('-') || branch === '@' || branch === state.branchName) {
      return;
    }
    // 末尾 -- 强制按分支解析：分支已被其他终端删除时不会退化成同名路径恢复
    await executeInteractiveSequence(repoPath, [['checkout', branch, '--']]);
  }, [executeInteractiveSequence, repoStates]);

  const confirmAction = useCallback(async (message: string) => {
    if (typeof window === 'undefined' || typeof window.lumeDialog?.confirm !== 'function') {
      return window.confirm(message);
    }
    const result = await window.lumeDialog.confirm(message, translate('操作确认'));
    return result === true || (typeof result === 'object' && result !== null && result.confirmed === true);
  }, []);

  const handleDeleteBranch = useCallback(async (repoPath: string, branch: string) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    if (!branch || branch.startsWith('-') || branch === state.branchName || state.busy || interactiveBusyRef.current) {
      return;
    }
    if (!(await confirmAction(translate('确认删除分支 {branch}？', { branch })))) {
      return;
    }
    interactiveBusyRef.current = true;
    setInteractiveBusy(true);
    updateRepoState(repoPath, { busy: true, error: '' });
    try {
      // 先安全删除，未合并时再单独确认强制删除，避免静默丢失提交
      const result = await invokeGit(sessionId, repoPath, ['branch', '-d', branch], false);
      if (result.success === true) {
        await loadRepository(repoPath, false, false);
        return;
      }
      const message = String(result.error || '');
      if (!/not fully merged|not merged/i.test(message)) {
        throw new Error(message || translate('操作失败'));
      }
      if (!(await confirmAction(translate('分支未合并，确认强制删除 {branch}？', { branch })))) {
        return;
      }
      const forceResult = await invokeGit(sessionId, repoPath, ['branch', '-D', branch], false);
      if (forceResult.success !== true) {
        throw new Error(forceResult.error || translate('操作失败'));
      }
      await loadRepository(repoPath, false, false);
    } catch (error) {
      updateRepoState(repoPath, {
        error: error instanceof Error ? error.message : String(error || translate('操作失败')),
      });
    } finally {
      updateRepoState(repoPath, { busy: false });
      interactiveBusyRef.current = false;
      setInteractiveBusy(false);
    }
  }, [confirmAction, invokeGit, loadRepository, repoStates, sessionId, updateRepoState]);

  const handlePull = useCallback(async (repoPath: string) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    if (state.busy || interactiveBusyRef.current || !state.upstreamName) {
      return;
    }
    await executeInteractiveSequence(repoPath, [['pull', '--no-edit']], false, true);
  }, [executeInteractiveSequence, repoStates]);

  const handleFetch = useCallback(async (repoPath: string) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    if (state.busy || interactiveBusyRef.current || !state.hasRemote) {
      return;
    }
    await executeInteractiveSequence(repoPath, [['fetch']], false, true);
  }, [executeInteractiveSequence, repoStates]);

  const handleRefresh = useCallback(async (repoPath: string) => {
    if (interactiveBusyRef.current || diffLoadingKey) {
      return;
    }
    interactiveBusyRef.current = true;
    setInteractiveBusy(true);
    try {
      await loadRepository(repoPath);
    } finally {
      interactiveBusyRef.current = false;
      setInteractiveBusy(false);
    }
  }, [diffLoadingKey, loadRepository]);

  const handleGitAutoRefreshIntervalChange = useCallback((repoPath: string, value: string) => {
    const normalizedValue = String(value || '').replace(/[^\d]/g, '');
    setAutoRefreshIntervals((current) => ({ ...current, [repoPath]: normalizedValue || '0' }));
    writeGitAutoRefreshInterval(normalizedServerId, repoPath, normalizedValue || '0');
  }, [normalizedServerId]);

  useEffect(() => {
    if (!isConnected) {
      return undefined;
    }
    let cancelled = false;
    const timers = new Set<ReturnType<typeof setTimeout>>();
    const schedule = (repoPath: string) => {
      const intervalSeconds = Number(autoRefreshIntervals[repoPath] || 0);
      if (!Number.isFinite(intervalSeconds) || intervalSeconds <= 0) {
        return;
      }
      const timer = window.setTimeout(async () => {
        timers.delete(timer);
        if (cancelled) {
          return;
        }
        if (
          !interactiveBusyRef.current
          && !diffLoadingKeyRef.current
          && !repoStatesRef.current[repoPath]?.busy
          && repoStatesRef.current[repoPath]?.loaded
        ) {
          await loadRepository(repoPath);
        }
        if (!cancelled) {
          schedule(repoPath);
        }
      }, Math.max(1, Math.floor(intervalSeconds)) * 1000);
      timers.add(timer);
    };
    repositoryPaths.forEach(schedule);
    return () => {
      cancelled = true;
      timers.forEach((timer) => window.clearTimeout(timer));
      timers.clear();
    };
  }, [autoRefreshIntervals, isConnected, loadRepository, repositoryPaths]);

  const readLatestGitFileContent = useCallback(async (repoPath: string, filePath: string, status: string) => {
    if (getPrimaryStatus(status) === 'D') {
      return '';
    }
    const cacheKey = `${repoPath}::${filePath}`;
    let mtime = Number.NaN;
    let size = Number.NaN;
    try {
      const metadata = await AppGo.GetGitFileModTime(reviewTerminalId, repoPath, filePath) as { mtime?: unknown; size?: unknown };
      mtime = Number(metadata?.mtime);
      size = Number(metadata?.size);
      const cached = diffFileCacheRef.current.get(cacheKey);
      if (cached && cached.mtime === mtime && cached.size === size) {
        return cached.content;
      }
    } catch {}
    const content = String(await AppGo.ReadFile(reviewTerminalId, joinRemoteRepositoryPath(repoPath, filePath)));
    if (Number.isFinite(mtime) && Number.isFinite(size)) {
      diffFileCacheRef.current.set(cacheKey, { mtime, size, content });
    }
    return content;
  }, [reviewTerminalId]);

  const emitGitReview = useCallback((targetPath: string, before: string, after: string, isNewFile: boolean) => {
    const reviewId = `git-review-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
    window.dispatchEvent(new CustomEvent('git-change-review-required', {
      detail: {
        review: {
          reviewId,
          requestId: reviewId,
          sessionId: reviewTerminalId,
          source: 'git',
          path: targetPath,
          toolName: 'Git',
          isNewFile,
          blocks: [{
            before,
            after,
            startLine: 1,
            matchedStartLine: 1,
          }],
        },
        terminalId: reviewTerminalId,
      },
    }));
  }, [reviewTerminalId]);

  const handleOpenDiff = useCallback(async (repoPath: string, file: GitFile, staged: boolean) => {
    if (diffLoadingKey || interactiveBusyRef.current) {
      return;
    }
    const filePaths = getGitFilePaths(file);
    const targetPath = filePaths[filePaths.length - 1] || '';
    if (!targetPath) {
      return;
    }
    const loadingKey = `${repoPath}::${file.file}`;
    setDiffLoadingKey(loadingKey);
    try {
      const latestContent = await readLatestGitFileContent(repoPath, targetPath, file.status);
      const isNewFile = file.status === '??' || (staged && file.status?.[0] === 'A');
      const baseArgs = isNewFile
        ? null
        : staged
          ? ['show', `HEAD:${targetPath}`]
          : ['show', `:${targetPath}`];
      let beforeContent = '';
      if (baseArgs) {
        const baseResult = await invokeGit(reviewTerminalId, repoPath, baseArgs, false);
        if (baseResult.success !== true) {
          throw new Error(baseResult.error || translate('差异预览失败'));
        }
        beforeContent = String(baseResult.output || '');
      }
      emitGitReview(targetPath, beforeContent, String(latestContent || ''), isNewFile);
      updateRepoState(repoPath, { error: '' });
    } catch (error) {
      updateRepoState(repoPath, {
        error: error instanceof Error ? error.message : translate('差异预览失败'),
      });
    } finally {
      setDiffLoadingKey('');
    }
  }, [diffLoadingKey, emitGitReview, invokeGit, interactiveBusy, readLatestGitFileContent, updateRepoState]);

  const handleOpenCommitDiff = useCallback(async (repoPath: string, log: GitLog, file: GitFile) => {
    if (diffLoadingKey || interactiveBusyRef.current) {
      return;
    }
    const filePaths = getGitFilePaths(file);
    const targetPath = filePaths[filePaths.length - 1] || '';
    if (!targetPath) {
      return;
    }
    const loadingKey = `${repoPath}::${log.hash}::${file.file}`;
    setDiffLoadingKey(loadingKey);
    try {
      // 提交内文件：新版取该提交，旧版取父提交；重命名时旧路径逐个回退查找
      const readAtRevision = async (revision: string, path: string) => {
        const result = await invokeGit(reviewTerminalId, repoPath, ['show', `${revision}:${path}`], false);
        return result.success === true ? String(result.output || '') : null;
      };
      const afterContent = await readAtRevision(log.hash, targetPath);
      let beforeContent: string | null = null;
      for (const candidatePath of filePaths) {
        beforeContent = await readAtRevision(`${log.hash}^`, candidatePath);
        if (beforeContent !== null) {
          break;
        }
      }
      if (afterContent === null && beforeContent === null) {
        throw new Error(translate('差异预览失败'));
      }
      emitGitReview(targetPath, beforeContent ?? '', afterContent ?? '', beforeContent === null);
      updateRepoState(repoPath, { error: '' });
    } catch (error) {
      updateRepoState(repoPath, {
        error: error instanceof Error ? error.message : translate('差异预览失败'),
      });
    } finally {
      setDiffLoadingKey('');
    }
  }, [diffLoadingKey, emitGitReview, invokeGit, reviewTerminalId, updateRepoState]);

  const handleCopy = useCallback(async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
    } catch {
      await window.lumeDialog?.alert?.(translate('复制失败'));
    }
  }, []);

  const handleCopyRepositoryPath = useCallback(async (repoPath: string) => {
    try {
      await navigator.clipboard.writeText(repoPath);
      setCopiedRepositoryPath(repoPath);
      if (copiedRepositoryPathTimerRef.current) {
        window.clearTimeout(copiedRepositoryPathTimerRef.current);
      }
      copiedRepositoryPathTimerRef.current = window.setTimeout(() => {
        copiedRepositoryPathTimerRef.current = 0;
        setCopiedRepositoryPath((current) => current === repoPath ? '' : current);
      }, 2000);
    } catch {}
  }, []);

  const handleCopyGitDiff = useCallback(async (repoPath: string, type: 'staged' | 'unstaged' | 'commit', items: GitFile[], hash = '') => {
    const filePaths = Array.from(new Set(items.flatMap(getGitFilePaths)));
    const args = type === 'commit'
      ? ['show', '--format=fuller', '--patch', '--find-renames', '--find-copies', '--binary', hash, ...(filePaths.length > 0 ? ['--', ...filePaths] : [])]
      : type === 'staged'
        ? ['diff', '--cached', '--patch', '--find-renames', '--find-copies', '--binary', ...(filePaths.length > 0 ? ['--', ...filePaths] : [])]
        : ['diff', '--patch', '--find-renames', '--find-copies', '--binary', ...(filePaths.length > 0 ? ['--', ...filePaths] : [])];
    const result = await invokeGit(sessionId, repoPath, args, false);
    if (result.success !== true) {
      updateRepoState(repoPath, { error: result.error || translate('操作失败') });
      return;
    }
    await handleCopy(String(result.output || ''));
  }, [handleCopy, invokeGit, sessionId, updateRepoState]);

  const openGitFileContextMenu = useCallback((
    event: { preventDefault: () => void; stopPropagation: () => void; clientX: number; clientY: number },
    repoPath: string,
    type: 'staged' | 'unstaged',
    items: GitFile[],
    index: number,
  ) => {
    event.preventDefault();
    event.stopPropagation();
    const selectedItems = getContextSelectedItems(repoPath, type, items, index);
    if (selectedItems.length === 0) {
      return;
    }
    const menuItems: GlobalContextMenuItem[] = type === 'staged'
      ? [
          { key: 'unstage', label: translate('取消暂存'), onSelect: () => { void handleUnstage(repoPath, selectedItems); } },
          { type: 'divider', key: 'divider' },
          { key: 'copy-diff', label: translate('复制完整 Git Diff'), onSelect: () => { void handleCopyGitDiff(repoPath, 'staged', selectedItems); } },
          { key: 'copy-command', label: translate('复制完整 Git Diff(命令)'), onSelect: () => { void handleCopy(buildGitDiffCommand(repoPath, 'staged', Array.from(new Set(selectedItems.flatMap(getGitFilePaths))))); } },
        ]
      : [
          { key: 'stage', label: translate('暂存更改'), onSelect: () => { void handleStage(repoPath, selectedItems); } },
          { key: 'discard', label: translate('放弃更改'), danger: true, onSelect: () => { void handleDiscard(repoPath, selectedItems); } },
          { type: 'divider', key: 'divider-actions' },
          { key: 'ignore', label: translate('添加到忽略项'), onSelect: () => { void handleIgnoreFiles(repoPath, selectedItems); } },
          { key: 'untrack', label: translate('不再跟踪此文件'), danger: true, onSelect: () => { void handleUntrack(repoPath, selectedItems); } },
          { type: 'divider', key: 'divider-copy' },
          { key: 'copy-diff', label: translate('复制完整 Git Diff'), onSelect: () => { void handleCopyGitDiff(repoPath, 'unstaged', selectedItems); } },
          { key: 'copy-command', label: translate('复制完整 Git Diff(命令)'), onSelect: () => { void handleCopy(buildGitDiffCommand(repoPath, 'unstaged', Array.from(new Set(selectedItems.flatMap(getGitFilePaths))))); } },
        ];
    openGlobalContextMenu({
      x: event.clientX,
      y: event.clientY,
      items: menuItems,
    });
  }, [getContextSelectedItems, handleCopy, handleCopyGitDiff, handleDiscard, handleIgnoreFiles, handleStage, handleUnstage, handleUntrack]);

  const openGitDrawerContextMenu = useCallback((
    event: { preventDefault: () => void; stopPropagation: () => void; clientX: number; clientY: number },
    repoPath: string,
    type: 'staged' | 'unstaged',
    items: GitFile[],
  ) => {
    event.preventDefault();
    event.stopPropagation();
    const filePaths = getActionFiles(repoPath, type, items);
    openGlobalContextMenu({
      x: event.clientX,
      y: event.clientY,
      items: [
        { key: 'copy-diff', label: translate('复制完整 Git Diff'), onSelect: () => { void handleCopyGitDiff(repoPath, type, items.filter((item) => filePaths.some((path) => getGitFilePaths(item).includes(path)))); } },
        { key: 'copy-command', label: translate('复制完整 Git Diff(命令)'), onSelect: () => { void handleCopy(buildGitDiffCommand(repoPath, type, filePaths)); } },
      ],
    });
  }, [getActionFiles, handleCopy, handleCopyGitDiff]);

  const openGitLogContextMenu = useCallback((
    event: { preventDefault: () => void; stopPropagation: () => void; clientX: number; clientY: number },
    repoPath: string,
    log: GitLog,
  ) => {
    const filePaths = Array.from(new Set(log.files.flatMap(getGitFilePaths)));
    event.preventDefault();
    event.stopPropagation();
    openGlobalContextMenu({
      x: event.clientX,
      y: event.clientY,
      items: [
        { key: 'copy-diff', label: translate('复制完整 Git Diff'), onSelect: () => { void handleCopyGitDiff(repoPath, 'commit', log.files, log.hash); } },
        { key: 'copy-command', label: translate('复制完整 Git Diff(命令)'), onSelect: () => { void handleCopy(buildGitDiffCommand(repoPath, 'commit', filePaths, log.hash)); } },
        { type: 'divider', key: 'divider-copy' },
        { key: 'copy-hash', label: translate('复制哈希'), onSelect: () => { void handleCopy(log.hash); } },
        { key: 'copy-message', label: translate('复制提交消息'), onSelect: () => { void handleCopy(log.subject); } },
      ],
    });
  }, [handleCopy, handleCopyGitDiff]);

  const openGitRepositoryContextMenu = useCallback((
    event: { preventDefault: () => void; stopPropagation: () => void; clientX: number; clientY: number },
    repoPath: string,
  ) => {
    event.preventDefault();
    event.stopPropagation();
    const name = repoPath.split('/').filter(Boolean).pop() || repoPath;
    openGlobalContextMenu({
      x: event.clientX,
      y: event.clientY,
      items: [
        { key: 'copy-name', label: translate('复制仓库名'), onSelect: () => { void handleCopy(name); } },
        { key: 'copy-path', label: translate('复制仓库路径'), onSelect: () => { void handleCopyRepositoryPath(repoPath); } },
      ],
    });
  }, [handleCopy, handleCopyRepositoryPath]);

  const openGitRemoteActionsMenu = useCallback((event: ReactMouseEvent<HTMLButtonElement>, repoPath: string) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    const rect = event.currentTarget.getBoundingClientRect();
    const menuDisabled = Boolean(interactiveBusy || diffLoadingKey || state.busy);
    openGlobalContextMenu({
      x: Math.max(8, rect.right - 160),
      y: rect.bottom + 4,
      estimatedWidth: 160,
      estimatedHeight: 120,
      items: [
        {
          key: 'pull',
          label: translate('拉取'),
          disabled: menuDisabled || !state.upstreamName,
          onSelect: () => { void handlePull(repoPath); },
        },
        {
          key: 'fetch',
          label: translate('抓取'),
          disabled: menuDisabled || !state.hasRemote,
          onSelect: () => { void handleFetch(repoPath); },
        },
        { type: 'divider', key: 'divider-remote' },
        {
          key: 'force-push',
          label: translate('强制推送'),
          danger: true,
          disabled: menuDisabled || !state.hasRemote,
          onSelect: () => { void handleForcePush(repoPath); },
        },
      ],
    });
  }, [diffLoadingKey, handleFetch, handleForcePush, handlePull, interactiveBusy, repoStates]);

  const renderFileList = (repoPath: string, type: 'staged' | 'unstaged', items: GitFile[]) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    const selected = type === 'staged' ? state.selectedStaged : state.selectedUnstaged;
    const controlsDisabled = Boolean(diffLoadingKey || interactiveBusy);
    if (items.length === 0) {
      return <div className="px-2 py-3 text-center text-xs text-tertiary">{translate('无内容')}</div>;
    }
    return items.map((file, index) => {
      const deletedPlaceholder = file.deletedPlaceholder === true;
      const rowEffect = state.rowEffects[file.rowKey || ''];
      const rowInteractive = !controlsDisabled && !deletedPlaceholder;
      return (
        <div
          key={file.rowKey || `${type}-${file.status}-${file.file}`}
          className={`git-repository-file-row group flex min-h-[36px] min-w-0 items-center gap-2 border-b border-line-subtle px-2 py-1.5 text-xs ${selected.includes(file.file) ? 'bg-accent-dim' : 'hover:bg-hover'}${deletedPlaceholder ? ' git-repository-deleted-placeholder' : ''}${rowEffect ? ` git-repository-visual-effect git-repository-visual-effect-${rowEffect.effect}` : ''}`}
          style={getGitRowAnimationStyle(rowEffect)}
          onClick={(event) => {
            if (rowInteractive) {
              handleFileSelection(repoPath, type, items, index, event);
            }
          }}
          onContextMenu={(event) => {
            if (rowInteractive) {
              openGitFileContextMenu(event, repoPath, type, items, index);
            }
          }}
          onDoubleClick={() => {
            if (rowInteractive) {
              void handleOpenDiff(repoPath, file, type === 'staged');
            }
          }}
          data-git-row-key={file.rowKey || `${type}:${file.file}`}
        >
          <span className={`w-4 shrink-0 text-center font-mono font-bold ${getStatusClass(file.status)}`}>{getPrimaryStatus(file.status)}</span>
          <Tiptop text={file.file} className="min-w-0 flex-1">
            <span className="block min-w-0 truncate text-primary">{file.file}</span>
          </Tiptop>
          {!deletedPlaceholder ? (
            <Tiptop text={translate('打开差异')}>
              <button
                type="button"
                aria-label={translate('打开差异')}
                disabled={!rowInteractive}
                className="hidden h-6 w-6 shrink-0 items-center justify-center rounded text-muted hover:bg-hover hover:text-primary group-hover:inline-flex disabled:cursor-not-allowed disabled:opacity-45"
                onClick={(event) => {
                  event.stopPropagation();
                  void handleOpenDiff(repoPath, file, type === 'staged');
                }}
              >
                {diffLoadingKey === `${repoPath}::${file.file}` ? <RefreshCw size={13} className="animate-spin" /> : <GitCommit size={13} />}
              </button>
            </Tiptop>
          ) : null}
          {type === 'unstaged' && !deletedPlaceholder ? (
            <>
              <Tiptop text={translate('放弃更改')}>
                <button
                  type="button"
                  aria-label={translate('放弃更改')}
                  disabled={!rowInteractive}
                  className="hidden h-6 w-6 shrink-0 items-center justify-center rounded text-danger hover:bg-hover group-hover:inline-flex disabled:cursor-not-allowed disabled:opacity-45"
                  onClick={(event) => {
                    event.stopPropagation();
                    void handleDiscard(repoPath, [file], true);
                  }}
                >
                  <X size={13} />
                </button>
              </Tiptop>
              <Tiptop text={translate('暂存更改')}>
                <button
                  type="button"
                  aria-label={translate('暂存更改')}
                  disabled={!rowInteractive}
                  className="hidden h-6 w-6 shrink-0 items-center justify-center rounded text-success hover:bg-hover group-hover:inline-flex disabled:cursor-not-allowed disabled:opacity-45"
                  onClick={(event) => {
                    event.stopPropagation();
                    void handleStage(repoPath, [file], true);
                  }}
                >
                  <Check size={13} />
                </button>
              </Tiptop>
              <Tiptop text={translate('取消跟踪')}>
                <button
                  type="button"
                  aria-label={translate('取消跟踪')}
                  disabled={!rowInteractive}
                  className="hidden h-6 w-6 shrink-0 items-center justify-center rounded text-warning hover:bg-hover group-hover:inline-flex disabled:cursor-not-allowed disabled:opacity-45"
                  onClick={(event) => {
                    event.stopPropagation();
                    void handleUntrack(repoPath, [file], true);
                  }}
                >
                  <Trash2 size={13} />
                </button>
              </Tiptop>
            </>
          ) : null}
        </div>
      );
    });
  };

  const renderRepository = (repoPath: string, index: number) => {
    const state = repoStates[repoPath] || createEmptyRepoState();
    const staged = state.stagedRows;
    const unstaged = state.unstagedRows;
    const stagedItems = state.files.filter(isStagedFile);
    const unstagedItems = state.files.filter(isUnstagedFile);
    const selectedCandidate = terminalCandidates.find((item) => item.sessionId === selectedTerminalId);
    const controlsDisabled = Boolean(diffLoadingKey || interactiveBusy);
    const commitMode = getGitCommitActionMode(state, false);
    const commitPushMode = getGitCommitActionMode(state, true);
    // detached HEAD 时 branchName 为空，用 HEAD 占位但保留切换分支入口
    const branchLabel = state.branchName
      || (state.loaded && state.isRepository === true && state.branches.length > 0 ? 'HEAD' : '');
    return (
      <div key={repoPath} className="git-repository-card">
        <div className="git-repository-header" onContextMenu={(event) => openGitRepositoryContextMenu(event, repoPath)}>
          <div className="git-repository-header-main">
            <GitBranch size={14} className="shrink-0 text-accent" />
            <div className="min-w-0 flex-1">
              <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                <span className="min-w-0 truncate text-sm font-bold text-primary">{repoPath.split('/').filter(Boolean).pop() || repoPath}</span>
                {branchLabel ? (
                  <Tiptop text={translate('切换分支')} className="min-w-0">
                    <button
                      type="button"
                      className="git-repository-branch"
                      disabled={controlsDisabled || state.busy}
                      onClick={() => setBranchPickerRepo(repoPath)}
                    >
                      {branchLabel}
                    </button>
                  </Tiptop>
                ) : null}
              </div>
              <Tiptop text={copiedRepositoryPath === repoPath ? translate('已复制!') : repoPath} className="min-w-0">
                <button type="button" className="git-repository-path-button" onClick={() => void handleCopyRepositoryPath(repoPath)}>
                  {copiedRepositoryPath === repoPath ? translate('已复制!') : repoPath}
                </button>
              </Tiptop>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            {state.isRepository === true ? (
              <Tiptop text={translate('新建分支')}>
                <button type="button" aria-label={translate('新建分支')} className="git-repository-icon-button text-accent" disabled={controlsDisabled || state.busy} onClick={() => setCreateBranchRepo(repoPath)}><GitBranchPlus size={14} /></button>
              </Tiptop>
            ) : null}
            <Tiptop text={translate('远端操作')}>
              <button type="button" aria-label={translate('远端操作')} className="git-repository-icon-button" disabled={controlsDisabled || state.busy || !state.hasRemote} onClick={(event) => openGitRemoteActionsMenu(event, repoPath)}><CloudDownload size={14} /></button>
            </Tiptop>
            <Tiptop text={translate('刷新')}>
              <button type="button" aria-label={translate('刷新')} className="git-repository-icon-button" disabled={controlsDisabled || state.busy} onClick={() => void handleRefresh(repoPath)}><RefreshCw size={14} className={state.loading ? 'animate-spin' : ''} /></button>
            </Tiptop>
            <Tiptop text={translate('移除仓库')}>
              <button type="button" aria-label={translate('移除仓库')} className="git-repository-icon-button text-danger" disabled={controlsDisabled || state.busy} onClick={() => handleRemoveRepository(repoPath)}><Trash2 size={14} /></button>
            </Tiptop>
          </div>
        </div>
        {state.channelBusy ? (
          <div className="git-repository-error git-repository-channel-busy" role="status">
            {translate('服务器连接通道已满，相关操作已暂停')}
          </div>
        ) : null}
        {state.error ? (
          <div className="git-repository-error" role="alert">
            {state.error === '无法确认终端已空闲，请检查终端，或切换终端、重新连接后重试。' ? strictTranslate(state.error) : state.error}
          </div>
        ) : null}
        {state.loading && !state.loaded ? (
          <div className="git-repository-loading"><RefreshCw size={15} className="animate-spin" />{translate('加载中...')}</div>
        ) : state.isRepository === false ? (
          <div className="git-repository-uninitialized">
            <button type="button" disabled={controlsDisabled || state.busy} onClick={() => void handleInitializeRepository(repoPath)}>
              <GitBranch size={13} />
              {translate('初始化本地仓库')}
            </button>
          </div>
        ) : (
          <>
            <div className="git-repository-terminal-row">
              <Terminal size={13} className="shrink-0 text-tertiary" />
              <span className="truncate text-xs text-secondary">{translate('操作终端')}: {selectedCandidate ? getCandidateLabel(selectedCandidate, terminalLabels) : translate('当前终端')}</span>
              <label className="git-repository-auto-refresh">
                <span>{translate('自动刷新')}</span>
                <input
                  type="number"
                  min="0"
                  step="1"
                  inputMode="numeric"
                  id={`git-auto-refresh-${normalizedServerId}-${index}`}
                  value={autoRefreshIntervals[repoPath] || '0'}
                  aria-label={translate('自动刷新')}
                  disabled={controlsDisabled || state.busy}
                  onChange={(event) => handleGitAutoRefreshIntervalChange(repoPath, event.target.value)}
                />
                <span>s</span>
              </label>
              <div className="ml-auto" ref={(element) => { terminalPickerRefsRef.current[repoPath] = element; }}>
                <Tiptop text={translate('指派终端')}>
                  <button type="button" aria-label={translate('指派终端')} className="git-repository-terminal-button" disabled={controlsDisabled} onClick={() => { setTerminalPickerRepo((current) => current === repoPath ? '' : repoPath); void loadTerminalCandidates(); }}><ChevronDown size={13} /></button>
                </Tiptop>
                {terminalPickerRepo === repoPath ? (
                  <div className="git-repository-terminal-menu">
                    {terminalLoading ? <div className="git-repository-terminal-empty">{translate('正在加载终端...')}</div> : null}
                    {!terminalLoading && terminalCandidates.map((candidate) => (
                      <button
                        key={candidate.sessionId}
                        type="button"
                        className={`git-repository-terminal-option${candidate.sessionId === selectedTerminalId ? ' active' : ''}`}
                        disabled={candidate.busy}
                        onClick={() => {
                          setSelectedTerminalId(candidate.sessionId);
                          setTerminalPickerRepo('');
                        }}
                      >
                        <Terminal size={12} />
                        <span className="min-w-0 flex-1 truncate">{getCandidateLabel(candidate, terminalLabels)}</span>
                        {candidate.recommended ? <span className="git-repository-terminal-badge">{translate('推荐')}</span> : null}
                        <span className={candidate.busy ? 'text-warning' : 'text-success'}>{candidate.busy ? translate('忙碌') : translate('空闲')}</span>
                      </button>
                    ))}
                    {!terminalLoading && terminalCandidates.length === 0 ? <div className="git-repository-terminal-empty">{translate('没有可用的终端')}</div> : null}
                  </div>
                ) : null}
              </div>
            </div>
            <textarea
              id={`git-commit-message-${normalizedServerId}-${index}`}
              className="git-repository-commit-message"
              value={state.commitMessage}
              onChange={(event) => updateRepoState(repoPath, { commitMessage: event.target.value })}
              onKeyDown={(event) => {
                if (event.key === 'Enter' && (event.ctrlKey || event.metaKey)) {
                  event.preventDefault();
                  if (!controlsDisabled && !state.busy && commitMode !== 'disabled') {
                    void handleCommit(repoPath);
                  }
                }
              }}
              placeholder={translate('请输入提交消息')}
              disabled={controlsDisabled || state.busy}
            />
            <div className="git-repository-commit-actions">
              <button type="button" className={`git-repository-commit-${commitMode}`} disabled={controlsDisabled || state.busy || commitMode === 'disabled'} onClick={() => void handleCommit(repoPath)}><GitCommit size={13} />{translate('提交')}</button>
              <button
                type="button"
                className={`git-repository-commit-${commitMode}`}
                disabled={controlsDisabled || state.busy || commitMode === 'disabled'}
                onClick={() => void handleCommit(repoPath, true)}
                onContextMenu={(event) => {
                  event.preventDefault();
                  void handleToggleAmendMessage(repoPath);
                }}
              >
                <GitCommit size={13} />{translate('提交(修改)')}
              </button>
              <button type="button" className={`git-repository-commit-${commitPushMode}`} disabled={controlsDisabled || state.busy || commitPushMode === 'disabled'} onClick={() => void handleCommit(repoPath, false, true)}><Send size={13} />{translate('提交并推送')}</button>
            </div>
            <div className="git-repository-drawer">
              <div className="git-repository-drawer-header" onContextMenu={(event) => openGitDrawerContextMenu(event, repoPath, 'staged', stagedItems)}>
                <button type="button" className="git-repository-drawer-toggle" disabled={controlsDisabled} onClick={() => updateRepoState(repoPath, { stagedExpanded: !state.stagedExpanded })}>
                  {state.stagedExpanded ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                  <span>{translate('已暂存')}</span>
                  <span className="git-repository-count">{stagedItems.length}</span>
                </button>
                <span className="ml-auto" />
                <Tiptop text={translate('取消暂存所有')}>
                  <button type="button" aria-label={translate('取消暂存所有')} className="git-repository-drawer-action" disabled={controlsDisabled} onClick={() => void handleUnstage(repoPath, stagedItems, true)}><X size={13} /></button>
                </Tiptop>
              </div>
              {state.stagedExpanded ? <div className="git-repository-file-list" ref={(element) => { gitDrawerScrollerRefs.current[`${repoPath}::staged`] = element; }}>{renderFileList(repoPath, 'staged', staged)}</div> : null}
            </div>
            <div className="git-repository-drawer">
              <div className="git-repository-drawer-header" onContextMenu={(event) => openGitDrawerContextMenu(event, repoPath, 'unstaged', unstagedItems)}>
                <button type="button" className="git-repository-drawer-toggle" disabled={controlsDisabled} onClick={() => updateRepoState(repoPath, { unstagedExpanded: !state.unstagedExpanded })}>
                  {state.unstagedExpanded ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                  <span>{translate('未暂存')}</span>
                  <span className="git-repository-count">{unstagedItems.length}</span>
                </button>
                <span className="ml-auto" />
                <Tiptop text={translate('还原所有')}>
                  <button type="button" aria-label={translate('还原所有')} className="git-repository-drawer-action text-danger" disabled={controlsDisabled} onClick={() => void handleDiscard(repoPath, unstagedItems, true)}><X size={13} /></button>
                </Tiptop>
                <Tiptop text={translate('暂存所有')}>
                  <button type="button" aria-label={translate('暂存所有')} className="git-repository-drawer-action text-success" disabled={controlsDisabled} onClick={() => void handleStage(repoPath, unstagedItems, true)}><Check size={13} /></button>
                </Tiptop>
              </div>
              {state.unstagedExpanded ? <div className="git-repository-file-list" ref={(element) => { gitDrawerScrollerRefs.current[`${repoPath}::unstaged`] = element; }}>{renderFileList(repoPath, 'unstaged', unstaged)}</div> : null}
            </div>
            <div className={`git-repository-drawer git-repository-log-sync-${state.remoteSyncStatus}`}>
              <div className="git-repository-drawer-header">
                <button type="button" className="git-repository-drawer-toggle" disabled={controlsDisabled} onClick={() => updateRepoState(repoPath, { logsExpanded: !state.logsExpanded })}>
                  {state.logsExpanded ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                  <span>{translate('提交记录')}</span>
                  <span className="git-repository-count">{state.logs.length}</span>
                </button>
                <Tiptop text={getGitRemoteSyncTip(state)}>
                  <span className={`git-repository-log-sync-text git-repository-log-sync-text-${state.remoteSyncStatus}`}>
                    {state.remoteSyncStatus === 'synced'
                      ? translate('本地与远端一致')
                      : state.remoteSyncStatus === 'diverged'
                        ? translate('本地与远端不一致')
                        : state.remoteSyncStatus === 'no-upstream'
                          ? translate('未关联上游')
                          : translate('无远端')}
                  </span>
                </Tiptop>
              </div>
              {state.logsExpanded ? (
                <div className="git-repository-log-list" ref={(element) => { gitDrawerScrollerRefs.current[`${repoPath}::logs`] = element; }}>
                  {state.loading && state.logRows.length === 0 ? (
                    <div className="git-repository-loading"><RefreshCw size={13} className="animate-spin" />{translate('加载中...')}</div>
                  ) : state.logsLoadFailed ? (
                    <div className="px-2 py-3 text-center text-xs text-danger">{translate('加载提交记录失败')}</div>
                  ) : state.logRows.length === 0 ? (
                    <div className="px-2 py-3 text-center text-xs text-tertiary">{translate('暂无历史')}</div>
                  ) : state.logRows.map((log) => (
                    <div
                      key={log.rowKey || log.hash}
                      data-git-row-key={log.rowKey || `logs:${log.hash}`}
                      className={`git-repository-log-item${log.deletedPlaceholder ? ' git-repository-deleted-placeholder' : ''}${state.rowEffects[log.rowKey || ''] ? ` git-repository-visual-effect git-repository-visual-effect-${state.rowEffects[log.rowKey || ''].effect}` : ''}`}
                      style={getGitRowAnimationStyle(state.rowEffects[log.rowKey || ''])}
                    >
                      <div className="git-repository-log-main" onContextMenu={(event) => openGitLogContextMenu(event, repoPath, log)}>
                        <button
                          type="button"
                          className="git-repository-log-toggle"
                          aria-expanded={state.expandedLogHash === log.hash}
                          disabled={controlsDisabled}
                          onClick={() => updateRepoState(repoPath, { expandedLogHash: state.expandedLogHash === log.hash ? '' : log.hash })}
                        >
                          {state.expandedLogHash === log.hash ? <ChevronDown size={12} className="shrink-0" /> : <ChevronRight size={12} className="shrink-0" />}
                          <span className="shrink-0 font-mono text-accent">{log.shortHash}</span>
                          <Tiptop text={log.subject} className="min-w-0 flex-1">
                            <span className="block min-w-0 truncate text-primary">{log.subject}</span>
                          </Tiptop>
                        </button>
                        <Tiptop text={translate('复制哈希')}>
                          <button type="button" aria-label={translate('复制哈希')} className="git-repository-copy-button" disabled={controlsDisabled} onClick={() => void handleCopy(log.hash)}><Clipboard size={12} /></button>
                        </Tiptop>
                      </div>
                      <div className="truncate px-2 pb-1 text-[10px] text-tertiary">{log.author} · {log.date}</div>
                      {state.expandedLogHash === log.hash ? (
                        <div className="git-repository-log-files">
                          {log.files.map((file) => (
                            <div
                              key={`${log.hash}-${file.file}`}
                              className="group flex min-w-0 items-center gap-2"
                              onDoubleClick={() => {
                                if (!controlsDisabled) {
                                  void handleOpenCommitDiff(repoPath, log, file);
                                }
                              }}>
                              <span className={getStatusClass(file.status)}>{getPrimaryStatus(file.status)}</span>
                              <span className="min-w-0 flex-1 truncate">{file.file}</span>
                              <Tiptop text={translate('打开差异')}>
                                <button
                                  type="button"
                                  aria-label={translate('打开差异')}
                                  disabled={controlsDisabled}
                                  className="hidden h-6 w-6 shrink-0 items-center justify-center rounded text-muted hover:bg-hover hover:text-primary group-hover:inline-flex disabled:cursor-not-allowed disabled:opacity-45"
                                  onClick={(event) => {
                                    event.stopPropagation();
                                    void handleOpenCommitDiff(repoPath, log, file);
                                  }}>
                                  {diffLoadingKey === `${repoPath}::${log.hash}::${file.file}` ? <RefreshCw size={13} className="animate-spin" /> : <GitCommit size={13} />}
                                </button>
                              </Tiptop>
                            </div>
                          ))}
                        </div>
                      ) : null}
                    </div>
                  ))}
                </div>
              ) : null}
            </div>
          </>
        )}
      </div>
    );
  };

  return (
    <div className="probe-extension-panel">
      <div className="git-repository-content">
        <div className="git-repository-manager">
          <div className="git-repository-input-row">
            <input
              id={`git-repository-path-input-${normalizedServerId}`}
              value={repositoryInput}
              onChange={(event) => setRepositoryInput(event.target.value)}
              disabled={Boolean(diffLoadingKey || interactiveBusy)}
              onKeyDown={(event) => {
                if (event.key === 'Enter') {
                  event.preventDefault();
                  handleAddRepository();
                }
              }}
              placeholder={translate('输入远程 Git 仓库绝对路径')}
            />
            <Tiptop text={translate('刷新')}>
              <button type="button" aria-label={translate('刷新')} className="git-repository-input-action" disabled={repositoryPaths.length === 0 || Boolean(diffLoadingKey || interactiveBusy)} onClick={() => { void (async () => { for (const repoPath of repositoryPaths) await handleRefresh(repoPath); })(); }}>
                <RefreshCw size={14} className={interactiveBusy ? 'animate-spin' : ''} />
              </button>
            </Tiptop>
            <Tiptop text={translate('添加 Git 仓库')}>
              <button type="button" aria-label={translate('添加 Git 仓库')} className="git-repository-input-action git-repository-input-add" disabled={!repositoryInput.trim() || Boolean(diffLoadingKey || interactiveBusy)} onClick={handleAddRepository}>
                <Plus size={14} />
              </button>
            </Tiptop>
          </div>
          {repositoryPaths.length === 0 ? (
            <div className="git-repository-empty">
              <GitBranch size={14} />
              <span>{translate('仓库列表为空')}</span>
            </div>
          ) : null}
        </div>
        <div className="git-repository-list">
          {repositoryPaths.map((repoPath, index) => renderRepository(repoPath, index))}
        </div>
      </div>
      <GitBranchPickerModal
        open={Boolean(branchPickerRepo)}
        repoPath={branchPickerRepo}
        branches={repoStates[branchPickerRepo]?.branches || []}
        currentBranch={repoStates[branchPickerRepo]?.branchName || ''}
        busy={Boolean(interactiveBusy || repoStates[branchPickerRepo]?.busy)}
        onClose={() => setBranchPickerRepo('')}
        onSwitch={(branch) => {
          const target = branchPickerRepo;
          setBranchPickerRepo('');
          if (target) {
            void handleSwitchBranch(target, branch);
          }
        }}
        onDelete={(branch) => {
          const target = branchPickerRepo;
          setBranchPickerRepo('');
          if (target) {
            void handleDeleteBranch(target, branch);
          }
        }}
      />
      <GitCreateBranchModal
        open={Boolean(createBranchRepo)}
        branches={repoStates[createBranchRepo]?.branches || []}
        currentBranch={repoStates[createBranchRepo]?.branchName || ''}
        busy={Boolean(interactiveBusy || repoStates[createBranchRepo]?.busy)}
        onClose={() => setCreateBranchRepo('')}
        onCreate={(branch) => {
          const target = createBranchRepo;
          setCreateBranchRepo('');
          if (target) {
            void handleCreateBranch(target, branch);
          }
        }}
      />
    </div>
  );
}

export default memo(GitRepositoryPanel, (previous, next) => (
  previous.serverId === next.serverId
  && previous.sessionId === next.sessionId
  && previous.isConnected === next.isConnected
  && previous.terminals === next.terminals
  && previous.language === next.language
));