import { t as translate } from '../../../i18n.ts'
import { isAIChatBareElapsedMetric, isAIChatLabeledDurationMetric } from '../aiChatStatusMetrics.ts'

export type AIChatRequestMetricKind = 'firstToken' | 'elapsed' | 'rate'

export interface AIChatRequestMetricItem {
  key: string
  label: string
  color: string
  kind: AIChatRequestMetricKind
}

function getFirstTokenMetricColor(seconds: unknown) {
  if (typeof seconds !== 'number' || !Number.isFinite(seconds)) {
    return 'var(--text-secondary)'
  }
  if (seconds <= 20) {
    return 'var(--success)'
  }
  if (seconds <= 60) {
    return 'var(--warning)'
  }
  return 'var(--danger)'
}

function getElapsedMetricColor(seconds: unknown) {
  if (typeof seconds !== 'number' || !Number.isFinite(seconds)) {
    return 'var(--text-secondary)'
  }
  if (seconds <= 40) {
    return 'var(--success)'
  }
  if (seconds <= 90) {
    return 'var(--warning)'
  }
  return 'var(--danger)'
}

function getTokensPerSecondMetricColor(tokensPerSecond: unknown) {
  if (typeof tokensPerSecond !== 'number' || !Number.isFinite(tokensPerSecond)) {
    return 'var(--text-secondary)'
  }
  if (tokensPerSecond >= 40) {
    return 'var(--success)'
  }
  if (tokensPerSecond >= 20) {
    return 'var(--accent)'
  }
  if (tokensPerSecond >= 5) {
    return 'var(--warning)'
  }
  return 'var(--danger)'
}

function parseDurationSeconds(metric: string) {
  const match = metric.match(/(\d+(?:\.\d+)?)s$/)
  return match ? Number(match[1]) : undefined
}

function parseTokensPerSecond(metric: string) {
  const match = metric.match(/(\d+(?:\.\d+)?)\s*tok\/s$/i)
  return match ? Number(match[1]) : undefined
}

function buildAIChatRequestMetricItem(metric: string, index: number): AIChatRequestMetricItem | null {
  if (typeof metric !== 'string' || !metric.trim()) {
    return null
  }
  const normalized = metric.trim()
  // 已完成消息的指标会按生成时的语言持久化：切换语言后，「首字」前缀可能不是当前语言，
  // 这类带标签的时长仍按首字指标处理，只有裸时长才当作总耗时。
  if (normalized.startsWith(`${translate('首字')} `) || (!isAIChatBareElapsedMetric(normalized) && !/tok\/s$/i.test(normalized) && isAIChatLabeledDurationMetric(normalized))) {
    return {
      key: `metric-${index}-${metric}`,
      label: metric,
      color: getFirstTokenMetricColor(parseDurationSeconds(metric)),
      kind: 'firstToken',
    }
  }
  if (/tok\/s$/i.test(normalized)) {
    return {
      key: `metric-${index}-${metric}`,
      label: metric,
      color: getTokensPerSecondMetricColor(parseTokensPerSecond(metric)),
      kind: 'rate',
    }
  }
  return {
    key: `metric-${index}-${metric}`,
    label: metric,
    color: getElapsedMetricColor(parseDurationSeconds(metric)),
    kind: 'elapsed',
  }
}

export function buildAIChatRequestMetricItems(metrics: unknown): AIChatRequestMetricItem[] {
  if (!Array.isArray(metrics)) {
    return []
  }
  return metrics
    .filter((item): item is string => typeof item === 'string' && !!item.trim())
    .map((metric, index) => buildAIChatRequestMetricItem(metric, index))
    .filter((item): item is AIChatRequestMetricItem => item !== null)
}
