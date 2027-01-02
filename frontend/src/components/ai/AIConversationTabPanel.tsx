import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Loader2 } from 'lucide-react'
import { useTranslation, getLanguage } from '../../i18n.ts'
import { Z } from '../../constants/zIndex'
import AIPanelHeader from './AIPanelHeader.tsx'
import { AIChatSessionStatusBar, AIChatTurnRequestMetrics } from './AIChatStatusMetrics.tsx'
import { collectAIChatModelIdentities, getAIChatModelIdentityKey, resolveAIChatMessageModelIdentity } from './aiChatStatusMetrics.ts'
import { getAIModelContextWindow } from './aiProviderBridge.ts'
import { normalizeAIConversationTaskSettings } from './aiConversationBridge.ts'
import { buildAIChatContextProfileKey, buildAIChatMCPPromptSignature } from './aiChatContextTokensHint.ts'
import { useAIChatStreamEvents } from './useAIChatStreamEvents.ts'
import { useAIPanelCoreState } from './useAIPanelCoreState.ts'
import { useAIPanelSettingsState } from './useAIPanelSettingsState.ts'
import { useAIGlobalSearch } from './useAIGlobalSearch.ts'
import { useAIConversationSearch } from './useAIConversationSearch.ts'
import { useAIConversationOrganizer } from './useAIConversationOrganizer.ts'
import { useAIConversationHome } from './useAIConversationHome.ts'
import { useAIAutoApprovalSettings } from './useAIAutoApprovalSettings.ts'
import { useAIChatRequests } from './useAIChatRequests.ts'
import { useAIChatActions } from './useAIChatActions.ts'
import { renderAIHomeView } from './AIHomeView.tsx'
import { renderAIConversationStage } from './AIConversationStage.tsx'
import { renderAIComposerSection, renderAISettingsOverlaySection } from './AIConversationPanelSections.tsx'
import { AIWorkspaceTabProvider } from './aiWorkspaceTabContext.ts'
import { subscribeAIWorkspaceTabGroups } from '../../utils/aiWorkspaceTabs.ts'
import type { AIPanelProps } from './aiChatLogic.ts'
import type { ConversationSummary } from './aiConversationSummary.ts'
// ============================================================
// AIConversationTabPanel：单个工作区标签页的对话面板（外壳见 ../../AIPanel.tsx）。
// ============================================================
// ============================================================
const MAX_MODEL_CONTEXT_WINDOW_RETRIES = 2

