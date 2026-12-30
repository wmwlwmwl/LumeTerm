import { useEffect, useRef, useState } from 'react'
import { useTranslation } from '../../../i18n.ts'
import { useAIWorkspaceTabContext } from '../aiWorkspaceTabContext.ts'
import AIChatMarkdown from './AIChatMarkdown.tsx'
import { isRawAIToolProtocolText } from './aiToolProtocolText.ts'

const STREAM_RENDER_INTERVAL_MS = 100

// 流式节流：原始增量每 token 到达，Markdown 最多每 100ms 重解析一次；
// 非活动工作区标签页不解析，切回时再补上最新文本。
function useStreamingText(text: string, isStreaming: boolean, active: boolean) {
  const [rendered, setRendered] = useState(text)
  const lastRenderAtRef = useRef(0)
  useEffect(() => {
    if (!isStreaming || !active) {
      lastRenderAtRef.current = 0
      if (!isStreaming && active) {
        setRendered(text)
      }
      return undefined
    }
    const delay = Math.max(0, STREAM_RENDER_INTERVAL_MS - (performance.now() - lastRenderAtRef.current))
    const timer = window.setTimeout(() => {
      lastRenderAtRef.current = performance.now()
      setRendered(text)
    }, delay)
    return () => window.clearTimeout(timer)
  }, [text, isStreaming, active])
  return rendered
}

function StreamingCursor() {
  return (
    <span
      aria-hidden="true"
      className="relative ml-1 inline-flex h-[1.5em] w-2 items-center justify-center align-text-bottom"
    >
      <span
        className="absolute inset-[10%_34%] animate-[ai-chat-stream-cursor-beam_0.9s_ease-in-out_infinite] rounded-full bg-[rgba(var(--accent-rgb),0.92)] shadow-[0_0_10px_rgba(var(--accent-rgb),0.28)]"
      />
    </span>
  )
}

interface AIChatAssistantBodyPaneProps {
  text?: string
  isStreaming?: boolean
}

const bodyCardClass = 'min-w-0 rounded-[var(--radius-md)] border border-line bg-overlay px-3 py-2.5 text-base leading-[1.7] text-primary'

export default function AIChatAssistantBodyPane({ text, isStreaming = false }: AIChatAssistantBodyPaneProps) {
  const { t } = useTranslation()
  const { active } = useAIWorkspaceTabContext()
  const content = typeof text === 'string' ? text.trim() : ''
  const displayContent = isStreaming && content.endsWith('▍') ? content.slice(0, -1) : content
  const throttledContent = useStreamingText(displayContent, isStreaming, active)
  const renderText = isStreaming ? throttledContent : displayContent

  if (!renderText) {
    return isStreaming ? (
      <div className={`${bodyCardClass} min-h-[1.6em]`}>
        <StreamingCursor />
      </div>
    ) : null
  }

  if (isRawAIToolProtocolText(renderText)) {
    return (
      <div className={bodyCardClass}>
        <div className="mb-1.5 text-xs font-semibold text-tertiary">{t('原始输出')}</div>
        <pre className="m-0 max-h-[420px] overflow-auto whitespace-pre rounded-[var(--radius-sm)] border border-line-subtle bg-canvas p-3 font-mono text-sm leading-[1.65] text-secondary">{renderText}</pre>
      </div>
    )
  }

  return (
    <div className={bodyCardClass}>
      <AIChatMarkdown
        text={renderText}
        enableQuoteContextMenu={!isStreaming}
        className={isStreaming ? 'ai-chat-streaming' : undefined}
      />
    </div>
  )
}
