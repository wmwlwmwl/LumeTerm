export type DockerEngineKind = 'docker' | 'podman';
export type DockerEnginePreference = 'auto' | DockerEngineKind;

export function normalizeDockerEngineKind(value: unknown): DockerEngineKind {
  return String(value || '').toLowerCase() === 'podman' ? 'podman' : 'docker';
}

export function dockerEngineDisplayName(value: unknown): string {
  return normalizeDockerEngineKind(value) === 'podman' ? 'Podman' : 'Docker';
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
