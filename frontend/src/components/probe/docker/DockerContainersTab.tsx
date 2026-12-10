import { Pencil, Play, Plus, RefreshCw, RotateCcw, Search, Square, Terminal, Trash2 } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { writeClipboardText } from '../../../utils/terminalHelpers.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { runDockerOperation } from './dockerApi.ts';
import DockerContainerFormModal from './DockerContainerFormModal.tsx';
import DockerContainerInfoModal from './DockerContainerInfoModal.tsx';
import DockerContainerLogsModal from './DockerContainerLogsModal.tsx';
import { DockerTable } from './DockerTable.tsx';
import { useDockerList } from './useDockerList.ts';
import {
  dockerContainerName,
  dockerPayloadMessage,
  formatDockerTime,
  statusBadgeClass,
  type DockerContainerRow,
  type DockerPayload,
} from './dockerTypes.ts';

export default function DockerContainersTab({
  sessionId,
  onOpenContainerTerminal,
}: {
  sessionId: string;
  onOpenContainerTerminal?: (containerId: string, containerName: string) => void;
}) {
  const { rows, loading, error, reload } = useDockerList<DockerContainerRow>(sessionId, 'containers', (items) => items as DockerContainerRow[]);
  const [query, setQuery] = useState('');
  const [busy, setBusy] = useState('');
  const [copyState, setCopyState] = useState<{ id: string; state: 'ok' | 'fail' } | null>(null);
  const copyTimerRef = useRef(0);
  const [renameId, setRenameId] = useState('');
  const [renameName, setRenameName] = useState('');
  const [infoId, setInfoId] = useState('');
  const [logsTarget, setLogsTarget] = useState<{ id: string; name: string } | null>(null);
  const [formOpen, setFormOpen] = useState(false);
  const [editId, setEditId] = useState('');

  useEffect(() => () => {
    if (copyTimerRef.current) {
      window.clearTimeout(copyTimerRef.current);
    }
  }, []);

  const filteredRows = useMemo(() => {
    const keyword = query.trim().toLowerCase();
    if (!keyword) return rows;
    return rows.filter((row) => [row.Names, row.Image, row.Ports, row.State].some((value) => String(value || '').toLowerCase().includes(keyword)));
  }, [rows, query]);

  const run = async (action: string, params: Record<string, unknown>, confirmMessage?: string): Promise<boolean> => {
    if (confirmMessage && !(await confirmDockerAction(confirmMessage))) {
      return false;
    }
    setBusy(action + String(params.id || params.name || ''));
    const payload: DockerPayload = await runDockerOperation(sessionId, action, params);
    setBusy('');
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return false;
    }
    await reload();
    return true;
  };

  const handleCopyExec = async (row: DockerContainerRow) => {
    const id = String(row.ID || '');
    try {
      await writeClipboardText(`docker exec -it ${id} sh`);
      setCopyState({ id, state: 'ok' });
    } catch {
      setCopyState({ id, state: 'fail' });
    }
    if (copyTimerRef.current) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => setCopyState(null), 2000);
  };

  const openRename = (row: DockerContainerRow) => {
    setRenameId(String(row.ID || ''));
    setRenameName(dockerContainerName(row));
  };

  const handleRename = async () => {
    if (!renameName.trim()) {
      await alertDockerError(t('名称不能为空'));
      return;
    }
    const ok = await run('container.rename', { id: renameId, name: renameName.trim() });
    if (ok) setRenameId('');
  };

  const isBusy = (action: string, id: string) => busy === action + id;

  return (
    <div className="docker-tab">
      <div className="docker-toolbar">
        <div className="docker-search">
          <Search size={13} />
          <input className="docker-search-input" value={query} placeholder={t('搜索')} onChange={(event) => setQuery(event.target.value)} />
        </div>
        <Button size="sm" variant="ghost" onClick={() => void reload()} disabled={loading || Boolean(busy)}>
          <RefreshCw size={13} /> {t('刷新')}
        </Button>
        <Button size="sm" variant="primary" onClick={() => { setEditId(''); setFormOpen(true); }} disabled={Boolean(busy)}>
          <Plus size={13} /> {t('创建容器')}
        </Button>
        <Button
          size="sm"
          variant="danger"
          disabled={Boolean(busy) || rows.length === 0}
          onClick={() => void run('container.prune', {}, t('确定清理已停止的容器吗？'))}
        >
          <Trash2 size={13} /> {t('已停止容器清理')}
        </Button>
      </div>
      <DockerTable
        columns={[
          {
            key: 'name',
            title: t('容器名称'),
            render: (row) => (
              <div className="docker-name-cell">
                <strong>{dockerContainerName(row)}</strong>
                <span>{String(row.ID || '').slice(0, 12)}</span>
              </div>
            ),
          },
          {
            key: 'state',
            title: t('状态'),
            render: (row) => (
              <div className="docker-state-cell">
                <span className={statusBadgeClass(row.State)}>{row.State || '-'}</span>
                <span>{row.Status || ''}</span>
              </div>
            ),
          },
          { key: 'image', title: t('镜像'), render: (row) => row.Image || '-' },
          { key: 'ports', title: t('端口'), className: 'docker-cell-path', render: (row) => row.Ports || '-' },
          { key: 'created', title: t('创建时间'), render: (row) => formatDockerTime(row.CreatedAt) },
        ]}
        rows={filteredRows}
        rowKey={(row, index) => String(row.ID || index)}
        loading={loading}
        error={error}
        emptyText={t('容器列表为空')}
        onRetry={() => void reload()}
        actions={(row) => {
          const id = String(row.ID || '');
          const state = String(row.State || '').toLowerCase();
          return (
            <>
              <Button size="sm" variant="ghost" disabled={Boolean(busy)} onClick={() => setInfoId(id)}>{t('详情')}</Button>
              <Button size="sm" variant="ghost" disabled={Boolean(busy)} onClick={() => setLogsTarget({ id, name: dockerContainerName(row) })}>{t('日志')}</Button>
              <Button size="sm" variant="secondary" disabled={Boolean(busy) || !onOpenContainerTerminal} onClick={() => onOpenContainerTerminal?.(id, dockerContainerName(row))}>
                <Terminal size={12} /> {t('容器内终端')}
              </Button>
              <Button size="sm" variant="ghost" disabled={Boolean(busy)} onClick={() => void handleCopyExec(row)}>
                {copyState?.id === id ? (copyState.state === 'ok' ? t('已复制') : t('复制失败')) : t('复制 docker exec 命令')}
              </Button>
              <Button size="sm" variant="ghost" disabled={Boolean(busy)} onClick={() => openRename(row)}><Pencil size={12} /> {t('重命名')}</Button>
              {state === 'running' ? (
                <>
                  <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={() => void run('container.stop', { id })}><Square size={12} /> {t('停止')}</Button>
                  <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={() => void run('container.restart', { id })}><RotateCcw size={12} /> {t('重启')}</Button>
                  <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={() => void run('container.pause', { id })}>{t('暂停')}</Button>
                </>
              ) : state === 'paused' ? (
                <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={() => void run('container.unpause', { id })}>{t('恢复')}</Button>
              ) : (
                <Button size="sm" variant="success" disabled={Boolean(busy)} onClick={() => void run('container.start', { id })}><Play size={12} /> {t('启动')}</Button>
              )}
              <Button size="sm" variant="danger" disabled={Boolean(busy)} onClick={() => void run('container.kill', { id }, t('确定强制停止该容器吗？'))}>{t('强制停止')}</Button>
              <Button size="sm" variant="secondary" disabled={Boolean(busy)} onClick={() => { setEditId(id); setFormOpen(true); }}>{t('编辑')}</Button>
              <Button size="sm" variant="danger" disabled={Boolean(busy)} onClick={() => void run('container.remove', { id }, t('确定删除容器 {name} 吗？', { name: dockerContainerName(row) }))}>{t('删除')}</Button>
            </>
          );
        }}
      />
      <Modal
        open={Boolean(renameId)}
        onClose={() => setRenameId('')}
        title={t('重命名')}
        size="sm"
        footer={(
          <>
            <Button size="sm" onClick={() => setRenameId('')}>{t('取消')}</Button>
            <Button size="sm" variant="primary" onClick={() => void handleRename()} disabled={isBusy('container.rename', renameId)}>{t('确认')}</Button>
          </>
        )}
      >
        <label className="docker-field">
          <span>{t('容器名称')}</span>
          <input id="docker-container-rename" className="docker-input" value={renameName} onChange={(event) => setRenameName(event.target.value)} />
        </label>
      </Modal>
      <DockerContainerInfoModal sessionId={sessionId} containerId={infoId} open={Boolean(infoId)} onClose={() => setInfoId('')} />
      <DockerContainerLogsModal
        sessionId={sessionId}
        containerId={logsTarget?.id || ''}
        containerName={logsTarget?.name || ''}
        open={Boolean(logsTarget)}
        onClose={() => setLogsTarget(null)}
      />
      <DockerContainerFormModal
        sessionId={sessionId}
        open={formOpen}
        editId={editId}
        onClose={() => setFormOpen(false)}
        onSaved={() => void reload()}
      />
    </div>
  );
}
