package mcpserver

import "testing"

func findTerminal(terminals []TerminalInfo, terminalID string) (TerminalInfo, bool) {
	for _, terminal := range terminals {
		if terminal.TerminalID == terminalID {
			return terminal, true
		}
	}
	return TerminalInfo{}, false
}

func TestListTerminalsIncludesStatusAndWorkspaceLabels(t *testing.T) {
	service := NewService(fakeSessionProvider{
		descriptors: []SessionDescriptor{
			{
				SessionID:        "session_root",
				ConnectionRef:    "srv-1",
				ConnectionID:     "conn-1",
				Address:          "root@host:22",
				Tags:             []string{"测试服务器", "prod"},
				PromptReady:      true,
				IsLatestTerminal: false,
			},
			{
				SessionID:        "term_ai_a",
				GroupSessionID:   "session_root",
				ConnectionRef:    "srv-1",
				ConnectionID:     "conn-1",
				Address:          "root@host:22",
				Tags:             []string{"测试服务器", "prod"},
				Cwd:              "/var/log",
				Busy:             true,
				PromptReady:      false,
				IsLatestTerminal: true,
			},
		},
		workspaceState: `{"sessions":[{"id":"session_root","terminals":[{"id":"session_root","label":"终端1"},{"id":"term_ai_a","label":"AI-A"}]}]}`,
	})

	terminals, err := service.ListTerminals()
	if err != nil {
		t.Fatalf("ListTerminals returned error: %v", err)
	}
	if len(terminals) != 2 {
		t.Fatalf("got %d terminals, want 2", len(terminals))
	}

	aiTerminal, ok := findTerminal(terminals, "term_ai_a")
	if !ok {
		t.Fatal("term_ai_a missing from list_terminals result")
	}
	if aiTerminal.SessionID != "session_root" {
		t.Errorf("SessionID = %q, want session_root", aiTerminal.SessionID)
	}
	if aiTerminal.Title != "AI-A" {
		t.Errorf("Title = %q, want AI-A", aiTerminal.Title)
	}
	if aiTerminal.ServerName != "测试服务器" {
		t.Errorf("ServerName = %q, want 测试服务器", aiTerminal.ServerName)
	}
	if aiTerminal.Cwd != "/var/log" {
		t.Errorf("Cwd = %q, want /var/log", aiTerminal.Cwd)
	}
	if !aiTerminal.Busy || aiTerminal.PromptReady {
		t.Errorf("Busy/PromptReady = %v/%v, want true/false", aiTerminal.Busy, aiTerminal.PromptReady)
	}
	if !aiTerminal.IsLatestTerminal {
		t.Error("term_ai_a should be marked as latest")
	}

	rootTerminal, ok := findTerminal(terminals, "session_root")
	if !ok {
		t.Fatal("session_root missing from list_terminals result")
	}
	if rootTerminal.SessionID != "session_root" {
		t.Errorf("root SessionID = %q, want itself", rootTerminal.SessionID)
	}
	if rootTerminal.Title != "终端1" {
		t.Errorf("root Title = %q, want 终端1", rootTerminal.Title)
	}
}

func TestListTerminalsWithoutWorkspaceStateStillWorks(t *testing.T) {
	service := NewService(fakeSessionProvider{descriptors: newMultiTerminalDescriptors()})
	terminals, err := service.ListTerminals()
	if err != nil {
		t.Fatalf("ListTerminals returned error: %v", err)
	}
	if len(terminals) != 4 {
		t.Fatalf("got %d terminals, want 4", len(terminals))
	}
	for _, terminal := range terminals {
		if terminal.Title != "" {
			t.Errorf("terminal %q title = %q, want empty without workspace state", terminal.TerminalID, terminal.Title)
		}
	}
}
