import test from 'node:test';
import assert from 'node:assert/strict';
import { computeTooltipPosition } from '../src/components/fileEditor/tooltipPosition.ts';

const host = { width: 620, height: 500 };
const tooltip = { width: 120, height: 28 };

test('空间足够时提示放在按钮下方并水平居中', () => {
  const pos = computeTooltipPosition(host, { left: 300, top: 60, width: 16, height: 16 }, tooltip);
  assert.deepEqual(pos, { left: 248, top: 82 });
});

test('下方放不下时翻到按钮上方', () => {
  const pos = computeTooltipPosition(host, { left: 300, top: 470, width: 16, height: 16 }, tooltip);
  assert.equal(pos.top, 436);
});

test('靠近右边缘时水平位置被钳制在容器内', () => {
  const pos = computeTooltipPosition(host, { left: 610, top: 60, width: 16, height: 16 }, tooltip);
  assert.equal(pos.left, 496);
});

test('容器过小时上下都钳制在可视范围内', () => {
  const pos = computeTooltipPosition({ width: 100, height: 20 }, { left: 0, top: 0, width: 16, height: 16 }, tooltip);
  assert.equal(pos.left, 4);
  assert.equal(pos.top, 4);
});
