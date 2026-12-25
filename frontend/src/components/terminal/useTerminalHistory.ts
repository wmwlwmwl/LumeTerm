import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import type * as React from 'react';
import * as AppGo from '../../../bindings/lumeterm/internal/wailsapp/app';
import type { I18nKey } from '../../i18n.ts';
import { warnDev } from '../../utils/devLog';
import type { QuickCommandsHandle } from '../QuickCommands.tsx';

export interface HistoryItem {
  id: string | number;
  command: string;
}

type HistoryResult = { scope: string | null } & (
  { status: 'loading' | 'error' } | { status: 'ready'; items: HistoryItem[] }
);
const EMPTY_HISTORY: HistoryItem[] = [];

async function readHistory(scope: string | null): Promise<HistoryItem[]> {
  const raw = scope === null ? await AppGo.GetGlobalCommandHistory() : await AppGo.GetCommandHistory(scope);
  const items = JSON.parse(raw);
  if (!Array.isArray(items) || items.some(item => !item || typeof item.command !== 'string'
    || (typeof item.id !== 'string' && !Number.isFinite(item.id)))) {
    throw new Error('无效的命令历史数据');
  }
  return items;
}

export function useTerminalHistory(deps: {
  showHistory: boolean;
  setShowHistory: React.Dispatch<React.SetStateAction<boolean>>;
  setHistoryPopupPos: React.Dispatch<React.SetStateAction<{ left: number; bottom: number } | null>>;
  historyServerId: string;
  serverId: string;
  showCommands: boolean;
  onQuickCommandsOpenChange?: (open: boolean) => void;
  quickCmdsRef?: React.RefObject<QuickCommandsHandle | null>;
  setCmdInput: React.Dispatch<React.SetStateAction<string>>;
  cmdInputRef: React.RefObject<HTMLTextAreaElement | null>;
  wrapperRef: React.RefObject<HTMLDivElement | null>;
  t: (key: I18nKey) => string;
}) {
  const {
    showHistory, setShowHistory, setHistoryPopupPos,
    historyServerId, serverId, showCommands,
    onQuickCommandsOpenChange, quickCmdsRef,
    setCmdInput, cmdInputRef, wrapperRef, t,
  } = deps;

  const [historyMode, setHistoryMode] = useState<'server' | 'global'>('server');
  const historyScope = historyMode === 'global' ? null : historyServerId;
  const [historyResult, setHistoryResult] = useState<HistoryResult | null>(null);
  const historyResultRef = useRef<HistoryResult | null>(null);
  const publishHistory = useCallback((result: HistoryResult) => {
    historyResultRef.current = result;
    setHistoryResult(result);
  }, []);
  const currentHistory = showHistory && historyResult?.scope === historyScope ? historyResult : null;
  const historyStatus = currentHistory?.status ?? 'loading';
  const historyList = currentHistory?.status === 'ready' ? currentHistory.items : EMPTY_HISTORY;
  const [historyUpdating, setHistoryUpdating] = useState(false);
  const historyUpdatingRef = useRef(false);
  const canEditHistory = historyScope !== '' && historyList.length > 0 && !historyUpdating;
  const [searchQuery, setSearchQuery] = useState('');
  const [historySelectedIndex, setHistorySelectedIndex] = useState(-1);
  const historyBtnRef = useRef<HTMLButtonElement | null>(null);
  const historySearchInputRef = useRef<HTMLInputElement | null>(null);
  const historyScrollRef = useRef<HTMLDivElement | null>(null);
  const historyPopupRef = useRef<HTMLDivElement | null>(null);

  // ── 点击历史弹窗外关闭（document 捕获阶段 mousedown） ──
  // 必须用 capture：命令按钮 / 底部快捷命令面板会 stopPropagation，
  // 冒泡阶段收不到，历史开着点「命令」或命令面板时就收不起来。
  useEffect(() => {
    if (!showHistory) return;
    const handler = (e: MouseEvent) => {
      const target = e.target;
      if (!(target instanceof Node)) return;
      if (historyPopupRef.current?.contains(target)) return;
      if (historyBtnRef.current?.contains(target)) return;
      // 全局对话框（lumeDialog，如清空确认）打开时，点确认/取消不应收起历史弹窗
      if ((target as Element).closest?.('[data-global-dialog-active="true"]')) return;
      setShowHistory(false);
      setHistoryPopupPos(null);
    };
    document.addEventListener('mousedown', handler, true);
    return () => document.removeEventListener('mousedown', handler, true);
  }, [showHistory]);

  // 切换在绘制前使旧结果失效，晚到的读取和确认都不能继续使用旧数据。
  useLayoutEffect(() => {
    if (!showHistory) return;
    const reloadHistory = async () => {
      const request: HistoryResult = { scope: historyScope, status: 'loading' };
      publishHistory(request);
      setHistorySelectedIndex(-1);
      try {
        const items = await readHistory(historyScope);
        if (historyResultRef.current === request) publishHistory({ scope: historyScope, status: 'ready', items });
      } catch (error) {
        if (historyResultRef.current !== request) return;
        warnDev('[Terminal] 加载历史失败:', error);
        publishHistory({ scope: historyScope, status: 'error' });
      }
    };
    const handler = (e: Event) => {
      const d = (e as CustomEvent<{ scope?: string; historyServerId?: string }>).detail;
      if ((d?.scope || 'server') !== (historyScope === null ? 'global' : 'server')) return;
      if (historyScope !== null && d?.historyServerId && d.historyServerId !== historyScope) return;
      void reloadHistory();
    };
    window.addEventListener('ssh-history-cleared', handler);
    window.addEventListener('ssh-history-changed', handler);
    void reloadHistory();
    return () => {
      historyResultRef.current = null;
      window.removeEventListener('ssh-history-cleared', handler);
      window.removeEventListener('ssh-history-changed', handler);
    };
  }, [showHistory, historyScope, publishHistory]);

  const filteredHistory = useMemo(() => {
    if (!searchQuery) return historyList;
    const q = searchQuery.toLowerCase();
    return historyList.filter(item => item.command.toLowerCase().includes(q));
  }, [historyList, searchQuery]);

  // 反转后用于显示：最早的在上边，最新的在底部
  const displayHistory = useMemo(() => [...filteredHistory].reverse(), [filteredHistory]);

  useLayoutEffect(() => {
    const el = historyScrollRef.current;
    if (el && displayHistory.length > 0) el.scrollTop = el.scrollHeight;
  }, [displayHistory]);

  useEffect(() => {
    if (!showHistory || historySelectedIndex < 0) return;
    const selectedRow = historyScrollRef.current?.querySelector(`[data-history-index="${historySelectedIndex}"]`);
    selectedRow?.scrollIntoView({ block: 'nearest' });
  }, [historySelectedIndex, showHistory, displayHistory]);

  const handleHistorySearchKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing) return;
    const count = displayHistory.length;
    if (event.key === 'Enter') {
      event.preventDefault();
      event.stopPropagation();
      const item = displayHistory[historySelectedIndex] ?? displayHistory[count - 1];
      if (item && !event.repeat) selectHistoryCmd(item.command);
    } else if (count && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
      event.preventDefault();
      const step = event.key === 'ArrowDown' ? 1 : -1;
      setHistorySelectedIndex(current => current < 0 ? count - 1 : (current + step + count) % count);
    }
  };

  const focusHistorySearch = useCallback(() => {
    const input = historySearchInputRef.current;
    input?.focus({ preventScroll: true });
    input?.select();
  }, []);

  useLayoutEffect(() => {
    if (showHistory) focusHistorySearch();
  }, [showHistory, focusHistorySearch]);

  const updateHistoryPopupPosition = useCallback(() => {
    const button = historyBtnRef.current?.getBoundingClientRect();
    const pane = wrapperRef.current?.getBoundingClientRect();
    if (!button || !pane) return;
    setHistoryPopupPos({
      left: Math.max(8, Math.min(button.right - pane.left - 480, pane.width - 488)),
      bottom: pane.bottom - button.top + 4,
    });
  }, [setHistoryPopupPos, wrapperRef]);

  useEffect(() => {
    const pane = wrapperRef.current;
    if (!showHistory || !pane) return;
    const observer = new ResizeObserver(updateHistoryPopupPosition);
    observer.observe(pane);
    return () => observer.disconnect();
  }, [showHistory, updateHistoryPopupPosition, wrapperRef]);

  const openHistoryAndFocusSearch = () => {
    if (showHistory) {
      focusHistorySearch();
      return;
    }
    updateHistoryPopupPosition();
    setShowHistory(true);
  };

  const closeHistory = () => {
    setShowHistory(false);
    setHistoryPopupPos(null);
    cmdInputRef.current?.focus({ preventScroll: true });
  };

  const toggleHistory = () => {
    if (showHistory) closeHistory();
    else openHistoryAndFocusSearch();
  };

  const toggleCommands = () => {
    const willShow = !showCommands;
    if (willShow) {
      if (showHistory) { setShowHistory(false); setHistoryPopupPos(null); }
      onQuickCommandsOpenChange?.(true);
      return;
    }
    // 关闭面板时检查是否有未保存的修改
    if (quickCmdsRef?.current?.isDirty?.()) {
      quickCmdsRef.current?.showCloseConfirm();
      return; // 让 onClose 回调来关闭
    }
    onQuickCommandsOpenChange?.(false);
  };

  const selectHistoryCmd = (cmd: string) => {
    setCmdInput(cmd);
    closeHistory();
  };

  const updateHistory = async (id?: HistoryItem['id']) => {
    if (!canEditHistory || historyResultRef.current !== currentHistory || historyUpdatingRef.current) return;
    historyUpdatingRef.current = true;
    setHistoryUpdating(true);
    const isClear = id === undefined;
    try {
      let next: HistoryItem[] = [];
      let shouldSave = true;
      if (isClear) {
        const result = await window.lumeDialog?.confirm(t(historyMode === 'global'
          ? '确定要清空全部服务器的历史命令吗？'
          : '确定要清空该服务器的历史命令吗？'));
        if (!(typeof result === 'object' ? result?.confirmed : result === true)) return;
      } else {
        // 列表打开后可能新增了指令，不能用旧快照覆盖整份历史。
        const items = await readHistory(historyScope);
        next = items.filter(item => item.id !== id);
        shouldSave = next.length !== items.length;
      }
      if (historyResultRef.current !== currentHistory) return;
      if (shouldSave) {
        if (historyScope === null) await AppGo.SaveGlobalCommandHistory(JSON.stringify(next));
        else await AppGo.SaveCommandHistory(historyScope, JSON.stringify(next));
      }
      window.dispatchEvent(new CustomEvent(isClear ? 'ssh-history-cleared' : 'ssh-history-changed', {
        detail: { sessionId: serverId, historyServerId, scope: historyMode }
      }));
    } catch (error) {
      warnDev('[Terminal] 修改历史失败:', error);
      void window.lumeDialog?.alert(t(isClear ? '清空历史失败' : '删除失败'));
    } finally {
      historyUpdatingRef.current = false;
      setHistoryUpdating(false);
    }
  };

  return {
    historyStatus,
    canEditHistory,
    historyMode,
    setHistoryMode,
    searchQuery,
    setSearchQuery: (query: string) => {
      setSearchQuery(query);
      setHistorySelectedIndex(-1);
    },
    historySelectedIndex,
    historyBtnRef,
    historySearchInputRef,
    historyScrollRef,
    historyPopupRef,
    displayHistory,
    handleHistorySearchKeyDown,
    toggleHistory,
    openHistoryAndFocusSearch,
    closeHistory,
    toggleCommands,
    selectHistoryCmd,
    clearHistory: () => updateHistory(),
    deleteHistoryItem: (id: HistoryItem['id']) => updateHistory(id),
  };
}
