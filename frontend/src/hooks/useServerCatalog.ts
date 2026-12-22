import { useCallback, useMemo } from 'react';
import * as AppGo from '../../wailsjs/go/wailsapp/App.js';
import type { config } from '../../wailsjs/go/models.ts';

/** 用户手动排序后旧分组顺序偏好即失效，清掉待重试的迁移键。 */
function clearLegacyGroupOrderKey() {
  try {
    localStorage.removeItem('serverGroupOrder');
  } catch {
    /* ignore */
  }
}

/** 服务器表单数据（编辑器中输入，可能缺失部分字段） */
export interface ServerFormData {
  id?: string;
  name?: string;
  host: string;
  port?: string | number;
  username: string;
  group?: string;
  [key: string]: unknown;
}

export interface UseServerCatalogOptions {
  servers: config.Connection[];
  serversRef: React.RefObject<config.Connection[]>;
  searchQuery: string;
  selectedServerIds: string[];
  loadServers: () => Promise<void> | void;
  addToast: (message: string | Error, type?: string, duration?: number, actions?: unknown[]) => number;
  removeRecentConnection: (serverId: string) => void;
  removeRecentConnections: (serverIds: unknown) => void;
  setServers: React.Dispatch<React.SetStateAction<config.Connection[]>>;
  setServerEditor: React.Dispatch<React.SetStateAction<{ id?: string } | null>>;
  setSelectedServerIds: React.Dispatch<React.SetStateAction<string[]>>;
  setBatchSelectionMode: (value: boolean) => void;
  startSaveFlowAnimation: (saved: config.Connection, data: ServerFormData) => void;
  connectServer: (server: config.Connection) => void;
  t: (key: string, vars?: Record<string, unknown>) => string;
}

export interface UseServerCatalogResult {
  saveServerConfig: (data: ServerFormData) => Promise<config.Connection | null>;
  handleSaveServer: (data: ServerFormData, shouldClearAfterAdd?: boolean) => Promise<config.Connection | null>;
  handleDeleteServer: (id: string) => Promise<void>;
  handleBatchDelete: (ids: string[]) => Promise<void>;
  handleGroupDelete: (groupName: string, ids: string[]) => Promise<void>;
  handleRenameGroup: (groupName: string) => Promise<string | boolean>;
  handleBatchConnect: (ids: string[]) => Promise<void>;
  handleBatchMoveGroup: (ids: string[], group: string) => Promise<void>;
  toggleBatchSelection: (idOrArray: string | Array<string | { id: string; selected: boolean }>) => void;
  filteredServers: config.Connection[];
  allGroups: string[];
  handleMoveGroup: (serverId: string, group: string) => Promise<void>;
  handleReorderServer: (serverId: string, targetServerId: string, position: 'before' | 'after') => Promise<void>;
  handleReorderGroup: (groupName: string, targetGroupName: string, position: 'before' | 'after') => Promise<void>;
  handleMoveServerToGroup: (serverId: string, groupName: string) => Promise<void>;
}

