import { Container, Database, Globe, Image as ImageIcon, Network, RefreshCw, ScrollText, Settings } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { t } from '../../i18n.ts';
import { Select } from '../ui';
import { fetchDockerEngine, selectDockerEngine } from './docker/dockerApi.ts';
import DockerComposeTab from './docker/DockerComposeTab.tsx';
import { clearDockerComposeActions } from './docker/dockerComposeActions.ts';
import DockerContainersTab from './docker/DockerContainersTab.tsx';
import { dockerEngineDisplayName, normalizeDockerEngineKind, type DockerEngineKind } from './docker/dockerEngine.ts';
import DockerImagesTab from './docker/DockerImagesTab.tsx';
import DockerNetworksTab from './docker/DockerNetworksTab.tsx';
import DockerRegistrySettingsModal from './docker/DockerRegistrySettingsModal.tsx';
import DockerRegistryTab from './docker/DockerRegistryTab.tsx';
import DockerVolumesTab from './docker/DockerVolumesTab.tsx';
import { dockerPayloadMessage, type DockerPayload } from './docker/dockerTypes.ts';

type DockerTab = 'containers' | 'compose' | 'images' | 'registry' | 'networks' | 'volumes';

const DOCKER_TABS = [
  { id: 'containers', label: '容器', icon: <Container size={13} /> },
  { id: 'compose', label: 'Compose', icon: <ScrollText size={13} /> },
  { id: 'images', label: '本地镜像', icon: <ImageIcon size={13} /> },
  { id: 'registry', label: '镜像仓库', icon: <Globe size={13} /> },
  { id: 'networks', label: '网络', icon: <Network size={13} /> },
  { id: 'volumes', label: '卷', icon: <Database size={13} /> },
  { id: 'settings', label: '设置', icon: <Settings size={13} /> },
] as const;

