import { useCallback } from 'react'
import type * as React from 'react'
import { getLanguage, type I18nKey } from '../../i18n.ts'
import { findAIWorkspaceConversationTab } from '../../utils/aiWorkspaceTabs.ts'
import { condenseAIConversationContext, createAIConversationSummarySubtask, deleteAIConversation, getAIConversation, normalizeAIConversationSnapshot } from './aiConversationBridge.ts'
import type { AIConversationSnapshot, PanelState } from './aiChatLogic.ts'
import { buildAIConversationSummarySubtaskContinuePrompt } from './aiTimeFormat.ts'
import { upsertConversationSummary, type ConversationSummary } from './aiConversationSummary.ts'

type LooseT = (key: I18nKey, vars?: Record<string, unknown>) => string
type SetPanelState = (panelKey: string, updater: ((current: PanelState) => PanelState) | Partial<PanelState>) => PanelState

interface UseAIChatCondenseFlowOptions {
  activeConversation: AIConversationSnapshot | null
  isArchivedAgentConversation: boolean
  runtimePhase: string
  isCondensingContext: boolean
  panelInstanceKey: string
  terminalId: string
  terminalPanelsRef: React.RefObject<Record<string, PanelState>>
  setConversationList: React.Dispatch<React.SetStateAction<ConversationSummary[]>>
  setPanelState: SetPanelState
  rebuildAIConversationTokenLedger: (snapshot: AIConversationSnapshot, targetPanelKey?: string) => Promise<number>
  handleSendMessage: (
    text: string,
    sendOptionsOrEditState?: Record<string, unknown> | null,
    explicitEditState?: Record<string, unknown> | null,
    runtimeOptions?: Record<string, unknown>,
  ) => Promise<boolean>
  setComposerInputValue: React.Dispatch<React.SetStateAction<string>>
  setComposerImages: React.Dispatch<React.SetStateAction<string[]>>
  showAlert: (message: string) => Promise<void>
  t: LooseT
  conversationLoadRequestRef: React.RefObject<number>
}

