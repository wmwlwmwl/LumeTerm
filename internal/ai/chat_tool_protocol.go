package ai

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"
)

var (
	aiDSMLMarkerRegexFragment   = `(?:` + regexp.QuoteMeta(aiToolProtocolDSMLMarker) + `|` + regexp.QuoteMeta(aiToolProtocolDSMLSingleMarker) + `)`
	aiDSMLInvokeOpenPattern     = regexp.MustCompile(`(?is)<` + aiDSMLMarkerRegexFragment + `\s*invoke\b([^>]*)>`)
	aiDSMLParameterOpenPattern  = regexp.MustCompile(`(?is)<` + aiDSMLMarkerRegexFragment + `\s*parameter\b([^>]*?)(/?)>`)
	aiDSMLParameterClosePattern = regexp.MustCompile(`(?is)</(?:` + aiDSMLMarkerRegexFragment + `\s*)?parameter\s*>`)
	aiDSMLInvokeClosePattern    = regexp.MustCompile(`(?is)</(?:` + aiDSMLMarkerRegexFragment + `\s*)?invoke\s*>`)
	aiDSMLEnvelopeClosePattern  = regexp.MustCompile(`(?is)</` + aiDSMLMarkerRegexFragment + `\s*(?:calls|function_calls)\s*>`)
	aiDSMLNameAttrPattern       = regexp.MustCompile(`(?is)\bname\s*=\s*["']([^"']+)["']`)
)

func isAISupportedToolName(name string) bool {
	for _, candidate := range aiSupportedToolNames {
		if candidate == name {
			return true
		}
	}
	return false
}

func findAIDeepSeekDSMLMarkerIndex(text string) int {
	index := -1
	for _, marker := range []string{aiToolProtocolDSMLMarker, aiToolProtocolDSMLSingleMarker} {
		candidate := strings.Index(text, marker)
		if candidate >= 0 && (index < 0 || candidate < index) {
			index = candidate
		}
	}
	return index
}

type aiDSMLParsedParam struct {
	Name  string
	Value string
}

func findNextAIHostToolOpenTag(content string, start int) (int, string, int) {
	nextIndex := -1
	nextName := ""
	nextTagLen := 0
	for _, name := range aiSupportedToolNames {
		tag := "<" + name + ">"
		if idx := strings.Index(content[start:], tag); idx >= 0 {
			abs := start + idx
			if nextIndex < 0 || abs < nextIndex {
				nextIndex = abs
				nextName = name
				nextTagLen = len(tag)
			}
		}
	}
	return nextIndex, nextName, nextTagLen
}

func matchAIHostToolOpenTagAt(content string, pos int) (string, int, bool) {
	if pos < 0 || pos >= len(content) || content[pos] != '<' {
		return "", 0, false
	}
	remaining := content[pos:]
	for _, name := range aiSupportedToolNames {
		tag := "<" + name + ">"
		if strings.HasPrefix(remaining, tag) {
			return name, len(tag), true
		}
	}
	return "", 0, false
}

func findAIHostToolSpanEnd(content string, openIndex int, name string, tagLen int) int {
	if _, endIndex, ok := parseAINextToolUseFromXML(content, openIndex); ok && endIndex > openIndex {
		return endIndex
	}
	closeTag := "</" + name + ">"
	bodyStart := openIndex + tagLen
	if closeIndex := strings.Index(content[bodyStart:], closeTag); closeIndex >= 0 {
		return bodyStart + closeIndex + len(closeTag)
	}
	return len(content)
}

func findTopLevelAIDeepSeekDSMLMarkerIndex(content string) int {
	cursor := 0
	for cursor < len(content) {
		hostIndex, hostName, hostTagLen := findNextAIHostToolOpenTag(content, cursor)
		dsmlIndex := findAIDeepSeekDSMLMarkerIndex(content[cursor:])
		if dsmlIndex >= 0 {
			dsmlIndex += cursor
		}
		if dsmlIndex < 0 && hostIndex < 0 {
			return -1
		}
		if dsmlIndex >= 0 && (hostIndex < 0 || dsmlIndex < hostIndex) {
			return dsmlIndex
		}
		cursor = findAIHostToolSpanEnd(content, hostIndex, hostName, hostTagLen)
	}
	return -1
}

func matchAIDSMLInvokeCloseTag(content string, toolName string) int {
	if loc := aiDSMLInvokeClosePattern.FindStringIndex(content); loc != nil && loc[0] == 0 {
		return loc[1]
	}
	prefix := "</" + strings.ToLower(strings.TrimSpace(toolName))
	if !strings.HasPrefix(strings.ToLower(content), prefix) {
		return 0
	}
	cursor := len(prefix)
	for cursor < len(content) && (content[cursor] == ' ' || content[cursor] == '\t' || content[cursor] == '\r' || content[cursor] == '\n') {
		cursor++
	}
	if cursor < len(content) && content[cursor] == '>' {
		return cursor + 1
	}
	return 0
}

