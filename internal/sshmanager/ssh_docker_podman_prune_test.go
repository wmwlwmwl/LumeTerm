package sshmanager

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type scriptedSSHReply struct {
	stdout string
	stderr string
	status uint32
}

// newScriptedSSHClient 提供一个只服务单条 exec 的假 SSH 服务端，用于验证
// Podman 镜像清理的多命令编排（ls -> untag -> rmi -> 失败恢复），而不是只测参数拼接。
func newScriptedSSHClient(t *testing.T, handler func(command string) scriptedSSHReply) (*ssh.Client, *recordedExec) {
	t.Helper()

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(signer)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	recorder := &recordedExec{}
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func(conn net.Conn) {
				server, channels, requests, handshakeErr := ssh.NewServerConn(conn, serverConfig)
				if handshakeErr != nil {
					_ = conn.Close()
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(requests)
				for newChannel := range channels {
					if newChannel.ChannelType() != "session" {
						_ = newChannel.Reject(ssh.UnknownChannelType, "only session")
						continue
					}
					channel, channelRequests, acceptErr := newChannel.Accept()
					if acceptErr != nil {
						continue
					}
					go func() {
						// handler 在本 goroutine 内执行：即使其中用 t.Fatalf 报告失败
						// （触发 Goexit），defer 也会关闭通道，调用方不必等命令超时。
						defer channel.Close()
						for request := range channelRequests {
							if request.Type != "exec" {
								if request.WantReply {
									_ = request.Reply(false, nil)
								}
								continue
							}
							var payload struct{ Command string }
							_ = ssh.Unmarshal(request.Payload, &payload)
							recorder.add(payload.Command)
							if request.WantReply {
								_ = request.Reply(true, nil)
							}
							reply := handler(payload.Command)
							if reply.stdout != "" {
								_, _ = channel.Write([]byte(reply.stdout))
							}
							if reply.stderr != "" {
								_, _ = channel.Stderr().Write([]byte(reply.stderr))
							}
							_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{reply.status}))
							return
						}
					}()
				}
			}(conn)
		}
	}()

	dialer := net.Dialer{Timeout: 2 * time.Second}
	clientConn, err := dialer.Dial("tcp", listener.Addr().String())
	if err != nil {
		_ = listener.Close()
		t.Fatal(err)
	}
	sshConn, channels, requests, err := ssh.NewClientConn(clientConn, listener.Addr().String(), &ssh.ClientConfig{
		User: "test", HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 2 * time.Second,
	})
	if err != nil {
		_ = clientConn.Close()
		_ = listener.Close()
		t.Fatal(err)
	}
	client := ssh.NewClient(sshConn, channels, requests)
	t.Cleanup(func() {
		_ = client.Close()
		_ = clientConn.Close()
		_ = listener.Close()
		select {
		case <-serverDone:
		case <-time.After(2 * time.Second):
			t.Error("假 SSH 服务端未退出")
		}
	})
	return client, recorder
}

func newRawPodmanPruneTestManager(t *testing.T, handler func(string) scriptedSSHReply) (*SSHManager, *recordedExec) {
	t.Helper()
	client, recorder := newScriptedSSHClient(t, handler)
	manager := NewSSHManager()
	manager.clients["conn-prune"] = &sshClientEntry{Client: client}
	manager.sessions["session-prune"] = &SessionData{ConnKey: "conn-prune"}
	return manager, recorder
}

func newPodmanPruneTestManager(t *testing.T, handler func(string) scriptedSSHReply) (*SSHManager, *recordedExec) {
	t.Helper()
	return newRawPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case isPodmanImagePruneLockAcquire(command):
			return scriptedSSHReply{stdout: dockerComposeFlockGuardMarker + "\n"}
		case isPodmanImagePruneLockRelease(command):
			return scriptedSSHReply{}
		default:
			return handler(command)
		}
	})
}

func isPodmanImagePruneLockAcquire(command string) bool {
	return strings.Contains(command, podmanImagePruneLockName) &&
		strings.Contains(command, `mkdir "$lock"`)
}

func isPodmanImagePruneLockRelease(command string) bool {
	return strings.Contains(command, podmanImagePruneLockName) &&
		strings.Contains(command, `current=$(cat "$lock/token"`)
}

func podmanPruneOperationCommands(commands []string) []string {
	ops := make([]string, 0, len(commands))
	for _, command := range commands {
		if isPodmanImagePruneLockAcquire(command) || isPodmanImagePruneLockRelease(command) {
			continue
		}
		ops = append(ops, command)
	}
	return ops
}

func isPodmanImagePruneJournalList(command string) bool {
	return strings.Contains(command, podmanImagePruneJournalRoot) && strings.Contains(command, "for f in")
}

