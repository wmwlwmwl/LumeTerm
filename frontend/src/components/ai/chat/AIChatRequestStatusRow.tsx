import { useMemo } from 'react'
import { cn } from '../../../utils/cn.ts'
import { buildAIChatRequestMetricItems } from './aiChatRequestMetrics.ts'
import { useAIChatRequestMetrics } from './useAIChatRequestMetrics.ts'

interface AIChatRequestStatusRowProps {
  assistant?: {
    id?: string;
    text?: string;
    streaming?: boolean;
    metrics?: unknown[];
    extra?: Record<string, unknown>;
  };
  reasoning?: Array<{ id: string; text?: string; duration?: string }>;
}

export default function AIChatRequestStatusRow({ assistant, reasoning = [] }: AIChatRequestStatusRowProps) {
  const { metrics, isLive } = useAIChatRequestMetrics(assistant, reasoning)
  const metricItems = useMemo(() => buildAIChatRequestMetricItems(metrics), [metrics])

  if (metricItems.length === 0) {
    return null
  }

  return (
    <span
      className={cn(
        'inline-flex items-center gap-2 whitespace-nowrap rounded-[var(--radius-sm)] border px-2 py-0.5 align-middle text-xs font-bold [transition:var(--transition)]',
        isLive
          ? 'border-accent-border bg-accent-dim shadow-[0_0_14px_rgba(var(--accent-rgb),0.12)]'
          : 'border-line-subtle bg-overlay shadow-none',
      )}>
      {metricItems.map((item) => (
        <span key={item.key} style={{ color: item.color }} className="[transition:color_180ms_ease]">{item.label}</span>
      ))}
    </span>
  )
}
