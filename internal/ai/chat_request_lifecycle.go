package ai

import (
	"context"
	"fmt"
	"strings"
)

func (a *Service) setAIChatRequestCancel(requestID string, cancel context.CancelFunc) {
	if a == nil || requestID == "" || cancel == nil {
		return
	}
	a.aiChatReqMu.Lock()
	if existing := a.aiChatReqCancel[requestID]; existing != nil {
		existing()
	}
	a.aiChatReqCancel[requestID] = cancel
	a.aiChatReqMu.Unlock()
}

func (a *Service) popAIChatRequestCancel(requestID string) context.CancelFunc {
	if a == nil || requestID == "" {
		return nil
	}
	a.aiChatReqMu.Lock()
	cancel := a.aiChatReqCancel[requestID]
	delete(a.aiChatReqCancel, requestID)
	a.aiChatReqMu.Unlock()
	return cancel
}

func (a *Service) setAIChatPendingToolBatch(requestID string, batch *aiPendingToolBatch) {
	if a == nil || requestID == "" || batch == nil {
		return
	}
	a.aiPendingToolMu.Lock()
	a.aiPendingToolBatches[requestID] = batch
	a.aiPendingToolMu.Unlock()
}

func (a *Service) popAIChatPendingToolBatch(requestID string) *aiPendingToolBatch {
	if a == nil || requestID == "" {
		return nil
	}
	a.aiPendingToolMu.Lock()
	batch := a.aiPendingToolBatches[requestID]
	delete(a.aiPendingToolBatches, requestID)
	a.aiPendingToolMu.Unlock()
	return batch
}

func (a *Service) setAIChatPendingFollowupBatch(requestID string, batch *aiPendingToolBatch) {
	if a == nil || requestID == "" || batch == nil {
		return
	}
	a.aiPendingFollowupMu.Lock()
	a.aiPendingFollowupBatches[requestID] = batch
	a.aiPendingFollowupMu.Unlock()
}

func (a *Service) popAIChatPendingFollowupBatch(requestID string) *aiPendingToolBatch {
	if a == nil || requestID == "" {
		return nil
	}
	a.aiPendingFollowupMu.Lock()
	batch := a.aiPendingFollowupBatches[requestID]
	delete(a.aiPendingFollowupBatches, requestID)
	a.aiPendingFollowupMu.Unlock()
	return batch
}

func (a *Service) finishAIChatRequest(requestID string) {
	if a == nil || requestID == "" {
		return
	}
	a.popAIChatPendingToolBatch(requestID)
	a.popAIChatPendingFollowupBatch(requestID)
	collaborationState := a.popAIChatCollaborationState(requestID)
	if collaborationState != nil && collaborationState.Cancel != nil {
		collaborationState.Cancel()
	}
	a.popAIChatRequestCancel(requestID)
	a.setAIChatSkipNextAutomaticRequest(requestID, false)
}

func (a *Service) setAIChatSkipNextAutomaticRequest(requestID string, enabled bool) {
	trimmedRequestID := strings.TrimSpace(requestID)
	if a == nil || trimmedRequestID == "" {
		return
	}
	a.aiSkipNextAutoReqMu.Lock()
	if enabled {
		a.aiSkipNextAutomaticReqMap[trimmedRequestID] = true
	} else {
		delete(a.aiSkipNextAutomaticReqMap, trimmedRequestID)
	}
	a.aiSkipNextAutoReqMu.Unlock()
}

func (a *Service) consumeAIChatSkipNextAutomaticRequest(requestID string) bool {
	trimmedRequestID := strings.TrimSpace(requestID)
	if a == nil || trimmedRequestID == "" {
		return false
	}
	a.aiSkipNextAutoReqMu.Lock()
	enabled := a.aiSkipNextAutomaticReqMap[trimmedRequestID]
	delete(a.aiSkipNextAutomaticReqMap, trimmedRequestID)
	a.aiSkipNextAutoReqMu.Unlock()
	return enabled
}

