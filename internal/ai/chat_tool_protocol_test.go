package ai

import (
	"strings"
	"testing"
)

func TestParseAssistantToolUses_AcceptsProseAndToolCallWrapper(t *testing.T) {
	raw := strings.TrimSpace(`
先检查当前服务里邮件/API 相关配置与实现，再按你给的接口格式接入。
<tool_call>
execute_command>
<command>docker ps</command>
<cwd>/root</cwd>
<is_mutating>0</is_mutating>
<purpose>list containers</purpose>
<session_id>session_1</session_id>
<shellType>zsh</shellType>
</execute_command>
<list_files>
<path>/root</path>
<session_id>session_1</session_id>
<recursive>false</recursive>
</list_files>
</tool_call>

</assistant><|eos|>
`)
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected parse success, got %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("expected 2 tools, got %d (%v)", len(tools), toolNames(tools))
	}
	if tools[0].Name != "execute_command" || tools[0].Params["command"] != "docker ps" {
		t.Fatalf("unexpected first tool: %+v", tools[0])
	}
	if tools[1].Name != "list_files" {
		t.Fatalf("unexpected second tool: %+v", tools[1])
	}
}

func TestParseAssistantToolUses_AcceptsTrailingStreamJunk(t *testing.T) {
	raw := `<execute_command>
<command>echo ok</command>
<cwd>/root</cwd>
<is_mutating>0</is_mutating>
<purpose>ping</purpose>
<session_id>session_1</session_id>
<shellType>zsh</shellType>
</execute_command>
</tool_call>

</assistant><|eos|><|eos|>`
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected parse success, got %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "execute_command" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
}

func TestParseAssistantToolUsesWithDuplicateCount_UsesExactRawXML(t *testing.T) {
	raw := `<list_files><path>/root</path></list_files><read_file><path>/root/a</path></read_file><list_files><path>/root</path></list_files>`
	tools, duplicateCount, err := parseAssistantToolUsesWithDuplicateCount(raw)
	if err != nil {
		t.Fatalf("expected parse success, got %v", err)
	}
	if len(tools) != 2 || duplicateCount != 1 {
		t.Fatalf("expected 2 unique tools and 1 duplicate, got %d and %d", len(tools), duplicateCount)
	}
	if tools[0].Name != "list_files" || tools[1].Name != "read_file" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	whitespaceVariant := `<list_files><path>/root</path></list_files><list_files>
<path>/root</path>
</list_files>`
	variantTools, variantDuplicateCount, err := parseAssistantToolUsesWithDuplicateCount(whitespaceVariant)
	if err != nil {
		t.Fatalf("expected whitespace variant parse success, got %v", err)
	}
	if len(variantTools) != 2 || variantDuplicateCount != 0 {
		t.Fatalf("expected whitespace variant to remain distinct, got %d and %d", len(variantTools), variantDuplicateCount)
	}
}

func TestParseAssistantToolUses_KeepsSameToolWithDifferentParams(t *testing.T) {
	raw := `<execute_command>
<command>echo one</command>
<cwd>/root</cwd>
<is_mutating>0</is_mutating>
<purpose>ping one</purpose>
<session_id>session_1</session_id>
<shellType>zsh</shellType>
</execute_command>
<execute_command>
<command>echo two</command>
<cwd>/root</cwd>
<is_mutating>0</is_mutating>
<purpose>ping two</purpose>
<session_id>session_1</session_id>
<shellType>zsh</shellType>
</execute_command>`
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected parse success, got %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("expected 2 tools, got %d (%v)", len(tools), toolNames(tools))
	}
	if tools[0].Params["command"] != "echo one" || tools[1].Params["command"] != "echo two" {
		t.Fatalf("unexpected commands: %+v", tools)
	}
}

func TestParseAssistantToolUses_BareAttemptCompletionWithProse(t *testing.T) {
	raw := `先前排查邮箱接口时反复读代码导致循环，现按你的“结束”指令停止。
<tool_call>
attempt_completion>
<result>已结束</result>
</attempt_completion>`
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected parse success, got %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "attempt_completion" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	if tools[0].Params["result"] != "已结束" {
		t.Fatalf("unexpected result param: %q", tools[0].Params["result"])
	}
}

