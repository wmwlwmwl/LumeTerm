package ai

import (
	"fmt"
	"reflect"
	"strings"
	"unicode/utf16"

	"encoding/json"
	"lumeterm/internal/mcpserver"
)

func aiJSStringLength(value string) int {
	return len(utf16.Encode([]rune(value)))
}

const (
	aiMaxToolResultSingleStringLength    = 120000
	aiMaxToolResultAggregateStringLength = 240000
	aiMaxToolResultCollectionItems       = 2048
	aiMaxToolResultInspectDepth          = 8
)

type aiToolResultSafetyState struct {
	TotalStringLength int
	CollectionItems   int
}

func sanitizeAIToolResultText(value string) string {
	return strings.TrimSpace(value)
}

func isAISafeToolResultString(value string, state *aiToolResultSafetyState) bool {
	currentLength := aiJSStringLength(value)
	if currentLength > aiMaxToolResultSingleStringLength {
		return false
	}
	state.TotalStringLength += currentLength
	return state.TotalStringLength <= aiMaxToolResultAggregateStringLength
}

func inspectAIToolResultSafetyValue(value reflect.Value, depth int, state *aiToolResultSafetyState) bool {
	if !value.IsValid() {
		return true
	}
	if depth > aiMaxToolResultInspectDepth {
		return false
	}
	switch value.Kind() {
	case reflect.Interface, reflect.Ptr:
		if value.IsNil() {
			return true
		}
		return inspectAIToolResultSafetyValue(value.Elem(), depth+1, state)
	case reflect.String:
		return isAISafeToolResultString(value.String(), state)
	case reflect.Slice:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			currentLength := value.Len()
			if currentLength > aiMaxToolResultSingleStringLength {
				return false
			}
			state.TotalStringLength += currentLength
			return state.TotalStringLength <= aiMaxToolResultAggregateStringLength
		}
		fallthrough
	case reflect.Array:
		state.CollectionItems += value.Len()
		if state.CollectionItems > aiMaxToolResultCollectionItems {
			return false
		}
		for index := 0; index < value.Len(); index++ {
			if !inspectAIToolResultSafetyValue(value.Index(index), depth+1, state) {
				return false
			}
		}
		return true
	case reflect.Map:
		state.CollectionItems += value.Len()
		if state.CollectionItems > aiMaxToolResultCollectionItems {
			return false
		}
		iter := value.MapRange()
		for iter.Next() {
			if !inspectAIToolResultSafetyValue(iter.Key(), depth+1, state) {
				return false
			}
			if !inspectAIToolResultSafetyValue(iter.Value(), depth+1, state) {
				return false
			}
		}
		return true
	case reflect.Struct:
		state.CollectionItems += value.NumField()
		if state.CollectionItems > aiMaxToolResultCollectionItems {
			return false
		}
		for index := 0; index < value.NumField(); index++ {
			if !value.Type().Field(index).IsExported() {
				continue
			}
			if !inspectAIToolResultSafetyValue(value.Field(index), depth+1, state) {
				return false
			}
		}
		return true
	default:
		return true
	}
}

func isAISafeToolResultValue(value any) bool {
	return inspectAIToolResultSafetyValue(reflect.ValueOf(value), 0, &aiToolResultSafetyState{})
}

func formatAIPlainToolResultContent(result any) string {
	switch value := result.(type) {
	case string:
		return strings.TrimSpace(value)
	case []byte:
		return strings.TrimSpace(string(value))
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", result))
	}
}

func formatAIReadFileLineRange(startLine int, endLine int) string {
	if startLine <= 0 && endLine <= 0 {
		return ""
	}
	if startLine <= 0 {
		startLine = endLine
	}
	if endLine <= 0 {
		endLine = startLine
	}
	if endLine < startLine {
		startLine, endLine = endLine, startLine
	}
	if startLine == endLine {
		return fmt.Sprintf("(%d)", startLine)
	}
	return fmt.Sprintf("(%d-%d)", startLine, endLine)
}

