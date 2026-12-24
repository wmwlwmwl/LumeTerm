import { Container, Database, Globe, Image as ImageIcon, Network, RefreshCw, ScrollText, Settings } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { t } from '../../i18n.ts';
import { Select } from '../ui';
import { fetchDockerEngine, selectDockerEngine } from './docker/dockerApi.ts';
import DockerComposeTab from './docker/DockerComposeTab.tsx';
import { useDockerComposeActionNames } from './docker/dockerComposeActions.ts';
import DockerContainersTab from './docker/DockerContainersTab.tsx';
import { dockerEngineDisplayName, normalizeDockerEngineKind, shouldAutoProbeDockerEngine, type DockerEngineKind } from './docker/dockerEngine.ts';
import DockerImagesTab from './docker/DockerImagesTab.tsx';
import DockerNetworksTab from './docker/DockerNetworksTab.tsx';
import { useDockerOperationPending } from './docker/dockerOperationState.ts';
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
  sessionKey,
  isConnected,
  active,
  onOpenContainerTerminal,
  addToast,
}: {
  sessionId: string;
  /** 稳定会话 id：根终端关闭后 sessionId 会切换到其它存活终端，补登记快照仍按它存取。 */
  sessionKey?: string;
  isConnected: boolean;
  active: boolean;
  onOpenContainerTerminal?: (containerId: string, containerName: string, shell: string, engine: DockerEngineKind) => void;
  addToast: (message: string | Error, type?: string, duration?: number) => number;
}) {
  const [activeTab, setActiveTab] = useState<DockerTab>('containers');
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [engineInfo, setEngineInfo] = useState<DockerPayload | null>(null);
  const [engineBusy, setEngineBusy] = useState(false);
  // 手动切换引擎的探测在途标记：期间 engineInfo 为空，自动 effect 不能把它当成首次探测。
  const [engineSelecting, setEngineSelecting] = useState(false);
  const [engineRevision, setEngineRevision] = useState(0);
  const engineKindRef = useRef('');
  const engineCapabilityRef = useRef('');
  const engineSeqRef = useRef(0);
  const composeBusyNames = useDockerComposeActionNames(sessionId);
  const hasPendingMutations = useDockerOperationPending(sessionId);
  const hasComposeActions = composeBusyNames.size > 0;
  const hasPendingActions = hasPendingMutations || hasComposeActions;

  const applyEngineInfo = useCallback((payload: DockerPayload) => {
    if (!payload.success) return;
    const nextKind = normalizeDockerEngineKind(payload.engine);
    const capabilityKey = [
      nextKind,
      String(payload.available ?? ''),
      String(payload.composeProvider ?? ''),
      String(payload.composeListSupported ?? ''),
      String(payload.version ?? ''),
    ].join('|');
    // 引擎类型、可用性或 Compose 能力变化时重新挂载页签，避免旧能力/旧引擎数据残留。
    if (engineKindRef.current && engineCapabilityRef.current !== capabilityKey) {
      setEngineRevision((value) => value + 1);
    }
    engineKindRef.current = nextKind;
    engineCapabilityRef.current = capabilityKey;
    setEngineInfo(payload);
  }, []);

  const loadEngine = useCallback(async () => {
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
  }, [sessionId, applyEngineInfo]);

  const handleEngineChange = async (value: string) => {
    if (!value || value === (engineInfo?.preference || 'auto') || hasPendingActions || engineBusy || engineSelecting) return;
    const previousInfo = engineInfo;
    const seq = ++engineSeqRef.current;
    setEngineBusy(true);
    setEngineSelecting(true);
    // 切换探测期间卸载旧页签，阻止用户在引擎尚未确定时发起 Compose/容器变更。
    setEngineInfo(null);
    try {
      const payload = await selectDockerEngine(sessionId, value as 'auto' | 'docker' | 'podman');
      if (seq !== engineSeqRef.current) return;
      if (!payload.success) {
        setEngineInfo(previousInfo);
        addToast(dockerPayloadMessage(payload), 'error');
        return;
      }
      applyEngineInfo(payload);
    } finally {
      // 被更新的请求或会话切换取代时由新流程负责收尾，旧响应不能清掉新流程的状态。
      if (seq === engineSeqRef.current) {
        setEngineSelecting(false);
        setEngineBusy(false);
      }
    }
  };

  useEffect(() => {
    engineSeqRef.current += 1;
    setActiveTab('containers');
    setSettingsOpen(false);
    engineKindRef.current = '';
    engineCapabilityRef.current = '';
    setEngineInfo(null);
    setEngineSelecting(false);
    setEngineBusy(false);
  }, [sessionId]);

  // 工作区会挂载未显示的 DockerPage（display:none 切换），因此不能在挂载时立即
  // 探测：引擎探测会与终端等 SSH 功能争用通道。首次激活且已连接时才探测一次，
  // 结果保留在组件状态里，切回已探测过的页面直接复用，不重复请求。
  useEffect(() => {
    if (!shouldAutoProbeDockerEngine({
      active,
      isConnected,
      hasEngineInfo: Boolean(engineInfo),
      selecting: engineSelecting,
    })) return;
    void loadEngine();
  }, [active, isConnected, engineInfo, engineSelecting, loadEngine]);

  // 页面失活（切页签或切会话）时弹窗 portal 在 body 上，会继续覆盖并操作旧会话。
  useEffect(() => {
    if (!active) setSettingsOpen(false);
  }, [active]);

  const engine = normalizeDockerEngineKind(engineInfo?.engine);
  const preference = engineInfo?.preference || 'auto';
  const engineReady = engineInfo?.success === true && engineInfo?.available !== false;
  const engineAvailable = !engineInfo || engineReady;
  const engineStatus = !engineInfo
    ? t('加载中...')
    : !engineAvailable
      ? t('容器引擎不可用')
      : `${engineInfo.engineName || dockerEngineDisplayName(engine)} ${engineInfo.version || ''}`.trim();
  const engineTitle = String(engineInfo?.engineError || engineInfo?.message || '');
  const engineErrorText = engineTitle.trim() || t('容器引擎不可用');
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
          disabled={engineBusy || hasPendingActions}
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
          disabled={engineBusy || hasPendingActions}
          onClick={() => { void loadEngine(); }}
        >
          <RefreshCw size={13} className={engineBusy ? 'spin' : undefined} />
        </button>
      </div>
      <div className="docker-panel-content">
        {!isConnected ? (
          <div className="docker-state">{t('连接已断开')}</div>
        ) : !engineInfo ? (
          <div className="docker-state">{t('加载中...')}</div>
        ) : !engineReady ? (
          <div className="docker-state docker-state-error">
            <div className="docker-error-text">{engineErrorText}</div>
          </div>
        ) : active ? (
          <>
            {activeTab === 'containers' ? <DockerContainersTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} engine={engine} onOpenContainerTerminal={onOpenContainerTerminal} addToast={addToast} /> : null}
            {activeTab === 'compose' ? <DockerComposeTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} sessionKey={sessionKey} engine={engine} /> : null}
            {activeTab === 'images' ? <DockerImagesTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} engine={engine} /> : null}
            {activeTab === 'registry' ? <DockerRegistryTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} engine={engine} addToast={addToast} /> : null}
            {activeTab === 'networks' ? <DockerNetworksTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} engine={engine} /> : null}
            {activeTab === 'volumes' ? <DockerVolumesTab key={`${sessionId}:${engineVersion}`} sessionId={sessionId} engine={engine} /> : null}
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
