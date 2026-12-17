package sshmanager

import (
	"errors"
	"reflect"
	"strings"
	"testing"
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
    image: registry.example.com/team/api:${TAG}
`
	images, err := podmanComposeImagesFromConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"docker.io/library/nginx:1.25", "registry.example.com/team/api:${TAG}"}
	if !reflect.DeepEqual(images, want) {
		t.Fatalf("compose images = %#v, want %#v", images, want)
	}
	if _, err := podmanComposeImagesFromConfig("not: [valid"); err == nil {
		t.Fatal("invalid YAML should fail")
	}
	if _, err := podmanComposeImagesFromConfig("services: {}\n"); err == nil {
		t.Fatal("empty services should fail")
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
	registry.forget("s1")
	if preference, _, ok := registry.state("s1"); ok || preference != containerEngineAuto {
		t.Fatalf("forget should clear state: %q %v", preference, ok)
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
	if got := strings.Join(podmanVolumePruneArgs(), " "); got != "volume prune --force --filter anonymous=true" {
		t.Fatalf("unsafe podman volume prune args: %s", got)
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
