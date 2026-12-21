export type DockerEngineKind = 'docker' | 'podman';
export type DockerEnginePreference = 'auto' | DockerEngineKind;

export function normalizeDockerEngineKind(value: unknown): DockerEngineKind {
  return String(value || '').toLowerCase() === 'podman' ? 'podman' : 'docker';
}

export function dockerEngineDisplayName(value: unknown): string {
  return normalizeDockerEngineKind(value) === 'podman' ? 'Podman' : 'Docker';
}

// 自动探测只在页面首次激活且已连接、尚无引擎快照时发起。手动切换引擎期间
// engineInfo 会被暂时清空，必须显式排除，否则 effect 会把空状态当成“尚未探测”
// 再发一次 engine.info，递增请求序号并丢弃手动选择的结果。
export function shouldAutoProbeDockerEngine(state: {
  active: boolean;
  isConnected: boolean;
  hasEngineInfo: boolean;
  selecting: boolean;
}): boolean {
  return state.active && state.isConnected && !state.hasEngineInfo && !state.selecting;
}

// 容器内终端、复制命令与提示文本共用，避免 Podman 会话仍复制 docker exec。
export function dockerExecCommand(engine: unknown, containerId: string, shell: string): string {
  return `${normalizeDockerEngineKind(engine)} exec -it ${containerId} ${shell || '/bin/sh'}`;
}

// 复用已有翻译（如“复制 docker exec 命令”），仅替换命令名，不新增整套翻译键。
export function dockerExecMenuLabel(translatedLabel: string, engine: unknown): string {
  return translatedLabel.replace(/docker(?=\s+exec)/i, dockerEngineDisplayName(engine));
}

// Podman 在 short-name-mode=enforcing 时拒绝未限定仓库的短镜像名。
// 镜像仓库页来自 Docker Hub，Podman 下拉取时补全为 docker.io 全名。
export function dockerHubPullReference(engine: unknown, name: string, fullName: string): string {
  const displayName = String(name || '').trim();
  if (normalizeDockerEngineKind(engine) !== 'podman') {
    return `${displayName}:latest`;
  }
  let repository = String(fullName || displayName).trim().replace(/^docker\.io\//, '');
  if (!repository) return '';
  if (!repository.includes('/')) {
    repository = `library/${repository}`;
  }
  return `docker.io/${repository}:latest`;
}

// 新建项目写入固定名称；首次启动显式指定该文件，避免 Podman-compose 把目录内
// 其它默认文件或 override 一并加载。与后端 composeDirExpr 的默认目录保持一致。
export function dockerComposeCreatedConfigFile(dir: string, name: string): string {
  const rawDir = dir.trim();
  let base = rawDir;
  if (base) {
    base = base.replace(/\/+$/, '') || '/';
  } else {
    base = `$HOME/.lumeterm/docker/compose/${name.trim()}`;
  }
  return base === '/' ? '/docker-compose.yml' : `${base}/docker-compose.yml`;
}

type DockerComposeConfigSource = {
  Path?: string;
  ConfigFiles?: string;
  ConfigFileList?: string[];
};

// 项目显式已知的 compose 文件列表：优先使用后端给出的数组（单个路径本身可含逗号）；
// 只有旧数据/旧调用方没有 ConfigFileList 时才回退到逗号分隔的 ConfigFiles 字符串。
// 没有显式配置时返回空数组，让启动/停止/删除回落到 Compose 自己的默认文件发现。
export function dockerComposeConfigFiles(row: DockerComposeConfigSource): string[] {
  if (Array.isArray(row.ConfigFileList)) {
    const files = row.ConfigFileList.map((item) => String(item || '').trim()).filter(Boolean);
    if (files.length > 0) return files;
  }
  const raw = String(row.ConfigFiles || '').trim();
  if (raw) {
    const files = raw.split(',').map((item) => item.trim()).filter(Boolean);
    if (files.length > 0) return files;
  }
  return [];
}

// 项目真正的 compose 文件：显式配置的第一个文件；没有显式配置时回落到目录内默认文件名。
export function dockerComposeConfigFile(row: DockerComposeConfigSource): string {
  const first = dockerComposeConfigFiles(row)[0];
  if (first) return first;
  const dir = String(row.Path || '').replace(/\/+$/, '');
  return dir ? `${dir}/docker-compose.yml` : '';
}

// Podman 标签回退发现同一项目内存在冲突的配置文件集时，后端会设置 ConfigConflict；
// 这类项目不能根据文件是否存在来猜测可操作路径，只能提示用户先在命令行处理。
export function dockerComposeRowCanOperate(row: {
  Managed?: boolean;
  Path?: string;
  ConfigConflict?: boolean;
}): boolean {
  if (row.ConfigConflict) return false;
  return row.Managed === true || Boolean(row.Path);
}

export interface DockerContainerExitInfo {
  code: string;
  forcedKill: boolean;
}

// 悬空镜像（dangling）= 没有标签的镜像，通常 Repository 和 Tag 都显示为 <none>。
// 带标签的镜像即使当前没有容器使用，也不属于悬空镜像。
export function dockerImageIsDangling(row: { Repository?: unknown; Tag?: unknown } | null | undefined): boolean {
  if (!row) return false;
  const tag = String(row.Tag ?? '').trim();
  return !tag || tag === '<none>';
}

// Exited (0) 属于正常退出；137 表示被 SIGKILL 强制终止，既可能是用户停止
// 超时后的强杀，也可能是 OOM/外部强杀，界面应中性展示而不是直接标成错误。
export function dockerContainerExitInfo(status: unknown): DockerContainerExitInfo | null {
  const match = String(status || '').match(/Exited\s*\((\d+)\)/i);
  if (!match || match[1] === '0') return null;
  return { code: match[1], forcedKill: match[1] === '137' };
}
