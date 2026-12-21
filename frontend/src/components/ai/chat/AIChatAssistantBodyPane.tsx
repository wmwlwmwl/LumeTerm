import { useEffect, useRef, useState } from 'react'
import AIChatMarkdown from './AIChatMarkdown.tsx'

const STREAM_RENDER_INTERVAL_MS = 100

// 流式节流：原始增量每 token 到达，Markdown 最多每 100ms 重解析一次
function useStreamingText(text: string, isStreaming: boolean) {
  const [rendered, setRendered] = useState(text)
  const lastRenderAtRef = useRef(0)
  useEffect(() => {
    if (!isStreaming) {
      lastRenderAtRef.current = 0
      setRendered(text)
      return undefined
    }
    const delay = Math.max(0, STREAM_RENDER_INTERVAL_MS - (performance.now() - lastRenderAtRef.current))
    const timer = window.setTimeout(() => {
      lastRenderAtRef.current = performance.now()
      setRendered(text)
    }, delay)
    return () => window.clearTimeout(timer)
  }, [text, isStreaming])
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

export default function AIChatAssistantBodyPane({ text, isStreaming = false }: AIChatAssistantBodyPaneProps) {
  const content = typeof text === 'string' ? text.trim() : ''
  const displayContent = isStreaming && content.endsWith('▍') ? content.slice(0, -1) : content
  const throttledContent = useStreamingText(displayContent, isStreaming)
  const renderText = isStreaming ? throttledContent : displayContent

  if (!renderText) {
    return isStreaming ? (
      <div className="min-h-[1.6em] min-w-0">
        <StreamingCursor />
      </div>
    ) : null
  }

  return (
    <div className="min-w-0 text-base leading-[1.7] text-primary">
      <AIChatMarkdown
        text={renderText}
        enableQuoteContextMenu={!isStreaming}
        className={isStreaming ? 'ai-chat-streaming' : undefined}
      />
    </div>
  )
}
