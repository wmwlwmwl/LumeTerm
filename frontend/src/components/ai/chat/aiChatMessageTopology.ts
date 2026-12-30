// 桥接模块（自 .js 收编后类型化）：AI 对话消息分组与回合拓扑
/** 宽松消息形状（来自 Go 桥/事件 payload，字段按需读取） */
interface AIChatMessageLike {
  kind?: unknown;
  id?: unknown;
  turnId?: unknown;
  [key: string]: unknown;
}

/** 助手回合条目（assistant 消息 + 其子消息分组） */
interface AssistantTurnEntry {
  type: 'assistant-turn';
  id: unknown;
  turnId: string;
  assistant: AIChatMessageLike;
  reasoning: AIChatMessageLike[];
  tools: AIChatMessageLike[];
}

/** 分组后的对话条目 */
export type ConversationGroup =
  | { type: 'user'; id: unknown; message: AIChatMessageLike }
  | { type: 'context-condense'; id: unknown; message: AIChatMessageLike }
  | AssistantTurnEntry
  | { type: 'reasoning'; id: unknown; message: AIChatMessageLike }
  | { type: 'tool-session'; id: unknown; tools: AIChatMessageLike[] };

/** 分支锚点（getConversationBranchAnchor 输出） */
export interface ConversationBranchAnchor {
  message: AIChatMessageLike | null;
  messageIndex: number;
  cutIndex: number;
  turnId: string;
}

function normalizeString(value: unknown): string {
  return typeof value === 'string' ? value.trim() : ''
}

// assistant 回合的子消息类型：这些 kind 通过 turnId / id 前缀挂在某个 assistant 回合下，
// 一旦所属回合消失就会变成无归属的残留卡片。`condense_context`、`user`、`assistant` 不属于此列。
export const ASSISTANT_TURN_CHILD_KINDS = new Set([
  'reasoning',
  'tool',
  'completion',
  'command',
  'mcp',
  'followup',
])

const TURN_ID_MARKERS = ['-tool-', '-command-', '-mcp-', '-followup-']

function isAssistantTurnChildMessage(message: AIChatMessageLike | null | undefined): boolean {
  return ASSISTANT_TURN_CHILD_KINDS.has(normalizeString(message?.kind))
}

function deriveAssistantTurnId(message: AIChatMessageLike | null | undefined): string {
  const kind = normalizeString(message?.kind)
  const explicitTurnId = normalizeString(message?.turnId)

  if (kind === 'assistant') {
    return explicitTurnId || normalizeString(message?.id)
  }

  if (!isAssistantTurnChildMessage(message)) {
    return ''
  }

  if (explicitTurnId) {
    return explicitTurnId
  }

  const messageId = normalizeString(message?.id)
  if (!messageId) {
    return ''
  }

  for (const marker of TURN_ID_MARKERS) {
    const index = messageId.indexOf(marker)
    if (index > 0) {
      return messageId.slice(0, index)
    }
  }

  if (messageId.endsWith('-reasoning')) {
    return messageId.slice(0, -'-reasoning'.length)
  }

  return ''
}

function createAssistantTurnEntry(message: AIChatMessageLike): AssistantTurnEntry {
  return {
    type: 'assistant-turn',
    id: message.id,
    turnId: deriveAssistantTurnId(message) || normalizeString(message?.id),
    assistant: message,
    reasoning: [],
    tools: [],
  }
}

function attachMessageToTurn(turnEntry: AssistantTurnEntry | null | undefined, message: AIChatMessageLike): void {
  if (!turnEntry || !message) {
    return
  }

  if (normalizeString(message.kind) === 'reasoning') {
    turnEntry.reasoning.push(message)
    return
  }

  turnEntry.tools.push(message)
}

export interface AIConversationGrouping {
  messages: AIChatMessageLike[]
  groups: ConversationGroup[]
  startIndices: number[]
  minIndices: number[]
  maxIndices: number[]
  turnIdToGroupIndex: Map<string, number>
  orphanCount: number
  ordered: boolean
}

interface PendingChild {
  message: AIChatMessageLike
  index: number
}

