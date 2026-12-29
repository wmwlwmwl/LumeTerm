import { Database, Gauge } from 'lucide-react'
import { Fragment, useMemo, type ReactNode } from 'react'
import { useTranslation } from '../../i18n.ts'
import Tiptop from '../Tiptop.tsx'
import { formatAIContextTokens } from './AIPanelHeader.tsx'
import type { AIMessage } from './aiChatLogic.ts'
import { computeAIChatStatusMetrics, formatAIChatStatusTokens } from './aiChatStatusMetrics.ts'
import { useAIWorkspaceTabContext } from './aiWorkspaceTabContext.ts'
import { buildAIChatRequestMetricItems } from './chat/aiChatRequestMetrics.ts'
import { useAIChatRequestMetrics } from './chat/useAIChatRequestMetrics.ts'

interface AIChatStatusMetricsProps {
  messages: AIMessage[]
  contextTokens: number
  contextWindow: number
  upstreamInputTokens: number
  upstreamOutputTokens: number
  providerType: string
  assistantId?: string
}

const RING_RADIUS = 4.5
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS

function getContextRingColor(percent: number) {
  if (percent >= 95) {
    return 'var(--danger)'
  }
  if (percent >= 80) {
    return 'var(--warning)'
  }
  return 'var(--accent)'
}

