import type { Terminal as XTerm } from '@xterm/xterm';

export const PTY_MIN_COLS = 20;
export const PTY_MIN_ROWS = 2;

/** xterm 当前单元格尺寸（css px）；拿不到时返回 0 */
export function readTermCellSize(term: XTerm | null): { w: number; h: number } {
  const cell = (term as unknown as {
    _core?: { _renderService?: { dimensions?: { css?: { cell?: { width?: number; height?: number } } } } };
  } | null)?._core?._renderService?.dimensions?.css?.cell;
  return { w: cell?.width ?? 0, h: cell?.height ?? 0 };
}

export function clampPtyCols(cols: number): number {
  return Math.max(PTY_MIN_COLS, cols);
}

export function clampPtyRows(rows: number): number {
  return Math.max(PTY_MIN_ROWS, rows);
}
