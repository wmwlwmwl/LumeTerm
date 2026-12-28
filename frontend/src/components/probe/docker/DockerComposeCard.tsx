import { Ellipsis, Layers, LoaderCircle, Play, Square } from 'lucide-react';
import { useState } from 'react';
import { t } from '../../../i18n.ts';
import { ContextMenu, type MenuItem } from '../../ui';
import { dockerComposeState, type DockerComposeState } from './dockerComposeState.ts';
import { dockerComposeRowCanOperate } from './dockerEngine.ts';
import { formatDockerTime, isManagedDockerCompose, type DockerComposeRow, type DockerContainerRow } from './dockerTypes.ts';

export { dockerComposeState };
export type { DockerComposeState };

export function dockerComposeStateLabel(state: DockerComposeState): string {
  switch (state) {
    case 'running':
      return t('正在运行');
    case 'partial':
      return t('部分运行');
    case 'paused':
      return t('暂停');
    case 'restarting':
      return t('重启');
    case 'transitioning':
      return t('正在执行...');
    case 'stopped':
      return t('已停止');
    case 'unknown':
      return t('加载失败');
    default:
      return t('未构建');
  }
}

function composeBadgeClass(state: DockerComposeState): string {
  switch (state) {
    case 'running':
      return 'docker-badge docker-badge-running';
    case 'partial':
      return 'docker-badge docker-badge-danger';
    case 'paused':
    case 'restarting':
    case 'transitioning':
    case 'stopped':
      return 'docker-badge docker-badge-warning';
    case 'unknown':
      return 'docker-badge docker-badge-danger';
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
  containersKnown?: boolean;
  containersLoading?: boolean;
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
  containersKnown = true,
  containersLoading = false,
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
  const state = dockerComposeState(containers, row.Status, containersKnown);
  const loadingContainers = containersLoading && !containersKnown;
  const active = state === 'running' || state === 'partial' || state === 'paused' || state === 'restarting' || state === 'transitioning';
  const managed = isManagedDockerCompose(row);
  const canOperate = dockerComposeRowCanOperate(row);
  const dotClass = state === 'running' ? 'running' : state === 'partial' ? 'danger' : state === 'stopped' || active ? 'paused' : 'idle';

  const menuItems: MenuItem[] = [
    { label: t('详情'), onSelect: onOpen, disabled: busy || !canOperate },
    { label: t('编辑 YAML'), onSelect: onEdit, disabled: busy || !canOperate },
    { label: t('强制拉取并启动'), onSelect: onForcePull, disabled: busy || !canOperate || state === 'unknown' },
    'separator',
    ...(active ? [{ label: t('停止'), danger: true, onSelect: onStop, disabled: busy || !canOperate }] : []),
    { label: t('删除'), danger: true, onSelect: onDelete, disabled: busy || !canOperate || state === 'unknown' },
  ];

  return (
    <>
      <div
        className="docker-container-card docker-compose-card"
        role="button"
        tabIndex={0}
        onClick={() => { if (!busy && canOperate) onOpen(); }}
        onKeyDown={(event) => {
          // 只处理卡片自身获得焦点时的按键，子按钮的 Enter/Space 不再冒泡触发详情。
          if (event.target !== event.currentTarget) return;
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault();
            if (!busy && canOperate) onOpen();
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
          <span className={loadingContainers || busy ? 'docker-badge docker-badge-running' : composeBadgeClass(state)}>
            {loadingContainers ? t('加载中...') : busy ? t('正在执行...') : dockerComposeStateLabel(state)}
          </span>
          {!managed ? <span className="docker-badge">{t('外部项目')}</span> : null}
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
          className={`docker-icon-btn${active ? ' docker-icon-btn-danger' : ' docker-icon-btn-success'}`}
          title={busy ? t('正在执行...') : active ? t('停止') : t('启动')}
          aria-label={busy ? t('正在执行...') : active ? t('停止') : t('启动')}
          disabled={busy || !canOperate || state === 'unknown'}
          onClick={active ? onStop : onStart}
        >
          {busy ? <LoaderCircle size={13} className="spin" /> : active ? <Square size={13} /> : <Play size={13} />}
        </button>
        <button
          type="button"
          className={`docker-icon-btn${menu ? ' active' : ''}`}
          title={t('更多操作')}
          aria-label={t('更多操作')}
          aria-haspopup="menu"
          aria-expanded={Boolean(menu)}
          disabled={busy}
          onClick={(event) => {
            const rect = event.currentTarget.getBoundingClientRect();
            setMenu({ x: rect.right - 8, y: rect.bottom + 4 });
          }}
        >
          <Ellipsis size={15} />
        </button>
      </div>
      </div>
      {menu ? <ContextMenu x={menu.x} y={menu.y} minWidth={180} onClose={() => setMenu(null)} items={menuItems} /> : null}
    </>
  );
}
