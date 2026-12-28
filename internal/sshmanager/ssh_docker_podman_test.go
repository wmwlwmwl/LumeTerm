package sshmanager

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseContainerEngineProbeAndSelection(t *testing.T) {
	output := "docker_installed=1\ndocker_ready=0\ndocker_version=\ndocker_error=Cannot connect to the Docker daemon\n" +
		"docker_is_podman=0\npodman_installed=1\npodman_ready=1\npodman_version=4.9.3\npodman_error=\n"
	probe := parseContainerEngineProbe(output)
	if !probe.DockerInstalled || probe.DockerReady || !probe.PodmanReady || probe.PodmanVersion != "4.9.3" {
		t.Fatalf("unexpected probe: %#v", probe)
	}
	if !strings.Contains(probe.DockerError, "Cannot connect") {
		t.Fatalf("docker error lost: %q", probe.DockerError)
	}

	auto := selectContainerEngineFromProbe(probe, containerEngineAuto)
	if auto.Kind != containerEnginePodman || !auto.Ready || auto.Version != "4.9.3" {
		t.Fatalf("auto should fall back to podman: %#v", auto)
	}
	explicitDocker := selectContainerEngineFromProbe(probe, containerEngineDocker)
	if explicitDocker.Kind != containerEngineDocker || explicitDocker.Ready || explicitDocker.Error == "" {
		t.Fatalf("explicit docker must not silently switch to podman: %#v", explicitDocker)
	}

	both := containerEngineProbe{DockerInstalled: true, DockerReady: true, DockerVersion: "27.1.1", PodmanInstalled: true, PodmanReady: true, PodmanVersion: "4.9.3"}
	if got := selectContainerEngineFromProbe(both, containerEngineAuto); got.Kind != containerEngineDocker || got.Version != "27.1.1" {
		t.Fatalf("auto should prefer ready docker when both work: %#v", got)
	}
	if got := selectContainerEngineFromProbe(both, containerEnginePodman); got.Kind != containerEnginePodman || !got.Ready {
		t.Fatalf("explicit podman selection failed: %#v", got)
	}

	shim := containerEngineProbe{DockerInstalled: true, DockerReady: true, DockerVersion: "5.0.0", DockerIsPodman: true, PodmanInstalled: true, PodmanReady: true, PodmanVersion: "5.0.0"}
	for _, preference := range []string{containerEngineAuto, containerEngineDocker} {
		got := selectContainerEngineFromProbe(shim, preference)
		if got.Kind != containerEnginePodman || got.Binary != "podman" || !got.Ready {
			t.Fatalf("podman-docker shim (%s) should use native podman semantics: %#v", preference, got)
		}
	}

	none := selectContainerEngineFromProbe(containerEngineProbe{}, containerEngineAuto)
	if none.Ready || none.Error == "" || none.Kind != containerEngineDocker {
		t.Fatalf("empty probe should report a useful error: %#v", none)
	}
}

func TestContainerEngineComposeProbeParsing(t *testing.T) {
	provider, list := parseContainerEngineComposeProbe("WARNING: using provider\nprovider=podman-compose-wrapper\nlist_supported=0\n")
	if provider != containerComposePodmanWrapper || list {
		t.Fatalf("unexpected compose probe: %q %v", provider, list)
	}
	provider, list = parseContainerEngineComposeProbe("provider=podman-compose\nlist_supported=1\n")
	if provider != containerComposePodmanStandalone || !list {
		t.Fatalf("unexpected standalone compose probe: %q %v", provider, list)
	}
	if _, _, uncertain := parseContainerEngineComposeProbeState("provider=podman-compose\nlist_supported=1\nprobe_uncertain=1\n"); !uncertain {
		t.Fatal("timeout-marked compose probe must be treated as uncertain")
	}
	provider, _ = parseContainerEngineComposeProbe("provider=podman-compose-wrapper-podman\nlist_supported=0\n")
	podmanComposeWrapper := containerEngine{Kind: containerEnginePodman, ComposeKind: provider}
	if podmanComposeWrapper.composePrefix() != "podman compose" || !podmanComposeWrapper.composeUsesPodmanCompose() {
		t.Fatalf("wrapper running podman-compose must use pull --force-local path: %#v", podmanComposeWrapper)
	}
	dockerComposeProvider := containerEngine{Kind: containerEnginePodman, ComposeKind: containerComposePodmanWrapper}
	if dockerComposeProvider.composeUsesPodmanCompose() || dockerComposeProvider.composePrefix() != "podman compose" {
		t.Fatalf("docker compose provider should keep --pull always path: %#v", dockerComposeProvider)
	}
	if needed, up := composeForcePullPlan(podmanComposeWrapper, true); !needed || up != "" {
		t.Fatalf("podman-compose force pull plan = %v %q", needed, up)
	}
	if needed, up := composeForcePullPlan(containerEngine{Kind: containerEnginePodman, ComposeKind: containerComposePodmanStandalone}, true); !needed || up != "" {
		t.Fatalf("standalone podman-compose force pull plan = %v %q", needed, up)
	}
	if needed, up := composeForcePullPlan(dockerComposeProvider, true); needed || up != " --pull always" {
		t.Fatalf("docker-compose v2 provider force pull plan = %v %q", needed, up)
	}
	if needed, up := composeForcePullPlan(containerEngine{Kind: containerEnginePodman, ComposeKind: containerComposePodmanWrapperLegacy}, true); !needed || up != "" {
		t.Fatalf("legacy docker-compose provider force pull plan = %v %q", needed, up)
	}
	if needed, up := composeForcePullPlan(containerEngine{Kind: containerEngineDocker, ComposeKind: containerComposeDocker}, true); needed || up != " --pull always" {
		t.Fatalf("docker force pull plan changed = %v %q", needed, up)
	}
	if needed, up := composeForcePullPlan(podmanComposeWrapper, false); needed || up != "" {
		t.Fatalf("non-force pull plan should be empty = %v %q", needed, up)
	}
}

func TestPodmanComposeImagesFromConfig(t *testing.T) {
	config := `name: blog
services:
  web:
    image: docker.io/library/nginx:1.25
    ports:
      - "8080:80"
  worker:
    image: docker.io/library/nginx:1.25
  builder:
    build: .
  api:
    image: registry.example.com/team/api:1.2
  localapp:
    build: .
    image: myapp:local
  localreuse:
    image: myapp:local
  localreg:
    image: localhost/team/app:1
  localqualified:
    build: .
    image: localhost/team/app:dev
  qualifiedbuild:
    build: .
    image: registry.example.com/team/web:dev
  sharedbuild:
    build: .
    image: registry.example.com/team/shared:dev
  sharedrun:
    image: registry.example.com/team/shared:dev
  nullbuild:
    build: null
    image: nullbuild:local
  inherited:
    extends:
      service: web
`
	images, err := podmanComposeImagesFromConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	want := []podmanComposeImagePull{
		{Image: "docker.io/library/nginx:1.25"},
		{Image: "registry.example.com/team/api:1.2"},
		// 同一限定镜像只要还有一个无 build 的消费者，仍需要拉取。
		{Image: "registry.example.com/team/shared:dev"},
		// 同时配置 build 的远程镜像在强制拉取中同样必须拉取成功，不再回退本地构建。
		{Image: "registry.example.com/team/web:dev"},
	}
	if !reflect.DeepEqual(images, want) {
		t.Fatalf("compose images = %#v, want %#v", images, want)
	}
	if _, err := podmanComposeImagesFromConfig("not: [valid"); err == nil {
		t.Fatal("invalid YAML should fail")
	}
	if _, err := podmanComposeImagesFromConfig("services: {}\n"); err == nil {
		t.Fatal("empty services should fail")
	}
	if _, err := podmanComposeImagesFromConfig("services:\n  app:\n    image: redis:${TAG}\n"); err == nil {
		t.Fatal("unresolved image variable should fail explicitly")
	}

	external := `services:
  app:
    extends:
      file: base.yaml
      service: base
`
	if _, err := podmanComposeImagesFromConfig(external); err == nil {
		t.Fatal("external extends without file loader should fail explicitly")
	}
	images, err = podmanComposeImagesFromConfigWithLoader(external, func(file string) (string, error) {
		if file != "base.yaml" {
			return "", fmt.Errorf("unexpected file %s", file)
		}
		return "services:\n  base:\n    image: docker.io/library/redis:7\n", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(images, []podmanComposeImagePull{{Image: "docker.io/library/redis:7"}}) {
		t.Fatalf("external extends images = %#v", images)
	}
	images, err = podmanComposeImagesFromConfigWithLoader(external, func(string) (string, error) {
		return "base:\n  image: docker.io/library/redis:7\n", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(images, []podmanComposeImagePull{{Image: "docker.io/library/redis:7"}}) {
		t.Fatalf("legacy external extends images = %#v", images)
	}
}

func TestPodmanComposeConfigFilesResolveInvocationDir(t *testing.T) {
	cases := []struct {
		workingDir string
		rawFiles   string
		want       string
	}{
		{"/srv/app/web", "./web/compose.yaml", "/srv/app/web/compose.yaml"},
		{"/srv/apps/web", "apps/web/compose.yaml", "/srv/apps/web/compose.yaml"},
		{"/srv/parent/sub", "sub/compose.yaml", "/srv/parent/sub/compose.yaml"},
		{"/srv/app", "../compose.yaml", "/srv/app/compose.yaml"},
		{"/data/releases/123", "current/compose.yaml", "/data/releases/123/compose.yaml"},
		{"/srv/app/web", "compose.yaml,extra.yml", "/srv/app/web/compose.yaml,/srv/app/web/extra.yml"},
		{"/srv/apps/web", "apps/web/compose.yaml,apps/web/extra.yml", "/srv/apps/web/compose.yaml,/srv/apps/web/extra.yml"},
		// 后续相对文件带 .. 且该段可能是符号链接：保留原始语义，不提前折叠。
		// 折叠成 /srv/app/override.yml 会指向另一个恰好同名的文件。
		{"/srv/app", "compose.yaml,link/../override.yml", "/srv/app/compose.yaml,/srv/app/link/../override.yml"},
		{"/srv/app", "compose.yaml,./extra.yml,/srv/abs.yml", "/srv/app/compose.yaml,/srv/app/extra.yml,/srv/abs.yml"},
		// 首文件是绝对路径时，标签无法反推后续相对文件使用的 cwd；不能猜 /srv/config/override.yaml。
		{"/srv/config", "/srv/config/base.yaml,override.yaml", ""},
		// 首文件带 .. 时无法从 working_dir 反推 cwd，后续相对文件同样不能猜。
		{"/srv/app", "../compose.yaml,override.yaml", ""},
		// 所有后续文件都是绝对路径时无需知道 cwd，可以完整保留。
		{"/srv/config", "/srv/config/base.yaml,/srv/override.yaml", "/srv/config/base.yaml,/srv/override.yaml"},
		{"/srv/app", "/srv/config/base.yaml,/srv/deploy/override.yaml", "/srv/config/base.yaml,/srv/deploy/override.yaml"},
		{"/srv/app", "", ""},
	}
	for _, tc := range cases {
		if got := podmanComposeConfigFiles(tc.workingDir, tc.rawFiles); got != tc.want {
			t.Fatalf("podmanComposeConfigFiles(%q, %q) = %q, want %q", tc.workingDir, tc.rawFiles, got, tc.want)
		}
	}
}

func TestManagedComposeRecordFillsExplicitConfigButExternalRecordDoesNot(t *testing.T) {
	items := []map[string]interface{}{{
		"Name": "demo", "Path": "$HOME/.lumeterm/docker/compose/demo", "Status": "unknown",
		"ConfigFiles": "", "Managed": true,
	}}
	managedRoot := "/home/alice/.lumeterm/docker/compose"
	managed := dockerComposeProjectRecord{
		Name: "demo", Dir: "/home/alice/.lumeterm/docker/compose/demo", FileName: "docker-compose.yml",
	}
	merged := applyDockerComposeProjectRecords(items, []dockerComposeProjectRecord{managed}, map[string]map[string]interface{}{}, managedRoot)
	if len(merged) != 1 || merged[0]["ConfigFiles"] != "/home/alice/.lumeterm/docker/compose/demo/docker-compose.yml" {
		t.Fatalf("managed record should pin the created compose file before first start: %#v", merged)
	}
	if !dockerComposeRecordIsManagedDir(managed, managedRoot) {
		t.Fatal("record under default managed root should be recognized as managed")
	}
	external := dockerComposeProjectRecord{Name: "demo", Dir: "/srv/demo", FileName: "custom.yaml"}
	items[0]["ConfigFiles"] = ""
	merged = applyDockerComposeProjectRecords(items, []dockerComposeProjectRecord{external}, map[string]map[string]interface{}{}, managedRoot)
	if merged[0]["ConfigFiles"] != "" {
		t.Fatalf("external record with the same name must not inject its path into a managed project: %#v", merged)
	}
}

func TestDockerComposeRecordIsManagedDirRequiresSameManagedRoot(t *testing.T) {
	record := dockerComposeProjectRecord{
		Name: "demo", Dir: "/srv/archive/.lumeterm/docker/compose/demo", FileName: "docker-compose.yml",
	}
	// 路径后缀与托管目录同名，但不在当前会话的托管根下：不能按托管语义整目录回收。
	if dockerComposeRecordIsManagedDir(record, "/home/alice/.lumeterm/docker/compose") {
		t.Fatal("custom directory with the same suffix must not be treated as managed")
	}
	if dockerComposeRecordIsManagedDir(record, "") {
		t.Fatal("unresolvable managed root must never mark records as managed")
	}
	if !dockerComposeRecordIsManagedDir(record, "/srv/archive/.lumeterm/docker/compose") {
		t.Fatal("record matching the resolved managed root is managed")
	}
}

func TestContainerEngineCommandAndCapabilities(t *testing.T) {
	if got := buildDockerCommand([]string{"ps", "a b"}); got != "LC_ALL=C docker 'ps' 'a b'" {
		t.Fatalf("docker command changed: %q", got)
	}
	podman := containerEngine{Kind: containerEnginePodman, Ready: true, ComposeKind: containerComposePodmanWrapper, ComposeListSupported: true}
	if got := podman.command([]string{"ps", "-a"}); got != "LC_ALL=C podman 'ps' '-a'" {
		t.Fatalf("podman command = %q", got)
	}
	if got := composeShellCommandForEngine(podman, `"$HOME/app"`, "blog", "up", " -d", " -f '/srv/app/compose.yaml'"); got != "cd \"$HOME/app\" && LC_ALL=C podman compose -p 'blog' -f '/srv/app/compose.yaml' up -d" {
		t.Fatalf("podman compose command = %q", got)
	}
	standalone := containerEngine{Kind: containerEnginePodman, ComposeKind: containerComposePodmanStandalone}
	if got := composeShellCommandForEngine(standalone, `"/srv/app"`, "blog", "down", "", ""); got != "cd \"/srv/app\" && LC_ALL=C podman-compose -p 'blog' down" {
		t.Fatalf("standalone compose command = %q", got)
	}

	payload := containerEngineInfoPayload(containerEnginePodman, podman)
	if payload["available"] != true || payload["preference"] != containerEnginePodman || payload["engine"] != containerEnginePodman {
		t.Fatalf("unexpected engine payload: %#v", payload)
	}
	if payload["supportsRegistrySettings"] != false || payload["supportsContainerUpdate"] != false {
		t.Fatalf("docker-only capabilities must stay disabled for podman: %#v", payload)
	}
	dockerPayload := containerEngineInfoPayload(containerEngineDocker, containerEngine{Kind: containerEngineDocker, Ready: true})
	if dockerPayload["supportsRegistrySettings"] != true || dockerPayload["supportsContainerUpdate"] != true {
		t.Fatalf("docker capabilities changed: %#v", dockerPayload)
	}
}

func TestContainerEngineRegistryPreferenceAndCache(t *testing.T) {
	var registry containerEngineRegistry
	preference, _, ok := registry.state("s1")
	if ok || preference != containerEngineAuto {
		t.Fatalf("zero-value registry should default to auto: %q %v", preference, ok)
	}
	first := containerEngine{Kind: containerEngineDocker, Ready: true}
	if !registry.cacheIfUnchanged("s1", containerEngineAuto, first) {
		t.Fatal("expected cache write")
	}
	if _, cached, ok := registry.state("s1"); !ok || cached.Kind != containerEngineDocker {
		t.Fatalf("cache not readable: %#v", cached)
	}
	registry.setPreference("s1", containerEnginePodman)
	if preference, _, ok := registry.state("s1"); ok || preference != containerEnginePodman {
		t.Fatalf("selection should invalidate cache and persist preference: %q %v", preference, ok)
	}
	if registry.cacheIfUnchanged("s1", containerEngineAuto, first) {
		t.Fatal("stale probe must not overwrite a newer preference")
	}
	podman := containerEngine{Kind: containerEnginePodman, Ready: true}
	if !registry.cacheIfUnchanged("s1", containerEnginePodman, podman) {
		t.Fatal("expected podman cache write")
	}
	registry.forgetProbe("s1")
	if preference, _, ok := registry.state("s1"); ok || preference != containerEnginePodman {
		t.Fatalf("disconnect should clear probe cache but preserve explicit preference: %q %v", preference, ok)
	}
	registry.forget("s1")
	if preference, _, ok := registry.state("s1"); ok || preference != containerEngineAuto {
		t.Fatalf("forget should clear state: %q %v", preference, ok)
	}
}

func TestContainerEngineRegistryRejectsStaleProbeAfterDisconnect(t *testing.T) {
	var registry containerEngineRegistry
	_, _, _, epoch := registry.stateWithEpoch("s1")
	oldEngine := containerEngine{Kind: containerEngineDocker, Ready: true}
	if !registry.cacheIfUnchanged("s1", containerEngineAuto, oldEngine, epoch) {
		t.Fatal("current epoch probe should cache")
	}
	// 模拟旧连接在断开前已拿到 epoch，探测在锁外挂起；断开清缓存并删除世代条目，
	// 之后读取会得到全新的令牌，旧令牌再也匹配不上。
	registry.forgetProbe("s1")
	if registry.cacheIfUnchanged("s1", containerEngineAuto, oldEngine, epoch) {
		t.Fatal("in-flight probe from the old connection must not repopulate cache")
	}
	if registry.commitSelection("s1", containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true}, epoch) {
		t.Fatal("stale engine selection must not overwrite state after disconnect")
	}
	preference, _, cached, newEpoch := registry.stateWithEpoch("s1")
	if cached || preference != containerEngineAuto || newEpoch == epoch {
		t.Fatalf("disconnect should clear cache and retire the old epoch: pref=%q cached=%v old=%d new=%d", preference, cached, epoch, newEpoch)
	}
	newEngine := containerEngine{Kind: containerEnginePodman, Ready: true}
	if !registry.commitSelection("s1", containerEnginePodman, newEngine, newEpoch) {
		t.Fatal("current epoch selection should commit")
	}
	if got, cachedEngine, ok := registry.state("s1"); !ok || got != containerEnginePodman || cachedEngine.Kind != containerEnginePodman {
		t.Fatalf("committed selection missing: pref=%q engine=%#v ok=%v", got, cachedEngine, ok)
	}
}

func TestComposeProbeRetryPersistsAttemptTimeEvenWhenInconclusive(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply scriptedSSHReply
	}{
		{name: "provider probe timed out", reply: scriptedSSHReply{stdout: "provider=\nlist_supported=0\nprobe_uncertain=1\n"}},
		{name: "transport failure", reply: scriptedSSHReply{stderr: "Error: dial tcp: i/o timeout\n", status: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
				if strings.Contains(command, "podman compose version") {
					return tc.reply
				}
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			})
			stale := time.Now().Add(-2 * composeProbeRetryInterval)
			manager.containerEngines.setPreference("session-prune", containerEnginePodman)
			if !manager.containerEngines.cacheIfUnchanged("session-prune", containerEnginePodman, containerEngine{
				Kind: containerEnginePodman, Ready: true, Version: "5.3.0", ComposeProbed: false,
				DetectedAt: stale,
			}) {
				t.Fatal("failed to seed engine cache")
			}

			for i := 0; i < 2; i++ {
				engine, err := manager.resolveContainerEngine("session-prune", false)
				if err != nil {
					t.Fatalf("resolve %d: unexpected error: %v", i, err)
				}
				if engine.Kind != containerEnginePodman || !engine.Ready {
					t.Fatalf("resolve %d changed engine snapshot: %#v", i, engine)
				}
			}
			probes := 0
			for _, command := range recorder.all() {
				if strings.Contains(command, "podman compose version") {
					probes++
				}
			}
			if probes != 1 {
				t.Fatalf("inconclusive compose probe must be throttled for the retry interval, got %d probes in two resolves", probes)
			}
			_, cached, ok := manager.containerEngines.state("session-prune")
			if !ok || !cached.DetectedAt.After(stale) || cached.Kind != containerEnginePodman {
				t.Fatalf("attempt time was not persisted while keeping selected engine: cached=%#v ok=%v", cached, ok)
			}
			if cached.ComposeProbed {
				t.Fatalf("inconclusive probe must not be cached as a definitive compose result: %#v", cached)
			}
		})
	}
}

