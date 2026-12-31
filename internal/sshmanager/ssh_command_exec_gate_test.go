package sshmanager

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pkg/sftp"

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
	action aitypes.ToolExecutionAction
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
				onQueued = func() { manager.markInteractiveSessionPromptReady("t1", session, 0) }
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

func TestControlledCommandCleansUnstartedUnixScriptOnOriginalClient(t *testing.T) {
	for _, tc := range []struct {
		name      string
		terminate bool
	}{
		{name: "启动前终止", terminate: true},
		{name: "写入前终端已替换"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, stdins := newExecTestManager("t1")
			session := manager.sessions["t1"]
			session.RemoteHistoryActive = true
			client, recorder := newRecordingSSHClient(t, 0)
			manager.clients[session.ConnKey] = &sshClientEntry{Client: client}
			replacement, replacementRecorder := newRecordingSSHClient(t, 0)
			control := make(chan aitypes.ToolExecutionAction, 1)

			_, action, err := manager.ExecuteCommandInTerminalControlled("t1", "echo test", "", false, "", "zsh", 5*time.Second, control, nil, func() {
				manager.markInteractiveSessionPromptReady("t1", session, 0)
			}, func() {
				manager.mu.Lock()
				manager.sessions["t1"] = &SessionData{ConnKey: session.ConnKey, Stdin: stdins["t1"]}
				manager.clients[session.ConnKey] = &sshClientEntry{Client: replacement}
				manager.mu.Unlock()
				if tc.terminate {
					control <- aitypes.ToolExecutionActionTerminate
				}
			}, nil)
			if tc.terminate {
				if err != nil || action != aitypes.ToolExecutionActionTerminate {
					t.Fatalf("启动前终止应返回已终止，实际动作和错误: %v, %v", action, err)
				}
			} else if !errors.Is(err, errTerminalSessionChanged) {
				t.Fatalf("写入前替换应返回会话已变更，实际错误: %v", err)
			}
			commands := recorder.all()
			if len(commands) != 2 || !strings.HasPrefix(commands[1], "rm -f '/tmp/lumeterm_mcp_") || !strings.HasPrefix(commands[0], "set -e\n"+commands[1]+"\n") {
				t.Fatalf("应在原连接清理同一个暂存脚本，实际命令: %q", commands)
			}
			if len(replacementRecorder.all()) != 0 || len(stdins["t1"].writes) != 0 || len(session.execGate) != 0 {
				t.Fatal("放弃启动后不能写入终端或操作新连接，且应归还执行令牌")
			}
		})
	}
}

func TestControlledCommandCleansUnstartedUnixScriptOverSFTP(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() { _ = serverConn.Close() })
	t.Cleanup(func() { _ = clientConn.Close() })
	server := sftp.NewRequestServer(serverConn, sftp.InMemHandler())
	go func() { _ = server.Serve() }()
	client, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Mkdir("/tmp"); err != nil {
		t.Fatal(err)
	}

	manager, _ := newExecTestManager("t1")
	session := manager.sessions["t1"]
	// 没有可用的执行通道，暂存和清理只能通过 SFTP。
	manager.clients[session.ConnKey] = &sshClientEntry{SFTP: client}
	plan := buildUnixInteractiveCommandPlan("echo test", "", "start", "end")
	cleanup, err := manager.stageUnixInteractiveCommandScript(context.Background(), "t1", session, plan)
	if err != nil {
		t.Fatalf("暂存脚本失败: %v", err)
	}
	if _, err := client.Stat(plan.scriptPath); err != nil {
		t.Fatalf("应已暂存脚本: %v", err)
	}
	manager.mu.Lock()
	manager.clients[session.ConnKey] = &sshClientEntry{}
	manager.mu.Unlock()
	cleanup()
	if _, err := client.Stat(plan.scriptPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("应在原 SFTP 通道删除未启动脚本，查询结果: %v", err)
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

	firstOutput := "first output\n" + strings.Repeat(".", 80)
	manager.emitSessionOutput("t1", session, []byte("[LumeTerm_EXIT_CODE_17]\n"+firstOutput+"\n"+endFirst+"\nshell prompt"))
	endSecond := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
	manager.emitSessionOutput("t1", session, []byte("second output\n"+endSecond+"\n"))

	for name, channel := range map[string]<-chan execTestCallResult{"first": first, "second": second} {
		select {
		case got := <-channel:
			if got.err != nil {
				t.Fatalf("%s 调用失败: %v", name, got.err)
			}
			if name == "first" && (got.result.ExitCode == nil || *got.result.ExitCode != 17 || got.result.Output != firstOutput) {
				t.Fatalf("应保留较早的退出码和标记前的输出: %+v", got)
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

func TestControlledCommandRemovesSplitMarkerWithoutLosingStderr(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager, stdins := newExecTestManager("t1")
		session := manager.sessions["t1"]
		defer manager.Disconnect("t1")
		done := make(chan execTestCallResult, 1)
		go func() {
			result, err := manager.ExecuteCommandInTerminal("t1", "echo test", "", false, "", "cmd", 5*time.Second)
			done <- execTestCallResult{result: result, err: err}
		}()
		marker := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdins["t1"].writes))
		split := len(marker) / 3
		manager.emitSessionOutput("t1", session, []byte("stdout\r\n[LumeTerm_EXIT_CODE_17]\r\n"+marker[:split]))
		synctest.Wait()
		manager.emitSessionOutputStream("t1", session, []byte("stderr one\r\n"), true)
		manager.emitSessionOutput("t1", session, []byte(marker[split:2*split]))
		manager.emitSessionOutputStream("t1", session, []byte("stderr two\r\n"), true)
		manager.emitSessionOutput("t1", session, []byte(marker[2*split:]+"\r\nshell prompt"))

		if got := <-done; got.err != nil || got.result.TimedOut || got.result.ExitCode == nil || *got.result.ExitCode != 17 ||
			got.result.Output != "stdout\n\nstderr one\nstderr two" {
			t.Fatalf("应移除结束标记的全部分片，并保留 stderr 和退出码: %+v", got)
		}
	})
}

