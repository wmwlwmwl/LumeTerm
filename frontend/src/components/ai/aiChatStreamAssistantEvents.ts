import type { AIChatStreamEventContext } from './aiChatStreamEventContext.ts'
import { buildAIUpstreamTokenUsage, normalizeAIUpstreamTokenValue, AI_FOLLOWUP_PENDING_STATUS_KEY, buildMetrics, dropAssistantTurnMessages, insertMessageBeforeAssistant, isAIMessageBelongingToTurn, normalizeAIMessageStatus, resolveAIEventSound, trimLatestAssistantAPIHistoryMessage, updateAILastAssistantTurnState, upsertAPIHistoryMessage, upsertMessageBeforeAssistant } from './aiChatLogic.ts'
import { formatMessageTime } from './aiTimeFormat.ts'

const AI_CHAT_STREAM_ASSISTANT_EVENT_KINDS = new Set<string>([
  'assistant_retry_reset',
  'assistant_replace',
  'assistant_continue',
  'append_message',
  'upsert_message',
  'api_message_append',
])

export function isAIChatStreamAssistantEvent(kind: string) {
  return AI_CHAT_STREAM_ASSISTANT_EVENT_KINDS.has(kind)
}

export function handleAIChatStreamAssistantEvent(payload: any, ctx: AIChatStreamEventContext) {
  const {
    matchedPanelKey,
    requestId,
    matchedPanel,
    setPanelState,
    shouldLockAssistantCollaboration,
    setProviderBalanceRefreshSignal,
    playAISound,
    enrichAIChatCommandMessage,
    saveConversationSnapshot,
  } = ctx

      if (payload.kind === 'assistant_retry_reset') {
        const assistantMessageId = typeof payload.messageId === 'string' && payload.messageId.trim()
          ? payload.messageId.trim()
          : (matchedPanel.activeAssistantMessageId || requestId)
        setPanelState(matchedPanelKey, (current) => {
          const nextApiMessages = trimLatestAssistantAPIHistoryMessage(current.apiMessages)
          const nextMessages = (Array.isArray(current.messages) ? current.messages : [])
            .filter((message) => {
              if (!message || typeof message !== 'object') {
                return true
              }
              // 本回合 assistant 本体保留并重置，其余子消息（reasoning / tool / followup 等）全部丢弃：
              // 只按 turnId 匹配会漏掉历史快照中没有 turnId 的节点，回落 id 前缀一并覆盖。
              if (isAIMessageBelongingToTurn(message, assistantMessageId) && message.id !== assistantMessageId) {
                return false
              }
              return true
            })
            .map((message) => {
              if (message.id !== assistantMessageId || message.kind !== 'assistant') {
                return message
              }
              return {
                ...message,
                text: '▍',
                metrics: [],
                streaming: true,
                extra: {
                  ...(message.extra || {}),
                  // 该轮 assistant 的 API 记录刚被 trim 掉, 簿记必须同步收缩,
                  // 否则删除本节点时 apiLengthBefore 偏大会被判为无效而丢失锚点。
                  apiLengthBefore: nextApiMessages.length,
                  requestStatusLive: true,
                  firstTokenAtMs: 0,
                  statusStartedAtMs: Date.now(),
                  errorText: '',
                },
              }
            })
          return {
            ...current,
            activeAssistantMessageId: assistantMessageId,
            requestPhase: 'streaming',
            runtimePhase: 'api_request',
            messages: nextMessages,
            apiMessages: nextApiMessages,
            lastAssistantTurnId: assistantMessageId,
            lastTurnBusinessMessageKind: '',
          }
        })
        return
      }


      if (payload.kind === 'assistant_replace') {
        let snapshotBeforeAssistantMessagePersist = null
        setPanelState(matchedPanelKey, (current) => {
          const assistantMessageId = current.activeAssistantMessageId || requestId
          const nextMessages = current.messages.map((message) => {
            if (message.id !== assistantMessageId || message.kind !== 'assistant') {
              return message
            }
            return {
              ...message,
              text: typeof payload.text === 'string' ? payload.text : '',
              metrics: buildMetrics(payload),
              upstreamInputTokens: normalizeAIUpstreamTokenValue(payload.inputTokens),
              upstreamOutputTokens: normalizeAIUpstreamTokenValue(payload.outputTokens),
              streaming: Boolean(payload.streaming),
              extra: {
                ...(message.extra || {}),
                cacheReadTokens: Number.isFinite(Number(payload.cacheReadTokens)) ? Math.max(0, Math.trunc(Number(payload.cacheReadTokens))) : undefined,
                promptTokens: normalizeAIUpstreamTokenValue(payload.promptTokens),
                outputTokens: normalizeAIUpstreamTokenValue(payload.outputTokens),
                requestProviderType: typeof payload.requestProviderType === 'string' && payload.requestProviderType.trim() ? payload.requestProviderType.trim() : undefined,
                requestModelName: typeof payload.requestModelName === 'string' && payload.requestModelName.trim() ? payload.requestModelName.trim() : undefined,
                requestContextWindow: normalizeAIUpstreamTokenValue(payload.requestContextWindow) || undefined,
                requestStatusLive: false,
                finishedAtMs: Date.now(),
                errorText: '',
              },
            }
          })
          const upstreamTokenUsage = buildAIUpstreamTokenUsage(payload, current.upstreamInputTokens, current.upstreamOutputTokens)
          if (current.conversation) {
            snapshotBeforeAssistantMessagePersist = {
              ...current.conversation,
              upstreamInputTokens: upstreamTokenUsage.upstreamInputTokens,
              upstreamOutputTokens: upstreamTokenUsage.upstreamOutputTokens,
              updatedAt: Date.now(),
              status: current.conversation.status,
              // 落盘快照剔除本回合：必须连子卡片一起丢，只删 assistant/reasoning
              // 会留下无归属的 tool/command/mcp/followup 卡片（且 reasoning 的 id 是
              // `<id>-reasoning`，按 id 相等判断会漏删）。
              messages: dropAssistantTurnMessages(current.messages, assistantMessageId),
              apiMessages: Array.isArray(current.apiMessages) ? [...current.apiMessages] : [],
            }
          }
          return {
            ...current,
            conversation: current.conversation
              ? {
                  ...current.conversation,
                  upstreamInputTokens: upstreamTokenUsage.upstreamInputTokens,
                  upstreamOutputTokens: upstreamTokenUsage.upstreamOutputTokens,
                }
              : current.conversation,
            upstreamInputTokens: upstreamTokenUsage.upstreamInputTokens,
            upstreamOutputTokens: upstreamTokenUsage.upstreamOutputTokens,
            messages: nextMessages,
          }
        })
        setProviderBalanceRefreshSignal((current) => current + 1)
        if (snapshotBeforeAssistantMessagePersist) {
          void saveConversationSnapshot(snapshotBeforeAssistantMessagePersist, matchedPanelKey, { hydrate: false })
        }
        return
      }


      if (payload.kind === 'assistant_continue' && typeof payload.messageId === 'string' && payload.messageId.trim()) {
        let snapshotBeforeNextRequest = null
        setPanelState(matchedPanelKey, (current) => {
          if (current.conversation) {
            snapshotBeforeNextRequest = {
              ...current.conversation,
              updatedAt: Date.now(),
              status: 'streaming',
              messages: Array.isArray(current.messages) ? [...current.messages] : [],
              apiMessages: Array.isArray(current.apiMessages) ? [...current.apiMessages] : [],
            }
          }
          // 智能压缩就地重试：正式 AI 请求开始的这一刻已不属于助理协同态。
          // 收到 assistant_continue 且当前处于 summary_subtask 协同态时，退出协同态并回落为普通流式。
          const shouldExitSummarySubtaskCollaboration = current.collaborationMode === 'summary_subtask'
          return {
            ...current,
            activeAssistantMessageId: payload.messageId,
            activeToolExecution: null,
            requestPhase: 'streaming',
            messages: [
              ...(Array.isArray(current.messages) ? current.messages : []),
              {
                id: payload.messageId,
                turnId: payload.messageId,
                kind: 'assistant',
                text: '▍',
                time: formatMessageTime(),
                metrics: buildMetrics(payload),
                streaming: true,
                extra: {
                  // 续跑轮次同样要写入簿记: 该轮若请求失败不会产生 API 记录,
                  // 删除这条错误 assistant 时需要靠它定位截断点, 不能让 API 历史被清空。
                  apiLengthBefore: Array.isArray(current.apiMessages) ? current.apiMessages.length : 0,
                  statusStartedAtMs: Date.now(),
                  firstTokenAtMs: 0,
                  requestStatusLive: true,
                  errorText: '',
                },
              },
            ],
            lastAssistantTurnId: payload.messageId,
            lastTurnBusinessMessageKind: '',
            ...(shouldExitSummarySubtaskCollaboration ? {
              isCondensingContext: false,
              collaborationLocked: shouldLockAssistantCollaboration,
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
            } : {}),
          }
        })
        if (snapshotBeforeNextRequest) {
          void saveConversationSnapshot(snapshotBeforeNextRequest, matchedPanelKey, { hydrate: false })
        }
        return
      }


      if (payload.kind === 'append_message' && payload.message) {
        setPanelState(matchedPanelKey, (current) => {
          const fallbackTurnId = current.activeAssistantMessageId || requestId
          return {
            ...current,
            messages: payload.message.kind === 'user'
              ? [...(Array.isArray(current.messages) ? current.messages : []), payload.message]
              : insertMessageBeforeAssistant(current.messages, fallbackTurnId, payload.message),
            ...updateAILastAssistantTurnState(current, payload.message, fallbackTurnId),
          }
        })
        return
      }


      if (payload.kind === 'upsert_message' && payload.message) {
        const completionSound = resolveAIEventSound(
          payload,
          payload.message.kind === 'completion' && String(payload.message.status || '').trim() === '已完成' ? 'completion' : '',
        )
        if (completionSound) {
          playAISound(completionSound)
        }
        const nextMessage = (() => {
          const normalizedMessage = enrichAIChatCommandMessage(payload.message)
          if (normalizedMessage?.kind === 'followup' && normalizeAIMessageStatus(normalizedMessage.status) !== AI_FOLLOWUP_PENDING_STATUS_KEY) {
            return {
              ...normalizedMessage,
              requestId: '',
            }
          }
          return normalizedMessage
        })()
        setPanelState(matchedPanelKey, (current) => {
          const fallbackTurnId = current.activeAssistantMessageId || requestId
          return {
            ...current,
            messages: upsertMessageBeforeAssistant(current.messages, fallbackTurnId, nextMessage),
            ...updateAILastAssistantTurnState(current, nextMessage, fallbackTurnId),
          }
        })
        return
      }


      if (payload.kind === 'api_message_append' && payload.message) {
        setPanelState(matchedPanelKey, (current) => ({
          ...current,
          apiMessages: upsertAPIHistoryMessage(current.apiMessages, payload.message, current.messages),
        }))
        return
      }

}