func TestContainerEngineExpectedGuardAndPruneVersion(t *testing.T) {
	podman := containerEngine{Kind: containerEnginePodman, Ready: true, Version: "5.3.0"}
	if err := validateExpectedContainerEngine(podman, nil); err != nil {
		t.Fatalf("legacy call without expectedEngine should be allowed: %v", err)
	}
	if err := validateExpectedContainerEngine(podman, map[string]interface{}{"expectedEngine": "podman"}); err != nil {
		t.Fatalf("matching engine should pass: %v", err)
	}
	err := validateExpectedContainerEngine(podman, map[string]interface{}{"expectedEngine": "docker"})
	if err == nil || !strings.Contains(err.Error(), "已取消执行") {
		t.Fatalf("mismatched engine must be rejected, got %v", err)
	}
	if err := validateExpectedContainerEngine(podman, map[string]interface{}{"expectedEngine": "auto"}); err == nil {
		t.Fatal("auto must not be accepted as an expected concrete engine")
	}
	for _, action := range []string{"container.start", "image.prune", "compose.up", "registry.save"} {
		if !dockerOperationMutates(action) {
			t.Fatalf("%s should require an engine snapshot", action)
		}
	}
	for _, action := range []string{"container.logs", "container.stats", "image.updates", "compose.browse", "engine.info"} {
		if dockerOperationMutates(action) {
			t.Fatalf("%s should remain read-only", action)
		}
	}

	manager := NewSSHManager()
	manager.containerEngines.setPreference("s1", containerEnginePodman)
	if !manager.containerEngines.cacheIfUnchanged("s1", containerEnginePodman, containerEngine{
		Kind: containerEnginePodman, Ready: true, Version: "5.3.0", ComposeProbed: true,
	}) {
		t.Fatal("failed to seed engine cache")
	}
	result, callErr := manager.DockerOperation("s1", "image.pull", map[string]interface{}{
		"ref": "docker.io/library/alpine:latest", "expectedEngine": "docker",
	})
	if callErr != nil {
		t.Fatal(callErr)
	}
	if success, _ := result["success"].(bool); success {
		t.Fatalf("cross-engine mutation must be rejected before running a command: %#v", result)
	}
	if message := toDockerString(result["message"]); !strings.Contains(message, "容器引擎已切换") {
		t.Fatalf("unexpected mismatch message: %q", message)
	}

	manager.containerEngines.cacheIfUnchanged("s1", containerEnginePodman, containerEngine{
		Kind: containerEnginePodman, Ready: true, Version: "4.2.0", ComposeProbed: true,
	})
	result, callErr = manager.DockerOperation("s1", "image.prune", map[string]interface{}{
		"all": true, "expectedEngine": "podman",
	})
	if callErr != nil {
		t.Fatal(callErr)
	}
	if success, _ := result["success"].(bool); success || !strings.Contains(toDockerString(result["message"]), "Podman 4.3") {
		t.Fatalf("old Podman prune-all should fail clearly before touching remote images: %#v", result)
	}
}

func TestPodmanListParsingNormalizesContainerRows(t *testing.T) {
	podman := containerEngine{Kind: containerEnginePodman}
	if got := dockerListArgsForEngine(podman, "containers"); !reflect.DeepEqual(got, []string{"ps", "-a", "--format", "json"}) {
		t.Fatalf("podman container list args: %#v", got)
	}
	if got := dockerListArgsForEngine(podman, "images"); !reflect.DeepEqual(got, []string{"image", "ls", "--format", "json"}) {
		t.Fatalf("podman image list args: %#v", got)
	}
	if got := dockerListArgsForEngine(containerEngine{Kind: containerEngineDocker}, "containers"); !reflect.DeepEqual(got, []string{"ps", "-a", "--format", "{{json .}}"}) {
		t.Fatalf("docker args changed: %#v", got)
	}

	raw := `[
	  {"Id":"0123456789abcdef0123456789abcdef","Names":["web","alias"],"Image":"nginx:latest","State":"running","Status":"Up 1 minute",
	   "Ports":[{"host_ip":"127.0.0.1","host_port":8080,"container_port":80,"protocol":"tcp","range":1},{"host_ip":"","host_port":0,"container_port":53,"protocol":"udp"}],
	   "Labels":{"role":"web","com.docker.compose.project":"blog"}},
	  {"Id":"fedcba9876543210fedcba9876543210","Names":["job"],"Image":"alpine:latest","State":"stopped","Status":"Exited (0) 2 minutes ago","Labels":{},"Ports":[]}
	]`
	items, err := parseDockerJSONArray(raw)
	if err != nil {
		t.Fatal(err)
	}
	rows := normalizePodmanContainerRows(items)
	if len(rows) != 2 {
		t.Fatalf("rows = %#v", rows)
	}
	first := rows[0]
	if first["ID"] != "0123456789abcdef0123456789abcdef" || first["Names"] != "web,alias" {
		t.Fatalf("identity not normalized: %#v", first)
	}
	if first["Labels"] != "com.docker.compose.project=blog,role=web" {
		t.Fatalf("labels not normalized for compose association: %#v", first["Labels"])
	}
	if first["Ports"] != "127.0.0.1:8080->80/tcp, 53/udp" {
		t.Fatalf("ports not normalized: %#v", first["Ports"])
	}
	if rows[1]["State"] != "exited" {
		t.Fatalf("podman stopped state should map to exited: %#v", rows[1]["State"])
	}
}

func TestPodmanListParsingNormalizesImageRows(t *testing.T) {
	raw := `[
	  {"Id":"sha256:abc123","RepoTags":["docker.io/library/nginx:latest","nginx:stable"],"Created":1700000000,"CreatedAt":"2024-01-02T03:04:05Z","Size":142000000},
	  {"Id":"sha256:def456","RepoTags":[],"Created":1700000100,"CreatedAt":"2024-01-02T03:05:00Z","Size":1500}
	]`
	items, err := parseDockerJSONArray(raw)
	if err != nil {
		t.Fatal(err)
	}
	rows := normalizePodmanImageRows(items)
	if len(rows) != 3 {
		t.Fatalf("tagged image should expand to one row per tag: %#v", rows)
	}
	if rows[0]["Repository"] != "docker.io/library/nginx" || rows[0]["Tag"] != "latest" || rows[0]["Size"] != "142MB" {
		t.Fatalf("first image row: %#v", rows[0])
	}
	if rows[1]["Repository"] != "nginx" || rows[1]["Tag"] != "stable" {
		t.Fatalf("second tag row: %#v", rows[1])
	}
	if rows[2]["Repository"] != "<none>" || rows[2]["Tag"] != "<none>" || rows[2]["Size"] != "1.5kB" {
		t.Fatalf("dangling image row: %#v", rows[2])
	}
	if rows[0]["ID"] != "sha256:abc123" || rows[0]["CreatedAt"] != "2024-01-02T03:04:05Z" {
		t.Fatalf("identity/time missing: %#v", rows[0])
	}
}

func TestPodmanDigestOnlyNamesDoNotBecomeFakeTags(t *testing.T) {
	raw := `[
	  {"Id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","RepoTags":null,"Names":["docker.io/library/alpine@sha256:c64c687cbea9300178b30c95835354e34c4e4febc4badfe27102879de0483b5e"],"Size":1000},
	  {"Id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","RepoTags":null,"Names":["docker.io/library/nginx:latest","docker.io/library/nginx@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"],"Size":2000}
	]`
	items, err := parseDockerJSONArray(raw)
	if err != nil {
		t.Fatal(err)
	}
	rows := normalizePodmanImageRows(items)
	if len(rows) != 2 {
		t.Fatalf("digest-only image must expand to one dangling row and tagged image to one real tag row: %#v", rows)
	}
	if rows[0]["Repository"] != "docker.io/library/alpine" || rows[0]["Tag"] != "<none>" {
		t.Fatalf("digest-only reference became a fake tag: %#v", rows[0])
	}
	if rows[1]["Repository"] != "docker.io/library/nginx" || rows[1]["Tag"] != "latest" {
		t.Fatalf("real tag should be kept and digest name ignored: %#v", rows[1])
	}
}