func TestParseAssistantToolUses_RecordsSelfClosingToolParam(t *testing.T) {
	cases := []string{
		"<terminal_id/>",
		"<terminal_id />",
		"<terminal_id></terminal_id>",
		"<terminal_id>   </terminal_id>",
	}
	for _, paramXML := range cases {
		raw := `<execute_command>
<command>echo ok</command>
<cwd>/root</cwd>
<is_mutating>0</is_mutating>
<purpose>ping</purpose>
<session_id>session_1</session_id>
<shellType>zsh</shellType>
` + paramXML + `
</execute_command>`
		tools, err := parseAssistantToolUses(raw)
		if err != nil {
			t.Fatalf("%s: 解析失败: %v", paramXML, err)
		}
		if len(tools) != 1 {
			t.Fatalf("%s: 期望解析出 1 个工具, 实际 %d", paramXML, len(tools))
		}
		value, ok := tools[0].Params["terminal_id"]
		if !ok {
			t.Fatalf("%s: 显式空参数必须被记录, 实际参数: %+v", paramXML, tools[0].Params)
		}
		if strings.TrimSpace(value) != "" {
			t.Fatalf("%s: 期望空值, 实际 %q", paramXML, value)
		}
	}
}

func TestValidateAIBuiltinToolParamsRejectsExplicitTerminalID(t *testing.T) {
	for _, value := range []string{"term_child1", "", "   "} {
		tool := aiParsedToolUse{Name: "execute_command", Params: map[string]string{"terminal_id": value}}
		if err := validateAIBuiltinToolParams(tool); err == nil {
			t.Fatalf("显式 terminal_id=%q 应在审批/执行前被拒绝", value)
		}
	}
	if err := validateAIBuiltinToolParams(aiParsedToolUse{Name: "execute_command", Params: map[string]string{"command": "ls"}}); err != nil {
		t.Fatalf("未传 terminal_id 不应报错: %v", err)
	}
	if err := validateAIBuiltinToolParams(aiParsedToolUse{Name: "list_terminals", Params: map[string]string{}}); err != nil {
		t.Fatalf("其他工具不应被这条规则拦截: %v", err)
	}
}

func TestValidateAIBuiltinToolParamsIgnoresTerminalIDInCommandText(t *testing.T) {
	raw := `<execute_command>
<command>echo '<terminal_id>term_child1</terminal_id>'</command>
<cwd>/root</cwd>
<is_mutating>0</is_mutating>
<purpose>echo literal</purpose>
<session_id>session_1</session_id>
<shellType>zsh</shellType>
</execute_command>`
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("期望解析出 1 个工具, 实际 %d", len(tools))
	}
	if _, ok := tools[0].Params["terminal_id"]; ok {
		t.Fatalf("命令正文中的字样不应被解析成参数: %+v", tools[0].Params)
	}
	if err := validateAIBuiltinToolParams(tools[0]); err != nil {
		t.Fatalf("命令正文中出现 terminal_id 字样不应报错: %v", err)
	}
}

func extractAIChatPromptToolBlock(section string, name string) string {
	marker := "## " + name + "\n"
	start := strings.Index(section, marker)
	if start < 0 {
		return ""
	}
	block := section[start:]
	if next := strings.Index(block[len(marker):], "\n\n## "); next >= 0 {
		block = block[:len(marker)+next]
	}
	return block
}

