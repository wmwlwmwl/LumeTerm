type AIChatContextTokensHintPanel = {
  activeConversationId?: unknown
  contextTokens?: unknown
}

const AI_CONTEXT_HINT_TEXT_TOKEN_FACTOR = 5
const AI_CONTEXT_HINT_MESSAGE_OVERHEAD_TOKENS = 64

// 前端无法精确分词：按字符数 5 倍作为上界（覆盖最重启发式权重），含图片时退回后端精确检查。
export function resolveAIChatContextTokensHint(
  panel: AIChatContextTokensHintPanel | null | undefined,
  conversationId: string,
  pendingText = '',
  pendingImageCount = 0,
) {
  if (!panel || !conversationId || panel.activeConversationId !== conversationId) {
    return undefined
  }
  const value = Number(panel.contextTokens)
  if (!Number.isFinite(value) || value <= 0 || pendingImageCount > 0) {
    return undefined
  }
  const pendingTextLength = typeof pendingText === 'string' ? pendingText.length : 0
  const hint = Math.trunc(value) + pendingTextLength * AI_CONTEXT_HINT_TEXT_TOKEN_FACTOR + AI_CONTEXT_HINT_MESSAGE_OVERHEAD_TOKENS
  return Number.isFinite(hint) && hint > 0 ? hint : undefined
}
