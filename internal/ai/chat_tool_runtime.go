package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"lumeterm/internal/aitypes"
	"lumeterm/internal/mcpserver"
)

type (
	ToolExecutionAction            = aitypes.ToolExecutionAction
	AIChatCommandTerminalCandidate = aitypes.AIChatCommandTerminalCandidate
)

const (
	ToolExecutionActionNone      = aitypes.ToolExecutionActionNone
	ToolExecutionActionContinue  = aitypes.ToolExecutionActionContinue
	ToolExecutionActionTerminate = aitypes.ToolExecutionActionTerminate

	aiToolExecutionActionNone      = ToolExecutionActionNone
	aiToolExecutionActionContinue  = ToolExecutionActionContinue
	aiToolExecutionActionTerminate = ToolExecutionActionTerminate
)

type aiToolExecutionAction = ToolExecutionAction

type ToolExecutionState struct {
	ExecutionID                     string
	RequestID                       string
	AssistantMessageID              string
	ToolIndex                       int
	ToolMessageID                   string
	RestoreArtifactPath             string
	CopyContent                     string
	ConversationDiffPrimaryPath     string
	ConversationDiffFileCount       int
	ConversationDiffToolName        string
	ConversationDiffHasPreview      bool
	Tool                            aiParsedToolUse
	Batch                           *aiPendingToolBatch
	TargetSessionID                 string
	AllowContinue                   bool
	AllowTerminate                  bool
	AllowTerminalAssignment         bool
	SuppressNextActionRequiredSound bool
	DecisionCh                      chan aiToolExecutionAction
	ReassignCh                      chan string
	ExecutionCtx                    context.Context
	Cancel                          context.CancelFunc
	mu                              sync.Mutex
	terminated                      bool
	snapshotOutputValue             string
}

type aiToolExecutionState = ToolExecutionState

func (e *aiToolExecutionState) setSnapshotOutput(value string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.snapshotOutputValue = value
	e.mu.Unlock()
}

func (e *aiToolExecutionState) snapshotOutput() string {
	if e == nil {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotOutputValue
}

func (e *aiToolExecutionState) setTargetSessionID(value string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.TargetSessionID = strings.TrimSpace(value)
	e.mu.Unlock()
}

func (e *aiToolExecutionState) targetSessionID() string {
	if e == nil {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return strings.TrimSpace(e.TargetSessionID)
}

func (e *aiToolExecutionState) setAllowTerminalAssignment(enabled bool) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.AllowTerminalAssignment = enabled
	e.mu.Unlock()
}

func (e *aiToolExecutionState) allowTerminalAssignment() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.AllowTerminalAssignment
}

func (e *aiToolExecutionState) consumeSuppressNextActionRequiredSound() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	suppressed := e.SuppressNextActionRequiredSound
	e.SuppressNextActionRequiredSound = false
	return suppressed
}

func (e *aiToolExecutionState) requestTerminalAssignment(sessionID string) bool {
	if e == nil {
		return false
	}
	trimmedSessionID := strings.TrimSpace(sessionID)
	if trimmedSessionID == "" {
		return false
	}
	e.setTargetSessionID(trimmedSessionID)
	if e.ReassignCh == nil {
		return false
	}
	for {
		select {
		case <-e.ReassignCh:
		default:
			select {
			case e.ReassignCh <- trimmedSessionID:
				return true
			default:
				return false
			}
		}
	}
}

func (e *aiToolExecutionState) markTerminated() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.terminated {
		return false
	}
	e.terminated = true
	return true
}

func (e *aiToolExecutionState) isTerminated() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.terminated
}

func (a *Service) setAIChatToolExecution(requestID string, execution *aiToolExecutionState) {
	if a == nil || strings.TrimSpace(requestID) == "" || execution == nil {
		return
	}
	a.aiToolExecMu.Lock()
	a.aiToolExecutions[strings.TrimSpace(requestID)] = execution
	a.aiToolExecMu.Unlock()
}

func (a *Service) getAIChatToolExecution(requestID string) *aiToolExecutionState {
	if a == nil || strings.TrimSpace(requestID) == "" {
		return nil
	}
	a.aiToolExecMu.Lock()
	defer a.aiToolExecMu.Unlock()
	return a.aiToolExecutions[strings.TrimSpace(requestID)]
}

