import { Events } from '@wailsio/runtime'
import type * as React from 'react'
import { normalizeAIRuntimePhase } from './aiChatLogic.ts'
import type { AIConversationSnapshot, AIMessage, PanelState } from './aiChatLogic.ts'
import type { ConversationSummary } from './aiConversationSummary.ts'
import { loadThemePackages } from '../../utils/theme.ts'
import { handleAIChatStreamCollaborationEvent, isAIChatStreamCollaborationEvent } from './aiChatStreamCollaborationEvents.ts'
import { handleAIChatStreamAssistantEvent, isAIChatStreamAssistantEvent } from './aiChatStreamAssistantEvents.ts'
import { handleAIChatStreamToolEvent, isAIChatStreamToolEvent } from './aiChatStreamToolEvents.ts'
import { handleAIChatStreamTerminalEvent, isAIChatStreamTerminalEvent } from './aiChatStreamTerminalEvents.ts'
import type { AIChatStreamEventContext, AIChatStreamSetPanelState } from './aiChatStreamEventContext.ts'

export interface AIChatStreamEventSubscriptionDeps {
  terminalId: string
  sessionId: string
  workspaceTabId: string
  terminalPanelsRef: React.RefObject<Record<string, PanelState>>
  setPanelState: AIChatStreamSetPanelState
  shouldLockAssistantCollaboration: boolean
  setThemeToolPreview: React.Dispatch<React.SetStateAction<unknown>>
  setComposerInputValue: React.Dispatch<React.SetStateAction<string>>
  setComposerImages: React.Dispatch<React.SetStateAction<string[]>>
  setConversationList: React.Dispatch<React.SetStateAction<ConversationSummary[]>>
  setProviderBalanceRefreshSignal: React.Dispatch<React.SetStateAction<number>>
  playAISound: (type: string) => void
  enrichAIChatCommandMessage: (message: AIMessage) => AIMessage
  rebuildAIConversationTokenLedger: (snapshot: AIConversationSnapshot, targetPanelKey?: string) => Promise<number>
  saveConversationSnapshot: (snapshot: AIConversationSnapshot, targetPanelKey?: string, options?: { hydrate?: boolean }) => Promise<AIConversationSnapshot | undefined>
  resumeAIChatFromConversation: (conversationSnapshot: AIConversationSnapshot, targetPanelKey?: string, options?: Record<string, unknown>) => Promise<boolean>
  runAIConversationSummarySubtaskFlow: (conversationSnapshot: AIConversationSnapshot, options?: Record<string, unknown>) => Promise<boolean>
  flushPendingDeltas: () => void
  bufferAIDelta: (panelKey: string, requestId: string, kind: string, text: string) => void
}

export function subscribeAIChatStreamEvents(deps: AIChatStreamEventSubscriptionDeps) {
  const unbind = Events.On('ai-chat-stream', (event) => {
    const payload = event.data
    const requestId = payload?.requestId
    if (!requestId) {
      return
    }

    const panels = deps.terminalPanelsRef.current
    const matchedEntry = Object.entries(panels).find(([, state]) => state?.activeRequestId === requestId)
    if (!matchedEntry) {
      return
    }

    const [matchedPanelKey, matchedPanel] = matchedEntry

    // 非 delta 事件处理前先冲刷合并中的流式文本，保证顺序与不丢字。
    if (payload.kind !== 'delta' && payload.kind !== 'reasoning_delta') {
      deps.flushPendingDeltas()
    }

    // 冲刷可能刚写入新的流式文字：error / cancelled 等终态分支会用当前面板整体
    // 覆盖状态，必须基于冲刷后的最新面板，否则刚冲进去的文字会被这次覆盖抹掉。
    const freshPanel = deps.terminalPanelsRef.current[matchedPanelKey] || matchedPanel
    const conversation = freshPanel.conversation
    if (!conversation) {
      return
    }

    if (payload.kind === 'runtime_phase') {
      deps.setPanelState(matchedPanelKey, (current) => ({
        ...current,
        runtimePhase: normalizeAIRuntimePhase(payload.phase),
      }))
      return
    }

    if (payload.kind === 'theme_tool_preview' && payload.theme) {
      deps.setThemeToolPreview(payload.theme)
      return
    }

    if (payload.kind === 'theme_tool_reverted') {
      deps.setThemeToolPreview(null)
      return
    }

    if (payload.kind === 'theme_tool_committed') {
      deps.setThemeToolPreview(null)
      void loadThemePackages().catch(() => {})
      return
    }

    if (payload.kind === 'reasoning_delta') {
      deps.bufferAIDelta(matchedPanelKey, requestId, 'reasoning_delta', typeof payload.delta === 'string' ? payload.delta : '')
      return
    }

    if (payload.kind === 'delta') {
      deps.bufferAIDelta(matchedPanelKey, requestId, 'delta', typeof payload.delta === 'string' ? payload.delta : '')
      return
    }

    const ctx: AIChatStreamEventContext = {
      matchedPanelKey,
      requestId,
      terminalId: deps.terminalId,
      sessionId: deps.sessionId,
      workspaceTabId: deps.workspaceTabId,
      matchedPanel,
      conversation,
      freshPanel,
      setPanelState: deps.setPanelState,
      shouldLockAssistantCollaboration: deps.shouldLockAssistantCollaboration,
      setThemeToolPreview: deps.setThemeToolPreview,
      setComposerInputValue: deps.setComposerInputValue,
      setComposerImages: deps.setComposerImages,
      setConversationList: deps.setConversationList,
      setProviderBalanceRefreshSignal: deps.setProviderBalanceRefreshSignal,
      playAISound: deps.playAISound,
      enrichAIChatCommandMessage: deps.enrichAIChatCommandMessage,
      rebuildAIConversationTokenLedger: deps.rebuildAIConversationTokenLedger,
      saveConversationSnapshot: deps.saveConversationSnapshot,
      resumeAIChatFromConversation: deps.resumeAIChatFromConversation,
      runAIConversationSummarySubtaskFlow: deps.runAIConversationSummarySubtaskFlow,
      bufferAIDelta: deps.bufferAIDelta,
    }

    if (isAIChatStreamCollaborationEvent(payload.kind)) {
      handleAIChatStreamCollaborationEvent(payload, ctx)
      return
    }
    if (isAIChatStreamAssistantEvent(payload.kind)) {
      handleAIChatStreamAssistantEvent(payload, ctx)
      return
    }
    if (isAIChatStreamToolEvent(payload.kind)) {
      handleAIChatStreamToolEvent(payload, ctx)
      return
    }
    if (isAIChatStreamTerminalEvent(payload.kind)) {
      handleAIChatStreamTerminalEvent(payload, ctx)
    }
  })

  return () => {
    if (unbind) {
      unbind()
    }
  }
}
