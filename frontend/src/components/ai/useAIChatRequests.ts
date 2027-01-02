import { useCallback, useEffect } from 'react'
import type * as React from 'react'
import * as AppGo from '../../../bindings/lumeterm/internal/wailsapp/app'
import { getLanguage, t as translate, type I18nKey } from '../../i18n.ts'
import { useAIChatCondenseFlow } from './useAIChatCondenseFlow.ts'
import { useAIChatRetryEditFlow } from './useAIChatRetryEditFlow.ts'
import { getAIProviderState } from './aiProviderBridge.ts'
import { rejectAIChatToolsForQueuedSubmission, resolveAIChatFollowup, startAIChat } from './aiChatBridge.ts'
import { buildAIFollowupAnswerPayload, buildAIQueuedSubmission, buildRequestMessages, createAPIHistoryMessage, findLatestAIFollowupMessageByRequestId, normalizeMessageImages, shouldUseAssistantFirstReplyForConversation, truncateConversationTitle, AI_FOLLOWUP_COMPLETED_STATUS_KEY } from './aiChatLogic.ts'
import type { AIConversationSnapshot, AIMessage, AIPanelProps, APIHistoryMessage, PanelState } from './aiChatLogic.ts'
import { createAIConversation, getAIAssistantFirstReply, normalizeAIConversationTaskSettings, preprocessAIConversationLongText, readAIConversationWrappedFile } from './aiConversationBridge.ts'
import { buildExecutionContextDetails, getExecutionContextSnapshot } from './aiExecutionContext.ts'
import { saveAIGlobalSettings, type AIGlobalSettings } from './aiGlobalSettingsBridge.ts'
import { processRemoteFileMentions } from './aiMentions.ts'
import { expandFirstSlashCommandForPrompt } from './aiSlashCommands.ts'
import { compressTerminalOutputForPrompt } from './aiTerminalScreen.ts'
import { formatMessageTime } from './aiTimeFormat.ts'
import { upsertConversationSummary, type ConversationSummary } from './aiConversationSummary.ts'
import { savePendingAIComposerDraft, type PendingAIComposerDraft } from './aiComposerDrafts.ts'
import type { AIProviderState } from './aiProviderBridge.ts'
import type { AIProviderLike } from './AIProviderSelector.tsx'
import { resolveAIChatContextProfileKey, resolveAIChatContextTokensHint } from './aiChatContextTokensHint.ts'

type LooseT = (key: I18nKey, vars?: Record<string, unknown>) => string


