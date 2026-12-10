import { ChevronDown, ChevronRight } from 'lucide-react';
import { useState, Fragment, type ReactNode } from 'react';
import { t } from '../../../i18n.ts';
import { Button } from '../../ui';

export interface DockerColumn<T> {
  key: string;
  title: string;
  className?: string;
  render: (row: T, index: number) => ReactNode;
}

interface DockerTableProps<T> {
  columns: DockerColumn<T>[];
  rows: T[];
  rowKey: (row: T, index: number) => string;
  actions?: (row: T) => ReactNode;
  loading?: boolean;
  error?: string;
  emptyText: string;
  onRetry?: () => void;
}

export function DockerTable<T>({
  columns,
  rows,
  rowKey,
  actions,
  loading = false,
  error = '',
  emptyText,
  onRetry,
}: DockerTableProps<T>) {
  const [expandedKeys, setExpandedKeys] = useState<Set<string>>(() => new Set());

  if (loading) {
    return <div className="docker-state">{t('加载中...')}</div>;
  }
  if (error) {
    return (
      <div className="docker-state docker-state-error">
        <div className="docker-error-text">{error}</div>
        {onRetry ? <Button size="sm" onClick={onRetry}>{t('刷新')}</Button> : null}
      </div>
    );
  }
  if (rows.length === 0) {
    return <div className="docker-state">{emptyText}</div>;
  }

  const toggleExpanded = (key: string) => {
    setExpandedKeys((current) => {
      const next = new Set(current);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  };

  return (
    <div className="docker-table-wrap">
      <table className="docker-table">
        <thead>
          <tr>
            {actions ? <th className="docker-actions-head">{t('操作')}</th> : null}
            {columns.map((column) => (
              <th key={column.key} className={column.className}>{column.title}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row, index) => {
            const key = rowKey(row, index);
            const expanded = expandedKeys.has(key);
            return (
              <Fragment key={key}>
                <tr>
                  {actions ? (
                    <td className="docker-expand-cell">
                      <button
                        type="button"
                        className="docker-expand-btn"
                        aria-label={t('操作')}
                        aria-expanded={expanded}
                        onClick={() => toggleExpanded(key)}
                      >
                        {expanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
                      </button>
                    </td>
                  ) : null}
                  {columns.map((column) => (
                    <td key={column.key} className={column.className}>{column.render(row, index)}</td>
                  ))}
                </tr>
                {actions && expanded ? (
                  <tr className="docker-expand-row">
                    <td colSpan={columns.length + 1}>
                      <div className="docker-actions-panel">{actions(row)}</div>
                    </td>
                  </tr>
                ) : null}
              </Fragment>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
