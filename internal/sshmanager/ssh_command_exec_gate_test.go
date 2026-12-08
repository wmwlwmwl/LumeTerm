package sshmanager

import (
	"encoding/base64"
	"regexp"
	"testing"
	"time"

	aitypes "lumeterm/internal/aitypes"
	"lumeterm/internal/mcpserver"
)

// 本文件回归 #427 审查的第一项:同一真实终端上的受控命令必须串行,
// 而同一 SSH 连接上的不同终端互不阻塞。

type execTestStdin struct {
	writes chan string
}

func (s *execTestStdin) Write(p []byte) (int, error) {
	s.writes <- string(p)
	return len(p), nil
}

func (s *execTestStdin) Close() error { return nil }

func newExecTestManager(ids ...string) (*SSHManager, map[string]*execTestStdin) {
	manager := NewSSHManager()
	stdins := make(map[string]*execTestStdin, len(ids))
	for _, id := range ids {
		stdin := &execTestStdin{writes: make(chan string, 8)}
		stdins[id] = stdin
		manager.sessions[id] = &SessionData{ConnKey: "server", Stdin: stdin}
	}
	return manager, stdins
}

func waitForExecTestWrite(t *testing.T, writes <-chan string) string {
	t.Helper()
	select {
	case payload := <-writes:
		return payload
	case <-time.After(3 * time.Second):
		t.Fatal("等待命令写入终端超时")
		return ""
	}
}

var (
	execTestBase64Pattern    = regexp.MustCompile(`FromBase64String\('([A-Za-z0-9+/=]+)'\)`)
	execTestEndMarkerPattern = regexp.MustCompile(`\[LumeTerm_END_[0-9a-zA-Z]+\]`)
)

// extractExecTestEndMarker 从 cmd 包装脚本里取出本条命令唯一的结束标记。
func extractExecTestEndMarker(t *testing.T, wrapper string) string {
	t.Helper()
	match := execTestBase64Pattern.FindStringSubmatch(wrapper)
	if len(match) != 2 {
		t.Fatalf("命令包装中未找到 base64 脚本: %q", wrapper)
	}
	decoded, err := base64.StdEncoding.DecodeString(match[1])
	if err != nil {
		t.Fatalf("解码命令包装失败: %v", err)
	}
	marker := execTestEndMarkerPattern.FindString(string(decoded))
	if marker == "" {
		t.Fatalf("命令包装中没有结束标记: %s", decoded)
	}
	return marker
}

type execTestCallResult struct {
	result mcpserver.CommandExecutionResult
	err    error
}

func TestAcquireTerminalExecGateSerializesSameTerminal(t *testing.T) {
	manager, _ := newExecTestManager("t1")
	_, releaseFirst, _, _, err := manager.acquireTerminalExecGate("t1", nil, nil, nil)
	if err != nil {
		t.Fatalf("获取执行令牌失败: %v", err)
	}

	acquired := make(chan func(), 1)
	go func() {
		_, release, _, _, acquireErr := manager.acquireTerminalExecGate("t1", nil, nil, nil)
		if acquireErr != nil {
			acquired <- nil
			return
		}
		acquired <- release
	}()

	select {
	case <-acquired:
		t.Fatal("同终端第二条命令不应在第一条释放前获得执行令牌")
	case <-time.After(300 * time.Millisecond):
	}
	releaseFirst()
	select {
	case release := <-acquired:
		if release == nil {
			t.Fatal("第二条命令获取执行令牌失败")
		}
		release()
	case <-time.After(2 * time.Second):
		t.Fatal("释放后第二条命令应获得执行令牌")
	}
}

func TestAcquireTerminalExecGateAllowsDifferentTerminalsOnSameConnection(t *testing.T) {
	manager, _ := newExecTestManager("t1", "t2")
	_, releaseFirst, _, _, err := manager.acquireTerminalExecGate("t1", nil, nil, nil)
	if err != nil {
		t.Fatalf("获取执行令牌失败: %v", err)
	}
	defer releaseFirst()

	done := make(chan error, 1)
	go func() {
		_, release, _, _, acquireErr := manager.acquireTerminalExecGate("t2", nil, nil, nil)
		if acquireErr == nil {
			release()
		}
		done <- acquireErr
	}()
	select {
	case acquireErr := <-done:
		if acquireErr != nil {
			t.Fatalf("不同终端获取执行令牌失败: %v", acquireErr)
		}
	case <-time.After(time.Second):
		t.Fatal("同一 SSH 连接上的不同终端不应互相阻塞")
	}
}

