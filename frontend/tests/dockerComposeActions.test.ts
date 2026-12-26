import test from 'node:test';
import assert from 'node:assert/strict';
import {
  beginDockerComposeAction,
  clearDockerComposeActions,
  clearPendingDockerComposeRecord,
  dockerComposeActionsSnapshot,
  dockerComposeRevisionSnapshot,
  dockerComposeProjectRevisionSnapshot,
  latestPendingDockerComposeRecord,
  markDockerComposeChanged,
  savePendingDockerComposeRecord,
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

test('old release after clear and re-begin must not unlock the new operation', () => {
  const sessionId = 'session-busy-aba';
  clearDockerComposeActions(sessionId);
  const oldRelease = beginDockerComposeAction(sessionId, 'demo');
  assert.ok(oldRelease);
  clearDockerComposeActions(sessionId);
  const newRelease = beginDockerComposeAction(sessionId, 'demo');
  assert.ok(newRelease);

  oldRelease();
  assert.equal(dockerComposeActionsSnapshot(sessionId), 'demo');

  newRelease();
  assert.equal(dockerComposeActionsSnapshot(sessionId), '');
});

test('release busy alone does not trigger refresh, explicit change mark bumps list and project revisions', () => {
  const sessionId = 'session-busy-revision';
  clearDockerComposeActions(sessionId);
  const before = dockerComposeRevisionSnapshot(sessionId);
  let notifications = 0;
  const unsubscribe = subscribeDockerComposeActions(() => { notifications += 1; });
  const release = beginDockerComposeAction(sessionId, 'demo');
  assert.ok(release);
  release();
  release();
  assert.equal(dockerComposeRevisionSnapshot(sessionId), before);
  assert.equal(notifications, 2); // begin 一次，release 一次（重复 release 不再通知）

  const revisions = markDockerComposeChanged(sessionId, 'demo');
  assert.equal(revisions.listRevision, before + 1);
  assert.equal(dockerComposeRevisionSnapshot(sessionId), before + 1);
  assert.equal(dockerComposeProjectRevisionSnapshot(sessionId, 'demo'), revisions.projectRevision);
  assert.notEqual(dockerComposeProjectRevisionSnapshot(sessionId, 'other'), revisions.projectRevision);
  assert.equal(notifications, 3);
  unsubscribe();
});

test('pending compose record snapshots survive form state loss and restore the most recently failed project', () => {
  const sessionId = 'session-pending-record-test';
  clearPendingDockerComposeRecord(sessionId, 'demo');
  clearPendingDockerComposeRecord(sessionId, 'other');
  assert.equal(latestPendingDockerComposeRecord(sessionId), null);

  const first = { name: 'demo', dir: '/srv/custom', content: 'services:\n  app:\n    image: nginx\n' };
  savePendingDockerComposeRecord(sessionId, first);
  assert.deepEqual(latestPendingDockerComposeRecord(sessionId), first);

  const other = { name: 'other', dir: '/srv/other', content: 'services: {}\n' };
  savePendingDockerComposeRecord(sessionId, other);
  assert.deepEqual(latestPendingDockerComposeRecord(sessionId), other);
  // 同名再次失败时更新快照并成为最近一项。
  const updated = { ...first, content: first.content + '# retry\n' };
  savePendingDockerComposeRecord(sessionId, updated);
  assert.deepEqual(latestPendingDockerComposeRecord(sessionId), updated);

  clearPendingDockerComposeRecord(sessionId, 'demo');
  assert.deepEqual(latestPendingDockerComposeRecord(sessionId), other);
  clearPendingDockerComposeRecord(sessionId, 'other');
  assert.equal(latestPendingDockerComposeRecord(sessionId), null);
});
