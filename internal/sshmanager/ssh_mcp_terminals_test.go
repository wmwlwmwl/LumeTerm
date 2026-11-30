package sshmanager

import (
	"strings"
	"testing"
)

func TestSnapshotSessionRuntimeStatus(t *testing.T) {
	manager := NewSSHManager()
	manager.sessions["busy"] = &SessionData{
		RemoteHistoryActive: true,
		PromptReady:         false,
		CurrentCwd:          "/var/log",
		TerminalInitPath:    "/home",
	}
	manager.sessions["idle"] = &SessionData{
		RemoteHistoryActive: true,
		PromptReady:         true,
		TerminalInitPath:    "/root",
	}
	manager.sessions["non-bash"] = &SessionData{
		PromptReady: true,
	}

	statuses := manager.SnapshotSessionRuntimeStatus()
	if len(statuses) != 3 {
		t.Fatalf("got %d statuses, want 3", len(statuses))
	}
	if got := statuses["busy"]; !got.Busy || got.PromptReady {
		t.Errorf("busy status = %+v, want Busy=true PromptReady=false", got)
	}
	if got := statuses["busy"].Cwd; got != "/var/log" {
		t.Errorf("busy cwd = %q, want /var/log", got)
	}
	if got := statuses["idle"]; got.Busy || !got.PromptReady {
		t.Errorf("idle status = %+v, want Busy=false PromptReady=true", got)
	}
	if got := statuses["idle"].Cwd; got != "/root" {
		t.Errorf("idle cwd should fall back to TerminalInitPath, got %q", got)
	}
	if got := statuses["non-bash"]; got.Busy {
		t.Errorf("non-bash terminal Busy = true, want false")
	}
}

func TestCreateTerminalForMCPRejectsInvalidSessions(t *testing.T) {
	manager := NewSSHManager()

	if _, err := manager.CreateTerminalForMCP("missing", ""); err == nil || !strings.Contains(err.Error(), "会话不存在或已断开") {
		t.Fatalf("unknown session should return a guidance error, got %v", err)
	}

	manager.sessions["local"] = &SessionData{IsLocal: true}
	if _, err := manager.CreateTerminalForMCP("local", ""); err == nil || !strings.Contains(err.Error(), "本地终端") {
		t.Fatalf("local session should be rejected with a Chinese error, got %v", err)
	}

	manager.sessions["serial"] = &SessionData{IsSerial: true}
	if _, err := manager.CreateTerminalForMCP("serial", ""); err == nil || !strings.Contains(err.Error(), "串口终端") {
		t.Fatalf("serial session should be rejected with a Chinese error, got %v", err)
	}
}