func isPodmanImagePruneJournalWrite(command string) bool {
	return strings.Contains(command, podmanImagePruneJournalRoot) && strings.Contains(command, ".pending.XXXXXX")
}

func isPodmanImagePruneJournalRemove(command string) bool {
	return strings.Contains(command, `rm -f "`+podmanImagePruneJournalRoot+`/`)
}

func capturePodmanImagePruneJournalWrite(t *testing.T, command string) (string, string) {
	t.Helper()
	const payloadPrefix = "printf '%s' '"
	start := strings.Index(command, payloadPrefix)
	if start < 0 {
		t.Fatalf("journal write command missing payload: %s", command)
	}
	rest := command[start+len(payloadPrefix):]
	end := strings.Index(rest, "' | base64 -d")
	if end < 0 {
		t.Fatalf("journal write command missing payload terminator: %s", command)
	}
	decoded, err := base64.StdEncoding.DecodeString(rest[:end])
	if err != nil {
		t.Fatalf("journal write payload is not valid base64: %v", err)
	}
	const targetPrefix = `mv -f "$tmp" "`
	targetStart := strings.Index(command, targetPrefix)
	if targetStart < 0 {
		t.Fatalf("journal write command missing target path: %s", command)
	}
	targetRest := command[targetStart+len(targetPrefix):]
	targetEnd := strings.Index(targetRest, `"`)
	if targetEnd < 0 {
		t.Fatalf("journal write command target path unterminated: %s", command)
	}
	return targetRest[:targetEnd], string(decoded)
}

func TestPodmanUnusedImagePruneUsesExplicitIDUntagAndNeverTagNamesInRMI(t *testing.T) {
	id := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	engine := containerEngine{Kind: containerEnginePodman}
	list := `[{"Id":"` + id + `","Names":["localhost/app:two","localhost/app:one"],"Containers":0}]`
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case isPodmanImagePruneJournalList(command), isPodmanImagePruneJournalWrite(command), isPodmanImagePruneJournalRemove(command):
			return scriptedSSHReply{}
		case strings.Contains(command, "'image' 'ls' '--format' 'json'"):
			return scriptedSSHReply{stdout: list}
		case strings.Contains(command, "'untag'"):
			return scriptedSSHReply{}
		case strings.Contains(command, "'image' 'rm' '--ignore' '--no-prune'"):
			return scriptedSSHReply{stdout: "Deleted: " + id + "\n"}
		default:
			t.Errorf("unexpected command: %s", command)
			return scriptedSSHReply{status: 1}
		}
	})

	result := manager.podmanUnusedImagePrune("session-prune", engine)
	if success, _ := result["success"].(bool); !success || result["count"] != 1 {
		t.Fatalf("normal prune should delete one image: %#v", result)
	}
	commands := recorder.all()
	if len(commands) != 8 || !isPodmanImagePruneLockAcquire(commands[0]) || !isPodmanImagePruneLockRelease(commands[len(commands)-1]) {
		t.Fatalf("prune must hold the account-wide remote lock from recovery to final clear: %#v", commands)
	}
	operations := podmanPruneOperationCommands(commands)
	if len(operations) != 6 {
		t.Fatalf("expected journal read + ls + journal write + untag + rmi + journal clear, got %d: %#v", len(operations), operations)
	}
	for _, command := range operations {
		if !strings.Contains(command, podmanImagePruneLockLostMarker) || !strings.Contains(command, `cat "$lock/token"`) {
			t.Fatalf("prune step must verify the lock token before mutating: %s", command)
		}
		if !strings.Contains(command, podmanImagePruneUntagGuardName) || !strings.Contains(command, "flock -w 5 8") {
			t.Fatalf("prune step must confirm no previous untag is still running: %s", command)
		}
	}
	if !isPodmanImagePruneJournalWrite(operations[2]) {
		// 记录内容经过 base64 编码；实际恢复行为由独立用例覆盖。
		t.Fatalf("journal must be persisted before untag: %s", operations[2])
	}
	if !strings.Contains(operations[3], `'untag' '`+id+`' 'localhost/app:one' 'localhost/app:two'`) {
		t.Fatalf("untag must be scoped by image ID and sorted snapshot tags: %s", operations[3])
	}
	if !strings.HasSuffix(operations[4], `'image' 'rm' '--ignore' '--no-prune' '`+id+`'`) {
		t.Fatalf("rmi must receive only the image ID: %s", operations[4])
	}
	if strings.Contains(operations[4], "localhost/app:") {
		t.Fatalf("rmi must never contain mutable tag names: %s", operations[4])
	}
	if !isPodmanImagePruneJournalRemove(operations[5]) {
		t.Fatalf("journal must be cleared after deletion: %s", operations[5])
	}
}

