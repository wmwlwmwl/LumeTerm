import { useMemo, type Dispatch, type SetStateAction } from 'react';
import ProbePanel, { type ProbeSnapshot } from '../ProbePanel.tsx';
import { isUnsupportedMonitorSession, resolveSessionLiveTerminalId, type SessionLike, type WorkspaceContentTab } from '../../utils/sessionWorkspace.ts';
import type { SshChannelUsage } from '../../hooks/useSessionConnections.ts';

export interface AppProbePanelHostProps {
  sessions: SessionLike[];
  activeSessionId: string | null;
  monitoringEnabled: Record<string, boolean>;
  probeSnapshots: Record<string, ProbeSnapshot>;
  probePanelCollapsed: boolean;
  sshChannelUsage: Record<string, SshChannelUsage>;
  setProbeSnapshots: Dispatch<SetStateAction<Record<string, ProbeSnapshot>>>;
  setMonitoringEnabled: Dispatch<SetStateAction<Record<string, boolean>>>;
  setContentTab: Dispatch<SetStateAction<WorkspaceContentTab>>;
  openPortForwardDialog: (sessionId: string, initialMapping?: unknown, initialTab?: string) => void;
  openNewTerminal: (sessionId: string, options?: { initialCommand?: string; label?: string }) => Promise<void>;
  addToast: (message: string | Error, type?: string, duration?: number) => number;
}

export default function AppProbePanelHost({
  sessions,
  activeSessionId,
  monitoringEnabled,
  probeSnapshots,
  probePanelCollapsed,
  sshChannelUsage,
  setProbeSnapshots,
  setMonitoringEnabled,
  setContentTab,
  openPortForwardDialog,
  openNewTerminal,
  addToast,
}: AppProbePanelHostProps) {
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
        // 根终端被单独关闭后 session.id 不再是后端存活终端，改用会话内仍存活的终端
        const liveTerminalId = resolveSessionLiveTerminalId(s) || String(s.id || '');
        return (
          <div
            key={`probe-panel-${s.id}`}
            style={{
              position: 'absolute',
              inset: 0,
              display: isPanelActive ? 'block' : 'none',
            }}
          >
            <ProbePanel
              sessionId={liveTerminalId}
              serverId={String(s.serverId || s.id || '')}
              host={String(s.host || '')}
              isConnected={s.status === 'connected'}
              enabled={!!monitoringEnabled[s.id || '']}
              active={isPanelActive && s.status === 'connected'}
              snapshot={probeSnapshots[s.id || '']}
              channelUsage={sshChannelUsage[s.id || '']}
              onSnapshot={(snapshot: ProbeSnapshot) => setProbeSnapshots(prev => ({ ...prev, [s.id || '']: snapshot }))}
              onEnable={() => setMonitoringEnabled(prev => ({ ...prev, [s.id || '']: true }))}
              onShowAllProcesses={() => setContentTab('process')}
              onShowNetworkDetails={() => setContentTab('network')}
              onOpenPortForward={() => openPortForwardDialog(liveTerminalId, null, 'new')}
              onOpenContainerTerminal={(containerId, containerName, shell) => {
                void openNewTerminal(String(s.id || ''), {
                  initialCommand: `docker exec -it ${containerId} ${shell}`,
                  label: `Docker: ${containerName}`,
                });
              }}
              addToast={addToast}
            />
          </div>
        );
      })}
    </div>
  );
}
