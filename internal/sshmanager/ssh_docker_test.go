package sshmanager

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestValidateDockerValues(t *testing.T) {
	validRefs := []string{"web", "web-1", "web_1", "a", "0123abc", strings.Repeat("a", 128)}
	for _, value := range validRefs {
		if _, err := validateDockerRef(value); err != nil {
			t.Fatalf("validateDockerRef(%q) unexpected error: %v", value, err)
		}
	}
	invalidRefs := []string{"", "-web", "web/1", "web 1", "web\nx", strings.Repeat("a", 129)}
	for _, value := range invalidRefs {
		if _, err := validateDockerRef(value); err == nil {
			t.Fatalf("validateDockerRef(%q) expected error", value)
		}
	}

	for _, value := range []string{"nginx", "nginx:1.25", "library/nginx:latest", "ghcr.io/foo/bar@sha256:abcd"} {
		if _, err := validateDockerImage(value); err != nil {
			t.Fatalf("validateDockerImage(%q) unexpected error: %v", value, err)
		}
	}
	for _, value := range []string{"", "bad image", "nginx image", "nginx;rm"} {
		if _, err := validateDockerImage(value); err == nil {
			t.Fatalf("validateDockerImage(%q) expected error", value)
		}
	}

	for _, value := range []string{"blog", "my-app_1", "a"} {
		if _, err := validateDockerComposeName(value); err != nil {
			t.Fatalf("validateDockerComposeName(%q) unexpected error: %v", value, err)
		}
	}
	for _, value := range []string{"", "Blog", "-app", "app/sub", "app space"} {
		if _, err := validateDockerComposeName(value); err == nil {
			t.Fatalf("validateDockerComposeName(%q) expected error", value)
		}
	}

	if got, err := validateDockerRemotePath("/data/./docker/../images/"); err != nil || got != "/data/images" {
		t.Fatalf("validateDockerRemotePath clean = %q, %v", got, err)
	}
	for _, value := range []string{"", "data", "/data\x00"} {
		if _, err := validateDockerRemotePath(value); err == nil {
			t.Fatalf("validateDockerRemotePath(%q) expected error", value)
		}
	}
}