func (a *Service) popAIChatToolExecution(requestID string) *aiToolExecutionState {
	if a == nil || strings.TrimSpace(requestID) == "" {
		return nil
	}
	a.aiToolExecMu.Lock()
	defer a.aiToolExecMu.Unlock()
	execution := a.aiToolExecutions[strings.TrimSpace(requestID)]
	delete(a.aiToolExecutions, strings.TrimSpace(requestID))
	return execution
}

func (a *Service) popAIChatToolExecutionIfMatches(requestID string, executionID string) *aiToolExecutionState {
	if a == nil || strings.TrimSpace(requestID) == "" || strings.TrimSpace(executionID) == "" {
		return nil
	}
	a.aiToolExecMu.Lock()
	defer a.aiToolExecMu.Unlock()
	execution := a.aiToolExecutions[strings.TrimSpace(requestID)]
	if execution == nil || execution.ExecutionID != strings.TrimSpace(executionID) {
		return nil
	}
	delete(a.aiToolExecutions, strings.TrimSpace(requestID))
	return execution
}

func (a *Service) isAIChatToolExecutionCurrent(requestID string, executionID string) bool {
	if a == nil || strings.TrimSpace(requestID) == "" || strings.TrimSpace(executionID) == "" {
		return false
	}
	a.aiToolExecMu.Lock()
	defer a.aiToolExecMu.Unlock()
	execution := a.aiToolExecutions[strings.TrimSpace(requestID)]
	return execution != nil && execution.ExecutionID == strings.TrimSpace(executionID)
}

func (a *Service) ListAIChatCommandTerminalCandidates(requestID string) ([]AIChatCommandTerminalCandidate, error) {
	trimmedRequestID := strings.TrimSpace(requestID)
	if a == nil || trimmedRequestID == "" {
		return nil, fmt.Errorf("没有可指派的命令实例")
	}
	if a.sshManager == nil {
		return nil, fmt.Errorf("SSH 管理器不可用")
	}
	execution := a.getAIChatToolExecution(trimmedRequestID)
	if execution == nil || execution.Batch == nil {
		return nil, fmt.Errorf("没有可指派的命令实例")
	}
	if strings.TrimSpace(execution.Tool.Name) != "execute_command" {
		return nil, fmt.Errorf("当前工具不支持指派终端")
	}
	targetSessionID := execution.targetSessionID()
	if targetSessionID == "" {
		targetSessionID = strings.TrimSpace(execution.Batch.Payload.SessionID)
	}
	if targetSessionID == "" {
		return nil, fmt.Errorf("当前工具缺少目标终端")
	}
	return a.sshManager.ListSiblingTerminalCandidates(targetSessionID)
}

func (a *Service) AssignAIChatToolTerminal(requestID string, targetSessionID string) error {
	trimmedRequestID := strings.TrimSpace(requestID)
	trimmedTargetSessionID := strings.TrimSpace(targetSessionID)
	if a == nil || trimmedRequestID == "" {
		return fmt.Errorf("没有可指派的命令实例")
	}
	if trimmedTargetSessionID == "" {
		return fmt.Errorf("目标终端不能为空")
	}
	if a.sshManager == nil {
		return fmt.Errorf("SSH 管理器不可用")
	}
	execution := a.getAIChatToolExecution(trimmedRequestID)
	if execution == nil || execution.Batch == nil {
		return fmt.Errorf("没有可指派的命令实例")
	}
	if strings.TrimSpace(execution.Tool.Name) != "execute_command" {
		return fmt.Errorf("当前工具不支持指派终端")
	}
	if !execution.allowTerminalAssignment() {
		return fmt.Errorf("当前工具未处于可指派状态")
	}
	currentTargetSessionID := execution.targetSessionID()
	if currentTargetSessionID == "" {
		currentTargetSessionID = strings.TrimSpace(execution.Batch.Payload.SessionID)
	}
	candidates, err := a.sshManager.ListSiblingTerminalCandidates(currentTargetSessionID)
	if err != nil {
		return err
	}
	targetCwd := ""
	allowed := false
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate.SessionID) != trimmedTargetSessionID {
			continue
		}
		targetCwd = strings.TrimSpace(candidate.Cwd)
		allowed = true
		break
	}
	if !allowed {
		return fmt.Errorf("目标终端不可用")
	}
	if !execution.requestTerminalAssignment(trimmedTargetSessionID) {
		return fmt.Errorf("当前工具无法切换目标终端")
	}
	a.emitAIChatToolExecutionTerminalAssignmentRequired(
		trimmedRequestID,
		execution,
		buildAIChatCommandToolMessage(
			execution,
			execution.Tool.Params["purpose"],
			execution.Tool.Params["command"],
			"",
			"排队中, 等待终端空闲",
			buildAIChatCommandMessageExtra(trimmedTargetSessionID, resolveAIChatCommandDisplayCwd(execution.Tool.Params["cwd"], targetCwd), isAIChatMutatingCommandTool(execution.Tool)),
		),
	)
	return nil
}