func TestPodmanImageRowsDeduplicateRealListJSON(t *testing.T) {
	// Podman 4.9/5.8 的 image ls --format json 先按标签展开成 N 个元素，
	// 每个元素的 Names 都是完整标签列表，RepoTags 为 null。
	raw := `[
	  {"Id":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	   "RepoTags":null,"Names":["docker.io/library/nginx:latest","nginx:dev"],"Size":142000000,"Containers":0},
	  {"Id":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	   "RepoTags":null,"Names":["docker.io/library/nginx:latest","nginx:dev"],"Size":142000000,"Containers":0}
	]`
	items, err := parseDockerJSONArray(raw)
	if err != nil {
		t.Fatal(err)
	}
	rows := normalizePodmanImageRows(items)
	if len(rows) != 2 {
		t.Fatalf("multi-tag image should produce 2 rows, got %d: %#v", len(rows), rows)
	}
	refs := []string{
		rows[0]["Repository"].(string) + ":" + rows[0]["Tag"].(string),
		rows[1]["Repository"].(string) + ":" + rows[1]["Tag"].(string),
	}
	if refs[0] != "docker.io/library/nginx:latest" || refs[1] != "nginx:dev" {
		t.Fatalf("unexpected refs: %#v", refs)
	}
}

func TestPodmanUnusedImageRemovals(t *testing.T) {
	raw := `[
	  {"Id":"img-multi","Names":["nginx:latest","nginx:dev"],"Containers":0},
	  {"Id":"img-multi","Names":["nginx:latest","nginx:dev"],"Containers":0},
	  {"Id":"img-used","Names":["db:1"],"Containers":1},
	  {"Id":"img-ro","Names":["ro:1"],"Containers":0,"ReadOnly":true},
	  {"Id":"img-dangling","Names":[],"Containers":0}
	]`
	removals, err := podmanUnusedImageRemovals(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(removals) != 2 {
		t.Fatalf("removals = %#v", removals)
	}
	if removals[0].ID != "img-multi" || !reflect.DeepEqual(removals[0].Refs, []string{"nginx:dev", "nginx:latest"}) {
		t.Fatalf("multi-tag removal = %#v", removals[0])
	}
	if removals[1].ID != "img-dangling" || !reflect.DeepEqual(removals[1].Refs, []string{"img-dangling"}) {
		t.Fatalf("dangling removal = %#v", removals[1])
	}
	refs := []string{"nginx:latest", "nginx:dev", "nginx@sha256:abc123"}
	untagArgs := podmanUntagArgs("img-multi", refs)
	wantUntag := []string{"untag", "img-multi", "nginx:latest", "nginx:dev"}
	if !reflect.DeepEqual(untagArgs, wantUntag) {
		t.Fatalf("untag args = %#v, want %#v", untagArgs, wantUntag)
	}
	args := podmanUnusedImageRemoveArgs("img-multi")
	wantArgs := []string{"image", "rm", "--ignore", "--no-prune", "img-multi"}
	if !reflect.DeepEqual(args, wantArgs) {
		t.Fatalf("remove args = %#v, want %#v", args, wantArgs)
	}
	if got := podmanUnusedImageRemoveArgs(""); got != nil {
		t.Fatalf("empty image ID should not build a remove command: %#v", got)
	}
	if !podmanImageDeleted("Untagged: nginx:latest\nDeleted: img-multi\n", "img-multi") {
		t.Fatal("Deleted record should count as removed")
	}
	if podmanImageDeleted("Untagged: nginx:latest\n", "img-multi") {
		t.Fatal("only untagged parent image must not count as deleted")
	}
	if !podmanImageConcurrentChange("", errors.New("Error: localhost/other:1: tag not known")) {
		t.Fatal("retargeted or missing tag should be recognized as concurrent drift")
	}
	if !podmanImageConcurrentChange("", errors.New("Error: unable to delete image by ID with more than one tag: please force removal")) {
		t.Fatal("new tag added to image should be recognized as concurrent drift")
	}
	if podmanImageConcurrentChange("", errors.New("Error: storage I/O error")) {
		t.Fatal("unrelated removal failure must stay a hard failure")
	}
}

func TestPodmanStatsParsing(t *testing.T) {
	engine := containerEngine{Kind: containerEnginePodman}
	if got := dockerStatsArgsForEngine(engine); !reflect.DeepEqual(got, []string{"stats", "--no-stream", "--format", "json"}) {
		t.Fatalf("podman stats args: %#v", got)
	}
	raw := `[{"id":"abc123","name":"web","cpu_percent":"1.5%","mem_usage":"1MB / 2MB","mem_percent":"50%","netio":"1B / 2B","blocki":"3B / 4B","pids":"3"}]`
	rows, err := parseDockerStatsOutput(engine, raw)
	if err != nil || len(rows) != 1 {
		t.Fatalf("parse stats = %#v, %v", rows, err)
	}
	row := rows[0]
	if row["ID"] != "abc123" || row["Name"] != "web" || row["CPUPerc"] != "1.5%" || row["MemUsage"] != "1MB / 2MB" || row["NetIO"] != "1B / 2B" || row["PIDs"] != "3" {
		t.Fatalf("stats fields not normalized: %#v", row)
	}
}

func TestPodmanNetworkNormalizationAndUsage(t *testing.T) {
	raw := `[{"name":"appnet","id":"net-id-1","driver":"bridge","created":"2024-01-02T03:04:05Z","internal":false,
	  "ipv6_enabled":false,"subnets":[{"subnet":"10.89.0.0/24","gateway":"10.89.0.1"}],"labels":{"env":"prod"},"options":{}}]`
	items, err := parseDockerJSONArray(raw)
	if err != nil {
		t.Fatal(err)
	}
	rows := normalizePodmanNetworkRows(items)
	if rows[0]["Name"] != "appnet" || rows[0]["Id"] != "net-id-1" || rows[0]["Driver"] != "bridge" || rows[0]["Scope"] != "local" {
		t.Fatalf("network identity: %#v", rows[0])
	}
	ipam, _ := rows[0]["IPAM"].(map[string]interface{})
	if ipam == nil {
		t.Fatalf("IPAM missing: %#v", rows[0])
	}
	configs, _ := ipam["Config"].([]interface{})
	if len(configs) != 1 || configs[0].(map[string]interface{})["Subnet"] != "10.89.0.0/24" || configs[0].(map[string]interface{})["Gateway"] != "10.89.0.1" {
		t.Fatalf("IPAM config: %#v", ipam)
	}

	usage := podmanNetworkContainers(`[{"Id":"c1","Names":["web"],"Networks":["appnet"]},{"Id":"c2","Names":["db"],"Networks":["appnet","other"]}]`)
	attachPodmanNetworkContainers(rows, usage)
	containers := rows[0]["Containers"].(map[string]interface{})
	if len(containers) != 2 || containers["c1"].(map[string]interface{})["Name"] != "web" {
		t.Fatalf("network containers not attached: %#v", containers)
	}
}

func TestPodman5NetworkContainersNormalizeAndMerge(t *testing.T) {
	raw := `[{"name":"podman","id":"net-5","driver":"bridge","containers":{
	  "c1":{"name":"web","interfaces":{"eth0":{}}}
	}}]`
	items, err := parseDockerJSONArray(raw)
	if err != nil {
		t.Fatal(err)
	}
	rows := normalizePodmanNetworkRows(items)
	native := rows[0]["Containers"].(map[string]interface{})
	if native["c1"].(map[string]interface{})["Name"] != "web" {
		t.Fatalf("Podman 5 lowercase name not normalized: %#v", native)
	}
	usage := podmanNetworkContainers(`[
	  {"Id":"c1","Names":["web"],"Networks":["podman"]},
	  {"Id":"c2","Names":["stopped-db"],"Networks":["podman"]}
	]`)
	attachPodmanNetworkContainers(rows, usage)
	if len(native) != 2 || native["c2"].(map[string]interface{})["Name"] != "stopped-db" {
		t.Fatalf("stopped container not merged into Podman 5 network: %#v", native)
	}
}

func TestPodmanComposeStatusFromContainers(t *testing.T) {
	raw := `[
	  {"Id":"c1","State":"running","Names":["blog-web-1"],"Labels":{"com.docker.compose.project":"blog","com.docker.compose.project.working_dir":"/srv/blog","com.docker.compose.project.config_files":"compose.yaml"}},
	  {"Id":"c2","State":"exited","Names":["ext-db-1"],"Labels":{"io.podman.compose.project":"ext","com.docker.compose.project":"ext","com.docker.compose.project.working_dir":"/opt/ext","com.docker.compose.project.config_files":"docker-compose.yml,extra.yml"}},
	  {"Id":"c3","State":"running","Names":["nested-web-1"],"Labels":{"com.docker.compose.project":"nested","com.docker.compose.project.working_dir":"/srv/parent/nested","com.docker.compose.project.config_files":"nested/compose.yaml"}}
	]`
	statuses := podmanComposeStatusFromContainers(raw)
	if statuses["blog"]["Status"] != "running(1)" || statuses["blog"]["ConfigFiles"] != "/srv/blog/compose.yaml" {
		t.Fatalf("blog status: %#v", statuses["blog"])
	}
	if statuses["ext"]["Status"] != "exited(1)" || statuses["ext"]["ConfigFiles"] != "/opt/ext/docker-compose.yml,/opt/ext/extra.yml" {
		t.Fatalf("external project status: %#v", statuses["ext"])
	}
	if statuses["nested"]["ConfigFiles"] != "/srv/parent/nested/compose.yaml" {
		t.Fatalf("nested relative config path not resolved: %#v", statuses["nested"])
	}
	items := buildDockerComposeItems("blog\t1700000000\t/srv/blog\n", statuses)
	if len(items) != 3 || items[0]["Status"] == "unknown" || items[1]["Name"] != "ext" || items[1]["Managed"] != false || items[2]["Name"] != "nested" || items[2]["Path"] != "/srv/parent/nested" {
		t.Fatalf("compose items: %#v", items)
	}
	configured := podmanComposeStatusFromContainers(`[{"Id":"c4","State":"configured","Names":["created-app-1"],"Labels":{"com.docker.compose.project":"created","com.docker.compose.project.working_dir":"/srv/created","com.docker.compose.project.config_files":"compose.yaml"}}]`)
	if configured["created"]["Status"] != "exited(1)" {
		t.Fatalf("Podman configured container must count as stopped/static: %#v", configured["created"])
	}
	if !dockerComposeStateIsStopped("configured") {
		t.Fatal("configured must be accepted by server-side external project edit guard")
	}
}

func TestPodmanComposeStatusMarksConflictingConfigFilesReadOnly(t *testing.T) {
	raw := `[
	  {"Id":"old","State":"exited","Labels":{"com.docker.compose.project":"demo","com.docker.compose.project.working_dir":"/srv/demo","com.docker.compose.project.config_files":"docker-compose.yml"}},
	  {"Id":"new","State":"running","Labels":{"com.docker.compose.project":"demo","com.docker.compose.project.working_dir":"/srv/demo","com.docker.compose.project.config_files":"compose.yaml"}},
	  {"Id":"same-a","State":"running","Labels":{"com.docker.compose.project":"same","com.docker.compose.project.working_dir":"/srv/same","com.docker.compose.project.config_files":"compose.yaml"}},
	  {"Id":"same-b","State":"exited","Labels":{"com.docker.compose.project":"same","com.docker.compose.project.working_dir":"/srv/same","com.docker.compose.project.config_files":"/srv/same/compose.yaml"}},
	  {"Id":"bad-a","State":"running","Labels":{"com.docker.compose.project":"unresolved","com.docker.compose.project.working_dir":"/srv/unresolved","com.docker.compose.project.config_files":"compose.yaml"}},
	  {"Id":"bad-b","State":"exited","Labels":{"com.docker.compose.project":"unresolved","com.docker.compose.project.working_dir":"/srv/unresolved","com.docker.compose.project.config_files":"nested/base.yml,override.yml"}}
	]`
	statuses := podmanComposeStatusFromContainers(raw)
	demo := statuses["demo"]
	if demo["Status"] != "running(1)" || toDockerString(demo["ConfigFiles"]) != "" || demo["ConfigConflict"] != true {
		t.Fatalf("different config sets in one project must clear ConfigFiles and mark conflict: %#v", demo)
	}
	same := statuses["same"]
	if same["ConfigConflict"] == true || toDockerString(same["ConfigFiles"]) != "/srv/same/compose.yaml" {
		t.Fatalf("equivalent relative and absolute config paths must not conflict: %#v", same)
	}
	unresolved := statuses["unresolved"]
	if unresolved["ConfigConflict"] != true || toDockerString(unresolved["ConfigFiles"]) != "" {
		t.Fatalf("a non-empty config label that cannot be resolved unambiguously must be read-only: %#v", unresolved)
	}

	const managedRoot = "/home/alice/.lumeterm/docker/compose"
	dir := managedRoot + "/demo"
	items := buildDockerComposeItems("demo\t1700000000\t"+dir+"\nsame\t1700000001\t/srv/same\n", statuses)
	items = applyDockerComposeProjectRecords(items, []dockerComposeProjectRecord{
		{Name: "demo", Dir: dir, FileName: "docker-compose.yml"},
	}, statuses, managedRoot)
	applyDockerComposeConfigConflicts(items, statuses)
	byName := make(map[string]map[string]interface{}, len(items))
	for _, item := range items {
		byName[toDockerString(item["Name"])] = item
	}
	if byName["demo"]["ConfigConflict"] != true || toDockerString(byName["demo"]["ConfigFiles"]) != "" {
		t.Fatalf("record merge must not restore executable config paths for a conflicting project: %#v", byName["demo"])
	}
	if files, _ := byName["demo"]["ConfigFileList"].([]string); len(files) != 0 {
		t.Fatalf("conflicting project must not expose a candidate file list: %#v", byName["demo"])
	}
	if byName["same"]["ConfigConflict"] == true || toDockerString(byName["same"]["ConfigFiles"]) != "/srv/same/compose.yaml" {
		t.Fatalf("consistent project must stay operable: %#v", byName["same"])
	}
}

func TestDockerComposeCreateReportsRecordFailureAndRetriesRegistrationOnly(t *testing.T) {
	const dir = "/srv/custom"
	recordWrites := 0
	fileWrites := 0
	recordExists := false
	recordLine := "demo\t" + base64.StdEncoding.EncodeToString([]byte(dir+"\tdocker-compose.yml")) + "\t1\t1\n"
	manager, _ := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case strings.Contains(command, "base64 < \"$f\""):
			if recordExists {
				return scriptedSSHReply{stdout: recordLine}
			}
			return scriptedSSHReply{}
		case strings.Contains(command, "pwd -P"):
			return scriptedSSHReply{stdout: dir + "\n"}
		case strings.Contains(command, dockerComposeRegisterFileExistsMarker):
			return scriptedSSHReply{stdout: dockerComposeRegisterFileExistsMarker + "\n"}
		case strings.Contains(command, ".record.") && strings.Contains(command, "mv -f"):
			recordWrites++
			if recordWrites == 1 {
				return scriptedSSHReply{stderr: "disk full\n", status: 1}
			}
			recordExists = true
			return scriptedSSHReply{}
		case strings.Contains(command, ".lumeterm-compose.XXXXXX"):
			fileWrites++
			return scriptedSSHReply{stdout: dir + "/.lumeterm.tmp.1\n"}
		case strings.Contains(command, "mktemp"):
			return scriptedSSHReply{stdout: dir + "/.tmp\n"}
		default:
			return scriptedSSHReply{}
		}
	})
	engine := containerEngine{Kind: containerEngineDocker, ComposeKind: containerComposeDocker}
	first := manager.dockerComposeSave("session-prune", engine, map[string]interface{}{
		"name": "demo", "dir": dir, "content": "services:\n  app:\n    image: nginx\n", "createOnly": true,
	})
	if success, _ := first["success"].(bool); success || first["fileSaved"] != true {
		t.Fatalf("record failure after file write must be reported with fileSaved=true: %#v", first)
	}
	if message := toDockerString(first["message"]); !strings.Contains(message, "compose 文件已保存") || !strings.Contains(message, "记录项目位置失败") {
		t.Fatalf("failure must distinguish saved file from unregistered project: %q", message)
	}
	if recordWrites != 1 || fileWrites != 1 {
		t.Fatalf("first save should write file once and attempt record once: record=%d file=%d", recordWrites, fileWrites)
	}

	retry := manager.dockerComposeSave("session-prune", engine, map[string]interface{}{
		"name": "demo", "dir": dir, "fileName": "docker-compose.yml", "registerOnly": true,
	})
	if success, _ := retry["success"].(bool); !success {
		t.Fatalf("registerOnly retry should succeed: %#v", retry)
	}
	if recordWrites != 2 || fileWrites != 1 {
		t.Fatalf("registerOnly must retry the record without rewriting compose: record=%d file=%d", recordWrites, fileWrites)
	}
	idempotent := manager.dockerComposeSave("session-prune", engine, map[string]interface{}{
		"name": "demo", "dir": dir, "fileName": "docker-compose.yml", "registerOnly": true,
	})
	if success, _ := idempotent["success"].(bool); !success || recordWrites != 2 {
		t.Fatalf("registerOnly retry for the same recorded location must be idempotent: writes=%d result=%#v", recordWrites, idempotent)
	}
}

