import { useCallback, useEffect, useRef } from 'react';
import type React from 'react';
import {
  monaco,
  ensureMonacoConfigured,
  resolveLanguageFromPath,
  resolveMonacoThemeName,
} from '../../utils/monacoSetup.ts';
import { computeTooltipPosition } from './tooltipPosition.ts';

export interface MonacoEditorActions {
  find: () => void;
  replace: () => void;
  gotoLine: () => void;
  getValue: () => string;
  markClean: () => void;
}

export interface MonacoCursorPosition {
  line: number;
  column: number;
}

export interface MonacoEditorStats {
  lineCount?: number;
  byteSize?: number;
}

interface MonacoFileEditorProps {
  path: string;
  value: string;
  openPaths: string[];
  dirtyPaths: ReadonlySet<string>;
  fontSize: number;
  wordWrap: boolean;
  onChange: (value: string) => void;
  onCursorChange: (position: MonacoCursorPosition) => void;
  onDirtyChange: (path: string, dirty: boolean) => void;
  onStatsChange: (path: string, stats: MonacoEditorStats) => void;
  actionsRef: React.MutableRefObject<MonacoEditorActions | null>;
}

// 本模块依赖入口先执行 ensureMonacoNls()（见 FileManagerOverlays），
// 保证 Monaco 文案语言在模块求值前就绪；不要直接静态引用本模块。
ensureMonacoConfigured();

function toModelUri(path: string, instanceId: string) {
  const encoded = String(path || '').replace(/\\/g, '/').split('/').filter(Boolean).map(encodeURIComponent).join('/');
  return monaco.Uri.parse(`lumin-file://${instanceId}/${encoded}`);
}