func (a *Service) SetAIChatSkipNextAutomaticRequest(requestID string, enabled bool) {
	a.setAIChatSkipNextAutomaticRequest(requestID, enabled)
}

func (a *Service) StartAIChat(requestID string, messagesJSON string) error {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return fmt.Errorf("缺少请求 ID")
	}
	payload, err := decodeAIChatRequestPayload(messagesJSON)
	if err != nil {
		return err
	}
	if len(payload.Messages) == 0 {
		return fmt.Errorf("消息内容为空")
	}
	payload.ToolScope = normalizeAIToolScope(payload.ToolScope)
	payload.ToolScopeSlot = normalizeAIThemeToolSlot(payload.ToolScopeSlot)
	if payload.SystemPromptOverride == "" && payload.ToolScope == aiThemeToolScope {
		payload.SystemPromptOverride = buildAIThemeToolSystemPrompt(payload)
	}

	profile, err := a.getAIProviderProfileForConversation(payload.ConversationID)
	if err != nil {
		return err
	}
	switch profile.Provider {
	case "Compatible", "Responses", "Messages":
	default:
		return fmt.Errorf("当前阶段暂不支持该供应商协议: %s", profile.Provider)
	}
	if strings.TrimSpace(profile.BaseURL) == "" {
		return fmt.Errorf("当前供应商缺少基础 URL")
	}
	if strings.TrimSpace(profile.Model) == "" {
		return fmt.Errorf("当前供应商缺少模型")
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.setAIChatRequestCancel(requestID, cancel)
	a.setAIChatSkipNextAutomaticRequest(requestID, payload.SkipNextAutomaticRequest)
	go a.runCompatibleAIChat(ctx, requestID, payload, profile)
	return nil
}

func (a *Service) CancelAIChat(requestID string) {
	trimmedRequestID := strings.TrimSpace(requestID)
	cancel := a.popAIChatRequestCancel(trimmedRequestID)
	if cancel != nil {
		cancel()
	}
	if execution := a.popAIChatToolExecution(trimmedRequestID); execution != nil {
		execution.markTerminated()
		if execution.Cancel != nil {
			execution.Cancel()
		}
	}
	collaborationState := a.popAIChatCollaborationState(trimmedRequestID)
	if collaborationState != nil {
		collaborationState.markFinished()
		if collaborationState.Cancel != nil {
			collaborationState.Cancel()
		}
	}
	// 待批准/待追问批次一并清理；它们存在与否不再决定是否回事件。
	a.popAIChatPendingToolBatch(trimmedRequestID)
	a.popAIChatPendingFollowupBatch(trimmedRequestID)
	// 无条件回终态事件：前端以 activeRequestId 匹配面板，只要面板还挂着这个 requestId
	// 就一定能复位回 idle。原先仅在「存在待批准/待追问/协同态」时才发 cancelled，
	// 留下两个死锁口子：
	//  1) 纯流式取消（无 pending 批次）只能指望请求循环自己补发 cancelled；
	//  2) 后端已自行收尾（finishAIChatRequest，如恢复流程切全量摘要）却漏发终态事件时，
	//     面板会永久停在「生成中」，停止按钮再点也不会有任何反应。
	a.emitAIChatRuntimePhase(trimmedRequestID, "ready")
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "cancelled",
		"requestId": trimmedRequestID,
	})
}

func (a *Service) ApproveAIChatTools(requestID string) error {
	trimmedRequestID := strings.TrimSpace(requestID)
	pendingBatch := a.popAIChatPendingToolBatch(trimmedRequestID)
	if pendingBatch == nil {
		return fmt.Errorf("没有待批准的工具调用")
	}
	pendingBatch.SuppressNextCommandActionSound = true
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "tool_approval_resolved",
		"requestId": trimmedRequestID,
		"approved":  true,
	})
	a.startAIChatToolExecution(trimmedRequestID, pendingBatch)
	return nil
}

