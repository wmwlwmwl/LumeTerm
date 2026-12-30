import { useCallback } from 'react'
import type * as React from 'react'
import { getLanguage, t as translate, type I18nKey } from '../../i18n.ts'
import { getAIAssistantFirstReply } from './aiConversationBridge.ts'
import { rejectAIChatToolsForQueuedSubmission, startAIChat } from './aiChatBridge.ts'
import {
  buildAIQueuedSubmission,
  buildRequestMessages,
  computeAILastAssistantTurnState,
  normalizeMessageImages,
  shouldUseAssistantFirstReplyForConversation,
} from './aiChatLogic.ts'
import type { AIConversationSnapshot, AIMessage, PanelState } from './aiChatLogic.ts'
import { formatMessageTime } from './aiTimeFormat.ts'
import { upsertConversationSummary, type ConversationSummary } from './aiConversationSummary.ts'
import type { ComposerEditState } from './aiChatLogic.ts'

type LooseT = (key: I18nKey, vars?: Record<string, unknown>) => string
type SetPanelState = (panelKey: string, updater: ((current: PanelState) => PanelState) | Partial<PanelState>) => PanelState

interface UseAIChatRetryEditFlowOptions {
  activeConversation: AIConversationSnapshot | null
  isArchivedAgentConversation: boolean
  isQueueBlocked: boolean
  panelInstanceKey: string
  terminalId: string
  panelState: PanelState
  setPanelState: SetPanelState
  setConversationList: React.Dispatch<React.SetStateAction<ConversationSummary[]>>
  handleSendMessage: (
    text: string,
    sendOptionsOrEditState?: Record<string, unknown> | null,
    explicitEditState?: Record<string, unknown> | null,
    runtimeOptions?: Record<string, unknown>,
  ) => Promise<boolean>
  clearRestorePreview: () => void
  truncateConversationAfterMessage: (conversation: AIConversationSnapshot, messageId: string) => AIConversationSnapshot
  showAPIHistoryTruncateUnsafeAlert: (conversationId: string, messageId: string) => Promise<void>
  composerEditState: ComposerEditState
  resetComposerEditState: () => void
  setComposerEditState: React.Dispatch<React.SetStateAction<ComposerEditState>>
  setComposerInputValue: React.Dispatch<React.SetStateAction<string>>
  setComposerImages: React.Dispatch<React.SetStateAction<string[]>>
  requestConversationSmoothScrollToBottom: () => void
  saveConversationSnapshot: (snapshot: AIConversationSnapshot, targetPanelKey?: string, options?: { hydrate?: boolean }) => Promise<AIConversationSnapshot | undefined>
  requestDeleteConfirmation: (message: string) => Promise<boolean>
  shouldLockAssistantCollaboration: boolean
  effectiveAutoApprovalEnabled: unknown
  resolveContextTokensHint: (conversationId: string, baseApiMessages: unknown[]) => number | undefined
  t: LooseT
}