func TestDockerComposeRegisterOnlyRequiresExistingFile(t *testing.T) {
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		switch {
		case strings.Contains(command, dockerComposeRegisterFileMissingMarker):
			return scriptedSSHReply{stdout: dockerComposeRegisterFileMissingMarker + "\n"}
		case strings.Contains(command, ".record."):
			t.Errorf("missing file must not write a project record: %s", command)
			return scriptedSSHReply{status: 1}
		default:
			return scriptedSSHReply{}
		}
	})
	result := manager.dockerComposeSave("session-prune", containerEngine{Kind: containerEngineDocker}, map[string]interface{}{
		"name": "demo", "dir": "/srv/custom", "fileName": "docker-compose.yml", "registerOnly": true,
	})
	if success, _ := result["success"].(bool); success || result["code"] != "COMPOSE_FILE_MISSING" {
		t.Fatalf("registerOnly must reject a missing compose file: %#v", result)
	}
	for _, command := range recorder.all() {
		if strings.Contains(command, ".record.") && strings.Contains(command, "mv -f") {
			t.Fatalf("no record should be written without an existing compose file: %s", command)
		}
	}
}

func TestDockerComposeRegisterOnlyPreservesSnapshotWhenExistenceProbeFails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reply  scriptedSSHReply
		expect string
	}{
		{name: "channel failure", reply: scriptedSSHReply{stderr: "ssh: open failed\n", status: 255}, expect: "已保留补登记入口"},
		{name: "unexpected output", reply: scriptedSSHReply{stdout: "banner\n"}, expect: "无法识别的结果"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
				switch {
				case strings.Contains(command, dockerComposeRegisterFileExistsMarker):
					return tc.reply
				case strings.Contains(command, ".record."):
					t.Errorf("probe failure must not write a project record: %s", command)
					return scriptedSSHReply{status: 1}
				default:
					return scriptedSSHReply{}
				}
			})
			result := manager.dockerComposeSave("session-prune", containerEngine{Kind: containerEngineDocker}, map[string]interface{}{
				"name": "demo", "dir": "/srv/custom", "fileName": "docker-compose.yml", "registerOnly": true,
			})
			if success, _ := result["success"].(bool); success {
				t.Fatalf("probe failure must not succeed: %#v", result)
			}
			if result["code"] == "COMPOSE_FILE_MISSING" {
				t.Fatalf("probe failure must not be classified as missing file: %#v", result)
			}
			if message := toDockerString(result["message"]); !strings.Contains(message, tc.expect) {
				t.Fatalf("probe failure message should keep the retry snapshot: %q", message)
			}
			for _, command := range recorder.all() {
				if strings.Contains(command, ".record.") && strings.Contains(command, "mv -f") {
					t.Fatalf("no record should be written when probe failed: %s", command)
				}
			}
		})
	}
}

func TestPodmanNetworkCreateArgs(t *testing.T) {
	podman := containerEngine{Kind: containerEnginePodman}
	params := map[string]interface{}{
		"name":        "appnet",
		"driver":      "bridge",
		"internal":    true,
		"attachable":  true,
		"ipv6":        true,
		"ipv4Subnet":  "10.89.0.0/24",
		"ipv4Gateway": "10.89.0.1",
		"ipv4Range":   "10.89.0.128/25",
		"ipv6Subnet":  "fd00:1::/64",
		"ipv6Gateway": "fd00:1::1",
		"labels":      []interface{}{map[string]interface{}{"Key": "env", "Value": "prod"}},
		"options":     []interface{}{map[string]interface{}{"Key": "mtu", "Value": "1400"}},
	}
	args, err := buildDockerNetworkCreateArgs(podman, params)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	want := "network create --driver bridge --internal --ipv6 --subnet 10.89.0.0/24 --gateway 10.89.0.1 --ip-range 10.89.0.128/25 --subnet fd00:1::/64 --gateway fd00:1::1 --label env=prod --opt mtu=1400 appnet"
	if joined != want {
		t.Fatalf("podman network args:\n got %s\nwant %s", joined, want)
	}

	if _, err := buildDockerNetworkCreateArgs(podman, map[string]interface{}{"name": "bad", "driver": "host"}); err == nil {
		t.Fatal("podman host driver should be rejected")
	}
	if _, err := buildDockerNetworkCreateArgs(podman, map[string]interface{}{"name": "bad", "ipv4Gateway": "10.89.0.1"}); err == nil {
		t.Fatal("gateway without subnet should be rejected")
	}
	if _, err := buildDockerNetworkCreateArgs(podman, map[string]interface{}{"name": "bad", "ipv4Subnet": "10.89.0.0/24", "ipv6Subnet": "fd00:1::/64", "ipv6Gateway": "fd00:1::1"}); err == nil {
		t.Fatal("ipv6 gateway without matching ipv4 gateway should be rejected")
	}

	docker := containerEngine{Kind: containerEngineDocker}
	dockerArgs, err := buildDockerNetworkCreateArgs(docker, map[string]interface{}{"name": "appnet", "driver": "overlay", "attachable": true})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(dockerArgs, " "); got != "network create --driver overlay --attachable appnet" {
		t.Fatalf("docker network args changed: %s", got)
	}
}

func TestPodmanSafePruneAndScripts(t *testing.T) {
	raw := `[
	  {"Name":"anon-b","Anonymous":true},
	  {"Name":"named","Anonymous":false},
	  {"Name":"anon-a","Anonymous":true},
	  {"Name":"anon-a","Anonymous":true}
	]`
	items, err := parseDockerJSONArray(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := podmanAnonymousVolumeNames(items); !reflect.DeepEqual(got, []string{"anon-a", "anon-b"}) {
		t.Fatalf("anonymous volume selection = %#v", got)
	}
	podmanScript := dockerImageUpdatesScript(containerEngine{Kind: containerEnginePodman})
	for _, needle := range []string{"podman image ls", "podman image inspect", "skopeo inspect --format '{{.Digest}}'", "has_skopeo"} {
		if !strings.Contains(podmanScript, needle) {
			t.Fatalf("podman image update script missing %q", needle)
		}
	}
	if strings.Contains(podmanScript, "docker ") {
		t.Fatalf("podman script must not invoke docker:\n%s", podmanScript)
	}
	dockerScript := dockerImageUpdatesScript(containerEngine{Kind: containerEngineDocker})
	if !strings.Contains(dockerScript, "docker buildx imagetools inspect") || !strings.Contains(dockerScript, "docker image ls") {
		t.Fatalf("docker image update script changed:\n%s", dockerScript)
	}
}

func TestPodmanVolumePruneDistinguishesNamedReplacementFromInspectErrors(t *testing.T) {
	engine := containerEngine{Kind: containerEnginePodman, Ready: true}
	cases := []struct {
		name        string
		pruneReply  scriptedSSHReply
		wantSuccess bool
		wantMessage string
	}{
		{name: "volume replaced by named volume is skipped", pruneReply: scriptedSSHReply{stdout: podmanVolumeNotAnonymousMarker + "\n", status: 1}, wantSuccess: true},
		{name: "vanished volume is skipped", pruneReply: scriptedSSHReply{stderr: "Error: no such volume anon-a\n", status: 125}, wantSuccess: true},
		{name: "storage error is reported", pruneReply: scriptedSSHReply{stderr: "Error: write storage: input/output error\n", status: 125}, wantSuccess: false, wantMessage: "input/output error"},
		{name: "permission error is reported", pruneReply: scriptedSSHReply{stderr: "Error: permission denied\n", status: 125}, wantSuccess: false, wantMessage: "permission denied"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
				switch {
				case strings.Contains(command, "'volume' 'ls' '--filter' 'dangling=true'"):
					return scriptedSSHReply{stdout: `[{"Name":"anon-a","Anonymous":true}]`}
				case strings.Contains(command, "'volume' 'rm' 'anon-a'"):
					return tc.pruneReply
				default:
					t.Errorf("unexpected command: %s", command)
					return scriptedSSHReply{status: 1}
				}
			})
			result := manager.podmanVolumePrune("session-prune", engine)
			success, _ := result["success"].(bool)
			if success != tc.wantSuccess {
				t.Fatalf("success=%v want %v: %#v", success, tc.wantSuccess, result)
			}
			if tc.wantSuccess && result["count"] != 0 {
				t.Fatalf("skipped volume must not be counted as removed: %#v", result)
			}
			if tc.wantMessage != "" && !strings.Contains(toDockerString(result["message"]), tc.wantMessage) {
				t.Fatalf("inspect failure must be surfaced to the caller, got %#v", result)
			}
			pruneCommands := 0
			for _, command := range recorder.all() {
				if !strings.Contains(command, "'volume' 'rm' 'anon-a'") {
					continue
				}
				pruneCommands++
				for _, needle := range []string{
					"inspect_rc=$?",
					"if [ $inspect_rc -ne 0 ]; then exit $inspect_rc; fi;",
					`if [ "$inspect_out" = "true" ]; then`,
					`if [ "$inspect_out" = "false" ]; then`,
				} {
					if !strings.Contains(command, needle) {
						t.Fatalf("prune command missing %q: %s", needle, command)
					}
				}
				if strings.Contains(command, "2>/dev/null") {
					t.Fatalf("inspect stderr must not be discarded: %s", command)
				}
			}
			if pruneCommands != 1 {
				t.Fatalf("expected exactly one inspect+remove command per volume, got %d", pruneCommands)
			}
		})
	}
}

