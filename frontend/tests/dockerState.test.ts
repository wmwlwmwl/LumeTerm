import test from 'node:test';
import assert from 'node:assert/strict';
import {
  dockerComposeDetailConfigConflict,
  dockerComposeDetailStatus,
  dockerComposeState,
  dockerComposeStoppedForEdit,
} from '../src/components/probe/docker/dockerComposeState.ts';

test('compose 容器列表不可用时状态为 unknown，避免把运行中项目当成未构建', () => {
  assert.equal(dockerComposeState([], 'running(2)', false), 'unknown');
  assert.equal(dockerComposeState([{ State: 'running' }], 'running(1)', true), 'running');
  assert.equal(dockerComposeState([{ State: 'exited' }], 'exited(1)', true), 'stopped');
  assert.equal(dockerComposeState([], 'unknown', true), 'unbuilt');
  assert.equal(dockerComposeState([{ State: 'paused' }], 'paused(1)', true), 'paused');
  assert.equal(dockerComposeState([{ State: 'restarting' }], 'restarting(1)', true), 'restarting');
  assert.equal(dockerComposeState([{ State: 'paused' }, { State: 'exited' }], '', true), 'paused');
  assert.equal(dockerComposeState([{ State: 'restarting' }, { State: 'exited' }], '', true), 'restarting');
  assert.equal(dockerComposeState([{ State: 'removing' }], '', true), 'transitioning');
  assert.equal(dockerComposeState([{ State: 'running' }, { State: 'paused' }], '', true), 'partial');
});

test('外部项目只有全部容器静止时才允许编辑配置', () => {
  assert.equal(dockerComposeStoppedForEdit([{ State: 'exited' }], 'exited(1)', true), true);
  assert.equal(dockerComposeStoppedForEdit([{ State: 'exited' }, { State: 'dead' }], 'exited(2)', true), true);
  assert.equal(dockerComposeStoppedForEdit([{ State: 'running' }], 'running(1)', true), false);
  assert.equal(dockerComposeStoppedForEdit([{ State: 'paused' }], 'exited(1)', true), false);
  assert.equal(dockerComposeStoppedForEdit([{ State: 'restarting' }], 'exited(1)', true), false);
  assert.equal(dockerComposeStoppedForEdit([{ State: 'exited' }], 'exited(1)', false), false);
  assert.equal(dockerComposeStoppedForEdit([], 'exited(0)', true), true);
  assert.equal(dockerComposeStoppedForEdit([], 'running(0)', true), false);
  assert.equal(dockerComposeStoppedForEdit([], 'created(1)', true), true);
  assert.equal(dockerComposeStoppedForEdit([], 'dead(1)', true), true);
  assert.equal(dockerComposeStoppedForEdit([], 'running(1), exited(1)', true), false);
  assert.equal(dockerComposeStoppedForEdit([], 'paused(1), exited(1)', true), false);
  assert.equal(dockerComposeStoppedForEdit([], 'unexpected status', true), false);
  assert.equal(dockerComposeStoppedForEdit([], 'exited(0)', true), true);
});

test('详情弹窗优先使用列表刷新后的项目状态，避免停止后仍按旧快照保持只读', () => {
  const detail = { name: 'ext', path: '/opt/ext', status: 'running(1)' };
  // 在弹窗内停止项目后列表刷新为 exited(1)，应允许编辑。
  assert.equal(dockerComposeDetailStatus([{ Name: 'ext', Path: '/opt/ext', Status: 'exited(1)' }], detail), 'exited(1)');
  assert.equal(dockerComposeStoppedForEdit([], dockerComposeDetailStatus([{ Name: 'ext', Path: '/opt/ext/', Status: 'exited(1)' }], detail), true), true);
  // 同名但不同目录的行不能被当作这个项目的状态。
  assert.equal(dockerComposeDetailStatus([{ Name: 'ext', Path: '/srv/other', Status: 'exited(1)' }], detail), 'running(1)');
  // 列表刷新失败/为空时退回原快照，运行中的快照仍然保持只读。
  assert.equal(dockerComposeDetailStatus([], detail), 'running(1)');
  assert.equal(dockerComposeStoppedForEdit([], dockerComposeDetailStatus([], detail), true), false);
  // 列表里的行没有状态时返回空串，不误用旧快照放行。
  assert.equal(dockerComposeDetailStatus([{ Name: 'ext', Path: '/opt/ext' }], detail), '');
  assert.equal(dockerComposeStoppedForEdit([], dockerComposeDetailStatus([{ Name: 'ext', Path: '/opt/ext' }], detail), true), false);
  assert.equal(dockerComposeDetailStatus([], null), undefined);
});

test('详情弹窗已打开时，同名项目刷新出配置冲突也要立即变为只读', () => {
  const detail = { name: 'ext', path: '/opt/ext' };
  assert.equal(dockerComposeDetailConfigConflict([{ Name: 'ext', Path: '/opt/ext', ConfigConflict: true }], detail), true);
  // 外部冲突行的候选路径会由后端清空；详情快照仍带旧路径，也必须匹配并只读。
  assert.equal(dockerComposeDetailConfigConflict([{ Name: 'ext', Path: '', ConfigConflict: true }], detail), true);
  // 同名但明确位于另一个目录的冲突项目，不影响当前详情。
  assert.equal(dockerComposeDetailConfigConflict([{ Name: 'ext', Path: '/srv/other', ConfigConflict: true }], detail), false);
  assert.equal(dockerComposeDetailConfigConflict([{ Name: 'ext', Path: '/opt/ext', ConfigConflict: false }], detail), false);
  assert.equal(dockerComposeDetailConfigConflict([], detail), false);
  assert.equal(dockerComposeDetailConfigConflict([{ Name: 'ext', Path: '', ConfigConflict: true }], null), false);
  // 已观察到冲突后，刷新失败把列表清空或暂时不返回该项目时保持只读；
  // 只有拿到匹配且明确不再冲突的新行才解除。
  assert.equal(dockerComposeDetailConfigConflict([], detail, true), true);
  assert.equal(dockerComposeDetailConfigConflict([{ Name: 'other', Path: '/srv/other', ConfigConflict: false }], detail, true), true);
  assert.equal(dockerComposeDetailConfigConflict([{ Name: 'ext', Path: '/opt/ext', ConfigConflict: false }], detail, true), false);
});
