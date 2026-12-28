import { useCallback, useMemo, useRef, useState } from 'react';
import type React from 'react';
import type * as config from '../../../bindings/lumeterm/internal/config/models';
import { clampMenuPosition } from '../../utils/menuPosition.ts';
import {
  MENU_ESTIMATED_HEIGHT,
  MENU_ESTIMATED_WIDTH,
  type FlatItem,
  type ReorderPosition,
  type ServerDragProps,
  type ServerListProps,
} from './serverListTypes.ts';

const DRAG_SELECT_THRESHOLD_PX = 5;
const INTERACTIVE_DRAG_SELECTOR = 'button, a, input, textarea, select, [data-no-drag]';

type DragPayload =
  | { type: 'server'; id: string; group: string }
  | { type: 'group'; id: string; group: string };

interface DragOverState {
  type: 'server' | 'group';
  id: string;
  position: ReorderPosition;
}

export function useServerList(props: ServerListProps) {
  const {
    servers,
    sessions,
    activeSessionId,
    hideSensitive = false,
    onConnect,
    onEdit,
    saveFlowHighlights = { serverId: null, rowPulse: null, fields: {} },
    selectionMode = false,
    selectedIds = [],
    onSelectChange,
    onRenameGroup,
    collapsedGroups: controlledCollapsedGroups,
    onCollapsedGroupsChange,
    onReorderGroup,
    onReorderServer,
    onMoveServerToGroup,
  } = props;

  const [menuServer, setMenuServer] = useState<config.Connection | null>(null);
  const [menuPos, setMenuPos] = useState({ x: 0, y: 0 });
  const [groupHeaderMenu, setGroupHeaderMenu] = useState<{ groupName: string; x: number; y: number } | null>(null);
  const [groupMenu, setGroupMenu] = useState(false);
  const [localCollapsedGroups, setLocalCollapsedGroups] = useState<Set<string>>(new Set());
  const collapsedGroups = controlledCollapsedGroups ?? localCollapsedGroups;
  const setCollapsedGroups: React.Dispatch<React.SetStateAction<Set<string>>> = onCollapsedGroupsChange ?? setLocalCollapsedGroups;
  const menuSourceRef = useRef<HTMLElement | null>(null);
  const submenuToggleRef = useRef(false);
  const lastClickedIndex = useRef(-1);

  const suppressClickRef = useRef(false);
  const activeDragRef = useRef<DragPayload | null>(null);
  const [dragging, setDragging] = useState<DragPayload | null>(null);
  const [dragOver, setDragOver] = useState<DragOverState | null>(null);
  const [groupDropLine, setGroupDropLine] = useState<{ top: number; left: number; width: number } | null>(null);

  const closeServerMenu = () => {
    setMenuServer(null);
    setGroupMenu(false);
  };

  const pointerGestureRef = useRef({ x: 0, y: 0, moved: false, active: false });

  const clearTextSelection = () => {
    try {
      window.getSelection?.()?.removeAllRanges?.();
    } catch {}
  };

  const hasMeaningfulTextSelection = () => {
    try {
      const sel = window.getSelection?.();
      return !!(sel && String(sel.toString() || '').trim());
    } catch {
      return false;
    }
  };

  const markPointerDown = (e: React.PointerEvent) => {
    if (e.button != null && e.button !== 0) return;
    pointerGestureRef.current = {
      x: e.clientX,
      y: e.clientY,
      moved: false,
      active: true,
    };
  };

  const markPointerMove = (e: React.PointerEvent) => {
    const g = pointerGestureRef.current;
    if (!g.active || g.moved) return;
    const dx = Math.abs(e.clientX - g.x);
    const dy = Math.abs(e.clientY - g.y);
    if (dx > DRAG_SELECT_THRESHOLD_PX || dy > DRAG_SELECT_THRESHOLD_PX) {
      g.moved = true;
    }
  };

  const markPointerUp = () => {
    pointerGestureRef.current.active = false;
  };

  const wasDragSelect = () => pointerGestureRef.current.moved;

  const tryConnect = (server: config.Connection) => {
    if (!server || typeof onConnect !== 'function') return;
    if (suppressClickRef.current) return;
    if (wasDragSelect()) return;
    if (hasMeaningfulTextSelection()) return;
    clearTextSelection();
    onConnect(server);
  };

  const pointerSelectHandlers = {
    onPointerDown: markPointerDown,
    onPointerMove: markPointerMove,
    onPointerUp: markPointerUp,
    onPointerCancel: markPointerUp,
  };

  // 左键按住直接拖动：卡片/行/分组头本身就是 draggable，按钮等交互控件除外。
  const handleDragStart = useCallback((e: React.DragEvent, payload: DragPayload) => {
    const target = e.target as HTMLElement | null;
    if (target?.closest(INTERACTIVE_DRAG_SELECTOR)) {
      e.preventDefault();
      return;
    }
    activeDragRef.current = payload;
    suppressClickRef.current = true;
    e.dataTransfer.effectAllowed = 'move';
    try {
      e.dataTransfer.setData('application/x-lumeterm-sort', JSON.stringify(payload));
    } catch { /* ignore */ }
    setDragging(payload);
  }, []);

  // 分组拖动时解析实际目标分组：落在分组头或该分组的任意服务器上都可以。
  const resolveGroupDropTarget = useCallback((
    active: DragPayload,
    target: DragPayload,
  ): { groupName: string } | null => {
    if (active.type !== 'group') return null;
    if (target.type === 'group') {
      if (active.id === target.id) return null;
      return { groupName: target.id };
    }
    if (active.id === target.group) return null;
    return { groupName: target.group };
  }, []);

  // 分组落点按整组区块（分组头到下一个分组头之间）的中点判定前/后，
  // 并给出一条整组级别的插入线，不在服务器卡片上显示落点。
  const resolveGroupDropGeometry = useCallback((groupName: string, clientY: number) => {
    const allHeaders = Array.from(document.querySelectorAll<HTMLElement>('[data-group-header]'))
      .filter((el) => el.getBoundingClientRect().height > 0);
    const headerEl = allHeaders.find((el) => el.dataset.groupHeader === groupName);
    if (!headerEl) return null;
    const containerRect = headerEl.parentElement?.getBoundingClientRect();
    if (!containerRect) return null;
    const idx = allHeaders.indexOf(headerEl);
    const nextHeader = idx >= 0 ? allHeaders[idx + 1] : null;
    const blockTop = headerEl.getBoundingClientRect().top;
    const blockBottom = nextHeader ? nextHeader.getBoundingClientRect().top : containerRect.bottom;
    const position: ReorderPosition = clientY < blockTop + (blockBottom - blockTop) / 2 ? 'before' : 'after';
    const lineTop = position === 'before' ? blockTop : blockBottom;
    return {
      position,
      line: { top: lineTop, left: containerRect.left, width: containerRect.width },
    };
  }, []);

  const handleDragOver = useCallback((e: React.DragEvent, target: DragPayload) => {
    const active = activeDragRef.current;
    if (!active) return;
    if (active.type === 'group') {
      const groupDrop = resolveGroupDropTarget(active, target);
      if (!groupDrop) return;
      const geo = resolveGroupDropGeometry(groupDrop.groupName, e.clientY);
      if (!geo) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = 'move';
      setDragOver(null);
      setGroupDropLine((prev) => (
        prev && prev.top === geo.line.top && prev.left === geo.line.left && prev.width === geo.line.width
          ? prev
          : geo.line
      ));
      return;
    }
    if (active.type !== 'server') return;
    if (target.type === 'group') {
      // 拖到别的分组头：移动到该分组（空分组名表示移出分组）。
      if (target.id === active.group) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = 'move';
      setGroupDropLine(null);
      setDragOver((prev) => (
        prev && prev.type === 'group' && prev.id === target.id
          ? prev
          : { type: 'group', id: target.id, position: 'after' }
      ));
      return;
    }
    if (target.type !== 'server' || active.id === target.id) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    const rect = e.currentTarget.getBoundingClientRect();
    const position: ReorderPosition = e.clientY < rect.top + rect.height / 2 ? 'before' : 'after';
    setDragOver((prev) => (
      prev && prev.type === 'server' && prev.id === target.id && prev.position === position
        ? prev
        : { type: 'server', id: target.id, position }
    ));
  }, [resolveGroupDropGeometry, resolveGroupDropTarget]);

  const handleDrop = useCallback((e: React.DragEvent, target: DragPayload) => {
    const active = activeDragRef.current;
    setDragOver(null);
    setGroupDropLine(null);
    if (!active) return;
    if (active.type === 'group') {
      const groupDrop = resolveGroupDropTarget(active, target);
      if (!groupDrop) return;
      const geo = resolveGroupDropGeometry(groupDrop.groupName, e.clientY);
      if (!geo) return;
      e.preventDefault();
      onReorderGroup?.(active.id, groupDrop.groupName, geo.position);
      return;
    }
    if (target.type === 'group') {
      if (target.id === active.group) return;
      e.preventDefault();
      onMoveServerToGroup?.(active.id, target.id);
      return;
    }
    if (target.type !== 'server' || active.id === target.id) return;
    e.preventDefault();
    const rect = e.currentTarget.getBoundingClientRect();
    const position: ReorderPosition = e.clientY < rect.top + rect.height / 2 ? 'before' : 'after';
    onReorderServer?.(active.id, target.id, position);
  }, [onMoveServerToGroup, onReorderGroup, onReorderServer, resolveGroupDropGeometry, resolveGroupDropTarget]);

  const handleDragEnd = useCallback(() => {
    activeDragRef.current = null;
    setDragging(null);
    setDragOver(null);
    setGroupDropLine(null);
    window.setTimeout(() => { suppressClickRef.current = false; }, 0);
  }, []);

  // 键盘等价操作：卡片/行可聚焦，Enter/Space 连接，Alt+↑/↓ 在同组内上下换位
  const handleServerKeyDown = useCallback((e: React.KeyboardEvent, server: config.Connection) => {
    // 子按钮（编辑等）的键盘事件会冒泡上来：只处理根节点自身，保留子按钮原生激活
    if (e.target !== e.currentTarget) return;
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      onConnect(server);
      return;
    }
    if (!e.altKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown')) return;
    const group = server.group || '';
    const siblings = servers.filter((item) => (item.group || '') === group);
    const index = siblings.findIndex((item) => item.id === server.id);
    const target = index >= 0 ? siblings[index + (e.key === 'ArrowUp' ? -1 : 1)] : undefined;
    if (!target) return;
    e.preventDefault();
    onReorderServer?.(server.id, target.id, e.key === 'ArrowUp' ? 'before' : 'after');
  }, [onConnect, onReorderServer, servers]);

  const getServerDragProps = useCallback((server: config.Connection): ServerDragProps => {
    if (selectionMode) return {};
    const payload: DragPayload = { type: 'server', id: server.id, group: server.group || '' };
    const classes: string[] = [];
    if (dragging?.type === 'server' && dragging.id === server.id) classes.push('dragging');
    if (dragOver?.type === 'server' && dragOver.id === server.id) classes.push(`drag-over-${dragOver.position}`);
    return {
      draggable: true,
      className: classes.join(' '),
      tabIndex: 0,
      'aria-keyshortcuts': 'Alt+ArrowUp Alt+ArrowDown',
      onKeyDown: (e) => handleServerKeyDown(e, server),
      onDragStart: (e) => handleDragStart(e, payload),
      onDragOver: (e) => handleDragOver(e, payload),
      onDrop: (e) => handleDrop(e, payload),
      onDragEnd: handleDragEnd,
    };
  }, [dragging, dragOver, handleDragEnd, handleDragOver, handleDragStart, handleDrop, handleServerKeyDown, selectionMode]);

  const getGroupDragProps = useCallback((groupName: string): ServerDragProps => {
    const payload: DragPayload = { type: 'group', id: groupName, group: groupName };
    const classes: string[] = [];
    if (dragging?.type === 'server' && dragOver?.type === 'group' && dragOver.id === groupName) {
      classes.push('drag-over-group');
    }
    if (dragging?.type === 'group' && dragging.id === groupName) classes.push('dragging');
    return {
      draggable: true,
      className: classes.join(' '),
      onDragStart: (e) => handleDragStart(e, payload),
      onDragOver: (e) => handleDragOver(e, payload),
      onDrop: (e) => handleDrop(e, payload),
      onDragEnd: handleDragEnd,
    };
  }, [dragging, dragOver, handleDragEnd, handleDragOver, handleDragStart, handleDrop]);

  const connectedSessionMap = useMemo(() => {
    const m = new Map<string, (typeof sessions)[number]>();
    sessions.forEach((s) => {
      if (s.status === 'connected') m.set(s.serverId || '', s);
    });
    return m;
  }, [sessions]);

  const mask = (text: string) => (hideSensitive ? String(text || '').replace(/[^@.:/\s-]/g, '*') : text);

  const getEditAnimationPayload = (server: config.Connection, sourceRoot: HTMLElement | null) => {
    const root = sourceRoot || null;
    const sourceRect = root?.getBoundingClientRect?.();
    const getRect = (field: string) => {
      const el = root?.querySelector?.(`[data-edit-source-field="${field}"]`);
      const rect = el?.getBoundingClientRect?.() || sourceRect;
      if (!rect) return null;
      return {
        left: rect.left,
        top: rect.top,
        width: rect.width,
        height: rect.height,
      };
    };
    const port = String(server.port || 22);
    return {
      sourceRects: {
        name: getRect('name'),
        host: getRect('host') || getRect('hostPort'),
        port: getRect('port') || getRect('hostPort'),
        username: getRect('username') || getRect('hostPort'),
        terminalInitPath: sourceRect ? {
          left: sourceRect.left,
          top: sourceRect.top,
          width: sourceRect.width,
          height: sourceRect.height,
        } : null,
        fileManagerInitPath: sourceRect ? {
          left: sourceRect.left,
          top: sourceRect.top,
          width: sourceRect.width,
          height: sourceRect.height,
        } : null,
      },
      labels: {
        name: server.name || server.host || '',
        host: hideSensitive ? mask(server.host) : server.host,
        port: hideSensitive ? mask(port) : port,
        username: hideSensitive ? mask(server.username) : server.username,
        terminalInitPath: server.terminalInitPath || '',
        fileManagerInitPath: server.fileManagerInitPath || '',
      },
    };
  };

  const triggerEdit = (server: config.Connection, sourceRoot: HTMLElement | null) => {
    onEdit(server, getEditAnimationPayload(server, sourceRoot));
  };

  const handleContextMenu = (e: React.MouseEvent, server: config.Connection) => {
    e.preventDefault();
    e.stopPropagation();
    menuSourceRef.current = e.currentTarget as HTMLElement;
    setMenuServer(server);
    setMenuPos(clampMenuPosition(e.clientX, e.clientY, MENU_ESTIMATED_WIDTH, MENU_ESTIMATED_HEIGHT));
  };

  const isActive = (server: config.Connection) => {
    const session = sessions.find((s) => s.serverId === server.id && s.status !== 'closed');
    return session && session.id === activeSessionId;
  };

  const hasSession = (server: config.Connection) => sessions.some((s) => s.serverId === server.id && s.status !== 'closed');

  const getSaveFlowTokens = (server: config.Connection) => {
    if (saveFlowHighlights?.serverId !== server.id) {
      return { rowToken: null, nameToken: null, hostToken: null, usernameToken: null };
    }
    const fields = saveFlowHighlights.fields || {};
    return {
      rowToken: saveFlowHighlights.rowPulse || null,
      nameToken: fields.name || null,
      hostToken: fields.host || fields.port || fields.username || null,
      usernameToken: fields.username || null,
    };
  };

  const selectedSet = useMemo(() => new Set(selectedIds), [selectedIds]);
  const allGroupServerIds = useMemo(() => {
    const m: Record<string, string[]> = {};
    for (const s of servers) {
      const g = s.group || '';
      (m[g] = m[g] || []).push(s.id);
    }
    return m;
  }, [servers]);

  const flatItemsRef = useRef<FlatItem[] | null>(null);

  const handleServerClick = useCallback((server: config.Connection, flatIdx: number) => {
    if (!selectionMode || suppressClickRef.current) return;
    onSelectChange(server.id);
    lastClickedIndex.current = flatIdx;
  }, [selectionMode, onSelectChange]);

  const handleShiftClick = useCallback((server: config.Connection, flatIdx: number) => {
    if (!selectionMode || suppressClickRef.current || lastClickedIndex.current < 0 || !flatItemsRef.current) return;
    const flatItems = flatItemsRef.current;
    const start = Math.min(lastClickedIndex.current, flatIdx);
    const end = Math.max(lastClickedIndex.current, flatIdx);
    const serverIds: string[] = [];
    for (let i = start; i <= end; i++) {
      const item = flatItems[i];
      if (item && item.type === 'server') serverIds.push(item.server.id);
    }
    onSelectChange(serverIds);
    lastClickedIndex.current = flatIdx;
  }, [selectionMode, onSelectChange]);

  const handleGroupToggleSelect = useCallback((groupName: string) => {
    if (!selectionMode) return;
    const ids = allGroupServerIds[groupName] || [];
    if (ids.length === 0) return;
    const alreadyAllSelected = ids.every((id) => selectedSet.has(id));
    onSelectChange(ids.map((id) => ({ id, selected: !alreadyAllSelected })));
  }, [selectionMode, allGroupServerIds, selectedSet, onSelectChange]);

  const isGroupSelected = useCallback((groupName: string) => {
    const ids = allGroupServerIds[groupName] || [];
    return ids.length > 0 && ids.every((id) => selectedSet.has(id));
  }, [allGroupServerIds, selectedSet]);

  const isGroupPartiallySelected = useCallback((groupName: string) => {
    const ids = allGroupServerIds[groupName] || [];
    if (ids.length === 0) return false;
    const selectedCount = ids.filter((id) => selectedSet.has(id)).length;
    return selectedCount > 0 && selectedCount < ids.length;
  }, [allGroupServerIds, selectedSet]);

  const groupedServers = useMemo(() => {
    // 分组顺序 = 文件里首次出现的顺序（未分组同样参与排序）；组内顺序 = 文件里的数组顺序。
    // 用 Map 保序，避免纯数字组名被对象键排序影响。
    const groups = new Map<string, config.Connection[]>();
    for (const server of servers) {
      const group = server.group || '';
      if (!groups.has(group)) groups.set(group, []);
      groups.get(group)!.push(server);
    }
    return [...groups.entries()];
  }, [servers]);

  const existingGroups = useMemo(() => {
    const s = new Set<string>();
    for (const srv of servers) {
      if (srv.group) s.add(srv.group);
    }
    return [...s].sort((a, b) => a.localeCompare(b));
  }, [servers]);

  const toggleGroup = (g: string) => {
    if (suppressClickRef.current) return;
    setCollapsedGroups((prev) => {
      const next = new Set(prev);
      if (next.has(g)) next.delete(g);
      else next.add(g);
      return next;
    });
  };

  const openGroupHeaderMenu = (e: React.MouseEvent, groupName: string) => {
    if (!groupName || !onRenameGroup) return;
    e.preventDefault();
    e.stopPropagation();
    setMenuServer(null);
    setGroupMenu(false);
    setGroupHeaderMenu({ groupName, x: e.clientX, y: e.clientY });
  };

  const handleRenameGroupFromMenu = async () => {
    if (!groupHeaderMenu?.groupName || !onRenameGroup) return;
    const oldName = groupHeaderMenu.groupName;
    setGroupHeaderMenu(null);
    const newName = await onRenameGroup(oldName);
    if (!newName || newName === oldName) return;
    setCollapsedGroups((prev) => {
      if (!prev.has(oldName)) return prev;
      const next = new Set(prev);
      next.delete(oldName);
      next.add(newName);
      return next;
    });
  };

  // 分组头按钮换位置：转换成相邻分组的前/后落点，由上层写回 connections.json。
  const moveGroup = (g: string, dir: number) => {
    const names = groupedServers.map(([n]) => n);
    const idx = names.indexOf(g);
    const target = names[idx + dir];
    // 未分组组名是空串，不能当越界处理
    if (target === undefined) return;
    onReorderGroup?.(g, target, dir < 0 ? 'before' : 'after');
  };

  const flatItems = useMemo(() => {
    const items: FlatItem[] = [];
    for (const [groupName, groupServers] of groupedServers) {
      const collapsed = collapsedGroups.has(groupName);
      const showHeader = groupedServers.length > 1 || groupName !== '';
      if (showHeader) items.push({ type: 'header', groupName, count: groupServers.length, collapsed });
      if (!collapsed) {
        for (const server of groupServers) items.push({ type: 'server', server });
      }
    }
    return items;
  }, [groupedServers, collapsedGroups]);

  flatItemsRef.current = flatItems;

  return {
    menuServer,
    menuPos,
    groupHeaderMenu,
    setGroupHeaderMenu,
    groupMenu,
    setGroupMenu,
    menuSourceRef,
    submenuToggleRef,
    closeServerMenu,
    tryConnect,
    pointerSelectHandlers,
    connectedSessionMap,
    mask,
    getEditAnimationPayload,
    triggerEdit,
    handleContextMenu,
    isActive,
    hasSession,
    getSaveFlowTokens,
    selectedSet,
    allGroupServerIds,
    handleServerClick,
    handleShiftClick,
    handleGroupToggleSelect,
    isGroupSelected,
    isGroupPartiallySelected,
    existingGroups,
    toggleGroup,
    openGroupHeaderMenu,
    handleRenameGroupFromMenu,
    moveGroup,
    getServerDragProps,
    getGroupDragProps,
    groupDropLine,
    flatItems,
  };
}
