/** 后端终端通道额度不足（服务器 MaxSessions 接近上限）。 */
export const isTerminalChannelLimitError = (err: unknown) => String(err).includes('TERMINAL_CHANNEL_LIMIT');

/** 终端结束后推迟这么久再回收它的引擎偏好（见 resolveRetiredTerminalAction），与取消连接的宽限窗口一致。 */
export const TERMINAL_RETIRE_DELAY_MS = 30000;

/** 恢复的工作区快照（JSON.parse 后的宽松形状） */
export interface RestoredSnapshotSession {
  id?: unknown;
  serverId?: unknown;
  serverName?: unknown;
  host?: unknown;
  activeTerminalId?: unknown;
  activeTerminalLabel?: unknown;
  terminals?: Array<{ id?: unknown; label?: unknown }>;
  workspaceTabs?: Array<{ terminalIds?: unknown }>;
  aiTabWorkspaces?: Record<string, unknown>;
}

export function normalizeAIWorkspaceReconnectTerminals(
  terminals: unknown,
  preferredRootTerminalId: unknown,
  fallbackTerminalId: string,
  fallbackLabel: string,
  aiTabWorkspaces: Record<string, unknown> | null | undefined = null,
): Array<{ id: string; label: string }> {
  const seenIds = new Set<string>()
  const normalizedTerminals = (Array.isArray(terminals) ? terminals : []).flatMap((terminal, index) => {
    const item = terminal && typeof terminal === 'object' ? terminal as Record<string, unknown> : {}
    const id = typeof item.id === 'string' ? item.id.trim() : ''
    if (!id || seenIds.has(id)) {
      return []
    }
    seenIds.add(id)
    return [{
      id,
      label: typeof item.label === 'string' && item.label.trim()
        ? item.label.trim()
        : `${fallbackLabel}${index + 1}`,
    }]
  })
  Object.keys(aiTabWorkspaces || {}).forEach((terminalId) => {
    const id = terminalId.trim()
    if (!id || seenIds.has(id)) {
      return
    }
    seenIds.add(id)
    normalizedTerminals.push({
      id,
      label: `${fallbackLabel}${normalizedTerminals.length + 1}`,
    })
  })
  const normalizedPreferredRootTerminalId = typeof preferredRootTerminalId === 'string'
    ? preferredRootTerminalId.trim()
    : ''
  const rootTerminal = normalizedTerminals.find((terminal) => terminal.id === normalizedPreferredRootTerminalId)
    || normalizedTerminals[0]
    || {
      id: fallbackTerminalId,
      label: fallbackLabel,
    }
  return [
    rootTerminal,
    ...normalizedTerminals.filter((terminal) => terminal.id !== rootTerminal.id),
  ]
}

export function remapAIWorkspaceTabSnapshotGroups(
  workspaces: Record<string, unknown> | null | undefined,
  idMap: Record<string, string>,
): Record<string, unknown> {
  return Object.fromEntries(
    Object.entries(workspaces || {}).flatMap(([terminalId, group]) => {
      const mappedTerminalId = idMap[terminalId]
      return mappedTerminalId ? [[mappedTerminalId, group]] : []
    }),
  )
}
