import test from 'node:test';
import assert from 'node:assert/strict';
import { mergeBigScreenSelection } from '../src/components/bigscreen/bigScreenSelection.ts';
import type { BigScreenTarget } from '../src/components/bigscreen/bigScreenTypes.ts';

const target = (serverId: string): BigScreenTarget => ({
  sessionId: `session-${serverId}`,
  serverId,
  name: serverId,
  host: '',
  username: '',
  isLocal: false,
});

test('从未见过的服务器自动上屏', () => {
  const next = mergeBigScreenSelection(new Set(), [target('a'), target('b')], new Set());
  assert.deepEqual([...next].sort(), ['a', 'b']);
});

test('手动取消过的服务器不会再次自动上屏', () => {
  const next = mergeBigScreenSelection(new Set(['a']), [target('a'), target('b')], new Set(['a', 'b']));
  assert.deepEqual([...next], ['a']);
});

test('已选中的服务器断开后保留选中，重连时恢复显示', () => {
  const selected = new Set(['a', 'b']);
  const disconnected = mergeBigScreenSelection(selected, [target('a')], new Set(['a', 'b']));
  assert.equal(disconnected, selected);
  const reconnected = mergeBigScreenSelection(disconnected, [target('a'), target('b')], new Set(['a', 'b']));
  assert.deepEqual([...reconnected].sort(), ['a', 'b']);
});

test('没有新增选中项时返回原集合引用', () => {
  const selected = new Set(['a']);
  const next = mergeBigScreenSelection(selected, [target('a')], new Set(['a']));
  assert.equal(next, selected);
});
