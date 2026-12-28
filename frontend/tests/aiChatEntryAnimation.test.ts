import test from 'node:test';
import assert from 'node:assert/strict';
import { collectNewEntryKeys, getAIChatMessageEntryAnimationClass, getEntryKey } from '../src/components/ai/chat/conversation/conversationEntryKeys.ts';

const userEntry = (id: string) => ({ type: 'user' as const, message: { id } });
const assistantEntry = (id: string) => ({ type: 'assistant-turn' as const, turnId: id, assistant: { id }, reasoning: [], tools: [] });

test('只返回未见过的新条目 key，已见条目不重播', () => {
  const entries = [userEntry('u1'), assistantEntry('a1'), userEntry('u2')];
  assert.deepEqual(collectNewEntryKeys(entries, new Set(['u1', 'a1'])), ['u2']);
  assert.deepEqual(collectNewEntryKeys(entries, new Set(['u1', 'a1', 'u2'])), []);
});

test('首次加载或切换会话时全部条目视为新条目', () => {
  const entries = [userEntry('u1'), assistantEntry('a1')];
  assert.deepEqual(collectNewEntryKeys(entries, new Set()), ['u1', 'a1']);
});

test('无 id 条目回退到索引 key，且不会重复返回', () => {
  const entries = [{ type: 'user' as const, message: {} }, { type: 'user' as const, message: {} }];
  assert.deepEqual(collectNewEntryKeys(entries, new Set()), ['user-0', 'user-1']);
  assert.equal(getEntryKey(entries[0], 0), 'user-0');
});

test('只有需要动画的条目才返回入场动画类', () => {
  assert.equal(getAIChatMessageEntryAnimationClass(userEntry('u1'), false), '');
  assert.match(getAIChatMessageEntryAnimationClass(userEntry('u1'), true), /ai-chat-msg-enter-right_320ms/);
  assert.match(getAIChatMessageEntryAnimationClass(assistantEntry('a1'), true), /ai-chat-msg-enter-left_320ms/);
});
