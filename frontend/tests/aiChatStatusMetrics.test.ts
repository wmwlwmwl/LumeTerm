import test from 'node:test';
import assert from 'node:assert/strict';
import { collectAIChatModelIdentities, computeAIChatContextTokenBreakdown, computeAIChatSessionTiming, computeAIChatStatusMetrics, formatAIChatDuration, formatAIChatStatusTokens, formatAIChatTokenCount, getAIChatModelIdentityKey, getAIChatStatusMetricsIndex, isAIChatBareElapsedMetric, isAIChatLabeledDurationMetric, resolveAIChatMessageModelIdentity } from '../src/components/ai/aiChatStatusMetrics.ts';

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

test('返回累计缓存读取 token，未缓存输入 = 输入 - 缓存读取', () => {
  const tracked = computeAIChatStatusMetrics({
    messages: [
      userMessage('u1'),
      assistantMessage('a1', { promptTokens: 100000, outputTokens: 500, cacheReadTokens: 90000 }),
      assistantMessage('a2', { promptTokens: 120000, outputTokens: 300, cacheReadTokens: 114000 }),
    ],
  });
  assert.equal(tracked.cacheReadTokens, 204000);
  assert.equal(tracked.inputTokens - tracked.cacheReadTokens, 16000);

  // Messages 协议回退：input 不含缓存读取，需加回后作为分母
  const fallback = computeAIChatStatusMetrics({
    messages: [userMessage('u1'), assistantMessage('a1', { cacheReadTokens: 60000 })],
    upstreamInputTokens: 50000,
    providerType: 'Messages',
  });
  assert.equal(fallback.cacheReadTokens, 60000);
  assert.equal(fallback.inputTokens, 110000);
  assert.equal(fallback.inputTokens - fallback.cacheReadTokens, 50000);

  assert.equal(computeAIChatStatusMetrics({ messages: [userMessage('u1')] }).cacheReadTokens, 0);
});

test('会话时长：模型用时/首字均值/输出速度只统计已完成步骤，工具间隔需确有工具消息', () => {
  const T0 = 1_000_000;
  const messages = [
    userMessage('u1'),
    // 真实存储顺序：工具卡片由 insertMessageBeforeAssistant 插在所属 assistant 之前
    { id: 'a1-tool-0', turnId: 'a1', kind: 'tool' },
    assistantMessage('a1', { statusStartedAtMs: T0, firstTokenAtMs: T0 + 2000, finishedAtMs: T0 + 12000, outputTokens: 2000 }),
    assistantMessage('a2', { statusStartedAtMs: T0 + 42000, firstTokenAtMs: T0 + 50000, finishedAtMs: T0 + 60000, outputTokens: 1000 }),
    // 流式中的步骤：即使写入了 finishedAtMs 也不计
    { id: 'a3', kind: 'assistant', streaming: true, extra: { statusStartedAtMs: T0 + 61000, firstTokenAtMs: T0 + 62000, finishedAtMs: T0 + 70000, outputTokens: 999 } },
  ];
  const timing = computeAIChatSessionTiming(messages);
  assert.equal(timing.modelMs, 12000 + 18000);
  assert.equal(timing.toolMs, 30000);
  assert.equal(timing.avgFirstTokenMs, (2000 + 8000) / 2);
  assert.equal(timing.tokensPerSecond, 3000 / 20);
  assert.equal(timing.timedStepCount, 2);
  assert.equal(timing.firstTokenCount, 2);

  const upToFirst = computeAIChatSessionTiming(messages, 'a1');
  assert.equal(upToFirst.modelMs, 12000);
  assert.equal(upToFirst.toolMs, 0);
  assert.equal(upToFirst.tokensPerSecond, 200);
});

