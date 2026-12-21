import test from 'node:test';
import assert from 'node:assert/strict';
import {
  dockerComposeCreatedConfigFile,
  dockerComposeConfigFile,
  dockerComposeConfigFiles,
  dockerComposeRowCanOperate,
  dockerEngineDisplayName,
  dockerContainerExitInfo,
  dockerExecCommand,
  dockerExecMenuLabel,
  dockerHubPullReference,
  dockerImageIsDangling,
  normalizeDockerEngineKind,
  shouldAutoProbeDockerEngine,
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

test('Docker Hub 镜像在 Podman 下拉取时补全 docker.io 仓库名', () => {
  assert.equal(dockerHubPullReference('docker', 'nginx', 'library/nginx'), 'nginx:latest');
  assert.equal(dockerHubPullReference('podman', 'nginx', 'library/nginx'), 'docker.io/library/nginx:latest');
  assert.equal(dockerHubPullReference('podman', 'nginx', 'nginx'), 'docker.io/library/nginx:latest');
  assert.equal(dockerHubPullReference('podman', 'bitnami/nginx', 'bitnami/nginx'), 'docker.io/bitnami/nginx:latest');
  assert.equal(dockerHubPullReference('podman', 'nginx', 'docker.io/library/nginx'), 'docker.io/library/nginx:latest');
});

test('退出码解析区分正常退出、错误退出与 SIGKILL 137', () => {
  assert.equal(dockerContainerExitInfo('Exited (0) 2 minutes ago'), null);
  assert.deepEqual(dockerContainerExitInfo('Exited (1) 2 minutes ago'), { code: '1', forcedKill: false });
  assert.deepEqual(dockerContainerExitInfo('Exited (137) Less than a second ago'), { code: '137', forcedKill: true });
  assert.equal(dockerContainerExitInfo('Up 5 minutes'), null);
});

test('悬空镜像只认没有标签的镜像，带标签但未被使用的镜像不算', () => {
  assert.equal(dockerImageIsDangling({ Repository: '<none>', Tag: '<none>' }), true);
  assert.equal(dockerImageIsDangling({ Repository: '', Tag: '' }), true);
  assert.equal(dockerImageIsDangling({ Repository: 'alpine', Tag: '<none>' }), true);
  assert.equal(dockerImageIsDangling({ Repository: 'docker.io/library/alpine', Tag: '3.20' }), false);
  assert.equal(dockerImageIsDangling(null), false);
});

test('新建项目首次启动显式传入刚创建的 compose 文件', () => {
  assert.equal(dockerComposeCreatedConfigFile('', 'blog'), '$HOME/.lumeterm/docker/compose/blog/docker-compose.yml');
  assert.equal(dockerComposeCreatedConfigFile('~/stacks/blog/', 'blog'), '~/stacks/blog/docker-compose.yml');
  assert.equal(dockerComposeCreatedConfigFile('/srv/blog///', 'blog'), '/srv/blog/docker-compose.yml');
  assert.equal(dockerComposeCreatedConfigFile('/', 'blog'), '/docker-compose.yml');
});

test('自动探测只在首次激活且已连接时触发，手动切换期间的空状态不会触发第二次探测', () => {
  const base = { active: false, isConnected: false, hasEngineInfo: false, selecting: false };
  assert.equal(shouldAutoProbeDockerEngine(base), false);
  assert.equal(shouldAutoProbeDockerEngine({ ...base, active: true, isConnected: true }), true);
  // 已有引擎快照（含错误结果）时切回页面复用结果，不重复请求。
  assert.equal(shouldAutoProbeDockerEngine({ ...base, active: true, isConnected: true, hasEngineInfo: true }), false);
  // 手动切换期间 engineInfo 被清空，但正在选择，不能自动探测。
  assert.equal(shouldAutoProbeDockerEngine({ ...base, active: true, isConnected: true, selecting: true }), false);
  assert.equal(shouldAutoProbeDockerEngine({ ...base, active: false, isConnected: true }), false);
  assert.equal(shouldAutoProbeDockerEngine({ ...base, active: true, isConnected: false }), false);
});

test('项目配置列表优先使用后端数组，目录含逗号时不会被拆坏', () => {
  const commaRow = {
    Name: 'demo',
    Path: '/srv/a,b',
    ConfigFiles: '/srv/a,b/docker-compose.yml',
    ConfigFileList: ['/srv/a,b/docker-compose.yml'],
  };
  assert.deepEqual(dockerComposeConfigFiles(commaRow), ['/srv/a,b/docker-compose.yml']);
  assert.equal(dockerComposeConfigFile(commaRow), '/srv/a,b/docker-compose.yml');

  const multiRow = {
    ConfigFileList: ['/srv/a,b/compose.yaml', '/srv/a,b/override.yaml'],
    ConfigFiles: 'ignored',
  };
  assert.deepEqual(dockerComposeConfigFiles(multiRow), ['/srv/a,b/compose.yaml', '/srv/a,b/override.yaml']);

  // 旧数据没有 ConfigFileList 时保持按逗号拆分的兼容行为。
  assert.deepEqual(
    dockerComposeConfigFiles({ ConfigFiles: '/srv/app/a.yml, /srv/app/b.yml' }),
    ['/srv/app/a.yml', '/srv/app/b.yml'],
  );
  // 没有显式配置时操作参数必须为空数组（交给 Compose 默认发现），只有编辑器显示路径回落默认文件名。
  assert.deepEqual(dockerComposeConfigFiles({ Path: '$HOME/.lumeterm/docker/compose/demo', ConfigFiles: '' }), []);
  assert.equal(
    dockerComposeConfigFile({ Path: '$HOME/.lumeterm/docker/compose/demo', ConfigFiles: '' }),
    '$HOME/.lumeterm/docker/compose/demo/docker-compose.yml',
  );
  assert.deepEqual(dockerComposeConfigFiles({}), []);
  assert.equal(dockerComposeConfigFile({}), '');
});

test('配置集冲突的 Compose 行即使目录存在或已托管也保持只读', () => {
  assert.equal(dockerComposeRowCanOperate({
    Managed: true,
    Path: '$HOME/.lumeterm/docker/compose/demo',
    ConfigConflict: true,
  }), false);
  assert.equal(dockerComposeRowCanOperate({
    Managed: false,
    Path: '/srv/demo',
    ConfigConflict: true,
  }), false);
  assert.equal(dockerComposeRowCanOperate({
    Managed: true,
    Path: '$HOME/.lumeterm/docker/compose/demo',
    ConfigConflict: false,
  }), true);
  assert.equal(dockerComposeRowCanOperate({ Managed: false, Path: '' }), false);
});