export function useAIChatRetryEditFlow({
  activeConversation,
  isArchivedAgentConversation,
  isQueueBlocked,
  panelInstanceKey,
  terminalId,
  panelState,
  setPanelState,
  setConversationList,
  handleSendMessage,
  clearRestorePreview,
  truncateConversationAfterMessage,
  showAPIHistoryTruncateUnsafeAlert,
  composerEditState,
  resetComposerEditState,
  setComposerEditState,
  setComposerInputValue,
  setComposerImages,
  requestConversationSmoothScrollToBottom,
  saveConversationSnapshot,
  requestDeleteConfirmation,
  shouldLockAssistantCollaboration,
  effectiveAutoApprovalEnabled,
  resolveContextTokensHint,
  t,
}: UseAIChatRetryEditFlowOptions) {
  const handleRetryUserMessage = useCallback(async (messageId: string, text: string, images: unknown[] = []) => {
    if (!activeConversation) {
      return
    }
    if (isQueueBlocked) {
      const queuedSubmission = buildAIQueuedSubmission({
        kind: 'retry_user',
        text,
        images,
        targetMessageId: messageId,
        targetMessageText: text,
      })
      setPanelState(panelInstanceKey, (current) => ({
        ...current,
        queuedSubmission,
        isFlushingQueuedSubmission: false,
      }))
      if (panelState.requestPhase === 'awaiting_tool_approval' && panelState.activeRequestId) {
        try {
          await rejectAIChatToolsForQueuedSubmission(panelState.activeRequestId)
        } catch {}
      }
      return
    }
    await handleSendMessage(text, { images }, {
      mode: 'retry',
      targetMessageId: messageId,
      targetMessageText: text,
    }, { forceImmediate: true })
  }, [activeConversation, handleSendMessage, isQueueBlocked, panelInstanceKey, panelState.activeRequestId, panelState.requestPhase, setPanelState])
  const handleRetryAssistantMessage = useCallback(async (messageId: string) => {
    if (!activeConversation || isArchivedAgentConversation) {
      return false
    }
    clearRestorePreview()
    if (isQueueBlocked) {
      const queuedSubmission = buildAIQueuedSubmission({
        kind: 'retry_assistant',
        targetMessageId: messageId,
      })
      setPanelState(panelInstanceKey, (current) => ({
        ...current,
        queuedSubmission,
        isFlushingQueuedSubmission: false,
      }))
      if (panelState.requestPhase === 'awaiting_tool_approval' && panelState.activeRequestId) {
        try {
          await rejectAIChatToolsForQueuedSubmission(panelState.activeRequestId)
        } catch {}
      }
      return false
    }

    const targetAssistantMessage = (activeConversation.messages || []).find((message) => message.id === messageId && message.kind === 'assistant')
    if (!targetAssistantMessage) {
      return false
    }

    let baseConversation = activeConversation
    try {
      baseConversation = truncateConversationAfterMessage(activeConversation, messageId)
    } catch {
      await showAPIHistoryTruncateUnsafeAlert(activeConversation.id, messageId)
      return false
    }
    const requestApiMessages = Array.isArray(baseConversation.apiMessages) ? baseConversation.apiMessages : []
    if (requestApiMessages.length === 0) {
      return false
    }

    const requestMessages = buildRequestMessages(requestApiMessages)
    let assistantFirstReplyText = ''
    if (shouldUseAssistantFirstReplyForConversation(baseConversation)) {
      assistantFirstReplyText = (await getAIAssistantFirstReply(getLanguage())).trim()
    }
    const requestId = `ai-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const assistantMessage = {
      id: requestId,
      turnId: requestId,
      kind: 'assistant',
      text: '▍',
      time: formatMessageTime(),
      metrics: [],
      streaming: true,
      extra: {
        apiLengthBefore: requestMessages.length,
        statusStartedAtMs: Date.now(),
        firstTokenAtMs: 0,
        requestStatusLive: true,
      },
    }
    const persistedConversation = {
      ...baseConversation,
      updatedAt: Date.now(),
      status: 'streaming',
      messages: [...(baseConversation.messages || [])],
      apiMessages: requestApiMessages,
    }
    const nextConversation = {
      ...persistedConversation,
      messages: [...persistedConversation.messages, assistantMessage],
    }

    resetComposerEditState()
    requestConversationSmoothScrollToBottom()
    if (!activeConversation.transient) {
      setConversationList((prev) => upsertConversationSummary(prev, persistedConversation))
    }
    setPanelState(panelInstanceKey, {
      activeConversationId: activeConversation.id,
      conversation: nextConversation,
      messages: nextConversation.messages,
      apiMessages: requestApiMessages,
      activeRequestId: requestId,
      activeAssistantMessageId: requestId,
      activeToolExecution: null,
      recoverableToolStopReason: '',
      lastAssistantTurnId: requestId,
      lastTurnBusinessMessageKind: '',
      requestPhase: 'streaming',
      runtimePhase: 'api_request',
      collaborationLocked: shouldLockAssistantCollaboration,
      collaborationActive: false,
      collaborationMode: '',
      collaborationStreamBuffer: '',
      collaborationAwaitingManualFollowup: false,
      collaborationFollowupRequestId: '',
      collaborationInterruptedRequestId: '',
      collaborationStatusStartedAtMs: 0,
      collaborationStatusFirstTokenAtMs: 0,
      collaborationStatusText: '',
      collaborationStatusReasoningText: '',
    })

    await saveConversationSnapshot(persistedConversation, panelInstanceKey, { hydrate: false })

    try {
      await startAIChat(requestId, {
        conversationId: activeConversation.id,
        sessionId: terminalId,
        autoApprove: effectiveAutoApprovalEnabled,
        skipNextAutomaticRequest: Boolean(panelState.skipNextAutomaticRequest),
        contextTokens: resolveContextTokensHint(activeConversation.id, requestApiMessages),
        assistantFirstReplyText: assistantFirstReplyText || undefined,
        toolScope: typeof activeConversation?.toolScope === 'string' && activeConversation.toolScope.trim() ? activeConversation.toolScope.trim() : undefined,
        toolScopeSlot: typeof activeConversation?.toolScopeSlot === 'string' && activeConversation.toolScopeSlot.trim() ? activeConversation.toolScopeSlot.trim() : undefined,
        messages: requestMessages,
      })
      return true
    } catch (error) {
      const errorText = error instanceof Error ? error.message : translate('请求失败')
      const erroredConversation = {
        ...nextConversation,
        updatedAt: Date.now(),
        status: 'error',
        messages: (nextConversation.messages || []).map((message: AIMessage) => {
          if (message.id !== requestId || message.kind !== 'assistant') {
            return message
          }
          const preservedText = typeof message.text === 'string' ? message.text.replace(/▍$/u, '').trim() : ''
          return {
            ...message,
            text: preservedText,
            metrics: [],
            streaming: false,
            extra: {
              ...(message.extra || {}),
              requestStatusLive: false,
              errorText,
            },
          }
        }),
      }

      setPanelState(panelInstanceKey, {
        activeConversationId: activeConversation.id,
        conversation: erroredConversation,
        messages: erroredConversation.messages,
        apiMessages: requestApiMessages,
        activeRequestId: '',
        activeAssistantMessageId: '',
        activeToolExecution: null,
        recoverableToolStopReason: '',
        requestPhase: 'idle',
        toolApprovalMode: '',
        runtimePhase: 'ready',
        skipNextAutomaticRequest: false,
        collaborationLocked: false,
        collaborationActive: false,
        collaborationMode: '',
        collaborationStreamBuffer: '',
        collaborationAwaitingManualFollowup: false,
        collaborationFollowupRequestId: '',
      })
      await saveConversationSnapshot(erroredConversation, panelInstanceKey)
      return false
    }
  }, [activeConversation, effectiveAutoApprovalEnabled, isQueueBlocked, panelInstanceKey, panelState.activeConversationId, panelState.activeRequestId, panelState.requestPhase, requestConversationSmoothScrollToBottom, resetComposerEditState, resolveContextTokensHint, saveConversationSnapshot, setPanelState, shouldLockAssistantCollaboration, terminalId, truncateConversationAfterMessage])
  const handleEditUserMessage = useCallback((messageId: string, text: string, images: unknown[] = []) => {
    if (!activeConversation) {
      return
    }
    setComposerEditState({
      mode: 'edit',
      targetMessageId: messageId,
      targetMessageText: text,
    })
    setComposerInputValue(text || '')
    setComposerImages(normalizeMessageImages(images))
    requestConversationSmoothScrollToBottom()
  }, [activeConversation, requestConversationSmoothScrollToBottom])
  const handleDeleteMessage = useCallback(async (messageId: string) => {
    if (!activeConversation) {
      return
    }
    clearRestorePreview()
    const confirmed = await requestDeleteConfirmation(t('确定删除这条消息及其后续对话吗？此操作不可撤销。'))
    if (!confirmed) {
      return
    }
    let nextConversation = activeConversation
    try {
      nextConversation = truncateConversationAfterMessage(activeConversation, messageId)
    } catch {
      await showAPIHistoryTruncateUnsafeAlert(activeConversation.id, messageId)
      return
    }
    const nextLastTurnState = computeAILastAssistantTurnState(nextConversation.messages)
    setPanelState(panelInstanceKey, (current) => ({
      ...current,
      conversation: nextConversation,
      messages: nextConversation.messages || [],
      apiMessages: nextConversation.apiMessages || [],
      activeRequestId: '',
      activeAssistantMessageId: '',
      activeToolExecution: null,
      requestPhase: 'idle',
      runtimePhase: 'ready',
      queuedSubmission: null,
      isFlushingQueuedSubmission: false,
      skipNextAutomaticRequest: false,
      resumeAfterCancelRequestId: '',
      recoverableToolStopReason: '',
      ...nextLastTurnState,
      collaborationLocked: false,
      collaborationActive: false,
      collaborationMode: '',
      collaborationStreamBuffer: '',
      collaborationAwaitingManualFollowup: false,
      collaborationFollowupRequestId: '',
    }))
    if (composerEditState.targetMessageId === messageId) {
      resetComposerEditState()
    }
    requestConversationSmoothScrollToBottom()
    await saveConversationSnapshot(nextConversation, panelInstanceKey)
  }, [activeConversation, composerEditState.targetMessageId, panelInstanceKey, requestConversationSmoothScrollToBottom, requestDeleteConfirmation, resetComposerEditState, saveConversationSnapshot, setPanelState, t, truncateConversationAfterMessage])
  return {
    handleRetryUserMessage,
    handleRetryAssistantMessage,
    handleEditUserMessage,
    handleDeleteMessage,
  }
}
