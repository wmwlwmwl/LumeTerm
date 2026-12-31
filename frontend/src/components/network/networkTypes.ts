export const HISTORY_SIZE = 60;

export interface TrafficHistory {
  up: number[];
  down: number[];
  times: number[];
}

export function createTrafficHistory(now: number, intervalSeconds: number): TrafficHistory {
  const interval = Number.isFinite(intervalSeconds) && intervalSeconds > 0 ? intervalSeconds : 3;
  return {
    up: Array(HISTORY_SIZE).fill(0),
    down: Array(HISTORY_SIZE).fill(0),
    times: Array.from({ length: HISTORY_SIZE }, (_, index) => now - (HISTORY_SIZE - 1 - index) * interval * 1000),
  };
}

export function appendTrafficHistory(prev: TrafficHistory, up: number, down: number, time: number): TrafficHistory {
  return {
    up: [...prev.up, up].slice(-HISTORY_SIZE),
    down: [...prev.down, down].slice(-HISTORY_SIZE),
    times: [...prev.times, time].slice(-HISTORY_SIZE),
  };
}

export interface TrafficAxisScale {
  max: number;
  ticks: number[];
  labels: string[];
}

function niceAxisStep(rawStep: number): number {
  if (!Number.isFinite(rawStep) || rawStep <= 0) return 1;
  const exponent = Math.floor(Math.log10(rawStep));
  const base = 10 ** exponent;
  const fraction = rawStep / base;
  const niceFraction = fraction <= 1 ? 1 : fraction <= 2 ? 2 : fraction <= 2.5 ? 2.5 : fraction <= 3 ? 3 : fraction <= 4 ? 4 : fraction <= 5 ? 5 : 10;
  return niceFraction * base;
}

function axisStepDecimals(step: number): number {
  for (let digits = 0; digits <= 3; digits += 1) {
    const scaled = step * 10 ** digits;
    if (Math.abs(scaled - Math.round(scaled)) < 1e-6) return digits;
  }
  return 3;
}

export function buildTrafficAxisScale(maxValue: number): TrafficAxisScale {
  const safeMax = Number.isFinite(maxValue) && maxValue > 0 ? maxValue : 1;
  let unit = 'KB/s';
  let divisor = 1;
  if (safeMax >= 1024 * 1024) {
    unit = 'GB/s';
    divisor = 1024 * 1024;
  } else if (safeMax >= 1024) {
    unit = 'MB/s';
    divisor = 1024;
  } else if (safeMax < 1) {
    unit = 'B/s';
    divisor = 1 / 1024;
  }
  const maxInUnit = safeMax / divisor;
  const step = niceAxisStep(maxInUnit / 5);
  const maxUnits = Math.max(1, Math.ceil(maxInUnit / step - 1e-9));
  const decimals = axisStepDecimals(step);
  const ticks: number[] = [];
  const labels: string[] = [];
  for (let i = 0; i <= maxUnits; i += 1) {
    const valueInUnit = Number((i * step).toFixed(6));
    ticks.push(valueInUnit * divisor);
    labels.push(`${valueInUnit <= 0 ? '0' : valueInUnit.toFixed(decimals)} ${unit}`);
  }
  return { max: Number((maxUnits * step).toFixed(6)) * divisor, ticks, labels };
}

/** 文件内复用卡片基底（surface-raised + border + r8），等价于原先重复手写的卡片内联样式 */
export const CARD_SHELL = 'bg-raised border border-line rounded-[var(--radius-md)]';

/** 网卡统计（AppGo.NetworkInfo 返回的宽松结构） */
export interface NetworkInterfaceInfo {
  name?: string;
  uploadSpeed?: number;
  downloadSpeed?: number;
  uploadTotal?: number;
  downloadTotal?: number;
}

/** 连接对端 */
export interface ConnectionPeer {
  ip?: string;
  port?: string | number;
  proto?: string;
  location?: string;
  upload?: number;
  download?: number;
}

/** 监听端口连接条目 */
export interface NetworkConnection {
  pid?: string | number;
  name?: string;
  listenIP?: string;
  port?: string | number;
  proto?: string;
  ipCount?: number;
  connCount?: number;
  upload?: number;
  download?: number;
  peers?: ConnectionPeer[];
}

/** 连接条目的稳定标识（后端按 proto|pid|name|listenIP|port 聚合，跨刷新不变） */
export const getConnectionKey = (item: NetworkConnection): string =>
  `${item.proto || 'tcp'}-${item.pid ?? '-'}-${item.name ?? '-'}-${item.listenIP ?? '*'}-${item.port ?? '-'}`;

export interface NetworkState {
  uploadSpeed?: number;
  downloadSpeed?: number;
  uploadTotal?: number;
  downloadTotal?: number;
  interfaces?: NetworkInterfaceInfo[];
  connections?: NetworkConnection[];
}

export const connectionSortFns: Record<string, (a: NetworkConnection, b: NetworkConnection) => number> = {
  pid: (a, b) => Number(a.pid || 0) - Number(b.pid || 0),
  name: (a, b) => (a.name || '').localeCompare(b.name || ''),
  proto: (a, b) => (a.proto || 'tcp').localeCompare(b.proto || 'tcp'),
  listenIP: (a, b) => (a.listenIP || '').localeCompare(b.listenIP || ''),
  port: (a, b) => Number(a.port || 0) - Number(b.port || 0),
  ipCount: (a, b) => (a.ipCount || 0) - (b.ipCount || 0),
  connCount: (a, b) => (a.connCount || 0) - (b.connCount || 0),
  upload: (a, b) => (a.upload || 0) - (b.upload || 0),
  download: (a, b) => (a.download || 0) - (b.download || 0),
};

export const defaultConnectionColWidths: Record<string, number> = {
  pid: 70,
  name: 150,
  proto: 64,
  listenIP: 150,
  port: 80,
  ipCount: 70,
  connCount: 80,
  upload: 90,
  download: 90,
};
