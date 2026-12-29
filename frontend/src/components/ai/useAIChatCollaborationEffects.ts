import { useEffect } from 'react'
import type * as React from 'react'
import type { AIConversationSnapshot, PanelState } from './aiChatLogic.ts'
import { normalizeAIMessageStatus } from './aiChatLogic.ts'
import { startAIChatCollaboration } from './aiChatBridge.ts'

type SetPanelState = (panelKey: string, updater: ((current: PanelState) => PanelState) | Partial<PanelState>) => PanelState

interface UseAIChatCollaborationEffectsOptions {
  activeConversation: AIConversationSnapshot | null
  panelInstanceKey: string
  panelState: PanelState
  setPanelState: SetPanelState
  shouldLockAssistantCollaboration: boolean
  terminalPanelsRef: React.RefObject<Record<string, PanelState>>
  resumeAIChatFromConversation: (conversationSnapshot: AIConversationSnapshot, targetPanelKey?: string, options?: Record<string, unknown>) => Promise<boolean>
}

export function useAIChatCollaborationEffects({
  activeConversation,
  panelInstanceKey,
  panelState,
  setPanelState,
  shouldLockAssistantCollaboration,
  terminalPanelsRef,
  resumeAIChatFromConversation,
}: UseAIChatCollaborationEffectsOptions) {
  // 「停止并恢复」：取消后，等请求真正收尾再自动恢复任务。
  // 不在具体终态事件里触发——取消可能以 cancelled / tool_execution_terminated /
  // automatic_request_skipped 中的任意一种收尾，逐分支处理会漏；这里统一以
  // 「面板回到空闲」为信号，并避开与在途请求竞争（必须先无 activeRequestId）。
  useEffect(() => {
    const pendingResumeRequestId = typeof panelState.resumeAfterCancelRequestId === 'string'
      ? panelState.resumeAfterCancelRequestId.trim()
      : ''
    if (!pendingResumeRequestId || panelState.activeRequestId || panelState.requestPhase !== 'idle') {
      return
    }
    const conversationSnapshot = terminalPanelsRef.current[panelInstanceKey]?.conversation || null
    if (!conversationSnapshot) {
      return
    }
    // 先清标志再恢复：避免恢复失败时该 effect 反复触发。
    setPanelState(panelInstanceKey, (current) => (
      current.resumeAfterCancelRequestId === pendingResumeRequestId
        ? { ...current, resumeAfterCancelRequestId: '' }
        : current
    ))
    void resumeAIChatFromConversation(conversationSnapshot, panelInstanceKey)
  }, [panelInstanceKey, panelState.activeRequestId, panelState.requestPhase, panelState.resumeAfterCancelRequestId, resumeAIChatFromConversation, setPanelState])

  useEffect(() => {
    const pendingRequestId = typeof panelState.collaborationPendingRequestId === 'string' ? panelState.collaborationPendingRequestId.trim() : ''
    const pendingMode = typeof panelState.collaborationPendingMode === 'string' ? panelState.collaborationPendingMode.trim() : ''
    if (!pendingRequestId || pendingRequestId !== panelState.activeRequestId || !activeConversation) {
      return undefined
    }
    if (!shouldLockAssistantCollaboration && pendingMode !== 'forced') {
      setPanelState(panelInstanceKey, (current) => {
        if (current.collaborationPendingRequestId !== pendingRequestId) {
          return current
        }
        return {
          ...current,
          collaborationLocked: false,
          collaborationActive: false,
          collaborationMode: '',
          collaborationStreamBuffer: '',
          collaborationAwaitingManualFollowup: false,
          collaborationFollowupRequestId: '',
          collaborationPendingMode: '',
          collaborationPendingRequestId: '',
          collaborationInterruptedRequestId: pendingRequestId,
          collaborationStatusStartedAtMs: 0,
          collaborationStatusFirstTokenAtMs: 0,
          collaborationStatusText: '',
          collaborationStatusReasoningText: '',
        }
      })
      return undefined
    }
    const hasRenderedPendingCard = pendingMode === 'followup'
      ? panelState.messages.some((message) => message?.kind === 'followup' && typeof message?.requestId === 'string' && message.requestId.trim() === pendingRequestId)
      : (pendingMode === 'completion'
        ? panelState.messages.some((message) => message?.kind === 'completion' && message?.turnId === panelState.activeAssistantMessageId && normalizeAIMessageStatus(message?.status) === '等待处理')
        : false)
    if (!hasRenderedPendingCard) {
      return undefined
    }
    let disposed = false
    const frameId = window.requestAnimationFrame(() => {
      if (disposed) {
        return
      }
      setPanelState(panelInstanceKey, (current) => {
        if (current.activeRequestId !== pendingRequestId || current.collaborationPendingRequestId !== pendingRequestId) {
          return current
        }
        return {
          ...current,
          collaborationPendingMode: '',
          collaborationPendingRequestId: '',
        }
      })
      void startAIChatCollaboration(pendingRequestId).catch(() => {
        if (disposed) {
          return
        }
        setPanelState(panelInstanceKey, (current) => {
          if (current.activeRequestId !== pendingRequestId) {
            return current
          }
          return {
            ...current,
            collaborationLocked: false,
            collaborationActive: false,
            collaborationMode: '',
            collaborationStreamBuffer: '',
            collaborationAwaitingManualFollowup: false,
            collaborationFollowupRequestId: '',
            collaborationPendingMode: '',
            collaborationPendingRequestId: '',
            collaborationStatusStartedAtMs: 0,
            collaborationStatusFirstTokenAtMs: 0,
            collaborationStatusText: '',
            collaborationStatusReasoningText: '',
          }
        })
      })
    })
    return () => {
      disposed = true
      window.cancelAnimationFrame(frameId)
    }
  }, [activeConversation, panelInstanceKey, panelState.activeAssistantMessageId, panelState.activeRequestId, panelState.collaborationPendingMode, panelState.collaborationPendingRequestId, panelState.messages, setPanelState, shouldLockAssistantCollaboration])
  useEffect(() => {
    if (
      !shouldLockAssistantCollaboration
      || !activeConversation
      || panelState.requestPhase !== 'streaming'
      || !panelState.activeRequestId
      || panelState.collaborationLocked
      || panelState.collaborationInterruptedRequestId === panelState.activeRequestId
    ) {
      return
    }
    setPanelState(panelInstanceKey, (current) => {
      if (
        !current.conversation
        || current.requestPhase !== 'streaming'
        || !current.activeRequestId
        || current.collaborationLocked
        || current.collaborationInterruptedRequestId === current.activeRequestId
      ) {
        return current
      }
      return {
        ...current,
        collaborationLocked: true,
      }
    })
  }, [activeConversation, panelInstanceKey, panelState.activeRequestId, panelState.collaborationInterruptedRequestId, panelState.collaborationLocked, panelState.requestPhase, setPanelState, shouldLockAssistantCollaboration])
}