func TestPodmanUnusedImagePruneRejectsWhenAnotherTerminalHoldsLock(t *testing.T) {
	manager, recorder := newRawPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		if isPodmanImagePruneLockAcquire(command) {
			return scriptedSSHReply{stderr: podmanImagePruneLockedMarker + "\n", status: 1}
		}
		t.Errorf("a second prune must not run any operation while the lock is held: %s", command)
		return scriptedSSHReply{status: 1}
	})
	result := manager.podmanUnusedImagePrune("session-prune", containerEngine{Kind: containerEnginePodman})
	if success, _ := result["success"].(bool); success {
		t.Fatalf("lock contention must fail cleanly: %#v", result)
	}
	if message := toDockerString(result["message"]); !strings.Contains(message, "另一个终端正在清理未使用镜像") {
		t.Fatalf("lock contention message should explain retry: %q", message)
	}
	commands := recorder.all()
	if len(commands) != 1 || !isPodmanImagePruneLockAcquire(commands[0]) {
		t.Fatalf("only the lock acquisition should run: %#v", commands)
	}
}

func TestPodmanUnusedImagePruneStopsWhenLockTokenIsLost(t *testing.T) {
	id := "3333333333333333333333333333333333333333333333333333333333333333"
	list := `[{"Id":"` + id + `","Names":["localhost/app:one"],"Containers":0}]`
	lockedOut := false
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case strings.Contains(command, "'image' 'ls' '--format' 'json'"):
			return scriptedSSHReply{stdout: list}
		case strings.Contains(command, "'untag'"):
			lockedOut = true
			return scriptedSSHReply{stderr: podmanImagePruneLockLostMarker + "\n", status: 97}
		case lockedOut:
			return scriptedSSHReply{stderr: podmanImagePruneLockLostMarker + "\n", status: 97}
		default:
			return scriptedSSHReply{}
		}
	})
	result := manager.podmanUnusedImagePrune("session-prune", containerEngine{Kind: containerEnginePodman})
	if success, _ := result["success"].(bool); success {
		t.Fatalf("losing the lock must abort the prune: %#v", result)
	}
	if message := toDockerString(result["message"]); !strings.Contains(message, "镜像清理锁已失效") {
		t.Fatalf("lock loss should be reported clearly: %q", message)
	}
	for _, command := range recorder.all() {
		if strings.Contains(command, "'image' 'rm'") {
			t.Fatalf("prune must not remove the image after losing the lock: %s", command)
		}
		if isPodmanImagePruneJournalRemove(command) {
			t.Fatalf("prune must keep the recovery journal after losing the lock: %s", command)
		}
	}
}

func TestPodmanUnusedImagePruneReportsLockReleaseFailureWithCount(t *testing.T) {
	id := "4444444444444444444444444444444444444444444444444444444444444444"
	list := `[{"Id":"` + id + `","Names":["localhost/app:one"],"Containers":0}]`
	releaseCalls := 0
	manager, _ := newRawPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case isPodmanImagePruneLockAcquire(command):
			return scriptedSSHReply{stdout: dockerComposeFlockGuardMarker + "\n"}
		case isPodmanImagePruneLockRelease(command):
			releaseCalls++
			return scriptedSSHReply{stderr: "lock release denied\n", status: 1}
		case isPodmanImagePruneJournalList(command), isPodmanImagePruneJournalWrite(command), isPodmanImagePruneJournalRemove(command):
			return scriptedSSHReply{}
		case strings.Contains(command, "'image' 'ls' '--format' 'json'"):
			return scriptedSSHReply{stdout: list}
		case strings.Contains(command, "'untag'"):
			return scriptedSSHReply{}
		case strings.Contains(command, "'image' 'rm' '--ignore' '--no-prune'"):
			return scriptedSSHReply{stdout: "Deleted: " + id + "\n"}
		default:
			t.Errorf("unexpected command: %s", command)
			return scriptedSSHReply{status: 1}
		}
	})
	result := manager.podmanUnusedImagePrune("session-prune", containerEngine{Kind: containerEnginePodman})
	if success, _ := result["success"].(bool); success {
		t.Fatalf("lock release failure must be surfaced as a failed result: %#v", result)
	}
	if result["count"] != 1 {
		t.Fatalf("removed count must be preserved: %#v", result)
	}
	message := toDockerString(result["message"])
	if !strings.Contains(message, "已清理 1 个镜像") || !strings.Contains(message, "镜像清理锁释放失败") {
		t.Fatalf("failure message must include count and lock warning: %q", message)
	}
	if releaseCalls != 3 {
		t.Fatalf("guarded lock release should be retried 3 times, got %d", releaseCalls)
	}
}

