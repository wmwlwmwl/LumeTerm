type AIChatContextProfileProvider = {
  id?: unknown
  provider?: unknown
  model?: unknown
  systemPromptAppend?: unknown
  systemPromptPresetId?: unknown
  webSearchEnabled?: unknown
}

type AIChatContextTokensHintLedger = {
  systemRawTokens?: unknown
  entries?: ReadonlyMap<string, number> | null
  profileKey?: unknown
}

export type AIChatContextTokensHintOptions = {
  ledger?: AIChatContextTokensHintLedger | null
  expectedProfileKey?: string
  requiredMessageIds?: readonly string[]
}

const AI_CONTEXT_HINT_TEXT_TOKEN_FACTOR = 5
const AI_CONTEXT_HINT_MESSAGE_OVERHEAD_TOKENS = 64
const AI_CONTEXT_PROFILE_KEY_SEPARATOR = String.fromCharCode(0)

export function buildAIChatContextProfileKey(provider: AIChatContextProfileProvider | null | undefined) {
  if (!provider || typeof provider !== 'object') {
    return ''
  }
  const id = typeof provider.id === 'string' ? provider.id.trim() : ''
  const providerType = typeof provider.provider === 'string' && provider.provider.trim()
    ? provider.provider.trim()
    : 'Compatible'
  const model = typeof provider.model === 'string' ? provider.model.trim() : ''
  const systemPromptAppend = typeof provider.systemPromptAppend === 'string' ? provider.systemPromptAppend.trim() : ''
  const systemPromptPresetId = typeof provider.systemPromptPresetId === 'string' ? provider.systemPromptPresetId.trim() : ''
  const webSearchEnabled = provider.webSearchEnabled === true ? '1' : '0'
  return [id, providerType, model, systemPromptAppend, systemPromptPresetId, webSearchEnabled].join(AI_CONTEXT_PROFILE_KEY_SEPARATOR)
}

function parseAIChatMCPServerPromptCommand(rawConfig: unknown) {
  if (typeof rawConfig !== 'string' || !rawConfig.trim()) {
    return { command: '', args: [] as string[] }
  }
  try {
    const config = JSON.parse(rawConfig) as Record<string, unknown>
    if (!config || typeof config !== 'object') {
      return { command: '', args: [] as string[] }
    }
    return {
      command: typeof config.command === 'string' ? config.command.trim() : '',
      args: Array.isArray(config.args) ? config.args.filter((arg): arg is string => typeof arg === 'string') : [],
    }
  } catch {
    return { command: '', args: [] as string[] }
  }
}

export function buildAIChatMCPPromptSignature(servers: unknown) {
  if (!Array.isArray(servers)) {
    return ''
  }
  const normalized = servers.map((rawServer) => {
    const server = rawServer && typeof rawServer === 'object' ? rawServer as Record<string, unknown> : {}
    const { command, args } = parseAIChatMCPServerPromptCommand(server.config)
    const tools = (Array.isArray(server.tools) ? server.tools : []).map((rawTool) => {
      const tool = rawTool && typeof rawTool === 'object' ? rawTool as Record<string, unknown> : {}
      return {
        name: typeof tool.name === 'string' ? tool.name.trim() : '',
        description: typeof tool.description === 'string' ? tool.description : '',
        inputSchema: tool.inputSchema ?? null,
        enabledForPrompt: tool.enabledForPrompt !== false,
      }
    }).filter((tool) => tool.name).sort((left, right) => left.name.localeCompare(right.name))
    return {
      name: typeof server.name === 'string' ? server.name.trim() : '',
      source: typeof server.source === 'string' ? server.source.trim() : '',
      disabled: server.disabled === true,
      disabledForPrompts: server.disabledForPrompts === true,
      status: typeof server.status === 'string' ? server.status.trim() : '',
      instructions: typeof server.instructions === 'string' ? server.instructions : '',
      command,
      args,
      resources: Array.isArray(server.resources) ? server.resources : [],
      resourceTemplates: Array.isArray(server.resourceTemplates) ? server.resourceTemplates : [],
      tools,
    }
  }).sort((left, right) => `${left.name}${AI_CONTEXT_PROFILE_KEY_SEPARATOR}${left.source}`.localeCompare(`${right.name}${AI_CONTEXT_PROFILE_KEY_SEPARATOR}${right.source}`))
  return JSON.stringify(normalized)
}

export function resolveAIChatContextProfileKey(
  providerId: string,
  providers: readonly AIChatContextProfileProvider[] | null | undefined,
) {
  const normalizedProviderId = typeof providerId === 'string' ? providerId.trim() : ''
  if (!normalizedProviderId || !Array.isArray(providers)) {
    return ''
  }
  return buildAIChatContextProfileKey(providers.find((item) => item?.id === normalizedProviderId) || null)
}

// 前端无法精确分词：按字符数 5 倍作为上界（覆盖最重启发式权重），含图片时退回后端精确检查。
// 仅当账本属于当前供应商/模型且覆盖本次实际发送的全部历史消息时才返回 hint，否则省略走精确路径。
export function resolveAIChatContextTokensHint(
  conversationId: string,
  pendingText = '',
  pendingImageCount = 0,
  options: AIChatContextTokensHintOptions = {},
) {
  const normalizedConversationId = typeof conversationId === 'string' ? conversationId.trim() : ''
  if (!normalizedConversationId || pendingImageCount > 0) {
    return undefined
  }
  const ledger = options.ledger
  const entries = ledger?.entries
  if (!ledger || !entries) {
    return undefined
  }
  const expectedProfileKey = typeof options.expectedProfileKey === 'string' ? options.expectedProfileKey.trim() : ''
  const ledgerProfileKey = typeof ledger.profileKey === 'string' ? ledger.profileKey.trim() : ''
  if (!expectedProfileKey || ledgerProfileKey !== expectedProfileKey) {
    return undefined
  }
  const requiredMessageIds = Array.isArray(options.requiredMessageIds) ? options.requiredMessageIds : []
  for (const rawMessageId of requiredMessageIds) {
    const messageId = typeof rawMessageId === 'string' ? rawMessageId.trim() : ''
    if (!messageId || !entries.has(messageId)) {
      return undefined
    }
  }
  const systemRawTokens = Number(ledger.systemRawTokens)
  if (!Number.isFinite(systemRawTokens) || systemRawTokens <= 0) {
    return undefined
  }
  let totalTokens = Math.trunc(systemRawTokens)
  for (const rawTokens of entries.values()) {
    const tokens = Number(rawTokens)
    if (Number.isFinite(tokens) && tokens > 0) {
      totalTokens += Math.trunc(tokens)
    }
  }
  if (!Number.isFinite(totalTokens) || totalTokens <= 0) {
    return undefined
  }
  const pendingTextLength = typeof pendingText === 'string' ? pendingText.length : 0
  const hint = totalTokens + pendingTextLength * AI_CONTEXT_HINT_TEXT_TOKEN_FACTOR + AI_CONTEXT_HINT_MESSAGE_OVERHEAD_TOKENS
  return Number.isFinite(hint) && hint > 0 ? Math.trunc(hint) : undefined
}
