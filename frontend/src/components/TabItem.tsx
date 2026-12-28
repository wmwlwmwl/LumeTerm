import type React from 'react';
import { X } from 'lucide-react';
import type { TabDragProps } from '../hooks/useTabDragReorder.ts';

export interface TabItemClose {
  label: string;
  onClose: (event: React.MouseEvent<HTMLElement>) => void;
  iconSize?: number;
}

export interface TabItemProps {
  active?: boolean;
  dragging?: boolean;
  dragProps?: TabDragProps;
  className?: string;
  style?: React.CSSProperties;
  title?: string;
  onClick?: React.MouseEventHandler<HTMLDivElement>;
  onDoubleClick?: React.MouseEventHandler<HTMLDivElement>;
  onContextMenu?: React.MouseEventHandler<HTMLDivElement>;
  onMouseDown?: React.MouseEventHandler<HTMLDivElement>;
  close?: TabItemClose | null;
  dataAttributes?: Record<string, string>;
  children?: React.ReactNode;
}

// 四类标签（服务器/AI 对话/编辑器/文件管理器）共用的标签外壳：
// 统一拖拽属性、拖拽态隐藏、激活态类名与关闭按钮行为。
export default function TabItem({
  active = false,
  dragging = false,
  dragProps,
  className = '',
  style,
  title,
  onClick,
  onDoubleClick,
  onContextMenu,
  onMouseDown,
  close,
  dataAttributes,
  children,
}: TabItemProps) {
  return (
    <div
      {...dataAttributes}
      {...dragProps}
      role="tab"
      aria-selected={active}
      tabIndex={0}
      style={{ opacity: dragging ? 0 : 1, ...style }}
      className={`app-tab ${className}${active ? ' active' : ''}`.trim()}
      title={title}
      onClick={onClick}
      onDoubleClick={onDoubleClick}
      onContextMenu={onContextMenu}
      onMouseDown={onMouseDown}
      onKeyDown={(event) => {
        if (event.target !== event.currentTarget) return;
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          event.currentTarget.click();
        }
      }}
    >
      {children}
      {close ? (
        <span
          role="button"
          tabIndex={0}
          aria-label={close.label}
          title={close.label}
          className="app-tab-close"
          onClick={(event) => {
            event.preventDefault();
            event.stopPropagation();
            close.onClose(event);
          }}
          onDoubleClick={(event) => event.stopPropagation()}
          onKeyDown={(event) => {
            if (event.key === 'Enter' || event.key === ' ') {
              event.preventDefault();
              event.stopPropagation();
              event.currentTarget.click();
            }
          }}
        >
          <X size={close.iconSize ?? 10} />
        </span>
      ) : null}
    </div>
  );
}
