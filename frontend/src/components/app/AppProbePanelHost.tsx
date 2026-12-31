import { memo, useCallback, useMemo, useSyncExternalStore, type Dispatch, type SetStateAction } from 'react';
import ProbePanel, { type ProbeSnapshot } from '../ProbePanel.tsx';
import { isUnsupportedMonitorSession, resolveSessionLiveTerminalId, type SessionLike, type WorkspaceContentTab } from '../../utils/sessionWorkspace.ts';
import type { SshChannelUsage } from '../../hooks/useSessionConnections.ts';
import { requestProcessFocus } from '../process/processTypes.ts';

// 快照存于模块级：监控面板换边会卸载宿主组件，放组件 state 会丢历史；
// 放在这里既不随宿主卸载丢失，又只驱动订阅本组件的重渲染，不触发整个工作区。
let probeSnapshots: Record<string, ProbeSnapshot> = {};
const probeSnapshotListeners = new Set<() => void>();

function subscribeProbeSnapshots(listener: () => void) {
  probeSnapshotListeners.add(listener);
  return () => {
    probeSnapshotListeners.delete(listener);
  };
}

function getProbeSnapshots() {
  return probeSnapshots;
}

function setProbeSnapshot(sessionId: string, snapshot: ProbeSnapshot) {
  probeSnapshots = { ...probeSnapshots, [sessionId]: snapshot };
  probeSnapshotListeners.forEach((listener) => listener());
}

export interface AppProbePanelHostProps {
  sessions: SessionLike[];
  activeSessionId: string | null;
  monitoringEnabled: Record<string, boolean>;
  probePanelCollapsed: boolean;
  sshChannelUsage: Record<string, SshChannelUsage>;
  setMonitoringEnabled: Dispatch<SetStateAction<Record<string, boolean>>>;
  setContentTab: Dispatch<SetStateAction<WorkspaceContentTab>>;
  openPortForwardDialog: (sessionId: string, initialMapping?: unknown, initialTab?: string) => void;
}

interface ProbePanelItemProps {
  session: SessionLike;
  isPanelActive: boolean;
  enabled: boolean;
  snapshot?: ProbeSnapshot;
  channelUsage?: SshChannelUsage;
  setMonitoringEnabled: Dispatch<SetStateAction<Record<string, boolean>>>;
  setContentTab: Dispatch<SetStateAction<WorkspaceContentTab>>;
  openPortForwardDialog: (sessionId: string, initialMapping?: unknown, initialTab?: string) => void;
}

const ProbePanelItem = memo(function ProbePanelItem({
  session,
  isPanelActive,
  enabled,
  snapshot,
  channelUsage,
  setMonitoringEnabled,
  setContentTab,
  openPortForwardDialog,
}: ProbePanelItemProps) {
  const sessionId = String(session.id || '');
  const liveTerminalId = resolveSessionLiveTerminalId(session) || sessionId;

  const handleSnapshot = useCallback((next: ProbeSnapshot) => {
    setProbeSnapshot(sessionId, next);
  }, [sessionId]);
  const handleEnable = useCallback(() => {
    setMonitoringEnabled((prev) => ({ ...prev, [sessionId]: true }));
  }, [sessionId, setMonitoringEnabled]);
  const connected = session.status === 'connected';
  const handleShowProcesses = useCallback(() => setContentTab('process'), [setContentTab]);
  const handleOpenProcess = useCallback((pid: string) => {
    if (!connected) return;
    requestProcessFocus(liveTerminalId, pid);
    setContentTab('process');
  }, [connected, liveTerminalId, setContentTab]);
  const handleShowNetwork = useCallback(() => setContentTab('network'), [setContentTab]);
  const handleOpenPortForward = useCallback(() => {
    openPortForwardDialog(liveTerminalId, null, 'new');
  }, [liveTerminalId, openPortForwardDialog]);

  return (
    <ProbePanel
      sessionId={liveTerminalId}
      serverId={String(session.serverId || session.id || '')}
      host={String(session.host || '')}
      isConnected={session.status === 'connected'}
      enabled={enabled}
      active={isPanelActive && session.status === 'connected'}
      snapshot={snapshot}
      channelUsage={channelUsage}
      terminals={session.terminals}
      onSnapshot={handleSnapshot}
      onEnable={handleEnable}
      onShowAllProcesses={handleShowProcesses}
      onOpenProcess={connected ? handleOpenProcess : undefined}
      onShowNetworkDetails={handleShowNetwork}
      onOpenPortForward={handleOpenPortForward}
    />
  );
});

function AppProbePanelHost({
  sessions,
  activeSessionId,
  monitoringEnabled,
  probePanelCollapsed,
  sshChannelUsage,
  setMonitoringEnabled,
  setContentTab,
  openPortForwardDialog,
}: AppProbePanelHostProps) {
  // 快照高频更新只驱动探针面板自身，不再触发整个工作区重渲染。
  const probeSnapshots = useSyncExternalStore(subscribeProbeSnapshots, getProbeSnapshots);

  const probeSessions = useMemo(() => sessions.filter((s) => !s.isSerial && !isUnsupportedMonitorSession(s) && (
    s.status === 'connected' || (s.status === 'closed' && monitoringEnabled[s.id || ''])
  )), [monitoringEnabled, sessions]);

  const shouldShowProbePanel = probeSessions.some((s) => s.id === activeSessionId);

  return (
    <div
      style={{
        width: '100%',
        height: '100%',
        position: 'relative',
        overflow: 'hidden',
        display: shouldShowProbePanel ? 'block' : 'none',
      }}
    >
      {probeSessions.map((s) => {
        const isPanelActive = !probePanelCollapsed && activeSessionId === s.id;
        return (
          <div
            key={`probe-panel-${s.id}`}
            style={{
              position: 'absolute',
              inset: 0,
              display: isPanelActive ? 'block' : 'none',
            }}
          >
            <ProbePanelItem
              session={s}
              isPanelActive={isPanelActive}
              enabled={!!monitoringEnabled[s.id || '']}
              snapshot={probeSnapshots[s.id || '']}
              channelUsage={sshChannelUsage[s.id || '']}
              setMonitoringEnabled={setMonitoringEnabled}
              setContentTab={setContentTab}
              openPortForwardDialog={openPortForwardDialog}
            />
          </div>
        );
      })}
    </div>
  );
}

export default memo(AppProbePanelHost);
