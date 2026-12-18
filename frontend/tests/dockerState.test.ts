import test from 'node:test';
import assert from 'node:assert/strict';
import { dockerComposeState, dockerComposeStoppedForEdit } from '../src/components/probe/docker/dockerComposeState.ts';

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
