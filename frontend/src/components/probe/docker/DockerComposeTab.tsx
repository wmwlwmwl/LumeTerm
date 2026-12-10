import { Pencil, Play, Plus, RefreshCw, Square, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { readDockerCompose, runDockerOperation } from './dockerApi.ts';
import { DockerTable } from './DockerTable.tsx';
import DockerKeyValueEditor from './DockerKeyValueEditor.tsx';
import { useDockerList } from './useDockerList.ts';
import {
  dockerPayloadMessage,
  formatDockerTime,
  statusBadgeClass,
  type DockerComposeRow,
  type DockerKeyValueRow,
  type DockerPayload,
} from './dockerTypes.ts';

const DEFAULT_COMPOSE = 'services:\n  app:\n    image: nginx:latest\n    restart: unless-stopped\n    ports:\n      - "8080:80"\n';

export default function DockerComposeTab({ sessionId }: { sessionId: string }) {
  const { rows, loading, error, reload } = useDockerList<DockerComposeRow>(sessionId, 'compose', (items) => items as DockerComposeRow[]);
  const [busy, setBusy] = useState(false);
  const [editorOpen, setEditorOpen] = useState(false);
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState('');
  const [content, setContent] = useState(DEFAULT_COMPOSE);
  const [envs, setEnvs] = useState<DockerKeyValueRow[]>([]);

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

  const openCreate = () => {
    setEditing(false);
    setName('');
    setContent(DEFAULT_COMPOSE);
    setEnvs([]);
    setEditorOpen(true);
  };

  const openEdit = async (row: DockerComposeRow) => {
    const projectName = String(row.Name || '');
    const payload = await readDockerCompose(sessionId, projectName);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    setEditing(true);
    setName(projectName);
    setContent(String(payload.content || ''));
    setEnvs(String(payload.env || '').split('\n').filter((line) => line.includes('=')).map((line) => {
      const index = line.indexOf('=');
      return { Key: line.slice(0, index), Value: line.slice(index + 1) };
    }));
    setEditorOpen(true);
  };

  const handleSave = async () => {
    if (!editing && !name.trim()) {
      await alertDockerError(t('名称不能为空'));
      return;
    }
    if (!content.trim()) {
      await alertDockerError(t('名称不能为空'));
      return;
    }
    const ok = await run('compose.save', { name: name.trim(), content, envs });
    if (ok) {
      setEditorOpen(false);
    }
  };

  const handleUp = async (row: DockerComposeRow) => {
    const projectName = String(row.Name || '');
    const dialog = window.lumeDialog;
    if (!dialog) {
      if (!window.confirm(t('启动编排 {name}？', { name: projectName }))) return;
      await run('compose.up', { name: projectName, forcePull: false });
      return;
    }
    const result = await dialog.confirm(t('启动编排 {name}？', { name: projectName }), t('操作确认'), t('强制拉取镜像'));
    const confirmed = typeof result === 'boolean' ? result : Boolean(result && result.confirmed);
    if (!confirmed) return;
    const forcePull = typeof result === 'object' && result ? Boolean(result.checked) : false;
    await run('compose.up', { name: projectName, forcePull });
  };

  return (
    <div className="docker-tab">
      <div className="docker-toolbar">
        <Button size="sm" variant="ghost" onClick={() => void reload()} disabled={loading || busy}>
          <RefreshCw size={13} /> {t('刷新')}
        </Button>
        <Button size="sm" variant="primary" onClick={openCreate} disabled={busy}>
          <Plus size={13} /> {t('创建编排')}
        </Button>
      </div>
      <DockerTable
        columns={[
          { key: 'name', title: t('名称'), render: (row) => row.Name || '-' },
          { key: 'path', title: t('目录'), className: 'docker-cell-path', render: (row) => row.Path || '-' },
          { key: 'status', title: t('状态'), render: (row) => <span className={statusBadgeClass(row.Status)}>{row.Status || '-'}</span> },
          { key: 'config', title: t('配置文件'), className: 'docker-cell-path', render: (row) => row.ConfigFiles || '-' },
          { key: 'created', title: t('创建时间'), render: (row) => formatDockerTime(row.CreatedAt) },
        ]}
        rows={rows}
        rowKey={(row) => String(row.Name || '')}
        loading={loading}
        error={error}
        emptyText={t('编排列表为空')}
        onRetry={() => void reload()}
        actions={(row) => {
          const projectName = String(row.Name || '');
          return (
            <>
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => void openEdit(row)}><Pencil size={12} /> {t('编辑')}</Button>
              <Button size="sm" variant="success" disabled={busy} onClick={() => void handleUp(row)}><Play size={12} /> {t('启动')}</Button>
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => void run('compose.down', { name: projectName }, t('停止编排 {name}？', { name: projectName }))}><Square size={12} /> {t('停止')}</Button>
              <Button size="sm" variant="danger" disabled={busy} onClick={() => void run('compose.remove', { name: projectName }, t('确定删除编排 {name} 吗？', { name: projectName }))}><Trash2 size={12} /> {t('删除')}</Button>
            </>
          );
        }}
      />
      <Modal
        open={editorOpen}
        onClose={() => setEditorOpen(false)}
        title={editing ? t('编辑编排') : t('创建编排')}
        size="lg"
        footer={(
          <>
            <Button size="sm" onClick={() => setEditorOpen(false)} disabled={busy}>{t('取消')}</Button>
            <Button size="sm" variant="primary" onClick={() => void handleSave()} disabled={busy}>{t('保存')}</Button>
          </>
        )}
      >
        <label className="docker-field">
          <span>{t('编排名称')}</span>
          <input id="docker-compose-name" className="docker-input" value={name} disabled={editing} onChange={(event) => setName(event.target.value)} />
        </label>
        <label className="docker-field">
          <span>{t('compose 文件')}</span>
          <textarea id="docker-compose-content" className="docker-input docker-textarea" value={content} onChange={(event) => setContent(event.target.value)} />
        </label>
        <div className="docker-field">
          <span>{t('环境变量')}</span>
          <DockerKeyValueEditor items={envs} onChange={setEnvs} />
        </div>
      </Modal>
    </div>
  );
}
