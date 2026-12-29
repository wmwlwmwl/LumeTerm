package ai

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

func normalizeAICommandList(values []string) []string {
	if values == nil {
		return []string{}
	}
	normalized := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		trimmed := strings.ToLower(strings.TrimSpace(value))
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		normalized = append(normalized, trimmed)
	}
	return normalized
}

func findLongestAICommandPatternMatch(command string, patterns []string) string {
	if command == "" || len(patterns) == 0 {
		return ""
	}
	trimmedCommand := strings.ToLower(strings.TrimSpace(command))
	if trimmedCommand == "" {
		return ""
	}
	longestMatch := ""
	for _, pattern := range patterns {
		lowerPattern := strings.ToLower(strings.TrimSpace(pattern))
		if lowerPattern == "" {
			continue
		}
		if strings.HasPrefix(trimmedCommand, lowerPattern) {
			if longestMatch == "" || aiJSStringLength(lowerPattern) > aiJSStringLength(longestMatch) {
				longestMatch = lowerPattern
			}
		}
	}
	return longestMatch
}

func containsAIDangerousSubstitution(source string) bool {
	return aiDangerousParameterExpansionPattern.MatchString(source) ||
		aiParameterAssignmentWithOctalEscapesPattern.MatchString(source) ||
		aiParameterAssignmentWithHexEscapesPattern.MatchString(source) ||
		aiParameterAssignmentWithUnicodeEscapesPattern.MatchString(source) ||
		aiIndirectExpansionPattern.MatchString(source) ||
		aiHereStringWithSubstitutionPattern.MatchString(source) ||
		aiZshProcessSubstitutionPattern.MatchString(source) ||
		aiZshGlobQualifierPattern.MatchString(source)
}

func replaceAIPatternWithPlaceholders(input string, pattern *regexp.Regexp, placeholderPrefix string, values *[]string) string {
	return pattern.ReplaceAllStringFunc(input, func(match string) string {
		*values = append(*values, match)
		return fmt.Sprintf("__%s_%d__", placeholderPrefix, len(*values)-1)
	})
}

func scanAIQuotedSegment(input string, start int, quoteByte byte) (int, bool) {
	if start < 0 || start >= len(input) || input[start] != quoteByte {
		return 0, false
	}
	for i := start + 1; i < len(input); i++ {
		if quoteByte == '"' && input[i] == '\\' && i+1 < len(input) {
			i++
			continue
		}
		if input[i] == quoteByte {
			return i + 1, true
		}
	}
	return 0, false
}

func scanAIDoubleQuotedSegment(input string, start int) (int, bool) {
	return scanAIQuotedSegment(input, start, '"')
}

func scanAISingleQuotedSegment(input string, start int) (int, bool) {
	return scanAIQuotedSegment(input, start, '\'')
}

func scanAIParameterExpansionSegment(input string, start int) (int, bool) {
	if !strings.HasPrefix(input[start:], "${") {
		return 0, false
	}
	if endOffset := strings.IndexByte(input[start+2:], '}'); endOffset != -1 {
		return start + 3 + endOffset, true
	}
	return 0, false
}

func scanAIArithmeticBracketSegment(input string, start int) (int, bool) {
	if !strings.HasPrefix(input[start:], "$[") {
		return 0, false
	}
	if endOffset := strings.IndexByte(input[start+2:], ']'); endOffset != -1 {
		return start + 3 + endOffset, true
	}
	return 0, false
}