func parseAIDSMLInvoke(content string, bodyStart int, toolName string) ([]aiDSMLParsedParam, int, bool) {
	params := make([]aiDSMLParsedParam, 0)
	cursor := bodyStart
	for cursor < len(content) {
		nextTag := strings.IndexByte(content[cursor:], '<')
		if nextTag < 0 {
			return nil, 0, false
		}
		if strings.TrimSpace(content[cursor:cursor+nextTag]) != "" {
			return nil, 0, false
		}
		pos := cursor + nextTag
		remaining := content[pos:]
		if loc := aiDSMLEnvelopeClosePattern.FindStringIndex(remaining); loc != nil && loc[0] == 0 {
			return nil, 0, false
		}
		if closeLen := matchAIDSMLInvokeCloseTag(remaining, toolName); closeLen > 0 {
			return params, pos + closeLen, true
		}
		if loc := aiDSMLInvokeOpenPattern.FindStringIndex(remaining); loc != nil && loc[0] == 0 {
			return nil, 0, false
		}
		paramLoc := aiDSMLParameterOpenPattern.FindStringSubmatchIndex(remaining)
		if paramLoc == nil || paramLoc[0] != 0 {
			return nil, 0, false
		}
		attrs := remaining[paramLoc[2]:paramLoc[3]]
		selfClosing := paramLoc[4] >= 0 && paramLoc[5] > paramLoc[4]
		nameMatch := aiDSMLNameAttrPattern.FindStringSubmatch(attrs)
		if len(nameMatch) < 2 {
			return nil, 0, false
		}
		paramName := strings.TrimSpace(nameMatch[1])
		if paramName == "" {
			return nil, 0, false
		}
		value := ""
		if selfClosing {
			cursor = pos + paramLoc[1]
		} else {
			valueStart := pos + paramLoc[1]
			closeLoc := aiDSMLParameterClosePattern.FindStringIndex(content[valueStart:])
			if closeLoc == nil {
				return nil, 0, false
			}
			value = content[valueStart : valueStart+closeLoc[0]]
			cursor = valueStart + closeLoc[1]
		}
		if isRawPreserveToolParam(toolName, paramName) {
			lowerValue := strings.ToLower(value)
			if strings.Contains(lowerValue, strings.ToLower("</"+paramName+">")) ||
				(toolName == "ask_followup_question" && strings.Contains(lowerValue, strings.ToLower("</"+toolName+">"))) {
				return nil, 0, false
			}
		}
		params = append(params, aiDSMLParsedParam{Name: paramName, Value: value})
	}
	return nil, 0, false
}

// normalizeAIDeepSeekDSMLToolCalls 把 DeepSeek 原生 DSML 工具调用转换为宿主 XML 工具协议。
// 只转换顶层且完整的 invoke/parameter；残缺或冲突时返回 false，由调用方丢弃标记进入协议重试。
func normalizeAIDeepSeekDSMLToolCalls(content string) (string, bool) {
	markerIndex := findTopLevelAIDeepSeekDSMLMarkerIndex(content)
	if markerIndex < 0 {
		return content, false
	}
	prefixEnd := markerIndex
	if openIndex := strings.LastIndex(content[:markerIndex], "<"); openIndex >= 0 {
		prefixEnd = openIndex
	}
	prefix := strings.TrimSpace(content[:prefixEnd])
	var toolsXML []string
	cursor := prefixEnd
	for cursor < len(content) {
		nextTag := strings.IndexByte(content[cursor:], '<')
		if nextTag < 0 {
			break
		}
		pos := cursor + nextTag
		remaining := content[pos:]
		if name, tagLen, ok := matchAIHostToolOpenTagAt(content, pos); ok {
			spanEnd := findAIHostToolSpanEnd(content, pos, name, tagLen)
			if span := strings.TrimSpace(content[pos:spanEnd]); span != "" {
				toolsXML = append(toolsXML, span)
			}
			cursor = spanEnd
			continue
		}
		if loc := aiDSMLInvokeOpenPattern.FindStringSubmatchIndex(remaining); loc != nil && loc[0] == 0 {
			openEnd := pos + loc[1]
			attrs := remaining[loc[2]:loc[3]]
			nameMatch := aiDSMLNameAttrPattern.FindStringSubmatch(attrs)
			if len(nameMatch) < 2 {
				return content, false
			}
			name := strings.TrimSpace(nameMatch[1])
			if name == "" {
				return content, false
			}
			params, nextCursor, ok := parseAIDSMLInvoke(content, openEnd, name)
			if !ok {
				return content, false
			}
			cursor = nextCursor
			if !isAISupportedToolName(name) {
				continue
			}
			var builder strings.Builder
			builder.WriteString("<")
			builder.WriteString(name)
			builder.WriteString(">")
			for _, param := range params {
				builder.WriteString("<")
				builder.WriteString(param.Name)
				builder.WriteString(">")
				if isRawPreserveToolParam(name, param.Name) {
					builder.WriteString("\n")
					builder.WriteString(param.Value)
					builder.WriteString("\n")
				} else {
					builder.WriteString(html.EscapeString(param.Value))
				}
				builder.WriteString("</")
				builder.WriteString(param.Name)
				builder.WriteString(">")
			}
			builder.WriteString("</")
			builder.WriteString(name)
			builder.WriteString(">")
			toolsXML = append(toolsXML, builder.String())
			continue
		}
		tagEnd := strings.IndexByte(remaining, '>')
		if tagEnd < 0 {
			cursor = pos + 1
			continue
		}
		cursor = pos + tagEnd + 1
	}
	if len(toolsXML) == 0 {
		return content, false
	}
	joined := strings.Join(toolsXML, "\n")
	if prefix != "" {
		return prefix + "\n" + joined, true
	}
	return joined, true
}

