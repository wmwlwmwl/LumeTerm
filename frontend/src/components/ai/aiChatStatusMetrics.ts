// AI 对话状态栏指标计算（纯函数，供 AIChatStatusMetrics 与单测使用）

export interface AIChatModelIdentity {
  providerType: string
  modelName: string
}

function normalizeAIChatModelIdentity(extra: unknown): AIChatModelIdentity | null {
  if (!extra || typeof extra !== 'object') {
    return null
  }
  const record = extra as Record<string, unknown>
  const modelName = typeof record.requestModelName === 'string' ? record.requestModelName.trim() : ''
  if (!modelName) {
    return null
  }
  const providerType = typeof record.requestProviderType === 'string' && record.requestProviderType.trim()
    ? record.requestProviderType.trim()
    : 'Compatible'
  return { providerType, modelName }
}

export function getAIChatModelIdentityKey(identity: AIChatModelIdentity) {
  return `${identity.providerType}\u0000${identity.modelName}`
}

export function collectAIChatModelIdentities(messages: unknown): AIChatModelIdentity[] {
  const list = Array.isArray(messages) ? messages : []
  const seen = new Set<string>()
  const result: AIChatModelIdentity[] = []
  let currentUserIdentity: AIChatModelIdentity | null = null
  for (const item of list) {
    if (!item || typeof item !== 'object') {
      continue
    }
    const message = item as Record<string, unknown>
    const kind = typeof message.kind === 'string' ? message.kind : ''
    if (kind === 'user') {
      currentUserIdentity = normalizeAIChatModelIdentity(message.extra)
      continue
    }
    if (kind !== 'assistant') {
      continue
    }
    const identity = normalizeAIChatModelIdentity(message.extra) || currentUserIdentity
    if (!identity) {
      continue
    }
    const key = getAIChatModelIdentityKey(identity)
    if (seen.has(key)) {
      continue
    }
    seen.add(key)
    result.push(identity)
  }
  return result
}

export function resolveAIChatMessageModelIdentity(messages: unknown, assistantId: unknown): AIChatModelIdentity | null {
  const list = Array.isArray(messages) ? messages : []
  const normalizedAssistantId = typeof assistantId === 'string' ? assistantId.trim() : ''
  let targetIndex = -1
  if (normalizedAssistantId) {
    targetIndex = list.findIndex((item) => {
      if (!item || typeof item !== 'object') {
        return false
      }
      const message = item as Record<string, unknown>
      return message.kind === 'assistant' && message.id === normalizedAssistantId
    })
  }
  if (targetIndex < 0) {
    for (let index = list.length - 1; index >= 0; index -= 1) {
      const item = list[index]
      if (item && typeof item === 'object' && (item as Record<string, unknown>).kind === 'assistant') {
        targetIndex = index
        break
      }
    }
  }
  if (targetIndex < 0) {
    return null
  }
  const target = list[targetIndex] as Record<string, unknown>
  const ownIdentity = normalizeAIChatModelIdentity(target.extra)
  if (ownIdentity) {
    return ownIdentity
  }
  for (let index = targetIndex - 1; index >= 0; index -= 1) {
    const item = list[index]
    if (!item || typeof item !== 'object') {
      continue
    }
    const message = item as Record<string, unknown>
    if (message.kind !== 'user') {
      continue
    }
    return normalizeAIChatModelIdentity(message.extra)
  }
  return null
}

export interface AIChatStatusMetrics {
  rounds: number
  steps: number
  totalTokens: number
  inputTokens: number
  outputTokens: number
  /** 累计缓存读取 token（无数据时为 0）；未缓存输入 = inputTokens - cacheReadTokens */
  cacheReadTokens: number
  cacheHitRate: number | null
  contextPercent: number | null
}

/** 会话时长统计：基于每步 assistant 消息 extra 里的起止/首字时间戳，只统计已完成步骤 */
export interface AIChatSessionTiming {
  /** 模型用时：Σ 已完成步骤 (finishedAtMs - statusStartedAtMs) */
  modelMs: number
  /** 工具调用用时：Σ 相邻两步之间、且确有工具执行消息出现的间隔 */
  toolMs: number
  /** 首 token 平均耗时（毫秒），无样本时为 null */
  avgFirstTokenMs: number | null
  /** 输出速度（tok/s）：首字之后的输出 token 总数 / 首字到结束的总时长，无样本时为 null */
  tokensPerSecond: number | null
  /** 有完整起止时间的步骤数 */
  timedStepCount: number
  /** 有首字时间的步骤数 */
  firstTokenCount: number
}

