package sshmanager

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	containerEngineAuto   = "auto"
	containerEngineDocker = "docker"
	containerEnginePodman = "podman"

	containerComposeDocker               = "docker-compose"
	containerComposePodmanWrapper        = "podman-compose-wrapper"
	containerComposePodmanWrapperPodman  = "podman-compose-wrapper-podman"
	containerComposePodmanWrapperLegacy  = "podman-compose-wrapper-legacy"
	containerComposePodmanStandalone     = "podman-compose"
	containerRegistrySettingsUnsupported = "CONTAINER_REGISTRY_SETTINGS_UNSUPPORTED"
	containerUpdateUnsupported           = "CONTAINER_UPDATE_UNSUPPORTED"
)

// containerEngineProbe 是一次远端探测的原始结果。
// DockerInstalled/DockerReady 与 PodmanInstalled/PodmanReady 分开保存，
// 自动模式可据此在 Docker CLI 存在但 daemon 不可用时回退到 Podman。
type containerEngineProbe struct {
	DockerInstalled bool
	DockerReady     bool
	DockerVersion   string
	DockerError     string
	DockerIsPodman  bool

	PodmanInstalled bool
	PodmanReady     bool
	PodmanVersion   string
	PodmanError     string
}

// containerEngine 是当前会话选中的容器引擎。
// ComposeKind 为空表示未安装可用的 Compose provider。
type containerEngine struct {
	Kind                 string
	Binary               string
	Version              string
	Ready                bool
	Error                string
	ComposeKind          string
	ComposeListSupported bool
	Probe                containerEngineProbe
	DetectedAt           time.Time
}

func (e containerEngine) binaryName() string {
	if e.Kind == containerEnginePodman {
		return "podman"
	}
	return "docker"
}

func (e containerEngine) command(args []string) string {
	return buildContainerEngineCommand(e.binaryName(), args)
}

func (e containerEngine) composePrefix() string {
	switch e.ComposeKind {
	case containerComposePodmanWrapper, containerComposePodmanWrapperPodman, containerComposePodmanWrapperLegacy:
		return "podman compose"
	case containerComposePodmanStandalone:
		return "podman-compose"
	default:
		return e.binaryName() + " compose"
	}
}

func (e containerEngine) composeListSupported() bool {
	return e.ComposeKind != "" && e.ComposeListSupported
}

func (e containerEngine) composeUsesPodmanCompose() bool {
	return e.ComposeKind == containerComposePodmanStandalone || e.ComposeKind == containerComposePodmanWrapperPodman
}

func (e containerEngine) displayName() string {
	if e.Kind == containerEnginePodman {
		return "Podman"
	}
	return "Docker"
}

func buildContainerEngineCommand(binary string, args []string) string {
	parts := make([]string, 0, len(args)+2)
	parts = append(parts, "LC_ALL=C", binary)
	for _, arg := range args {
		parts = append(parts, shellQuotePath(arg))
	}
	return strings.Join(parts, " ")
}

// containerEngineProbeScript 同时检查 docker/podman 是否存在且可用。
// 先用 Docker 的 .ServerVersion 探测；失败时再用 Podman 的
// .Version.Version/.Host.Arch 探测 docker 命令，用于识别 podman-docker
// 兼容脚本并切到原生 podman CLI，避免用 Docker 格式操作 Podman。
const containerEngineProbeScript = `probe_limit() {
  if command -v timeout >/dev/null 2>&1; then timeout 5 "$@"; else "$@"; fi
}
docker_installed=0
docker_ready=0
docker_version=''
docker_error=''
docker_is_podman=0
if command -v docker >/dev/null 2>&1; then
  docker_installed=1
  docker_out=$(probe_limit docker info --format '{{.ServerVersion}}' 2>/dev/null)
  if [ $? -eq 0 ]; then
    docker_version=$(printf '%s' "$docker_out" | head -n 1 | tr -d '\r\n')
    docker_ready=1
  else
    docker_out=$(probe_limit docker info --format '{{.Version.Version}}|{{.Host.Arch}}' 2>&1)
    if [ $? -eq 0 ] && [ -n "$docker_out" ]; then
      docker_is_podman=1
      docker_version=${docker_out%%|*}
      docker_version=$(printf '%s' "$docker_version" | tr -d '\r\n')
      docker_ready=1
      docker_error=''
    else
      docker_error=$(printf '%s' "$docker_out" | tr '\r\n' '  ')
    fi
  fi
fi
podman_installed=0
podman_ready=0
podman_version=''
podman_error=''
if command -v podman >/dev/null 2>&1; then
  podman_installed=1
  podman_out=$(probe_limit podman info --format '{{.Version.Version}}' 2>/dev/null)
  if [ $? -eq 0 ]; then
    podman_version=$(printf '%s' "$podman_out" | head -n 1 | tr -d '\r\n')
    podman_ready=1
  else
    podman_error=$(probe_limit podman info --format '{{.Version.Version}}' 2>&1 | tr '\r\n' '  ')
  fi
fi
printf 'docker_installed=%s\ndocker_ready=%s\ndocker_version=%s\ndocker_error=%s\ndocker_is_podman=%s\npodman_installed=%s\npodman_ready=%s\npodman_version=%s\npodman_error=%s\n' "$docker_installed" "$docker_ready" "$docker_version" "$docker_error" "$docker_is_podman" "$podman_installed" "$podman_ready" "$podman_version" "$podman_error"`

