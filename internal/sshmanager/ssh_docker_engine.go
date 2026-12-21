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

	// Compose 探测瞬时失败后，避免每个容器操作都重复触发整套引擎探测。
	// 缓存里的 Compose 结论超过这个间隔后才在普通操作中重试；显式刷新不受限。
	composeProbeRetryInterval = 30 * time.Second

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
	// ComposeProbed 表示本次探测拿到了 Compose 探测命令的确定结果。传输失败时
	// 保持 false，避免把“探测失败”永久缓存成“没有 Compose”。
	ComposeProbed bool
	Probe         containerEngineProbe
	DetectedAt    time.Time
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
    docker_line=$(printf '%s\n' "$docker_out" | grep -E '^[0-9]+\.[0-9]+[^|]*\|' | tail -n 1)
    if [ -n "$docker_line" ]; then
      docker_is_podman=1
      docker_version=${docker_line%%|*}
      docker_version=$(printf '%s' "$docker_version" | tr -d '\r\n')
      docker_ready=1
      docker_error=''
    else
      docker_error=$(printf '%s' "$docker_out" | tr '\r\n' '  ')
    fi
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
  podman_out=$(probe_limit podman info --format '{{.Version.Version}}' 2>&1)
  if [ $? -eq 0 ]; then
    podman_version=$(printf '%s\n' "$podman_out" | grep -E '^[0-9]+\.[0-9]+' | tail -n 1 | tr -d '\r\n')
    if [ -n "$podman_version" ]; then
      podman_ready=1
    else
      podman_error=$(printf '%s' "$podman_out" | tr '\r\n' '  ')
    fi
  else
    podman_error=$(printf '%s' "$podman_out" | tr '\r\n' '  ')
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

// expectedContainerEngineFromParams 读取前端发起变更操作时携带的期望引擎。
// 旧调用方没有携带该字段时保持兼容，由后端在执行开始时解析一次并锁定。
func expectedContainerEngineFromParams(params map[string]interface{}) (string, error) {
	expected := strings.ToLower(strings.TrimSpace(dockerParamString(params, "expectedEngine")))
	switch expected {
	case "":
		return "", nil
	case containerEngineDocker, containerEnginePodman:
		return expected, nil
	default:
		return "", fmt.Errorf("期望的容器引擎参数非法: %s", expected)
	}
}

func validateExpectedContainerEngine(engine containerEngine, params map[string]interface{}) error {
	expected, err := expectedContainerEngineFromParams(params)
	if err != nil {
		return err
	}
	if expected == "" || engine.Kind == expected {
		return nil
	}
	expectedName := "Docker"
	if expected == containerEnginePodman {
		expectedName = "Podman"
	}
	return fmt.Errorf("容器引擎已切换：该操作来自 %s，当前引擎为 %s，已取消执行", expectedName, engine.displayName())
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
probe_timed_out() {
  [ "$1" = "124" ] || [ "$1" = "137" ] || [ "$1" = "143" ]
}
provider=''
list_supported=0
probe_uncertain=0
if command -v podman >/dev/null 2>&1; then
  compose_version=$(probe_limit podman compose version 2>/dev/null)
  compose_rc=$?
  if [ $compose_rc -eq 0 ] && [ -n "$compose_version" ]; then
    provider='` + containerComposePodmanWrapper + `'
    case "$compose_version" in
      *"podman-compose version"*) provider='` + containerComposePodmanWrapperPodman + `' ;;
      *"Docker Compose version"*) provider='` + containerComposePodmanWrapper + `' ;;
      *"docker-compose version"*) provider='` + containerComposePodmanWrapperLegacy + `' ;;
    esac
    probe_limit podman compose ls --help >/dev/null 2>&1
    ls_rc=$?
    if [ $ls_rc -eq 0 ]; then
      list_supported=1
    elif probe_timed_out $ls_rc; then
      probe_uncertain=1
    fi
  elif probe_timed_out $compose_rc; then
    probe_uncertain=1
    if command -v podman-compose >/dev/null 2>&1; then
      provider='` + containerComposePodmanStandalone + `'
    fi
  elif command -v podman-compose >/dev/null 2>&1; then
    provider='` + containerComposePodmanStandalone + `'
  fi
