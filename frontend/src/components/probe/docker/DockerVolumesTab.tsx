import { Database, Ellipsis, Plus, RefreshCw, Search, Trash2 } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { ContextMenu, Modal, Button, type MenuItem } from '../../ui';
import { writeClipboardText } from '../../../utils/terminalHelpers.ts';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { runDockerOperation } from './dockerApi.ts';
import type { DockerEngineKind } from './dockerEngine.ts';
import DockerKeyValueEditor from './DockerKeyValueEditor.tsx';
import { useDockerOperationPending, useDockerOperationRevision } from './dockerOperationState.ts';
import { useDockerList } from './useDockerList.ts';
import {
  dockerPayloadMessage,
  formatDockerTime,
  type DockerKeyValueRow,
  type DockerPayload,
  type DockerVolumeRow,
} from './dockerTypes.ts';

export default function DockerVolumesTab({ sessionId, engine = 'docker' }: { sessionId: string; engine?: DockerEngineKind }) {
  const { rows, loading, error, reload } = useDockerList<DockerVolumeRow>(sessionId, 'volumes', (items) => items as DockerVolumeRow[]);
  const mutationPending = useDockerOperationPending(sessionId);
  const operationRevision = useDockerOperationRevision(sessionId);
  const seenOperationRevisionRef = useRef(operationRevision);
  const [query, setQuery] = useState('');
  const [localBusy, setBusy] = useState(false);
  const busy = localBusy || mutationPending;
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState('');
  const [driver, setDriver] = useState('local');
  const [labels, setLabels] = useState<DockerKeyValueRow[]>([]);
  const [options, setOptions] = useState<DockerKeyValueRow[]>([]);
  const [menu, setMenu] = useState<{ x: number; y: number; row: DockerVolumeRow } | null>(null);

  useEffect(() => {
    if (seenOperationRevisionRef.current === operationRevision) return;
    seenOperationRevisionRef.current = operationRevision;
    void reload();
  }, [operationRevision, reload]);

  const filteredRows = useMemo(() => {
    const keyword = query.trim().toLowerCase();
    if (!keyword) return rows;
    return rows.filter((row) => [row.Name, row.Driver, row.Mountpoint, row.Scope]
      .some((value) => String(value || '').toLowerCase().includes(keyword)));
  }, [rows, query]);

  const run = async (action: string, params: Record<string, unknown>, confirmMessage?: string): Promise<boolean> => {
    if (mutationPending) return false;
    if (confirmMessage && !(await confirmDockerAction(confirmMessage))) {
      return false;
    }
    setBusy(true);
    const payload: DockerPayload = await runDockerOperation(sessionId, action, params, engine);
    setBusy(false);
    if (!payload.success) {
      // 清理脚本可能已删除一部分卷后失败，刷新以显示真实剩余列表。
      await reload();
      await alertDockerError(dockerPayloadMessage(payload));
      return false;
    }
    await reload();
    return true;
  };

  const resetForm = () => {
    setName('');
    setDriver('local');
    setLabels([]);
    setOptions([]);
  };

  const handleCreate = async () => {
    if (!name.trim()) {
      await alertDockerError(t('名称不能为空'));
      return;
    }
    const ok = await run('volume.create', { name: name.trim(), driver, labels, options });
    if (ok) {
      setCreateOpen(false);
      resetForm();
    }
  };

  const menuItems = (row: DockerVolumeRow): MenuItem[] => [
    {
      label: t('复制挂载点'),
      onSelect: () => { void writeClipboardText(String(row.Mountpoint || '')); },
      disabled: busy,
    },
    'separator',
    {
      label: t('删除'),
      danger: true,
      onSelect: () => { void run('volume.remove', { name: row.Name }, t('确定删除卷 {name} 吗？', { name: row.Name || '' })); },
      disabled: busy,
    },
  ];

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
    listContent = <div className="docker-state">{t('卷列表为空')}</div>;
  } else {
    listContent = (
      <div className="docker-container-list">
        {filteredRows.map((row) => {
          const volumeName = String(row.Name || '');
          return (
            <div className="docker-container-card" key={volumeName}>
              <div className="docker-container-avatar" aria-hidden="true">
                <Database size={18} />
              </div>
              <div className="docker-container-body">
                <div className="docker-container-head">
                  <strong className="docker-container-name" title={volumeName}>{volumeName}</strong>
                  <span className="docker-badge">{row.Driver || '-'}</span>
                  <span className="docker-container-uptime">{row.Scope || ''}</span>
                </div>
                <div className="docker-container-meta">
                  <span>{t('创建时间')}: {formatDockerTime(row.CreatedAt)}</span>
                  <span className="docker-container-image" title={String(row.Mountpoint || '')}>{row.Mountpoint || '-'}</span>
                </div>
              </div>
              <div className="docker-container-actions">
                <button
                  type="button"
                  className="docker-icon-btn docker-icon-btn-danger"
                  title={t('删除')}
                  aria-label={t('删除')}
                  disabled={busy}
                  onClick={() => void run('volume.remove', { name: volumeName }, t('确定删除卷 {name} 吗？', { name: volumeName }))}
                >
                  <Trash2 size={14} />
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
                    setMenu({ x: rect.right - 8, y: rect.bottom + 4, row });
                  }}
                >
                  <Ellipsis size={15} />
                </button>
              </div>
            </div>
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
          <input id={`docker-volumes-search-${sessionId}`} className="docker-search-input" value={query} placeholder={t('搜索')} onChange={(event) => setQuery(event.target.value)} />
        </div>
        <Button size="sm" variant="ghost" onClick={() => void reload()} disabled={loading || busy}>
          <RefreshCw size={13} /> {t('刷新')}
        </Button>
        <Button
          size="sm"
          variant="ghost"
          title={t('清理卷')}
          aria-label={t('清理卷')}
          disabled={busy || rows.length === 0}
          onClick={() => void run('volume.prune', {}, engine === 'podman'
            ? t('确定清理未使用的匿名卷吗？')
            : t('确定清理未使用的卷吗？'))}
        >
          <Trash2 size={13} />
        </Button>
        <Button size="sm" variant="primary" onClick={() => setCreateOpen(true)} disabled={busy}>
          <Plus size={13} /> {t('新建卷')}
        </Button>
      </div>
      {listContent}
      <div className="docker-container-footer">
        <span>{t('共 {count} 个卷', { count: filteredRows.length })}</span>
      </div>
      {menu ? (
        <ContextMenu x={menu.x} y={menu.y} minWidth={160} onClose={() => setMenu(null)} items={menuItems(menu.row)} />
      ) : null}
      <Modal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        title={t('创建卷')}
        size="md"
        footer={(
          <>
            <Button size="sm" onClick={() => setCreateOpen(false)}>{t('取消')}</Button>
            <Button size="sm" variant="primary" onClick={() => void handleCreate()} disabled={busy}>{t('创建')}</Button>
          </>
        )}
      >
        <label className="docker-field">
          <span>{t('卷名称')}</span>
          <input id="docker-volume-name" className="docker-input" value={name} onChange={(event) => setName(event.target.value)} />
        </label>
        <label className="docker-field">
          <span>{t('驱动')}</span>
          <input id="docker-volume-driver" className="docker-input" value={driver} onChange={(event) => setDriver(event.target.value)} />
        </label>
        <div className="docker-field">
          <span>{t('标签')}</span>
          <DockerKeyValueEditor items={labels} onChange={setLabels} />
        </div>
        <div className="docker-field">
          <span>{t('选项')}</span>
          <DockerKeyValueEditor items={options} onChange={setOptions} />
        </div>
      </Modal>
    </div>
  );
}
