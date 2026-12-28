import { CloudDownload, Download, Ellipsis, Image as ImageIcon, LoaderCircle, Play, RefreshCw, Search, Trash2, Upload } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, ContextMenu, Modal, type MenuItem } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { runDockerOperation } from './dockerApi.ts';
import DockerContainerFormModal from './DockerContainerFormModal.tsx';
import { dockerImageIsDangling, type DockerEngineKind } from './dockerEngine.ts';
import { useDockerOperationPending, useDockerOperationRevision } from './dockerOperationState.ts';
import { useDockerList } from './useDockerList.ts';
import {
  dockerImageRef,
  dockerPayloadMessage,
  formatDockerTime,
  type DockerImageRow,
  type DockerPayload,
} from './dockerTypes.ts';

export default function DockerImagesTab({ sessionId, engine = 'docker' }: { sessionId: string; engine?: DockerEngineKind }) {
  const { rows, loading, error, reload } = useDockerList<DockerImageRow>(sessionId, 'images', (items) => items as DockerImageRow[]);
  const mutationPending = useDockerOperationPending(sessionId);
  const operationRevision = useDockerOperationRevision(sessionId);
  const seenOperationRevisionRef = useRef(operationRevision);
  const [query, setQuery] = useState('');
  const [localBusy, setBusy] = useState(false);
  const busy = localBusy || mutationPending;
  const [checking, setChecking] = useState(false);
  const [updates, setUpdates] = useState<Record<string, 'latest' | 'update' | 'unknown'>>({});
  const [updateSummary, setUpdateSummary] = useState('');
  const [pullOpen, setPullOpen] = useState(false);
  const [pullRef, setPullRef] = useState('');
  const [pulling, setPulling] = useState(false);
  const [exportOpen, setExportOpen] = useState(false);
  const [exportRef, setExportRef] = useState('');
  const [exportDir, setExportDir] = useState('');
  const [importOpen, setImportOpen] = useState(false);
  const [importPath, setImportPath] = useState('');
  const [pruneOpen, setPruneOpen] = useState(false);
  const [runImage, setRunImage] = useState('');
  const [menu, setMenu] = useState<{ x: number; y: number; row: DockerImageRow } | null>(null);

  const filteredRows = useMemo(() => {
    const keyword = query.trim().toLowerCase();
    if (!keyword) return rows;
    return rows.filter((row) => [dockerImageRef(row), row.ID, row.Tag, row.Size]
      .some((value) => String(value || '').toLowerCase().includes(keyword)));
  }, [rows, query]);

  const currentRefs = useMemo(() => new Set(rows.map((row) => dockerImageRef(row))), [rows]);
  const checkableRefs = useMemo(
    () => rows
      .filter((row) => row.Repository && row.Repository !== '<none>' && row.Tag && row.Tag !== '<none>')
      .map((row) => dockerImageRef(row)),
    [rows],
  );
  const danglingCount = useMemo(
    () => rows.filter((row) => dockerImageIsDangling(row)).length,
    [rows],
  );
  const checkableRefsRef = useRef(checkableRefs);
  checkableRefsRef.current = checkableRefs;
  const outdatedCount = Object.entries(updates).filter(([ref, status]) => status === 'update' && currentRefs.has(ref)).length;
  const clearUpdateMarkers = () => {
    setUpdates({});
    setUpdateSummary('');
  };

  useEffect(() => {
    if (seenOperationRevisionRef.current === operationRevision) return;
    seenOperationRevisionRef.current = operationRevision;
    setUpdates({});
    setUpdateSummary('');
    void reload();
  }, [operationRevision, reload]);

  const run = async (action: string, params: Record<string, unknown>, confirmMessage?: string): Promise<boolean> => {
    if (mutationPending) return false;
    if (confirmMessage && !(await confirmDockerAction(confirmMessage))) {
      return false;
    }
    setBusy(true);
    const payload: DockerPayload = await runDockerOperation(sessionId, action, params, engine);
    setBusy(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return false;
    }
    clearUpdateMarkers();
    await reload();
    return true;
  };

  const checkUpdates = async () => {
    if (rows.length === 0) {
      await alertDockerError(t('镜像列表为空'));
      return;
    }
    if (checkableRefs.length === 0) {
      await alertDockerError(t('没有可检查的镜像'));
      return;
    }
    setBusy(true);
    setChecking(true);
    setUpdateSummary('');
    const payload: DockerPayload = await runDockerOperation(sessionId, 'image.updates', {});
    setChecking(false);
    setBusy(false);
    const next: Record<string, 'latest' | 'update' | 'unknown'> = {};
    (payload.items || []).forEach((item) => {
      const row = item as { ref?: string; status?: string };
      if (row.ref && (row.status === 'latest' || row.status === 'update' || row.status === 'unknown')) {
        next[row.ref] = row.status;
      }
    });
    // 中途断开时也展示已完成的部分结果。
    if (Object.keys(next).length > 0) setUpdates(next);
    if (!payload.success) {
      // 本轮没有拿到任何结果时清空上一轮标记，避免旧状态被当成本次检查结果。
      if (Object.keys(next).length === 0) setUpdates({});
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    // 成功时即使结果为空也要清掉上一轮标记，避免残留计数。
    setUpdates(next);
    const values = Array.from(new Set(checkableRefsRef.current))
      .map((ref) => (Object.prototype.hasOwnProperty.call(next, ref) ? next[ref] : 'unknown'));
    const outdated = values.filter((status) => status === 'update').length;
    const unknown = values.filter((status) => status === 'unknown').length;
    setUpdateSummary(
      outdated === 0 && unknown === 0
        ? t('检查完成：全部已是最新')
        : t('检查完成：{update} 个有新版本，{unknown} 个无法确认', { update: outdated, unknown }),
    );
  };

  const handlePull = async () => {
    if (mutationPending) return;
    if (!pullRef.trim()) {
      await alertDockerError(t('镜像名称不能为空'));
      return;
    }
    setPulling(true);
    const payload = await runDockerOperation(sessionId, 'image.pull', { ref: pullRef.trim() }, engine);
    setPulling(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    setPullOpen(false);
    setPullRef('');
    clearUpdateMarkers();
    await reload();
  };

  const handleExport = async () => {
    if (!exportDir.trim()) {
      await alertDockerError(t('名称不能为空'));
      return;
    }
    setBusy(true);
    const payload = await runDockerOperation(sessionId, 'image.export', { ref: exportRef, dir: exportDir.trim() }, engine);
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

  const handlePrune = async (all: boolean) => {
    if (all) {
      const confirmed = await confirmDockerAction(t('清理未使用镜像会删除所有没有被容器使用的镜像（包括带标签的镜像），可能包含你打算稍后使用的镜像，确定继续吗？'));
      if (!confirmed) return;
    }
    setBusy(true);
    const payload = await runDockerOperation(sessionId, 'image.prune', { all }, engine);
    setBusy(false);
    if (!payload.success) {
      // Podman 逐个删除时可能已删掉一部分，失败后也必须刷新真实列表和计数。
      clearUpdateMarkers();
      await reload();
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    setPruneOpen(false);
    clearUpdateMarkers();
    await reload();
    const removed = Number(payload.count || 0);
    const summary = removed > 0
      ? t('已清理 {count} 个镜像', { count: removed })
      : t('没有可清理的镜像（可能仍被容器使用）');
    const warning = String(payload.message || '').trim();
    await alertDockerError(warning ? `${summary}\n${warning}` : summary);
  };

  const menuItems = (row: DockerImageRow): MenuItem[] => {
    const ref = dockerImageRef(row);
    return [
      { label: t('运行容器'), onSelect: () => setRunImage(ref), disabled: busy },
      { label: t('导出镜像'), onSelect: () => { setExportRef(ref); setExportDir(''); setExportOpen(true); }, disabled: busy },
      'separator',
      { label: t('删除镜像'), danger: true, onSelect: () => { void run('image.remove', { ref }, t('确定删除镜像 {name} 吗？', { name: ref })); }, disabled: busy },
    ];
  };

  let listContent;
  if (loading) {
    listContent = <div className="docker-state">{t('加载中...')}</div>;
  } else if (error) {
    listContent = (
      <div className="docker-state docker-state-error">
        <div className="docker-error-text">{error}</div>
        <Button size="sm" onClick={() => { clearUpdateMarkers(); void reload(); }}>{t('刷新')}</Button>
      </div>
    );
  } else if (filteredRows.length === 0) {
    listContent = <div className="docker-state">{t('镜像列表为空')}</div>;
  } else {
    listContent = (
      <div className="docker-container-list">
        {filteredRows.map((row, index) => {
          const ref = dockerImageRef(row);
          const shortId = String(row.ID || '').replace(/^sha256:/, '').slice(0, 12);
          return (
            <div className="docker-container-card" key={`${row.ID || ''}-${index}`}>
              <div className="docker-container-avatar" aria-hidden="true">
                <ImageIcon size={18} />
              </div>
              <div className="docker-container-body">
                <div className="docker-container-head">
                  <strong className="docker-container-name" title={ref}>{ref}</strong>
                  {updates[ref] === 'update' ? (
                    <span className="docker-update-hint"><span className="docker-update-dot" />{t('有新版本')}</span>
                  ) : null}
                  {updates[ref] === 'latest' ? <span className="docker-badge docker-badge-running">{t('已是最新')}</span> : null}
                </div>
                <div className="docker-container-meta">
                  <span>{t('创建时间')}: {formatDockerTime(row.CreatedAt)}</span>
                  <span>{t('标签')}: {row.Tag || '-'}</span>
                  <span>{t('大小')}: {row.Size || '-'}</span>
                  <span title={String(row.ID || '')}>{shortId}</span>
                </div>
              </div>
              <div className="docker-container-actions">
                <button
                  type="button"
                  className="docker-icon-btn"
                  title={t('导出镜像')}
                  aria-label={t('导出镜像')}
                  disabled={busy}
                  onClick={() => { setExportRef(ref); setExportDir(''); setExportOpen(true); }}
                >
                  <Upload size={14} />
                </button>
                <button
                  type="button"
                  className="docker-icon-btn docker-icon-btn-success"
                  title={t('运行容器')}
                  aria-label={t('运行容器')}
                  disabled={busy}
                  onClick={() => setRunImage(ref)}
                >
                  <Play size={14} />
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
          <input id={`docker-images-search-${sessionId}`} className="docker-search-input" value={query} placeholder={t('搜索')} onChange={(event) => setQuery(event.target.value)} />
        </div>
        <Button size="sm" variant="ghost" onClick={() => { clearUpdateMarkers(); void reload(); }} disabled={loading || busy}>
          <RefreshCw size={13} /> {t('刷新')}
        </Button>
        <Button size="sm" variant="ghost" title={t('导入镜像')} aria-label={t('导入镜像')} onClick={() => setImportOpen(true)} disabled={busy}>
          <Upload size={13} />
        </Button>
        <Button
          size="sm"
          variant="ghost"
          title={t('清理镜像')}
          aria-label={t('清理镜像')}
          disabled={busy || rows.length === 0}
          onClick={() => setPruneOpen(true)}
        >
          <Trash2 size={13} /> {t('清理镜像')}
        </Button>
        <Button
          size="sm"
          variant="ghost"
          title={t('检查更新')}
          aria-label={t('检查更新')}
          disabled={busy || checking || loading || rows.length === 0}
          onClick={() => void checkUpdates()}
        >
          {checking ? <LoaderCircle size={13} className="spin" /> : <CloudDownload size={13} />}
          {checking ? t('检查中...') : t('检查更新')}
        </Button>
        <Button size="sm" variant="primary" onClick={() => setPullOpen(true)} disabled={busy}>
          <Download size={13} /> {t('添加镜像')}
        </Button>
      </div>
      {listContent}
      <div className="docker-container-footer">
        <span>{t('共 {count} 个镜像', { count: filteredRows.length })}</span>
        <span className="docker-update-summary">
          {updateSummary ? <span>{updateSummary}</span> : null}
          {outdatedCount > 0 ? (
            <span className="docker-update-hint">
              <span className="docker-update-dot" />
              {t('{count} 个镜像有新版本', { count: outdatedCount })}
            </span>
          ) : null}
        </span>
      </div>
      {menu ? (
        <ContextMenu
          x={menu.x}
          y={menu.y}
          minWidth={170}
          onClose={() => setMenu(null)}
          items={menuItems(menu.row)}
        />
      ) : null}
      <Modal
        open={pullOpen}
        onClose={() => (pulling || mutationPending ? undefined : setPullOpen(false))}
        title={t('拉取镜像')}
        size="sm"
        footer={(
          <>
            <Button size="sm" onClick={() => setPullOpen(false)} disabled={pulling || mutationPending}>{t('取消')}</Button>
            <Button size="sm" variant="primary" onClick={() => void handlePull()} disabled={pulling || mutationPending}>
              {pulling || mutationPending ? t('正在执行...') : t('拉取镜像')}
            </Button>
          </>
        )}
      >
        <label className="docker-field">
          <span>{t('镜像名称')}</span>
          <input id="docker-image-pull-ref" className="docker-input" value={pullRef} placeholder="nginx:latest" onChange={(event) => setPullRef(event.target.value)} />
        </label>
        <p className="docker-hint">
          {engine === 'podman'
            ? t('执行时会使用服务器上已有的 docker 登录凭据').replace(/docker/gi, 'Podman')
            : t('执行时会使用服务器上已有的 docker 登录凭据')}
        </p>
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
      <Modal
        open={pruneOpen}
        onClose={() => (busy ? undefined : setPruneOpen(false))}
        title={t('清理镜像')}
        size="sm"
        footer={(
          <div className="flex w-full flex-wrap justify-end gap-2">
            <Button size="sm" onClick={() => setPruneOpen(false)} disabled={busy}>{t('取消')}</Button>
            <Button size="sm" variant="danger" onClick={() => void handlePrune(true)} disabled={busy}>
              {t('清理未使用镜像')}
            </Button>
            <Button size="sm" variant="primary" onClick={() => void handlePrune(false)} disabled={busy || danglingCount === 0}>
              {t('清理悬空镜像')}{danglingCount > 0 ? ` (${danglingCount})` : ''}
            </Button>
          </div>
        )}
      >
        <p className="docker-hint">
          {t('悬空镜像指没有标签（Tag 为 <none>）的镜像，通常是重新构建或拉取同名标签后留下的旧版本。带标签的镜像（例如 alpine:3.20）即使没有被容器使用，也不属于悬空镜像；如需删除，请使用该镜像的“删除镜像”菜单。')}
        </p>
        <p className="docker-hint">{t('当前有 {count} 个悬空镜像', { count: danglingCount })}</p>
      </Modal>
      <DockerContainerFormModal
        sessionId={sessionId}
        engine={engine}
        open={Boolean(runImage)}
        editId=""
        initialImage={runImage}
        onClose={() => setRunImage('')}
        onSaved={() => { void reload(); }}
      />
    </div>
  );
}
