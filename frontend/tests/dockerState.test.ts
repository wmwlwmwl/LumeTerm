import test from 'node:test';
import assert from 'node:assert/strict';
import { dockerComposeState } from '../src/components/probe/docker/dockerComposeState.ts';

test('compose 容器列表不可用时状态为 unknown，避免把运行中项目当成未构建', () => {
  assert.equal(dockerComposeState([], 'running(2)', false), 'unknown');
  assert.equal(dockerComposeState([{ State: 'running' }], 'running(1)', true), 'running');
  assert.equal(dockerComposeState([{ State: 'exited' }], 'exited(1)', true), 'stopped');
  assert.equal(dockerComposeState([], 'unknown', true), 'unbuilt');
});