export default function DockerPage({
  sessionId,
  isConnected,
  active,
  onOpenContainerTerminal,
  addToast,
}: {
  sessionId: string;
  isConnected: boolean;
  active: boolean;
  onOpenContainerTerminal?: (containerId: string, containerName: string, shell: string, engine: DockerEngineKind) => void;
  addToast: (message: string | Error, type?: string, duration?: number) => number;
}) {
  const [activeTab, setActiveTab] = useState<DockerTab>('containers');
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [engineInfo, setEngineInfo] = useState<DockerPayload | null>(null);
  const [engineBusy, setEngineBusy] = useState(false);
  const [engineRevision, setEngineRevision] = useState(0);
  const engineKindRef = useRef('');
  const engineSeqRef = useRef(0);

  const applyEngineInfo = useCallback((payload: DockerPayload) => {
    if (!payload.success) return;
    const nextKind = normalizeDockerEngineKind(payload.engine);
    // 自动探测或手动切换后若实际引擎变了，重新挂载页签，避免旧引擎数据残留。
    if (engineKindRef.current && engineKindRef.current !== nextKind) {
      setEngineRevision((value) => value + 1);
    }
    engineKindRef.current = nextKind;
    setEngineInfo(payload);
  }, []);

  const loadEngine = useCallback(async (reloadTabs = false) => {
    if (!sessionId) return;
    const seq = ++engineSeqRef.current;
    setEngineBusy(true);
    const payload = await fetchDockerEngine(sessionId);
    // 会话已切换或有更新的探测请求时，丢弃旧响应，避免覆盖新会话状态。
    if (seq !== engineSeqRef.current) return;
    setEngineBusy(false);
    if (!payload.success) {
      setEngineInfo(payload);
      return;
    }
    applyEngineInfo(payload);
    if (reloadTabs) setEngineRevision((value) => value + 1);
  }, [sessionId, applyEngineInfo]);

  const handleEngineChange = async (value: string) => {
    if (!value || value === (engineInfo?.preference || 'auto')) return;
    const seq = ++engineSeqRef.current;
    setEngineBusy(true);
    const payload = await selectDockerEngine(sessionId, value as 'auto' | 'docker' | 'podman');
    if (seq !== engineSeqRef.current) return;
    setEngineBusy(false);
    if (!payload.success) {
      addToast(dockerPayloadMessage(payload), 'error');
      return;
    }
    applyEngineInfo(payload);
  };

  useEffect(() => {
    engineSeqRef.current += 1;
    clearDockerComposeActions(sessionId);
    setActiveTab('containers');
    setSettingsOpen(false);
    engineKindRef.current = '';
    setEngineInfo(null);
    void loadEngine();
  }, [sessionId, loadEngine]);

  // 页面失活（切页签或切会话）时弹窗 portal 在 body 上，会继续覆盖并操作旧会话。
  useEffect(() => {
    if (!active) setSettingsOpen(false);
  }, [active]);

  const engine = normalizeDockerEngineKind(engineInfo?.engine);
  const preference = engineInfo?.preference || 'auto';
  const engineAvailable = engineInfo?.success !== false && engineInfo?.available !== false;
  const engineStatus = !engineInfo
    ? t('加载中...')
    : !engineAvailable
      ? t('容器引擎不可用')
      : `${engineInfo.engineName || dockerEngineDisplayName(engine)} ${engineInfo.version || ''}`.trim();
  const engineTitle = String(engineInfo?.engineError || engineInfo?.message || '');
  const engineVersion = engineRevision;

  return (
    <div className="docker-page">
      <div
        className="probe-extension-subtabs"
        role="tablist"
        aria-label={t('Docker')}
        onWheel={(event) => {
          const el = event.currentTarget;
          if (el.scrollWidth > el.clientWidth) {
            el.scrollLeft += event.deltaY;
          }
        }}
      >
        {DOCKER_TABS.map((item) => (
          <button
            key={item.id}
            type="button"
            role="tab"
            aria-selected={activeTab === item.id}
            className={`probe-extension-subtab${activeTab === item.id ? ' active' : ''}`}
            onClick={(event) => {
              if (item.id === 'settings') {
                event.currentTarget.blur();
                setSettingsOpen(true);
              } else {
                setActiveTab(item.id);
              }
            }}
          >
            {item.icon}
            {t(item.label)}
          </button>
        ))}
      </div>
      <div className="docker-engine-bar">
        <span className="docker-engine-label">{t('容器引擎')}</span>
        <Select
          value={preference}
          onChange={(value) => { void handleEngineChange(value); }}
          options={[
            { value: 'auto', label: t('自动检测') },
            { value: 'docker', label: 'Docker' },
            { value: 'podman', label: 'Podman' },
          ]}
          disabled={engineBusy}
          size="sm"
          width={136}
          aria-label={t('容器引擎')}
        />
        <span
          className={`docker-engine-status${engineAvailable ? '' : ' docker-engine-status-error'}`}
          title={engineTitle}
        >
          <span className="docker-engine-status-dot" />
          {engineStatus}
        </span>
        <button
          type="button"
          className="docker-icon-btn docker-engine-refresh"
          title={t('刷新')}
          aria-label={t('刷新')}
          disabled={engineBusy}
          onClick={() => { void loadEngine(true); }}
        >
          <RefreshCw size={13} className={engineBusy ? 'spin' : undefined} />
        </button>
      </div>
      <div className="docker-panel-content">
        {!isConnected ? (
          <div className="docker-state">{t('连接已断开')}</div>
        ) : active ? (
          <>
            {activeTab === 'containers' ? <DockerContainersTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} engine={engine} onOpenContainerTerminal={onOpenContainerTerminal} addToast={addToast} /> : null}
            {activeTab === 'compose' ? <DockerComposeTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} /> : null}
            {activeTab === 'images' ? <DockerImagesTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} /> : null}
            {activeTab === 'registry' ? <DockerRegistryTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} engine={engine} addToast={addToast} /> : null}
            {activeTab === 'networks' ? <DockerNetworksTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} engine={engine} /> : null}
            {activeTab === 'volumes' ? <DockerVolumesTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} /> : null}
          </>
        ) : null}
      </div>
      <DockerRegistrySettingsModal
        sessionId={sessionId}
        open={settingsOpen}
        engine={engine}
        onClose={() => setSettingsOpen(false)}
        addToast={addToast}
      />
    </div>
  );
}
