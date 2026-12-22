import test from 'node:test';
import assert from 'node:assert/strict';
import { appendSessionTerminal, finishSessionConnect, resolveSessionIdByTerminalId, resolveSessionLiveTerminalId, resolveSessionStableId } from '../src/utils/sessionWorkspace.ts';

test('根终端存活时返回会话 id', () => {
  assert.equal(
    resolveSessionLiveTerminalId({ id: 's1', terminals: [{ id: 's1' }, { id: 't2' }] }),
    's1',
  );
});

test('根终端关闭后回退到第一个存活子终端', () => {
  assert.equal(
    resolveSessionLiveTerminalId({ id: 's1', terminals: [{ id: 't2' }, { id: 't3' }] }),
    't2',
  );
});

test('没有终端列表时保持会话 id', () => {
  assert.equal(resolveSessionLiveTerminalId({ id: 's1' }), 's1');
});

test('根终端关闭后 liveTerminalId 变化，但稳定会话 id 不变（补登记快照按它存取）', () => {
  const before = { id: 's1', terminals: [{ id: 's1' }, { id: 't2' }] };
  const after = { id: 's1', terminals: [{ id: 't2' }] };
  assert.equal(resolveSessionLiveTerminalId(before), 's1');
  assert.equal(resolveSessionLiveTerminalId(after), 't2');
  assert.equal(resolveSessionStableId(before), 's1');
  assert.equal(resolveSessionStableId(after), 's1');
});

test('按终端 id 解析所属会话 id（根终端/子终端）', () => {
  const sessions = [{ id: 's1', terminals: [{ id: 's1' }, { id: 't2' }] }];
  assert.equal(resolveSessionIdByTerminalId(sessions, 's1'), 's1');
  assert.equal(resolveSessionIdByTerminalId(sessions, 't2'), 's1');
  assert.equal(resolveSessionIdByTerminalId(sessions, 'unknown'), '');
});

test('连接期间的 MCP 标签在恢复已有标签后加入，不抢焦点', () => {
  const connecting = [{ id: 'root', status: 'connecting', activeTerminalId: 'root', terminals: [{ id: 'root', label: '终端1' }] }];
  const queued = appendSessionTerminal(connecting, 'root', 'mcp', '终端', { title: '专用' });
  assert.equal(queued[0].status, 'connecting');
  assert.equal(queued[0].terminals, connecting[0].terminals);
  assert.equal(appendSessionTerminal(queued, 'root', 'mcp', '终端'), queued);
  assert.equal(appendSessionTerminal(queued, 'root', 'manual', '终端', { activate: true }), queued);

  const terminals = [...connecting[0].terminals, { id: 'saved', label: '专用' }];
  const [ready] = finishSessionConnect(queued, 'root', { terminals });
  assert.equal(ready.status, 'connected');
  assert.equal(ready.activeTerminalId, 'root');
  assert.equal(ready.pendingMcpTerminals, undefined);
  assert.deepEqual(ready.terminals, [...terminals, { id: 'mcp', label: '终端 2' }]);

  for (const ended of [[], [{ ...queued[0], status: 'closed' }], [{ ...queued[0], status: 'error' }]]) {
    assert.equal(appendSessionTerminal(ended, 'root', 'late', '终端'), ended);
    assert.equal(finishSessionConnect(ended, 'root'), ended);
  }
});
