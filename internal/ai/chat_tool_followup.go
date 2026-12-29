package ai

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"strings"

	"lumeterm/internal/mcpserver"
)

type aiFollowupXMLPayload struct {
	Questions        []aiFollowupXMLQuestion         `xml:"question"`
	Suggestions      []aiFollowupXMLSuggestion       `xml:"suggest"`
	ThemePreferences []aiFollowupXMLThemePreferences `xml:"theme_preferences"`
}

type aiFollowupXMLThemePreferences struct {
	QuestionBlocks []aiFollowupXMLQuestion `xml:"question_block"`
}

type aiFollowupXMLQuestion struct {
	Type      string                `xml:"type,attr"`
	TypeNode  string                `xml:"type"`
	LabelAttr string                `xml:"label,attr"`
	Label     string                `xml:"label"`
	Title     string                `xml:"title"`
	Options   []aiFollowupXMLOption `xml:"option"`
}

type aiFollowupXMLOption struct {
	Mode        string `xml:"mode,attr"`
	Disabled    string `xml:"disabled,attr"`
	Recommended string `xml:"recommended,attr"`
	Text        string `xml:",chardata"`
}

type aiFollowupXMLSuggestion struct {
	Text string `xml:",chardata"`
}

func normalizeAIFollowupQuestionType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "multiple", "multi_select":
		return "multiple"
	case "free_text", "text":
		return "free_text"
	default:
		return "single"
	}
}

func aiAskFollowupQuestionToolDefinition() mcpserver.ToolDefinition {
	return mcpserver.ToolDefinition{
		Name:        "ask_followup_question",
		Description: "Present a multi-question questionnaire to the user and wait for their structured answer before continuing the task. Write one or more <question> blocks directly inside ask_followup_question. Every question must include a label attribute and an explicit type attribute. Allowed types are single, multiple, and free_text. single and multiple questions must place <option> entries inside that same question block. Do not include id attributes on question or option nodes; the system generates stable sequential IDs automatically. Options may use mode, disabled, and recommended attributes. Legacy 2 to 12 <suggest>...</suggest> payloads are also supported.",
		InputSchema: map[string]any{
			"type":                 "object",
			"properties":           map[string]any{},
			"additionalProperties": true,
		},
	}
}

func parseAIFollowupDisabled(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func parseAIFollowupRecommended(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func parseAIFollowupPayload(raw string, fallbackQuestion string) ([]AIConversationFollowUpQuestion, []string, error) {
	payload := strings.TrimSpace(raw)
	if payload == "" {
		return nil, nil, fmt.Errorf("缺少追问建议")
	}
	if !strings.HasPrefix(payload, "<follow_up") {
		payload = "<follow_up>" + payload + "</follow_up>"
	}
	var parsed aiFollowupXMLPayload
	if err := xml.Unmarshal([]byte(payload), &parsed); err != nil {
		return nil, nil, fmt.Errorf("追问建议格式无效")
	}
	questionItems := append([]aiFollowupXMLQuestion{}, parsed.Questions...)
	if len(questionItems) == 0 {
		for _, item := range parsed.ThemePreferences {
			questionItems = append(questionItems, item.QuestionBlocks...)
		}
	}
	if len(questionItems) > 0 {
		questions := make([]AIConversationFollowUpQuestion, 0, len(questionItems))
		for questionIndex, item := range questionItems {
			questionID := fmt.Sprintf("question-%d", questionIndex+1)
			rawQuestionType := strings.TrimSpace(item.Type)
			if rawQuestionType == "" {
				return nil, nil, fmt.Errorf("第 %d 个追问问题缺少 type", questionIndex+1)
			}
			questionText := strings.TrimSpace(item.LabelAttr)
			if questionText == "" {
				questionText = strings.TrimSpace(item.Label)
			}
			if questionText == "" {
				questionText = strings.TrimSpace(item.Title)
			}
			if questionText == "" {
				if questionIndex == 0 && strings.TrimSpace(fallbackQuestion) != "" {
					questionText = strings.TrimSpace(fallbackQuestion)
				} else {
					questionText = fmt.Sprintf("Question %d", questionIndex+1)
				}
			}
			questionType := normalizeAIFollowupQuestionType(rawQuestionType)
			if questionType == "free_text" {
				questions = append(questions, AIConversationFollowUpQuestion{
					ID:   questionID,
					Text: questionText,
					Type: questionType,
				})
				continue
			}
			options := make([]AIConversationFollowUpOption, 0, len(item.Options))
			for optionIndex, option := range item.Options {
				answer := strings.TrimSpace(option.Text)
				if answer == "" {
					continue
				}
				optionID := fmt.Sprintf("%s-option-%d", questionID, optionIndex+1)
				options = append(options, AIConversationFollowUpOption{
					ID:          optionID,
					Answer:      answer,
					Mode:        strings.TrimSpace(option.Mode),
					Disabled:    parseAIFollowupDisabled(option.Disabled),
					Recommended: parseAIFollowupRecommended(option.Recommended),
				})
			}
			if len(options) == 0 {
				continue
			}
			questions = append(questions, AIConversationFollowUpQuestion{
				ID:      questionID,
				Text:    questionText,
				Type:    questionType,
				Options: options,
			})
		}
		if len(questions) == 0 {
			return nil, nil, fmt.Errorf("缺少有效追问问题")
		}
		return questions, nil, nil
	}
	suggestions := make([]string, 0, len(parsed.Suggestions))
	for _, item := range parsed.Suggestions {
		text := strings.TrimSpace(item.Text)
		if text == "" {
			continue
		}
		suggestions = append(suggestions, text)
	}
	if len(suggestions) < 2 || len(suggestions) > 4 {
		return nil, nil, fmt.Errorf("追问建议数量无效")
	}
	return nil, suggestions, nil
}

func decodeAIFollowupImages(raw string) []string {
	payload := strings.TrimSpace(raw)
	if payload == "" {
		return []string{}
	}
	var images []string
	if err := json.Unmarshal([]byte(payload), &images); err != nil {
		return []string{}
	}
	return normalizeAIStringList(images)
}

func parseAIResolvedFollowupAnswer(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if strings.HasPrefix(trimmed, "{") {
		var parsed map[string]interface{}
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			readableText, _ := parsed["readableText"].(string)
			readableText = strings.TrimSpace(readableText)
			if readableText == "" {
				readableText = trimmed
			}
			prettyBytes, marshalErr := json.MarshalIndent(parsed, "", "  ")
			if marshalErr == nil && len(prettyBytes) > 0 {
				return readableText, fmt.Sprintf("<survey_response>\n%s\n</survey_response>", string(prettyBytes))
			}
			return readableText, ""
		}
	}
	return trimmed, ""
}

func buildAIFollowupMessage(turnID string, requestID string, tool aiParsedToolUse, index int) (map[string]interface{}, error) {
	question := strings.TrimSpace(tool.Params["question"])
	questions, suggestions, err := parseAIFollowupPayload(tool.Params["follow_up"], question)
	if err != nil {
		return nil, err
	}
	displayQuestion := question
	if displayQuestion == "" && len(questions) > 0 {
		displayQuestion = strings.TrimSpace(questions[0].Text)
	}
	message := map[string]interface{}{
		"id":        buildToolMessageID(turnID, index),
		"turnId":    turnID,
		"kind":      "followup",
		"requestId": requestID,
		"status":    "等待处理",
	}
	if displayQuestion != "" {
		message["question"] = displayQuestion
	}
	if len(questions) > 0 {
		message["questions"] = questions
	}
	if len(suggestions) > 0 {
		message["suggestions"] = suggestions
	}
	return message, nil
}
