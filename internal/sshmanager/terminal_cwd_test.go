package sshmanager

import (
	"strings"
	"testing"
)

func TestTerminalCwdScriptAvoidsPerProcessFork(t *testing.T) {
	if strings.Contains(terminalCwdScript, "for f in /proc/[0-9]*/status") {
		t.Fatal("terminalCwdScript 不得逐进程循环 fork awk;连接瞬间并发调用会打满低配服务器 CPU")
	}
	if !strings.Contains(terminalCwdScript, "gc(){ awk") {
		t.Fatal("gc 应使用单次 awk 扫描 /proc/*/status 查找子进程")
	}
	if strings.Contains(terminalCwdScript, "cat /proc/$1/comm") {
		t.Fatal("gn 应使用 shell read 读取 comm,避免 cat/tr 额外 fork")
	}
	if !strings.Contains(terminalCwdScript, "sshd*") {
		t.Fatal("父进程链应同时识别 sshd 与 sshd-session,避免退化到 ss/netstat 与全量 UID 扫描")
	}
}
