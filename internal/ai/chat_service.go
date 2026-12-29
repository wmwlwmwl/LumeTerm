package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type AIChatRequestMessage struct {
	Role          string                              `json:"role"`
	Content       string                              `json:"content"`
	ContentBlocks []map[string]any                    `json:"contentBlocks,omitempty"`
	Images        []string                            `json:"images,omitempty"`
	CacheObjects  *AIConversationProviderCacheObjects `json:"cacheObjects,omitempty"`
}

type AIChatRequestPayload struct {
	ConversationID                           string                 `json:"conversationId"`
	SessionID                                string                 `json:"sessionId"`
	AutoApprove                              bool                   `json:"autoApprove"`
	SkipNextAutomaticRequest                 bool                   `json:"skipNextAutomaticRequest"`
	AssistantFirstReplyText                  string                 `json:"assistantFirstReplyText,omitempty"`
	SystemPromptOverride                     string                 `json:"systemPromptOverride,omitempty"`
	SkipSystemPrompt                         bool                   `json:"skipSystemPrompt,omitempty"`
	StreamEventPrefix                        string                 `json:"streamEventPrefix,omitempty"`
	ToolScope                                string                 `json:"toolScope,omitempty"`
	ToolScopeSlot                            string                 `json:"toolScopeSlot,omitempty"`
	AutoRecoverySubtaskHops                  int                    `json:"autoRecoverySubtaskHops,omitempty"`
	ContextTokens                            int                    `json:"contextTokens,omitempty"`
	Messages                                 []AIChatRequestMessage `json:"messages"`
	AutoRecoveryActive                       bool                   `json:"-"`
	AutoRecoveryProbeCount                   int                    `json:"-"`
	AutoRecoveryCurrentConversationCondensed bool                   `json:"-"`
	AutoRecoveryRequestID                    string                 `json:"-"`
}

type aiParsedToolUse struct {
	Name       string
	Params     map[string]string
	RawXML     string
	StartIndex int
	EndIndex   int
}

type aiToolParamTagCandidate struct {
	ParamName  string
	OpeningTag string
	ClosingTag string
}

type aiToolTagCandidate struct {
	Name       string
	OpeningTag string
	ClosingTag string
}

type PendingToolBatch struct {
	RequestID                      string
	AssistantMessageID             string
	Payload                        AIChatRequestPayload
	Profile                        AIProviderProfile
	RequestMessages                []AIChatRequestMessage
	ParsedTools                    []aiParsedToolUse
	NextToolIndex                  int
	AssistantRetryCount            int
	CollaborationRetryCount        int
	SuppressNextCommandActionSound bool
	DuplicateToolCount             int
	AutoApprovalSettings           AIConversationTaskSettings
	ForceCollaboration             bool
	ForceCollaborationReason       string
	SkippedStandaloneToolNames     []string
}

type aiPendingToolBatch = PendingToolBatch

type aiApprovalDecision string

const (
	aiApprovalDecisionAutoApprove   aiApprovalDecision = "auto_approve"
	aiApprovalDecisionAutoDeny      aiApprovalDecision = "auto_deny"
	aiApprovalDecisionAskUser       aiApprovalDecision = "ask_user"
	aiChatRequestMaxAttempts                           = 2
	aiAssistantRetryMaxAttempts                        = 2
	aiCollaborationRetryMaxAttempts                    = 2
	// aiChatEmptyResponseText 是供应商轮在"流已正常结束但没有任何正文"时回填的兜底文案,
	// 它不是模型的真实回复。展示层可以使用它,但重试/工具协议判断必须先把它当空处理。
	aiChatEmptyResponseText = "未返回内容"
)

var aiSupportedToolNames = []string{
	"list_connected_sessions",
	"list_terminals",
	"get_work_path",
	"list_files",
	"read_file",
	"write_to_file",
	"transfer_batch",
	"transfer_list",
	"execute_command",
	"theme_tool",
	"ask_followup_question",
	"attempt_completion",
	"search_replace",
	"apply_diff",
	"live_search",
	"use_mcp_tool",
	"access_mcp_resource",
}