// AI 请求主链路 hook：发送消息（含队列排队/临时会话/主题调色/@提及/斜杠命令展开）、
// followup 应答、用户消息重试/编辑/删除、助理消息重试、上下文压缩（快速/全量摘要子任务）、
// 会话恢复请求与主题调色启动事件。
// 从 AIConversationTabPanel 原样搬移，闭包依赖经参数同名注入，代码零改动。
export function useAIChatRequests({ t, terminalId, sessionId, workspaceTabId, isWorkspaceTabActive, activeConversation, panelState, panelInstanceKey, terminalPanelsRef, sendPerfMetricsRef, setPanelState, setConversationList, setAIProviderState, setGlobalAISettings, setComposerEditState, setComposerInputValue, setComposerImages, resetComposerEditState, requestConversationSmoothScrollToBottom, clearRestorePreview, truncateConversationAfterMessage, saveConversationSnapshot, appendConversationMessages, tokenLedgerRef, rebuildAIConversationTokenLedger, showAlert, requestDeleteConfirmation, resolveAvailableProviderId, buildConversationWithProviderId, resolveAIRequestModelMeta, setThemeToolPreview, globalAISettings, normalizedGlobalAISettings, aiProviderState, availableAIProviders, composerEditState, composerImages, temporarySessionEnabled, isQueueBlocked, isArchivedAgentConversation, runtimePhase, effectiveProviderId, effectiveAutoApprovalEnabled, shouldLockAssistantCollaboration, collaborationFollowupInteractionLocked, terminalOutputLineLimit, terminalOutputCharacterLimit, onWorkspaceTabStateChange, conversationLoadRequestRef, pendingConversationIdRef, composerStateRef }: {
  t: LooseT
  terminalId: string
  sessionId: string
  workspaceTabId: string
  isWorkspaceTabActive: boolean
  activeConversation: AIConversationSnapshot | null
  panelState: PanelState
  panelInstanceKey: string
  terminalPanelsRef: React.RefObject<Record<string, PanelState>>
  sendPerfMetricsRef: React.RefObject<Map<string, import('./aiChatLogic.ts').PerfRecord>>
  setPanelState: (panelKey: string, updater: ((current: PanelState) => PanelState) | Partial<PanelState>) => PanelState
  setConversationList: React.Dispatch<React.SetStateAction<ConversationSummary[]>>
  setAIProviderState: React.Dispatch<React.SetStateAction<AIProviderState>>
  setGlobalAISettings: React.Dispatch<React.SetStateAction<AIGlobalSettings | null>>
  setComposerEditState: React.Dispatch<React.SetStateAction<import('./aiChatLogic.ts').ComposerEditState>>
  setComposerInputValue: React.Dispatch<React.SetStateAction<string>>
  setComposerImages: React.Dispatch<React.SetStateAction<string[]>>
  resetComposerEditState: () => void
  requestConversationSmoothScrollToBottom: () => void
  clearRestorePreview: () => void
  truncateConversationAfterMessage: (conversation: AIConversationSnapshot, messageId: string) => AIConversationSnapshot
  saveConversationSnapshot: (snapshot: AIConversationSnapshot, targetPanelKey?: string, options?: { hydrate?: boolean }) => Promise<AIConversationSnapshot | undefined>
  appendConversationMessages: (conversationId: string, messages: AIMessage[], apiMessages: APIHistoryMessage[], targetPanelKey?: string) => Promise<AIConversationSnapshot | undefined>
  tokenLedgerRef: React.RefObject<Map<string, import('./aiChatLogic.ts').TokenLedger>>
  rebuildAIConversationTokenLedger: (snapshot: AIConversationSnapshot, targetPanelKey?: string) => Promise<number>
  showAlert: (message: string) => Promise<void>
  requestDeleteConfirmation: (message: string) => Promise<boolean>
  resolveAvailableProviderId: (providers: AIProviderLike[], preferredProviderId?: string) => string
  buildConversationWithProviderId: (snapshot: AIConversationSnapshot, providerId: string) => AIConversationSnapshot
  resolveAIRequestModelMeta: (providerId?: string, providers?: AIProviderLike[] | null) => Record<string, unknown>
  setThemeToolPreview: React.Dispatch<React.SetStateAction<unknown>>
  globalAISettings: AIGlobalSettings | null
  normalizedGlobalAISettings: AIGlobalSettings
  aiProviderState: AIProviderState
  availableAIProviders: Awaited<ReturnType<typeof getAIProviderState>>['providers']
  composerEditState: import('./aiChatLogic.ts').ComposerEditState
  composerImages: string[]
  temporarySessionEnabled: boolean
  isQueueBlocked: boolean
  isArchivedAgentConversation: boolean
  runtimePhase: string
  effectiveProviderId: string
  effectiveAutoApprovalEnabled: unknown
  shouldLockAssistantCollaboration: boolean
  collaborationFollowupInteractionLocked: boolean
  terminalOutputLineLimit: number
  terminalOutputCharacterLimit: number
  onWorkspaceTabStateChange?: AIPanelProps['onWorkspaceTabStateChange']
  conversationLoadRequestRef: React.RefObject<number>
  pendingConversationIdRef: React.RefObject<string>
  composerStateRef: React.RefObject<{ inputValue: string; images: string[]; editState: import('./aiChatLogic.ts').ComposerEditState }>
}) {
  const showAPIHistoryTruncateUnsafeAlert = useCallback(async (conversationId: string, messageId: string) => {
    await showAlert(t('发生错误,当前任务记录需要开发者debug,请联系开发者解决 (任务: {conversationId}, 消息: {messageId})', {
      conversationId: typeof conversationId === 'string' && conversationId.trim() ? conversationId.trim() : '-',
      messageId: typeof messageId === 'string' && messageId.trim() ? messageId.trim() : '-',
    }))
  }, [showAlert, t])
  const resolveRequestContextTokensHint = useCallback(({
    conversationId,
    baseApiMessages,
    pendingText,
    pendingImageCount,
    providerId,
    providers = null,
  }: {
    conversationId: string
    baseApiMessages: unknown[]
    pendingText: string
    pendingImageCount: number
    providerId: string
    providers?: AIProviderLike[] | null
  }) => {
    const sourceProviders = Array.isArray(providers) ? providers : availableAIProviders
    const requiredMessageIds = (Array.isArray(baseApiMessages) ? baseApiMessages : []).map((message) => {
      const record = message && typeof message === 'object' ? message as Record<string, unknown> : null
      return typeof record?.messageId === 'string' ? record.messageId.trim() : ''
    })
    return resolveAIChatContextTokensHint(conversationId, pendingText, pendingImageCount, {
      ledger: tokenLedgerRef.current.get(conversationId) || null,
      expectedProfileKey: resolveAIChatContextProfileKey(providerId, sourceProviders),
      requiredMessageIds,
    })
  }, [availableAIProviders, tokenLedgerRef])
  const handleSendMessage = useCallback(async (text: string, sendOptionsOrEditState: Record<string, unknown> | null = null, explicitEditState: Record<string, unknown> | null = null, runtimeOptions: Record<string, unknown> = {}) => {
    const perfStages: Array<{ label: string; ms: number }> = []
    let perfLastMark = performance.now()
    const recordPerfStage = (label: string) => {
      const now = performance.now()
      perfStages.push({ label, ms: now - perfLastMark })
      perfLastMark = now
    }
    let sendOptions = null
    let overrideEditState = explicitEditState
    if (sendOptionsOrEditState && typeof sendOptionsOrEditState === 'object' && (sendOptionsOrEditState.mode === 'edit' || sendOptionsOrEditState.mode === 'retry')) {
      overrideEditState = sendOptionsOrEditState
    } else {
      sendOptions = sendOptionsOrEditState
    }

    const normalizedRuntimeOptions = runtimeOptions && typeof runtimeOptions === 'object' ? runtimeOptions : {}
    const nextText = typeof text === 'string' ? text.trim() : ''
    const messageImages = normalizeMessageImages(sendOptions?.images ?? composerImages)
    if (!nextText && messageImages.length === 0) {
      return false
    }
    clearRestorePreview()
    const sendNavigationToken = Number.isFinite(Number(normalizedRuntimeOptions.navigationToken))
      ? Number(normalizedRuntimeOptions.navigationToken)
      : conversationLoadRequestRef.current
    const isSendNavigationStale = () => conversationLoadRequestRef.current !== sendNavigationToken
    // 发送准备期间目标会话可能有并发保存（如导航打断的旧发送追加消息），提交前以面板最新状态为准，
    // 不能拿发送前记录的旧快照覆盖面板与存储
    const resolveLatestConversationSnapshot = (snapshot: AIConversationSnapshot | null) => {
      if (!snapshot?.id) {
        return snapshot
      }
      const latestPanel = terminalPanelsRef.current?.[panelInstanceKey]
      if (latestPanel?.activeConversationId !== snapshot.id || !latestPanel.conversation) {
        return snapshot
      }
      const panelMessages = Array.isArray(latestPanel.messages) ? latestPanel.messages : latestPanel.conversation.messages
      const panelApiMessages = Array.isArray(latestPanel.apiMessages) ? latestPanel.apiMessages : latestPanel.conversation.apiMessages
      return {
        ...latestPanel.conversation,
        messages: Array.isArray(panelMessages) ? panelMessages : snapshot.messages,
        apiMessages: Array.isArray(panelApiMessages) ? panelApiMessages : snapshot.apiMessages,
      }
    }

    const targetConversationFromOptions = normalizedRuntimeOptions?.targetConversationSnapshot && typeof normalizedRuntimeOptions.targetConversationSnapshot === 'object'
      ? normalizedRuntimeOptions.targetConversationSnapshot as AIConversationSnapshot
      : null
    const activeConversationToolScope = typeof activeConversation?.toolScope === 'string' ? activeConversation.toolScope.trim() : ''
    const activeConversationToolScopeSlot = typeof activeConversation?.toolScopeSlot === 'string' ? activeConversation.toolScopeSlot.trim() : ''
    const effectiveToolScope = typeof normalizedRuntimeOptions?.toolScope === 'string' && normalizedRuntimeOptions.toolScope.trim()
      ? normalizedRuntimeOptions.toolScope.trim()
      : activeConversationToolScope
    const effectiveToolScopeSlot = typeof normalizedRuntimeOptions?.toolScopeSlot === 'string' && normalizedRuntimeOptions.toolScopeSlot.trim()
      ? normalizedRuntimeOptions.toolScopeSlot.trim()
      : activeConversationToolScopeSlot
    const isThemeTuningConversation = effectiveToolScope === 'theme_tuning'
    let targetConversationSnapshot = normalizedRuntimeOptions?.forceNewConversation === true ? null : (targetConversationFromOptions || activeConversation)
    if (temporarySessionEnabled && targetConversationSnapshot?.transient !== true && !effectiveToolScope) {
      targetConversationSnapshot = null
    }
    if (!temporarySessionEnabled && targetConversationSnapshot?.transient === true && !effectiveToolScope) {
      targetConversationSnapshot = null
    }
    if (targetConversationSnapshot?.archived === true && targetConversationSnapshot?.relationType === 'agent') {
      return false
    }
    const activeComposerState = overrideEditState || composerEditState
    const isEditingExistingMessage = activeComposerState?.mode === 'edit' && activeComposerState?.targetMessageId
    const isRetryingMessage = activeComposerState?.mode === 'retry' && activeComposerState?.targetMessageId

    const latestProviderState = await getAIProviderState().catch(() => ({
      currentProviderId: typeof aiProviderState?.currentProviderId === 'string' ? aiProviderState.currentProviderId.trim() : '',
      providers: availableAIProviders,
    }))
    recordPerfStage('获取供应商状态')
    const latestProviders = Array.isArray(latestProviderState?.providers) ? latestProviderState.providers : []
    const preferredProviderId = targetConversationSnapshot
      ? (targetConversationSnapshot.settings && typeof targetConversationSnapshot.settings === 'object'
        ? (targetConversationSnapshot.settings as Record<string, unknown>).currentProviderId
        : undefined)
      : latestProviderState?.currentProviderId
    const resolvedProviderId = resolveAvailableProviderId(latestProviders, typeof preferredProviderId === 'string' ? preferredProviderId : undefined)
    targetConversationSnapshot = resolveLatestConversationSnapshot(targetConversationSnapshot)
    const nextConversationSnapshot = targetConversationSnapshot
      ? buildConversationWithProviderId(targetConversationSnapshot, resolvedProviderId)
      : null

    setAIProviderState({
      currentProviderId: resolvedProviderId,
      providers: latestProviders,
    })

    if (!isSendNavigationStale() && targetConversationSnapshot && nextConversationSnapshot !== targetConversationSnapshot) {
      targetConversationSnapshot = nextConversationSnapshot
      setConversationList((prev) => upsertConversationSummary(prev, nextConversationSnapshot!))
      setPanelState(panelInstanceKey, (current) => ({
        ...current,
        conversation: nextConversationSnapshot,
      }))
      // 此分支内 targetConversationSnapshot 非空，nextConversationSnapshot 必为快照
      await saveConversationSnapshot(nextConversationSnapshot!, panelInstanceKey)
    } else if (!isSendNavigationStale() && !targetConversationSnapshot && !isThemeTuningConversation) {
      const currentGlobalProviderId = typeof latestProviderState?.currentProviderId === 'string' ? latestProviderState.currentProviderId.trim() : ''
      if (resolvedProviderId && resolvedProviderId !== currentGlobalProviderId) {
        const nextSettings = await saveAIGlobalSettings({
          ...(globalAISettings || {}),
          currentProviderId: resolvedProviderId,
        })
        setGlobalAISettings(nextSettings)
      }
    }

    if (!resolvedProviderId) {
      return false
    }

    if (runtimeOptions?.forceImmediate !== true && isQueueBlocked && !isSendNavigationStale()) {
      const queuedSubmission = buildAIQueuedSubmission({
        kind: isEditingExistingMessage ? 'edit' : (isRetryingMessage ? 'retry_user' : 'chat'),
        text: nextText,
        images: messageImages,
        targetMessageId: typeof activeComposerState?.targetMessageId === 'string' ? activeComposerState.targetMessageId : '',
        targetMessageText: typeof activeComposerState?.targetMessageText === 'string' ? activeComposerState.targetMessageText : nextText,
        toolScope: effectiveToolScope,
        toolScopeSlot: effectiveToolScopeSlot,
        forceNewConversation: runtimeOptions?.forceNewConversation === true,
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

    let targetConversation = targetConversationSnapshot
    if (!targetConversation) {
      if (isThemeTuningConversation || temporarySessionEnabled) {
        const now = Date.now()
        targetConversation = {
          id: `${isThemeTuningConversation ? 'theme-tuning' : 'temporary'}-${now}-${Math.random().toString(36).slice(2, 8)}`,
          title: isThemeTuningConversation ? translate('AI调色') : truncateConversationTitle(nextText),
          createdAt: now,
          updatedAt: now,
          status: 'idle',
          toolProtocol: 'xml',
          messageCount: 0,
          messages: [],
          apiMessages: [],
          settings: normalizeAIConversationTaskSettings({
            currentProviderId: resolvedProviderId,
          }),
          transient: true,
          toolScope: effectiveToolScope,
          toolScopeSlot: effectiveToolScopeSlot,
        }
      } else {
        targetConversation = await createAIConversation(truncateConversationTitle(nextText))
        setConversationList((prev) => upsertConversationSummary(prev, targetConversation!))
      }
    }

    const executionContextSnapshot = getExecutionContextSnapshot({
      sessionId,
      terminalId,
    })
    const environmentDetailsBlock = buildExecutionContextDetails(executionContextSnapshot)
    const { transformedText: slashExpandedPromptText } = expandFirstSlashCommandForPrompt(
      nextText,
      normalizedGlobalAISettings.slashCommands,
    )
    const preprocessedPromptText = slashExpandedPromptText && targetConversation?.id
      ? await preprocessAIConversationLongText(targetConversation.id, slashExpandedPromptText)
      : (slashExpandedPromptText || '')
    recordPerfStage('长文本预处理')
    const baseUserPromptText = preprocessedPromptText
      ? `<user_message>\n${preprocessedPromptText}\n</user_message>`
      : ''
    const promptWithMentions = baseUserPromptText
      ? await processRemoteFileMentions(baseUserPromptText, {
          sessionId: terminalId,
          readFile: (activeSessionId: string, remotePath: string) => AppGo.ReadFile(activeSessionId, remotePath),
          listDir: (activeSessionId: string, remotePath: string) => AppGo.ListDir(activeSessionId, remotePath),
          getTerminalOutput: () => {
            const snapshotProvider = window?.__luminTerminalSnapshots?.[terminalId]
            const rawOutput = typeof snapshotProvider === 'function' ? snapshotProvider() : ''
            return compressTerminalOutputForPrompt(rawOutput, terminalOutputLineLimit, terminalOutputCharacterLimit)
          },
          readLocalWrappedFile: (localPath: string) => readAIConversationWrappedFile(targetConversation.id, localPath),
        })
      : ''
    recordPerfStage('远程@提及')
    const processedPromptText = [promptWithMentions, environmentDetailsBlock]
      .filter((item) => typeof item === 'string' && item.trim())
      .join('\n\n')
      .trim()

    // 预处理/首字预取期间目标会话可能被并发更新（追加消息/流式保存），提交前取最新状态重建请求历史；
    // 最新状态读取与保存之间不能再有 await，否则旧快照会覆盖期间追加的消息。
    const truncateTargetMessageId = (isEditingExistingMessage || isRetryingMessage) ? String(activeComposerState.targetMessageId || '') : ''
    const resolveCommitBaseConversation = (): AIConversationSnapshot | null => {
      const latest = resolveLatestConversationSnapshot(targetConversation) || targetConversation
      if (!truncateTargetMessageId) {
        return latest
      }
      try {
        return truncateConversationAfterMessage(latest, truncateTargetMessageId)
      } catch {
        return null
      }
    }
    let baseConversation = resolveCommitBaseConversation()
    if (!baseConversation) {
      await showAPIHistoryTruncateUnsafeAlert(targetConversation.id, truncateTargetMessageId)
      return false
    }
    let assistantFirstReplyText = ''
    if (!isSendNavigationStale() && !normalizedRuntimeOptions.skipAssistantFirstReply && shouldUseAssistantFirstReplyForConversation(baseConversation)) {
      assistantFirstReplyText = (await getAIAssistantFirstReply(getLanguage())).trim()
      // 预取期间仍可能有并发更新，重新读取最新状态并重做编辑/重试截断
      baseConversation = resolveCommitBaseConversation()
      if (!baseConversation) {
        await showAPIHistoryTruncateUnsafeAlert(targetConversation.id, truncateTargetMessageId)
        return false
      }
    }
    recordPerfStage('首字预取')

    const requestId = `ai-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const baseApiMessages = Array.isArray(baseConversation.apiMessages) ? baseConversation.apiMessages : []
    const requestModelMeta = resolveAIRequestModelMeta(resolvedProviderId, latestProviders)
    const userMessage = {
      id: `user-${requestId}`,
      kind: 'user',
      text: nextText,
      images: messageImages,
      time: formatMessageTime(),
      extra: requestModelMeta,
    }
    const nextApiMessages = [
      ...baseApiMessages,
      createAPIHistoryMessage({
        role: 'user',
        content: processedPromptText,
        messageId: `api-user-${requestId}`,
        uiMessageIds: [userMessage.id],
        images: messageImages,
        ts: Date.now(),
      }),
    ]
    const requestMessages = buildRequestMessages(nextApiMessages)
    recordPerfStage('净化构建')
    const assistantMessage = {
      id: requestId,
      turnId: requestId,
      kind: 'assistant',
      text: '▍',
      time: formatMessageTime(),
      metrics: [],
      streaming: true,
      extra: {
        apiLengthBefore: nextApiMessages.length,
        statusStartedAtMs: Date.now(),
        firstTokenAtMs: 0,
        requestStatusLive: true,
      },
    }
    const persistedConversation = {
      ...baseConversation,
      title: baseConversation.title && baseConversation.title !== translate('新对话') ? baseConversation.title : truncateConversationTitle(nextText),
      updatedAt: Date.now(),
      status: 'streaming',
      messages: [...(baseConversation.messages || []), userMessage],
      apiMessages: nextApiMessages,
    }
    const nextConversation = {
      ...persistedConversation,
      messages: [...persistedConversation.messages, assistantMessage],
    }
    // 发送期间发生显式导航（切换会话/返回首页）时放弃本次旧发送，避免把标签和面板拉回旧会话；
    // 把用户消息合并进目标会话的最新快照，避免静默丢失消息，也避免旧快照覆盖此后保存的新消息。
    // 重试的用户消息本就保存在会话里，追加会产生内容重复的新消息。
    if (isSendNavigationStale()) {
      const composerUntouched = () => {
        const state = composerStateRef.current
        return !state?.inputValue && (state?.images?.length || 0) === 0 && state?.editState?.mode === 'new'
      }
      const restoreComposerDraft = (draft: PendingAIComposerDraft) => {
        // 会话切换尚未完成或输入框已有新内容时不能直接覆盖，按目标会话暂存，等重新打开该会话再恢复
        const panel = terminalPanelsRef.current?.[panelInstanceKey]
        if (!pendingConversationIdRef.current && panel?.activeConversationId === targetConversation.id && composerUntouched()) {
          setComposerEditState({
            mode: draft.mode,
            targetMessageId: draft.targetMessageId,
            targetMessageText: draft.targetMessageText,
          })
          setComposerInputValue(draft.text)
          setComposerImages(draft.images)
          return
        }
        savePendingAIComposerDraft(targetConversation.id, draft)
      }
      const newMessageDraft: PendingAIComposerDraft = { mode: 'new', targetMessageId: '', targetMessageText: '', text: nextText, images: messageImages }
      if (normalizedRuntimeOptions.skipNavigationAbortSave === true) {
        return false
      }
      if (isEditingExistingMessage) {
        // 编辑取消不能把编辑内容当新消息追加：原消息及其后续历史仍在，会出现两版内容；改为保留可恢复的编辑草稿
        restoreComposerDraft({
          mode: 'edit',
          targetMessageId: truncateTargetMessageId,
          targetMessageText: String(activeComposerState?.targetMessageText || ''),
          text: nextText,
          images: messageImages,
        })
        return false
      }
      if (isRetryingMessage) {
        return false
      }
      if (targetConversation.transient) {
        if (isThemeTuningConversation) {
          return false
        }
        if (activeConversation?.id === targetConversation.id) {
          // 已有临时会话可重新打开：暂存草稿即可
          restoreComposerDraft(newMessageDraft)
          return false
        }
        // 本次新生成的临时会话尚未保存且没有可重新打开的入口：保存带用户消息的临时会话，避免输入丢失
        const savedTransientConversation = await saveConversationSnapshot(
          { ...persistedConversation, status: 'idle' },
          panelInstanceKey,
          { hydrate: false },
        ).catch(() => undefined)
        if (!savedTransientConversation) {
          restoreComposerDraft(newMessageDraft)
        }
        return false
      }
      const appended = await appendConversationMessages(
        targetConversation.id,
        [userMessage],
        [nextApiMessages[nextApiMessages.length - 1]],
        panelInstanceKey,
      ).catch(() => undefined)
      if (!appended) {
        // 追加失败（读取/写入失败或会话已删除）：回滚乐观合并进面板的消息，避免重发时出现重复内容，同时保留可恢复草稿
        const appendedApiMessageId = nextApiMessages[nextApiMessages.length - 1]?.messageId || ''
        setPanelState(panelInstanceKey, (current) => {
          if (current.activeConversationId !== targetConversation.id) {
            return current
          }
          const currentMessages = Array.isArray(current.messages) ? current.messages : []
          const currentApiMessages = Array.isArray(current.apiMessages) ? current.apiMessages : []
          const nextPanelMessages = currentMessages.filter((message) => message?.id !== userMessage.id)
          const nextPanelApiMessages = currentApiMessages.filter((message) => message?.messageId !== appendedApiMessageId)
          if (nextPanelMessages.length === currentMessages.length && nextPanelApiMessages.length === currentApiMessages.length) {
            return current
          }
          return {
            ...current,
            messages: nextPanelMessages,
            apiMessages: nextPanelApiMessages,
            conversation: current.conversation ? { ...current.conversation, messages: nextPanelMessages, apiMessages: nextPanelApiMessages } : current.conversation,
          }
        })
        restoreComposerDraft(newMessageDraft)
      }
      return false
    }

    resetComposerEditState()
    requestConversationSmoothScrollToBottom()
    if (!targetConversation.transient) {
      setConversationList((prev) => upsertConversationSummary(prev, persistedConversation))
    }
    // 面板内部切换会话（如协同恢复的阶段会话）时同步标签的 conversationId，
    // 否则标签仍指向旧会话，initialConversationId 守卫会把面板拉回旧会话并丢弃本次流式结果。
    const currentPanelConversationId = terminalPanelsRef.current?.[panelInstanceKey]?.activeConversationId || ''
    if (workspaceTabId && targetConversation.id !== currentPanelConversationId) {
      onWorkspaceTabStateChange?.(workspaceTabId, {
        conversationId: targetConversation.id,
        title: targetConversation.title || '',
        activeRequestId: requestId,
        transient: targetConversation.transient === true,
      })
    }
    setPanelState(panelInstanceKey, {
      activeConversationId: targetConversation.id,
      conversation: nextConversation,
      messages: nextConversation.messages,
      apiMessages: nextApiMessages,
      activeRequestId: requestId,
      activeAssistantMessageId: requestId,
      activeToolExecution: null,
      recoverableToolStopReason: '',
      lastAssistantTurnId: requestId,
      lastTurnBusinessMessageKind: '',
      requestPhase: 'streaming',
      runtimePhase: 'api_request',
      isCondensingContext: normalizedRuntimeOptions.keepCondensingContext === true,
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
    recordPerfStage('落库快照')

    try {
      await startAIChat(requestId, {
        conversationId: targetConversation.id,
        sessionId: terminalId,
        autoApprove: effectiveAutoApprovalEnabled,
        skipNextAutomaticRequest: Boolean(panelState.skipNextAutomaticRequest),
        contextTokens: resolveRequestContextTokensHint({
          conversationId: targetConversation.id,
          baseApiMessages,
          pendingText: processedPromptText,
          pendingImageCount: messageImages.length,
          providerId: resolvedProviderId,
          providers: latestProviders,
        }),
        assistantFirstReplyText: assistantFirstReplyText || undefined,
        toolScope: effectiveToolScope || undefined,
        toolScopeSlot: effectiveToolScopeSlot || undefined,
        autoRecoverySubtaskHops: Number.isFinite(Number(normalizedRuntimeOptions.autoRecoverySubtaskHops))
          ? Math.max(0, Math.trunc(Number(normalizedRuntimeOptions.autoRecoverySubtaskHops)))
          : undefined,
        messages: requestMessages,
      })
      recordPerfStage('发起请求')
      const perfTotal = perfStages.reduce((sum, stage) => sum + stage.ms, 0)
      const perfRecord = { stages: perfStages, total: perfTotal, at: Date.now() }
      sendPerfMetricsRef.current.set(userMessage.id, perfRecord)
      sendPerfMetricsRef.current.set(requestId, perfRecord)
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
        activeConversationId: targetConversation.id,
        conversation: erroredConversation,
        messages: erroredConversation.messages,
        apiMessages: nextApiMessages,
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
  }, [activeConversation, aiProviderState, appendConversationMessages, availableAIProviders, buildConversationWithProviderId, composerEditState, composerImages, composerStateRef, conversationLoadRequestRef, effectiveAutoApprovalEnabled, getAIAssistantFirstReply, globalAISettings, isQueueBlocked, normalizedGlobalAISettings.slashCommands, onWorkspaceTabStateChange, panelInstanceKey, panelState.activeConversationId, panelState.activeRequestId, panelState.requestPhase, pendingConversationIdRef, requestConversationSmoothScrollToBottom, resetComposerEditState, resolveAIRequestModelMeta, resolveAvailableProviderId, resolveRequestContextTokensHint, saveConversationSnapshot, setComposerEditState, setComposerImages, setComposerInputValue, setPanelState, shouldLockAssistantCollaboration, temporarySessionEnabled, terminalId, terminalOutputCharacterLimit, terminalOutputLineLimit, truncateConversationAfterMessage, workspaceTabId])
  const handleFollowupResponse = useCallback(async (payload: Record<string, unknown>) => {
    if (!payload || typeof payload !== 'object') {
      return false
    }
    const requestId = typeof payload.requestId === 'string' ? payload.requestId.trim() : ''
    if (!requestId) {
      return false
    }
    const followupImages = normalizeMessageImages(payload.images)
    try {
      await resolveAIChatFollowup(requestId, payload.answer, followupImages)
      setPanelState(panelInstanceKey, (current) => ({
        ...current,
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
      }))
      return true
    } catch {}
    const currentPanel = terminalPanelsRef.current[panelInstanceKey] || null
    const currentConversation = currentPanel?.conversation || activeConversation
    const currentConversationToolScope = typeof currentConversation?.toolScope === 'string' ? currentConversation.toolScope.trim() : ''
    const currentConversationToolScopeSlot = typeof currentConversation?.toolScopeSlot === 'string' ? currentConversation.toolScopeSlot.trim() : ''
    if (!currentConversation?.id) {
      return false
    }
    const { readableText, content: followupContent } = buildAIFollowupAnswerPayload(payload.answer as string | AIMessage)
    if (!readableText || !followupContent) {
      return false
    }
    const currentMessages = Array.isArray(currentPanel?.messages) ? currentPanel.messages : (Array.isArray(currentConversation.messages) ? currentConversation.messages : [])
    const currentApiMessages = Array.isArray(currentPanel?.apiMessages) ? currentPanel.apiMessages : (Array.isArray(currentConversation.apiMessages) ? currentConversation.apiMessages : [])
    const followupMessage = findLatestAIFollowupMessageByRequestId(currentMessages, requestId)
    const followupMessageId = typeof followupMessage?.id === 'string' ? followupMessage.id.trim() : ''
    const timestamp = Date.now()
    const userMessageId = `${followupMessageId || requestId}-followup-answer-${timestamp}`
    const rawFollowupSettings = currentConversation?.settings && typeof currentConversation.settings === 'object' ? currentConversation.settings as Record<string, unknown> : null
    const followupProviderId = typeof rawFollowupSettings?.currentProviderId === 'string' ? rawFollowupSettings.currentProviderId.trim() : ''
    const requestModelMeta = resolveAIRequestModelMeta(followupProviderId)
    const userMessage = {
      id: userMessageId,
      kind: 'user',
      text: readableText,
      images: followupImages,
      time: formatMessageTime(),
      extra: requestModelMeta,
    }
    const resolvedMessages = currentMessages.map((message) => {
      if (!followupMessageId || message?.id !== followupMessageId || message?.kind !== 'followup') {
        return message
      }
      return {
        ...message,
        status: AI_FOLLOWUP_COMPLETED_STATUS_KEY,
        requestId: '',
      }
    })
    const nextMessages = [...resolvedMessages, userMessage]
    const nextApiMessages = [
      ...currentApiMessages,
      createAPIHistoryMessage({
        role: 'user',
        content: followupContent,
        messageId: `api-user-followup-${timestamp}`,
        uiMessageIds: [userMessageId],
        images: followupImages,
        ts: timestamp,
      }),
    ]
    const requestMessages = buildRequestMessages(nextApiMessages)
    const nextRequestId = `ai-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const assistantMessage = {
      id: nextRequestId,
      turnId: nextRequestId,
      kind: 'assistant',
      text: '▍',
      time: formatMessageTime(),
      metrics: [],
      streaming: true,
      extra: {
        apiLengthBefore: nextApiMessages.length,
        statusStartedAtMs: Date.now(),
        firstTokenAtMs: 0,
        requestStatusLive: true,
        errorText: '',
      },
    }
    const persistedConversation = {
      ...currentConversation,
      updatedAt: Date.now(),
      status: 'streaming',
      messages: nextMessages,
      apiMessages: nextApiMessages,
    }
    const nextConversation = {
      ...persistedConversation,
      messages: [...nextMessages, assistantMessage],
    }
    requestConversationSmoothScrollToBottom()
    if (!currentConversation.transient) {
      setConversationList((prev) => upsertConversationSummary(prev, persistedConversation))
    }
    setPanelState(panelInstanceKey, {
      activeConversationId: currentConversation.id,
      conversation: nextConversation,
      messages: nextConversation.messages,
      apiMessages: nextApiMessages,
      activeRequestId: nextRequestId,
      activeAssistantMessageId: nextRequestId,
      activeToolExecution: null,
      toolApprovalMode: '',
      requestPhase: 'streaming',
      runtimePhase: 'api_request',
      queuedSubmission: null,
      isFlushingQueuedSubmission: false,
      skipNextAutomaticRequest: false,
      resumeAfterCancelRequestId: '',
      recoverableToolStopReason: '',
      lastAssistantTurnId: nextRequestId,
      lastTurnBusinessMessageKind: '',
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
      await startAIChat(nextRequestId, {
        conversationId: currentConversation.id,
        sessionId: terminalId,
        autoApprove: effectiveAutoApprovalEnabled,
        skipNextAutomaticRequest: false,
        contextTokens: resolveRequestContextTokensHint({
          conversationId: currentConversation.id,
          baseApiMessages: currentApiMessages,
          pendingText: followupContent,
          pendingImageCount: followupImages.length,
          providerId: followupProviderId || effectiveProviderId,
        }),
        toolScope: currentConversationToolScope || undefined,
        toolScopeSlot: currentConversationToolScopeSlot || undefined,
        messages: requestMessages,
      })
      return true
    } catch (error) {
      const errorText = error instanceof Error ? error.message : translate('请求失败')
      const erroredConversation = {
        ...nextConversation,
        updatedAt: Date.now(),
        status: 'error',
        messages: nextConversation.messages.map((message) => {
          if (message.id !== nextRequestId || message.kind !== 'assistant') {
            return message
          }
          return {
            ...message,
            text: '',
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
        activeConversationId: currentConversation.id,
        conversation: erroredConversation,
        messages: erroredConversation.messages,
        apiMessages: nextApiMessages,
        activeRequestId: '',
        activeAssistantMessageId: '',
        activeToolExecution: null,
        requestPhase: 'idle',
        toolApprovalMode: '',
        runtimePhase: 'ready',
        queuedSubmission: null,
        isFlushingQueuedSubmission: false,
        skipNextAutomaticRequest: false,
        resumeAfterCancelRequestId: '',
        recoverableToolStopReason: '',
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
  }, [activeConversation, effectiveAutoApprovalEnabled, effectiveProviderId, panelInstanceKey, panelState.activeConversationId, requestConversationSmoothScrollToBottom, resolveAIRequestModelMeta, resolveRequestContextTokensHint, saveConversationSnapshot, setPanelState, shouldLockAssistantCollaboration, terminalId])
  const handleConversationUserMessage = useCallback(async (payload: string | Record<string, unknown>) => {
    if (payload && typeof payload === 'object' && payload.kind === 'followup-response') {
      if (collaborationFollowupInteractionLocked) {
        return false
      }
      return handleFollowupResponse(payload)
    }
    const text = typeof payload === 'string' ? payload : ''
    return handleSendMessage(text, { images: [] })
  }, [collaborationFollowupInteractionLocked, handleFollowupResponse, handleSendMessage])
  const handleComposerSendMessage = useCallback(async (text: string, sendOptionsOrEditState: Record<string, unknown> | null = null, explicitEditState: Record<string, unknown> | null = null, runtimeOptions: Record<string, unknown> = {}) => {
    const pendingFollowupRequestId = panelState.collaborationAwaitingManualFollowup ? panelState.collaborationFollowupRequestId : ''
    if (pendingFollowupRequestId) {
      const followupImages = normalizeMessageImages(sendOptionsOrEditState?.images)
      const accepted = await handleFollowupResponse({
        kind: 'followup-response',
        requestId: pendingFollowupRequestId,
        answer: typeof text === 'string' ? text : '',
        images: followupImages,
      })
      if (accepted !== false) {
        resetComposerEditState()
      }
      return accepted
    }
    return handleSendMessage(text, sendOptionsOrEditState, explicitEditState, runtimeOptions)
  }, [handleFollowupResponse, handleSendMessage, panelState.collaborationAwaitingManualFollowup, panelState.collaborationFollowupRequestId, resetComposerEditState])
  useEffect(() => {
    const handleStartThemeTuning = (event: Event) => {
      const detail = (event as CustomEvent).detail || {}
      const targetSessionId = typeof detail?.sessionId === 'string' ? detail.sessionId.trim() : ''
      const targetTerminalId = typeof detail?.terminalId === 'string' ? detail.terminalId.trim() : ''
      const targetTabId = typeof detail?.tabId === 'string' ? detail.tabId.trim() : ''
      const slot = typeof detail?.slot === 'string' ? detail.slot.trim() : ''
      if (
        !isWorkspaceTabActive
        || (targetTabId && targetTabId !== workspaceTabId)
        || (sessionId || '').trim() !== targetSessionId
        || (terminalId || '').trim() !== targetTerminalId
      ) {
        return
      }
      if (slot !== 'light' && slot !== 'dark') {
        return
      }
      setThemeToolPreview(null)
      const starterText = slot === 'light'
        ? '请帮我实时调整当前浅色主题包的配色,先调用 help,随后只用 preview 或 inspect 逐步预览,满意后再 commit.'
        : '请帮我实时调整当前深色主题包的配色,先调用 help,随后只用 preview 或 inspect 逐步预览,满意后再 commit.'
      void handleSendMessage(starterText, { images: [] }, null, {
        toolScope: 'theme_tuning',
        toolScopeSlot: slot,
        forceNewConversation: true,
      })
    }
    window.addEventListener('ai-theme-tuning-start', handleStartThemeTuning)
    return () => window.removeEventListener('ai-theme-tuning-start', handleStartThemeTuning)
  }, [handleSendMessage, isWorkspaceTabActive, sessionId, terminalId, workspaceTabId])
  const resolveRetryContextTokensHint = useCallback((conversationId: string, baseApiMessages: unknown[]) => {
    const rawSettings = activeConversation?.settings && typeof activeConversation.settings === 'object' ? activeConversation.settings as Record<string, unknown> : null
    const providerId = typeof rawSettings?.currentProviderId === 'string' && rawSettings.currentProviderId.trim()
      ? rawSettings.currentProviderId.trim()
      : effectiveProviderId
    return resolveRequestContextTokensHint({
      conversationId,
      baseApiMessages,
      pendingText: '',
      pendingImageCount: 0,
      providerId,
    })
  }, [activeConversation, effectiveProviderId, resolveRequestContextTokensHint])
  const {
    handleRetryUserMessage,
    handleRetryAssistantMessage,
    handleEditUserMessage,
    handleDeleteMessage,
  } = useAIChatRetryEditFlow({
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
    resolveContextTokensHint: resolveRetryContextTokensHint,
    t,
  })
  const {
    handleCondenseContext,
    continueAIConversationSummarySubtask,
    runAIConversationSummarySubtaskFlow,
    handleCondenseContextFullSummary,
  } = useAIChatCondenseFlow({
    activeConversation,
    isArchivedAgentConversation,
    runtimePhase,
    isCondensingContext: panelState.isCondensingContext,
    panelInstanceKey,
    terminalId,
    terminalPanelsRef,
    setConversationList,
    setPanelState,
    rebuildAIConversationTokenLedger,
    handleSendMessage,
    setComposerInputValue,
    setComposerImages,
    showAlert,
    t,
    conversationLoadRequestRef,
  })
  const resumeAIChatFromConversation = useCallback(async (conversationSnapshot: AIConversationSnapshot, targetPanelKey = panelInstanceKey, options: Record<string, unknown> = {}) => {
    if (!conversationSnapshot || !effectiveProviderId) {
      return false
    }
    const normalizedOptions = options && typeof options === 'object' ? options : {}
    const requestApiMessages = Array.isArray(conversationSnapshot.apiMessages) ? conversationSnapshot.apiMessages : []
    if (requestApiMessages.length === 0) {
      return false
    }
    const requestMessages = buildRequestMessages(requestApiMessages)
    const requestId = `ai-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const keepCollaborationActive = normalizedOptions.keepCollaborationActive === true
    const collaborationMode = keepCollaborationActive
      ? (typeof normalizedOptions.collaborationMode === 'string' && normalizedOptions.collaborationMode.trim() ? normalizedOptions.collaborationMode.trim() : 'summary_subtask')
      : ''
    const collaborationStatusText = typeof normalizedOptions.collaborationStatusText === 'string' ? normalizedOptions.collaborationStatusText : ''
    const collaborationStatusReasoningText = typeof normalizedOptions.collaborationStatusReasoningText === 'string' ? normalizedOptions.collaborationStatusReasoningText : ''
    const recoverableToolStopReason = typeof normalizedOptions.recoverableToolStopReason === 'string' ? normalizedOptions.recoverableToolStopReason : ''
    const autoRecoverySubtaskHops = Number.isFinite(Number(normalizedOptions.autoRecoverySubtaskHops))
      ? Math.max(0, Math.trunc(Number(normalizedOptions.autoRecoverySubtaskHops)))
      : 0
    const assistantMessage = {
      id: requestId,
      turnId: requestId,
      kind: 'assistant',
      text: '▍',
      time: formatMessageTime(),
      metrics: [],
      streaming: true,
      extra: {
        apiLengthBefore: requestApiMessages.length,
        statusStartedAtMs: Date.now(),
        firstTokenAtMs: 0,
        requestStatusLive: true,
        errorText: '',
      },
    }
    const nextConversation = {
      ...conversationSnapshot,
      updatedAt: Date.now(),
      status: 'streaming',
      messages: [...(conversationSnapshot.messages || []), assistantMessage],
      apiMessages: requestApiMessages,
    }

    requestConversationSmoothScrollToBottom()
    if (!conversationSnapshot.transient) {
      setConversationList((prev) => upsertConversationSummary(prev, nextConversation))
    }
    setPanelState(targetPanelKey, {
      activeConversationId: conversationSnapshot.id,
      conversation: nextConversation,
      messages: nextConversation.messages,
      apiMessages: requestApiMessages,
      activeRequestId: requestId,
      activeAssistantMessageId: requestId,
      activeToolExecution: null,
      requestPhase: 'streaming',
      runtimePhase: 'api_request',
      queuedSubmission: null,
      isFlushingQueuedSubmission: false,
      skipNextAutomaticRequest: false,
      resumeAfterCancelRequestId: '',
      recoverableToolStopReason: '',
      lastAssistantTurnId: requestId,
      lastTurnBusinessMessageKind: '',
      isCondensingContext: keepCollaborationActive,
      collaborationLocked: keepCollaborationActive ? true : shouldLockAssistantCollaboration,
      collaborationActive: keepCollaborationActive,
      collaborationMode,
      collaborationStreamBuffer: '',
      collaborationAwaitingManualFollowup: false,
      collaborationFollowupRequestId: '',
      collaborationInterruptedRequestId: '',
      collaborationStatusStartedAtMs: keepCollaborationActive ? Date.now() : 0,
      collaborationStatusFirstTokenAtMs: 0,
      collaborationStatusText: keepCollaborationActive ? collaborationStatusText : '',
      collaborationStatusReasoningText: keepCollaborationActive ? collaborationStatusReasoningText : '',
    })

    try {
      await startAIChat(requestId, {
        conversationId: conversationSnapshot.id,
        sessionId: terminalId,
        autoApprove: effectiveAutoApprovalEnabled,
        skipNextAutomaticRequest: false,
        toolScope: typeof conversationSnapshot?.toolScope === 'string' && conversationSnapshot.toolScope.trim() ? conversationSnapshot.toolScope.trim() : undefined,
        toolScopeSlot: typeof conversationSnapshot?.toolScopeSlot === 'string' && conversationSnapshot.toolScopeSlot.trim() ? conversationSnapshot.toolScopeSlot.trim() : undefined,
        autoRecoverySubtaskHops,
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
          return {
            ...message,
            text: '',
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

      setPanelState(targetPanelKey, {
        activeConversationId: conversationSnapshot.id,
        conversation: erroredConversation,
        messages: erroredConversation.messages,
        apiMessages: requestApiMessages,
        activeRequestId: '',
        activeAssistantMessageId: '',
        activeToolExecution: null,
        requestPhase: 'idle',
        toolApprovalMode: '',
        runtimePhase: 'ready',
        queuedSubmission: null,
        isFlushingQueuedSubmission: false,
        skipNextAutomaticRequest: false,
        resumeAfterCancelRequestId: '',
        recoverableToolStopReason,
        isCondensingContext: false,
        collaborationLocked: false,
        collaborationActive: false,
        collaborationMode: '',
        collaborationStreamBuffer: '',
        collaborationAwaitingManualFollowup: false,
        collaborationFollowupRequestId: '',
      })
      await saveConversationSnapshot(erroredConversation, targetPanelKey)
      return false
    }
  }, [effectiveAutoApprovalEnabled, effectiveProviderId, panelInstanceKey, requestConversationSmoothScrollToBottom, saveConversationSnapshot, setPanelState, shouldLockAssistantCollaboration, terminalId])
  return {
    handleSendMessage,
    handleFollowupResponse,
    handleConversationUserMessage,
    handleComposerSendMessage,
    handleRetryUserMessage,
    handleRetryAssistantMessage,
    handleEditUserMessage,
    handleDeleteMessage,
    handleCondenseContext,
    continueAIConversationSummarySubtask,
    runAIConversationSummarySubtaskFlow,
    handleCondenseContextFullSummary,
    resumeAIChatFromConversation,
  }
}
