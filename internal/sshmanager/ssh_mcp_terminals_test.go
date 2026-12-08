package sshmanager

import (
	"strings"
	"testing"

	"lumeterm/internal/config"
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

func TestCreateTerminalForMCPKeepsClosedRootForReconnect(t *testing.T) {
	host, port, hostKeyLine, cleanup := newCycleTestServer(t)
	defer cleanup()
	manager := setupCycleTestManager(t, host, port, hostKeyLine)
	defer manager.DisconnectAll()
	tmp := t.TempDir()
	t.Setenv("APPDATA", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	cm := config.NewConfigManager()
	conn := cm.SaveConnection(Connection{ID: "srv-1", Username: "test", Host: host, Port: port}, true)
	manager.SetConfigManager(cm)

	const root = "root"
	if err := manager.Connect(root, conn); err != nil {
		t.Fatal(err)
	}
	child, err := manager.OpenTerminal(root)
	if err != nil {
		t.Fatal(err)
	}
	if !manager.Disconnect(root) {
		t.Fatal("未能关闭根终端")
	}
	created, err := manager.CreateTerminalForMCP(child, "新终端")
	if err != nil {
		t.Fatal(err)
	}
	manager.mu.RLock()
	parent := manager.parentForSessionIdLocked(created.TerminalID)
	entry := manager.clients[conn.ID]
	manager.mu.RUnlock()
	if entry == nil || created.ParentSessionID != root || parent != root || created.ConnKey != conn.ID {
		t.Fatalf("新终端应继承原连接和逻辑父会话: %+v, 实际归组 %q", created, parent)
	}

	if !manager.Disconnect(child) {
		t.Fatal("未能关闭用于开通道的子终端")
	}
	manager.cleanupClientTransport(conn.ID, entry.Client, "transport")
	record, ok := manager.LookupDisconnectedSession(root)
	if !ok || record.ParentSessionId != root || len(record.SessionIds) != 1 || record.SessionIds[0] != created.TerminalID {
		t.Fatalf("断连记录应归于原根会话并保留新终端: %+v", record)
	}
	recovered, err := manager.ReconnectDisconnectedSession(created.TerminalID)
	if err != nil {
		t.Fatal(err)
	}
	manager.mu.RLock()
	parent = manager.parentForSessionIdLocked(recovered.OldToNew[created.TerminalID])
	manager.mu.RUnlock()
	if recovered.SessionId != root || recovered.TerminalCount != 2 || parent != root {
		t.Fatalf("重连后应在原根会话下恢复新终端: %+v, 实际归组 %q", recovered, parent)
	}
}
