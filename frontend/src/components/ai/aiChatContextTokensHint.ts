import type { PanelState } from './aiChatLogic.ts'

export function resolveAIChatContextTokensHint(panel: PanelState | null | undefined, conversationId: string) {
  if (!panel || !conversationId || panel.activeConversationId !== conversationId) {
    return undefined
  }
  const value = Number(panel.contextTokens)
  return Number.isFinite(value) && value > 0 ? Math.trunc(value) : undefined
}
