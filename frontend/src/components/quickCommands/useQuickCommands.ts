import { useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState, type Ref } from 'react';
import type React from 'react';
import * as AppGo from '../../../bindings/lumeterm/internal/wailsapp/app';
import { useTranslation } from '../../i18n.ts';
import { warnDev } from '../../utils/devLog';
import { resolveSessionLiveTerminalId } from '../../utils/sessionWorkspace.ts';
import {
  extractQuickCommandParams,
  fillQuickCommandParams,
  normalizeQuickCommandParamHistory,
  QUICK_COMMAND_PARAM_HISTORY_LIMIT,
  type QuickCommandParamHistory,
} from '../../utils/quickCommandParams.ts';
import {
  cloneAlongPath,
  loadCommands,
  resolvePath,
  saveCommands,
  saveCommandsLocal,
  type ContextMenuState,
  type QuickCommandDialogState,
  type QuickCommandDropTarget,
  type QuickCommandItem,
  type QuickCommandsHandle,
  type QuickCommandsProps,
} from './quickCommandTypes.ts';

const QUICK_COMMAND_DRAG_TYPE = 'application/x-lumeterm-quick-command';

export function useQuickCommands(
  props: QuickCommandsProps,
  ref: Ref<QuickCommandsHandle>,
) {
  const { sessionId, historySessionId, addToast, connectedSessions = [], onClose } = props;
  const { t } = useTranslation();

  const [commands, setCommands] = useState<QuickCommandItem[]>([]);
  const [selectedPath, setSelectedPath] = useState<string | null>(null);
  const [contextMenu, setContextMenu] = useState<ContextMenuState | null>(null);
  const [sendTarget, setSendTarget] = useState<'current' | 'all'>('current');
  const [showCmdBar, setShowCmdBar] = useState(
    () => localStorage.getItem('terminalQuickCmdBar') === 'true',
  );
  const [showCmdEditor, setShowCmdEditor] = useState(false);
  const [cmdEditorText, setCmdEditorText] = useState('');
  const [cmdEditorAddCR, setCmdEditorAddCR] = useState(true);
  const [cmdEditorClearAfterSend, setCmdEditorClearAfterSend] = useState(true);
  const [cmdEditorShowOpts, setCmdEditorShowOpts] = useState(false);

  const [dialog, setDialog] = useState<QuickCommandDialogState | null>(null);
  const [dlgName, setDlgName] = useState('');
  const [dlgCmd, setDlgCmd] = useState('');
  const [dlgAddCR, setDlgAddCR] = useState(true);

  const [paramHistory, setParamHistory] = useState<QuickCommandParamHistory>({});
  const [paramValues, setParamValues] = useState<Record<number, string>>({});
  const [historyDropdown, setHistoryDropdown] = useState<{ cmdKey: string; paramNum: number; left: number; top: number } | null>(null);
  const [historySearch, setHistorySearch] = useState('');
  const [searchText, setSearchText] = useState('');
  const [dropTarget, setDropTarget] = useState<QuickCommandDropTarget | null>(null);
  const [dirty, setDirty] = useState(false);
  const [confirmUnsaved, setConfirmUnsaved] = useState<{ close?: boolean; pendingPath?: string } | null>(null);
  const [editGroupName, setEditGroupName] = useState('');
  const [editCmdName, setEditCmdName] = useState('');
  const [editCmdText, setEditCmdText] = useState('');

  const dragSourceRef = useRef<{ path: string; list: QuickCommandItem[] } | null>(null);
  const savingRef = useRef(false);
  const mountedRef = useRef(true);
  const canReorder = !searchText && !dirty && !dialog;

  useEffect(() => {
    mountedRef.current = true;
    return () => { mountedRef.current = false; };
  }, []);

  useImperativeHandle(ref, () => ({
    isDirty: () => dirty,
    showCloseConfirm: () => setConfirmUnsaved({ close: true }),
  }));

  const parsePath = (path: string) => path.split('/').map(Number);
  const hasPathPrefix = (parts: number[], prefix: number[]) => prefix.every((value, index) => parts[index] === value);

  const adjustPathAfterSplice = (parts: number[], at: number[], delta: -1 | 1) => {
    const depth = at.length - 1;
    const firstAffected = at[depth] + (delta === -1 ? 1 : 0);
    if (parts[depth] >= firstAffected && hasPathPrefix(parts, at.slice(0, depth))) {
      const adjusted = [...parts];
      adjusted[depth] += delta;
      return adjusted;
    }
    return parts;
  };

  const save = async (list: QuickCommandItem[]) => {
    if (savingRef.current) return false;
    savingRef.current = true;
    try {
      if (!await saveCommands(list)) {
        addToast?.(t('保存失败'), 'error', 2000);
        return false;
      }
      setCommands(list);
      return true;
    } finally {
      savingRef.current = false;
    }
  };

  const getMovePath = (srcPath: string, { path, position }: QuickCommandDropTarget) => {
    if (srcPath === path || path?.startsWith(`${srcPath}/`)) return null;
    let insertion = [commands.length];
    if (path !== null) {
      const { item } = resolvePath(commands, path);
      if (!item || (position === 'inside' && item.type !== 'group')) return null;
      insertion = parsePath(path);
      if (position === 'inside') insertion.push(item.children?.length ?? 0);
      if (position === 'after') insertion[insertion.length - 1] += 1;
    }
    const movedParts = adjustPathAfterSplice(insertion, parsePath(srcPath), -1);
    return movedParts.join('/') === srcPath ? null : movedParts;
  };

  const moveItem = async (srcPath: string, target: QuickCommandDropTarget) => {
    if (!canReorder || savingRef.current) return null;
    const movedParts = getMovePath(srcPath, target);
    if (!movedParts) return null;

    const list = structuredClone(commands);
    const src = resolvePath(list, srcPath);
    if (!src.item) return null;
    const [moved] = src.parent.splice(src.idx, 1);
    const parentPath = movedParts.slice(0, -1).join('/');
    const group = parentPath ? resolvePath(list, parentPath).item : null;
    if (parentPath && group?.type !== 'group') return null;
    const destination = group ? (group.children ??= []) : list;
    destination.splice(movedParts[movedParts.length - 1], 0, moved);
    if (target.position === 'inside' && group) group.expanded = true;
    moved.last_modified = Date.now();
    if (!await save(list)) return null;

    const srcParts = parsePath(srcPath);
    const movedPath = movedParts.join('/');
    const remapPath = (path: string) => {
      if (path === srcPath || path.startsWith(`${srcPath}/`)) return movedPath + path.slice(srcPath.length);
      const afterRemoval = adjustPathAfterSplice(parsePath(path), srcParts, -1);
      return adjustPathAfterSplice(afterRemoval, movedParts, 1).join('/');
    };
    setSelectedPath((path) => path && remapPath(path));
    setContextMenu(null);
    return { movedPath, remapPath };
  };

  const clearDrag = () => {
    dragSourceRef.current = null;
    setDropTarget(null);
  };

  const dragItemProps = (path: string) => ({
    draggable: canReorder,
    onDragStart: (e: React.DragEvent<HTMLElement>) => {
      if (!canReorder || savingRef.current) { e.preventDefault(); return; }
      e.stopPropagation();
      e.dataTransfer.effectAllowed = 'move';
      e.dataTransfer.setData(QUICK_COMMAND_DRAG_TYPE, '1');
      dragSourceRef.current = { path, list: commands };
    },
    onDragEnd: (e: React.DragEvent<HTMLElement>) => { e.stopPropagation(); clearDrag(); },
  });

  const dropProps = (
    getTarget: (e: React.DragEvent<HTMLElement>, sourcePath: string) => QuickCommandDropTarget | null,
    onMove: (...args: Parameters<typeof moveItem>) => void = moveItem,
  ) => {
    const getDrop = (e: React.DragEvent<HTMLElement>) => {
      const source = dragSourceRef.current;
      if (!canReorder || savingRef.current || source?.list !== commands ||
        !e.dataTransfer.types.includes(QUICK_COMMAND_DRAG_TYPE)) return null;
      const target = getTarget(e, source.path);
      return target && getMovePath(source.path, target) ? { source, target } : null;
    };
    return {
      onDragOver: (e: React.DragEvent<HTMLElement>) => {
        const drop = getDrop(e);
        if (!drop) { setDropTarget(null); return; }
        const { target } = drop;
        e.preventDefault();
        e.stopPropagation();
        e.dataTransfer.dropEffect = 'move';
        setDropTarget((prev) => prev?.path === target.path && prev.position === target.position ? prev : target);
      },
      onDragLeave: (e: React.DragEvent<HTMLElement>) => {
        e.stopPropagation();
        if (!(e.relatedTarget instanceof Node) || !e.currentTarget.contains(e.relatedTarget)) setDropTarget(null);
      },
      onDrop: (e: React.DragEvent<HTMLElement>) => {
        const drop = getDrop(e);
        if (!drop) return;
        e.preventDefault();
        e.stopPropagation();
        clearDrag();
        onMove(drop.source.path, drop.target);
      },
    };
  };

  useEffect(() => {
    let cancelled = false;
    Promise.all([
      loadCommands(),
      (async () => {
        try {
          const raw = await AppGo.GetParamHistory();
          return normalizeQuickCommandParamHistory(JSON.parse(raw));
        } catch (_) {}
        return {};
      })(),
    ]).then(([data, hist]) => {
      if (cancelled) return;
      if (data.length > 0) setCommands(data);
      setParamHistory(hist);
      AppGo.SaveParamHistory(JSON.stringify(hist)).catch(() => {});
    });
    return () => { cancelled = true; };
  }, []);

  useEffect(() => {
    if (!selectedPath) return;
    const { item } = resolvePath(commands, selectedPath);
    if (!item) return;
    if (item.type === 'group') {
      setEditGroupName(item.name || '');
    } else if (!item.children) {
      setEditCmdName(item.name || '');
      setEditCmdText(item.command || '');
    }
  }, [selectedPath, commands]);

  const commandsRef = useRef(commands);
  const dirtyRef = useRef(dirty);
  commandsRef.current = commands;
  dirtyRef.current = dirty;
  useEffect(() => {
    return () => {
      if (dirtyRef.current && commandsRef.current.length > 0) {
        saveCommands(commandsRef.current);
      }
    };
  }, []);

  useEffect(() => {
    if (!historyDropdown) return;
    const handler = (e: MouseEvent) => {
      if ((e.target as HTMLElement).closest('[data-history-dropdown]')) return;
      setHistoryDropdown(null);
      setHistorySearch('');
    };
    document.addEventListener('click', handler, true);
    return () => document.removeEventListener('click', handler, true);
  }, [historyDropdown]);

  useEffect(() => {
    if (!showCmdEditor && cmdEditorShowOpts) setCmdEditorShowOpts(false);
  }, [showCmdEditor, cmdEditorShowOpts]);

  const commitCmdEdit = useCallback(() => {
    if (!selectedPath || dirty === false) return null;
    const sel = resolvePath(commands, selectedPath);
    if (!sel?.item || sel.item.children) return null;
    if (sel.item.name === editCmdName && sel.item.command === editCmdText) return null;
    const list = cloneAlongPath(commands, selectedPath);
    const r = resolvePath(list, selectedPath);
    r.parent[r.idx].name = editCmdName;
    r.parent[r.idx].command = editCmdText;
    r.parent[r.idx].last_modified = Date.now();
    setCommands(list);
    return list;
  }, [commands, selectedPath, editCmdName, editCmdText, dirty]);

  const selectItem = (path: string, list = commands, toggleGroup = false) => {
    const { item } = resolvePath(list, path);
    if (!item) return;
    setSelectedPath(path);
    if (item.type === 'group' && toggleGroup && !searchText && !savingRef.current) {
      const next = cloneAlongPath(list, path);
      const { parent, idx } = resolvePath(next, path);
      parent[idx].expanded = item.expanded === false;
      setCommands(next);
      saveCommandsLocal(next);
    }
    if (path === selectedPath && list === commands) return;
    const command = item.type === 'group' ? '' : item.command || '';
    const history = paramHistory[command];
    setParamValues(Object.fromEntries(extractQuickCommandParams(command).map(({ num }) => [num, history?.[num]?.[0] || ''])));
  };

  const handleMove = (path: string, direction: -1 | 1) => {
    const { idx } = resolvePath(commands, path);
    void moveItem(path, {
      path: path.replace(/\d+$/, String(idx + direction)),
      position: direction < 0 ? 'before' : 'after',
    });
  };

  const handleSelect = (path: string) => {
    if (path !== selectedPath) {
      commitCmdEdit();
      if (selectedPath && dirty) {
        setConfirmUnsaved({ pendingPath: path });
        return;
      }
      setDirty(false);
    }
    selectItem(path, commands, true);
    setContextMenu(null);
  };

  const handleConfirmSave = async () => {
    if (!confirmUnsaved) return;
    const { close, pendingPath } = confirmUnsaved;
    const list = commitCmdEdit() || commands;
    if (!await save(list)) return;
    setDirty(false);
    dirtyRef.current = false;
    setConfirmUnsaved(null);
    if (close) {
      onClose?.();
    } else if (pendingPath) {
      selectItem(pendingPath, list, true);
      setContextMenu(null);
    }
  };

  const handleConfirmDiscard = async () => {
    if (!confirmUnsaved) return;
    const isClose = confirmUnsaved.close;
    const path = confirmUnsaved.pendingPath;
    setConfirmUnsaved(null);
    setDirty(false);
    dirtyRef.current = false;
    if (isClose) {
      onClose?.();
    } else if (path) {
      const data = await loadCommands();
      if (!mountedRef.current) return;
      setCommands(data);
      selectItem(path, data, true);
      setContextMenu(null);
    }
  };

  const handleContextMenu = (e: React.MouseEvent, path: string, type: 'group' | 'command') => {
    setContextMenu({
      anchorX: e.clientX,
      anchorY: e.clientY,
      x: e.clientX,
      y: e.clientY,
      path,
      type,
    });
    selectItem(path);
  };

  const closeContextMenu = () => setContextMenu(null);

  const sendCommand = (cmd: string, values: Record<number, string>, addCR: boolean) => {
    const filled = fillQuickCommandParams(cmd, values);
    const finalCmd = addCR !== false ? `${filled}\r` : filled;

    if (Object.keys(values).length > 0) {
      const pHist: Record<string, Record<string, string[]>> = { ...paramHistory, [cmd]: { ...(paramHistory[cmd] || {}) } };
      Object.entries(values).forEach(([num, val]) => {
        if (!val) return;
        const arr = pHist[cmd][num] || [];
        const filtered = arr.filter((v) => v !== val);
        filtered.unshift(val);
        pHist[cmd][num] = filtered.slice(0, QUICK_COMMAND_PARAM_HISTORY_LIMIT);
      });
      setParamHistory(pHist);
      AppGo.SaveParamHistory(JSON.stringify(pHist)).catch(() => {});
    }

    const timestamp = new Date().toISOString();
    if (sendTarget === 'all' && connectedSessions.length > 0) {
      connectedSessions.forEach((s) => {
        // 根终端可能已被单独关闭，写入必须选该会话仍存活的终端
        const writeTarget = resolveSessionLiveTerminalId(s);
        if (!writeTarget) return;
        AppGo.WriteTerminal(writeTarget, finalCmd).catch((err) => {
          warnDev('WriteTerminal failed:', err);
        });
        window.dispatchEvent(new CustomEvent('terminal-scroll-to-bottom'));
        window.dispatchEvent(new CustomEvent('ssh-command-history', {
          detail: { sessionId: s.id, command: filled, time: timestamp, source: 'input' },
        }));
      });
      if (addToast) addToast(`${t('已发送到 ')}${connectedSessions.length}${t(' 个会话')}`, 'info', 2000);
    } else {
      AppGo.WriteTerminal(sessionId, finalCmd).catch((err) => {
        warnDev('WriteTerminal failed:', err);
      });
      window.dispatchEvent(new CustomEvent('terminal-scroll-to-bottom', { detail: { sessionId } }));
      window.dispatchEvent(new CustomEvent('ssh-command-history', {
        detail: { sessionId: historySessionId || sessionId, command: filled, time: timestamp, source: 'input' },
      }));
      if (addToast) addToast(t('已发送指令到终端'), 'info', 2000);
    }
  };

  const doExecute = (item: QuickCommandItem) => {
    if (!item?.command) return;
    sendCommand(item.command, paramValues, item.addCR !== false);
  };

  const openAddCmdDialog = (path: string | null) => {
    const targetGroupPath = path && resolvePath(commands, path).item?.type === 'group' ? path : '';
    setDialog({ type: 'add', targetGroupPath, sourceList: commands });
    setDlgName('');
    setDlgCmd('');
    setDlgAddCR(true);
  };

  const openEditCmdDialog = (path: string) => {
    const { item } = resolvePath(commands, path);
    if (!item || item.type === 'group') return;
    setDialog({
      type: 'edit',
      contextPath: path,
      targetGroupPath: path.split('/').slice(0, -1).join('/'),
      sourceList: commands,
    });
    setDlgName(item.name || '');
    setDlgCmd(item.command || '');
    setDlgAddCR(item.addCR !== false);
  };

  const doContextAction = async (action: 'addGroup' | 'addCmd' | 'edit' | 'editGroup' | 'delete' | 'execute') => {
    if (!contextMenu) return;
    const { path, type } = contextMenu;
    closeContextMenu();

    if (action === 'addGroup') {
      setDialog({ type: 'addGroup', contextPath: path, sourceList: commands });
      setDlgName('');
      setDlgCmd('');
      setDlgAddCR(true);
      return;
    }

    if (action === 'addCmd') {
      openAddCmdDialog(path);
      return;
    }

    if (action === 'edit' && type === 'command') {
      openEditCmdDialog(path);
      return;
    }

    if (action === 'editGroup' && type === 'group') {
      const { item } = resolvePath(commands, path);
      if (item?.type !== 'group') return;
      setDialog({ type: 'editGroup', contextPath: path, sourceList: commands });
      setDlgName(item.name || '');
      setDlgCmd('');
      setDlgAddCR(true);
      return;
    }

    if (action === 'delete') {
      if (savingRef.current) return;
      savingRef.current = true;
      try {
        const list = structuredClone(commands);
        const r = resolvePath(list, path);
        if (!r.item) return;
        r.parent.splice(r.idx, 1);
        await AppGo.SaveQuickCommands(JSON.stringify(list));
        window.dispatchEvent(new CustomEvent('quick-commands-changed'));
        setCommands(list);
        setSelectedPath(null);
        if (addToast) addToast(t('已删除'), 'success', 1500);
        const removed = parsePath(path);
        return (groupPath: string) => {
          if (groupPath === path || groupPath.startsWith(`${path}/`)) return removed.slice(0, -1).join('/') || null;
          return adjustPathAfterSplice(parsePath(groupPath), removed, -1).join('/');
        };
      } catch {
        const data = await loadCommands();
        if (data.length > 0) setCommands(data);
        if (addToast) addToast(t('删除失败'), 'error', 2000);
      } finally {
        savingRef.current = false;
      }
      return;
    }

    if (action === 'execute') {
      const { item } = resolvePath(commands, path);
      if (item && item.command) doExecute(item);
    }
  };

  const renameGroup = async (path: string, name: string) => {
    const nextName = name.trim();
    const { item } = resolvePath(commands, path);
    if (!nextName || item?.type !== 'group') return false;
    if (item.name === nextName) return true;
    const list = cloneAlongPath(commands, path);
    const { parent, idx } = resolvePath(list, path);
    parent[idx].name = nextName;
    parent[idx].last_modified = Date.now();
    return save(list);
  };

  const handleDlgSave = async () => {
    if (!dialog || !dlgName.trim()) return;
    if (dialog.sourceList !== commands) {
      addToast?.(t('保存失败'), 'error', 2000);
      return;
    }

    if (dialog.type === 'addGroup') {
      const list = structuredClone(commands);
      const group = dialog.contextPath ? resolvePath(list, dialog.contextPath).item : null;
      if (dialog.contextPath && group?.type !== 'group') return;
      const children = group ? (group.children ??= []) : list;
      children.push({ type: 'group', name: dlgName.trim(), expanded: true, children: [], last_modified: Date.now() });
      if (await save(list)) setDialog(null);
      return;
    }
    if (dialog.type === 'editGroup') {
      if (await renameGroup(dialog.contextPath, dlgName)) setDialog(null);
      return;
    }

    if (!dlgCmd.trim()) return;
    const list = structuredClone(commands);
    const { targetGroupPath } = dialog;
    const targetGroup = targetGroupPath ? resolvePath(list, targetGroupPath).item : null;
    if (targetGroupPath && targetGroup?.type !== 'group') {
      addToast?.(t('保存失败'), 'error', 2000);
      return;
    }
    const target = targetGroup ? (targetGroup.children ??= []) : list;
    const newItem: QuickCommandItem = { name: dlgName.trim(), command: dlgCmd.trim(), addCR: dlgAddCR, last_modified: Date.now() };

    if (dialog.type === 'add') {
      target.push(newItem);
      if (await save(list)) setDialog(null);
      return;
    }

    const { contextPath } = dialog;
    const { item, parent, idx } = resolvePath(list, contextPath);
    if (!item || item.type === 'group') return;
    const keepParams = contextPath === selectedPath && item.command === newItem.command;
    Object.assign(item, newItem);
    let nextPath = contextPath;
    let remapPath: ((path: string) => string) | undefined;
    if (target !== parent) {
      parent.splice(idx, 1);
      target.push(item);
      const removed = parsePath(contextPath);
      remapPath = (path) => adjustPathAfterSplice(parsePath(path), removed, -1).join('/');
      nextPath = targetGroupPath ? `${remapPath(targetGroupPath)}/${target.length - 1}` : String(target.length - 1);
    }

    if (!await save(list)) return;
    if (keepParams) setSelectedPath(nextPath);
    else selectItem(nextPath, list);
    setDirty(false);
    setDialog(null);
    return remapPath;
  };

  const sendEditorCommand = useCallback(() => {
    const cmd = cmdEditorText.replace(/\r\n?/g, '\n');
    const text = cmd.trim();
    if (!text) return;
    const finalCmd = cmdEditorAddCR ? (`${text}\r`) : text;
    const timestamp = new Date().toISOString();
    if (sendTarget === 'all' && connectedSessions.length > 0) {
      connectedSessions.forEach((s) => {
        // 根终端可能已被单独关闭，写入必须选该会话仍存活的终端
        const writeTarget = resolveSessionLiveTerminalId(s);
        if (!writeTarget) return;
        AppGo.WriteTerminal(writeTarget, finalCmd).catch((err) => {
          warnDev('WriteTerminal failed:', err);
        });
        window.dispatchEvent(new CustomEvent('terminal-scroll-to-bottom'));
        window.dispatchEvent(new CustomEvent('ssh-command-history', {
          detail: { sessionId: s.id, command: text, time: timestamp, source: 'input' },
        }));
      });
      if (addToast) addToast(`${t('已发送到 ')}${connectedSessions.length}${t(' 个会话')}`, 'info', 2000);
    } else {
      AppGo.WriteTerminal(sessionId, finalCmd).catch((err) => {
        warnDev('WriteTerminal failed:', err);
      });
      window.dispatchEvent(new CustomEvent('terminal-scroll-to-bottom', { detail: { sessionId } }));
      window.dispatchEvent(new CustomEvent('ssh-command-history', {
        detail: { sessionId: historySessionId || sessionId, command: text, time: timestamp, source: 'input' },
      }));
      if (addToast) addToast(t('已发送'), 'info', 1500);
    }
    if (cmdEditorClearAfterSend) setCmdEditorText('');
  }, [addToast, cmdEditorAddCR, cmdEditorClearAfterSend, cmdEditorText, connectedSessions, sendTarget, sessionId, historySessionId, t]);

  const selectedItem = useMemo(() => {
    if (!selectedPath) return null;
    const { item } = resolvePath(commands, selectedPath);
    return item;
  }, [selectedPath, commands]);

  return {
    t,
    commands,
    setCommands,
    selectedPath,
    setSelectedPath,
    selectedItem,
    contextMenu,
    setContextMenu,
    sendTarget,
    setSendTarget,
    showCmdBar,
    setShowCmdBar,
    showCmdEditor,
    setShowCmdEditor,
    cmdEditorText,
    setCmdEditorText,
    cmdEditorAddCR,
    setCmdEditorAddCR,
    cmdEditorClearAfterSend,
    setCmdEditorClearAfterSend,
    cmdEditorShowOpts,
    setCmdEditorShowOpts,
    dialog,
    setDialog,
    dlgName,
    setDlgName,
    dlgCmd,
    setDlgCmd,
    dlgAddCR,
    setDlgAddCR,
    paramHistory,
    setParamHistory,
    paramValues,
    setParamValues,
    historyDropdown,
    setHistoryDropdown,
    historySearch,
    setHistorySearch,
    searchText,
    setSearchText,
    canReorder,
    dropTarget,
    dirty,
    setDirty,
    confirmUnsaved,
    setConfirmUnsaved,
    editGroupName,
    setEditGroupName,
    editCmdName,
    setEditCmdName,
    editCmdText,
    setEditCmdText,
    clearDrag,
    dragItemProps,
    dropProps,
    moveItem,
    handleMove,
    handleSelect,
    handleConfirmSave,
    handleConfirmDiscard,
    handleContextMenu,
    closeContextMenu,
    doExecute,
    doContextAction,
    openAddCmdDialog,
    openEditCmdDialog,
    renameGroup,
    handleDlgSave,
    sendEditorCommand,
    save,
  };
}