func (a *Service) runAIChatAttemptCompletionExecution(execution *aiToolExecutionState) {
	if a == nil || execution == nil || execution.Batch == nil {
		return
	}
	if !a.isAIChatToolExecutionCurrent(execution.RequestID, execution.ExecutionID) {
		return
	}
	a.popAIChatToolExecutionIfMatches(execution.RequestID, execution.ExecutionID)
	if execution.Cancel != nil {
		execution.Cancel()
	}
	if execution.isTerminated() {
		a.emitAICollaborationCompletionCard(execution.RequestID, execution.Batch, "已终止", "")
		a.emitAIChatToolExecutionPersistRequested(execution.RequestID)
		a.emitAIChatRuntimePhase(execution.RequestID, "ready")
		a.emitAIChatEvent(map[string]interface{}{
			"kind":      "automatic_request_skipped",
			"requestId": execution.RequestID,
		})
		a.finishAIChatRequest(execution.RequestID)
		return
	}
	if a.shouldUseAIChatCollaboration(execution.Batch) {
		a.emitAICollaborationCompletionCard(execution.RequestID, execution.Batch, "等待处理", "")
		a.emitAIChatToolExecutionPersistRequested(execution.RequestID)
		a.queueAIChatCollaboration(execution.RequestID, execution.Batch)
		return
	}
	resultText := resolveAICollaborationCompletionResult(execution.Tool)
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "upsert_message",
		"requestId": execution.RequestID,
		"sound":     "completion",
		"message": map[string]interface{}{
			"id":      execution.ToolMessageID,
			"turnId":  execution.AssistantMessageID,
			"kind":    "completion",
			"title":   titleForParsedToolUse(execution.Tool),
			"summary": "",
			"result":  resultText,
			"status":  "已完成",
		},
	})
	a.emitAIChatToolExecutionPersistRequested(execution.RequestID)
	a.emitAIChatRuntimePhase(execution.RequestID, "ready")
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "automatic_request_skipped",
		"requestId": execution.RequestID,
	})
	a.finishAIChatRequest(execution.RequestID)
}

