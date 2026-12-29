import type React from 'react';
import type * as config from '../../../bindings/lumeterm/internal/config/models';
import type { ServerListViewMode } from '../../hooks/useDashboardPreferences.ts';
import type { ServerPingResult } from '../../hooks/useServerPing.ts';

export const MENU_ESTIMATED_WIDTH = 196;
export const MENU_ESTIMATED_HEIGHT = 160;

export type ReorderPosition = 'before' | 'after';

/** 拖拽排序事件集合 + 键盘等价操作，挂到卡片/表格行/分组头上 */
export interface ServerDragProps {
  className?: string;
  tabIndex?: number;
  onKeyDown?: React.KeyboardEventHandler;
  onPointerDown?: React.PointerEventHandler;
  'aria-keyshortcuts'?: string;
}

export interface SaveFlowHighlights {
  serverId: string | null;
  rowPulse: unknown;
  fields: Record<string, unknown>;
}

export function getSaveFlowTokens(highlights: SaveFlowHighlights | undefined, serverId: string) {
  if (!highlights || highlights.serverId !== serverId) {
    return { rowToken: null, nameToken: null, hostToken: null, usernameToken: null };
  }
  const fields = highlights.fields || {};
  return {
    rowToken: highlights.rowPulse || null,
    nameToken: fields.name || null,
    hostToken: fields.host || fields.port || fields.username || null,
    usernameToken: fields.username || null,
  };
}

export interface ServerListProps {
  servers: config.Connection[];
  credentials: config.Credential[];
  pingEnabled: boolean;
  pings: Record<string, ServerPingResult>;
  sessions: Array<{ id?: string; serverId?: string; status?: string; osInfo?: unknown; [key: string]: unknown }>;
  activeSessionId: string | null;
  viewMode?: ServerListViewMode;
  hideSensitive?: boolean;
  searchQuery?: string;
  onClearSearch?: () => void;
  onAddFirstServer?: () => void;
  onConnect: (server: config.Connection) => void;
  onEdit: (server: config.Connection, payload: unknown) => void;
  onClone: (server: config.Connection, payload: unknown) => void;
  onDelete: (id: string) => void;
  onMoveGroup?: (id: string, group: string) => void;
  onReorderServer?: (serverId: string, targetServerId: string, position: ReorderPosition) => void;
  onReorderGroup?: (groupName: string, targetGroupName: string, position: ReorderPosition) => void;
  onMoveServerToGroup?: (serverId: string, groupName: string) => void;
  addToast: (message: string | Error, type?: string, duration?: number, actions?: unknown[]) => number;
  saveFlowHighlights?: SaveFlowHighlights;
  selectionMode?: boolean;
  selectedIds?: string[];
  onSelectChange: (payload: string | string[] | Array<{ id: string; selected: boolean }>) => void;
  onBatchDelete?: (ids: string[]) => void;
  onBatchConnect?: (ids: string[]) => void;
  onBatchMoveGroup?: (ids: string[], group: string) => void;
  onGroupDelete?: (groupName: string, ids: string[]) => void;
  onRenameGroup?: (oldName: string) => string | null | Promise<string | null>;
  onBatchExport?: (ids: string[]) => void;
  onExitSelectionMode?: () => void;
  collapsedGroups: Set<string>;
  onCollapsedGroupsChange: React.Dispatch<React.SetStateAction<Set<string>>>;
}

/** 扁平列表条目（分组 header 或服务器卡片） */
export type FlatItem =
  | { type: 'header'; groupName: string; count: number; collapsed: boolean }
  | { type: 'server'; server: config.Connection };
