package sshmanager

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func dockerArgValueIndex(args []string, flag string, value string) bool {
	for index := 0; index+1 < len(args); index++ {
		if args[index] == flag && args[index+1] == value {
			return true
		}
	}
	return false
}

func testDockerDefaultMaskedPaths() []string {
	return []string{
		"/proc/asound",
		"/proc/acpi",
		"/proc/kcore",
		"/proc/keys",
		"/proc/latency_stats",
		"/proc/timer_list",
		"/proc/timer_stats",
		"/proc/sched_debug",
		"/proc/scsi",
		"/sys/firmware",
		"/proc/interrupts",
		"/sys/devices/virtual/powercap",
		"/sys/devices/system/cpu/cpu7/thermal_throttle",
	}
}

func testDockerDefaultReadonlyPaths() []string {
	return []string{"/proc/bus", "/proc/fs", "/proc/irq", "/proc/sys", "/proc/sysrq-trigger"}
}

func TestDockerSpecStrictIntegerFields(t *testing.T) {
	base := func() map[string]interface{} {
		return map[string]interface{}{
			"spec": map[string]interface{}{
				"image": "nginx:latest",
				"ports": []interface{}{
					map[string]interface{}{"Host": "", "Container": "80", "Protocol": "tcp"},
				},
			},
		}
	}
	spec, err := dockerSpecFromParams(base()["spec"])
	if err != nil || len(spec.Ports) != 1 || spec.Ports[0].Host != 0 || spec.Ports[0].Container != 80 {
		t.Fatalf("empty host port should remain random: %#v, %v", spec.Ports, err)
	}
	invalid := base()
	invalid["spec"].(map[string]interface{})["ports"] = []interface{}{
		map[string]interface{}{"Host": "808O", "Container": "80", "Protocol": "tcp"},
	}
	if _, err := dockerSpecFromParams(invalid["spec"]); err == nil {
		t.Fatal("typo host port must be rejected instead of becoming random port")
	}
	invalid["spec"].(map[string]interface{})["ports"] = []interface{}{
		map[string]interface{}{"Host": "-1", "Container": "80", "Protocol": "tcp"},
	}
	if _, err := dockerSpecFromParams(invalid["spec"]); err == nil {
		t.Fatal("negative host port must be rejected")
	}
	withUlimit := base()
	withUlimit["spec"].(map[string]interface{})["ulimits"] = []interface{}{
		map[string]interface{}{"Name": "nofile", "Soft": "abc", "Hard": ""},
	}
	if _, err := dockerSpecFromParams(withUlimit["spec"]); err == nil {
		t.Fatal("invalid ulimit must be rejected")
	}
}

func TestBuildDockerRunArgsEntrypointIPv6AndExtraHost(t *testing.T) {
	args, err := buildDockerRunArgsWithExtra(DockerContainerSpec{
		Name:       "web",
		Image:      "nginx:1",
		Command:    `sh -c "echo hi"`,
		Entrypoint: []string{"/bin/sh", "-c"},
		StaticIPv6: "fd00::5",
		ExtraHosts: []string{"db:[2001:db8::5]"},
	}, []string{"--user", "1000"})
	if err != nil {
		t.Fatalf("buildDockerRunArgsWithExtra: %v", err)
	}
	if !dockerArgValueIndex(args, "--entrypoint", "/bin/sh") {
		t.Fatalf("entrypoint missing: %#v", args)
	}
	if !dockerArgValueIndex(args, "--ip6", "fd00::5") {
		t.Fatalf("static ipv6 missing: %#v", args)
	}
	if !dockerArgValueIndex(args, "--add-host", "db:[2001:db8::5]") {
		t.Fatalf("ipv6 extra host missing: %#v", args)
	}
	if !dockerArgValueIndex(args, "--user", "1000") {
		t.Fatalf("preserved user flag missing: %#v", args)
	}
	imageIndex := -1
	for index, arg := range args {
		if arg == "nginx:1" {
			imageIndex = index
			break
		}
	}
	if imageIndex < 0 || len(args) < imageIndex+5 {
		t.Fatalf("unexpected args: %#v", args)
	}
	// docker create image <entrypoint extras> <command...>
	if args[imageIndex+1] != "-c" || args[imageIndex+2] != "sh" || args[imageIndex+3] != "-c" {
		t.Fatalf("entrypoint args / command order wrong: %#v", args[imageIndex+1:])
	}
}

func TestDockerPreservedCreateArgs(t *testing.T) {
	pids := int64(256)
	inspect := dockerInspectContainer{
		ID:   "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Name: "/web",
		Config: dockerInspectConfig{
			User:         "1000:1000",
			WorkingDir:   "/app",
			Image:        "nginx:1",
			Entrypoint:   []string{"/bin/sh", "-c"},
			StopSignal:   "SIGTERM",
			StopTimeout:  func() *int { v := 15; return &v }(),
			Healthcheck:  &dockerHealthcheck{Test: []string{"CMD-SHELL", "curl -f localhost"}, Interval: 30e9},
			ExposedPorts: map[string]struct{}{"9000/tcp": {}},
		},
		HostConfig: dockerInspectHostConfig{
			CapAdd:      []string{"NET_ADMIN"},
			SecurityOpt: []string{"no-new-privileges:true"},
			Memory:      512 * 1024 * 1024,
			NanoCpus:    1500000000,
			PidsLimit:   &pids,
			LogConfig: struct {
				Type   string            `json:"Type"`
				Config map[string]string `json:"Config"`
			}{Type: "json-file", Config: map[string]string{"max-size": "10m"}},
			Tmpfs:         map[string]string{"/run": "rw,size=64m"},
			Sysctls:       map[string]string{"net.ipv4.ip_forward": "1"},
			Binds:         []string{"/data:/data:ro,z"},
			MaskedPaths:   testDockerDefaultMaskedPaths(),
			ReadonlyPaths: testDockerDefaultReadonlyPaths(),
			RestartPolicy: struct {
				Name              string `json:"Name"`
				MaximumRetryCount int    `json:"MaximumRetryCount"`
			}{Name: "on-failure", MaximumRetryCount: 3},
		},
	}
	spec := DockerContainerSpec{
		Name:    "web",
		Image:   "nginx:1",
		Command: "nginx -g 'daemon off;'",
		Volumes: []DockerVolumeMountSpec{{Host: "/data", Container: "/data", Mode: "ro"}},
	}
	extra, err := dockerPreservedCreateArgs(inspect, &spec)
	if err != nil {
		t.Fatalf("dockerPreservedCreateArgs: %v", err)
	}
	if len(spec.Volumes) != 0 {
		t.Fatalf("matched bind should be consumed by preserved args: %#v", spec.Volumes)
	}
	args, err := buildDockerRunArgsWithExtra(spec, extra)
	if err != nil {
		t.Fatalf("build args: %v", err)
	}
	joined := strings.Join(args, "\x00")
	for _, fragment := range []string{"--user\x001000:1000", "--workdir\x00/app", "--cap-add\x00NET_ADMIN", "--security-opt\x00no-new-privileges:true", "--memory\x00536870912", "--cpus\x001.5", "--pids-limit\x00256", "--log-driver\x00json-file", "--log-opt\x00max-size=10m", "--tmpfs\x00/run:rw,size=64m", "--sysctl\x00net.ipv4.ip_forward=1", "-v\x00/data:/data:ro,z", "--expose\x009000/tcp", "--stop-signal\x00SIGTERM", "--stop-timeout\x0015", "--health-cmd\x00curl -f localhost"} {
		if !strings.Contains(joined, fragment) {
			t.Fatalf("preserved args missing %q: %#v", fragment, args)
		}
	}
	for _, invalidFlag := range []string{"--masked-path", "--readonly-path"} {
		if strings.Contains(joined, invalidFlag) {
			t.Fatalf("preserved args contain unsupported docker flag %q: %#v", invalidFlag, args)
		}
	}
	if strings.Count(joined, "/data:/data") != 1 {
		t.Fatalf("bind mount duplicated: %#v", args)
	}
}