func (a *Service) runAIChatGenericToolExecution(execution *aiToolExecutionState) {
	if a == nil || execution == nil || execution.Batch == nil {
		return
	}
	service := mcpserver.NewService(mcpSessionProvider{app: a})
	catalog := mcpserver.NewCatalog(service, mcpFileProvider{app: a}, mcpCommandProvider{app: a}, mcpRemoteEditExecutor{app: a}, mcpTransferProvider{app: a})
	arguments := convertToolArguments(execution.Tool, execution.Batch.Payload.SessionID)
	callResult, callErr := catalog.CallWithContext(execution.ExecutionCtx, execution.Tool.Name, arguments)

	if !a.isAIChatToolExecutionCurrent(execution.RequestID, execution.ExecutionID) {
		return
	}

	a.popAIChatToolExecutionIfMatches(execution.RequestID, execution.ExecutionID)
	if execution.Cancel != nil {
		execution.Cancel()
	}

	statusText := "已执行"
	uiResultText := ""
	rawResultText := ""
	stopAfterThisTool := false

	if callErr != nil {
		if execution.isTerminated() || errors.Is(callErr, context.Canceled) {
			statusText = "已终止"
			uiResultText = execution.snapshotOutput()
			rawResultText = execution.snapshotOutput()
			if strings.TrimSpace(uiResultText) == "" {
				uiResultText = "已终止"
			}
			if strings.TrimSpace(rawResultText) == "" {
				rawResultText = "已终止"
			}
		} else {
			statusText = "错误"
			uiResultText = callErr.Error()
			rawResultText = callErr.Error()
		}
		stopAfterThisTool = true
	} else {
		uiResultText = formatToolResultContent(callResult)
		rawResultText = formatAIRawToolResultContent(callResult)
		thresholdedResult := buildAIResultContentWithThreshold(rawResultText, resolveAIExecutionProfile(execution), a.GetAIGlobalSettings().ToolResultTokenThreshold)
		if thresholdedResult.Oversized {
			uiResultText = thresholdedResult.Content
			rawResultText = thresholdedResult.Content
		}
	}
	uiResultText = sanitizeAIToolResultText(uiResultText)

	message := map[string]interface{}{
		"id":                 execution.ToolMessageID,
		"turnId":             execution.AssistantMessageID,
		"kind":               "tool",
		"actionLabel":        execution.Tool.Name,
		"title":              titleForParsedToolUse(execution.Tool),
		"summary":            summarizeParsedToolUse(execution.Tool),
		"code":               execution.Tool.RawXML,
		"status":             statusText,
		"result":             uiResultText,
		"remainingFileEdits": getAIToolRemainingFileEdits(execution.Tool),
	}
	attachAIRestoreArtifactRef(message, execution.RestoreArtifactPath)
	attachAICopyContent(message, execution.CopyContent)
	attachAIConversationDiffMeta(message, execution.ConversationDiffPrimaryPath, execution.ConversationDiffFileCount, execution.ConversationDiffToolName, execution.ConversationDiffHasPreview)
	profile := resolveAIExecutionProfile(execution)
	if execution.Tool.Name == "read_file" {
		attachAIReadFileTokenEstimateMeta(message, callResult, profile)
	}
	attachAIResultTokenEstimateMeta(message, buildAIChatToolResultContent(execution.Tool.Name, formatAIRawToolResultContent(callResult)), profile)
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "upsert_message",
		"requestId": execution.RequestID,
		"message":   message,
	})

	if execution.isTerminated() {
		if strings.TrimSpace(uiResultText) == "" {
			uiResultText = "已终止"
		}
		if strings.TrimSpace(rawResultText) == "" {
			rawResultText = "已终止"
		}
		stopAfterThisTool = true
	}

	a.emitAIChatToolResultMessage(execution.RequestID, execution, rawResultText)
	a.emitAIChatToolExecutionPersistRequested(execution.RequestID)

	if stopAfterThisTool {
		execution.Batch.NextToolIndex = len(execution.Batch.ParsedTools)
		if execution.isTerminated() {
			a.finishAIChatAfterTerminatedTool(execution.RequestID)
			return
		}
		a.resumeAIChatAfterToolBatch(execution.RequestID, execution.Batch)
		return
	}

	execution.Batch.NextToolIndex++
	a.advanceAIChatToolBatch(execution.RequestID, execution.Batch)
}

