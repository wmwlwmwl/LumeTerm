import { memo, useCallback, useMemo } from 'react';
import type React from 'react';
import { ChevronLeft, ChevronRight } from 'lucide-react';
import AIPanel from '../AIPanel.tsx';
import {
  buildAIWorkspaceTerminalPanelKey,
  resolveAIWorkspaceTerminalBindingByTerminalId,
  type SessionLike,
  type WorkspaceContentTab,
} from '../../utils/sessionWorkspace.ts';

type WorkspaceTerminal = { id: string; label?: string };

export interface AppAIPanelHostProps {
  sessions: SessionLike[];
  activeSessionId: string | null;
  activeTerminalId: string | null;
  aiPanelWidth: number;
  showAIPanel: boolean;
  isActiveSessionConnected: boolean;
  collapseDragIntent: unknown;
  probePanelPosition: 'left' | 'right';
  getEffectiveTerminals: (s: SessionLike) => WorkspaceTerminal[];
  addToast: (message: string | Error, type?: string, duration?: number) => number;
  setActiveAIWorkspaceTabs: React.Dispatch<React.SetStateAction<Record<string, string>>>;
  sessionsRef: React.RefObject<SessionLike[]>;
  markWorkspaceRestoreNavigationOverride: () => void;
  setAIPanelVisibility: (visible: boolean) => void;
  setActiveSessionId: (id: string | null) => void;
  setActiveTerminalId: (id: string | null) => void;
  setContentTab: (tab: WorkspaceContentTab) => void;
}

interface AIPanelItemProps {
  session: SessionLike;
  terminal: WorkspaceTerminal;
  sessionTerminals: WorkspaceTerminal[];
  isPanelActive: boolean;
  side: 'left' | 'right';
  addToast: (message: string | Error, type?: string, duration?: number) => number;
  setActiveAIWorkspaceTabs: React.Dispatch<React.SetStateAction<Record<string, string>>>;
  sessionsRef: React.RefObject<SessionLike[]>;
  markWorkspaceRestoreNavigationOverride: () => void;
  setAIPanelVisibility: (visible: boolean) => void;
  setActiveSessionId: (id: string | null) => void;
  setActiveTerminalId: (id: string | null) => void;
  setContentTab: (tab: WorkspaceContentTab) => void;
}

const AIPanelItem = memo(function AIPanelItem({
  session,
  terminal,
  sessionTerminals,
  isPanelActive,
  side,
  addToast,
  setActiveAIWorkspaceTabs,
  sessionsRef,
  markWorkspaceRestoreNavigationOverride,
  setAIPanelVisibility,
  setActiveSessionId,
  setActiveTerminalId,
  setContentTab,
}: AIPanelItemProps) {
  const sessionId = String(session.id || '');
  const sessionLabel = String(session.serverName || session.name || session.label || session.host || session.id || '');
  const terminalLabel = String(terminal.label || terminal.id || '');

  const handleActiveTabChange = useCallback((tabId: string) => {
    const panelKey = buildAIWorkspaceTerminalPanelKey(sessionId, terminal.id);
    if (!panelKey) return;
    setActiveAIWorkspaceTabs((prev) => (
      prev[panelKey] === tabId ? prev : { ...prev, [panelKey]: tabId }
    ));
  }, [sessionId, terminal.id, setActiveAIWorkspaceTabs]);

  const handleActivateWorkspaceTab = useCallback((targetTerminalId: string, tabId: string) => {
    const binding = resolveAIWorkspaceTerminalBindingByTerminalId(sessionsRef.current, targetTerminalId);
    if (!binding) return;
    markWorkspaceRestoreNavigationOverride();
    setAIPanelVisibility(true);
    setActiveSessionId(binding.sessionId);
    setActiveTerminalId(binding.terminalId);
    setContentTab('terminal');
    const targetPanelKey = buildAIWorkspaceTerminalPanelKey(binding.sessionId, binding.terminalId);
    if (targetPanelKey) {
      setActiveAIWorkspaceTabs((prev) => (
        prev[targetPanelKey] === tabId ? prev : { ...prev, [targetPanelKey]: tabId }
      ));
    }
  }, [
    sessionsRef,
    markWorkspaceRestoreNavigationOverride,
    setAIPanelVisibility,
    setActiveSessionId,
    setActiveTerminalId,
    setContentTab,
    setActiveAIWorkspaceTabs,
  ]);

  return (
    <AIPanel
      width="100%"
      side={side}
      sessionId={sessionId}
      terminalId={terminal.id}
      sessionLabel={sessionLabel}
      terminalLabel={terminalLabel}
      isPanelVisible={isPanelActive}
      sessionTerminals={sessionTerminals}
      addToast={addToast}
      onActiveTabChange={handleActiveTabChange}
      onActivateWorkspaceTab={handleActivateWorkspaceTab}
    />
  );
});

function AppAIPanelHost({
  sessions,
  activeSessionId,
  activeTerminalId,
  aiPanelWidth,
  showAIPanel,
  isActiveSessionConnected,
  collapseDragIntent,
  probePanelPosition,
  getEffectiveTerminals,
  addToast,
  setActiveAIWorkspaceTabs,
  sessionsRef,
  markWorkspaceRestoreNavigationOverride,
  setAIPanelVisibility,
  setActiveSessionId,
  setActiveTerminalId,
  setContentTab,
}: AppAIPanelHostProps) {
  const aiKeepAliveSessions = useMemo(() => sessions.filter((s) => (
    s.status === 'connected'
    || s.status === 'connecting'
    || s.status === 'closed'
    || s.status === 'error'
  )), [sessions]);

  if (aiKeepAliveSessions.length === 0) return null;

  return (
    <div
      style={{
        width: aiPanelWidth,
        minWidth: 0,
        maxWidth: '100%',
        height: '100%',
        display: showAIPanel && isActiveSessionConnected ? 'flex' : 'none',
        flexShrink: 1,
        position: 'relative',
        overflow: 'hidden',
      }}
    >
      {collapseDragIntent === 'ai' && isActiveSessionConnected && (
        <div
          className={`panel-collapse-armed-zone panel-collapse-armed-zone-vertical ${probePanelPosition === 'left' ? 'panel-collapse-armed-zone-left' : 'panel-collapse-armed-zone-right'}`}
        >
          {probePanelPosition === 'left' ? <ChevronRight size={14} /> : <ChevronLeft size={14} />}
        </div>
      )}
      {aiKeepAliveSessions.flatMap((s) => {
        const terminals = getEffectiveTerminals(s);
        return terminals.map((terminal) => {
          const isPanelActive =
            showAIPanel
            && isActiveSessionConnected
            && activeSessionId === s.id
            && activeTerminalId === terminal.id;

          return (
            <div
              key={`ai-panel-${s.id}-${terminal.id}`}
              style={{
                position: 'absolute',
                inset: 0,
                display: isPanelActive ? 'flex' : 'none',
              }}
            >
              <AIPanelItem
                session={s}
                terminal={terminal}
                sessionTerminals={terminals}
                isPanelActive={isPanelActive}
                side={probePanelPosition}
                addToast={addToast}
                setActiveAIWorkspaceTabs={setActiveAIWorkspaceTabs}
                sessionsRef={sessionsRef}
                markWorkspaceRestoreNavigationOverride={markWorkspaceRestoreNavigationOverride}
                setAIPanelVisibility={setAIPanelVisibility}
                setActiveSessionId={setActiveSessionId}
                setActiveTerminalId={setActiveTerminalId}
                setContentTab={setContentTab}
              />
            </div>
          );
        });
      })}
    </div>
  );
}

export default memo(AppAIPanelHost);