func TestDockerPreservedCreateArgsRejectsUnsupported(t *testing.T) {
	spec := DockerContainerSpec{Image: "nginx"}
	inspect := dockerInspectContainer{}
	// 简单 bind（无额外选项）可以退化为普通 -v，不再拒绝。
	inspect.HostConfig.Mounts = []json.RawMessage{json.RawMessage(`{"Type":"bind","Source":"/a","Target":"/b","ReadOnly":true}`)}
	if _, err := dockerPreservedCreateArgs(inspect, &spec); err != nil {
		t.Fatalf("simple bind mount should be allowed: %v", err)
	}
	// 带传播模式等选项的复杂 --mount 必须拒绝。
	inspect.HostConfig.Mounts = []json.RawMessage{json.RawMessage(`{"Type":"bind","Source":"/a","Target":"/b","BindOptions":{"Propagation":"rshared"}}`)}
	if _, err := dockerPreservedCreateArgs(inspect, &spec); err == nil {
		t.Fatal("HostConfig.Mounts must be rejected instead of silently dropped")
	}
	inspect = dockerInspectContainer{}
	inspect.HostConfig.DeviceRequests = []json.RawMessage{json.RawMessage(`{"Count":1}`)}
	if _, err := dockerPreservedCreateArgs(inspect, &spec); err == nil {
		t.Fatal("DeviceRequests must be rejected instead of silently dropped")
	}
}

