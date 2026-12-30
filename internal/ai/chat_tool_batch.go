package ai

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func (a *Service) skipCompatibleAIChatAfterResolvedTools(requestID string) {
	if a == nil || strings.TrimSpace(requestID) == "" {
		return
	}
	a.emitAIChatRuntimePhase(requestID, "ready")
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "automatic_request_skipped",
		"requestId": strings.TrimSpace(requestID),
	})
	a.finishAIChatRequest(strings.TrimSpace(requestID))
}

func (a *Service) finishAIChatAfterTerminatedTool(requestID string) {
	trimmedRequestID := strings.TrimSpace(requestID)
	if a == nil || trimmedRequestID == "" {
		return
	}
	a.emitAIChatRuntimePhase(trimmedRequestID, "ready")
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "tool_execution_terminated",
		"requestId": trimmedRequestID,
		"text":      "已暂停任务，等待手动恢复",
	})
	a.finishAIChatRequest(trimmedRequestID)
}

func (a *Service) continueCompatibleAIChatAfterResolvedTools(ctx context.Context, requestID string, batch *aiPendingToolBatch) {
	if a == nil || batch == nil {
		return
	}
	if a.consumeAIChatSkipNextAutomaticRequest(requestID) {
		a.skipCompatibleAIChatAfterResolvedTools(requestID)
		return
	}
	requestMessages := append([]AIChatRequestMessage{}, batch.RequestMessages...)
	if batch.DuplicateToolCount > 0 {
		requestMessages = append(requestMessages, a.emitAIDuplicateToolProtocolConflictMessage(requestID, batch.DuplicateToolCount))
	}
	if len(batch.SkippedStandaloneToolNames) > 0 {
		requestMessages = append(requestMessages, a.emitAIStandaloneToolSkippedMessage(requestID, batch.SkippedStandaloneToolNames))
	}
	nextAssistantMessageID := fmt.Sprintf("%s-cont-%d", requestID, time.Now().UnixNano())
	a.emitAIChatRuntimePhase(requestID, "api_request")
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "assistant_continue",
		"requestId": requestID,
		"messageId": nextAssistantMessageID,
	})
	continuationProfile := a.resolveAIChatContinuationProfile(batch)
	a.runCompatibleAIChatLoop(ctx, requestID, batch.Payload, continuationProfile, requestMessages, batch.AutoApprovalSettings, nextAssistantMessageID, batch.AssistantRetryCount, batch.CollaborationRetryCount)
}

func (a *Service) resumeAIChatAfterToolBatch(requestID string, batch *aiPendingToolBatch) {
	if a == nil || batch == nil {
		return
	}
	a.emitAIChatRuntimePhase(requestID, "between_tool_and_next_api")
	ctx, cancel := context.WithCancel(context.Background())
	a.setAIChatRequestCancel(requestID, cancel)
	go a.continueCompatibleAIChatAfterResolvedTools(ctx, requestID, batch)
}

// forceRejectAIChatToolBatchForCollaboration rejects every remaining tool in the batch
// regardless of approval settings, then hands control to the forced collaboration layer.
func (a *Service) forceRejectAIChatToolBatchForCollaboration(requestID string, batch *aiPendingToolBatch) {
	if a == nil || batch == nil {
		return
	}
	forcedRejectText := "⚠️助理察觉到异常,拒绝本次回复并强制介入"
	for batch.NextToolIndex < len(batch.ParsedTools) {
		tool := batch.ParsedTools[batch.NextToolIndex]
		message := buildToolPreviewMessage(batch.AssistantMessageID, tool, batch.NextToolIndex)
		message["status"] = "已拒绝"
		if tool.Name == "execute_command" {
			message["output"] = forcedRejectText
		} else {
			message["result"] = forcedRejectText
		}
		a.emitAIChatEvent(map[string]interface{}{
			"kind":      "upsert_message",
			"requestId": requestID,
			"message":   message,
		})
		execution := &aiToolExecutionState{
			RequestID:          requestID,
			AssistantMessageID: batch.AssistantMessageID,
			ToolIndex:          batch.NextToolIndex,
			ToolMessageID:      buildToolMessageID(batch.AssistantMessageID, batch.NextToolIndex),
			Tool:               tool,
			Batch:              batch,
		}
		a.emitAIChatToolResultMessage(requestID, execution, forcedRejectText)
		batch.NextToolIndex++
	}
	a.emitAIChatToolExecutionPersistRequested(requestID)
	a.startAIForcedCollaboration(requestID, batch)
}

// validateAIBuiltinToolParams 拒绝内置 AI 尚未支持的参数。内置命令始终在对话绑定
// 的终端里执行,terminal_id 只属于外部 MCP 的严格定向通道;模型显式传入时必须在
// 审批和执行前明确报错,不能悄悄落到原标签执行。
func validateAIBuiltinToolParams(tool aiParsedToolUse) error {
	if strings.TrimSpace(tool.Name) != "execute_command" {
		return nil
	}
	if _, ok := tool.Params["terminal_id"]; ok {
		return fmt.Errorf("内置 AI 不支持 execute_command 的 terminal_id 参数: 命令会使用对话绑定的终端,如需换终端请在界面上改派")
	}
	return nil
}

