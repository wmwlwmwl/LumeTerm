package localsysinfo

import (
	"strings"
	"testing"
)

func TestPsLocaleEnvPreservesCharset(t *testing.T) {
	cases := []struct {
		name string
		base []string
		want string
	}{
		{"LC_ALL wins", []string{"LC_ALL=zh_CN.UTF-8", "LC_CTYPE=en_US.UTF-8", "LANG=C"}, "zh_CN.UTF-8"},
		{"LC_CTYPE fallback", []string{"LC_CTYPE=zh_CN.UTF-8", "LANG=en_US.UTF-8"}, "zh_CN.UTF-8"},
		{"LANG fallback", []string{"LANG=zh_CN.UTF-8"}, "zh_CN.UTF-8"},
		{"default C", []string{"PATH=/usr/bin"}, "C"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := psLocaleEnv(tc.base)
			got := map[string]string{}
			for _, kv := range env {
				if idx := strings.Index(kv, "="); idx >= 0 {
					got[kv[:idx]] = kv[idx+1:]
				}
			}
			if got["LC_CTYPE"] != tc.want {
				t.Fatalf("LC_CTYPE=%q, want %q", got["LC_CTYPE"], tc.want)
			}
			if got["LC_NUMERIC"] != "C" || got["LC_TIME"] != "C" {
				t.Fatalf("LC_NUMERIC/LC_TIME 应固定为 C: %#v", got)
			}
			if _, ok := got["LC_ALL"]; ok {
				t.Fatalf("应移除 LC_ALL 避免覆盖 LC_CTYPE: %#v", got)
			}
		})
	}
}

func TestParseMacProcessListOutput(t *testing.T) {
	out := "  PID  %CPU    RSS USER    COMMAND                   STATE     ELAPSED STARTED                  COMMAND\n" +
		"  123   1.5   2048 root    sshd                      S        01:02:03 Wed Dec 31 17:00:00 2026 /usr/sbin/sshd -D\r\n" +
		" 4321   2.5  10240 alice   Google Chrome             S+       1-02:03:04 Wed Dec 31 17:00:01 2026 /Applications/Google Chrome.app/Contents/MacOS/Google Chrome --flag\n" +
		" 4322   0.0   1024 alice   (sd-pam)                  Ss       00:05    Thu Jan  1 00:00:02 2027 /usr/lib/systemd/systemd --user\n"
	procs, err := parseMacProcessListOutput(out)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(procs) != 3 {
		t.Fatalf("应有 3 个进程, 得到 %d: %#v", len(procs), procs)
	}
	p := procs[0]
	if p["pid"] != "123" || p["cpu"].(float64) != 1.5 || p["mem"].(float64) != 2.0 {
		t.Fatalf("pid/cpu/mem 错误: %#v", p)
	}
	if p["user"] != "root" || p["name"] != "sshd" || p["stat"] != "S" || p["etime"] != "01:02:03" {
		t.Fatalf("user/name/stat/etime 错误: %#v", p)
	}
	if p["start"] != "Wed Dec 31 17:00:00 2026" {
		t.Fatalf("start 错误: %#v", p)
	}
	if p["cmd"] != "/usr/sbin/sshd -D" || p["loc"] != "/usr/sbin/sshd" || p["nlwp"].(int) != 1 {
		t.Fatalf("cmd/loc/nlwp 错误: %#v", p)
	}
	chrome := procs[1]
	if chrome["name"] != "Google Chrome" || chrome["stat"] != "S+" || chrome["etime"] != "1-02:03:04" {
		t.Fatalf("comm 含空格解析错位: %#v", chrome)
	}
	if chrome["cmd"] != "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome --flag" {
		t.Fatalf("command 错误: %#v", chrome)
	}
	if chrome["loc"] != "/Applications/Google" {
		t.Fatalf("loc 应取 command 第一个词: %#v", chrome)
	}
	paren := procs[2]
	if paren["name"] != "(sd-pam)" || paren["stat"] != "Ss" || paren["etime"] != "00:05" {
		t.Fatalf("comm 含括号解析错位: %#v", paren)
	}
	if paren["start"] != "Thu Jan 1 00:00:02 2027" {
		t.Fatalf("单位数日期应规范化为单空格: %#v", paren)
	}
}

func TestParseMacProcessListOutputCommaDecimal(t *testing.T) {
	out := "  123   1,5   2048 root    sshd   S   01:02:03 Wed Dec 31 17:00:00 2026 /usr/sbin/sshd -D\n" +
		"  124   2,25  1024 root    bash   S+  00:05    Wed Dec 31 17:00:00 2026 /bin/bash\n"
	procs, err := parseMacProcessListOutput(out)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(procs) != 2 {
		t.Fatalf("逗号小数行应保留, 得到 %d: %#v", len(procs), procs)
	}
	if procs[0]["cpu"].(float64) != 1.5 || procs[1]["cpu"].(float64) != 2.25 {
		t.Fatalf("逗号小数解析错误: %#v", procs)
	}
}

func TestParseMacProcessListOutputSkipsMalformed(t *testing.T) {
	out := "PID %CPU RSS USER COMMAND STATE ELAPSED STARTED COMMAND\n" +
		"not a process line\n" +
		" 99 0.1 100 root partial S 1\n"
	procs, err := parseMacProcessListOutput(out)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(procs) != 0 {
		t.Fatalf("畸形行应全部跳过: %#v", procs)
	}
}