func isRawPreserveToolParam(toolName string, paramName string) bool {
	return (toolName == "write_to_file" && paramName == "content") ||
		(toolName == "apply_diff" && (paramName == "diff" || paramName == "args")) ||
		(toolName == "ask_followup_question" && paramName == "follow_up")
}

type aiProtectedRawParam struct {
	token string
	value string
}

func listAIRawPreserveParamNames(toolName string) []string {
	candidates := []string{"content", "diff", "args", "follow_up"}
	names := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if isRawPreserveToolParam(toolName, candidate) {
			names = append(names, candidate)
		}
	}
	return names
}

// protectAIRawToolParamValues 把原始参数正文替换成占位符，避免全局协议清理误删正文中的字面标签。
func protectAIRawToolParamValues(text string) (string, []aiProtectedRawParam) {
	tokenPrefix := "\x00AI_RAW_PARAM_"
	for strings.Contains(text, tokenPrefix) {
		tokenPrefix += "_"
	}
	protected := make([]aiProtectedRawParam, 0)
	var builder strings.Builder
	writeProtected := func(value string) {
		token := fmt.Sprintf("%s%d\x00", tokenPrefix, len(protected))
		protected = append(protected, aiProtectedRawParam{token: token, value: value})
		builder.WriteString(token)
	}
	cursor := 0
	for cursor < len(text) {
		hostIndex, hostName, hostTagLen := findNextAIHostToolOpenTag(text, cursor)
		if hostIndex < 0 {
			builder.WriteString(text[cursor:])
			break
		}
		builder.WriteString(text[cursor:hostIndex])
		toolEnd := findAIHostToolSpanEnd(text, hostIndex, hostName, hostTagLen)
		rawParamNames := listAIRawPreserveParamNames(hostName)
		if len(rawParamNames) == 0 {
			builder.WriteString(text[hostIndex:toolEnd])
			cursor = toolEnd
			continue
		}
		if hostName == "ask_followup_question" {
			bodyStart := hostIndex + hostTagLen
			closeTag := "</" + hostName + ">"
			bodyEnd := toolEnd
			if strings.HasSuffix(text[hostIndex:toolEnd], closeTag) {
				bodyEnd = toolEnd - len(closeTag)
			}
			builder.WriteString(text[hostIndex:bodyStart])
			if bodyEnd > bodyStart {
				writeProtected(text[bodyStart:bodyEnd])
			}
			builder.WriteString(text[bodyEnd:toolEnd])
			cursor = toolEnd
			continue
		}
		pos := hostIndex + hostTagLen
		builder.WriteString(text[hostIndex:pos])
		for pos < toolEnd {
			nextIndex := -1
			nextName := ""
			nextOpenLen := 0
			for _, paramName := range rawParamNames {
				openTag := "<" + paramName + ">"
				if idx := strings.Index(text[pos:toolEnd], openTag); idx >= 0 {
					abs := pos + idx
					if nextIndex < 0 || abs < nextIndex {
						nextIndex = abs
						nextName = paramName
						nextOpenLen = len(openTag)
					}
				}
			}
			if nextIndex < 0 {
				builder.WriteString(text[pos:toolEnd])
				break
			}
			builder.WriteString(text[pos : nextIndex+nextOpenLen])
			valueStart := nextIndex + nextOpenLen
			closeTag := "</" + nextName + ">"
			closeIndex := strings.Index(text[valueStart:toolEnd], closeTag)
			if closeIndex < 0 {
				builder.WriteString(text[valueStart:toolEnd])
				break
			}
			valueEnd := valueStart + closeIndex
			writeProtected(text[valueStart:valueEnd])
			builder.WriteString(closeTag)
			pos = valueEnd + len(closeTag)
		}
		cursor = toolEnd
	}
	return builder.String(), protected
}

func restoreAIRawToolParamValues(text string, protected []aiProtectedRawParam) string {
	for _, item := range protected {
		text = strings.ReplaceAll(text, item.token, item.value)
	}
	return text
}

func stripOuterToolParamNewlines(value string) string {
	return strings.TrimSuffix(strings.TrimPrefix(value, "\n"), "\n")
}

