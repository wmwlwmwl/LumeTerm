package sshmanager

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestDynamicProbeScriptNetworkModeUsesUDPAndSkipsUnrelatedSections(t *testing.T) {
	for _, want := range []string{
		"ss -H -tuanpi",
		"netstat -tunapn",
		"netstat -tunan",
		`if [ "$1" != "network" ]; then cat /proc/uptime; fi`,
		`if [ "$1" != "network" ]; then cat /proc/loadavg 2>/dev/null; fi`,
		`if [ "$1" != "network" ]; then grep -E '^MemTotal:`,
		`if [ "$1" != "network" ]; then LC_ALL=C df -k`,
		`if [ "$1" != "network" ]; then grep '^cpu' /proc/stat; fi`,
		`if [ "$1" != "network" ]; then cat /proc/diskstats; fi`,
	} {
		if !strings.Contains(dynamicProbeScript, want) {
			t.Fatalf("network 模式探针缺少 %q", want)
		}
	}
	if strings.Contains(dynamicProbeScript, "-tnapni") {
		t.Fatal("连接采集仍只采 TCP，应改为 ss -H -tuanpi")
	}
	for _, marker := range []string{"---NET1---", "---NET2---", "---NETCONN1---", "---NETCONN2---", "---CPU2---", "---DISKIO1---", "---DISKIO2---"} {
		if !strings.Contains(dynamicProbeScript, "echo "+marker) {
			t.Fatalf("network 模式必须保留段标记 %s", marker)
		}
	}
}

