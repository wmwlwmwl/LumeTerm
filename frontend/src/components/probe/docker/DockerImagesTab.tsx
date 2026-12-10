import { Download, RefreshCw, Trash2, Upload } from 'lucide-react';
import { useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { runDockerOperation } from './dockerApi.ts';
import { DockerTable } from './DockerTable.tsx';
import { useDockerList } from './useDockerList.ts';
import {
  dockerImageRef,
  dockerPayloadMessage,
  formatDockerTime,
  type DockerImageRow,
  type DockerPayload,
} from './dockerTypes.ts';

export default function DockerImagesTab({ sessionId }: { sessionId: string }) {
  const { rows, loading, error, reload } = useDockerList<DockerImageRow>(sessionId, 'images', (items) => items as DockerImageRow[]);
  const [busy, setBusy] = useState(false);
  const [pullOpen, setPullOpen] = useState(false);
  const [pullRef, setPullRef] = useState('');
  const [pulling, setPulling] = useState(false);
  const [exportOpen, setExportOpen] = useState(false);
  const [exportRef, setExportRef] = useState('');
  const [exportDir, setExportDir] = useState('');
  const [importOpen, setImportOpen] = useState(false);
  const [importPath, setImportPath] = useState('');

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

  const handlePull = async () => {
    if (!pullRef.trim()) {
      await alertDockerError(t('镜像名称不能为空'));
      return;
    }
    setPulling(true);
    const payload = await runDockerOperation(sessionId, 'image.pull', { ref: pullRef.trim() });
    setPulling(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    setPullOpen(false);
    setPullRef('');
    await reload();
  };

  const handleExport = async () => {
    if (!exportDir.trim()) {
      await alertDockerError(t('名称不能为空'));
      return;
    }
    setBusy(true);
    const payload = await runDockerOperation(sessionId, 'image.export', { ref: exportRef, dir: exportDir.trim() });
    setBusy(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    setExportOpen(false);
    await alertDockerError(t('导出成功，文件路径：{path}', { path: payload.path || '' }));
  };

  const handleImport = async () => {
    if (!importPath.trim()) {
      await alertDockerError(t('名称不能为空'));
      return;
    }
    const ok = await run('image.import', { path: importPath.trim() });
    if (ok) {
      setImportOpen(false);
      setImportPath('');
    }
  };

  return (
    <div className="docker-tab">
      <div className="docker-toolbar">
        <Button size="sm" variant="ghost" onClick={() => void reload()} disabled={loading || busy}>
          <RefreshCw size={13} /> {t('刷新')}
        </Button>
        <Button size="sm" variant="primary" onClick={() => setPullOpen(true)} disabled={busy}>
          <Download size={13} /> {t('拉取镜像')}
        </Button>
        <Button size="sm" variant="secondary" onClick={() => setImportOpen(true)} disabled={busy}>
          <Upload size={13} /> {t('导入镜像')}
        </Button>
        <Button
          size="sm"
          variant="danger"
          disabled={busy || rows.length === 0}
          onClick={() => void run('image.prune', {}, t('确定清理悬空镜像吗？'))}
        >
          <Trash2 size={13} /> {t('清理悬空镜像')}
        </Button>
      </div>
      <DockerTable
        columns={[
          { key: 'id', title: 'ID', render: (row) => String(row.ID || '').replace(/^sha256:/, '').slice(0, 12) || '-' },
          { key: 'ref', title: t('镜像'), render: (row) => dockerImageRef(row) },
          { key: 'size', title: t('大小'), render: (row) => row.Size || '-' },
          { key: 'created', title: t('创建时间'), render: (row) => formatDockerTime(row.CreatedAt) },
        ]}
        rows={rows}
        rowKey={(row, index) => `${row.ID || ''}-${index}`}
        loading={loading}
        error={error}
        emptyText={t('镜像列表为空')}
        onRetry={() => void reload()}
        actions={(row) => {
          const ref = dockerImageRef(row);
          return (
            <>
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => { setExportRef(ref); setExportDir(''); setExportOpen(true); }}>
                {t('导出镜像')}
              </Button>
              <Button size="sm" variant="danger" disabled={busy} onClick={() => void run('image.remove', { ref }, t('确定删除镜像 {name} 吗？', { name: ref }))}>
                {t('删除')}
              </Button>
            </>
          );
        }}
      />
      <Modal
        open={pullOpen}
        onClose={() => (pulling ? undefined : setPullOpen(false))}
        title={t('拉取镜像')}
        size="sm"
        footer={(
          <>
            <Button size="sm" onClick={() => setPullOpen(false)} disabled={pulling}>{t('取消')}</Button>
            <Button size="sm" variant="primary" onClick={() => void handlePull()} disabled={pulling}>
              {pulling ? t('正在执行...') : t('拉取镜像')}
            </Button>
          </>
        )}
      >
        <label className="docker-field">
          <span>{t('镜像名称')}</span>
          <input id="docker-image-pull-ref" className="docker-input" value={pullRef} placeholder="nginx:latest" onChange={(event) => setPullRef(event.target.value)} />
        </label>
        <p className="docker-hint">{t('执行时会使用服务器上已有的 docker 登录凭据')}</p>
      </Modal>
      <Modal
        open={exportOpen}
        onClose={() => setExportOpen(false)}
        title={t('导出镜像')}
        size="sm"
        footer={(
          <>
            <Button size="sm" onClick={() => setExportOpen(false)} disabled={busy}>{t('取消')}</Button>
            <Button size="sm" variant="primary" onClick={() => void handleExport()} disabled={busy}>{t('确认')}</Button>
          </>
        )}
      >
        <div className="docker-field">
          <span>{t('镜像')}</span>
          <div className="docker-readonly">{exportRef}</div>
        </div>
        <label className="docker-field">
          <span>{t('远端目录')}</span>
          <input id="docker-image-export-dir" className="docker-input" value={exportDir} placeholder="/root/lumeterm-docker-images" onChange={(event) => setExportDir(event.target.value)} />
        </label>
        <p className="docker-hint">{t('镜像会保存到远端服务器的指定目录，可用文件管理器下载')}</p>
      </Modal>
      <Modal
        open={importOpen}
        onClose={() => setImportOpen(false)}
        title={t('导入镜像')}
        size="sm"
        footer={(
          <>
            <Button size="sm" onClick={() => setImportOpen(false)} disabled={busy}>{t('取消')}</Button>
            <Button size="sm" variant="primary" onClick={() => void handleImport()} disabled={busy}>{t('确认')}</Button>
          </>
        )}
      >
        <label className="docker-field">
          <span>{t('远端 tar 路径')}</span>
          <input id="docker-image-import-path" className="docker-input" value={importPath} placeholder="/root/image.tar" onChange={(event) => setImportPath(event.target.value)} />
        </label>
        <p className="docker-hint">{t('请先用文件管理器把镜像压缩包上传到服务器')}</p>
      </Modal>
    </div>
  );
}
