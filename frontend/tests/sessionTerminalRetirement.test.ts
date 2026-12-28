import test from 'node:test';
import assert from 'node:assert/strict';
import { resolveRestoreRootTerminal, resolveRetiredTerminalAction, resolveRetiredTerminalIdsOnEnd, resolveRootTakeoverTerminalId } from '../src/utils/sessionWorkspace.ts';

test('重连时根标签页仍在就用它，不发生顶替', () => {
  const terminals = [{ id: 'a', label: 'A' }, { id: 'root', label: 'R' }];
  const root = resolveRestoreRootTerminal(terminals, 'root', '终端1');
  assert.equal(root.id, 'root');
  assert.equal(resolveRootTakeoverTerminalId(root.id, 'root'), '');
});

test('根标签页已不在时由第一个标签页顶替根 id，引擎偏好要从它转过去', () => {
  const terminals = [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }];
  const root = resolveRestoreRootTerminal(terminals, 'root', '终端1');
  assert.equal(root.id, 'a');
  assert.equal(resolveRootTakeoverTerminalId(root.id, 'root'), 'a');
});

test('没有终端列表时回落到会话 id，不发生顶替', () => {
  assert.deepEqual(resolveRestoreRootTerminal(undefined, 'root', '终端1'), { id: 'root', label: '终端1' });
  assert.deepEqual(resolveRestoreRootTerminal([], 'root', '终端1'), { id: 'root', label: '终端1' });
  assert.equal(resolveRootTakeoverTerminalId('root', 'root'), '');
  assert.equal(resolveRootTakeoverTerminalId(undefined, 'root'), '');
});

test('子终端结束时要回收它的引擎状态，根终端结束不回收', () => {
  assert.deepEqual(resolveRetiredTerminalIdsOnEnd(['child'], 'root'), ['child']);
  assert.deepEqual(resolveRetiredTerminalIdsOnEnd(['root'], 'root'), []);
  assert.deepEqual(resolveRetiredTerminalIdsOnEnd(['root', 'child'], 'root'), ['child']);
  assert.deepEqual(resolveRetiredTerminalIdsOnEnd([''], 'root'), []);
});

test('到点时终端已经不在列表里、会话也没在重连：回收', () => {
  assert.equal(resolveRetiredTerminalAction({ id: 'root', status: 'connected', terminals: [{ id: 'root' }] }, 'child'), 'forget');
  assert.equal(resolveRetiredTerminalAction({ id: 'root', status: 'closed', terminals: [{ id: 'root' }] }, 'child'), 'forget');
  assert.equal(resolveRetiredTerminalAction({ id: 'root', status: 'error', terminals: [] }, 'child'), 'forget');
});

test('到点时终端又回到了列表里（重连按旧列表重开了它）：不动', () => {
  for (const status of ['connected', 'connecting', 'closed']) {
    assert.equal(resolveRetiredTerminalAction({ id: 'root', status, terminals: [{ id: 'root' }, { id: 'child' }] }, 'child'), 'keep');
  }
});

test('到点时会话正在重连：等连完再看', () => {
  assert.equal(resolveRetiredTerminalAction({ id: 'root', status: 'connecting', terminals: [{ id: 'root' }] }, 'child'), 'later');
});

test('到点时会话已经不在（比如 30 秒内关闭了整条连接）：回收——关闭连接的名单里没有早已结束的终端', () => {
  assert.equal(resolveRetiredTerminalAction(undefined, 'child'), 'forget');
  assert.equal(resolveRetiredTerminalAction(null, 'child'), 'forget');
  assert.equal(resolveRetiredTerminalAction({}, 'child'), 'forget');
});