func skipAIToolXMLWhitespace(value string, startIndex int) int {
	cursor := startIndex
	for cursor < len(value) {
		switch value[cursor] {
		case ' ', '\t', '\r', '\n':
			cursor++
		default:
			return cursor
		}
	}
	return cursor
}

func buildAIToolTagCandidates() []aiToolTagCandidate {
	candidates := make([]aiToolTagCandidate, 0, len(aiSupportedToolNames))
	for _, toolName := range aiSupportedToolNames {
		candidates = append(candidates, aiToolTagCandidate{
			Name:       toolName,
			OpeningTag: fmt.Sprintf("<%s>", toolName),
			ClosingTag: fmt.Sprintf("</%s>", toolName),
		})
	}
	return candidates
}

func buildAIToolParamTagCandidates() []aiToolParamTagCandidate {
	candidates := make([]aiToolParamTagCandidate, 0, len(aiSupportedToolParamNames))
	for _, paramName := range aiSupportedToolParamNames {
		candidates = append(candidates, aiToolParamTagCandidate{
			ParamName:  paramName,
			OpeningTag: fmt.Sprintf("<%s>", paramName),
			ClosingTag: fmt.Sprintf("</%s>", paramName),
		})
	}
	return candidates
}

func findAIImplicitToolParamBoundary(xmlContent string, startIndex int, toolClosingTag string, paramCandidates []aiToolParamTagCandidate) int {
	nextBoundary := len(xmlContent)
	if closingIndex := strings.Index(xmlContent[startIndex:], toolClosingTag); closingIndex != -1 {
		nextBoundary = startIndex + closingIndex
	}
	for _, paramCandidate := range paramCandidates {
		if openingIndex := strings.Index(xmlContent[startIndex:], paramCandidate.OpeningTag); openingIndex != -1 {
			candidateIndex := startIndex + openingIndex
			if candidateIndex < nextBoundary {
				nextBoundary = candidateIndex
			}
		}
	}
	return nextBoundary
}

func parseAINextToolUseFromXML(xmlContent string, startIndex int) (aiParsedToolUse, int, bool) {
	cursor := skipAIToolXMLWhitespace(xmlContent, startIndex)
	toolCandidates := buildAIToolTagCandidates()
	paramCandidates := buildAIToolParamTagCandidates()

	for _, candidate := range toolCandidates {
		if !strings.HasPrefix(xmlContent[cursor:], candidate.OpeningTag) {
			continue
		}

		tool := aiParsedToolUse{
			Name:   candidate.Name,
			Params: map[string]string{},
		}
		toolStartIndex := cursor
		cursor += len(candidate.OpeningTag)
		if candidate.Name == "ask_followup_question" {
			closingIndex := strings.Index(xmlContent[cursor:], candidate.ClosingTag)
			if closingIndex == -1 {
				return aiParsedToolUse{}, 0, false
			}
			tool.Params["follow_up"] = strings.TrimSpace(stripOuterToolParamNewlines(xmlContent[cursor : cursor+closingIndex]))
			tool.RawXML = xmlContent[toolStartIndex : cursor+closingIndex+len(candidate.ClosingTag)]
			tool.StartIndex = toolStartIndex
			tool.EndIndex = cursor + closingIndex + len(candidate.ClosingTag)
			return tool, tool.EndIndex, true
		}
		currentParamName := ""
		currentParamValueStart := 0
		currentParamClosingTag := ""

		for cursor < len(xmlContent) {
			if currentParamName != "" {
				closingIndex := strings.Index(xmlContent[cursor:], currentParamClosingTag)
				if closingIndex == -1 {
					paramValueEnd := findAIImplicitToolParamBoundary(xmlContent, cursor, candidate.ClosingTag, paramCandidates)
					paramValue := xmlContent[currentParamValueStart:paramValueEnd]
					if isRawPreserveToolParam(tool.Name, currentParamName) {
						tool.Params[currentParamName] = stripOuterToolParamNewlines(paramValue)
					} else {
						tool.Params[currentParamName] = normalizeAINonRawToolParamValue(paramValue)
					}
					cursor = paramValueEnd
					currentParamName = ""
					currentParamClosingTag = ""
					continue
				}
				paramValueEnd := cursor + closingIndex
				paramValue := xmlContent[currentParamValueStart:paramValueEnd]
				if isRawPreserveToolParam(tool.Name, currentParamName) {
					tool.Params[currentParamName] = stripOuterToolParamNewlines(paramValue)
				} else {
					tool.Params[currentParamName] = normalizeAINonRawToolParamValue(paramValue)
				}
				cursor = paramValueEnd + len(currentParamClosingTag)
				currentParamName = ""
				currentParamClosingTag = ""
				continue
			}

			if strings.HasPrefix(xmlContent[cursor:], candidate.ClosingTag) {
				tool.RawXML = xmlContent[toolStartIndex : cursor+len(candidate.ClosingTag)]
				tool.StartIndex = toolStartIndex
				tool.EndIndex = cursor + len(candidate.ClosingTag)
				return tool, cursor + len(candidate.ClosingTag), true
			}

			matchedParam := false
			for _, paramCandidate := range paramCandidates {
				if strings.HasPrefix(xmlContent[cursor:], paramCandidate.OpeningTag) {
					currentParamName = paramCandidate.ParamName
					cursor += len(paramCandidate.OpeningTag)
					currentParamValueStart = cursor
					currentParamClosingTag = paramCandidate.ClosingTag
					matchedParam = true
					break
				}
				if selfClosingLength, ok := matchAISelfClosingToolParam(xmlContent[cursor:], paramCandidate.ParamName); ok {
					// 显式空参数(<terminal_id/>)必须记录下来,否则会被当作未知标签静默忽略。
					tool.Params[paramCandidate.ParamName] = ""
					cursor += selfClosingLength
					matchedParam = true
					break
				}
			}
			if matchedParam {
				continue
			}

			cursor++
		}

		tool.RawXML = xmlContent[toolStartIndex:cursor]
		tool.StartIndex = toolStartIndex
		tool.EndIndex = cursor
		return tool, cursor, true
	}

	return aiParsedToolUse{}, 0, false
}

