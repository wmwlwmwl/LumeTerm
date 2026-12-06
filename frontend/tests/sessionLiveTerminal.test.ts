import test from 'node:test';
import assert from 'node:assert/strict';
import { resolveSessionIdByTerminalId, resolveSessionLiveTerminalId } from '../src/utils/sessionWorkspace.ts';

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

test('按终端 id 解析所属会话 id（根终端/子终端）', () => {
  const sessions = [{ id: 's1', terminals: [{ id: 's1' }, { id: 't2' }] }];
  assert.equal(resolveSessionIdByTerminalId(sessions, 's1'), 's1');
  assert.equal(resolveSessionIdByTerminalId(sessions, 't2'), 's1');
  assert.equal(resolveSessionIdByTerminalId(sessions, 'unknown'), '');
});