/** 上下文 token 分项（来自账本的估算值，供状态栏弹层展示） */
export interface AIChatContextTokenBreakdown {
  systemRawTokens: number
  /** 工具定义 token：后端账本尚未统计，预留字段，有值时才展示该行 */
  toolRawTokens: number
  messageRawTokens: number
}

interface AIChatStatusMetricsSnapshot {
  rounds: number
  steps: number
  trackedPromptTokens: number
  trackedOutputTokens: number
  trackedCacheReadTokens: number
  trackedStepCount: number
  lastAssistant: Record<string, unknown> | null
  usageProviderType: string | null
  modelMs: number
  toolMs: number
  firstTokenTotalMs: number
  firstTokenCount: number
  generationMs: number
  generationOutputTokens: number
  timedStepCount: number
}

export interface AIChatStatusMetricsIndex {
  byAssistantId: Map<string, AIChatStatusMetricsSnapshot>
  final: AIChatStatusMetricsSnapshot
}

const EMPTY_MESSAGE_LIST: unknown[] = []
const statusMetricsIndexCache = new WeakMap<object, AIChatStatusMetricsIndex>()

/** 视为「工具执行」的子消息类型：相邻两步之间只有出现过这些消息，间隔才计入工具调用用时 */
const AI_CHAT_TOOL_EXECUTION_KINDS = new Set(['tool', 'command', 'mcp'])
const AI_CHAT_TOOL_MESSAGE_ID_MARKERS = ['-tool-', '-command-', '-mcp-']

/** 工具卡片所属的 assistant 回合 id：优先 turnId，旧快照回落到 `<assistantId>-tool-<n>` 前缀 */
function resolveAIChatToolOwnerTurnId(message: Record<string, unknown>) {
  const turnId = typeof message.turnId === 'string' ? message.turnId.trim() : ''
  if (turnId) {
    return turnId
  }
  const messageId = typeof message.id === 'string' ? message.id.trim() : ''
  if (!messageId) {
    return ''
  }
  for (const marker of AI_CHAT_TOOL_MESSAGE_ID_MARKERS) {
    const markerIndex = messageId.indexOf(marker)
    if (markerIndex > 0) {
      return messageId.slice(0, markerIndex)
    }
  }
  return ''
}

function resolveAIChatAssistantTurnId(message: Record<string, unknown>) {
  const turnId = typeof message.turnId === 'string' ? message.turnId.trim() : ''
  return turnId || (typeof message.id === 'string' ? message.id.trim() : '')
}

