package mcpserver

func listTerminalsToolDefinition() ToolDefinition {
	return ToolDefinition{
		Name:        "list_terminals",
		Description: "List every live terminal with its runtime status and human-readable tab title. Each entry contains terminal_id, the parent session_id, title, cwd, busy, prompt_ready and is_latest_terminal. Pass terminal_id to execute_command for strict targeting that ignores the follow-latest-terminal setting, or call create_terminal to open a dedicated terminal tab. Commands on different terminal_id values run concurrently; commands on the same terminal_id are queued.",
		InputSchema: map[string]any{
			"type":                 "object",
			"properties":           map[string]any{},
			"additionalProperties": false,
		},
	}
}

func (c *Catalog) callListTerminals(arguments map[string]any) (any, error) {
	if c == nil || c.service == nil {
		return nil, ErrSessionProviderUnavailable
	}
	if err := validateNoArguments(arguments); err != nil {
		return nil, err
	}
	return c.service.ListTerminals()
}