func TestPodmanUnusedImagePruneKeepsJournalWhenPreviousUntagMayStillRun(t *testing.T) {
	id := "5555555555555555555555555555555555555555555555555555555555555555"
	list := `[{"Id":"` + id + `","Names":["localhost/app:one"],"Containers":0}]`
	untagIssued := false
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case strings.Contains(command, "'image' 'ls' '--format' 'json'"):
			return scriptedSSHReply{stdout: list}
		case strings.Contains(command, "'untag'"):
			untagIssued = true
			return scriptedSSHReply{stderr: "command timed out\n", status: 1}
		case untagIssued:
			// 模拟旧 untag 仍在远端持锁：后续命令拿不到 untag 守卫。
			return scriptedSSHReply{stderr: podmanImagePruneUntagBusyMarker + "\n", status: 96}
		default:
			return scriptedSSHReply{}
		}
	})
	result := manager.podmanUnusedImagePrune("session-prune", containerEngine{Kind: containerEnginePodman})
	if success, _ := result["success"].(bool); success {
		t.Fatalf("busy untag guard must abort restore/cleanup: %#v", result)
	}
	if message := toDockerString(result["message"]); !strings.Contains(message, "仍在远端执行") {
		t.Fatalf("message should explain the previous untag may still be running: %q", message)
	}
	for _, command := range recorder.all() {
		if strings.Contains(command, "'image' 'rm'") {
			t.Fatalf("prune must not remove the image while an old untag may still run: %s", command)
		}
		if isPodmanImagePruneJournalRemove(command) {
			t.Fatalf("prune must keep the recovery journal while an old untag may still run: %s", command)
		}
	}
}

func TestPodmanImagePruneLockScriptsUseGuardAndStaleReclaim(t *testing.T) {
	acquire := dockerRemoteTokenLockAcquireScript(
		podmanImagePruneLockParent,
		podmanImagePruneLockExpr(),
		"token-prune",
		podmanImagePruneLockStaleSeconds,
		podmanImagePruneLockedMarker,
		"镜像清理锁",
	)
	for _, want := range []string{"flock -w 10 9", `guard="$lock.guard"`, "use_flock=1", podmanImagePruneLockedMarker, `mkdir "$lock"`, "300", "token-prune"} {
		if !strings.Contains(acquire, want) {
			t.Fatalf("prune lock acquire script missing %q: %s", want, acquire)
		}
	}
	release := dockerRemoteTokenLockReleaseScript(podmanImagePruneLockExpr(), "token-prune")
	for _, want := range []string{"podman-image-prune.lock", `current=$(cat "$lock/token"`, "[ -z \"$current\" ]", "token-prune", "flock -w 10 9", dockerRemoteLockReleaseFailedMarker} {
		if !strings.Contains(release, want) {
			t.Fatalf("prune lock release script missing %q: %s", want, release)
		}
	}
}

func TestPodmanUnusedImagePruneSkipsRetargetedTagAfterRestoringOwnTags(t *testing.T) {
	id := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	otherID := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	engine := containerEngine{Kind: containerEnginePodman}
	list := `[{"Id":"` + id + `","Names":["localhost/app:one","localhost/app:two"],"Containers":0}]`
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case isPodmanImagePruneJournalList(command), isPodmanImagePruneJournalWrite(command), isPodmanImagePruneJournalRemove(command):
			return scriptedSSHReply{}
		case strings.Contains(command, "'image' 'ls' '--format' 'json'"):
			return scriptedSSHReply{stdout: list}
		case strings.Contains(command, "'untag'"):
			// Podman 对显式 ID 校验每个标签；第二个标签已指向其它镜像，整条命令报错。
			return scriptedSSHReply{stderr: "Error: localhost/app:two: tag not known\n", status: 125}
		case strings.Contains(command, "'image' 'inspect' '--format' '{{.Id}}'"):
			return scriptedSSHReply{stdout: id + "\n"}
		case strings.Contains(command, "'image' 'inspect'") && strings.Contains(command, "localhost/app:one"):
			return scriptedSSHReply{stderr: "Error: localhost/app:one: image not known\n", status: 125}
		case strings.Contains(command, "'image' 'inspect'") && strings.Contains(command, "localhost/app:two"):
			return scriptedSSHReply{stdout: otherID + "\n"}
		case strings.Contains(command, "'tag'"):
			return scriptedSSHReply{}
		default:
			t.Errorf("untag drift must not reach rmi or tag the moved ref: %s", command)
			return scriptedSSHReply{status: 1}
		}
	})

	result := manager.podmanUnusedImagePrune("session-prune", engine)
	if success, _ := result["success"].(bool); !success || result["count"] != 0 {
		t.Fatalf("concurrently retargeted tag should be skipped safely: %#v", result)
	}
	commands := recorder.all()
	var restored []string
	for _, command := range commands {
		if strings.Contains(command, "'image' 'rm'") {
			t.Fatalf("rmi must not run after tag drift: %s", command)
		}
		if strings.Contains(command, "'tag'") {
			restored = append(restored, command)
		}
	}
	if len(restored) != 1 || !strings.Contains(restored[0], `'tag' '`+id+`' 'localhost/app:one'`) {
		t.Fatalf("only the tag that still belongs to this image should be restored: %#v", restored)
	}
}

