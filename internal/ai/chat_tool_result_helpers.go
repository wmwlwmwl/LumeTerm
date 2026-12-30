package ai

import (
	"fmt"
	"strings"
	"time"
)

const aiDefaultToolResultTokenThreshold = 350000

type aiToolResultThresholdResult struct {
	Content              string
	TokenCount           int
	TokenEstimateDisplay string
	Oversized            bool
}

func buildAIChatToolResultContent(toolName string, resultText string) string {
	return fmt.Sprintf("[%s] Result:\n%s", toolName, resultText)
}

func buildAIMCPToolResultContent(serverName string, toolName string, resultText string) string {
	return fmt.Sprintf("[%s:%s] Result:\n%s", serverName, toolName, resultText)
}

func resolveAIExecutionProfile(execution *aiToolExecutionState) AIProviderProfile {
	if execution == nil || execution.Batch == nil {
		return AIProviderProfile{}
	}
	return execution.Batch.Profile
}

func buildAIResultTokenEstimateDisplay(tokenCount int) string {
	if tokenCount <= 0 {
		return ""
	}
	return fmt.Sprintf("%.6fM", float64(tokenCount)/1000000)
}

func estimateAIResultTokens(rawResultContent string, profile AIProviderProfile) (int, string, bool) {
	if strings.TrimSpace(rawResultContent) == "" {
		return 0, "", false
	}
	tokenCount := estimateAIResultTextTokens(rawResultContent, profile)
	if tokenCount <= 0 {
		return 0, "", false
	}
	return tokenCount, buildAIResultTokenEstimateDisplay(tokenCount), true
}

func buildAIOversizedToolResultMessage(tokenCount int, threshold int) string {
	return fmt.Sprintf(
		"[ERROR] [Token Limit] Tool result returned too much data, so the raw output was omitted. Estimated size is about %s tokens, exceeding the threshold of %s. Do not assume omitted content; if you need details, call the tool again with a narrower scope, output limits, or a summary request.",
		buildAIResultTokenEstimateDisplay(tokenCount),
		buildAIResultTokenEstimateDisplay(threshold),
	)
}

func buildAIResultContentWithThreshold(rawResultContent string, profile AIProviderProfile, threshold int) aiToolResultThresholdResult {
	trimmedContent := strings.TrimSpace(rawResultContent)
	if trimmedContent == "" {
		return aiToolResultThresholdResult{}
	}
	tokenCount, tokenDisplay, ok := estimateAIResultTokens(trimmedContent, profile)
	if !ok {
		return aiToolResultThresholdResult{Content: trimmedContent}
	}
	normalizedThreshold := threshold
	if normalizedThreshold <= 0 {
		normalizedThreshold = aiDefaultToolResultTokenThreshold
	}
	if tokenCount > normalizedThreshold {
		return aiToolResultThresholdResult{
			Content:              buildAIOversizedToolResultMessage(tokenCount, normalizedThreshold),
			TokenCount:           tokenCount,
			TokenEstimateDisplay: tokenDisplay,
			Oversized:            true,
		}
	}
	return aiToolResultThresholdResult{
		Content:              trimmedContent,
		TokenCount:           tokenCount,
		TokenEstimateDisplay: tokenDisplay,
	}
}

func buildAIResultTokenEstimateMeta(rawResultContent string, profile AIProviderProfile) map[string]interface{} {
	tokenCount, tokenDisplay, ok := estimateAIResultTokens(rawResultContent, profile)
	if !ok || tokenCount <= 0 {
		return nil
	}
	return map[string]interface{}{
		"resultTokenEstimate":        tokenCount,
		"resultTokenEstimateDisplay": tokenDisplay,
	}
}