func TestBuildAIChatToolPromptSection_HidesUnsupportedTerminalTargeting(t *testing.T) {
	section := buildAIChatToolPromptSection("session_1", AIProviderProfile{})

	executeBlock := extractAIChatPromptToolBlock(section, "execute_command")
	if executeBlock == "" {
		t.Fatal("内置提示缺少 execute_command")
	}
	if strings.Contains(executeBlock, "terminal_id") {
		t.Fatalf("内置提示不应宣告 execute_command 的 terminal_id: %s", executeBlock)
	}

	listTerminalsBlock := extractAIChatPromptToolBlock(section, "list_terminals")
	if listTerminalsBlock == "" {
		t.Fatal("内置提示缺少 list_terminals")
	}
	if strings.Contains(listTerminalsBlock, "create_terminal") || strings.Contains(listTerminalsBlock, "Pass terminal_id to execute_command") {
		t.Fatalf("内置提示不应推荐不提供的新建/定向能力: %s", listTerminalsBlock)
	}

	sessionsBlock := extractAIChatPromptToolBlock(section, "list_connected_sessions")
	if sessionsBlock == "" {
		t.Fatal("内置提示缺少 list_connected_sessions")
	}
	if strings.Contains(sessionsBlock, "pass its terminal_id to execute_command") {
		t.Fatalf("内置提示不应推荐严格定向: %s", sessionsBlock)
	}
}

func TestParseAssistantToolUses_FiltersStandaloneToolFromMixedBatch(t *testing.T) {
	raw := `<list_files>
<path>/root</path>
<session_id>session_1</session_id>
<recursive>false</recursive>
</list_files>
<attempt_completion>
<result>done</result>
</attempt_completion>`
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected mixed batch parse success, got %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("expected 2 parsed tools, got %d (%v)", len(tools), toolNames(tools))
	}
	filteredTools, skippedToolNames := filterAIStandaloneOnlyBatchTools(tools)
	if len(filteredTools) != 1 || filteredTools[0].Name != "list_files" {
		t.Fatalf("unexpected executable tools: %+v", filteredTools)
	}
	if len(skippedToolNames) != 1 || skippedToolNames[0] != "attempt_completion" {
		t.Fatalf("unexpected skipped standalone tools: %v", skippedToolNames)
	}
}

func TestParseAssistantToolUses_IgnoresDuplicateClosingTagOfParsedTool(t *testing.T) {
	raw := `<apply_diff>
<diff>
<<<<<<< SEARCH
old
=======
new
>>>>>>> REPLACE</diff>
<path>/root/a.txt</path>
<remaining_file_edits>0</remaining_file_edits>
</apply_diff>
</apply_diff>`
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected duplicate closing tag to be ignored, got %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "apply_diff" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	if tools[0].Params["path"] != "/root/a.txt" {
		t.Fatalf("unexpected path param: %q", tools[0].Params["path"])
	}
}

func TestParseAssistantToolUses_StillRejectsUnparsedRecognizedToolResidue(t *testing.T) {
	// Orphan recognized closing tag after a valid tool — not prose, not a full second call.
	raw := `<list_files>
<path>/root</path>
<session_id>session_1</session_id>
<recursive>false</recursive>
</list_files>
</execute_command>`
	_, err := parseAssistantToolUses(raw)
	if err == nil {
		t.Fatal("expected protocol error for unparsed recognized tool residue")
	}
}

func TestSanitizeAIAssistantToolProtocolText_IdempotentOnCleanXML(t *testing.T) {
	clean := `<attempt_completion>
<result>done</result>
</attempt_completion>`
	if got := sanitizeAIAssistantToolProtocolText(clean); got != clean {
		t.Fatalf("clean XML changed:\n%s\n---\n%s", clean, got)
	}
}