func scanAIBalancedParenSegment(input string, start int, prefix string) (int, bool) {
	if !strings.HasPrefix(input[start:], prefix) {
		return 0, false
	}
	depth := 1
	inSingleQuote := false
	inDoubleQuote := false
	inBacktick := false
	escaped := false
	for i := start + len(prefix); i < len(input); i++ {
		ch := input[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingleQuote {
			if ch == '\'' {
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inDoubleQuote = false
			}
			continue
		}
		if inBacktick {
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '`' {
				inBacktick = false
			}
			continue
		}

		switch ch {
		case '\'':
			inSingleQuote = true
		case '"':
			inDoubleQuote = true
		case '`':
			inBacktick = true
		case '\\':
			escaped = true
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return 0, false
}

func scanAIArithmeticDoubleParenSegment(input string, start int) (int, bool) {
	if !strings.HasPrefix(input[start:], "$((") {
		return 0, false
	}
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBacktick := false
	escaped := false
	for i := start + 3; i < len(input); i++ {
		ch := input[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingleQuote {
			if ch == '\'' {
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inDoubleQuote = false
			}
			continue
		}
		if inBacktick {
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '`' {
				inBacktick = false
			}
			continue
		}

		switch ch {
		case '\'':
			inSingleQuote = true
		case '"':
			inDoubleQuote = true
		case '`':
			inBacktick = true
		case '\\':
			escaped = true
		case '(':
			depth++
		case ')':
			if depth == 0 {
				if i+1 < len(input) && input[i+1] == ')' {
					return i + 2, true
				}
			} else {
				depth--
			}
		}
	}
	return 0, false
}

func scanAIBacktickSegment(input string, start int) (int, bool) {
	if start < 0 || start >= len(input) || input[start] != '`' {
		return 0, false
	}
	escaped := false
	for i := start + 1; i < len(input); i++ {
		if escaped {
			escaped = false
			continue
		}
		if input[i] == '\\' {
			escaped = true
			continue
		}
		if input[i] == '`' {
			return i + 1, true
		}
	}
	return 0, false
}

func replaceAIScannedSegments(input string, placeholderPrefix string, values *[]string, scanner func(string, int) (int, bool)) string {
	var builder strings.Builder
	for i := 0; i < len(input); {
		if end, ok := scanner(input, i); ok && end > i {
			*values = append(*values, input[i:end])
			builder.WriteString(fmt.Sprintf("__%s_%d__", placeholderPrefix, len(*values)-1))
			i = end
			continue
		}
		builder.WriteByte(input[i])
		i++
	}
	return builder.String()
}

func replaceAIProcessSubstitutionSegments(input string, subshells *[]string) string {
	var builder strings.Builder
	for i := 0; i < len(input); {
		if strings.HasPrefix(input[i:], "<(") || strings.HasPrefix(input[i:], ">(") {
			if end, ok := scanAIBalancedParenSegment(input, i, input[i:i+2]); ok {
				*subshells = append(*subshells, strings.TrimSpace(input[i+2:end-1]))
				builder.WriteString(fmt.Sprintf("__SUBSH_%d__", len(*subshells)-1))
				i = end
				continue
			}
		}
		builder.WriteByte(input[i])
		i++
	}
	return builder.String()
}

func replaceAISubshellSegments(input string, subshells *[]string) string {
	var builder strings.Builder
	for i := 0; i < len(input); {
		if strings.HasPrefix(input[i:], "$(") {
			if end, ok := scanAIBalancedParenSegment(input, i, "$("); ok {
				*subshells = append(*subshells, strings.TrimSpace(input[i+2:end-1]))
				builder.WriteString(fmt.Sprintf("__SUBSH_%d__", len(*subshells)-1))
				i = end
				continue
			}
		}
		if input[i] == '`' {
			if end, ok := scanAIBacktickSegment(input, i); ok {
				*subshells = append(*subshells, strings.TrimSpace(input[i+1:end-1]))
				builder.WriteString(fmt.Sprintf("__SUBSH_%d__", len(*subshells)-1))
				i = end
				continue
			}
		}
		builder.WriteByte(input[i])
		i++
	}
	return builder.String()
}

func restoreAIPlaceholderValues(input string, placeholderPrefix string, values []string) string {
	restored := input
	for index, value := range values {
		restored = strings.ReplaceAll(restored, fmt.Sprintf("__%s_%d__", placeholderPrefix, index), value)
	}
	return restored
}

func restoreAICommandPlaceholders(command string, quotes []string, redirections []string, arithmeticExpressions []string, parameterExpansions []string, variables []string, subshells []string) string {
	restored := command
	restored = restoreAIPlaceholderValues(restored, "QUOTE", quotes)
	restored = restoreAIPlaceholderValues(restored, "REDIR", redirections)
	restored = restoreAIPlaceholderValues(restored, "ARITH", arithmeticExpressions)
	restored = restoreAIPlaceholderValues(restored, "PARAM", parameterExpansions)
	restored = restoreAIPlaceholderValues(restored, "VAR", variables)
	restored = restoreAIPlaceholderValues(restored, "SUBSH", subshells)
	return restored
}

func tokenizeAICommandLine(command string) []string {
	tokens := make([]string, 0)
	var current strings.Builder
	flushCurrent := func() {
		if current.Len() == 0 {
			return
		}
		tokens = append(tokens, current.String())
		current.Reset()
	}

	for i := 0; i < len(command); i++ {
		ch := command[i]
		if ch == ' ' || ch == '\t' {
			flushCurrent()
			continue
		}
		if i+1 < len(command) {
			pair := command[i : i+2]
			if pair == "&&" || pair == "||" {
				flushCurrent()
				tokens = append(tokens, pair)
				i++
				continue
			}
		}
		if ch == ';' || ch == '|' || ch == '&' {
			flushCurrent()
			tokens = append(tokens, string(ch))
			continue
		}
		current.WriteByte(ch)
	}

	flushCurrent()
	return tokens
}

func parseAICommandLine(command string) []string {
	if strings.TrimSpace(command) == "" {
		return []string{}
	}

	redirections := make([]string, 0)
	subshells := make([]string, 0)
	quotes := make([]string, 0)
	arithmeticExpressions := make([]string, 0)
	variables := make([]string, 0)
	parameterExpansions := make([]string, 0)

	processedCommand := replaceAIPatternWithPlaceholders(command, aiRedirectionPattern, "REDIR", &redirections)
	processedCommand = replaceAIScannedSegments(processedCommand, "ARITH", &arithmeticExpressions, scanAIArithmeticDoubleParenSegment)
	processedCommand = replaceAIScannedSegments(processedCommand, "ARITH", &arithmeticExpressions, scanAIArithmeticBracketSegment)
	processedCommand = replaceAIScannedSegments(processedCommand, "PARAM", &parameterExpansions, scanAIParameterExpansionSegment)
	processedCommand = replaceAIProcessSubstitutionSegments(processedCommand, &subshells)
	processedCommand = replaceAIPatternWithPlaceholders(processedCommand, aiSimpleVariablePattern, "VAR", &variables)
	processedCommand = replaceAIPatternWithPlaceholders(processedCommand, aiSpecialVariablePattern, "VAR", &variables)
	processedCommand = replaceAISubshellSegments(processedCommand, &subshells)
	processedCommand = replaceAIScannedSegments(processedCommand, "QUOTE", &quotes, scanAIDoubleQuotedSegment)
	processedCommand = replaceAIScannedSegments(processedCommand, "QUOTE", &quotes, scanAISingleQuotedSegment)

	tokens := tokenizeAICommandLine(processedCommand)
	commands := make([]string, 0)
	currentCommand := make([]string, 0)

	flushCommand := func() {
		if len(currentCommand) == 0 {
			return
		}
		commands = append(commands, strings.Join(currentCommand, " "))
		currentCommand = currentCommand[:0]
	}

	for _, token := range tokens {
		switch token {
		case "&&", "||", ";", "|", "&":
			flushCommand()
		default:
			subshellMatch := aiSubshellPlaceholderPattern.FindStringSubmatch(token)
			if len(subshellMatch) == 2 {
				flushCommand()
				index, err := strconv.Atoi(subshellMatch[1])
				if err == nil && index >= 0 && index < len(subshells) {
					commands = append(commands, subshells[index])
				}
				continue
			}
			currentCommand = append(currentCommand, token)
		}
	}
	flushCommand()

	restored := make([]string, 0, len(commands))
	for _, item := range commands {
		commandText := strings.TrimSpace(restoreAICommandPlaceholders(item, quotes, redirections, arithmeticExpressions, parameterExpansions, variables, subshells))
		if commandText == "" {
			continue
		}
		restored = append(restored, commandText)
	}
	return restored
}

func parseAICommand(command string) []string {
	if strings.TrimSpace(command) == "" {
		return []string{}
	}

	lines := strings.FieldsFunc(command, func(r rune) bool {
		return r == '\r' || r == '\n'
	})

	commands := make([]string, 0)
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		commands = append(commands, parseAICommandLine(line)...)
	}
	return commands
}

func stripFirstAIRedirection(command string) string {
	match := aiRedirectionPattern.FindStringIndex(command)
	if match == nil {
		return command
	}
	return command[:match[0]] + command[match[1]:]
}

func getAISingleCommandDecision(command string, allowedCommands []string, deniedCommands []string, allowAll bool) aiApprovalDecision {
	if command == "" {
		return aiApprovalDecisionAutoApprove
	}

	longestAllowedMatch := findLongestAICommandPatternMatch(command, allowedCommands)
	longestDeniedMatch := findLongestAICommandPatternMatch(command, deniedCommands)
	if allowAll {
		if longestDeniedMatch != "" {
			return aiApprovalDecisionAutoDeny
		}
		return aiApprovalDecisionAutoApprove
	}

	if longestAllowedMatch != "" && longestDeniedMatch == "" {
		return aiApprovalDecisionAutoApprove
	}
	if longestAllowedMatch == "" && longestDeniedMatch != "" {
		return aiApprovalDecisionAutoDeny
	}
	if longestAllowedMatch != "" && longestDeniedMatch != "" {
		if aiJSStringLength(longestAllowedMatch) > aiJSStringLength(longestDeniedMatch) {
			return aiApprovalDecisionAutoApprove
		}
		return aiApprovalDecisionAutoDeny
	}
	return aiApprovalDecisionAskUser
}

func getAICommandDecision(command string, allowedCommands []string, deniedCommands []string, allowAll bool) aiApprovalDecision {
	if strings.TrimSpace(command) == "" {
		return aiApprovalDecisionAutoApprove
	}

	subCommands := parseAICommand(command)
	decisions := make([]aiApprovalDecision, 0, len(subCommands))
	for _, subCommand := range subCommands {
		commandWithoutRedirection := strings.TrimSpace(stripFirstAIRedirection(subCommand))
		decisions = append(decisions, getAISingleCommandDecision(commandWithoutRedirection, allowedCommands, deniedCommands, allowAll))
	}

	for _, decision := range decisions {
		if decision == aiApprovalDecisionAutoDeny {
			return aiApprovalDecisionAutoDeny
		}
	}

	if containsAIDangerousSubstitution(command) {
		return aiApprovalDecisionAskUser
	}

	if len(decisions) == 0 {
		return aiApprovalDecisionAutoApprove
	}

	for _, decision := range decisions {
		if decision != aiApprovalDecisionAutoApprove {
			return aiApprovalDecisionAskUser
		}
	}
	return aiApprovalDecisionAutoApprove
}

func getAIExecuteCommandDecision(settings AIConversationTaskSettings, command string, rawIsMutating string) aiApprovalDecision {
	if !isAIAutoApprovalEffectivelyEnabled(settings) {
		return aiApprovalDecisionAskUser
	}
	if !settings.AlwaysAllowExecute {
		return aiApprovalDecisionAskUser
	}

	deniedCommands := normalizeAICommandList(settings.DeniedCommands)
	allowedCommands := normalizeAICommandList(settings.AllowedCommands)
	executeApprovalMode := normalizeAIExecuteApprovalMode(settings.ExecuteApprovalMode)
	allowAll := executeApprovalMode == "all" || (executeApprovalMode == "read_only" && strings.TrimSpace(rawIsMutating) != "1")
	return getAICommandDecision(command, allowedCommands, deniedCommands, allowAll)
}

func getAIParsedToolUseDecision(settings AIConversationTaskSettings, tool aiParsedToolUse) aiApprovalDecision {
	toolName := strings.TrimSpace(tool.Name)
	if _, ok := aiAlwaysAutoApprovedToolNames[toolName]; ok {
		return aiApprovalDecisionAutoApprove
	}
	if isAIMCPClientToolAlwaysAllowed(tool) {
		return aiApprovalDecisionAutoApprove
	}
	if !isAIAutoApprovalEffectivelyEnabled(settings) {
		return aiApprovalDecisionAskUser
	}
	switch getAIAutoApprovalCategoryForTool(toolName) {
	case "read":
		if settings.AlwaysAllowReadOnly {
			return aiApprovalDecisionAutoApprove
		}
	case "write":
		if settings.AlwaysAllowWrite {
			return aiApprovalDecisionAutoApprove
		}
	case "execute":
		return getAIExecuteCommandDecision(settings, tool.Params["command"], tool.Params["is_mutating"])
	}
	return aiApprovalDecisionAskUser
}