func TestSplitCommandArgs(t *testing.T) {
	cases := []struct {
		input string
		want  []string
	}{
		{"", nil},
		{"   ", nil},
		{"sh -c \"echo hi\"", []string{"sh", "-c", "echo hi"}},
		{`echo 'a b' c\ d`, []string{"echo", "a b", "c d"}},
		{`"" ''`, []string{"", ""}},
		{"a\tb\nc", []string{"a", "b", "c"}},
		{`say \'hi\'`, []string{"say", "'hi'"}},
	}
	for _, tc := range cases {
		got, err := splitCommandArgs(tc.input)
		if err != nil {
			t.Fatalf("splitCommandArgs(%q) error: %v", tc.input, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("splitCommandArgs(%q) = %#v, want %#v", tc.input, got, tc.want)
		}
	}
	for _, input := range []string{`"unclosed`, `'unclosed`, `trailing\`, "bad\x00arg"} {
		if _, err := splitCommandArgs(input); err == nil {
			t.Fatalf("splitCommandArgs(%q) expected error", input)
		}
	}
}

func TestBuildDockerRunArgs(t *testing.T) {
	spec := DockerContainerSpec{
		Name:           "web",
		Image:          "nginx:1.25",
		Command:        `sh -c "echo hi"`,
		RestartPolicy:  "unless-stopped",
		TTY:            true,
		OpenStdin:      true,
		AutoRemove:     true,
		Privileged:     true,
		Init:           true,
		ReadOnlyRootfs: true,
		Hostname:       "web1",
		Network:        "appnet",
		StaticIP:       "172.18.0.5",
		NetworkAliases: []string{"web"},
		DNS:            []string{"8.8.8.8"},
		ExtraHosts:     []string{"db:10.0.0.5"},
		Ports: []DockerPortSpec{
			{Host: 8080, Container: 80, Protocol: "tcp", HostIP: "127.0.0.1"},
			{Container: 53, Protocol: "udp"},
			{Host: 8443, Container: 443, Protocol: "tcp", HostIP: "::1"},
			{Container: 8081, Protocol: "tcp", HostIP: "127.0.0.1"},
		},
		Volumes: []DockerVolumeMountSpec{
			{Host: "/data", Container: "/usr/share/nginx/html", Mode: "ro"},
		},
		Env:     []DockerKeyValue{{Key: "A", Value: "1"}},
		Labels:  []DockerKeyValue{{Key: "role", Value: "web"}},
		Devices: []string{"/dev/fuse"},
		Ulimits: []DockerUlimitSpec{{Name: "nofile", Soft: 1024, Hard: 2048}},
	}
	got, err := buildDockerRunArgs(spec)
	if err != nil {
		t.Fatalf("buildDockerRunArgs error: %v", err)
	}
	want := []string{
		"run", "-d", "--name", "web", "--restart", "unless-stopped",
		"-t", "-i", "--rm", "--privileged", "--init", "--read-only",
		"--hostname", "web1", "--network", "appnet", "--ip", "172.18.0.5",
		"--network-alias", "web", "--dns", "8.8.8.8", "--add-host", "db:10.0.0.5",
		"-p", "127.0.0.1:8080:80/tcp", "-p", "53/udp", "-p", "[::1]:8443:443/tcp", "-p", "127.0.0.1::8081/tcp",
		"-v", "/data:/usr/share/nginx/html:ro",
		"-e", "A=1", "--label", "role=web", "--device", "/dev/fuse",
		"--ulimit", "nofile=1024:2048", "nginx:1.25", "sh", "-c", "echo hi",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildDockerRunArgs mismatch:\n got %#v\nwant %#v", got, want)
	}

	invalid := []DockerContainerSpec{
		{Image: "bad image"},
		{Image: "nginx", RestartPolicy: "sometimes"},
		{Image: "nginx", Ports: []DockerPortSpec{{Container: 70000}}},
		{Image: "nginx", Ports: []DockerPortSpec{{Container: 80, Protocol: "http"}}},
		{Image: "nginx", Ports: []DockerPortSpec{{Host: 8080, Container: 80, HostIP: "not-an-ip"}}},
		{Image: "nginx", Volumes: []DockerVolumeMountSpec{{Host: "/data", Container: "relative"}}},
		{Image: "nginx", StaticIP: "not-an-ip"},
		{Image: "nginx", Command: `"unclosed`},
	}
	for _, item := range invalid {
		if _, err := buildDockerRunArgs(item); err == nil {
			t.Fatalf("buildDockerRunArgs(%#v) expected error", item)
		}
	}
}

func TestParseDockerJSON(t *testing.T) {
	output := "WARNING: something\n{\"ID\":\"a\",\"Names\":\"web\"}\n\n{\"ID\":\"b\",\"Names\":\"db\"}\n"
	items, err := parseDockerJSONLines(output)
	if err != nil {
		t.Fatalf("parseDockerJSONLines error: %v", err)
	}
	if len(items) != 2 || items[0]["Names"] != "web" || items[1]["ID"] != "b" {
		t.Fatalf("parseDockerJSONLines unexpected: %#v", items)
	}
	if _, err := parseDockerJSONLines("{\"broken\""); err == nil {
		t.Fatal("parseDockerJSONLines expected error for broken JSON")
	}

	arrayOutput := "warning line\n[{\"Name\":\"blog\",\"Status\":\"running(1)\",\"ConfigFiles\":\"/root/.lumeterm/docker/compose/blog/docker-compose.yml\"}]"
	objects, err := parseDockerJSONArray(arrayOutput)
	if err != nil {
		t.Fatalf("parseDockerJSONArray error: %v", err)
	}
	if len(objects) != 1 || objects[0]["Name"] != "blog" {
		t.Fatalf("parseDockerJSONArray unexpected: %#v", objects)
	}
	if empty, err := parseDockerJSONArray(""); err != nil || len(empty) != 0 {
		t.Fatalf("parseDockerJSONArray empty = %#v, %v", empty, err)
	}
}

func TestBuildDockerComposeItems(t *testing.T) {
	status := indexComposeStatus([]map[string]interface{}{
		{"Name": "blog", "Status": "running(2)", "ConfigFiles": "/x/blog/docker-compose.yml"},
	})
	items := buildDockerComposeItems("blog\t1700000000\t/x/blog\nfresh\t0\t/x/fresh\n", status)
	if len(items) != 2 {
		t.Fatalf("buildDockerComposeItems len = %d", len(items))
	}
	if items[0]["Status"] != "running(2)" || items[0]["CreatedAt"] != int64(1700000000) {
		t.Fatalf("unexpected blog item: %#v", items[0])
	}
	if items[1]["Status"] != "unknown" || items[1]["Name"] != "fresh" {
		t.Fatalf("unexpected fresh item: %#v", items[1])
	}
}

func TestBuildDockerComposeItemsExternal(t *testing.T) {
	status := indexComposeStatus([]map[string]interface{}{
		{"Name": "blog", "Status": "running(2)", "ConfigFiles": "/x/blog/docker-compose.yml"},
		{"Name": "ext", "Status": "exited(1)", "ConfigFiles": "/opt/stack/compose.yaml"},
	})
	items := buildDockerComposeItems("blog\t1700000000\t/x/blog\n", status)
	if len(items) != 2 {
		t.Fatalf("buildDockerComposeItems len = %d", len(items))
	}
	if items[0]["Managed"] != true {
		t.Fatalf("managed item flag missing: %#v", items[0])
	}
	if items[1]["Name"] != "ext" || items[1]["Path"] != "/opt/stack" || items[1]["Managed"] != false {
		t.Fatalf("unexpected external item: %#v", items[1])
	}
}

func TestBuildDockerComposeItemsSameNameExternal(t *testing.T) {
	// 同名外部项目不能合并到托管目录，否则编辑会写到另一个目录。
	status := indexComposeStatus([]map[string]interface{}{
		{"Name": "blog", "Status": "running(2)", "ConfigFiles": "/opt/stack/compose.yaml"},
	})
	items := buildDockerComposeItems("blog\t1700000000\t/x/blog\n", status)
	if len(items) != 2 {
		t.Fatalf("buildDockerComposeItems len = %d", len(items))
	}
	if items[0]["Managed"] != true || items[0]["Status"] != "unknown" || items[0]["ConfigFiles"] != "" {
		t.Fatalf("managed item must not borrow external status: %#v", items[0])
	}
	if items[1]["Managed"] != false || items[1]["Path"] != "/opt/stack" || items[1]["Status"] != "running(2)" {
		t.Fatalf("external item must keep its identity: %#v", items[1])
	}
}

func TestDockerComposeConfigFilesWithCommaDirectory(t *testing.T) {
	// 目录名本身含逗号：项目记录提供准确目录，状态里的 ConfigFiles 不能被逗号拆错。
	if got := dockerComposeConfigFileListInDir("/srv/a,b/docker-compose.yml", "/srv/a,b"); !reflect.DeepEqual(got, []string{"/srv/a,b/docker-compose.yml"}) {
		t.Fatalf("single config file with comma dir = %#v", got)
	}
	multi := dockerComposeConfigFileListInDir("/srv/a,b/compose.yaml,/srv/a,b/override.yaml", "/srv/a,b")
	if !reflect.DeepEqual(multi, []string{"/srv/a,b/compose.yaml", "/srv/a,b/override.yaml"}) {
		t.Fatalf("multi config files with comma dir = %#v", multi)
	}
	commaName := dockerComposeConfigFileListInDir("/srv/a,b/my,file.yaml,/srv/a,b/override.yaml", "/srv/a,b")
	if !reflect.DeepEqual(commaName, []string{"/srv/a,b/my,file.yaml", "/srv/a,b/override.yaml"}) {
		t.Fatalf("comma in file name and dir = %#v", commaName)
	}
	if !dockerComposeConfigFilesInDir("/srv/a,b/docker-compose.yml", "/srv/a,b") {
		t.Fatal("comma directory config must match its record dir")
	}
	if dockerComposeConfigFilesInDir("/srv/a,b/docker-compose.yml", "/srv/a") {
		t.Fatal("plain prefix dir must not match a sibling directory containing a comma")
	}
	if dockerComposeConfigFilesInDir("/srv/a/../b/compose.yaml", "/srv/a") {
		t.Fatal("parent traversal must not count as inside the record dir")
	}

	items := []map[string]interface{}{
		{"Name": "demo", "Path": "/srv/a", "Managed": false, "Status": "running(1)", "ConfigFiles": "/srv/a,b/docker-compose.yml"},
	}
	status := indexComposeStatus([]map[string]interface{}{
		{"Name": "demo", "Status": "running(1)", "ConfigFiles": "/srv/a,b/docker-compose.yml"},
	})
	records := []dockerComposeProjectRecord{{Name: "demo", Dir: "/srv/a,b", FileName: "docker-compose.yml"}}
	merged := applyDockerComposeProjectRecords(items, records, status, "/home/alice/.lumeterm/docker/compose")
	if len(merged) != 1 {
		t.Fatalf("comma dir project must merge into one item, got %#v", merged)
	}
	row := merged[0]
	if row["Path"] != "/srv/a,b" || row["Managed"] != true || row["Status"] != "running(1)" || row["ConfigFiles"] != "/srv/a,b/docker-compose.yml" {
		t.Fatalf("unexpected merged comma dir item: %#v", row)
	}
	if list, ok := row["ConfigFileList"].([]string); !ok || len(list) != 1 || list[0] != "/srv/a,b/docker-compose.yml" {
		t.Fatalf("ConfigFileList must preserve the comma path: %#v", row["ConfigFileList"])
	}

	// 没有项目记录时只能沿用 Compose 输出按逗号拆分；这里只确认该回退不会 panic/丢字段。
	built := buildDockerComposeItems("", status)
	if len(built) != 1 {
		t.Fatalf("unexpected external items: %#v", built)
	}
	if list, ok := built[0]["ConfigFileList"].([]string); !ok || len(list) != 2 || list[0] != "/srv/a" || list[1] != "b/docker-compose.yml" {
		t.Fatalf("legacy external ConfigFileList fallback unexpected: %#v", built[0]["ConfigFileList"])
	}
}

func TestIsManagedComposeDir(t *testing.T) {
	managed := []string{
		"$HOME/.lumeterm/docker/compose/blog",
		"~/.lumeterm/docker/compose/blog/",
		"$HOME/.lumeterm/docker/compose/a/b",
	}
	for _, dir := range managed {
		if !isManagedComposeDir(dir) {
			t.Fatalf("isManagedComposeDir(%q) = false, want true", dir)
		}
	}
	notManaged := []string{
		"",
		"$HOME/.lumeterm/docker/compose",
		"~/.lumeterm/docker/compose",
		"$HOME/.lumeterm/docker/compose-evil",
		"/opt/stack",
		"~/other",
		"$HOME/.lumeterm/docker/compose/../victim",
		"~/.lumeterm/docker/compose/a/../../victim",
	}
	for _, dir := range notManaged {
		if isManagedComposeDir(dir) {
			t.Fatalf("isManagedComposeDir(%q) = true, want false", dir)
		}
	}
}

func TestMergeDockerDaemonMirrors(t *testing.T) {
	updated, err := mergeDockerDaemonMirrors(`{"log-driver":"json-file","registry-mirrors":["https://old"]}`, []string{"https://new"})
	if err != nil {
		t.Fatalf("mergeDockerDaemonMirrors error: %v", err)
	}
	if !strings.Contains(updated, `"log-driver": "json-file"`) || !strings.Contains(updated, `"https://new"`) || strings.Contains(updated, `"https://old"`) {
		t.Fatalf("unexpected merged daemon.json: %s", updated)
	}
	cleared, err := mergeDockerDaemonMirrors(updated, nil)
	if err != nil || strings.Contains(cleared, "registry-mirrors") {
		t.Fatalf("clear mirrors = %q, %v", cleared, err)
	}
	fresh, err := mergeDockerDaemonMirrors("", []string{"https://mirror"})
	if err != nil || !strings.Contains(fresh, "registry-mirrors") {
		t.Fatalf("fresh daemon.json = %q, %v", fresh, err)
	}
	if _, err := mergeDockerDaemonMirrors("{broken", nil); err == nil {
		t.Fatal("mergeDockerDaemonMirrors expected error for invalid JSON")
	}
	if _, err := mergeDockerDaemonMirrors("null", []string{"https://mirror"}); err == nil {
		t.Fatal("mergeDockerDaemonMirrors expected error for JSON null")
	}
}

func TestDockerImageTarName(t *testing.T) {
	first := dockerImageTarName("team/app:1")
	second := dockerImageTarName("team_app:1")
	if first == second {
		t.Fatalf("导出文件名冲突: %q", first)
	}
	if strings.ContainsAny(strings.TrimSuffix(first, ".tar"), "/:@ ") {
		t.Fatalf("导出文件名未清理非法字符: %q", first)
	}
	if first != dockerImageTarName("team/app:1") {
		t.Fatal("导出文件名必须稳定")
	}
}

func TestBuildDockerProxyDropIn(t *testing.T) {
	got := buildDockerProxyDropIn("http://10.0.0.2:7890", "http://10.0.0.2:7891", "localhost,127.0.0.1")
	want := "[Service]\nEnvironment=\"HTTP_PROXY=http://10.0.0.2:7890\"\nEnvironment=\"HTTPS_PROXY=http://10.0.0.2:7891\"\nEnvironment=\"NO_PROXY=localhost,127.0.0.1\"\n"
	if got != want {
		t.Fatalf("buildDockerProxyDropIn = %q, want %q", got, want)
	}
	if got := buildDockerProxyDropIn("", "", ""); got != "" {
		t.Fatalf("buildDockerProxyDropIn empty = %q", got)
	}
}

func TestParseDockerProxyLines(t *testing.T) {
	parsed := parseDockerProxyLines("HTTP_PROXY=http://a:1\nno_proxy=localhost,10.0.0.0/8\nPATH=/bin\n", nil)
	if parsed["HTTP_PROXY"] != "http://a:1" || parsed["NO_PROXY"] != "localhost,10.0.0.0/8" {
		t.Fatalf("parseDockerProxyLines = %#v", parsed)
	}
	if _, ok := parsed["PATH"]; ok {
		t.Fatalf("parseDockerProxyLines should ignore PATH: %#v", parsed)
	}
}

func TestParseSystemdEnvironment(t *testing.T) {
	got := parseSystemdEnvironment(`HTTP_PROXY=http://a:1 "HTTPS_PROXY=http://b:2" NO_PROXY=localhost PATH=/bin`)
	if got["HTTP_PROXY"] != "http://a:1" || got["HTTPS_PROXY"] != "http://b:2" || got["NO_PROXY"] != "localhost" {
		t.Fatalf("parseSystemdEnvironment = %#v", got)
	}
	if _, ok := got["PATH"]; ok {
		t.Fatalf("parseSystemdEnvironment should ignore PATH: %#v", got)
	}
}

func TestParseDockerUnitInfo(t *testing.T) {
	fragment, dropIns, environment, environmentFiles := parseDockerUnitInfo("FragmentPath=/lib/systemd/system/docker.service\nDropInPaths=/etc/systemd/system/docker.service.d/proxy.conf /etc/systemd/system/docker.service.d/99-lumeterm-proxy.conf\nEnvironment=HTTP_PROXY=http://a:1\nEnvironmentFiles=/etc/default/docker (ignore_errors=no)\n")
	if fragment != "/lib/systemd/system/docker.service" {
		t.Fatalf("fragment = %q", fragment)
	}
	if len(dropIns) != 2 || dropIns[1] != "/etc/systemd/system/docker.service.d/99-lumeterm-proxy.conf" {
		t.Fatalf("dropIns = %#v", dropIns)
	}
	if environment != "HTTP_PROXY=http://a:1" {
		t.Fatalf("environment = %q", environment)
	}
	if len(environmentFiles) != 1 || environmentFiles[0] != "/etc/default/docker" {
		t.Fatalf("environmentFiles = %#v", environmentFiles)
	}
}

func TestComposePathExpr(t *testing.T) {
	valid := map[string]string{
		"/srv/app": "'/srv/app'",
		// 含 ".." 段的路径可能在远端跨符号链接解析，折叠会把 -f 指向另一个
		// 恰好同名的文件；保留原样交给远端按原始语义解析。
		"/srv/app/../x": "'/srv/app/../x'",
		"~/docker":      `"$HOME/docker"`,
		"$HOME/docker":  `"$HOME/docker"`,
		"~":             `"$HOME"`,
	}
	for input, want := range valid {
		got, err := composePathExpr(input)
		if err != nil || got != want {
			t.Fatalf("composePathExpr(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"", "relative/path", "~/x\nrm -rf", "/x\x00y"} {
		if _, err := composePathExpr(input); err == nil {
			t.Fatalf("composePathExpr(%q) expected error", input)
		}
	}
	// 路径里的 $ 与反引号必须被转义，不能发生命令替换。
	got, err := composePathExpr("~/a$(id)`id`")
	want := "\"$HOME/a\\$(id)\\`id\\`\""
	if err != nil || got != want {
		t.Fatalf("composePathExpr injection = %q, %v; want %q", got, err, want)
	}
}

func TestComposeAdjacentFilePathPreservesRawDirectory(t *testing.T) {
	cases := map[string]string{
		"/srv/app/link/../compose.yaml": "/srv/app/link/../.env",
		"/srv/app/compose.yaml":         "/srv/app/.env",
		"/compose.yaml":                 "/.env",
		"~/stacks/compose.yaml":         "~/stacks/.env",
		"$HOME/compose.yaml":            "$HOME/.env",
	}
	for input, want := range cases {
		if got := composeAdjacentFilePath(input, ".env"); got != want {
			t.Fatalf("composeAdjacentFilePath(%q) = %q, want %q", input, got, want)
		}
	}
	// 跨符号链接的 ".." 段必须保留，交给远端按与 YAML 相同的语义解析。
	envExpr, err := composePathExpr(composeAdjacentFilePath("/srv/app/link/../compose.yaml", ".env"))
	if err != nil || envExpr != "'/srv/app/link/../.env'" {
		t.Fatalf("raw env path expr = %q, %v", envExpr, err)
	}
	envExpr, err = composePathExpr(composeAdjacentFilePath("/srv/app/compose.yaml", ".env"))
	if err != nil || envExpr != "'/srv/app/.env'" {
		t.Fatalf("normal env path expr = %q, %v", envExpr, err)
	}
	// 保存时用同一规则取原始目录段，临时文件与 .env 才会落在目标文件真正所在的目录。
	rawDirs := map[string]string{
		"/srv/app/link/../compose.yaml": "/srv/app/link/..",
		"/srv/app/compose.yaml":         "/srv/app",
		"/compose.yaml":                 "/",
		"~/stacks/compose.yaml":         "~/stacks",
		"compose.yaml":                  "",
	}
	for input, want := range rawDirs {
		if got := composeRawDirPath(input); got != want {
			t.Fatalf("composeRawDirPath(%q) = %q, want %q", input, got, want)
		}
	}
}

// 保存必须写回编辑器实际读取的那组文件：配置路径带 link/.. 段时，列表给出的 dir 是
// 词法清理后的目录，按 dir/fileName 写入会落到另一个文件，也对不上同目录的 .env。
// configPath 与 dir/fileName 对不上时必须忽略，不能把写入范围扩大到别处。
func TestDockerComposeSaveFollowsEditorConfigPath(t *testing.T) {
	engine := containerEngine{Kind: containerEngineDocker, ComposeKind: containerComposeDocker}
	save := func(t *testing.T, extra map[string]interface{}) string {
		manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
			if strings.Contains(command, "mktemp") {
				return scriptedSSHReply{stdout: "/opt/releases/.lumeterm.tmp.1"}
			}
			return scriptedSSHReply{}
		})
		params := map[string]interface{}{
			"name": "ext", "dir": "/srv/app", "fileName": "compose.yaml",
			"content": "services: {}\n", "envContent": "A=1\n", "writeEnv": true, "keepExternal": true,
			"originalContent": "services: {}\n", "originalEnv": "A=1\n", "originalEnvExists": true,
		}
		for key, value := range extra {
			params[key] = value
		}
		result := manager.dockerComposeSave("session-prune", engine, params)
		if success, _ := result["success"].(bool); !success {
			t.Fatalf("save should succeed: %#v", result)
		}
		return strings.Join(recorder.all(), "\n")
	}

	commands := save(t, map[string]interface{}{"configPath": "/srv/app/link/../compose.yaml"})
	// 目标表达式必须与 ReadDockerCompose 读取时使用的完全相同，读写才落在同一组文件。
	for _, needle := range []string{
		`hash_file '/srv/app/link/../compose.yaml'`,
		`hash_file '/srv/app/link/../.env'`,
		`mktemp '/srv/app/link/..'/.lumeterm-compose.XXXXXX`,
		`mktemp '/srv/app/link/..'/.lumeterm-env.XXXXXX`,
	} {
		if !strings.Contains(commands, needle) {
			t.Fatalf("save must target the files the editor read, missing %q in:\n%s", needle, commands)
		}
	}
	for _, forbidden := range []string{`'/srv/app'/compose.yaml`, `'/srv/app'/compose.yaml'`, `'/srv/app/.env'`, `'/srv/app'/.env`} {
		if strings.Contains(commands, forbidden) {
			t.Fatalf("save must not fall back to the lexically cleaned directory, found %q", forbidden)
		}
	}

	cases := map[string]map[string]interface{}{
		"without configPath":                nil,
		"configPath in another directory":   {"configPath": "/etc/other/compose.yaml"},
		"configPath with another file name": {"configPath": "/srv/app/override.yaml"},
	}
	for name, extra := range cases {
		commands := save(t, extra)
		if !strings.Contains(commands, `hash_file '/srv/app'/compose.yaml`) || !strings.Contains(commands, `hash_file '/srv/app'/.env`) {
			t.Fatalf("%s: save should keep writing dir/fileName:\n%s", name, commands)
		}
		if strings.Contains(commands, "link/..") {
			t.Fatalf("%s: an unrelated configPath must not redirect the write", name)
		}
	}

	// dir 为空时回落到默认托管目录，configPath 不得把写入重定向到别的目录。
	commands = save(t, map[string]interface{}{"configPath": "/srv/app/compose.yaml", "dir": ""})
	if !strings.Contains(commands, `hash_file "$HOME/.lumeterm/docker/compose/ext"/compose.yaml`) || strings.Contains(commands, "/srv/app") {
		t.Fatalf("configPath must be ignored when dir is empty:\n%s", commands)
	}

	// .env 写入失败会触发回滚：还原文件也必须写回编辑器实际读取的那个文件与目录，
	// 否则 YAML 的新内容留在原处，回滚却写到词法清理后的另一个文件。
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case strings.Contains(command, "mktemp"):
			return scriptedSSHReply{stdout: "/opt/releases/.lumeterm.tmp.1"}
		case strings.Contains(command, "/.env'") && strings.Contains(command, "mv"):
			return scriptedSSHReply{stderr: "mv: cannot move: Permission denied\n", status: 1}
		default:
			return scriptedSSHReply{}
		}
	})
	result := manager.dockerComposeSave("session-prune", engine, map[string]interface{}{
		"name": "ext", "dir": "/srv/app", "fileName": "compose.yaml", "configPath": "/srv/app/link/../compose.yaml",
		"content": "services: {}\n  web:\n    image: nginx\n", "envContent": "A=1\n", "writeEnv": true, "keepExternal": true,
		"originalContent": "services: {}\n", "originalEnv": "A=1\n", "originalEnvExists": true,
	})
	if success, _ := result["success"].(bool); success || !strings.Contains(toDockerString(result["message"]), "已回滚 compose 文件") {
		t.Fatalf("a failed .env write must roll the compose file back: %#v", result)
	}
	commands = strings.Join(recorder.all(), "\n")
	if !strings.Contains(commands, `mktemp '/srv/app/link/..'/.lumeterm-compose-restore.XXXXXX`) {
		t.Fatalf("the restore file must be created next to the file the editor read:\n%s", commands)
	}
	// 写入前的版本校验与回滚前的版本校验各哈希一次目标文件。
	if got := strings.Count(commands, `hash_file '/srv/app/link/../compose.yaml'`); got != 2 {
		t.Fatalf("rollback must hash the editor's file, found %d hash_file calls:\n%s", got, commands)
	}
	for _, forbidden := range []string{`'/srv/app'/compose.yaml`, `'/srv/app'/.lumeterm-compose-restore`, `'/srv/app'/.env`} {
		if strings.Contains(commands, forbidden) {
			t.Fatalf("save and rollback must not touch the lexically cleaned directory, found %q:\n%s", forbidden, commands)
		}
	}
}