func attachAIResultTokenEstimateMeta(message map[string]interface{}, rawResultContent string, profile AIProviderProfile) map[string]interface{} {
	meta := buildAIResultTokenEstimateMeta(rawResultContent, profile)
	if message == nil || len(meta) == 0 {
		return message
	}
	existingExtra, _ := message["extra"].(map[string]interface{})
	if existingExtra == nil {
		existingExtra = map[string]interface{}{}
	}
	for key, value := range meta {
		existingExtra[key] = value
	}
	message["extra"] = existingExtra
	return message
}

func attachAIReadFileTokenEstimateMeta(message map[string]interface{}, result any, profile AIProviderProfile) map[string]interface{} {
	estimates := buildAIReadFileTokenEstimateMeta(result, profile)
	if message == nil || len(estimates) == 0 {
		return message
	}
	existingExtra, _ := message["extra"].(map[string]interface{})
	if existingExtra == nil {
		existingExtra = map[string]interface{}{}
	}
	existingExtra["readFileTokenEstimates"] = estimates
	message["extra"] = existingExtra
	return message
}

func buildAIChatToolResultMessage(toolName string, resultText string) AIChatRequestMessage {
	return AIChatRequestMessage{
		Role:    "user",
		Content: buildAIChatToolResultContent(toolName, resultText),
	}
}

func shouldSuppressAIChatToolResultUserMessage(toolName string) bool {
	switch strings.TrimSpace(toolName) {
	case "ask_followup_question", "attempt_completion":
		return true
	default:
		return false
	}
}

func (a *Service) emitAIChatToolResultMessage(requestID string, execution *aiToolExecutionState, resultText string) {
	if a == nil || execution == nil || execution.Batch == nil {
		return
	}
	if shouldSuppressAIChatToolResultUserMessage(execution.Tool.Name) {
		return
	}
	thresholdedResult := buildAIResultContentWithThreshold(resultText, resolveAIExecutionProfile(execution), a.GetAIGlobalSettings().ToolResultTokenThreshold)
	resultContent := thresholdedResult.Content
	if strings.TrimSpace(resultContent) == "" {
		resultContent = strings.TrimSpace(resultText)
	}
	execution.Batch.RequestMessages = append(execution.Batch.RequestMessages, buildAIChatToolResultMessage(execution.Tool.Name, resultContent))
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "api_message_append",
		"requestId": requestID,
		"message": map[string]interface{}{
			"messageId":    fmt.Sprintf("api-tool-result-%d", time.Now().UnixNano()),
			"role":         "user",
			"content":      buildAIChatToolResultContent(execution.Tool.Name, resultContent),
			"uiMessageIds": []string{execution.ToolMessageID},
			"ts":           time.Now().UnixMilli(),
		},
	})
}

func (a *Service) emitAIChatToolExecutionStarted(requestID string, execution *aiToolExecutionState, message map[string]interface{}) {
	if a == nil || execution == nil {
		return
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":           "tool_execution_started",
		"requestId":      requestID,
		"executionId":    execution.ExecutionID,
		"allowContinue":  execution.AllowContinue,
		"allowTerminate": execution.AllowTerminate,
		"message":        message,
	})
}

func (a *Service) emitAIChatToolExecutionActionRequired(requestID string, execution *aiToolExecutionState, message map[string]interface{}) {
	if a == nil || execution == nil {
		return
	}
	payload := map[string]interface{}{
		"kind":           "tool_execution_action_required",
		"requestId":      requestID,
		"executionId":    execution.ExecutionID,
		"allowContinue":  execution.AllowContinue,
		"allowTerminate": execution.AllowTerminate,
		"message":        message,
		"sound":          "progress",
	}
	if execution.consumeSuppressNextActionRequiredSound() {
		payload["sound"] = ""
	}
	a.emitAIChatEvent(payload)
}

func (a *Service) emitAIChatToolExecutionPersistRequested(requestID string) {
	if a == nil || strings.TrimSpace(requestID) == "" {
		return
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "tool_execution_persist_requested",
		"requestId": strings.TrimSpace(requestID),
	})
}
