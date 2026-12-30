import { useCallback, useRef } from 'react';
import type * as React from 'react';
import type { Terminal as XTerm } from '@xterm/xterm';
import type { FitAddon } from '@xterm/addon-fit';
import * as AppGo from '../../../bindings/lumeterm/internal/wailsapp/app';
import { warnDev } from '../../utils/devLog';
import { clampPtyCols, clampPtyRows, readTermCellSize } from './terminalPtyModel.ts';

export function useTerminalPtyResize(deps: {
  sessionId: string;
  containerRef: React.RefObject<HTMLDivElement | null>;
  termRef: React.RefObject<XTerm | null>;
  fitAddonRef: React.RefObject<FitAddon | null>;
  inputBarGrowthRef: React.RefObject<number>;
  userPinnedRef: React.RefObject<boolean>;
}) {
  const { sessionId, containerRef, termRef, fitAddonRef, inputBarGrowthRef, userPinnedRef } = deps;
  const lastSentPTYSizeRef = useRef<{ cols: number; rows: number }>({ cols: 0, rows: 0 });
  const ptyResizeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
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
    const clampedCols = clampPtyCols(cols);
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
    const clampedRows = clampPtyRows(resolvedRows);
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

  const safeFit = useCallback((immediate = false) => {
    if (!termRef.current || !fitAddonRef.current || !containerRef.current) return;
    const rect = containerRef.current.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;
    try {
      const term = termRef.current;
      const dims = fitAddonRef.current.proposeDimensions();
      if (!dims || isNaN(dims.cols) || isNaN(dims.rows)) return;
      let cols = clampPtyCols(dims.cols);
      let rows = clampPtyRows(dims.rows);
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

  return {
    scheduleDebouncedPTYResize,
    safeFit,
    lastSentPTYSizeRef,
    ptyResizeTimerRef,
    lastFitRectRef,
  };
}