func TestControlledCommandFindsCompletionWhenOutputTapIsFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager, stdins := newExecTestManager("t1")
		session := manager.sessions["t1"]
		defer manager.Disconnect("t1")
		entered, resume := make(chan struct{}), make(chan struct{}, 1)
		defer close(resume)
		done := make(chan execTestCallResult, 1)
		go func() {
			result, action, err := manager.ExecuteCommandInTerminalControlled("t1", "echo test", "", false, "", "cmd", 5*time.Second, nil, nil, nil, nil, func(string) {
				close(entered)
				<-resume
			})
			done <- execTestCallResult{result: result, action: action, err: err}
		}()
		marker := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdins["t1"].writes))
		manager.emitSessionOutput("t1", session, []byte("running\n"))
		<-entered

		manager.mu.RLock()
		var outputChannel chan []byte
		for ch := range session.outputTaps {
			outputChannel = ch
		}
		manager.mu.RUnlock()
		if outputChannel == nil {
			t.Fatal("执行中的命令应监听终端输出")
		}
		for range cap(outputChannel) {
			manager.emitSessionOutput("t1", session, []byte("."))
		}
		if len(outputChannel) != cap(outputChannel) {
			t.Fatal("输出缓冲区未填满")
		}
		split := len(marker) / 2
		manager.emitSessionOutput("t1", session, []byte("\r\n[LumeTerm_EXIT_CODE_1"))
		manager.emitSessionOutput("t1", session, []byte("7]\r\n"+marker[:split]))
		manager.emitSessionOutputStream("t1", session, []byte("stderr\r\n"), true)
		manager.emitSessionOutput("t1", session, []byte(marker[split:]+"\r\n"))
		resume <- struct{}{}

		if got := <-done; got.err != nil || got.result.TimedOut || got.result.ExitCode == nil || *got.result.ExitCode != 17 ||
			!strings.HasPrefix(got.result.Output, "running\n") || strings.Contains(got.result.Output, "LumeTerm") {
			t.Fatalf("输出缓冲丢包不应丢失命令完成状态或退出码: %+v", got)
		}
		synctest.Wait()
		if len(session.execGate) != 0 {
			t.Fatal("收到结束标记且写入结束后应归还令牌")
		}
	})
}