function buildAIChatStatusMetricsIndex(messageList: unknown[]): AIChatStatusMetricsIndex {
  const byAssistantId = new Map<string, AIChatStatusMetricsSnapshot>()
  let rounds = 0
  let steps = 0
  let trackedPromptTokens = 0
  let trackedOutputTokens = 0
  let trackedCacheReadTokens = 0
  let trackedStepCount = 0
  let lastAssistant: Record<string, unknown> | null = null
  let usageProviderType: string | null = null
  let currentUserIdentity: AIChatModelIdentity | null = null
  let modelMs = 0
  let toolMs = 0
  let firstTokenTotalMs = 0
  let firstTokenCount = 0
  let generationMs = 0
  let generationOutputTokens = 0
  let timedStepCount = 0
  // 工具调用用时推导：记住上一步的结束时间与「所属」工具卡片。
  // 真实消息顺序里工具卡片插在所属 assistant 之前（insertMessageBeforeAssistant），
  // 且工具卡片归属产生它的那一步（turnId 指向上一步 assistant），所以必须按归属判断，
  // 不能看数组位置：a2 自己的工具卡片常常排在 a1 与 a2 之间，其实是 a2 这条请求之后才执行的。
  let previousAssistantFinishedAtMs = 0
  let previousAssistantTurnId = ''
  let lastAssistantTurnId = ''
  let pendingUnownedToolExecution = false
  const toolOwnerTurnIds = new Set<string>()

  for (const item of messageList) {
    if (!item || typeof item !== 'object') {
      continue
    }
    const message = item as Record<string, unknown>
    const kind = typeof message.kind === 'string' ? message.kind : ''
    if (kind === 'user') {
      rounds += 1
      currentUserIdentity = normalizeAIChatModelIdentity(message.extra)
      previousAssistantFinishedAtMs = 0
      previousAssistantTurnId = ''
      lastAssistantTurnId = ''
      pendingUnownedToolExecution = false
      continue
    }
    if (kind !== 'assistant') {
      if (AI_CHAT_TOOL_EXECUTION_KINDS.has(kind)) {
        const ownerTurnId = resolveAIChatToolOwnerTurnId(message)
        if (ownerTurnId) {
          toolOwnerTurnIds.add(ownerTurnId)
        } else if (lastAssistantTurnId) {
          // 旧快照缺少 turnId/前缀：工具卡排在所属 assistant 之后时归到上一步
          toolOwnerTurnIds.add(lastAssistantTurnId)
        } else {
          // 工具卡排在所属 assistant 之前且缺少归属信息：交给下一条 assistant 认领
          pendingUnownedToolExecution = true
        }
      }
      continue
    }
    steps += 1
    lastAssistant = message
    const assistantTurnId = resolveAIChatAssistantTurnId(message)
    if (pendingUnownedToolExecution && assistantTurnId) {
      toolOwnerTurnIds.add(assistantTurnId)
      pendingUnownedToolExecution = false
    }
    lastAssistantTurnId = assistantTurnId
    const extra = message.extra && typeof message.extra === 'object' ? message.extra as Record<string, unknown> : null
    const identity = normalizeAIChatModelIdentity(extra) || currentUserIdentity
    usageProviderType = identity?.providerType ?? null
    if (extra) {
      const promptTokens = toNonNegativeNumber(extra.promptTokens)
      const outputTokens = toNonNegativeNumber(extra.outputTokens)
      const cacheReadTokens = toNonNegativeNumber(extra.cacheReadTokens)
      if (promptTokens !== null && promptTokens > 0) {
        trackedStepCount += 1
        trackedPromptTokens += promptTokens
        trackedOutputTokens += outputTokens ?? 0
        if (cacheReadTokens !== null) {
          trackedCacheReadTokens += cacheReadTokens
        }
      } else if (outputTokens !== null && outputTokens > 0) {
        trackedOutputTokens += outputTokens
      }
    }

    const startedAtMs = toNonNegativeNumber(extra?.statusStartedAtMs) ?? 0
    const finishedAtMs = toNonNegativeNumber(extra?.finishedAtMs) ?? 0
    // 流式中（含中途 replace 写入的 finishedAtMs）的步骤不计，完成后再纳入统计
    const isLiveStep = message.streaming === true || extra?.requestStatusLive === true
    if (startedAtMs > 0 && finishedAtMs > startedAtMs && !isLiveStep) {
      modelMs += finishedAtMs - startedAtMs
      timedStepCount += 1
      const firstTokenAtMs = toNonNegativeNumber(extra?.firstTokenAtMs) ?? 0
      if (firstTokenAtMs > startedAtMs) {
        firstTokenTotalMs += firstTokenAtMs - startedAtMs
        firstTokenCount += 1
        generationMs += Math.max(0, finishedAtMs - firstTokenAtMs)
        generationOutputTokens += toNonNegativeNumber(extra?.outputTokens) ?? 0
      }
      const previousStepHasToolExecution = previousAssistantTurnId ? toolOwnerTurnIds.has(previousAssistantTurnId) : false
      if (previousAssistantFinishedAtMs > 0 && startedAtMs > previousAssistantFinishedAtMs && previousStepHasToolExecution) {
        toolMs += startedAtMs - previousAssistantFinishedAtMs
      }
      previousAssistantFinishedAtMs = finishedAtMs
      previousAssistantTurnId = assistantTurnId
    } else if (!isLiveStep) {
      // 流式中的步骤不重置上一步结束时间：完成后还要用它和上一步计算工具调用间隔
      previousAssistantFinishedAtMs = 0
      previousAssistantTurnId = assistantTurnId
    }

    if (typeof message.id === 'string' && !byAssistantId.has(message.id)) {
      byAssistantId.set(message.id, {
        rounds,
        steps,
        trackedPromptTokens,
        trackedOutputTokens,
        trackedCacheReadTokens,
        trackedStepCount,
        lastAssistant,
        usageProviderType,
        modelMs,
        toolMs,
        firstTokenTotalMs,
        firstTokenCount,
        generationMs,
        generationOutputTokens,
        timedStepCount,
      })
    }
  }

  return {
    byAssistantId,
    final: {
      rounds,
      steps,
      trackedPromptTokens,
      trackedOutputTokens,
      trackedCacheReadTokens,
      trackedStepCount,
      lastAssistant,
      usageProviderType,
      modelMs,
      toolMs,
      firstTokenTotalMs,
      firstTokenCount,
      generationMs,
      generationOutputTokens,
      timedStepCount,
    },
  }
}

