import test from 'node:test';
import assert from 'node:assert/strict';
import {
  dockerEngineDisplayName,
  dockerExecCommand,
  dockerExecMenuLabel,
  normalizeDockerEngineKind,
} from '../src/components/probe/docker/dockerEngine.ts';

test('容器引擎类型缺省与未知值回落到 docker', () => {
  assert.equal(normalizeDockerEngineKind('podman'), 'podman');
  assert.equal(normalizeDockerEngineKind('PODMAN'), 'podman');
  assert.equal(normalizeDockerEngineKind('docker'), 'docker');
  assert.equal(normalizeDockerEngineKind(undefined), 'docker');
  assert.equal(normalizeDockerEngineKind('unknown'), 'docker');
  assert.equal(dockerEngineDisplayName('podman'), 'Podman');
  assert.equal(dockerEngineDisplayName('docker'), 'Docker');
});

test('容器终端与复制命令跟随当前引擎', () => {
  const id = '0123456789abcdef';
  assert.equal(dockerExecCommand('podman', id, '/bin/bash'), `podman exec -it ${id} /bin/bash`);
  assert.equal(dockerExecCommand('docker', id, ''), `docker exec -it ${id} /bin/sh`);
  assert.equal(dockerExecCommand(undefined, id, '/bin/sh'), `docker exec -it ${id} /bin/sh`);
});

test('复制 exec 菜单文案按引擎替换命令名', () => {
  assert.equal(dockerExecMenuLabel('复制 docker exec 命令', 'podman'), '复制 Podman exec 命令');
  assert.equal(dockerExecMenuLabel('Copy docker exec command', 'podman'), 'Copy Podman exec command');
  assert.equal(dockerExecMenuLabel('复制 docker exec 命令', 'docker'), '复制 Docker exec 命令');
});