func (a *Service) RejectAIChatTools(requestID string) error {
	trimmedRequestID := strings.TrimSpace(requestID)
	pendingBatch := a.popAIChatPendingToolBatch(trimmedRequestID)
	if pendingBatch == nil {
		return fmt.Errorf("没有待批准的工具调用")
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "tool_approval_resolved",
		"requestId": trimmedRequestID,
		"approved":  false,
	})
	if pendingBatch.NextToolIndex < len(pendingBatch.ParsedTools) {
		tool := pendingBatch.ParsedTools[pendingBatch.NextToolIndex]
		message := buildToolPreviewMessage(pendingBatch.AssistantMessageID, tool, pendingBatch.NextToolIndex)
		message["status"] = "已拒绝"
		if tool.Name == "execute_command" {
			message["output"] = "已拒绝执行工具调用"
		} else {
			message["result"] = "已拒绝执行工具调用"
		}
		a.emitAIChatEvent(map[string]interface{}{
			"kind":      "upsert_message",
			"requestId": trimmedRequestID,
			"message":   message,
		})
		execution := &aiToolExecutionState{
			RequestID:          trimmedRequestID,
			AssistantMessageID: pendingBatch.AssistantMessageID,
			ToolIndex:          pendingBatch.NextToolIndex,
			ToolMessageID:      buildToolMessageID(pendingBatch.AssistantMessageID, pendingBatch.NextToolIndex),
			Tool:               tool,
			Batch:              pendingBatch,
		}
		a.emitAIChatToolResultMessage(trimmedRequestID, execution, "已拒绝执行工具调用")
		a.emitAIChatToolExecutionPersistRequested(trimmedRequestID)
		pendingBatch.NextToolIndex++
	}
	a.advanceAIChatToolBatch(trimmedRequestID, pendingBatch)
	return nil
}

func (a *Service) RejectAIChatToolsForQueuedSubmission(requestID string) error {
	trimmedRequestID := strings.TrimSpace(requestID)
	pendingBatch := a.popAIChatPendingToolBatch(trimmedRequestID)
	if pendingBatch == nil {
		return fmt.Errorf("没有待批准的工具调用")
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "tool_approval_resolved",
		"requestId": trimmedRequestID,
		"approved":  false,
	})
	if pendingBatch.NextToolIndex < len(pendingBatch.ParsedTools) {
		tool := pendingBatch.ParsedTools[pendingBatch.NextToolIndex]
		message := buildToolPreviewMessage(pendingBatch.AssistantMessageID, tool, pendingBatch.NextToolIndex)
		message["status"] = "已拒绝"
		if tool.Name == "execute_command" {
			message["output"] = "已拒绝执行工具调用"
		} else {
			message["result"] = "已拒绝执行工具调用"
		}
		a.emitAIChatEvent(map[string]interface{}{
			"kind":      "upsert_message",
			"requestId": trimmedRequestID,
			"message":   message,
		})
		execution := &aiToolExecutionState{
			RequestID:          trimmedRequestID,
			AssistantMessageID: pendingBatch.AssistantMessageID,
			ToolIndex:          pendingBatch.NextToolIndex,
			ToolMessageID:      buildToolMessageID(pendingBatch.AssistantMessageID, pendingBatch.NextToolIndex),
			Tool:               tool,
			Batch:              pendingBatch,
		}
		a.emitAIChatToolResultMessage(trimmedRequestID, execution, "已拒绝执行工具调用")
		a.emitAIChatToolExecutionPersistRequested(trimmedRequestID)
	}
	a.emitAIChatRuntimePhase(trimmedRequestID, "ready")
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "tool_rejected",
		"requestId": trimmedRequestID,
		"text":      "",
	})
	a.finishAIChatRequest(trimmedRequestID)
	return nil
}
