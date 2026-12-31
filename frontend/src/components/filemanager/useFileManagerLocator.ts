import { useEffect, useCallback, useMemo } from 'react';
import {
  FILE_MANAGER_LAYOUT_MODE_SIDEBAR_DUAL,
  FILE_MANAGER_VIRTUAL_ROW_ITEM,
  buildFileManagerVirtualRows,
  sortFileManagerItems,
} from '../../utils/fileManagerHelpers.tsx';
import { getFileManagerPathCacheRevision } from '../../utils/fileWorkbench.ts';
import type { useFileManagerCore } from './useFileManagerCore.ts';
import type { useFileManagerWorkspaceSync } from './useFileManagerWorkspaceSync.ts';
import type { useFileManagerPaneView } from './useFileManagerPaneView.ts';
import type { FileManagerVirtualRow } from './fileManagerTypes.ts';

// 面板快照构建与文件定位：左右面板状态（buildFileManagerPaneState）、
// 定位输入框匹配、文件列表 typeahead 快速跳转
export function useFileManagerLocator(deps: ReturnType<typeof useFileManagerCore> & ReturnType<typeof useFileManagerWorkspaceSync> & ReturnType<typeof useFileManagerPaneView>) {
  const {
    t, fileManagerLayoutMode,
    fileManagerWorkspace, activeFileManagerTab, activePaneKey,
    currentPath, sortField, sortDir, sortedItems, activeVirtualRows,
    getCachedTabItems, getCachedPathItems, normalizePath, fileListRef,
    selectedPaths, selectedPathsRef,
    fileLocatorQuery, fileLocatorActiveIndex, fileLocatorActiveRowKey,
    setFileLocatorQuery, setFileLocatorActiveIndex, setFileLocatorActiveRowKey,
    fileListTypeaheadQuery, fileListTypeaheadActiveRowKey,
    setFileListTypeaheadQuery, setFileListTypeaheadActiveIndex, setFileListTypeaheadActiveRowKey,
    fileListTypeaheadTimerRef, fileListTypeaheadLastInputAtRef, fileListTypeaheadBufferRef,
    isDeletedPlaceholderItem, revealRowInViewport,
  } = deps;
  const isDualPaneLayout = fileManagerLayoutMode === FILE_MANAGER_LAYOUT_MODE_SIDEBAR_DUAL;
  const activePaneSnapshot = fileManagerWorkspace?.panes?.[activePaneKey] || {};
  const activePaneSnapshotTabId = String(activePaneSnapshot.tabId || '').trim();
  const activePaneTabIdInTabs = Boolean(
    activePaneSnapshotTabId
    && Array.isArray(fileManagerWorkspace?.tabs)
    && fileManagerWorkspace.tabs.some((tab) => tab.id === activePaneSnapshotTabId),
  );
  const currentPaneTabId = useMemo(() => {
    if (activePaneTabIdInTabs) {
      return activePaneSnapshotTabId;
    }
    return String(activeFileManagerTab?.id || '').trim();
  }, [activeFileManagerTab?.id, activePaneSnapshotTabId, activePaneTabIdInTabs]);
  const activePaneLabel = activePaneKey === 'right' ? t('右侧') : t('左侧');
  const activePaneSnapshotScrollTop = Number(activePaneSnapshot.scrollTop) || 0;
  // 激活面板直接复用 core 已排序的条目与虚拟行，避免重复排序/建行
  const activePaneState = useMemo(() => ({
    key: activePaneKey,
    label: activePaneKey === 'right' ? t('右侧') : t('左侧'),
    path: currentPath || '/',
    tabId: String(activeFileManagerTab?.id || activePaneSnapshotTabId || '').trim(),
    sortField,
    sortDir,
    scrollTop: fileListRef.current?.scrollTop || activePaneSnapshotScrollTop,
    selectedPaths,
    selectedPathSet: new Set(selectedPaths),
    items: sortedItems,
    rows: activeVirtualRows,
  }), [activeFileManagerTab?.id, activePaneKey, activePaneSnapshotScrollTop, activePaneSnapshotTabId, activeVirtualRows, currentPath, fileListRef, selectedPaths, sortDir, sortField, sortedItems, t]);

  const inactivePaneKey = activePaneKey === 'right' ? 'left' : 'right';
  const inactivePaneSnapshot = fileManagerWorkspace?.panes?.[inactivePaneKey] || {};
  const inactivePanePath = normalizePath(inactivePaneSnapshot.path) || '/';
  const inactivePaneTabId = String(inactivePaneSnapshot.tabId || '').trim();
  const inactivePaneSortField = typeof inactivePaneSnapshot.sortField === 'string' ? inactivePaneSnapshot.sortField : 'name';
  const inactivePaneSortDir = inactivePaneSnapshot.sortDir === 'desc' ? 'desc' : 'asc';
  const inactivePaneScrollTop = Number(inactivePaneSnapshot.scrollTop) || 0;
  const inactiveSelectedKey = (Array.isArray(inactivePaneSnapshot.selectedPaths) ? inactivePaneSnapshot.selectedPaths : []).join('\u0000');
  const pathCacheRevision = getFileManagerPathCacheRevision();
  // 非激活面板按影响条目集合的字段缓存，避免激活面板选中/滚动触发重复排序与建行
  const inactivePaneState = useMemo(() => {
    const selected = inactiveSelectedKey ? inactiveSelectedKey.split('\u0000') : [];
    const base = {
      key: inactivePaneKey,
      label: inactivePaneKey === 'right' ? t('右侧') : t('左侧'),
      path: inactivePanePath || '/',
      tabId: inactivePaneTabId,
      sortField: inactivePaneSortField,
      sortDir: inactivePaneSortDir,
      scrollTop: inactivePaneScrollTop,
      selectedPaths: selected,
      selectedPathSet: new Set(selected),
    };
    if (!isDualPaneLayout) {
      return { ...base, items: [], rows: [] };
    }
    const paneItems = getCachedTabItems(inactivePaneTabId, inactivePanePath) || getCachedPathItems(inactivePanePath) || [];
    const sortedPaneItems = sortFileManagerItems(paneItems, inactivePaneSortField, inactivePaneSortDir);
    return {
      ...base,
      items: sortedPaneItems,
      rows: buildFileManagerVirtualRows(sortedPaneItems, inactivePanePath || '/'),
    };
  }, [getCachedPathItems, getCachedTabItems, inactivePaneKey, inactivePanePath, inactivePaneScrollTop, inactivePaneSortDir, inactivePaneSortField, inactivePaneTabId, inactiveSelectedKey, isDualPaneLayout, pathCacheRevision, t]);
  const leftFileManagerPane = activePaneKey === 'left' ? activePaneState : inactivePaneState;
  const rightFileManagerPane = activePaneKey === 'right' ? activePaneState : inactivePaneState;
  const currentFileManagerPane = activePaneState;
  const buildFileManagerPaneState = useCallback((paneKey: unknown) => (
    paneKey === 'right' ? rightFileManagerPane : leftFileManagerPane
  ), [leftFileManagerPane, rightFileManagerPane]);
  const activePaneLocatorRows = useMemo(() => (
    Array.isArray(currentFileManagerPane?.rows)
      ? currentFileManagerPane.rows.filter((row) => row?.rowType === FILE_MANAGER_VIRTUAL_ROW_ITEM && !isDeletedPlaceholderItem(row?.item))
      : []
  ), [currentFileManagerPane.rows, isDeletedPlaceholderItem]);
  const fileLocatorMatches = useMemo(() => {
    const normalizedQuery = String(fileLocatorQuery || '').trim().toLowerCase();
    if (!normalizedQuery) {
      return [];
    }
    return activePaneLocatorRows.filter((row) => String(row?.name || '').toLowerCase().startsWith(normalizedQuery));
  }, [activePaneLocatorRows, fileLocatorQuery]);
  const getFileLocatorAnchorRowKey = useCallback(() => {
    if (fileLocatorActiveRowKey) {
      return fileLocatorActiveRowKey;
    }
    const selectedPath = Array.isArray(selectedPathsRef.current) ? selectedPathsRef.current[0] : '';
    if (selectedPath) {
      const selectedRow = activePaneLocatorRows.find((row) => row?.logicalPath === selectedPath);
      if (selectedRow?.rowKey) {
        return selectedRow.rowKey;
      }
    }
    return '';
  }, [activePaneLocatorRows, fileLocatorActiveRowKey]);
  const clearFileListTypeahead = useCallback(() => {
    if (fileListTypeaheadTimerRef.current) {
      window.clearTimeout(fileListTypeaheadTimerRef.current);
      fileListTypeaheadTimerRef.current = 0;
    }
    fileListTypeaheadBufferRef.current = '';
    fileListTypeaheadLastInputAtRef.current = 0;
    setFileListTypeaheadQuery('');
    setFileListTypeaheadActiveIndex(0);
    setFileListTypeaheadActiveRowKey('');
  }, []);
  const scheduleFileListTypeaheadClear = useCallback(() => {
    if (fileListTypeaheadTimerRef.current) {
      window.clearTimeout(fileListTypeaheadTimerRef.current);
    }
    fileListTypeaheadTimerRef.current = window.setTimeout(() => {
      fileListTypeaheadTimerRef.current = 0;
      fileListTypeaheadBufferRef.current = '';
      fileListTypeaheadLastInputAtRef.current = 0;
      setFileListTypeaheadQuery('');
      setFileListTypeaheadActiveIndex(0);
      setFileListTypeaheadActiveRowKey('');
    }, 2000);
  }, []);
  const getFileListTypeaheadMatches = useCallback((query: unknown) => {
    const normalizedQuery = String(query || '').trim().toLowerCase();
    if (!normalizedQuery) {
      return [];
    }
    return activePaneLocatorRows.filter((row) => String(row?.name || '').toLowerCase().startsWith(normalizedQuery));
  }, [activePaneLocatorRows]);
  const getFileListTypeaheadAnchorRowKey = useCallback(() => {
    if (fileListTypeaheadActiveRowKey) {
      return fileListTypeaheadActiveRowKey;
    }
    const selectedPath = Array.isArray(selectedPathsRef.current) ? selectedPathsRef.current[0] : '';
    if (selectedPath) {
      const selectedRow = activePaneLocatorRows.find((row) => row?.logicalPath === selectedPath);
      if (selectedRow?.rowKey) {
        return selectedRow.rowKey;
      }
    }
    return '';
  }, [activePaneLocatorRows, fileListTypeaheadActiveRowKey]);
  const resolveFileListTypeaheadMatchIndex = useCallback((matches: FileManagerVirtualRow[], anchorRowKey: unknown, cycleCurrent = false) => {
    if (!Array.isArray(matches) || matches.length === 0) {
      return -1;
    }
    if (!anchorRowKey) {
      return 0;
    }
    const anchorMatchIndex = matches.findIndex((row) => row?.rowKey === anchorRowKey);
    if (cycleCurrent && anchorMatchIndex >= 0) {
      return (anchorMatchIndex + 1) % matches.length;
    }
    const anchorRowIndex = activePaneLocatorRows.findIndex((row) => row?.rowKey === anchorRowKey);
    if (anchorRowIndex < 0) {
      return 0;
    }
    for (let offset = 1; offset <= activePaneLocatorRows.length; offset += 1) {
      const candidateRow = activePaneLocatorRows[(anchorRowIndex + offset) % activePaneLocatorRows.length];
      const candidateMatchIndex = matches.findIndex((row) => row?.rowKey === candidateRow?.rowKey);
      if (candidateMatchIndex >= 0) {
        return candidateMatchIndex;
      }
    }
    return anchorMatchIndex >= 0 ? anchorMatchIndex : 0;
  }, [activePaneLocatorRows]);
  const applyFileListTypeaheadState = useCallback((query: unknown, matches: FileManagerVirtualRow[], matchIndex = 0) => {
    if (!Array.isArray(matches) || matches.length === 0) {
      return false;
    }
    const normalizedQuery = String(query || '').trim().toLowerCase();
    const normalizedIndex = ((matchIndex % matches.length) + matches.length) % matches.length;
    const nextRow = matches[normalizedIndex];
    const nextRowKey = nextRow?.rowKey || '';
    fileListTypeaheadLastInputAtRef.current = Date.now();
    setFileListTypeaheadQuery(normalizedQuery);
    setFileListTypeaheadActiveIndex(normalizedIndex);
    setFileListTypeaheadActiveRowKey(nextRowKey);
    scheduleFileListTypeaheadClear();
    if (nextRowKey) {
      revealRowInViewport(nextRowKey, {
        paneKey: activePaneKey,
        paneRows: currentFileManagerPane?.rows || [],
        listElement: fileListRef.current,
      });
    }
    return true;
  }, [activePaneKey, currentFileManagerPane, revealRowInViewport, scheduleFileListTypeaheadClear]);
  const handleFileListTypeaheadKey = useCallback((rawKey: unknown) => {
    const normalizedKey = String(rawKey || '').trim().toLowerCase();
    if (!/^[a-z]$/.test(normalizedKey)) {
      return false;
    }
    const now = Date.now();
    const currentQuery = String(fileListTypeaheadBufferRef.current || '').trim().toLowerCase();
    const withinWindow = fileListTypeaheadLastInputAtRef.current > 0 && (now - fileListTypeaheadLastInputAtRef.current) <= 2000;
    const anchorRowKey = getFileListTypeaheadAnchorRowKey();

    if (!withinWindow || !currentQuery) {
      const freshMatches = getFileListTypeaheadMatches(normalizedKey);
      if (freshMatches.length === 0) {
        clearFileListTypeahead();
        return false;
      }
      fileListTypeaheadBufferRef.current = normalizedKey;
      const nextIndex = resolveFileListTypeaheadMatchIndex(freshMatches, anchorRowKey, false);
      return applyFileListTypeaheadState(normalizedKey, freshMatches, nextIndex >= 0 ? nextIndex : 0);
    }

    const nextQuery = `${currentQuery}${normalizedKey}`;
    const expandedMatches = getFileListTypeaheadMatches(nextQuery);
    if (expandedMatches.length > 0) {
      fileListTypeaheadBufferRef.current = nextQuery;
      const currentStillMatchesIndex = expandedMatches.findIndex((row) => row?.rowKey === anchorRowKey);
      if (currentStillMatchesIndex >= 0) {
        return applyFileListTypeaheadState(nextQuery, expandedMatches, currentStillMatchesIndex);
      }
      const nextIndex = resolveFileListTypeaheadMatchIndex(expandedMatches, anchorRowKey, false);
      return applyFileListTypeaheadState(nextQuery, expandedMatches, nextIndex >= 0 ? nextIndex : 0);
    }

    const currentMatches = getFileListTypeaheadMatches(currentQuery);
    if (currentQuery.length === 1 && currentQuery === normalizedKey && currentMatches.length > 0) {
      fileListTypeaheadBufferRef.current = currentQuery;
      const nextIndex = resolveFileListTypeaheadMatchIndex(currentMatches, anchorRowKey, true);
      return applyFileListTypeaheadState(currentQuery, currentMatches, nextIndex >= 0 ? nextIndex : 0);
    }

    const restartedMatches = getFileListTypeaheadMatches(normalizedKey);
    if (restartedMatches.length > 0) {
      fileListTypeaheadBufferRef.current = normalizedKey;
      const nextIndex = resolveFileListTypeaheadMatchIndex(restartedMatches, anchorRowKey, false);
      return applyFileListTypeaheadState(normalizedKey, restartedMatches, nextIndex >= 0 ? nextIndex : 0);
    }

    clearFileListTypeahead();
    return false;
  }, [applyFileListTypeaheadState, clearFileListTypeahead, getFileListTypeaheadAnchorRowKey, getFileListTypeaheadMatches, resolveFileListTypeaheadMatchIndex]);
  const effectiveLocatorActiveRowKey = fileListTypeaheadQuery ? fileListTypeaheadActiveRowKey : fileLocatorActiveRowKey;
  const applyFileLocatorMatch = useCallback((matchIndex: number, shouldReveal = true) => {
    if (fileLocatorMatches.length === 0) {
      setFileLocatorActiveIndex(0);
      setFileLocatorActiveRowKey('');
      return;
    }
    const normalizedIndex = ((matchIndex % fileLocatorMatches.length) + fileLocatorMatches.length) % fileLocatorMatches.length;
    const nextRow = fileLocatorMatches[normalizedIndex];
    const nextRowKey = nextRow?.rowKey || '';
    setFileLocatorActiveIndex(normalizedIndex);
    setFileLocatorActiveRowKey(nextRowKey);
    if (shouldReveal && nextRowKey) {
      revealRowInViewport(nextRowKey, {
        paneKey: activePaneKey,
        paneRows: currentFileManagerPane?.rows || [],
        listElement: fileListRef.current,
      });
    }
  }, [activePaneKey, currentFileManagerPane, fileLocatorMatches, revealRowInViewport]);
  const navigateFileLocatorMatch = useCallback((step: number) => {
    if (fileLocatorMatches.length === 0) {
      return;
    }
    const currentMatchIndex = fileLocatorMatches.findIndex((row) => row?.rowKey === fileLocatorActiveRowKey);
    if (currentMatchIndex < 0) {
      applyFileLocatorMatch(step < 0 ? fileLocatorMatches.length - 1 : 0, true);
      return;
    }
    applyFileLocatorMatch(currentMatchIndex + step, true);
  }, [applyFileLocatorMatch, fileLocatorActiveRowKey, fileLocatorMatches]);
  useEffect(() => {
    if (!String(fileLocatorQuery || '').trim() || fileLocatorMatches.length === 0) {
      if (fileLocatorActiveIndex !== 0) {
        setFileLocatorActiveIndex(0);
      }
      if (fileLocatorActiveRowKey) {
        setFileLocatorActiveRowKey('');
      }
      return;
    }
    const currentMatchIndex = fileLocatorMatches.findIndex((row) => row?.rowKey === fileLocatorActiveRowKey);
    if (currentMatchIndex >= 0) {
      if (currentMatchIndex !== fileLocatorActiveIndex) {
        setFileLocatorActiveIndex(currentMatchIndex);
      }
      return;
    }
    applyFileLocatorMatch(0, true);
  }, [applyFileLocatorMatch, fileLocatorActiveIndex, fileLocatorActiveRowKey, fileLocatorMatches, fileLocatorQuery]);
  useEffect(() => {
    setFileLocatorQuery('');
    setFileLocatorActiveIndex(0);
    setFileLocatorActiveRowKey('');
    clearFileListTypeahead();
  }, [activePaneKey, clearFileListTypeahead, currentPath]);
  useEffect(() => () => {
    if (fileListTypeaheadTimerRef.current) {
      window.clearTimeout(fileListTypeaheadTimerRef.current);
      fileListTypeaheadTimerRef.current = 0;
    }
  }, []);

  return {
    isDualPaneLayout, currentPaneTabId, activePaneLabel,
    buildFileManagerPaneState,
    leftFileManagerPane, rightFileManagerPane, currentFileManagerPane,
    activePaneLocatorRows, fileLocatorMatches, getFileLocatorAnchorRowKey,
    clearFileListTypeahead, scheduleFileListTypeaheadClear,
    getFileListTypeaheadMatches, getFileListTypeaheadAnchorRowKey,
    resolveFileListTypeaheadMatchIndex, applyFileListTypeaheadState, handleFileListTypeaheadKey,
    effectiveLocatorActiveRowKey,
    applyFileLocatorMatch, navigateFileLocatorMatch,
  };
}