func TestDockerComposeRemoveRetryCleansResidualRecords(t *testing.T) {
	const managedRoot = "/home/alice/.lumeterm/docker/compose"
	recordLine := func(name, dir, fileName string, hasDir, hasFile int) string {
		payload := base64.StdEncoding.EncodeToString([]byte(dir + "\t" + fileName))
		return fmt.Sprintf("%s\t%s\t%d\t%d\n", name, payload, hasDir, hasFile)
	}
	dockerEngine := containerEngine{Kind: containerEngineDocker, ComposeKind: containerComposeDocker}
	// 多数删除用例只模拟安装了 Docker：删除落盘前的跨引擎探测返回“仅 Docker 就绪”，
	// 不额外要求每个子用例自己响应整套探测脚本。跨引擎阻断由下面的独立用例覆盖。
	localOnlyProbeReply := scriptedSSHReply{stdout: "docker_installed=1\ndocker_ready=1\ndocker_version=27.0.0\ndocker_error=\ndocker_is_podman=0\npodman_installed=0\npodman_ready=0\npodman_version=\n"}
	newRemovalTestManager := func(t *testing.T, handler func(string) scriptedSSHReply) (*SSHManager, *recordedExec) {
		return newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
			if strings.Contains(command, "docker info --format") && strings.Contains(command, "docker_ready=") && strings.Contains(command, "podman_ready=") {
				return localOnlyProbeReply
			}
			return handler(command)
		})
	}
	// docker ps -a 的一行：带 Compose 项目标签、仍在运行的容器。
	runningContainer := func(project string) scriptedSSHReply {
		return scriptedSSHReply{stdout: `{"ID":"c1","State":"running","Labels":"com.docker.compose.project=` + project + `,com.docker.compose.service=web"}` + "\n"}
	}

	t.Run("managed directory already moved to trash", func(t *testing.T) {
		dir := managedRoot + "/demo"
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("demo", dir, "docker-compose.yml", 0, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, " down"):
				// 远端守卫发现目录已不存在：不执行 cd/down，输出目录消失标记并成功返回。
				return scriptedSSHReply{stdout: dockerComposeTrashDirGoneMarker}
			case strings.Contains(command, "'ps' '-a'"):
				// 上次删除已停掉项目：没有带该项目标签的容器。
				return scriptedSSHReply{}
			case strings.Contains(command, "compose-trash"):
				return scriptedSSHReply{stdout: dockerComposeTrashDirGoneMarker}
			case strings.Contains(command, "rm -f") && strings.Contains(command, "docker/projects/demo"):
				return scriptedSSHReply{}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "demo", "dir": dir, "configFiles": dir + "/docker-compose.yml",
		})
		if success, _ := result["success"].(bool); !success {
			t.Fatalf("retry should clean the residual record: %#v", result)
		}
		if output := toDockerString(result["output"]); !strings.Contains(output, "已清理残留项目记录") {
			t.Fatalf("unexpected success output: %q", output)
		}
		for _, command := range recorder.all() {
			if strings.Contains(command, " down") && !strings.Contains(command, "if [ ! -e ") {
				t.Fatalf("down must be guarded by the directory existence check: %s", command)
			}
		}
	})

	t.Run("custom project config already deleted still tries down before residual cleanup", func(t *testing.T) {
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("ext", "/srv/ext", "compose.yaml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stderr: "stat /srv/ext/compose.yaml: no such file or directory\n", status: 1}
			case strings.Contains(command, "'ps' '-a'"):
				return scriptedSSHReply{}
			case strings.Contains(command, "rm -f") && strings.Contains(command, "/srv/ext") && strings.Contains(command, "compose.yaml"):
				return scriptedSSHReply{}
			case strings.Contains(command, "rm -f") && strings.Contains(command, "docker/projects/ext"):
				return scriptedSSHReply{}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "ext", "dir": "/srv/ext", "configFiles": "/srv/ext/compose.yaml",
		})
		if success, _ := result["success"].(bool); !success || !strings.Contains(toDockerString(result["output"]), "已清理残留项目记录") {
			t.Fatalf("custom residual record should be cleaned after the unavailable config fails down: %#v", result)
		}
		ranDown := false
		for _, command := range recorder.all() {
			if strings.Contains(command, " down") && strings.Contains(command, "-f '/srv/ext/compose.yaml'") {
				ranDown = true
			}
		}
		if !ranDown {
			t.Fatalf("down must still be attempted with the request config before residual cleanup: %v", recorder.all())
		}
	})

	t.Run("normal down failure still keeps project files", func(t *testing.T) {
		dir := "$HOME/.lumeterm/docker/compose/demo"
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stderr: "Cannot connect to the Docker daemon\n", status: 1}
			default:
				t.Errorf("unexpected command after down failure: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "demo", "dir": dir, "configFiles": dir + "/docker-compose.yml",
		})
		if success, _ := result["success"].(bool); success || !strings.Contains(toDockerString(result["message"]), "已保留项目文件") {
			t.Fatalf("normal down failure must keep files and report failure: %#v", result)
		}
		for _, command := range recorder.all() {
			if strings.Contains(command, "rm -f") || strings.Contains(command, "compose-trash") {
				t.Fatalf("down failure must not delete files or records: %s", command)
			}
		}
	})

	t.Run("external project with missing directory is not reported as stopped while containers run", func(t *testing.T) {
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{}
			case strings.Contains(command, " down"):
				// 目录不存在：守卫输出标记并 exit 0，down 本身没有执行。
				return scriptedSSHReply{stdout: dockerComposeTrashDirGoneMarker}
			case strings.Contains(command, "'ps' '-a'"):
				return runningContainer("ext")
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "ext", "dir": "/srv/gone", "configFiles": "/srv/gone/docker-compose.yml",
		})
		if success, _ := result["success"].(bool); success || !strings.Contains(toDockerString(result["message"]), "仍有运行中的容器") {
			t.Fatalf("a missing directory must not turn into a successful stop: %#v", result)
		}
		for _, command := range recorder.all() {
			if strings.Contains(command, "compose-trash") || strings.Contains(command, "rm -f") {
				t.Fatalf("stopping an external project must never delete anything: %s", command)
			}
		}
	})

	t.Run("external project with missing directory and no running containers", func(t *testing.T) {
		manager, _ := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stdout: dockerComposeTrashDirGoneMarker}
			case strings.Contains(command, "'ps' '-a'"):
				return scriptedSSHReply{}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "ext", "dir": "/srv/gone", "configFiles": "/srv/gone/docker-compose.yml",
		})
		output := toDockerString(result["output"])
		if success, _ := result["success"].(bool); !success || !strings.Contains(output, "未执行") || !strings.Contains(output, "没有运行中的容器") {
			t.Fatalf("nothing to stop should succeed without claiming down ran: %#v", result)
		}
	})

	t.Run("managed directory missing while containers run keeps the record", func(t *testing.T) {
		dir := managedRoot + "/demo"
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("demo", dir, "docker-compose.yml", 0, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stdout: dockerComposeTrashDirGoneMarker}
			case strings.Contains(command, "'ps' '-a'"):
				return runningContainer("demo")
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "demo", "dir": dir, "configFiles": dir + "/docker-compose.yml",
		})
		if success, _ := result["success"].(bool); success || !strings.Contains(toDockerString(result["message"]), "仍有运行中的容器") {
			t.Fatalf("running containers must block the residual-record cleanup: %#v", result)
		}
		for _, command := range recorder.all() {
			if strings.Contains(command, "rm -f") || strings.Contains(command, "compose-trash") {
				t.Fatalf("the record must be kept for a retry after the project is stopped: %s", command)
			}
		}
	})

	t.Run("custom record with renamed config still stops the running project", func(t *testing.T) {
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("ext", "/srv/ext", "docker-compose.yml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, "'ps' '-a'"):
				return runningContainer("ext")
			case strings.Contains(command, " down"):
				return scriptedSSHReply{}
			case strings.Contains(command, "rm -f") && strings.Contains(command, "/srv/ext"):
				return scriptedSSHReply{}
			case strings.Contains(command, "rm -f") && strings.Contains(command, "docker/projects/ext"):
				return scriptedSSHReply{}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "ext", "dir": "/srv/ext", "configFiles": "/srv/ext/compose.yaml",
		})
		if success, _ := result["success"].(bool); !success {
			t.Fatalf("a running project must be stopped with the config files reported by the list: %#v", result)
		}
		// down 确实把项目停了下来：不能说成“清理残留记录”。
		if output := toDockerString(result["output"]); !strings.Contains(output, "已停止项目并清理项目记录") {
			t.Fatalf("unexpected success output: %q", output)
		}
		ranDown := false
		for _, command := range recorder.all() {
			if strings.Contains(command, " down") && strings.Contains(command, "-f '/srv/ext/compose.yaml'") {
				ranDown = true
			}
		}
		if !ranDown {
			t.Fatalf("down must run while the project has running containers: %v", recorder.all())
		}
	})

	t.Run("custom record with renamed config downs exited containers and networks before deleting record", func(t *testing.T) {
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("ext", "/srv/ext", "docker-compose.yml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, "'ps' '-a'"):
				return scriptedSSHReply{stdout: `{"ID":"c1","State":"exited","Labels":"com.docker.compose.project=ext,com.docker.compose.service=web"}` + "\n"}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{}
			case strings.Contains(command, "rm -f") && strings.Contains(command, "/srv/ext"):
				return scriptedSSHReply{}
			case strings.Contains(command, "rm -f") && strings.Contains(command, "docker/projects/ext"):
				return scriptedSSHReply{}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "ext", "dir": "/srv/ext", "configFiles": "/srv/ext/compose.yaml",
		})
		if success, _ := result["success"].(bool); !success {
			t.Fatalf("a stopped project with a renamed config must still be downed before cleanup: %#v", result)
		}
		if output := toDockerString(result["output"]); !strings.Contains(output, "已停止项目并清理项目记录") {
			t.Fatalf("unexpected success output: %q", output)
		}
		ranDown, deletedRenamedConfig := false, false
		for _, command := range recorder.all() {
			if strings.Contains(command, " down") && strings.Contains(command, "-f '/srv/ext/compose.yaml'") {
				ranDown = true
			}
			if strings.Contains(command, "rm -f") && strings.Contains(command, "compose.yaml") {
				deletedRenamedConfig = true
			}
		}
		if !ranDown {
			t.Fatalf("down must run even when the project is stopped, using the current config: %v", recorder.all())
		}
		if deletedRenamedConfig {
			t.Fatalf("cleanup must only remove the recorded config name and keep the renamed config: %v", recorder.all())
		}
	})

	t.Run("custom config deleted while the project runs keeps everything", func(t *testing.T) {
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("ext", "/srv/ext", "compose.yaml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, "'ps' '-a'"):
				return runningContainer("ext")
			case strings.Contains(command, " down"):
				// 显式 -f 指向已经不在的文件：Compose 报的是 stat 错误，而不是“没有提供配置文件”。
				return scriptedSSHReply{stderr: "stat /srv/ext/compose.yaml: no such file or directory\n", status: 1}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "ext", "dir": "/srv/ext", "configFiles": "/srv/ext/compose.yaml",
		})
		if success, _ := result["success"].(bool); success || !strings.Contains(toDockerString(result["message"]), "仍有运行中的容器") {
			t.Fatalf("a missing config must not let a running project pass as stopped: %#v", result)
		}
		for _, command := range recorder.all() {
			if strings.Contains(command, "rm -f") {
				t.Fatalf("a running project must keep its files and record: %s", command)
			}
		}
	})

	t.Run("custom config deleted with another down failure reports the running project and the cause", func(t *testing.T) {
		manager, _ := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("ext", "/srv/ext", "compose.yaml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, "'ps' '-a'"):
				return runningContainer("ext")
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n", status: 1}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "ext", "dir": "/srv/ext", "configFiles": "/srv/ext/compose.yaml",
		})
		message := toDockerString(result["message"])
		if success, _ := result["success"].(bool); success || !strings.Contains(message, "仍有运行中的容器") || !strings.Contains(message, "Cannot connect to the Docker daemon") || strings.Contains(message, "已保留项目文件") {
			t.Fatalf("the running project is the reason nothing was cleaned, and the down cause must stay visible: %#v", result)
		}
		if result["code"] != "DOCKER_DAEMON_UNAVAILABLE" {
			t.Fatalf("the down failure must keep its error code: %#v", result)
		}
	})

	t.Run("managed compose file deleted while the project runs keeps the directory", func(t *testing.T) {
		dir := managedRoot + "/demo"
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("demo", dir, "docker-compose.yml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, "'ps' '-a'"):
				return runningContainer("demo")
			case strings.Contains(command, " down"):
				// 应用总是用 -f 指定记录里的配置文件；文件已被删除时 Compose 报 stat 错误。
				return scriptedSSHReply{stderr: "stat " + dir + "/docker-compose.yml: no such file or directory\n", status: 1}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "demo", "dir": dir, "configFiles": dir + "/docker-compose.yml",
		})
		if success, _ := result["success"].(bool); success || !strings.Contains(toDockerString(result["message"]), "仍有运行中的容器") {
			t.Fatalf("a running project must not be moved to the trash: %#v", result)
		}
		for _, command := range recorder.all() {
			if strings.Contains(command, "compose-trash") || strings.Contains(command, "rm -f") {
				t.Fatalf("a running project must keep its directory and record: %s", command)
			}
		}
	})

	t.Run("stopped project without compose file is still moved to the trash", func(t *testing.T) {
		dir := managedRoot + "/demo"
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("demo", dir, "docker-compose.yml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, "'ps' '-a'"):
				return scriptedSSHReply{}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stderr: "stat " + dir + "/docker-compose.yml: no such file or directory\n", status: 1}
			case strings.Contains(command, "compose-trash"):
				return scriptedSSHReply{stdout: managedRoot + "/compose-trash/demo-20261220-120000\n"}
			case strings.Contains(command, "rm -f") && strings.Contains(command, "docker/projects/demo"):
				return scriptedSSHReply{}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "demo", "dir": dir, "configFiles": dir + "/docker-compose.yml",
		})
		if success, _ := result["success"].(bool); !success || !strings.Contains(toDockerString(result["output"]), "已移入回收站") {
			t.Fatalf("a stopped project without its compose file should still be deleted: %#v", result)
		}
		moved := false
		for _, command := range recorder.all() {
			if strings.Contains(command, "compose-trash") && strings.Contains(command, "mv ") {
				moved = true
			}
		}
		if !moved {
			t.Fatalf("expected the directory to be moved to the trash: %v", recorder.all())
		}
	})

	t.Run("stopped check failure after down cancels the deletion before cleanup", func(t *testing.T) {
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("ext", "/srv/ext", "compose.yaml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stderr: "stat /srv/ext/compose.yaml: no such file or directory\n", status: 1}
			case strings.Contains(command, "'ps' '-a'"):
				return scriptedSSHReply{stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock\n", status: 1}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "ext", "dir": "/srv/ext", "configFiles": "/srv/ext/compose.yaml",
		})
		message := toDockerString(result["message"])
		if success, _ := result["success"].(bool); success || !strings.Contains(message, "无法确认项目是否仍在运行") || !strings.Contains(message, "Cannot connect to the Docker daemon") {
			t.Fatalf("an unknown project state must cancel the deletion with its cause: %#v", result)
		}
		assertNothingCleaned(t, recorder.all())
	})

	t.Run("stopped check failure keeps the exit code of the failed command", func(t *testing.T) {
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("ext", "/srv/ext", "compose.yaml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stderr: "stat /srv/ext/compose.yaml: no such file or directory\n", status: 1}
			case strings.Contains(command, "'ps' '-a'"):
				// 引擎命令不存在，shell 的提示不是英文：只能靠退出码 127 分类。
				return scriptedSSHReply{stderr: "docker: 未找到命令\n", status: 127}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "ext", "dir": "/srv/ext", "configFiles": "/srv/ext/compose.yaml",
		})
		if success, _ := result["success"].(bool); success || result["code"] != "DOCKER_UNAVAILABLE" {
			t.Fatalf("the stopped check must keep the exit status of the failed command: %#v", result)
		}
		assertNothingCleaned(t, recorder.all())
	})

	t.Run("stopped check failure after a failed down keeps the files", func(t *testing.T) {
		dir := managedRoot + "/demo"
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				// 记录里的 stack.yml 确实存在，但调用方没有给出 -f：Compose 只找默认文件名。
				return scriptedSSHReply{stdout: recordLine("demo", dir, "stack.yml", 1, 1)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, "'ps' '-a'"):
				return scriptedSSHReply{stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock\n", status: 1}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stderr: "no configuration file provided: not found\n", status: 1}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "demo", "dir": dir,
		})
		message := toDockerString(result["message"])
		if success, _ := result["success"].(bool); success || !strings.Contains(message, "已保留项目文件") || !strings.Contains(message, "无法确认项目是否仍在运行") {
			t.Fatalf("files must be kept when the project state cannot be confirmed: %#v", result)
		}
		assertNothingCleaned(t, recorder.all())
	})

	// 记录里的配置文件存在、但调用方没有给出 -f 且文件名不是默认名：Compose 报“没有提供
	// 配置文件”。这是报错文案放行的唯一真实场景，放行前后都必须以服务端的项目状态为准。
	for _, tc := range []struct {
		name        string
		containers  scriptedSSHReply
		wantSuccess bool
		wantMessage string
	}{
		{name: "running", containers: runningContainer("demo"), wantMessage: "仍有运行中的容器"},
		{name: "stopped", containers: scriptedSSHReply{}, wantSuccess: true, wantMessage: "已移入回收站"},
	} {
		t.Run("non-default compose file without -f, project "+tc.name, func(t *testing.T) {
			dir := managedRoot + "/demo"
			manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
				switch {
				case strings.Contains(command, "base64 < \"$f\""):
					return scriptedSSHReply{stdout: recordLine("demo", dir, "stack.yml", 1, 1)}
				case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
					return scriptedSSHReply{stdout: managedRoot + "\n"}
				case strings.Contains(command, "'ps' '-a'"):
					return tc.containers
				case strings.Contains(command, " down"):
					return scriptedSSHReply{stderr: "no configuration file provided: not found\n", status: 1}
				case strings.Contains(command, "compose-trash"):
					return scriptedSSHReply{stdout: managedRoot + "/compose-trash/demo-20261220-120000\n"}
				case strings.Contains(command, "rm -f") && strings.Contains(command, "docker/projects/demo"):
					return scriptedSSHReply{}
				default:
					t.Errorf("unexpected command: %s", command)
					return scriptedSSHReply{status: 1}
				}
			})
			result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
				"name": "demo", "dir": dir,
			})
			if success, _ := result["success"].(bool); success != tc.wantSuccess {
				t.Fatalf("success=%v want %v: %#v", success, tc.wantSuccess, result)
			}
			if message := toDockerString(result["message"]) + toDockerString(result["output"]); !strings.Contains(message, tc.wantMessage) {
				t.Fatalf("unexpected result for a %s project: %#v", tc.name, result)
			}
			if !tc.wantSuccess {
				assertNothingCleaned(t, recorder.all())
			}
		})
	}

	t.Run("stat failure is not tolerated while the recorded config still exists", func(t *testing.T) {
		// 回归守卫：放行的依据只能是“记录里的配置文件确实不在”这个服务端事实，不是 stat 报错文案本身。
		// （修复前的代码在这里同样保留文件；这个用例防止以后有人把放行条件放宽成匹配报错。）
		dir := managedRoot + "/demo"
		manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("demo", dir, "docker-compose.yml", 1, 1)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, " down"):
				return scriptedSSHReply{stderr: "stat " + dir + "/docker-compose.yml: no such file or directory\n", status: 1}
			default:
				t.Errorf("unexpected command: %s", command)
				return scriptedSSHReply{status: 1}
			}
		})
		result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
			"name": "demo", "dir": dir, "configFiles": dir + "/docker-compose.yml",
		})
		if success, _ := result["success"].(bool); success || !strings.Contains(toDockerString(result["message"]), "已保留项目文件") {
			t.Fatalf("a down failure that is not explained by a missing config must keep the files: %#v", result)
		}
		assertNothingCleaned(t, recorder.all())
	})

	for _, tc := range []struct {
		name        string
		containers  scriptedSSHReply
		wantSuccess bool
		wantMessage string
	}{
		{name: "stopped", containers: scriptedSSHReply{}, wantSuccess: true, wantMessage: "没有运行中的容器"},
		{name: "running", containers: runningContainer("ext"), wantMessage: "仍有运行中的容器"},
	} {
		t.Run("directory-gone marker with surrounding output, project "+tc.name, func(t *testing.T) {
			manager, recorder := newRemovalTestManager(t, func(command string) scriptedSSHReply {
				switch {
				case strings.Contains(command, "base64 < \"$f\""):
					return scriptedSSHReply{}
				case strings.Contains(command, " down"):
					// 登录横幅等杂散输出夹着标记（例如 /etc/motd 没走静默路径）。
					return scriptedSSHReply{stdout: "\r\nWelcome to Ubuntu 24.04\r\n" + dockerComposeTrashDirGoneMarker + "\r\n"}
				case strings.Contains(command, "'ps' '-a'"):
					return tc.containers
				default:
					t.Errorf("unexpected command: %s", command)
					return scriptedSSHReply{status: 1}
				}
			})
			result := manager.dockerComposeRemove("session-prune", dockerEngine, map[string]interface{}{
				"name": "ext", "dir": "/srv/gone", "configFiles": "/srv/gone/docker-compose.yml",
			})
			if success, _ := result["success"].(bool); success != tc.wantSuccess {
				t.Fatalf("success=%v want %v: %#v", success, tc.wantSuccess, result)
			}
			if message := toDockerString(result["message"]) + toDockerString(result["output"]); !strings.Contains(message, tc.wantMessage) {
				t.Fatalf("unexpected result for a %s project: %#v", tc.name, result)
			}
			assertNothingCleaned(t, recorder.all())
		})
	}
}