func (a *Service) runAIChatLiveSearchToolExecution(execution *aiToolExecutionState) {
	if a == nil || execution == nil || execution.Batch == nil {
		return
	}

	query := strings.TrimSpace(execution.Tool.Params["query"])
	statusText := "已执行"
	uiResultText := ""
	rawResultText := ""
	stopAfterThisTool := false

	if query == "" {
		statusText = "错误"
		uiResultText = "缺少搜索内容"
		rawResultText = uiResultText
		stopAfterThisTool = true
	} else {
		resultText, err := a.searchAIProviderWeb(execution.ExecutionCtx, execution.RequestID, execution.Batch.Profile, query, func(content string) {
			if !a.isAIChatToolExecutionCurrent(execution.RequestID, execution.ExecutionID) {
				return
			}
			safeContent := sanitizeAIToolResultText(content)
			if strings.TrimSpace(safeContent) == "" {
				return
			}
			execution.setSnapshotOutput(safeContent)
			a.emitAIChatEvent(map[string]interface{}{
				"kind":      "upsert_message",
				"requestId": execution.RequestID,
				"message": map[string]interface{}{
					"id":                 execution.ToolMessageID,
					"turnId":             execution.AssistantMessageID,
					"kind":               "tool",
					"actionLabel":        execution.Tool.Name,
					"title":              titleForParsedToolUse(execution.Tool),
					"summary":            summarizeParsedToolUse(execution.Tool),
					"code":               execution.Tool.RawXML,
					"status":             "执行中",
					"result":             safeContent,
					"remainingFileEdits": getAIToolRemainingFileEdits(execution.Tool),
					"extra":              buildAIResultTokenEstimateMeta(buildAIChatToolResultContent(execution.Tool.Name, safeContent), resolveAIExecutionProfile(execution)),
				},
			})
		})
		if err != nil {
			if execution.isTerminated() || errors.Is(err, context.Canceled) {
				statusText = "已终止"
				uiResultText = execution.snapshotOutput()
				if strings.TrimSpace(uiResultText) == "" {
					uiResultText = "已终止"
				}
				rawResultText = uiResultText
			} else {
				statusText = "错误"
				uiResultText = err.Error()
				rawResultText = err.Error()
			}
			stopAfterThisTool = true
		} else {
			uiResultText = sanitizeAIToolResultText(resultText)
			rawResultText = resultText
			if strings.TrimSpace(uiResultText) == "" {
				uiResultText = "无内容"
				rawResultText = uiResultText
			} else {
				thresholded := buildAIResultContentWithThreshold(rawResultText, resolveAIExecutionProfile(execution), a.GetAIGlobalSettings().ToolResultTokenThreshold)
				if thresholded.Oversized {
					uiResultText = thresholded.Content
					rawResultText = thresholded.Content
				}
			}
		}
	}

	if !a.isAIChatToolExecutionCurrent(execution.RequestID, execution.ExecutionID) {
		return
	}

	a.popAIChatToolExecutionIfMatches(execution.RequestID, execution.ExecutionID)
	if execution.Cancel != nil {
		execution.Cancel()
	}

	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "upsert_message",
		"requestId": execution.RequestID,
		"message": map[string]interface{}{
			"id":                 execution.ToolMessageID,
			"turnId":             execution.AssistantMessageID,
			"kind":               "tool",
			"actionLabel":        execution.Tool.Name,
			"title":              titleForParsedToolUse(execution.Tool),
			"summary":            summarizeParsedToolUse(execution.Tool),
			"code":               execution.Tool.RawXML,
			"status":             statusText,
			"result":             uiResultText,
			"remainingFileEdits": getAIToolRemainingFileEdits(execution.Tool),
			"extra":              buildAIResultTokenEstimateMeta(buildAIChatToolResultContent(execution.Tool.Name, rawResultText), resolveAIExecutionProfile(execution)),
		},
	})

	a.emitAIChatToolResultMessage(execution.RequestID, execution, rawResultText)
	a.emitAIChatToolExecutionPersistRequested(execution.RequestID)

	if stopAfterThisTool {
		execution.Batch.NextToolIndex = len(execution.Batch.ParsedTools)
		if execution.isTerminated() {
			a.finishAIChatAfterTerminatedTool(execution.RequestID)
			return
		}
		a.resumeAIChatAfterToolBatch(execution.RequestID, execution.Batch)
		return
	}

	execution.Batch.NextToolIndex++
	a.advanceAIChatToolBatch(execution.RequestID, execution.Batch)
}

