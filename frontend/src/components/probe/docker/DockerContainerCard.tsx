import {
  CirclePause,
  CirclePlay,
  Copy,
  Ellipsis,
  Info,
  Pencil,
  Play,
  RotateCcw,
  ScrollText,
  Square,
  Terminal,
  Trash2,
  XCircle,
} from 'lucide-react';
import { useState } from 'react';
import { t } from '../../../i18n.ts';
import { ContextMenu, type MenuItem } from '../../ui';
import DockerLogo from './DockerLogo.tsx';
import { dockerContainerExitInfo, dockerExecMenuLabel, type DockerEngineKind } from './dockerEngine.ts';
import {
  dockerContainerName,
  dockerContainerProject,
  dockerStatsNetIO,
  formatDockerBadge,
  statusBadgeClass,
  type DockerContainerRow,
  type DockerContainerStats,
} from './dockerTypes.ts';

export interface DockerContainerCardProps {
  row: DockerContainerRow;
  stats?: DockerContainerStats;
  engine?: DockerEngineKind;
  busy: boolean;
  onAction: (action: string, params: Record<string, unknown>, confirmMessage?: string) => Promise<boolean>;
  onInfo: () => void;
  onLogs: () => void;
  onTerminal: () => void;
  onCopyCommand: () => void;
  onRename: () => void;
  onEdit: () => void;
}

export default function DockerContainerCard({
  row,
  stats,
  engine = 'docker',
  busy,
  onAction,
  onInfo,
  onLogs,
  onTerminal,
  onCopyCommand,
  onRename,
  onEdit,
}: DockerContainerCardProps) {
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null);
  const id = String(row.ID || '');
  const name = dockerContainerName(row);
  const state = String(row.State || '').toLowerCase();
  const running = state === 'running';
  const paused = state === 'paused';
  const project = dockerContainerProject(row);
  const net = dockerStatsNetIO(stats?.NetIO);
  const exitInfo = dockerContainerExitInfo(row.Status);
  const supportsUpdate = engine !== 'podman';

  const primary = running
    ? { label: t('停止'), icon: <Square size={13} />, action: 'container.stop', danger: true }
    : paused
      ? { label: t('恢复'), icon: <CirclePlay size={13} />, action: 'container.unpause', danger: false }
      : { label: t('启动'), icon: <Play size={13} />, action: 'container.start', danger: false };

  const menuItems: MenuItem[] = [
    { label: t('详情'), icon: <Info size={14} />, onSelect: onInfo, disabled: busy },
    { label: dockerExecMenuLabel(t('复制 docker exec 命令'), engine), icon: <Copy size={14} />, onSelect: onCopyCommand, disabled: busy },
    { label: t('重命名'), icon: <Pencil size={14} />, onSelect: onRename, disabled: busy },
    ...(supportsUpdate ? [{ label: t('编辑'), icon: <Pencil size={14} />, onSelect: onEdit, disabled: busy }] : []),
    'separator',
    ...(running
      ? [
          { label: t('重启'), icon: <RotateCcw size={14} />, disabled: busy, onSelect: () => { void onAction('container.restart', { id }); } },
          { label: t('暂停'), icon: <CirclePause size={14} />, disabled: busy, onSelect: () => { void onAction('container.pause', { id }); } },
          { label: t('强制停止'), icon: <XCircle size={14} />, danger: true, disabled: busy, onSelect: () => { void onAction('container.kill', { id }, t('确定强制停止该容器吗？')); } },
        ]
      : []),
    ...(paused
      ? [{ label: t('恢复'), icon: <CirclePlay size={14} />, disabled: busy, onSelect: () => { void onAction('container.unpause', { id }); } }]
      : []),
    'separator',
    { label: t('删除'), icon: <Trash2 size={14} />, danger: true, disabled: busy, onSelect: () => { void onAction('container.remove', { id }, t('确定删除容器 {name} 吗？', { name })); } },
  ];

  return (
    <div className={`docker-container-card docker-container-card-${state || 'unknown'}`}>
      <div className="docker-container-avatar" aria-hidden="true">
        <DockerLogo size={22} />
        <span className={`docker-container-dot docker-container-dot-${running ? 'running' : paused ? 'paused' : state === 'exited' || state === 'dead' ? 'danger' : 'idle'}`} />
      </div>
      <div className="docker-container-body">
        <div className="docker-container-head">
          <strong className="docker-container-name" title={name}>{name}</strong>
          <span className={statusBadgeClass(row.State)}>{formatDockerBadge(row.State) || '-'}</span>
          <span className="docker-container-uptime">{row.Status || ''}</span>
        </div>
        <div className="docker-container-meta">
          {project ? <span className="docker-container-project">{t('项目')}: {project}</span> : null}
          <span className="docker-container-image" title={String(row.Image || '')}>{row.Image || '-'}</span>
          {running && stats ? (
            <>
              <span>{t('内存')}: {stats.MemUsage || '-'}</span>
              <span>CPU: {stats.CPUPerc || '-'}</span>
              <span className="docker-net-rx">↓ {net.rx || '-'}</span>
              <span className="docker-net-tx">↑ {net.tx || '-'}</span>
            </>
          ) : null}
          {!running && exitInfo ? (
            <span className={exitInfo.forcedKill ? undefined : 'docker-container-error'}>
              {exitInfo.forcedKill ? `${t('已停止')} (SIGKILL ${exitInfo.code})` : `${t('容器错误退出')}(${exitInfo.code})`}
              <button type="button" className="docker-link" onClick={onLogs}>{t('查看日志')}</button>
            </span>
          ) : null}
        </div>
      </div>
      <div className="docker-container-actions">
        <button
          type="button"
          className={`docker-icon-btn${primary.danger ? ' docker-icon-btn-danger' : ' docker-icon-btn-success'}`}
          title={primary.label}
          aria-label={primary.label}
          disabled={busy}
          onClick={() => { void onAction(primary.action, { id }); }}
        >
          {primary.icon}
        </button>
        <button type="button" className="docker-icon-btn" title={t('容器内终端')} aria-label={t('容器内终端')} disabled={busy || !running} onClick={onTerminal}>
          <Terminal size={14} />
        </button>
        <button type="button" className="docker-icon-btn" title={t('日志')} aria-label={t('日志')} disabled={busy} onClick={onLogs}>
          <ScrollText size={14} />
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
      {menu ? (
        <ContextMenu x={menu.x} y={menu.y} minWidth={190} onClose={() => setMenu(null)} items={menuItems} />
      ) : null}
    </div>
  );
}
