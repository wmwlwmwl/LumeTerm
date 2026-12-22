import { memo, useCallback, useMemo, useState, type Dispatch, type SetStateAction } from 'react';
import ProbePanel, { type ProbeSnapshot } from '../ProbePanel.tsx';
import { isUnsupportedMonitorSession, resolveSessionLiveTerminalId, type SessionLike, type WorkspaceContentTab } from '../../utils/sessionWorkspace.ts';
import type { SshChannelUsage } from '../../hooks/useSessionConnections.ts';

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
  setProbeSnapshots: Dispatch<SetStateAction<Record<string, ProbeSnapshot>>>;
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
  setProbeSnapshots,
  setMonitoringEnabled,
  setContentTab,
  openPortForwardDialog,
}: ProbePanelItemProps) {
  const sessionId = String(session.id || '');
  const liveTerminalId = resolveSessionLiveTerminalId(session) || sessionId;

  const handleSnapshot = useCallback((next: ProbeSnapshot) => {
    setProbeSnapshots((prev) => ({ ...prev, [sessionId]: next }));
  }, [sessionId, setProbeSnapshots]);
  const handleEnable = useCallback(() => {
    setMonitoringEnabled((prev) => ({ ...prev, [sessionId]: true }));
  }, [sessionId, setMonitoringEnabled]);
  const handleShowProcesses = useCallback(() => setContentTab('process'), [setContentTab]);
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
      onSnapshot={handleSnapshot}
      onEnable={handleEnable}
      onShowAllProcesses={handleShowProcesses}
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
  const [probeSnapshots, setProbeSnapshots] = useState<Record<string, ProbeSnapshot>>({});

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
              setProbeSnapshots={setProbeSnapshots}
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