func TestPurgeAIProtocolRetryNoiseFromMessages(t *testing.T) {
	messages := []AIChatRequestMessage{
		{Role: "user", Content: "<user_message>\n部署\n</user_message>"},
		{Role: "assistant", Content: "说明\n<tool_call>\nexecute_command>\n<command>echo 1</command>\n<cwd>/root</cwd>\n<is_mutating>0</is_mutating>\n<purpose>p</purpose>\n<session_id>s</session_id>\n<shellType>zsh</shellType>\n</execute_command>\n</tool_call>"},
		{Role: "user", Content: "[ERROR] Invalid tool protocol in your previous response: x\n\nYour next reply must be a minimal valid tool reply."},
		{Role: "user", Content: "<user_message>\n继续\n</user_message>"},
	}
	cleaned := purgeAIProtocolRetryNoiseFromMessages(messages)
	// Protocol-retry prompts are permanent history now; only assistant XML gets rewritten.
	if len(cleaned) != 4 {
		t.Fatalf("expected 4 messages after rewrite, got %d", len(cleaned))
	}
	if !strings.HasPrefix(strings.TrimSpace(cleaned[1].Content), "<execute_command>") {
		t.Fatalf("assistant history not rewritten to clean tool XML: %q", cleaned[1].Content)
	}
	if !strings.HasPrefix(cleaned[2].Content, "[ERROR] Invalid tool protocol in your previous response:") {
		t.Fatalf("protocol retry user message must be kept: %q", cleaned[2].Content)
	}
	if cleaned[3].Content != "<user_message>\n继续\n</user_message>" {
		t.Fatalf("latest user message changed: %q", cleaned[3].Content)
	}
}

func TestSanitizeAIAssistantToolProtocolText_DoesNotRewriteBareNameInsideCommand(t *testing.T) {
	raw := `<execute_command>
<command>echo execute_command> /tmp/x</command>
<cwd>/root</cwd>
<is_mutating>0</is_mutating>
<purpose>write marker</purpose>
<session_id>session_1</session_id>
<shellType>zsh</shellType>
</execute_command>`
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected parse success, got %v", err)
	}
	if tools[0].Params["command"] != "echo execute_command> /tmp/x" {
		t.Fatalf("command param rewritten: %q", tools[0].Params["command"])
	}
}

func toolNames(tools []aiParsedToolUse) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestParseAssistantToolUses_DeepSeekDSMLToolCalls(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	raw := "<" + marker + " calls>\n" +
		"<" + marker + " invoke name=\"get_work_path\">\n\n</get_work_path>\n" +
		"<" + marker + " calls>\n" +
		"<" + marker + " invoke name=\"execute_command\">\n" +
		"<" + marker + " parameter name=\"command\" string=\"true\">uname -a; echo \"a&b < c\"</" + marker + " parameter>\n" +
		"<" + marker + " parameter name=\"cwd\" string=\"true\">/</" + marker + " parameter>\n" +
		"<" + marker + " parameter name=\"is_mutating\" string=\"false\">0</" + marker + " parameter>\n" +
		"<" + marker + " parameter name=\"purpose\" string=\"true\">检查系统发行版</" + marker + " parameter>\n" +
		"<" + marker + " parameter name=\"shellType\" string=\"true\">zsh</" + marker + " parameter>\n" +
		"</" + marker + " invoke>\n</" + marker + " calls>"

	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected DSML parse success, got %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "get_work_path" || tools[1].Name != "execute_command" {
		t.Fatalf("unexpected DSML tools: %+v", tools)
	}
	if got := tools[1].Params["command"]; got != "uname -a; echo \"a&b < c\"" {
		t.Fatalf("unexpected command param: %q", got)
	}
	if tools[1].Params["cwd"] != "/" || tools[1].Params["is_mutating"] != "0" || tools[1].Params["shellType"] != "zsh" {
		t.Fatalf("unexpected DSML params: %+v", tools[1].Params)
	}
	if strings.Contains(tools[1].RawXML, marker) || !strings.HasPrefix(strings.TrimSpace(tools[1].RawXML), "<execute_command>") {
		t.Fatalf("DSML raw xml was not converted: %q", tools[1].RawXML)
	}
	sanitized := sanitizeAIAssistantToolProtocolText(raw)
	if strings.Contains(sanitized, marker) || !strings.Contains(sanitized, "<execute_command>") {
		t.Fatalf("DSML sanitize failed: %q", sanitized)
	}
}

