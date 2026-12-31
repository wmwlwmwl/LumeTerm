package sshmanager

import (
	"sync"
	"testing"
)

type promptTestStdin struct {
	mu     sync.Mutex
	writes []string
}

func (s *promptTestStdin) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.writes = append(s.writes, string(p))
	s.mu.Unlock()
	return len(p), nil
}

func (s *promptTestStdin) Close() error { return nil }

func (s *promptTestStdin) lastWrite() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.writes) == 0 {
		return ""
	}
	return s.writes[len(s.writes)-1]
}

func newPromptTestManager() (*SSHManager, *SessionData, *promptTestStdin) {
	manager := NewSSHManager()
	stdin := &promptTestStdin{}
	session := &SessionData{ConnKey: "server", Stdin: stdin, RemoteHistoryActive: true, PromptReady: true}
	manager.sessions["t1"] = session
	return manager, session, stdin
}

func promptState(manager *SSHManager, session *SessionData) (bool, uint64) {
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	return session.PromptReady, session.manualInputSeq
}

func TestTerminalReportSequencesKeepPromptClean(t *testing.T) {
	reports := []string{
		"\x1b[I",
		"\x1b[O",
		"\x1b[?1;2c",
		"\x1b[?6c",
		"\x1b[>0;276;0c",
		"\x1b[>83;40003;0c",
		"\x1b[0n",
		"\x1b[12;34R",
		"\x1b[?12;34R",
		"\x1b[?2004;1$y",
		"\x1b[4;1$y",
		"\x1b]4;1;rgb:0000/0000/0000\x1b\\",
		"\x1b]10;rgb:ffff/ffff/ffff\x1b\\",
		"\x1b]11;rgb:0000/0000/0000\x07",
		"\x1b]12;rgb:1e1e/1e1e/1e1e\x1b\\",
		"\x1b[4;600;800t",
		"\x1b[6;16;8t",
		"\x1b[8;24;80t",
		"\x1bP1$r0m\x1b\\",
		"\x1bP1+r544e=787465726d\x1b\\",
		"\x1b[I\x1b[?1;2c\x1b[O",
	}
	for _, report := range reports {
		manager, session, stdin := newPromptTestManager()
		manager.WriteBytes("t1", []byte(report))
		if got := stdin.lastWrite(); got != report {
			t.Fatalf("自动应答应原样写入终端，期望 %q，实际 %q", report, got)
		}
		ready, seq := promptState(manager, session)
		if !ready {
			t.Fatalf("自动应答 %q 不应把空闲终端标成忙碌", report)
		}
		if seq != 0 {
			t.Fatalf("自动应答 %q 不应计入用户接管，manualInputSeq=%d", report, seq)
		}
	}
}

func TestNoOpEditKeysKeepPromptClean(t *testing.T) {
	keys := []string{
		"\x15", "\x17",
		"\x7f", "\x08",
		"\x1b[D", "\x1b[C", "\x1bOD", "\x1bOC",
		"\x1b[H", "\x1b[F", "\x1bOH", "\x1bOF",
		"\x1b[1~", "\x1b[3~", "\x1b[4~", "\x1b[7~", "\x1b[8~",
	}
	for _, key := range keys {
		manager, session, stdin := newPromptTestManager()
		manager.WriteBytes("t1", []byte(key))
		if got := stdin.lastWrite(); got != key {
			t.Fatalf("按键应原样写入终端，期望 %q，实际 %q", key, got)
		}
		ready, seq := promptState(manager, session)
		if !ready {
			t.Fatalf("无害编辑键 %q 不应把空闲终端标成忙碌", key)
		}
		if seq != 1 {
			t.Fatalf("用户按键 %q 仍应记入接管，manualInputSeq=%d", key, seq)
		}
	}
}

func TestUserInputMarksTerminalBusy(t *testing.T) {
	inputs := []string{
		"l",
		"ls",
		"\t",
		"\r",
		"\n",
		// vi 插入模式下这些键是 self-insert，会留下控制字节。
		"\x01", "\x02", "\x05", "\x06", "\x0b", "\x0c",
		"\x1b[A",
		"\x1b[B",
		"\x1bOA",
		"\x1bOB",
		"\x1b[200~echo hi\x1b[201~",
		"\x18",
		"\x1b[Z",
		"\x1b[?1;2cls",
	}
	for _, input := range inputs {
		manager, session, _ := newPromptTestManager()
		manager.WriteBytes("t1", []byte(input))
		ready, seq := promptState(manager, session)
		if ready {
			t.Fatalf("用户输入 %q 应把终端标成忙碌", input)
		}
		if seq != 1 {
			t.Fatalf("用户输入 %q 应记入接管，manualInputSeq=%d", input, seq)
		}
	}
}

func TestCleanInputDoesNotRestoreBusyPrompt(t *testing.T) {
	manager, session, _ := newPromptTestManager()
	manager.WriteBytes("t1", []byte("sleep 1\r"))
	manager.WriteBytes("t1", []byte("\x1b[?1;2c"))
	manager.WriteBytes("t1", []byte("\x0c"))
	if ready, _ := promptState(manager, session); ready {
		t.Fatal("忙碌终端收到自动应答或无害按键后不能误恢复为空闲")
	}
}