function groupConversationMessagesWithMeta(messages: unknown = []): AIConversationGrouping {
  const list = (Array.isArray(messages) ? messages : []) as AIChatMessageLike[]
  const groups: ConversationGroup[] = []
  const startIndices: number[] = []
  const minIndices: number[] = []
  const maxIndices: number[] = []
  const turnMap = new Map<string, AssistantTurnEntry>()
  const turnIdToGroupIndex = new Map<string, number>()
  const pendingChildren = new Map<string, PendingChild[]>()
  let orphanCount = 0

  const addGroup = (entry: ConversationGroup, startIndex: number, minIndex: number, maxIndex: number) => {
    groups.push(entry)
    startIndices.push(startIndex)
    minIndices.push(minIndex)
    maxIndices.push(maxIndex)
    return groups.length - 1
  }
  const expandGroupRange = (groupIndex: number | undefined, index: number) => {
    if (groupIndex === undefined) {
      return
    }
    if (index < minIndices[groupIndex]) {
      minIndices[groupIndex] = index
    }
    if (index > maxIndices[groupIndex]) {
      maxIndices[groupIndex] = index
    }
  }

  for (let index = 0; index < list.length; index += 1) {
    const message = list[index]
    if (!message || typeof message !== 'object') {
      continue
    }

    const kind = normalizeString(message.kind)

    if (kind === 'user') {
      addGroup({ type: 'user', id: message.id, message }, index, index, index)
      continue
    }

    if (kind === 'condense_context') {
      addGroup({ type: 'context-condense', id: message.id, message }, index, index, index)
      continue
    }

    if (kind === 'assistant') {
      const turnEntry = createAssistantTurnEntry(message)
      const groupIndex = addGroup(turnEntry, index, index, index)
      if (turnEntry.turnId) {
        turnMap.set(turnEntry.turnId, turnEntry)
        turnIdToGroupIndex.set(turnEntry.turnId, groupIndex)
        const queuedChildren = pendingChildren.get(turnEntry.turnId)
        if (Array.isArray(queuedChildren) && queuedChildren.length > 0) {
          queuedChildren.forEach((child) => {
            attachMessageToTurn(turnEntry, child.message)
            expandGroupRange(groupIndex, child.index)
          })
          pendingChildren.delete(turnEntry.turnId)
        }
      }
      continue
    }

    if (!isAssistantTurnChildMessage(message)) {
      continue
    }

    const turnId = deriveAssistantTurnId(message)
    if (turnId && turnMap.has(turnId)) {
      attachMessageToTurn(turnMap.get(turnId), message)
      expandGroupRange(turnIdToGroupIndex.get(turnId), index)
      continue
    }

    if (turnId) {
      const currentPending = pendingChildren.get(turnId) || []
      currentPending.push({ message, index })
      pendingChildren.set(turnId, currentPending)
      continue
    }

    if (kind === 'reasoning') {
      addGroup({ type: 'reasoning', id: message.id, message }, index, index, index)
    } else {
      addGroup({ type: 'tool-session', id: message.id, tools: [message] }, index, index, index)
    }
  }

  for (const [turnId, queuedChildren] of pendingChildren.entries()) {
    orphanCount += 1
    const fallbackReasoning = queuedChildren.filter((item) => normalizeString(item.message?.kind) === 'reasoning')
    const fallbackTools = queuedChildren.filter((item) => normalizeString(item.message?.kind) !== 'reasoning')

    if (fallbackReasoning.length > 0) {
      fallbackReasoning.forEach((item) => {
        addGroup({ type: 'reasoning', id: item.message.id, message: item.message }, -1, item.index, item.index)
      })
    }

    if (fallbackTools.length > 0) {
      const minIndex = Math.min(...fallbackTools.map((item) => item.index))
      const maxIndex = Math.max(...fallbackTools.map((item) => item.index))
      addGroup({ type: 'tool-session', id: `orphan-${turnId}`, tools: fallbackTools.map((item) => item.message) }, -1, minIndex, maxIndex)
    }
  }

  let ordered = true
  let previousMax = -1
  for (let groupIndex = 0; groupIndex < groups.length; groupIndex += 1) {
    if (startIndices[groupIndex] < 0 || minIndices[groupIndex] <= previousMax) {
      ordered = false
      break
    }
    previousMax = maxIndices[groupIndex]
  }

  return {
    messages: list,
    groups,
    startIndices,
    minIndices,
    maxIndices,
    turnIdToGroupIndex,
    orphanCount,
    ordered,
  }
}

export function groupConversationMessages(messages: unknown = []): ConversationGroup[] {
  return groupConversationMessagesWithMeta(messages).groups
}