export function getAIChatStatusMetricsIndex(messages: unknown): AIChatStatusMetricsIndex {
  const messageList = (Array.isArray(messages) ? messages : EMPTY_MESSAGE_LIST) as unknown[]
  const cached = statusMetricsIndexCache.get(messageList)
  if (cached) {
    return cached
  }
  const index = buildAIChatStatusMetricsIndex(messageList)
  statusMetricsIndexCache.set(messageList, index)
  return index
}

function resolveAIChatStatusMetricsSnapshot(messages: unknown, upToAssistantId: unknown) {
  const index = getAIChatStatusMetricsIndex(messages)
  const targetAssistantId = typeof upToAssistantId === 'string' ? upToAssistantId.trim() : ''
  return targetAssistantId && index.byAssistantId.has(targetAssistantId)
    ? index.byAssistantId.get(targetAssistantId)!
    : index.final
}

interface AIChatStatusMetricsInput {
  messages?: unknown
  contextTokens?: unknown
  contextWindow?: unknown
  upstreamInputTokens?: unknown
  upstreamOutputTokens?: unknown
  providerType?: unknown
  upToAssistantId?: unknown
}

function toNonNegativeNumber(value: unknown) {
  const parsed = Number(value)
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : null
}

function clampPercent(value: number) {
  if (!Number.isFinite(value)) {
    return null
  }
  return Math.max(0, Math.min(100, value))
}

export function formatAIChatStatusTokens(value: unknown) {
  const parsed = Number(value)
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return '0'
  }
  if (parsed >= 1e9) {
    return `${(parsed / 1e9).toFixed(1)}B`
  }
  if (parsed >= 1e6) {
    return `${(parsed / 1e6).toFixed(1)}M`
  }
  if (parsed >= 1e3) {
    return `${Math.round(parsed / 1e3)}k`
  }
  return String(Math.round(parsed))
}

/** 单请求指标里的总耗时是不带标签的裸时长（如 "3.4s"）；带标签的时长不是总耗时 */
export function isAIChatBareElapsedMetric(metric: unknown) {
  return typeof metric === 'string' && /^\d+(?:\.\d+)?s$/.test(metric.trim())
}

/** 其它语言保存的首字指标形如「<标签> 3.0s」（标签可能含空格），按结尾的时长识别 */
export function isAIChatLabeledDurationMetric(metric: unknown) {
  return typeof metric === 'string' && /\s+\d+(?:\.\d+)?s$/.test(metric.trim())
}

/** 精确 token 数（千分位分隔），用于弹层里的用量明细 */
export function formatAIChatTokenCount(value: unknown, locale?: string) {
  const parsed = Number(value)
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return '0'
  }
  const rounded = Math.round(parsed)
  if (!locale) {
    return String(rounded)
  }
  try {
    return rounded.toLocaleString(locale)
  } catch {
    return String(rounded)
  }
}

/** 时长单位文案的翻译键 */
/**
 * 时长模板的翻译键。整句交给译者控制格式，而不是拼「分/秒」单字——
 * 已有的 "分" 在多数语言里译作「分数/积分」（Punkt / point / ポイント），拼出来会是「58Punkt53s」。
 */
export type AIChatDurationTemplate = '{seconds}秒' | '{minutes}分{seconds}秒' | '{hours}时{minutes}分'

export type AIChatDurationTranslate = (key: AIChatDurationTemplate, params: Record<string, number | string>) => string

function interpolateAIChatDurationTemplate(key: AIChatDurationTemplate, params: Record<string, number | string>) {
  return key.replace(/\{(\w+)\}/g, (_, name: string) => String(params[name] ?? ''))
}

/**
 * 时长格式化：< 60 秒保留一位小数（「9.2秒」），之后按 分/秒、时/分 取整（「58分53秒」「2时5分」）。
 * 文案经 translate 取 i18n 模板，默认回退为中文模板，便于纯函数单测。
 */
export function formatAIChatDuration(milliseconds: unknown, translate: AIChatDurationTranslate = interpolateAIChatDurationTemplate) {
  const parsed = Number(milliseconds)
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return ''
  }
  const totalSeconds = Math.round(parsed / 1000)
  if (totalSeconds < 60) {
    return translate('{seconds}秒', { seconds: (parsed / 1000).toFixed(1) })
  }
  const hours = Math.floor(totalSeconds / 3600)
  const minutes = Math.floor((totalSeconds % 3600) / 60)
  const seconds = totalSeconds % 60
  if (hours > 0) {
    return translate('{hours}时{minutes}分', { hours, minutes })
  }
  return translate('{minutes}分{seconds}秒', { minutes, seconds })
}

