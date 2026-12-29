import assert from 'node:assert/strict'
import test from 'node:test'
import { resolveAIChatContextTokensHint } from '../src/components/ai/aiChatContextTokensHint.ts'

const panel = (contextTokens: number, activeConversationId = 'conv-1') => ({
  activeConversationId,
  contextTokens,
})

test('上下文提示包含本次新增消息的保守上界', () => {
  assert.equal(resolveAIChatContextTokensHint(panel(1000), 'conv-1', 'a'.repeat(100), 0), 1000 + 500 + 64)
  assert.equal(resolveAIChatContextTokensHint(panel(1000), 'conv-1'), 1064)
})

test('上下文提示在会话不匹配、统计无效或含图片时退回精确检查', () => {
  assert.equal(resolveAIChatContextTokensHint(panel(1000), 'conv-2', 'hello'), undefined)
  assert.equal(resolveAIChatContextTokensHint(panel(0), 'conv-1', 'hello'), undefined)
  assert.equal(resolveAIChatContextTokensHint(null, 'conv-1', 'hello'), undefined)
  assert.equal(resolveAIChatContextTokensHint(panel(1000), 'conv-1', 'hello', 1), undefined)
})