func TestControlledCommandRejectsUnconfirmedTerminalUntilMarkerAndWriteFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager, stdins := newExecTestManager("t1")
		session, stdin := manager.sessions["t1"], stdins["t1"]
		defer manager.Disconnect("t1")
		session.RemoteHistoryActive, session.PromptReady = true, true
		unblock := make(chan struct{}, 1)
		defer close(unblock)
		stdin.unblock = unblock
		control := make(chan aitypes.ToolExecutionAction, 1)
		first := make(chan execTestCallResult, 1)
		go func() {
			result, action, err := manager.ExecuteCommandInTerminalControlled("t1", "echo first", "", false, "", "cmd", time.Second, control, nil, nil, nil, func(string) {
				control <- aitypes.ToolExecutionActionContinue
			})
			first <- execTestCallResult{result: result, action: action, err: err}
		}()
		marker := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
		manager.emitSessionOutput("t1", session, []byte("running\n"))
		if got := <-first; got.err != nil || got.action != aitypes.ToolExecutionActionContinue {
			t.Fatalf("首条命令未转入后台: %+v", got)
		}

		queued := make(chan error, 1)
		go func() {
			_, err := manager.ExecuteCommandInTerminal("t1", "echo queued", "", false, "", "cmd", 5*time.Minute)
			queued <- err
		}()
		manager.markInteractiveSessionPromptReady("t1", session, 0)
		manager.emitSessionOutput("t1", session, []byte("[LumeTerm_END_othercommand]\n"))
		synctest.Wait()
		if len(queued) != 0 || len(stdin.writes) != 0 {
			t.Fatal("原时限内应继续排队，普通提示符或其他命令的标记不能放行")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		select {
		case err := <-queued:
			if !errors.Is(err, errTerminalExecUnconfirmed) {
				t.Fatalf("已排队的调用应收到终端状态无法确认的错误: %v", err)
			}
		default:
			t.Fatal("已排队的调用不应等到自身超时")
		}
		start := time.Now()
		if _, err := manager.ExecuteCommandInTerminal("t1", "echo retry", "", false, "", "cmd", 5*time.Minute); !errors.Is(err, errTerminalExecUnconfirmed) || !time.Now().Equal(start) {
			t.Fatalf("新调用应立即收到终端状态无法确认的错误: %v", err)
		}
		if len(session.execGate) != 1 || len(stdin.writes) != 0 {
			t.Fatal("无法确认时不能归还令牌或写入新命令")
		}

		manager.emitSessionOutput("t1", session, []byte(marker+"\n"))
		synctest.Wait()
		if len(session.execGate) != 1 || len(stdin.writes) != 0 {
			t.Fatal("收到迟到标记后仍需等待在途写入结束")
		}
		unblock <- struct{}{}
		synctest.Wait()
		if len(session.execGate) != 0 {
			t.Fatal("标记和写入均已完成后应恢复终端")
		}

		next := make(chan error, 1)
		go func() {
			result, err := manager.ExecuteCommandInTerminal("t1", "echo next", "", false, "", "cmd", time.Second)
			if result.TimedOut {
				err = context.DeadlineExceeded
			}
			next <- err
		}()
		nextMarker := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
		unblock <- struct{}{}
		manager.emitSessionOutput("t1", session, []byte(nextMarker+"\n"))
		if err := <-next; err != nil {
			t.Fatalf("终端恢复后下一条命令应能执行: %v", err)
		}
	})
}

func TestControlledCommandCompletionPreservesNewerInput(t *testing.T) {
	for _, tc := range []struct {
		name        string
		background  bool
		manualInput bool
	}{
		{name: "前台正常收尾"},
		{name: "前台收尾前有新输入", manualInput: true},
		{name: "后台正常收尾", background: true},
		{name: "后台收尾前有新输入", background: true, manualInput: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				manager, stdins := newExecTestManager("t1")
				session, stdin := manager.sessions["t1"], stdins["t1"]
				defer manager.Disconnect("t1")
				session.RemoteHistoryActive = true
				manager.WriteBytes("t1", []byte("echo previous\n"))
				waitForExecTestWrite(t, stdin.writes)
				session.PromptReady = true

				unblock := make(chan struct{}, 2)
				defer close(unblock)
				if tc.background {
					stdin.unblock = unblock
				}
				done := make(chan execTestCallResult, 1)
				go func() {
					result, err := manager.ExecuteCommandInTerminal("t1", "echo controlled", "", false, "", "cmd", 5*time.Second)
					done <- execTestCallResult{result: result, err: err}
				}()
				marker := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
				synctest.Wait()
				if !tc.background && tc.manualInput {
					manager.WriteBytes("t1", []byte("echo manual\n"))
				}
				manager.emitSessionOutput("t1", session, []byte(marker))
				if got := <-done; got.err != nil || got.result.TimedOut {
					t.Fatalf("收到结束标记后命令应正常返回: %+v", got)
				}
				if tc.background {
					if len(session.execGate) != 1 {
						t.Fatal("命令写入未返回时应由后台保留令牌")
					}
					if tc.manualInput {
						go manager.WriteBytes("t1", []byte("echo manual\n"))
						waitForExecTestWrite(t, stdin.writes)
						unblock <- struct{}{}
					}
					unblock <- struct{}{}
				}
				synctest.Wait()
				if len(session.execGate) != 0 {
					t.Fatal("命令收尾后应归还令牌")
				}
				if ready := session.PromptReady; ready != !tc.manualInput {
					t.Fatalf("终端空闲状态应为 %t，实际为 %t", !tc.manualInput, ready)
				}
			})
		})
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
				defer manager.markInteractiveSessionPromptReady("t1", session, 0)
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
				result, action, err := manager.ExecuteCommandInTerminalControlledContext(ctx, "t1", "echo test", "", false, "", "cmd", timeout, control, nil, nil, nil, nil)
				done <- execTestCallResult{result: result, action: action, err: err}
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
				wantAction := aitypes.ToolExecutionActionNone
				if tc.interrupt {
					wantAction = aitypes.ToolExecutionActionTerminateUnconfirmed
				}
				if got.action != wantAction || tc.cancel && (!errors.Is(got.err, context.Canceled) || got.result.TimedOut) ||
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

