import test from 'node:test';
import assert from 'node:assert/strict';
import {
  beginDockerComposeAction,
  clearDockerComposeActions,
  dockerComposeActionsSnapshot,
  subscribeDockerComposeActions,
} from '../src/components/probe/docker/dockerComposeActions.ts';

test('compose action stays pending until released and blocks duplicate triggers', () => {
  const sessionId = 'session-busy-test';
  clearDockerComposeActions(sessionId);
  let notifications = 0;
  const unsubscribe = subscribeDockerComposeActions(() => { notifications += 1; });
  const release = beginDockerComposeAction(sessionId, 'demo');

  assert.ok(release);
  assert.equal(dockerComposeActionsSnapshot(sessionId), 'demo');
  assert.equal(beginDockerComposeAction(sessionId, 'demo'), null);
  assert.equal(notifications, 1);

  release();
  release();
  assert.equal(dockerComposeActionsSnapshot(sessionId), '');
  unsubscribe();
});

test('compose actions are isolated per session and cleared on session switch', () => {
  const first = 'session-busy-first';
  const second = 'session-busy-second';
  clearDockerComposeActions(first);
  clearDockerComposeActions(second);

  const release = beginDockerComposeAction(first, 'demo');
  assert.ok(release);
  assert.equal(beginDockerComposeAction(second, 'demo') !== null, true);
  assert.equal(dockerComposeActionsSnapshot(first), 'demo');
  assert.equal(dockerComposeActionsSnapshot(second), 'demo');

  clearDockerComposeActions(first);
  assert.equal(dockerComposeActionsSnapshot(first), '');
  assert.equal(dockerComposeActionsSnapshot(second), 'demo');

  release();
  clearDockerComposeActions(second);
});