func TestDockerComposeRemoveChecksPeerEngineBeforeDeletingSharedFiles(t *testing.T) {
	const managedRoot = "/home/alice/.lumeterm/docker/compose"
	dir := managedRoot + "/demo"
	recordLine := "demo\t" + base64.StdEncoding.EncodeToString([]byte(dir+"\tdocker-compose.yml")) + "\t1\t1\n"
	bothReady := "docker_installed=1\ndocker_ready=1\ndocker_version=27.0.0\ndocker_error=\ndocker_is_podman=0\npodman_installed=1\npodman_ready=1\npodman_version=5.0.0\npodman_error=\n"
	podmanUnavailable := "docker_installed=1\ndocker_ready=1\ndocker_version=27.0.0\ndocker_error=\ndocker_is_podman=0\npodman_installed=1\npodman_ready=0\npodman_version=\npodman_error=info failed\n"
	dockerUnavailable := "docker_installed=1\ndocker_ready=0\ndocker_version=\ndocker_error=daemon unavailable\ndocker_is_podman=0\npodman_installed=1\npodman_ready=1\npodman_version=5.0.0\npodman_error=\n"
	podmanShim := "docker_installed=1\ndocker_ready=1\ndocker_version=5.0.0\ndocker_error=\ndocker_is_podman=1\npodman_installed=1\npodman_ready=1\npodman_version=5.0.0\npodman_error=\n"
	dockerEngine := containerEngine{Kind: containerEngineDocker, ComposeKind: containerComposeDocker}
	podmanEngine := containerEngine{Kind: containerEnginePodman, ComposeKind: containerComposePodmanStandalone}
	podmanRunning := scriptedSSHReply{stdout: `[{"Id":"c1","State":"running","Labels":{"com.docker.compose.project":"demo"}}]`}
	dockerRunning := scriptedSSHReply{stdout: `{"ID":"c2","State":"running","Labels":"com.docker.compose.project=demo,com.docker.compose.service=web"}` + "\n"}
	cases := []struct {
		name        string
		selected    containerEngine
		probeReply  scriptedSSHReply
		peerReply   scriptedSSHReply
		wantSuccess bool
		wantMessage string
	}{
		{name: "Docker down cannot delete config used by running Podman project", selected: dockerEngine, probeReply: scriptedSSHReply{stdout: bothReady}, peerReply: podmanRunning, wantMessage: "Podman 上仍有同名项目"},
		{name: "Podman down cannot delete config used by running Docker project", selected: podmanEngine, probeReply: scriptedSSHReply{stdout: bothReady}, peerReply: dockerRunning, wantMessage: "Docker 上仍有同名项目"},
		{name: "cleanup proceeds after the peer runtime reports the project stopped", selected: dockerEngine, probeReply: scriptedSSHReply{stdout: bothReady}, peerReply: scriptedSSHReply{stdout: "[]"}, wantSuccess: true, wantMessage: "已移入回收站"},
		{name: "peer probe failure keeps shared files", selected: dockerEngine, probeReply: scriptedSSHReply{stderr: "probe failed\n", status: 1}, peerReply: scriptedSSHReply{}, wantMessage: "无法确认其他容器引擎"},
		{name: "installed but unavailable Podman cannot authorize Docker-side deletion", selected: dockerEngine, probeReply: scriptedSSHReply{stdout: podmanUnavailable}, peerReply: podmanRunning, wantMessage: "Podman 已安装但当前不可用"},
		{name: "installed but unavailable Docker cannot authorize Podman-side deletion", selected: podmanEngine, probeReply: scriptedSSHReply{stdout: dockerUnavailable}, peerReply: dockerRunning, wantMessage: "Docker 已安装但当前不可用"},
		{name: "podman-docker compatibility script is the same runtime, not a peer", selected: podmanEngine, probeReply: scriptedSSHReply{stdout: podmanShim}, peerReply: scriptedSSHReply{stderr: "peer query should not run\n", status: 1}, wantSuccess: true, wantMessage: "已移入回收站"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
				switch {
				case strings.Contains(command, "base64 < \"$f\""):
					return scriptedSSHReply{stdout: recordLine}
				case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
					return scriptedSSHReply{stdout: managedRoot + "\n"}
				case strings.Contains(command, "docker info --format") && strings.Contains(command, "docker_ready="):
					return tc.probeReply
				case strings.Contains(command, "' down"):
					return scriptedSSHReply{}
				case strings.Contains(command, "LC_ALL=C podman 'ps' '-a' '--format' 'json'"):
					return tc.peerReply
				case strings.Contains(command, "LC_ALL=C docker 'ps' '-a' '--format' '{{json .}}'"):
					return tc.peerReply
				case strings.Contains(command, "compose-trash"):
					return scriptedSSHReply{stdout: managedRoot + "/compose-trash/demo-test\n"}
				case strings.Contains(command, "rm -f") && strings.Contains(command, "docker/projects/demo"):
					return scriptedSSHReply{}
				default:
					t.Errorf("unexpected command: %s", command)
					return scriptedSSHReply{status: 1}
				}
			})
			result := manager.dockerComposeRemove("session-prune", tc.selected, map[string]interface{}{
				"name": "demo", "dir": dir, "configFiles": dir + "/docker-compose.yml",
			})
			success, _ := result["success"].(bool)
			if success != tc.wantSuccess {
				t.Fatalf("success=%v want %v: %#v", success, tc.wantSuccess, result)
			}
			if message := toDockerString(result["message"]) + toDockerString(result["output"]); !strings.Contains(message, tc.wantMessage) {
				t.Fatalf("unexpected message, want %q: %#v", tc.wantMessage, result)
			}
			commands := recorder.all()
			ranDown := false
			for _, command := range commands {
				if strings.Contains(command, " down") && strings.Contains(command, tc.selected.composePrefix()) {
					ranDown = true
				}
			}
			if !ranDown {
				t.Fatalf("selected engine down must run before checking the peer: %v", commands)
			}
			if !tc.wantSuccess {
				for _, command := range commands {
					if strings.Contains(command, "compose-trash") || (strings.Contains(command, "rm -f") && strings.Contains(command, "docker/projects/demo")) {
						t.Fatalf("shared files or records must be kept when the peer check blocks cleanup: %s", command)
					}
				}
			}
		})
	}
}

// assertNothingCleaned 断言失败路径上没有执行任何删除项目文件、记录或目录的命令。
func assertNothingCleaned(t *testing.T, commands []string) {
	t.Helper()
	for _, command := range commands {
		if strings.Contains(command, "rm -f") || strings.Contains(command, "compose-trash") {
			t.Fatalf("nothing may be cleaned on this path: %s", command)
		}
	}
}

func TestDockerComposeRecordListStillFiltersMissingEntries(t *testing.T) {
	states := []dockerComposeProjectRecordState{
		{Record: dockerComposeProjectRecord{Name: "alive", Dir: "/srv/alive", FileName: "compose.yaml"}, DirExists: true, FileExists: true},
		{Record: dockerComposeProjectRecord{Name: "missing-file", Dir: "/srv/missing-file", FileName: "compose.yaml"}, DirExists: true, FileExists: false},
		{Record: dockerComposeProjectRecord{Name: "missing-dir", Dir: "/srv/missing-dir", FileName: "compose.yaml"}, DirExists: false, FileExists: false},
	}
	records := readDockerComposeProjectRecordsFromStates(states)
	if len(records) != 1 || records[0].Name != "alive" {
		t.Fatalf("only existing records should be listed: %#v", records)
	}
}

// engineRegistrySizes 读取引擎注册表三张 map 的条目数；调用前应没有并发访问。
func engineRegistrySizes(registry *containerEngineRegistry) (prefs, cache, epochs int) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	return len(registry.prefs), len(registry.cache), len(registry.epochs)
}

