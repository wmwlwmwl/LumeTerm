import { lazy, Suspense, useCallback, useEffect } from 'react';
import { initializeGlobalAppearance } from './utils/globalAppearance.ts';
import AppTopbar from './components/AppTopbar.tsx';
import AppOverlays from './components/AppOverlays.tsx';
import AppMCPFloatingOverlay from './components/app/AppMCPFloatingOverlay.tsx';
import AppWorkspaceView from './components/app/AppWorkspaceView.tsx';
import WindowResizeBorders from './components/app/WindowResizeBorders.tsx';
import useAppOrchestrator from './hooks/useAppOrchestrator.ts';

const BigScreenPage = lazy(() => import('./components/bigscreen/BigScreenPage.tsx'));

export default function App() {
  useEffect(() => initializeGlobalAppearance(), []);
  const orchestrator = useAppOrchestrator();

  const handleBigScreenGoHome = useCallback(() => {
    orchestrator.bigScreen.close();
    orchestrator.sessionState.markWorkspaceRestoreNavigationOverride();
    orchestrator.sessionState.setActiveSessionId(null);
    orchestrator.sessionState.setActiveTerminalId(null);
  }, [orchestrator.bigScreen.close, orchestrator.sessionState]);

  const handleBigScreenToggleHideSensitive = useCallback(() => {
    orchestrator.preferences.setHideSensitive(!orchestrator.preferences.hideSensitive);
  }, [orchestrator.preferences.hideSensitive, orchestrator.preferences.setHideSensitive]);

  return (
    <div className="app-layout">
      <AppTopbar {...orchestrator.topbarProps} />
      <AppWorkspaceView orchestrator={orchestrator} />
      <AppOverlays {...orchestrator.overlaysProps} />
      <AppMCPFloatingOverlay {...orchestrator.mcpProps} />
      {orchestrator.bigScreen.visible && (
        <Suspense fallback={null}>
          <BigScreenPage
            visible
            servers={orchestrator.servers}
            sessions={orchestrator.sessionState.connectedSessions}
            hideSensitive={orchestrator.preferences.hideSensitive}
            onToggleHideSensitive={handleBigScreenToggleHideSensitive}
            onCloseWindow={orchestrator.sessionState.handleCloseWindow}
            onClose={orchestrator.bigScreen.close}
            onGoHome={handleBigScreenGoHome}
          />
        </Suspense>
      )}
      <WindowResizeBorders />
    </div>
  );
}