func TestPodmanUnusedImagePruneSkipsImageDeletedBeforeUntag(t *testing.T) {
	id := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	engine := containerEngine{Kind: containerEnginePodman}
	list := `[{"Id":"` + id + `","Names":["localhost/gone:1"],"Containers":0}]`
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case isPodmanImagePruneJournalList(command), isPodmanImagePruneJournalWrite(command), isPodmanImagePruneJournalRemove(command):
			return scriptedSSHReply{}
		case strings.Contains(command, "'image' 'ls' '--format' 'json'"):
			return scriptedSSHReply{stdout: list}
		case strings.Contains(command, "'untag'"):
			return scriptedSSHReply{stderr: "Error: " + id + ": image not known\n", status: 125}
		case strings.Contains(command, "'image' 'inspect'") && strings.Contains(command, id):
			return scriptedSSHReply{stderr: "Error: " + id + ": image not known\n", status: 125}
		default:
			t.Errorf("concurrently deleted image must be skipped without tag restore or rmi: %s", command)
			return scriptedSSHReply{status: 1}
		}
	})
	result := manager.podmanUnusedImagePrune("session-prune", engine)
	if success, _ := result["success"].(bool); !success || result["count"] != 0 {
		t.Fatalf("already deleted target should be treated as concurrent skip: %#v", result)
	}
	commands := podmanPruneOperationCommands(recorder.all())
	if len(commands) != 6 {
		t.Fatalf("expected journal read + ls + journal write + untag + existence check + journal clear, got %#v", commands)
	}
	for _, command := range commands {
		if strings.Contains(command, "'tag'") || strings.Contains(command, "'image' 'rm'") {
			t.Fatalf("no tag restore or rmi should run for vanished target: %s", command)
		}
	}
}

func TestPodmanUnusedImagePruneRestoresTagsOnConcurrentNewTagAndGenericFailure(t *testing.T) {
	id := "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	engine := containerEngine{Kind: containerEnginePodman}
	list := `[{"Id":"` + id + `","Names":["localhost/app:one","localhost/app:two"],"Containers":0}]`

	for _, tc := range []struct {
		name       string
		rmErr      string
		wantOK     bool
		wantErrMsg string
	}{
		{name: "new tag added during prune", rmErr: "Error: unable to delete image by ID with more than one tag: please force removal\n", wantOK: true},
		{name: "generic storage failure", rmErr: "Error: write storage: input/output error\n", wantOK: false, wantErrMsg: "已恢复"},
		{name: "container started during prune", rmErr: "Error: image used by ccccc: image is in use by a container\n", wantOK: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
				switch {
				case isPodmanImagePruneJournalList(command), isPodmanImagePruneJournalWrite(command), isPodmanImagePruneJournalRemove(command):
					return scriptedSSHReply{}
				case strings.Contains(command, "'image' 'ls' '--format' 'json'"):
					return scriptedSSHReply{stdout: list}
				case strings.Contains(command, "'untag'"):
					return scriptedSSHReply{}
				case strings.Contains(command, "'image' 'rm' '--ignore' '--no-prune'"):
					return scriptedSSHReply{stderr: tc.rmErr, status: 125}
				case strings.Contains(command, "'image' 'inspect' '--format' '{{.Id}}'"):
					return scriptedSSHReply{stdout: id + "\n"}
				case strings.Contains(command, "'image' 'inspect'"):
					return scriptedSSHReply{stderr: "image not known\n", status: 125}
				case strings.Contains(command, "'tag'"):
					return scriptedSSHReply{}
				default:
					t.Errorf("unexpected command: %s", command)
					return scriptedSSHReply{status: 1}
				}
			})
			result := manager.podmanUnusedImagePrune("session-prune", engine)
			success, _ := result["success"].(bool)
			if success != tc.wantOK {
				t.Fatalf("success=%v want %v: %#v", success, tc.wantOK, result)
			}
			if tc.wantErrMsg != "" && !strings.Contains(toDockerString(result["message"]), tc.wantErrMsg) {
				t.Fatalf("error should say tags restored, got %q", toDockerString(result["message"]))
			}
			commands := recorder.all()
			var restored []string
			for _, command := range commands {
				if strings.Contains(command, "'tag'") {
					restored = append(restored, command)
				}
			}
			if len(restored) != 2 ||
				!strings.Contains(restored[0], "localhost/app:one") ||
				!strings.Contains(restored[1], "localhost/app:two") {
				t.Fatalf("every snapshot tag must be restored after rmi failure: %#v", restored)
			}
		})
	}
}

