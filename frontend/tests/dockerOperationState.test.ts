import test from 'node:test';
import assert from 'node:assert/strict';
import {
  dockerOperationPendingSnapshot,
  dockerOperationRevisionSnapshot,
  isMutatingDockerOperation,
  withDockerOperationPending,
} from '../src/components/probe/docker/dockerOperationState.ts';

test('变更操作清单覆盖容器、镜像、网络、卷、Compose 与注册表设置', () => {
  for (const action of [
    'container.start', 'container.remove', 'container.create',
    'image.pull', 'image.remove', 'image.prune', 'image.import',
    'network.create', 'volume.prune', 'compose.save', 'compose.up', 'registry.save',
  ]) {
    assert.equal(isMutatingDockerOperation(action), true, action);
  }
  for (const action of [
    'engine.info', 'engine.select', 'container.logs', 'container.stats',
    'image.updates', 'compose.browse', 'registry.info', 'unknown.action',
  ]) {
    assert.equal(isMutatingDockerOperation(action), false, action);
  }
});

test('变更请求进行中保持会话级 pending，并在成功/失败后归零', async () => {
  assert.equal(dockerOperationPendingSnapshot('s-pending'), 0);
  const startRevision = dockerOperationRevisionSnapshot('s-pending');
  await withDockerOperationPending('s-pending', 'container.logs', async () => {
    assert.equal(dockerOperationPendingSnapshot('s-pending'), 0);
  });
  assert.equal(dockerOperationRevisionSnapshot('s-pending'), startRevision);
  let release: (() => void) | undefined;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  const running = withDockerOperationPending('s-pending', 'image.pull', async () => {
    await gate;
  });
  assert.equal(dockerOperationPendingSnapshot('s-pending'), 1);
  assert.equal(dockerOperationPendingSnapshot('other-session'), 0);
  release?.();
  await running;
  assert.equal(dockerOperationPendingSnapshot('s-pending'), 0);
  assert.equal(dockerOperationRevisionSnapshot('s-pending'), startRevision + 1);
  assert.equal(dockerOperationRevisionSnapshot('other-session'), 0);

  await assert.rejects(
    withDockerOperationPending('s-pending', 'image.prune', async () => {
      assert.equal(dockerOperationPendingSnapshot('s-pending'), 1);
      throw new Error('failed');
    }),
    /failed/,
  );
  assert.equal(dockerOperationPendingSnapshot('s-pending'), 0);
  assert.equal(dockerOperationRevisionSnapshot('s-pending'), startRevision + 2);
});
