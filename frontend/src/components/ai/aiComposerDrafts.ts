// 发送被导航打断且未能写入会话时保留的可恢复草稿，按会话 ID 暂存，重新打开该会话时恢复到输入框
export type PendingAIComposerDraft = {
  mode: 'new' | 'edit'
  targetMessageId: string
  targetMessageText: string
  text: string
  images: string[]
}

const pendingAIComposerDrafts = new Map<string, PendingAIComposerDraft>()

export function savePendingAIComposerDraft(conversationId: string, draft: PendingAIComposerDraft) {
  const normalizedConversationId = typeof conversationId === 'string' ? conversationId.trim() : ''
  if (!normalizedConversationId) {
    return
  }
  pendingAIComposerDrafts.set(normalizedConversationId, {
    mode: draft.mode === 'edit' ? 'edit' : 'new',
    targetMessageId: typeof draft.targetMessageId === 'string' ? draft.targetMessageId : '',
    targetMessageText: typeof draft.targetMessageText === 'string' ? draft.targetMessageText : '',
    text: typeof draft.text === 'string' ? draft.text : '',
    images: Array.isArray(draft.images) ? draft.images : [],
  })
}

export function takePendingAIComposerDraft(conversationId: string): PendingAIComposerDraft | null {
  const normalizedConversationId = typeof conversationId === 'string' ? conversationId.trim() : ''
  if (!normalizedConversationId) {
    return null
  }
  const draft = pendingAIComposerDrafts.get(normalizedConversationId)
  if (!draft) {
    return null
  }
  pendingAIComposerDrafts.delete(normalizedConversationId)
  return draft
}