func TestPodmanUnusedImagePruneRecoversPendingJournalAfterInterruption(t *testing.T) {
	id := "1111111111111111111111111111111111111111111111111111111111111111"
	journal, err := json.Marshal(podmanImagePruneJournal{ID: id, Refs: []string{"localhost/app:one", "localhost/app:two"}})
	if err != nil {
		t.Fatal(err)
	}
	journalLine := sha256Hex(normalizeDockerImageID(id)) + ".json\t" + base64.StdEncoding.EncodeToString(journal) + "\n"
	removedJournal := false
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case isPodmanImagePruneJournalList(command):
			return scriptedSSHReply{stdout: journalLine}
		case strings.Contains(command, "'image' 'inspect' '--format' '{{.Id}}'"):
			return scriptedSSHReply{stdout: id + "\n"}
		case strings.Contains(command, "'image' 'inspect'") && strings.Contains(command, "localhost/app:"):
			return scriptedSSHReply{stderr: "Error: image not known\n", status: 125}
		case strings.Contains(command, "'tag'") && strings.Contains(command, id):
			return scriptedSSHReply{}
		case isPodmanImagePruneJournalRemove(command):
			removedJournal = true
			return scriptedSSHReply{}
		case strings.Contains(command, "'image' 'ls' '--format' 'json'"):
			return scriptedSSHReply{stdout: "[]"}
		default:
			t.Errorf("unexpected command: %s", command)
			return scriptedSSHReply{status: 1}
		}
	})
	result := manager.podmanUnusedImagePrune("session-prune", containerEngine{Kind: containerEnginePodman})
	if success, _ := result["success"].(bool); !success || result["count"] != 0 {
		t.Fatalf("pending journal should be recovered before a new prune: %#v", result)
	}
	if !removedJournal {
		t.Fatal("journal must be cleared only after its tags are restored")
	}
	restored := make([]string, 0, 2)
	for _, command := range recorder.all() {
		if strings.Contains(command, "'tag'") && strings.Contains(command, id) {
			restored = append(restored, command)
		}
		if strings.Contains(command, "'image' 'rm'") {
			t.Fatalf("recovery must happen before any new image removal: %s", command)
		}
	}
	if len(restored) != 2 ||
		!strings.Contains(restored[0], "'localhost/app:one'") ||
		!strings.Contains(restored[1], "'localhost/app:two'") {
		t.Fatalf("all missing snapshot tags should be restored from the durable journal: %#v", restored)
	}
}

