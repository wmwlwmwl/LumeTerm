// AI 协同流前缀与解析（纯函数，从 aiChatLogic.ts 拆出）
export const AI_COLLABORATION_CONTINUE_PREFIX = '[Continue]'
export const AI_COLLABORATION_DONE_PREFIX = '[Done]'
export const AI_COLLABORATION_COMPRESSION_PREFIX = '[Compression]'
export const AI_COLLABORATION_RETRY_PREFIX = '[Retry]'

export function normalizeAICollaborationMode(value: unknown) {
  const nextValue = typeof value === 'string' ? value.trim() : ''
  return nextValue === 'followup' || nextValue === 'completion' || nextValue === 'forced' ? nextValue : ''
}

export function normalizeAICollaborationDecision(value: unknown) {
  const nextValue = typeof value === 'string' ? value.trim() : ''
  return ['continue', 'done', 'compression', 'retry', 'fallback_followup', 'fallback_completion'].includes(nextValue) ? nextValue : ''
}

export function parseAICollaborationStreamBuffer(value: unknown) {
  const nextValue = typeof value === 'string' ? value : ''
  if (nextValue.startsWith(AI_COLLABORATION_CONTINUE_PREFIX)) {
    return {
      decision: 'continue',
      bodyText: nextValue.slice(AI_COLLABORATION_CONTINUE_PREFIX.length).replace(/^\s+/, ''),
    }
  }
  if (nextValue.startsWith(AI_COLLABORATION_DONE_PREFIX)) {
    return {
      decision: 'done',
      bodyText: '',
    }
  }
  if (nextValue.startsWith(AI_COLLABORATION_COMPRESSION_PREFIX)) {
    return {
      decision: 'compression',
      bodyText: '',
    }
  }
  if (nextValue.startsWith(AI_COLLABORATION_RETRY_PREFIX)) {
    return {
      decision: 'retry',
      bodyText: '',
    }
  }
  return {
    decision: '',
    bodyText: '',
  }
}