func (a *Service) runAIChatCommandToolExecution(execution *aiToolExecutionState) {
	if a == nil || execution == nil || execution.Batch == nil || a.sshManager == nil {
		return
	}

	arguments := convertToolArguments(execution.Tool, execution.Batch.Payload.SessionID)
	command, _ := arguments["command"].(string)
	purpose, _ := arguments["purpose"].(string)
	cwd, _ := arguments["cwd"].(string)
	cwd = strings.TrimSpace(cwd)
	shellType, _ := arguments["shellType"].(string)
	isMutating := false
	switch value := arguments["is_mutating"].(type) {
	case int:
		isMutating = value == 1
	case float64:
		isMutating = int(value) == 1
	}

	result, outcome, execErr := func() (mcpserver.CommandExecutionResult, aiToolExecutionAction, error) {
		if cwd == "" {
			return mcpserver.CommandExecutionResult{}, aiToolExecutionActionNone, fmt.Errorf("missing required argument: cwd")
		}
		return a.sshManager.ExecuteCommandInTerminalControlled(
			execution.targetSessionID(),
			command,
			purpose,
			isMutating,
			cwd,
			shellType,
			5*time.Minute,
			execution.DecisionCh,
			execution.ReassignCh,
			func() {
				execution.setAllowTerminalAssignment(true)
				if !a.isAIChatToolExecutionCurrent(execution.RequestID, execution.ExecutionID) {
					return
				}
				a.emitAIChatToolExecutionTerminalAssignmentRequired(
					execution.RequestID,
					execution,
					buildAIChatCommandToolMessage(
						execution,
						purpose,
						command,
						"",
						"排队中, 等待终端空闲",
						buildAIChatCommandMessageExtra(execution.targetSessionID(), resolveAIChatCommandDisplayCwd(cwd), isMutating),
					),
				)
			},
			func() {
				execution.setAllowTerminalAssignment(false)
				if !a.isAIChatToolExecutionCurrent(execution.RequestID, execution.ExecutionID) {
					return
				}
				a.emitAIChatToolExecutionStarted(
					execution.RequestID,
					execution,
					buildAIChatCommandToolMessage(
						execution,
						purpose,
						command,
						"",
						"执行中",
						buildAIChatCommandMessageExtra(execution.targetSessionID(), resolveAIChatCommandDisplayCwd(cwd), isMutating),
					),
				)
			},
			func(snapshot string) {
				execution.setAllowTerminalAssignment(false)
				if !a.isAIChatToolExecutionCurrent(execution.RequestID, execution.ExecutionID) {
					return
				}
				safeSnapshot := sanitizeAIToolResultText(snapshot)
				execution.setSnapshotOutput(safeSnapshot)
				execution.AllowContinue = true
				a.emitAIChatToolExecutionActionRequired(
					execution.RequestID,
					execution,
					buildAIChatCommandToolMessage(
						execution,
						purpose,
						command,
						safeSnapshot,
						"等待处理",
						buildAIChatCommandMessageExtra(execution.targetSessionID(), resolveAIChatCommandDisplayCwd(cwd), isMutating),
					),
				)
			},
		)
	}()

	if !a.isAIChatToolExecutionCurrent(execution.RequestID, execution.ExecutionID) {
		return
	}

	a.popAIChatToolExecutionIfMatches(execution.RequestID, execution.ExecutionID)
	if execution.Cancel != nil {
		execution.Cancel()
	}

	statusText := "已执行"
	rawResultText := result.Output
	rawResultSource := rawResultText
	uiResultText := sanitizeAIToolResultText(strings.TrimSpace(result.Output))
	terminationRequested := execution.isTerminated()
	terminationUnconfirmed := outcome == aitypes.ToolExecutionActionTerminateUnconfirmed ||
		terminationRequested && (result.TimedOut || outcome == aiToolExecutionActionContinue)
	stopForTermination := terminationRequested || terminationUnconfirmed || outcome == aiToolExecutionActionTerminate
	stopAfterThisTool := stopForTermination
	exitCodeText := ""
	if execErr == nil && result.ExitCode != nil {
		exitCodeText = fmt.Sprintf("[LumeTerm_EXIT_CODE_%d]", *result.ExitCode)
	}

	if execErr != nil {
		statusText = "错误"
		rawResultText = execErr.Error()
		uiResultText = execErr.Error()
		stopAfterThisTool = true
	} else if terminationUnconfirmed {
		statusText = "终止未确认"
	} else if outcome == aiToolExecutionActionContinue {
		statusText = "后台继续"
		stopAfterThisTool = true
	} else if outcome == aiToolExecutionActionTerminate {
		statusText = "已终止"
		if uiResultText == "" {
			uiResultText = "已终止"
		}
		if strings.TrimSpace(rawResultText) == "" {
			rawResultText = "已终止"
		}
	} else if result.ExitCode != nil && *result.ExitCode != 0 {
		statusText = "错误"
		stopAfterThisTool = true
	}

	if execErr == nil && strings.TrimSpace(rawResultSource) != "" {
		thresholdedResult := buildAIResultContentWithThreshold(rawResultSource, resolveAIExecutionProfile(execution), a.GetAIGlobalSettings().ToolResultTokenThreshold)
		if thresholdedResult.Oversized {
			uiResultText = thresholdedResult.Content
			rawResultText = thresholdedResult.Content
		}
	}

	if terminationUnconfirmed && execErr == nil {
		const notice = "未确认远端命令已停止，请在终端检查。"
		rawResultText = strings.TrimSpace(notice + "\n" + rawResultText)
	}

	commandExtra := buildAIChatCommandMessageExtra(execution.targetSessionID(), resolveAIChatCommandDisplayCwd(result.CWD, cwd), isMutating)
	if result.ExitCode != nil && execErr == nil {
		commandExtra["exitCode"] = *result.ExitCode
	}
	if resultTokenEstimateMeta := buildAIResultTokenEstimateMeta(buildAIChatToolResultContent(execution.Tool.Name, rawResultSource), resolveAIExecutionProfile(execution)); len(resultTokenEstimateMeta) > 0 {
		for key, value := range resultTokenEstimateMeta {
			commandExtra[key] = value
		}
	}

	a.emitAIChatCommandToolMessage(
		execution.RequestID,
		execution,
		purpose,
		command,
		uiResultText,
		statusText,
		commandExtra,
	)

	if strings.TrimSpace(uiResultText) == "" {
		switch statusText {
		case "后台继续":
			uiResultText = "后台继续"
		case "已终止":
			uiResultText = "已终止"
		default:
			uiResultText = "(命令已执行未产生输出)"
		}
	}
	if strings.TrimSpace(rawResultText) == "" {
		rawResultText = uiResultText
	}
	if exitCodeText != "" {
		if strings.TrimSpace(rawResultText) == "" {
			rawResultText = exitCodeText
		} else {
			rawResultText = strings.TrimSpace(rawResultText) + "\n" + exitCodeText
		}
	}

	a.emitAIChatToolResultMessage(execution.RequestID, execution, rawResultText)
	a.emitAIChatToolExecutionPersistRequested(execution.RequestID)

	if stopAfterThisTool {
		execution.Batch.NextToolIndex = len(execution.Batch.ParsedTools)
		if stopForTermination || execution.isTerminated() {
			a.finishAIChatAfterTerminatedTool(execution.RequestID)
			return
		}
		a.resumeAIChatAfterToolBatch(execution.RequestID, execution.Batch)
		return
	}

	execution.Batch.NextToolIndex++
	a.advanceAIChatToolBatch(execution.RequestID, execution.Batch)
}

