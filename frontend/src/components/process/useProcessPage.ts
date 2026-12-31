import { useCallback, useEffect, useMemo, useReducer, useRef, useState, type MouseEvent as ReactMouseEvent } from 'react';
import * as AppGo from '../../../bindings/lumeterm/internal/wailsapp/app';
import { useTranslation } from '../../i18n.ts';
import {
  OVERSCAN,
  ROW_H,
  canConsumeProcessFocus,
  consumeProcessFocus,
  detailReducer,
  runKillBatch,
  sortFns,
  subscribeProcessFocus,
  type ProcessContextMenu,
  type ProcessInfo,
} from './processTypes.ts';

export interface UseProcessPageOptions {
  sessionId: string;
  addToast: (message: string | Error, type?: string, duration?: number, actions?: unknown[]) => number;
  active: boolean;
}

export function useProcessPage({ sessionId, addToast, active }: UseProcessPageOptions) {
  const { t } = useTranslation();
  const [processes, setProcesses] = useState<ProcessInfo[] | null>(null);
  const [searchQuery, setSearchQuery] = useState('');
  const [sortKey, setSortKey] = useState('cpu');
  const [sortAsc, setSortAsc] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [selectedPids, setSelectedPids] = useState<Set<string>>(new Set());
  const [killing, setKilling] = useState(false);
  const [contextMenu, setContextMenu] = useState<ProcessContextMenu | null>(null);
  const [detailState, detailDispatch] = useReducer(detailReducer, { processes: [], activePid: null });

  const activeProcess = detailState.processes.find((p) => p.pid === detailState.activePid) || null;
  const [detailHeight, setDetailHeight] = useState(() => {
    const saved = localStorage.getItem('processDetailHeight');
    return saved ? parseFloat(saved) : 200;
  });
  const [envVars, setEnvVars] = useState<string[] | null>(null);
  const [envKey, setEnvKey] = useState<string | null>(null);
  const [envLoading, setEnvLoading] = useState(false);
  const [showEnv, setShowEnv] = useState(false);
  const [colWidths, setColWidths] = useState<Record<string, number>>(() => {
    const saved = localStorage.getItem('processColWidths');
    if (saved) {
      try {
        return JSON.parse(saved);
      } catch {}
    }
    return { pid: 70, cpu: 70, mem: 70, user: 100, name: 200 };
  });

  const mountedRef = useRef(true);
  const inFlightRef = useRef(false);
  const pendingReloadRef = useRef<{ silent: boolean } | null>(null);
  const focusMinSeqRef = useRef<number | null>(null);
  const loadRef = useRef<(opts?: { silent?: boolean }) => Promise<void>>(() => Promise.resolve());
  const requestSeqRef = useRef(0);
  const timerRef = useRef<number | null>(null);
  const colDragging = useRef(false);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const processesRef = useRef<ProcessInfo[] | null>(null);
  const tableColumns = `32px ${colWidths.pid}px ${colWidths.cpu}px ${colWidths.mem}px ${colWidths.user}px minmax(${colWidths.name}px, 1fr) minmax(180px, 28%)`;
  const [visibleRange, setVisibleRange] = useState({ start: 0, end: 50 });

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  useEffect(() => {
    processesRef.current = processes;
  }, [processes]);

  const openFocusProcess = useCallback((fresh: ProcessInfo[], seq: number) => {
    // 点击前已发出的旧请求不能消费焦点；点击后发起的请求即使有静默轮询排队也应消费
    if (!canConsumeProcessFocus(seq, focusMinSeqRef.current)) return;
    const focusPid = consumeProcessFocus(sessionId);
    if (!focusPid) {
      focusMinSeqRef.current = null;
      return;
    }
    focusMinSeqRef.current = null;
    const target = fresh.find((p) => p.pid === focusPid);
    if (target) detailDispatch({ type: 'open', process: target });
  }, [sessionId]);

  const load = useCallback(async (opts?: { silent?: boolean }) => {
    if (!sessionId) return;
    if (inFlightRef.current) {
      // 合并并发刷新：保留非静默优先级，当前请求结束后补发一次
      if (!pendingReloadRef.current) pendingReloadRef.current = { silent: !!opts?.silent };
      else if (!opts?.silent) pendingReloadRef.current.silent = false;
      return;
    }
    inFlightRef.current = true;
    const seq = ++requestSeqRef.current;
    if (!opts?.silent) setLoading(true);
    setError(null);
    try {
      const list = await AppGo.GetFullProcessList(sessionId);
      if (mountedRef.current && requestSeqRef.current === seq) {
        const fresh = (list || []) as ProcessInfo[];
        setProcesses(fresh);
        detailDispatch({ type: 'sync', processes: fresh });
        openFocusProcess(fresh, seq);
      }
    } catch (e) {
      if (mountedRef.current && requestSeqRef.current === seq) {
        setError(e instanceof Error ? e.message : String(e));
        setProcesses([]);
      }
    } finally {
      if (requestSeqRef.current === seq) inFlightRef.current = false;
      if (mountedRef.current && !opts?.silent) setLoading(false);
      const pending = pendingReloadRef.current;
      if (pending && mountedRef.current && requestSeqRef.current === seq) {
        pendingReloadRef.current = null;
        void loadRef.current(pending);
      }
    }
  }, [sessionId, openFocusProcess]);

  useEffect(() => {
    loadRef.current = load;
  }, [load]);

  useEffect(() => {
    if (!active) return;
    let stopped = false;
    inFlightRef.current = false;
    pendingReloadRef.current = null;
    focusMinSeqRef.current = null;

    const clearTimer = () => {
      if (timerRef.current) {
        clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };

    const scheduleNext = () => {
      clearTimer();
      if (stopped || document.hidden) return;
      const interval = parseInt(localStorage.getItem('probeInterval') || '3', 10);
      timerRef.current = setTimeout(async () => {
        if (!stopped && !document.hidden) await load({ silent: true });
        if (!stopped) scheduleNext();
      }, Math.max(interval, 1) * 1000);
    };

    const run = async () => {
      if (document.hidden) return;
      await load();
      if (!stopped) scheduleNext();
    };

    const onIntervalChange = () => scheduleNext();
    const onVisibility = () => {
      clearTimer();
      if (document.hidden) return;
      void load().then(() => {
        if (!stopped) scheduleNext();
      });
    };

    run();
    window.addEventListener('probeIntervalChanged', onIntervalChange);
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      stopped = true;
      pendingReloadRef.current = null;
      focusMinSeqRef.current = null;
      clearTimer();
      window.removeEventListener('probeIntervalChanged', onIntervalChange);
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [load, active]);

  useEffect(() => {
    if (!active) return;
    return subscribeProcessFocus((targetSession, pid) => {
      if (targetSession !== sessionId) return;
      const target = processesRef.current?.find((p) => p.pid === pid);
      if (target) {
        consumeProcessFocus(sessionId);
        detailDispatch({ type: 'open', process: target });
      } else {
        focusMinSeqRef.current = requestSeqRef.current + 1;
        void load();
      }
    });
  }, [active, sessionId, load]);

  const activePid = activeProcess?.pid ?? null;
  const activeExited = !!activeProcess?.exited;
  const activeEnvKey = activePid ? `${activePid}|${activeProcess?.start ?? ''}` : null;
  useEffect(() => {
    if (!activePid || !activeEnvKey) {
      setEnvVars(null);
      setEnvKey(null);
      setShowEnv(false);
      setEnvLoading(false);
      return;
    }
    if (activeExited) {
      setEnvLoading(false);
      return;
    }
    let cancelled = false;
    setEnvLoading(true);
    setEnvVars(null);
    setEnvKey(activeEnvKey);
    setShowEnv(false);
    AppGo.GetProcessEnv(sessionId, activePid)
      .then((vars) => {
        if (!cancelled && mountedRef.current) {
          setEnvVars(vars || []);
          setEnvLoading(false);
        }
      })
      .catch(() => {
        if (!cancelled && mountedRef.current) {
          setEnvVars([]);
          setEnvLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [activePid, activeEnvKey, activeExited, sessionId]);

  const sorted = useMemo(() => {
    if (!processes) return [];
    const fn = sortFns[sortKey] || sortFns.cpu;
    return [...processes].sort((a, b) => (sortAsc ? fn(a, b) : fn(b, a)));
  }, [processes, sortKey, sortAsc]);

  const filtered = useMemo(() => {
    if (!searchQuery) return sorted;
    const q = searchQuery.toLowerCase();
    return sorted.filter((p) => (
      String(p.pid).includes(searchQuery)
      || (p.name || '').toLowerCase().includes(q)
      || (p.user || '').toLowerCase().includes(q)
      || (p.cmd || '').toLowerCase().includes(q)
    ));
  }, [sorted, searchQuery]);

  const handleSort = (key: string) => {
    if (colDragging.current) {
      colDragging.current = false;
      return;
    }
    if (key === sortKey) setSortAsc((v) => !v);
    else {
      setSortKey(key);
      setSortAsc(false);
    }
  };

  const toggleSelect = (pid: string) => {
    setSelectedPids((prev) => {
      const next = new Set(prev);
      if (next.has(pid)) next.delete(pid);
      else next.add(pid);
      return next;
    });
  };

  const selectAll = () => {
    if (selectedPids.size === filtered.length) {
      setSelectedPids(new Set());
    } else {
      setSelectedPids(new Set(filtered.map((p) => p.pid)));
    }
  };

  const confirmKill = async (count: number) => {
    if (localStorage.getItem('skipProcessKillConfirm') === 'true') return true;
    const result = await window.lumeDialog?.confirm(
      t('确定要终止选中的 ') + count + t(' 个进程吗？'),
      t('操作确认'),
      t('不再询问'),
    );
    if (!result || typeof result !== 'object' || !result.confirmed) return false;
    if (result.checked) localStorage.setItem('skipProcessKillConfirm', 'true');
    return true;
  };

  const killSelected = async () => {
    if (selectedPids.size === 0) return;
    if (!(await confirmKill(selectedPids.size))) return;

    setKilling(true);
    const { succeeded, failed } = await runKillBatch(
      Array.from(selectedPids),
      (pid) => AppGo.KillProcess(sessionId, pid),
    );
    setKilling(false);
    if (succeeded.length > 0) {
      addToast?.(t('已终止 ') + succeeded.length + t(' 个进程'), 'success');
      void load({ silent: true });
    }
    if (failed.length > 0) {
      addToast?.(t('无法终止进程，请检查权限'), 'error');
    }
    setSelectedPids(failed.length > 0 ? new Set(failed) : new Set());
  };

  const killOne = async (p: ProcessInfo | undefined) => {
    if (!p) return;
    if (!(await confirmKill(1))) return;
    setKilling(true);
    try {
      await AppGo.KillProcess(sessionId, p.pid);
      addToast?.(t('已终止 ') + 1 + t(' 个进程'), 'success');
      setSelectedPids((prev) => {
        if (!prev.has(p.pid)) return prev;
        const next = new Set(prev);
        next.delete(p.pid);
        return next;
      });
      void load({ silent: true });
    } catch (_) {
      addToast?.(t('无法终止进程，请检查权限'), 'error');
    } finally {
      setKilling(false);
    }
  };

  const copyText = (text: string | undefined, okMsg: string) => {
    const value = String(text || '');
    if (!value) {
      addToast?.(t('复制失败'), 'error');
      return;
    }
    navigator.clipboard?.writeText(value).then(() => {
      addToast?.(okMsg || `${t('已复制')}: ${value}`, 'success');
    }).catch(() => {
      addToast?.(t('复制失败'), 'error');
    });
  };

  const copyEnv = async (p: ProcessInfo) => {
    if (!p) return;
    try {
      const vars = await AppGo.GetProcessEnv(sessionId, p.pid);
      if (!vars?.length) {
        addToast?.(t('无环境变量'), 'error');
        return;
      }
      await navigator.clipboard.writeText(vars.join('\n'));
      addToast?.(`${t('已复制')}: ${t('环境变量')} (${vars.length})`, 'success');
    } catch (_) {
      addToast?.(t('复制失败'), 'error');
    }
  };

  const handleRowClick = (p: ProcessInfo) => {
    detailDispatch({ type: 'toggle', process: p });
    setSelectedPids(new Set());
  };

  const handleRowContextMenu = (e: ReactMouseEvent, p: ProcessInfo) => {
    e.preventDefault();
    e.stopPropagation();
    setContextMenu({ x: e.clientX, y: e.clientY, process: p });
  };

  const startDetailDrag = useCallback((e: ReactMouseEvent) => {
    e.preventDefault();
    const startY = e.clientY;
    const startH = detailHeight;
    const onMove = (ev: MouseEvent) => {
      const dh = Math.max(100, Math.min(600, startH - (ev.clientY - startY)));
      setDetailHeight(dh);
      localStorage.setItem('processDetailHeight', String(dh));
    };
    const onUp = () => {
      document.removeEventListener('mousemove', onMove);
      document.removeEventListener('mouseup', onUp);
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
    };
    document.body.style.cursor = 'row-resize';
    document.body.style.userSelect = 'none';
    document.addEventListener('mousemove', onMove);
    document.addEventListener('mouseup', onUp);
  }, [detailHeight]);

  const startColResize = useCallback((colKey: string, e: ReactMouseEvent) => {
    e.preventDefault();
    const startX = e.clientX;
    const startW = colWidths[colKey];
    colDragging.current = false;
    const onMove = (ev: MouseEvent) => {
      colDragging.current = true;
      const w = Math.max(40, Math.min(500, startW + (ev.clientX - startX)));
      const next = { ...colWidths, [colKey]: w };
      setColWidths(next);
      localStorage.setItem('processColWidths', JSON.stringify(next));
    };
    const onUp = () => {
      document.removeEventListener('mousemove', onMove);
      document.removeEventListener('mouseup', onUp);
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
    };
    document.body.style.cursor = 'col-resize';
    document.body.style.userSelect = 'none';
    document.addEventListener('mousemove', onMove);
    document.addEventListener('mouseup', onUp);
  }, [colWidths]);

  const handleScroll = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    const start = Math.max(0, Math.floor(el.scrollTop / ROW_H) - OVERSCAN);
    const end = Math.min(filtered.length, start + Math.ceil(el.clientHeight / ROW_H) + OVERSCAN * 2);
    setVisibleRange((prev) => (prev.start === start && prev.end === end ? prev : { start, end }));
  }, [filtered.length]);

  useEffect(() => {
    setVisibleRange({ start: 0, end: 50 });
    if (scrollRef.current) scrollRef.current.scrollTop = 0;
  }, [sortKey, sortAsc, searchQuery]);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const maxTop = Math.max(0, el.scrollHeight - el.clientHeight);
    if (el.scrollTop > maxTop) el.scrollTop = maxTop;
    handleScroll();
  }, [filtered.length, handleScroll]);

  return {
    processes,
    filtered,
    loading,
    error,
    searchQuery,
    setSearchQuery,
    sortKey,
    sortAsc,
    selectedPids,
    killing,
    contextMenu,
    setContextMenu,
    detailState,
    detailDispatch,
    activeProcess,
    detailHeight,
    envVars: envKey === activeEnvKey ? envVars : null,
    envLoading: envKey === activeEnvKey ? envLoading : false,
    showEnv,
    setShowEnv,
    tableColumns,
    visibleRange,
    scrollRef,
    load,
    handleSort,
    toggleSelect,
    selectAll,
    killSelected,
    killOne,
    copyText,
    copyEnv,
    handleRowClick,
    handleRowContextMenu,
    startDetailDrag,
    startColResize,
    handleScroll,
  };
}
