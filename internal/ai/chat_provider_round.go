package ai

import (
	"context"
	"fmt"
	"log/slog"
	aiprovider "lumeterm/internal/ai/provider"
	"strings"
	"time"
)

func (a *Service) requestAIProviderChatRound(ctx context.Context, requestID string, payload AIChatRequestPayload, profile AIProviderProfile, requestMessages []AIChatRequestMessage) (aiChatRoundResult, error) {
	if shouldUseAIAssistantFirstReply(payload, requestMessages) {
		return a.requestAIAssistantFirstReplyRound(ctx, requestID, payload, requestMessages)
	}
	switch profile.Provider {
	case "Responses":
		return a.requestResponsesAIChatRound(ctx, requestID, payload, profile, requestMessages)
	case "Messages":
		return a.requestMessagesAIChatRound(ctx, requestID, payload, profile, requestMessages)
	default:
		return a.requestCompatibleAIChatRound(ctx, requestID, payload, profile, requestMessages)
	}
}

func (a *Service) runCompatibleAIChatLoop(ctx context.Context, requestID string, payload AIChatRequestPayload, profile AIProviderProfile, requestMessages []AIChatRequestMessage, autoApprovalSettings AIConversationTaskSettings, assistantMessageID string, assistantRetryCount int, collaborationRetryCount int) {
	// Drop historical protocol-retry noise before talking to the model.
	requestMessages = purgeAIProtocolRetryNoiseFromMessages(normalizeAIChatRequestMessages(requestMessages))
	consecutiveNoToolCount := 0
	for round := 0; round < 6; round++ {
		var roundResult aiChatRoundResult
		var err error

		if payload.ConversationID != "" {
			globalSettings := a.GetAIGlobalSettings()
			if globalSettings.ConversationAutoBackupEnabled {
				if _, err := a.CreateAIConversationAutoBackup(payload.ConversationID); err != nil {
					slog.Warn("自动备份创建失败", "conversationID", payload.ConversationID, "error", err)
				}
			}
		}

		compensationResult := applyAIUserNodeCompensation(requestMessages)
		requestMessages = compensationResult.Messages
		if compensationResult.Applied {
			a.persistAIUserNodeCompensation(requestID, payload.ConversationID, requestMessages)
		}
		for attempt := 1; attempt <= aiChatRequestMaxAttempts; attempt++ {
			roundStartedAt := time.Now()
			roundResult, err = a.requestAIProviderChatRound(ctx, requestID, payload, profile, requestMessages)
			aiDebugLogRoundResult(payload.ConversationID, requestID, round, attempt, profile, time.Since(roundStartedAt), roundResult, err)
			if err == nil {
				break
			}

			if ctx.Err() != nil {
				a.emitAIChatRuntimePhase(requestID, "ready")
				a.emitAIChatEvent(map[string]interface{}{
					"kind":      "cancelled",
					"requestId": requestID,
				})
				a.finishAIChatRequest(requestID)
				return
			}

			if attempt < aiChatRequestMaxAttempts {
				a.emitAIChatEvent(map[string]interface{}{
					"kind":        "assistant_retry_reset",
					"requestId":   requestID,
					"messageId":   assistantMessageID,
					"attempt":     attempt + 1,
					"maxAttempts": aiChatRequestMaxAttempts,
				})
				continue
			}

			if !hasAIChatRoundProducedOutput(roundResult) {
				if a.recoverAIChatAfterRequestFailure(ctx, requestID, payload, profile, autoApprovalSettings, assistantMessageID, assistantRetryCount, collaborationRetryCount, err) {
					return
				}
			}
			a.emitAIChatRuntimePhase(requestID, "ready")
			a.emitAIChatEvent(map[string]interface{}{
				"kind":      "error",
				"requestId": requestID,
				"error":     err.Error(),
			})
			a.finishAIChatRequest(requestID)
			return
		}

		// 供应商轮在"流正常结束但没有正文"时会回填兜底文案(aiChatEmptyResponseText),
		// 它不是模型回复。必须在工具协议包装之前归一化为空:否则该文案会被包成
		// attempt_completion 之类的"完成任务"结果,既把它伪装成了正常回复,
		// 也让下方的空响应重试(只认空字符串)永远无法触发。
		if strings.TrimSpace(roundResult.Text) == aiChatEmptyResponseText {
			roundResult.Text = ""
		}

		isAssistantFirstReplyRound := shouldUseAIAssistantFirstReply(payload, requestMessages)

		// Always sanitize known tool-protocol slips; pure-text→attempt_completion wrap stays first-round only.
		// 注意:清洗结果为空时同样要生效 —— 整段都是协议垃圾(例如泄漏的 DSML 工具块)必须把正文清空,
		// 否则垃圾会被包成 attempt_completion 之类的假答复,并让下方的空响应重试失效。
		if sanitized := sanitizeAIAssistantToolProtocolText(roundResult.Text); sanitized != strings.TrimSpace(roundResult.Text) {
			roundResult.Text = sanitized
			if len(roundResult.NextRequestMessages) > 0 {
				roundResult.NextRequestMessages = replaceAILatestAssistantMessageContent(roundResult.NextRequestMessages, sanitized)
			}
		}
		if round == 0 && !isAssistantFirstReplyRound {
			roundResult = normalizeAIAssistantRoundResultForToolProtocol(roundResult)
		}

		trimmedText := strings.TrimSpace(roundResult.Text)
		if trimmedText == "" {
			assistantRetryCount++
			consecutiveNoToolCount = 0
			if assistantRetryCount > aiAssistantRetryMaxAttempts {
				a.emitAIChatRuntimePhase(requestID, "ready")
				a.emitAIChatEvent(map[string]interface{}{
					"kind":      "error",
					"requestId": requestID,
					"error":     "AI 连续返回空响应",
				})
				a.finishAIChatRequest(requestID)
				return
			}
			requestMessages = append(requestMessages,
				AIChatRequestMessage{
					Role:    "assistant",
					Content: "",
				},
				AIChatRequestMessage{
					Role:    "user",
					Content: "[ERROR] 你的上一次响应为空，请重新生成完整响应。",
				},
			)
			a.emitAIChatEvent(map[string]interface{}{
				"kind":        "assistant_retry_reset",
				"requestId":   requestID,
				"messageId":   assistantMessageID,
				"attempt":     assistantRetryCount + 1,
				"maxAttempts": aiAssistantRetryMaxAttempts + 1,
			})
			continue
		}

		parsedTools, duplicateToolCount, parseErr := parseAssistantToolUsesWithDuplicateCount(roundResult.Text)
		if parseErr == nil {
			parseErr = validateAIParsedToolScope(payload.ToolScope, parsedTools)
		}
		if parseErr != nil {
			visibleText := strings.TrimSpace(roundResult.Text)

			if isAssistantFirstReplyRound {
				nextRequestMessages := buildAINextRequestMessagesWithAssistant(requestMessages, roundResult)
				assistantCacheObjects := extractAILatestAssistantCacheObjects(nextRequestMessages)
				assistantContentBlocks := extractAILatestAssistantContentBlocks(nextRequestMessages)
				a.emitAIChatEvent(map[string]interface{}{
					"kind":      "api_message_append",
					"requestId": requestID,
					"message": map[string]interface{}{
						// 与前端 done 事件同格式: 同一轮内多次 append 走 upsert 覆盖而非追加。
						"messageId":     fmt.Sprintf("api-%s", assistantMessageID),
						"turnId":        assistantMessageID,
						"role":          "assistant",
						"content":       roundResult.Text,
						"contentBlocks": assistantContentBlocks,
						"cacheObjects":  assistantCacheObjects,
						"ts":            time.Now().UnixMilli(),
					},
				})
				a.emitAIChatEvent(map[string]interface{}{
					"kind":                 "assistant_replace",
					"requestId":            requestID,
					"text":                 visibleText,
					"streaming":            false,
					"firstTokenMs":         roundResult.FirstTokenMs,
					"elapsedMs":            roundResult.ElapsedMs,
					"inputTokens":          roundResult.InputTokens,
					"outputTokens":         roundResult.OutputTokens,
					"cacheReadTokens":      roundResult.CacheReadTokens,
					"promptTokens":         roundResult.PromptTokens,
					"tokensPerSecond":      roundResult.TokensPerSecond,
					"requestProviderType":  profile.Provider,
					"requestModelName":     profile.Model,
					"requestContextWindow": aiprovider.GetModelContextWindow(profile.Provider, profile.Model),
				})
				requestMessages = nextRequestMessages
			}

			consecutiveNoToolCount++
			protocolRetryPrompt := buildInvalidToolProtocolRetryMessage(parseErr.Error())
			if consecutiveNoToolCount == 1 {
				nextRequestMessages := buildAINextRequestMessagesWithAssistant(requestMessages, roundResult)
				assistantCacheObjects := extractAILatestAssistantCacheObjects(nextRequestMessages)
				assistantContentBlocks := extractAILatestAssistantContentBlocks(nextRequestMessages)
				a.emitAIChatEvent(map[string]interface{}{
					"kind":      "api_message_append",
					"requestId": requestID,
					"message": map[string]interface{}{
						// 同上: 预设回复轮次会先命中 isAssistantFirstReplyRound 分支, 此处必须复用同一 ID。
						"messageId":     fmt.Sprintf("api-%s", assistantMessageID),
						"turnId":        assistantMessageID,
						"role":          "assistant",
						"content":       roundResult.Text,
						"contentBlocks": assistantContentBlocks,
						"cacheObjects":  assistantCacheObjects,
						"ts":            time.Now().UnixMilli(),
					},
				})
				a.emitAIChatEvent(map[string]interface{}{
					"kind":                 "assistant_replace",
					"requestId":            requestID,
					"text":                 visibleText,
					"streaming":            false,
					"firstTokenMs":         roundResult.FirstTokenMs,
					"elapsedMs":            roundResult.ElapsedMs,
					"inputTokens":          roundResult.InputTokens,
					"outputTokens":         roundResult.OutputTokens,
					"cacheReadTokens":      roundResult.CacheReadTokens,
					"promptTokens":         roundResult.PromptTokens,
					"tokensPerSecond":      roundResult.TokensPerSecond,
					"requestProviderType":  profile.Provider,
					"requestModelName":     profile.Model,
					"requestContextWindow": aiprovider.GetModelContextWindow(profile.Provider, profile.Model),
				})
				if a.consumeAIChatSkipNextAutomaticRequest(requestID) {
					a.skipCompatibleAIChatAfterResolvedTools(requestID)
					return
				}
				requestMessages = append(nextRequestMessages,
					AIChatRequestMessage{
						Role:    "user",
						Content: protocolRetryPrompt,
					},
				)
				a.emitAIChatEvent(map[string]interface{}{
					"kind":      "api_message_append",
					"requestId": requestID,
					"message": map[string]interface{}{
						"messageId": fmt.Sprintf("api-user-protocol-retry-%d", time.Now().UnixNano()),
						"role":      "user",
						"content":   protocolRetryPrompt,
						"ts":        time.Now().UnixMilli(),
					},
				})
				nextAssistantMessageID := fmt.Sprintf("%s-cont-%d", requestID, time.Now().UnixNano())
				a.emitAIChatEvent(map[string]interface{}{
					"kind":      "assistant_continue",
					"requestId": requestID,
					"messageId": nextAssistantMessageID,
				})
				assistantMessageID = nextAssistantMessageID
				continue
			}
			errorText := "AI 回复未满足工具协议要求"
			nextRequestMessages := buildAINextRequestMessagesWithAssistant(requestMessages, roundResult)
			assistantCacheObjects := extractAILatestAssistantCacheObjects(nextRequestMessages)
			assistantContentBlocks := extractAILatestAssistantContentBlocks(nextRequestMessages)
			a.emitAIChatEvent(map[string]interface{}{
				"kind":      "api_message_append",
				"requestId": requestID,
				"message": map[string]interface{}{
					// 与前端 done 事件同格式, 避免同一轮被 upsert 当作两条不同记录。
					"messageId":     fmt.Sprintf("api-%s", assistantMessageID),
					"turnId":        assistantMessageID,
					"role":          "assistant",
					"content":       roundResult.Text,
					"contentBlocks": assistantContentBlocks,
					"cacheObjects":  assistantCacheObjects,
					"ts":            time.Now().UnixMilli(),
				},
			})
			a.emitAIChatEvent(map[string]interface{}{
				"kind":                 "assistant_replace",
				"requestId":            requestID,
				"text":                 visibleText,
				"streaming":            false,
				"firstTokenMs":         roundResult.FirstTokenMs,
				"elapsedMs":            roundResult.ElapsedMs,
				"inputTokens":          roundResult.InputTokens,
				"outputTokens":         roundResult.OutputTokens,
				"cacheReadTokens":      roundResult.CacheReadTokens,
				"promptTokens":         roundResult.PromptTokens,
				"tokensPerSecond":      roundResult.TokensPerSecond,
				"requestProviderType":  profile.Provider,
				"requestModelName":     profile.Model,
				"requestContextWindow": aiprovider.GetModelContextWindow(profile.Provider, profile.Model),
				"extra": map[string]interface{}{
					"errorText": errorText,
				},
			})
			if a.consumeAIChatSkipNextAutomaticRequest(requestID) {
				a.skipCompatibleAIChatAfterResolvedTools(requestID)
				return
			}
			if round < 5 {
				requestMessages = append(nextRequestMessages,
					AIChatRequestMessage{
						Role:    "user",
						Content: protocolRetryPrompt,
					},
				)
				a.emitAIChatEvent(map[string]interface{}{
					"kind":      "api_message_append",
					"requestId": requestID,
					"message": map[string]interface{}{
						"messageId": fmt.Sprintf("api-user-protocol-retry-%d", time.Now().UnixNano()),
						"role":      "user",
						"content":   protocolRetryPrompt,
						"ts":        time.Now().UnixMilli(),
					},
				})
				nextAssistantMessageID := fmt.Sprintf("%s-cont-%d", requestID, time.Now().UnixNano())
				a.emitAIChatEvent(map[string]interface{}{
					"kind":      "assistant_continue",
					"requestId": requestID,
					"messageId": nextAssistantMessageID,
				})
				assistantMessageID = nextAssistantMessageID
				continue
			}
			a.emitAIChatRuntimePhase(requestID, "ready")
			a.emitAIChatEvent(map[string]interface{}{
				"kind":      "error",
				"requestId": requestID,
				"error":     "AI 回复未满足工具协议，重试后仍未满足协议要求",
			})
			a.finishAIChatRequest(requestID)
			return
		}

		consecutiveNoToolCount = 0

		visibleText := stripAssistantToolXML(roundResult.Text)
		assistantCacheObjects := extractAILatestAssistantCacheObjects(roundResult.NextRequestMessages)
		assistantContentBlocks := extractAILatestAssistantContentBlocks(roundResult.NextRequestMessages)
		a.emitAIChatEvent(map[string]interface{}{
			"kind":      "api_message_append",
			"requestId": requestID,
			"message": map[string]interface{}{
				// 与前端 done 事件同格式, 避免同一轮被 upsert 当作两条不同记录。
				"messageId":     fmt.Sprintf("api-%s", assistantMessageID),
				"turnId":        assistantMessageID,
				"role":          "assistant",
				"content":       roundResult.Text,
				"contentBlocks": assistantContentBlocks,
				"cacheObjects":  assistantCacheObjects,
				"ts":            time.Now().UnixMilli(),
			},
		})
		a.emitAIChatEvent(map[string]interface{}{
			"kind":                 "assistant_replace",
			"requestId":            requestID,
			"text":                 visibleText,
			"streaming":            false,
			"firstTokenMs":         roundResult.FirstTokenMs,
			"elapsedMs":            roundResult.ElapsedMs,
			"inputTokens":          roundResult.InputTokens,
			"outputTokens":         roundResult.OutputTokens,
			"cacheReadTokens":      roundResult.CacheReadTokens,
			"promptTokens":         roundResult.PromptTokens,
			"tokensPerSecond":      roundResult.TokensPerSecond,
			"requestProviderType":  profile.Provider,
			"requestModelName":     profile.Model,
			"requestContextWindow": aiprovider.GetModelContextWindow(profile.Provider, profile.Model),
		})

		forceCollaboration, forceCollaborationReason := buildAIForcedCollaborationFlags(requestMessages, roundResult.Text, parsedTools)

		// 混合批次只剔除独占工具的执行资格, 普通工具照原顺序继续执行。
		// 这里必须在 assistant 原文与 api_message_append 落库之后进行, 避免改写请求前缀破坏提示缓存。
		executableTools, skippedStandaloneToolNames := filterAIStandaloneOnlyBatchTools(parsedTools)

		nextRequestMessages := roundResult.NextRequestMessages
		if len(nextRequestMessages) == 0 {
			nextRequestMessages = append([]AIChatRequestMessage{}, requestMessages...)
			nextRequestMessages = append(nextRequestMessages, AIChatRequestMessage{
				Role:    "assistant",
				Content: roundResult.Text,
			})
		}
		requestMessages = nextRequestMessages

		batch := &aiPendingToolBatch{
			RequestID:                  requestID,
			AssistantMessageID:         assistantMessageID,
			Payload:                    payload,
			Profile:                    profile,
			RequestMessages:            requestMessages,
			ParsedTools:                executableTools,
			NextToolIndex:              0,
			DuplicateToolCount:         duplicateToolCount,
			AssistantRetryCount:        assistantRetryCount,
			CollaborationRetryCount:    collaborationRetryCount,
			AutoApprovalSettings:       autoApprovalSettings,
			ForceCollaboration:         forceCollaboration,
			ForceCollaborationReason:   forceCollaborationReason,
			SkippedStandaloneToolNames: skippedStandaloneToolNames,
		}
		a.advanceAIChatToolBatch(requestID, batch)
		return
	}

	a.emitAIChatRuntimePhase(requestID, "ready")
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "error",
		"requestId": requestID,
		"error":     "工具调用轮次过多，已中止本次对话",
	})
	a.finishAIChatRequest(requestID)
}

func (a *Service) runCompatibleAIChat(ctx context.Context, requestID string, payload AIChatRequestPayload, profile AIProviderProfile) {
	requestMessages := normalizeAIChatRequestMessages(payload.Messages)
	if len(requestMessages) == 0 {
		a.emitAIChatEvent(map[string]interface{}{
			"kind":      "error",
			"requestId": requestID,
			"error":     "消息内容为空",
		})
		a.finishAIChatRequest(requestID)
		return
	}

	// 主动式上下文压缩：在首个请求发出前检查压力，超阈值时静默压缩历史并改用压缩后的消息。
	if condensedMessages, condensed := a.maybeAutoCondenseAIChatContext(ctx, requestID, payload, profile); condensed {
		payload.Messages = condensedMessages
		requestMessages = condensedMessages
	}

	autoApprovalSettings := a.getAIAutoApprovalSettingsForConversation(payload.ConversationID)

	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "start",
		"requestId": requestID,
		"provider":  profile.Provider,
		"model":     profile.Model,
	})
	a.emitAIChatRuntimePhase(requestID, "api_request")

	a.runCompatibleAIChatLoop(ctx, requestID, payload, profile, requestMessages, autoApprovalSettings, requestID, 0, 0)
}
