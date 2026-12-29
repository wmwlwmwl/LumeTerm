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
  cacheHitRate: number | null
  contextPercent: number | null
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
}

export interface AIChatStatusMetricsIndex {
  byAssistantId: Map<string, AIChatStatusMetricsSnapshot>
  final: AIChatStatusMetricsSnapshot
}

const EMPTY_MESSAGE_LIST: unknown[] = []
const statusMetricsIndexCache = new WeakMap<object, AIChatStatusMetricsIndex>()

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

  for (const item of messageList) {
    if (!item || typeof item !== 'object') {
      continue
    }
    const message = item as Record<string, unknown>
    const kind = typeof message.kind === 'string' ? message.kind : ''
    if (kind === 'user') {
      rounds += 1
      currentUserIdentity = normalizeAIChatModelIdentity(message.extra)
      continue
    }
    if (kind !== 'assistant') {
      continue
    }
    steps += 1
    lastAssistant = message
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

export function computeAIChatStatusMetrics({
  messages,
  contextTokens,
  contextWindow,
  upstreamInputTokens,
  upstreamOutputTokens,
  providerType,
  upToAssistantId,
}: AIChatStatusMetricsInput): AIChatStatusMetrics {
  const messageList = (Array.isArray(messages) ? messages : EMPTY_MESSAGE_LIST) as unknown[]
  const targetAssistantId = typeof upToAssistantId === 'string' ? upToAssistantId.trim() : ''
  const index = getAIChatStatusMetricsIndex(messageList)
  const snapshot = targetAssistantId && index.byAssistantId.has(targetAssistantId)
    ? index.byAssistantId.get(targetAssistantId)!
    : index.final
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
  let cacheHitRate: number | null = null

  if (trackedStepCount > 0) {
    inputTokens = trackedPromptTokens
    outputTokens = trackedOutputTokens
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
    cacheHitRate,
    contextPercent,
  }
}