func TestControlledCommandTerminationDuringCommandWrite(t *testing.T) {
	for _, tc := range []struct {
		name      string
		timeout   time.Duration
		confirmed bool
		completed bool
		replaced  bool
	}{
		{name: "终止等待到期", timeout: 5 * time.Second},
		{name: "执行时限到期", timeout: time.Second},
		{name: "交接前收到结束标记", timeout: 5 * time.Second, confirmed: true},
		{name: "交接后收到结束标记", timeout: 5 * time.Second, completed: true},
		{name: "终端已被替换", timeout: 5 * time.Second, replaced: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				manager, stdins := newExecTestManager("t1")
				session := manager.sessions["t1"]
				defer manager.Disconnect("t1")
				stdin := stdins["t1"]
				unblock := make(chan struct{}, 1)
				defer close(unblock)
				stdin.unblock = unblock
				control := make(chan aitypes.ToolExecutionAction, 1)
				done := make(chan execTestCallResult, 1)
				go func() {
					result, action, err := manager.ExecuteCommandInTerminalControlled("t1", "echo test", "", false, "", "cmd", tc.timeout, control, nil, nil, nil, nil)
					done <- execTestCallResult{result: result, action: action, err: err}
				}()
				marker := extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
				control <- aitypes.ToolExecutionActionTerminate
				wantAction := aitypes.ToolExecutionActionTerminateUnconfirmed
				if tc.confirmed {
					synctest.Wait()
					manager.emitSessionOutput("t1", session, []byte(marker))
					wantAction = aitypes.ToolExecutionActionTerminate
				}
				select {
				case got := <-done:
					if got.err != nil || got.action != wantAction || got.result.TimedOut != (tc.timeout == time.Second) {
						t.Fatalf("终止结果应为 %q，实际: %+v", wantAction, got)
					}
				case <-time.After(4 * time.Second):
					t.Fatal("命令写入阻塞时，终止等待没有按时返回")
				}
				if len(session.execGate) != 1 || len(stdin.writes) != 0 {
					t.Fatal("命令写入结束前不能归还令牌或发送中断")
				}
				if tc.completed {
					split := len(marker) / 2
					manager.emitSessionOutput("t1", session, []byte(marker[:split]))
					manager.emitSessionOutput("t1", session, []byte(marker[split:]))
				}
				if tc.replaced {
					replacement := &execTestStdin{writes: make(chan string, 1)}
					manager.mu.Lock()
					manager.sessions["t1"] = &SessionData{Stdin: replacement}
					session.closeOutputTapsLocked()
					manager.mu.Unlock()
					defer func() {
						if len(replacement.writes) != 0 {
							t.Error("延迟中断不应发到替换后的终端")
						}
					}()
				}
				unblock <- struct{}{}
				if !tc.confirmed && !tc.completed && !tc.replaced {
					if data := waitForExecTestWrite(t, stdin.writes); data != "\x03" {
						t.Fatalf("后台应接续写入 Ctrl+C，实际写入 %q", data)
					}
					manager.emitSessionOutput("t1", session, []byte(marker))
					synctest.Wait()
					if len(session.execGate) != 1 {
						t.Fatal("中断写入仍阻塞时不能归还令牌")
					}
					unblock <- struct{}{}
				}
				synctest.Wait()
				if len(session.execGate) != 0 || len(stdin.writes) != 0 {
					t.Fatal("结束后应归还令牌，且不得多发或补发中断")
				}
			})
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

// 手动输入即接管：结束标记永远不来时，用户一旦在终端里操作，就要释放令牌，
// 否则该终端会永久卡在「无法确认终端已空闲」。
func TestControlledCommandManualInputReleasesUnconfirmedTerminal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager, stdins := newExecTestManager("t1")
		session, stdin := manager.sessions["t1"], stdins["t1"]
		defer manager.Disconnect("t1")
		session.RemoteHistoryActive, session.PromptReady = true, true
		control := make(chan aitypes.ToolExecutionAction, 1)
		first := make(chan execTestCallResult, 1)
		go func() {
			result, action, err := manager.ExecuteCommandInTerminalControlled("t1", "ping -c 100 example.com", "", false, "", "cmd", 5*time.Minute, control, nil, nil, nil, func(string) {
				control <- aitypes.ToolExecutionActionContinue
			})
			first <- execTestCallResult{result: result, action: action, err: err}
		}()
		_ = extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
		manager.emitSessionOutput("t1", session, []byte("PING example.com\n"))
		if got := <-first; got.err != nil || got.action != aitypes.ToolExecutionActionContinue {
			t.Fatalf("首条命令未转入后台: %+v", got)
		}

		manager.WriteBytes("t1", []byte("\r"))
		if data := waitForExecTestWrite(t, stdin.writes); data != "\r" {
			t.Fatalf("手动输入应写入终端，实际 %q", data)
		}
		time.Sleep(interactiveIdlePollInterval * 2)
		synctest.Wait()

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, release, _, _, err := manager.acquireTerminalExecGate(ctx, "t1", nil, nil, nil)
		if err != nil {
			t.Fatalf("手动接管后应释放终端: %v", err)
		}
		release()
	})
}