func (a *Service) advanceAIChatToolBatch(requestID string, batch *aiPendingToolBatch) {
	if a == nil || batch == nil {
		return
	}
	if batch.ForceCollaboration {
		a.emitAIChatRuntimePhase(requestID, "tool_session")
		a.forceRejectAIChatToolBatchForCollaboration(requestID, batch)
		return
	}
	if batch.NextToolIndex >= len(batch.ParsedTools) {
		a.resumeAIChatAfterToolBatch(requestID, batch)
		return
	}

	a.emitAIChatRuntimePhase(requestID, "tool_session")
	tool := batch.ParsedTools[batch.NextToolIndex]
	if err := validateAIBuiltinToolParams(tool); err != nil {
		a.failAIChatToolPreview(requestID, batch, tool, err.Error())
		return
	}
	if tool.Name == "ask_followup_question" {
		a.startAIChatFollowup(requestID, batch)
		return
	}
	if tool.Name == "attempt_completion" {
		a.startAIChatToolExecution(requestID, batch)
		return
	}
	// 每次决策前都拉取最新的审批配置, 确保对话进行中修改的自动批准设置立即生效。
	if a != nil && a.configManager != nil {
		batch.AutoApprovalSettings = a.getAIAutoApprovalSettingsForConversation(batch.Payload.ConversationID)
	}
	decision := getAIParsedToolUseDecision(batch.AutoApprovalSettings, tool)

	if decision == aiApprovalDecisionAutoDeny {
		message := buildToolPreviewMessage(batch.AssistantMessageID, tool, batch.NextToolIndex)
		if tool.Name == "execute_command" {
			message["status"] = "已拒绝"
			message["output"] = "已拒绝执行工具调用"
		} else {
			message["status"] = "已拒绝"
			message["result"] = "已拒绝执行工具调用"
		}
		a.emitAIChatEvent(map[string]interface{}{
			"kind":      "upsert_message",
			"requestId": requestID,
			"message":   message,
		})
		execution := &aiToolExecutionState{
			RequestID:          requestID,
			AssistantMessageID: batch.AssistantMessageID,
			ToolIndex:          batch.NextToolIndex,
			ToolMessageID:      buildToolMessageID(batch.AssistantMessageID, batch.NextToolIndex),
			Tool:               tool,
			Batch:              batch,
		}
		a.emitAIChatToolResultMessage(requestID, execution, "已拒绝执行工具调用")
		a.emitAIChatToolExecutionPersistRequested(requestID)
		batch.NextToolIndex++
		a.advanceAIChatToolBatch(requestID, batch)
		return
	}

	if decision == aiApprovalDecisionAskUser {
		if isChangeReviewTool(tool) {
			message, review, err := a.buildToolChangeReview(tool, batch.Payload, batch.AssistantMessageID, batch.NextToolIndex)
			if err != nil {
				a.failAIChatToolPreview(requestID, batch, tool, err.Error())
				return
			}
			review["requestId"] = requestID
			reviewID := buildToolMessageID(batch.AssistantMessageID, batch.NextToolIndex)
			restoreArtifact, restoreErr := a.persistAIChatToolRestoreArtifact(tool, batch.Payload, reviewID, requestID)
			if restoreErr != nil {
				a.failAIChatToolPreview(requestID, batch, tool, restoreErr.Error())
				return
			}
			attachAIRestoreArtifactRef(message, restoreArtifact.ArtifactPath)
			attachAICopyContent(message, restoreArtifact.CopyContent)
			attachAIConversationDiffMeta(message, restoreArtifact.ConversationDiffPrimaryPath, restoreArtifact.ConversationDiffFileCount, restoreArtifact.ConversationDiffToolName, restoreArtifact.ConversationDiffHasPreview)
			review["restoreArtifactPath"] = restoreArtifact.ArtifactPath
			a.setAIChatPendingToolBatch(requestID, batch)
			a.emitAIChatEvent(map[string]interface{}{
				"kind":         "tool_approval_required",
				"requestId":    requestID,
				"approvalMode": "change_review",
				"messages":     []map[string]interface{}{message},
				"sound":        "progress",
			})
			a.emitAIChatEvent(map[string]interface{}{
				"kind":      "change_review_required",
				"requestId": requestID,
				"review":    review,
			})
			return
		}
		a.setAIChatPendingToolBatch(requestID, batch)
		a.emitAIChatEvent(map[string]interface{}{
			"kind":         "tool_approval_required",
			"requestId":    requestID,
			"approvalMode": "inline",
			"messages":     []map[string]interface{}{buildToolPreviewMessage(batch.AssistantMessageID, tool, batch.NextToolIndex)},
			"sound":        "progress",
		})
		return
	}

	if decision == aiApprovalDecisionAutoApprove && strings.TrimSpace(tool.Name) == "execute_command" {
		batch.SuppressNextCommandActionSound = true
	}
	a.startAIChatToolExecution(requestID, batch)
}