func TestPlanDockerUpdateNetwork(t *testing.T) {
	inspect := dockerInspectContainer{}
	inspect.HostConfig.NetworkMode = "front"
	inspect.Networks.Networks = map[string]dockerInspectNetworkEndpoint{
		"front": {Aliases: []string{"web", "oldid"}},
		"back": {Aliases: []string{"web"}, IPAMConfig: &struct {
			IPv4Address string `json:"IPv4Address"`
			IPv6Address string `json:"IPv6Address"`
		}{IPv4Address: "10.0.0.8", IPv6Address: "fd00::8"}},
	}
	plan, err := planDockerUpdateNetwork(inspect, DockerContainerSpec{Network: "front"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.PrimaryNetwork != "front" || len(plan.ExtraNetworks) != 1 || plan.ExtraNetworks[0].Network != "back" {
		t.Fatalf("unexpected plan: %#v", plan)
	}
	if plan.ExtraNetworks[0].IPv4 != "10.0.0.8" || plan.ExtraNetworks[0].IPv6 != "fd00::8" {
		t.Fatalf("extra network static addresses lost: %#v", plan.ExtraNetworks[0])
	}
	primaryPlan, err := planDockerUpdateNetwork(inspect, DockerContainerSpec{Network: "back", NetworkMode: "front"})
	if err != nil || primaryPlan.PrimaryNetwork != "front" {
		t.Fatalf("HostConfig.NetworkMode should win for multi-network primary: %#v, %v", primaryPlan, err)
	}
	defaultMultiPlan, err := planDockerUpdateNetwork(inspect, DockerContainerSpec{Network: "", NetworkMode: "default"})
	if err != nil || len(defaultMultiPlan.ExtraNetworks) != 2 {
		t.Fatalf("selecting default network must not silently drop old custom networks: %#v, %v", defaultMultiPlan, err)
	}
	hostInspect := dockerInspectContainer{}
	hostInspect.HostConfig.NetworkMode = "host"
	hostPlan, err := planDockerUpdateNetwork(hostInspect, DockerContainerSpec{Network: ""})
	if err != nil || hostPlan.PrimaryNetwork != "host" {
		t.Fatalf("host network mode not preserved: %#v, %v", hostPlan, err)
	}
	defaultPlan, err := planDockerUpdateNetwork(hostInspect, DockerContainerSpec{Network: "", NetworkMode: "default"})
	if err != nil || defaultPlan.PrimaryNetwork != "" {
		t.Fatalf("explicit default network should not preserve host mode: %#v, %v", defaultPlan, err)
	}
	containerPlan, err := planDockerUpdateNetwork(hostInspect, DockerContainerSpec{Network: "bridge", NetworkMode: "container:abc123"})
	if err != nil || containerPlan.PrimaryNetwork != "container:abc123" {
		t.Fatalf("container network mode must win over mirrored network name: %#v, %v", containerPlan, err)
	}
	containerInspect := dockerInspectContainer{}
	containerInspect.HostConfig.NetworkMode = "container:abc123"
	containerInspect.Networks.Networks = map[string]dockerInspectNetworkEndpoint{"front": {}}
	switchedPlan, err := planDockerUpdateNetwork(containerInspect, DockerContainerSpec{Network: "bridge", NetworkMode: "bridge"})
	if err != nil || switchedPlan.PrimaryNetwork != "bridge" || len(switchedPlan.ExtraNetworks) != 0 {
		t.Fatalf("switching away from container network mode must not reuse mirrored endpoints: %#v, %v", switchedPlan, err)
	}
}

func TestParseRealisticDockerInspectJSON(t *testing.T) {
	raw := `[{
	  "Id":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	  "Image":"sha256:1111111111111111111111111111111111111111111111111111111111111111",
	  "Name":"/web",
	  "State":{"Running":true},
	  "Config":{
	    "Hostname":"0123456789ab","Domainname":"","User":"1000",
	    "ExposedPorts":{"9000/tcp":{}},"Env":["A=1"],"Cmd":["nginx"],
	    "Healthcheck":{"Test":["CMD-SHELL","curl -f http://localhost"],"Interval":30000000000,"Timeout":5000000000,"Retries":3},
	    "Image":"nginx:1","WorkingDir":"/app","Entrypoint":["/bin/sh","-c"],
	    "Labels":{},"StopSignal":"SIGTERM","StopTimeout":10
	  },
	  "HostConfig":{
	    "Binds":["/data:/data:ro,z"],"NetworkMode":"front","PortBindings":{},
	    "RestartPolicy":{"Name":"on-failure","MaximumRetryCount":3},"AutoRemove":false,
	    "CapAdd":["NET_ADMIN"],"SecurityOpt":["no-new-privileges:true"],
	    "Memory":536870912,"CpuShares":512,"NanoCpus":0,"PidsLimit":null,
	    "LogConfig":{"Type":"json-file","Config":{"max-size":"10m"}},
	    "Tmpfs":{"/run":"rw"},"Dns":["8.8.8.8"],
	    "MaskedPaths":["/proc/asound","/proc/acpi","/proc/kcore","/proc/keys","/proc/latency_stats","/proc/timer_list","/proc/timer_stats","/proc/sched_debug","/proc/scsi","/sys/firmware","/proc/interrupts","/sys/devices/virtual/powercap","/sys/devices/system/cpu/cpu0/thermal_throttle"],
	    "ReadonlyPaths":["/proc/bus","/proc/fs","/proc/irq","/proc/sys","/proc/sysrq-trigger"]
	  },
	  "NetworkSettings":{"Networks":{
	    "front":{"Aliases":["web"],"IPAMConfig":{"IPv4Address":"172.18.0.8","IPv6Address":"fd00::8"}},
	    "back":{"Aliases":["web"],"IPAMConfig":{"IPv4Address":"172.19.0.8","IPv6Address":"fd00:1::8"}}
	  }}
	}]`
	inspect, err := parseDockerInspectContainer(raw)
	if err != nil {
		t.Fatalf("parse inspect: %v", err)
	}
	if inspect.Config.User != "1000" || inspect.Config.WorkingDir != "/app" || inspect.HostConfig.Memory != 536870912 {
		t.Fatalf("inspect fields not decoded: %#v", inspect)
	}
	if inspect.HostConfig.RestartPolicy.MaximumRetryCount != 3 || len(inspect.Networks.Networks) != 2 {
		t.Fatalf("host config / networks not decoded: %#v", inspect)
	}
	plan, err := planDockerUpdateNetwork(inspect, DockerContainerSpec{Network: "front", NetworkMode: "front"})
	if err != nil || len(plan.ExtraNetworks) != 1 || plan.ExtraNetworks[0].Network != "back" {
		t.Fatalf("network plan from JSON failed: %#v, %v", plan, err)
	}
	spec := DockerContainerSpec{
		Name: "web", Image: "nginx:1", Command: "nginx",
		Volumes: []DockerVolumeMountSpec{{Host: "/data", Container: "/data", Mode: "ro"}},
	}
	extra, err := dockerPreservedCreateArgs(inspect, &spec)
	if err != nil {
		t.Fatalf("preserve args from JSON: %v", err)
	}
	args, err := buildDockerRunArgsWithExtra(spec, extra)
	if err != nil {
		t.Fatalf("build args from JSON: %v", err)
	}
	joined := strings.Join(args, "\x00")
	for _, expected := range []string{"--user\x001000", "--workdir\x00/app", "--cap-add\x00NET_ADMIN", "--memory\x00536870912", "--cpu-shares\x00512", "-v\x00/data:/data:ro,z", "--health-cmd\x00curl -f http://localhost"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("expected %q in %#v", expected, args)
		}
	}
}

func TestBuildDockerRunArgsClearEntrypoint(t *testing.T) {
	args, err := buildDockerRunArgs(DockerContainerSpec{
		Image: "nginx:1", ClearEntrypoint: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !dockerArgValueIndex(args, "--entrypoint", "") {
		t.Fatalf("cleared entrypoint must be explicit: %#v", args)
	}
}

func TestDockerRegistryURLValidation(t *testing.T) {
	validMirrors := []string{"https://mirror.example.com", "http://127.0.0.1:5000/"}
	for _, value := range validMirrors {
		if err := validateDockerMirror(value); err != nil {
			t.Fatalf("validateDockerMirror(%q): %v", value, err)
		}
	}
	invalidMirrors := []string{
		"", "ftp://mirror.example.com", "https://mirror.example.com/path",
		"https://mirror.example.com/?x=1", "https://user:pass@mirror.example.com",
		"https://mirror.example.com#fragment", "https://mirror.example.com:99999",
		"not a url", "https://[",
	}
	for _, value := range invalidMirrors {
		if err := validateDockerMirror(value); err == nil {
			t.Fatalf("validateDockerMirror(%q) should fail", value)
		}
	}
	if err := validateDockerProxyURL("http://user:p%40ss@proxy:3120"); err != nil {
		t.Fatalf("percent-encoded proxy should be accepted: %v", err)
	}
	for _, value := range []string{"ftp://proxy:1", "http://", "http://proxy:1 bad", "http://proxy:99999"} {
		if err := validateDockerProxyURL(value); err == nil {
			t.Fatalf("validateDockerProxyURL(%q) should fail", value)
		}
	}
	systemdEnv := parseSystemdEnvironment("HTTP_PROXY=http://user:p%%40ss@proxy:1")
	if systemdEnv["HTTP_PROXY"] != "http://user:p%%40ss@proxy:1" {
		t.Fatalf("systemctl show runtime value must not be decoded again: %#v", systemdEnv)
	}
}

func TestBuildDockerProxyDropInPercentEscaping(t *testing.T) {
	content := buildDockerProxyDropIn("http://user:p%40ss@proxy:3120", "", "localhost")
	if !strings.Contains(content, "p%%40ss") {
		t.Fatalf("systemd specifier in proxy must be escaped: %q", content)
	}
	parsed := parseDockerProxyDropIn(content)
	if parsed["HTTP_PROXY"] != "http://user:p%40ss@proxy:3120" {
		t.Fatalf("roundtrip proxy = %#v", parsed)
	}
}

func TestApplyDockerComposeProjectRecords(t *testing.T) {
	items := []map[string]interface{}{
		{"Name": "blog", "Path": "$HOME/.lumeterm/docker/compose/blog", "Managed": true, "Status": "unknown", "ConfigFiles": ""},
		{"Name": "ext", "Path": "/opt/ext", "Managed": false, "Status": "running(1)", "ConfigFiles": "/opt/ext/compose.yaml"},
	}
	status := indexComposeStatus([]map[string]interface{}{
		{"Name": "ext", "Status": "running(1)", "ConfigFiles": "/opt/ext/compose.yaml"},
	})
	records := []dockerComposeProjectRecord{
		{Name: "ext", Dir: "/opt/ext", FileName: "compose.yaml"},
		{Name: "fresh", Dir: "/srv/fresh", FileName: "docker-compose.yml"},
		{Name: "blog", Dir: "/srv/other-blog", FileName: "docker-compose.yml"},
	}
	merged := applyDockerComposeProjectRecords(items, records, status, "/home/alice/.lumeterm/docker/compose")
	if len(merged) != 3 {
		t.Fatalf("unexpected merged items: %#v", merged)
	}
	if merged[0]["Path"] != "$HOME/.lumeterm/docker/compose/blog" || merged[0]["Managed"] != true {
		t.Fatalf("managed directory must win over conflicting record: %#v", merged[0])
	}
	if merged[1]["Path"] != "/opt/ext" || merged[1]["Managed"] != true || merged[1]["Status"] != "running(1)" {
		t.Fatalf("external running project should adopt record identity: %#v", merged[1])
	}
	if merged[2]["Name"] != "fresh" || merged[2]["ConfigFiles"] != "/srv/fresh/docker-compose.yml" || merged[2]["Managed"] != true {
		t.Fatalf("stopped custom project should be listed: %#v", merged[2])
	}
}

func TestApplyDockerComposeProjectRecordsDoesNotMixSameNameDir(t *testing.T) {
	items := []map[string]interface{}{
		{"Name": "ext", "Path": "/opt/ext", "Managed": false, "Status": "running(1)", "ConfigFiles": "/opt/ext/compose.yaml"},
	}
	status := indexComposeStatus([]map[string]interface{}{
		{"Name": "ext", "Status": "running(1)", "ConfigFiles": "/opt/ext/compose.yaml"},
	})
	records := []dockerComposeProjectRecord{
		{Name: "ext", Dir: "/srv/custom", FileName: "docker-compose.yml"},
	}
	merged := applyDockerComposeProjectRecords(items, records, status, "/home/alice/.lumeterm/docker/compose")
	if len(merged) != 2 {
		t.Fatalf("same-name projects in different dirs must stay separate: %#v", merged)
	}
	if merged[0]["Path"] != "/opt/ext" || merged[0]["Managed"] != false || merged[0]["ConfigFiles"] != "/opt/ext/compose.yaml" {
		t.Fatalf("external project must keep its own path/config/status: %#v", merged[0])
	}
	if merged[1]["Path"] != "/srv/custom" || merged[1]["Managed"] != true || merged[1]["Status"] != "unknown" || merged[1]["ConfigFiles"] != "/srv/custom/docker-compose.yml" {
		t.Fatalf("record project must not borrow external status: %#v", merged[1])
	}
}

func TestComposeDeletionUsesTrashOrSafeFileDelete(t *testing.T) {
	trash := dockerComposeTrashMoveCommand(`"$HOME/.lumeterm/docker/compose/blog"`, "blog")
	if strings.Contains(trash, "rm -rf") || !strings.Contains(trash, "mv ") || !strings.Contains(trash, "compose-trash") {
		t.Fatalf("managed project must move to trash instead of rm -rf: %s", trash)
	}
	safe := dockerComposeSafeDeleteCommand(`"/srv/custom"`, "docker-compose.yml")
	if strings.Contains(safe, "rm -rf") || !strings.Contains(safe, "docker-compose.yml") || !strings.Contains(safe, "rmdir") {
		t.Fatalf("custom project should delete only its config file: %s", safe)
	}
	probe := composeTargetExistsProbe(`"$HOME/app"`, "custom.yml")
	if !strings.Contains(probe, "custom.yml") {
		t.Fatalf("createOnly probe must include custom fileName: %s", probe)
	}
}

func TestDockerSystemPathsPreservation(t *testing.T) {
	defaultMasked := testDockerDefaultMaskedPaths()
	defaultReadonly := testDockerDefaultReadonlyPaths()

	inspect := dockerInspectContainer{}
	inspect.Config.Image = "nginx:1"
	inspect.HostConfig.MaskedPaths = defaultMasked
	inspect.HostConfig.ReadonlyPaths = defaultReadonly
	spec := DockerContainerSpec{Image: "nginx:1"}
	args, err := dockerPreservedCreateArgs(inspect, &spec)
	if err != nil {
		t.Fatalf("default paths should be omitted: %v", err)
	}
	joined := strings.Join(args, "\x00")
	if strings.Contains(joined, "--masked-path") || strings.Contains(joined, "--readonly-path") || strings.Contains(joined, "systempaths=unconfined") {
		t.Fatalf("default paths must rely on daemon defaults: %#v", args)
	}

	// API 写入的 systempaths=unconfined 并未被 daemon 解析；旧容器实际仍使用
	// 默认屏蔽路径。重建时不能把它重新透传给 CLI，否则会被解释成真的 unconfined。
	inspect.HostConfig.SecurityOpt = []string{"systempaths=unconfined", "no-new-privileges:true"}
	args, err = dockerPreservedCreateArgs(inspect, &spec)
	if err != nil {
		t.Fatalf("default paths with inert security opt: %v", err)
	}
	if strings.Contains(strings.Join(args, "\x00"), "systempaths=unconfined") {
		t.Fatalf("inert systempaths security opt must not be forwarded: %#v", args)
	}
	if !dockerArgValueIndex(args, "--security-opt", "no-new-privileges:true") {
		t.Fatalf("other security options must remain: %#v", args)
	}

	// --security-opt systempaths=unconfined 在 inspect 中是两个空数组；必须用
	// docker CLI 真正支持的 security-opt 表达，否则重建后会重新启用屏蔽路径。
	inspect.HostConfig.MaskedPaths = []string{}
	inspect.HostConfig.ReadonlyPaths = []string{}
	args, err = dockerPreservedCreateArgs(inspect, &spec)
	if err != nil {
		t.Fatalf("explicit empty system paths should be supported: %v", err)
	}
	if !dockerArgValueIndex(args, "--security-opt", "systempaths=unconfined") {
		t.Fatalf("unconfined system paths missing from args: %#v", args)
	}
	count := 0
	for _, arg := range args {
		if arg == "systempaths=unconfined" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("unconfined security option must be emitted exactly once: %#v", args)
	}

	inspect.HostConfig.SecurityOpt = nil
	inspect.HostConfig.MaskedPaths = append(append([]string{}, defaultMasked...), "/etc/secret")
	inspect.HostConfig.ReadonlyPaths = defaultReadonly
	if _, err := dockerPreservedCreateArgs(inspect, &spec); err == nil {
		t.Fatal("custom masked paths must be rejected instead of silently dropped")
	}
	// 从默认集合中删掉一项也是自定义配置，不能因为剩余项合法就重新加回默认值。
	inspect.HostConfig.MaskedPaths = defaultMasked[1:]
	inspect.HostConfig.ReadonlyPaths = defaultReadonly
	if _, err := dockerPreservedCreateArgs(inspect, &spec); err == nil {
		t.Fatal("customized subset of masked paths must be rejected")
	}
	// 旧版 daemon 的完整基础默认集仍然合法。
	legacyBase := defaultMasked[:10]
	inspect.HostConfig.MaskedPaths = legacyBase
	if _, err := dockerPreservedCreateArgs(inspect, &spec); err != nil {
		t.Fatalf("legacy default masked paths should be accepted: %v", err)
	}
	// 新版默认集只删一个 interrupts（保留 powercap/thermal）不是任何版本的
	// 完整默认集，应按自定义配置处理。
	withoutInterrupts := make([]string, 0, len(defaultMasked)-1)
	for _, item := range defaultMasked {
		if item != "/proc/interrupts" {
			withoutInterrupts = append(withoutInterrupts, item)
		}
	}
	inspect.HostConfig.MaskedPaths = withoutInterrupts
	if _, err := dockerPreservedCreateArgs(inspect, &spec); err == nil {
		t.Fatal("partial subset of the current default masked paths must be rejected")
	}

	// privileged 容器本来就不受 MaskedPaths/ReadonlyPaths 约束，重建时无需保留。
	privileged := dockerInspectContainer{}
	privileged.Config.Image = "nginx:1"
	privileged.HostConfig.Privileged = true
	privileged.HostConfig.MaskedPaths = []string{"/etc/secret"}
	privileged.HostConfig.ReadonlyPaths = []string{"/etc/readonly"}
	privilegedSpec := DockerContainerSpec{Image: "nginx:1", Privileged: true}
	if _, err := dockerPreservedCreateArgs(privileged, &privilegedSpec); err != nil {
		t.Fatalf("privileged container system paths are ignored and should be accepted: %v", err)
	}
	// 非特权容器自定义了路径，但用户这次改成 privileged：新配置忽略路径，应放行。
	inspect.HostConfig.MaskedPaths = []string{"/etc/secret"}
	inspect.HostConfig.ReadonlyPaths = []string{"/etc/readonly"}
	if _, err := dockerPreservedCreateArgs(inspect, &privilegedSpec); err != nil {
		t.Fatalf("switching to privileged should not be blocked by old custom paths: %v", err)
	}
	// 旧容器是 privileged，新配置取消特权：新容器走 daemon 默认屏蔽即可。
	if _, err := dockerPreservedCreateArgs(privileged, &spec); err != nil {
		t.Fatalf("leaving privileged mode should fall back to daemon defaults: %v", err)
	}
}

func TestDockerExecHealthcheckHandling(t *testing.T) {
	imageHealth := &dockerHealthcheck{Test: []string{"CMD", "curl", "-f", "http://localhost"}, Interval: 30e9}
	containerHealth := &dockerHealthcheck{Test: []string{"CMD", "curl", "-f", "http://localhost"}, Interval: 30e9}
	if !dockerHealthcheckCanInheritExecTest(containerHealth, imageHealth) {
		t.Fatal("image-inherited exec healthcheck should be omitted and inherited again")
	}
	changed := &dockerHealthcheck{Test: []string{"CMD", "curl", "-f", "http://localhost"}, Interval: 60e9}
	if !dockerHealthcheckCanInheritExecTest(changed, imageHealth) {
		t.Fatal("customized timing with an image-identical exec Test can still be preserved")
	}
	explicitZero := &dockerHealthcheck{Test: []string{"CMD", "curl", "-f", "http://localhost"}, Interval: 0}
	if dockerHealthcheckCanInheritExecTest(explicitZero, imageHealth) {
		t.Fatal("explicit zero timing cannot be expressed when the image has a non-zero interval")
	}
	differentTest := &dockerHealthcheck{Test: []string{"CMD", "wget", "-qO-", "http://localhost"}}
	if dockerHealthcheckCanInheritExecTest(differentTest, imageHealth) {
		t.Fatal("a different exec Test must not be inherited from the image")
	}

	// Test 置空（交给 daemon 从镜像回填）后，应只输出被覆盖的时间参数，不能输出
	// --health-cmd 把它改写成 CMD-SHELL。
	inspect := dockerInspectContainer{}
	inspect.Config.Image = "nginx:1"
	inspect.Config.Healthcheck = &dockerHealthcheck{Interval: 60e9}
	spec := DockerContainerSpec{Image: "nginx:1"}
	args, err := dockerPreservedCreateArgs(inspect, &spec)
	if err != nil {
		t.Fatalf("preserve partial exec healthcheck: %v", err)
	}
	if !dockerArgValueIndex(args, "--health-interval", "1m0s") {
		t.Fatalf("custom health interval missing: %#v", args)
	}
	if dockerArgValueIndex(args, "--health-cmd", "curl -f http://localhost") || strings.Contains(strings.Join(args, "\x00"), "--health-cmd") {
		t.Fatalf("partial exec healthcheck must not emit --health-cmd: %#v", args)
	}

	inspect.Config.Healthcheck = containerHealth
	if _, err := dockerPreservedCreateArgs(inspect, &spec); err == nil {
		t.Fatal("exec healthcheck that cannot be inherited must be rejected")
	}
}

func TestDockerStopTimeoutZeroPreserved(t *testing.T) {
	zero := 0
	inspect := dockerInspectContainer{}
	inspect.Config.Image = "nginx:1"
	inspect.Config.StopTimeout = &zero
	spec := DockerContainerSpec{Image: "nginx:1"}
	args, err := dockerPreservedCreateArgs(inspect, &spec)
	if err != nil {
		t.Fatalf("preserve args: %v", err)
	}
	if !dockerArgValueIndex(args, "--stop-timeout", "0") {
		t.Fatalf("explicit stop timeout 0 was dropped: %#v", args)
	}
	negative := -1
	inspect.Config.StopTimeout = &negative
	args, err = dockerPreservedCreateArgs(inspect, &spec)
	if err != nil {
		t.Fatalf("preserve negative stop timeout: %v", err)
	}
	if !dockerArgValueIndex(args, "--stop-timeout", "-1") {
		t.Fatalf("negative stop timeout means no timeout and must be preserved: %#v", args)
	}
}

func assertDockerCreateFlagsAreKnown(t *testing.T, args []string, wantImage string) {
	t.Helper()
	valueFlags := map[string]struct{}{
		"--platform": {}, "--entrypoint": {}, "--name": {}, "--restart": {}, "--hostname": {},
		"--network": {}, "--ip": {}, "--ip6": {}, "--network-alias": {}, "--dns": {}, "--add-host": {},
		"-p": {}, "-v": {}, "-e": {}, "--label": {}, "--device": {}, "--ulimit": {},
		"--user": {}, "--workdir": {}, "--domainname": {}, "--mac-address": {}, "--stop-signal": {},
		"--stop-timeout": {}, "--health-cmd": {}, "--health-interval": {}, "--health-timeout": {},
		"--health-start-period": {}, "--health-start-interval": {}, "--health-retries": {},
		"--expose": {}, "--cap-add": {}, "--cap-drop": {}, "--security-opt": {}, "--memory": {},
		"--memory-swap": {}, "--memory-reservation": {}, "--memory-swappiness": {}, "--cpus": {},
		"--cpu-quota": {}, "--cpu-period": {}, "--cpu-shares": {}, "--cpuset-cpus": {},
		"--cpuset-mems": {}, "--blkio-weight": {}, "--oom-score-adj": {}, "--pids-limit": {},
		"--shm-size": {}, "--device-cgroup-rule": {}, "--storage-opt": {}, "--tmpfs": {},
		"--sysctl": {}, "--log-driver": {}, "--log-opt": {}, "--volume-driver": {}, "--link": {},
		"--dns-option": {}, "--dns-search": {}, "--group-add": {}, "--ipc": {}, "--cgroupns": {},
		"--pid": {}, "--uts": {}, "--userns": {}, "--cgroup-parent": {}, "--runtime": {},
		"--isolation": {},
	}
	boolFlags := map[string]struct{}{
		"run": {}, "create": {}, "-d": {}, "-t": {}, "-i": {}, "--rm": {}, "--privileged": {},
		"--init": {}, "--read-only": {}, "--no-healthcheck": {}, "--oom-kill-disable": {},
	}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if _, ok := boolFlags[arg]; ok {
			continue
		}
		if _, ok := valueFlags[arg]; ok {
			index++
			if index >= len(args) {
				t.Fatalf("docker flag %q is missing its value: %#v", arg, args)
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			t.Fatalf("generated args use unknown docker CLI flag %q: %#v", arg, args)
		}
		// 第一个非选项参数必须是镜像，之后才是镜像内命令。
		if arg != wantImage {
			t.Fatalf("first positional arg = %q, want image %q: %#v", arg, wantImage, args)
		}
		return
	}
	t.Fatalf("generated args are missing image %q: %#v", wantImage, args)
}

func TestAllDockerCreateFlagsAreKnownCLIOptions(t *testing.T) {
	zero, swappiness, oomDisabled, pids := 0, int64(10), true, int64(128)
	inspect := dockerInspectContainer{
		ID:       "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Name:     "/web",
		Platform: "linux/amd64",
	}
	inspect.Config.User = "1000:1000"
	inspect.Config.WorkingDir = "/app"
	inspect.Config.Domainname = "example.test"
	inspect.Config.MacAddress = "02:42:ac:11:00:02"
	inspect.Config.StopSignal = "SIGTERM"
	inspect.Config.StopTimeout = &zero
	inspect.Config.Healthcheck = &dockerHealthcheck{
		Test:          []string{"CMD-SHELL", "curl -f localhost"},
		Interval:      30e9,
		Timeout:       5e9,
		StartPeriod:   10e9,
		StartInterval: 2e9,
		Retries:       3,
	}
	inspect.Config.ExposedPorts = map[string]struct{}{"9000/tcp": {}}
	inspect.HostConfig.CapAdd = []string{"NET_ADMIN"}
	inspect.HostConfig.CapDrop = []string{"MKNOD"}
	inspect.HostConfig.SecurityOpt = []string{"no-new-privileges:true"}
	inspect.HostConfig.Memory = 512 * 1024 * 1024
	inspect.HostConfig.MemorySwap = 1024 * 1024 * 1024
	inspect.HostConfig.MemoryReservation = 256 * 1024 * 1024
	inspect.HostConfig.MemorySwappiness = &swappiness
	inspect.HostConfig.NanoCpus = 1500000000
	inspect.HostConfig.CPUShares = 512
	inspect.HostConfig.CpusetCpus = "0-1"
	inspect.HostConfig.CpusetMems = "0"
	inspect.HostConfig.BlkioWeight = 500
	inspect.HostConfig.OomScoreAdj = 100
	inspect.HostConfig.OomKillDisable = &oomDisabled
	inspect.HostConfig.PidsLimit = &pids
	inspect.HostConfig.ShmSize = 64 * 1024 * 1024
	inspect.HostConfig.DeviceCgroupRules = []string{"c 1:3 rwm"}
	inspect.HostConfig.StorageOpt = map[string]string{"size": "10G"}
	inspect.HostConfig.Tmpfs = map[string]string{"/run": "rw,size=64m"}
	inspect.HostConfig.Sysctls = map[string]string{"net.ipv4.ip_forward": "1"}
	inspect.HostConfig.LogConfig.Type = "json-file"
	inspect.HostConfig.LogConfig.Config = map[string]string{"max-size": "10m"}
	inspect.HostConfig.VolumeDriver = "local"
	inspect.HostConfig.Links = []string{"redis:redis"}
	inspect.HostConfig.DNSOptions = []string{"ndots:1"}
	inspect.HostConfig.DNSSearch = []string{"example.test"}
	inspect.HostConfig.GroupAdd = []string{"1000"}
	inspect.HostConfig.IpcMode = "shareable"
	inspect.HostConfig.CgroupnsMode = "host"
	inspect.HostConfig.PidMode = "host"
	inspect.HostConfig.UTSMode = "host"
	inspect.HostConfig.UsernsMode = "host"
	inspect.HostConfig.CgroupParent = "/docker"
	inspect.HostConfig.Runtime = "runc"
	inspect.HostConfig.Isolation = "default"
	inspect.HostConfig.MaskedPaths = testDockerDefaultMaskedPaths()
	inspect.HostConfig.ReadonlyPaths = testDockerDefaultReadonlyPaths()
	inspect.HostConfig.Binds = []string{"/data:/data:ro,z"}

	spec := DockerContainerSpec{
		Name: "web", Image: "nginx:1", Command: "nginx -g 'daemon off;'",
		Entrypoint: []string{"/bin/sh", "-c"}, RestartPolicy: "on-failure:3",
		TTY: true, OpenStdin: true, AutoRemove: true, Privileged: true, Init: true,
		ReadOnlyRootfs: true, Hostname: "web", Network: "front", StaticIP: "172.18.0.8",
		StaticIPv6: "fd00::8", NetworkAliases: []string{"web-alias"}, DNS: []string{"8.8.8.8"},
		ExtraHosts: []string{"db:10.0.0.2"},
		Ports:      []DockerPortSpec{{Host: 8080, Container: 80, Protocol: "tcp", HostIP: "127.0.0.1"}},
		Volumes:    []DockerVolumeMountSpec{{Host: "/data", Container: "/data", Mode: "ro"}, {Host: "cache", Container: "/cache", Mode: "rw"}},
		Env:        []DockerKeyValue{{Key: "A", Value: "1"}},
		Labels:     []DockerKeyValue{{Key: "app", Value: "web"}},
		Devices:    []string{"/dev/fuse:/dev/fuse:rwm"},
		Ulimits:    []DockerUlimitSpec{{Name: "nofile", Soft: 1024, Hard: 2048}},
	}
	extra, err := dockerPreservedCreateArgs(inspect, &spec)
	if err != nil {
		t.Fatalf("preserve args: %v", err)
	}
	args, err := buildDockerRunArgsWithExtra(spec, extra)
	if err != nil {
		t.Fatalf("build args: %v", err)
	}
	assertDockerCreateFlagsAreKnown(t, args, "nginx:1")
}

func TestDockerStopAlreadyStopped(t *testing.T) {
	if !dockerStopAlreadyStopped("", errors.New("Error response from daemon: container is already stopped")) {
		t.Fatal("Docker 304 already-stopped response must be accepted")
	}
	if !dockerStopAlreadyStopped("", errors.New("container is not running")) {
		t.Fatal("legacy not-running response must be accepted")
	}
	if dockerStopAlreadyStopped("", errors.New("permission denied")) {
		t.Fatal("real stop errors must not be ignored")
	}
	if dockerStopAlreadyStopped("", nil) {
		t.Fatal("successful stop must not be treated as already stopped")
	}
}

func TestDockerPlanPreservesGatewayPriority(t *testing.T) {
	inspect := dockerInspectContainer{}
	inspect.HostConfig.NetworkMode = "front"
	inspect.Networks.Networks = map[string]dockerInspectNetworkEndpoint{
		"front": {GwPriority: 5, Aliases: []string{"web"}},
		"back":  {GwPriority: 9, Aliases: []string{"api"}},
	}
	plan, err := planDockerUpdateNetwork(inspect, DockerContainerSpec{Network: "front"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.PrimaryGwPriority != 5 {
		t.Fatalf("primary gw priority lost: %#v", plan)
	}
	if len(plan.ExtraNetworks) != 1 || plan.ExtraNetworks[0].GwPriority != 9 {
		t.Fatalf("extra network gw priority lost: %#v", plan.ExtraNetworks)
	}

	args, err := buildDockerRunArgsWithExtra(DockerContainerSpec{
		Image:             "nginx:1",
		Network:           "front",
		NetworkGwPriority: 5,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !dockerArgValueIndex(args, "--network", "name=front,gw-priority=5") {
		t.Fatalf("primary gw priority missing from create args: %#v", args)
	}
	args, err = buildDockerRunArgsWithExtra(DockerContainerSpec{
		Image:   "nginx:1",
		Network: "front",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !dockerArgValueIndex(args, "--network", "front") || strings.Contains(strings.Join(args, " "), "gw-priority") {
		t.Fatalf("zero gw priority must keep the plain --network argument: %#v", args)
	}
}

func TestDockerUpdateNetworkNamesExcludesSpecialModes(t *testing.T) {
	plan := dockerUpdatePlan{
		PrimaryNetwork: "front",
		ExtraNetworks: []dockerNetworkAttachment{
			{Network: "back"},
			{Network: "host"},
			{Network: "container:abc"},
			{Network: "front"},
		},
	}
	got := dockerUpdateNetworkNames(plan)
	if strings.Join(got, ",") != "back,front" {
		t.Fatalf("unexpected network names: %#v", got)
	}
}

func TestResolveDockerUpdateHostname(t *testing.T) {
	inspect := dockerInspectContainer{}
	inspect.HostConfig.NetworkMode = "container:target"
	inspect.Config.Hostname = "target-host"

	spec := DockerContainerSpec{Hostname: "target-host"}
	if err := resolveDockerUpdateHostname(inspect, &spec, "container:target"); err != nil {
		t.Fatalf("inherited hostname should be accepted: %v", err)
	}
	if spec.Hostname != "" {
		t.Fatalf("inherited hostname must be omitted on rebuild: %q", spec.Hostname)
	}

	spec = DockerContainerSpec{Hostname: "custom"}
	if err := resolveDockerUpdateHostname(inspect, &spec, "container:target"); err == nil {
		t.Fatal("explicit hostname with shared network namespace must be rejected")
	}

	spec = DockerContainerSpec{Hostname: "custom"}
	if err := resolveDockerUpdateHostname(inspect, &spec, "front"); err != nil || spec.Hostname != "custom" {
		t.Fatalf("normal network must keep its hostname: %q, %v", spec.Hostname, err)
	}

	regular := dockerInspectContainer{}
	regular.HostConfig.NetworkMode = "front"
	regular.Config.Hostname = "custom"
	spec = DockerContainerSpec{Hostname: "custom"}
	if err := resolveDockerUpdateHostname(regular, &spec, "container:target"); err == nil {
		t.Fatal("switching to a shared network with a hostname must be rejected")
	}
}

func TestDockerReplacementStartedSuccessfully(t *testing.T) {
	if !dockerReplacementStartedSuccessfully("running|0", nil) ||
		!dockerReplacementStartedSuccessfully("restarting|0", nil) ||
		!dockerReplacementStartedSuccessfully("exited|0", nil) {
		t.Fatal("running and cleanly exited replacements should be accepted")
	}
	for _, value := range []string{"exited|1", "dead|0", "created|0", "", "running"} {
		if dockerReplacementStartedSuccessfully(value, nil) {
			t.Fatalf("unexpected success for state output %q", value)
		}
	}
	if dockerReplacementStartedSuccessfully("running|0", errors.New("inspect failed")) {
		t.Fatal("inspect failure must not be treated as success")
	}
}

func TestParseDockerImageHealthcheckOutput(t *testing.T) {
	imageID, health, err := parseDockerImageHealthcheckOutput(`sha256:123|{"Test":["CMD","curl","-f","http://localhost"],"Interval":30000000000,"Retries":3}`)
	if err != nil || imageID != "sha256:123" || health == nil || len(health.Test) != 4 || health.Retries != 3 {
		t.Fatalf("unexpected parsed healthcheck: %q %#v %v", imageID, health, err)
	}
	imageID, health, err = parseDockerImageHealthcheckOutput("sha256:123|null")
	if err != nil || imageID != "sha256:123" || health != nil {
		t.Fatalf("null healthcheck should keep image id: %q %#v %v", imageID, health, err)
	}
	for _, invalid := range []string{"", "sha256:123", "sha256:123|", "|null", "sha256:123|{bad"} {
		if _, _, err := parseDockerImageHealthcheckOutput(invalid); err == nil {
			t.Fatalf("invalid healthcheck output %q must be rejected", invalid)
		}
	}
}

func TestDockerAPIVersionAtLeast(t *testing.T) {
	if !dockerAPIVersionAtLeast("1.42", 1, 42) || !dockerAPIVersionAtLeast("1.47", 1, 42) ||
		!dockerAPIVersionAtLeast("v1.44", 1, 42) || !dockerAPIVersionAtLeast("2.0", 1, 42) {
		t.Fatal("supported Docker API versions were rejected")
	}
	for _, version := range []string{"1.41", "1.9", "0.42", "", "dev", "v1", "docker"} {
		if dockerAPIVersionAtLeast(version, 1, 42) {
			t.Fatalf("unsupported API version %q was accepted", version)
		}
	}
}

func TestRewriteDockerComposeConfigDirs(t *testing.T) {
	got := rewriteDockerComposeConfigDirs("/link/compose.yaml,/link/override.yaml", func(dir string) string {
		if dir == "/link" {
			return "/srv/app"
		}
		return ""
	})
	if got != "/srv/app/compose.yaml,/srv/app/override.yaml" {
		t.Fatalf("symlink config dirs not rewritten: %q", got)
	}
	original := "/opt/app/compose.yaml"
	if got := rewriteDockerComposeConfigDirs(original, func(string) string { return "" }); got != original {
		t.Fatalf("unchanged path must be preserved: %q", got)
	}
}

func TestDockerRemoteFileGuardsAndNameLockScripts(t *testing.T) {
	guard := dockerFileGuardCommand(`"/srv/app/.env"`, &dockerFileGuard{expectedHash: "abc123"})
	for _, want := range []string{"hash_file", `"/srv/app/.env"`, "abc123", "目标文件已被其他程序修改"} {
		if !strings.Contains(guard, want) {
			t.Fatalf("hash guard missing %q: %s", want, guard)
		}
	}
	missingGuard := dockerFileGuardCommand(`"/srv/app/.env"`, &dockerFileGuard{expectMissing: true})
	if !strings.Contains(missingGuard, `[ ! -e "/srv/app/.env" ]`) {
		t.Fatalf("missing guard does not check target: %s", missingGuard)
	}
	replace := dockerReplaceTempFileCommand(`"/srv/app/.env"`, `"/srv/app/tmp"`, "/srv/app/tmp.abc", "true")
	for _, want := range []string{`[ -d "/srv/app/.env" ]`, `[ ! -f "/srv/app/.env" ]`, "mv -f"} {
		if !strings.Contains(replace, want) {
			t.Fatalf("replace command missing directory guard %q: %s", want, replace)
		}
	}
	lock := dockerComposeNameLockScript("demo", "token-123")
	for _, want := range []string{"flock -w 10 9", `guard="$lock.guard"`, "use_flock=1", dockerComposeFlockGuardMarker, "mkdir \"$lock\"", "3600", "token-123"} {
		if !strings.Contains(lock, want) {
			t.Fatalf("name lock script missing %q: %s", want, lock)
		}
	}
	release := dockerComposeNameLockReleaseScript("demo", "token-123")
	for _, want := range []string{".locks/demo", `current=$(cat "$lock/token"`, `[ -z "$current" ]`, "token-123", "flock -w 10 9", "__LUMETERM_LOCK_RELEASE_FAILED__"} {
		if !strings.Contains(release, want) {
			t.Fatalf("name lock release script missing %q: %s", want, release)
		}
	}
}

func TestDockerComposeNameLockReleaseAttempts(t *testing.T) {
	if got := dockerComposeNameLockReleaseAttempts("plain-output\n"); got != 1 {
		t.Fatalf("unguarded acquisition must not retry release: %d", got)
	}
	if got := dockerComposeNameLockReleaseAttempts("ok\n" + dockerComposeFlockGuardMarker + "\n"); got != 3 {
		t.Fatalf("guarded acquisition should retry release: %d", got)
	}
}