export default function useServerCatalog({
  servers,
  serversRef,
  searchQuery,
  selectedServerIds,
  loadServers,
  addToast,
  removeRecentConnection,
  removeRecentConnections,
  setServers,
  setServerEditor,
  setSelectedServerIds,
  setBatchSelectionMode,
  startSaveFlowAnimation,
  connectServer,
  t,
}: UseServerCatalogOptions): UseServerCatalogResult {
  const saveServerConfig = useCallback(async (data: ServerFormData) => {
    const duplicate = serversRef.current.some((server) => (
      server.id !== data.id
      && server.host === data.host
      && (server.port || 22) === (Number.parseInt(String(data.port), 10) || 22)
      && server.username === data.username
    ));
    if (duplicate) {
      addToast(t('已存在相同主机、端口和用户名的服务器'), 'error');
      return null;
    }
    const savedServer = await AppGo.SaveConnection(data as unknown as config.Connection, false);
    await loadServers();
    return savedServer;
  }, [addToast, loadServers, serversRef, t]);

  const handleSaveServer = useCallback(async (data: ServerFormData, shouldClearAfterAdd = true) => {
    try {
      const savedServer = await saveServerConfig(data);
      if (!savedServer) return null;
      if (data.id) {
        startSaveFlowAnimation(savedServer, data);
      } else {
        addToast(t('服务器添加成功'), 'success');
        if (shouldClearAfterAdd) setServerEditor(null);
      }
      return savedServer;
    } catch (error) {
      addToast(error instanceof Error ? error : String(error), 'error');
      return null;
    }
  }, [addToast, saveServerConfig, setServerEditor, startSaveFlowAnimation, t]);

  const handleDeleteServer = useCallback(async (id: string) => {
    try {
      await AppGo.DeleteConnection(id);
      setServers((prev) => prev.filter((server) => server.id !== id));
      removeRecentConnection(id);
      setServerEditor((current) => (current?.id === id ? null : current));
      addToast(t('服务器已删除'), 'success');
    } catch {
      addToast(t('删除失败'), 'error');
    }
  }, [addToast, removeRecentConnection, setServerEditor, setServers, t]);

  const handleBatchDelete = useCallback(async (ids: string[]) => {
    try {
      await AppGo.BatchDeleteConnections(ids);
      setServers((prev) => prev.filter((server) => !ids.includes(server.id)));
      removeRecentConnections(ids);
      setSelectedServerIds([]);
      setServerEditor((current) => (current?.id && ids.includes(current.id) ? null : current));
      addToast(t('服务器已删除'), 'success');
    } catch {
      addToast(t('删除失败'), 'error');
    }
  }, [addToast, removeRecentConnections, setSelectedServerIds, setServerEditor, setServers, t]);

  const handleGroupDelete = useCallback(async (groupName: string, ids: string[]) => {
    if (await window.lumeDialog?.confirm(t('确定删除「{group}」分组的 {count} 个服务器？', { group: groupName, count: ids.length }))) {
      await handleBatchDelete(ids);
    }
  }, [handleBatchDelete, t]);

  const handleRenameGroup = useCallback(async (groupName: string) => {
    const next = await window.lumeDialog?.prompt(t('请输入新的分组名称'), groupName, t('重命名分组'), '', {
      validate: async (value: string) => {
        const trimmed = String(value ?? '').trim();
        if (!trimmed) return t('分组名称不能为空');
        if (trimmed === groupName) return null;
        try {
          await AppGo.RenameConnectionGroup(groupName, trimmed);
          return null;
        } catch (error) {
          return String((error as { message?: unknown })?.message || (error instanceof Error ? error.message : error) || t('重命名失败'));
        }
      },
    });
    if (next === null || next === undefined) return false;
    const trimmed = String(next).trim();
    if (!trimmed || trimmed === groupName) return false;
    addToast(t('分组已重命名'), 'success');
    await loadServers();
    return trimmed;
  }, [addToast, loadServers, t]);

  const handleBatchConnect = useCallback(async (ids: string[]) => {
    const targets = servers.filter((server) => ids.includes(server.id));
    for (const server of targets) {
      connectServer(server);
      await new Promise((resolve) => setTimeout(resolve, 150));
    }
    setSelectedServerIds([]);
    setBatchSelectionMode(false);
  }, [connectServer, servers, setBatchSelectionMode, setSelectedServerIds]);

  const handleBatchMoveGroup = useCallback(async (ids: string[], group: string) => {
    try {
      await AppGo.BatchSetConnectionGroup(ids, group);
      addToast(t('已移动到分组') + (group ? `「${group}」` : ''), 'success');
    } catch (error) {
      addToast(String((error as { message?: unknown })?.message || (error instanceof Error ? error.message : error) || t('移动分组')), 'error');
    } finally {
      await loadServers();
      setSelectedServerIds([]);
    }
  }, [addToast, loadServers, setSelectedServerIds, t]);

  const toggleBatchSelection = useCallback((idOrArray: string | Array<string | { id: string; selected: boolean }>) => {
    if (Array.isArray(idOrArray)) {
      if (idOrArray.length === 0) {
        setSelectedServerIds([]);
        return;
      }
      if (idOrArray[0] && typeof idOrArray[0] === 'object' && 'selected' in idOrArray[0]) {
        const next = new Set(selectedServerIds);
        (idOrArray as Array<{ id: string; selected: boolean }>).forEach(({ id, selected }) => (selected ? next.add(id) : next.delete(id)));
        setSelectedServerIds([...next]);
        return;
      }
      setSelectedServerIds(idOrArray as string[]);
      return;
    }
    setSelectedServerIds((prev) => (
      prev.includes(idOrArray) ? prev.filter((id) => id !== idOrArray) : [...prev, idOrArray]
    ));
  }, [selectedServerIds, setSelectedServerIds]);

  const handleReorder = useCallback(async (orderedIDs: string[]) => {
    if (orderedIDs.length === 0) return;
    try {
      await AppGo.ReorderConnections(orderedIDs);
      // 保存成功才丢弃旧偏好：失败时保留它，下次启动还能重试迁移
      clearLegacyGroupOrderKey();
      await loadServers();
    } catch (error) {
      addToast(error instanceof Error ? error : String(error), 'error');
    }
  }, [addToast, loadServers]);

  // 直接走 Wails 运行时绑定，避免 dev 模式下 wailsjs 绑定文件未刷新导致的 “is not a function”。
  const moveConnectionToGroup = async (id: string, group: string, orderedIDs: string[]) => {
    const runtimeFn = (globalThis as unknown as {
      go?: { wailsapp?: { App?: { MoveConnectionToGroup?: (a: string, b: string, c: string[]) => Promise<void> } } };
    }).go?.wailsapp?.App?.MoveConnectionToGroup;
    const run = typeof runtimeFn === 'function'
      ? runtimeFn(id, group, orderedIDs)
      : AppGo.MoveConnectionToGroup(id, group, orderedIDs);
    await run;
    // 保存成功才丢弃旧偏好：失败时保留它，下次启动还能重试迁移
    clearLegacyGroupOrderKey();
  };

  // 服务器拖拽落点：把 source 移到 target 的前/后；跨分组时同时改 group 并写回顺序。
  // 写回时把各分组整理成连续块（分组顺序仍按首次出现，未分组最后），
  // 避免文件里交错排列时移动一台服务器意外改变分组首次出现位置。
  const handleReorderServer = useCallback(async (
    serverId: string,
    targetServerId: string,
    position: 'before' | 'after',
  ) => {
    if (serverId === targetServerId) return;
    const all = serversRef.current || [];
    const groups = new Map<string, string[]>();
    for (const server of all) {
      const group = server.group || '';
      if (!groups.has(group)) groups.set(group, []);
      groups.get(group)!.push(server.id);
    }
    const source = all.find((server) => server.id === serverId);
    const target = all.find((server) => server.id === targetServerId);
    if (!source || !target) return;
    const sourceGroup = source.group || '';
    const targetGroup = target.group || '';
    const sourceList = groups.get(sourceGroup);
    const targetList = groups.get(targetGroup);
    if (!sourceList || !targetList) return;
    const sourceIdx = sourceList.indexOf(serverId);
    if (sourceIdx < 0) return;
    sourceList.splice(sourceIdx, 1);
    let targetIdx = targetList.indexOf(targetServerId);
    if (targetIdx < 0) return;
    if (position === 'after') targetIdx += 1;
    targetList.splice(targetIdx, 0, serverId);
    if (sourceGroup !== targetGroup && sourceList.length === 0) {
      groups.delete(sourceGroup);
    }

    const next: string[] = [];
    for (const ids of groups.values()) next.push(...ids);

    if (sourceGroup === targetGroup) {
      await handleReorder(next);
      return;
    }
    try {
      await moveConnectionToGroup(serverId, targetGroup, next);
      await loadServers();
    } catch (error) {
      addToast(error instanceof Error ? error : String(error), 'error');
    }
  }, [addToast, handleReorder, loadServers, serversRef]);

  // 服务器拖到分组头：移动到该分组末尾（空分组名表示移出分组）。
  const handleMoveServerToGroup = useCallback(async (serverId: string, groupName: string) => {
    const all = serversRef.current || [];
    const source = all.find((server) => server.id === serverId);
    if (!source) return;
    const sourceGroup = source.group || '';
    if (sourceGroup === groupName) return;

    const groups = new Map<string, string[]>();
    for (const server of all) {
      const group = server.group || '';
      if (!groups.has(group)) groups.set(group, []);
      groups.get(group)!.push(server.id);
    }
    const sourceList = groups.get(sourceGroup);
    if (sourceList) {
      const idx = sourceList.indexOf(serverId);
      if (idx >= 0) sourceList.splice(idx, 1);
      if (sourceList.length === 0 && sourceGroup !== '') groups.delete(sourceGroup);
    }
    if (!groups.has(groupName)) groups.set(groupName, []);
    groups.get(groupName)!.push(serverId);

    const next: string[] = [];
    for (const ids of groups.values()) next.push(...ids);

    try {
      await moveConnectionToGroup(serverId, groupName, next);
      await loadServers();
    } catch (error) {
      addToast(error instanceof Error ? error : String(error), 'error');
    }
  }, [addToast, loadServers, serversRef]);

  // 分组拖拽落点：把整组服务器按文件顺序作为一块移到目标分组前/后（未分组同样参与换位）。
  const handleReorderGroup = useCallback(async (
    groupName: string,
    targetGroupName: string,
    position: 'before' | 'after',
  ) => {
    if (groupName === targetGroupName) return;
    const all = serversRef.current || [];
    const groups: string[] = [];
    for (const server of all) {
      const group = server.group || '';
      if (!groups.includes(group)) groups.push(group);
    }
    const sourceIdx = groups.indexOf(groupName);
    if (sourceIdx < 0) return;
    groups.splice(sourceIdx, 1);
    let targetIdx = groups.indexOf(targetGroupName);
    if (targetIdx < 0) return;
    if (position === 'after') targetIdx += 1;
    groups.splice(targetIdx, 0, groupName);

    const next: string[] = [];
    for (const group of groups) {
      for (const server of all) {
        if ((server.group || '') === group) next.push(server.id);
      }
    }
    await handleReorder(next);
  }, [handleReorder, serversRef]);

  const filteredServers = useMemo(() => {
    if (!searchQuery) return servers;
    const query = searchQuery.toLowerCase();
    return servers.filter((server) => [server.name, server.host, server.username, server.group]
      .some((value) => String(value || '').toLowerCase().includes(query)));
  }, [searchQuery, servers]);

  const allGroups = useMemo(() => {
    const groups = new Set(servers.map((server) => server.group).filter((group): group is string => !!group));
    return [...groups].sort((left, right) => left.localeCompare(right));
  }, [servers]);

  const handleMoveGroup = useCallback(async (serverId: string, group: string) => {
    try {
      await AppGo.SetConnectionGroup(serverId, group);
      await loadServers();
      addToast(t('已移动到分组') + (group ? `「${group}」` : ''), 'success');
    } catch (error) {
      addToast(error instanceof Error ? error : String(error), 'error');
    }
  }, [addToast, loadServers, t]);

  return {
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
  };
}
