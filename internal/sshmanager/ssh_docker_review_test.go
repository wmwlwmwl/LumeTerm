package sshmanager

import (
	"encoding/json"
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
			Tmpfs:       map[string]string{"/run": "rw,size=64m"},
			Sysctls:     map[string]string{"net.ipv4.ip_forward": "1"},
			Binds:       []string{"/data:/data:ro,z"},
			MaskedPaths: []string{"/proc/kcore"},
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
	for _, fragment := range []string{"--user\x001000:1000", "--workdir\x00/app", "--cap-add\x00NET_ADMIN", "--security-opt\x00no-new-privileges:true", "--memory\x00536870912", "--cpus\x001.5", "--pids-limit\x00256", "--log-driver\x00json-file", "--log-opt\x00max-size=10m", "--tmpfs\x00/run:rw,size=64m", "--sysctl\x00net.ipv4.ip_forward=1", "-v\x00/data:/data:ro,z", "--expose\x009000/tcp", "--stop-signal\x00SIGTERM", "--stop-timeout\x0015", "--health-cmd\x00curl -f localhost", "--masked-path\x00/proc/kcore"} {
		if !strings.Contains(joined, fragment) {
			t.Fatalf("preserved args missing %q: %#v", fragment, args)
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
	  "Name":"/web",
	  "State":{"Running":true},
	  "Config":{
	    "Hostname":"0123456789ab","Domainname":"","User":"1000",
	    "ExposedPorts":{"9000/tcp":{}},"Env":["A=1"],"Cmd":["nginx"],
	    "Healthcheck":{"Test":["CMD","curl","-f","http://localhost"],"Interval":30000000000,"Timeout":5000000000,"Retries":3},
	    "Image":"nginx:1","WorkingDir":"/app","Entrypoint":["/bin/sh","-c"],
	    "Labels":{},"StopSignal":"SIGTERM","StopTimeout":10
	  },
	  "HostConfig":{
	    "Binds":["/data:/data:ro,z"],"NetworkMode":"front","PortBindings":{},
	    "RestartPolicy":{"Name":"on-failure","MaximumRetryCount":3},"AutoRemove":false,
	    "CapAdd":["NET_ADMIN"],"SecurityOpt":["no-new-privileges:true"],
	    "Memory":536870912,"CpuShares":512,"NanoCpus":0,"PidsLimit":null,
	    "LogConfig":{"Type":"json-file","Config":{"max-size":"10m"}},
	    "Tmpfs":{"/run":"rw"},"Dns":["8.8.8.8"],"MaskedPaths":["/proc/kcore"]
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
	for _, expected := range []string{"--user\x001000", "--workdir\x00/app", "--cap-add\x00NET_ADMIN", "--memory\x00536870912", "--cpu-shares\x00512", "-v\x00/data:/data:ro,z", "--health-cmd\x00'curl' '-f' 'http://localhost'"} {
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
	if systemdEnv["HTTP_PROXY"] != "http://user:p%40ss@proxy:1" {
		t.Fatalf("systemd escaped percent not decoded: %#v", systemdEnv)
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
	merged := applyDockerComposeProjectRecords(items, records, status)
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
	merged := applyDockerComposeProjectRecords(items, records, status)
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