func TestDynamicProbeScriptNetworkModeEndToEnd(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX sh available")
	}
	dir := t.TempDir()
	procDir := filepath.ToSlash(filepath.Join(dir, "proc"))
	if err := os.MkdirAll(filepath.Join(procDir, "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	dev := "Inter-|   Receive                    |  Transmit\n face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n  eth0: 1000 4 0 0 0 0 0 0 2000 7 0 0 0 0 0 0\n  tailscale0: 100 1 0 0 0 0 0 0 200 1 0 0 0 0 0 0\n"
	if err := os.WriteFile(filepath.Join(procDir, "net", "dev"), []byte(dev), 0o644); err != nil {
		t.Fatal(err)
	}
	script := strings.ReplaceAll(dynamicProbeScript, "/proc/", procDir+"/")
	scriptPath := filepath.Join(dir, "probe.sh")
	if err := os.WriteFile(scriptPath, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(sh, scriptPath, "network")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("network 模式探针执行失败: %v, stderr: %s", err, stderr.String())
	}
	for _, marker := range []string{"---CPU2---", "---NET1---", "---NET2---", "---NETCONN1---", "---NETCONN2---", "---DONE---"} {
		if !strings.Contains(stdout.String(), marker) {
			t.Fatalf("network 模式输出缺少 %s:\n%s", marker, stdout.String())
		}
	}
	result, err := parseProbeOutput(stdout.String(), true)
	if err != nil {
		t.Fatalf("network 模式输出解析失败: %v\n%s", err, stdout.String())
	}
	interfaces := result["network"].(map[string]interface{})["interfaces"].([]map[string]interface{})
	if len(interfaces) != 1 || interfaces[0]["name"] != "eth0" {
		t.Fatalf("network 模式网卡解析错误: %#v", interfaces)
	}
}

func networkProbeFixture(netconn1, netconn2 string) string {
	devLine := func(name string, rx, tx uint64) string {
		return fmt.Sprintf("  %s: %d 1 0 0 0 0 0 0 %d 1 0 0 0 0 0 0", name, rx, tx)
	}
	net1 := []string{
		devLine("eth0", 1000, 2000),
		devLine("bond0", 100, 200),
		devLine("lo", 100, 200),
		devLine("docker0", 100, 200),
		devLine("veth1", 100, 200),
		devLine("tailscale0", 100, 200),
		devLine("zt0", 100, 200),
		devLine("cni0", 100, 200),
		devLine("flannel.1", 100, 200),
		devLine("cali1", 100, 200),
		devLine("kube-ipvs0", 100, 200),
		devLine("lxcbr0", 100, 200),
		devLine("lxdbr0", 100, 200),
		devLine("podman0", 100, 200),
		devLine("vnet0", 100, 200),
		devLine("dummy0", 100, 200),
		devLine("ifb0", 100, 200),
		devLine("wg0", 100, 200),
		devLine("tun0", 100, 200),
		devLine("br-123", 100, 200),
		devLine("virbr0", 100, 200),
		devLine("vmnet8", 100, 200),
	}
	net2 := []string{
		devLine("eth0", 3048, 4056),
		devLine("bond0", 100, 200),
		devLine("lo", 100, 200),
		devLine("docker0", 100, 200),
		devLine("veth1", 100, 200),
		devLine("tailscale0", 100, 200),
		devLine("zt0", 100, 200),
		devLine("cni0", 100, 200),
		devLine("flannel.1", 100, 200),
		devLine("cali1", 100, 200),
		devLine("kube-ipvs0", 100, 200),
		devLine("lxcbr0", 100, 200),
		devLine("lxdbr0", 100, 200),
		devLine("podman0", 100, 200),
		devLine("vnet0", 100, 200),
		devLine("dummy0", 100, 200),
		devLine("ifb0", 100, 200),
		devLine("wg0", 100, 200),
		devLine("tun0", 100, 200),
		devLine("br-123", 100, 200),
		devLine("virbr0", 100, 200),
		devLine("vmnet8", 100, 200),
	}
	lines := []string{
		"1 0 0",
		"---LOAD---",
		"0 0 0",
		"---MEM---",
		"MemTotal: 1024 kB",
		"MemFree: 512 kB",
		"---DF---",
		"---CPU1---",
		"cpu 1 0 1 8 0",
		"---NET1---",
	}
	lines = append(lines, net1...)
	lines = append(lines,
		"---NETCONN1---",
		netconn1,
		"---DISKIO1---",
		"---PROC1---",
		"1000",
		"---CPU2---",
		"cpu 2 0 1 9 0",
		"---NET2---",
	)
	lines = append(lines, net2...)
	lines = append(lines,
		"---NETCONN2---",
		netconn2,
		"---DISKIO2---",
		"---PROC2---",
		"1001",
		"---DONE---",
	)
	return strings.Join(lines, "\n")
}

func TestParseProbeOutputNetworkTCPUDPMergeAndFilter(t *testing.T) {
	conn1 := strings.Join([]string{
		`tcp LISTEN 0 4096 0.0.0.0:8080 0.0.0.0:* users:(("nginx",pid=100,fd=6))`,
		`tcp LISTEN 0 4096 127.0.0.1:8080 0.0.0.0:* users:(("other",pid=300,fd=5))`,
		`tcp ESTAB 0 0 192.168.1.5:8080 203.0.113.9:50000 users:(("nginx",pid=101,fd=7))`,
		"\t cubic wscale:7,7 bytes_sent:1024 bytes_received:2048",
		`udp UNCONN 0 0 0.0.0.0:53 0.0.0.0:* users:(("dnsmasq",pid=200,fd=4))`,
	}, "\n")
	conn2 := strings.Join([]string{
		`tcp LISTEN 0 4096 0.0.0.0:8080 0.0.0.0:* users:(("nginx",pid=100,fd=6))`,
		`tcp LISTEN 0 4096 127.0.0.1:8080 0.0.0.0:* users:(("other",pid=300,fd=5))`,
		`tcp ESTAB 0 0 192.168.1.5:8080 203.0.113.9:50000 users:(("nginx",pid=101,fd=7))`,
		"\t cubic wscale:7,7 bytes_sent:2048 bytes_received:4096",
		`udp UNCONN 0 0 0.0.0.0:53 0.0.0.0:* users:(("dnsmasq",pid=200,fd=4))`,
	}, "\n")

	result, err := parseProbeOutput(networkProbeFixture(conn1, conn2), true)
	if err != nil {
		t.Fatalf("解析网络数据失败: %v", err)
	}
	network := result["network"].(map[string]interface{})
	interfaces := network["interfaces"].([]map[string]interface{})
	if len(interfaces) != 2 {
		t.Fatalf("虚拟网卡应被过滤，仅保留 eth0/bond0，实际: %#v", interfaces)
	}
	names := map[string]bool{}
	for _, iface := range interfaces {
		names[iface["name"].(string)] = true
	}
	if !names["eth0"] || !names["bond0"] {
		t.Fatalf("网卡过滤结果不符: %#v", interfaces)
	}
	if got := network["downloadSpeed"].(float64); math.Abs(got-2.0) > 0.001 {
		t.Fatalf("下载速度应为 2 KB/s，实际 %v", got)
	}
	if got := network["uploadSpeed"].(float64); math.Abs(got-2056.0/1024.0) > 0.001 {
		t.Fatalf("上传速度应为 2056/1024 KB/s，实际 %v", got)
	}

	connections := network["connections"].([]map[string]interface{})
	var wildcard, specific, udp map[string]interface{}
	for _, conn := range connections {
		switch {
		case conn["proto"] == "tcp" && conn["listenIP"] == "0.0.0.0" && conn["port"] == "8080":
			wildcard = conn
		case conn["proto"] == "tcp" && conn["listenIP"] == "127.0.0.1" && conn["port"] == "8080":
			specific = conn
		case conn["proto"] == "udp" && conn["port"] == "53":
			udp = conn
		}
	}
	if wildcard == nil {
		t.Fatalf("缺少 0.0.0.0:8080 通配监听行: %#v", connections)
	}
	if wildcard["connCount"].(int) != 1 || wildcard["ipCount"].(int) != 1 {
		t.Fatalf("已建立连接应合并进通配监听行: %#v", wildcard)
	}
	if got := wildcard["upload"].(float64); math.Abs(got-1024.0/(1024.0*1024.0)) > 1e-9 {
		t.Fatalf("上传字节差计算错误: %v", got)
	}
	if got := wildcard["download"].(float64); math.Abs(got-2048.0/(1024.0*1024.0)) > 1e-9 {
		t.Fatalf("下载字节差计算错误: %v", got)
	}
	peers := wildcard["peers"].([]map[string]interface{})
	if len(peers) != 1 || peers[0]["ip"] != "203.0.113.9" || peers[0]["proto"] != "tcp" {
		t.Fatalf("对端明细不符: %#v", peers)
	}
	if specific == nil {
		t.Fatalf("具体 IP 绑定的监听行不应被通配监听吞掉: %#v", connections)
	}
	if specific["pid"] != "300" || specific["connCount"].(int) != 0 {
		t.Fatalf("127.0.0.1:8080 监听行数据不符: %#v", specific)
	}
	if udp == nil {
		t.Fatalf("缺少 UDP 监听行: %#v", connections)
	}
	if udp["pid"] != "200" || udp["name"] != "dnsmasq" || udp["connCount"].(int) != 0 {
		t.Fatalf("UDP 监听行数据不符: %#v", udp)
	}
	if peers, _ := udp["peers"].([]map[string]interface{}); len(peers) != 0 {
		t.Fatalf("无对端的 UDP 监听不应有 peers: %#v", peers)
	}
}

func TestParseProbeOutputNetworkModeEmptyOtherSections(t *testing.T) {
	out := strings.Join([]string{
		"",
		"---LOAD---",
		"",
		"---MEM---",
		"",
		"---DF---",
		"",
		"---CPU1---",
		"",
		"---NET1---",
		"  eth0: 1000 1 0 0 0 0 0 0 2000 1 0 0 0 0 0 0",
		"---NETCONN1---",
		`tcp LISTEN 0 4096 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=100,fd=3))`,
		"---DISKIO1---",
		"",
		"---CPU2---",
		"",
		"---NET2---",
		"  eth0: 3048 1 0 0 0 0 0 0 4056 1 0 0 0 0 0 0",
		"---NETCONN2---",
		`tcp LISTEN 0 4096 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=100,fd=3))`,
		"---DISKIO2---",
		"",
		"---DONE---",
	}, "\n")
	result, err := parseProbeOutput(out, true)
	if err != nil {
		t.Fatalf("network 模式精简输出应可解析: %v", err)
	}
	network := result["network"].(map[string]interface{})
	if got := network["downloadSpeed"].(float64); math.Abs(got-2.0) > 0.001 {
		t.Fatalf("network 模式网卡速率解析错误: %v", got)
	}
	connections := network["connections"].([]map[string]interface{})
	if len(connections) != 1 || connections[0]["port"] != "22" {
		t.Fatalf("network 模式连接解析错误: %#v", connections)
	}
}

func TestParseProbeOutputNetworkNetstatFallback(t *testing.T) {
	conn := strings.Join([]string{
		"tcp 0 0 0.0.0.0:22 0.0.0.0:* LISTEN 100/sshd",
		"udp 0 0 0.0.0.0:68 0.0.0.0:* 200/dhclient",
	}, "\n")
	result, err := parseProbeOutput(networkProbeFixture(conn, conn), true)
	if err != nil {
		t.Fatalf("解析 netstat 输出失败: %v", err)
	}
	connections := result["network"].(map[string]interface{})["connections"].([]map[string]interface{})
	got := map[string]map[string]interface{}{}
	for _, conn := range connections {
		got[conn["proto"].(string)+":"+conn["port"].(string)] = conn
	}
	sshd := got["tcp:22"]
	if sshd == nil || sshd["pid"] != "100" || sshd["name"] != "sshd" {
		t.Fatalf("netstat TCP 解析错误: %#v", connections)
	}
	dhclient := got["udp:68"]
	if dhclient == nil || dhclient["pid"] != "200" || dhclient["name"] != "dhclient" {
		t.Fatalf("netstat UDP 解析错误: %#v", connections)
	}
}

func TestProbeCallDedupeSharesConcurrentCallsByMode(t *testing.T) {
	m := NewSSHManager()
	call1, leader1 := m.acquireProbeCall("conn|network")
	if !leader1 {
		t.Fatal("首个请求应为 leader")
	}
	call2, leader2 := m.acquireProbeCall("conn|network")
	if leader2 || call2 != call1 {
		t.Fatal("同 connKey+模式的并发请求应共享同一探针")
	}
	if _, otherLeader := m.acquireProbeCall("conn|procs"); !otherLeader {
		t.Fatal("不同模式不应共享探针")
	}

	m.finishProbeCall("conn|network", call1, "out", nil)
	select {
	case <-call2.done:
	default:
		t.Fatal("finishProbeCall 应关闭等待通道")
	}
	if call2.out != "out" || call2.err != nil {
		t.Fatalf("等待方应看到共享输出: out=%q err=%v", call2.out, call2.err)
	}

	call3, leader3 := m.acquireProbeCall("conn|network")
	if !leader3 || call3 == call1 {
		t.Fatal("探针完成后新请求应重新成为 leader")
	}
	m.finishProbeCall("conn|network", call3, "", fmt.Errorf("boom"))
	call4, _ := m.acquireProbeCall("conn|network")
	_ = call4
	m.finishProbeCall("conn|network", call4, "", nil)
	if call3.err == nil || call3.err.Error() != "boom" {
		t.Fatalf("错误应记录在共享调用上: %v", call3.err)
	}
}

func TestProbeModeForMapsToScriptArgument(t *testing.T) {
	cases := []struct {
		lite, includeNetworkConnections bool
		wantMode, wantArg               string
	}{
		{false, false, "procs", " procs"},
		{true, false, "lite", " lite"},
		{false, true, "network", " network"},
	}
	for _, tc := range cases {
		mode, arg := probeModeFor(tc.lite, tc.includeNetworkConnections)
		if mode != tc.wantMode || arg != tc.wantArg {
			t.Fatalf("probeModeFor(%v, %v) = (%q, %q), want (%q, %q)", tc.lite, tc.includeNetworkConnections, mode, arg, tc.wantMode, tc.wantArg)
		}
		cmd := buildProbeScriptRunCommand(arg)
		if !strings.Contains(cmd, "sh \"$f\""+tc.wantArg) || !strings.Contains(cmd, "sh /tmp/.lumeterm/probe.sh"+tc.wantArg) {
			t.Fatalf("采集模式 %q 的命令参数未完整传入两条脚本分支: %s", tc.wantMode, cmd)
		}
	}
}

func TestProbeCallKeySeparatesClients(t *testing.T) {
	clientA := &ssh.Client{}
	clientB := &ssh.Client{}
	if probeCallKey("conn", "network", clientA) == probeCallKey("conn", "network", clientB) {
		t.Fatal("重连后不同 client 的探针不应共享 in-flight 调用")
	}
	if probeCallKey("conn", "network", clientA) != probeCallKey("conn", "network", clientA) {
		t.Fatal("同一 client 的并发探针应共享 in-flight 调用")
	}
}

func TestParseProbeOutputNetworkNetstatProcessNames(t *testing.T) {
	conn := strings.Join([]string{
		"udp 0 0 0.0.0.0:5353 0.0.0.0:* 900/avahi-daemon: r",
		"udp 0 0 0.0.0.0:5354 0.0.0.0:* 901/service: /usr/bin",
		"tcp 0 0 0.0.0.0:22 0.0.0.0:* LISTEN 100/sshd",
		"udp 0 0 0.0.0.0:68 0.0.0.0:*",
	}, "\n")
	result, err := parseProbeOutput(networkProbeFixture(conn, conn), true)
	if err != nil {
		t.Fatalf("解析 netstat 进程名失败: %v", err)
	}
	connections := result["network"].(map[string]interface{})["connections"].([]map[string]interface{})
	got := map[string]map[string]interface{}{}
	for _, conn := range connections {
		got[conn["proto"].(string)+":"+conn["port"].(string)] = conn
	}
	cases := []struct {
		key, pid, name string
	}{
		{"udp:5353", "900", "avahi-daemon"},
		{"udp:5354", "901", "service"},
		{"tcp:22", "100", "sshd"},
		{"udp:68", "-", "-"},
	}
	for _, tc := range cases {
		item := got[tc.key]
		if item == nil {
			t.Fatalf("缺少连接 %s: %#v", tc.key, connections)
		}
		if item["pid"] != tc.pid || item["name"] != tc.name {
			t.Fatalf("连接 %s 解析为 pid=%v name=%v，期望 pid=%s name=%s", tc.key, item["pid"], item["name"], tc.pid, tc.name)
		}
	}
}
