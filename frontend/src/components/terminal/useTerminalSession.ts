import { useEffect, useRef, useCallback } from 'react';
import type * as React from 'react';
import { Terminal as XTerm } from '@xterm/xterm';
import type { IBufferRange, IMarker, ITerminalInitOnlyOptions, ITerminalOptions } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { SearchAddon } from '@xterm/addon-search';
import * as AppGo from '../../../bindings/lumeterm/internal/wailsapp/app';
import { clampMenuPosition } from '../../utils/menuPosition.ts';
import { getSolidTerminalBackground, type TerminalTheme } from '../../utils/theme.ts';
import { warnDev } from '../../utils/devLog';
import { getResolvedProgramFontPreferences } from '../../utils/programFonts.ts';
import { highlightKeywords, createHighlightState } from '../../utils/terminalKeywordHighlight.ts';
import type { I18nKey } from '../../i18n.ts';
import {
  DEFAULT_TERMINAL_SHORTCUTS,
  extractCommandFromBufferLine,
  createGatedLineSender,
  type GatedLineSenderApi,
  formatTerminalTimestamp,
  getTerminalBufferSnapshotText,
  isInteractivePromptText,
  isShellContinuationPromptLine,
  isLooseShellPromptLine,
  normalizeTerminalPasteText,
  planTerminalPaste,
  startsInteractiveScreen,
  startsInteractiveTmux,
  textDecoder,
  textEncoder,
} from '../../utils/terminalHelpers.ts';
import { createShellIntegrationHistory } from '../../utils/shellIntegrationHistory.ts';
import { createTerminalLocalEchoFilter } from './terminalLocalEchoFilter.ts';
import { createTerminalKeyEventHandler } from './terminalKeyEventHandler.ts';
import { patchAltBufferResize, type AltBufferLike } from './terminalAltBufferFix.ts';

type LooseT = (key: I18nKey, vars?: Record<string, unknown>) => string;

/**
 * 多行粘贴的行数阈值：超过后强制弹「警告（带仅插入/取消）」，即使关闭了
 * 「多行粘贴前确认」设置也会询问。避免误粘一个脚本文件就直接批量执行。
 */
const LONG_PASTE_LINES = 50;

/** xterm 当前单元格尺寸（css px）；拿不到时返回 0 */
function readTermCellSize(term: XTerm | null): { w: number; h: number } {
  const cell = (term as unknown as {
    _core?: { _renderService?: { dimensions?: { css?: { cell?: { width?: number; height?: number } } } } };
  } | null)?._core?._renderService?.dimensions?.css?.cell;
  return { w: cell?.width ?? 0, h: cell?.height ?? 0 };
}

