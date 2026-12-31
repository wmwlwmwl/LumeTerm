import { useCallback, useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from 'react';
import { Globe, RefreshCw } from 'lucide-react';
import * as AppGo from '../../bindings/lumeterm/internal/wailsapp/app';
import { useTranslation } from '../i18n.ts';
import { cn } from '../utils/cn.ts';
import { Button } from './ui';
import { NetworkOverviewCards } from './network/NetworkOverviewCards.tsx';
import { NetworkConnectionTable } from './network/NetworkConnectionTable.tsx';
import { NetworkDetailDrawer } from './network/NetworkDetailDrawer.tsx';
import {
  connectionSortFns,
  defaultConnectionColWidths,
  getConnectionKey,
  HISTORY_SIZE,
  type NetworkConnection,
  type NetworkState,
} from './network/networkTypes.ts';

export interface NetworkPageProps {
  sessionId: string;
  active: boolean;
}

function readProbeInterval(): number {
  const parsed = parseInt(localStorage.getItem('probeInterval') || '3', 10);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 3;
}

export default function NetworkPage({ sessionId, active }: NetworkPageProps) {
  const { t } = useTranslation();
  const [network, setNetwork] = useState<NetworkState | null>(null);
  const [history, setHistory] = useState<{ up: number[]; down: number[] }>({
    up: Array(HISTORY_SIZE).fill(0),
    down: Array(HISTORY_SIZE).fill(0),
  });
  const [initialLoading, setInitialLoading] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [lastUpdated, setLastUpdated] = useState<number | null>(null);
  const [probeInterval, setProbeInterval] = useState(readProbeInterval);
  const [showAllListeners, setShowAllListeners] = useState(() => localStorage.getItem('networkShowAllListeners') === 'true');
  const [connectionSearchQuery, setConnectionSearchQuery] = useState('');
  const [detailConnections, setDetailConnections] = useState<Array<{ key: string; item: NetworkConnection }>>([]);
  const [activeDetailKey, setActiveDetailKey] = useState<string | null>(null);
  const [connectionSortKey, setConnectionSortKey] = useState('download');
  const [connectionSortAsc, setConnectionSortAsc] = useState(false);
  const [connectionColWidths, setConnectionColWidths] = useState<Record<string, number>>(() => {
    const saved = localStorage.getItem('networkConnectionColWidths');
    if (saved) {
      try {
        return { ...defaultConnectionColWidths, ...JSON.parse(saved) };
      } catch {}
    }
    return defaultConnectionColWidths;
  });
  const [detailHeight, setDetailHeight] = useState(() => parseFloat(localStorage.getItem('networkDetailHeight') || '220'));
  const timerRef = useRef<number | null>(null);
  const colDragging = useRef(false);
  const mountedRef = useRef(true);
  const requestSeqRef = useRef(0);
  const inFlightRef = useRef<{ sessionId: string; promise: Promise<void> } | null>(null);
  const hasDataRef = useRef(false);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  useEffect(() => {
    requestSeqRef.current += 1;
    inFlightRef.current = null;
    hasDataRef.current = false;
    setNetwork(null);
    setHistory({ up: Array(HISTORY_SIZE).fill(0), down: Array(HISTORY_SIZE).fill(0) });
    setError(null);
    setLastUpdated(null);
    setInitialLoading(false);
    setRefreshing(false);
    setDetailConnections([]);
    setActiveDetailKey(null);
    setConnectionSearchQuery('');
    setProbeInterval(readProbeInterval());
  }, [sessionId]);

  const load = useCallback(async (manual: boolean) => {
    if (!sessionId) return;
    const existing = inFlightRef.current;
    if (existing && existing.sessionId === sessionId) {
      if (manual) {
        const seqAtStart = requestSeqRef.current;
        setRefreshing(true);
        await existing.promise;
        if (mountedRef.current && seqAtStart === requestSeqRef.current) setRefreshing(false);
      } else {
        await existing.promise;
      }
      return;
    }
    const seq = ++requestSeqRef.current;
    if (manual) setRefreshing(true);
    else if (!hasDataRef.current) setInitialLoading(true);
    const promise = (async () => {
      try {
        const data = await AppGo.NetworkInfo(sessionId);
        if (!mountedRef.current || seq !== requestSeqRef.current) return;
        const next = data?.network || {};
        hasDataRef.current = true;
        setNetwork(next);
        setLastUpdated(Date.now());
        setError(null);
        setHistory((prev) => ({
          up: [...prev.up, next.uploadSpeed || 0].slice(-HISTORY_SIZE),
          down: [...prev.down, next.downloadSpeed || 0].slice(-HISTORY_SIZE),
        }));
      } catch (e) {
        if (!mountedRef.current || seq !== requestSeqRef.current) return;
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        if (mountedRef.current && seq === requestSeqRef.current) {
          setInitialLoading(false);
          setRefreshing(false);
        }
      }
    })();
    inFlightRef.current = { sessionId, promise };
    try {
      await promise;
    } finally {
      if (inFlightRef.current?.promise === promise) inFlightRef.current = null;
    }
  }, [sessionId]);

  useEffect(() => {
    if (!active) return;
    let stopped = false;
    const scheduleNext = () => {
      if (timerRef.current) clearTimeout(timerRef.current);
      const interval = readProbeInterval();
      timerRef.current = window.setTimeout(async () => {
        await load(false);
        if (!stopped) scheduleNext();
      }, interval * 1000);
    };
    const run = async () => {
      await load(false);
      if (!stopped) scheduleNext();
    };
    void run();
    const onIntervalChange = () => {
      setProbeInterval(readProbeInterval());
      scheduleNext();
    };
    window.addEventListener('probeIntervalChanged', onIntervalChange);
    return () => {
      stopped = true;
      if (timerRef.current) clearTimeout(timerRef.current);
      window.removeEventListener('probeIntervalChanged', onIntervalChange);
    };
  }, [active, load]);

  const interfaces = useMemo(() => (Array.isArray(network?.interfaces) ? network.interfaces : []), [network]);
  const connections = useMemo(() => (Array.isArray(network?.connections) ? network.connections : []), [network]);
  const filteredConnections = showAllListeners
    ? connections
    : connections.filter((item) => (item.connCount || 0) > 0 || (item.upload || 0) > 0 || (item.download || 0) > 0);
  const connectionSearchTokens = useMemo(() => (
    connectionSearchQuery.trim().toLowerCase().split(/\s+/).filter(Boolean)
  ), [connectionSearchQuery]);

  const searchedConnections = useMemo(() => {
    if (connectionSearchTokens.length === 0) {
      return filteredConnections;
    }
    return filteredConnections.filter((item) => {
      const peers = Array.isArray(item.peers) ? item.peers : [];
      const searchableText = [
        item.pid,
        item.name,
        item.proto,
        item.listenIP,
        item.port,
        item.ipCount,
        item.connCount,
        ...peers.flatMap((peer) => [peer.ip, peer.port, peer.proto, peer.location]),
      ].filter((value) => value != null).join(' ').toLowerCase();
      return connectionSearchTokens.every((token) => searchableText.includes(token));
    });
  }, [connectionSearchTokens, filteredConnections]);

  const visibleConnections = useMemo(() => (
    [...searchedConnections].sort((a, b) => {
      const fn = connectionSortFns[connectionSortKey] || connectionSortFns.download;
      return connectionSortAsc ? fn(a, b) : fn(b, a);
    })
  ), [connectionSortAsc, connectionSortKey, searchedConnections]);

  useEffect(() => {
    if (detailConnections.length === 0) return;
    setDetailConnections((prev) => {
      let changed = false;
      const next = prev.map((detail) => {
        const fresh = connections.find((item) => getConnectionKey(item) === detail.key);
        if (fresh && fresh !== detail.item) {
          changed = true;
          return { ...detail, item: fresh };
        }
        return detail;
      });
      return changed ? next : prev;
    });
  }, [connections]);

  const hiddenConnectionCount = connections.length - filteredConnections.length;
  const connectionTableColumns = ['pid', 'name', 'proto', 'listenIP', 'port', 'ipCount', 'connCount', 'upload', 'download']
    .map((key) => `minmax(${connectionColWidths[key]}px, ${connectionColWidths[key]}fr)`)
    .join(' ');
  const connectionTableMinWidth = Math.max(900, Object.values(connectionColWidths).reduce((sum, width) => sum + width, 0));

  const handleShowAllListenersChange = (checked: boolean) => {
    setShowAllListeners(checked);
    localStorage.setItem('networkShowAllListeners', checked ? 'true' : 'false');
  };

  const handleConnectionSort = (key: string) => {
    if (colDragging.current) {
      colDragging.current = false;
      return;
    }
    if (key === connectionSortKey) {
      setConnectionSortAsc((v) => !v);
    } else {
      setConnectionSortKey(key);
      setConnectionSortAsc(false);
    }
  };

  const startDetailDrag = useCallback((event: ReactMouseEvent) => {
    event.preventDefault();
    const startY = event.clientY;
    const startH = detailHeight;
    const onMove = (ev: MouseEvent) => {
      const next = Math.max(120, Math.min(600, startH - (ev.clientY - startY)));
      setDetailHeight(next);
      localStorage.setItem('networkDetailHeight', String(next));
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

  const startConnectionColResize = useCallback((colKey: string, event: ReactMouseEvent) => {
    event.preventDefault();
    event.stopPropagation();
    const startX = event.clientX;
    const startW = connectionColWidths[colKey];
    colDragging.current = false;
    const onMove = (ev: MouseEvent) => {
      colDragging.current = true;
      const next = { ...connectionColWidths, [colKey]: Math.max(50, Math.min(420, startW + (ev.clientX - startX))) };
      setConnectionColWidths(next);
      localStorage.setItem('networkConnectionColWidths', JSON.stringify(next));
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
  }, [connectionColWidths]);

  const openConnectionDetail = (item: NetworkConnection, key: string) => {
    if (!Array.isArray(item.peers) || item.peers.length === 0) return;
    setDetailConnections((prev) => {
      if (prev.some((detail) => detail.key === key)) return prev;
      return [...prev, { key, item }];
    });
    setActiveDetailKey(key);
  };

  const closeConnectionDetail = (key: string) => {
    setDetailConnections((prev) => {
      const index = prev.findIndex((detail) => detail.key === key);
      const next = prev.filter((detail) => detail.key !== key);
      if (activeDetailKey === key) {
        setActiveDetailKey(next.length ? next[Math.min(index, next.length - 1)].key : null);
      }
      return next;
    });
  };

  const closeAllDetails = () => {
    setDetailConnections([]);
    setActiveDetailKey(null);
  };

  const busy = refreshing || initialLoading;

  return (
    <div className="h-full w-full flex-1 min-w-0 flex flex-col bg-canvas overflow-hidden">
      <div className="h-11 flex items-center gap-2.5 px-3.5 border-b border-line bg-raised shrink-0">
        <Globe size={16} className="text-tertiary" />
        <div className="text-md font-bold text-primary flex-1">{t('网络监控')}</div>
        {lastUpdated ? (
          <span className="text-xs text-tertiary whitespace-nowrap font-mono">
            {t('最后更新')} {new Date(lastUpdated).toLocaleTimeString()}
          </span>
        ) : null}
        <Button variant="ghost" size="sm" onClick={() => void load(true)} disabled={refreshing}>
          <RefreshCw size={14} className={cn(busy && 'animate-spin')} /> {t('刷新')}
        </Button>
      </div>

      <div className="flex-1 min-w-0 overflow-auto p-3.5">
        {error && network ? (
          <div className="mb-3 flex items-center gap-2 px-3 py-2 rounded-[var(--radius-md)] border border-[rgba(var(--danger-rgb),0.28)] bg-[rgba(var(--danger-rgb),0.08)] text-danger text-sm">
            <span className="flex-1 min-w-0 truncate" title={error}>{t('加载失败')}: {error}</span>
            <Button variant="ghost" size="sm" onClick={() => void load(true)} disabled={refreshing}>{t('重试')}</Button>
          </div>
        ) : null}
        {error && !network ? (
          <div className="flex flex-col items-center gap-2 py-10 text-danger text-base">
            <div className="break-all text-center">{t('加载失败')}: {error}</div>
            <Button variant="ghost" size="sm" onClick={() => void load(true)} disabled={refreshing}>{t('重试')}</Button>
          </div>
        ) : (
          <div className="w-full min-w-0 flex flex-col gap-3">
            <NetworkOverviewCards
              network={network}
              history={history}
              interfaces={interfaces}
              loading={initialLoading}
              intervalSeconds={probeInterval}
              updatedAt={lastUpdated}
            />

            <NetworkConnectionTable
              connections={connections}
              visibleConnections={visibleConnections}
              connectionSearchQuery={connectionSearchQuery}
              setConnectionSearchQuery={setConnectionSearchQuery}
              showAllListeners={showAllListeners}
              onShowAllListenersChange={handleShowAllListenersChange}
              hiddenConnectionCount={hiddenConnectionCount}
              connectionTableColumns={connectionTableColumns}
              connectionTableMinWidth={connectionTableMinWidth}
              connectionSortKey={connectionSortKey}
              connectionSortAsc={connectionSortAsc}
              onConnectionSort={handleConnectionSort}
              onStartConnectionColResize={startConnectionColResize}
              activeDetailKey={activeDetailKey}
              onOpenConnectionDetail={openConnectionDetail}
              loading={initialLoading}
              getConnectionKey={getConnectionKey}
            />
          </div>
        )}
      </div>

      <NetworkDetailDrawer
        detailConnections={detailConnections}
        activeDetailKey={activeDetailKey}
        setActiveDetailKey={setActiveDetailKey}
        onCloseConnectionDetail={closeConnectionDetail}
        onCloseAllDetails={closeAllDetails}
        detailHeight={detailHeight}
        onStartDetailDrag={startDetailDrag}
      />
    </div>
  );
}
