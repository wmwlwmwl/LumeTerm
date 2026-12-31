package sshmanager

import "testing"

func TestParseFullProcessListOutputBasic(t *testing.T) {
	out := "PID %CPU RSS USER COMM STAT NLWP ELAPSED ARGS\n" +
		"  123  1.5 2048 root sshd S 2 01:02:03 /usr/sbin/sshd -D\r\n" +
		"    7  0.0    0 root kthreadd S 1 00:00:00\n"
	procs, err := parseFullProcessListOutput(out)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(procs) != 2 {
		t.Fatalf("应有 2 个进程, 得到 %d: %#v", len(procs), procs)
	}
	p := procs[0]
	if p["pid"] != "123" || p["cpu"].(float64) != 1.5 || p["mem"].(float64) != 2.0 {
		t.Fatalf("pid/cpu/mem 错误: %#v", p)
	}
	if p["user"] != "root" || p["name"] != "sshd" || p["stat"] != "S" {
		t.Fatalf("user/name/stat 错误: %#v", p)
	}
	if p["nlwp"].(uint64) != 2 || p["etime"] != "01:02:03" {
		t.Fatalf("nlwp/etime 错误: %#v", p)
	}
	if p["cmd"] != "/usr/sbin/sshd -D" || p["loc"] != "/usr/sbin/sshd" {
		t.Fatalf("cmd/loc 错误: %#v", p)
	}
	// 无 args 时回退 comm
	if procs[1]["cmd"] != "kthreadd" || procs[1]["loc"] != "kthreadd" {
		t.Fatalf("无 args 应回退 comm: %#v", procs[1])
	}
}

func TestParseFullProcessListOutputCommWithSpacesAndParens(t *testing.T) {
	out := "  4321  2.5 10240 alice Web Content Sl 4 1-02:03:04 /opt/app/chrome --type=renderer --flag\n" +
		"  4322  0.0  1024 alice (sd-pam) S<s 1 00:05 /usr/lib/systemd/systemd --user\n"
	procs, err := parseFullProcessListOutput(out)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(procs) != 2 {
		t.Fatalf("应有 2 个进程, 得到 %d: %#v", len(procs), procs)
	}
	p := procs[0]
	if p["name"] != "Web Content" || p["stat"] != "Sl" || p["nlwp"].(uint64) != 4 {
		t.Fatalf("comm 含空格解析错位: %#v", p)
	}
	if p["etime"] != "1-02:03:04" || p["cmd"] != "/opt/app/chrome --type=renderer --flag" {
		t.Fatalf("etime/cmd 错误: %#v", p)
	}
	p2 := procs[1]
	if p2["name"] != "(sd-pam)" || p2["stat"] != "S<s" || p2["etime"] != "00:05" {
		t.Fatalf("comm 含括号解析错位: %#v", p2)
	}
}

func TestParseFullProcessListOutputSkipsMalformed(t *testing.T) {
	out := "PID %CPU RSS USER COMM STAT NLWP ELAPSED ARGS\n" +
		"not a process line\n" +
		"  99  0.1 100 root partial S 1\n"
	procs, err := parseFullProcessListOutput(out)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(procs) != 0 {
		t.Fatalf("畸形行应全部跳过: %#v", procs)
	}
}
