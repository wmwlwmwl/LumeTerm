import { useCallback, useEffect, useRef, useState, type Dispatch, type RefObject, type SetStateAction } from 'react';
import * as AppGo from '../../bindings/lumeterm/internal/wailsapp/app';
import type * as config from '../../bindings/lumeterm/internal/config/models';
import useServerCatalog, { type ServerFormData } from './useServerCatalog.ts';
import type { ConnectingServer } from './useSessionConnections.ts';
import type { SessionLike, WorkspaceContentTab } from '../utils/sessionWorkspace.ts';

export interface UseAppServerOperationsOptions {
  servers: config.Connection[];
  serversRef: RefObject<config.Connection[]>;
  searchQuery: string;
  loadServers: () => Promise<void>;
  addToast: (message: string | Error, type?: string, duration?: number) => number;
  removeRecentConnection: (serverId: string) => void;
  removeRecentConnections: (serverIds: string[]) => void;
  setServers: Dispatch<SetStateAction<config.Connection[]>>;
  setServerEditor: Dispatch<SetStateAction<config.Connection | Record<string, unknown> | null>>;
  startSaveFlowAnimation: (server: config.Connection | null | undefined, data: ServerFormData) => void;
  connectServer: (server: config.Connection) => Promise<void>;
  t: (key: string, vars?: Record<string, unknown>) => string;
  markWorkspaceRestoreNavigationOverride: () => void;
  sessionsRef: RefObject<SessionLike[]>;
  setSessions: Dispatch<SetStateAction<SessionLike[]>>;
  setActiveSessionId: Dispatch<SetStateAction<string | null>>;
  setActiveTerminalId: Dispatch<SetStateAction<string | null>>;
  setContentTab: Dispatch<SetStateAction<WorkspaceContentTab>>;
  setConnectingServers: Dispatch<SetStateAction<ConnectingServer[]>>;
  postConnectSetup: (sessionId: string, serverId: string) => Promise<void>;
  handleConnectError: (sessionId: string, err: unknown) => void;
}

