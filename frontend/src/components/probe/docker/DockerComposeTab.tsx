import { Plus, RefreshCw, Search } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import { listDockerResources, runDockerOperation } from './dockerApi.ts';
import DockerComposeCard from './DockerComposeCard.tsx';
import {
  beginDockerComposeAction,
  markDockerComposeChanged,
  useDockerComposeActionNames,
  useDockerComposeRevision,
} from './dockerComposeActions.ts';
import DockerComposeDetailModal from './DockerComposeDetailModal.tsx';
import DockerComposeFormModal from './DockerComposeFormModal.tsx';
import { dockerComposeDetailConfigConflict, dockerComposeDetailStatus } from './dockerComposeState.ts';
import { dockerComposeConfigFile, dockerComposeConfigFiles, type DockerEngineKind } from './dockerEngine.ts';
import { useDockerList } from './useDockerList.ts';
import {
  dockerComposeDir,
  dockerContainerProject,
  dockerPayloadMessage,
  isManagedDockerCompose,
  type DockerComposeRow,
  type DockerContainerRow,
  type DockerPayload,
} from './dockerTypes.ts';

export default function DockerComposeTab({ sessionId, sessionKey, engine = 'docker' }: { sessionId: string; sessionKey?: string; engine?: DockerEngineKind }) {
  const { rows, loading, error, reload } = useDockerList<DockerComposeRow>(sessionId, 'compose', (items) => items as DockerComposeRow[]);
  const [containers, setContainers] = useState<DockerContainerRow[]>([]);
  const [containersKnown, setContainersKnown] = useState(false);
  const [containersLoading, setContainersLoading] = useState(true);
  const [containersError, setContainersError] = useState('');
  const mountedRef = useRef(true);
  const [query, setQuery] = useState('');
  const busyNames = useDockerComposeActionNames(sessionId);
  const composeRevision = useDockerComposeRevision(sessionId);
  const [formOpen, setFormOpen] = useState(false);
  const [detail, setDetail] = useState<{ name: string; path: string; configFile: string; configFiles: string[]; managed: boolean; status: string; tab: 'containers' | 'yaml' } | null>(null);
  // 记住详情弹窗已观察到的配置冲突：后续列表刷新失败时 rows 可能被清空，不能因此
  // 悄然解除只读；只有成功拿到匹配且不再冲突的最新行才清除记忆。
  const [observedDetailConflict, setObservedDetailConflict] = useState<{ key: string; conflict: boolean }>({ key: '', conflict: false });
  const detailConflictKey = detail ? `${sessionId}\u0000${detail.name}\u0000${detail.path}` : '';
  const previousDetailConflict = observedDetailConflict.key === detailConflictKey ? observedDetailConflict.conflict : false;
  const detailConfigConflict = dockerComposeDetailConfigConflict(rows, detail, previousDetailConflict);
  useEffect(() => {
    setObservedDetailConflict((prev) => (
      prev.key === detailConflictKey && prev.conflict === detailConfigConflict
        ? prev
        : { key: detailConflictKey, conflict: detailConfigConflict }
    ));
  }, [detailConflictKey, detailConfigConflict]);
  const containersSeqRef = useRef(0);

  const loadContainers = useCallback(async () => {
    if (!sessionId) {
      setContainersLoading(false);
      return;
    }
    const seq = ++containersSeqRef.current;
    setContainersLoading(true);
    const payload = await listDockerResources(sessionId, 'containers');
    if (seq !== containersSeqRef.current) return;
    setContainersLoading(false);
    if (!payload.success) {
      // 保留上一轮容器列表，但标记状态未知，避免把运行中项目显示成未构建。
      setContainersKnown(false);
      setContainersError(dockerPayloadMessage(payload));
      return;
    }
    setContainers(Array.isArray(payload.items) ? payload.items as DockerContainerRow[] : []);
    setContainersKnown(true);
    setContainersError('');
  }, [sessionId]);

  useEffect(() => {
    void loadContainers();
  }, [loadContainers]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const seenComposeRevisionRef = useRef(composeRevision);
  useEffect(() => {
    if (seenComposeRevisionRef.current === composeRevision) return;
    seenComposeRevisionRef.current = composeRevision;
    // 操作由旧组件/已卸载组件发起时也能让当前挂载的列表重新拉取最新状态。
    void Promise.all([reload(), loadContainers()]);
  }, [composeRevision, reload, loadContainers]);

  const containersByProject = useMemo(() => {
    const map = new Map<string, DockerContainerRow[]>();
    containers.forEach((row) => {
      const project = dockerContainerProject(row);
      if (!project) return;
      const list = map.get(project);
      if (list) {
        list.push(row);
      } else {
        map.set(project, [row]);
      }
    });
    return map;
  }, [containers]);

  const filteredRows = useMemo(() => {
    const keyword = query.trim().toLowerCase();
    if (!keyword) return rows;
    return rows.filter((row) => [row.Name, row.Path, row.Status, row.ConfigFiles, (row.ConfigFileList || []).join(',')]
      .some((value) => String(value || '').toLowerCase().includes(keyword)));
  }, [rows, query]);

  const refreshAll = async () => {
    await Promise.all([reload(), loadContainers()]);
  };

  const run = async (action: string, params: Record<string, unknown>, confirmMessage?: string): Promise<boolean> => {
    const name = String(params.name || '');
    // 先占位再弹确认框，避免确认期间同一个项目再排队第二个操作。
    // 状态存在模块级，切走 Compose 页签后返回仍能看到转圈。
    const releaseBusy = beginDockerComposeAction(sessionId, name);
    if (!releaseBusy) return false;
    let payload: DockerPayload;
    try {
      if (confirmMessage && !(await confirmDockerAction(confirmMessage))) {
        releaseBusy();
        return false;
      }
      payload = await runDockerOperation(sessionId, action, params, engine);
    } catch (error) {
      releaseBusy();
      await alertDockerError(error instanceof Error ? error.message : String(error));
      return false;
    }
    if (!payload.success) {
      // up/down/remove 可能已部分改变容器状态后才失败，失败也必须刷新真实项目状态。
      if (mountedRef.current) {
        await refreshAll();
      }
      releaseBusy();
      const revisions = markDockerComposeChanged(sessionId, name);
      if (mountedRef.current) {
        seenComposeRevisionRef.current = revisions.listRevision;
      }
      await alertDockerError(dockerPayloadMessage(payload));
      return false;
    }
    // 仍挂载时先把当前实例刷新完再放开 busy；若已切走卸载，则由
    // markDockerComposeChanged 通知当前挂载的新实例重新拉取。
    if (mountedRef.current) {
      await refreshAll();
    }
    releaseBusy();
    const revisions = markDockerComposeChanged(sessionId, name);
    if (mountedRef.current) {
      // 本实例已自行刷新完成，同步 seen 避免 revision effect 再发一轮重复请求。
      seenComposeRevisionRef.current = revisions.listRevision;
    }
    return true;
  };

  let listContent;
  if (loading) {
    listContent = <div className="docker-state">{t('加载中...')}</div>;
  } else if (error) {
    listContent = (
      <div className="docker-state docker-state-error">
        <div className="docker-error-text">{error}</div>
        <Button size="sm" onClick={() => void refreshAll()}>{t('刷新')}</Button>
      </div>
    );
  } else if (filteredRows.length === 0) {
    listContent = <div className="docker-state">{t('项目列表为空')}</div>;
  } else {
    listContent = (
      <div className="docker-container-list">
        {filteredRows.map((row) => {
          const name = String(row.Name || '');
          const dir = dockerComposeDir(row);
          const configFiles = dockerComposeConfigFiles(row);
          const managed = isManagedDockerCompose(row);
          const openDetail = (tab: 'containers' | 'yaml') => setDetail({
            name,
            path: dir,
            configFile: dockerComposeConfigFile(row),
            configFiles,
            managed,
            status: String(row.Status || ''),
            tab,
          });
          return (
            <DockerComposeCard
              key={`${name}|${dir}`}
              row={row}
              containers={containersByProject.get(name) || []}
              containersKnown={containersKnown}
              containersLoading={containersLoading}
              busy={busyNames.has(name)}
              onOpen={() => openDetail('containers')}
              onEdit={() => openDetail('yaml')}
              onStart={() => { void run('compose.up', { name, dir, configFiles, forcePull: false }); }}
              onStop={() => { void run('compose.down', { name, dir, configFiles }, t('停止项目 {name}？', { name })); }}
              onForcePull={() => { void run('compose.up', { name, dir, configFiles, forcePull: true }, t('强制拉取镜像并启动项目 {name}？', { name })); }}
              onDelete={() => {
                const confirmMessage = managed
                  ? t('确定删除项目 {name} 吗？', { name })
                  : t('确定停止外部项目 {name} 吗？不会删除文件', { name });
                void run('compose.remove', { name, dir, configFiles }, confirmMessage).then((ok) => {
                  if (ok) setDetail((current) => (current?.name === name ? null : current));
                });
              }}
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
          <input id={`docker-compose-search-${sessionId}`} className="docker-search-input" value={query} placeholder={t('搜索')} onChange={(event) => setQuery(event.target.value)} />
        </div>
        <Button size="sm" variant="ghost" onClick={() => void refreshAll()} disabled={loading || busyNames.size > 0}>
          <RefreshCw size={13} /> {t('刷新')}
        </Button>
        <Button size="sm" variant="primary" onClick={() => setFormOpen(true)} disabled={busyNames.size > 0}>
          <Plus size={13} /> {t('新建项目')}
        </Button>
      </div>
      {listContent}
      <div className="docker-container-footer">
        <span>{t('共 {count} 个项目', { count: filteredRows.length })}</span>
        {containersError ? <span className="docker-stats-error" title={containersError}>{t('加载失败')}</span> : null}
      </div>
      <DockerComposeFormModal
        sessionId={sessionId}
        sessionKey={sessionKey}
        engine={engine}
        open={formOpen}
        existingNames={rows.map((row) => String(row.Name || ''))}
        onClose={() => setFormOpen(false)}
      />
      <DockerComposeDetailModal
        sessionId={sessionId}
        engine={engine}
        projectName={detail?.name || ''}
        path={detail?.path}
        configFile={detail?.configFile}
        configFiles={detail?.configFiles}
        managed={detail?.managed}
        status={dockerComposeDetailStatus(rows, detail)}
        configConflict={detailConfigConflict}
        open={Boolean(detail)}
        initialTab={detail?.tab || 'containers'}
        onClose={() => setDetail(null)}
      />
    </div>
  );
}