export function useAIChatCondenseFlow({
  activeConversation,
  isArchivedAgentConversation,
  runtimePhase,
  isCondensingContext,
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
}: UseAIChatCondenseFlowOptions) {
  const handleCondenseContext = useCallback(async () => {
    if (!activeConversation || isArchivedAgentConversation || runtimePhase !== 'ready' || isCondensingContext) {
      return
    }
    setPanelState(panelInstanceKey, (current) => ({
      ...current,
      isCondensingContext: true,
    }))
    try {
      const result = await condenseAIConversationContext(activeConversation.id, terminalId)
      const nextSnapshot = normalizeAIConversationSnapshot((result as { snapshot?: unknown } | null)?.snapshot || result)
      setConversationList((prev) => upsertConversationSummary(prev, nextSnapshot))
      setPanelState(panelInstanceKey, (current) => ({
        ...current,
        conversation: nextSnapshot,
        messages: nextSnapshot.messages,
        apiMessages: nextSnapshot.apiMessages,
        contextTokenBreakdown: undefined,
        isCondensingContext: false,
      }))
      // 压缩改写了历史节点: 全量重建账本 (对每个节点重算并重新持久化压缩后的 Token)
      void rebuildAIConversationTokenLedger(nextSnapshot, panelInstanceKey)
    } catch {
      setPanelState(panelInstanceKey, (current) => ({
        ...current,
        isCondensingContext: false,
      }))
    }
  }, [activeConversation, panelInstanceKey, isCondensingContext, rebuildAIConversationTokenLedger, runtimePhase, setPanelState, terminalId])
  const continueAIConversationSummarySubtask = useCallback(async (conversationSnapshot: AIConversationSnapshot, continueText: string, options: Record<string, unknown> = {}) => {
    const nextConversationSnapshot = normalizeAIConversationSnapshot(conversationSnapshot)
    const normalizedContinueText = typeof continueText === 'string' ? continueText.trim() : ''
    const normalizedOptions = options && typeof options === 'object' ? options : {}
    const finalContinueText = buildAIConversationSummarySubtaskContinuePrompt(normalizedContinueText, getLanguage())
    if (!nextConversationSnapshot?.id || !finalContinueText) {
      return false
    }
    return handleSendMessage(finalContinueText, { images: [] }, null, {
      forceImmediate: true,
      targetConversationSnapshot: nextConversationSnapshot,
      autoRecoverySubtaskHops: Number.isFinite(Number(normalizedOptions.autoRecoverySubtaskHops))
        ? Math.max(0, Math.trunc(Number(normalizedOptions.autoRecoverySubtaskHops)))
        : undefined,
      navigationToken: typeof normalizedOptions.navigationToken === 'number' ? normalizedOptions.navigationToken : undefined,
      // 子会话清理/保留由流程自己处理，发送被打断时不要把继续提示词塞进用户可能已接管的子会话
      skipNavigationAbortSave: true,
    })
  }, [handleSendMessage])
  const runAIConversationSummarySubtaskFlow = useCallback(async (conversationSnapshot: AIConversationSnapshot, options: Record<string, unknown> = {}) => {
    const nextConversationSnapshot = normalizeAIConversationSnapshot(conversationSnapshot)
    const normalizedOptions = options && typeof options === 'object' ? options : {}
    const summaryRequestId = typeof normalizedOptions.requestId === 'string' && normalizedOptions.requestId.trim()
      ? normalizedOptions.requestId.trim()
      : `summary-subtask-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const preserveExistingCollaboration = normalizedOptions.preserveExistingCollaboration === true
    const flowNavigationToken = conversationLoadRequestRef.current
    // 用户已打开或接管子会话时不能删，否则会连带删掉用户在里面的消息
    const isChildConversationInUse = (childId: string) => (
      terminalPanelsRef.current?.[panelInstanceKey]?.activeConversationId === childId || Boolean(findAIWorkspaceConversationTab(childId))
    )
    const discardUnusedChildConversation = async (childId: string) => {
      if (!childId || isChildConversationInUse(childId)) {
        return
      }
      const latestSnapshot = await getAIConversation(childId).catch(() => null)
      if (!latestSnapshot || (latestSnapshot.messages?.length || 0) > 0) {
        return
      }
      // 读取期间用户可能已打开/接管子会话，删除前再确认一次
      if (isChildConversationInUse(childId)) {
        return
      }
      await deleteAIConversation(childId).catch(() => {})
    }
    if (!nextConversationSnapshot?.id) {
      return false
    }
    if (!preserveExistingCollaboration) {
      setComposerInputValue('')
      setComposerImages([])
      setPanelState(panelInstanceKey, (current) => ({
        ...current,
        activeRequestId: summaryRequestId,
        isCondensingContext: true,
        collaborationLocked: true,
        collaborationActive: true,
        collaborationMode: 'summary_subtask',
        collaborationStreamBuffer: '',
        collaborationAwaitingManualFollowup: false,
        collaborationFollowupRequestId: '',
        collaborationPendingMode: '',
        collaborationPendingRequestId: '',
        collaborationInterruptedRequestId: '',
        collaborationStatusStartedAtMs: Date.now(),
        collaborationStatusFirstTokenAtMs: 0,
        collaborationStatusText: '',
        collaborationStatusReasoningText: '',
      }))
    }
    try {
      const subtaskResult = await createAIConversationSummarySubtask(nextConversationSnapshot.id, terminalId, summaryRequestId)
      const childSnapshot = normalizeAIConversationSnapshot(subtaskResult?.snapshot || subtaskResult)
      const continueText = typeof subtaskResult?.continueText === 'string' ? subtaskResult.continueText.trim() : ''
      // 摘要生成期间用户已显式导航（切换会话/返回首页）：静默结束，清理刚创建的子会话。
      if (conversationLoadRequestRef.current !== flowNavigationToken) {
        if (childSnapshot?.id) {
          void discardUnusedChildConversation(childSnapshot.id)
        }
        return false
      }
      if (!childSnapshot?.id || !continueText) {
        throw new Error(t('摘要创建子任务失败'))
      }
      const accepted = await continueAIConversationSummarySubtask(childSnapshot, continueText, {
        autoRecoverySubtaskHops: Number.isFinite(Number(normalizedOptions.autoRecoverySubtaskHops))
          ? Math.max(0, Math.trunc(Number(normalizedOptions.autoRecoverySubtaskHops)))
          : undefined,
        navigationToken: flowNavigationToken,
      })
      if (!accepted) {
        if (conversationLoadRequestRef.current !== flowNavigationToken) {
          void discardUnusedChildConversation(childSnapshot.id)
          return false
        }
        throw new Error(t('摘要创建子任务失败'))
      }
      return true
    } catch (error) {
      if (conversationLoadRequestRef.current !== flowNavigationToken) {
        return false
      }
      const interruptedRequestId = typeof terminalPanelsRef.current?.[panelInstanceKey]?.collaborationInterruptedRequestId === 'string'
        ? terminalPanelsRef.current[panelInstanceKey].collaborationInterruptedRequestId.trim()
        : ''
      if (interruptedRequestId !== summaryRequestId) {
        const message = error instanceof Error && error.message ? error.message : t('摘要创建子任务失败')
        await showAlert(message)
      }
      setPanelState(panelInstanceKey, (current) => ({
        ...current,
        activeRequestId: '',
        // 必须连请求相位一起复位：只清 activeRequestId 会让面板停在「生成中」
        // （requestPhase='streaming' 时底部仍是停止按钮），而停止按钮因为拿不到
        // requestId 直接空转，用户既看不到结束、也点不动停止。
        activeAssistantMessageId: '',
        activeToolExecution: null,
        requestPhase: 'idle',
        runtimePhase: 'ready',
        toolApprovalMode: '',
        isCondensingContext: false,
        collaborationLocked: false,
        collaborationActive: false,
        collaborationMode: '',
        collaborationStreamBuffer: '',
        collaborationAwaitingManualFollowup: false,
        collaborationFollowupRequestId: '',
        collaborationPendingMode: '',
        collaborationPendingRequestId: '',
        collaborationInterruptedRequestId: '',
        collaborationStatusStartedAtMs: 0,
        collaborationStatusFirstTokenAtMs: 0,
        collaborationStatusText: '',
        collaborationStatusReasoningText: '',
      }))
      return false
    }
  }, [continueAIConversationSummarySubtask, conversationLoadRequestRef, panelInstanceKey, setComposerImages, setComposerInputValue, setPanelState, showAlert, t, terminalId])
  const handleCondenseContextFullSummary = useCallback(async () => {
    if (!activeConversation || runtimePhase !== 'ready' || isCondensingContext) {
      return
    }
    void runAIConversationSummarySubtaskFlow(activeConversation)
  }, [activeConversation, isCondensingContext, runAIConversationSummarySubtaskFlow, runtimePhase])
  return {
    handleCondenseContext,
    continueAIConversationSummarySubtask,
    runAIConversationSummarySubtaskFlow,
    handleCondenseContextFullSummary,
  }
}
