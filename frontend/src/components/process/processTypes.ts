/** 进程条目（GetFullProcessList 返回的宽松结构） */
export interface ProcessInfo {
  pid: string;
  cpu?: number;
  mem?: number;
  user?: string;
  name?: string;
  cmd?: string;
  loc?: string;
  stat?: string;
  nlwp?: number;
  etime?: string;
  /** 进程实例标识（启动时间），用于识别 PID 复用 */
  start?: string;
  /** 刷新后进程已不在列表中；保留最后快照用于查看 */
  exited?: boolean;
}

/** 右键菜单状态 */
export interface ProcessContextMenu {
  x: number;
  y: number;
  process: ProcessInfo;
}

/** 详情面板状态 */
export interface DetailState {
  processes: ProcessInfo[];
  activePid: string | null;
}

/** 详情面板 reducer 动作 */
export type DetailAction =
  | { type: 'toggle'; process: ProcessInfo }
  | { type: 'open'; process: ProcessInfo }
  | { type: 'close'; pid: string }
  | { type: 'closeAll' }
  | { type: 'sync'; processes: ProcessInfo[] };

/** 详情面板 reducer：toggle 点击已激活标签会关闭，open 只激活/更新不关闭 */
export function detailReducer(state: DetailState, action: DetailAction): DetailState {
  switch (action.type) {
    case 'toggle': {
      const idx = state.processes.findIndex((p) => p.pid === action.process.pid);
      if (idx >= 0) {
        if (state.activePid === action.process.pid) {
          const next = state.processes.filter((p) => p.pid !== action.process.pid);
          const ni = next.length ? Math.min(idx, next.length - 1) : -1;
          return { processes: next, activePid: ni >= 0 ? next[ni].pid : null };
        }
        return { ...state, activePid: action.process.pid };
      }
      return { processes: [...state.processes, action.process], activePid: action.process.pid };
    }
    case 'open': {
      const exists = state.processes.some((p) => p.pid === action.process.pid);
      return {
        processes: exists
          ? state.processes.map((p) => (p.pid === action.process.pid ? action.process : p))
          : [...state.processes, action.process],
        activePid: action.process.pid,
      };
    }
    case 'close': {
      const next = state.processes.filter((p) => p.pid !== action.pid);
      return {
        processes: next,
        activePid: state.activePid === action.pid
          ? (next.length ? next[Math.min(state.processes.findIndex((p) => p.pid === action.pid), next.length - 1)].pid : null)
          : state.activePid,
      };
    }
    case 'closeAll':
      return { processes: [], activePid: null };
    case 'sync':
      return syncDetailProcesses(state, action.processes);
    default:
      return state;
  }
}

type ProcessFocusListener = (sessionId: string, pid: string) => void;
let pendingProcessFocus: { sessionId: string; pid: string } | null = null;
const processFocusListeners = new Set<ProcessFocusListener>();

/** 请求进程页打开指定 PID 的详情（探针热点行点击后调用，加载完成时消费） */
export function requestProcessFocus(sessionId: string, pid: string) {
  pendingProcessFocus = { sessionId, pid };
  processFocusListeners.forEach((listener) => listener(sessionId, pid));
}

export function consumeProcessFocus(sessionId: string): string | null {
  if (!pendingProcessFocus || pendingProcessFocus.sessionId !== sessionId) return null;
  const pid = pendingProcessFocus.pid;
  pendingProcessFocus = null;
  return pid;
}

/** 点击前已发出的旧请求不能消费焦点；点击后发起的请求可以消费。 */
export function canConsumeProcessFocus(requestSeq: number, minSeq: number | null): boolean {
  return minSeq === null || requestSeq >= minSeq;
}

/** 订阅焦点请求：页面已激活时立即响应，不必等下一轮轮询 */
export function subscribeProcessFocus(listener: ProcessFocusListener): () => void {
  processFocusListeners.add(listener);
  return () => {
    processFocusListeners.delete(listener);
  };
}

function sameProcess(a: ProcessInfo, b: ProcessInfo) {
  return a.cpu === b.cpu
    && a.mem === b.mem
    && a.user === b.user
    && a.name === b.name
    && a.cmd === b.cmd
    && a.loc === b.loc
    && a.stat === b.stat
    && a.nlwp === b.nlwp
    && a.etime === b.etime
    && a.start === b.start;
}

/** 用最新进程列表刷新已打开的详情标签；消失的进程标记为已退出 */
export function syncDetailProcesses(state: DetailState, latest: ProcessInfo[]): DetailState {
  if (state.processes.length === 0) return state;
  const byPid = new Map(latest.map((p) => [p.pid, p]));
  let changed = false;
  const next = state.processes.map((p) => {
    const fresh = byPid.get(p.pid);
    if (fresh) {
      if (!p.exited && sameProcess(p, fresh)) return p;
      changed = true;
      return fresh;
    }
    if (p.exited) return p;
    changed = true;
    return { ...p, exited: true };
  });
  return changed ? { ...state, processes: next } : state;
}

/** 有界并发批量终止，返回成功与失败的 PID，不吞失败 */
export async function runKillBatch(
  pids: string[],
  killFn: (pid: string) => Promise<void>,
  limit = 4,
): Promise<{ succeeded: string[]; failed: string[] }> {
  const succeeded: string[] = [];
  const failed: string[] = [];
  let cursor = 0;
  const worker = async () => {
    while (cursor < pids.length) {
      const pid = pids[cursor++];
      try {
        await killFn(pid);
        succeeded.push(pid);
      } catch {
        failed.push(pid);
      }
    }
  };
  const workers = Array.from({ length: Math.min(Math.max(1, limit), pids.length) }, () => worker());
  await Promise.all(workers);
  return { succeeded, failed };
}

// ponytail: input is MB from Go backend (ps RSS KB → /1024 → MB)
export const fmem = (mb: number | undefined) => {
  const v = Number(mb);
  if (v < 1) return (v * 1024).toFixed(0) + 'K';
  if (v < 1024) return v.toFixed(1) + 'M';
  return (v / 1024).toFixed(1) + 'G';
};

const processCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

export const sortFns: Record<string, (a: ProcessInfo, b: ProcessInfo) => number> = {
  pid: (a, b) => Number(a.pid) - Number(b.pid),
  cpu: (a, b) => (a.cpu || 0) - (b.cpu || 0),
  mem: (a, b) => (a.mem || 0) - (b.mem || 0),
  user: (a, b) => processCollator.compare(a.user || '', b.user || ''),
  name: (a, b) => processCollator.compare(a.name || '', b.name || ''),
};

export const ROW_H = 33;
export const OVERSCAN = 5;
export const TABLE_MIN_WIDTH = 760;