func normalizeContainerEnginePreference(value string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	switch trimmed {
	case "", containerEngineAuto:
		return containerEngineAuto, nil
	case containerEngineDocker, containerEnginePodman:
		return trimmed, nil
	default:
		return "", fmt.Errorf("不支持的容器引擎选项: %s", value)
	}
}

func truncateContainerEngineError(value string) string {
	trimmed := strings.TrimSpace(value)
	if runes := []rune(trimmed); len(runes) > 500 {
		return string(runes[:500])
	}
	return trimmed
}

func parseContainerEngineProbe(output string) containerEngineProbe {
	values := make(map[string]string)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = value
	}
	flag := func(key string) bool { return strings.TrimSpace(values[key]) == "1" }
	return containerEngineProbe{
		DockerInstalled: flag("docker_installed"),
		DockerReady:     flag("docker_ready"),
		DockerVersion:   strings.TrimSpace(values["docker_version"]),
		DockerError:     truncateContainerEngineError(values["docker_error"]),
		DockerIsPodman:  flag("docker_is_podman"),
		PodmanInstalled: flag("podman_installed"),
		PodmanReady:     flag("podman_ready"),
		PodmanVersion:   strings.TrimSpace(values["podman_version"]),
		PodmanError:     truncateContainerEngineError(values["podman_error"]),
	}
}

// selectContainerEngineFromProbe 按用户偏好决定本次使用的 CLI。
// auto 优先可用 Docker；若 docker 实际是 podman-docker 兼容脚本且原生
// podman 可用，则选择 Podman，保证后续 JSON/模板解析使用 Podman 语义。
func selectContainerEngineFromProbe(probe containerEngineProbe, preference string) containerEngine {
	dockerShimIsPodman := probe.DockerReady && probe.DockerIsPodman && probe.PodmanReady
	kind := containerEngineDocker
	switch preference {
	case containerEnginePodman:
		kind = containerEnginePodman
	case containerEngineDocker:
		if dockerShimIsPodman {
			kind = containerEnginePodman
		}
	default:
		switch {
		case probe.DockerReady && !dockerShimIsPodman:
			kind = containerEngineDocker
		case probe.PodmanReady:
			kind = containerEnginePodman
		case probe.DockerInstalled:
			kind = containerEngineDocker
		case probe.PodmanInstalled:
			kind = containerEnginePodman
		}
	}

	engine := containerEngine{
		Kind:       kind,
		Binary:     kind,
		Probe:      probe,
		DetectedAt: time.Now(),
	}
	if kind == containerEnginePodman {
		engine.Ready = probe.PodmanReady
		engine.Version = probe.PodmanVersion
		if !engine.Ready {
			engine.Error = probe.PodmanError
			if engine.Error == "" {
				if probe.PodmanInstalled {
					engine.Error = "Podman 当前不可用"
				} else {
					engine.Error = "未检测到 Podman"
				}
			}
		}
		return engine
	}

	engine.Ready = probe.DockerReady
	engine.Version = probe.DockerVersion
	if !engine.Ready {
		engine.Error = probe.DockerError
		if engine.Error == "" {
			if probe.DockerInstalled {
				engine.Error = "Docker 当前不可用"
			} else {
				engine.Error = "未检测到 Docker 或 Podman"
			}
		}
	}
	return engine
}