func TestReadDockerComposeReadsEnvFromSameRawDirectory(t *testing.T) {
	yamlPath := "/srv/app/link/../compose.yaml"
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case strings.Contains(command, "cat '/srv/app/link/../compose.yaml'"):
			return scriptedSSHReply{stdout: "services:\n  app:\n    image: nginx\n"}
		case strings.Contains(command, "if [ -f '/srv/app/link/../.env' ]"):
			return scriptedSSHReply{stdout: "EFOO=bar"}
		default:
			t.Errorf("unexpected command: %s", command)
			return scriptedSSHReply{status: 1}
		}
	})
	result, callErr := manager.ReadDockerCompose("session-prune", yamlPath)
	if callErr != nil {
		t.Fatal(callErr)
	}
	if success, _ := result["success"].(bool); !success {
		t.Fatalf("read should succeed: %#v", result)
	}
	if got := toDockerString(result["env"]); got != "FOO=bar" || result["envExists"] != true {
		t.Fatalf("adjacent .env not read from raw path: env=%q exists=%v", got, result["envExists"])
	}
	for _, command := range recorder.all() {
		if strings.Contains(command, "'/srv/app/.env'") {
			t.Fatalf("lexically cleaned .env path must not be used: %s", command)
		}
	}
}

func TestComposeFileFlags(t *testing.T) {
	flags, err := composeFileFlags(map[string]interface{}{"configFiles": "/srv/app/custom.yml, /srv/app/extra.yml"})
	if err != nil || flags != " -f '/srv/app/custom.yml' -f '/srv/app/extra.yml'" {
		t.Fatalf("composeFileFlags = %q, %v", flags, err)
	}
	if flags, err := composeFileFlags(nil); err != nil || flags != "" {
		t.Fatalf("composeFileFlags empty = %q, %v", flags, err)
	}
	if _, err := composeFileFlags(map[string]interface{}{"configFiles": "relative.yml"}); err == nil {
		t.Fatal("composeFileFlags expected error for relative path")
	}
	// 数组传输不做逗号拆分：单个路径本身含逗号时必须原样保留。
	flags, err = composeFileFlags(map[string]interface{}{"configFiles": []interface{}{"/srv/a,b/docker-compose.yml"}})
	if err != nil || flags != " -f '/srv/a,b/docker-compose.yml'" {
		t.Fatalf("composeFileFlags array = %q, %v", flags, err)
	}
	flags, err = composeFileFlags(map[string]interface{}{"configFiles": []interface{}{"/srv/app/custom.yml", " /srv/app/extra.yml "}})
	if err != nil || flags != " -f '/srv/app/custom.yml' -f '/srv/app/extra.yml'" {
		t.Fatalf("composeFileFlags array multi = %q, %v", flags, err)
	}
	flags, err = composeFileFlags(map[string]interface{}{"configFiles": []string{"/srv/a,b/docker-compose.yml"}})
	if err != nil || flags != " -f '/srv/a,b/docker-compose.yml'" {
		t.Fatalf("composeFileFlags string slice = %q, %v", flags, err)
	}
}

