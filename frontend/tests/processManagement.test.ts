import test from 'node:test';
import assert from 'node:assert/strict';
import {
  canConsumeProcessFocus,
  consumeProcessFocus,
  detailReducer,
  requestProcessFocus,
  runKillBatch,
  subscribeProcessFocus,
  syncDetailProcesses,
  type DetailState,
  type ProcessInfo,
} from '../src/components/process/processTypes.ts';

const proc = (pid: string, extra: Partial<ProcessInfo> = {}): ProcessInfo => ({
  pid,
  cpu: 1,
  mem: 10,
  user: 'root',
  name: `proc-${pid}`,
  cmd: `/bin/proc-${pid}`,
  loc: `/bin/proc-${pid}`,
  stat: 'S',
  nlwp: 1,
  etime: '00:10',
  ...extra,
});

test('syncDetailProcesses 更新已打开标签并保留未变化引用', () => {
  const open = proc('7');
  const state: DetailState = { processes: [open], activePid: '7' };
  const unchanged = syncDetailProcesses(state, [proc('7')]);
  assert.equal(unchanged, state);

  const updated = syncDetailProcesses(state, [proc('7', { cpu: 42, mem: 99 })]);
  assert.notEqual(updated, state);
  assert.equal(updated.processes[0].cpu, 42);
  assert.equal(updated.processes[0].mem, 99);
  assert.equal(updated.processes[0].exited, undefined);
});

test('syncDetailProcesses 标记消失进程为已退出，重新出现时清除标记', () => {
  const state: DetailState = { processes: [proc('8')], activePid: '8' };
  const exited = syncDetailProcesses(state, [proc('9')]);
  assert.equal(exited.processes[0].exited, true);
  assert.equal(exited.processes[0].name, 'proc-8');

  const repeated = syncDetailProcesses(exited, [proc('9')]);
  assert.equal(repeated, exited);

  const back = syncDetailProcesses(exited, [proc('8', { cpu: 3 })]);
  assert.equal(back.processes[0].exited, undefined);
  assert.equal(back.processes[0].cpu, 3);
});

test('syncDetailProcesses 识别 PID 复用后的新实例', () => {
  const state: DetailState = { processes: [proc('9', { start: '100' })], activePid: '9' };
  const reused = syncDetailProcesses(state, [proc('9', { start: '200', name: 'new-9' })]);
  assert.equal(reused.processes[0].start, '200');
  assert.equal(reused.processes[0].name, 'new-9');
  assert.equal(reused.processes[0].exited, undefined);
  const same = syncDetailProcesses(reused, [proc('9', { start: '200', cpu: 7 })]);
  assert.equal(same.processes[0].start, '200');
  assert.equal(same.processes[0].cpu, 7);
});

test('detailReducer open 只激活/更新标签，不关闭已激活标签', () => {
  let state = detailReducer({ processes: [], activePid: null }, { type: 'open', process: proc('5') });
  assert.equal(state.activePid, '5');
  state = detailReducer(state, { type: 'open', process: proc('5', { cpu: 9 }) });
  assert.equal(state.processes.length, 1);
  assert.equal(state.processes[0].cpu, 9);
  state = detailReducer(state, { type: 'open', process: proc('6') });
  assert.equal(state.activePid, '6');
  assert.deepEqual(state.processes.map((p) => p.pid), ['5', '6']);
  const closed = detailReducer(state, { type: 'toggle', process: proc('6') });
  assert.equal(closed.activePid, '5');
  assert.deepEqual(closed.processes.map((p) => p.pid), ['5']);
});

test('process focus 按点击时请求序号判断是否消费', () => {
  assert.equal(canConsumeProcessFocus(5, 6), false);
  assert.equal(canConsumeProcessFocus(6, 6), true);
  assert.equal(canConsumeProcessFocus(7, 6), true);
  assert.equal(canConsumeProcessFocus(1, null), true);
});

test('process focus 只被目标会话消费一次，后请求覆盖前请求', () => {
  assert.equal(consumeProcessFocus('s1'), null);
  requestProcessFocus('s1', '10');
  assert.equal(consumeProcessFocus('s2'), null);
  assert.equal(consumeProcessFocus('s1'), '10');
  assert.equal(consumeProcessFocus('s1'), null);
  requestProcessFocus('s1', '11');
  requestProcessFocus('s1', '12');
  assert.equal(consumeProcessFocus('s1'), '12');
});

test('process focus 订阅在请求时立即通知并可退订', () => {
  const events: Array<[string, string]> = [];
  const unsubscribe = subscribeProcessFocus((session, pid) => events.push([session, pid]));
  requestProcessFocus('s1', '21');
  unsubscribe();
  requestProcessFocus('s1', '22');
  assert.deepEqual(events, [['s1', '21']]);
  assert.equal(consumeProcessFocus('s1'), '22');
});

test('runKillBatch 全部成功', async () => {
  const killed: string[] = [];
  const res = await runKillBatch(['1', '2', '3'], async (pid) => { killed.push(pid); });
  assert.deepEqual(res.succeeded.sort(), ['1', '2', '3']);
  assert.deepEqual(res.failed, []);
  assert.equal(killed.length, 3);
});

test('runKillBatch 保留失败项且不吞错', async () => {
  const res = await runKillBatch(['1', '2', '3'], async (pid) => {
    if (pid === '2') throw new Error('permission denied');
  });
  assert.deepEqual(res.succeeded.sort(), ['1', '3']);
  assert.deepEqual(res.failed, ['2']);
});

test('runKillBatch 并发不超过上限', async () => {
  let active = 0;
  let peak = 0;
  const pids = Array.from({ length: 10 }, (_, i) => String(i + 1));
  const res = await runKillBatch(pids, async () => {
    active++;
    peak = Math.max(peak, active);
    await new Promise((resolve) => setTimeout(resolve, 5));
    active--;
  }, 3);
  assert.equal(res.succeeded.length, 10);
  assert.ok(peak <= 3, `并发峰值应 <= 3，实际 ${peak}`);
  assert.ok(peak >= 2, `应实际并发执行，峰值 ${peak}`);
});