test('工具调用用时：跨轮次、或两步之间只有 reasoning 等非工具消息的间隔不计', () => {
  const T0 = 1_000_000;
  const acrossRound = computeAIChatSessionTiming([
    userMessage('u1'),
    assistantMessage('a1', { statusStartedAtMs: T0, finishedAtMs: T0 + 10000 }),
    userMessage('u2'),
    assistantMessage('a2', { statusStartedAtMs: T0 + 60000, finishedAtMs: T0 + 70000 }),
  ]);
  assert.equal(acrossRound.toolMs, 0);
  assert.equal(acrossRound.modelMs, 20000);

  const withoutTool = computeAIChatSessionTiming([
    userMessage('u1'),
    assistantMessage('a1', { statusStartedAtMs: T0, finishedAtMs: T0 + 10000 }),
    { id: 'a1-reasoning', kind: 'reasoning' },
    assistantMessage('a2', { statusStartedAtMs: T0 + 30000, finishedAtMs: T0 + 40000 }),
  ]);
  assert.equal(withoutTool.toolMs, 0);

  const legacy = computeAIChatSessionTiming([userMessage('u1'), assistantMessage('a1', { promptTokens: 100 })]);
  assert.deepEqual(legacy, { modelMs: 0, toolMs: 0, avgFirstTokenMs: null, tokensPerSecond: null, timedStepCount: 0, firstTokenCount: 0 });
});

test('工具调用用时：按 turnId 归属统计间隔，不依赖工具卡片在数组里的位置', () => {
  const T0 = 1_000_000;
  const order = [
    userMessage('u1'),
    { id: 'a1-tool-0', turnId: 'a1', kind: 'tool' },
    assistantMessage('a1', { statusStartedAtMs: T0, finishedAtMs: T0 + 10000 }),
    assistantMessage('a2', { statusStartedAtMs: T0 + 13000, finishedAtMs: T0 + 20000 }),
  ];
  assert.equal(computeAIChatSessionTiming(order).toolMs, 3000);

  const twoSteps = [
    userMessage('u1'),
    { id: 'a1-tool-0', turnId: 'a1', kind: 'tool' },
    assistantMessage('a1', { statusStartedAtMs: T0, finishedAtMs: T0 + 10000 }),
    // a2 自己的工具卡片排在 a1 与 a2 之间，但实际执行发生在 a2 结束之后
    { id: 'a2-tool-0', turnId: 'a2', kind: 'tool' },
    assistantMessage('a2', { statusStartedAtMs: T0 + 13000, finishedAtMs: T0 + 20000 }),
    assistantMessage('a3', { statusStartedAtMs: T0 + 25000, finishedAtMs: T0 + 30000 }),
  ];
  // a1→a2 计 3000（a1 的工具），a2→a3 计 5000（a2 的工具）
  assert.equal(computeAIChatSessionTiming(twoSteps).toolMs, 8000);

  // 旧快照缺失 turnId 时按 id 前缀归属；没有可归属信息时工具在前/在后都能兜底
  const prefixedId = computeAIChatSessionTiming([
    userMessage('u1'),
    { id: 'a1-tool-0', kind: 'tool' },
    assistantMessage('a1', { statusStartedAtMs: T0, finishedAtMs: T0 + 10000 }),
    assistantMessage('a2', { statusStartedAtMs: T0 + 13000, finishedAtMs: T0 + 20000 }),
  ]);
  assert.equal(prefixedId.toolMs, 3000);
  const unowned = computeAIChatSessionTiming([
    userMessage('u1'),
    { id: 'legacy-card', kind: 'tool' },
    assistantMessage('a1', { statusStartedAtMs: T0, finishedAtMs: T0 + 10000 }),
    assistantMessage('a2', { statusStartedAtMs: T0 + 13000, finishedAtMs: T0 + 20000 }),
  ]);
  assert.equal(unowned.toolMs, 3000);
});

test('工具调用用时：流式步骤完成后仍能计入与上一步的工具间隔', () => {
  const T0 = 1_000_000;
  const base = [
    userMessage('u1'),
    { id: 'a1-tool-0', turnId: 'a1', kind: 'tool' },
    assistantMessage('a1', { statusStartedAtMs: T0, finishedAtMs: T0 + 10000 }),
  ];
  const completed = assistantMessage('a2', { statusStartedAtMs: T0 + 13000, finishedAtMs: T0 + 20000 });
  assert.equal(computeAIChatSessionTiming([...base, { ...completed, streaming: true }]).toolMs, 0);
  assert.equal(computeAIChatSessionTiming([...base, completed]).toolMs, 3000);
});