func TestPodmanUnusedImagePruneKeepsJournalWhenImmediateRestoreFails(t *testing.T) {
	id := "2222222222222222222222222222222222222222222222222222222222222222"
	list := `[{"Id":"` + id + `","Names":["localhost/app:one"],"Containers":0}]`
	journalExists := false
	writtenPath, writtenPayload := "", ""
	listCalls, rmiCalls, tagCalls, removeCalls := 0, 0, 0, 0
	manager, _ := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case isPodmanImagePruneJournalList(command):
			if journalExists {
				// 重试读取时返回写入命令实际落盘的内容，验证写入与读取协议一致。
				return scriptedSSHReply{stdout: sha256Hex(normalizeDockerImageID(id)) + ".json\t" + base64.StdEncoding.EncodeToString([]byte(writtenPayload)) + "\n"}
			}
			return scriptedSSHReply{}
		case isPodmanImagePruneJournalWrite(command):
			writtenPath, writtenPayload = capturePodmanImagePruneJournalWrite(t, command)
			journalExists = true
			return scriptedSSHReply{}
		case isPodmanImagePruneJournalRemove(command):
			removeCalls++
			journalExists = false
			return scriptedSSHReply{}
		case strings.Contains(command, "'image' 'ls' '--format' 'json'"):
			listCalls++
			return scriptedSSHReply{stdout: list}
		case strings.Contains(command, "'untag'"):
			return scriptedSSHReply{}
		case strings.Contains(command, "'image' 'rm' '--ignore' '--no-prune'"):
			rmiCalls++
			return scriptedSSHReply{stderr: "Error: write storage: input/output error\n", status: 125}
		case strings.Contains(command, "'image' 'inspect' '--format' '{{.Id}}'"):
			return scriptedSSHReply{stdout: id + "\n"}
		case strings.Contains(command, "'image' 'inspect'"):
			return scriptedSSHReply{stderr: "Error: dial tcp: i/o timeout\n", status: 125}
		case strings.Contains(command, "'tag'"):
			tagCalls++
			return scriptedSSHReply{}
		default:
			t.Errorf("unexpected command: %s", command)
			return scriptedSSHReply{status: 1}
		}
	})
	first := manager.podmanUnusedImagePrune("session-prune", containerEngine{Kind: containerEnginePodman})
	if success, _ := first["success"].(bool); success {
		t.Fatalf("restore failure should be reported: %#v", first)
	}
	if message := toDockerString(first["message"]); !strings.Contains(message, "恢复目标镜像标签失败") || !strings.Contains(message, "待恢复记录已保留") {
		t.Fatalf("failure must say the durable record was kept for retry: %q", message)
	}
	if writtenPath != podmanImagePruneJournalPath(id) {
		t.Fatalf("journal must be written to the hashed image path: got %q want %q", writtenPath, podmanImagePruneJournalPath(id))
	}
	var persisted podmanImagePruneJournal
	if err := json.Unmarshal([]byte(writtenPayload), &persisted); err != nil {
		t.Fatalf("written journal payload must be valid JSON: %v (%q)", err, writtenPayload)
	}
	if persisted.ID != id || len(persisted.Refs) != 1 || persisted.Refs[0] != "localhost/app:one" {
		t.Fatalf("written journal payload lost the image snapshot: %#v", persisted)
	}
	if journalExists != true || removeCalls != 0 || tagCalls != 0 {
		t.Fatalf("journal must remain and ambiguous inspect must not tag: exists=%v remove=%d tag=%d", journalExists, removeCalls, tagCalls)
	}
	if listCalls != 1 || rmiCalls != 1 {
		t.Fatalf("first run should prune exactly once: list=%d rmi=%d", listCalls, rmiCalls)
	}

	second := manager.podmanUnusedImagePrune("session-prune", containerEngine{Kind: containerEnginePodman})
	if success, _ := second["success"].(bool); success || !strings.Contains(toDockerString(second["message"]), "上次未完成的镜像标签恢复失败") {
		t.Fatalf("a later run must retry the pending recovery and abort pruning: %#v", second)
	}
	if listCalls != 1 || rmiCalls != 1 || journalExists != true || removeCalls != 0 {
		t.Fatalf("failed recovery must not start another prune or drop the journal: list=%d rmi=%d exists=%v remove=%d", listCalls, rmiCalls, journalExists, removeCalls)
	}
}

func TestPullPodmanComposeImagesFailsForAnyRemoteImageIncludingBuildable(t *testing.T) {
	engine := containerEngine{Kind: containerEnginePodman, ComposeKind: containerComposePodmanStandalone}
	for _, tc := range []struct {
		name    string
		config  string
		wantErr bool
	}{
		{
			name:    "qualified image with build cannot silently fall back",
			config:  "services:\n  web:\n    build: .\n    image: registry.example.com/team/web:dev\n",
			wantErr: true,
		},
		{
			name:    "same image also used without build must fail",
			config:  "services:\n  web:\n    build: .\n    image: registry.example.com/team/web:dev\n  worker:\n    image: registry.example.com/team/web:dev\n",
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
				switch {
				case strings.Contains(command, "podman-compose") && strings.HasSuffix(command, " config"):
					return scriptedSSHReply{stdout: tc.config}
				case strings.Contains(command, "'pull' 'registry.example.com/team/web:dev'"):
					return scriptedSSHReply{stdout: "pull failed stdout", stderr: "Error: manifest unknown\n", status: 125}
				default:
					t.Errorf("unexpected command: %s", command)
					return scriptedSSHReply{status: 1}
				}
			})
			output, err := manager.pullPodmanComposeImages("session-prune", engine, `"/srv/app"`, "demo", "")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v, output=%s", err, tc.wantErr, output)
			}
			pullCalls := 0
			for _, command := range recorder.all() {
				if strings.Contains(command, "'pull'") {
					pullCalls++
				}
			}
			if pullCalls != 1 {
				t.Fatalf("expected exactly one pull attempt, got %d", pullCalls)
			}
		})
	}
}

