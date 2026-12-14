import { Layers, Play, RefreshCw, Save, Square } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { t } from '../../../i18n.ts';
import { Button, Modal } from '../../ui';
import { alertDockerError } from './dockerDialog.ts';
import { fetchDockerStats, listDockerResources, readDockerCompose, runDockerOperation } from './dockerApi.ts';
import { dockerComposeState, dockerComposeStateLabel, shortDockerPath } from './DockerComposeCard.tsx';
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
  projectName,
  path,
  configFile,
  configFiles,
  managed = true,
  status,
  open,
  initialTab = 'containers',
  onClose,
  onChanged,
}: {
  sessionId: string;
  projectName: string;
  path?: string;
  configFile?: string;
  configFiles?: string;
  managed?: boolean;
  status?: string;
  open: boolean;
  initialTab?: DetailTab;
  onClose: () => void;
  onChanged: () => void;
}) {
  const [tab, setTab] = useState<DetailTab>('containers');
  const [content, setContent] = useState('');
  const [envText, setEnvText] = useState('');
  const [containers, setContainers] = useState<DockerContainerRow[]>([]);
  const [statsIndex, setStatsIndex] = useState<Map<string, DockerContainerStats>>(() => new Map());
  const [loading, setLoading] = useState(false);
  const [contentLoaded, setContentLoaded] = useState(false);
  const [saving, setSaving] = useState(false);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  // 弹窗实例跨项目复用，旧项目的加载结果不能写回、更不能授予保存资格。
  const loadSeqRef = useRef(0);

  const loadProject = useCallback(async () => {
    if (!projectName) return;
    const seq = ++loadSeqRef.current;
    setLoading(true);
    setError('');
    // 切换项目时先清空旧内容，读取失败时不能把上一个项目的 YAML 存进新目录。
    setContentLoaded(false);
    setContent('');
    setEnvText('');
    const [composePayload, containersPayload, statsPayload] = await Promise.all([
      readDockerCompose(sessionId, configFile || `${path || ''}/docker-compose.yml`),
      listDockerResources(sessionId, 'containers'),
      fetchDockerStats(sessionId),
    ]);
    if (seq !== loadSeqRef.current) return;
    if (!composePayload.success) {
      setError(dockerPayloadMessage(composePayload));
    } else {
      setContent(String(composePayload.content || ''));
      setEnvText(String(composePayload.env || ''));
      setContentLoaded(true);
    }
    const rows = Array.isArray(containersPayload.items) ? containersPayload.items as DockerContainerRow[] : [];
    setContainers(rows.filter((row) => dockerContainerProject(row) === projectName));
    if (statsPayload.success) {
      setStatsIndex(indexDockerStats((statsPayload.items || []) as DockerContainerStats[]));
    }
    setLoading(false);
  }, [configFile, path, projectName, sessionId]);

  useEffect(() => {
    if (!open) {
      loadSeqRef.current += 1;
      return;
    }
    setTab(initialTab);
    void loadProject();
  }, [open, initialTab, loadProject]);

  const state = dockerComposeState(containers, status);
  const running = state === 'running' || state === 'partial';
  const dotClass = state === 'running' ? 'running' : state === 'partial' ? 'danger' : state === 'stopped' ? 'paused' : 'idle';

  const runContainerAction = async (action: string, id: string) => {
    setBusy(action + id);
    const payload: DockerPayload = await runDockerOperation(sessionId, action, { id });
    setBusy('');
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    await loadProject();
    onChanged();
  };

  const runProjectAction = async (action: string, params: Record<string, unknown>) => {
    setBusy(action);
    const payload: DockerPayload = await runDockerOperation(sessionId, action, params);
    setBusy('');
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    await loadProject();
    onChanged();
  };

  const handleSave = async () => {
    if (!managed) {
      await alertDockerError(t('外部项目的配置文件为只读'));
      return;
    }
    if (!contentLoaded) {
      await alertDockerError(t('加载中...'));
      return;
    }
    if (!content.trim()) {
      await alertDockerError(t('compose 文件内容不能为空'));
      return;
    }
    const envs = envText
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line && !line.startsWith('#') && line.includes('='))
      .map((line) => {
        const index = line.indexOf('=');
        return { Key: line.slice(0, index), Value: line.slice(index + 1) };
      });
    setSaving(true);
    const payload: DockerPayload = await runDockerOperation(sessionId, 'compose.save', { name: projectName, dir: path || '', content, envs, writeEnv: true });
    setSaving(false);
    if (!payload.success) {
      await alertDockerError(dockerPayloadMessage(payload));
      return;
    }
    onChanged();
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t('项目详情')}
      size="lg"
      bodyClassName="docker-form-body"
    >
      <div className="docker-container-card docker-compose-project-head">
        <div className="docker-container-avatar" aria-hidden="true">
          <Layers size={18} />
          <span className={`docker-container-dot docker-container-dot-${dotClass}`} />
        </div>
        <div className="docker-container-body">
          <div className="docker-container-head">
            <strong className="docker-container-name">{projectName}</strong>
            <span className={`docker-badge${state === 'running' ? ' docker-badge-running' : state === 'partial' ? ' docker-badge-danger' : state === 'stopped' ? ' docker-badge-warning' : ''}`}>
              {dockerComposeStateLabel(state)}
            </span>
          </div>
          <div className="docker-container-meta">
            <span>{t('容器')}: {containers.length}</span>
            <span title={String(path || '')}>{shortDockerPath(path)}</span>
          </div>
        </div>
        <div className="docker-container-actions">
          <Button size="sm" variant="ghost" onClick={() => void loadProject()} disabled={loading}>
            <RefreshCw size={13} className={loading ? 'spin' : undefined} /> {t('刷新')}
          </Button>
          <button
            type="button"
            className={`docker-icon-btn${running ? ' docker-icon-btn-danger' : ' docker-icon-btn-success'}`}
            title={running ? t('停止') : t('启动')}
            aria-label={running ? t('停止') : t('启动')}
            disabled={Boolean(busy)}
            onClick={() => void runProjectAction(running ? 'compose.down' : 'compose.up', {
              name: projectName,
              dir: path || '',
              configFiles: configFiles || configFile || '',
              forcePull: false,
            })}
          >
            {running ? <Square size={13} /> : <Play size={13} />}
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
          <div className="docker-state">{t('该项目没有容器')}</div>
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
                      disabled={Boolean(busy)}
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
              readOnly={!managed}
              value={content}
              onChange={(event) => setContent(event.target.value)}
            />
          </label>
          <label className="docker-field">
            <span>.env</span>
            <textarea
              id="docker-compose-env"
              className="docker-input docker-textarea docker-env-editor"
              spellCheck={false}
              readOnly={!managed}
              value={envText}
              onChange={(event) => setEnvText(event.target.value)}
            />
          </label>
          <div className="docker-yaml-actions">
            {!managed ? <span className="docker-hint">{t('外部项目：只读，可在项目目录直接修改')}</span> : null}
            {managed ? (
              <Button size="sm" variant="primary" onClick={() => void handleSave()} disabled={saving || loading || !contentLoaded}>
                <Save size={13} /> {t('保存')}
              </Button>
            ) : null}
          </div>
        </div>
      )}
    </Modal>
  );
}