test('时长格式化：秒带一位小数，分/秒与时/分取整，文案走整句模板', () => {
  assert.equal(formatAIChatDuration(0), '');
  assert.equal(formatAIChatDuration(-1), '');
  assert.equal(formatAIChatDuration('x'), '');
  assert.equal(formatAIChatDuration(9200), '9.2秒');
  assert.equal(formatAIChatDuration(9000), '9.0秒');
  assert.equal(formatAIChatDuration(59_400), '59.4秒');
  assert.equal(formatAIChatDuration(59_960), '1分0秒');
  assert.equal(formatAIChatDuration(3_533_000), '58分53秒');
  assert.equal(formatAIChatDuration(7_500_000), '2时5分');
  const templates = {
    '{seconds}秒': '{seconds}s',
    '{minutes}分{seconds}秒': '{minutes}m {seconds}s',
    '{hours}时{minutes}分': '{hours}h {minutes}m',
  };
  const translate = (key: keyof typeof templates, params: Record<string, number | string>) => templates[key].replace(/\{(\w+)\}/g, (_, name) => String(params[name]));
  assert.equal(formatAIChatDuration(9200, translate), '9.2s');
  assert.equal(formatAIChatDuration(3_533_000, translate), '58m 53s');
  assert.equal(formatAIChatDuration(7_500_000, translate), '2h 5m');
});

test('精确 token 数千分位格式化，非法 locale 回退无分隔', () => {
  assert.equal(formatAIChatTokenCount(0), '0');
  assert.equal(formatAIChatTokenCount(-3), '0');
  assert.equal(formatAIChatTokenCount(819.4), '819');
  assert.equal(formatAIChatTokenCount(473561), '473561');
  assert.equal(formatAIChatTokenCount(473561, 'en-US'), '473,561');
  assert.equal(formatAIChatTokenCount(473561, 'not a locale!'), '473561');
});

test('单请求指标识别：只有裸时长算总耗时，带标签的时长按跨语言首字指标处理', () => {
  assert.equal(isAIChatBareElapsedMetric('3.4s'), true);
  assert.equal(isAIChatBareElapsedMetric(' 3.4s '), true);
  assert.equal(isAIChatBareElapsedMetric('首字 3.0s'), false);
  assert.equal(isAIChatBareElapsedMetric('First token 2.0s'), false);
  assert.equal(isAIChatBareElapsedMetric('46.5 tok/s'), false);
  assert.equal(isAIChatBareElapsedMetric(undefined), false);
  assert.equal(isAIChatLabeledDurationMetric('首字 3.0s'), true);
  assert.equal(isAIChatLabeledDurationMetric('First token 2.0s'), true);
  assert.equal(isAIChatLabeledDurationMetric('Erstes Token 2.0s'), true);
  assert.equal(isAIChatLabeledDurationMetric('3.4s'), false);
  assert.equal(isAIChatLabeledDurationMetric('46.5 tok/s'), false);
});

test('上下文分项：系统提示词 + 各消息估算值之和，负数忽略，工具定义预留为 0', () => {
  assert.deepEqual(
    computeAIChatContextTokenBreakdown({ systemRawTokens: 23800, entries: new Map<string, unknown>([['m1', 1000], ['m2', 25600], ['bad', -5]]) }),
    { systemRawTokens: 23800, toolRawTokens: 0, messageRawTokens: 26600 },
  );
  const empty = { systemRawTokens: 0, toolRawTokens: 0, messageRawTokens: 0 };
  assert.deepEqual(computeAIChatContextTokenBreakdown(null), empty);
  assert.deepEqual(computeAIChatContextTokenBreakdown({ entries: null }), empty);
  assert.deepEqual(computeAIChatContextTokenBreakdown({ systemRawTokens: 'bad', entries: undefined }), empty);
});