func (a *Service) startAIChatFollowup(requestID string, batch *aiPendingToolBatch) {
	if a == nil || batch == nil || batch.NextToolIndex >= len(batch.ParsedTools) {
		return
	}
	tool := batch.ParsedTools[batch.NextToolIndex]
	message, err := buildAIFollowupMessage(batch.AssistantMessageID, requestID, tool, batch.NextToolIndex)
	if err != nil {
		a.failAIChatToolPreview(requestID, batch, tool, err.Error())
		return
	}
	a.setAIChatPendingFollowupBatch(requestID, batch)
	a.emitAIChatRuntimePhase(requestID, "ready")
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "followup_required",
		"requestId": requestID,
		"message":   message,
		"sound":     "notification",
	})
	if a.shouldUseAIChatCollaboration(batch) {
		a.queueAIChatCollaboration(requestID, batch)
	}
}

func (a *Service) startAIChatToolExecution(requestID string, batch *aiPendingToolBatch) {
	if a == nil || batch == nil || batch.NextToolIndex >= len(batch.ParsedTools) {
		return
	}
	tool := batch.ParsedTools[batch.NextToolIndex]
	suppressNextCommandActionSound := batch.SuppressNextCommandActionSound && strings.TrimSpace(tool.Name) == "execute_command"
	batch.SuppressNextCommandActionSound = false
	restoreArtifact := aiToolRestoreArtifactResult{}
	if isAIRestoreSupportedTool(tool) {
		var err error
		restoreArtifact, err = a.persistAIChatToolRestoreArtifact(tool, batch.Payload, buildToolMessageID(batch.AssistantMessageID, batch.NextToolIndex), requestID)
		if err != nil {
			a.failAIChatToolPreview(requestID, batch, tool, err.Error())
			return
		}
	}
	executionID := fmt.Sprintf("%s-tool-exec-%d-%d", requestID, batch.NextToolIndex, time.Now().UnixNano())
	executionCtx, cancel := context.WithCancel(context.Background())
	execution := &aiToolExecutionState{
		ExecutionID:                     executionID,
		RequestID:                       requestID,
		AssistantMessageID:              batch.AssistantMessageID,
		ToolIndex:                       batch.NextToolIndex,
		ToolMessageID:                   buildToolMessageID(batch.AssistantMessageID, batch.NextToolIndex),
		RestoreArtifactPath:             restoreArtifact.ArtifactPath,
		CopyContent:                     restoreArtifact.CopyContent,
		ConversationDiffPrimaryPath:     restoreArtifact.ConversationDiffPrimaryPath,
		ConversationDiffFileCount:       restoreArtifact.ConversationDiffFileCount,
		ConversationDiffToolName:        restoreArtifact.ConversationDiffToolName,
		ConversationDiffHasPreview:      restoreArtifact.ConversationDiffHasPreview,
		Tool:                            tool,
		Batch:                           batch,
		TargetSessionID:                 strings.TrimSpace(batch.Payload.SessionID),
		AllowContinue:                   false,
		AllowTerminate:                  true,
		AllowTerminalAssignment:         false,
		SuppressNextActionRequiredSound: suppressNextCommandActionSound,
		DecisionCh:                      make(chan aiToolExecutionAction, 1),
		ReassignCh:                      make(chan string, 1),
		ExecutionCtx:                    executionCtx,
		Cancel:                          cancel,
	}
	a.setAIChatToolExecution(requestID, execution)
	message := buildToolPreviewMessage(batch.AssistantMessageID, tool, batch.NextToolIndex)
	message["status"] = "执行中"
	if tool.Name == "execute_command" {
		message = buildAIChatCommandToolMessage(
			execution,
			tool.Params["purpose"],
			tool.Params["command"],
			"",
			"执行中",
			buildAIChatCommandMessageExtra(execution.TargetSessionID, resolveAIChatCommandDisplayCwd(tool.Params["cwd"]), isAIChatMutatingCommandTool(tool)),
		)
	} else {
		attachAIRestoreArtifactRef(message, execution.RestoreArtifactPath)
		attachAICopyContent(message, execution.CopyContent)
		attachAIConversationDiffMeta(message, execution.ConversationDiffPrimaryPath, execution.ConversationDiffFileCount, execution.ConversationDiffToolName, execution.ConversationDiffHasPreview)
	}
	a.emitAIChatToolExecutionStarted(requestID, execution, message)

	if tool.Name == aiThemeToolName {
		go a.runAIChatThemeToolExecution(execution)
		return
	}
	if tool.Name == "attempt_completion" {
		go a.runAIChatAttemptCompletionExecution(execution)
		return
	}
	if tool.Name == "execute_command" {
		go a.runAIChatCommandToolExecution(execution)
		return
	}
	if tool.Name == "live_search" {
		go a.runAIChatLiveSearchToolExecution(execution)
		return
	}
	if isAIMCPClientToolName(tool.Name) {
		go a.runAIChatMCPClientToolExecution(execution)
		return
	}
	go a.runAIChatGenericToolExecution(execution)
}
