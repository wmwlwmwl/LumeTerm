import type { AIChatStreamEventContext } from './aiChatStreamEventContext.ts'
import { buildAIQueuedSubmission, dropAssistantTurnMessages, normalizeAICollaborationDecision, normalizeAICollaborationMode, normalizeAIContextTokensValue, parseAICollaborationStreamBuffer } from './aiChatLogic.ts'
import { disableAIChatCollaboration } from './aiChatBridge.ts'
import { normalizeAIConversationSnapshot } from './aiConversationBridge.ts'
import { upsertConversationSummary } from './aiConversationSummary.ts'

const AI_CHAT_STREAM_COLLABORATION_EVENT_KINDS = new Set<string>([
  'collaboration_pending',
  'collaboration_started',
  'collaboration_reasoning_delta',
  'collaboration_delta',
  'collaboration_context_condensed',
  'context_auto_condensed',
  'auto_recovery_started',
  'auto_recovery_status',
  'auto_recovery_run_full_summary',
  'collaboration_finished',
  'collaboration_force_user_takeover',
])

export function isAIChatStreamCollaborationEvent(kind: string) {
  return AI_CHAT_STREAM_COLLABORATION_EVENT_KINDS.has(kind)
}

export function handleAIChatStreamCollaborationEvent(payload: any, ctx: AIChatStreamEventContext) {
  const {
    matchedPanelKey,
    requestId,
    matchedPanel,
    conversation,
    setPanelState,
    shouldLockAssistantCollaboration,
    setComposerInputValue,
    setComposerImages,
    setConversationList,
    rebuildAIConversationTokenLedger,
    runAIConversationSummarySubtaskFlow,
  } = ctx

      if (payload.kind === 'collaboration_pending') {
        let shouldInterruptPendingCollaboration = false
        const pendingMode = normalizeAICollaborationMode(payload.mode)
        setPanelState(matchedPanelKey, (current) => {
          if (current.collaborationInterruptedRequestId === requestId || (pendingMode !== 'forced' && !shouldLockAssistantCollaboration)) {
            shouldInterruptPendingCollaboration = true
            return {
              ...current,
              collaborationLocked: false,
              collaborationActive: false,
              collaborationMode: '',
              collaborationStreamBuffer: '',
              collaborationAwaitingManualFollowup: false,
              collaborationFollowupRequestId: '',
              collaborationPendingMode: '',
              collaborationPendingRequestId: '',
              collaborationInterruptedRequestId: requestId,
              collaborationStatusStartedAtMs: 0,
              collaborationStatusFirstTokenAtMs: 0,
              collaborationStatusText: '',
              collaborationStatusReasoningText: '',
            }
          }
          return {
            ...current,
            collaborationPendingMode: pendingMode,
            collaborationPendingRequestId: requestId,
          }
        })
        if (shouldInterruptPendingCollaboration) {
          void disableAIChatCollaboration(requestId).catch(() => {})
        }
        return
      }


      if (payload.kind === 'collaboration_started') {
        if (matchedPanel.collaborationMode === 'summary_subtask') {
          return
        }
        setComposerInputValue('')
        setComposerImages([])
        setPanelState(matchedPanelKey, (current) => ({
          ...current,
          requestPhase: 'idle',
          activeToolExecution: null,
          collaborationLocked: true,
          collaborationActive: true,
          collaborationMode: normalizeAICollaborationMode(payload.mode),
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
        return
      }


      if (payload.kind === 'collaboration_reasoning_delta') {
        const nextDelta = typeof payload.delta === 'string' ? payload.delta : ''
        if (!nextDelta) {
          return
        }
        setPanelState(matchedPanelKey, (current) => ({
          ...current,
          collaborationStatusFirstTokenAtMs: current.collaborationStatusFirstTokenAtMs || Date.now(),
          collaborationStatusReasoningText: `${typeof current.collaborationStatusReasoningText === 'string' ? current.collaborationStatusReasoningText : ''}${nextDelta}`,
        }))
        return
      }


      if (payload.kind === 'collaboration_delta') {
        let streamedCollaborationText = null
        setPanelState(matchedPanelKey, (current) => {
          const nextDelta = typeof payload.delta === 'string' ? payload.delta : ''
          const nextBuffer = `${typeof current.collaborationStreamBuffer === 'string' ? current.collaborationStreamBuffer : ''}${nextDelta}`
          if (current.collaborationMode === 'summary_subtask') {
            const displayBuffer = nextBuffer
              .replace(/<subtask_title>[\s\S]*?<\/subtask_title>/giu, '')
              .replace(/<subtask_summary>/giu, '')
              .replace(/<\/subtask_summary>/giu, '')
              .trim()
            streamedCollaborationText = displayBuffer
            return {
              ...current,
              collaborationStreamBuffer: nextBuffer,
              collaborationStatusFirstTokenAtMs: current.collaborationStatusFirstTokenAtMs || (nextDelta.trim() ? Date.now() : 0),
              collaborationStatusText: displayBuffer,
            }
          }
          const parsedCollaborationBuffer = parseAICollaborationStreamBuffer(nextBuffer)
          if (parsedCollaborationBuffer.decision === 'continue') {
            streamedCollaborationText = parsedCollaborationBuffer.bodyText
          }
          return {
            ...current,
            collaborationStreamBuffer: nextBuffer,
            collaborationStatusFirstTokenAtMs: current.collaborationStatusFirstTokenAtMs || (nextDelta.trim() ? Date.now() : 0),
            collaborationStatusText: `${typeof current.collaborationStatusText === 'string' ? current.collaborationStatusText : ''}${nextDelta}`,
          }
        })
        if (streamedCollaborationText !== null) {
          setComposerInputValue(streamedCollaborationText)
        }
        return
      }


      if ((payload.kind === 'collaboration_context_condensed' || payload.kind === 'context_auto_condensed') && payload.snapshot) {
        const nextSnapshot = normalizeAIConversationSnapshot(payload.snapshot)
        setConversationList((prev) => upsertConversationSummary(prev, nextSnapshot))
        setPanelState(matchedPanelKey, (current) => {
          if (current.activeConversationId !== nextSnapshot.id) {
            return current
          }
          return {
            ...current,
            conversation: nextSnapshot,
            messages: nextSnapshot.messages,
            apiMessages: nextSnapshot.apiMessages,
            contextTokens: normalizeAIContextTokensValue(payload.newContextTokens),
            contextTokenBreakdown: undefined,
          }
        })
        void rebuildAIConversationTokenLedger(nextSnapshot, matchedPanelKey)
        return
      }

      if (payload.kind === 'auto_recovery_started') {
        const recoveryRequestId = typeof payload.recoveryRequestId === 'string' ? payload.recoveryRequestId.trim() : ''
        setComposerInputValue('')
        setComposerImages([])
        setPanelState(matchedPanelKey, (current) => {
          const previousAssistantMessageId = typeof current.activeAssistantMessageId === 'string' && current.activeAssistantMessageId.trim()
            ? current.activeAssistantMessageId.trim()
            : (typeof current.activeRequestId === 'string' ? current.activeRequestId.trim() : '')
          const nextMessages = dropAssistantTurnMessages(current.messages, previousAssistantMessageId)
          const nextConversation = current.conversation
            ? {
                ...current.conversation,
                messages: nextMessages,
              }
            : current.conversation
          return {
            ...current,
            conversation: nextConversation,
            messages: nextMessages,
            activeRequestId: recoveryRequestId || current.activeRequestId,
            activeAssistantMessageId: '',
            activeToolExecution: null,
            requestPhase: 'idle',
            runtimePhase: 'ready',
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
            collaborationStatusText: typeof payload.text === 'string' ? payload.text : '',
            collaborationStatusReasoningText: typeof payload.reasoningText === 'string' ? payload.reasoningText : '',
          }
        })
        return
      }


      if (payload.kind === 'auto_recovery_status') {
        setPanelState(matchedPanelKey, (current) => ({
          ...current,
          collaborationLocked: true,
          collaborationActive: true,
          collaborationMode: 'summary_subtask',
          collaborationStatusText: typeof payload.text === 'string' ? payload.text : '',
          collaborationStatusReasoningText: typeof payload.reasoningText === 'string' ? payload.reasoningText : '',
        }))
        return
      }


      if (payload.kind === 'auto_recovery_run_full_summary') {
        // 统一复用“手动全量摘要”的标准入口，不再保留自动链自己的特殊 requestId/协同态初始化路径
        // 这样子任务创建、摘要请求、继续任务都与手动全量摘要保持同一执行源
        void runAIConversationSummarySubtaskFlow(matchedPanel.conversation || conversation, {
          autoRecoverySubtaskHops: 1,
        })
        return
      }


      if (payload.kind === 'collaboration_finished') {
        if (matchedPanel.collaborationMode === 'summary_subtask') {
          return
        }
        const decision = normalizeAICollaborationDecision(payload.decision)
        const finalCollaborationText = typeof payload.text === 'string' ? payload.text : ''
        const isFallbackFollowup = decision === 'fallback_followup'
        setComposerImages([])
        if (decision === 'continue' && finalCollaborationText.trim()) {
          setComposerInputValue(finalCollaborationText)
          setPanelState(matchedPanelKey, (current) => ({
            ...current,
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
            queuedSubmission: buildAIQueuedSubmission({
              kind: 'chat',
              text: finalCollaborationText,
              images: [],
            }),
            isFlushingQueuedSubmission: false,
          }))
          return
        }
        setComposerInputValue('')
        setPanelState(matchedPanelKey, (current) => ({
          ...current,
          // fallback 追问：后端只发 collaboration_finished，不再补 runtime_phase ready
          // （completion / forced 分支都会补）。此时已无在途请求、只等用户回答追问，
          // 必须自行复位，否则 isAIQueueBlocked() 恒真，排队提交永远冲不出去。
          requestPhase: isFallbackFollowup ? 'idle' : current.requestPhase,
          runtimePhase: isFallbackFollowup ? 'ready' : current.runtimePhase,
          collaborationLocked: isFallbackFollowup ? false : current.collaborationLocked,
          collaborationActive: false,
          collaborationMode: '',
          collaborationStreamBuffer: '',
          collaborationAwaitingManualFollowup: isFallbackFollowup,
          collaborationFollowupRequestId: isFallbackFollowup ? requestId : '',
          collaborationPendingMode: '',
          collaborationPendingRequestId: '',
          collaborationInterruptedRequestId: '',
          collaborationStatusStartedAtMs: 0,
          collaborationStatusFirstTokenAtMs: 0,
          collaborationStatusText: '',
          collaborationStatusReasoningText: '',
        }))
        return
      }


      if (payload.kind === 'collaboration_force_user_takeover') {
        const takeoverText = typeof payload.text === 'string' ? payload.text.trim() : ''
        if (takeoverText) {
          setComposerInputValue((current) => {
            const currentValue = typeof current === 'string' ? current : ''
            return currentValue ? `${takeoverText}${currentValue}` : takeoverText
          })
        }
        return
      }

}
