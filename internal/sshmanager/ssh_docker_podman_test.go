package sshmanager

import (
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"strings"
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
		// 同一限定镜像只要还有一个无 build 的消费者，拉取失败也不能跳过。
		{Image: "registry.example.com/team/shared:dev"},
		{Image: "registry.example.com/team/web:dev", PullFailureOptional: true},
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
	// 模拟旧连接在断开前已拿到 epoch，探测在锁外挂起；断开清缓存并递增 epoch。
	registry.forgetProbe("s1")
	if registry.cacheIfUnchanged("s1", containerEngineAuto, oldEngine, epoch) {
		t.Fatal("in-flight probe from the old connection must not repopulate cache")
	}
	if registry.commitSelection("s1", containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true}, epoch) {
		t.Fatal("stale engine selection must not overwrite state after disconnect")
	}
	preference, _, cached, newEpoch := registry.stateWithEpoch("s1")
	if cached || preference != containerEngineAuto || newEpoch == epoch {
		t.Fatalf("disconnect should clear cache and bump epoch: pref=%q cached=%v old=%d new=%d", preference, cached, epoch, newEpoch)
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

	t.Run("managed directory already moved to trash", func(t *testing.T) {
		dir := managedRoot + "/demo"
		manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("demo", dir, "docker-compose.yml", 0, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
			case strings.Contains(command, " down"):
				// 远端守卫发现目录已不存在：不执行 cd/down，输出目录消失标记并成功返回。
				return scriptedSSHReply{stdout: dockerComposeTrashDirGoneMarker}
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

	t.Run("custom project config already deleted and record cleanup failed", func(t *testing.T) {
		manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
			switch {
			case strings.Contains(command, "base64 < \"$f\""):
				return scriptedSSHReply{stdout: recordLine("ext", "/srv/ext", "compose.yaml", 1, 0)}
			case strings.Contains(command, "pwd -P") && strings.Contains(command, ".lumeterm/docker/compose"):
				return scriptedSSHReply{stdout: managedRoot + "\n"}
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
			t.Fatalf("custom residual record should be cleaned without re-running down: %#v", result)
		}
		for _, command := range recorder.all() {
			if strings.Contains(command, " down") {
				t.Fatalf("down must not run when the custom record's config file is already gone: %s", command)
			}
		}
	})

	t.Run("normal down failure still keeps project files", func(t *testing.T) {
		dir := "$HOME/.lumeterm/docker/compose/demo"
		manager, recorder := newPodmanPruneTestManager(t, func(command string) scriptedSSHReply {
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

func TestPermanentTerminalCloseReclaimsContainerEngineState(t *testing.T) {
	seed := func(manager *SSHManager, sessionID string) uint64 {
		manager.sessions[sessionID] = &SessionData{ConnKey: "conn-gone"}
		manager.containerEngines.setPreference(sessionID, containerEnginePodman)
		if !manager.containerEngines.cacheIfUnchanged(sessionID, containerEnginePodman, containerEngine{Kind: containerEnginePodman, Ready: true, ComposeProbed: true}) {
			t.Fatal("failed to seed engine cache")
		}
		_, _, _, epoch := manager.containerEngines.stateWithEpoch(sessionID)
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
	_, _, _, newEpoch := manager.containerEngines.stateWithEpoch("term-permanent")
	if newEpoch <= epoch {
		t.Fatalf("permanent close must advance epoch so stale probes stay invalid: old=%d new=%d", epoch, newEpoch)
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
	if _, _, _, goneEpoch := manager2.containerEngines.stateWithEpoch("term-already-gone"); goneEpoch <= epoch2 {
		t.Fatalf("forgotten session epoch must advance: old=%d new=%d", epoch2, goneEpoch)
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