var aiAlwaysAutoApprovedToolNames = map[string]struct{}{
	"list_connected_sessions": {},
	"list_terminals":          {},
	"get_work_path":           {},
	"live_search":             {},
	"theme_tool":              {},
}

var aiSupportedToolParamNames = []string{
	"session_id",
	"terminal_id",
	"path",
	"content",
	"remaining_file_edits",
	"args",
	"files",
	"items",
	"start_line",
	"end_line",
	"local_parent",
	"remote_parent",
	"local_path",
	"remote_path",
	"operation",
	"wait",
	"command",
	"purpose",
	"is_mutating",
	"cwd",
	"shellType",
	"diff",
	"operations",
	"file_path",
	"old_string",
	"new_string",
	"expected_replacements",
	"patch",
	"recursive",
	"query",
	"question",
	"follow_up",
	"action",
	"request",
	"slot",
	"result",
	"server_name",
	"tool_name",
	"arguments",
	"source",
	"uri",
}

var (
	aiDangerousParameterExpansionPattern           = regexp.MustCompile(`\$\{[^}]*@[PQEAa][^}]*\}`)
	aiParameterAssignmentWithOctalEscapesPattern   = regexp.MustCompile(`\$\{[^}]*[=+\-?][^}]*\\[0-7]{3}[^}]*\}`)
	aiParameterAssignmentWithHexEscapesPattern     = regexp.MustCompile(`\$\{[^}]*[=+\-?][^}]*\\x[0-9a-fA-F]{2}[^}]*\}`)
	aiParameterAssignmentWithUnicodeEscapesPattern = regexp.MustCompile(`\$\{[^}]*[=+\-?][^}]*\\u[0-9a-fA-F]{4}[^}]*\}`)
	aiIndirectExpansionPattern                     = regexp.MustCompile(`\$\{![^}]+\}`)
	aiHereStringWithSubstitutionPattern            = regexp.MustCompile("<<<\\s*(\\$\\(|`)")
	aiZshProcessSubstitutionPattern                = regexp.MustCompile(`(^|[\s;|&(<])=\([^)]+\)`)
	aiZshGlobQualifierPattern                      = regexp.MustCompile(`[*?+@!]\(e:[^:]+:\)`)
	aiRedirectionPattern                           = regexp.MustCompile(`\d*>&\d*`)
	aiSimpleVariablePattern                        = regexp.MustCompile(`\$[a-zA-Z_][a-zA-Z0-9_]*`)
	aiSpecialVariablePattern                       = regexp.MustCompile(`\$[?!#$@*\-0-9]`)
	aiSubshellPlaceholderPattern                   = regexp.MustCompile(`^__SUBSH_(\d+)__$`)
	aiUserMessageBlockPattern                      = regexp.MustCompile(`(?s)<user_message>.*?</user_message>`)
	aiRequestEnvironmentDetailsPattern             = regexp.MustCompile(`(?s)<environment_details>(.*?)</environment_details>`)
	aiRequestConsiderationsPattern                 = regexp.MustCompile(`(?s)<considerations>\s*(.*?)\s*</considerations>`)
	aiGenericXMLTagPattern                         = regexp.MustCompile(`</?[a-zA-Z_][^>]*>`)
	// Models often wrap XML tools or leak stream end tokens; strip before protocol parse.
	aiToolProtocolWrapperTagPattern = regexp.MustCompile(`(?is)</?\s*(?:tool_calls?|function_calls?|tool_reply|tools)\s*>`)
	aiToolProtocolStreamJunkPattern = regexp.MustCompile(`(?is)(?:</\s*assistant\s*>|<\|(?:eos|end|endoftext|im_end|eot_id)\|>|</s>)+`)
	// aiToolProtocolDSMLMarker 是 DeepSeek 原生工具调用(DSML)标记的中间片段,
	// 用于识别模型把原生工具调用泄漏进正文的情况。
	// DSML 标记 = 全角竖线 x2 + "DSML" + 全角竖线 x2 (0xFF5C)。用码点构造,源码保持纯 ASCII。
	aiToolProtocolDSMLMarker = string(rune(0xFF5C)) + string(rune(0xFF5C)) + "DSML" + string(rune(0xFF5C)) + string(rune(0xFF5C))
	// DeepSeek 实际输出里常见单个全角竖线的标记形式(<｜DSML｜ ...>)。
	aiToolProtocolDSMLSingleMarker = string(rune(0xFF5C)) + "DSML" + string(rune(0xFF5C))
	aiBareToolOpenTagPattern       *regexp.Regexp
)