func (a *Service) ResolveAIChatFollowup(requestID string, answer string, imagesJSON string) error {
	trimmedRequestID := strings.TrimSpace(requestID)
	answerText := strings.TrimSpace(answer)
	followupImages := decodeAIFollowupImages(imagesJSON)
	if trimmedRequestID == "" {
		return fmt.Errorf("缺少请求 ID")
	}
	if answerText == "" && len(followupImages) == 0 {
		return fmt.Errorf("缺少追问回复")
	}
	batch := a.popAIChatPendingFollowupBatch(trimmedRequestID)
	if batch == nil {
		return fmt.Errorf("没有待处理的追问回复")
	}
	if batch.NextToolIndex >= len(batch.ParsedTools) {
		return fmt.Errorf("追问批次状态无效")
	}
	tool := batch.ParsedTools[batch.NextToolIndex]
	if tool.Name != "ask_followup_question" {
		return fmt.Errorf("当前待处理工具不是追问")
	}
	now := time.Now()
	readableText, surveyResponseBlock := parseAIResolvedFollowupAnswer(answerText)
	if readableText == "" && len(followupImages) == 0 {
		return fmt.Errorf("缺少追问回复")
	}
	userMessageID := fmt.Sprintf("%s-followup-answer-%d", buildToolMessageID(batch.AssistantMessageID, batch.NextToolIndex), now.UnixNano())
	followupContent := fmt.Sprintf("<user_message>\n%s\n</user_message>", readableText)
	if strings.TrimSpace(surveyResponseBlock) != "" {
		followupContent += "\n" + surveyResponseBlock
	}
	resolvedMessage, err := buildAIFollowupMessage(batch.AssistantMessageID, trimmedRequestID, tool, batch.NextToolIndex)
	if err == nil {
		resolvedMessage["status"] = "已完成"
		a.emitAIChatEvent(map[string]interface{}{
			"kind":      "upsert_message",
			"requestId": trimmedRequestID,
			"message":   resolvedMessage,
		})
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "append_message",
		"requestId": trimmedRequestID,
		"message": map[string]interface{}{
			"id":     userMessageID,
			"kind":   "user",
			"text":   readableText,
			"time":   now.Format("15:04"),
			"turnId": "",
			"images": followupImages,
		},
	})
	batch.RequestMessages = append(batch.RequestMessages, AIChatRequestMessage{
		Role:    "user",
		Content: followupContent,
		Images:  followupImages,
	})
	if isAIThemeToolScope(batch.Payload.ToolScope) && a.themeToolDelegate != nil {
		a.themeToolDelegate.MarkThemeToolConversationUserConfirmed(batch.Payload.ConversationID)
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "api_message_append",
		"requestId": trimmedRequestID,
		"message": map[string]interface{}{
			"messageId":    fmt.Sprintf("api-user-followup-%d", now.UnixNano()),
			"role":         "user",
			"content":      followupContent,
			"uiMessageIds": []string{userMessageID},
			"images":       followupImages,
			"ts":           now.UnixMilli(),
		},
	})
	a.emitAIChatToolExecutionPersistRequested(trimmedRequestID)
	batch.NextToolIndex++
	a.advanceAIChatToolBatch(trimmedRequestID, batch)
	return nil
}

