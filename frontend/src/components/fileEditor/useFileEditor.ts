import { useCallback, useEffect, useRef, useState } from 'react';
import type React from 'react';
import { useTranslation } from '../../i18n.ts';
import { useEditorWordWrap } from '../../utils/editorWordWrap.ts';
import type { MonacoCursorPosition, MonacoEditorActions, MonacoEditorStats } from './MonacoFileEditor.tsx';
import {
  clampEditorFontSize,
  readEditorFontSize,
  readPreferredExternalApp,
  writeEditorFontSize,
  type FileEditorProps,
} from './fileEditorTypes.ts';

export function useFileEditor(props: FileEditorProps) {
  const {
    files,
    activePath,
    onSave,
    onCloseFile,
    onCloseAll,
    mode = 'modal',
    splitPosition = 'right',
    isActive = true,
  } = props;

  const { t } = useTranslation();
  const wordWrapEnabled = useEditorWordWrap();

  const [editedContents, setEditedContents] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);
  const [minimized, setMinimized] = useState(false);
  const [preferredExternalApp, setPreferredExternalApp] = useState(() => readPreferredExternalApp());
  const [fontSize, setFontSize] = useState(readEditorFontSize);
  const [cursorPos, setCursorPos] = useState<MonacoCursorPosition>({ line: 1, column: 1 });
  const [dirtyPaths, setDirtyPaths] = useState<Set<string>>(() => new Set());
  const [stats, setStats] = useState({ lineCount: 0, byteSize: 0 });
  const editorActionsRef = useRef<MonacoEditorActions | null>(null);

  useEffect(() => {
    const refreshPreferred = () => setPreferredExternalApp(readPreferredExternalApp());
    window.addEventListener('storage', refreshPreferred);
    window.addEventListener('focus', refreshPreferred);
    return () => {
      window.removeEventListener('storage', refreshPreferred);
      window.removeEventListener('focus', refreshPreferred);
    };
  }, []);

  // 打开文件时自动恢复：仅在激活文件变化时恢复（依赖里不含 minimized，
  // 否则点击最小化的瞬间就会立刻被恢复，导致无法最小化）
  useEffect(() => {
    if (minimized && activePath) setMinimized(false);
    setCursorPos({ line: 1, column: 1 });
  }, [activePath]);

  const activeFile = files.find((f) => f.path === activePath) || files[0];
  const activeFilePathRef = useRef<string | undefined>(activeFile?.path);
  activeFilePathRef.current = activeFile?.path;

  const [popupPos, setPopupPos] = useState<{ x: number; y: number; w: number; h: number }>(() => {
    const saved = localStorage.getItem('fileEditorPopupPos');
    if (saved) {
      try {
        const parsed = JSON.parse(saved);
        if (parsed && typeof parsed.x === 'number' && typeof parsed.y === 'number' && typeof parsed.w === 'number' && typeof parsed.h === 'number') {
          return parsed as { x: number; y: number; w: number; h: number };
        }
      } catch (_) { /* 忽略损坏的持久化位置 */ }
    }
    return { x: window.innerWidth - 660, y: 60, w: 620, h: 500 };
  });

  const popupPosRef = useRef(popupPos);
  const isDraggingRef = useRef(false);
  const dragStartRef = useRef({ x: 0, y: 0, px: 0, py: 0 });

  useEffect(() => {
    popupPosRef.current = popupPos;
  }, [popupPos]);

  const currentContent = activeFile
    ? (editedContents[activeFile.path] !== undefined ? editedContents[activeFile.path] : activeFile.content)
    : '';

  const isModified = activeFile ? dirtyPaths.has(activeFile.path) : false;

  const handleChange = useCallback((value: string) => {
    if (!activeFile) return;
    setEditedContents((prev) => ({ ...prev, [activeFile.path]: value }));
  }, [activeFile]);

  const handleDirtyChange = useCallback((path: string, dirty: boolean) => {
    setDirtyPaths((prev) => {
      if (prev.has(path) === dirty) return prev;
      const next = new Set(prev);
      if (dirty) next.add(path);
      else next.delete(path);
      return next;
    });
  }, []);

  const handleStatsChange = useCallback((path: string, next: MonacoEditorStats) => {
    if (activeFilePathRef.current !== path) return;
    setStats((prev) => {
      const lineCount = next.lineCount ?? prev.lineCount;
      const byteSize = next.byteSize ?? prev.byteSize;
      if (lineCount === prev.lineCount && byteSize === prev.byteSize) return prev;
      return { lineCount, byteSize };
    });
  }, []);

  const adjustFontSize = useCallback((delta: number) => {
    setFontSize((prev) => {
      const next = clampEditorFontSize(prev + delta);
      writeEditorFontSize(next);
      return next;
    });
  }, []);

  const runEditorAction = useCallback((action: 'find' | 'replace' | 'gotoLine') => {
    editorActionsRef.current?.[action]();
  }, []);

  const handleSave = useCallback(async () => {
    if (!activeFile || !isModified) return;
    const path = activeFile.path;
    // 保存取 Monaco 最新内容，避免依赖可能滞后的 editedContents
    const content = editorActionsRef.current?.getValue() ?? currentContent;
    setSaving(true);
    try {
      await onSave(path, content);
      setEditedContents((prev) => {
        const next = { ...prev };
        delete next[path];
        return next;
      });
      setDirtyPaths((prev) => {
        if (!prev.has(path)) return prev;
        const next = new Set(prev);
        next.delete(path);
        return next;
      });
      editorActionsRef.current?.markClean();
    } finally {
      setSaving(false);
    }
  }, [activeFile, isModified, currentContent, onSave]);

  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      // 隐藏会话（其他终端）也会挂载 FileEditor，不能响应全局保存
      if (!isActive) return;
      if (!(e.ctrlKey || e.metaKey) || e.key !== 's') return;
      if (!isModified || saving) return;
      e.preventDefault();
      handleSave();
    };
    window.addEventListener('keydown', handler);
    return () => window.removeEventListener('keydown', handler);
  }, [isActive, isModified, saving, handleSave]);

  const closeFileWithConfirm = async (path: string) => {
    if (dirtyPaths.has(path)) {
      const ok = await window.lumeDialog?.confirm(t('文件有未保存的修改，确定关闭？'));
      if (!ok) return;
    }
    setEditedContents((prev) => {
      const next = { ...prev };
      delete next[path];
      return next;
    });
    setDirtyPaths((prev) => {
      if (!prev.has(path)) return prev;
      const next = new Set(prev);
      next.delete(path);
      return next;
    });
    onCloseFile(path);
  };

  const handleCloseAllEditors = async () => {
    if (dirtyPaths.size > 0 && !(await window.lumeDialog?.confirm(t('有文件未保存，确定全部关闭？')))) return;
    setEditedContents({});
    setDirtyPaths(new Set());
    onCloseAll();
  };

  const startPopupDrag = (e: React.MouseEvent) => {
    if (e.button !== 0) return;
    isDraggingRef.current = true;
    dragStartRef.current = { x: e.clientX, y: e.clientY, px: popupPosRef.current.x, py: popupPosRef.current.y };
    document.body.style.userSelect = 'none';

    const onMove = (ev: MouseEvent) => {
      if (!isDraggingRef.current) return;
      const dx = ev.clientX - dragStartRef.current.x;
      const dy = ev.clientY - dragStartRef.current.y;
      const next = {
        ...popupPosRef.current,
        x: Math.max(0, Math.min(window.innerWidth - 200, dragStartRef.current.px + dx)),
        y: Math.max(40, Math.min(window.innerHeight - 100, dragStartRef.current.py + dy)),
      };
      setPopupPos(next);
    };

    const onUp = () => {
      isDraggingRef.current = false;
      document.body.style.userSelect = '';
      localStorage.setItem('fileEditorPopupPos', JSON.stringify(popupPosRef.current));
      window.removeEventListener('mousemove', onMove);
      window.removeEventListener('mouseup', onUp);
    };

    window.addEventListener('mousemove', onMove);
    window.addEventListener('mouseup', onUp);
  };

  const startPopupResize = (dir: string) => (e: React.MouseEvent) => {
    e.stopPropagation();
    if (e.button !== 0) return;
    isDraggingRef.current = true;
    const startX = e.clientX;
    const startY = e.clientY;
    const start = { ...popupPosRef.current };
    const MIN_W = 320;
    const MIN_H = 200;
    document.body.style.userSelect = 'none';

    const onMove = (ev: MouseEvent) => {
      const dx = ev.clientX - startX;
      const dy = ev.clientY - startY;
      let { x, y, w, h } = start;
      if (dir.includes('e')) w = Math.max(MIN_W, Math.min(window.innerWidth - start.x, start.w + dx));
      if (dir.includes('s')) h = Math.max(MIN_H, Math.min(window.innerHeight - start.y, start.h + dy));
      if (dir.includes('w')) {
        w = Math.max(MIN_W, Math.min(start.x + start.w, start.w - dx));
        x = start.x + start.w - w;
      }
      if (dir.includes('n')) {
        h = Math.max(MIN_H, Math.min(start.y + start.h - 40, start.h - dy));
        y = start.y + start.h - h;
      }
      setPopupPos({ x, y, w, h });
    };

    const onUp = () => {
      isDraggingRef.current = false;
      document.body.style.userSelect = '';
      localStorage.setItem('fileEditorPopupPos', JSON.stringify(popupPosRef.current));
      window.removeEventListener('mousemove', onMove);
      window.removeEventListener('mouseup', onUp);
    };

    window.addEventListener('mousemove', onMove);
    window.addEventListener('mouseup', onUp);
  };

  const ext = activeFile ? (activeFile.name.split('.').pop() || '').toLowerCase() : '';

  useEffect(() => {
    const host = document.getElementById('editor-split-host');
    const container = document.getElementById('session-editor-container');
    if (!host || !container) return;
    if (!isActive || mode !== 'split') return;

    const resizer = document.getElementById('editor-split-resizer');
    const mainContent = document.getElementById('editor-main-content');
    if (resizer) {
      resizer.style.display = '';
      resizer.classList.remove('hotzone-left', 'hotzone-right');
      resizer.classList.add(splitPosition === 'left' ? 'hotzone-left' : 'hotzone-right');
    }
    if (splitPosition === 'left') {
      host.style.order = '0';
      if (resizer) resizer.style.order = '1';
      if (mainContent) mainContent.style.order = '2';
    } else {
      if (mainContent) mainContent.style.order = '0';
      if (resizer) resizer.style.order = '1';
      host.style.order = '2';
    }

    if (splitPosition === 'bottom') {
      container.style.flexDirection = 'column';
      host.style.width = '100%';
      host.style.height = '50%';
      host.style.minWidth = '0px';
      host.style.maxWidth = 'none';
      host.style.minHeight = '200px';
      host.style.maxHeight = '70%';
      host.style.borderTop = '1px solid var(--border)';
      host.style.borderLeft = 'none';
      host.style.borderRight = 'none';
      host.style.order = '2';
    } else {
      container.style.flexDirection = 'row';
      host.style.width = '50%';
      host.style.height = '100%';
      host.style.minWidth = '320px';
      host.style.maxWidth = '70%';
      host.style.minHeight = '0px';
      host.style.maxHeight = 'none';
      host.style.borderTop = 'none';
      host.style.borderLeft = splitPosition === 'right' ? '1px solid var(--border)' : 'none';
      host.style.borderRight = splitPosition === 'left' ? '1px solid var(--border)' : 'none';
      host.style.order = splitPosition === 'left' ? '0' : '2';
    }

    // editor-split-host 由本组件独占：卸载/失活时无条件归零（传输队列为
    // 独立浮动面板，不再依赖本 host），避免切终端时 host 宽度残留导致
    // 编辑器“不见了”或切回后无法恢复
    return () => {
      const nextResizer = document.getElementById('editor-split-resizer');
      const nextMainContent = document.getElementById('editor-main-content');
      if (nextResizer) nextResizer.style.display = 'none';
      if (nextMainContent) nextMainContent.style.order = '1';
      container.style.flexDirection = 'row';
      host.style.width = '0px';
      host.style.height = '100%';
      host.style.minWidth = '0px';
      host.style.maxWidth = '0px';
      host.style.minHeight = '0px';
      host.style.maxHeight = '0px';
      host.style.borderLeft = 'none';
      host.style.borderRight = 'none';
      host.style.borderTop = 'none';
      host.style.order = '2';
    };
  }, [mode, splitPosition, isActive]);

  return {
    t,
    saving,
    minimized,
    setMinimized,
    preferredExternalApp,
    setPreferredExternalApp,
    activeFile,
    currentContent,
    isModified,
    stats,
    dirtyPaths,
    handleDirtyChange,
    handleStatsChange,
    handleChange,
    handleSave,
    closeFileWithConfirm,
    handleCloseAllEditors,
    popupPos,
    startPopupDrag,
    startPopupResize,
    ext,
    fontSize,
    adjustFontSize,
    cursorPos,
    setCursorPos,
    editorActionsRef,
    runEditorAction,
    wordWrapEnabled,
  };
}
