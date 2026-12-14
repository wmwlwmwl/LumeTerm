import { Ellipsis, Layers, Play, Square } from 'lucide-react';
import { useState } from 'react';
import { t, tLoose } from '../../../i18n.ts';
import { ContextMenu, type MenuItem } from '../../ui';
import { formatDockerTime, isManagedDockerCompose, type DockerComposeRow, type DockerContainerRow } from './dockerTypes.ts';

export type DockerComposeState = 'running' | 'partial' | 'stopped' | 'unbuilt';

export function dockerComposeState(containers: DockerContainerRow[], rawStatus?: string): DockerComposeState {
  const total = containers.length;
  const running = containers.filter((row) => String(row.State || '').toLowerCase() === 'running').length;
  if (total === 0) {
    const status = String(rawStatus || '').toLowerCase();
    return status.includes('exited') || status.includes('stopped') ? 'stopped' : 'unbuilt';
  }
  if (running === 0) return 'stopped';
  if (running < total) return 'partial';
  return 'running';
}

export function dockerComposeStateLabel(state: DockerComposeState): string {
  switch (state) {
    case 'running':
      return tLoose('正在运行');
    case 'partial':
      return tLoose('部分运行');
    case 'stopped':
      return t('已停止');
    default:
      return tLoose('未构建');
  }
}

function composeBadgeClass(state: DockerComposeState): string {
  switch (state) {
    case 'running':
      return 'docker-badge docker-badge-running';
    case 'partial':
      return 'docker-badge docker-badge-danger';
    case 'stopped':
      return 'docker-badge docker-badge-warning';
    default:
      return 'docker-badge';
  }
}

export function shortDockerPath(value?: string): string {
  const path = String(value || '');
  return path.replace(/^\$HOME/, '~');
}

export interface DockerComposeCardProps {
  row: DockerComposeRow;
  containers: DockerContainerRow[];
  busy: boolean;
  onOpen: () => void;
  onStart: () => void;
  onStop: () => void;
  onEdit: () => void;
  onForcePull: () => void;
  onDelete: () => void;
}

export default function DockerComposeCard({
  row,
  containers,
  busy,
  onOpen,
  onStart,
  onStop,
  onEdit,
  onForcePull,
  onDelete,
}: DockerComposeCardProps) {
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null);
  const name = String(row.Name || '');
  const state = dockerComposeState(containers, row.Status);
  const running = state === 'running' || state === 'partial';
  const managed = isManagedDockerCompose(row);
  const canOperate = managed || Boolean(row.Path);
  const dotClass = state === 'running' ? 'running' : state === 'partial' ? 'danger' : state === 'stopped' ? 'paused' : 'idle';

  const menuItems: MenuItem[] = [
    { label: t('详情'), onSelect: onOpen },
    { label: tLoose('编辑 YAML'), onSelect: onEdit },
    { label: tLoose('强制拉取并启动'), onSelect: onForcePull, disabled: !canOperate },
    'separator',
    ...(running ? [{ label: t('停止'), danger: true, onSelect: onStop, disabled: !canOperate }] : []),
    { label: t('删除'), danger: true, onSelect: onDelete, disabled: !canOperate },
  ];

  return (
    <div
      className="docker-container-card docker-compose-card"
      role="button"
      tabIndex={0}
      onClick={onOpen}
      onKeyDown={(event) => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          onOpen();
        }
      }}
    >
      <div className="docker-container-avatar" aria-hidden="true">
        <Layers size={18} />
        <span className={`docker-container-dot docker-container-dot-${dotClass}`} />
      </div>
      <div className="docker-container-body">
        <div className="docker-container-head">
          <strong className="docker-container-name" title={name}>{name}</strong>
          <span className={composeBadgeClass(state)}>{dockerComposeStateLabel(state)}</span>
          {!managed ? <span className="docker-badge">{tLoose('外部项目')}</span> : null}
        </div>
        <div className="docker-container-meta">
          <span>{t('容器')}: {containers.length}</span>
          {Number(row.CreatedAt || 0) > 0 ? <span>{t('创建时间')}: {formatDockerTime(row.CreatedAt)}</span> : null}
          <span className="docker-compose-path" title={String(row.Path || '')}>{shortDockerPath(row.Path) || '-'}</span>
        </div>
      </div>
      <div className="docker-container-actions" onClick={(event) => event.stopPropagation()}>
        <button
          type="button"
          className={`docker-icon-btn${running ? ' docker-icon-btn-danger' : ' docker-icon-btn-success'}`}
          title={running ? t('停止') : t('启动')}
          aria-label={running ? t('停止') : t('启动')}
          disabled={busy || !canOperate}
          onClick={running ? onStop : onStart}
        >
          {running ? <Square size={13} /> : <Play size={13} />}
        </button>
        <button
          type="button"
          className={`docker-icon-btn${menu ? ' active' : ''}`}
          title={tLoose('更多操作')}
          aria-label={tLoose('更多操作')}
          aria-haspopup="menu"
          aria-expanded={Boolean(menu)}
          onClick={(event) => {
            const rect = event.currentTarget.getBoundingClientRect();
            setMenu({ x: rect.right - 8, y: rect.bottom + 4 });
          }}
        >
          <Ellipsis size={15} />
        </button>
      </div>
      {menu ? <ContextMenu x={menu.x} y={menu.y} minWidth={180} onClose={() => setMenu(null)} items={menuItems} /> : null}
    </div>
  );
}
