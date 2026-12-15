import { Plus, RefreshCw, Search, Trash2 } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { fetchDockerStats, runDockerOperation } from './dockerApi.ts';
import DockerContainerCard from './DockerContainerCard.tsx';
import DockerContainerCopyCommandModal from './DockerContainerCopyCommandModal.tsx';
import DockerContainerFormModal from './DockerContainerFormModal.tsx';
import DockerContainerInfoModal from './DockerContainerInfoModal.tsx';
import DockerContainerLogsModal from './DockerContainerLogsModal.tsx';
import DockerContainerTerminalModal from './DockerContainerTerminalModal.tsx';
import { useDockerList } from './useDockerList.ts';
import {
  dockerContainerName,
  dockerContainerProject,
  dockerPayloadMessage,
  dockerStatsForContainer,
  indexDockerStats,
  type DockerContainerRow,
  type DockerContainerStats,
  type DockerPayload,
} from './dockerTypes.ts';

const STATS_REFRESH_MS = 15000;

export default function DockerContainersTab({
  sessionId,
  onOpenContainerTerminal,
  addToast,
}: {
  sessionId: string;
  onOpenContainerTerminal?: (containerId: string, containerName: string, shell: string) => void;
  addToast: (message: string | Error, type?: string, duration?: number) => number;
}) {
  const { rows, loading, error, reload } = useDockerList<DockerContainerRow>(sessionId, 'containers', (items) => items as DockerContainerRow[]);
  const [query, setQuery] = useState('');
  const [busy, setBusy] = useState('');
  const [statsItems, setStatsItems] = useState<DockerContainerStats[]>([]);
  const [statsError, setStatsError] = useState('');
  const [renameId, setRenameId] = useState('');
  const [renameName, setRenameName] = useState('');
  const [infoId, setInfoId] = useState('');
  const [logsTarget, setLogsTarget] = useState<{ id: string; name: string } | null>(null);
  const [terminalTarget, setTerminalTarget] = useState<{ id: string; name: string } | null>(null);
  const [copyTarget, setCopyTarget] = useState<{ id: string; name: string } | null>(null);
  const [formOpen, setFormOpen] = useState(false);
  const [editId, setEditId] = useState('');

  const filteredRows = useMemo(() => {
    const keyword = query.trim().toLowerCase();
    if (!keyword) return rows;
    return rows.filter((row) => [row.Names, row.Image, row.Ports, row.State, row.Status, dockerContainerProject(row)]
      .some((value) => String(value || '').toLowerCase().includes(keyword)));
  }, [rows, query]);

  const statsIndex = useMemo(() => indexDockerStats(statsItems), [statsItems]);
  // docker stats 超时 20s 比轮询间隔长，必须防止慢请求叠加和旧响应覆盖。
  const statsRequestSeqRef = useRef(0);
  const statsInFlightSessionRef = useRef('');

  const loadStats = useCallback(async () => {
    if (!sessionId) {
      statsRequestSeqRef.current += 1;
      setStatsItems([]);
      return;
    }
    if (statsInFlightSessionRef.current === sessionId) return;
    statsInFlightSessionRef.current = sessionId;
    const seq = ++statsRequestSeqRef.current;
    const payload = await fetchDockerStats(sessionId);
    if (statsInFlightSessionRef.current === sessionId) {
      statsInFlightSessionRef.current = '';
    }
    if (seq !== statsRequestSeqRef.current) return;
    if (!payload.success) {
      setStatsError(dockerPayloadMessage(payload));
      setStatsItems([]);
      return;
    }
    setStatsError('');
    setStatsItems(Array.isArray(payload.items) ? payload.items as DockerContainerStats[] : []);
  }, [sessionId]);

  // 容器列表在页签打开时轮询一次资源占用（docker stats --no-stream，不常驻）。
  useEffect(() => {
    void loadStats();
    const timer = window.setInterval(() => {
      if (!document.hidden) void loadStats();
    }, STATS_REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [loadStats]);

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
    void loadStats();
    return true;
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

  let listContent;
  if (loading) {
    listContent = <div className="docker-state">{t('加载中...')}</div>;
  } else if (error) {
    listContent = (
      <div className="docker-state docker-state-error">
        <div className="docker-error-text">{error}</div>
        <Button size="sm" onClick={() => void reload()}>{t('刷新')}</Button>
      </div>
    );
  } else if (filteredRows.length === 0) {
    listContent = <div className="docker-state">{t('容器列表为空')}</div>;
  } else {
    listContent = (
      <div className="docker-container-list">
        {filteredRows.map((row) => {
          const id = String(row.ID || '');
          return (
            <DockerContainerCard
              key={id || dockerContainerName(row)}
              row={row}
              stats={dockerStatsForContainer(row, statsIndex)}
              busy={Boolean(busy)}
              onAction={run}
              onInfo={() => setInfoId(id)}
              onLogs={() => setLogsTarget({ id, name: dockerContainerName(row) })}
              onTerminal={() => setTerminalTarget({ id, name: dockerContainerName(row) })}
              onCopyCommand={() => setCopyTarget({ id, name: dockerContainerName(row) })}
              onRename={() => openRename(row)}
              onEdit={() => { setEditId(id); setFormOpen(true); }}
            />
          );
        })}
      </div>
    );
  }

  return (
    <div className="docker-tab">
      <div className="docker-toolbar">
        <div className="docker-search">
          <Search size={13} />
          <input className="docker-search-input" value={query} placeholder={t('搜索')} onChange={(event) => setQuery(event.target.value)} />
        </div>
        <Button size="sm" variant="ghost" onClick={() => { void reload(); void loadStats(); }} disabled={loading || Boolean(busy)}>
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
      {listContent}
      <div className="docker-container-footer">
        <span>{t('共 {count} 个容器', { count: filteredRows.length })}</span>
        {statsError ? <span className="docker-stats-error" title={statsError}>{t('资源占用读取失败')}</span> : null}
      </div>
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
      <DockerContainerTerminalModal
        open={Boolean(terminalTarget)}
        containerId={terminalTarget?.id || ''}
        containerName={terminalTarget?.name || ''}
        onOpen={(shell) => {
          if (terminalTarget) {
            onOpenContainerTerminal?.(terminalTarget.id, terminalTarget.name, shell);
          }
        }}
        onClose={() => setTerminalTarget(null)}
      />
      <DockerContainerCopyCommandModal
        open={Boolean(copyTarget)}
        containerId={copyTarget?.id || ''}
        containerName={copyTarget?.name || ''}
        onClose={() => setCopyTarget(null)}
        addToast={addToast}
      />
      <DockerContainerFormModal
        sessionId={sessionId}
        open={formOpen}
        editId={editId}
        onClose={() => setFormOpen(false)}
        onSaved={() => { void reload(); void loadStats(); }}
      />
    </div>
  );
}
