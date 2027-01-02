import test from 'node:test';
import assert from 'node:assert/strict';
import { applyAIConversationMessageAppends } from '../src/components/ai/chat/aiConversationMessageAppends.ts';

const apiMessage = (messageId: string, content: string) => ({
  role: 'user',
  content,
  messageId,
  uiMessageIds: [`ui-${messageId}`],
  images: [],
  cacheObjects: null,
  ts: 1,
});

test('追加消息合并进最新快照：保留此后保存的新消息并去重', () => {
  const latest = {
    id: 'conv-a',
    updatedAt: 10,
    messages: [
      { id: 'm2', kind: 'user', text: 'M2' },
      { id: 'r2', kind: 'assistant', text: 'reply-2' },
    ],
    apiMessages: [apiMessage('api-m2', 'M2')],
  };
  const aborted = { id: 'conv-a', updatedAt: 5, messages: [{ id: 'm1', kind: 'user', text: 'M1' }], apiMessages: [apiMessage('api-m1', 'M1')] };

  const merged = applyAIConversationMessageAppends(latest, [
    { messages: aborted.messages, apiMessages: aborted.apiMessages },
  ]);
  assert.deepEqual(merged.messages?.map((message) => message.id), ['m2', 'r2', 'm1']);
  assert.deepEqual(merged.apiMessages?.map((message) => message.messageId), ['api-m2', 'api-m1']);
  assert.ok((merged.updatedAt || 0) > latest.updatedAt);

  const repeated = applyAIConversationMessageAppends(merged, [
    { messages: aborted.messages, apiMessages: aborted.apiMessages },
  ]);
  assert.equal(repeated, merged);
});

test('追加消息已存在时原样返回，不写多余更新', () => {
  const base = { id: 'conv-b', updatedAt: 7, messages: [{ id: 'm1', kind: 'user', text: 'M1' }], apiMessages: [apiMessage('api-m1', 'M1')] };
  const result = applyAIConversationMessageAppends(base, [
    { messages: [{ id: 'm1', kind: 'user', text: 'M1' }], apiMessages: [apiMessage('api-m1', 'M1')] },
  ]);
  assert.equal(result, base);
});