func TestPermanentTerminalCloseReclaimsContainerEngineState(t *testing.T) {
	// 与 engine.select 相同的落库方式：偏好、缓存与世代令牌一起提交。
	seed := func(manager *SSHManager, sessionID string) uint64 {
		manager.sessions[sessionID] = &SessionData{ConnKey: "conn-gone"}
		_, _, _, epoch := manager.containerEngines.stateWithEpoch(sessionID)
		if !manager.containerEngines.commitSelection(sessionID, containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true, ComposeProbed: true}, epoch) {
			t.Fatal("failed to seed engine selection")
		}
		return epoch
	}

	manager := NewSSHManager()
	epoch := seed(manager, "term-permanent")
	if !manager.DisconnectAndForget("term-permanent") {
		t.Fatal("closing an existing terminal should succeed")
	}
	if preference, _, ok := manager.containerEngines.state("term-permanent"); ok || preference != containerEngineAuto {
		t.Fatalf("permanent close should drop preference and cache: pref=%q cached=%v", preference, ok)
	}
	if prefs, cache, epochs := engineRegistrySizes(&manager.containerEngines); prefs != 0 || cache != 0 || epochs != 0 {
		t.Fatalf("permanent close must not leave records behind: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
	if manager.containerEngines.cacheIfUnchanged("term-permanent", containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true}, epoch) {
		t.Fatal("in-flight probe from the closed terminal must not repopulate engine cache")
	}

	// 已经自动断线、不在 sessions 里的终端也要回收残留状态。
	manager2 := NewSSHManager()
	epoch2 := seed(manager2, "term-already-gone")
	delete(manager2.sessions, "term-already-gone")
	if manager2.DisconnectAndForget("term-already-gone") {
		t.Fatal("missing session should not report disconnected")
	}
	if preference, _, ok := manager2.containerEngines.state("term-already-gone"); ok || preference != containerEngineAuto {
		t.Fatalf("permanent close should reclaim state even when session is already gone: pref=%q cached=%v", preference, ok)
	}
	if prefs, cache, epochs := engineRegistrySizes(&manager2.containerEngines); prefs != 0 || cache != 0 || epochs != 0 {
		t.Fatalf("forgotten session must not leave records behind: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
	if manager2.containerEngines.cacheIfUnchanged("term-already-gone", containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true}, epoch2) {
		t.Fatal("in-flight probe from the forgotten terminal must not repopulate engine cache")
	}

	// 可重连的普通 Disconnect 必须保留用户明确选择的引擎偏好，只清探测缓存。
	manager3 := NewSSHManager()
	seed(manager3, "term-reconnect")
	if !manager3.Disconnect("term-reconnect") {
		t.Fatal("reconnectable disconnect should succeed")
	}
	if preference, _, ok := manager3.containerEngines.state("term-reconnect"); ok || preference != containerEnginePodman {
		t.Fatalf("reconnectable disconnect should keep explicit preference and clear cache: pref=%q cached=%v", preference, ok)
	}
	if prefs, cache, epochs := engineRegistrySizes(&manager3.containerEngines); prefs != 1 || cache != 0 || epochs != 0 {
		t.Fatalf("reconnectable disconnect should keep only the explicit preference: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
}

// 终端无论以哪种方式关闭，都不能在引擎注册表里留下记录；从未解析过引擎的终端也一样。
func TestEngineRegistryDoesNotAccumulateClosedTerminals(t *testing.T) {
	// register 登记一个终端，并按三种真实使用程度留下记录：
	// 0 从未解析过引擎；1 只做过自动探测（有缓存与世代令牌）；2 显式选择过引擎。
	register := func(manager *SSHManager, id string, usage int) {
		manager.sessions[id] = &SessionData{ConnKey: "conn-" + id}
		if usage == 0 {
			return
		}
		_, _, _, epoch := manager.containerEngines.stateWithEpoch(id)
		if usage == 1 {
			manager.containerEngines.cacheIfUnchanged(id, containerEngineAuto, containerEngine{Kind: containerEngineDocker, Ready: true}, epoch)
			return
		}
		if !manager.containerEngines.commitSelection(id, containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true}, epoch) {
			t.Fatalf("failed to seed engine selection for %q", id)
		}
	}

	const count = 40
	manager := NewSSHManager()
	explicit := 0
	for i := 0; i < count; i++ {
		register(manager, fmt.Sprintf("permanent-%d", i), i%3)
		register(manager, fmt.Sprintf("reconnectable-%d", i), i%3)
		if i%3 == 2 {
			explicit++
		}
	}
	if prefs, cache, epochs := engineRegistrySizes(&manager.containerEngines); prefs == 0 || cache == 0 || epochs == 0 {
		t.Fatalf("the test needs records to reclaim before closing: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
	for i := 0; i < count; i++ {
		if !manager.DisconnectAndForget(fmt.Sprintf("permanent-%d", i)) {
			t.Fatalf("DisconnectAndForget(%q) should succeed", fmt.Sprintf("permanent-%d", i))
		}
		if !manager.Disconnect(fmt.Sprintf("reconnectable-%d", i)) {
			t.Fatalf("Disconnect(%q) should succeed", fmt.Sprintf("reconnectable-%d", i))
		}
	}
	// 可重连的断开只为用户明确选择过引擎的终端保留偏好（重连后沿用），缓存与世代条目都不留。
	if prefs, cache, epochs := engineRegistrySizes(&manager.containerEngines); prefs != explicit || cache != 0 || epochs != 0 {
		t.Fatalf("a reconnectable disconnect keeps explicit preferences only: prefs=%d want %d cache=%d epochs=%d", prefs, explicit, cache, epochs)
	}
	// 同一个 sessionId 之后被永久关闭时，保留的偏好同样要回收。
	for i := 0; i < count; i++ {
		manager.DisconnectAndForget(fmt.Sprintf("reconnectable-%d", i))
	}
	if prefs, cache, epochs := engineRegistrySizes(&manager.containerEngines); prefs != 0 || cache != 0 || epochs != 0 {
		t.Fatalf("closed terminals must not accumulate engine records: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
}

// 关闭整条连接时，关闭名单里已经先行退出（不在 sessions 里）的终端，其引擎偏好同样要回收。
func TestDisconnectConnectionForgetsEngineStateOfExitedTerminals(t *testing.T) {
	handler := func(command string) scriptedSSHReply {
		t.Errorf("closing a connection must not run remote commands: %s", command)
		return scriptedSSHReply{status: 1}
	}
	client, _ := newScriptedSSHClient(t, handler)
	manager := NewSSHManager()
	manager.clients["server"] = &sshClientEntry{Client: client}
	// 根终端已自行退出，只剩子终端与共享连接。
	manager.sessions["child"] = &SessionData{ConnKey: "server", GroupSessionId: "root"}
	manager.connTerminals["server"] = []string{"child"}
	selectEngine := func(id string) {
		_, _, _, epoch := manager.containerEngines.stateWithEpoch(id)
		if !manager.containerEngines.commitSelection(id, containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true}, epoch) {
			t.Fatalf("failed to seed engine selection for %q", id)
		}
	}
	selectEngine("root")
	selectEngine("child")

	manager.DisconnectConnection("root", []string{"root", "child"})

	if prefs, cache, epochs := engineRegistrySizes(&manager.containerEngines); prefs != 0 || cache != 0 || epochs != 0 {
		t.Fatalf("closing the connection must reclaim engine state of every terminal on the close list: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
}

// 探测失败不能让同一会话上并发的另一次探测或选择作废：失败的请求不改动世代令牌，
// 也不能把失败归因成“连接已变更”。
func TestFailedProbeKeepsEpochForConcurrentSelection(t *testing.T) {
	manager, _ := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		return scriptedSSHReply{stderr: "temporary failure\n", status: 1}
	})
	_, _, _, epoch := manager.containerEngines.stateWithEpoch("session-prune")

	result := manager.selectContainerEngine("session-prune", containerEnginePodman)
	if success, _ := result["success"].(bool); success {
		t.Fatalf("selecting an engine must fail while the probe fails: %#v", result)
	}
	if message := toDockerString(result["message"]); !strings.Contains(message, "temporary failure") || strings.Contains(message, "连接已变更") {
		t.Fatalf("a failed probe must be reported as the probe failure, not as a changed connection: %q", message)
	}
	if _, err := manager.resolveContainerEngine("session-prune", false); err == nil {
		t.Fatal("probe should fail")
	}
	if _, _, _, after := manager.containerEngines.stateWithEpoch("session-prune"); after != epoch {
		t.Fatalf("a failed probe must not invalidate the generation token: before=%d after=%d", epoch, after)
	}
	if !manager.containerEngines.commitSelection("session-prune", containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true}, epoch) {
		t.Fatal("a selection that started before the failed probe must still commit")
	}
}

// 命中新鲜的探测缓存不需要探测：会话已经不在了也能用缓存应答，并且不会为它签发世代令牌。
func TestFreshCacheIsServedWithoutMintingEpoch(t *testing.T) {
	manager, _ := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		t.Errorf("a fresh cache hit must not run remote commands: %s", command)
		return scriptedSSHReply{status: 1}
	})
	manager.containerEngines.cacheIfUnchanged("session-prune", containerEngineAuto, containerEngine{Kind: containerEnginePodman, Ready: true, ComposeProbed: true})
	delete(manager.sessions, "session-prune")

	engine, err := manager.resolveContainerEngine("session-prune", false)
	if err != nil || engine.Kind != containerEnginePodman {
		t.Fatalf("fresh cache should be served for an unregistered session: engine=%#v err=%v", engine, err)
	}
	if _, _, epochs := engineRegistrySizes(&manager.containerEngines); epochs != 0 {
		t.Fatalf("a cache hit must not mint a generation token for an unregistered session: epochs=%d", epochs)
	}
}

// 终端换 id 时（MCP 重连、标签页顶替根终端），明确选择的偏好转到新 id；新 id 上恰好已有的
// 缓存与在途探测一并作废，旧 id 不留记录。
func TestContainerEngineRegistryRenameMovesPreference(t *testing.T) {
	var registry containerEngineRegistry
	ready := containerEngine{Kind: containerEnginePodman, Ready: true, ComposeProbed: true}
	_, _, _, oldEpoch := registry.stateWithEpoch("old")
	if !registry.commitSelection("old", containerEnginePodman, ready, oldEpoch) {
		t.Fatal("failed to seed engine selection")
	}
	// 新 id 上已有一段在途的自动探测，持有自己的令牌。
	_, _, _, newEpoch := registry.stateWithEpoch("new")

	registry.rename("old", "new")

	if preference, cached, ok := registry.state("old"); ok || preference != containerEngineAuto {
		t.Fatalf("the retired id must not keep engine state: pref=%q cached=%v ok=%v", preference, cached, ok)
	}
	if preference, cached, ok := registry.state("new"); ok || preference != containerEnginePodman {
		t.Fatalf("the explicit preference must follow the terminal: pref=%q cached=%v ok=%v", preference, cached, ok)
	}
	if registry.cacheIfUnchanged("new", containerEngineAuto, ready, newEpoch) || registry.cacheIfUnchanged("old", containerEnginePodman, ready, oldEpoch) {
		t.Fatal("probes started before the rename must not write back")
	}
	_, _, _, freshEpoch := registry.stateWithEpoch("new")
	if !registry.commitSelection("new", containerEnginePodman, ready, freshEpoch) {
		t.Fatal("the renamed terminal must accept new selections")
	}

	// 旧 id 没有选择过引擎时保留新 id 的偏好：标签页顶替根终端的场景里，新 id 就是根 id，
	// 上面的偏好是根终端自己结束前用户的选择，不能被一个从没选过引擎的标签页清成自动检测。
	_, _, _, thirdEpoch := registry.stateWithEpoch("third")
	if !registry.commitSelection("third", containerEngineDocker, ready, thirdEpoch) {
		t.Fatal("failed to seed engine selection")
	}
	registry.rename("auto-only", "third")
	if preference, cached, ok := registry.state("third"); ok || preference != containerEngineDocker {
		t.Fatalf("a tab that never selected an engine must keep the preference already on the new id: pref=%q cached=%v", preference, cached)
	}
	// 新 id 上的缓存与在途探测仍然作废。
	if registry.cacheIfUnchanged("third", containerEngineDocker, ready, thirdEpoch) {
		t.Fatal("a probe started before the rename must not write back")
	}

	// 旧 id 明确选了“自动检测”：这是用户在那个标签页上的选择，顶替后以它为准。
	_, _, _, autoEpoch := registry.stateWithEpoch("explicit-auto")
	if !registry.commitSelection("explicit-auto", containerEngineAuto, ready, autoEpoch) {
		t.Fatal("failed to seed engine selection")
	}
	registry.rename("explicit-auto", "third")
	if preference, _, _ := registry.state("third"); preference != containerEngineAuto {
		t.Fatalf("an explicit automatic choice must replace the new id's preference: pref=%q", preference)
	}
	registry.rename("third", "third")
	if prefs, cache, epochs := engineRegistrySizes(&registry); prefs != 2 || cache != 1 || epochs != 1 {
		t.Fatalf("renaming an id to itself must be a no-op: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
}

// engine.transfer 是前端在标签页顶替根终端后调用的动作：把 from 指出的旧 id 上的偏好转到
// sessionID；不探测引擎，也不执行远端命令。
func TestDockerOperationEngineTransferMovesPreference(t *testing.T) {
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		t.Errorf("engine.transfer must not run remote commands: %s", command)
		return scriptedSSHReply{status: 1}
	})
	_, _, _, epoch := manager.containerEngines.stateWithEpoch("term-old")
	if !manager.containerEngines.commitSelection("term-old", containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true}, epoch) {
		t.Fatal("failed to seed engine selection")
	}

	result, err := manager.DockerOperation("session-prune", "engine.transfer", map[string]interface{}{"from": "term-old"})
	if err != nil || result["success"] != true {
		t.Fatalf("engine.transfer should succeed: %#v %v", result, err)
	}
	if preference, cached, ok := manager.containerEngines.state("session-prune"); ok || preference != containerEnginePodman {
		t.Fatalf("the preference must move to the new id without the old cache: pref=%q cached=%v", preference, cached)
	}
	if preference, _, ok := manager.containerEngines.state("term-old"); ok || preference != containerEngineAuto {
		t.Fatalf("the retired id must not keep engine state: pref=%q cached=%v", preference, ok)
	}
	if commands := recorder.all(); len(commands) != 0 {
		t.Fatalf("engine.transfer must not run remote commands: %v", commands)
	}

	// 顶替根终端的标签页自己没选过引擎：根 id 上留给重连沿用的选择不能被清成自动检测。
	manager.containerEngines.setPreference("session-prune", containerEngineDocker)
	if result, err := manager.DockerOperation("session-prune", "engine.transfer", map[string]interface{}{"from": "term-auto"}); err != nil || result["success"] != true {
		t.Fatalf("engine.transfer from a tab without a choice should succeed: %#v %v", result, err)
	}
	if preference, _, _ := manager.containerEngines.state("session-prune"); preference != containerEngineDocker {
		t.Fatalf("a tab that never selected an engine must keep the preference on the root id: pref=%q", preference)
	}

	// 目标会话在转移到达前已经关闭：只回收旧 id，不能给已关闭的 id 留下偏好记录。
	manager.containerEngines.setPreference("term-late", containerEnginePodman)
	if result, err := manager.DockerOperation("session-closed", "engine.transfer", map[string]interface{}{"from": "term-late"}); err != nil || result["success"] != true {
		t.Fatalf("a late transfer to a closed session should still clean up: %#v %v", result, err)
	}
	if preference, _, ok := manager.containerEngines.state("term-late"); ok || preference != containerEngineAuto {
		t.Fatalf("the retired id must be reclaimed: pref=%q cached=%v", preference, ok)
	}
	if preference, _, ok := manager.containerEngines.state("session-closed"); ok || preference != containerEngineAuto {
		t.Fatalf("a closed target must not receive a preference: pref=%q cached=%v", preference, ok)
	}

	// 旧终端仍登记着（异常调用/与新重连竞争）：不能把在用会话的状态转走或清掉。
	manager.sessions["term-live"] = &SessionData{ConnKey: "conn-prune"}
	manager.containerEngines.setPreference("term-live", containerEnginePodman)
	if result, err := manager.DockerOperation("session-prune", "engine.transfer", map[string]interface{}{"from": "term-live"}); err != nil || result["success"] != true {
		t.Fatalf("transfer from a live terminal should be ignored: %#v %v", result, err)
	}
	if preference, _, _ := manager.containerEngines.state("term-live"); preference != containerEnginePodman {
		t.Fatalf("a live old terminal must keep its preference: pref=%q", preference)
	}
	if preference, _, _ := manager.containerEngines.state("session-prune"); preference != containerEngineDocker {
		t.Fatalf("target preference must stay unchanged for a live source: pref=%q", preference)
	}

	// 迟到的迁移到达时，目标终端已经开始探测或手动选择：旧终端的偏好只能被回收，
	// 不能覆盖目标上的新选择，也不能作废目标正在进行的探测世代。
	manager.sessions["term-race-old"] = &SessionData{ConnKey: "conn-prune"}
	manager.sessions["term-race-new"] = &SessionData{ConnKey: "conn-prune"}
	manager.containerEngines.setPreference("term-race-old", containerEnginePodman)
	manager.containerEngines.setPreference("term-race-new", containerEngineDocker)
	_, _, _, raceEpoch := manager.containerEngines.stateWithEpoch("term-race-new")
	// 来源已退役，目标仍登记；目标世代非零表示恢复后的终端已先一步开始使用。
	delete(manager.sessions, "term-race-old")
	if result, err := manager.DockerOperation("term-race-new", "engine.transfer", map[string]interface{}{"from": "term-race-old"}); err != nil || result["success"] != true {
		t.Fatalf("a late transfer to an active target should be ignored safely: %#v %v", result, err)
	}
	if preference, _, _ := manager.containerEngines.state("term-race-new"); preference != containerEngineDocker {
		t.Fatalf("a late transfer must not overwrite the target's newer selection: pref=%q", preference)
	}
	if preference, _, ok := manager.containerEngines.state("term-race-old"); ok || preference != containerEngineAuto {
		t.Fatalf("the retired source must still be reclaimed: pref=%q cached=%v", preference, ok)
	}
	if !manager.containerEngines.cacheIfUnchanged("term-race-new", containerEngineDocker, containerEngine{Kind: containerEngineDocker, Ready: true, ComposeProbed: true}, raceEpoch) {
		t.Fatal("a late transfer must not invalidate the target's in-flight probe epoch")
	}

	if result, err := manager.DockerOperation("session-prune", "engine.transfer", nil); err != nil || result["success"] != false {
		t.Fatalf("a missing source id must fail: %#v %v", result, err)
	}
}

// engine.forget 只回收已退役终端 id 的引擎状态：不动仍然登记的会话，也不清所属连接的
// 重连记录——后者是 DisconnectAndForget 的行为，用在“整机断线时子终端恰好结束”的场合
// 会让外部 AI 无法再重连这条连接。
func TestDockerOperationEngineForgetOnlyReclaimsRetiredTerminals(t *testing.T) {
	manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		t.Errorf("engine.forget must not run remote commands: %s", command)
		return scriptedSSHReply{status: 1}
	})
	// 整条连接刚断开、等待重连：记录里有 root 与已退役的 term_a；session-prune 仍登记着。
	manager.recordDisconnectedConn("conn-prune", []string{"root", "term_a"}, "root", "transport")
	manager.containerEngines.setPreference("term_a", containerEnginePodman)
	manager.containerEngines.setPreference("session-prune", containerEnginePodman)

	result, err := manager.DockerOperation("root", "engine.forget", map[string]interface{}{
		"ids": []interface{}{"term_a", "session-prune"},
	})
	if err != nil || result["success"] != true {
		t.Fatalf("engine.forget should succeed: %#v %v", result, err)
	}
	if preference, _, ok := manager.containerEngines.state("term_a"); ok || preference != containerEngineAuto {
		t.Fatalf("the retired id must not keep engine state: pref=%q cached=%v", preference, ok)
	}
	if preference, _, _ := manager.containerEngines.state("session-prune"); preference != containerEnginePodman {
		t.Fatalf("a registered session must keep its engine state: pref=%q", preference)
	}
	if _, ok := manager.LookupDisconnectedSession("root"); !ok {
		t.Fatal("engine.forget must not clear the reconnect record of the connection")
	}
	if commands := recorder.all(); len(commands) != 0 {
		t.Fatalf("engine.forget must not run remote commands: %v", commands)
	}

	if result, err := manager.DockerOperation("root", "engine.forget", map[string]interface{}{"ids": []interface{}{" "}}); err != nil || result["success"] != false {
		t.Fatalf("an empty id list must fail: %#v %v", result, err)
	}
}