// matchAISelfClosingToolParam 识别 <name/> 与 <name /> 形式的显式空参数。
func matchAISelfClosingToolParam(content string, paramName string) (int, bool) {
	for _, suffix := range []string{"/>", " />"} {
		tag := "<" + paramName + suffix
		if strings.HasPrefix(content, tag) {
			return len(tag), true
		}
	}
	return 0, false
}

func parseToolUsesFromXML(xmlContent string) []aiParsedToolUse {
	parsedUses := make([]aiParsedToolUse, 0)
	for cursor := 0; cursor < len(xmlContent); {
		tool, nextCursor, ok := parseAINextToolUseFromXML(xmlContent, cursor)
		if ok && nextCursor > cursor {
			parsedUses = append(parsedUses, tool)
			cursor = nextCursor
			continue
		}
		cursor++
	}
	return parsedUses
}

func stripParsedToolUsesFromText(content string, tools []aiParsedToolUse) string {
	stripped := content
	for _, tool := range tools {
		if strings.TrimSpace(tool.RawXML) == "" {
			continue
		}
		stripped = strings.Replace(stripped, tool.RawXML, "", 1)
	}
	return strings.TrimSpace(stripped)
}

func fixAIBareToolOpenTags(content string) string {
	if aiBareToolOpenTagPattern == nil || !strings.Contains(content, ">") {
		return content
	}
	// match groups: (indent)(name)>  → indent + "<" + name + ">"
	return aiBareToolOpenTagPattern.ReplaceAllString(content, `${1}<${2}>`)
}

// sanitizeAIAssistantToolProtocolText repairs common model slips so valid tool XML can parse.
// It does not invent tools; empty / non-tool text stays non-tool.
func sanitizeAIAssistantToolProtocolText(content string) string {
	text := strings.TrimSpace(content)
	if text == "" {
		return ""
	}
	// 部分模型(如 DeepSeek)会把原生工具调用以 DSML 标记泄漏进正文。先尝试把完整的
	// DSML invoke 转成宿主 XML 工具标签；转换失败时(残缺块、只剩闭合标签、参数丢失)
	// 直接丢弃标记及其之后的整块内容,只保留标记之前的正文。若标记之前也没有正文,就返回空,
	// 交给调用方的空响应重试去重新生成。
	if normalized, ok := normalizeAIDeepSeekDSMLToolCalls(text); ok {
		text = normalized
	}
	if index := findTopLevelAIDeepSeekDSMLMarkerIndex(text); index >= 0 {
		cutIndex := index
		// 标记前的 '<'(以及可能的 '/')属于同一个标签,必须一起丢弃,
		// 否则会剩下一个孤立的尖括号,又变成被包成假答复的垃圾文本。
		if openIndex := strings.LastIndex(text[:cutIndex], "<"); openIndex >= 0 {
			cutIndex = openIndex
		}
		text = strings.TrimSpace(text[:cutIndex])
		if text == "" {
			return ""
		}
	}
	protectedText, protectedRawParams := protectAIRawToolParamValues(text)
	protectedText = aiToolProtocolStreamJunkPattern.ReplaceAllString(protectedText, "")
	protectedText = aiToolProtocolWrapperTagPattern.ReplaceAllString(protectedText, "")
	protectedText = fixAIBareToolOpenTags(protectedText)
	protectedText = aiToolProtocolWrapperTagPattern.ReplaceAllString(protectedText, "")
	protectedText = aiToolProtocolStreamJunkPattern.ReplaceAllString(protectedText, "")
	return strings.TrimSpace(restoreAIRawToolParamValues(protectedText, protectedRawParams))
}

func containsAINonToolXMLMarkup(content string) bool {
	return aiGenericXMLTagPattern.MatchString(strings.TrimSpace(content))
}

