package sshmanager

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTerminalCwdScriptAvoidsPerProcessFork(t *testing.T) {
	if strings.Contains(terminalCwdScript, "for f in /proc/[0-9]*/status") {
		t.Fatal("terminalCwdScript 不得逐进程循环 fork awk;连接瞬间并发调用会打满低配服务器 CPU")
	}
	if !strings.Contains(terminalCwdScript, "gc(){ cat /proc/[0-9]*/status 2>/dev/null | awk") {
		t.Fatal("gc 应通过 cat 管道把全部 status 交给单次 awk,避免逐进程 fork 且跳过中途消失的进程")
	}
	if strings.Contains(terminalCwdScript, "cat /proc/$1/comm") {
		t.Fatal("gn 应使用 shell read 读取 comm,避免 cat/tr 额外 fork")
	}
	if !strings.Contains(terminalCwdScript, "sshd*") {
		t.Fatal("父进程链应同时识别 sshd 与 sshd-session,避免退化到 ss/netstat 与全量 UID 扫描")
	}
}

func TestTerminalCwdScanFunctionsSkipMissingStatus(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX sh available")
	}
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("no awk available")
	}

	dir := t.TempDir()
	procDir := filepath.ToSlash(filepath.Join(dir, "proc"))
	write := func(pid, name, ppid, uid string) {
		t.Helper()
		p := filepath.Join(dir, "proc", pid)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		content := "Name:\t" + name + "\nPid:\t" + pid + "\nPPid:\t" + ppid + "\nUid:\t" + uid + "\t" + uid + "\t" + uid + "\t" + uid + "\n"
		if err := os.WriteFile(filepath.Join(p, "status"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("100", "sshd-session", "1", "0")
	// 200 模拟 glob 展开后进程退出：status 仍在参数里但读取失败
	linkPath := filepath.Join(dir, "proc", "200", "status")
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "proc", "200", "missing-target"), linkPath); err != nil {
		if err := os.Mkdir(linkPath, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("300", "bash", "100", "4242")
	write("400", "sh", "100", "4242")
	write("500", "nginx", "100", "4242")
	write("600", "zsh", "1", "9999")
	write("700", "bash worker", "1", "4242")

	start := strings.Index(terminalCwdScript, "gc(){")
	end := strings.Index(terminalCwdScript, "\nCUR_PID=")
	if start < 0 || end <= start {
		t.Fatal("terminalCwdScript 缺少 gc/gs 扫描函数")
	}
	funcs := strings.ReplaceAll(terminalCwdScript[start:end], "/proc/", procDir+"/")
	script := funcs + "\ngc 100\necho ---\ngs 4242\n"
	scriptPath := filepath.Join(dir, "scan.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	cmd := exec.Command(sh, scriptPath)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("扫描脚本执行失败: %v, stderr: %s, stdout: %s", err, stderr.String(), stdout.String())
	}
	parts := strings.Split(strings.TrimSpace(stdout.String()), "\n---\n")
	if len(parts) != 2 {
		t.Fatalf("扫描输出格式异常, stdout: %q stderr: %q", stdout.String(), stderr.String())
	}
	gotChildren := strings.Fields(parts[0])
	wantChildren := []string{"300", "400", "500"}
	if strings.Join(gotChildren, ",") != strings.Join(wantChildren, ",") {
		t.Fatalf("gc 应输出 %v, 实际 %v (stdout=%q stderr=%q)", wantChildren, gotChildren, stdout.String(), stderr.String())
	}
	gotShells := strings.Fields(parts[1])
	wantShells := []string{"300", "400"}
	if strings.Join(gotShells, ",") != strings.Join(wantShells, ",") {
		t.Fatalf("gs 应输出 %v, 实际 %v (stdout=%q stderr=%q)", wantShells, gotShells, stdout.String(), stderr.String())
	}
}
