import * as AIBindings from '../../../bindings/lumeterm/internal/wailsapp/aibindings'
import { t } from '../../i18n.ts'
import { canUseDedicatedWebSearchCandidate } from './providers/index.ts'

export type AIProviderCustomHeader = {
  name: string
  value: string
}

type AIProvider = {
  id: string
  name: string
  provider: string
  model: string
  baseUrl: string
  apiKey: string
  cacheStrategy: string
  customHeaders: AIProviderCustomHeader[]
  webSearchEnabled: boolean
  dedicatedWebSearchEnabled: boolean
  dedicatedWebSearchProviderId: string
  dedicatedProxyEnabled: boolean
  dedicatedProxyId: string
  reasoningEffort: string
  enableReasoningEffort: boolean
  openAiLegacyReasoningFormatEnabled: boolean
  systemPromptAppend: string
  systemPromptPresetId: string
  modelMaxTokens: number
  modelMaxThinkingTokens: number
  modelTemperature: number | null
  modelTopP: number | null
  openAiResponsesUsePromptCacheRetention: boolean
  openAiResponsesFinishOnCompletedEvent: boolean
  pinned: boolean
  updatedAt: number
}

type AIProviderPromptCacheFormatPolicy = {
  format: string
  durations: string[]
}

export type AIProviderPromptCachePolicy = {
  modelId: string
  known: boolean
  format: string
  supportedDurations: string[]
  defaultDuration: string
  availableFormats: AIProviderPromptCacheFormatPolicy[]
}

export interface AIProviderState {
  currentProviderId: string
  providers: AIProvider[]
}