func TestVerifyPodmanComposeConfigFilesDropsUnverifiableGuesses(t *testing.T) {
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		if command == "test -f '/srv/config/current.yaml'" {
			return scriptedSSHReply{status: 1}
		}
		if command == "test -f '/srv/app/compose.yaml' && test -f '/srv/app/extra.yaml'" {
			return scriptedSSHReply{}
		}
		t.Errorf("unexpected file verification command: %s", command)
		return scriptedSSHReply{status: 1}
	})
	status := map[string]map[string]interface{}{
		// 首文件是 current.yaml -> /srv/config/demo.compose.yaml 的软链接时，
		// 标签反推的 /srv/config/current.yaml 不存在，必须降级为路径未知。
		"symlinked": {"ConfigFiles": "/srv/config/current.yaml"},
		"normal":    {"ConfigFiles": "/srv/app/compose.yaml,/srv/app/extra.yaml"},
		"unknown":   {"ConfigFiles": ""},
	}
	manager.verifyPodmanComposeConfigFiles("session-prune", status)
	if got := toDockerString(status["symlinked"]["ConfigFiles"]); got != "" {
		t.Fatalf("missing guessed config path should be cleared: %q", got)
	}
	if got := toDockerString(status["normal"]["ConfigFiles"]); got != "/srv/app/compose.yaml,/srv/app/extra.yaml" {
		t.Fatalf("existing config paths should be kept: %q", got)
	}
	if len(recorder.all()) != 2 {
		t.Fatalf("empty config should not trigger remote check: %#v", recorder.all())
	}
}

func TestRestorePodmanImageTagsDoesNotTagOnInspectionTransportError(t *testing.T) {
	id := "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case strings.Contains(command, "'image' 'inspect' '--format' '{{.Id}}'"):
			return scriptedSSHReply{stdout: id + "\n"}
		case strings.Contains(command, "'image' 'inspect'"):
			return scriptedSSHReply{stderr: "Error: dial tcp: i/o timeout\n", status: 125}
		default:
			t.Errorf("transport error during inspect must not be followed by tag/untag/rmi: %s", command)
			return scriptedSSHReply{status: 1}
		}
	})
	err := (&podmanImagePruneRun{
		manager: manager, sessionID: "session-prune", engine: containerEngine{Kind: containerEnginePodman}, lockToken: "test-token",
	}).restoreImageTags(podmanImageRemoval{
		ID: id, Refs: []string{"localhost/app:one"},
	})
	if err == nil || !strings.Contains(err.Error(), "检查标签") {
		t.Fatalf("restore should fail clearly instead of treating inspect error as missing tag: %v", err)
	}
	for _, command := range recorder.all() {
		if strings.Contains(command, "'tag'") {
			t.Fatalf("podman tag must not run after ambiguous inspect failure: %s", command)
		}
	}
}

func TestDockerOperationExecutesWithResolvedEngineSnapshot(t *testing.T) {
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		return scriptedSSHReply{}
	})
	manager.containerEngines.setPreference("session-prune", containerEnginePodman)
	if !manager.containerEngines.cacheIfUnchanged("session-prune", containerEnginePodman, containerEngine{
		Kind: containerEnginePodman, Ready: true, Version: "5.3.0", ComposeProbed: true,
	}) {
		t.Fatal("failed to seed engine snapshot")
	}
	result, err := manager.DockerOperation("session-prune", "container.remove", map[string]interface{}{
		"id": "c1", "expectedEngine": "podman",
	})
	if err != nil {
		t.Fatal(err)
	}
	if success, _ := result["success"].(bool); !success {
		t.Fatalf("matching expected engine should execute: %#v", result)
	}
	commands := recorder.all()
	if len(commands) != 1 || commands[0] != "LC_ALL=C podman 'rm' '-f' 'c1'" {
		t.Fatalf("operation did not use resolved podman snapshot: %#v", commands)
	}
	// 切到 Docker 后，旧页面携带 expectedEngine=podman 的请求应在解析阶段被拒绝。
	manager.containerEngines.setPreference("session-prune", containerEngineDocker)
	manager.containerEngines.cacheIfUnchanged("session-prune", containerEngineDocker, containerEngine{
		Kind: containerEngineDocker, Ready: true, Version: "27.1.1", ComposeProbed: true,
	})
	before := len(recorder.all())
	result, err = manager.DockerOperation("session-prune", "container.remove", map[string]interface{}{
		"id": "c1", "expectedEngine": "podman",
	})
	if err != nil {
		t.Fatal(err)
	}
	if success, _ := result["success"].(bool); success || len(recorder.all()) != before {
		t.Fatalf("requests bound to the old engine must not reach the new engine: %#v", result)
	}
}
