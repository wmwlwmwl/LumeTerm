import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type React from 'react';
import type * as config from '../../../bindings/lumeterm/internal/config/models';
import { clampMenuPosition } from '../../utils/menuPosition.ts';
import { resolveGroupDropPosition, type GroupBlock } from '../../utils/groupDrop.ts';
import { useTranslation } from '../../i18n.ts';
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

  const { t } = useTranslation();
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
  const dragCleanupRef = useRef<(() => void) | null>(null);
  const [dragging, setDragging] = useState<DragPayload | null>(null);
  const [dragOver, setDragOver] = useState<DragOverState | null>(null);
  const [groupDropLine, setGroupDropLine] = useState<{ top: number; left: number; width: number } | null>(null);

  const closeServerMenu = () => {
    setMenuServer(null);
    setGroupMenu(false);
  };

  const pointerGestureRef = useRef({ x: 0, y: 0, moved: false, active: false });
  const hideSensitiveRef = useRef(hideSensitive);
  hideSensitiveRef.current = hideSensitive;
  const applyGhostHostRef = useRef<(() => void) | null>(null);
  useEffect(() => {
    applyGhostHostRef.current?.();
  }, [hideSensitive]);

  useEffect(() => () => dragCleanupRef.current?.(), []);

  const tryConnect = useCallback((server: config.Connection) => {
    if (!server || typeof onConnect !== 'function') return;
    if (suppressClickRef.current) return;
    if (pointerGestureRef.current.moved) return;
    try {
      const sel = window.getSelection?.();
      if (sel && String(sel.toString() || '').trim()) return;
      sel?.removeAllRanges?.();
    } catch {}
    onConnect(server);
  }, [onConnect]);

  // 分组落点按整组区块（分组头到下一个分组头之间）判定，
  // 卡片间隙、首尾空白区域也能落点；首组整块算最前、末组整块算最后。
  const resolveGroupDropByPointer = useCallback((clientX: number, clientY: number) => {
    const headers = Array.from(document.querySelectorAll<HTMLElement>('[data-group-header]'))
      .filter((el) => el.getBoundingClientRect().height > 0);
    if (headers.length === 0) return null;
    const container = headers[0].parentElement;
    if (!container) return null;
    const containerRect = container.getBoundingClientRect();
    const boundsRect = (headers[0].closest('.hosts-scroll-area') ?? container).getBoundingClientRect();
    if (clientX < boundsRect.left || clientX > boundsRect.right || clientY < boundsRect.top || clientY > boundsRect.bottom) {
      return null;
    }
    const blocks: GroupBlock[] = headers.map((el, i) => ({
      groupName: el.dataset.groupHeader ?? '',
      top: el.getBoundingClientRect().top,
      bottom: i + 1 < headers.length ? headers[i + 1].getBoundingClientRect().top : containerRect.bottom,
    }));
    const resolved = resolveGroupDropPosition(blocks, clientY);
    if (!resolved) return null;
    return {
      groupName: resolved.groupName,
      position: resolved.position,
      line: { top: resolved.lineTop, left: containerRect.left, width: containerRect.width },
    };
  }, []);

  // 指针拖拽：卡片/行/分组头共用，跟随幽灵 + 插入线，松手才提交排序。
  const beginPointerDrag = useCallback((
    event: React.PointerEvent<Element>,
    payload: DragPayload,
  ) => {
    if (event.button !== 0) return;
    if (dragCleanupRef.current) return;
    const target = event.target as HTMLElement | null;
    if (target?.closest(INTERACTIVE_DRAG_SELECTOR)) return;
    const sourceEl = event.currentTarget as HTMLElement;
    const startX = event.clientX;
    const startY = event.clientY;
    const pointerId = event.pointerId;
    const scrollEl = sourceEl.closest<HTMLElement>('.hosts-scroll-area');
    pointerGestureRef.current = { x: startX, y: startY, moved: false, active: true };

    let started = false;
    let ghost: HTMLElement | null = null;
    let ghostHostEl: HTMLElement | null = null;
    let ghostRawHost = '';
    let lastX = startX;
    let lastY = startY;
    let rafId = 0;
    let currentOver: DragOverState | null = null;

    function applyGhostHost() {
      if (!ghostHostEl) return;
      ghostHostEl.textContent = hideSensitiveRef.current ? ghostRawHost.replace(/[^@.:/\s-]/g, '*') : ghostRawHost;
    }
    applyGhostHostRef.current = applyGhostHost;

    function createGhost(): HTMLElement {
      const chip = document.createElement('div');
      chip.className = 'server-drag-ghost server-drag-chip';
      const nameEl = document.createElement('span');
      nameEl.className = 'server-drag-chip-name';
      if (payload.type === 'server') {
        const server = servers.find((item) => item.id === payload.id);
        const name = server?.name || server?.host || '';
        ghostRawHost = server ? `${server.username}@${server.host}` : '';
        nameEl.textContent = name;
        ghostHostEl = document.createElement('span');
        ghostHostEl.className = 'server-drag-chip-host';
        applyGhostHost();
        chip.append(nameEl, ghostHostEl);
      } else {
        nameEl.textContent = payload.id || t('未分组');
        chip.appendChild(nameEl);
      }
      chip.style.position = 'fixed';
      chip.style.pointerEvents = 'none';
      document.body.appendChild(chip);
      return chip;
    }

    function updateGhost() {
      if (!ghost) return;
      applyGhostHost();
      const rect = ghost.getBoundingClientRect();
      const left = lastX + 14 + rect.width > window.innerWidth ? lastX - rect.width - 14 : lastX + 14;
      const top = lastY + 14 + rect.height > window.innerHeight ? lastY - rect.height - 14 : lastY + 14;
      ghost.style.left = `${Math.max(0, left)}px`;
      ghost.style.top = `${Math.max(0, top)}px`;
    }

    function resolveDropAt(x: number, y: number) {
      if (payload.type === 'group') {
        const geo = resolveGroupDropByPointer(x, y);
        const valid = geo && geo.groupName !== payload.id ? geo : null;
        setDragOver((prev) => (prev === null ? prev : null));
        setGroupDropLine((prev) => {
          if (!valid) return prev === null ? prev : null;
          return prev && prev.top === valid.line.top && prev.left === valid.line.left && prev.width === valid.line.width
            ? prev
            : valid.line;
        });
        return;
      }
      const el = document.elementFromPoint(x, y) as HTMLElement | null;
      const groupHeader = el?.closest<HTMLElement>('[data-group-header]');
      if (groupHeader) {
        const groupName = groupHeader.dataset.groupHeader ?? '';
        if (groupName === payload.group) {
          currentOver = null;
          setDragOver((prev) => (prev === null ? prev : null));
          return;
        }
        currentOver = { type: 'group', id: groupName, position: 'after' };
        setDragOver((prev) => (prev && prev.type === 'group' && prev.id === groupName ? prev : currentOver));
        return;
      }
      const serverEl = el?.closest<HTMLElement>('[data-server-drop-id]');
      if (serverEl) {
        const id = serverEl.dataset.serverDropId || '';
        if (id === payload.id) {
          currentOver = null;
          setDragOver((prev) => (prev === null ? prev : null));
          return;
        }
        const rect = serverEl.getBoundingClientRect();
        const position: ReorderPosition = y < rect.top + rect.height / 2 ? 'before' : 'after';
        currentOver = { type: 'server', id, position };
        setDragOver((prev) => (
          prev && prev.type === 'server' && prev.id === id && prev.position === position ? prev : currentOver
        ));
        return;
      }
      currentOver = null;
      setDragOver((prev) => (prev === null ? prev : null));
    }

    function autoScroll() {
      if (!started) return;
      if (scrollEl) {
        const rect = scrollEl.getBoundingClientRect();
        if (lastX >= rect.left && lastX <= rect.right) {
          const edge = 48;
          let delta = 0;
          if (lastY < rect.top + edge) delta = -Math.ceil(((rect.top + edge - lastY) / edge) * 14);
          else if (lastY > rect.bottom - edge) delta = Math.ceil(((lastY - (rect.bottom - edge)) / edge) * 14);
          if (delta !== 0) {
            scrollEl.scrollTop += delta;
            resolveDropAt(lastX, lastY);
          }
        }
      }
      rafId = window.requestAnimationFrame(autoScroll);
    }

    function swallowNextClick() {
      const swallowClick = (clickEvent: MouseEvent) => {
        clickEvent.preventDefault();
        clickEvent.stopPropagation();
      };
      window.addEventListener('click', swallowClick, true);
      window.setTimeout(() => window.removeEventListener('click', swallowClick, true), 0);
    }

    function cleanup() {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      window.removeEventListener('pointercancel', onPointerCancel);
      window.removeEventListener('blur', onBlur);
      window.removeEventListener('keydown', onKeyDown);
      window.cancelAnimationFrame(rafId);
      ghost?.remove();
      ghost = null;
      ghostHostEl = null;
      applyGhostHostRef.current = null;
      document.body.classList.remove('server-dragging');
      activeDragRef.current = null;
      pointerGestureRef.current.active = false;
      suppressClickRef.current = false;
      setDragging(null);
      setDragOver(null);
      setGroupDropLine(null);
      dragCleanupRef.current = null;
    }

    function onMove(moveEvent: PointerEvent) {
      if (moveEvent.pointerId !== pointerId) return;
      lastX = moveEvent.clientX;
      lastY = moveEvent.clientY;
      if (!started) {
        if (Math.hypot(lastX - startX, lastY - startY) < DRAG_SELECT_THRESHOLD_PX) return;
        started = true;
        pointerGestureRef.current.moved = true;
        suppressClickRef.current = true;
        activeDragRef.current = payload;
        setDragging(payload);
        document.body.classList.add('server-dragging');
        ghost = createGhost();
        rafId = window.requestAnimationFrame(autoScroll);
      }
      updateGhost();
      resolveDropAt(lastX, lastY);
    }

    function onUp(upEvent: PointerEvent) {
      if (upEvent.pointerId !== pointerId) return;
      const wasDragging = started;
      if (wasDragging) {
        if (payload.type === 'group') {
          const geo = resolveGroupDropByPointer(lastX, lastY);
          if (geo && geo.groupName !== payload.id) {
            onReorderGroup?.(payload.id, geo.groupName, geo.position);
          }
        } else {
          resolveDropAt(lastX, lastY);
          if (currentOver) {
            if (currentOver.type === 'group') {
              onMoveServerToGroup?.(payload.id, currentOver.id);
            } else {
              onReorderServer?.(payload.id, currentOver.id, currentOver.position);
            }
          }
        }
      }
      cleanup();
      if (wasDragging) swallowNextClick();
    }

    function onPointerCancel(cancelEvent: PointerEvent) {
      if (cancelEvent.pointerId !== pointerId) return;
      cleanup();
    }

    function onBlur() {
      cleanup();
    }

    function onKeyDown(keyEvent: KeyboardEvent) {
      if (keyEvent.key === 'Escape' && started) {
        keyEvent.preventDefault();
        cleanup();
        suppressClickRef.current = true;
        const onRelease = (releaseEvent: PointerEvent) => {
          if (releaseEvent.pointerId !== pointerId) return;
          window.removeEventListener('pointerup', onRelease);
          window.removeEventListener('pointercancel', onRelease);
          window.removeEventListener('blur', onReleaseBlur);
          swallowNextClick();
          window.setTimeout(() => { suppressClickRef.current = false; }, 0);
        };
        const onReleaseBlur = () => {
          window.removeEventListener('pointerup', onRelease);
          window.removeEventListener('pointercancel', onRelease);
          window.removeEventListener('blur', onReleaseBlur);
          suppressClickRef.current = false;
        };
        window.addEventListener('pointerup', onRelease);
        window.addEventListener('pointercancel', onRelease);
        window.addEventListener('blur', onReleaseBlur);
      }
    }

    dragCleanupRef.current = cleanup;
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onPointerCancel);
    window.addEventListener('blur', onBlur);
    window.addEventListener('keydown', onKeyDown);
  }, [onMoveServerToGroup, onReorderGroup, onReorderServer, resolveGroupDropByPointer, servers, t]);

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
    const classes: string[] = [];
    if (dragging?.type === 'server' && dragging.id === server.id) classes.push('dragging');
    if (dragOver?.type === 'server' && dragOver.id === server.id) classes.push(`drag-over-${dragOver.position}`);
    return {
      className: classes.join(' '),
      tabIndex: 0,
      'aria-keyshortcuts': 'Alt+ArrowUp Alt+ArrowDown',
      onKeyDown: (e) => handleServerKeyDown(e, server),
      onPointerDown: (e) => beginPointerDrag(e, { type: 'server', id: server.id, group: server.group || '' }),
    };
  }, [beginPointerDrag, dragging, dragOver, handleServerKeyDown, selectionMode]);

  const serverDragProps = useMemo(() => {
    const map = new Map<string, ServerDragProps>();
    for (const server of servers) map.set(server.id, getServerDragProps(server));
    return map;
  }, [servers, getServerDragProps]);

  const getGroupDragProps = useCallback((groupName: string): ServerDragProps => {
    const classes: string[] = [];
    if (dragging?.type === 'server' && dragOver?.type === 'group' && dragOver.id === groupName) {
      classes.push('drag-over-group');
    }
    if (dragging?.type === 'group' && dragging.id === groupName) classes.push('dragging');
    return {
      className: classes.join(' '),
      onPointerDown: (e) => beginPointerDrag(e, { type: 'group', id: groupName, group: groupName }),
    };
  }, [beginPointerDrag, dragging, dragOver]);

  const connectedSessionMap = useMemo(() => {
    const m = new Map<string, (typeof sessions)[number]>();
    sessions.forEach((s) => {
      if (s.status === 'connected') m.set(s.serverId || '', s);
    });
    return m;
  }, [sessions]);

  const mask = useCallback((text: string) => (hideSensitive ? String(text || '').replace(/[^@.:/\s-]/g, '*') : text), [hideSensitive]);

  const getEditAnimationPayload = useCallback((server: config.Connection, sourceRoot: HTMLElement | null) => {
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
  }, [hideSensitive, mask]);

  const triggerEdit = useCallback((server: config.Connection, sourceRoot: HTMLElement | null) => {
    onEdit(server, getEditAnimationPayload(server, sourceRoot));
  }, [onEdit, getEditAnimationPayload]);

  const handleContextMenu = useCallback((e: React.MouseEvent, server: config.Connection) => {
    e.preventDefault();
    e.stopPropagation();
    menuSourceRef.current = e.currentTarget as HTMLElement;
    setMenuServer(server);
    setMenuPos(clampMenuPosition(e.clientX, e.clientY, MENU_ESTIMATED_WIDTH, MENU_ESTIMATED_HEIGHT));
  }, []);

  const { connectedServerIds, activeServerId } = useMemo(() => {
    const connected = new Set<string>();
    let activeId: string | null = null;
    for (const s of sessions) {
      if (!s.serverId || s.status === 'closed') continue;
      connected.add(s.serverId);
      if (s.id === activeSessionId) activeId = s.serverId;
    }
    return { connectedServerIds: connected, activeServerId: activeId };
  }, [sessions, activeSessionId]);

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
    connectedSessionMap,
    mask,
    getEditAnimationPayload,
    triggerEdit,
    handleContextMenu,
    connectedServerIds,
    activeServerId,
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
    serverDragProps,
    getGroupDragProps,
    groupDropLine,
    flatItems,
  };
}