func TestSanitizeAIAssistantToolProtocolText_DiscardsMalformedSingleDSMLMarker(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	raw := "前置说明\n<" + marker + " calls>\n<" + marker + " invoke name=\"execute_command\">\n"
	if got := sanitizeAIAssistantToolProtocolText(raw); got != "前置说明" {
		t.Fatalf("malformed DSML should keep only prefix, got %q", got)
	}
	onlyDSML := "<" + marker + " calls>\n<" + marker + " invoke name=\"unknown_tool\">\n"
	if got := sanitizeAIAssistantToolProtocolText(onlyDSML); got != "" {
		t.Fatalf("unsupported DSML should be discarded, got %q", got)
	}
}

func TestParseAssistantToolUses_RejectsDSMLInvokeWithoutOwnClosing(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	for _, envelope := range []string{"calls", "function_calls"} {
		raw := "<" + marker + " " + envelope + ">\n" +
			"<" + marker + " invoke name=\"execute_command\">\n" +
			"<" + marker + " parameter name=\"command\" string=\"true\">echo hi</" + marker + " parameter>" +
			"</" + marker + " " + envelope + ">"
		if _, err := parseAssistantToolUses(raw); err == nil {
			t.Fatalf("%s: missing invoke closing must be rejected", envelope)
		}
		if got := sanitizeAIAssistantToolProtocolText(raw); got != "" {
			t.Fatalf("%s: malformed DSML should be discarded, got %q", envelope, got)
		}
	}
}

func TestParseAssistantToolUses_RejectsDSMLUnclosedParameter(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	raw := "<" + marker + " calls>\n" +
		"<" + marker + " invoke name=\"execute_command\">\n" +
		"<" + marker + " parameter name=\"command\" string=\"true\">echo hi</" + marker + " parameter>" +
		"<" + marker + " parameter name=\"cwd\" string=\"true\">/root\n" +
		"</" + marker + " invoke>\n</" + marker + " calls>"
	if _, err := parseAssistantToolUses(raw); err == nil {
		t.Fatal("unclosed DSML parameter must not produce a partial tool call")
	}
}

func TestParseAssistantToolUses_PreservesDSMLFollowUpStructuredXML(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	followUp := `<question label="Choose?" type="single"><option>one</option><option>two</option></question>`
	raw := "<" + marker + " calls>\n" +
		"<" + marker + " invoke name=\"ask_followup_question\">\n" +
		"<" + marker + " parameter name=\"follow_up\" string=\"true\">" + followUp + "</" + marker + " parameter>" +
		"</" + marker + " invoke>\n</" + marker + " calls>"
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected followup DSML parse success, got %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "ask_followup_question" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	if strings.Contains(tools[0].Params["follow_up"], "&lt;question") {
		t.Fatalf("follow_up structured XML was escaped: %q", tools[0].Params["follow_up"])
	}
	questions, _, err := parseAIFollowupPayload(tools[0].Params["follow_up"], "")
	if err != nil {
		t.Fatalf("followup payload parse failed: %v (%q)", err, tools[0].Params["follow_up"])
	}
	if len(questions) != 1 || len(questions[0].Options) != 2 {
		t.Fatalf("unexpected followup questions: %+v", questions)
	}
}

func TestParseAssistantToolUses_RejectsDSMLRawParamClosingTagConflict(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	raw := "<" + marker + " calls>\n" +
		"<" + marker + " invoke name=\"write_to_file\">\n" +
		"<" + marker + " parameter name=\"path\" string=\"true\">/tmp/a.txt</" + marker + " parameter>" +
		"<" + marker + " parameter name=\"content\" string=\"true\">before</content>after</" + marker + " parameter>" +
		"</" + marker + " invoke>\n</" + marker + " calls>"
	if _, err := parseAssistantToolUses(raw); err == nil {
		t.Fatal("raw DSML parameter containing closing tag must be rejected")
	}
}

