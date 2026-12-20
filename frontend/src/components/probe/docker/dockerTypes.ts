import { t, type I18nKey } from '../../../i18n.ts';

export interface DockerPayload {
  success?: boolean;
  code?: string;
  message?: string;
  channelBusy?: boolean;
  items?: unknown[];
  raw?: string;
  item?: Record<string, unknown>;
  output?: string;
  content?: string;
  env?: string;
  // 读取 compose 时 .env 是否存在（与“存在但为空”区分），保存时用作缺失校验基线。
  envExists?: boolean;
  path?: string;
  mirrors?: string[];
  mirrorsKnown?: boolean;
  proxyKnown?: boolean;
  proxy?: Record<string, string>;
  proxyConfigFiles?: string[];
  unitFile?: string;
  dropInFiles?: string[];
  daemonJson?: string;
  systemdEnvironment?: string;
  isRoot?: boolean;
  count?: number;
  page?: number;
  pageSize?: number;
  preference?: 'auto' | 'docker' | 'podman';
  engine?: 'docker' | 'podman';
  engineName?: string;
  available?: boolean;
  version?: string;
  engineError?: string;
  composeAvailable?: boolean;
  composeProvider?: string;
  composeListSupported?: boolean;
  supportsRegistrySettings?: boolean;
  supportsContainerUpdate?: boolean;
  dockerInstalled?: boolean;
  dockerReady?: boolean;
  dockerVersion?: string;
  dockerError?: string;
  dockerIsPodman?: boolean;
  podmanInstalled?: boolean;
  podmanReady?: boolean;
  podmanVersion?: string;
  podmanError?: string;
}

export interface DockerContainerRow {
  ID?: string;
  Names?: string;
  Image?: string;
  State?: string;
  Status?: string;
  Ports?: string;
  CreatedAt?: string;
  Labels?: string;
}

export interface DockerContainerStats {
  ID?: string;
  Container?: string;
  Name?: string;
  CPUPerc?: string;
  MemUsage?: string;
  MemPerc?: string;
  NetIO?: string;
  BlockIO?: string;
  PIDs?: string;
}

export interface DockerImageRow {
  ID?: string;
  Repository?: string;
  Tag?: string;
  Size?: string;
  CreatedAt?: string;
}

export interface DockerNetworkAttachment {
  Name?: string;
  IPv4Address?: string;
  IPv6Address?: string;
  MacAddress?: string;
}

export interface DockerNetworkRow {
  Id?: string;
  Name?: string;
  Driver?: string;
  Scope?: string;
  Created?: string;
  Internal?: boolean;
  Attachable?: boolean;
  EnableIPv6?: boolean;
  IPAM?: { Config?: Array<{ Subnet?: string; Gateway?: string; IPRange?: string }> };
  Labels?: Record<string, string>;
  Options?: Record<string, string>;
  Containers?: Record<string, DockerNetworkAttachment>;
}

export interface DockerVolumeRow {
  Name?: string;
  Driver?: string;
  Scope?: string;
  Mountpoint?: string;
  CreatedAt?: string;
  Labels?: Record<string, string>;
  Options?: Record<string, string>;
}

export interface DockerComposeRow {
  Name?: string;
  Path?: string;
  Status?: string;
  ConfigFiles?: string;
  CreatedAt?: number;
  Managed?: boolean;
}

export interface DockerKeyValueRow {
  Key: string;
  Value: string;
}

export interface DockerPortRow {
  Host: string;
  Container: string;
  Protocol: string;
  // 编辑回填时保留绑定地址，避免 127.0.0.1 的端口被重建到 0.0.0.0。
  HostIP: string;
}

export interface DockerMountRow {
  Host: string;
  Container: string;
  Mode: string;
}

export interface DockerUlimitRow {
  Name: string;
  Soft: string;
  Hard: string;
}

export interface DockerContainerSpec {
  name: string;
  image: string;
  command: string;
  restartPolicy: string;
  tty: boolean;
  openStdin: boolean;
  autoRemove: boolean;
  privileged: boolean;
  init: boolean;
  readOnlyRootfs: boolean;
  hostname: string;
  network: string;
  networkMode: string;
  staticIP: string;
  staticIPv6: string;
  networkAliases: string[];
  dns: string[];
  extraHosts: string[];
  ports: DockerPortRow[];
  volumes: DockerMountRow[];
  env: DockerKeyValueRow[];
  labels: DockerKeyValueRow[];
  devices: string[];
  ulimits: DockerUlimitRow[];
}

export const EMPTY_CONTAINER_SPEC: DockerContainerSpec = {
  name: '',
  image: '',
  command: '',
  restartPolicy: '',
  tty: false,
  openStdin: false,
  autoRemove: false,
  privileged: false,
  init: false,
  readOnlyRootfs: false,
  hostname: '',
  network: '',
  networkMode: '',
  staticIP: '',
  staticIPv6: '',
  networkAliases: [],
  dns: [],
  extraHosts: [],
  ports: [],
  volumes: [],
  env: [],
  labels: [],
  devices: [],
  ulimits: [],
};