func TestAcquireTerminalExecGateHonorsTerminateWhileQueued(t *testing.T) {
	manager, _ := newExecTestManager("t1")
	_, releaseFirst, _, _, err := manager.acquireTerminalExecGate("t1", nil, nil, nil)
	if err != nil {
		t.Fatalf("获取执行令牌失败: %v", err)
	}
	defer releaseFirst()

	control := make(chan aitypes.ToolExecutionAction, 1)
	type outcome struct {
		action aitypes.ToolExecutionAction
		err    error
	}
	result := make(chan outcome, 1)
	go func() {
		_, _, action, _, acquireErr := manager.acquireTerminalExecGate("t1", control, nil, nil)
		result <- outcome{action: action, err: acquireErr}
	}()

	control <- aitypes.ToolExecutionActionTerminate
	select {
	case got := <-result:
		if got.err != nil {
			t.Fatalf("排队期间终止不应报错: %v", got.err)
		}
		if got.action != aitypes.ToolExecutionActionTerminate {
			t.Fatalf("排队期间终止应返回终止结果, 实际 %v", got.action)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("排队期间终止未能及时返回")
	}
}

func TestAcquireTerminalExecGateHonorsReassignWhileQueued(t *testing.T) {
	manager, _ := newExecTestManager("t1", "t2")
	_, releaseFirst, _, _, err := manager.acquireTerminalExecGate("t1", nil, nil, nil)
	if err != nil {
		t.Fatalf("获取执行令牌失败: %v", err)
	}
	defer releaseFirst()

	reassign := make(chan string, 1)
	type outcome struct {
		next string
		err  error
	}
	result := make(chan outcome, 1)
	go func() {
		_, _, _, next, acquireErr := manager.acquireTerminalExecGate("t1", nil, reassign, nil)
		result <- outcome{next: next, err: acquireErr}
	}()

	reassign <- "t2"
	select {
	case got := <-result:
		if got.err != nil {
			t.Fatalf("排队期间改派不应报错: %v", got.err)
		}
		if got.next != "t2" {
			t.Fatalf("排队期间改派应返回新终端, 实际 %q", got.next)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("排队期间改派未能及时返回")
	}
}

func TestAcquireTerminalExecGateFollowsReplacedSession(t *testing.T) {
	manager, _ := newExecTestManager("t1")
	_, releaseOld, _, _, err := manager.acquireTerminalExecGate("t1", nil, nil, nil)
	if err != nil {
		t.Fatalf("获取执行令牌失败: %v", err)
	}

	replacement := &SessionData{ConnKey: "server", Stdin: &execTestStdin{writes: make(chan string, 8)}}
	manager.mu.Lock()
	manager.sessions["t1"] = replacement
	manager.mu.Unlock()

	type outcome struct {
		session *SessionData
		release func()
		err     error
	}
	result := make(chan outcome, 1)
	go func() {
		session, release, _, _, acquireErr := manager.acquireTerminalExecGate("t1", nil, nil, nil)
		result <- outcome{session: session, release: release, err: acquireErr}
	}()

	time.Sleep(100 * time.Millisecond)
	releaseOld()

	select {
	case got := <-result:
		if got.err != nil {
			t.Fatalf("实例替换后获取执行令牌失败: %v", got.err)
		}
		if got.session != replacement {
			t.Fatal("等待者应跟随替换后的终端实例, 而不是旧实例")
		}
		got.release()
	case <-time.After(2 * time.Second):
		t.Fatal("实例替换后等待者未重新获得执行令牌")
	}
}

func TestExecuteCommandInTerminalSerializesSameTerminal(t *testing.T) {
	manager, stdins := newExecTestManager("t1")
	stdin := stdins["t1"]

	first := make(chan execTestCallResult, 1)
	go func() {
		result, err := manager.ExecuteCommandInTerminal("t1", "echo one", "p", false, "/tmp", "cmd", 5*time.Second)
		first <- execTestCallResult{result: result, err: err}
	}()
	endFirst := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))

	second := make(chan execTestCallResult, 1)
	go func() {
		result, err := manager.ExecuteCommandInTerminal("t1", "echo two", "p", false, "/tmp", "cmd", 5*time.Second)
		second <- execTestCallResult{result: result, err: err}
	}()
	select {
	case payload := <-stdin.writes:
		t.Fatalf("第一条命令结束前第二条不应写入终端: %q", payload)
	case <-time.After(300 * time.Millisecond):
	}

	manager.emitSessionOutput("t1", []byte("first output\n"+endFirst+"\n"))
	endSecond := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
	manager.emitSessionOutput("t1", []byte("second output\n"+endSecond+"\n"))

	for name, channel := range map[string]<-chan execTestCallResult{"first": first, "second": second} {
		select {
		case got := <-channel:
			if got.err != nil {
				t.Fatalf("%s 调用失败: %v", name, got.err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s 调用未返回", name)
		}
	}
}

func TestExecuteCommandInTerminalKeepsTerminalBusyAfterTimeout(t *testing.T) {
	manager, stdins := newExecTestManager("t1")
	stdin := stdins["t1"]

	result, err := manager.ExecuteCommandInTerminal("t1", "long task", "p", false, "/tmp", "cmd", 200*time.Millisecond)
	if err != nil {
		t.Fatalf("首条命令调用失败: %v", err)
	}
	if !result.TimedOut {
		t.Fatal("首条命令应按时超时返回")
	}
	endFirst := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))

	second := make(chan execTestCallResult, 1)
	go func() {
		result, err := manager.ExecuteCommandInTerminal("t1", "echo two", "p", false, "/tmp", "cmd", 5*time.Second)
		second <- execTestCallResult{result: result, err: err}
	}()
	select {
	case payload := <-stdin.writes:
		t.Fatalf("超时但远端命令未结束时,第二条命令不应写入终端: %q", payload)
	case <-time.After(300 * time.Millisecond):
	}

	manager.emitSessionOutput("t1", []byte(endFirst+"\n"))
	endSecond := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
	manager.emitSessionOutput("t1", []byte(endSecond+"\n"))

	select {
	case got := <-second:
		if got.err != nil {
			t.Fatalf("超时命令结束后的第二条命令失败: %v", got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("第二条命令未在首条命令结束后执行")
	}
}
