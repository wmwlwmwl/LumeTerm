package mcpserver

import (
	"errors"
	"fmt"
	"time"
)

const defaultExecuteCommandTimeout = 5 * time.Minute

func executeCommandToolDefinition() ToolDefinition {
	return ToolDefinition{
		Name:        "execute_command",
		Description: "Execute a command inside the real connected SSH terminal identified by session_id. This keeps the command visible and interactive for the user while still capturing output and exit code. Always pass the target working directory via cwd instead of embedding cd or similar directory-changing syntax inside the command. For strict terminal targeting or running in parallel across multiple AI clients, pass terminal_id from list_terminals/create_terminal; terminal_id is never redirected by the follow-latest-terminal setting, while session_id may be.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"session_id": map[string]any{
					"type":        "string",
					"description": "Connected SSH terminal session identifier returned by list_connected_sessions.",
				},
				"terminal_id": map[string]any{
					"type":        "string",
					"description": "Optional strict terminal identifier from list_terminals or create_terminal. When provided, the command runs exactly in that terminal and is not redirected by the follow-latest-terminal setting. Takes precedence over session_id.",
				},
				"command": map[string]any{
					"type":        "string",
					"description": "Command text to execute inside the target terminal session.",
				},
				"purpose": map[string]any{
					"type":        "string",
					"description": "Plain-text purpose statement only. Do not use markdown, XML, JSON, code fences, or other structured formatting.",
				},
				"is_mutating": map[string]any{
					"type":        "integer",
					"description": "Whether the command mutates remote state. Must be 0 or 1.",
					"enum":        []int{0, 1},
				},
				"cwd": map[string]any{
					"type":        "string",
					"description": "Required working directory to switch to before execution. Always pass the target directory via cwd instead of prefixing the command with cd or similar shell directory-changing syntax.",
				},
				"shellType": map[string]any{
					"type":        "string",
					"description": "Shell wrapper type. Must be one of powershell, cmd, zsh.",
					"enum":        []string{"powershell", "cmd", "zsh"},
				},
			},
			"required":             []string{"session_id", "command", "purpose", "is_mutating", "cwd", "shellType"},
			"additionalProperties": false,
		},
	}
}

func (c *Catalog) callExecuteCommand(arguments map[string]any) (any, error) {
	if c == nil || c.service == nil {
		return nil, ErrSessionProviderUnavailable
	}
	if c.commandProvider == nil {
		return nil, fmt.Errorf("command provider unavailable")
	}
	if err := validateAllowedArguments(arguments, "session_id", "terminal_id", "command", "purpose", "is_mutating", "cwd", "shellType"); err != nil {
		return nil, err
	}
	if _, err := requireStringArgument(arguments, "session_id"); err != nil {
		return nil, err
	}
	terminalID, _, err := optionalStringArgument(arguments, "terminal_id")
	if err != nil {
		return nil, err
	}
	targetSessionID := ""
	if terminalID != "" {
		// terminal_id 是严格通道:只做精确匹配,绝不交给 follow-latest 改派。
		targetTerminal, exactErr := c.service.GetConnectedSessionExact(terminalID)
		if exactErr != nil {
			if errors.Is(exactErr, ErrSessionNotFound) {
				return nil, fmt.Errorf("终端 %q 不存在或已关闭，请调用 list_terminals 获取有效的 terminal_id，或先 create_terminal 新建终端", terminalID)
			}
			return nil, exactErr
		}
		targetSessionID = targetTerminal.SessionID
	} else {
		session, sessionErr := requireSessionArgument(c.service, arguments)
		if sessionErr != nil {
			return nil, sessionErr
		}
		targetSessionID = session.SessionID
	}
	command, err := requireStringArgument(arguments, "command")
	if err != nil {
		return nil, err
	}
	purpose, err := requireStringArgument(arguments, "purpose")
	if err != nil {
		return nil, err
	}
	shellType, err := requireStringArgument(arguments, "shellType")
	if err != nil {
		return nil, err
	}
	rawIsMutating, ok := arguments["is_mutating"]
	if !ok {
		return nil, fmt.Errorf("missing required argument: is_mutating")
	}
	isMutatingValue, ok := parseZeroOrOneValue(rawIsMutating)
	if !ok {
		return nil, fmt.Errorf("argument is_mutating must be 0 or 1")
	}
	cwd, err := requireStringArgument(arguments, "cwd")
	if err != nil {
		return nil, err
	}
	return executeCommandWithContext(c.commandProvider, c.callCtx, targetSessionID, command, purpose, isMutatingValue == 1, cwd, shellType, defaultExecuteCommandTimeout)
}

func parseZeroOrOneValue(rawValue any) (int, bool) {
	switch value := rawValue.(type) {
	case int:
		if value == 0 || value == 1 {
			return value, true
		}
	case int32:
		if value == 0 || value == 1 {
			return int(value), true
		}
	case int64:
		if value == 0 || value == 1 {
			return int(value), true
		}
	case float64:
		if value == 0 || value == 1 {
			return int(value), true
		}
	}
	return 0, false
}
