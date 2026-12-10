import { Plus, RefreshCw, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { runDockerOperation } from './dockerApi.ts';
import { DockerTable } from './DockerTable.tsx';
import DockerKeyValueEditor from './DockerKeyValueEditor.tsx';
import { useDockerList } from './useDockerList.ts';
import {
  dockerPayloadMessage,
  formatDockerTime,
  type DockerKeyValueRow,
  type DockerPayload,
  type DockerVolumeRow,
} from './dockerTypes.ts';

export default function DockerVolumesTab({ sessionId }: { sessionId: string }) {
  const { rows, loading, error, reload } = useDockerList<DockerVolumeRow>(sessionId, 'volumes', (items) => items as DockerVolumeRow[]);
  const [busy, setBusy] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState('');
  const [driver, setDriver] = useState('local');
  const [labels, setLabels] = useState<DockerKeyValueRow[]>([]);
  const [options, setOptions] = useState<DockerKeyValueRow[]>([]);

  const run = async (action: string, params: Record<string, unknown>, confirmMessage?: string): Promise<boolean> => {
    if (confirmMessage && !(await confirmDockerAction(confirmMessage))) {
      return false;
    }
    setBusy(true);
    const payload: DockerPayload = await runDockerOperation(sessionId, action, params);
    setBusy(false);
    if (!payload.success) {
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

  return (
    <div className="docker-tab">
      <div className="docker-toolbar">
        <Button size="sm" variant="ghost" onClick={() => void reload()} disabled={loading || busy}>
          <RefreshCw size={13} /> {t('刷新')}
        </Button>
        <Button size="sm" variant="primary" onClick={() => setCreateOpen(true)} disabled={busy}>
          <Plus size={13} /> {t('创建卷')}
        </Button>
        <Button
          size="sm"
          variant="danger"
          disabled={busy || rows.length === 0}
          onClick={() => void run('volume.prune', {}, t('确定清理未使用的卷吗？'))}
        >
          <Trash2 size={13} /> {t('清理卷')}
        </Button>
      </div>
      <DockerTable
        columns={[
          { key: 'name', title: t('名称'), render: (row) => row.Name || '-' },
          { key: 'driver', title: t('驱动'), render: (row) => row.Driver || '-' },
          { key: 'scope', title: t('作用域'), render: (row) => row.Scope || '-' },
          { key: 'mountpoint', title: t('挂载点'), className: 'docker-cell-path', render: (row) => row.Mountpoint || '-' },
          { key: 'created', title: t('创建时间'), render: (row) => formatDockerTime(row.CreatedAt) },
        ]}
        rows={rows}
        rowKey={(row) => String(row.Name || '')}
        loading={loading}
        error={error}
        emptyText={t('卷列表为空')}
        onRetry={() => void reload()}
        actions={(row) => (
          <Button
            size="sm"
            variant="danger"
            disabled={busy}
            onClick={() => void run('volume.remove', { name: row.Name }, t('确定删除卷 {name} 吗？', { name: row.Name || '' }))}
          >
            {t('删除')}
          </Button>
        )}
      />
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