export function AIConversationTabPanel({ width, side, terminalId = 'global', sessionId = '', sessionTerminals = [], workspaceTabId = '', isHomeView = false, isWorkspaceTabActive = true, isActiveTab = true, showComposer = true, initialConversationId = '', tabBar = null, onGoHomeRequested, onOpenConversationRequested, onWorkspaceTabDisplaySettingsChange, onWorkspaceTabStateChange, addToast }: AIPanelProps) {
  const { t } = useTranslation()
  const [conversationList, setConversationList] = useState<ConversationSummary[]>([])
  useEffect(() => subscribeAIWorkspaceTabGroups(() => setConversationList((current) => [...current])), [])
  const {
    panelInstanceKey, terminalPanelsRef, deletedConversationIdsRef, isReturningHomeRef,
    conversationLoadRequestRef, panelMountedRef, tokenLedgerRef, sendPerfMetricsRef,
    pendingConversationId, setPendingConversationId, pendingConversationIdRef, composerStateRef,
    composerInputValue, setComposerInputValue, composerImages, setComposerImages,
    composerEditState, setComposerEditState, resetComposerEditState,
    conversationScrollSignal, requestConversationSmoothScrollToBottom, clearRestorePreview,
    panelState, activeConversation, normalizedInitialConversationId, isConversationLoading,
    activeConversationRelationType, activeConversationArchived, isThemeTuningConversation,
    runtimePhase, isStreaming, isAwaitingToolApproval, isToolRunning,
    isAwaitingCommandAction, isAwaitingTerminalAssignment, isQueueBlocked,
    setPanelState, truncateConversationAfterMessage, invalidateAIConversationTokenLedger,
    rebuildAIConversationTokenLedger, saveConversationSnapshot, appendConversationMessages,
  } = useAIPanelCoreState({ terminalId, sessionId, workspaceTabId, initialConversationId, isActiveTab, onWorkspaceTabStateChange, setConversationList })

  const {
    globalSearchOpen, globalSearchQuery, setGlobalSearchQuery, globalSearchLoading,
    globalSearchResults, globalSearchInputRef, resetGlobalSearchState, normalizedGlobalSearchQuery, handleOpenGlobalSearch,
  } = useAIGlobalSearch({ panelMountedRef })

  const {
    conversationSearchOpen, conversationSearchQuery, setConversationSearchQuery,
    conversationSearchIndex, conversationSearchInputRef,
    resetConversationSearchState, conversationSearchResults,
    locateConversationMessage, handleOpenConversationSearch, handleCycleConversationSearchResult,
  } = useAIConversationSearch({ sessionId, terminalId, workspaceTabId, panelState, activeConversation })

  const {
    mcpInfo, mcpClientServers, mcpClientGlobalConfigPath, mcpClientGlobalConfigText, mcpEmbeddedFirecrawlApiKey,
    showSettingsPanel, setShowSettingsPanel, popupDismissVersion, setPopupDismissVersion,
    activeSettingsTab, setActiveSettingsTab, tasksDirMigrating, setTasksDirMigrating,
    temporarySessionEnabled, setTemporarySessionEnabled, themeToolPreview: _themeToolPreview, setThemeToolPreview,
    globalAISettings, setGlobalAISettings, terminalOutputLineLimit, terminalOutputCharacterLimit,
    providerBalanceRefreshSignal, setProviderBalanceRefreshSignal, refreshMCPServerInfo,
    refreshMCPOutputCompressionSettings, showAlert, playAISound, requestDeleteConfirmation,
    normalizedGlobalAISettings, handleSaveAIPanelGlobalSettings, handleSaveMCPGlobalServer, handleSaveMCPEmbeddedFirecrawlApiKey,
    handleReloadMCPGlobalServers, handleDeleteMCPGlobalServer, handleRestartMCPClientServer,
    handleToggleMCPClientServer, handleToggleMCPClientServerDisabledForPrompts, handleToggleMCPClientServerToolDisabledForPrompts,
    handleUpdateMCPClientServerTimeout, handleToggleAiTerminalIsolation,
    handleToggleConfirmDelete, handleToggleSettingsPanel, handleTerminalOutputLineLimitChange,
    handleTerminalOutputCharacterLimitChange,
  } = useAIPanelSettingsState({ t, isWorkspaceTabActive, panelMountedRef, activeConversation, resetGlobalSearchState, resetConversationSearchState })
  useEffect(() => {
    if (!globalAISettings) {
      return
    }
    onWorkspaceTabDisplaySettingsChange?.(normalizedGlobalAISettings.aiWorkspaceTabNumbersOnly === true)
  }, [globalAISettings, normalizedGlobalAISettings.aiWorkspaceTabNumbersOnly, onWorkspaceTabDisplaySettingsChange])

  const {
    aiProviderState, setAIProviderState,
    terminalLabelMap, enrichAIChatCommandMessage,
    availableAIProviders,
    resolveAvailableProviderId, buildConversationWithProviderId,
    resolveAIRequestModelMeta, effectiveProviderId,
    handleOpenConversationDiff, handleGoHome,
    handleOpenConversation, handleRestoreConversationBackup, handleOpenConversationFolder,
    handleRenameConversationTitle, handleSelectGlobalSearchResult, handleDeleteConversation,
    refreshConversationList, handleProviderChange,
  } = useAIConversationHome({
    t, addToast, terminalId, sessionId, workspaceTabId, initialConversationId, isWorkspaceTabActive, sessionTerminals,
    onGoHomeRequested, onOpenConversationRequested, panelInstanceKey, panelState, activeConversation,
    pendingConversationId, setPendingConversationId, setPanelState, setComposerEditState, setComposerInputValue, setComposerImages, terminalPanelsRef,
    deletedConversationIdsRef, isReturningHomeRef, conversationLoadRequestRef, panelMountedRef, tokenLedgerRef,
    rebuildAIConversationTokenLedger, saveConversationSnapshot, clearRestorePreview, resetComposerEditState,
    setThemeToolPreview, setShowSettingsPanel, setPopupDismissVersion, showAlert, refreshMCPServerInfo,
    refreshMCPOutputCompressionSettings, globalAISettings, setGlobalAISettings, conversationList, setConversationList,
    resetGlobalSearchState, resetConversationSearchState, locateConversationMessage, requestDeleteConfirmation,
  })

  const aiWorkspaceTabContextValue = useMemo(() => ({
    sessionId: sessionId || '',
    terminalId: terminalId || '',
    tabId: workspaceTabId || '',
    active: isWorkspaceTabActive,
  }), [sessionId, terminalId, workspaceTabId, isWorkspaceTabActive])

  const effectiveAutoApprovalSettings = useMemo(() => {
    if (!activeConversation) {
      return normalizedGlobalAISettings
    }
    const normalizedTaskSettings = normalizeAIConversationTaskSettings(activeConversation.settings)
    return {
      ...normalizedTaskSettings,
      allowedCommands: normalizedGlobalAISettings.allowedCommands,
      deniedCommands: normalizedGlobalAISettings.deniedCommands,
    }
  }, [activeConversation, normalizedGlobalAISettings])
  const effectiveAutoApprovalEnabled = effectiveAutoApprovalSettings.autoApprovalEnabled
  const shouldPersistProviderSelection = !activeConversation
  const approvalButtonOrder = normalizedGlobalAISettings.approvalButtonOrder
  const commandActionButtonOrder = normalizedGlobalAISettings.commandActionButtonOrder
  const messageNavEnabled = normalizedGlobalAISettings.messageNavEnabled !== false
  const shouldLockAssistantCollaboration = Boolean(effectiveAutoApprovalSettings.alwaysAllowFollowupQuestions)
  const collaborationLocked = Boolean(panelState.collaborationLocked) && Boolean(activeConversation)
  const collaborationActive = Boolean(panelState.collaborationActive)
  const isSummarySubtaskCollaborationActive = collaborationActive && panelState.collaborationMode === 'summary_subtask'
  const isArchivedAgentConversation = activeConversationArchived && activeConversationRelationType === 'agent'
  const canQuickCondenseConversation = Boolean(activeConversation) && runtimePhase === 'ready' && !panelState.isCondensingContext && !isArchivedAgentConversation
  const canSummaryCondenseConversation = Boolean(activeConversation) && runtimePhase === 'ready' && !panelState.isCondensingContext
  const composerInteractionLocked = isConversationLoading || (isArchivedAgentConversation && !isSummarySubtaskCollaborationActive)
  const composerInteractionLockedLabel = isConversationLoading
    ? t('加载中...')
    : t('当前子代理任务已归档,仅可摘要压缩创建新的子阶段任务')
  const collaborationFollowupInteractionLocked = collaborationLocked && collaborationActive && panelState.collaborationMode === 'followup'
  const showAssistantCollaborationActiveImage = !isConversationLoading && collaborationActive && Boolean(activeConversation)
  const toolResumeAvailable = Boolean(activeConversation)
    && !isArchivedAgentConversation
    && panelState.requestPhase === 'idle'
    && runtimePhase === 'ready'
    && !panelState.queuedSubmission
    && !panelState.isFlushingQueuedSubmission
    && !collaborationActive
    && !panelState.isCondensingContext
    && (!panelState.lastTurnBusinessMessageKind || (panelState.lastTurnBusinessMessageKind !== 'completion' && panelState.lastTurnBusinessMessageKind !== 'followup'))

  const {
    conversationOrganizer, conversationFilter, setConversationFilter,
    conversationSelectionMode, setConversationSelectionMode, selectedConversationIds,
    moveToGroupOpen, setMoveToGroupOpen, editingConversationGroupId,
    editingConversationGroupName, setEditingConversationGroupName, draggingConversationGroupId,
    dragOverConversationGroupId, setDraggingConversationGroupId, setDragOverConversationGroupId,
    conversationGroupRenameInputRef,
    handleMakeConversationPermanent, handleCreateConversationGroup, beginRenameConversationGroup,
    cancelRenameConversationGroup, commitRenameConversationGroup, reorderConversationGroup,
    showSystemGroupRenameUnsupported, handleDeleteConversationGroup, toggleConversationSelection,
    clearConversationSelection, handleMoveSelectedConversations, handleSetSelectedArchived,
    handleDeleteSelectedConversations,
  } = useAIConversationOrganizer({
    t, addToast, showAlert, requestDeleteConfirmation, isWorkspaceTabActive,
    refreshConversationList, handleOpenConversation, setConversationList,
  })

  const {
    handlePatchAutoApprovalSettings, handleCollaborationExtraPromptChange,
    handleCollaborationPromptPresetsChange,
  } = useAIAutoApprovalSettings({ activeConversation, globalAISettings, normalizedGlobalAISettings, panelState, panelInstanceKey, saveConversationSnapshot, setPanelState, setGlobalAISettings, setComposerInputValue })

  const {
    handleSendMessage, handleConversationUserMessage, handleComposerSendMessage,
    handleRetryUserMessage, handleRetryAssistantMessage, handleEditUserMessage, handleDeleteMessage,
    handleCondenseContext, runAIConversationSummarySubtaskFlow,
    handleCondenseContextFullSummary, resumeAIChatFromConversation,
  } = useAIChatRequests({
    t, terminalId, sessionId, workspaceTabId, isWorkspaceTabActive, activeConversation,
    panelState, panelInstanceKey, terminalPanelsRef, sendPerfMetricsRef, setPanelState,
    setConversationList, setAIProviderState, setGlobalAISettings, setComposerEditState,
    setComposerInputValue, setComposerImages, resetComposerEditState,
    requestConversationSmoothScrollToBottom, clearRestorePreview, truncateConversationAfterMessage,
    saveConversationSnapshot, appendConversationMessages, tokenLedgerRef, rebuildAIConversationTokenLedger, showAlert, requestDeleteConfirmation,
    resolveAvailableProviderId, buildConversationWithProviderId, resolveAIRequestModelMeta,
    setThemeToolPreview, globalAISettings, normalizedGlobalAISettings, aiProviderState,
    availableAIProviders, composerEditState, composerImages, temporarySessionEnabled,
    isQueueBlocked, isArchivedAgentConversation, runtimePhase, effectiveProviderId,
    effectiveAutoApprovalEnabled, shouldLockAssistantCollaboration,
    collaborationFollowupInteractionLocked, terminalOutputLineLimit, terminalOutputCharacterLimit,
    onWorkspaceTabStateChange, conversationLoadRequestRef, pendingConversationIdRef, composerStateRef,
  })

  useAIChatStreamEvents({
    terminalId,
    sessionId,
    workspaceTabId,
    panelInstanceKey,
    terminalPanelsRef,
    shouldLockAssistantCollaboration,
    activeConversation,
    panelState,
    setPanelState,
    enrichAIChatCommandMessage,
    playAISound,
    rebuildAIConversationTokenLedger,
    saveConversationSnapshot,
    resumeAIChatFromConversation,
    runAIConversationSummarySubtaskFlow,
    setThemeToolPreview,
    setConversationList,
    setComposerInputValue,
    setComposerImages,
    setProviderBalanceRefreshSignal,
  })


  const {
    handleCancelMessage, handleStopAndResumeMessage, handleResumeTask, handleApproveTools,
    handleRejectTools, handleContinueTool, handleTerminateTool, handlePreviewRestore,
    handlePreviewDiff, handleApplyRestore, handleRestoreToHere, handleReapplyRestore, handleListCommandTerminalCandidates,
    handleAssignToolTerminal, handleToggleSkipNextAutomaticRequest, handleInterruptCollaboration,
    handleCancelQueuedSubmission,
  } = useAIChatActions({
    addToast, terminalId, workspaceTabId, activeConversation, panelState, panelInstanceKey,
    terminalPanelsRef, panelMountedRef, setPanelState, showAlert, clearRestorePreview,
    terminalLabelMap, isQueueBlocked, handleSendMessage, handleRetryAssistantMessage,
    resumeAIChatFromConversation, normalizedGlobalAISettings,
  })


  // ponytail: mcpInfo.transport 是 MCP 协议层名称（streamable-http），
  // 客户端配置文件（如 ~/.claude.json）期望的 type 值为 "http"，这里做映射。
  // 仅 streamable-http 需要转换，其他值（如 sse、stdio）保持原样。
  const mcpConfigType = mcpInfo.transport === 'streamable-http' ? 'http' : (mcpInfo.transport || 'http')
  const configText = `"lumeterm": {
  "type": "${mcpConfigType}",
  "url": "${mcpInfo.url || ''}",
  "oauth": false,
  "alwaysAllow": [],
  "disabled": false,
  "timeout": 0,
  "disabledForPrompts": false
}`
  const configRows = Math.max(configText.split('\n').length, 1)
  const requestModelMeta = resolveAIRequestModelMeta(effectiveProviderId) as { requestModelName?: unknown; requestProviderType?: unknown }
  const requestProviderType = typeof requestModelMeta.requestProviderType === 'string' && requestModelMeta.requestProviderType.trim()
    ? requestModelMeta.requestProviderType.trim()
    : 'Compatible'
  const requestModelName = typeof requestModelMeta.requestModelName === 'string' ? requestModelMeta.requestModelName.trim() : ''
  const contextWindowKey = `${requestProviderType}\u0000${requestModelName}`
  const requestProfileKey = useMemo(() => {
    const effectiveProvider = availableAIProviders.find((item) => item?.id === effectiveProviderId) || null
    return buildAIChatContextProfileKey(effectiveProvider)
  }, [availableAIProviders, effectiveProviderId])
  const previousRequestProfileKeyRef = useRef(requestProfileKey)
  useEffect(() => {
    const profileChanged = previousRequestProfileKeyRef.current !== requestProfileKey
    previousRequestProfileKeyRef.current = requestProfileKey
    if (profileChanged) {
      invalidateAIConversationTokenLedger()
    }
    if (!profileChanged || !requestProfileKey || !activeConversation?.id) {
      return
    }
    void rebuildAIConversationTokenLedger(activeConversation, panelInstanceKey)
  }, [activeConversation, invalidateAIConversationTokenLedger, panelInstanceKey, rebuildAIConversationTokenLedger, requestProfileKey])
  const systemPromptPresetsSignature = useMemo(() => JSON.stringify(Array.isArray(globalAISettings?.systemPromptPresets) ? globalAISettings.systemPromptPresets : []), [globalAISettings])
  const previousSystemPromptPresetsSignatureRef = useRef(systemPromptPresetsSignature)
  useEffect(() => {
    if (previousSystemPromptPresetsSignatureRef.current === systemPromptPresetsSignature) {
      return
    }
    previousSystemPromptPresetsSignatureRef.current = systemPromptPresetsSignature
    invalidateAIConversationTokenLedger()
    if (activeConversation?.id) {
      void rebuildAIConversationTokenLedger(activeConversation, panelInstanceKey)
    }
  }, [activeConversation, invalidateAIConversationTokenLedger, panelInstanceKey, rebuildAIConversationTokenLedger, systemPromptPresetsSignature])
  const mcpPromptSignature = useMemo(() => buildAIChatMCPPromptSignature(mcpClientServers), [mcpClientServers])
  const previousMCPPromptSignatureRef = useRef(mcpPromptSignature)
  useEffect(() => {
    if (previousMCPPromptSignatureRef.current === mcpPromptSignature) {
      return
    }
    previousMCPPromptSignatureRef.current = mcpPromptSignature
    invalidateAIConversationTokenLedger()
    if (activeConversation?.id) {
      void rebuildAIConversationTokenLedger(activeConversation, panelInstanceKey)
    }
  }, [activeConversation, invalidateAIConversationTokenLedger, mcpPromptSignature, panelInstanceKey, rebuildAIConversationTokenLedger])
  const [contextWindowState, setContextWindowState] = useState<{ key: string; value: number }>({ key: '', value: 0 })
  useEffect(() => {
    let cancelled = false
    void getAIModelContextWindow(requestProviderType, requestModelName)
      .then((value) => {
        if (!cancelled) {
          setContextWindowState({ key: contextWindowKey, value })
        }
      })
      .catch(() => {
        if (!cancelled) {
          setContextWindowState({ key: contextWindowKey, value: 0 })
        }
      })
    return () => {
      cancelled = true
    }
  }, [contextWindowKey, requestModelName, requestProviderType])
  const contextWindow = contextWindowState.key === contextWindowKey ? contextWindowState.value : 0
  const modelIdentities = useMemo(() => collectAIChatModelIdentities(panelState.messages), [panelState.messages])
  const [modelContextWindows, setModelContextWindows] = useState<Record<string, number>>({})
  const requestedContextWindowKeysRef = useRef<Set<string>>(new Set())
  const contextWindowFailureCountsRef = useRef<Map<string, number>>(new Map())
  const [contextWindowRetryTick, setContextWindowRetryTick] = useState(0)
  useEffect(() => {
    for (const identity of modelIdentities) {
      const key = getAIChatModelIdentityKey(identity)
      if (requestedContextWindowKeysRef.current.has(key)) {
        continue
      }
      const failureCount = contextWindowFailureCountsRef.current.get(key) ?? 0
      if (failureCount > MAX_MODEL_CONTEXT_WINDOW_RETRIES) {
        continue
      }
      requestedContextWindowKeysRef.current.add(key)
      void getAIModelContextWindow(identity.providerType, identity.modelName)
        .then((value) => {
          setModelContextWindows((prev) => ({ ...prev, [key]: value }))
        })
        .catch(() => {
          requestedContextWindowKeysRef.current.delete(key)
          const nextFailureCount = failureCount + 1
          contextWindowFailureCountsRef.current.set(key, nextFailureCount)
          if (nextFailureCount <= MAX_MODEL_CONTEXT_WINDOW_RETRIES) {
            setContextWindowRetryTick((tick) => tick + 1)
          }
        })
    }
  }, [contextWindowRetryTick, modelIdentities])
  const panelStateRef = useRef(panelState)
  panelStateRef.current = panelState
  const resolveMessageContextWindow = useCallback((assistantId: string) => {
    const latestMessages = panelStateRef.current.messages
    const targetMessage = Array.isArray(latestMessages)
      ? latestMessages.find((message) => message?.kind === 'assistant' && message.id === assistantId)
      : undefined
    const storedContextWindow = Number(targetMessage?.extra?.requestContextWindow)
    if (Number.isFinite(storedContextWindow) && storedContextWindow > 0) {
      return storedContextWindow
    }
    const identity = resolveAIChatMessageModelIdentity(latestMessages, assistantId)
    if (!identity) {
      return 0
    }
    if (identity.providerType === requestProviderType && identity.modelName === requestModelName) {
      return contextWindow || modelContextWindows[getAIChatModelIdentityKey(identity)] || 0
    }
    return modelContextWindows[getAIChatModelIdentityKey(identity)] ?? 0
  }, [contextWindow, modelContextWindows, requestModelName, requestProviderType])
  const latestAssistantId = useMemo(() => {
    const list = Array.isArray(panelState.messages) ? panelState.messages : []
    for (let index = list.length - 1; index >= 0; index -= 1) {
      if (list[index]?.kind === 'assistant') {
        return list[index].id
      }
    }
    return ''
  }, [panelState.messages])
  // 每条 assistant 消息下面只挂单请求指标（首字 / 耗时 / tok/s）；会话累计指标固定在面板底部
  const renderConversationStatusMetrics = useCallback((assistantId: string) => {
    return <AIChatTurnRequestMetrics assistantId={assistantId} messages={panelStateRef.current.messages} />
  }, [])

  const renderedConversationList = useMemo(() => renderAIHomeView({ t, side, conversationList, conversationOrganizer, conversationFilter, setConversationFilter, conversationSelectionMode, setConversationSelectionMode, selectedConversationIds, moveToGroupOpen, setMoveToGroupOpen, editingConversationGroupId, editingConversationGroupName, setEditingConversationGroupName, draggingConversationGroupId, dragOverConversationGroupId, setDraggingConversationGroupId, setDragOverConversationGroupId, panelState, globalSearchOpen, globalSearchQuery, setGlobalSearchQuery, normalizedGlobalSearchQuery, globalSearchLoading, globalSearchResults, globalSearchInputRef, conversationGroupRenameInputRef, resetGlobalSearchState, handleOpenGlobalSearch, handleSelectGlobalSearchResult, toggleConversationSelection, clearConversationSelection, handleOpenConversation, handleMakeConversationPermanent, handleOpenConversationFolder, handleRenameConversationTitle, handleDeleteConversation, handleCreateConversationGroup, beginRenameConversationGroup, cancelRenameConversationGroup, commitRenameConversationGroup, reorderConversationGroup, showSystemGroupRenameUnsupported, handleDeleteConversationGroup, handleMoveSelectedConversations, handleSetSelectedArchived, handleDeleteSelectedConversations }), [beginRenameConversationGroup, cancelRenameConversationGroup, clearConversationSelection, commitRenameConversationGroup, conversationFilter, conversationList, conversationOrganizer, conversationSelectionMode, dragOverConversationGroupId, draggingConversationGroupId, editingConversationGroupId, editingConversationGroupName, getLanguage, globalSearchLoading, globalSearchOpen, globalSearchQuery, globalSearchResults, handleCreateConversationGroup, handleDeleteConversation, handleDeleteConversationGroup, handleDeleteSelectedConversations, handleMakeConversationPermanent, handleMoveSelectedConversations, handleOpenConversation, handleOpenConversationFolder, handleOpenGlobalSearch, handleSelectGlobalSearchResult, handleSetSelectedArchived, moveToGroupOpen, normalizedGlobalSearchQuery, panelState.activeConversationId, reorderConversationGroup, resetGlobalSearchState, selectedConversationIds, showSystemGroupRenameUnsupported, side, t, toggleConversationSelection])

  return (
    <AIWorkspaceTabProvider value={aiWorkspaceTabContextValue}>
      <div
        data-ai-panel-root="true"
        style={{
          width: width || '100%',
          minWidth: 0,
          maxWidth: '100%',
          height: '100%',
          minHeight: 0,
          background: 'var(--surface-raised)',
          flexShrink: 1,
          borderRight: side === 'right' ? '1px solid var(--border)' : 'none',
          borderLeft: side === 'left' ? '1px solid var(--border)' : 'none',
          display: 'flex',
          flexDirection: 'column',
          boxSizing: 'border-box',
          overflow: 'hidden',
          position: 'relative',
          fontFamily: 'var(--font-ai-panel)',
        }}
      >
      {tasksDirMigrating ? (
        <div className="absolute inset-0 bg-scrim/85 backdrop-blur-[3px] flex flex-col items-center justify-center gap-3" style={{ zIndex: Z.SETTINGS }}>
          <Loader2 size={36} className="animate-[spin_1s_linear_infinite] text-accent" />
          <div className="text-md font-semibold text-primary">{t('正在迁移对话数据...')}</div>
          <div className="text-sm text-tertiary">{t('迁移期间请勿使用 AI 对话')}</div>
        </div>
      ) : null}
      <AIPanelHeader
        showSettingsPanel={showSettingsPanel}
        onToggleSettings={handleToggleSettingsPanel}
        onGoHome={handleGoHome}
        showContextTokens={Boolean(activeConversation) && !isConversationLoading}
        contextTokens={panelState.contextTokens}
        apiMessageCount={Array.isArray(panelState.apiMessages) ? panelState.apiMessages.length : 0}
        isCondensingContext={Boolean(panelState.isCondensingContext)}
        canCondenseContext={canQuickCondenseConversation || canSummaryCondenseConversation}
        canQuickCondenseContext={canQuickCondenseConversation}
        canSummaryCondenseContext={canSummaryCondenseConversation}
        onCondenseContext={handleCondenseContext}
        onCondenseContextFullSummary={handleCondenseContextFullSummary}
        fullSummaryCondenseAvailable={true}
        showConversationActions={Boolean(activeConversation) && !isConversationLoading}
        conversationSearchOpen={conversationSearchOpen}
        onOpenConversationSearch={handleOpenConversationSearch}
        onOpenConversationDiff={handleOpenConversationDiff}
      />
      {isWorkspaceTabActive ? tabBar : null}
      <div className="flex-1 min-h-0 flex flex-col overflow-hidden">
        {renderAIConversationStage({ t, side, sessionId, terminalId, workspaceTabId, isHomeView, activeConversation, isThemeTuningConversation, isConversationLoading, normalizedInitialConversationId, conversationSearchOpen, conversationSearchQuery, setConversationSearchQuery, conversationSearchInputRef, resetConversationSearchState, handleCycleConversationSearchResult, conversationSearchResults, conversationSearchIndex, panelState, handleConversationUserMessage, handleRetryUserMessage, handleRetryAssistantMessage, handleEditUserMessage, handleDeleteMessage, handlePreviewRestore, handlePreviewDiff, handleApplyRestore, handleRestoreToHere, handleReapplyRestore, collaborationFollowupInteractionLocked, messageNavEnabled, conversationScrollSignal, sendPerfMetricsRef, composerEditState, showAssistantCollaborationActiveImage, renderedConversationList, handleGoHome, renderConversationStatusMetrics: activeConversation && !isConversationLoading ? renderConversationStatusMetrics : undefined })}
        {renderAIComposerSection({ t, terminalId, showComposer, panelState, activeConversation, isStreaming, isQueueBlocked, isAwaitingToolApproval, isToolRunning, isAwaitingCommandAction, isAwaitingTerminalAssignment, collaborationLocked, collaborationActive, toolResumeAvailable, shouldPersistProviderSelection, composerInteractionLocked, composerInteractionLockedLabel, effectiveProviderId, effectiveAutoApprovalSettings, providerBalanceRefreshSignal, approvalButtonOrder, commandActionButtonOrder, composerEditState, composerInputValue, setComposerInputValue, composerImages, setComposerImages, temporarySessionEnabled, setTemporarySessionEnabled, normalizedGlobalAISettings, popupDismissVersion, handleComposerSendMessage, handleCancelMessage, handleStopAndResumeMessage, handleProviderChange, handleResumeTask, handleListCommandTerminalCandidates, handleAssignToolTerminal, handleCancelQueuedSubmission, handleToggleSkipNextAutomaticRequest, handlePatchAutoApprovalSettings, handleCollaborationExtraPromptChange, handleCollaborationPromptPresetsChange, handleInterruptCollaboration, handleApproveTools, handleRejectTools, handleContinueTool, handleTerminateTool, resetComposerEditState })}
        {activeConversation && !isConversationLoading && !isHomeView ? (
          <AIChatSessionStatusBar
            messages={panelState.messages}
            contextTokens={panelState.contextTokens}
            contextWindow={resolveMessageContextWindow(latestAssistantId)}
            upstreamInputTokens={panelState.upstreamInputTokens}
            upstreamOutputTokens={panelState.upstreamOutputTokens}
            providerType={requestProviderType}
            contextTokenBreakdown={panelState.contextTokenBreakdown}
          />
        ) : null}
      </div>
      {renderAISettingsOverlaySection({ showSettingsPanel, setShowSettingsPanel, activeSettingsTab, setActiveSettingsTab, mcpInfo, configText, configRows, normalizedGlobalAISettings, activeConversation, panelState, runtimePhase, terminalOutputLineLimit, terminalOutputCharacterLimit, mcpClientServers, mcpClientGlobalConfigPath, mcpClientGlobalConfigText, mcpEmbeddedFirecrawlApiKey, handleSaveAIPanelGlobalSettings, handleToggleAiTerminalIsolation, handleToggleConfirmDelete, handleRestoreConversationBackup, handleTerminalOutputLineLimitChange, handleTerminalOutputCharacterLimitChange, handleSaveMCPGlobalServer, handleSaveMCPEmbeddedFirecrawlApiKey, handleReloadMCPGlobalServers, handleDeleteMCPGlobalServer, handleRestartMCPClientServer, handleToggleMCPClientServer, handleToggleMCPClientServerDisabledForPrompts, handleToggleMCPClientServerToolDisabledForPrompts, handleUpdateMCPClientServerTimeout, setTasksDirMigrating })}
      </div>
    </AIWorkspaceTabProvider>
  )
}
