import assert from 'node:assert/strict'
import test from 'node:test'
import { areConversationEntriesEqual } from '../src/components/ai/chat/conversation/conversationEntryCompare.ts'

test('消息引用未变时视为相同条目', () => {
  const assistant = { id: 'a1', text: 'hi' }
  const reasoning = [{ id: 'r1', text: 'think' }]
  const tools = [{ id: 't1', kind: 'tool' }]
  const prev = { type: 'assistant-turn' as const, id: 'a1', turnId: 'a1', assistant, reasoning, tools }
  const next = { type: 'assistant-turn' as const, id: 'a1', turnId: 'a1', assistant, reasoning: [...reasoning], tools: [...tools] }
  assert.equal(areConversationEntriesEqual(prev, next), true)
})

test('底层消息变化时视为不同条目', () => {
  const prev = { type: 'assistant-turn' as const, id: 'a1', assistant: { id: 'a1', text: 'a' }, reasoning: [], tools: [] }
  const next = { type: 'assistant-turn' as const, id: 'a1', assistant: { id: 'a1', text: 'b' }, reasoning: [], tools: [] }
  assert.equal(areConversationEntriesEqual(prev, next), false)
})

test('不同类型或工具数量变化视为不同条目', () => {
  const tool = { id: 't1', kind: 'tool' }
  const prev = { type: 'tool-session' as const, tools: [tool] }
  const next = { type: 'tool-session' as const, tools: [tool, { id: 't2', kind: 'tool' }] }
  assert.equal(areConversationEntriesEqual(prev, next), false)
  assert.equal(areConversationEntriesEqual({ type: 'user', message: { id: 'u1' } }, { type: 'user', message: { id: 'u1' } }), false)
  assert.equal(areConversationEntriesEqual(prev, { type: 'user', message: { id: 'u1' } }), false)
})