func TestLastDockerContainerID(t *testing.T) {
	id := "9f2c4d6e8a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d"
	if got := lastDockerContainerID("Unable to find image\n" + id + "\n"); got != id {
		t.Fatalf("lastDockerContainerID = %q, want %q", got, id)
	}
	if got := lastDockerContainerID(""); got != "" {
		t.Fatalf("lastDockerContainerID empty = %q", got)
	}
}

func TestComposeFileExistsProbe(t *testing.T) {
	probe := composeFileExistsProbe(`"$HOME/app"`)
	for _, name := range []string{
		"docker-compose.yml", "docker-compose.yaml", "docker-compose.override.yml", "docker-compose.override.yaml",
		"compose.yaml", "compose.yml", "compose.override.yaml", "compose.override.yml",
		"podman-compose.yaml", "podman-compose.yml", "podman-compose.override.yaml", "podman-compose.override.yml",
		"container-compose.yml", "container-compose.yaml", "container-compose.override.yml", "container-compose.override.yaml",
	} {
		if !strings.Contains(probe, `"$HOME/app"/`+name) {
			t.Fatalf("composeFileExistsProbe 缺少 %s: %s", name, probe)
		}
	}
}

func TestDockerComposeFilePattern(t *testing.T) {
	for _, name := range []string{"docker-compose.yml", "compose.yaml", "custom.yml", "a.b.yaml", "_compose.yml"} {
		if !dockerComposeFilePat.MatchString(name) {
			t.Fatalf("dockerComposeFilePat(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"", ".yml", "../x.yml", "a/b.yml", "x.txt", "x.yml.bak"} {
		if dockerComposeFilePat.MatchString(name) {
			t.Fatalf("dockerComposeFilePat(%q) = true, want false", name)
		}
	}
}

func TestDockerListArgs(t *testing.T) {
	cases := map[string][]string{
		"containers": {"ps", "-a", "--format", "{{json .}}"},
		"images":     {"image", "ls", "--format", "{{json .}}"},
		"networks":   {"network", "ls", "-q"},
		"volumes":    {"volume", "ls", "-q"},
	}
	for kind, want := range cases {
		if got := dockerListArgs(kind); !reflect.DeepEqual(got, want) {
			t.Fatalf("dockerListArgs(%q) = %#v, want %#v", kind, got, want)
		}
	}
}

func TestDockerErrorCode(t *testing.T) {
	cases := []struct {
		output string
		err    error
		want   string
	}{
		{"", errors.New("permission denied while trying to connect to the Docker daemon socket"), "DOCKER_PERMISSION_DENIED"},
		{"", errors.New(`Process exited with status 1: Error response from daemon: failed to resolve reference "docker.io/library/hello-world:latest": failed to authorize: failed to fetch anonymous token: Get "https://auth.docker.io/token?scope=repository%3Alibrary%2Fhello-world%3Apull&service=registry.docker.io": EOF`), "DOCKER_REGISTRY_AUTH_NETWORK"},
		{"", errors.New(`Error response from daemon: failed to authorize: failed to fetch oauth token: unexpected status from GET request to https://auth.docker.io/token?scope=repository%3Aprivate%2Frepo%3Apull: 401 Unauthorized`), ""},
		{"", errors.New(`Error response from daemon: failed to authorize: failed to fetch oauth token: unexpected status from GET request to https://auth.docker.io/token: 429 Too Many Requests`), ""},
		{"", errors.New(`Error response from daemon: Get "https://auth.docker.io/token": dial tcp: lookup auth.docker.io on 127.0.0.53:53: server misbehaving`), "DOCKER_REGISTRY_AUTH_NETWORK"},
		{"", errors.New("Cannot connect to the Docker daemon at unix:///var/run/docker.sock"), "DOCKER_DAEMON_UNAVAILABLE"},
		{"", errors.New("exec: \"docker\": executable file not found in $PATH"), ""},
		{"", errors.New("/bin/sh: docker: not found"), "DOCKER_UNAVAILABLE"},
		{"", errors.New("docker: 'compose' is not a docker command"), "DOCKER_COMPOSE_UNAVAILABLE"},
		{"", errors.New("Error response from daemon: error while removing network: network demo id 123 has active endpoints"), "DOCKER_NETWORK_IN_USE"},
		{"", errors.New("Error response from daemon: network demo is in use"), "DOCKER_NETWORK_IN_USE"},
		{"", errors.New("Process exited with status 1: Error response from daemon: conflict: unable to delete 1a2b3c4d5e6f (must be forced) - image is being used by stopped container 7617678b3f5c"), "DOCKER_IMAGE_IN_USE"},
		{"", errors.New(`Process exited with status 1: Error response from daemon: conflict: unable to delete nginx:latest (must be forced) - container 9a3e69a35c27 is using its referenced image de707b1306d4`), "DOCKER_IMAGE_IN_USE"},
		{"", errors.New("Error response from daemon: conflict: unable to delete 1a2b3c4d5e6f (cannot be forced) - image is being used by running container 7617678b3f5c"), "DOCKER_IMAGE_IN_USE"},
		{"", errors.New("Error response from daemon: conflict: unable to delete 1a2b3c4d5e6f (must be forced) - image is referenced in multiple repositories"), ""},
		{"unknown flag", nil, ""},
	}
	for _, tc := range cases {
		if got := dockerErrorCode(tc.output, tc.err); got != tc.want {
			t.Fatalf("dockerErrorCode(%q, %v) = %q, want %q", tc.output, tc.err, got, tc.want)
		}
	}
}

func TestDockerImagePruneArgs(t *testing.T) {
	if got := strings.Join(dockerImagePruneArgs(false), " "); got != "image prune -f" {
		t.Fatalf("default prune args = %q, want only dangling images", got)
	}
	if got := strings.Join(dockerImagePruneArgs(true), " "); got != "image prune -a -f" {
		t.Fatalf("all prune args = %q, want unused images included", got)
	}
}

func TestDockerImagePruneRemovedCount(t *testing.T) {
	ids := func(values ...string) map[string]struct{} {
		result := make(map[string]struct{}, len(values))
		for _, value := range values {
			result[normalizeDockerImageID(value)] = struct{}{}
		}
		return result
	}
	cases := []struct {
		name        string
		output      string
		existingIDs map[string]struct{}
		want        int
	}{
		{"empty output means nothing removed", "", ids(), 0},
		{
			"podman prints one image ID per removed image",
			"f3e20dc537fb04cb51672a5cb6fdf2292e61d411315549391a0d1f64e4e3097e\n324a7a3b2e0135f4226ffdd473e4099fd9e477a74230cdc35de69e84c0f9d907\n",
			ids("f3e20dc537fb04cb51672a5cb6fdf2292e61d411315549391a0d1f64e4e3097e", "324a7a3b2e0135f4226ffdd473e4099fd9e477a74230cdc35de69e84c0f9d907"),
			2,
		},
		{
			"docker counts deleted images without double counting untagged lines or layers",
			"Deleted Images:\nuntagged: demo:old\ndeleted: sha256:4f4fb700ef54461cfa0100000000000000000000000000000000000000000001\ndeleted: sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\nuntagged: demo:latest\ndeleted: sha256:4f4fb700ef54461cfa0100000000000000000000000000000000000000000002\ndeleted: sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\nuntagged: demo:new\ndeleted: sha256:4f4fb700ef54461cfa0100000000000000000000000000000000000000000003\n\nTotal reclaimed space: 12.5MB\n",
			ids(
				"4f4fb700ef54461cfa0100000000000000000000000000000000000000000001",
				"4f4fb700ef54461cfa0100000000000000000000000000000000000000000002",
				"4f4fb700ef54461cfa0100000000000000000000000000000000000000000003",
			),
			3,
		},
		{
			"docker counts one dangling image instead of its deleted layers",
			"Deleted Images:\ndeleted: sha256:4f4fb700ef54461cfa0100000000000000000000000000000000000000000001\ndeleted: sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\ndeleted: sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n\nTotal reclaimed space: 12.5MB\n",
			ids("4f4fb700ef54461cfa0100000000000000000000000000000000000000000001"),
			1,
		},
		{"docker output with no deletions", "Total reclaimed space: 0B\n", ids(), 0},
	}
	for _, tc := range cases {
		if got := dockerImagePruneRemovedCount(tc.output, tc.existingIDs); got != tc.want {
			t.Fatalf("%s: count = %d, want %d", tc.name, got, tc.want)
		}
	}
}