const ERROR_CODE_KEYS: Record<string, I18nKey> = {
  DOCKER_UNAVAILABLE: 'Docker 未安装或不可用',
  DOCKER_DAEMON_UNAVAILABLE: '无法连接 Docker 守护进程',
  DOCKER_PERMISSION_DENIED: '无权限访问 Docker，请检查当前用户权限',
  DOCKER_REGISTRY_AUTH_NETWORK: '无法连接 Docker Hub 认证服务，请检查服务器网络、代理或镜像加速配置后重试',
  DOCKER_COMPOSE_UNAVAILABLE: '当前服务器不支持 docker compose',
  DOCKER_NETWORK_IN_USE: '网络正在被容器使用，请先移除关联容器后再删除',
  DOCKER_IMAGE_IN_USE: '镜像正在被容器使用，请先删除关联容器后再删除镜像',
};

export function dockerPayloadMessage(payload: DockerPayload | null | undefined): string {
  if (!payload) {
    return t('操作失败');
  }
  const message = String(payload.message || '').trim();
  if (payload.channelBusy) {
    const busyMessage = t('服务器连接通道已满，请稍后重试');
    return message ? `${busyMessage}\n${message.slice(0, 6000)}` : busyMessage;
  }
  const codeKey = payload.code ? ERROR_CODE_KEYS[payload.code] : '';
  if (codeKey) {
    const translated = t(codeKey);
    return message ? `${translated}\n${message.slice(0, 6000)}` : translated;
  }
  if (message) {
    return message.slice(0, 6000);
  }
  return t('操作失败');
}

export function dockerContainerName(row: DockerContainerRow): string {
  return String(row.Names || '').replace(/^\//, '') || String(row.ID || '').slice(0, 12);
}

// compose 项目名来自 docker ps 的 Labels（逗号分隔的 key=value）。
export function dockerContainerProject(row: DockerContainerRow): string {
  const labels = String(row.Labels || '');
  // podman-compose 通常同时写 com.docker.compose.project 与
  // io.podman.compose.project；后者是仅原生 Podman 项目可能保留的兼容标签。
  const match = labels.match(/(?:^|,)(?:com\.docker\.compose\.project|io\.podman\.compose\.project)=([^,]+)/);
  return match ? match[1] : '';
}

// docker stats 的 NetIO 形如 "1.2kB / 3.4kB"（接收 / 发送）。
export function dockerStatsNetIO(value?: string): { rx: string; tx: string } {
  const [rx = '', tx = ''] = String(value || '').split('/').map((part) => part.trim());
  return { rx, tx };
}

export function indexDockerStats(items: DockerContainerStats[]): Map<string, DockerContainerStats> {
  const index = new Map<string, DockerContainerStats>();
  items.forEach((item) => {
    const shortId = String(item.ID || item.Container || '').slice(0, 12);
    if (shortId) index.set(shortId, item);
    const name = String(item.Name || '').trim();
    if (name) index.set(name, item);
  });
  return index;
}

export function dockerStatsForContainer(
  row: DockerContainerRow,
  index: Map<string, DockerContainerStats>,
): DockerContainerStats | undefined {
  return index.get(String(row.ID || '').slice(0, 12)) || index.get(dockerContainerName(row));
}

export function dockerImageRef(row: DockerImageRow): string {
  const repository = String(row.Repository || '');
  const tag = String(row.Tag || '');
  // 只有仓库名和标签都有效时才拼引用；否则不带标签的仓库名会被 docker 解析成 :latest。
  if (repository && repository !== '<none>' && tag && tag !== '<none>') {
    return `${repository}:${tag}`;
  }
  return String(row.ID || '');
}

export function dockerNetworkSubnet(row: DockerNetworkRow): string {
  const list = row.IPAM?.Config || [];
  return list.map((item) => String(item.Subnet || '')).filter(Boolean).join(', ') || '-';
}

export function dockerNetworkGateway(row: DockerNetworkRow): string {
  const list = row.IPAM?.Config || [];
  return list.map((item) => String(item.Gateway || '')).filter(Boolean).join(', ') || '-';
}

export function dockerComposeDir(row: DockerComposeRow): string {
  return String(row.Path || '').replace(/\/+$/, '');
}

// 项目真正的 compose 文件：优先使用 docker compose ls 报告的 ConfigFiles。
export function dockerComposeConfigFile(row: DockerComposeRow): string {
  const first = String(row.ConfigFiles || '').split(',').map((item) => item.trim()).find(Boolean);
  if (first) return first;
  const dir = dockerComposeDir(row);
  return dir ? `${dir}/docker-compose.yml` : '';
}

// 托管项目由本应用创建，可安全删除目录；外部项目只停止不删文件。
export function isManagedDockerCompose(row: DockerComposeRow): boolean {
  if (typeof row.Managed === 'boolean') return row.Managed;
  const dir = dockerComposeDir(row);
  return !dir || dir.startsWith('$HOME/.lumeterm/docker/compose') || dir.startsWith('~/.lumeterm/docker/compose');
}

export function formatDockerTime(value: string | number | undefined): string {
  if (value === undefined || value === null || value === '') {
    return '-';
  }
  if (typeof value === 'number') {
    if (!value) return '-';
    return new Date(value * 1000).toLocaleString();
  }
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? String(value) : date.toLocaleString();
}

export function formatDockerBadge(state?: string): string {
  return String(state || '').toLowerCase().split('(')[0].trim();
}

export function statusBadgeClass(state?: string): string {
  switch (formatDockerBadge(state)) {
    case 'running':
      return 'docker-badge docker-badge-running';
    case 'paused':
    case 'restarting':
      return 'docker-badge docker-badge-warning';
    case 'exited':
    case 'dead':
      return 'docker-badge docker-badge-danger';
    default:
      return 'docker-badge';
  }
}
