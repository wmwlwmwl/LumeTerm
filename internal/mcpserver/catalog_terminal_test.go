package mcpserver

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type mockCommandProvider struct {
	calledSessionID string
	calledCommand   string
}

func (m *mockCommandProvider) ExecuteCommand(sessionID string, command string, purpose string, isMutating bool, cwd string, shellType string, timeout time.Duration) (CommandExecutionResult, error) {
	m.calledSessionID = sessionID
	m.calledCommand = command
	return CommandExecutionResult{SessionID: sessionID, Command: command}, nil
}

type mockTerminalProvider struct {
	calledSessionID string
	calledTitle     string
	result          CreateTerminalResult
}

func (m *mockTerminalProvider) CreateTerminal(ctx context.Context, sessionID string, title string) (CreateTerminalResult, error) {
	m.calledSessionID = sessionID
	m.calledTitle = title
	return m.result, ctx.Err()
}

func executeCommandArguments() map[string]any {
	return map[string]any{
		"session_id":  "session_root",
		"command":     "tty",
		"purpose":     "验证终端定向",
		"is_mutating": 0,
		"cwd":         "/tmp",
		"shellType":   "zsh",
	}
}

func TestExecuteCommandTerminalIDOverridesFollowLatest(t *testing.T) {
	service := NewService(fakeSessionProvider{descriptors: newMultiTerminalDescriptors()})
	service.SetFollowLatestTerminal(true)
	provider := &mockCommandProvider{}
	catalog := NewCatalog(service, nil, provider, nil)

	arguments := executeCommandArguments()
	arguments["terminal_id"] = "term_child1"
	if _, err := catalog.CallWithContext(context.Background(), "execute_command", arguments); err != nil {
		t.Fatalf("execute_command with terminal_id failed: %v", err)
	}
	if provider.calledSessionID != "term_child1" {
		t.Fatalf("terminal_id ignored: command ran in %q, want term_child1", provider.calledSessionID)
	}

	// 不传 terminal_id 时维持既有 follow-latest 行为（重定向到最新终端）。
	arguments = executeCommandArguments()
	if _, err := catalog.CallWithContext(context.Background(), "execute_command", arguments); err != nil {
		t.Fatalf("execute_command without terminal_id failed: %v", err)
	}
	if provider.calledSessionID != "term_child2" {
		t.Fatalf("follow-latest behavior changed: command ran in %q, want term_child2", provider.calledSessionID)
	}
}

func TestExecuteCommandUnknownTerminalIDReturnsGuidance(t *testing.T) {
	service := NewService(fakeSessionProvider{descriptors: newMultiTerminalDescriptors()})
	catalog := NewCatalog(service, nil, &mockCommandProvider{}, nil)

	arguments := executeCommandArguments()
	arguments["terminal_id"] = "term_never_existed"
	_, err := catalog.CallWithContext(context.Background(), "execute_command", arguments)
	if err == nil {
		t.Fatal("unknown terminal_id should return an error")
	}
	if !strings.Contains(err.Error(), "list_terminals") {
		t.Fatalf("error should guide the caller to list_terminals: %v", err)
	}
}

func TestCreateTerminalToolLifecycle(t *testing.T) {
	bare := NewCatalog(nil, nil, nil, nil)
	for _, definition := range bare.List() {
		if definition.Name == "create_terminal" {
			t.Fatal("未注入 provider 时不应下发 create_terminal")
		}
	}
	if _, err := bare.CallWithContext(context.Background(), "create_terminal", map[string]any{"session_id": "term_a"}); err == nil {
		t.Fatal("未注入 provider 时调用 create_terminal 应报错")
	}

	provider := &mockTerminalProvider{
		result: CreateTerminalResult{SessionID: "session_root", TerminalID: "term_new", ConnectionRef: "srv-1"},
	}
	catalog := NewCatalog(nil, nil, nil, nil)
	catalog.SetTerminalProvider(provider)
	found := false
	for _, definition := range catalog.List() {
		if definition.Name == "create_terminal" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("注入 provider 后应下发 create_terminal")
	}

	result, err := catalog.CallWithContext(context.Background(), "create_terminal", map[string]any{
		"session_id": "term_a",
		"title":      " AI-A\n ",
	})
	if err != nil {
		t.Fatalf("create_terminal failed: %v", err)
	}
	if provider.calledSessionID != "term_a" {
		t.Fatalf("session_id not forwarded: %q", provider.calledSessionID)
	}
	if provider.calledTitle != "AI-A" {
		t.Fatalf("title should be normalized, got %q", provider.calledTitle)
	}
	created, ok := result.(CreateTerminalResult)
	if !ok || created.TerminalID != "term_new" {
		t.Fatalf("unexpected create_terminal result: %+v", result)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := catalog.CallWithContext(ctx, "create_terminal", map[string]any{"session_id": "term_a"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("新建终端时应传递调用方取消，实际: %v", err)
	}
}