const EMPTY_STATE: AIProviderState = { currentProviderId: '', providers: [] }
const EMPTY_PROMPT_CACHE_POLICY: AIProviderPromptCachePolicy = {
  modelId: '',
  known: false,
  format: '',
  supportedDurations: [],
  defaultDuration: '',
  availableFormats: [],
}
const VALID_PROTOCOLS = new Set<string>(['Compatible', 'Responses', 'Messages'])
const VALID_CACHE_STRATEGIES = new Set<string>(['off', 'model', '5m', '1h', '30m', 'in_memory', '24h'])
const VALID_REASONING_EFFORTS = new Set<string>(['disable', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'])
const VALID_PROMPT_CACHE_FORMATS = new Set<string>(['prompt_cache_options', 'prompt_cache_retention'])
const VALID_PROMPT_CACHE_DURATIONS = new Set<string>(['30m', 'in_memory', '24h'])

function normalizeProtocol(value: unknown): string {
  const nextValue = typeof value === 'string' ? value.trim() : ''
  return VALID_PROTOCOLS.has(nextValue) ? nextValue : 'Compatible'
}

function normalizeCacheStrategy(value: unknown): string {
  const nextValue = typeof value === 'string' ? value.trim() : ''
  return VALID_CACHE_STRATEGIES.has(nextValue) ? nextValue : 'model'
}

function normalizeReasoningEffort(value: unknown): string {
  const nextValue = typeof value === 'string' ? value.trim().toLowerCase() : ''
  return VALID_REASONING_EFFORTS.has(nextValue) ? nextValue : 'disable'
}

function normalizePositiveInteger(value: unknown): number {
  const nextValue = Number(value)
  if (!Number.isFinite(nextValue) || nextValue <= 0) {
    return 0
  }
  return Math.floor(nextValue)
}

function normalizeOptionalNumber(value: unknown): number | null {
  if (typeof value !== 'number' && typeof value !== 'string') {
    return null
  }
  if (typeof value === 'string' && !value.trim()) {
    return null
  }
  const nextValue = Number(value)
  return Number.isFinite(nextValue) ? nextValue : null
}

export function normalizeAIProviderCustomHeaders(value: unknown): AIProviderCustomHeader[] {
  const headers = Array.isArray(value) ? value : []
  const normalized: AIProviderCustomHeader[] = []
  const indexByName = new Map<string, number>()
  for (const header of headers) {
    const candidate = (header ?? {}) as Record<string, unknown>
    const name = typeof candidate.name === 'string' ? candidate.name.trim() : ''
    if (!name) {
      continue
    }
    const normalizedHeader = {
      name,
      value: typeof candidate.value === 'string' ? candidate.value.trim() : '',
    }
    const key = name.toLowerCase()
    const existingIndex = indexByName.get(key)
    if (existingIndex === undefined) {
      indexByName.set(key, normalized.length)
      normalized.push(normalizedHeader)
    } else {
      normalized[existingIndex] = normalizedHeader
    }
  }
  return normalized
}

function normalizePromptCacheFormatPolicy(value: unknown): AIProviderPromptCacheFormatPolicy | null {
  const option = (value ?? {}) as Record<string, unknown>
  const format = typeof option.format === 'string' && VALID_PROMPT_CACHE_FORMATS.has(option.format)
    ? option.format
    : ''
  const durations = Array.isArray(option.durations)
    ? [...new Set(option.durations
      .filter((duration) => typeof duration === 'string' && VALID_PROMPT_CACHE_DURATIONS.has(duration))
      .map((duration) => duration as string))]
    : []
  return format && durations.length > 0 ? { format, durations } : null
}

function normalizePromptCachePolicy(value: unknown, modelId: unknown): AIProviderPromptCachePolicy {
  const policy = (value ?? {}) as Record<string, unknown>
  const format = typeof policy.format === 'string' && VALID_PROMPT_CACHE_FORMATS.has(policy.format)
    ? policy.format
    : ''
  const supportedDurations = Array.isArray(policy.supportedDurations)
    ? policy.supportedDurations
      .filter((duration) => typeof duration === 'string' && VALID_PROMPT_CACHE_DURATIONS.has(duration))
      .map((duration) => duration as string)
    : []
  const defaultDuration = typeof policy.defaultDuration === 'string' && supportedDurations.includes(policy.defaultDuration)
    ? policy.defaultDuration
    : ''
  const availableFormats = Array.isArray(policy.availableFormats)
    ? policy.availableFormats
      .map(normalizePromptCacheFormatPolicy)
      .filter((option): option is AIProviderPromptCacheFormatPolicy => option !== null)
    : []
  return {
    modelId: typeof policy.modelId === 'string' && policy.modelId.trim()
      ? policy.modelId.trim()
      : normalizeModel(modelId),
    known: policy.known === true && format !== '' && supportedDurations.length > 0,
    format,
    supportedDurations,
    defaultDuration,
    availableFormats,
  }
}

function normalizeModel(value: unknown): string {
  const nextValue = typeof value === 'string' ? value.trim() : ''
  return nextValue === t('未选择模型') ? '' : nextValue
}

function normalizeProvider(provider: unknown, index: number): AIProvider {
  const p = (provider ?? {}) as Record<string, unknown>
  const now = Date.now()
  return {
    id: typeof p.id === 'string' && p.id.trim() ? p.id.trim() : `ai-provider-${index}-${now}`,
    name: typeof p.name === 'string' && p.name.trim() ? p.name.trim() : t('未命名供应商'),
    provider: normalizeProtocol(p.provider),
    model: normalizeModel(p.model),
    baseUrl: typeof p.baseUrl === 'string' ? p.baseUrl.trim() : '',
    apiKey: typeof p.apiKey === 'string' ? p.apiKey.trim() : '',
    cacheStrategy: normalizeCacheStrategy(p.cacheStrategy),
    customHeaders: normalizeAIProviderCustomHeaders(p.customHeaders),
    webSearchEnabled: p.webSearchEnabled !== false,
    dedicatedWebSearchEnabled: Boolean(p.dedicatedWebSearchEnabled),
    dedicatedWebSearchProviderId: typeof p.dedicatedWebSearchProviderId === 'string' ? p.dedicatedWebSearchProviderId.trim() : '',
    dedicatedProxyEnabled: Boolean(p.dedicatedProxyEnabled),
    dedicatedProxyId: typeof p.dedicatedProxyId === 'string' ? p.dedicatedProxyId.trim() : '',
    reasoningEffort: normalizeReasoningEffort(p.reasoningEffort),
    enableReasoningEffort: Boolean(p.enableReasoningEffort)
      || normalizeReasoningEffort(p.reasoningEffort) !== 'disable'
      || normalizePositiveInteger(p.modelMaxTokens) > 0
      || normalizePositiveInteger(p.modelMaxThinkingTokens) > 0,
    openAiLegacyReasoningFormatEnabled: p.openAiLegacyReasoningFormatEnabled === true,
    systemPromptAppend: typeof p.systemPromptAppend === 'string' ? p.systemPromptAppend.replace(/\r\n/g, '\n').trim() : '',
    systemPromptPresetId: typeof p.systemPromptPresetId === 'string' ? p.systemPromptPresetId.trim() : '',
    modelMaxTokens: normalizePositiveInteger(p.modelMaxTokens),
    modelMaxThinkingTokens: normalizePositiveInteger(p.modelMaxThinkingTokens),
    modelTemperature: normalizeOptionalNumber(p.modelTemperature),
    modelTopP: normalizeOptionalNumber(p.modelTopP),
    openAiResponsesUsePromptCacheRetention: p.openAiResponsesUsePromptCacheRetention === true,
    openAiResponsesFinishOnCompletedEvent: p.openAiResponsesFinishOnCompletedEvent === true,
    pinned: Boolean(p.pinned),
    updatedAt: typeof p.updatedAt === 'number' ? p.updatedAt : now,
  }
}

export function normalizeAIProviderState(state: unknown): AIProviderState {
  const stateRecord = (state ?? {}) as { providers?: unknown; currentProviderId?: unknown }
  const providers = Array.isArray(stateRecord.providers) ? stateRecord.providers.map((provider, index) => normalizeProvider(provider, index)) : []
  const idSet = new Set(providers.map((provider) => provider.id))

  const normalizedProviders = providers.map((provider) => {
    const webSearchEnabled = provider.webSearchEnabled
    let dedicatedWebSearchEnabled = provider.dedicatedWebSearchEnabled
    let dedicatedWebSearchProviderId = provider.dedicatedWebSearchProviderId
    const dedicatedCandidateIds = new Set(
      providers
        .filter((item) => item.id !== provider.id)
        .filter((item) => canUseDedicatedWebSearchCandidate(item.provider))
        .map((item) => item.id),
    )

    if (dedicatedWebSearchProviderId === provider.id) {
      dedicatedWebSearchProviderId = ''
    }

    if (dedicatedWebSearchEnabled) {
      if (!dedicatedWebSearchProviderId || !dedicatedCandidateIds.has(dedicatedWebSearchProviderId)) {
        const fallbackProvider = providers.find((item) => item.id !== provider.id && canUseDedicatedWebSearchCandidate(item.provider))
        dedicatedWebSearchProviderId = fallbackProvider?.id || ''
        dedicatedWebSearchEnabled = Boolean(dedicatedWebSearchProviderId)
      }
    } else if (dedicatedWebSearchProviderId && !dedicatedCandidateIds.has(dedicatedWebSearchProviderId)) {
      dedicatedWebSearchProviderId = ''
    }

    return {
      ...provider,
      webSearchEnabled,
      dedicatedWebSearchEnabled,
      dedicatedWebSearchProviderId,
    }
  })

  const currentProviderId = typeof stateRecord.currentProviderId === 'string' && idSet.has(stateRecord.currentProviderId)
    ? stateRecord.currentProviderId
    : ''

  return {
    currentProviderId,
    providers: normalizedProviders,
  }
}

export async function getAIProviderState(): Promise<AIProviderState> {
  try {
    const state = await AIBindings.GetAIProviderState()
    return normalizeAIProviderState(state)
  } catch {
    return EMPTY_STATE
  }
}

export async function getAIProviderPromptCachePolicy(modelId: unknown): Promise<AIProviderPromptCachePolicy> {
  const normalizedModelId = normalizeModel(modelId)
  if (!normalizedModelId) {
    return { ...EMPTY_PROMPT_CACHE_POLICY, modelId: normalizedModelId }
  }
  try {
    return normalizePromptCachePolicy(await AIBindings.GetAIProviderPromptCachePolicy(normalizedModelId), normalizedModelId)
  } catch {
    return { ...EMPTY_PROMPT_CACHE_POLICY, modelId: normalizedModelId }
  }
}

export async function getAIModelContextWindow(provider: unknown, modelId: unknown): Promise<number> {
  const normalizedProvider = typeof provider === 'string' && provider.trim() ? provider.trim() : 'Compatible'
  const normalizedModelId = typeof modelId === 'string' ? modelId.trim() : ''
  try {
    const value = Number(await AIBindings.GetAIModelContextWindow(normalizedProvider, normalizedModelId))
    return Number.isFinite(value) && value > 0 ? Math.trunc(value) : 0
  } catch {
    return 0
  }
}

export async function saveAIProviderState(state: unknown): Promise<AIProviderState> {
  const normalizedState = normalizeAIProviderState(state)
  await AIBindings.SaveAIProviderState(JSON.stringify(normalizedState))
  return normalizedState
}