func init() {
	// Bare open tags like "execute_command>" (missing '<') are a common model slip.
	// Do not match already-correct "</name>" or "<name>".
	quoted := make([]string, 0, len(aiSupportedToolNames))
	for _, name := range aiSupportedToolNames {
		quoted = append(quoted, regexp.QuoteMeta(name))
	}
	// Line-start only — avoids rewriting "echo execute_command>" inside command params.
	aiBareToolOpenTagPattern = regexp.MustCompile(`(?m)^(\s*)(` + strings.Join(quoted, "|") + `)>`)
}

func getAIAutoApprovalCategoryForTool(toolName string) string {
	switch strings.TrimSpace(toolName) {
	case "list_connected_sessions", "list_terminals", "list_files", "read_file", "transfer_list", "live_search":
		return "read"
	case "write_to_file", "transfer_batch", "search_replace", "apply_diff", "apply_patch":
		return "write"
	case "execute_command":
		return "execute"
	default:
		return ""
	}
}

func isAIAutoApprovalEffectivelyEnabled(settings AIConversationTaskSettings) bool {
	return settings.AlwaysAllowReadOnly ||
		settings.AlwaysAllowWrite ||
		settings.AlwaysAllowExecute
}

func (a *Service) getAIProviderProfileByID(providerID string) (AIProviderProfile, error) {
	if a == nil || a.configManager == nil {
		return AIProviderProfile{}, fmt.Errorf("供应商状态不可用")
	}
	state := a.configManager.GetAIProviderState()
	if len(state.Providers) == 0 {
		return AIProviderProfile{}, fmt.Errorf("尚未配置供应商")
	}
	trimmedProviderID := strings.TrimSpace(providerID)
	if trimmedProviderID != "" {
		for _, profile := range state.Providers {
			if profile.ID == trimmedProviderID {
				return profile, nil
			}
		}
	}
	if strings.TrimSpace(state.CurrentProviderID) != "" {
		for _, profile := range state.Providers {
			if profile.ID == state.CurrentProviderID {
				return profile, nil
			}
		}
	}
	return state.Providers[0], nil
}

func (a *Service) getAIProviderProfileForConversation(conversationID string) (AIProviderProfile, error) {
	if a == nil || a.configManager == nil {
		return AIProviderProfile{}, fmt.Errorf("供应商状态不可用")
	}
	trimmedConversationID := strings.TrimSpace(conversationID)
	if trimmedConversationID != "" {
		snapshot, err := a.configManager.GetAIConversation(trimmedConversationID)
		if err == nil {
			return a.getAIProviderProfileByID(snapshot.Settings.CurrentProviderID)
		}
	}
	globalSettings := a.configManager.GetAIGlobalSettings()
	return a.getAIProviderProfileByID(globalSettings.CurrentProviderID)
}

// isAIChatSupportedProviderProfile 判定供应商快照是否可直接用于发起对话请求。
// StartAIChat 保留自己的分段校验以便向用户返回具体原因, 此处只做可用性判定。
func isAIChatSupportedProviderProfile(profile AIProviderProfile) bool {
	switch profile.Provider {
	case "Compatible", "Responses", "Messages":
	default:
		return false
	}
	return strings.TrimSpace(profile.BaseURL) != "" && strings.TrimSpace(profile.Model) != ""
}

