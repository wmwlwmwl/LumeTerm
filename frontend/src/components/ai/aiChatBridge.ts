// 桥接模块（自 .js 收编后类型化）：AI 对话会话操作转发（wails 桥）
import * as AIBindings from '../../../bindings/lumeterm/internal/wailsapp/aibindings'

export async function startAIChat(requestId: string, payload: unknown): Promise<string> {
  await AIBindings.StartAIChat(requestId, JSON.stringify(payload))
  return requestId
}

export async function cancelAIChat(requestId: string): Promise<void> {
  await AIBindings.CancelAIChat(requestId)
}

export async function approveAIChatTools(requestId: string): Promise<void> {
  await AIBindings.ApproveAIChatTools(requestId)
}

export async function rejectAIChatTools(requestId: string): Promise<void> {
  await AIBindings.RejectAIChatTools(requestId)
}

export async function rejectAIChatToolsForQueuedSubmission(requestId: string): Promise<void> {
  await AIBindings.RejectAIChatToolsForQueuedSubmission(requestId)
}

export async function resolveAIChatFollowup(requestId: string, answer: unknown, images: unknown[] = []): Promise<void> {
  const normalizedAnswer = typeof answer === 'string' ? answer : JSON.stringify(answer || {})
  const normalizedImages = Array.isArray(images)
    ? images.filter((item) => typeof item === 'string' && item.trim())
    : []
  await AIBindings.ResolveAIChatFollowup(requestId, normalizedAnswer, JSON.stringify(normalizedImages))
}

export async function startAIChatCollaboration(requestId: string): Promise<void> {
  await AIBindings.StartAIChatCollaboration(requestId)
}

export async function disableAIChatCollaboration(requestId: string): Promise<void> {
  await AIBindings.DisableAIChatCollaboration(requestId)
}

export async function setAIChatSkipNextAutomaticRequest(requestId: string, enabled: unknown): Promise<void> {
  await AIBindings.SetAIChatSkipNextAutomaticRequest(requestId, Boolean(enabled))
}

export async function continueAIChatTool(requestId: string): Promise<void> {
  await AIBindings.ContinueAIChatTool(requestId)
}

export async function terminateAIChatTool(requestId: string): Promise<void> {
  await AIBindings.TerminateAIChatTool(requestId)
}

export async function previewAIChatToolRestore(reviewId: string, sessionId: string): Promise<unknown> {
  return AIBindings.PreviewAIChatToolRestore(reviewId, sessionId)
}

export async function previewAIChatToolDiff(reviewId: string, sessionId: string): Promise<unknown> {
  return AIBindings.PreviewAIChatToolDiff(reviewId, sessionId)
}

export async function restoreAIChatTool(reviewId: string, sessionId: string): Promise<void> {
  await AIBindings.RestoreAIChatTool(reviewId, sessionId)
}

export async function reapplyAIChatTool(reviewId: string, sessionId: string): Promise<void> {
  await AIBindings.ReapplyAIChatTool(reviewId, sessionId)
}

export async function listAIChatCommandTerminalCandidates(requestId: string) {
  return AIBindings.ListAIChatCommandTerminalCandidates(requestId)
}

export async function assignAIChatToolTerminal(requestId: string, targetSessionId: string): Promise<void> {
  await AIBindings.AssignAIChatToolTerminal(requestId, targetSessionId)
}