func (a *Service) ContinueAIChatTool(requestID string) error {
	execution := a.getAIChatToolExecution(requestID)
	if execution == nil {
		return fmt.Errorf("没有可继续的工具实例")
	}
	if !execution.AllowContinue {
		return fmt.Errorf("当前工具不支持继续")
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "tool_execution_action_resolved",
		"requestId": execution.RequestID,
		"action":    "continue",
	})
	select {
	case execution.DecisionCh <- aiToolExecutionActionContinue:
		return nil
	default:
		return fmt.Errorf("当前工具不在等待继续状态")
	}
}

func (a *Service) terminateAIChatToolExecutionImmediately(execution *aiToolExecutionState, fallbackResult string) error {
	if a == nil || execution == nil || execution.Batch == nil {
		return fmt.Errorf("没有可终止的工具实例")
	}
	if !execution.markTerminated() {
		return nil
	}
	if execution.Cancel != nil {
		execution.Cancel()
	}
	if a.popAIChatToolExecutionIfMatches(execution.RequestID, execution.ExecutionID) == nil {
		return nil
	}

	resultText := sanitizeAIToolResultText(strings.TrimSpace(execution.snapshotOutput()))
	if resultText == "" {
		resultText = sanitizeAIToolResultText(strings.TrimSpace(fallbackResult))
	}
	if resultText == "" {
		resultText = "已终止"
	}

	message := buildToolPreviewMessage(execution.AssistantMessageID, execution.Tool, execution.ToolIndex)
	message["status"] = "已终止"
	if execution.Tool.Name == "execute_command" {
		message["output"] = resultText
	} else {
		message["result"] = resultText
	}
	attachAIRestoreArtifactRef(message, execution.RestoreArtifactPath)
	attachAICopyContent(message, execution.CopyContent)
	attachAIConversationDiffMeta(message, execution.ConversationDiffPrimaryPath, execution.ConversationDiffFileCount, execution.ConversationDiffToolName, execution.ConversationDiffHasPreview)
	attachAIResultTokenEstimateMeta(message, buildAIChatToolResultContent(execution.Tool.Name, resultText), resolveAIExecutionProfile(execution))
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "upsert_message",
		"requestId": execution.RequestID,
		"message":   message,
	})

	a.emitAIChatToolResultMessage(execution.RequestID, execution, resultText)
	a.emitAIChatToolExecutionPersistRequested(execution.RequestID)
	a.finishAIChatAfterTerminatedTool(execution.RequestID)
	return nil
}

func (a *Service) TerminateAIChatTool(requestID string) error {
	execution := a.getAIChatToolExecution(requestID)
	if execution == nil {
		return fmt.Errorf("没有可终止的工具实例")
	}
	if !execution.AllowTerminate {
		return fmt.Errorf("当前工具不支持终止")
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "tool_execution_action_resolved",
		"requestId": execution.RequestID,
		"action":    "terminate",
	})
	if execution.Tool.Name == "execute_command" {
		execution.markTerminated()
		select {
		case execution.DecisionCh <- aiToolExecutionActionTerminate:
			return nil
		default:
			return a.terminateAIChatToolExecutionImmediately(execution, "已终止")
		}
	}
	return a.terminateAIChatToolExecutionImmediately(execution, "已终止")
}