// resolveAIChatContinuationProfile 在自动续跑轮次前重解析供应商快照,
// 使请求进行中切换的供应商, 模型与思考档位从下一轮开始生效, 并写回批次保持后续轮次一致。
// 只有读到会话快照且解析结果可用时才替换; 读不到会话快照时必须沿用批次内已固化的快照,
// 因为临时会话不落在持久化目录, 回落全局设置会让同一任务中途跨到另一个供应商。
func (a *Service) resolveAIChatContinuationProfile(batch *aiPendingToolBatch) AIProviderProfile {
	if a == nil || batch == nil {
		return AIProviderProfile{}
	}
	if a.configManager == nil {
		return batch.Profile
	}
	trimmedConversationID := strings.TrimSpace(batch.Payload.ConversationID)
	if trimmedConversationID == "" {
		return batch.Profile
	}
	snapshot, err := a.configManager.GetAIConversation(trimmedConversationID)
	if err != nil {
		return batch.Profile
	}
	profile, err := a.getAIProviderProfileByID(snapshot.Settings.CurrentProviderID)
	if err != nil || !isAIChatSupportedProviderProfile(profile) {
		return batch.Profile
	}
	batch.Profile = profile
	return profile
}

func (a *Service) getAIAutoApprovalSettingsForConversation(conversationID string) AIConversationTaskSettings {
	if a == nil || a.configManager == nil {
		return AIConversationTaskSettings{}
	}
	globalSettings := a.configManager.GetAIGlobalSettings()
	settings := a.configManager.GetAIConversationTaskSettings(conversationID)
	settings.AllowedCommands = normalizeAIStringList(globalSettings.AllowedCommands)
	settings.DeniedCommands = normalizeAIStringList(globalSettings.DeniedCommands)
	return settings
}

func decodeAIChatRequestPayload(raw string) (AIChatRequestPayload, error) {
	payload := AIChatRequestPayload{}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return payload, fmt.Errorf("消息内容为空")
	}

	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
			return payload, err
		}
		payload.Messages = normalizeAIChatRequestMessages(payload.Messages)
		return payload, nil
	}

	var messages []AIChatRequestMessage
	if err := json.Unmarshal([]byte(trimmed), &messages); err != nil {
		return payload, err
	}
	payload.Messages = normalizeAIChatRequestMessages(messages)
	return payload, nil
}

func shouldUseAIAssistantFirstReply(payload AIChatRequestPayload, requestMessages []AIChatRequestMessage) bool {
	if strings.TrimSpace(payload.AssistantFirstReplyText) == "" {
		return false
	}
	if countAIExplicitUserPromptMessages(requestMessages) > 1 {
		return false
	}
	for _, message := range requestMessages {
		if strings.EqualFold(strings.TrimSpace(message.Role), "assistant") {
			return false
		}
	}
	return true
}

func buildAIAssistantFirstReplyStreamChunks(text string) []string {
	trimmedText := strings.TrimSpace(text)
	if trimmedText == "" {
		return nil
	}
	runes := []rune(trimmedText)
	chunks := make([]string, 0, (len(runes)+23)/24)
	for start := 0; start < len(runes); {
		end := start + 24
		if end > len(runes) {
			end = len(runes)
		}
		chunks = append(chunks, string(runes[start:end]))
		start = end
	}
	return chunks
}

