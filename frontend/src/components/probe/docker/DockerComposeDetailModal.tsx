import { Layers, LoaderCircle, Play, RefreshCw, Save, Square } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError, confirmDockerAction } from './dockerDialog.ts';
import {
  beginDockerComposeAction,
  markDockerComposeChanged,
  useDockerComposeActionNames,
  useDockerComposeProjectRevision,
} from './dockerComposeActions.ts';
import { fetchDockerStats, listDockerResources, readDockerCompose, runDockerOperation } from './dockerApi.ts';
import { dockerComposeState, dockerComposeStateLabel, shortDockerPath } from './DockerComposeCard.tsx';
import type { DockerEngineKind } from './dockerEngine.ts';
import { dockerComposeStoppedForEdit } from './dockerComposeState.ts';
import DockerLogo from './DockerLogo.tsx';
import {
  dockerContainerName,
  dockerContainerProject,
  dockerPayloadMessage,
  dockerStatsForContainer,
  formatDockerBadge,
  indexDockerStats,
  statusBadgeClass,
  type DockerContainerRow,
  type DockerContainerStats,
  type DockerPayload,
} from './dockerTypes.ts';

type DetailTab = 'containers' | 'yaml';

export default function DockerComposeDetailModal({
  sessionId,
  engine = 'docker',
  projectName,
  path,
  configFile,
  configFiles,
  managed = true,
  status,
  configConflict = false,
  open,
  initialTab = 'containers',
  onClose,
}: {
  sessionId: string;
  engine?: DockerEngineKind;
  projectName: string;
  path?: string;
  configFile?: string;
  configFiles?: string[];
  managed?: boolean;
  status?: string;
  configConflict?: boolean;
  open: boolean;
  initialTab?: DetailTab;
  onClose: () => void;
}) {
  const [tab, setTab] = useState<DetailTab>('containers');
  const [content, setContent] = useState('');
  const [envText, setEnvText] = useState('');
  // 加载时的文件版本：保存时随草稿一并回传，后端以它为写入校验基准。
  // 只用草稿保存会让“保存时重读”的内容成为基准，编辑窗口内其他程序的修改
  // 会被静默覆盖。
  const loadedContentRef = useRef('');
  const loadedEnvRef = useRef('');
  const loadedEnvExistsRef = useRef(false);
  const [containers, setContainers] = useState<DockerContainerRow[]>([]);
  const [statsIndex, setStatsIndex] = useState<Map<string, DockerContainerStats>>(() => new Map());
  const [loading, setLoading] = useState(false);
  const [contentLoaded, setContentLoaded] = useState(false);
  const [saving, setSaving] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [containersKnown, setContainersKnown] = useState(false);
  const [error, setError] = useState('');
  // 弹窗实例跨项目复用，旧项目的加载结果不能写回、更不能授予保存资格。
  const loadSeqRef = useRef(0);
  // 同一实例在 A/B 项目之间复用时，旧操作完成时必须能识别自己已过期。
  const viewKey = `${sessionId}\u0000${projectName}\u0000${path || ''}\u0000${configFile || ''}\u0000${open ? '1' : '0'}`;
  const lastViewKeyRef = useRef('');
  const viewEpochRef = useRef(0);
  if (viewKey !== lastViewKeyRef.current) {
    lastViewKeyRef.current = viewKey;
    viewEpochRef.current += 1;
  }
  const viewToken = `${viewEpochRef.current}:${viewKey}`;
  const currentViewKeyRef = useRef(viewToken);
  currentViewKeyRef.current = viewToken;
  const mountedRef = useRef(true);
  const busyNames = useDockerComposeActionNames(sessionId);
  const projectRevision = useDockerComposeProjectRevision(sessionId, projectName);
  const busy = busyNames.has(projectName) ? 'project' : '';
  const state = dockerComposeState(containers, status, containersKnown);
  const loadingContainers = loading && !containersKnown;
  const active = state === 'running' || state === 'partial' || state === 'paused' || state === 'restarting' || state === 'transitioning';
  const dotClass = state === 'running' ? 'running' : state === 'partial' ? 'danger' : state === 'stopped' || active ? 'paused' : 'idle';
  // 本应用创建的项目始终可编辑；外部项目只有容器全部静止时才可编辑，
  // paused/restarting 等状态同样保持只读。弹窗内的“停止”执行的是 compose stop：
  // 容器保留为 exited，停止后刷新出的容器列表非空且全部静止，这里即可放行；
  // status 只在项目没有容器时参与判定。
  const canEditYaml = !configConflict && (managed || dockerComposeStoppedForEdit(containers, status, containersKnown));

  const loadProject = useCallback(async () => {
    if (!projectName) return;
    const requestViewKey = viewToken;
    const seq = ++loadSeqRef.current;
    setLoading(true);
    setError('');
    // 切换项目时先清空旧内容，读取失败时不能把上一个项目的 YAML 存进新目录。
    setContentLoaded(false);
    setContent('');
    setEnvText('');
    loadedContentRef.current = '';
    loadedEnvRef.current = '';
    loadedEnvExistsRef.current = false;
    setContainers([]);
    setContainersKnown(false);
    setStatsIndex(new Map());
    const [composePayload, containersPayload, statsPayload] = await Promise.all([
      readDockerCompose(sessionId, configFile || `${path || ''}/docker-compose.yml`),
      listDockerResources(sessionId, 'containers'),
      fetchDockerStats(sessionId),
    ]);
    if (requestViewKey !== currentViewKeyRef.current || seq !== loadSeqRef.current) return;
    if (!composePayload.success) {
      setError(dockerPayloadMessage(composePayload));
    } else {
      const loadedContent = String(composePayload.content || '');
      const loadedEnv = String(composePayload.env || '');
      setContent(loadedContent);
      setEnvText(loadedEnv);
      loadedContentRef.current = loadedContent;
      loadedEnvRef.current = loadedEnv;
      loadedEnvExistsRef.current = composePayload.envExists === true;
      setContentLoaded(true);
      if (!containersPayload.success) {
        setError(dockerPayloadMessage(containersPayload));
      }
    }
    const rows = Array.isArray(containersPayload.items) ? containersPayload.items as DockerContainerRow[] : [];
    if (containersPayload.success) {
      setContainers(rows.filter((row) => dockerContainerProject(row) === projectName));
      setContainersKnown(true);
    }
    if (statsPayload.success) {
      setStatsIndex(indexDockerStats((statsPayload.items || []) as DockerContainerStats[]));
    }
    setLoading(false);
    setDirty(false);
  }, [configFile, path, projectName, sessionId, viewToken]);

  useEffect(() => {
    if (!open) {
      loadSeqRef.current += 1;
      return;
    }
    setTab(initialTab);
    void loadProject();
  }, [open, initialTab, loadProject]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const revisionProjectKey = `${sessionId}\u0000${projectName}`;
  const revisionProjectKeyRef = useRef(revisionProjectKey);
  const seenProjectRevisionRef = useRef(projectRevision);
  useEffect(() => {
    if (revisionProjectKeyRef.current !== revisionProjectKey) {
      // 关闭时父组件把 projectName 置空、重开原项目时 revision 会从 0 跳回旧值；
      // 这是视图切换而不是一次操作变更，由 open effect 完成一次加载即可。
      revisionProjectKeyRef.current = revisionProjectKey;
      seenProjectRevisionRef.current = projectRevision;
      return;
    }
    if (seenProjectRevisionRef.current === projectRevision) return;
    seenProjectRevisionRef.current = projectRevision;
    // 只刷新同一项目且处于干净状态的详情；不覆盖正在编辑或保存中的草稿。
    if (open && !dirty && !saving) void loadProject();
  }, [revisionProjectKey, projectRevision, open, dirty, saving, loadProject]);

  useEffect(() => {
    // 关闭或切换项目后，旧项目的 busy/saving/dirty 不应留在新项目上。
    setSaving(false);
    setDirty(false);
  }, [viewKey]);

  const runContainerAction = async (action: string, id: string) => {
    if (saving || busy || configConflict) return;
    const actionViewKey = viewToken;
    const releaseBusy = beginDockerComposeAction(sessionId, projectName);
    if (!releaseBusy) return;
    try {
      if (dirty) {
        const confirmed = await confirmDockerAction(`${t('未保存的修改')} - ${t('放弃更改')}？`);
        if (!confirmed || actionViewKey !== currentViewKeyRef.current) return;
      }
      if (actionViewKey !== currentViewKeyRef.current) return;
      const payload: DockerPayload = await runDockerOperation(sessionId, action, { id }, engine);
      // 容器操作可能已部分生效后报错（如已停止但后续状态查询失败）；无论成败都刷新详情和列表。
      if (actionViewKey === currentViewKeyRef.current && mountedRef.current) {
        await loadProject();
      }
      releaseBusy();
      const revisions = markDockerComposeChanged(sessionId, projectName);
      if (actionViewKey === currentViewKeyRef.current) {
        seenProjectRevisionRef.current = revisions.projectRevision;
      }
      if (!payload.success) {
        await alertDockerError(dockerPayloadMessage(payload));
      }
    } finally {
      releaseBusy();
    }
  };

  const runProjectAction = async (action: string, params: Record<string, unknown>) => {
    if (saving || busy || configConflict) return;
    const actionViewKey = viewToken;
    const releaseBusy = beginDockerComposeAction(sessionId, projectName);
    if (!releaseBusy) return;
    try {
      if (dirty) {
        const confirmed = await confirmDockerAction(`${t('未保存的修改')} - ${t('放弃更改')}？`);
        if (!confirmed || actionViewKey !== currentViewKeyRef.current) return;
      }
      if (actionViewKey !== currentViewKeyRef.current) return;
      const payload: DockerPayload = await runDockerOperation(sessionId, action, params, engine);
      // compose.up/down 等可能先启动/停止部分容器再返回非零，失败后同样刷新。
      if (actionViewKey === currentViewKeyRef.current && mountedRef.current) {
        await loadProject();
      }
      releaseBusy();
      const revisions = markDockerComposeChanged(sessionId, projectName);
      if (actionViewKey === currentViewKeyRef.current) {
        seenProjectRevisionRef.current = revisions.projectRevision;
      }
      if (!payload.success) {
        await alertDockerError(dockerPayloadMessage(payload));
      }
    } finally {
      releaseBusy();
    }
  };

  const handleRefresh = async () => {
    if (saving || busy) return;
    if (dirty) {
      const confirmed = await confirmDockerAction(`${t('未保存的修改')} - ${t('放弃更改')}？`);
      if (!confirmed) return;
    }
    await loadProject();
  };

  const handleSave = async () => {
    if (saving || busy || configConflict) return;
    if (!canEditYaml) {
      await alertDockerError(t('外部项目仅可在停止后编辑配置文件'));
      return;
    }
    if (!contentLoaded) {
      await alertDockerError(t('加载中...'));
      return;
    }
    if (!dirty) return;
    if (!content.trim()) {
      await alertDockerError(t('compose 文件内容不能为空'));
      return;
    }
    const fileName = (configFile || 'docker-compose.yml').split('/').pop() || 'docker-compose.yml';
    const releaseBusy = beginDockerComposeAction(sessionId, projectName);
    if (!releaseBusy) return;
    setSaving(true);
    const saveViewKey = viewToken;
    // 保存成功后基线要推进到这次提交的内容，而不是继续停留在首次加载的版本；
    // 否则连续第二次保存仍会提交旧基线，被后端当成外部修改拒绝。
    const submittedContent = content;
    const submittedEnv = envText;
    try {
      const payload: DockerPayload = await runDockerOperation(sessionId, 'compose.save', {
        name: projectName,
        dir: path || '',
        fileName,
        // 编辑器实际读取的配置文件路径：外部项目的路径可能带 link/.. 段，后端据此把 YAML
        // 与同目录 .env 写回读取时的那个文件，而不是词法清理后的 dir/fileName。
        configPath: configFile || '',
        content: submittedContent,
        envContent: submittedEnv,
        writeEnv: true,
        keepExternal: !managed,
        // 加载时的文件版本：后端据此校验编辑窗口内是否发生了外部修改，
        // 冲突时报错并保留草稿，而不是以保存时重读的内容为基准静默覆盖。
        originalContent: loadedContentRef.current,
        originalEnv: loadedEnvRef.current,
        originalEnvExists: loadedEnvExistsRef.current,
      }, engine);
      if (saveViewKey !== currentViewKeyRef.current) {
        if (payload.success) markDockerComposeChanged(sessionId, projectName);
        return;
      }
      if (!payload.success) {
        await alertDockerError(dockerPayloadMessage(payload));
        return;
      }
      // writeEnv 为 true 时后端保存成功即已写入 .env（含空内容），所以存在标记推进为 true。
      loadedContentRef.current = submittedContent;
      loadedEnvRef.current = submittedEnv;
      loadedEnvExistsRef.current = true;
      setDirty(false);
      const revisions = markDockerComposeChanged(sessionId, projectName);
      seenProjectRevisionRef.current = revisions.projectRevision;
      if (payload.message) {
        await alertDockerError(String(payload.message));
      }
    } finally {
      if (saveViewKey === currentViewKeyRef.current) setSaving(false);
      releaseBusy();
    }
  };

  const handleClose = () => {
    if (saving || busy) return;
    if (!dirty) {
      onClose();
      return;
    }
    void confirmDockerAction(`${t('未保存的修改')} - ${t('放弃更改')}？`).then((confirmed) => {
      if (confirmed) onClose();
    });
  };

  return (
    <Modal
      open={open}
      onClose={handleClose}
      title={t('项目详情')}
      size="lg"
      bodyClassName="docker-form-body"
      footer={tab === 'yaml' ? (
        <div className="flex w-full flex-wrap items-center gap-2">
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            {dirty ? <span className="docker-update-hint"><span className="docker-update-dot" />{t('未保存的修改')}</span> : null}
            {!managed ? <span className="docker-hint">{t('外部项目仅可在停止后编辑配置文件')}</span> : null}
          </div>
          {canEditYaml ? (
            <Button size="sm" variant="primary" className="ml-auto" onClick={() => void handleSave()} disabled={saving || loading || Boolean(busy) || !contentLoaded || !dirty}>
              <Save size={13} /> {t('保存')}
            </Button>
          ) : null}
        </div>
      ) : undefined}
    >
      <div className="docker-container-card docker-compose-project-head">
        <div className="docker-container-avatar" aria-hidden="true">
          <Layers size={18} />
          <span className={`docker-container-dot docker-container-dot-${dotClass}`} />
        </div>
        <div className="docker-container-body">
          <div className="docker-container-head">
            <strong className="docker-container-name">{projectName}</strong>
            <span className={`docker-badge${loadingContainers ? '' : state === 'running' ? ' docker-badge-running' : state === 'partial' ? ' docker-badge-danger' : state === 'stopped' || state === 'paused' || state === 'restarting' || state === 'transitioning' ? ' docker-badge-warning' : ''}`}>
              {loadingContainers ? t('加载中...') : dockerComposeStateLabel(state)}
            </span>
          </div>
          <div className="docker-container-meta">
            <span>{t('容器')}: {containers.length}</span>
            <span title={String(path || '')}>{shortDockerPath(path)}</span>
          </div>
        </div>
        <div className="docker-container-actions">
          <Button size="sm" variant="ghost" onClick={() => void handleRefresh()} disabled={loading || saving || Boolean(busy)}>
            <RefreshCw size={13} className={loading ? 'spin' : undefined} /> {t('刷新')}
          </Button>
          <button
            type="button"
            className={`docker-icon-btn${active ? ' docker-icon-btn-danger' : ' docker-icon-btn-success'}`}
            title={busy ? t('正在执行...') : active ? t('停止') : t('启动')}
            aria-label={busy ? t('正在执行...') : active ? t('停止') : t('启动')}
            disabled={Boolean(busy) || loading || saving || state === 'unknown' || configConflict}
            onClick={() => void runProjectAction(active ? 'compose.down' : 'compose.up', {
              name: projectName,
              dir: path || '',
              configFiles: configFiles && configFiles.length > 0 ? configFiles : (configFile ? [configFile] : []),
              forcePull: false,
            })}
          >
            {busy ? <LoaderCircle size={13} className="spin" /> : active ? <Square size={13} /> : <Play size={13} />}
          </button>
        </div>
      </div>

      <div className="docker-form-tabs" role="tablist" aria-label={t('项目详情')}>
        <button type="button" role="tab" aria-selected={tab === 'containers'} className={`docker-form-tab${tab === 'containers' ? ' active' : ''}`} onClick={() => setTab('containers')}>
          {t('容器')}
        </button>
        <button type="button" role="tab" aria-selected={tab === 'yaml'} className={`docker-form-tab${tab === 'yaml' ? ' active' : ''}`} onClick={() => setTab('yaml')}>
          {t('YAML 配置')}
        </button>
      </div>

      {error ? <div className="docker-state docker-state-error"><div className="docker-error-text">{error}</div></div> : null}

      {tab === 'containers' ? (
        loading && containers.length === 0 ? (
          <div className="docker-state">{t('加载中...')}</div>
        ) : containers.length === 0 ? (
          <div className="docker-state">{containersKnown ? t('该项目没有容器') : (loading ? t('加载中...') : t('加载失败'))}</div>
        ) : (
          <div className="docker-project-containers">
            {containers.map((row) => {
              const id = String(row.ID || '');
              const stateName = String(row.State || '').toLowerCase();
              const isRunning = stateName === 'running';
              const stats = dockerStatsForContainer(row, statsIndex);
              return (
                <div key={id || dockerContainerName(row)} className="docker-project-container">
                  <div className="docker-container-avatar" aria-hidden="true">
                    <DockerLogo size={18} />
                    <span className={`docker-container-dot docker-container-dot-${isRunning ? 'running' : stateName === 'exited' || stateName === 'dead' ? 'danger' : 'idle'}`} />
                  </div>
                  <div className="docker-container-body">
                    <div className="docker-container-head">
                      <strong className="docker-container-name">{dockerContainerName(row)}</strong>
                      <span className={statusBadgeClass(row.State)}>{formatDockerBadge(row.State) || '-'}</span>
                      <span className="docker-container-uptime">{row.Status || ''}</span>
                    </div>
                    <div className="docker-container-meta">
                      <span>{row.Image || '-'}</span>
                      {isRunning && stats ? (
                        <>
                          <span>{t('内存')}: {stats.MemUsage || '-'}</span>
                          <span>CPU: {stats.CPUPerc || '-'}</span>
                        </>
                      ) : null}
                    </div>
                  </div>
                  <div className="docker-container-actions">
                    <button
                      type="button"
                      className={`docker-icon-btn${isRunning ? ' docker-icon-btn-danger' : ' docker-icon-btn-success'}`}
                      title={isRunning ? t('停止') : t('启动')}
                      aria-label={isRunning ? t('停止') : t('启动')}
                      disabled={Boolean(busy) || loading || saving || configConflict}
                      onClick={() => void runContainerAction(isRunning ? 'container.stop' : 'container.start', id)}
                    >
                      {isRunning ? <Square size={13} /> : <Play size={13} />}
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )
      ) : (
        <div className="docker-yaml-editor">
          <label className="docker-field">
            <span>docker-compose.yml</span>
            <textarea
              id="docker-compose-yaml"
              className="docker-input docker-textarea docker-compose-editor"
              spellCheck={false}
              readOnly={!canEditYaml || loading || saving || Boolean(busy)}
              value={content}
              onChange={(event) => { setContent(event.target.value); setDirty(true); }}
            />
          </label>
          <label className="docker-field">
            <span>.env</span>
            <textarea
              id="docker-compose-env"
              className="docker-input docker-textarea docker-env-editor"
              spellCheck={false}
              readOnly={!canEditYaml || loading || saving || Boolean(busy)}
              value={envText}
              onChange={(event) => { setEnvText(event.target.value); setDirty(true); }}
            />
          </label>
        </div>
      )}
    </Modal>
  );
}
