import * as AppGo from '../../../bindings/lumeterm/internal/wailsapp/app';
import { warnDev } from '../../utils/devLog';

export interface QuickCommandItem {
  type?: 'group' | 'command';
  name?: string;
  command?: string;
  addCR?: boolean;
  last_modified?: number;
  expanded?: boolean;
  children?: QuickCommandItem[];
}

export interface QuickCommandTreeEntry {
  item: QuickCommandItem;
  path: string;
  children: QuickCommandTreeEntry[];
}

export type QuickCommandDropTarget = {
  path: string | null;
  position: 'before' | 'inside' | 'after';
};

export interface QuickCommandsHandle {
  isDirty: () => boolean;
  showCloseConfirm: () => void;
}

/** 快捷命令可发送的会话（根终端/子终端信息用于解析存活终端） */
export interface QuickCommandSessionLike {
  id?: string;
  terminals?: Array<{ id?: string; label?: string }>;
}

export interface QuickCommandsProps {
  sessionId: string;
  historySessionId?: string;
  addToast?: (message: string | Error, type?: string, duration?: number, actions?: unknown[]) => number;
  connectedSessions?: QuickCommandSessionLike[];
  onClose?: () => void;
}

export interface ContextMenuState {
  anchorX: number;
  anchorY: number;
  x: number;
  y: number;
  path: string;
  type: 'group' | 'command';
}

export type QuickCommandDialogState =
  | { type: 'add'; targetGroupPath: string; sourceList: QuickCommandItem[] }
  | { type: 'edit'; contextPath: string; targetGroupPath: string; sourceList: QuickCommandItem[] }
  | { type: 'addGroup'; contextPath: string; sourceList: QuickCommandItem[] }
  | { type: 'editGroup'; contextPath: string; sourceList: QuickCommandItem[] };

export async function loadCommands(): Promise<QuickCommandItem[]> {
  try {
    const raw = await AppGo.GetQuickCommands();
    const parsed = JSON.parse(raw);
    if (Array.isArray(parsed)) return parsed as QuickCommandItem[];
  } catch (_) {}
  return [];
}

export async function saveCommands(list: QuickCommandItem[]) {
  try {
    await AppGo.SaveQuickCommands(JSON.stringify(list));
    window.dispatchEvent(new CustomEvent('quick-commands-changed'));
    return true;
  } catch (e) {
    warnDev('[QuickCommands] saveCommands failed:', e);
    return false;
  }
}

export async function saveCommandsLocal(list: QuickCommandItem[]) {
  try {
    await AppGo.SaveQuickCommandsLocal(JSON.stringify(list));
  } catch (_) {}
}

export function filterTree(items: QuickCommandItem[], keyword: string, parentPath = ''): QuickCommandTreeEntry[] {
  const kw = keyword.toLowerCase();
  const result: QuickCommandTreeEntry[] = [];
  items.forEach((item, i) => {
    const path = parentPath ? `${parentPath}/${i}` : String(i);
    const isGroup = item.type === 'group';
    const children = isGroup && item.children ? filterTree(item.children, kw, path) : [];
    if (!kw || children.length > 0 || (item.name || '').toLowerCase().includes(kw) ||
        (!isGroup && (item.command || '').toLowerCase().includes(kw))) {
      result.push({ item, path, children });
    }
  });
  return result;
}

export const resolvePath = (
  list: QuickCommandItem[],
  path: string,
): { parent: QuickCommandItem[]; idx: number; item: QuickCommandItem | null | undefined } => {
  const parts = path.split('/').map(Number);
  let cur = list;
  let parent: QuickCommandItem[] = [];
  let idx = -1;
  for (let i = 0; i < parts.length; i++) {
    parent = cur;
    idx = parts[i];
    if (i === parts.length - 1) return { parent, idx, item: cur[idx] };
    cur = cur[idx]?.children || [];
  }
  return { parent, idx, item: null };
};

export const cloneAlongPath = (list: QuickCommandItem[], path: string) => {
  const parts = path.split('/').map(Number);
  const newList = [...list];
  let cur = newList;
  for (let i = 0; i < parts.length; i++) {
    const idx = parts[i];
    cur[idx] = { ...(cur[idx] || {}) };
    if (i < parts.length - 1) {
      cur[idx].children = [...(cur[idx].children || [])];
      cur = cur[idx].children;
    }
  }
  return newList;
};

export const collectGroups = (list: QuickCommandItem[], unnamedGroup: string, basePath = '', baseLabel = '') => {
  const groups: Array<{ label: string; path: string }> = [];
  if (!Array.isArray(list)) return groups;
  list.forEach((item, i) => {
    if (item.type !== 'group') return;
    const path = basePath ? `${basePath}/${i}` : String(i);
    const name = item.name || unnamedGroup;
    const label = baseLabel ? `${baseLabel} / ${name}` : name;
    groups.push({ label, path });
    if (item.children) groups.push(...collectGroups(item.children, unnamedGroup, path, label));
  });
  return groups;
};

export const inputClass =
  'w-full box-border px-2.5 py-1.5 text-xs rounded-[var(--radius-sm)] bg-sunken border border-line text-primary outline-none font-[inherit] focus:border-focus focus:ring-1 focus:ring-accent/30';
