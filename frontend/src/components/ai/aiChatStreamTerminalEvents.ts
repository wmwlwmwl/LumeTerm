import type { AIChatStreamEventContext } from './aiChatStreamEventContext.ts'
import { AI_CONVERSATION_DIFF_SUCCESS_STATUSES, AI_FOLLOWUP_PENDING_STATUS_KEY, dropAssistantTurnMessages, normalizeAIMessageStatus } from './aiChatLogic.ts'
import { formatMessageTime } from './aiTimeFormat.ts'
import { t as translate } from '../../i18n.ts'

const AI_CHAT_STREAM_TERMINAL_EVENT_KINDS = new Set<string>([
  'tool_rejected',
  'automatic_request_skipped',
  'error',
  'cancelled',
])

export function isAIChatStreamTerminalEvent(kind: string) {
  return AI_CHAT_STREAM_TERMINAL_EVENT_KINDS.has(kind)
}

export function handleAIChatStreamTerminalEvent(payload: any, ctx: AIChatStreamEventContext) {
  const {
    matchedPanelKey,
    requestId,
    matchedPanel,
    conversation,
    freshPanel,
    setPanelState,
    playAISound,
    saveConversationSnapshot,
    resumeAIChatFromConversation,
  } = ctx

      if (payload.kind === 'tool_rejected') {
        let nextConversation = null
        const shouldResumeAfterCancel = matchedPanel.resumeAfterCancelRequestId === requestId
        setPanelState(matchedPanelKey, (current) => {
          const assistantMessageId = current.activeAssistantMessageId || requestId
          const nextMessages = current.messages.map((message) => {
            if (message.id === assistantMessageId && message.kind === 'assistant') {
              return {
                ...message,
                metrics: Array.isArray(message.metrics) ? message.metrics : [],
                streaming: false,
                extra: {
                  ...(message.extra || {}),
                  requestStatusLive: false,
                },
              }
            }
            if ((message.kind === 'tool' || message.kind === 'command') && AI_CONVERSATION_DIFF_SUCCESS_STATUSES.size >= 0 && ['待批准', '执行中', AI_FOLLOWUP_PENDING_STATUS_KEY, '排队中, 等待终端空闲'].includes(normalizeAIMessageStatus(message.status))) {
              return {
                ...message,
                status: '已拒绝',
              }
            }
            return message
          })
          nextConversation = current.conversation
            ? {
                ...current.conversation,
                updatedAt: Date.now(),
                status: 'idle',
                messages: nextMessages,
                apiMessages: Array.isArray(current.apiMessages) ? [...current.apiMessages] : [],
              }
            : null
          return {
            ...current,
            activeRequestId: '',
            activeAssistantMessageId: '',
            requestPhase: 'idle',
            toolApprovalMode: '',
            runtimePhase: 'ready',
            skipNextAutomaticRequest: false,
            resumeAfterCancelRequestId: '',
            conversation: nextConversation || current.conversation,
            messages: nextMessages,
            activeToolExecution: null,
            recoverableToolStopReason: 'rejected',
            collaborationLocked: false,
            collaborationActive: false,
            collaborationMode: '',
            collaborationStreamBuffer: '',
            collaborationAwaitingManualFollowup: false,
            collaborationFollowupRequestId: '',
          }
        })
        if (nextConversation) {
          if (shouldResumeAfterCancel) {
            void (async () => {
              const resumed = await resumeAIChatFromConversation(nextConversation, matchedPanelKey)
              if (!resumed) {
                await saveConversationSnapshot(nextConversation, matchedPanelKey)
              }
            })()
          } else {
            void saveConversationSnapshot(nextConversation, matchedPanelKey)
          }
        }
        return
      }


      if (payload.kind === 'automatic_request_skipped') {
        let nextConversation = null
        setPanelState(matchedPanelKey, (current) => {
          const shouldKeepCollaborationLock = current.collaborationLocked && !current.collaborationAwaitingManualFollowup && Boolean(current.queuedSubmission)
          nextConversation = current.conversation
            ? {
                ...current.conversation,
                updatedAt: Date.now(),
                status: 'idle',
                messages: Array.isArray(current.messages) ? [...current.messages] : [],
                apiMessages: Array.isArray(current.apiMessages) ? [...current.apiMessages] : [],
              }
            : null
          return {
            ...current,
            activeRequestId: '',
            activeAssistantMessageId: '',
            activeToolExecution: null,
            requestPhase: 'idle',
            toolApprovalMode: '',
            runtimePhase: 'ready',
            skipNextAutomaticRequest: false,
            conversation: nextConversation || current.conversation,
            recoverableToolStopReason: '',
            collaborationLocked: shouldKeepCollaborationLock,
            collaborationActive: false,
            collaborationMode: '',
            collaborationStreamBuffer: '',
            collaborationAwaitingManualFollowup: current.collaborationAwaitingManualFollowup,
            collaborationFollowupRequestId: current.collaborationAwaitingManualFollowup ? current.collaborationFollowupRequestId : '',
          }
        })
        if (nextConversation) {
          void saveConversationSnapshot(nextConversation, matchedPanelKey)
        }
        return
      }


      if (payload.kind === 'error') {
        const assistantMessageId = freshPanel.activeAssistantMessageId || requestId
        const finalErrorText = payload.error || translate('请求失败')
        playAISound('progress')

        const nextMessages = freshPanel.messages
          .filter((message) => !(message.id === `${assistantMessageId}-reasoning` && message.kind === 'reasoning'))
          .map((message) => {
            if (message.id !== assistantMessageId || message.kind !== 'assistant') {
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
                errorText: finalErrorText,
              },
            }
          })
        // 自动恢复等收尾流程会先清掉当前 assistant 气泡（activeAssistantMessageId 置空），
        // 错误事件到达时已找不到可挂载 errorText 的消息。此时若静默收尾，面板表现就是
        // 「AI 不回话、任务被暂停」却看不到任何失败原因。这里兜底追加一张独立错误卡；
        // 该卡只存在于 messages，不写入 apiMessages，不会污染后续请求上下文。
        let visibleMessages = nextMessages
        if (!nextMessages.some((message) => message.id === assistantMessageId && message.kind === 'assistant')) {
          const normalizedErrorText = finalErrorText.trim()
          const lastIndex = nextMessages.length - 1
          const lastMessage = lastIndex >= 0 ? nextMessages[lastIndex] : null
          const lastErrorText = lastMessage?.kind === 'assistant' && typeof lastMessage.extra?.errorText === 'string'
            ? lastMessage.extra.errorText.trim()
            : ''
          if (lastMessage?.kind === 'assistant' && lastErrorText && lastErrorText === normalizedErrorText) {
            // 「继续任务」等重试导致的连续同文错误：刷新时间而不是堆叠重复错误卡
            visibleMessages = nextMessages.map((message, index) => (
              index === lastIndex ? { ...message, time: formatMessageTime() } : message
            ))
          } else {
            visibleMessages = [...nextMessages, {
              id: `${assistantMessageId}-error`,
              turnId: assistantMessageId,
              kind: 'assistant',
              text: '',
              time: formatMessageTime(),
              metrics: [],
              streaming: false,
              extra: {
                requestStatusLive: false,
                errorText: finalErrorText,
              },
            }]
          }
        }
        const nextConversation = {
          ...conversation,
          updatedAt: Date.now(),
          status: 'error',
          messages: visibleMessages,
          apiMessages: freshPanel.apiMessages,
        }

        setPanelState(matchedPanelKey, {
          ...freshPanel,
          activeRequestId: '',
          activeAssistantMessageId: '',
          activeToolExecution: null,
          requestPhase: 'idle',
          toolApprovalMode: '',
          runtimePhase: 'ready',
          skipNextAutomaticRequest: false,
          isCondensingContext: false,
          conversation: nextConversation,
          messages: visibleMessages,
          apiMessages: freshPanel.apiMessages,
          recoverableToolStopReason: '',
          collaborationLocked: false,
          collaborationActive: false,
          collaborationMode: '',
          collaborationStreamBuffer: '',
          collaborationAwaitingManualFollowup: false,
          collaborationFollowupRequestId: '',
        })

        void saveConversationSnapshot(nextConversation, matchedPanelKey)
        return
      }


      if (payload.kind === 'cancelled') {
        const assistantMessageId = freshPanel.activeAssistantMessageId || requestId
        const nextMessages = dropAssistantTurnMessages(freshPanel.messages, assistantMessageId)
        const nextConversation = {
          ...conversation,
          updatedAt: Date.now(),
          status: 'idle',
          messages: nextMessages,
          apiMessages: freshPanel.apiMessages,
        }

        setPanelState(matchedPanelKey, {
          ...freshPanel,
          activeRequestId: '',
          activeAssistantMessageId: '',
          activeToolExecution: null,
          requestPhase: 'idle',
          toolApprovalMode: '',
          runtimePhase: 'ready',
          skipNextAutomaticRequest: false,
          isCondensingContext: false,
          conversation: nextConversation,
          messages: nextMessages,
          apiMessages: freshPanel.apiMessages,
          recoverableToolStopReason: '',
          collaborationLocked: false,
          collaborationActive: false,
          collaborationMode: '',
          collaborationStreamBuffer: '',
          collaborationAwaitingManualFollowup: false,
          collaborationFollowupRequestId: '',
        })

        void saveConversationSnapshot(nextConversation, matchedPanelKey)
        return
      }

}