// ── 初始化 xterm + WebSocket 终端通道 ────────────────────────────────
// xterm.js 通过 AttachAddon + WebSocket 直接连到本地 Go WebSocket 服务器
// 完全绕开 Wails IPC跨进程通信，走 TCP loopback 延迟极低
// （主体从 Terminal.tsx 原样搬移；回显过滤与自定义快捷键分别见 terminalLocalEchoFilter / terminalKeyEventHandler）
export function useTerminalSession(deps: {
  sessionId: string;
  wsRebuildKey: number;
  status: string;
  isActive: boolean;
  t: LooseT;
  T: TerminalTheme;
  containerRef: React.RefObject<HTMLDivElement | null>;
  termRef: React.RefObject<XTerm | null>;
  fitAddonRef: React.RefObject<FitAddon | null>;
  searchAddonRef: React.RefObject<SearchAddon | null>;
  wsRef: React.RefObject<WebSocket | null>;
  serverIdRef: React.RefObject<string>;
  /** 命令输入栏相对单行基准高度撑高的像素（见 useTerminalCommandInput / resolvePtyRows） */
  inputBarGrowthRef: React.RefObject<number>;
  shortcutsRef: React.RefObject<Record<string, string> | null>;
  localEchoRef: React.RefObject<boolean>;
  timestampsEnabledRef: React.RefObject<boolean>;
  commandBlocksEnabledRef: React.RefObject<boolean>;
  alternateBufferActiveRef: React.RefObject<boolean>;
  setAlternateBufferActive: React.Dispatch<React.SetStateAction<boolean>>;
  screenScrollbackRef: React.RefObject<{ pending: boolean; active: boolean }>;
  prepareScreenScrollbackRef: React.RefObject<(command: string) => void>;
  awaitingPasswordRef: React.RefObject<boolean>;
  awaitingCommandFinishRef: React.RefObject<boolean>;
  pendingCmdRef: React.RefObject<string>;
  /** 粘贴执行器（多行即执行/多行确认），由本 hook 写入、剪贴板 hook 与按键处理器调用 */
  pasteTextToTerminalRef: React.MutableRefObject<((text: string, options?: { insertOnly?: boolean }) => void | Promise<void>) | null>;
  isTerminalPointerDownRef: React.RefObject<boolean>;
  dispatchSyntheticTerminalMouseUp: (clientX?: number, clientY?: number) => void;
  keywordHighlightEnabledRef: React.RefObject<boolean>;
  hlDecoderRef: React.RefObject<TextDecoder>;
  hlStateRef: React.RefObject<ReturnType<typeof createHighlightState>>;
  termSearchInputRef: React.RefObject<HTMLInputElement | null>;
  setShowTermSearch: React.Dispatch<React.SetStateAction<boolean>>;
  setTermSearchQuery: React.Dispatch<React.SetStateAction<string>>;
  setTermSearchResult: React.Dispatch<React.SetStateAction<{ resultIndex: number; resultCount: number }>>;
  setContextMenu: React.Dispatch<React.SetStateAction<{ x: number; y: number; source: 'terminal' | 'input'; selText?: string } | null>>;
  /** 最近一次非空选区快照（issue #422）：TUI 反复清空选区时供右键菜单复制兜底 */
  lastSelectionRef: React.MutableRefObject<{ text: string; at: number } | null>;
  setLinkMenu: React.Dispatch<React.SetStateAction<{ x: number; y: number; url: string } | null>>;
  isShellPromptLine: (text: string) => boolean;
  isCollapseSummaryLine: (text: string) => boolean;
  cbRewriteLockRef: React.RefObject<boolean>;
  tsSet: (marker: IMarker | undefined, val: string) => void;
  tsClearLine: (line: number) => void;
  tsClear: () => void;
  cbClear: () => void;
  gutterRef: React.RefObject<HTMLDivElement | null>;
  gutterSyncRAFRef: React.RefObject<number | null>;
  linkUnderlineLayerRef: React.RefObject<HTMLDivElement | null>;
  linkUnderlineSyncRAFRef: React.RefObject<number | null>;
  getViewportLinkCache: (term: XTerm) => Map<number, Array<{ text: string; range: IBufferRange }>>;
  scheduleGutterSync: () => void;
  scheduleLinkUnderlineSync: () => void;
  handleClearScreen: () => void;
  pasteTerminalSelectionToTerminal: () => void | Promise<void>;
}) {
  const {
    sessionId, wsRebuildKey, status, isActive, t, T,
    containerRef, termRef, fitAddonRef, searchAddonRef, wsRef, serverIdRef,
    inputBarGrowthRef,
    shortcutsRef, localEchoRef, timestampsEnabledRef, commandBlocksEnabledRef,
    alternateBufferActiveRef, setAlternateBufferActive,
    screenScrollbackRef, prepareScreenScrollbackRef,
    awaitingPasswordRef, awaitingCommandFinishRef, pendingCmdRef, pasteTextToTerminalRef,
    isTerminalPointerDownRef, dispatchSyntheticTerminalMouseUp,
    keywordHighlightEnabledRef, hlDecoderRef, hlStateRef,
    termSearchInputRef, setShowTermSearch, setTermSearchQuery, setTermSearchResult,
    setContextMenu, setLinkMenu,
    isShellPromptLine, isCollapseSummaryLine, cbRewriteLockRef,
    tsSet, tsClearLine, tsClear, cbClear,
    gutterRef, gutterSyncRAFRef, linkUnderlineLayerRef, linkUnderlineSyncRAFRef,
    getViewportLinkCache, scheduleGutterSync, scheduleLinkUnderlineSync,
    handleClearScreen, pasteTerminalSelectionToTerminal,
    lastSelectionRef,
  } = deps;

  const connectWebSocketRef = useRef<(() => void) | null>(null);
  const smartWriteRef = useRef<((data: string | Uint8Array) => void) | null>(null);
  const statusRef = useRef(status);
  useEffect(() => { statusRef.current = status; }, [status]);

  const userPinnedRef = useRef(false);
  const lastSentPTYSizeRef = useRef<{ cols: number; rows: number }>({ cols: 0, rows: 0 });
  const ptyResizeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  // 多行粘贴逐行发送链的句柄(新输入打断/卸载时处理,防陈旧分片后发)
  const cancelPacedPasteRef = useRef<GatedLineSenderApi | null>(null);
  // 上一次被接受的终端容器像素尺寸（按轴比较，见 safeFit 的按轴去抖）。
  const lastFitRectRef = useRef<{ w: number; h: number } | null>(null);

  // 把「本地终端当前行数」换算成「输入栏收起时应该有的 PTY 行数」。
  //
  // 命令输入栏参与 flex 布局，撑高会把终端容器挤矮，本地 xterm 必须跟着缩行
  // （否则顶部内容永远滚不到：只裁画布的话，滚到最上面那几行正好落在裁切区）。
  // 但 PTY 绝不能跟着缩：远端 shell 收到 SIGWINCH 会用 readline 重绘提示行
  // （\r\x1b[K + 提示符），把「不以换行结束的最后一行」整行擦掉。
  // 所以这里按容器「没被输入栏挤矮时」的高度换算行数：当前高度 + 输入栏撑高像素。
  //
  // 口径必须与 FitAddon.proposeDimensions 逐字一致（见 @xterm/addon-fit）：
  //   parseInt(getComputedStyle(父元素).height)  ← 注意是截断小数的 computed height，
  //                                                不能用 clientHeight（四舍五入，可能差 1px）
  //   − parseInt(getComputedStyle(.xterm).paddingTop/Bottom)
  // 否则撑高期间算出的行数会与收起时差一行，收起瞬间仍会发一次 SIGWINCH。
  //
  // 返回 null = 「撑高期间算不出可靠值」：此时必须**什么都不发**。绝不能退回本地行数，
  // 那等于把缩小后的行数发给 PTY，远端一样会 SIGWINCH 擦行（宁可少发，不可发错）。
  const resolvePtyRows = useCallback((localRows: number): number | null => {
    const growth = inputBarGrowthRef.current;
    if (!(growth > 0)) return localRows;
    const container = containerRef.current;
    const term = termRef.current;
    const termElement = term?.element;
    if (!container || !termElement) return null;
    // 容器没有布局盒时（祖先 display:none，例如回到服务器列表而会话仍保活），
    // getComputedStyle 返回的是计算值 "100%"（h-full = height:100%），
    // parseInt("100%") = 100 这种假高度必须先用布局盒判断拦掉，
    // 否则会把 ~5 行这种荒谬尺寸发给 PTY，等面板重新显示时再纠正 → 多一次 SIGWINCH。
    if (container.getClientRects().length === 0) return null;
    const cellHeight = readTermCellSize(term).h;
    if (!(cellHeight > 0)) {
      // xterm 私有路径 _renderService.dimensions.css.cell 变更（升级）后读不到 cell：
      // 撑高期间所有 PTY resize 会被静默跳过，必须让这种升级破坏显式暴露出来。
      warnDev('[Terminal] readTermCellSize 读不到 cell 尺寸（xterm 私有 API 变更？），输入栏撑高期间 PTY resize 将被跳过');
      return null;
    }
    const containerHeight = parseInt(window.getComputedStyle(container).height, 10) || 0;
    if (containerHeight <= 0) return null;
    const termStyle = window.getComputedStyle(termElement);
    const paddingTB = (parseInt(termStyle.paddingTop, 10) || 0) + (parseInt(termStyle.paddingBottom, 10) || 0);
    const rows = Math.floor((containerHeight + growth - paddingTB) / cellHeight);
    return rows > 0 ? rows : null;
  }, [containerRef, inputBarGrowthRef, termRef]);

  // 诊断：记录最近若干次 PTY 尺寸决策（原因 / 实际发送值 / 本地行列 / 输入栏撑高 / 容器高度）。
  // 排查「最后一行被擦」这类远端 SIGWINCH 问题时在 DEV 控制台读
  // window.__luminPtyResizeLog:<sessionId>（按会话分 key，多终端互不覆盖；生产构建不写 window）。
  const ptyResizeLogRef = useRef<Array<Record<string, unknown>>>([]);
  const logPtyResize = useCallback((entry: Record<string, unknown>) => {
    const log = ptyResizeLogRef.current;
    log.push({ t: Math.round(performance.now()), ...entry });
    if (log.length > 60) log.shift();
    if (import.meta.env.DEV) {
      (window as unknown as Record<string, unknown>)[`__luminPtyResizeLog:${sessionId}`] = log;
    }
    if (entry.sent) warnDev('[Terminal] ResizeTerminal', entry);
  }, [sessionId]);

  const scheduleDebouncedPTYResize = useCallback((cols: number, rows: number, immediate = false, reason = '') => {
    const MIN_COLS = 20;
    const MIN_ROWS = 2;
    const clampedCols = Math.max(MIN_COLS, cols);
    // 进入本函数即取代之前挂起的那次 resize——包括下面的 null 早退也必须先清定时器：
    // 不清的话 80ms 内挂起的旧 send 仍会执行（其行数按当时的 growth/几何算出）。
    // 现有调用链里撑高/收起的级联总会先清掉它，但这个保证不应依赖全局事件时序，
    // 后续新增调用点也不至于破坏。去重早退同理：快速拖动窗口回到 earlier size 时，
    // 过期的更大尺寸若不被清掉，会在 80ms 后仍发给 PTY，造成 shell 折行列数与
    // 终端实际列数长期错位。
    if (ptyResizeTimerRef.current) {
      clearTimeout(ptyResizeTimerRef.current);
      ptyResizeTimerRef.current = null;
    }
    const resolvedRows = resolvePtyRows(rows);
    if (resolvedRows === null) {
      logPtyResize({ reason, cols, rows, sent: false, skipped: 'no-compensation' });
      return;
    }
    const clampedRows = Math.max(MIN_ROWS, resolvedRows);
    if (lastSentPTYSizeRef.current.cols === clampedCols && lastSentPTYSizeRef.current.rows === clampedRows) {
      logPtyResize({ reason, cols: clampedCols, rows: clampedRows, sent: false, skipped: 'dedupe' });
      return;
    }
    const send = () => {
      lastSentPTYSizeRef.current = { cols: clampedCols, rows: clampedRows };
      const rect = containerRef.current?.getBoundingClientRect();
      const cell = readTermCellSize(termRef.current);
      logPtyResize({
        reason,
        cols: clampedCols,
        rows: clampedRows,
        localCols: termRef.current?.cols,
        localRows: termRef.current?.rows,
        inputBarGrowth: inputBarGrowthRef.current,
        containerHeight: containerRef.current?.clientHeight,
        rectW: rect ? Math.round(rect.width * 100) / 100 : null,
        rectH: rect ? Math.round(rect.height * 100) / 100 : null,
        cellW: Math.round(cell.w * 1000) / 1000,
        cellH: Math.round(cell.h * 1000) / 1000,
        sent: true,
      });
      AppGo.ResizeTerminal(sessionId, clampedCols, clampedRows);
    };
    if (immediate) {
      send();
    } else {
      ptyResizeTimerRef.current = setTimeout(send, 80);
    }
  }, [sessionId, resolvePtyRows, logPtyResize, containerRef, inputBarGrowthRef, termRef]);

  useEffect(() => {
    if (!containerRef.current) return;

    containerRef.current.innerHTML = '';
    // xterm 即将按默认 80x24 重建（wsRebuildKey 重连复用同一 sessionId）：残留的旧
    // rect 会让 safeFit 的按轴去抖把切回标签后的真实 fit 误判为抖动而抑制，
    // 终端从此钉死在 80x24，直到用户手动改窗口尺寸。
    lastFitRectRef.current = null;

    const fontSize = parseInt(localStorage.getItem('terminalFontSize') || '13', 10);

    const term = new XTerm({
      // background 用不透明的容器底色：nano/vim 的反转显示（SGR 7）需要真实的背景色参与
      // 互换，透明底会退化成黑字黑底；壁纸/色调层改为叠在内容上方保持观感
      theme:            { ...T.xterm, background: getSolidTerminalBackground(T) },
      fontFamily:       getResolvedProgramFontPreferences().terminalFontFamily,
      fontSize:         fontSize,
      fontWeight:       500,
      fontWeightBold:   700,
      lineHeight:       1.22,
      letterSpacing:    0.3,
      // 关自动反差：搜索高亮底上白字会被压成黑字
      minimumContrastRatio: 0,
      cursorBlink:      true,
      cursorStyle:      'bar',
      cursorWidth:      1,
      scrollback:       5000,
      reflowCursorLine: true,
      // SearchAddon 高亮装饰依赖 proposed API
      allowProposedApi: true,
      fastScrollModifier: 'alt',
      macOptionIsMeta:  true,
      padding:          8,
      windowOptions: {
        setWinSizeChars: true
      }
      // xterm 5 类型未声明 padding 选项（运行期仍生效），按构造参数类型断言
    } as ITerminalOptions & ITerminalInitOnlyOptions & { padding?: number });

    // 修复 xterm 6.0.0 备用屏空 buffer 缩小行数后 maxLength 残留（#6163），
    // 否则 tmux 在备用屏底部滚动会产生幻影回滚，最大化时旧画面残留在上方。
    patchAltBufferResize((term as unknown as {
      _core?: { buffers?: { alt?: AltBufferLike } };
    })._core?.buffers?.alt);

    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    const searchAddon = new SearchAddon({ highlightLimit: 1000 });
    term.loadAddon(searchAddon);
    searchAddonRef.current = searchAddon;
    const searchResultsDisposable = searchAddon.onDidChangeResults((result) => {
      setTermSearchResult({
        resultIndex: typeof result?.resultIndex === 'number' ? result.resultIndex : -1,
        resultCount: typeof result?.resultCount === 'number' ? result.resultCount : 0,
      });
    });
    // 点击/手型用 provider；常驻下划线用覆盖层。可见区扫描走 getViewportLinkCache
    const linkProviderDisposable = term.registerLinkProvider({
      provideLinks(bufferLineNumber, callback) {
        const found = getViewportLinkCache(term).get(bufferLineNumber) || [];
        if (!found.length) {
          callback(undefined);
          return;
        }
        callback(found.map(({ text, range }) => ({
          text,
          range,
          decorations: { underline: false, pointerCursor: true },
          activate(event, uri) {
            event?.preventDefault?.();
            event?.stopPropagation?.();
            try { term.clearSelection(); } catch (_) {}
            requestAnimationFrame(() => { try { term.clearSelection(); } catch (_) {} });
            const x = event?.clientX ?? 0;
            const y = event?.clientY ?? 0;
            setContextMenu(null);
            setLinkMenu({ ...clampMenuPosition(x, y, 200, 96), url: uri });
          },
        })));
      },
    });
    term.open(containerRef.current);
    // xterm 6 的 DOM 渲染器在选区清空时不会同步自己的 _selectionRenderModel：应用侧
    // clearSelection 之后一旦再 resize（展开/收起 AI 面板会触发 fit），渲染器会拿这份
    // 过期模型把旧选区重新画出来，而选区服务里已经没有内容，表现为「高亮还在但复制 /
    // 添加到 AI 助手全变灰」。这里让应用侧清选区时同步清掉渲染器的选区模型。
    // ponytail: 直接改渲染器内部字段（App 已固定 @xterm/xterm 6.0.0），升级 xterm 时需复核该字段名。
    const clearSelectionOriginal = term.clearSelection.bind(term);
    term.clearSelection = () => {
      clearSelectionOriginal();
      const rendererSelectionModel = (term as unknown as {
        _core?: { _renderService?: { _renderer?: { value?: { _selectionRenderModel?: { clear?: () => void } } } } };
      })._core?._renderService?._renderer?.value?._selectionRenderModel;
      rendererSelectionModel?.clear?.();
    };
    // 备用屏（tmux/vim/less 等）的滚轮处理，与 Windows Terminal 对齐：
    // 1) 未开鼠标上报时由 xterm 的 alt-scroll 翻译成 ↑/↓ 发给远端（tmux copy-mode
    //    里滚轮即移动光标），不做本地视口滚动，否则会和 tmux 自己的滚动打架；
    // 2) 关闭备用屏的 scrollOnUserInput：它会把滚轮误当成键入，把视图弹回底部。
    //    普通屏保持开启，键入时仍会回到提示符。
    const syncWheelOptions = () => {
      const isAlt = term.buffer.active.type === 'alternate';
      const mouseReporting = term.modes.mouseTrackingMode !== 'none';
      term.options.scrollOnUserInput = !isAlt || mouseReporting;
      // ponytail: 直接改 xterm 内部 Viewport 选项（与它自己 onProtocolChange 的写法一致），
      // 升级 xterm 时需复核 _viewport/_scrollableElement 字段名。
      const viewport = (term as unknown as {
        _core?: { _viewport?: { _scrollableElement?: { updateOptions?: (o: { handleMouseWheel?: boolean }) => void } } };
      })._core?._viewport;
      viewport?._scrollableElement?.updateOptions?.({ handleMouseWheel: !isAlt && !mouseReporting });
      // 备用屏没有真实回滚（偶尔出现的行是缩窗残留），隐藏滚动条，与 Windows Terminal 一致
      containerRef.current?.classList.toggle('term-alt-buffer', isAlt);
    };
    syncWheelOptions();
    screenScrollbackRef.current.pending = false;
    screenScrollbackRef.current.active = false;

    // 记录最近一次非空选区：TUI 会在右键前清空选区，右键菜单复制用它兜底（issue #422）
    const selectionSnapshotDisposable = term.onSelectionChange(() => {
      const selectionText = term.getSelection();
      if (selectionText) {
        lastSelectionRef.current = { text: selectionText, at: performance.now() };
      }
    });
    // TUI 会成组（?1000h ?1002h ?1003h）甚至每帧重发鼠标模式；xterm 每次都会触发
    // onProtocolChange → SelectionService.disable() → clearSelection()，刚选中的内容立刻消失
    // （issue #422：全选高亮闪一下就没了）。这里把一串模式请求去抖 30ms，只应用最终模式；
    // 最终模式与当前一致就不应用，不触发任何清空。真实模式切换仍会生效（只是延后 30ms）。
    const MOUSE_PROTOCOL_BY_MODE: Record<string, string> = { vt200: 'VT200', drag: 'DRAG', any: 'ANY', none: 'NONE' };
    const mouseModeOf = (mode: number): 'vt200' | 'drag' | 'any' | null =>
      mode === 1000 ? 'vt200' : mode === 1002 ? 'drag' : mode === 1003 ? 'any' : null;
    let pendingMouseMode: 'vt200' | 'drag' | 'any' | 'none' | null = null;
    let mouseModeTimer: ReturnType<typeof setTimeout> | undefined;
    const flushMouseMode = () => {
      const want = pendingMouseMode;
      pendingMouseMode = null;
      if (!want || term.modes.mouseTrackingMode === want) return;
      // ponytail: 直接改 xterm 内部协议字段（App 已固定 @xterm/xterm 6.0.0，且本文件已有读取
      // _core 的先例）。重放序列会再次进本解析器，需要额外的旁路标记，反而更脆。
      // 升级 xterm 时需复核该字段名。
      const service = (term as unknown as { _core?: { coreMouseService?: { activeProtocol: string } } })._core?.coreMouseService;
      if (service) service.activeProtocol = MOUSE_PROTOCOL_BY_MODE[want];
      syncWheelOptions();
    };
    const queueMouseMode = (want: 'vt200' | 'drag' | 'any' | 'none') => {
      pendingMouseMode = want;
      if (mouseModeTimer !== undefined) clearTimeout(mouseModeTimer);
      mouseModeTimer = setTimeout(flushMouseMode, 30);
    };
    const mouseModeDisposables = [
      term.parser.registerCsiHandler({ prefix: '?', final: 'h' }, (params) => {
        const mode = params.length === 1 && typeof params[0] === 'number' ? params[0] : 0;
        const want = mouseModeOf(mode);
        if (!want) return false;
        queueMouseMode(want);
        return true;
      }),
      term.parser.registerCsiHandler({ prefix: '?', final: 'l' }, (params) => {
        const mode = params.length === 1 && typeof params[0] === 'number' ? params[0] : 0;
        if (!mouseModeOf(mode)) return false;
        queueMouseMode('none');
        return true;
      }),
    ];

    const syncTuiState = (screenActive = screenScrollbackRef.current.active) => {
      const active = term.buffer.active.type === 'alternate' || screenActive;
      alternateBufferActiveRef.current = active;
      setAlternateBufferActive(active);
      if (active) {
        if (gutterSyncRAFRef.current !== null) {
          cancelAnimationFrame(gutterSyncRAFRef.current);
          gutterSyncRAFRef.current = null;
        }
        if (gutterRef.current) gutterRef.current.innerHTML = '';
        if (linkUnderlineLayerRef.current) linkUnderlineLayerRef.current.innerHTML = '';
      } else {
        scheduleGutterSync();
        scheduleLinkUnderlineSync();
      }
    };
    // tmux 在真实备用屏里承载 shell：识别到 tmux 后备用屏里的回车仍按命令记录；
    // vim/less 等 TUI 保持跳过。退出备用屏（?1049l，含 detach）时复位。
    let tmuxActive = false;
    prepareScreenScrollbackRef.current = (command) => {
      if (screenScrollbackRef.current.active) return;
      screenScrollbackRef.current.pending = startsInteractiveScreen(command);
      if (startsInteractiveTmux(command)) tmuxActive = true;
    };
    const screenAltModeSetDisposable = term.parser.registerCsiHandler({ prefix: '?', final: 'h' }, (params) => {
      const mode = params.length === 1 && typeof params[0] === 'number' ? params[0] : 0;
      if (mode !== 47 && mode !== 1047 && mode !== 1049) return false;
      // 已在 alternate buffer 时重复进入只会触发 buffer 激活并清空选区（issue #422），吞掉。
      if (term.buffer.active.type === 'alternate') return true;
      if (!screenScrollbackRef.current.pending && !screenScrollbackRef.current.active) return false;
      screenScrollbackRef.current.pending = false;
      screenScrollbackRef.current.active = true;
      syncTuiState(true);
      return true;
    });
    const screenAltModeResetDisposable = term.parser.registerCsiHandler({ prefix: '?', final: 'l' }, (params) => {
      const mode = params.length === 1 && typeof params[0] === 'number' ? params[0] : 0;
      if (mode !== 47 && mode !== 1047 && mode !== 1049) return false;
      tmuxActive = false;
      // 只有 screen 兼容模式需要拦截退出；普通 TUI（vim/less/top）退出必须放行给 xterm
      // 切回 normal buffer，否则终端会永久留在备用屏：之后多行粘贴按 TUI 处理（不弹确认框），
      // 逐行门控又因备用屏跳过提示符检测，表现为每行等满 2.5s，只能重启恢复。
      // 已经在 normal buffer 的重复退出仍吞掉，避免无意义的 buffer 激活。
      if (!screenScrollbackRef.current.active) return term.buffer.active.type === 'normal';
      screenScrollbackRef.current.active = false;
      screenScrollbackRef.current.pending = false;
      syncTuiState(false);
      // normal buffer 已承载 screen 历史，不能再执行 1049l 的旧光标恢复，否则长日志会把提示符拉回已裁剪位置。
      return true;
    });
    try { fitAddon.fit(); } catch (_) {}
    const terminalInput = containerRef.current.querySelector('.xterm-helper-textarea') as HTMLTextAreaElement | null;
    if (terminalInput) {
      terminalInput.name = 'terminalInput';
      terminalInput.autocomplete = 'off';
    }
    alternateBufferActiveRef.current = false;
    setAlternateBufferActive(false);

    // ── 智能写入：用户手动滚动上时保持位置 ─────────────────────────
    userPinnedRef.current = false;
    const onTermScroll = () => {
      const buf = term.buffer.active;
      // 滚到底部时解除锁定
      if (buf.viewportY >= buf.baseY) {
        userPinnedRef.current = false;
      }
      scheduleGutterSync();
      scheduleLinkUnderlineSync();
    };
    const scrollDisposable = term.onScroll(onTermScroll);
    // 直接监听 xterm 视口 DOM scroll 事件作为更可靠的备选
    const vpEl = containerRef.current.querySelector('.xterm-viewport');
    if (vpEl) {
      vpEl.addEventListener('scroll', onTermScroll, { passive: true });
    }

    // ── 每行时间戳 / 命令块：marker 跟随 xterm scrollback 裁剪 ──
    const lineFeedDisposable = term.onLineFeed(() => {
      if (alternateBufferActiveRef.current || term.buffer.active.type !== 'normal') return;
      if (!timestampsEnabledRef.current && !commandBlocksEnabledRef.current) return;

      const buf = term.buffer.active;
      const cursorLine = buf.baseY + buf.cursorY;
      // 往回跳过 isWrapped 包裹行，记到逻辑行首行
      let pos = cursorLine - 1;
      while (pos > 0) {
        const line = buf.getLine(pos);
        if (line && line.isWrapped) { pos--; } else { break; }
      }
      if (pos < 0) return;

      // 收起/展开改写 buffer 时不要打新时间戳；摘要行不打。
      // 回车完成的行（含「空提示符出现」/「执行命令」）都用当前时刻覆盖旧戳。
      if (timestampsEnabledRef.current && !cbRewriteLockRef.current) {
        const posText = buf.getLine(pos)?.translateToString(true) || '';
        if (!isCollapseSummaryLine(posText)) {
          tsClearLine(pos);
          tsSet(term.registerMarker(pos - cursorLine), formatTerminalTimestamp());
        }
      }
      // 命令块由 gutter sync 扫描提示符决定，lineFeed 只需刷新
      if (commandBlocksEnabledRef.current && !cbRewriteLockRef.current) {
        scheduleGutterSync();
      }
    });
    // PS2 去重：同一提示符行(buffer 绝对行号)只派发一次续行就绪。
    // `>` 与空格分包到达、空行 `\r` 回显拆包、zle 重绘同一行等都会让同一提示符
    // 反复匹配，重复派发会让门控发送器一次提示符放行多行，削弱逐行防丢字保护。
    let lastContinuationPromptLine = -1;
    const writeParsedDisposable = term.onWriteParsed(() => {
      scheduleGutterSync();
      scheduleLinkUnderlineSync();
      // 命令完成检测：仅当处于"等待命令完成"状态且不在 TUI（备用屏）时，
      // 检查光标所在行是否已回归 shell 提示符。命中则派发事件并退出等待态。
      // 提示符识别复用 isShellPromptLine；只取末行避免全量扫描。
      // PS2 续行提示符（heredoc 正文/引号续行的 `>`、`quote>`、`pipe>` 等）
      // 单独派发 ssh-continuation-ready：逐行门控发送器据此立即放行下一行，
      // 不必干等 2.5s 超时；不派发 ssh-command-finished，避免文件管理器中途误刷新。
      // 注意不清 awaitingCommandFinish：PS2 只是续行不是完成，保持等待态，
      // heredoc/REPL 结束回到 PS1 时仍能正常派发 ssh-command-finished；
      // 普通命令输出里整行为 `>`/`小写词>` 的误判也只多派发一个(过滤后无人的)
      // 事件，不会再吞掉真正的完成事件导致文件管理器漏刷新。
      // detail.terminalId 是每终端唯一的 sessionId，供门控发送器区分同一服务器
      // 会话的多个终端窗格；sessionId(serverId) 字段保持原语义供文件管理器过滤。
      // 只看真实 buffer：screen 兼容模式是 normal buffer（为保留 scrollback 拦截了
      // 1049h），内层 shell 的提示符仍可识别；若按 alternateBufferActiveRef 跳过，
      // 多行门控每行都只能等满 2.5s 超时。真正的 TUI（vim/less 等）仍是 alternate。
      if (!awaitingCommandFinishRef.current || term.buffer.active.type !== 'normal') return;
      const buf = term.buffer.active;
      if (!buf) return;
      const lastLine = buf.getLine(buf.baseY + buf.cursorY);
      const text = lastLine ? lastLine.translateToString(true) : '';
      if (isShellPromptLine(text)) {
        awaitingCommandFinishRef.current = false;
        lastContinuationPromptLine = -1;
        window.dispatchEvent(new CustomEvent('ssh-command-finished', {
          detail: { sessionId: serverIdRef.current, terminalId: sessionId }
        }));
      } else if (isShellContinuationPromptLine(text)) {
        const promptLine = buf.baseY + buf.cursorY;
        if (promptLine === lastContinuationPromptLine) return;
        lastContinuationPromptLine = promptLine;
        window.dispatchEvent(new CustomEvent('ssh-continuation-ready', {
          detail: { sessionId: serverIdRef.current, terminalId: sessionId }
        }));
      } else if (isLooseShellPromptLine(text)) {
        // 自定义提示符（starship ❯ / oh-my-posh λ 等）：严格版识别不到时兜底，
        // 否则逐行门控发送每行都要干等 2.5s 超时。只用于本事件判定，不改命令块分块。
        awaitingCommandFinishRef.current = false;
        lastContinuationPromptLine = -1;
        window.dispatchEvent(new CustomEvent('ssh-command-finished', {
          detail: { sessionId: serverIdRef.current, terminalId: sessionId }
        }));
      }
    });
    const bufferChangeDisposable = term.buffer.onBufferChange((buffer) => {
      syncTuiState(buffer.type === 'alternate' || screenScrollbackRef.current.active);
      syncWheelOptions();
    });
    const wheelHandler = (e: WheelEvent) => {
      // 触控板双指滚动打断选区状态防呆：
      // 当双指滚动开始时，若由于单指先行接触残留了 isTerminalPointerDownRef 状态，
      // 且当前无物理按键按下，主动释放状态并闭合选区，防止滚动后单指滑动意外划选文字
      if (isTerminalPointerDownRef.current && (e.buttons === 0 || !(e.buttons & 1))) {
        isTerminalPointerDownRef.current = false;
        dispatchSyntheticTerminalMouseUp(e.clientX, e.clientY);
      }
      // 无论向上还是向下滚动，都检查当前位置并更新锁定状态
      requestAnimationFrame(() => {
        const buf = term.buffer.active;
        userPinnedRef.current = buf.viewportY < buf.baseY;
      });
    };
    containerRef.current?.addEventListener('wheel', wheelHandler, { passive: true });

    // 外部入口（快捷命令面板等）往会话写命令后，请求把视图落到底部。
    // 这类入口不走 xterm 的输入链路，拿不到 scrollOnUserInput 的自动回底。
    const scrollTerminalToBottom = () => {
      userPinnedRef.current = false;
      const core = (term as unknown as { _core?: { scrollToBottom?: (disableSmoothScroll?: boolean) => void } })._core;
      if (core?.scrollToBottom) core.scrollToBottom(true);
      else term.scrollToBottom();
    };
    const handleScrollToBottomRequest = (event: Event) => {
      const requestSessionId = (event as CustomEvent<{ sessionId?: string }>).detail?.sessionId;
      if (requestSessionId && requestSessionId !== sessionId) return;
      scrollTerminalToBottom();
    };
    window.addEventListener('terminal-scroll-to-bottom', handleScrollToBottomRequest);

    const isClearScreenData = (d: string | Uint8Array) => {
      if (!d) return false;
      if (typeof d === 'string') return d.includes('\x1b[2J') || d.includes('\x1b[3J');
      // Binary: scan for \x1b[2J (clear) or \x1b[3J (clear scrollback)
      if (!d.includes(0x1b)) return false;
      for (let i = 0; i <= d.length - 4; i++) {
        if (d[i] === 0x1b && d[i+1] === 0x5b && (d[i+2] === 0x32 || d[i+2] === 0x33) && d[i+3] === 0x4a) {
          return true;
        }
      }
      return false;
    };
    const smartWrite = (data: string | Uint8Array) => {
      if (isClearScreenData(data)) handleClearScreen();
      // 关键字高亮：高亮开启时 onmessage 已统一解码为字符串（incomingText），这里只需处理字符串；
      // 关闭时数据为原始 string/Uint8Array，直接透传不高亮。
      let writeData = data;
      if (keywordHighlightEnabledRef.current && typeof data === 'string') {
        writeData = highlightKeywords(data, hlStateRef.current);
      }
      if (userPinnedRef.current) {
        // xterm.js 在用户不在底部时已经会保持滚动位置。
        // 之前用 scrollToLine(savedY) 在异步回调中执行，会在用户向下滚动后
        // 把视图拉回旧位置，导致用户无法追上最新输出。
        // 现在仅在 xterm.js 自动滚动打断时才恢复（用相对偏移检测）。
        const buf = term.buffer.active;
        const offset = buf.baseY - buf.viewportY;
        term.write(writeData, () => {
          // 期间视图已不在历史里（用户滚回底部/外部请求回底），不要再用旧偏移拉回去
          if (!userPinnedRef.current) return;
          const newBuf = term.buffer.active;
          // 只有当 offset 变小（说明 xterm 自动滚动了）才恢复
          if (newBuf.baseY - newBuf.viewportY < offset) {
            const newY = newBuf.baseY - offset;
            if (newY >= 0) term.scrollToLine(newY);
          }
        });
      } else {
        term.write(writeData);
      }
    };
    smartWriteRef.current = smartWrite;

    // ── DOM 渲染器（WebGL 在 CJK/宽字符支持差，使用默认 DOM 渲染确保中文正常显示）──

    termRef.current    = term;
    fitAddonRef.current = fitAddon;
    window.__luminTerminalSnapshots = window.__luminTerminalSnapshots || {};
    window.__luminTerminalSnapshots[sessionId] = () => getTerminalBufferSnapshotText(termRef.current || term);

    const fitTimer = setTimeout(() => {
      try { fitAddon.fit(); } catch (_) {}
    }, 100);

    // ── 粘贴：对齐 Windows Terminal 的多行粘贴语义 ─────────────────
    // 旧行为（issue #379）：term.paste() 在远端开启 bracketed paste(2004) 时只把整块
    // 插入 readline 缓冲区，换行不触发执行，用户必须再按一次回车。这里对齐主流终端：
    // 多行粘贴先弹「警告 + 剪贴板预览」确认（可在设置里关闭），确认后执行前 N-1 行，
    // 最后一行只键入不回车，由用户决定是否执行。三处入口（自定义 Ctrl+V / 右键菜单 /
    // 选区粘贴）与原生 paste 事件（macOS ⌘V、系统右键菜单）共用同一个执行器。
    let lastPasteShortcutAt = 0;
    const markPasteHandled = () => { lastPasteShortcutAt = Date.now(); };

    // 逐行 + 提示符回归门控发送器（与远端时序无关，字节零丢失）；粘贴的末行作为
    // pendingTail 只键入不回车，heredoc/续行场景复用同一套 PS2 事件放行逻辑。
    const gatedLineSender = createGatedLineSender({
      send: (chunk) => {
        if (wsRef.current?.readyState !== WebSocket.OPEN) return false;
        wsRef.current.send(textEncoder.encode(chunk));
        return true;
      },
      armCommandFinish: () => { awaitingCommandFinishRef.current = true; },
      getSessionId: () => serverIdRef.current,
      getTerminalId: () => sessionId,
    });

    // 多行提示默认开启（对齐 Windows Terminal 的多行粘贴警告）
    const shouldConfirmMultiLinePaste = () =>
      localStorage.getItem('terminalMultiLinePasteConfirm') !== 'false';

    // Windows Terminal 风格确认框：警告 + 剪贴板内容预览，按钮「仍然粘贴 / 取消」；
    // 勾选「不再询问」等价于关闭「多行粘贴前确认」设置（可在设置里重新打开）。
    // options.dedup=false：同一标题的弹窗允许排队，快速粘贴两次不会把第二次吞掉。
    const confirmMultiLinePaste = async (payload: string): Promise<'paste' | 'cancel'> => {
      const dialog = typeof window !== 'undefined' ? window.lumeDialog : undefined;
      if (!dialog?.choice) return 'paste';
      const allLines = payload.split('\r');
      const preview = allLines.slice(0, 8).join('\n') + (allLines.length > 8 ? '\n…' : '');
      const choice = await dialog.choice(
        `${t('您将粘贴包含多行的文本。如果将此文本粘贴到 shell 中，则可能会导致命令意外执行。是否继续？')}\n\n${t('剪贴板内容（预览）：')}\n${preview}`,
        t('警告'),
        [
          { value: 'paste', label: t('仍然粘贴'), primary: true, shortcut: 'y' },
          { value: 'cancel', label: t('取消'), shortcut: 'n' },
        ],
        t('不再询问'),
        { dedup: false }
      );
      const record = typeof choice === 'object' && choice !== null
        ? choice as { value?: unknown; checked?: unknown }
        : null;
      const value = record ? String(record.value ?? '') : String(choice ?? '');
      if (record?.checked === true) {
        localStorage.setItem('terminalMultiLinePasteConfirm', 'false');
        window.dispatchEvent(new CustomEvent('terminal-multiline-paste-confirm-changed', { detail: false }));
      }
      return value === 'paste' ? 'paste' : 'cancel';
    };

    // 超长粘贴保护：行数超过阈值时，即使关闭了「多行粘贴前确认」也强制确认一次，
    // 并额外提供「仅插入」（不执行，等价把整段文本放进 readline 缓冲区）。
    const confirmLongPaste = async (payload: string, lineCount: number): Promise<'paste' | 'insert' | 'cancel'> => {
      const dialog = typeof window !== 'undefined' ? window.lumeDialog : undefined;
      if (!dialog?.choice) return 'paste';
      const allLines = payload.split('\r');
      const preview = allLines.slice(0, 8).join('\n') + (allLines.length > 8 ? '\n…' : '');
      const choice = await dialog.choice(
        `${t('粘贴内容共 {count} 行，全部执行可能产生预期外的影响。是否继续？', { count: lineCount })}\n\n${t('剪贴板内容（预览）：')}\n${preview}`,
        t('警告'),
        [
          { value: 'paste', label: t('仍然粘贴'), primary: true, shortcut: 'y' },
          { value: 'insert', label: t('仅插入'), shortcut: 'i' },
          { value: 'cancel', label: t('取消'), shortcut: 'n' },
        ],
        '',
        { dedup: false }
      );
      const value = typeof choice === 'object' && choice !== null
        ? String((choice as { value?: unknown }).value ?? '')
        : String(choice ?? '');
      if (value === 'paste') return 'paste';
      if (value === 'insert') return 'insert';
      return 'cancel';
    };

    /** 统一粘贴入口：多行确认后执行前 N-1 行、末行留给用户回车；单行按尾换行插入/执行。 */
    const pasteTextToTerminal = async (text: string, options?: { insertOnly?: boolean }) => {
      const currentTerm = termRef.current;
      const currentWs = wsRef.current;
      if (!currentTerm || !text || !currentWs || currentWs.readyState !== WebSocket.OPEN) {
        currentTerm?.focus();
        return;
      }
      const plan = planTerminalPaste(text);
      if (plan.payload === '') return;

      // 单行：不走逐行执行链，vim/less 等备用屏里也保持旧的「插入 + 按需回车」行为
      // （TUI 里粘贴一行带尾换行 = 插入文本 + 一个回车，是用户预期）。
      if (!plan.multiline) {
        // 粘贴前先看光标行：远端开了 bracketed paste(2004) 时，粘贴内容与随后的回车
        // 都不经过 onData 的屏幕文本记账（2004 分支直接返回），「粘贴带尾换行的命令 →
        // 自动执行」会整条不进历史。干净提示符上粘贴时按粘贴内容补记一条；
        // 接在已输入内容后面（行内已有命令）的粘贴留给 onData，避免把半截当成整条。
        const buf = currentTerm.buffer.active;
        const bufLine = buf.getLine(buf.baseY + buf.cursorY);
        const existing = extractCommandFromBufferLine(bufLine ? bufLine.translateToString(true) : '');
        const pastedCmd = plan.payload.trim();
        currentTerm.paste(plan.payload);
        if (plan.execute) {
          if (!options?.insertOnly && buf.type !== 'alternate' && !existing && !awaitingPasswordRef.current
            && pastedCmd.length > 1 && !/^\d+$/.test(pastedCmd) && !isInteractivePromptText(pastedCmd)) {
            prepareScreenScrollbackRef.current(pastedCmd);
            window.dispatchEvent(new CustomEvent('ssh-command-history', {
              detail: { sessionId: serverIdRef.current, command: pastedCmd, time: new Date().toISOString(), source: 'input' }
            }));
          }
          currentTerm.input('\r');
        }
        currentTerm.focus();
        return;
      }

      // 备用屏（vim / less / top / tmux 等 TUI）的多行粘贴：保持 bracketed paste 整块插入。
      // 逐行补回车会撕裂界面，TUI 自己会接管粘贴语义，也不弹多行确认。
      if (currentTerm.buffer.active.type === 'alternate') {
        currentTerm.paste(plan.payload);
        currentTerm.focus();
        return;
      }

      // 选区粘贴等场景只插入：多行内容整块进 readline 缓冲区，不逐行执行。
      if (options?.insertOnly) {
        currentTerm.paste(plan.payload);
        currentTerm.focus();
        return;
      }

      // 行数先算出来：超长粘贴用更严格的确认（带「仅插入」），与设置开关无关。
      const allLines = plan.payload.split('\r');
      const lineCount = allLines.length;
      if (lineCount > LONG_PASTE_LINES) {
        const action = await confirmLongPaste(plan.payload, lineCount);
        if (termRef.current !== currentTerm) return;
        currentTerm.focus();
        if (action === 'cancel') return;
        if (action === 'insert') {
          currentTerm.paste(plan.payload);
          return;
        }
      } else if (shouldConfirmMultiLinePaste()) {
        const action = await confirmMultiLinePaste(plan.payload);
        // 确认框期间会话可能被重建/销毁，避免往已释放的 xterm 写入
        if (termRef.current !== currentTerm) return;
        currentTerm.focus();
        if (action !== 'paste') return;
      }

      // 多行「换行即发令枪」：门控发送器逐行等提示符回归后执行下一行，避免一次性
      // 灌入时远端 readline 未就绪吞掉行首字符。
      //  - 剪贴板以换行结尾：末行也执行（那个换行就是最后一次回车），全部行 ⇒ 执行
      //    ——例如复制带尾换行的三行，结果是三个 123456 + 新提示符；
      //  - 剪贴板无尾换行：前 N-1 行执行，最后一行只键入留在提示符，等用户自己回车。
      const lines = allLines;
      const tail = plan.executeAll ? '' : (lines.pop() ?? '');

      // 多行粘贴直接写 PTY，不经过 term.onData，命令历史 / screen 滚动兼容需要
      // 在这里按 onData 同一套规则补记，否则粘贴执行的命令不会进历史下拉。
      // 末行（tail）没有执行，等用户真正回车时由 onData 记录，这里跳过。
      for (const line of lines) {
        const cmd = line.trim();
        if (!cmd || awaitingPasswordRef.current) continue;
        prepareScreenScrollbackRef.current(cmd);
        if (cmd.length > 1 && !/^\d+$/.test(cmd)) {
          window.dispatchEvent(new CustomEvent('ssh-command-history', {
            detail: { sessionId: serverIdRef.current, command: cmd, time: new Date().toISOString(), source: 'input' },
          }));
        }
      }

      cancelPacedPasteRef.current?.cancel();
      cancelPacedPasteRef.current = gatedLineSender;
      gatedLineSender.start(lines, tail);
      currentTerm.focus();
    };
    pasteTextToTerminalRef.current = pasteTextToTerminal;

    // 原生 paste 事件（macOS ⌘V / 系统右键菜单）：捕获阶段拦下，同步读 clipboardData
    //（不触发 WebKit 异步剪贴板提示气泡 issue #263），再交给执行器。
    const handleNativePaste = (event: ClipboardEvent) => {
      // 自定义快捷键已接管本次粘贴时，原生路径只负责吞掉默认插入，避免重复粘贴。
      if (Date.now() - lastPasteShortcutAt < 300) {
        event.preventDefault();
        event.stopPropagation();
        return;
      }
      const pastedText = event.clipboardData?.getData('text/plain') ?? '';
      if (!pastedText) return;
      event.preventDefault();
      event.stopPropagation();
      void pasteTextToTerminal(pastedText);
    };
    containerRef.current?.addEventListener('paste', handleNativePaste, true);

    // ── 自定义快捷键 ──────────────────────────────────────────────

    // 初始化快捷键缓存（移出按键热路径，仅在首次或变更时读取）
    if (shortcutsRef.current === null) {
      let defaults: Record<string, string>;
      try {
        const saved = localStorage.getItem('appShortcuts');
        defaults = saved
          ? { ...DEFAULT_TERMINAL_SHORTCUTS, ...JSON.parse(saved) }
          : { ...DEFAULT_TERMINAL_SHORTCUTS };
      } catch (_) {
        defaults = { ...DEFAULT_TERMINAL_SHORTCUTS };
      }
      shortcutsRef.current = defaults;
    }

    // 快捷键处理逻辑见 terminalKeyEventHandler.ts（原回调体原样搬移）
    term.attachCustomKeyEventHandler(createTerminalKeyEventHandler({
      term,
      shortcutsRef,
      wsRef,
      termRef,
      termSearchInputRef,
      setShowTermSearch,
      setTermSearchQuery,
      pasteTextToTerminal,
      markPasteHandled,
      pasteTerminalSelectionToTerminal,
    }));

    // ── WebSocket 连接 & Predictive Local Echo ─────────────────────
    let ws: WebSocket | null = null;
    let wsConnecting = false;
    let cancelled = false;
    // 本地回显预测过滤（预测队列 / 流式解码 / 残留转义序列）见 terminalLocalEchoFilter.ts
    const echoFilter = createTerminalLocalEchoFilter();
    // 重置高亮流式解码器，避免上一次连接的残留字节污染本次输出
    hlDecoderRef.current = new TextDecoder();
    // 同步重置前景色状态：上次连接可能在颜色区间未闭合时断开（fgActive=true），
    // 不清掉会让新连接开局误判为「前景色已激活」而哑火高亮
    hlStateRef.current = createHighlightState();

    const connectWebSocket = () => {
      if (cancelled || wsConnecting || statusRef.current !== 'connected' || wsRef.current) return;
      wsConnecting = true;
      // 并行获取端口与鉴权 token，后端要求连接时通过 ?token=xxx 携带，防止本机恶意进程注入命令
      Promise.all([AppGo.GetWsPort(), AppGo.GetWsToken()]).then(([port, token]) => {
        if (cancelled || statusRef.current !== 'connected' || wsRef.current || !port || !termRef.current) return;
        const tokenQuery = token ? `?token=${encodeURIComponent(token)}` : '';
        const currentWs = new WebSocket(`ws://127.0.0.1:${port}/ws/${sessionId}${tokenQuery}`);
        ws = currentWs;
        currentWs.binaryType = 'arraybuffer';
        wsRef.current = currentWs;
        currentWs.onclose = () => {
          if (wsRef.current === currentWs) wsRef.current = null;
        };

      currentWs.onopen = () => {
        // 重置本地 bracketed paste 状态：WS 建连 = 远端 PTY 新建，终端模式默认全 OFF。
        // SSH 重连不重建 xterm，上一个会话（如 bash）留下的 2004(ON) 会残留：粘贴被
        // 包裹成 \x1b[200~...\x1b[201~ 发给远端，而 busybox ash 不支持 bracketed
        // paste——read_key 把 \x1b[200~ 当未知 ESC 序列，连同跟随的字节一起吞掉
        // （实测吞掉 \x1b[200~tail -fn+1，只剩 /reinstall.log 被当命令执行）。
        // 本地写 \x1b[?2004l 关闭 xterm 的 2004（不发给远端，无可见输出）；新远端
        // 若支持（bash/zsh），起 shell 后会重新发 \x1b[?2004h 自动恢复包裹行为。
        termRef.current?.write('\x1b[?2004l');
        // 补发一次初始尺寸：终端首次 fit 发生在 onResize 订阅之前，那次
        // 尺寸变化事件被错过，本地 PTY 可能长期停留在出生尺寸；这里主动
        // 同步一次，同时给 SIGWINCH 会重绘提示符的 shell（bash/zsh）兜底自愈机会。
        // 必须先清掉 lastSentPTYSizeRef 去重状态，否则这次补发会被静默丢弃：
        //   · 会话仍在 connecting 时前端就发过尺寸，后端当时还没有 PTY（丢弃）却已记入去重；
        //   · 本地/串口重连（wsRebuildKey）复用同一 sessionId，但后端会以 80x24 重建 PTY。
        // 代价：尺寸未变时 Linux 内核不会产生 SIGWINCH（仅在 winsize 变化时才发），
        // Windows ConPTY 会无条件重设一次控制台尺寸、可能多一次重绘；相比 PTY 长期停在
        // 出生尺寸导致远端按 80 列折行，这个代价可接受。
        lastSentPTYSizeRef.current = { cols: 0, rows: 0 };
        if (termRef.current) {
          scheduleDebouncedPTYResize(termRef.current.cols, termRef.current.rows, true, 'onopen');
        }
      };

      currentWs.onmessage = (ev) => {
        if (!termRef.current) return;
        // 在原始数据上检测清屏序列（不依赖后续文本处理路径）
        const rawBytes = typeof ev.data === 'string' ? null : new Uint8Array(ev.data);
        // 统一解码：高亮开启时整个连接只用一个流式解码器（hlDecoderRef），
        // 避免「快速路径 / 回显过滤路径」各自持有一个解码器导致跨帧 UTF-8 失步损坏
        const incomingText = (keywordHighlightEnabledRef.current && rawBytes)
          ? hlDecoderRef.current.decode(rawBytes, { stream: true })
          : null;
        if (timestampsEnabledRef.current) {
          if (typeof ev.data === 'string' && (ev.data.includes('\x1b[2J') || ev.data.includes('\x1b[3J'))) {
            handleClearScreen();
          } else if (rawBytes && rawBytes.includes(0x1b)) {
            for (let i = 0; i <= rawBytes.length - 4; i++) {
              if (rawBytes[i] === 0x1b && rawBytes[i+1] === 0x5b && (rawBytes[i+2] === 0x32 || rawBytes[i+2] === 0x33) && rawBytes[i+3] === 0x4a) {
                handleClearScreen();
                break;
              }
            }
          }
        }

          // 检测密码提示，标记下一行输入为密码（不记入命令历史）
        if (!awaitingPasswordRef.current) {
          const probeText = incomingText ?? (typeof ev.data === 'string' ? ev.data : textDecoder.decode(ev.data));
          // ponytail: 只在最后一行像密码/验证码提示时触发（关键词 + 行尾冒号），
          // 避免 "admin password: xxx" 之类信息性输出误判，导致下一条普通命令被跳过。
          // 行尾冒号是强约束，关键词可适度放宽：覆盖 OTP/MFA/Token 等验证码提示
          const lastLine = (probeText.split(/\r?\n/).pop() || '').trim();
          if (/(password|passwd|passphrase|密码|verification|otp|token|2fa|mfa|auth.*code)/i.test(lastLine) && /[:：]\s*$/.test(lastLine)) {
            awaitingPasswordRef.current = true;
          }
        }

        const shouldFilterIncomingText = echoFilter.shouldFilterIncomingText(localEchoRef.current)

        if (!shouldFilterIncomingText) {
          echoFilter.noteFastPath();
          smartWrite(incomingText ?? (typeof ev.data === 'string' ? ev.data : new Uint8Array(ev.data)));
          return;
        }

        const text = incomingText ?? (typeof ev.data === 'string' ? ev.data : echoFilter.decodeStream(new Uint8Array(ev.data)));
        // 写回经过滤的文本（整帧不完整时 filterIncoming 返回 null，跳过写入）
        const newText = echoFilter.filterIncoming(text);
        if (newText === null) {
          return;
        }
        smartWrite(newText);
      };

      currentWs.onerror = (e) => warnDev('[Terminal] WebSocket error', e);
      }).finally(() => {
        wsConnecting = false;
      });
    };
    connectWebSocketRef.current = connectWebSocket;
    connectWebSocket();

    // ── 历史指令记录 + 输入直觉 + Local Echo ────────────────────────
    let localInputLength = 0; // 用于保护提示符，防止退格越界
    let pendingCmdReliable = true;

    // ── 历史指令落库 ────────────────────────────────────────────────
    // 回车路径的落库出口（多行粘贴另有自己的记账路径，见下方 pasteTextToTerminal）。
    // 过滤口径与旧逻辑保持一致。
    const pushCommandHistory = (command: string) => {
      if (!command || command.length <= 1 || /^\d+$/.test(command)) return;
      window.dispatchEvent(new CustomEvent('ssh-command-history', {
        detail: { sessionId: serverIdRef.current, command, time: new Date().toISOString(), source: 'input' }
      }));
    };
    // ── OSC 133 语义提示符：让 shell 自己上报「执行了什么命令」 ─────────
    //
    // fish 4.x 与带 shell integration 的 bash / zsh 会发 OSC 133 A/B/C/D，
    // 其中 C 上的 cmdline_url 就是 shell 实际执行的命令行。有它就不必再从屏幕
    // 文本里剥提示符——提示符长什么样都无所谓。这正是 issue #423 的根因修复：
    // fish 默认提示符 `user@host ~>` 的结尾是 `>`，不在剥离白名单里，历史被存成
    // 「提示符+命令」，Run Again 再把提示符当命令发出去，报 `Unknown command`。
    //
    // 不上报 OSC 133 的 shell（bash 默认、PowerShell、WSL 等）行为不变：
    // 状态机直接返回 immediate，回车即按屏幕文本落库。
    // 具体状态迁移与边界（Run Again 不重复记账、shell 中途被替换等）见
    // utils/shellIntegrationHistory.ts，那里有离线用例覆盖。
    const shellIntegrationHistory = createShellIntegrationHistory({
      onCommand: pushCommandHistory,
    });
    const shellIntegrationDisposable = term.parser.registerOscHandler(
      133,
      (data) => shellIntegrationHistory.handleMark(data),
    );

    const dataDisposable = term.onData((data) => {
      if ((statusRef.current === 'closed' || statusRef.current === 'error') && (data.includes('\r') || data.includes('\n'))) {
        window.dispatchEvent(new CustomEvent('ssh-reconnect-trigger', { detail: sessionId }));
        return;
      }

      // 粘贴等多字符输入：把 \\r\\n / \\n 收成单个 \\r，保证 bash 的 \\ 续行不断
      let out = data;
      if (out.length > 1 && /[\r\n]/.test(out)) {
        out = normalizeTerminalPasteText(out);
      }

      userPinnedRef.current = false;

      if (wsRef.current?.readyState === WebSocket.OPEN) {
        // 用户手工输入打断多行粘贴时，不能丢掉剩余行：真实终端里粘贴的字节早已全部
        // 进入 PTY，用户输入只会排在后面。这里先把剩余行一次性补发，再发本次输入。
        cancelPacedPasteRef.current?.flush();
        if (out.includes('\x1b[200~')) {
          // bracketed paste：整块透传，远端 readline 字面插入不执行，不拆行不补 \r
          wsRef.current.send(textEncoder.encode(out));
        } else if (out.length > 1 && out.includes('\r')) {
          // 远端未开 bracketed paste(2004) 时的回退：逐行发送 + 提示符回归门控(实现见上方)
          cancelPacedPasteRef.current = gatedLineSender;
          gatedLineSender.start(out.split('\r'));
        } else {
          wsRef.current.send(textEncoder.encode(out));
        }
      }

      // ── 命令记录：优先读取终端可见缓冲区的当前行（屏幕上实际渲染、
      // 真正被 shell 执行的命令），可正确捕捉 Tab 补全 / 方向键调历史 /
      // Ctrl+R 等 shell 编辑结果；pendingCmdRef 仅在缓冲读取失败时作兜底。
      if (out.includes('\r') || out.includes('\n')) {
        // 备用屏里回车通常不是 shell 命令（vim/less 等 TUI），跳过；
        // 但 tmux 的备用屏里跑的是 shell，仍要记录。
        if (term.buffer.active.type === 'alternate' && !tmuxActive) {
          pendingCmdRef.current = '';
          return;
        }
        // bracketed paste 只是整块"插入到 readline 缓冲区"，此刻远端还没执行、缓冲区
        // 也尚未渲染出粘贴内容；从这里取命令会把转义残留（[200~ / [201~）写进命令历史。
        // 多行粘贴的提交动作由紧随其后的回车事件记录（见 pasteTextToTerminal），这里跳过。
        if (out.includes('\x1b[200~')) {
          pendingCmdRef.current = '';
          pendingCmdReliable = true;
          return;
        }
        // 多行粘贴：只把最后一行之前的可见内容并入历史，避免把整段 paste 拆烂
        const lines = out.split(/\r/).filter((line, i, arr) => i < arr.length - 1 || line.length > 0);
        if (lines.length > 1) {
          for (const line of lines) {
            const piece = line.replace(/[\x00-\x1F\x7F]/g, '');
            if (piece) pendingCmdRef.current += (pendingCmdRef.current ? ' ' : '') + piece;
          }
        } else {
          const nlIdx = out.search(/[\r\n]/);
          if (nlIdx > 0) {
            pendingCmdRef.current += out.slice(0, nlIdx).replace(/[\x00-\x1F\x7F]/g, '');
          }
        }
        let cmd = '';
        const buf = term.buffer.active;
        let promptFilteredThisTurn = false;
        let cursorLineIsShellPrompt = false;
        if (buf) {
          // 长命令在终端里会折行，光标停在最后一段。只读光标行会把历史记成最后一截
          // （如 `--mirror https://…/`），因此先向前跨过 isWrapped 续行，再拼成完整逻辑行。
          // 中间折行段不裁剪行尾：折行点落在空格上时，空格属于命令本身。
          const cursorLine = buf.baseY + buf.cursorY;
          let startLine = cursorLine;
          while (startLine > 0 && buf.getLine(startLine)?.isWrapped) startLine -= 1;
          let text = '';
          for (let y = startLine; y <= cursorLine; y += 1) {
            const row = buf.getLine(y);
            if (row) text += row.translateToString(y === cursorLine);
          }
          cursorLineIsShellPrompt = isShellPromptLine(text);
          cmd = extractCommandFromBufferLine(text);
          // 含控制字符（C0 0x00-0x1F / DEL / C1 0x80-0x9F，多为 ANSI 序列残留）
          // 或交互脚本提示：视为无效，回退到逐字符累加。注意保留合法 Unicode
          // （如提示符 ❯、中文路径、emoji 参数），不再按"非 ASCII"一刀切丢弃。
          const hasControl = /[\x00-\x1F\x7F-\x9F]/.test(cmd);
          const isPrompt = isInteractivePromptText(cmd);
          if (hasControl || isPrompt) {
            promptFilteredThisTurn = true;
            cmd = '';
          }
        }
        const pending = pendingCmdRef.current.trim();
        // tmux 备用屏：只在下述情况记录，避免把 tmux 画面内容当成命令写进历史：
        //   - 有可见键入（普通输入）；
        //   - 或光标行确实是 shell 提示符行（粘贴后回车、↑ 调历史时 pending 为空）。
        if (term.buffer.active.type === 'alternate' && !pending && !cursorLineIsShellPrompt) {
          return;
        }
        if (!promptFilteredThisTurn) {
          if (!cmd) {
            cmd = pending;
          } else if (pendingCmdReliable && pending) {
            const c = cmd.toLowerCase(), p = pending.toLowerCase();
            if (!c.startsWith(p) && !p.startsWith(c)) cmd = '';
          }
        }
        if (!awaitingPasswordRef.current) {
          prepareScreenScrollbackRef.current(cmd);
        }
        // 落库：支持 OSC 133 的会话先把屏幕文本版本挂起，等 C 上的权威命令行
        // （几毫秒后）；不支持的会话照旧立刻落库，行为不变。
        // 空输入（空回车）不入队：它不会有 C，入队会吃掉下一条命令的 C
        // （fish 对空命令不触发 preexec，见 #423 评审意见）。
        if (!awaitingPasswordRef.current && cmd) {
          const historyOutcome = shellIntegrationHistory.submitCommand(cmd);
          if (historyOutcome === 'immediate' && cmd.length > 1 && !/^\d+$/.test(cmd)) {
            pushCommandHistory(cmd);
          }
        }
        // 非密码输入且提交了实际命令：进入"等待命令完成"状态，
        // 待提示符回归（onWriteParsed 检测）时派发 ssh-command-finished 事件，
        // 供文件管理器自动刷新当前目录。
        awaitingCommandFinishRef.current = !awaitingPasswordRef.current && cmd.length > 0;
        awaitingPasswordRef.current = false;
        pendingCmdRef.current = '';
        pendingCmdReliable = true;
      } else if (out === '\x7F' || out === '\b') {
        pendingCmdRef.current = pendingCmdRef.current.slice(0, -1);
      } else if (!/[\x00-\x1F\x7F]/.test(out)) {
        pendingCmdRef.current += out;
      } else if (out === '\x03' || out === '\x04') {
        pendingCmdRef.current = '';
        pendingCmdReliable = true;
        // Ctrl+C/D 取消当前输入：该输入不会执行、也不会有 C，挂起项必须立刻丢弃，
        // 否则会被下一条命令的 C 错配。
        shellIntegrationHistory.reset();
        if (!screenScrollbackRef.current.active) screenScrollbackRef.current.pending = false;
        awaitingPasswordRef.current = false; // Ctrl+C/D 取消当前输入，重置密码等待状态，避免下一条普通命令被误跳过
      } else {
        pendingCmdReliable = false;
      }

      // Local Echo 逻辑 (恢复默认开启)
      if (localEchoRef.current) {
        // 如果输入中不包含控制字符（如方向键、Esc、退格等），则视作常规可见输入（支持多字符连击或粘贴）
        if (!/[\x00-\x1F\x7F]/.test(out)) {
          // 由于 JavaScript 中部分多字节字符的 length 表现，这里按照字符串常规长度累加是安全的。
          // 因为退格也是按字符来删的。
          localInputLength += out.length;
          for (let i = 0; i < out.length; i++) {
            echoFilter.pushPendingEcho(out[i]);
          }
          term.write(out);
        } else if (out === '\x7F') { // Backspace
          // 仅当我们确信这是用户刚刚输入的字符时，才在本地执行退格预测。
          // 否则（localInputLength <= 0），将退格完全交还给服务器，保护提示符不被删除。
          if (localInputLength > 0) {
            localInputLength--;
            echoFilter.pushPendingEcho(out);
            term.write('\b \b'); // 本地立即执行退格效果
          }
        } else if (out === '\r' || out === '\n' || out === '\r\n' || (out.length > 1 && /[\r\n]/.test(out))) {
          localInputLength = 0;
        } else {
          // 遇到方向键、Ctrl快捷键（如 Ctrl+C/D/Z）等控制符，
          // 立刻清零预测输入长度，安全退回到服务器渲染模式
          localInputLength = 0;
        }
      }

    });

    const resizeDisposable = term.onResize(({ cols, rows }) => {
      scheduleDebouncedPTYResize(cols, rows, false, 'onResize');
      scheduleGutterSync();
      scheduleLinkUnderlineSync();
    });
    // 首帧同步常驻下划线
    scheduleLinkUnderlineSync();

    return () => {
      cancelled = true;
      if (connectWebSocketRef.current === connectWebSocket) connectWebSocketRef.current = null;
      scrollDisposable.dispose();
      lineFeedDisposable.dispose();
      writeParsedDisposable.dispose();
      bufferChangeDisposable.dispose();
      screenAltModeSetDisposable.dispose();
      screenAltModeResetDisposable.dispose();
      selectionSnapshotDisposable.dispose();
      mouseModeDisposables.forEach((d) => d.dispose());
      if (mouseModeTimer !== undefined) clearTimeout(mouseModeTimer);
      resizeDisposable.dispose();
      dataDisposable.dispose();
      try { shellIntegrationDisposable.dispose(); } catch (_) {}
      // 卸载时取消挂起的 OSC 133 兜底落库，避免向已销毁会话派发历史事件
      try { shellIntegrationHistory.dispose(); } catch (_) {}
      try { linkProviderDisposable.dispose(); } catch (_) {}
      try { searchResultsDisposable.dispose(); } catch (_) {}
      try { searchAddon.dispose(); } catch (_) {}
      if (gutterSyncRAFRef.current !== null) {
        cancelAnimationFrame(gutterSyncRAFRef.current);
        gutterSyncRAFRef.current = null;
      }
      if (linkUnderlineSyncRAFRef.current !== null) {
        cancelAnimationFrame(linkUnderlineSyncRAFRef.current);
        linkUnderlineSyncRAFRef.current = null;
      }
      if (linkUnderlineLayerRef.current) linkUnderlineLayerRef.current.innerHTML = '';
      clearTimeout(fitTimer);
      // 取消挂起的防抖 PTY resize，避免拆卸后仍向会话发送过期尺寸
      if (ptyResizeTimerRef.current) {
        clearTimeout(ptyResizeTimerRef.current);
        ptyResizeTimerRef.current = null;
      }
      cancelPacedPasteRef.current?.cancel();
      cancelPacedPasteRef.current = null;
      if (vpEl) vpEl.removeEventListener('scroll', onTermScroll);
      window.removeEventListener('terminal-scroll-to-bottom', handleScrollToBottomRequest);
      // 移除 wheel / paste 监听器，避免内存泄漏
      containerRef.current?.removeEventListener('wheel', wheelHandler);
      containerRef.current?.removeEventListener('paste', handleNativePaste, true);
      if (pasteTextToTerminalRef.current === pasteTextToTerminal) pasteTextToTerminalRef.current = null;
      if (ws) { try { ws.close(); } catch (_) {} }
      if (wsRef.current === ws) wsRef.current = null;
      tsClear(); // 清理时间戳
      cbClear(); // 清理命令块边框
      if (window.__luminTerminalSnapshots?.[sessionId]) {
        delete window.__luminTerminalSnapshots[sessionId];
      }
      smartWriteRef.current = null;
      screenScrollbackRef.current.pending = false;
      screenScrollbackRef.current.active = false;
      prepareScreenScrollbackRef.current = () => {};
      alternateBufferActiveRef.current = false;
      termRef.current     = null;
      fitAddonRef.current = null;
      searchAddonRef.current = null;
      // xterm Viewport 构造里 setTimeout(syncScrollArea) 无句柄；StrictMode 先 dispose 再触发会读空 renderer.dimensions
      // 延后 dispose，让该 setTimeout 先跑完（同队列 FIFO）
      const termToDispose = term;
      setTimeout(() => {
        try { termToDispose.dispose(); } catch (_) {}
      }, 0);
    };
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId, wsRebuildKey]);

  // ── 监听字体大小修改事件 ──────────────────────────────────────
  useEffect(() => {
    const handleFontSizeChange = (e: Event) => {
      if (termRef.current) {
        termRef.current.options.fontSize = (e as CustomEvent<number>).detail;
        if (fitAddonRef.current) {
          try { fitAddonRef.current.fit(); } catch (_) {}
        }
        scheduleGutterSync();
      }
    };
    window.addEventListener('terminal-font-size-changed', handleFontSizeChange);
    return () => window.removeEventListener('terminal-font-size-changed', handleFontSizeChange);
  }, []);

  // SSH/本地/串口断开时终端组件会保活以保留输出；单独关闭 WS，释放
  // 浏览器连接和 Go ReadMessage goroutine。重连后只重建 WS，不重建 xterm。
  useEffect(() => {
    if (status === 'closed' || status === 'error') {
      screenScrollbackRef.current.pending = false;
      screenScrollbackRef.current.active = false;
      const actualAlternate = termRef.current?.buffer.active.type === 'alternate';
      alternateBufferActiveRef.current = actualAlternate;
      setAlternateBufferActive(actualAlternate);
      const ws = wsRef.current;
      wsRef.current = null;
      if (ws) {
        try { ws.close(); } catch (_) {}
      }
      return;
    }
    if (status === 'connected') {
      connectWebSocketRef.current?.();
    }
  }, [status]);

  // ── 状态变化提示 ─────────────────────────────────────────────────
  useEffect(() => {
    if (!termRef.current) return;
    const sw = smartWriteRef.current;
    const writeMsg = (msg: string) => {
      if (sw) sw(msg);
      else termRef.current?.write(msg);
    };
    if (status === 'error') {
      writeMsg('\r\n\x1b[31m✗ ' + t('连接失败') + '\x1b[0m\r\n');
    } else if (status === 'closed') {
      writeMsg('\r\n\x1b[33m⚠ ' + t('已断开') + '\x1b[0m\r\n');
    }
  }, [status]);

  const safeFit = useCallback((immediate = false) => {
    if (!termRef.current || !fitAddonRef.current || !containerRef.current) return;
    const rect = containerRef.current.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;
    try {
      const term = termRef.current;
      const dims = fitAddonRef.current.proposeDimensions();
      if (!dims || isNaN(dims.cols) || isNaN(dims.rows)) return;
      const MIN_COLS = 20;
      const MIN_ROWS = 2;
      let cols = Math.max(MIN_COLS, dims.cols);
      let rows = Math.max(MIN_ROWS, dims.rows);
      // ── 按轴去抖 ──
      // 某个轴的容器像素尺寸没变时，proposeDimensions 在该轴上仍可能因为字体度量/取整
      // 抖动给出 ±1 差异（实测：容器像素尺寸不变、列数 139→140）。那不是真实尺寸变化：
      // 本地重排纯属浪费，发给 PTY 更会让远端 shell 收到 SIGWINCH、用 readline 重绘提示行，
      // 把「不以换行结束的最后一行」整行擦掉。该轴尺寸真变了（窗口/面板/输入栏撑高）时照常同步。
      const lastRect = lastFitRectRef.current;
      if (lastRect) {
        if (Math.abs(lastRect.w - rect.width) <= 0.5 && term.cols !== cols) cols = term.cols;
        if (Math.abs(lastRect.h - rect.height) <= 0.5 && term.rows !== rows) rows = term.rows;
      }
      lastFitRectRef.current = { w: rect.width, h: rect.height };
      if (term.cols !== cols || term.rows !== rows) {
        term.resize(cols, rows);
      }
      scheduleDebouncedPTYResize(cols, rows, immediate, 'safeFit');

      // xterm 5 在后台（display:none）时 IntersectionObserver 会将 RenderService 设为 paused，
      // 导致尺寸虽然更新但 renderer canvas 仍停留在旧高度，Viewport 因计算出 scrollHeight > height 而误显示滚动条。
      // 此处主动解除 pause、冲刷任务队列、同步尺寸并触发 Viewport 重新计算，彻底消除切标签后误显滚动条的问题。
      try {
        const core = (term as any)._core;
        if (core?._renderService) {
          if (core._renderService._isPaused) {
            core._renderService._isPaused = false;
            core._renderService._pausedResizeTask?.flush();
          }
          core._renderService.handleResize?.(cols, rows);
          core._renderService.refreshRows?.(0, rows - 1);
        }
        const buf = term.buffer.active;
        const targetLine = userPinnedRef.current ? Math.min(buf.viewportY, buf.baseY) : buf.baseY;
        if (!userPinnedRef.current) {
          term.scrollToBottom();
        }
        if (core?._viewport) {
          core._viewport._latestYDisp = targetLine;
          core._viewport.scrollToLine?.(targetLine, true);
          core._viewport.queueSync?.(targetLine);
        }
      } catch (_) {}

      // 安排下一帧（RAF）再次确认底部同步，防止 xterm 内部异步 refresh 回调覆盖底部位置
      requestAnimationFrame(() => {
        try {
          const t = termRef.current;
          if (!t) return;
          const b = t.buffer.active;
          const c = (t as any)._core;
          if (!userPinnedRef.current) {
            t.scrollToBottom();
            if (c?._viewport) {
              c._viewport._latestYDisp = b.baseY;
              c._viewport.scrollToLine?.(b.baseY, true);
              c._viewport.queueSync?.(b.baseY);
            }
          }
        } catch (_) {}
      });
    } catch (e) {
      warnDev('[Terminal] safeFit error:', e);
    }
  }, [scheduleDebouncedPTYResize]);

  // ── 监听容器与窗口大小变化以及侧边栏切换进行自适应 ─────────────────
  useEffect(() => {
    if (!isActive || !containerRef.current) return;

    let resizeTimer: ReturnType<typeof setTimeout> | null = null;
    const panelTimers = new Set<ReturnType<typeof setTimeout>>();
    const panelRAFs = new Set<number>();
    const schedulePanelTimer = (delay: number) => {
      const timer = setTimeout(() => {
        panelTimers.delete(timer);
        safeFit(true);
      }, delay);
      panelTimers.add(timer);
    };
    const schedulePanelRAF = (callback: () => void) => {
      const raf = requestAnimationFrame(() => {
        panelRAFs.delete(raf);
        callback();
      });
      panelRAFs.add(raf);
    };
    const observer = new ResizeObserver((entries) => {
      for (const entry of entries) {
        if (entry.contentRect.width > 0 && entry.contentRect.height > 0) {
          if (resizeTimer) clearTimeout(resizeTimer);
          resizeTimer = setTimeout(() => {
            safeFit(false);
          }, 30);
        }
      }
    });

    observer.observe(containerRef.current);

    let windowResizeTimer: ReturnType<typeof setTimeout> | null = null;
    const handleWindowResize = () => {
      if (windowResizeTimer) clearTimeout(windowResizeTimer);
      windowResizeTimer = setTimeout(() => {
        safeFit(false);
      }, 30);
    };
    window.addEventListener('resize', handleWindowResize);

    const handleAIPanelChange = () => {
      // 侧边栏/AI面板展开或收起时，采用多阶段自适应确保尺寸与底部锚定完全就绪
      safeFit(true);
      schedulePanelRAF(() => {
        safeFit(true);
        schedulePanelRAF(() => {
          safeFit(true);
        });
      });
      schedulePanelTimer(60);
      schedulePanelTimer(150);
    };
    window.addEventListener('ai-panel-visibility-changed', handleAIPanelChange);

    return () => {
      if (resizeTimer) clearTimeout(resizeTimer);
      if (windowResizeTimer) clearTimeout(windowResizeTimer);
      observer.disconnect();
      panelTimers.forEach((timer) => clearTimeout(timer));
      panelRAFs.forEach((raf) => cancelAnimationFrame(raf));
      window.removeEventListener('resize', handleWindowResize);
      window.removeEventListener('ai-panel-visibility-changed', handleAIPanelChange);
    };
  }, [isActive, safeFit]);

  // ── 终端切换回来时，多阶段重新自适应 ──────────────────────────────
  useEffect(() => {
    if (!isActive) return;

    // 多阶段重适应：立即执行、RAF 执行、double-RAF 以及 60ms/150ms/300ms 延迟，
    // 覆盖标签切换后容器 display:flex 恢复、子标签栏渲染以及 CSS 布局完全就绪的各个阶段
    safeFit(true);
    let raf2: number | null = null;
    const raf1 = requestAnimationFrame(() => {
      safeFit(true);
      raf2 = requestAnimationFrame(() => {
        safeFit(true);
      });
    });
    const t1 = setTimeout(() => safeFit(true), 60);
    const t2 = setTimeout(() => safeFit(true), 150);
    const t3 = setTimeout(() => safeFit(true), 300);

    return () => {
      cancelAnimationFrame(raf1);
      if (raf2 !== null) cancelAnimationFrame(raf2);
      clearTimeout(t1);
      clearTimeout(t2);
      clearTimeout(t3);
    };
  }, [isActive, safeFit]);
}
