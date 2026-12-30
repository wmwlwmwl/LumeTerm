import test from 'node:test';
import assert from 'node:assert/strict';
import {
  groupConversationMessages,
  groupConversationMessagesIncremental,
  type AIConversationGrouping,
} from '../src/components/ai/chat/aiChatMessageTopology.ts';

const user = (id: string) => ({ id, kind: 'user' });
const assistant = (id: string, turnId?: string, text = '') => ({ id, kind: 'assistant', ...(turnId ? { turnId } : {}), text });
const reasoning = (id: string, turnId: string, text = '') => ({ id, kind: 'reasoning', turnId, text });
const tool = (id: string, turnId: string) => ({ id, kind: 'tool', turnId });

test('增量分组与全量分组结果一致：流式更新、追加子消息与孤儿消息', () => {
  const steps: unknown[][] = [
    [user('u1')],
    [user('u1'), assistant('a1', undefined, 'hello')],
    [user('u1'), assistant('a1', undefined, 'hello world')],
    [user('u1'), assistant('a1', undefined, 'hello world'), tool('t1', 'a1')],
    [user('u1'), reasoning('r1', 'a1'), assistant('a1', undefined, 'hello world'), tool('t1', 'a1')],
    [user('u1'), reasoning('r1', 'a1'), assistant('a1', undefined, 'hello world'), tool('t1', 'a1'), user('u2')],
    [user('u1'), reasoning('r1', 'a1'), assistant('a1', undefined, 'hello world'), tool('t1', 'a1'), user('u2'), assistant('a2', 'a2', 'second')],
    [user('u1'), reasoning('r1', 'a1'), assistant('a1', undefined, 'hello world'), tool('t1', 'a1'), user('u2'), assistant('a2', 'a2', 'second'), tool('t2', 'orphan')],
    [user('u1'), assistant('a1', undefined, 'changed'), tool('t1', 'a1'), user('u2'), assistant('a2', 'a2', 'second'), tool('t2', 'orphan')],
  ];
  let previous: AIConversationGrouping | null = null;
  for (const messages of steps) {
    const next = groupConversationMessagesIncremental(previous, messages);
    assert.deepEqual(next.groups, groupConversationMessages(messages));
    previous = next;
  }
});

test('增量分组在交错回合/末尾修改/删除时与全量一致', () => {
  const base = [user('u1'), assistant('a1', 'a1'), user('u2'), tool('t-late', 'a1'), assistant('a2', 'a2')];
  let previous = groupConversationMessagesIncremental(null, base);
  const variants = [
    [...base, tool('t-late-2', 'a1')],
    [user('u1'), assistant('a1', 'a1'), user('u2'), tool('t-late', 'a1'), assistant('a2', 'a2'), reasoning('r2', 'a2')],
    [user('u1'), assistant('a1', 'a1'), user('u2'), tool('t-late', 'a1'), assistant('a2', 'a2'), reasoning('r2', 'a2'), tool('t2', 'a2')],
    [user('u1'), assistant('a1', 'a1'), user('u2'), tool('t-late', 'a1')],
    [user('u1'), user('u2')],
    [],
    [assistant('a1', 'a1'), tool('t-before', 'a1')],
    [tool('t-before', 'a1'), assistant('a1', 'a1')],
  ];
  for (const messages of variants) {
    const next = groupConversationMessagesIncremental(previous, messages);
    assert.deepEqual(next.groups, groupConversationMessages(messages));
    previous = next;
  }
});

test('随机消息序列增量分组始终与全量一致', () => {
  let seed = 123456789;
  const random = () => {
    seed = (seed * 1103515245 + 12345) % 2147483648;
    return seed / 2147483648;
  };
  const kinds = ['user', 'assistant', 'reasoning', 'tool', 'condense_context', 'unknown'];
  const turnIds = ['a1', 'a2', 'a3', 'a4'];
  const createMessage = (index: number) => {
    const kind = kinds[Math.floor(random() * kinds.length)];
    const turnId = turnIds[Math.floor(random() * turnIds.length)];
    if (kind === 'user' || kind === 'condense_context') {
      return { id: `${kind}-${index}`, kind };
    }
    if (kind === 'assistant') {
      return { id: turnId, kind, turnId, text: `text-${index}` };
    }
    if (kind === 'unknown') {
      return { id: `unknown-${index}`, kind };
    }
    return { id: `${kind}-${index}`, kind, turnId };
  };
  let messages: unknown[] = [];
  let previous: AIConversationGrouping | null = null;
  for (let step = 0; step < 120; step += 1) {
    const action = random();
    if (messages.length === 0 || action < 0.4) {
      messages = [...messages, createMessage(step)];
    } else if (action < 0.7) {
      const index = Math.floor(random() * messages.length);
      const current = messages[index] as Record<string, unknown>;
      messages = messages.map((item, i) => (i === index ? { ...current, text: `changed-${step}` } : item));
    } else if (action < 0.85) {
      messages = messages.slice(0, Math.floor(random() * messages.length));
    } else {
      const index = Math.floor(random() * messages.length);
      messages = messages.map((item, i) => (i === index ? createMessage(step) : item));
    }
    const next = groupConversationMessagesIncremental(previous, messages);
    assert.deepEqual(next.groups, groupConversationMessages(messages));
    previous = next;
  }
});
