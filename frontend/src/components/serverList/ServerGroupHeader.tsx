import { Check, ChevronDown, ChevronUp, Folder, FolderOpen, Minus, Trash2 } from 'lucide-react';
import type React from 'react';
import { useTranslation } from '../../i18n.ts';
import { cn } from '../../utils/cn.ts';
import Tiptop from '../Tiptop.tsx';
import type { ServerDragProps } from './serverListTypes.ts';

export interface ServerGroupHeaderProps {
  groupName: string;
  count: number;
  collapsed: boolean;
  selectionMode: boolean;
  isGroupSelected: (g: string) => boolean;
  isGroupPartiallySelected: (g: string) => boolean;
  handleGroupToggleSelect: (g: string) => void;
  toggleGroup: (g: string) => void;
  openGroupHeaderMenu: (e: React.MouseEvent, g: string) => void;
  onGroupDelete?: (groupName: string, ids: string[]) => void;
  allGroupServerIds: Record<string, string[]>;
  moveGroup: (g: string, dir: number) => void;
  isTableView?: boolean;
  dragProps?: ServerDragProps;
}

export function ServerGroupHeader({
  groupName,
  count,
  collapsed,
  selectionMode,
  isGroupSelected,
  isGroupPartiallySelected,
  handleGroupToggleSelect,
  toggleGroup,
  openGroupHeaderMenu,
  onGroupDelete,
  allGroupServerIds,
  moveGroup,
  isTableView = false,
  dragProps,
}: ServerGroupHeaderProps) {
  const { t } = useTranslation();
  const { className: dragClassName, ...dragHandlers } = dragProps || {};

  const content = (
    <>
      {selectionMode && (
        <div
          className={cn('custom-checkbox', isGroupSelected(groupName) ? 'checked' : (isGroupPartiallySelected(groupName) ? 'indeterminate' : ''))}
          onClick={(e) => {
            e.stopPropagation();
            handleGroupToggleSelect(groupName);
          }}
        >
          {isGroupSelected(groupName) ? (
            <Check size={10} strokeWidth={4} />
          ) : (isGroupPartiallySelected(groupName) ? (
            <Minus size={10} strokeWidth={4} />
          ) : null)}
        </div>
      )}
      <span onClick={() => toggleGroup(groupName)} className={cn('items-center gap-1.5 cursor-pointer flex-1 rounded-[var(--radius-sm)]', isTableView ? 'inline-flex' : 'flex')}>
        {collapsed ? <Folder size={14} /> : <FolderOpen size={14} />}
        <span>{groupName || t('未分组')}</span>
        <span className="text-xs text-tertiary">({count})</span>
      </span>
      {selectionMode && groupName && onGroupDelete && (
        <Tiptop text={t('删除分组')} placement="bottom">
          <button
            onClick={(e) => {
              e.stopPropagation();
              const ids = allGroupServerIds[groupName];
              if (ids && ids.length > 0 && onGroupDelete) {
                onGroupDelete(groupName, ids);
              }
            }}
            className={cn('bg-transparent border-none cursor-pointer p-0.5 text-danger rounded-[var(--radius-sm)]', isTableView ? 'inline-flex' : 'flex')}
            aria-label={t('删除分组')}
          >
            <Trash2 size={13} />
          </button>
        </Tiptop>
      )}
      {groupName && (
        <span className={cn('gap-0.5', isTableView ? 'inline-flex' : 'flex')}>
          <Tiptop text={t('上移')}>
            <button onClick={(e) => { e.stopPropagation(); moveGroup(groupName, -1); }} className={cn('bg-transparent border-none cursor-pointer p-0.5 text-tertiary rounded-[var(--radius-sm)]', isTableView ? 'inline-flex' : 'flex')} aria-label={t('上移')}>
              <ChevronUp size={13} />
            </button>
          </Tiptop>
          <Tiptop text={t('下移')}>
            <button onClick={(e) => { e.stopPropagation(); moveGroup(groupName, 1); }} className={cn('bg-transparent border-none cursor-pointer p-0.5 text-tertiary rounded-[var(--radius-sm)]', isTableView ? 'inline-flex' : 'flex')} aria-label={t('下移')}>
              <ChevronDown size={13} />
            </button>
          </Tiptop>
        </span>
      )}
    </>
  );

  if (isTableView) {
    return (
      <tr key={`__group_${groupName || 'ungrouped'}`} data-group-header={groupName} className={cn('server-group-header', dragClassName)} {...dragHandlers}>
        <td
          colSpan={6 + (selectionMode ? 1 : 0)}
          onContextMenu={(e) => openGroupHeaderMenu(e, groupName)}
          className="px-2 pt-1.5 pb-0.5 text-sm text-secondary font-medium select-none"
        >
          <span className="inline-flex items-center gap-1.5 w-full">
            {content}
          </span>
        </td>
      </tr>
    );
  }

  return (
    <div
      key={`__group_${groupName || 'ungrouped'}`}
      data-group-header={groupName}
      {...dragHandlers}
      onContextMenu={(e) => openGroupHeaderMenu(e, groupName)}
      className={cn(
        'server-group-header col-span-full flex items-center gap-1.5 px-1.5 py-1 pt-2 mt-1 border-t border-line-subtle text-sm text-secondary font-medium select-none',
        collapsed ? 'mb-0' : 'mb-1',
        dragClassName,
      )}
    >
      {content}
    </div>
  );
}