func containsAIRecognizedToolTag(content string) bool {
	trimmedContent := strings.TrimSpace(content)
	if trimmedContent == "" {
		return false
	}
	for _, candidate := range buildAIToolTagCandidates() {
		if strings.Contains(trimmedContent, candidate.OpeningTag) || strings.Contains(trimmedContent, candidate.ClosingTag) {
			return true
		}
	}
	return false
}

// isAIAssistantToolProtocolIgnorableRemainder allows prose / already-stripped wrappers
// when at least one tool already parsed successfully. Still rejects leftover tool tags
// (malformed extra calls) so the model gets a protocol retry for those.
func isAIAssistantToolProtocolIgnorableRemainder(remaining string) bool {
	cleaned := sanitizeAIAssistantToolProtocolText(remaining)
	if cleaned == "" {
		return true
	}
	if containsAIRecognizedToolTag(cleaned) {
		return false
	}
	return true
}

func parseAssistantToolUses(content string) ([]aiParsedToolUse, error) {
	tools, _, err := parseAssistantToolUsesWithDuplicateCount(content)
	return tools, err
}

func parseAssistantToolUsesWithDuplicateCount(content string) ([]aiParsedToolUse, int, error) {
	trimmedContent := sanitizeAIAssistantToolProtocolText(content)
	if trimmedContent == "" {
		return nil, 0, fmt.Errorf("assistant response did not contain any tool calls")
	}
	allParsedTools := parseToolUsesFromXML(trimmedContent)
	parsedTools, duplicateToolCount := dedupeParsedToolUsesWithCount(allParsedTools)
	if len(parsedTools) == 0 {
		return nil, 0, fmt.Errorf("assistant response did not contain any recognized tool calls")
	}
	remainingText := stripParsedToolUsesFromText(trimmedContent, allParsedTools)
	remainingText = stripDuplicateParsedToolClosingTags(remainingText, parsedTools)
	if remainingText != "" && !isAIAssistantToolProtocolIgnorableRemainder(remainingText) {
		return nil, duplicateToolCount, fmt.Errorf("assistant response must contain only direct tool calls with no extra text or XML container")
	}
	if err := validateAIStandaloneOnlyBatchTools(parsedTools); err != nil {
		return nil, duplicateToolCount, err
	}
	return parsedTools, duplicateToolCount, nil
}

// stripDuplicateParsedToolClosingTags 忽略已成功解析工具后多出来的同工具闭合标签，
// 例如模型在 </apply_diff> 后又重复输出一个 </apply_diff>；其他工具的孤立闭合标签仍交给协议重试。
func stripDuplicateParsedToolClosingTags(remaining string, tools []aiParsedToolUse) string {
	if remaining == "" || len(tools) == 0 {
		return remaining
	}
	cleaned := remaining
	for _, tool := range tools {
		name := strings.TrimSpace(tool.Name)
		if name == "" {
			continue
		}
		cleaned = strings.ReplaceAll(cleaned, fmt.Sprintf("</%s>", name), "")
	}
	return strings.TrimSpace(cleaned)
}

func isAIStandaloneOnlyBatchTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "ask_followup_question", "attempt_completion", aiThemeToolName:
		return true
	default:
		return false
	}
}

// validateAIStandaloneOnlyBatchTools 只在整批都是独占工具且多于一个时报协议错误。
// 混合批次(独占工具 + 普通工具)不再整批作废, 由 filterAIStandaloneOnlyBatchTools 在执行层剔除独占工具。
func validateAIStandaloneOnlyBatchTools(tools []aiParsedToolUse) error {
	if len(tools) <= 1 {
		return nil
	}
	standaloneToolCount := 0
	for _, tool := range tools {
		if isAIStandaloneOnlyBatchTool(tool.Name) {
			standaloneToolCount++
		}
	}
	if standaloneToolCount != len(tools) {
		return nil
	}
	return fmt.Errorf("%s must be the only tool call in the reply", strings.TrimSpace(tools[0].Name))
}

// filterAIStandaloneOnlyBatchTools 仅过滤执行列表, 不改写 assistant 原文与 API 历史,
// 因此下一轮请求前缀与提示缓存亲和性不受影响。
func filterAIStandaloneOnlyBatchTools(tools []aiParsedToolUse) ([]aiParsedToolUse, []string) {
	if len(tools) <= 1 {
		return tools, nil
	}
	filteredTools := make([]aiParsedToolUse, 0, len(tools))
	skippedToolNames := make([]string, 0, len(tools))
	for _, tool := range tools {
		if isAIStandaloneOnlyBatchTool(tool.Name) {
			skippedToolNames = append(skippedToolNames, strings.TrimSpace(tool.Name))
			continue
		}
		filteredTools = append(filteredTools, tool)
	}
	if len(filteredTools) == 0 {
		return tools, nil
	}
	return filteredTools, skippedToolNames
}