export default function useAppServerOperations({
  servers,
  serversRef,
  searchQuery,
  loadServers,
  addToast,
  removeRecentConnection,
  removeRecentConnections,
  setServers,
  setServerEditor,
  startSaveFlowAnimation,
  connectServer,
  t,
  markWorkspaceRestoreNavigationOverride,
  sessionsRef,
  setSessions,
  setActiveSessionId,
  setActiveTerminalId,
  setContentTab,
  setConnectingServers,
  postConnectSetup,
  handleConnectError,
}: UseAppServerOperationsOptions) {
  const [batchSelectionMode, setBatchSelectionMode] = useState(false);
  const [selectedServerIds, setSelectedServerIds] = useState<string[]>([]);

  const {
    saveServerConfig,
    handleSaveServer,
    handleDeleteServer,
    handleBatchDelete,
    handleGroupDelete,
    handleRenameGroup,
    handleBatchConnect,
    handleBatchMoveGroup,
    toggleBatchSelection,
    filteredServers,
    allGroups,
    handleMoveGroup,
    handleReorderServer,
    handleReorderGroup,
    handleMoveServerToGroup,
  } = useServerCatalog({
    servers,
    serversRef,
    searchQuery,
    selectedServerIds,
    loadServers,
    addToast,
    removeRecentConnection,
    removeRecentConnections: removeRecentConnections as unknown as (serverIds: unknown) => void,
    setServers,
    setServerEditor: setServerEditor as React.Dispatch<React.SetStateAction<{ id?: string } | null>>,
    setSelectedServerIds,
    setBatchSelectionMode,
    startSaveFlowAnimation,
    connectServer,
    t,
  });

  // 一次性迁移：把旧 localStorage 分组顺序写回 connections.json，之后顺序完全由文件决定。
  const groupOrderMigrationRef = useRef(false);
  useEffect(() => {
    if (groupOrderMigrationRef.current || servers.length === 0) return;
    let raw: string | null = null;
    try {
      raw = localStorage.getItem('serverGroupOrder');
    } catch {
      return;
    }
    if (!raw) return;
    groupOrderMigrationRef.current = true;

    let legacyOrder: string[] = [];
    try {
      const parsed: unknown = JSON.parse(raw);
      if (Array.isArray(parsed)) {
        legacyOrder = parsed.filter((item): item is string => typeof item === 'string');
      }
    } catch {
      try { localStorage.removeItem('serverGroupOrder'); } catch { /* ignore */ }
      return;
    }

    const groups = new Map<string, string[]>();
    for (const server of servers) {
      const group = server.group || '';
      if (!groups.has(group)) groups.set(group, []);
      groups.get(group)!.push(server.id);
    }
    // 旧版重命名可能留下重复组名，按首次出现去重后再展开
    const uniqueLegacyOrder = [...new Set(legacyOrder)];
    const ordered = uniqueLegacyOrder.filter((group) => group !== '' && groups.has(group));
    const unordered = [...groups.keys()]
      .filter((group) => group !== '' && !uniqueLegacyOrder.includes(group))
      .sort((a, b) => a.localeCompare(b));
    const orderedIDs: string[] = [];
    for (const group of [...ordered, ...unordered]) {
      orderedIDs.push(...(groups.get(group) || []));
    }
    if (groups.has('')) orderedIDs.push(...(groups.get('') || []));

    // 先拉取判断云端是否已有更新的顺序：云端更新则放弃旧偏好；
    // 云端不更新则应用偏好并推上去；无法判定时仅本机生效，保留偏好下次启动重试
    AppGo.MigrateLegacyGroupOrder(orderedIDs)
      .then((status) => {
        if (status !== 'pending') {
          try { localStorage.removeItem('serverGroupOrder'); } catch { /* ignore */ }
        }
        loadServers();
      })
      .catch(() => {
        // 写回失败时保留 localStorage，下次启动重试
        groupOrderMigrationRef.current = false;
      });
  }, [servers, loadServers]);

  const handleSaveAndConnectServer = useCallback(async (data: ServerFormData, shouldClearAfterAdd = true) => {
    markWorkspaceRestoreNavigationOverride();
    try {
      const savedServer = await saveServerConfig(data);
      if (!savedServer) return null;

      addToast(t('服务器添加成功'), 'success');
      if (shouldClearAfterAdd) setServerEditor(null);

      const sessionId = `session_${Date.now()}`;
      const newSession: SessionLike = {
        id: sessionId,
        serverId: savedServer.id,
        serverName: savedServer.name || savedServer.host,
        host: savedServer.host,
        status: 'connecting',
        terminals: [{ id: sessionId, label: `${t('终端')}1` }],
        wsRebuildKey: 0,
      };

      const nextSessions = [...sessionsRef.current, newSession];
      sessionsRef.current = nextSessions;
      setSessions(nextSessions);
      setActiveSessionId(sessionId);
      setActiveTerminalId(sessionId);
      setContentTab('terminal');
      setConnectingServers((prev) => [...prev, { server: savedServer, sessionId, startTime: Date.now() }]);

      (async () => {
        try {
          await AppGo.ConnectSSH(sessionId, savedServer.id);
          setSessions((prev) =>
            prev.map((s) => (s.id === sessionId ? { ...s, status: 'connected' } : s))
          );
          setConnectingServers((prev) => prev.filter((s) => s.sessionId !== sessionId));
          await postConnectSetup(sessionId, savedServer.id);
        } catch (err) {
          handleConnectError(sessionId, err);
        }
      })();
      return savedServer;
    } catch (err) {
      addToast(err instanceof Error ? err : String(err), 'error');
      return null;
    }
  }, [saveServerConfig, addToast, handleConnectError, markWorkspaceRestoreNavigationOverride, postConnectSetup, sessionsRef, setActiveSessionId, setActiveTerminalId, setConnectingServers, setContentTab, setServerEditor, setSessions, t]);

  return {
    batchSelectionMode,
    setBatchSelectionMode,
    selectedServerIds,
    setSelectedServerIds,
    filteredServers,
    allGroups,
    handleSaveServer,
    handleSaveAndConnectServer,
    handleDeleteServer,
    handleGroupDelete,
    handleRenameGroup,
    handleBatchDelete,
    handleBatchConnect,
    handleBatchMoveGroup,
    handleMoveGroup,
    handleReorderServer,
    handleReorderGroup,
    handleMoveServerToGroup,
    toggleBatchSelection,
  };
}