// 用户主动终止后结束标记可能随 Ctrl+C 丢失：shell 打出新提示符即证明前台命令已结束，
// 必须释放令牌，不能要求用户重连。
func TestControlledCommandTerminationReleasesWhenPromptReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager, stdins := newExecTestManager("t1")
		session, stdin := manager.sessions["t1"], stdins["t1"]
		defer manager.Disconnect("t1")
		session.RemoteHistoryActive, session.PromptReady = true, true
		control := make(chan aitypes.ToolExecutionAction, 1)
		first := make(chan execTestCallResult, 1)
		go func() {
			result, action, err := manager.ExecuteCommandInTerminalControlled("t1", "ping -c 100 example.com", "", false, "", "cmd", 5*time.Minute, control, nil, nil, nil, nil)
			first <- execTestCallResult{result: result, action: action, err: err}
		}()
		_ = extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
		manager.emitSessionOutput("t1", session, []byte("PING example.com\n"))
		control <- aitypes.ToolExecutionActionTerminate
		if data := waitForExecTestWrite(t, stdin.writes); data != "\x03" {
			t.Fatalf("终止应写入 Ctrl+C，实际写入 %q", data)
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if got := <-first; got.action != aitypes.ToolExecutionActionTerminateUnconfirmed {
			t.Fatalf("终止未确认时应收尾为 TerminateUnconfirmed: %+v", got)
		}

		// 结束标记不会再出现，只有 shell 回到提示符
		manager.mu.Lock()
		session.PromptReady = true
		manager.mu.Unlock()
		time.Sleep(interactiveIdlePollInterval * 2)
		synctest.Wait()

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, release, _, _, err := manager.acquireTerminalExecGate(ctx, "t1", nil, nil, nil)
		if err != nil {
			t.Fatalf("提示符回归后应释放终端: %v", err)
		}
		release()
	})
}

// 超时命令的结束标记丢失时，shell 回到提示符同样证明前台命令已结束，必须释放执行令牌。
func TestTimedOutCommandReleasesWhenPromptReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager, stdins := newExecTestManager("t1")
		session, stdin := manager.sessions["t1"], stdins["t1"]
		defer manager.Disconnect("t1")
		session.RemoteHistoryActive, session.PromptReady = true, true
		first := make(chan execTestCallResult, 1)
		go func() {
			result, err := manager.ExecuteCommandInTerminal("t1", "long task", "p", false, "/tmp", "cmd", 5*time.Second)
			first <- execTestCallResult{result: result, err: err}
		}()
		_ = extractExecTestEndMarker(t, waitForExecTestWrite(t, stdin.writes))
		manager.emitSessionOutput("t1", session, []byte("running\n"))
		if got := <-first; got.err != nil || !got.result.TimedOut {
			t.Fatalf("超时命令应返回 TimedOut: %+v", got)
		}
		if len(session.execGate) != 1 {
			t.Fatal("结束标记未到达前应继续占用令牌")
		}

		manager.mu.Lock()
		session.PromptReady = true
		manager.mu.Unlock()
		time.Sleep(interactiveIdlePollInterval * 2)
		synctest.Wait()

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, release, _, _, err := manager.acquireTerminalExecGate(ctx, "t1", nil, nil, nil)
		if err != nil {
			t.Fatalf("提示符回归后应释放终端: %v", err)
		}
		release()
	})
}