// 永久关闭的名单快照之后，终端恰好被可重连的断开路径先行移除：它留下的偏好仍要回收。
func TestPermanentCloseReclaimsPreferenceRemovedAfterSnapshot(t *testing.T) {
	manager := NewSSHManager()
	const id = "term-raced"
	manager.sessions[id] = &SessionData{ConnKey: "conn-raced"}
	expected := manager.sessions[id]
	_, _, _, epoch := manager.containerEngines.stateWithEpoch(id)
	if !manager.containerEngines.commitSelection(id, containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true}, epoch) {
		t.Fatal("failed to seed engine selection")
	}

	// 终端自己结束（可重连的断开）：会话移除，偏好保留。
	if !manager.Disconnect(id) {
		t.Fatal("reconnectable disconnect should succeed")
	}
	if manager.disconnectWithEngineCleanup(id, expected, true) {
		t.Fatal("an already removed session must not report disconnected")
	}
	if prefs, cache, epochs := engineRegistrySizes(&manager.containerEngines); prefs != 0 || cache != 0 || epochs != 0 {
		t.Fatalf("the permanent close must reclaim what the earlier removal kept: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
}

// 关闭整条连接按固定顺序拆终端（根终端在前）：连接与全部终端的引擎状态都要回收，
// 顺序不影响结果。
func TestDisconnectConnectionReclaimsEngineStateOfLiveTerminals(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()
	manager := NewSSHManager()
	manager.clients["server"] = &sshClientEntry{NetConn: clientConn}
	manager.sessions["root"] = &SessionData{ConnKey: "server"}
	manager.sessions["child"] = &SessionData{ConnKey: "server", GroupSessionId: "root"}
	manager.connTerminals["server"] = []string{"child", "root"}
	selectEngine := func(id string) {
		_, _, _, epoch := manager.containerEngines.stateWithEpoch(id)
		if !manager.containerEngines.commitSelection(id, containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true, ComposeProbed: true}, epoch) {
			t.Fatalf("failed to seed engine selection for %q", id)
		}
	}
	selectEngine("root")
	selectEngine("child")

	manager.DisconnectConnection("child", nil)

	if len(manager.sessions) != 0 || len(manager.clients) != 0 || len(manager.connTerminals) != 0 {
		t.Fatalf("closing the connection must tear down the shared connection: sessions=%d clients=%d connTerminals=%d", len(manager.sessions), len(manager.clients), len(manager.connTerminals))
	}
	if prefs, cache, epochs := engineRegistrySizes(&manager.containerEngines); prefs != 0 || cache != 0 || epochs != 0 {
		t.Fatalf("closing the connection must reclaim engine state of every terminal: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
}

// 探测、提交、断开、换 id 并发交错时注册表不能死锁，结束后也不能留下条目。
// （本机没有 gcc 跑不了 -race，这里只能兜住死锁与收尾不变量。）
func TestContainerEngineRegistryConcurrentRenameAndProbe(t *testing.T) {
	var registry containerEngineRegistry
	ids := []string{"a", "b", "c", "d"}
	engine := containerEngine{Kind: containerEnginePodman, Ready: true, ComposeProbed: true}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for worker := 0; worker < 8; worker++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for i := 0; i < 400; i++ {
					old, next := ids[(worker+i)%len(ids)], ids[(worker+i+1)%len(ids)]
					switch i % 6 {
					case 0:
						_, _, _, epoch := registry.stateWithEpoch(old)
						registry.cacheIfUnchanged(old, containerEngineAuto, engine, epoch)
					case 1:
						_, _, _, epoch := registry.stateWithEpoch(old)
						registry.commitSelection(old, containerEngineDocker, engine, epoch)
					case 2:
						registry.rename(old, next)
					case 3:
						registry.forget(old)
					case 4:
						registry.forgetProbe(old)
					default:
						registry.state(old)
					}
				}
			}(worker)
		}
		wg.Wait()
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("registry operations deadlocked")
	}
	for _, id := range ids {
		registry.forget(id)
	}
	if prefs, cache, epochs := engineRegistrySizes(&registry); prefs != 0 || cache != 0 || epochs != 0 {
		t.Fatalf("nothing may survive the final forget: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
}

// 终端关闭瞬间仍在轮询的请求会在读取世代时签发令牌，随后因会话不存在而探测失败；
// 这样的迟到请求不能在注册表里留下记录。
func TestFailedProbeForClosedSessionLeavesNoEngineRecord(t *testing.T) {
	manager, _ := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
		t.Errorf("a closed session must not run remote commands: %s", command)
		return scriptedSSHReply{status: 1}
	})
	if _, err := manager.resolveContainerEngine("session-closed", false); err == nil {
		t.Fatal("resolving the engine of a closed session should fail")
	}
	if result := manager.selectContainerEngine("session-closed", containerEnginePodman); result["success"] != false {
		t.Fatalf("selecting an engine for a closed session should fail: %#v", result)
	}
	if prefs, cache, epochs := engineRegistrySizes(&manager.containerEngines); prefs != 0 || cache != 0 || epochs != 0 {
		t.Fatalf("failed probes for closed sessions must not leave records: prefs=%d cache=%d epochs=%d", prefs, cache, epochs)
	}
}

// 前端重连流程先用同一个 sessionId 拆掉旧连接（DisconnectSSH → Disconnect），再重新拨号：
// 用户明确选择的引擎必须保留，断开前已在途的探测不得覆盖重连后的缓存。
func TestReconnectFlowKeepsEnginePreferenceAndRejectsStaleProbe(t *testing.T) {
	probeOutput := "docker_installed=1\ndocker_ready=1\ndocker_version=27.0.0\ndocker_error=\ndocker_is_podman=0\n" +
		"podman_installed=1\npodman_ready=1\npodman_version=5.3.0\npodman_error=\n"
	handler := func(command string) scriptedSSHReply {
		switch {
		case strings.Contains(command, "compose version"):
			return scriptedSSHReply{stdout: "provider=podman-compose-wrapper\nlist_supported=1\nprobe_uncertain=0\n"}
		case strings.Contains(command, "docker_installed="):
			return scriptedSSHReply{stdout: probeOutput}
		default:
			t.Errorf("unexpected command: %s", command)
			return scriptedSSHReply{status: 1}
		}
	}
	const sessionID = "session-reconnect"
	oldClient, _ := newScriptedSSHClient(t, handler)
	manager := NewSSHManager()
	manager.clients["conn-old"] = &sshClientEntry{Client: oldClient}
	manager.sessions[sessionID] = &SessionData{ConnKey: "conn-old"}
	_, _, _, staleEpoch := manager.containerEngines.stateWithEpoch(sessionID)
	manager.containerEngines.commitSelection(sessionID, containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true, ComposeProbed: true}, staleEpoch)

	if !manager.Disconnect(sessionID) {
		t.Fatal("reconnectable disconnect should succeed")
	}
	if preference, _, cached := manager.containerEngines.state(sessionID); cached || preference != containerEnginePodman {
		t.Fatalf("disconnect before reconnect must keep the explicit preference and drop the cache: pref=%q cached=%v", preference, cached)
	}

	newClient, _ := newScriptedSSHClient(t, handler)
	manager.clients["conn-new"] = &sshClientEntry{Client: newClient}
	manager.sessions[sessionID] = &SessionData{ConnKey: "conn-new"}
	engine, err := manager.resolveContainerEngine(sessionID, false)
	if err != nil {
		t.Fatalf("resolve after reconnect: %v", err)
	}
	if engine.Kind != containerEnginePodman || !engine.Ready {
		t.Fatalf("reconnect must keep the explicit engine preference, got %#v", engine)
	}
	if manager.containerEngines.cacheIfUnchanged(sessionID, containerEnginePodman, containerEngine{Kind: containerEngineDocker, Ready: true}, staleEpoch) {
		t.Fatal("probe started before the reconnect must not overwrite the new cache")
	}
	if _, cached, _ := manager.containerEngines.state(sessionID); cached.Kind != containerEnginePodman {
		t.Fatalf("stale probe must not replace the cached engine: %#v", cached)
	}
}

func TestDockerErrorCodeRecognizesPodman(t *testing.T) {
	cases := []struct {
		output string
		err    error
		want   string
	}{
		{"/bin/sh: podman: not found", errors.New("exit status 127"), "DOCKER_UNAVAILABLE"},
		{"podman-compose: command not found", errors.New("exit status 127"), "DOCKER_COMPOSE_UNAVAILABLE"},
		{"Error: looking up compose provider failed", errors.New("exit status 125"), "DOCKER_COMPOSE_UNAVAILABLE"},
		{"Error: network appnet is being used", errors.New("exit status 2"), "DOCKER_NETWORK_IN_USE"},
		{"Error: image used by 7617678b3f5c: image is in use by a container: consider listing external containers and force-removing image", errors.New("exit status 2"), "DOCKER_IMAGE_IN_USE"},
		{"", errors.New("Process exited with status 2: Error: image used by 7617678b3f5c1de24aa02c96c2451a08bc0c174f0506051498d96eb8bd0a418f: image is in use by a container: consider listing external containers and force-removing image"), "DOCKER_IMAGE_IN_USE"},
		{"time=\"...\" level=error msg=\"Unable to connect to Podman socket\"", errors.New("exit status 125"), "DOCKER_DAEMON_UNAVAILABLE"},
		{"permission denied while trying to connect to the Podman socket", errors.New("exit status 125"), "DOCKER_PERMISSION_DENIED"},
	}
	for _, tc := range cases {
		if got := dockerErrorCode(tc.output, tc.err); got != tc.want {
			t.Fatalf("dockerErrorCode(%q, %v) = %q, want %q", tc.output, tc.err, got, tc.want)
		}
	}
}
