import { useEffect } from 'react'
import type * as React from 'react'
import type { AIConversationSnapshot, AIMessage, PanelState } from './aiChatLogic.ts'
import type { ConversationSummary } from './aiConversationSummary.ts'
import { subscribeAIChatStreamEvents } from './aiChatStreamEventListener.ts'
import { useAIChatDeltaBuffer } from './useAIChatDeltaBuffer.ts'
import { useAIChatCollaborationEffects } from './useAIChatCollaborationEffects.ts'

// ai-chat-stream 流式事件总入口：delta 缓冲、事件订阅与协同收尾 effect。
// 事件分支按协作 / 助手 / 工具 / 终态拆分在 aiChatStream*Events.ts。
export interface AIChatStreamEventsDeps {
  terminalId: string
  sessionId: string
  workspaceTabId: string
  panelInstanceKey: string
  terminalPanelsRef: React.RefObject<Record<string, PanelState>>
  shouldLockAssistantCollaboration: boolean
  activeConversation: AIConversationSnapshot | null
  panelState: PanelState
  setPanelState: (panelKey: string, updater: ((current: PanelState) => PanelState) | Partial<PanelState>) => PanelState
  enrichAIChatCommandMessage: (message: AIMessage) => AIMessage
  playAISound: (type: string) => void
  rebuildAIConversationTokenLedger: (snapshot: AIConversationSnapshot, targetPanelKey?: string) => Promise<number>
  saveConversationSnapshot: (snapshot: AIConversationSnapshot, targetPanelKey?: string, options?: { hydrate?: boolean }) => Promise<AIConversationSnapshot | undefined>
  resumeAIChatFromConversation: (conversationSnapshot: AIConversationSnapshot, targetPanelKey?: string, options?: Record<string, unknown>) => Promise<boolean>
  runAIConversationSummarySubtaskFlow: (conversationSnapshot: AIConversationSnapshot, options?: Record<string, unknown>) => Promise<boolean>
  setThemeToolPreview: React.Dispatch<React.SetStateAction<unknown>>
  setConversationList: React.Dispatch<React.SetStateAction<ConversationSummary[]>>
  setComposerInputValue: React.Dispatch<React.SetStateAction<string>>
  setComposerImages: React.Dispatch<React.SetStateAction<string[]>>
  setProviderBalanceRefreshSignal: React.Dispatch<React.SetStateAction<number>>
}

export function useAIChatStreamEvents({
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
}: AIChatStreamEventsDeps) {
  const { flushPendingDeltas, bufferAIDelta } = useAIChatDeltaBuffer(setPanelState)

  useEffect(() => {
    const unsubscribe = subscribeAIChatStreamEvents({
      terminalId,
      sessionId,
      workspaceTabId,
      terminalPanelsRef,
      setPanelState,
      shouldLockAssistantCollaboration,
      setThemeToolPreview,
      setComposerInputValue,
      setComposerImages,
      setConversationList,
      setProviderBalanceRefreshSignal,
      playAISound,
      enrichAIChatCommandMessage,
      rebuildAIConversationTokenLedger,
      saveConversationSnapshot,
      resumeAIChatFromConversation,
      runAIConversationSummarySubtaskFlow,
      flushPendingDeltas,
      bufferAIDelta,
    })
    return () => {
      flushPendingDeltas()
      unsubscribe()
    }
  }, [bufferAIDelta, enrichAIChatCommandMessage, flushPendingDeltas, playAISound, rebuildAIConversationTokenLedger, saveConversationSnapshot, setPanelState, shouldLockAssistantCollaboration])

  useAIChatCollaborationEffects({
    activeConversation,
    panelInstanceKey,
    panelState,
    setPanelState,
    shouldLockAssistantCollaboration,
    terminalPanelsRef,
    resumeAIChatFromConversation,
  })
}
