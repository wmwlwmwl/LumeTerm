import { useCallback, useRef } from 'react'
import type { PanelState } from './aiChatLogic.ts'
import { applyAIContentDeltaToPanel, applyAIReasoningDeltaToPanel } from './aiChatStreamPanel.ts'

type SetPanelState = (panelKey: string, updater: ((current: PanelState) => PanelState) | Partial<PanelState>) => PanelState

export function useAIChatDeltaBuffer(setPanelState: SetPanelState) {
  // 流式文本兜底合并：后端已按 16ms 窗口合并事件，这里再把同一帧内到达的片段合成
  // 一次状态更新，避免高速输出下每个片段都重建一次 messages 数组。
  // 非 delta 事件到达前必须先冲刷，保证顺序与不丢字。
  const pendingDeltaRef = useRef<Map<string, { requestId: string; kind: string; text: string }>>(new Map())
  const pendingDeltaFrameRef = useRef<number | null>(null)
  const flushPendingDeltas = useCallback(() => {
    if (pendingDeltaFrameRef.current !== null) {
      window.cancelAnimationFrame(pendingDeltaFrameRef.current)
      pendingDeltaFrameRef.current = null
    }
    const pending = pendingDeltaRef.current
    if (pending.size === 0) {
      return
    }
    pendingDeltaRef.current = new Map()
    pending.forEach((segment, panelKey) => {
      setPanelState(panelKey, (current) => (
        segment.kind === 'reasoning_delta'
          ? applyAIReasoningDeltaToPanel(current, segment.requestId, segment.text)
          : applyAIContentDeltaToPanel(current, segment.requestId, segment.text)
      ))
    })
  }, [setPanelState])
  const bufferAIDelta = useCallback((panelKey: string, requestId: string, kind: string, text: string) => {
    if (!text) {
      return
    }
    const pending = pendingDeltaRef.current
    const existing = pending.get(panelKey)
    if (existing && existing.kind !== kind) {
      // 正文与思考文本交替：先冲刷前一种，保住到达顺序
      flushPendingDeltas()
    }
    const after = pendingDeltaRef.current
    const current = after.get(panelKey)
    if (current && current.kind === kind && current.requestId === requestId) {
      current.text += text
    } else {
      after.set(panelKey, { requestId, kind, text })
    }
    if (pendingDeltaFrameRef.current !== null) {
      return
    }
    pendingDeltaFrameRef.current = window.requestAnimationFrame(() => {
      pendingDeltaFrameRef.current = null
      flushPendingDeltas()
    })
  }, [flushPendingDeltas])

  return { flushPendingDeltas, bufferAIDelta }
}
