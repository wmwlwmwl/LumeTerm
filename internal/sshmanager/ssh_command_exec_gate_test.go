package sshmanager

import (
	"context"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	aitypes "lumeterm/internal/aitypes"
	"lumeterm/internal/mcpserver"
)

// 本文件回归 #427 审查的第一项:同一真实终端上的受控命令必须串行,
// 而同一 SSH 连接上的不同终端互不阻塞。

type execTestStdin struct {
	writes  chan string
	unblock <-chan struct{}
}

func (s *execTestStdin) Write(p []byte) (int, error) {
	s.writes <- string(p)
	if s.unblock != nil {
		<-s.unblock
	}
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
	_, releaseFirst, _, _, err := manager.acquireTerminalExecGate(context.Background(), "t1", nil, nil, nil)
	if err != nil {
		t.Fatalf("获取执行令牌失败: %v", err)
	}

	acquired := make(chan func(), 1)
	go func() {
		_, release, _, _, acquireErr := manager.acquireTerminalExecGate(context.Background(), "t1", nil, nil, nil)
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
	_, releaseFirst, _, _, err := manager.acquireTerminalExecGate(context.Background(), "t1", nil, nil, nil)
	if err != nil {
		t.Fatalf("获取执行令牌失败: %v", err)
	}
	defer releaseFirst()

	done := make(chan error, 1)
	go func() {
		_, release, _, _, acquireErr := manager.acquireTerminalExecGate(context.Background(), "t2", nil, nil, nil)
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
	_, releaseFirst, _, _, err := manager.acquireTerminalExecGate(context.Background(), "t1", nil, nil, nil)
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
		_, _, action, _, acquireErr := manager.acquireTerminalExecGate(context.Background(), "t1", control, nil, nil)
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
	_, releaseFirst, _, _, err := manager.acquireTerminalExecGate(context.Background(), "t1", nil, nil, nil)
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
		_, _, _, next, acquireErr := manager.acquireTerminalExecGate(context.Background(), "t1", nil, reassign, nil)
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
	_, releaseOld, _, _, err := manager.acquireTerminalExecGate(context.Background(), "t1", nil, nil, nil)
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
		session, release, _, _, acquireErr := manager.acquireTerminalExecGate(context.Background(), "t1", nil, nil, nil)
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

func TestControlledCommandDoesNotWriteToReplacement(t *testing.T) {
	for _, afterWrite := range []bool{false, true} {
		name := "命令写入前替换"
		if afterWrite {
			name = "终止前替换"
		}
		t.Run(name, func(t *testing.T) {
			manager, stdins := newExecTestManager("t1")
			session := manager.sessions["t1"]
			replacement := &SessionData{Stdin: &execTestStdin{writes: make(chan string, 1)}}
			replace := func() {
				manager.mu.Lock()
				manager.sessions["t1"] = replacement
				manager.mu.Unlock()
			}
			control := make(chan aitypes.ToolExecutionAction, 1)
			var onQueued, onStarted func()
			var onOutput func(string)
			if afterWrite {
				onOutput = func(string) {
					replace()
					control <- aitypes.ToolExecutionActionTerminate
				}
			} else {
				session.RemoteHistoryActive = true
				onQueued = func() { manager.markInteractiveSessionPromptReady("t1", session) }
				onStarted = replace
			}

			done := make(chan error, 1)
			go func() {
				_, _, err := manager.ExecuteCommandInTerminalControlled("t1", "echo test", "", false, "", "cmd", time.Second, control, nil, onQueued, onStarted, onOutput)
				done <- err
			}()
			if afterWrite {
				waitForExecTestWrite(t, stdins["t1"].writes)
				manager.emitSessionOutput("t1", session, []byte("running\n"))
			}
			select {
			case err := <-done:
				if !afterWrite && !errors.Is(err, errTerminalSessionChanged) || afterWrite && err != nil {
					t.Fatalf("终端替换后的返回错误不符合预期: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("终端替换后命令未返回")
			}
			select {
			case data := <-replacement.Stdin.(*execTestStdin).writes:
				t.Fatalf("旧调用写入了新终端: %q", data)
			default:
			}
		})
	}
}

func TestExecuteCommandInTerminalSerializesSameTerminal(t *testing.T) {
	manager, stdins := newExecTestManager("t1")
	stdin := stdins["t1"]
	session := manager.sessions["t1"]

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

	manager.emitSessionOutput("t1", session, []byte("first output\n"+endFirst+"\n"))
	endSecond := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
	manager.emitSessionOutput("t1", session, []byte("second output\n"+endSecond+"\n"))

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

func TestControlledCommandReleasesGateWhenMarkerSpansHandoff(t *testing.T) {
	manager, stdins := newExecTestManager("t1")
	session := manager.sessions["t1"]
	session.RemoteHistoryActive, session.PromptReady = true, true
	control := make(chan aitypes.ToolExecutionAction, 1)
	first := make(chan aitypes.ToolExecutionAction, 1)
	go func() {
		_, action, _ := manager.ExecuteCommandInTerminalControlled("t1", "long task", "", false, "", "cmd", 5*time.Second, control, nil, nil, nil, func(string) {
			control <- aitypes.ToolExecutionActionContinue
		})
		first <- action
	}()
	endMarker := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdins["t1"].writes))
	split := len(endMarker) / 2
	manager.emitSessionOutput("t1", session, []byte("running\n"+endMarker[:split]))
	select {
	case action := <-first:
		if action != aitypes.ToolExecutionActionContinue || len(session.execGate) != 1 {
			t.Fatalf("转入后台后应保留令牌，实际动作: %v", action)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("命令未转入后台")
	}
	manager.emitSessionOutput("t1", session, []byte(endMarker[split:]+"\n"))

	done := make(chan error, 1)
	go func() {
		_, err := manager.ExecuteCommandInTerminal("t1", "echo two", "", false, "", "cmd", 5*time.Second)
		done <- err
	}()
	marker := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdins["t1"].writes))
	manager.emitSessionOutput("t1", session, []byte(marker))
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("结束标记匹配后下一条命令失败: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("下一条命令未结束")
	}
}

func TestControlledCommandCancellationWhileWaiting(t *testing.T) {
	for _, name := range []string{"执行令牌", "终端空闲"} {
		t.Run(name, func(t *testing.T) {
			manager, stdins := newExecTestManager("t1")
			session := manager.sessions["t1"]
			var release func()
			if name == "执行令牌" {
				var err error
				_, release, _, _, err = manager.acquireTerminalExecGate(context.Background(), "t1", nil, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			} else {
				session.RemoteHistoryActive = true
				defer manager.markInteractiveSessionPromptReady("t1", session)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, _, err := manager.ExecuteCommandInTerminalControlledContext(ctx, "t1", "echo canceled", "", false, "", "cmd", 5*time.Second, nil, nil, cancel, nil, nil)
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("排队取消应返回取消错误: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("排队取消后未及时返回")
			}
			if release != nil {
				if len(session.execGate) != 1 {
					t.Fatal("取消等待者不应归还正在使用的执行令牌")
				}
				release()
			}
			if len(session.execGate) != 0 || len(stdins["t1"].writes) != 0 {
				t.Fatal("取消的命令不应占用执行令牌或写入终端")
			}
		})
	}
}

func TestControlledCommandCancellationAfterWrite(t *testing.T) {
	manager, stdins := newExecTestManager("t1")
	session := manager.sessions["t1"]
	writes := stdins["t1"].writes
	defer manager.Disconnect("t1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, _, err := manager.ExecuteCommandInTerminalControlledContext(ctx, "t1", "long task", "", false, "", "cmd", 5*time.Second, nil, nil, nil, nil, nil)
		done <- err
	}()
	marker := extractExecTestEndMarker(t, waitForExecTestWrite(t, writes))
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("运行中取消应返回取消错误: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("运行中取消后未及时返回")
	}
	if len(writes) != 0 || len(session.execGate) != 1 {
		t.Fatal("取消不应向终端发送 Ctrl+C 或提前释放执行令牌")
	}

	manager.emitSessionOutput("t1", session, []byte(marker))
	waitCtx, stopWaiting := context.WithTimeout(context.Background(), 3*time.Second)
	defer stopWaiting()
	_, release, _, _, err := manager.acquireTerminalExecGate(waitCtx, "t1", nil, nil, nil)
	if err != nil {
		t.Fatalf("远端命令结束后应可重新取得执行令牌: %v", err)
	}
	release()
}

func TestControlledCommandReturnsWhileInputIsBlocked(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cancel    bool
		interrupt bool
	}{
		{name: "写命令时取消", cancel: true},
		{name: "写命令时超时"},
		{name: "写入终止信号时超时", interrupt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, stdins := newExecTestManager("t1")
			session := manager.sessions["t1"]
			defer manager.Disconnect("t1")
			unblock := make(chan struct{}, 1)
			defer close(unblock)
			stdin := stdins["t1"]
			stdin.unblock = unblock
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			control := make(chan aitypes.ToolExecutionAction, 1)
			timeout := 500 * time.Millisecond
			if tc.cancel {
				timeout = 5 * time.Second
			}
			done := make(chan execTestCallResult, 1)
			go func() {
				result, _, err := manager.ExecuteCommandInTerminalControlledContext(ctx, "t1", "echo test", "", false, "", "cmd", timeout, control, nil, nil, nil, nil)
				done <- execTestCallResult{result: result, err: err}
			}()
			marker := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
			if tc.interrupt {
				unblock <- struct{}{}
				control <- aitypes.ToolExecutionActionTerminate
				if data := waitForExecTestWrite(t, stdin.writes); data != "\x03" {
					t.Fatalf("终止应写入 Ctrl+C，实际写入 %q", data)
				}
			}
			if tc.cancel {
				cancel()
			}
			select {
			case got := <-done:
				if tc.cancel && (!errors.Is(got.err, context.Canceled) || got.result.TimedOut) ||
					!tc.cancel && (got.err != nil || !got.result.TimedOut) {
					t.Fatalf("阻塞写入的返回结果不符合预期: %+v", got)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("写入阻塞时未能及时返回")
			}
			if tc.interrupt {
				manager.emitSessionOutput("t1", session, []byte(marker))
			} else if !tc.cancel {
				unblock <- struct{}{}
			}
			waitCtx, stopWaiting := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer stopWaiting()
			_, release, _, _, err := manager.acquireTerminalExecGate(waitCtx, "t1", nil, nil, nil)
			if err == nil {
				release()
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("写入和命令都结束之前，下一条命令不得取得令牌: %v", err)
			}
			if tc.cancel || tc.interrupt {
				unblock <- struct{}{}
			}
			if !tc.interrupt {
				manager.emitSessionOutput("t1", session, []byte(marker))
			}
			readyCtx, stopReady := context.WithTimeout(context.Background(), 3*time.Second)
			defer stopReady()
			_, release, _, _, err = manager.acquireTerminalExecGate(readyCtx, "t1", nil, nil, nil)
			if err != nil {
				t.Fatalf("写入和命令都结束后应归还令牌: %v", err)
			}
			release()
		})
	}
}

func TestExecuteCommandInTerminalKeepsTerminalBusyAfterTimeout(t *testing.T) {
	manager, stdins := newExecTestManager("t1")
	stdin := stdins["t1"]
	session := manager.sessions["t1"]

	first := make(chan execTestCallResult, 1)
	go func() {
		result, err := manager.ExecuteCommandInTerminal("t1", "long task", "p", false, "/tmp", "cmd", time.Second)
		first <- execTestCallResult{result: result, err: err}
	}()
	endFirst := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
	split := len(endFirst) / 2
	manager.emitSessionOutput("t1", session, []byte(endFirst[:split]))
	select {
	case got := <-first:
		if got.err != nil || !got.result.TimedOut || !strings.HasSuffix(got.result.Output, endFirst[:split]) {
			t.Fatalf("首条命令应在读取半个结束标记后超时: %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("首条命令未在超时后返回")
	}

	const waitTimeout = 50 * time.Millisecond
	for _, controlled := range []bool{false, true} {
		done := make(chan error, 1)
		go func() {
			if controlled {
				_, _, err := manager.ExecuteCommandInTerminalControlled("t1", "echo queued", "", false, "", "cmd", waitTimeout, nil, nil, nil, nil, nil)
				done <- err
			} else {
				_, err := manager.ExecuteCommandInTerminal("t1", "echo queued", "", false, "", "cmd", waitTimeout)
				done <- err
			}
		}()
		select {
		case err := <-done:
			if !errors.Is(err, errTerminalExecWaitTimeout) {
				t.Fatalf("排队超时应返回等待错误，受控=%t: %v", controlled, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("排队超时后未返回，受控=%t", controlled)
		}
		if len(session.execGate) != 1 || len(stdin.writes) != 0 {
			t.Fatal("排队超时不应释放正在使用的令牌或写入终端")
		}
	}

	second := make(chan execTestCallResult, 1)
	go func() {
		result, err := manager.ExecuteCommandInTerminal("t1", "echo two", "p", false, "/tmp", "cmd", 5*time.Second)
		second <- execTestCallResult{result: result, err: err}
	}()
	manager.emitSessionOutput("t1", session, []byte(endFirst[split:]+"\n"))
	endSecond := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
	manager.emitSessionOutput("t1", session, []byte(endSecond+"\n"))

	select {
	case got := <-second:
		if got.err != nil {
			t.Fatalf("超时命令结束后的第二条命令失败: %v", got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("第二条命令未在首条命令结束后执行")
	}
}