// rebuildAIAssistantToolOnlyContent keeps only successfully parsed tool XML.
// Used when replaying history so old wrapper/prose slips do not re-poison the model.
func rebuildAIAssistantToolOnlyContent(content string) string {
	tools, err := parseAssistantToolUses(content)
	if err != nil || len(tools) == 0 {
		return sanitizeAIAssistantToolProtocolText(content)
	}
	parts := make([]string, 0, len(tools))
	for _, tool := range tools {
		raw := strings.TrimSpace(tool.RawXML)
		if raw == "" {
			continue
		}
		parts = append(parts, raw)
	}
	if len(parts) == 0 {
		return sanitizeAIAssistantToolProtocolText(content)
	}
	return strings.Join(parts, "\n")
}

// purgeAIProtocolRetryNoiseFromMessages rewrites assistant history to clean tool XML so
// prior protocol failures do not loop.
//
// Protocol-retry user prompts are kept: they are permanent history like any other user
// message, which also keeps the request prefix stable for prompt caching.
func purgeAIProtocolRetryNoiseFromMessages(messages []AIChatRequestMessage) []AIChatRequestMessage {
	if len(messages) == 0 {
		return messages
	}
	cleaned := make([]AIChatRequestMessage, 0, len(messages))
	for _, message := range messages {
		role := strings.ToLower(strings.TrimSpace(message.Role))
		content := strings.TrimSpace(message.Content)
		if role == "assistant" {
			rewritten := rebuildAIAssistantToolOnlyContent(content)
			if rewritten == "" {
				continue
			}
			if rewritten != content {
				// 文本被改写后与紧凑回放的内容块不再一致, 丢弃元数据让这条消息降级为纯文本,
				// 避免用旧文本重建出与本地记录不符的原生 item。
				message.ContentBlocks = nil
				message.CacheObjects = nil
			}
			content = rewritten
			message.Content = content
		}
		cleaned = append(cleaned, message)
	}
	return cleaned
}

func buildInvalidToolProtocolRetryMessage(detail string) string {
	trimmedDetail := strings.TrimSpace(detail)
	if trimmedDetail == "" {
		trimmedDetail = "assistant response violated the XML tool protocol"
	}
	return strings.TrimSpace(fmt.Sprintf(`[ERROR] Invalid tool protocol in your previous response: %s

Your next reply must be a minimal valid tool reply.
Output direct tool tags only, with no extra XML wrapper or container.
All opened tool tags and parameter tags must be properly closed.
For example: <attempt_completion><result>...</result></attempt_completion>
If you use the completion tool, it must be the only tool call.
If you use the follow-up tool, it must be the only tool call.
Do not add explanation or recovery commentary outside the tool reply.
Output the tool reply and stop.`, trimmedDetail))
}

func buildAIDuplicateToolProtocolConflictMessage(duplicateToolCount int) string {
	if duplicateToolCount <= 0 {
		return ""
	}
	envelopeLabel := "duplicate top-level tool XML element was"
	if duplicateToolCount != 1 {
		envelopeLabel = "duplicate top-level tool XML elements were"
	}
	return strings.TrimSpace(fmt.Sprintf(`[SYSTEM_TOOL_PROTOCOL_CONFLICT]
The current host uses direct XML tool calls as its only authoritative tool protocol. %d %s detected in the same assistant response because the complete RawXML string was exactly identical to an earlier tool call. Later duplicate tool call(s) were ignored; the first occurrence was retained.
This indicates a protocol compatibility conflict between the current host XML protocol and an additional provider or model response protocol. Do not repeat the ignored tool call(s). Do not emit native tool_calls/function calling, commentary/final_answer copies, extra XML containers, or duplicate XML tool tags. Continue with one direct XML tool tag per logical tool call.`, duplicateToolCount, envelopeLabel))
}

func (a *Service) emitAIDuplicateToolProtocolConflictMessage(requestID string, duplicateToolCount int) AIChatRequestMessage {
	content := buildAIDuplicateToolProtocolConflictMessage(duplicateToolCount)
	if content == "" {
		return AIChatRequestMessage{}
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "api_message_append",
		"requestId": requestID,
		"message": map[string]interface{}{
			"messageId": fmt.Sprintf("api-tool-protocol-conflict-%d", time.Now().UnixNano()),
			"role":      "user",
			"content":   content,
			"ts":        time.Now().UnixMilli(),
		},
	})
	return AIChatRequestMessage{Role: "user", Content: content}
}

func buildAIStandaloneToolSkippedMessage(skippedToolNames []string) string {
	normalizedToolNames := make([]string, 0, len(skippedToolNames))
	for _, name := range skippedToolNames {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			normalizedToolNames = append(normalizedToolNames, trimmed)
		}
	}
	if len(normalizedToolNames) == 0 {
		return ""
	}
	toolLabel := "tool"
	pronounLabel := "it"
	if len(normalizedToolNames) != 1 {
		toolLabel = "tools"
		pronounLabel = "them"
	}
	return strings.TrimSpace(fmt.Sprintf(`[SYSTEM_TOOL_PROTOCOL_CONFLICT]
The following standalone-only %s appeared alongside other tool calls in the same assistant response and was skipped: %s. A standalone-only tool must be the only tool call in the reply.
The remaining tool calls in that response were executed normally, and their results follow the current host protocol. Do not repeat the executed tool calls. If you still need the skipped %s, call %s alone in a separate reply with no other tool call.`, toolLabel, strings.Join(normalizedToolNames, ", "), toolLabel, pronounLabel))
}