fi
printf 'provider=%s\nlist_supported=%s\nprobe_uncertain=%s\n' "$provider" "$list_supported" "$probe_uncertain"`
	}
	return `probe_limit() {
  if command -v timeout >/dev/null 2>&1; then timeout 10 "$@"; else "$@"; fi
}
probe_timed_out() {
  [ "$1" = "124" ] || [ "$1" = "137" ] || [ "$1" = "143" ]
}
provider=''
list_supported=0
probe_uncertain=0
if command -v docker >/dev/null 2>&1; then
  probe_limit docker compose version >/dev/null 2>&1
  compose_rc=$?
  if [ $compose_rc -eq 0 ]; then
    provider='` + containerComposeDocker + `'
    list_supported=1
  elif probe_timed_out $compose_rc; then
    probe_uncertain=1
  fi
fi
printf 'provider=%s\nlist_supported=%s\nprobe_uncertain=%s\n' "$provider" "$list_supported" "$probe_uncertain"`
}

func parseContainerEngineComposeProbe(output string) (string, bool) {
	provider, listSupported, _ := parseContainerEngineComposeProbeState(output)
	return provider, listSupported
}

func parseContainerEngineComposeProbeState(output string) (string, bool, bool) {
	provider := ""
	listSupported := false
	uncertain := false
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
		case "probe_uncertain":
			uncertain = strings.TrimSpace(value) == "1"
		}
	}
	return provider, listSupported, uncertain
}

// containerEngineRegistry 保存每个会话的引擎偏好与探测缓存。
// 零值可直接使用，避免测试中手工构造 SSHManager 时漏初始化 map。
type containerEngineRegistry struct {
	mu     sync.Mutex
	prefs  map[string]string
	cache  map[string]containerEngine
	epochs map[string]uint64
	// epochSeq 是全局单调递增的世代计数，发出的世代令牌（≥1）在进程内不会重复。
	epochSeq uint64
}

// 世代（epoch）用于丢弃过期的探测结果：探测在锁外执行，仅比较 preference 不足以
// 阻止旧连接或旧探测的在途结果写回缓存，缓存提交必须同时校验读取时拿到的世代。
//
// 令牌取自全局计数，而不是每个会话各自从 0 累加，因此条目可以直接删除来表达“此前
// 发出的令牌全部作废”：删除后读取到 0，而任何在途探测持有的令牌都 ≥1，不可能重新
// 匹配（把计数复位到 0 做不到这一点）。条目只在首次读取时签发，断开或永久关闭时
// 删除；签发之前会先在同一把锁内确认会话仍然登记（见 engineStateWithEpoch），所以
// 从未解析过引擎或已经关闭的会话都不会留下记录，注册表不会随终端数量累积。
func (r *containerEngineRegistry) epochLocked(sessionID string) uint64 {
	if r.epochs == nil {
		return 0
	}
	return r.epochs[sessionID]
}

// issueEpochLocked 为会话签发一个全新的世代令牌，此前发出的令牌全部作废。
func (r *containerEngineRegistry) issueEpochLocked(sessionID string) uint64 {
	if r.epochs == nil {
		r.epochs = make(map[string]uint64)
	}
	r.epochSeq++
	r.epochs[sessionID] = r.epochSeq
	return r.epochSeq
}

// stateWithEpoch 返回偏好、缓存与当前世代令牌；尚未签发过令牌的会话在此签发。
// 只有随后可能写回缓存的探测流程应该调用它。
func (r *containerEngineRegistry) stateWithEpoch(sessionID string) (string, containerEngine, bool, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	preference, engine, ok := r.stateLocked(sessionID)
	// 首次读取时签发令牌；之后的读取沿用同一个，直到偏好切换、断开或永久关闭使其作废。
	epoch := r.epochLocked(sessionID)
	if epoch == 0 {
		epoch = r.issueEpochLocked(sessionID)
	}
	return preference, engine, ok, epoch
}

// state 只读取偏好与缓存，不签发世代令牌，不会为已关闭的会话留下记录。
func (r *containerEngineRegistry) state(sessionID string) (string, containerEngine, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	preference, engine, ok := r.stateLocked(sessionID)
	return preference, engine, ok
}

// hasActiveState 报告终端在最近一次断开清理之后是否已经被读取用于探测或提交过选择。
// 可重连断开只回收缓存与世代、保留偏好；因此仅剩偏好的根终端仍可接收顶替标签页的
// 偏好迁移，而已经恢复探测或在途手动切换的目标终端不能被迟到的迁移覆盖。
func (r *containerEngineRegistry) hasActiveState(sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cache != nil {
		if _, ok := r.cache[sessionID]; ok {
			return true
		}
	}
	return r.epochLocked(sessionID) != 0
}

func (r *containerEngineRegistry) stateLocked(sessionID string) (string, containerEngine, bool) {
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

func (r *containerEngineRegistry) cacheIfUnchanged(sessionID string, preference string, engine containerEngine, expectedEpoch ...uint64) bool {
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
	if len(expectedEpoch) > 0 && r.epochLocked(sessionID) != expectedEpoch[0] {
		return false
	}
	if r.cache == nil {
		r.cache = make(map[string]containerEngine)
	}
	r.cache[sessionID] = engine
	return true
}

// commitSelection 原子提交手动选择的偏好与探测结果；如果探测期间连接已断开
// （epoch 变化），丢弃这次选择，不能让旧连接的偏好重新出现在注册表里。
func (r *containerEngineRegistry) commitSelection(sessionID string, preference string, engine containerEngine, expectedEpoch uint64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.epochLocked(sessionID) != expectedEpoch {
		return false
	}
	if r.prefs == nil {
		r.prefs = make(map[string]string)
	}
	if r.cache == nil {
		r.cache = make(map[string]containerEngine)
	}
	r.prefs[sessionID] = preference
	r.cache[sessionID] = engine
	r.issueEpochLocked(sessionID)
	return true
}

// forget 永久关闭：回收偏好、缓存与世代条目。删除条目即让在途探测的令牌作废，
// 不必为已关闭的 sessionId 保留递增到更大值的记录。
func (r *containerEngineRegistry) forget(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prefs != nil {
		delete(r.prefs, sessionID)
	}
	if r.cache != nil {
		delete(r.cache, sessionID)
	}
	delete(r.epochs, sessionID)
}

// forgetProbe 只清掉探测缓存，保留用户明确选择的引擎偏好。
// 用于可重连的断开：同一 sessionId 重连后仍按原偏好重新探测，而不会回到 auto。
// 世代条目一并删除：在途探测持有的令牌 ≥1，对不上删除后的 0，同样会作废。
func (r *containerEngineRegistry) forgetProbe(sessionID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cache != nil {
		delete(r.cache, sessionID)
	}
	delete(r.epochs, sessionID)
}

// rename 把 oldID 上明确选择的引擎偏好转到 newID，并回收 oldID 的全部记录。终端以新的
// id 重开时调用（例如 MCP 重连为子终端生成新 id，或前端重连后把标签页重映射到根 id）：
// 用户选择的引擎跟着标签页走，不回到 auto，旧 id 也不会留下无人回收的记录。
//
// oldID 有明确选择时它取代 newID 上原有的偏好；oldID 没有选择过时保留 newID 的偏好——
// 标签页顶替根终端时 newID 就是根 id，上面的偏好是根终端自己结束前用户的选择，顶替过来
// 的标签页沿用它。两个 id 的缓存与世代一并作废，在途探测的结果因此写不回来。
func (r *containerEngineRegistry) rename(oldID, newID string) {
	if oldID == newID {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// 新 id 上恰好已有在途探测时不能与之交错：先让它的令牌失效，再改偏好。
	delete(r.epochs, newID)
	if r.cache != nil {
		delete(r.cache, newID)
	}
	transfer, selected := containerEngineAuto, false
	if r.prefs != nil {
		if stored, ok := r.prefs[oldID]; ok {
			transfer, selected = stored, true
		}
		delete(r.prefs, oldID)
	}
	if r.cache != nil {
		delete(r.cache, oldID)
	}
	delete(r.epochs, oldID)
	if !selected {
		return
	}
	if r.prefs == nil {
		r.prefs = make(map[string]string)
	}
	r.prefs[newID] = transfer
}

// transferContainerEnginePreference 把 oldID 上明确选择的引擎偏好转到 newID，并回收 oldID
// 的引擎记录（见 containerEngineRegistry.rename）。前端重连后把终端重映射到别的 id 时调用
// （DockerOperation 的 engine.transfer）。
func (m *SSHManager) transferContainerEnginePreference(oldID, newID string) error {
	oldID = strings.TrimSpace(oldID)
	newID = strings.TrimSpace(newID)
	if oldID == "" || newID == "" {
		return fmt.Errorf("终端 id 不能为空")
	}
	if oldID == newID {
		return nil
	}
	// 与断开/清理路径保持同一把锁和锁顺序（m.mu → containerEngines.mu）：确认旧终端
	// 已不在登记状态、新终端仍然存活，再把偏好转过去。转移可能在目标会话关闭之后才
	// 到达，不能给已关闭的 id 重新写入偏好记录；旧终端若仍登记着（异常调用或与新重连
	// 竞争），也不能把在用会话的状态转走。目标若已开始新的探测或选择，只回收旧终端的
	// 状态，绝不能拿迟到的旧偏好覆盖用户刚作出的新选择。
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, alive := m.sessions[oldID]; alive {
		return nil
	}
	if _, alive := m.sessions[newID]; !alive {
		m.containerEngines.forget(oldID)
		return nil
	}
	if m.containerEngines.hasActiveState(newID) {
		m.containerEngines.forget(oldID)
		return nil
	}
	m.containerEngines.rename(oldID, newID)
	return nil
}

// engineStateWithEpoch 确认会话及其 SSH 客户端仍然登记后，返回偏好、缓存与世代令牌
// （首次读取会签发令牌，见 stateWithEpoch）。随后可能写回缓存的探测都从这里取世代。
//
// 校验与签发必须在同一把 m.mu 读锁内完成。世代条目在首次读取时签发，而 m.sessions 的
// 唯一删除点总是在 m.mu 写锁内连同世代条目一起删除：只要签发时会话仍然登记，条目就一定
// 随会话一起回收；拆成“先校验、后签发”两步的话，会话恰好在校验之后注销，就会留下无人
// 回收的条目。探测本身也要用这个客户端，提前失败不改变任何结果。
func (m *SSHManager) engineStateWithEpoch(sessionID string) (string, containerEngine, bool, uint64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	session, ok := m.sessions[sessionID]
	if !ok {
		return "", containerEngine{}, false, 0, fmt.Errorf("session not found")
	}
	if _, ok := m.clients[session.ConnKey]; !ok {
		return "", containerEngine{}, false, 0, fmt.Errorf("client not found for session")
	}
	preference, cached, hasCached, epoch := m.containerEngines.stateWithEpoch(sessionID)
	return preference, cached, hasCached, epoch, nil
}

func (m *SSHManager) detectContainerEngine(sessionID string, preference string) (containerEngine, error) {
	output, err := m.runDockerShell(sessionID, containerEngineProbeScript, dockerListTimeout)
	if err != nil {
		return containerEngine{}, fmt.Errorf("%s: %w", dockerErrorMessage(output, err), err)
	}
	engine := selectContainerEngineFromProbe(parseContainerEngineProbe(output), preference)
	return m.probeEngineComposeCapabilities(sessionID, engine), nil
}

// probeEngineComposeCapabilities 只补探测引擎的 Compose 能力，不重新选择引擎。
// 命令内部 timeout 返回非零但脚本本身仍会 exit 0；这种情况保持未确定
// （ComposeProbed=false），让缓存按重试间隔再次探测，而不是永久判成“没有 Compose”。
func (m *SSHManager) probeEngineComposeCapabilities(sessionID string, engine containerEngine) containerEngine {
	if !engine.Ready {
		return engine
	}
	composeOutput, composeErr := m.runDockerShell(sessionID, containerEngineComposeProbeScript(engine.Kind), dockerListTimeout)
	if composeErr != nil {
		// 传输失败不能把上次的结论当作本次结果，但要把本次尝试时间带回去，
		// 让调用方按重试间隔节流，而不是每个请求都立即再等一次超时。
		attempted := engine
		attempted.DetectedAt = time.Now()
		return attempted
	}
	updated := engine
	var uncertain bool
	updated.ComposeKind, updated.ComposeListSupported, uncertain = parseContainerEngineComposeProbeState(composeOutput)
	updated.ComposeProbed = !uncertain
	updated.DetectedAt = time.Now()
	return updated
}

// resolveContainerEngine 返回会话当前使用的引擎。自动探测结果会缓存到
// 连接关闭或用户重新选择引擎；refresh=true 会强制重新探测。
func (m *SSHManager) resolveContainerEngine(sessionID string, refresh bool) (containerEngine, error) {
	engine, _, err := m.resolveContainerEngineWithPreference(sessionID, refresh)
	return engine, err
}

// resolveContainerEngineWithPreference 同时返回产生该引擎结果的偏好，
// 保证调用方拿到的 preference 与 engine 来自同一次解析，而不是两次读取
// 注册表之间被并发选择改掉的值。
func (m *SSHManager) resolveContainerEngineWithPreference(sessionID string, refresh bool) (containerEngine, string, error) {
	for attempt := 0; attempt < 3; attempt++ {
		// 命中新鲜缓存不需要探测，也就不需要世代令牌：用不签发令牌的读取返回，
		// 会话已经注销也能应答，并且不会为它留下条目。
		if !refresh {
			if preference, cached, ok := m.containerEngines.state(sessionID); ok && containerEngineCacheFresh(cached) {
				return cached, preference, nil
			}
		}
		// 需要探测：确认会话仍然登记之后才读取世代，两步在同一把锁内完成（见 engineStateWithEpoch）。
		preference, cached, ok, epoch, stateErr := m.engineStateWithEpoch(sessionID)
		if stateErr != nil {
			return containerEngine{}, "", stateErr
		}
		if !refresh && ok {
			// Compose 能力重试只补当前引擎的探测，保持已选引擎不变：完整重探测
			// 可能按最新状态静默换引擎，容器列表会换成另一引擎的结果，而页面
			// 快照仍是旧引擎，后续操作全被 expectedEngine 校验拦下。引擎切换
			// 只发生在显式 refresh（engine.info 会同步新快照）或无缓存的首探测。
			engine := m.probeEngineComposeCapabilities(sessionID, cached)
			// 不论这次拿到确定结论还是仍然超时/传输失败，都写入本次尝试时间：
			// ComposeProbed 仍为 false 时会在 30 秒后重试；不写的话旧 DetectedAt
			// 永远过期，之后每个列表/统计/变更请求都会立即重试并再等一次超时。
			// 只更新 Compose 能力与尝试时间，并用偏好 + epoch 校验防止旧探测覆盖新选择。
			if m.containerEngines.cacheIfUnchanged(sessionID, preference, engine, epoch) {
				return engine, preference, nil
			}
			// 探测期间用户切换了偏好或连接已断开：丢弃旧结果，按最新状态重新探测。
			refresh = true
			continue
		}
		engine, err := m.detectContainerEngine(sessionID, preference)
		if err != nil {
			return containerEngine{}, "", err
		}
		if m.containerEngines.cacheIfUnchanged(sessionID, preference, engine, epoch) {
			return engine, preference, nil
		}
		// 探测期间用户切换了偏好或连接已断开：丢弃旧结果，按最新状态重新探测。
		refresh = true
	}
	// 连续三次都撞上并发的偏好切换：按最新偏好直接探测，结果不写回缓存，不需要世代令牌。
	preference, _, _ := m.containerEngines.state(sessionID)
	engine, err := m.detectContainerEngine(sessionID, preference)
	return engine, preference, err
}

// containerEngineCacheFresh 报告缓存的引擎能否直接使用：Compose 能力已有确定结论、
// 引擎本身不可用，或距上次探测尝试还不到重试间隔。
func containerEngineCacheFresh(cached containerEngine) bool {
	return cached.ComposeProbed || !cached.Ready || time.Since(cached.DetectedAt) < composeProbeRetryInterval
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
	engine, preference, err := m.resolveContainerEngineWithPreference(sessionID, true)
	if err != nil {
		result := dockerResult(false, dockerErrorCode("", err), dockerErrorMessage("", err), isChannelOpenUnavailableError(err))
		storedPreference, cached, hasCached := m.containerEngines.state(sessionID)
		result["preference"] = storedPreference
		if hasCached {
			// 保留上次已知引擎类型，避免探测暂时失败时前端把 Podman 错当成
			// Docker 生成 docker exec 等命令；success=false 仍会展示不可用状态。
			result["engine"] = cached.Kind
			result["engineName"] = cached.displayName()
			result["version"] = cached.Version
		}
		return result
	}
	// preference 与 engine 来自同一次解析；不再单独读取注册表里的偏好，
	// 避免探测期间并发 engine.select 让响应里的下拉值和引擎指向不同对象。
	return containerEngineInfoPayload(preference, engine)
}

// selectContainerEngine 保存 auto/docker/podman 偏好并立即重新探测。
func (m *SSHManager) selectContainerEngine(sessionID string, requested string) map[string]interface{} {
	preference, err := normalizeContainerEnginePreference(requested)
	if err != nil {
		return dockerFailure(err)
	}
	// 会话已注销时直接失败，不为它签发世代令牌（见 engineStateWithEpoch）。
	_, _, _, epoch, stateErr := m.engineStateWithEpoch(sessionID)
	if stateErr != nil {
		return dockerResult(false, dockerErrorCode("", stateErr), dockerErrorMessage("", stateErr), isChannelOpenUnavailableError(stateErr))
	}
	engine, probeErr := m.detectContainerEngine(sessionID, preference)
	if probeErr != nil {
		// 探测命令本身失败（例如 SSH 通道异常）时不提交新偏好，避免界面仍显示
		// 旧选项而后端已悄悄切走。引擎不存在/不可用的探测结果仍按成功返回，
		// 由前端展示 available=false 和具体 engineError。
		return dockerResult(false, dockerErrorCode("", probeErr), dockerErrorMessage("", probeErr), isChannelOpenUnavailableError(probeErr))
	}
	if !m.containerEngines.commitSelection(sessionID, preference, engine, epoch) {
		// 探测期间发生过断开/重连，或另一次引擎切换先一步提交（它同样会让令牌作废）。
		return dockerFailure(fmt.Errorf("会话连接已变更，或与另一次引擎切换冲突，本次选择未保存，请重试"))
	}
	return containerEngineInfoPayload(preference, engine)
}
