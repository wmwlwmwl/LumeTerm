import type * as React from 'react'
import type { AIConversationSnapshot, AIMessage, PanelState } from './aiChatLogic.ts'
import type { ConversationSummary } from './aiConversationSummary.ts'

export type AIChatStreamSetPanelState = (panelKey: string, updater: ((current: PanelState) => PanelState) | Partial<PanelState>) => PanelState

export interface AIChatStreamEventContext {
  matchedPanelKey: string
  requestId: string
  terminalId: string
  sessionId: string
  workspaceTabId: string
  matchedPanel: PanelState
  conversation: AIConversationSnapshot
  freshPanel: PanelState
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
  bufferAIDelta: (panelKey: string, requestId: string, kind: string, text: string) => void
}
