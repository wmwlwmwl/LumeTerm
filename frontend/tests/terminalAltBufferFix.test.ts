// 备用屏 resize 补丁回归用例。
//
// 背景：xterm.js 6.0.0 #6163 —— Buffer.resize 只在 lines.length > 0 时缩小
// lines.maxLength。备用屏首次使用前为空，若此时缩小行数，maxLength 会停留在
// 旧的大行数；之后 tmux 在备用屏底部滚动会产生幻影回滚（ybase > 0），最大化时
// 旧画面被拉回视口，表现为终端上方残留旧内容。
import test from 'node:test';
import assert from 'node:assert/strict';
import { patchAltBufferResize } from '../src/components/terminal/terminalAltBufferFix.ts';

// 复刻 xterm 6.0.0 Buffer.resize 的缺陷：lines.length === 0 时只增不减 maxLength。
function createFakeAltBuffer(initialRows: number) {
  const alt = {
    lines: { length: 0, maxLength: initialRows },
    resize(_cols: number, rows: number) {
      if (rows > alt.lines.maxLength) alt.lines.maxLength = rows;
      if (alt.lines.length > 0 && rows < alt.lines.maxLength) alt.lines.maxLength = rows;
    },
  };
  return alt;
}

test('空备用屏缩小时 maxLength 跟随新行数', () => {
  const alt = createFakeAltBuffer(24);
  patchAltBufferResize(alt);
  alt.resize(80, 10);
  assert.equal(alt.lines.maxLength, 10, '空备用屏缩小后 maxLength 应等于新行数');
});

test('备用屏非空时保持原 resize 行为', () => {
  const alt = createFakeAltBuffer(24);
  patchAltBufferResize(alt);
  alt.lines.length = 24;
  alt.resize(80, 10);
  assert.equal(alt.lines.maxLength, 10, '非空备用屏缩小仍由原 resize 收缩 maxLength');
});

test('字段缺失时补丁静默跳过', () => {
  assert.doesNotThrow(() => patchAltBufferResize(null));
  assert.doesNotThrow(() => patchAltBufferResize(undefined));
});
