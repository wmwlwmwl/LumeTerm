import { Database, Gauge } from 'lucide-react'
import { Fragment, useCallback, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from '../../i18n.ts'
import type { AIMessage } from './aiChatLogic.ts'
import AIChatStatusPopover, { AIChatStatusPopoverHeader, AIChatStatusPopoverProgress, AIChatStatusPopoverRow } from './AIChatStatusPopover.tsx'
import {
  computeAIChatSessionTiming,
  computeAIChatStatusMetrics,
  formatAIChatDuration,
  formatAIChatStatusTokens,
  formatAIChatTokenCount,
  isAIChatBareElapsedMetric,
  type AIChatContextTokenBreakdown,
} from './aiChatStatusMetrics.ts'
import { useAIWorkspaceTabContext } from './aiWorkspaceTabContext.ts'
import { buildAIChatRequestMetricItems } from './chat/aiChatRequestMetrics.ts'
import { useAIChatRequestMetrics } from './chat/useAIChatRequestMetrics.ts'

export interface AIChatStatusMetricsDataProps {
  messages: AIMessage[]
  contextTokens: number
  contextWindow: number
  upstreamInputTokens: number
  upstreamOutputTokens: number
  providerType: string
  /** 上下文 token 分项（账本估算值），只对最新一步有意义 */
  contextTokenBreakdown?: AIChatContextTokenBreakdown | null
}

export interface AIChatTurnRequestMetricsProps {
  messages: AIMessage[]
  assistantId?: string
}

const RING_RADIUS = 4.5
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS
const STATUS_BAR_MIN_SCALE = 0.75

function getContextRingColor(percent: number) {
  if (percent >= 95) {
    return 'var(--danger)'
  }
  if (percent >= 80) {
    return 'var(--warning)'
  }
  return 'var(--accent)'
}

/** 定位目标 assistant（指定 id，缺省为最新一条）及其 reasoning 子消息 */
function useTargetAssistant(messages: AIMessage[], assistantId?: string) {
  return useMemo(() => {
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
}

/**
 * 单请求指标（首字 / 耗时 / tok/s），挂在每条 assistant 消息下面。
 * 没有任何指标时返回 null，由调用方决定回退。
 */
export function AIChatTurnRequestMetrics({ messages, assistantId }: AIChatTurnRequestMetricsProps) {
  const { t } = useTranslation()
  const { active } = useAIWorkspaceTabContext()
  const { targetAssistant, targetReasoning } = useTargetAssistant(messages, assistantId)
  const { metrics } = useAIChatRequestMetrics(targetAssistant, targetReasoning, active)
  const requestMetricItems = useMemo(() => buildAIChatRequestMetricItems(metrics), [metrics])
  if (requestMetricItems.length === 0) {
    return null
  }
  return (
    <>
      {requestMetricItems.map((item, index) => (
        <Fragment key={item.key}>
          {index > 0 ? ' ' : null}
          <span style={{ color: item.color }} className="inline text-xs leading-none tabular-nums [transition:color_180ms_ease]">
            {/* 上游 #458 的单请求指标里，总耗时是个不带标签的裸「3.4s」，与「首字 3.0s」并排时容易误读 */}
            {item.kind === 'elapsed' && isAIChatBareElapsedMetric(item.label) ? `${t('耗时')} ` : null}{item.label}
          </span>
        </Fragment>
      ))}
    </>
  )
}

/**
 * 会话累计指标条，固定在面板底部：轮/步 · 平均 tok/s、总 token · 缓存命中、上下文占比。
 * 三项均可点击弹出统计详情（会话统计 / Token 用量 / 上下文已用）。
 */
export function AIChatSessionStatusBar({
  messages,
  contextTokens,
  contextWindow,
  upstreamInputTokens,
  upstreamOutputTokens,
  providerType,
  contextTokenBreakdown,
}: AIChatStatusMetricsDataProps) {
  const { t, lang } = useTranslation()
  const { targetAssistant, isLatestAssistant } = useTargetAssistant(messages)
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
  // 会话累计时长：与 status 共用同一份前缀索引，截止到最新 assistant
  const timing = useMemo(() => computeAIChatSessionTiming(messages, targetAssistant?.id), [messages, targetAssistant])
  const formatTokenCount = useCallback((value: unknown) => formatAIChatTokenCount(value, lang), [lang])
  const formatDuration = useCallback((value: unknown) => formatAIChatDuration(value, (key, params) => t(key, params)), [t])

  const hasRounds = status.rounds > 0 || status.steps > 0
  const hasTokens = status.totalTokens > 0
  const contextPercent = status.contextPercent
  const hasData = hasRounds || hasTokens || contextPercent !== null

  const roundsLabel = t('{rounds} 轮 {steps} 步', { rounds: status.rounds, steps: status.steps })
  const cacheHitLabel = status.cacheHitRate !== null ? `${t('缓存命中')} ${Math.round(status.cacheHitRate)}%` : ''
  const contextPercentLabel = contextPercent !== null ? `${Math.round(contextPercent)}%` : ''
  const ringDashOffset = contextPercent !== null ? RING_CIRCUMFERENCE * (1 - contextPercent / 100) : RING_CIRCUMFERENCE
  const ringColor = contextPercent !== null ? getContextRingColor(contextPercent) : 'var(--accent)'
  const uncachedInputTokens = Math.max(0, status.inputTokens - status.cacheReadTokens)
  const aggregateRateLabel = timing.tokensPerSecond !== null ? `${Math.round(timing.tokensPerSecond)} tok/s` : ''
  // 分项来自当前账本，只对最新一步有效；历史步骤的账本已不可还原
  const contextBreakdown = isLatestAssistant ? contextTokenBreakdown ?? null : null

  const rowRef = useRef<HTMLDivElement | null>(null)
  const contentRef = useRef<HTMLDivElement | null>(null)
  const [fit, setFit] = useState<{ scale: number; wrap: boolean; itemScales: number[] }>({ scale: 1, wrap: false, itemScales: [] })

  // 单行放不下时优先等比缩小字号，缩到下限仍放不下才换行，保证内容完整显示
  useLayoutEffect(() => {
    const row = rowRef.current
    const content = contentRef.current
    if (!hasData || !row || !content) return
    const update = () => {
      const style = getComputedStyle(row)
      const available = row.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
      const children = Array.from(content.children) as HTMLElement[]
      if (!available || children.length === 0) return
      const gap = parseFloat(getComputedStyle(content).columnGap) || 0
      // 用 scrollWidth 量自然宽度：换行态下触发器可能被 max-w-full 压缩，offsetWidth 会随布局态变化导致缩放/换行反复切换
      const naturalWidths = children.map((child) => Math.max(child.offsetWidth, child.scrollWidth))
      const natural = naturalWidths.reduce((sum, width) => sum + width, 0) + gap * (children.length - 1)
      if (natural <= 0) return
      const ratio = available / natural
      const next = ratio >= 1
        ? { scale: 1, wrap: false, itemScales: [] }
        : ratio >= STATUS_BAR_MIN_SCALE
          ? { scale: ratio, wrap: false, itemScales: [] }
          // 换行后单个指标仍可能宽于面板，按项再缩小；transform 不影响 offsetWidth，测量保持稳定
          : { scale: 1, wrap: true, itemScales: naturalWidths.map((width) => Math.min(1, available / width)) }
      setFit((prev) => (
        prev.scale === next.scale
        && prev.wrap === next.wrap
        && prev.itemScales.length === next.itemScales.length
        && prev.itemScales.every((value, index) => value === next.itemScales[index])
          ? prev
          : next
      ))
    }
    update()
    const observer = new ResizeObserver(update)
    observer.observe(row)
    observer.observe(content)
    for (const child of Array.from(content.children)) observer.observe(child)
    return () => observer.disconnect()
  }, [hasData, hasRounds, hasTokens, contextPercentLabel])

  if (!hasData) {
    return null
  }

  // ── 弹层 1：会话统计（轮/步 → 模型用时 / 工具调用用时 / TTFT / TPS） ──
  const sessionStatsContent = (
    <>
      <AIChatStatusPopoverHeader icon={<Gauge size={12} className="block shrink-0" />} title={t('会话统计')} value={roundsLabel} />
      {timing.modelMs > 0 ? <AIChatStatusPopoverRow label={t('模型用时')} value={formatDuration(timing.modelMs)} /> : null}
      {timing.toolMs > 0 ? <AIChatStatusPopoverRow label={t('工具调用用时')} value={formatDuration(timing.toolMs)} /> : null}
      {timing.avgFirstTokenMs !== null ? <AIChatStatusPopoverRow label={`${t('首 token 平均')} (TTFT)`} value={formatDuration(timing.avgFirstTokenMs)} /> : null}
      {timing.tokensPerSecond !== null ? <AIChatStatusPopoverRow label={`${t('输出速度')} (TPS)`} value={`${Math.round(timing.tokensPerSecond)} tok/s`} /> : null}
      {timing.timedStepCount === 0 ? <p className="py-[3px] text-secondary">{t('轮：用户消息数；步：AI 请求轮次')}</p> : null}
    </>
  )

  // ── 弹层 2：Token 用量（缓存命中 / 未缓存输入 / 缓存读取 / 输出） ──
  const tokenUsageContent = (
    <>
      <AIChatStatusPopoverHeader icon={<Database size={12} className="block shrink-0" />} title={t('Token 用量')} value={`${formatTokenCount(status.totalTokens)} tok`} />
      {status.cacheHitRate !== null ? <AIChatStatusPopoverRow label={t('缓存命中')} value={`${Math.round(status.cacheHitRate)}%`} /> : null}
      <AIChatStatusPopoverRow label={t('未缓存输入')} value={`${formatTokenCount(uncachedInputTokens)} tok`} />
      {status.cacheReadTokens > 0 ? <AIChatStatusPopoverRow label={t('缓存读取')} value={`${formatTokenCount(status.cacheReadTokens)} tok`} /> : null}
      <AIChatStatusPopoverRow label={t('输出')} value={`${formatTokenCount(status.outputTokens)} tok`} />
    </>
  )

  // ── 弹层 3：上下文已用（占比进度条 + 系统提示词 / 工具定义 / 对话消息 分项） ──
  const contextUsageContent = (
    <>
      <AIChatStatusPopoverHeader
        title={contextPercent !== null ? `${t('上下文已用')} ${contextPercentLabel}` : t('上下文已用')}
        value={`~${formatAIChatStatusTokens(effectiveContextTokens)} / ${formatAIChatStatusTokens(contextWindow)}`}
      />
      {contextPercent !== null ? <AIChatStatusPopoverProgress percent={contextPercent} color={ringColor} /> : null}
      {contextBreakdown ? (
        <>
          {contextBreakdown.systemRawTokens > 0 ? <AIChatStatusPopoverRow dot="var(--accent)" label={t('系统提示词')} value={`~${formatAIChatStatusTokens(contextBreakdown.systemRawTokens)}`} /> : null}
          {contextBreakdown.toolRawTokens > 0 ? <AIChatStatusPopoverRow dot="var(--success)" label={t('工具定义')} value={`~${formatAIChatStatusTokens(contextBreakdown.toolRawTokens)}`} /> : null}
          {contextBreakdown.messageRawTokens > 0 ? <AIChatStatusPopoverRow dot="var(--info)" label={t('对话消息')} value={`~${formatAIChatStatusTokens(contextBreakdown.messageRawTokens)}`} /> : null}
        </>
      ) : null}
    </>
  )

  const items: Array<{ key: string; node: ReactNode }> = []
  if (hasRounds) {
    items.push({
      key: 'rounds',
      node: (
        <AIChatStatusPopover ariaLabel={t('会话统计')} content={sessionStatsContent}>
          <span className="ai-chat-status-rounds inline-flex shrink-0 items-center gap-1 text-xs leading-none text-tertiary whitespace-nowrap">
            <Gauge size={12} className="block shrink-0" />
            <span>
              {roundsLabel}
              {aggregateRateLabel ? <span className="text-secondary"> · {aggregateRateLabel}</span> : null}
            </span>
          </span>
        </AIChatStatusPopover>
      ),
    })
  }
  if (hasTokens) {
    items.push({
      key: 'tokens',
      node: (
        <AIChatStatusPopover ariaLabel={t('Token 用量')} content={tokenUsageContent}>
          <span className="ai-chat-status-chip inline-flex shrink-0 items-center gap-1 h-5 px-1 rounded-[var(--radius-sm)] bg-overlay text-xs leading-none text-secondary whitespace-nowrap">
            <Database size={12} className="block shrink-0" />
            <span>
              {formatAIChatStatusTokens(status.totalTokens)} tok
              {cacheHitLabel ? ` · ${cacheHitLabel}` : ''}
            </span>
          </span>
        </AIChatStatusPopover>
      ),
    })
  }
  if (contextPercentLabel) {
    items.push({
      key: 'context',
      node: (
        <AIChatStatusPopover ariaLabel={t('上下文已用')} content={contextUsageContent}>
          <span className="ai-chat-status-context inline-flex shrink-0 items-center gap-1 text-xs leading-none text-tertiary whitespace-nowrap">
            <svg width="12" height="12" viewBox="0 0 12 12" className="block shrink-0 -rotate-90" aria-hidden="true">
              <circle cx="6" cy="6" r={RING_RADIUS} fill="none" stroke="var(--border)" strokeWidth="1.5" />
              <circle cx="6" cy="6" r={RING_RADIUS} fill="none" stroke={ringColor} strokeWidth="1.5" strokeLinecap="round" strokeDasharray={contextPercent !== null && contextPercent > 0 ? RING_CIRCUMFERENCE : 0} strokeDashoffset={ringDashOffset} />
            </svg>
            <span>{contextPercentLabel}</span>
          </span>
        </AIChatStatusPopover>
      ),
    })
  }

  // 容器放在组件内部：无数据时整条（含上边框）都不渲染，避免留一条空条
  return (
    <div ref={rowRef} className="flex shrink-0 items-center overflow-hidden border-t border-line px-3 py-1">
      <div
        ref={contentRef}
        className={`inline-flex items-center gap-x-3 ${fit.wrap ? 'w-full flex-wrap gap-y-0.5' : 'whitespace-nowrap'}`}
        style={fit.scale < 1 ? { transform: `scale(${fit.scale})`, transformOrigin: 'left center' } : undefined}>
        {items.map((item, index) => {
          const itemScale = fit.wrap ? fit.itemScales[index] ?? 1 : 1
          return (
            <div
              key={item.key}
              className="shrink-0"
              style={itemScale < 1 ? { transform: `scale(${itemScale})`, transformOrigin: 'left center' } : undefined}>
              {item.node}
            </div>
          )
        })}
      </div>
    </div>
  )
}