export default function AIChatStatusMetrics({
  messages,
  contextTokens,
  contextWindow,
  upstreamInputTokens,
  upstreamOutputTokens,
  providerType,
  assistantId,
}: AIChatStatusMetricsProps) {
  const { t } = useTranslation()
  const { active } = useAIWorkspaceTabContext()
  const { targetAssistant, targetReasoning, isLatestAssistant } = useMemo(() => {
    const list = Array.isArray(messages) ? messages : []
    const normalizedAssistantId = typeof assistantId === 'string' ? assistantId.trim() : ''
    let targetIndex = normalizedAssistantId
      ? list.findIndex((message) => message?.kind === 'assistant' && message.id === normalizedAssistantId)
      : -1
    if (targetIndex < 0) {
      for (let index = list.length - 1; index >= 0; index -= 1) {
        if (list[index]?.kind === 'assistant') {
          targetIndex = index
          break
        }
      }
    }
    if (targetIndex < 0) {
      return { targetAssistant: undefined, targetReasoning: [], isLatestAssistant: false }
    }
    const target = list[targetIndex]
    let latestAssistantIndex = -1
    for (let index = list.length - 1; index >= 0; index -= 1) {
      if (list[index]?.kind === 'assistant') {
        latestAssistantIndex = index
        break
      }
    }
    const reasoningId = `${target.id}-reasoning`
    const reasoning = list.filter((message) => message?.kind === 'reasoning' && (message.id === reasoningId || message.turnId === target.id))
    return { targetAssistant: target, targetReasoning: reasoning, isLatestAssistant: targetIndex === latestAssistantIndex }
  }, [assistantId, messages])
  const { metrics: latestMetrics } = useAIChatRequestMetrics(targetAssistant, targetReasoning, active)
  const requestMetricItems = useMemo(() => buildAIChatRequestMetricItems(latestMetrics), [latestMetrics])
  const targetPromptTokens = Number(targetAssistant?.extra?.promptTokens)
  const effectiveContextTokens = Number.isFinite(targetPromptTokens) && targetPromptTokens > 0
    ? targetPromptTokens
    : (isLatestAssistant ? contextTokens : 0)
  const status = useMemo(() => computeAIChatStatusMetrics({
    messages,
    contextTokens: effectiveContextTokens,
    contextWindow,
    upstreamInputTokens: isLatestAssistant ? upstreamInputTokens : 0,
    upstreamOutputTokens: isLatestAssistant ? upstreamOutputTokens : 0,
    providerType,
    upToAssistantId: targetAssistant?.id,
  }), [effectiveContextTokens, contextWindow, isLatestAssistant, messages, providerType, targetAssistant, upstreamInputTokens, upstreamOutputTokens])

  const hasRounds = status.rounds > 0 || status.steps > 0
  const hasTokens = status.totalTokens > 0
  const contextPercent = status.contextPercent
  if (!hasRounds && !hasTokens && contextPercent === null) {
    return null
  }

  const roundsLabel = t('{rounds} 轮 {steps} 步', { rounds: status.rounds, steps: status.steps })
  const cacheHitLabel = status.cacheHitRate !== null ? `${t('缓存命中')} ${Math.round(status.cacheHitRate)}%` : ''
  const contextPercentLabel = contextPercent !== null ? `${Math.round(contextPercent)}%` : ''
  const ringDashOffset = contextPercent !== null ? RING_CIRCUMFERENCE * (1 - contextPercent / 100) : RING_CIRCUMFERENCE
  const ringColor = contextPercent !== null ? getContextRingColor(contextPercent) : 'var(--accent)'

  const items: Array<{ key: string; node: ReactNode }> = []
  if (hasRounds) {
    items.push({
      key: 'rounds',
      node: (
        <Tiptop text={t('轮：用户消息数；步：AI 请求轮次')} placement="top" className="align-middle">
          <span className="ai-chat-status-rounds inline-flex items-center gap-1 min-w-0 text-xs leading-none text-tertiary whitespace-nowrap">
            <Gauge size={12} className="block shrink-0" />
            <span>{roundsLabel}</span>
          </span>
        </Tiptop>
      ),
    })
  }
  for (const item of requestMetricItems) {
    items.push({
      key: item.key,
      node: (
        <span style={{ color: item.color }} className="inline-block align-middle text-xs leading-none whitespace-nowrap tabular-nums [transition:color_180ms_ease]">{item.label}</span>
      ),
    })
  }
  if (hasTokens) {
    items.push({
      key: 'tokens',
      node: (
        <Tiptop text={`${t('上游实际用量,输入/输出 Token')} ↑ ${formatAIContextTokens(status.inputTokens)} ↓ ${formatAIContextTokens(status.outputTokens)}`} placement="top" className="align-middle">
          <span className="ai-chat-status-chip inline-flex items-center gap-1 h-5 px-1 rounded-[var(--radius-sm)] bg-overlay text-xs leading-none text-secondary whitespace-nowrap">
            <Database size={12} className="block shrink-0" />
            <span>{formatAIChatStatusTokens(status.totalTokens)} tok</span>
          </span>
        </Tiptop>
      ),
    })
  }
  if (cacheHitLabel) {
    items.push({
      key: 'cache',
      node: (
        <span className="ai-chat-status-cache inline-block align-middle text-xs leading-none text-secondary whitespace-nowrap">{cacheHitLabel}</span>
      ),
    })
  }
  if (contextPercentLabel) {
    items.push({
      key: 'context',
      node: (
        <Tiptop text={t('上下文 {used} / {window}', { used: formatAIContextTokens(effectiveContextTokens), window: formatAIContextTokens(contextWindow) })} placement="top" className="align-middle">
          <span className="ai-chat-status-context inline-flex items-center gap-1 text-xs leading-none text-tertiary whitespace-nowrap">
            <svg width="12" height="12" viewBox="0 0 12 12" className="block shrink-0 -rotate-90" aria-hidden="true">
              <circle cx="6" cy="6" r={RING_RADIUS} fill="none" stroke="var(--border)" strokeWidth="1.5" />
              <circle cx="6" cy="6" r={RING_RADIUS} fill="none" stroke={ringColor} strokeWidth="1.5" strokeLinecap="round" strokeDasharray={contextPercent !== null && contextPercent > 0 ? RING_CIRCUMFERENCE : 0} strokeDashoffset={ringDashOffset} />
            </svg>
            <span>{contextPercentLabel}</span>
          </span>
        </Tiptop>
      ),
    })
  }

  return (
    <>
      {items.map((item, index) => (
        <Fragment key={item.key}>
          {index > 0 ? ' ' : null}
          {item.node}
        </Fragment>
      ))}
    </>
  )
}