func TestParseAssistantToolUses_PreservesDSMLRawParamEdgeNewlines(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	cases := []struct {
		name  string
		value string
	}{
		{name: "trailing newline", value: "hello\n"},
		{name: "both newlines", value: "\nhello\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := "<" + marker + " calls>\n" +
				"<" + marker + " invoke name=\"write_to_file\">\n" +
				"<" + marker + " parameter name=\"path\" string=\"true\">/tmp/a.txt</" + marker + " parameter>" +
				"<" + marker + " parameter name=\"content\" string=\"true\">" + tc.value + "</" + marker + " parameter>" +
				"</" + marker + " invoke>\n</" + marker + " calls>"
			tools, err := parseAssistantToolUses(raw)
			if err != nil {
				t.Fatalf("parse failed: %v", err)
			}
			if got := tools[0].Params["content"]; got != tc.value {
				t.Fatalf("content newlines changed: got %q want %q", got, tc.value)
			}
		})
	}
}

func TestSanitizeAIAssistantToolProtocolText_IgnoresDSMLInsideHostToolContent(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	literal := "<" + marker + " invoke name=\"get_work_path\"></" + marker + " invoke>"
	raw := "<write_to_file>\n<path>/tmp/a.txt</path>\n<content>" + literal + "</content>\n</write_to_file>"
	if got := sanitizeAIAssistantToolProtocolText(raw); got != raw {
		t.Fatalf("host tool content containing DSML literal changed:\ngot:  %q\nwant: %q", got, raw)
	}
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("host tool XML parse failed: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "write_to_file" || tools[0].Params["content"] != literal {
		t.Fatalf("host tool content corrupted: %+v", tools)
	}
}

func TestParseAssistantToolUses_DSMLBatchPreservesHostTagLiteralInRawParam(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	raw := "<" + marker + " calls>\n" +
		"<" + marker + " invoke name=\"write_to_file\">\n" +
		"<" + marker + " parameter name=\"path\" string=\"true\">/tmp/a.txt</" + marker + " parameter>" +
		"<" + marker + " parameter name=\"content\" string=\"true\"><read_file></" + marker + " parameter>" +
		"</" + marker + " invoke>\n" +
		"<" + marker + " invoke name=\"write_to_file\">\n" +
		"<" + marker + " parameter name=\"path\" string=\"true\">/tmp/b.txt</" + marker + " parameter>" +
		"<" + marker + " parameter name=\"content\" string=\"true\">two</" + marker + " parameter>" +
		"</" + marker + " invoke>\n</" + marker + " calls>"
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected two DSML tools, got %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("expected 2 tools, got %d (%+v)", len(tools), tools)
	}
	if tools[0].Name != "write_to_file" || tools[0].Params["path"] != "/tmp/a.txt" || tools[0].Params["content"] != "<read_file>" {
		t.Fatalf("unexpected first tool: %+v", tools[0])
	}
	if tools[1].Name != "write_to_file" || tools[1].Params["path"] != "/tmp/b.txt" || tools[1].Params["content"] != "two" {
		t.Fatalf("unexpected second tool: %+v", tools[1])
	}
}

func TestParseAssistantToolUses_DSMLPreservesDoubleMarkerInRawParam(t *testing.T) {
	single := aiToolProtocolDSMLSingleMarker
	double := aiToolProtocolDSMLMarker
	literal := "before" + double + "after"
	raw := "<" + double + " calls>\n" +
		"<" + double + " invoke name=\"write_to_file\">\n" +
		"<" + single + " parameter name=\"path\" string=\"true\">/tmp/a.txt</" + single + " parameter\n" +
		"<" + single + " parameter name=\"content\" string=\"true\">" + literal + "</" + single + " parameter\n" +
		"</" + double + " invoke>\n</" + double + " calls>"
	raw = strings.ReplaceAll(raw, "parameter\n", "parameter>")
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected mixed-marker DSML parse success, got %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "write_to_file" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	if got := tools[0].Params["content"]; got != literal {
		t.Fatalf("raw param marker literal changed: got %q want %q", got, literal)
	}
}