func waitForAIAssistantFirstReplyChunk(ctx context.Context, duration time.Duration) bool {
	if duration <= 0 {
		return ctx == nil || ctx.Err() == nil
	}
	if ctx == nil {
		time.Sleep(duration)
		return true
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (a *Service) requestAIAssistantFirstReplyRound(ctx context.Context, requestID string, payload AIChatRequestPayload, requestMessages []AIChatRequestMessage) (aiChatRoundResult, error) {
	result := aiChatRoundResult{}
	assistantFirstReplyText := strings.TrimSpace(payload.AssistantFirstReplyText)
	if assistantFirstReplyText == "" {
		return result, fmt.Errorf("missing assistant first reply")
	}
	startedAt := time.Now()
	firstTokenAt := time.Time{}
	var contentBuilder strings.Builder
	chunks := buildAIAssistantFirstReplyStreamChunks(assistantFirstReplyText)
	for index, chunk := range chunks {
		if ctx != nil && ctx.Err() != nil {
			return result, ctx.Err()
		}
		if firstTokenAt.IsZero() && strings.TrimSpace(chunk) != "" {
			firstTokenAt = time.Now()
		}
		contentBuilder.WriteString(chunk)
		a.emitAIChatEvent(map[string]interface{}{
			"kind":      "delta",
			"requestId": requestID,
			"delta":     chunk,
		})
		if index < len(chunks)-1 && !waitForAIAssistantFirstReplyChunk(ctx, 24*time.Millisecond) {
			return result, context.Canceled
		}
	}
	result.Text = strings.TrimSpace(contentBuilder.String())
	if result.Text == "" {
		result.Text = assistantFirstReplyText
	}
	if !firstTokenAt.IsZero() {
		result.FirstTokenMs = firstTokenAt.Sub(startedAt).Milliseconds()
	}
	result.ElapsedMs = time.Since(startedAt).Milliseconds()
	result.NextRequestMessages = append([]AIChatRequestMessage{}, requestMessages...)
	result.NextRequestMessages = append(result.NextRequestMessages, AIChatRequestMessage{
		Role:    "assistant",
		Content: result.Text,
	})
	return result, nil
}

func convertToolArguments(tool aiParsedToolUse, sessionID string) map[string]any {
	arguments := make(map[string]any, len(tool.Params)+1)
	for key, value := range tool.Params {
		switch key {
		case "remaining_file_edits", "start_line", "end_line", "is_mutating":
			if parsedValue, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
				arguments[key] = parsedValue
			} else {
				arguments[key] = strings.TrimSpace(value)
			}
		case "operations", "items":
			trimmedValue := strings.TrimSpace(value)
			if trimmedValue == "" {
				arguments[key] = []map[string]any{}
				break
			}
			var parsedValue any
			if err := json.Unmarshal([]byte(trimmedValue), &parsedValue); err == nil {
				arguments[key] = parsedValue
			} else {
				arguments[key] = trimmedValue
			}
		case "recursive", "wait":
			lowerValue := strings.ToLower(strings.TrimSpace(value))
			if lowerValue == "true" || lowerValue == "false" {
				arguments[key] = lowerValue == "true"
			} else {
				arguments[key] = strings.TrimSpace(value)
			}
		default:
			arguments[key] = value
		}
	}
	if _, ok := arguments["session_id"]; !ok && strings.TrimSpace(sessionID) != "" && tool.Name != "list_connected_sessions" && tool.Name != "list_terminals" {
		arguments["session_id"] = strings.TrimSpace(sessionID)
	}
	return arguments
}

func summarizeParsedToolUse(tool aiParsedToolUse) string {
	if strings.TrimSpace(tool.Name) == aiThemeToolName {
		if action := strings.TrimSpace(tool.Params["action"]); action != "" {
			return action
		}
	}
	if strings.TrimSpace(tool.Name) == "read_file" {
		startLine, _ := strconv.Atoi(strings.TrimSpace(tool.Params["start_line"]))
		endLine, _ := strconv.Atoi(strings.TrimSpace(tool.Params["end_line"]))
		if value := formatAIReadFilePathLabel(tool.Params["path"], startLine, endLine); strings.TrimSpace(value) != "" {
			return value
		}
	}
	for _, key := range []string{"path", "file_path", "command", "query", "purpose", "result"} {
		if value := strings.TrimSpace(tool.Params[key]); value != "" {
			return value
		}
	}
	return tool.Name
}

func titleForParsedToolUse(tool aiParsedToolUse) string {
	switch tool.Name {
	case "read_file":
		return "读取文件"
	case "write_to_file":
		return "写入文件"
	case "transfer_batch":
		return "批量传输"
	case "transfer_list":
		return "列出传输任务"
	case "apply_diff":
		return "应用差异"
	case "execute_command":
		return "执行命令"
	case aiThemeToolName:
		return "主题调色"
	case "ask_followup_question":
		return "追问"
	case "attempt_completion":
		return "任务完成"
	case "list_files":
		return "列出文件"
	case "list_connected_sessions":
		return "列出已连接会话"
	case "list_terminals":
		return "列出终端"
	case "live_search":
		return "联网搜索"
	default:
		return tool.Name
	}
}

func formatToolResultContent(result any) string {
	if !isAISafeToolResultValue(result) {
		return formatAIPlainToolResultContent(result)
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return formatAIPlainToolResultContent(result)
	}
	return sanitizeAIToolResultText(string(data))
}

func buildToolMessageID(turnID string, index int) string {
	return fmt.Sprintf("%s-tool-%d", turnID, index)
}

func buildAINextRequestMessagesWithAssistant(requestMessages []AIChatRequestMessage, roundResult aiChatRoundResult) []AIChatRequestMessage {
	if len(roundResult.NextRequestMessages) > 0 {
		return append([]AIChatRequestMessage{}, roundResult.NextRequestMessages...)
	}
	nextMessages := append([]AIChatRequestMessage{}, requestMessages...)
	nextMessages = append(nextMessages, AIChatRequestMessage{
		Role:    "assistant",
		Content: roundResult.Text,
	})
	return nextMessages
}

func extractAILatestAssistantCacheObjects(messages []AIChatRequestMessage) *AIConversationProviderCacheObjects {
	for index := len(messages) - 1; index >= 0; index-- {
		if strings.ToLower(strings.TrimSpace(messages[index].Role)) != "assistant" {
			continue
		}
		return cloneAIConversationProviderCacheObjects(messages[index].CacheObjects)
	}
	return nil
}

// extractAILatestAssistantContentBlocks 取出最近一条 assistant 的有序内容块。
// 紧凑回放依赖它作为权威文本源, 必须与 cacheObjects.replayState 一起往返到前端。
func extractAILatestAssistantContentBlocks(messages []AIChatRequestMessage) []map[string]any {
	for index := len(messages) - 1; index >= 0; index-- {
		if strings.ToLower(strings.TrimSpace(messages[index].Role)) != "assistant" {
			continue
		}
		return cloneAIConversationOpenAIResponsesOutputItems(messages[index].ContentBlocks)
	}
	return nil
}

func getAILatestComparableAssistantMessageContent(messages []AIChatRequestMessage) (string, bool) {
	for index := len(messages) - 1; index >= 0; index-- {
		if strings.ToLower(strings.TrimSpace(messages[index].Role)) != "assistant" {
			continue
		}
		for nextIndex := index + 1; nextIndex < len(messages); nextIndex++ {
			if !strings.EqualFold(strings.TrimSpace(messages[nextIndex].Role), "user") {
				continue
			}
			if isAIExplicitUserPromptMessage(messages[nextIndex]) {
				return "", false
			}
		}
		content := strings.TrimSpace(sanitizeAIAssistantToolProtocolText(messages[index].Content))
		if content == "" {
			return "", false
		}
		return content, true
	}
	return "", false
}

func isAIEmptyAttemptCompletionResult(tool aiParsedToolUse) bool {
	if strings.TrimSpace(tool.Name) != "attempt_completion" {
		return false
	}
	return sanitizeAIToolResultText(strings.TrimSpace(tool.Params["result"])) == ""
}

func buildAIForcedCollaborationFlags(requestMessages []AIChatRequestMessage, roundText string, parsedTools []aiParsedToolUse) (bool, string) {
	if len(parsedTools) == 0 {
		return false, ""
	}
	if len(parsedTools) == 1 && isAIEmptyAttemptCompletionResult(parsedTools[0]) {
		return true, "attempt_completion_empty_result"
	}
	currentAssistantContent := strings.TrimSpace(sanitizeAIAssistantToolProtocolText(roundText))
	if currentAssistantContent == "" {
		return false, ""
	}
	previousAssistantContent, comparable := getAILatestComparableAssistantMessageContent(requestMessages)
	if !comparable {
		return false, ""
	}
	if currentAssistantContent != previousAssistantContent {
		return false, ""
	}
	return true, "assistant_same_output_twice"
}