func containerEngineComposeProbeScript(kind string) string {
	if kind == containerEnginePodman {
		return `probe_limit() {
  if command -v timeout >/dev/null 2>&1; then timeout 10 "$@"; else "$@"; fi
}
provider=''
list_supported=0
if command -v podman >/dev/null 2>&1; then
  compose_version=$(probe_limit podman compose version 2>/dev/null)
  if [ $? -eq 0 ] && [ -n "$compose_version" ]; then
    provider='` + containerComposePodmanWrapper + `'
    case "$compose_version" in
      *"podman-compose version"*) provider='` + containerComposePodmanWrapperPodman + `' ;;
      *"Docker Compose version"*) provider='` + containerComposePodmanWrapper + `' ;;
      *"docker-compose version"*) provider='` + containerComposePodmanWrapperLegacy + `' ;;
    esac
    if probe_limit podman compose ls --help >/dev/null 2>&1; then
      list_supported=1
    fi
  elif command -v podman-compose >/dev/null 2>&1; then
    provider='` + containerComposePodmanStandalone + `'
  fi
fi
printf 'provider=%s\nlist_supported=%s\n' "$provider" "$list_supported"`
	}
	return `probe_limit() {
  if command -v timeout >/dev/null 2>&1; then timeout 10 "$@"; else "$@"; fi
}
provider=''
list_supported=0
if command -v docker >/dev/null 2>&1 && probe_limit docker compose version >/dev/null 2>&1; then
  provider='` + containerComposeDocker + `'
  list_supported=1
fi
printf 'provider=%s\nlist_supported=%s\n' "$provider" "$list_supported"`
}

func parseContainerEngineComposeProbe(output string) (string, bool) {
	provider := ""
	listSupported := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "provider":
			provider = strings.TrimSpace(value)
		case "list_supported":
			listSupported = strings.TrimSpace(value) == "1"
		}
	}
	return provider, listSupported
}

// containerEngineRegistry 保存每个会话的引擎偏好与探测缓存。
// 零值可直接使用，避免测试中手工构造 SSHManager 时漏初始化 map。
type containerEngineRegistry struct {
	mu    sync.Mutex
	prefs map[string]string
	cache map[string]containerEngine
}

func (r *containerEngineRegistry) state(sessionID string) (string, containerEngine, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	preference := containerEngineAuto
	if r.prefs != nil {
		if stored, ok := r.prefs[sessionID]; ok {
			preference = stored
		}
	}
	if r.cache != nil {
		if engine, ok := r.cache[sessionID]; ok {
			return preference, engine, true
		}
	}
	return preference, containerEngine{}, false
}

func (r *containerEngineRegistry) setPreference(sessionID string, preference string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prefs == nil {
		r.prefs = make(map[string]string)
	}
	r.prefs[sessionID] = preference
	if r.cache != nil {
		delete(r.cache, sessionID)
	}
}

func (r *containerEngineRegistry) cacheIfUnchanged(sessionID string, preference string, engine containerEngine) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := containerEngineAuto
	if r.prefs != nil {
		if stored, ok := r.prefs[sessionID]; ok {
			current = stored
		}
	}
	if current != preference {
		return false
	}
	if r.cache == nil {
		r.cache = make(map[string]containerEngine)
	}
	r.cache[sessionID] = engine
	return true
}

func (r *containerEngineRegistry) forget(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prefs != nil {
		delete(r.prefs, sessionID)
	}
	if r.cache != nil {
		delete(r.cache, sessionID)
	}
}

func (m *SSHManager) detectContainerEngine(sessionID string, preference string) (containerEngine, error) {
	output, err := m.runDockerShell(sessionID, containerEngineProbeScript, dockerListTimeout)
	if err != nil {
		return containerEngine{}, fmt.Errorf("%s: %w", dockerErrorMessage(output, err), err)
	}
	engine := selectContainerEngineFromProbe(parseContainerEngineProbe(output), preference)
	if engine.Ready {
		composeOutput, composeErr := m.runDockerShell(sessionID, containerEngineComposeProbeScript(engine.Kind), dockerListTimeout)
		if composeErr == nil {
			engine.ComposeKind, engine.ComposeListSupported = parseContainerEngineComposeProbe(composeOutput)
		}
	}
	return engine, nil
}