func TestParseAssistantToolUses_DSMLBatchPreservesFollowingHostTool(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	dsml := "<" + marker + " calls>\n" +
		"<" + marker + " invoke name=\"get_work_path\">\n\n</get_work_path>\n</" + marker + " calls>"
	host := "<list_terminals></list_terminals>"
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{name: "dsml then host", raw: dsml + "\n" + host, want: []string{"get_work_path", "list_terminals"}},
		{name: "host then dsml", raw: host + "\n" + dsml, want: []string{"list_terminals", "get_work_path"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools, err := parseAssistantToolUses(tc.raw)
			if err != nil {
				t.Fatalf("expected mixed protocol parse success, got %v", err)
			}
			if len(tools) != 2 || tools[0].Name != tc.want[0] || tools[1].Name != tc.want[1] {
				t.Fatalf("unexpected tools: %+v", tools)
			}
		})
	}
}

func TestParseAssistantToolUses_DSMLPreservesLiteralWrapperTagInRawParam(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	content := "before<tool_call>after"
	raw := "<" + marker + " calls>\n" +
		"<" + marker + " invoke name=\"write_to_file\">\n" +
		"<" + marker + " parameter name=\"path\" string=\"true\">/tmp/a.txt</" + marker + " parameter\n" +
		"<" + marker + " parameter name=\"content\" string=\"true\">" + content + "</" + marker + " parameter\n" +
		"</" + marker + " invoke>\n</" + marker + " calls>"
	raw = strings.ReplaceAll(raw, "parameter\n", "parameter>")
	tools, err := parseAssistantToolUses(raw)
	if err != nil {
		t.Fatalf("expected DSML parse success, got %v", err)
	}
	if got := tools[0].Params["content"]; got != content {
		t.Fatalf("DSML raw content changed: got %q want %q", got, content)
	}
	sanitized := sanitizeAIAssistantToolProtocolText(raw)
	if sanitizedAgain := sanitizeAIAssistantToolProtocolText(sanitized); sanitizedAgain != sanitized {
		t.Fatalf("sanitize is not idempotent:\nfirst:  %q\nsecond: %q", sanitized, sanitizedAgain)
	}
	sanitizedTools, err := parseAssistantToolUses(sanitized)
	if err != nil {
		t.Fatalf("sanitized DSML parse failed: %v", err)
	}
	if got := sanitizedTools[0].Params["content"]; got != content {
		t.Fatalf("sanitized raw content changed: got %q want %q", got, content)
	}

	hostRaw := "<write_to_file>\n<path>/tmp/a.txt</path>\n<content>" + content + "</content>\n</write_to_file>"
	if got := sanitizeAIAssistantToolProtocolText(hostRaw); got != hostRaw {
		t.Fatalf("host raw content containing wrapper tag changed:\ngot:  %q\nwant: %q", got, hostRaw)
	}
	hostTools, err := parseAssistantToolUses(hostRaw)
	if err != nil {
		t.Fatalf("host raw content parse failed: %v", err)
	}
	if got := hostTools[0].Params["content"]; got != content {
		t.Fatalf("host raw content changed: got %q want %q", got, content)
	}
}

func TestParseAssistantToolUses_DSMLBatchPreservesHostToolClosingTagInRawParam(t *testing.T) {
	marker := aiToolProtocolDSMLSingleMarker
	dsml := "<" + marker + " calls>\n" +
		"<" + marker + " invoke name=\"get_work_path\">\n\n</get_work_path>\n</" + marker + " calls>"
	host := "<write_to_file><path>/tmp/a.txt</path><content>before</write_to_file>after</content></write_to_file>"
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "dsml then host", raw: dsml + "\n" + host},
		{name: "host then dsml", raw: host + "\n" + dsml},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools, err := parseAssistantToolUses(tc.raw)
			if err != nil {
				t.Fatalf("expected mixed protocol parse success, got %v", err)
			}
			if len(tools) != 2 {
				t.Fatalf("expected 2 tools, got %d (%+v)", len(tools), tools)
			}
			var writeTool *aiParsedToolUse
			for index := range tools {
				if tools[index].Name == "write_to_file" {
					writeTool = &tools[index]
					break
				}
			}
			if writeTool == nil {
				t.Fatalf("missing write_to_file tool: %+v", tools)
			}
			if got := writeTool.Params["content"]; got != "before</write_to_file>after" {
				t.Fatalf("write_to_file content truncated: got %q", got)
			}
		})
	}
}
