import { Container, Database, Globe, Image as ImageIcon, Network, ScrollText, Settings } from 'lucide-react';
import { useEffect, useState } from 'react';
import { t } from '../../i18n.ts';
import DockerComposeTab from './docker/DockerComposeTab.tsx';
import DockerContainersTab from './docker/DockerContainersTab.tsx';
import DockerImagesTab from './docker/DockerImagesTab.tsx';
import DockerNetworksTab from './docker/DockerNetworksTab.tsx';
import DockerRegistrySettingsModal from './docker/DockerRegistrySettingsModal.tsx';
import DockerRegistryTab from './docker/DockerRegistryTab.tsx';
import DockerVolumesTab from './docker/DockerVolumesTab.tsx';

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
  onOpenContainerTerminal?: (containerId: string, containerName: string, shell: string) => void;
  addToast: (message: string | Error, type?: string, duration?: number) => number;
}) {
  const [activeTab, setActiveTab] = useState<DockerTab>('containers');
  const [settingsOpen, setSettingsOpen] = useState(false);

  useEffect(() => {
    setActiveTab('containers');
    setSettingsOpen(false);
  }, [sessionId]);

  // 页面失活（切页签或切会话）时弹窗 portal 在 body 上，会继续覆盖并操作旧会话。
  useEffect(() => {
    if (!active) setSettingsOpen(false);
  }, [active]);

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
      <div className="docker-panel-content">
        {!isConnected ? (
          <div className="docker-state">{t('连接已断开')}</div>
        ) : active ? (
          <>
            {activeTab === 'containers' ? <DockerContainersTab key={sessionId} sessionId={sessionId} onOpenContainerTerminal={onOpenContainerTerminal} addToast={addToast} /> : null}
            {activeTab === 'compose' ? <DockerComposeTab key={sessionId} sessionId={sessionId} /> : null}
            {activeTab === 'images' ? <DockerImagesTab key={sessionId} sessionId={sessionId} /> : null}
            {activeTab === 'registry' ? <DockerRegistryTab key={sessionId} sessionId={sessionId} addToast={addToast} /> : null}
            {activeTab === 'networks' ? <DockerNetworksTab key={sessionId} sessionId={sessionId} /> : null}
            {activeTab === 'volumes' ? <DockerVolumesTab key={sessionId} sessionId={sessionId} /> : null}
          </>
        ) : null}
      </div>
      <DockerRegistrySettingsModal
        sessionId={sessionId}
        open={settingsOpen}
        onClose={() => setSettingsOpen(false)}
        addToast={addToast}
      />
    </div>
  );
}