// resolveContainerEngine 返回会话当前使用的引擎。自动探测结果会缓存到
// 连接关闭或用户重新选择引擎；refresh=true 会强制重新探测。
func (m *SSHManager) resolveContainerEngine(sessionID string, refresh bool) (containerEngine, error) {
	for attempt := 0; attempt < 3; attempt++ {
		preference, cached, ok := m.containerEngines.state(sessionID)
		if !refresh && ok {
			return cached, nil
		}
		engine, err := m.detectContainerEngine(sessionID, preference)
		if err != nil {
			return containerEngine{}, err
		}
		if m.containerEngines.cacheIfUnchanged(sessionID, preference, engine) {
			return engine, nil
		}
		// 探测期间用户切换了偏好：丢弃旧结果，按新偏好重新探测。
		refresh = true
	}
	preference, _, _ := m.containerEngines.state(sessionID)
	return m.detectContainerEngine(sessionID, preference)
}

func (m *SSHManager) containerEngine(sessionID string) (containerEngine, error) {
	return m.resolveContainerEngine(sessionID, false)
}

func containerEngineInfoPayload(preference string, engine containerEngine) map[string]interface{} {
	payload := dockerResult(true, "", "", false)
	payload["preference"] = preference
	payload["engine"] = engine.Kind
	payload["engineName"] = engine.displayName()
	payload["available"] = engine.Ready
	payload["version"] = engine.Version
	payload["engineError"] = engine.Error
	payload["composeAvailable"] = engine.ComposeKind != ""
	payload["composeProvider"] = engine.ComposeKind
	payload["composeListSupported"] = engine.composeListSupported()
	payload["supportsRegistrySettings"] = engine.Kind == containerEngineDocker
	payload["supportsContainerUpdate"] = engine.Kind == containerEngineDocker
	payload["dockerInstalled"] = engine.Probe.DockerInstalled
	payload["dockerReady"] = engine.Probe.DockerReady
	payload["dockerVersion"] = engine.Probe.DockerVersion
	payload["dockerError"] = engine.Probe.DockerError
	payload["dockerIsPodman"] = engine.Probe.DockerIsPodman
	payload["podmanInstalled"] = engine.Probe.PodmanInstalled
	payload["podmanReady"] = engine.Probe.PodmanReady
	payload["podmanVersion"] = engine.Probe.PodmanVersion
	payload["podmanError"] = engine.Probe.PodmanError
	return payload
}

// containerEngineInfo 强制重新探测并返回前端需要的引擎信息。
func (m *SSHManager) containerEngineInfo(sessionID string) map[string]interface{} {
	engine, err := m.resolveContainerEngine(sessionID, true)
	if err != nil {
		result := dockerResult(false, dockerErrorCode("", err), dockerErrorMessage("", err), isChannelOpenUnavailableError(err))
		preference, cached, hasCached := m.containerEngines.state(sessionID)
		result["preference"] = preference
		if hasCached {
			// 保留上次已知引擎类型，避免探测暂时失败时前端把 Podman 错当成
			// Docker 生成 docker exec 等命令；success=false 仍会展示不可用状态。
			result["engine"] = cached.Kind
			result["engineName"] = cached.displayName()
			result["version"] = cached.Version
		}
		return result
	}
	preference, _, _ := m.containerEngines.state(sessionID)
	return containerEngineInfoPayload(preference, engine)
}

// selectContainerEngine 保存 auto/docker/podman 偏好并立即重新探测。
func (m *SSHManager) selectContainerEngine(sessionID string, requested string) map[string]interface{} {
	preference, err := normalizeContainerEnginePreference(requested)
	if err != nil {
		return dockerFailure(err)
	}
	engine, probeErr := m.detectContainerEngine(sessionID, preference)
	if probeErr != nil {
		// 探测命令本身失败（例如 SSH 通道异常）时不提交新偏好，避免界面仍显示
		// 旧选项而后端已悄悄切走。引擎不存在/不可用的探测结果仍按成功返回，
		// 由前端展示 available=false 和具体 engineError。
		return dockerResult(false, dockerErrorCode("", probeErr), dockerErrorMessage("", probeErr), isChannelOpenUnavailableError(probeErr))
	}
	m.containerEngines.setPreference(sessionID, preference)
	if !m.containerEngines.cacheIfUnchanged(sessionID, preference, engine) {
		return m.containerEngineInfo(sessionID)
	}
	return containerEngineInfoPayload(preference, engine)
}