export function groupConversationMessagesIncremental(previous: AIConversationGrouping | null | undefined, messages: unknown = []): AIConversationGrouping {
  const nextList = (Array.isArray(messages) ? messages : []) as AIChatMessageLike[]
  if (!previous) {
    return groupConversationMessagesWithMeta(nextList)
  }
  if (previous.messages === nextList) {
    return previous
  }
  if (!previous.ordered || previous.orphanCount > 0 || previous.messages.length === 0) {
    return groupConversationMessagesWithMeta(nextList)
  }
  const prevList = previous.messages
  const prevLength = prevList.length
  const nextLength = nextList.length
  if (nextLength < prevLength) {
    return groupConversationMessagesWithMeta(nextList)
  }
  let prefixLen = 0
  const minLength = Math.min(prevLength, nextLength)
  while (prefixLen < minLength && prevList[prefixLen] === nextList[prefixLen]) {
    prefixLen += 1
  }
  if (prefixLen === prevLength && nextLength === prevLength) {
    return { ...previous, messages: nextList }
  }

  const affected = new Set<number>()
  let low = 0
  let high = previous.groups.length
  while (low < high) {
    const mid = (low + high) >> 1
    if (previous.maxIndices[mid] < prefixLen) {
      low = mid + 1
    } else {
      high = mid
    }
  }
  for (let groupIndex = low; groupIndex < previous.groups.length; groupIndex += 1) {
    affected.add(groupIndex)
  }
  for (let index = prefixLen; index < nextLength; index += 1) {
    const message = nextList[index]
    if (!message || typeof message !== 'object') {
      continue
    }
    const kind = normalizeString(message.kind)
    if (kind !== 'assistant' && !isAssistantTurnChildMessage(message)) {
      continue
    }
    const turnId = deriveAssistantTurnId(message)
    if (!turnId) {
      continue
    }
    const groupIndex = previous.turnIdToGroupIndex.get(turnId)
    if (groupIndex !== undefined) {
      affected.add(groupIndex)
    }
  }

  let reuseCount = previous.groups.length
  let rebuildStart = prefixLen
  if (affected.size > 0) {
    const firstAffected = Math.min(...affected)
    reuseCount = firstAffected
    rebuildStart = Math.min(previous.minIndices[firstAffected], prefixLen)
  }

  const suffix = groupConversationMessagesWithMeta(nextList.slice(rebuildStart))
  const groups = previous.groups.slice(0, reuseCount).concat(suffix.groups)
  const startIndices = previous.startIndices.slice(0, reuseCount).concat(suffix.startIndices.map((index) => (index < 0 ? -1 : index + rebuildStart)))
  const minIndices = previous.minIndices.slice(0, reuseCount).concat(suffix.minIndices.map((index) => index + rebuildStart))
  const maxIndices = previous.maxIndices.slice(0, reuseCount).concat(suffix.maxIndices.map((index) => index + rebuildStart))
  const turnIdToGroupIndex = new Map<string, number>()
  for (const [turnId, groupIndex] of previous.turnIdToGroupIndex) {
    if (groupIndex < reuseCount) {
      turnIdToGroupIndex.set(turnId, groupIndex)
    }
  }
  for (const [turnId, groupIndex] of suffix.turnIdToGroupIndex) {
    turnIdToGroupIndex.set(turnId, groupIndex + reuseCount)
  }

  return {
    messages: nextList,
    groups,
    startIndices,
    minIndices,
    maxIndices,
    turnIdToGroupIndex,
    orphanCount: suffix.orphanCount,
    ordered: suffix.ordered,
  }
}

export function getConversationBranchAnchor(messages: unknown = [], messageId = ''): ConversationBranchAnchor {
  const list = (Array.isArray(messages) ? messages : []) as AIChatMessageLike[]
  const targetMessageId = normalizeString(messageId)
  if (!targetMessageId) {
    return {
      message: null,
      messageIndex: -1,
      cutIndex: -1,
      turnId: '',
    }
  }

  const messageIndex = list.findIndex((message) => normalizeString(message?.id) === targetMessageId)
  if (messageIndex < 0) {
    return {
      message: null,
      messageIndex: -1,
      cutIndex: -1,
      turnId: '',
    }
  }

  const message = list[messageIndex]
  const turnId = deriveAssistantTurnId(message)
  if (!turnId) {
    return {
      message,
      messageIndex,
      cutIndex: messageIndex,
      turnId: '',
    }
  }

  const turnStartIndex = list.findIndex((candidate) => deriveAssistantTurnId(candidate) === turnId)
  return {
    message,
    messageIndex,
    cutIndex: turnStartIndex >= 0 ? turnStartIndex : messageIndex,
    turnId,
  }
}