export function MonacoFileEditor({
  path,
  value,
  openPaths,
  dirtyPaths,
  fontSize,
  wordWrap,
  onChange,
  onCursorChange,
  onDirtyChange,
  onStatsChange,
  actionsRef,
}: MonacoFileEditorProps) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const instanceIdRef = useRef(`editor-${Math.random().toString(36).slice(2)}`);
  const editorRef = useRef<monaco.editor.IStandaloneCodeEditor | null>(null);
  const modelsRef = useRef<Map<string, monaco.editor.ITextModel>>(new Map());
  const viewStatesRef = useRef<Map<string, monaco.editor.ICodeEditorViewState | null>>(new Map());
  const currentModelPathRef = useRef(path);
  const onChangeRef = useRef(onChange);
  const onCursorChangeRef = useRef(onCursorChange);
  const onDirtyChangeRef = useRef(onDirtyChange);
  const onStatsChangeRef = useRef(onStatsChange);
  const dirtyPathsRef = useRef(dirtyPaths);
  const pathRef = useRef(path);
  const valueRef = useRef(value);
  const lastValueRef = useRef(value);
  const cleanVersionsRef = useRef<Map<string, number>>(new Map());
  const dirtyStateRef = useRef<Map<string, boolean>>(new Map());
  const lineCountsRef = useRef<Map<string, number>>(new Map());
  const statsTimerRef = useRef(0);
  const syncingRef = useRef(false);

  onChangeRef.current = onChange;
  onCursorChangeRef.current = onCursorChange;
  onDirtyChangeRef.current = onDirtyChange;
  onStatsChangeRef.current = onStatsChange;
  dirtyPathsRef.current = dirtyPaths;
  pathRef.current = path;
  valueRef.current = value;

  const emitLineCount = (filePath: string, model: monaco.editor.ITextModel) => {
    const lineCount = model.getLineCount();
    if (lineCountsRef.current.get(filePath) === lineCount) return;
    lineCountsRef.current.set(filePath, lineCount);
    onStatsChangeRef.current(filePath, { lineCount });
  };

  const emitByteSize = (filePath: string, model: monaco.editor.ITextModel) => {
    if (model.isDisposed()) return;
    onStatsChangeRef.current(filePath, { byteSize: new Blob([model.getValue()]).size });
  };

  const scheduleByteSize = (filePath: string, model: monaco.editor.ITextModel) => {
    if (statsTimerRef.current) window.clearTimeout(statsTimerRef.current);
    statsTimerRef.current = window.setTimeout(() => {
      statsTimerRef.current = 0;
      emitByteSize(filePath, model);
    }, 250);
  };

  const getOrCreateModel = useCallback((filePath: string, content: string) => {
    const models = modelsRef.current;
    let model = models.get(filePath);
    if (!model || model.isDisposed()) {
      model = monaco.editor.createModel(content, resolveLanguageFromPath(filePath), toModelUri(filePath, instanceIdRef.current));
      models.set(filePath, model);
      const initialDirty = dirtyPathsRef.current.has(filePath);
      cleanVersionsRef.current.set(filePath, initialDirty ? -1 : model.getAlternativeVersionId());
      dirtyStateRef.current.set(filePath, initialDirty);
    }
    return model;
  }, []);

  // 创建 Monaco 实例（仅一次）
  useEffect(() => {
    const host = hostRef.current;
    if (!host) return undefined;

    const model = getOrCreateModel(pathRef.current, valueRef.current);
    const editor = monaco.editor.create(host, {
      model,
      theme: resolveMonacoThemeName(),
      automaticLayout: true,
      fontSize,
      lineHeight: Math.round(fontSize * 1.6),
      fontFamily: 'var(--font-mono)',
      wordWrap: wordWrap ? 'on' : 'off',
      minimap: { enabled: false },
      scrollBeyondLastLine: false,
      smoothScrolling: true,
      cursorBlinking: 'smooth',
      cursorSmoothCaretAnimation: 'on',
      renderLineHighlight: 'all',
      occurrencesHighlight: 'singleFile',
      selectionHighlight: true,
      bracketPairColorization: { enabled: true },
      guides: { indentation: true, bracketPairs: true },
      folding: true,
      showFoldingControls: 'mouseover',
      detectIndentation: true,
      tabSize: 4,
      padding: { top: 6, bottom: 6 },
      stickyScroll: { enabled: false },
      contextmenu: true,
      largeFileOptimizations: true,
      ariaLabel: pathRef.current,
    });
    editorRef.current = editor;
    actionsRef.current = {
      // 先聚焦再执行：跳转行依赖 ICodeEditorService 的“最后聚焦编辑器”，
      // 点击工具栏按钮后焦点已离开编辑器，不先 focus 会导致快速输入框无法弹出
      find: () => { editor.focus(); void editor.getAction('actions.find')?.run(); },
      replace: () => { editor.focus(); void editor.getAction('editor.action.startFindReplaceAction')?.run(); },
      gotoLine: () => { editor.focus(); void editor.getAction('editor.action.gotoLine')?.run(); },
      getValue: () => editor.getModel()?.getValue() ?? '',
      markClean: () => {
        const current = editor.getModel();
        if (!current) return;
        const activePath = currentModelPathRef.current;
        cleanVersionsRef.current.set(activePath, current.getAlternativeVersionId());
        if (dirtyStateRef.current.get(activePath)) {
          dirtyStateRef.current.set(activePath, false);
          onDirtyChangeRef.current(activePath, false);
        }
      },
    };

    const position = editor.getPosition();
    if (position) {
      onCursorChangeRef.current({ line: position.lineNumber, column: position.column });
    }

    const contentSub = editor.onDidChangeModelContent(() => {
      if (syncingRef.current) return;
      const current = editor.getModel();
      if (!current) return;
      const activePath = currentModelPathRef.current;
      const nextValue = current.getValue();
      lastValueRef.current = nextValue;
      onChangeRef.current(nextValue);
      // 撤销时 Monaco 先触发内容变更、随后才回写 alternativeVersionId；
      // 放到微任务里判断，才能识别“撤销回初始内容”并清除脏标记
      queueMicrotask(() => {
        if (current.isDisposed() || editor.getModel() !== current) return;
        const cleanVersion = cleanVersionsRef.current.get(activePath);
        const dirty = cleanVersion === undefined || cleanVersion === -1 || cleanVersion !== current.getAlternativeVersionId();
        if (dirtyStateRef.current.get(activePath) !== dirty) {
          dirtyStateRef.current.set(activePath, dirty);
          onDirtyChangeRef.current(activePath, dirty);
        }
      });
      emitLineCount(activePath, current);
      scheduleByteSize(activePath, current);
    });
    const cursorSub = editor.onDidChangeCursorPosition((event) => {
      onCursorChangeRef.current({ line: event.position.lineNumber, column: event.position.column });
    });

    // 查找组件按钮提示：Monaco 自带 hover 跟随鼠标，在小面板里会被反复触发而闪烁，
    // 改为锚定按钮的固定小提示（下方放不下时翻到上方），不跟随鼠标。
    const tooltip = document.createElement('div');
    tooltip.className = 'file-editor-tooltip';
    tooltip.setAttribute('role', 'tooltip');
    host.appendChild(tooltip);

    let tooltipTimer = 0;
    let tooltipTarget: HTMLElement | null = null;

    const hideTooltip = () => {
      if (tooltipTimer) {
        window.clearTimeout(tooltipTimer);
        tooltipTimer = 0;
      }
      tooltipTarget = null;
      tooltip.classList.remove('visible');
    };

    const showTooltip = (target: HTMLElement) => {
      const label = target.getAttribute('aria-label')?.trim();
      if (!label) return;
      tooltip.textContent = label;
      tooltip.classList.add('visible');
      const hostRect = host.getBoundingClientRect();
      const targetRect = target.getBoundingClientRect();
      const tipRect = tooltip.getBoundingClientRect();
      const pos = computeTooltipPosition(
        { width: hostRect.width, height: hostRect.height },
        {
          left: targetRect.left - hostRect.left,
          top: targetRect.top - hostRect.top,
          width: targetRect.width,
          height: targetRect.height,
        },
        { width: tipRect.width, height: tipRect.height },
      );
      tooltip.style.left = `${pos.left}px`;
      tooltip.style.top = `${pos.top}px`;
      tooltipTarget = target;
    };

    const findTooltipTarget = (node: EventTarget | null) => (
      node instanceof Element
        ? node.closest('.find-widget .button[aria-label]') as HTMLElement | null
        : null
    );

    const onTooltipOver = (event: MouseEvent) => {
      const target = findTooltipTarget(event.target);
      if (!target || target === tooltipTarget) return;
      hideTooltip();
      tooltipTimer = window.setTimeout(() => showTooltip(target), 150);
    };

    const onTooltipOut = (event: MouseEvent) => {
      if (!tooltipTarget) return;
      const next = event.relatedTarget;
      if (next instanceof Node && tooltipTarget.contains(next)) return;
      hideTooltip();
    };

    host.addEventListener('mouseover', onTooltipOver);
    host.addEventListener('mouseout', onTooltipOut);
    host.addEventListener('mousedown', hideTooltip, true);
    const scrollSub = editor.onDidScrollChange(hideTooltip);

    const refreshTheme = () => monaco.editor.setTheme(resolveMonacoThemeName());
    refreshTheme();
    window.addEventListener('theme-mode-changed', refreshTheme);
    window.addEventListener('theme-package-changed', refreshTheme);
    window.addEventListener('theme-preview-changed', refreshTheme);
    window.addEventListener('terminal-theme-changed', refreshTheme);

    return () => {
      window.removeEventListener('theme-mode-changed', refreshTheme);
      window.removeEventListener('theme-package-changed', refreshTheme);
      window.removeEventListener('theme-preview-changed', refreshTheme);
      window.removeEventListener('terminal-theme-changed', refreshTheme);
      contentSub.dispose();
      cursorSub.dispose();
      scrollSub.dispose();
      host.removeEventListener('mouseover', onTooltipOver);
      host.removeEventListener('mouseout', onTooltipOut);
      host.removeEventListener('mousedown', hideTooltip, true);
      hideTooltip();
      tooltip.remove();
      actionsRef.current = null;
      editorRef.current = null;
      editor.dispose();
      modelsRef.current.forEach((item) => item.dispose());
      modelsRef.current.clear();
      viewStatesRef.current.clear();
      cleanVersionsRef.current.clear();
      dirtyStateRef.current.clear();
      lineCountsRef.current.clear();
      if (statsTimerRef.current) {
        window.clearTimeout(statsTimerRef.current);
        statsTimerRef.current = 0;
      }
    };
    // 仅初始化一次；后续变化由下方独立 effect 同步
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // 切换标签：切换 model 与语言
  useEffect(() => {
    const editor = editorRef.current;
    if (!editor) return;
    const model = getOrCreateModel(path, valueRef.current);
    monaco.editor.setModelLanguage(model, resolveLanguageFromPath(path));
    editor.updateOptions({ ariaLabel: path });
    if (editor.getModel() !== model) {
      viewStatesRef.current.set(currentModelPathRef.current, editor.saveViewState());
      currentModelPathRef.current = path;
      editor.setModel(model);
      const savedState = viewStatesRef.current.get(path);
      if (savedState) {
        editor.restoreViewState(savedState);
      } else {
        editor.setScrollTop(0);
      }
    }
    const position = editor.getPosition();
    onCursorChangeRef.current({ line: position?.lineNumber || 1, column: position?.column || 1 });

    // 切换后以新模型为基准，避免 value 同步 effect 做无意义的整串比较
    lastValueRef.current = model.getValue();
    if (statsTimerRef.current) {
      window.clearTimeout(statsTimerRef.current);
      statsTimerRef.current = 0;
    }
    lineCountsRef.current.delete(path);
    emitLineCount(path, model);
    emitByteSize(path, model);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [path]);

  // 外部内容刷新（保存回写等）：内容一致时不动，避免打断输入/撤销栈
  useEffect(() => {
    if (Object.is(value, lastValueRef.current)) return;
    const model = modelsRef.current.get(path);
    if (!model || model.isDisposed() || model.getValue() === value) return;
    syncingRef.current = true;
    model.setValue(value);
    syncingRef.current = false;
    lastValueRef.current = value;
    cleanVersionsRef.current.set(path, model.getAlternativeVersionId());
    if (dirtyStateRef.current.get(path)) {
      dirtyStateRef.current.set(path, false);
      onDirtyChangeRef.current(path, false);
    }
    emitLineCount(path, model);
    scheduleByteSize(path, model);
  }, [path, value]);

  // 字号 / 自动换行
  useEffect(() => {
    editorRef.current?.updateOptions({
      fontSize,
      lineHeight: Math.round(fontSize * 1.6),
      wordWrap: wordWrap ? 'on' : 'off',
    });
  }, [fontSize, wordWrap]);

  // 关闭的标签释放 model，避免编辑历史内存常驻
  useEffect(() => {
    const alive = new Set(openPaths);
    const models = modelsRef.current;
    for (const [filePath, model] of models) {
      if (!alive.has(filePath)) {
        model.dispose();
        models.delete(filePath);
        viewStatesRef.current.delete(filePath);
        cleanVersionsRef.current.delete(filePath);
        dirtyStateRef.current.delete(filePath);
        lineCountsRef.current.delete(filePath);
      }
    }
  }, [openPaths]);

  return <div ref={hostRef} className="file-editor-monaco w-full h-full min-h-0" />;
}
