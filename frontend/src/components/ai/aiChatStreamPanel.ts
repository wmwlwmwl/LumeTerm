// 流式 delta 合并到面板的纯函数（从 useAIChatStreamEvents.ts 拆出）
import { insertMessageBeforeAssistant } from './aiChatLogic.ts'
import type { AIMessage, PanelState } from './aiChatLogic.ts'

// 流式文本一次性追加到面板：delta / reasoning_delta 两个分支共用，
// 由 useAIChatStreamEvents 内的 rAF 合并逻辑调用（见下方注释）。
export function applyAIContentDeltaToPanel(current: PanelState, requestId: string, text: string): PanelState {
  const assistantMessageId = current.activeAssistantMessageId || requestId
  const nowMs = Date.now()
  return {
    ...current,
    messages: current.messages.map((message) => {
      if (message.id !== assistantMessageId || message.kind !== 'assistant') {
        return message
      }
      const baseText = typeof message.text === 'string' ? message.text.replace(/▍$/u, '') : ''
      const previousFirstTokenAtMs = Number(message.extra?.firstTokenAtMs)
      return {
        ...message,
        text: `${baseText}${text}▍`,
        metrics: [],
        streaming: true,
        extra: {
          ...(message.extra || {}),
          requestStatusLive: true,
          firstTokenAtMs: Number.isFinite(previousFirstTokenAtMs) && previousFirstTokenAtMs > 0 ? previousFirstTokenAtMs : nowMs,
          errorText: '',
        },
      }
    }),
  }
}

export function applyAIReasoningDeltaToPanel(current: PanelState, requestId: string, text: string): PanelState {
  const assistantMessageId = current.activeAssistantMessageId || requestId
  const reasoningId = `${assistantMessageId}-reasoning`
  const currentMessages = Array.isArray(current.messages) ? current.messages : []
  const reasoningIndex = currentMessages.findIndex((message) => message.id === reasoningId && message.kind === 'reasoning')
  const nowMs = Date.now()

  const markAssistantFirstOutput = (messages: AIMessage[]) => messages.map((message) => {
    if (message.id !== assistantMessageId || message.kind !== 'assistant') {
      return message
    }
    const previousFirstTokenAtMs = Number(message.extra?.firstTokenAtMs)
    return {
      ...message,
      extra: {
        ...(message.extra || {}),
        requestStatusLive: true,
        firstTokenAtMs: Number.isFinite(previousFirstTokenAtMs) && previousFirstTokenAtMs > 0 ? previousFirstTokenAtMs : nowMs,
        errorText: '',
      },
    }
  })

  if (reasoningIndex >= 0) {
    const nextMessages = [...currentMessages]
    const previousText = typeof nextMessages[reasoningIndex].text === 'string' ? nextMessages[reasoningIndex].text : ''
    nextMessages[reasoningIndex] = {
      ...nextMessages[reasoningIndex],
      turnId: assistantMessageId,
      text: `${previousText}${text}`,
      duration: '',
    }
    return {
      ...current,
      messages: markAssistantFirstOutput(nextMessages),
    }
  }

  return {
    ...current,
    messages: markAssistantFirstOutput(insertMessageBeforeAssistant(currentMessages, assistantMessageId, {
      id: reasoningId,
      turnId: assistantMessageId,
      kind: 'reasoning',
      text,
      duration: '',
    })),
  }
}
