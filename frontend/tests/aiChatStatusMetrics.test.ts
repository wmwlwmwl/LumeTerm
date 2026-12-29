import test from 'node:test';
import assert from 'node:assert/strict';
import { collectAIChatModelIdentities, computeAIChatStatusMetrics, formatAIChatStatusTokens, getAIChatModelIdentityKey, getAIChatStatusMetricsIndex, resolveAIChatMessageModelIdentity } from '../src/components/ai/aiChatStatusMetrics.ts';

const userMessage = (id: string) => ({ id, kind: 'user' });
const assistantMessage = (id: string, extra: Record<string, unknown> = {}) => ({ id, kind: 'assistant', extra });

test('统计轮/步并累加已记录的每步用量与缓存命中率', () => {
  const result = computeAIChatStatusMetrics({
    messages: [
      userMessage('u1'),
      assistantMessage('a1', { promptTokens: 100000, outputTokens: 500, cacheReadTokens: 90000 }),
      { id: 't1', kind: 'tool' },
      assistantMessage('a2', { promptTokens: 120000, outputTokens: 300, cacheReadTokens: 114000 }),
      userMessage('u2'),
      assistantMessage('a3', { promptTokens: 150000, outputTokens: 200, cacheReadTokens: 148000 }),
    ],
    contextTokens: 150000,
    contextWindow: 200000,
    upstreamInputTokens: 150000,
    upstreamOutputTokens: 200,
    providerType: 'Compatible',
  });

  assert.equal(result.rounds, 2);
  assert.equal(result.steps, 3);
  assert.equal(result.totalTokens, 370000 + 1000);
  assert.equal(result.inputTokens, 370000);
  assert.equal(result.outputTokens, 1000);
  assert.equal(result.cacheHitRate, 352000 / 370000 * 100);
  assert.equal(result.contextPercent, 75);
});

test('旧会话没有每步 promptTokens 时回退到最近请求用量与最近一步缓存命中估算', () => {
  const messages = [
    userMessage('u1'),
    assistantMessage('a1', { cacheReadTokens: 60000 }),
    assistantMessage('a2', { cacheReadTokens: 72000 }),
  ];

  const compatible = computeAIChatStatusMetrics({
    messages,
    contextTokens: 80000,
    contextWindow: 128000,
    upstreamInputTokens: 75000,
    upstreamOutputTokens: 800,
    providerType: 'Compatible',
  });
  assert.equal(compatible.rounds, 1);
  assert.equal(compatible.steps, 2);
  assert.equal(compatible.totalTokens, 75800);
  assert.equal(compatible.inputTokens, 75000);
  assert.equal(compatible.outputTokens, 800);
  assert.equal(compatible.cacheHitRate, 72000 / 75000 * 100);

  const messagesProtocol = computeAIChatStatusMetrics({
    messages,
    contextTokens: 80000,
    contextWindow: 128000,
    upstreamInputTokens: 3000,
    upstreamOutputTokens: 800,
    providerType: 'Messages',
  });
  assert.equal(messagesProtocol.inputTokens, 75000);
  assert.equal(messagesProtocol.totalTokens, 75800);
  assert.equal(messagesProtocol.cacheHitRate, 72000 / 75000 * 100);
});

test('旧会话按请求时协议回退，不受当前切换的供应商影响', () => {
  const compatibleMessages = [
    { id: 'u1', kind: 'user', extra: { requestProviderType: 'Compatible', requestModelName: 'gpt-x' } },
    assistantMessage('a1', { cacheReadTokens: 72000 }),
  ];
  const switchedToMessages = computeAIChatStatusMetrics({
    messages: compatibleMessages,
    contextTokens: 80000,
    contextWindow: 128000,
    upstreamInputTokens: 75000,
    upstreamOutputTokens: 800,
    providerType: 'Messages',
  });
  assert.equal(switchedToMessages.inputTokens, 75000);
  assert.equal(switchedToMessages.totalTokens, 75800);

  const messagesConversation = [
    { id: 'u1', kind: 'user', extra: { requestProviderType: 'Messages', requestModelName: 'claude-x' } },
    assistantMessage('a1', { cacheReadTokens: 72000 }),
  ];
  const switchedToCompatible = computeAIChatStatusMetrics({
    messages: messagesConversation,
    contextTokens: 80000,
    contextWindow: 128000,
    upstreamInputTokens: 3000,
    upstreamOutputTokens: 800,
    providerType: 'Compatible',
  });
  assert.equal(switchedToCompatible.inputTokens, 75000);
  assert.equal(switchedToCompatible.totalTokens, 75800);
});

test('上下文占比缺失或越界时安全处理', () => {
  const noWindow = computeAIChatStatusMetrics({ contextTokens: 50000, contextWindow: 0 });
  assert.equal(noWindow.contextPercent, null);
  assert.equal(noWindow.totalTokens, 0);

  const over = computeAIChatStatusMetrics({ contextTokens: 300000, contextWindow: 128000 });
  assert.equal(over.contextPercent, 100);

  const invalid = computeAIChatStatusMetrics({
    messages: [assistantMessage('a1', { promptTokens: -10, outputTokens: 'bad', cacheReadTokens: -1 })],
    contextTokens: -1,
    contextWindow: 128000,
  });
  assert.equal(invalid.totalTokens, 0);
  assert.equal(invalid.cacheHitRate, null);
  assert.equal(invalid.contextPercent, null);

  const zeroTokens = computeAIChatStatusMetrics({ contextTokens: 0, contextWindow: 128000 });
  assert.equal(zeroTokens.contextPercent, null);
});

