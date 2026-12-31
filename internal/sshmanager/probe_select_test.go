package sshmanager

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func extractProbeFunction(t *testing.T, name string) string {
	t.Helper()
	start := strings.Index(dynamicProbeScript, name+"() {\n")
	if start < 0 {
		t.Fatalf("探针脚本缺少函数 %s", name)
	}
	rest := dynamicProbeScript[start:]
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		t.Fatalf("函数 %s 未正常结束", name)
	}
	return rest[:end+3]
}

// 采样窗口内新启动/复用 PID 的进程不参与 CPU Top6，但必须进入 RSS Top6，
// 否则内存详情 Top5 会漏掉刚启动的大内存进程；Go 端应将其配对为 delta=0。
func TestProbeSelectIncludesNewProcessInMemoryTop(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX sh available")
	}
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("no awk available")
	}

	sep := "\x1f"
	// pass1: 6 个配对进程 + 一个随后被复用 PID 的旧进程(300, starttime=700)
	pass1Lines := []string{
		"101" + sep + "p101" + sep + "0" + sep + "0" + sep + "100" + sep + "10",
		"102" + sep + "p102" + sep + "0" + sep + "0" + sep + "100" + sep + "10",
		"103" + sep + "p103" + sep + "0" + sep + "0" + sep + "100" + sep + "10",
		"104" + sep + "p104" + sep + "0" + sep + "0" + sep + "100" + sep + "10",
		"105" + sep + "p105" + sep + "0" + sep + "0" + sep + "100" + sep + "10",
		"106" + sep + "p106" + sep + "0" + sep + "0" + sep + "100" + sep + "10",
		"300" + sep + "old" + sep + "0" + sep + "0" + sep + "700" + sep + "10",
	}
	// pass2: 101-106 各有 CPU delta；200 是窗口内新建进程；300 是 PID 复用后的新进程
	pass2Lines := []string{
		"101" + sep + "p101" + sep + "60" + sep + "0" + sep + "100" + sep + "10",
		"102" + sep + "p102" + sep + "50" + sep + "0" + sep + "100" + sep + "10",
		"103" + sep + "p103" + sep + "40" + sep + "0" + sep + "100" + sep + "10",
		"104" + sep + "p104" + sep + "30" + sep + "0" + sep + "100" + sep + "10",
		"105" + sep + "p105" + sep + "20" + sep + "0" + sep + "100" + sep + "10",
		"106" + sep + "p106" + sep + "10" + sep + "0" + sep + "100" + sep + "10",
		"200" + sep + "newproc" + sep + "5" + sep + "0" + sep + "900" + sep + "9000",
		"300" + sep + "reused" + sep + "5" + sep + "0" + sep + "950" + sep + "8000",
	}

	dir := t.TempDir()
	pass1Path := filepath.Join(dir, "pass1")
	if err := os.WriteFile(pass1Path, []byte(strings.Join(pass1Lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	topPath := filepath.Join(dir, "top")

	// 用受控的伪 /proc 提供 cmdline，避免读取宿主机真实 PID 的 cmdline 覆盖夹具名称
	procDir := filepath.Join(dir, "proc")
	cmdlines := map[string]string{
		"101": "/usr/bin/p101\x00",
		"102": "/usr/bin/p102\x00",
		"103": "/usr/bin/p103\x00",
		"104": "/usr/bin/p104\x00",
		"105": "/usr/bin/p105\x00",
		"106": "/usr/bin/p106\x00",
		"200": "/opt/newproc\x00",
		"300": "/usr/local/sbin/reused\x00",
	}
	for pid, cmdline := range cmdlines {
		if err := os.MkdirAll(filepath.Join(procDir, pid), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(procDir, pid, "cmdline"), []byte(cmdline), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	probeFuncs := extractProbeFunction(t, "sample_procs_select") + "\n" +
		extractProbeFunction(t, "emit_procs_pass")
	// 伪 /proc 根目录经环境变量传入并在重定向中加引号，避免临时目录含空格/括号时破坏 shell 语法
	probeFuncs = strings.ReplaceAll(probeFuncs, "/proc/$pid/cmdline", `"$PROC_ROOT/$pid/cmdline"`)
	script := probeFuncs + "\n" +
		`sample_procs_select "$1" > "$2"
echo ---PROC1---
echo 1000
emit_procs_pass "$2" 1
echo ---PROC2---
echo 1001
emit_procs_pass "$2" 2
`
	cmd := exec.Command(sh, "-c", script, "sh", filepath.ToSlash(pass1Path), filepath.ToSlash(topPath))
	cmd.Env = append(os.Environ(), "PROC_ROOT="+filepath.ToSlash(procDir))
	cmd.Stdin = strings.NewReader(strings.Join(pass2Lines, "\n") + "\n")
	outBytes, err := cmd.Output()
	if err != nil {
		t.Fatalf("探针选择脚本执行失败: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(string(outBytes)), "\n")
	proc1 := extractSectionExact(lines, "---PROC1---", "---PROC2---")
	proc2 := extractSectionExact(lines, "---PROC2---", "")
	cpuProcs, memProcs, err := parseProbeProcSections(proc1, proc2)
	if err != nil {
		t.Fatalf("解析失败: %v\n%s", err, outBytes)
	}

	cpuPids := map[string]float64{}
	for _, p := range cpuProcs {
		cpuPids[p["pid"].(string)] = p["cpu"].(float64)
	}
	if len(cpuPids) != 6 || cpuPids["101"] != 60 || cpuPids["106"] != 10 {
		t.Fatalf("CPU Top6 应只含 6 个配对进程: %#v", cpuProcs)
	}
	if _, ok := cpuPids["200"]; ok {
		t.Fatalf("新进程不应挤进 CPU Top6: %#v", cpuProcs)
	}

	memByPid := map[string]map[string]interface{}{}
	for _, p := range memProcs {
		memByPid[p["pid"].(string)] = p
	}
	for _, tc := range []struct {
		pid string
		cmd string
		rss float64
	}{
		{"200", "newproc", 9000 * 4.0 / 1024.0},
		{"300", "reused", 8000 * 4.0 / 1024.0},
	} {
		p, ok := memByPid[tc.pid]
		if !ok {
			t.Fatalf("内存 Top6 应包含 %s: %#v", tc.pid, memProcs)
		}
		if p["cpu"].(float64) != 0 || p["mem"].(float64) != tc.rss || p["cmd"] != tc.cmd {
			t.Fatalf("%s 应为 cpu=0, mem=%v, cmd=%s, 实际: %#v", tc.pid, tc.rss, tc.cmd, p)
		}
	}
}
