import { useState } from 'react';
import { Z } from '../../constants/zIndex.ts';
import type React from 'react';
import { Folder } from 'lucide-react';
import { useTranslation } from '../../i18n.ts';
import Tiptop from '../Tiptop.tsx';
import type { QuickCommandItem, QuickCommandTreeEntry } from './quickCommandTypes.ts';
import type { useQuickCommands } from './useQuickCommands.ts';

export interface TreeNodeProps extends Pick<ReturnType<typeof useQuickCommands>, 'canReorder' | 'dragItemProps' | 'dropProps' | 'dropTarget'> {
  entry: QuickCommandTreeEntry;
  searching: boolean;
  selectedPath: string | null;
  onSelect: (path: string) => void;
  onContextMenu: (e: React.MouseEvent, path: string, type: 'group' | 'command') => void;
  onExecute: (item: QuickCommandItem) => void;
  onMove: (path: string, direction: -1 | 1) => void;
}

export function TreeNode({ entry, ...props }: TreeNodeProps) {
  const { item, path, children } = entry;
  const {
    searching, selectedPath, onSelect, onContextMenu, onExecute, onMove,
    canReorder, dragItemProps, dropProps, dropTarget,
  } = props;
  const { t } = useTranslation();
  const [hover, setHover] = useState(false);
  const isGroup = item.type === 'group';
  const isExpanded = searching || item.expanded !== false;
  const isSelected = selectedPath === path;
  const dropPos = dropTarget?.path === path ? dropTarget.position : null;

  const arrowBtn = (dir: -1 | 1) => (
    <Tiptop text={dir === -1 ? t('上移') : t('下移')}>
      <span
        onClick={(e) => { e.stopPropagation(); onMove?.(path, dir); }}
        className="text-[10px] cursor-pointer text-muted px-[3px] leading-[14px] select-none"
        style={{ visibility: hover ? 'visible' : 'hidden' }}
      >
        {dir === -1 ? '▲' : '▼'}
      </span>
    </Tiptop>
  );

  return (
    <div className="relative">
      <div
        onClick={() => onSelect(path)}
        onDoubleClick={isGroup ? undefined : (e) => { e.stopPropagation(); onExecute(item); }}
        onContextMenu={(e) => { e.preventDefault(); e.stopPropagation(); onContextMenu(e, path, isGroup ? 'group' : 'command'); }}
        onMouseEnter={() => setHover(true)}
        onMouseLeave={() => setHover(false)}
        {...dragItemProps(path)}
        {...dropProps((e) => {
          const { top, height } = e.currentTarget.getBoundingClientRect();
          const y = (e.clientY - top) / height;
          return { path, position: y < 0.25 ? 'before' : isGroup && y < 0.75 ? 'inside' : 'after' };
        })}
        className={`flex items-center px-2 py-[5px] cursor-pointer rounded-[var(--radius-sm)] select-none transition-colors duration-[80ms] ${
          isGroup ? 'gap-1 text-base' : 'text-sm'
        } ${dropPos === 'inside' ? 'bg-active outline outline-1 outline-dashed outline-accent'
          : isSelected ? 'bg-active text-primary' : hover ? 'bg-hover text-primary' : 'text-secondary'}`}
      >
        {isGroup && (
          <span className="text-[10px] w-3.5 text-center shrink-0">{isExpanded ? '▼' : '▶'}</span>
        )}
        <span className="flex-1 overflow-hidden text-ellipsis whitespace-nowrap text-sm">
          {isGroup && <><Folder size={14} className="shrink-0" /> </>}{item.name}
        </span>
        {canReorder && arrowBtn(-1)}
        {canReorder && arrowBtn(1)}
      </div>
      {(dropPos === 'before' || dropPos === 'after') && (
        <div
          className="pointer-events-none absolute left-1 right-1 h-0.5 bg-success rounded-full"
          style={{ [dropPos === 'before' ? 'top' : 'bottom']: -1, zIndex: Z.SCROLLBAR }}
        />
      )}
      {isGroup && isExpanded && children.map((child) => (
        <div key={child.path} className="pl-4">
          <TreeNode entry={child} {...props} />
        </div>
      ))}
      {isGroup && isExpanded && !item.children?.length && (
        <div className="italic py-1 pr-2 pl-[30px] text-xs text-muted">
          {t('(空分组，右键添加命令)')}
        </div>
      )}
    </div>
  );
}