test('按指定 assistant 消息截止统计，历史消息只包含到该步为止的数据', () => {
  const messages = [
    userMessage('u1'),
    assistantMessage('a1', { promptTokens: 100000, outputTokens: 500, cacheReadTokens: 80000 }),
    assistantMessage('a2', { promptTokens: 120000, outputTokens: 300, cacheReadTokens: 114000 }),
    userMessage('u2'),
    assistantMessage('a3', { promptTokens: 150000, outputTokens: 200, cacheReadTokens: 148000 }),
  ];

  const first = computeAIChatStatusMetrics({
    messages,
    contextTokens: 150000,
    contextWindow: 200000,
    upstreamInputTokens: 150000,
    upstreamOutputTokens: 200,
    upToAssistantId: 'a1',
  });
  assert.equal(first.rounds, 1);
  assert.equal(first.steps, 1);
  assert.equal(first.totalTokens, 100500);
  assert.equal(first.cacheHitRate, 80);

  const second = computeAIChatStatusMetrics({
    messages,
    contextTokens: 150000,
    contextWindow: 200000,
    upstreamInputTokens: 150000,
    upstreamOutputTokens: 200,
    upToAssistantId: 'a2',
  });
  assert.equal(second.rounds, 1);
  assert.equal(second.steps, 2);
  assert.equal(second.totalTokens, 100500 + 120300);
  assert.equal(second.cacheHitRate, (80000 + 114000) / (100000 + 120000) * 100);
});

test('紧凑 token 格式化', () => {
  assert.equal(formatAIChatStatusTokens(0), '0');
  assert.equal(formatAIChatStatusTokens(-5), '0');
  assert.equal(formatAIChatStatusTokens(819), '819');
  assert.equal(formatAIChatStatusTokens(166640), '167k');
  assert.equal(formatAIChatStatusTokens(2400000), '2.4M');
  assert.equal(formatAIChatStatusTokens(1250000000), '1.3B');
  assert.equal(formatAIChatStatusTokens('bad'), '0');
});

test('按消息解析请求模型身份并收集会话内去重后的模型', () => {
  const messages = [
    { id: 'u1', kind: 'user', extra: { requestProviderType: 'Messages', requestModelName: 'claude-sonnet' } },
    { id: 'a1', kind: 'assistant', extra: {} },
    { id: 'u2', kind: 'user', extra: { requestProviderType: 'Compatible', requestModelName: 'gemini-pro' } },
    { id: 'a2', kind: 'assistant', extra: { requestProviderType: 'Responses', requestModelName: 'gpt-5' } },
    { id: 'a3', kind: 'assistant', extra: {} },
  ];

  assert.deepEqual(resolveAIChatMessageModelIdentity(messages, 'a1'), { providerType: 'Messages', modelName: 'claude-sonnet' });
  assert.deepEqual(resolveAIChatMessageModelIdentity(messages, 'a2'), { providerType: 'Responses', modelName: 'gpt-5' });
  assert.deepEqual(resolveAIChatMessageModelIdentity(messages, 'a3'), { providerType: 'Compatible', modelName: 'gemini-pro' });
  assert.deepEqual(resolveAIChatMessageModelIdentity(messages, 'missing'), { providerType: 'Compatible', modelName: 'gemini-pro' });
  assert.equal(resolveAIChatMessageModelIdentity([], 'a1'), null);
  assert.deepEqual(
    collectAIChatModelIdentities(messages).map(getAIChatModelIdentityKey),
    [
      getAIChatModelIdentityKey({ providerType: 'Messages', modelName: 'claude-sonnet' }),
      getAIChatModelIdentityKey({ providerType: 'Responses', modelName: 'gpt-5' }),
      getAIChatModelIdentityKey({ providerType: 'Compatible', modelName: 'gemini-pro' }),
    ],
  );
});

test('状态指标前缀索引按消息数组缓存并保持未命中/重复 id 语义', () => {
  const messages = [
    userMessage('u1'),
    assistantMessage('a1', { promptTokens: 100, outputTokens: 10, cacheReadTokens: 50 }),
    assistantMessage('a1', { promptTokens: 200, outputTokens: 20, cacheReadTokens: 100 }),
    assistantMessage('a2', { promptTokens: 300, outputTokens: 30, cacheReadTokens: 150 }),
  ];
  const index = getAIChatStatusMetricsIndex(messages);
  assert.equal(getAIChatStatusMetricsIndex(messages), index);
  assert.notEqual(getAIChatStatusMetricsIndex([...messages]), index);

  const duplicateId = computeAIChatStatusMetrics({ messages, upToAssistantId: 'a1' });
  assert.equal(duplicateId.steps, 1);
  assert.equal(duplicateId.totalTokens, 110);

  const missingId = computeAIChatStatusMetrics({ messages, upToAssistantId: 'missing' });
  const all = computeAIChatStatusMetrics({ messages });
  assert.deepEqual(missingId, all);
  assert.equal(missingId.steps, 3);
  assert.equal(missingId.totalTokens, 110 + 220 + 330);
});