func formatAIReadFilePathLabel(path string, startLine int, endLine int) string {
	trimmedPath := strings.TrimSpace(path)
	lineRange := formatAIReadFileLineRange(startLine, endLine)
	if trimmedPath == "" {
		return lineRange
	}
	if lineRange == "" {
		return trimmedPath
	}
	return trimmedPath + " " + lineRange
}

func formatAIReadFileToolResultContent(result mcpserver.ReadFileResult) string {
	content := strings.TrimSpace(result.Content)
	pathLabel := formatAIReadFilePathLabel(result.Path, result.StartLine, result.EndLine)
	if content == "" {
		if pathLabel != "" {
			return "Path: " + pathLabel
		}
		return ""
	}
	if pathLabel == "" {
		return content
	}
	return "Path: " + pathLabel + "\n" + content
}

func formatAIReadFileBatchEntryContent(result mcpserver.ReadFileResult) string {
	content := strings.TrimSpace(result.Content)
	pathLabel := formatAIReadFilePathLabel(result.Path, result.StartLine, result.EndLine)
	if content == "" {
		if pathLabel != "" {
			return "Path: " + pathLabel
		}
		return ""
	}
	if pathLabel == "" {
		return content
	}
	return "Path: " + pathLabel + "\n" + content
}

func formatAIReadFileBatchToolResultContent(result mcpserver.ReadFileBatchResult) string {
	sections := make([]string, 0, len(result.Files))
	for _, file := range result.Files {
		if content := formatAIReadFileBatchEntryContent(file); content != "" {
			sections = append(sections, content)
		}
	}
	return strings.TrimSpace(strings.Join(sections, "\n\n"))
}

func resolveAIReadFileResults(result any) ([]mcpserver.ReadFileResult, bool) {
	switch value := result.(type) {
	case mcpserver.ReadFileResult:
		return []mcpserver.ReadFileResult{value}, false
	case *mcpserver.ReadFileResult:
		if value == nil {
			return nil, false
		}
		return []mcpserver.ReadFileResult{*value}, false
	case mcpserver.ReadFileBatchResult:
		return value.Files, true
	case *mcpserver.ReadFileBatchResult:
		if value == nil {
			return nil, true
		}
		return value.Files, true
	default:
		return nil, false
	}
}

func buildAIReadFileTokenEstimateMeta(result any, profile AIProviderProfile) []map[string]interface{} {
	files, isBatch := resolveAIReadFileResults(result)
	if len(files) == 0 {
		return nil
	}
	estimates := make([]map[string]interface{}, 0, len(files))
	for _, file := range files {
		content := formatAIReadFileToolResultContent(file)
		if isBatch {
			content = formatAIReadFileBatchEntryContent(file)
		}
		tokenCount, tokenDisplay, ok := estimateAIResultTokens(content, profile)
		if !ok {
			tokenCount = 0
			tokenDisplay = "0.000000M"
		}
		estimates = append(estimates, map[string]interface{}{
			"path":         strings.TrimSpace(file.Path),
			"displayPath":  formatAIReadFilePathLabel(file.Path, file.StartLine, file.EndLine),
			"startLine":    file.StartLine,
			"endLine":      file.EndLine,
			"tokenCount":   tokenCount,
			"tokenDisplay": tokenDisplay,
		})
	}
	return estimates
}

func formatAIRawToolResultContent(result any) string {
	switch value := result.(type) {
	case string:
		return value
	case []byte:
		return string(value)
	case mcpserver.ReadFileResult:
		return formatAIReadFileToolResultContent(value)
	case *mcpserver.ReadFileResult:
		if value == nil {
			return ""
		}
		return formatAIReadFileToolResultContent(*value)
	case mcpserver.ReadFileBatchResult:
		return formatAIReadFileBatchToolResultContent(value)
	case *mcpserver.ReadFileBatchResult:
		if value == nil {
			return ""
		}
		return formatAIReadFileBatchToolResultContent(*value)
	default:
		data, err := json.Marshal(result)
		if err == nil {
			return string(data)
		}
		return fmt.Sprintf("%v", result)
	}
}