func (a *Service) emitAIStandaloneToolSkippedMessage(requestID string, skippedToolNames []string) AIChatRequestMessage {
	content := buildAIStandaloneToolSkippedMessage(skippedToolNames)
	if content == "" {
		return AIChatRequestMessage{}
	}
	a.emitAIChatEvent(map[string]interface{}{
		"kind":      "api_message_append",
		"requestId": requestID,
		"message": map[string]interface{}{
			"messageId": fmt.Sprintf("api-standalone-tool-skipped-%d", time.Now().UnixNano()),
			"role":      "user",
			"content":   content,
			"ts":        time.Now().UnixMilli(),
		},
	})
	return AIChatRequestMessage{Role: "user", Content: content}
}

func buildParsedToolUseDedupeKey(tool aiParsedToolUse) string {
	return tool.RawXML
}

func dedupeParsedToolUsesWithCount(tools []aiParsedToolUse) ([]aiParsedToolUse, int) {
	if len(tools) <= 1 {
		return tools, 0
	}
	seen := make(map[string]struct{}, len(tools))
	deduped := make([]aiParsedToolUse, 0, len(tools))
	duplicateToolCount := 0
	for _, tool := range tools {
		key := buildParsedToolUseDedupeKey(tool)
		if key == "" {
			deduped = append(deduped, tool)
			continue
		}
		if _, exists := seen[key]; exists {
			duplicateToolCount++
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, tool)
	}
	return deduped, duplicateToolCount
}

func stripAssistantToolXML(content string) string {
	trimmedContent := sanitizeAIAssistantToolProtocolText(content)
	if trimmedContent == "" {
		return ""
	}
	parsedTools := parseToolUsesFromXML(trimmedContent)
	if len(parsedTools) == 0 {
		return trimmedContent
	}
	return stripParsedToolUsesFromText(trimmedContent, parsedTools)
}

func normalizeAINonRawToolParamValue(value string) string {
	trimmedValue := strings.TrimSpace(value)
	if trimmedValue == "" {
		return ""
	}
	return html.UnescapeString(trimmedValue)
}

func buildAIAttemptCompletionToolText(resultText string) string {
	return strings.TrimSpace(fmt.Sprintf("<attempt_completion>\n<result>%s</result>\n</attempt_completion>", html.EscapeString(resultText)))
}

func replaceAILatestAssistantMessageContent(messages []AIChatRequestMessage, content string) []AIChatRequestMessage {
	if len(messages) == 0 {
		return messages
	}
	cloned := append([]AIChatRequestMessage{}, messages...)
	for index := len(cloned) - 1; index >= 0; index-- {
		if strings.ToLower(strings.TrimSpace(cloned[index].Role)) != "assistant" {
			continue
		}
		if strings.TrimSpace(cloned[index].Content) != strings.TrimSpace(content) {
			// 同上: 改写文本后必须丢弃紧凑回放元数据, 否则内容块与元数据错位。
			cloned[index].ContentBlocks = nil
			cloned[index].CacheObjects = nil
		}
		cloned[index].Content = content
		return cloned
	}
	return append(cloned, AIChatRequestMessage{
		Role:    "assistant",
		Content: content,
	})
}

func normalizeAIAssistantRoundResultForToolProtocol(roundResult aiChatRoundResult) aiChatRoundResult {
	trimmedText := sanitizeAIAssistantToolProtocolText(roundResult.Text)
	if trimmedText == "" {
		return roundResult
	}
	// Prefer sanitized text when it actually exposes parseable tools (wrapper/bare-tag repairs).
	if sanitizedTools := parseToolUsesFromXML(trimmedText); len(sanitizedTools) > 0 {
		if trimmedText != strings.TrimSpace(roundResult.Text) {
			roundResult.Text = trimmedText
			if len(roundResult.NextRequestMessages) > 0 {
				roundResult.NextRequestMessages = replaceAILatestAssistantMessageContent(roundResult.NextRequestMessages, trimmedText)
			}
		}
		return roundResult
	}
	if containsAIRecognizedToolTag(trimmedText) || containsAINonToolXMLMarkup(trimmedText) {
		if trimmedText != strings.TrimSpace(roundResult.Text) {
			roundResult.Text = trimmedText
			if len(roundResult.NextRequestMessages) > 0 {
				roundResult.NextRequestMessages = replaceAILatestAssistantMessageContent(roundResult.NextRequestMessages, trimmedText)
			}
		}
		return roundResult
	}
	wrappedText := buildAIAttemptCompletionToolText(trimmedText)
	roundResult.Text = wrappedText
	if len(roundResult.NextRequestMessages) > 0 {
		roundResult.NextRequestMessages = replaceAILatestAssistantMessageContent(roundResult.NextRequestMessages, wrappedText)
	}
	return roundResult
}