export function computeAIChatStatusMetrics({
  messages,
  contextTokens,
  contextWindow,
  upstreamInputTokens,
  upstreamOutputTokens,
  providerType,
  upToAssistantId,
}: AIChatStatusMetricsInput): AIChatStatusMetrics {
  const snapshot = resolveAIChatStatusMetricsSnapshot(messages, upToAssistantId)
  const {
    rounds,
    steps,
    trackedPromptTokens,
    trackedOutputTokens,
    trackedCacheReadTokens,
    trackedStepCount,
    lastAssistant,
  } = snapshot

  const normalizedUpstreamInput = toNonNegativeNumber(upstreamInputTokens) ?? 0
  const normalizedUpstreamOutput = toNonNegativeNumber(upstreamOutputTokens) ?? 0
  let inputTokens = normalizedUpstreamInput
  let outputTokens = normalizedUpstreamOutput
  let cacheReadTokens = 0
  let cacheHitRate: number | null = null

  if (trackedStepCount > 0) {
    inputTokens = trackedPromptTokens
    outputTokens = trackedOutputTokens
    cacheReadTokens = trackedCacheReadTokens
    cacheHitRate = clampPercent((trackedCacheReadTokens / trackedPromptTokens) * 100)
  } else if (lastAssistant) {
    const lastExtra = lastAssistant.extra && typeof lastAssistant.extra === 'object' ? lastAssistant.extra as Record<string, unknown> : null
    const lastCacheReadTokens = toNonNegativeNumber(lastExtra?.cacheReadTokens)
    if (lastCacheReadTokens !== null && normalizedUpstreamInput > 0) {
      const usageProviderType = snapshot.usageProviderType || providerType
      // Messages 协议的 input_tokens 不含缓存读取部分，回退估算时需加回
      const promptDenominator = usageProviderType === 'Messages' ? normalizedUpstreamInput + lastCacheReadTokens : normalizedUpstreamInput
      if (usageProviderType === 'Messages') {
        inputTokens = promptDenominator
      }
      cacheReadTokens = lastCacheReadTokens
      cacheHitRate = promptDenominator > 0 ? clampPercent((lastCacheReadTokens / promptDenominator) * 100) : null
    }
  }

  const normalizedContextTokens = toNonNegativeNumber(contextTokens) ?? 0
  const normalizedContextWindow = toNonNegativeNumber(contextWindow) ?? 0
  const contextPercent = normalizedContextWindow > 0 && normalizedContextTokens > 0
    ? clampPercent((normalizedContextTokens / normalizedContextWindow) * 100)
    : null

  return {
    rounds,
    steps,
    totalTokens: inputTokens + outputTokens,
    inputTokens,
    outputTokens,
    cacheReadTokens,
    cacheHitRate,
    contextPercent,
  }
}

/** 会话累计时长/速度，upToAssistantId 语义同 computeAIChatStatusMetrics */
export function computeAIChatSessionTiming(messages: unknown, upToAssistantId?: unknown): AIChatSessionTiming {
  const snapshot = resolveAIChatStatusMetricsSnapshot(messages, upToAssistantId)
  const avgFirstTokenMs = snapshot.firstTokenCount > 0 ? snapshot.firstTokenTotalMs / snapshot.firstTokenCount : null
  const tokensPerSecond = snapshot.generationMs > 0 && snapshot.generationOutputTokens > 0
    ? snapshot.generationOutputTokens / (snapshot.generationMs / 1000)
    : null
  return {
    modelMs: snapshot.modelMs,
    toolMs: snapshot.toolMs,
    avgFirstTokenMs,
    tokensPerSecond,
    timedStepCount: snapshot.timedStepCount,
    firstTokenCount: snapshot.firstTokenCount,
  }
}

/** 由账本推导上下文分项：系统提示词 + 各 API 消息估算值之和 */
export function computeAIChatContextTokenBreakdown(
  ledger: { systemRawTokens?: unknown; entries?: Map<string, unknown> | null } | null | undefined,
): AIChatContextTokenBreakdown {
  let messageRawTokens = 0
  if (ledger?.entries && typeof ledger.entries.values === 'function') {
    for (const rawTokens of ledger.entries.values()) {
      const tokens = toNonNegativeNumber(rawTokens)
      if (tokens !== null) {
        messageRawTokens += tokens
      }
    }
  }
  return {
    systemRawTokens: toNonNegativeNumber(ledger?.systemRawTokens) ?? 0,
    toolRawTokens: 0,
    messageRawTokens,
  }
}
