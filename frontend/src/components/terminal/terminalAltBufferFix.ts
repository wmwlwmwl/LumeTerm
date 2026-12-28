// xterm.js 6.0.0 的 Buffer.resize 只在 lines.length > 0 时缩小 lines.maxLength
// （xtermjs/xterm.js#6163）。备用屏首次使用前是空的，若此时终端行数被缩小，
// maxLength 会停留在旧的大行数；之后 tmux 在备用屏底部滚动会 push 新行并递增
// ybase（幻影回滚），最大化时 Buffer.resize 的 ybase-- 分支把旧画面拉回视口。
// 这里在每次 resize 后把空备用屏的 maxLength 同步为新行数，等价于上游 #6164 的修复。
// ponytail: 依赖 xterm 内部字段 _core.buffers.alt；升级到包含 #6163 修复的 xterm 后可删除。
export interface AltBufferLike {
  lines: { length: number; maxLength: number };
  resize: (cols: number, rows: number) => void;
}

export function patchAltBufferResize(alt: AltBufferLike | null | undefined): void {
  if (!alt || typeof alt.resize !== 'function' || !alt.lines) return;
  const originalResize = alt.resize.bind(alt);
  alt.resize = (cols: number, rows: number) => {
    originalResize(cols, rows);
    if (alt.lines.length === 0 && rows > 0) {
      alt.lines.maxLength = rows;
    }
  };
}
