import { useEffect, useMemo, useRef, useState } from 'react'
import { t as translate } from '../../../i18n.ts'

export interface AIChatRequestMetricsAssistant {
  id?: string
  text?: string
  streaming?: boolean
  metrics?: unknown[]
  extra?: Record<string, unknown>
}

export interface AIChatRequestMetricsReasoning {
  id?: string
  text?: string
  duration?: string
}

function stripStreamingCursor(text: string) {
  const content = typeof text === 'string' ? text.trim() : ''
  return content.endsWith('▍') ? content.slice(0, -1) : content
}

function estimateLiveTokenCount(text: string) {
  const normalized = stripStreamingCursor(text).replace(/\s+/g, ' ').trim()
  if (!normalized) {
    return 0
  }
  return Math.max(1, Math.round(normalized.length / 4))
}

function formatDurationLabel(milliseconds: number) {
  if (!Number.isFinite(milliseconds) || milliseconds <= 0) {
    return ''
  }
  return `${(milliseconds / 1000).toFixed(1)}s`
}

export function useAIChatRequestMetrics(assistant?: AIChatRequestMetricsAssistant, reasoning: AIChatRequestMetricsReasoning[] = [], active = true) {
  const assistantId = typeof assistant?.id === 'string' ? assistant.id : ''
  const [nowMs, setNowMs] = useState(Date.now())
  const samplesRef = useRef<Array<{ ts: number; tokens: number }>>([])
  const explicitMetrics = useMemo(
    () => (Array.isArray(assistant?.metrics) ? assistant.metrics.filter((item): item is string => typeof item === 'string' && !!item.trim()) : []),
    [assistant?.metrics],
  )
  const isLive = Boolean(assistant?.extra?.requestStatusLive) || Boolean(assistant?.streaming)
  const startedAtMs = Number(assistant?.extra?.statusStartedAtMs)
  const firstTokenAtMs = Number(assistant?.extra?.firstTokenAtMs)
  const combinedOutputText = useMemo(() => {
    const reasoningText = Array.isArray(reasoning)
      ? reasoning
          .map((item) => (typeof item?.text === 'string' ? item.text : ''))
          .filter(Boolean)
          .join('\n')
      : ''
    const assistantText = typeof assistant?.text === 'string' ? assistant.text : ''
    return `${reasoningText}${reasoningText && assistantText ? '\n' : ''}${assistantText}`
  }, [assistant?.text, reasoning])

  useEffect(() => {
    samplesRef.current = []
  }, [assistantId])

  useEffect(() => {
    if (!isLive || !active) {
      return undefined
    }
    setNowMs(Date.now())
    const timer = window.setInterval(() => {
      setNowMs(Date.now())
    }, 100)
    return () => {
      window.clearInterval(timer)
      samplesRef.current = []
    }
  }, [active, isLive])

  useEffect(() => {
    if (!isLive || !active || !Number.isFinite(startedAtMs) || startedAtMs <= 0) {
      return
    }
    const nextSample = {
      ts: Date.now(),
      tokens: estimateLiveTokenCount(combinedOutputText),
    }
    samplesRef.current = [...samplesRef.current.filter((sample) => nextSample.ts - sample.ts <= 4000), nextSample]
  }, [active, combinedOutputText, isLive, nowMs, startedAtMs])

  const liveMetrics = useMemo(() => {
    if (!isLive || !Number.isFinite(startedAtMs) || startedAtMs <= 0) {
      return []
    }
    const parts: string[] = []
    const normalizedFirstTokenAtMs = Number.isFinite(firstTokenAtMs) && firstTokenAtMs > startedAtMs ? firstTokenAtMs : 0
    if (normalizedFirstTokenAtMs > 0) {
      parts.push(`${translate('首字')} ${formatDurationLabel(normalizedFirstTokenAtMs - startedAtMs)}`)
    }
    const elapsedLabel = formatDurationLabel(Math.max(0, nowMs - startedAtMs))
    if (elapsedLabel) {
      parts.push(elapsedLabel)
    }
    if (normalizedFirstTokenAtMs > 0 && samplesRef.current.length >= 2) {
      const latestSample = samplesRef.current[samplesRef.current.length - 1]
      const windowStart = latestSample.ts - 3000
      let baseSample = samplesRef.current[0]
      for (const sample of samplesRef.current) {
        if (sample.ts <= windowStart) {
          baseSample = sample
          continue
        }
        break
      }
      const deltaTokens = Math.max(0, latestSample.tokens - baseSample.tokens)
      const deltaMs = Math.max(1, latestSample.ts - baseSample.ts)
      const tokensPerSecond = deltaTokens / (deltaMs / 1000)
      if (Number.isFinite(tokensPerSecond) && tokensPerSecond > 0) {
        parts.push(`${tokensPerSecond.toFixed(1)} tok/s`)
      }
    }
    return parts
  }, [firstTokenAtMs, isLive, nowMs, startedAtMs])

  const metrics = isLive ? liveMetrics : (explicitMetrics.length > 0 ? explicitMetrics : liveMetrics)
  return { metrics, isLive }
}
