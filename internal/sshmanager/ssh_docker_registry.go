package sshmanager

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Docker 加速源与代理配置：读取运行中 dockerd 的真实配置，写入时只改本应用的
// 专用 drop-in（zz-lumeterm-proxy.conf），因此不依赖用户原有的文件路径与文件名。

const (
	dockerRegistryTimeout = 2 * time.Minute
	dockerUpdateTimeout   = 10 * time.Minute
	dockerDaemonConfig    = "/etc/docker/daemon.json"
	dockerProxyDropInDir  = "/etc/systemd/system/docker.service.d"
	// zz- 前缀保证在 systemd drop-in 里排最后，覆盖用户已有的 proxy.conf 等同名变量。
	dockerProxyDropIn = "/etc/systemd/system/docker.service.d/zz-lumeterm-proxy.conf"
	dockerServiceUnit = "docker.service"
)

var (
	dockerNoProxyPattern = regexp.MustCompile(`^[^"\\\x00-\x1f\x7f]{0,1000}$`)
)

func validateDockerMirror(value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || len(trimmed) > 512 || strings.ContainsAny(trimmed, " \t\r\n\"'\\") {
		return fmt.Errorf("加速源地址非法: %s", value)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Opaque != "" || parsed.User != nil || parsed.Fragment != "" {
		return fmt.Errorf("加速源地址非法: %s", value)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("加速源地址非法: %s", value)
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("加速源地址非法: %s", value)
	}
	if parsed.RawQuery != "" || (parsed.Path != "" && parsed.Path != "/") {
		return fmt.Errorf("加速源地址不能包含路径或查询参数: %s", value)
	}
	if port := parsed.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return fmt.Errorf("加速源端口非法: %s", value)
		}
	}
	return nil
}

func validateDockerProxyURL(value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > 512 || strings.ContainsAny(trimmed, " \t\r\n\"'\\") {
		return fmt.Errorf("代理地址非法: %s", value)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Opaque != "" || parsed.Hostname() == "" {
		return fmt.Errorf("代理地址非法: %s", value)
	}
	switch parsed.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return fmt.Errorf("代理地址非法: %s", value)
	}
	if parsed.Fragment != "" {
		return fmt.Errorf("代理地址非法: %s", value)
	}
	if port := parsed.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return fmt.Errorf("代理端口非法: %s", value)
		}
	}
	return nil
}

func escapeSystemdEnvValue(value string) string {
	// systemd 在 Environment= 中执行说明符展开，URL 编码里的 %40 等必须转义。
	return strings.ReplaceAll(value, "%", "%%")
}

func normalizeDockerProxyName(value string) string {
	return strings.ToUpper(strings.TrimSpace(value))
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// dockerAtomicReplaceCommand 生成原子替换脚本：本次调用独占的临时文件、创建即 600、
// 写入后保留原文件权限与属主、替换前再确认目标未被并发修改。
// shortcut: 校验与 mv 之间仍有极小的外部并发修改窗口，POSIX 没有按内容条件替换的原语。
func dockerAtomicReplaceCommand(prefix, dir, target, tmpPrefix, encoded, expectedHash string, expectMissing bool) string {
	content := "LUMETERM_CONTENT=$(printf '%s' " + shellQuotePath(encoded) + " | base64 -d)"
	create := "LUMETERM_TMP=$(" + prefix + "mktemp " + dir + "/" + tmpPrefix + ".XXXXXX)"
	write := "printf '%s\\n' \"$LUMETERM_CONTENT\" | " + prefix + "sh -c 'umask 077; exec tee \"$1\"' _ \"$LUMETERM_TMP\" >/dev/null"
	guard := ""
	switch {
	case expectMissing:
		guard = " && { [ ! -e " + target + " ] || { echo '目标文件已被其他程序创建，请刷新后重试'; exit 1; }; }"
	case expectedHash != "":
		guard = " && { current=$(" + prefix + "sha256sum " + target + " 2>/dev/null | cut -d' ' -f1); [ \"$current\" = \"" + expectedHash + "\" ] || { echo '目标文件已被其他程序修改，请刷新后重试'; exit 1; }; }"
	}
	preserve := " && if [ -f " + target + " ]; then mode=$(" + prefix + "stat -c %a " + target + " 2>/dev/null || " + prefix + "stat -f %Lp " + target + " 2>/dev/null); [ -z \"$mode\" ] || " + prefix + "chmod \"$mode\" \"$LUMETERM_TMP\"; owner=$(" + prefix + "stat -c %u:%g " + target + " 2>/dev/null || " + prefix + "stat -f %u:%g " + target + " 2>/dev/null); [ -z \"$owner\" ] || " + prefix + "chown \"$owner\" \"$LUMETERM_TMP\"; fi"
	mv := " && " + prefix + "mv \"$LUMETERM_TMP\" " + target
	cleanup := "LUMETERM_TMP=\"\"; cleanup(){ [ -z \"$LUMETERM_TMP\" ] || " + prefix + "rm -f \"$LUMETERM_TMP\" >/dev/null 2>&1 || true; }; trap cleanup EXIT; trap 'cleanup; exit 1' HUP INT TERM; "
	return "{ " + cleanup + content + " && " + create + " && " + write + guard + preserve + mv + "; }"
}

func isDockerProxyName(name string) bool {
	switch normalizeDockerProxyName(name) {
	case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY":
		return true
	}
	return false
}

// parseDockerProxyLines 解析 `KEY=value` 形式的环境变量输出。
func parseDockerProxyLines(output string, into map[string]string) map[string]string {
	if into == nil {
		into = map[string]string{}
	}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		index := strings.IndexByte(line, '=')
		if index <= 0 {
			continue
		}
		name := normalizeDockerProxyName(line[:index])
		if isDockerProxyName(name) {
			into[name] = strings.TrimSpace(line[index+1:])
		}
	}
	return into
}

// parseSystemdEnvironment 解析 `systemctl show -p Environment` 的值（支持双引号）。
func parseSystemdEnvironment(value string) map[string]string {
	result := map[string]string{}
	var token strings.Builder
	inQuote := false
	flush := func() {
		item := token.String()
		token.Reset()
		index := strings.IndexByte(item, '=')
		if index <= 0 {
			return
		}
		name := normalizeDockerProxyName(item[:index])
		if isDockerProxyName(name) {
			// systemctl show 输出的是展开后的运行时值（%% 已由 systemd 还原为 %），
			// 不能再解一次，否则字面量连续 %% 会被破坏。
			result[name] = strings.TrimSpace(item[index+1:])
		}
	}
	for _, r := range value {
		switch {
		case r == '"':
			inQuote = !inQuote
		case r == ' ' && !inQuote:
			flush()
		default:
			token.WriteRune(r)
		}
	}
	flush()
	return result
}

// parseDockerUnitInfo 解析 FragmentPath / DropInPaths / Environment / EnvironmentFiles 输出。
func parseDockerUnitInfo(output string) (fragment string, dropIns []string, environment string, environmentFiles []string) {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "FragmentPath="):
			fragment = strings.TrimSpace(strings.TrimPrefix(line, "FragmentPath="))
		case strings.HasPrefix(line, "DropInPaths="):
			dropIns = strings.Fields(strings.TrimSpace(strings.TrimPrefix(line, "DropInPaths=")))
		case strings.HasPrefix(line, "Environment="):
			environment = strings.TrimPrefix(line, "Environment=")
		case strings.HasPrefix(line, "EnvironmentFiles="):
			value := strings.TrimPrefix(line, "EnvironmentFiles=")
			value = strings.ReplaceAll(value, " (ignore_errors=yes)", "")
			value = strings.ReplaceAll(value, " (ignore_errors=no)", "")
			for _, item := range strings.Fields(strings.TrimSpace(value)) {
				if item != "" {
					environmentFiles = append(environmentFiles, item)
				}
			}
		}
	}
	return fragment, dropIns, environment, environmentFiles
}

// mergeDockerDaemonMirrors 在保留 daemon.json 其他字段的前提下更新 registry-mirrors。
func mergeDockerDaemonMirrors(current string, mirrors []string) (string, error) {
	config := map[string]interface{}{}
	trimmed := strings.TrimSpace(current)
	if trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &config); err != nil {
			return "", fmt.Errorf("daemon.json 不是合法 JSON，请先在服务器上修正")
		}
		if config == nil {
			// JSON null 会解码成 nil map，直接赋值会 panic。
			return "", fmt.Errorf("daemon.json 顶层必须是 JSON 对象，请先在服务器上修正")
		}
	}
	if len(mirrors) == 0 {
		delete(config, "registry-mirrors")
	} else {
		config["registry-mirrors"] = mirrors
	}
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return "", err
	}
	return string(encoded) + "\n", nil
}

func extractDockerDaemonMirrors(current string) []string {
	config := map[string]interface{}{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(current)), &config); err != nil || config == nil {
		return nil
	}
	list, ok := config["registry-mirrors"].([]interface{})
	if !ok {
		return nil
	}
	mirrors := make([]string, 0, len(list))
	for _, item := range list {
		if value := strings.TrimSpace(toDockerString(item)); value != "" {
			mirrors = append(mirrors, value)
		}
	}
	return mirrors
}

// buildDockerProxyDropIn 生成专用 drop-in；空值时返回空字符串（表示删除该文件）。
func buildDockerProxyDropIn(httpProxy string, httpsProxy string, noProxy string) string {
	lines := make([]string, 0, 3)
	if httpProxy != "" {
		lines = append(lines, `Environment="HTTP_PROXY=`+escapeSystemdEnvValue(httpProxy)+`"`)
	}
	if httpsProxy != "" {
		lines = append(lines, `Environment="HTTPS_PROXY=`+escapeSystemdEnvValue(httpsProxy)+`"`)
	}
	if noProxy != "" {
		lines = append(lines, `Environment="NO_PROXY=`+escapeSystemdEnvValue(noProxy)+`"`)
	}
	if len(lines) == 0 {
		return ""
	}
	return "[Service]\n" + strings.Join(lines, "\n") + "\n"
}

// parseDockerProxyDropIn 读取本应用 drop-in 中的三项代理值，用于只提交
// 部分字段时保留未编辑项，避免“未知”被当成空值清掉。
func parseDockerProxyDropIn(content string) map[string]string {
	result := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "Environment=") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, "Environment="))
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		index := strings.IndexByte(value, '=')
		if index <= 0 {
			continue
		}
		name := normalizeDockerProxyName(value[:index])
		if !isDockerProxyName(name) {
			continue
		}
		// drop-in 中 % 已按 systemd 说明符转义为 %%。
		result[name] = strings.ReplaceAll(value[index+1:], "%%", "%")
	}
	return result
}

// dockerRegistryInfo 读取当前加速源、代理（运行中 dockerd 的实际环境）与相关配置文件。
func (m *SSHManager) dockerRegistryInfo(sessionID string) map[string]interface{} {
	engine, engineErr := m.containerEngine(sessionID)
	if engineErr != nil {
		// 引擎探测失败同样保留错误码与通道繁忙分类，不能降级成无码失败。
		return dockerResult(false, dockerErrorCode("", engineErr), dockerErrorMessage("", engineErr), isChannelOpenUnavailableError(engineErr))
	}
	if engine.Kind == containerEnginePodman {
		return dockerResult(false, containerRegistrySettingsUnsupported, "当前使用 Podman，镜像加速源与代理请在服务器上通过 registries.conf 与 containers.conf 配置；这里仅支持 Docker 守护进程。", false)
	}
	result := dockerResult(true, "", "", false)

	daemonProbe := "sh -c 'if [ -f " + dockerDaemonConfig + " ]; then cat " + dockerDaemonConfig + "; else printf __LUMETERM_NO_DAEMON_JSON__; fi'"
	daemonOutput, daemonErr := m.runDockerShell(sessionID, daemonProbe, dockerListTimeout)
	if strings.TrimSpace(daemonOutput) == "__LUMETERM_NO_DAEMON_JSON__" {
		daemonOutput = ""
		daemonErr = nil
	}
	result["daemonJson"] = daemonOutput

	// 优先用 docker info 的有效值；守护进程不可用时回落到 daemon.json。
	mirrors := []string{}
	loaded := false
	if output, err := m.runDockerWithEngine(sessionID, engine, []string{"info", "--format", "{{json .RegistryConfig.Mirrors}}"}, dockerListTimeout); err == nil {
		if json.Unmarshal([]byte(strings.TrimSpace(output)), &mirrors) == nil {
			loaded = true
		}
	}
	if !loaded && daemonErr == nil {
		var daemonConfig map[string]interface{}
		if json.Unmarshal([]byte(daemonOutput), &daemonConfig) == nil {
			loaded = true
			if list, ok := daemonConfig["registry-mirrors"].([]interface{}); ok {
				for _, item := range list {
					if value := strings.TrimSpace(toDockerString(item)); value != "" {
						mirrors = append(mirrors, value)
					}
				}
			}
		}
	}
	// 两条读取路径都失败（典型是连接断开）时不能返回成功空配置，否则恢复连接后保存会把空值写回。
	if !loaded && daemonErr != nil {
		return dockerResult(false, dockerErrorCode(daemonOutput, daemonErr), dockerErrorMessage(daemonOutput, daemonErr), isChannelOpenUnavailableError(daemonErr))
	}
	if mirrors == nil {
		mirrors = []string{}
	}
	result["mirrors"] = mirrors
	// 读不到并不等于没有：前端据此避免把“未知”当空列表保存。
	result["mirrorsKnown"] = loaded

	proxyEnv := map[string]string{}
	proxyReadOK := false
	const proxyReadOKMarker = "__LUMETERM_PROXY_READ_OK__"
	const proxyReadFailedMarker = "__LUMETERM_PROXY_READ_FAILED__"
	procScript := `pid=$(pgrep -x dockerd 2>/dev/null | head -n1)
if [ -z "$pid" ] || [ ! -r "/proc/$pid/environ" ]; then printf '` + proxyReadFailedMarker + `'; exit 0; fi
if ! content=$(tr '\0' '\n' < "/proc/$pid/environ" 2>/dev/null); then printf '` + proxyReadFailedMarker + `'; exit 0; fi
printf '%s\n' "$content" | grep -iE '^(http_proxy|https_proxy|no_proxy)=' || true
printf '` + proxyReadOKMarker + `'`
	if output, err := m.runDockerShell(sessionID, procScript, dockerListTimeout); err == nil {
		proxyReadOK = strings.Contains(output, proxyReadOKMarker)
		proxyEnv = parseDockerProxyLines(output, proxyEnv)
	}

	unitOutput, unitErr := m.runDockerShell(sessionID, "systemctl show "+dockerServiceUnit+" -p FragmentPath -p DropInPaths -p Environment -p EnvironmentFiles 2>/dev/null", dockerListTimeout)
	fragment, dropIns, systemdEnv, environmentFiles := parseDockerUnitInfo(unitOutput)
	result["unitFile"] = fragment
	result["dropInFiles"] = dropIns
	result["systemdEnvironment"] = systemdEnv
	result["environmentFiles"] = environmentFiles
	if !proxyReadOK {
		// 进程环境不可读时才回退到 systemd 配置的 Environment；EnvironmentFile
		// 的优先级更高，存在时不能把 systemd Environment 当成完整已知值。
		proxyEnv = parseSystemdEnvironment(systemdEnv)
	}
	proxyKnown := proxyReadOK || (unitErr == nil && len(environmentFiles) == 0)
	result["proxy"] = proxyEnv
	// 读取失败不等于代理为空：前端据此避免把空代理写回并删掉现有 drop-in。
	result["proxyKnown"] = proxyKnown

	rootOutput, _ := m.runDockerShell(sessionID, "id -u", dockerListTimeout)
	result["isRoot"] = strings.TrimSpace(rootOutput) == "0"

	proxyFiles := make([]interface{}, 0)
	for _, file := range dropIns {
		if file == dockerProxyDropIn {
			continue
		}
		output, err := m.runDockerShell(sessionID, "grep -ilE '(http_proxy|https_proxy|no_proxy)' "+shellQuotePath(file)+" 2>/dev/null", dockerListTimeout)
		if err == nil && strings.TrimSpace(output) != "" {
			proxyFiles = append(proxyFiles, file)
		}
	}
	result["proxyConfigFiles"] = proxyFiles
	return result
}

// dockerImageUpdates 逐个比对本地镜像与仓库最新 manifest，判断是否有新版本。
// 远端摘要只信 buildx imagetools；拿不到就标记 unknown，不能拿 CLI 输出哈希冒充注册表摘要。
func (m *SSHManager) dockerImageUpdates(sessionID string) map[string]interface{} {
	engine, engineErr := m.containerEngine(sessionID)
	if engineErr != nil {
		// 引擎探测失败保留错误码与通道繁忙分类，同时保留空 items 供前端渲染。
		result := dockerResult(false, dockerErrorCode("", engineErr), dockerErrorMessage("", engineErr), isChannelOpenUnavailableError(engineErr))
		result["items"] = []interface{}{}
		return result
	}
	script := dockerImageUpdatesScript(engine)
	output, err := m.runDockerShell(sessionID, script, dockerUpdateTimeout)
	items := make([]interface{}, 0)
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "\t", 2)
		if len(parts) != 2 || parts[0] == "" {
			continue
		}
		items = append(items, map[string]interface{}{"ref": parts[0], "status": parts[1]})
	}
	if err != nil {
		message := dockerErrorMessage(output, err)
		if len(items) > 0 {
			message += "\n检查因连接中断或超时提前结束，已完成的结果仍会显示。"
		} else {
			message += "\n检查因连接中断或超时提前结束，未取得任何结果。"
		}
		result := dockerResult(false, dockerErrorCode(output, err), message, isChannelOpenUnavailableError(err))
		result["items"] = items
		return result
	}
	result := dockerResult(true, "", "", false)
	result["items"] = items
	return result
}

func (m *SSHManager) readDockerConfigState(sessionID string, prefix string, path string) (bool, string, error) {
	const missing = "__LUMETERM_FILE_MISSING__"
	probe := "sh -c 'if [ -f " + path + " ]; then base64 < " + path + "; else printf " + missing + "; fi'"
	output, err := m.runDockerShell(sessionID, prefix+probe, dockerListTimeout)
	if err != nil {
		return false, "", fmt.Errorf("%w: %s", err, dockerErrorMessage(output, nil))
	}
	encoded := strings.Join(strings.Fields(output), "")
	if encoded == missing {
		return false, "", nil
	}
	decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if decodeErr != nil {
		return false, "", fmt.Errorf("读取远端配置文件失败: %w", decodeErr)
	}
	return true, string(decoded), nil
}

func (m *SSHManager) restoreDockerConfigFile(sessionID string, prefix string, path string, dir string, tmpPrefix string, existed bool, content string, expectedHash string, expectMissing bool) error {
	if !existed {
		command := ""
		if expectMissing {
			command = "{ [ ! -e " + path + " ] || { echo '目标文件已被其他程序创建，跳过自动回滚' >&2; exit 1; }; }"
		} else {
			command = "if [ -e " + path + " ]; then current=$(" + prefix + "sha256sum " + path + " 2>/dev/null | cut -d' ' -f1); [ \"$current\" = \"" + expectedHash + "\" ] || { echo '目标文件已被其他程序修改，跳过自动回滚' >&2; exit 1; }; fi; " + prefix + "rm -f " + path
		}
		output, err := m.runDockerShell(sessionID, command, dockerListTimeout)
		if err != nil {
			return fmt.Errorf("%w: %s", err, dockerErrorMessage(output, nil))
		}
		return nil
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	command := dockerAtomicReplaceCommand(prefix, dir, path, tmpPrefix, encoded, expectedHash, expectMissing)
	output, err := m.runDockerShell(sessionID, command, dockerListTimeout)
	if err != nil {
		return fmt.Errorf("%w: %s", err, dockerErrorMessage(output, nil))
	}
	return nil
}

// restoreDockerConfigFileIfChanged 只在当前文件确实等于本次写入的结果时回滚，
// 避免并发修改的守卫已经拦下写入后，回滚又把外部修改覆盖掉。
// 返回非空字符串表示跳过自动回滚的原因。
func (m *SSHManager) restoreDockerConfigFileIfChanged(
	sessionID string,
	prefix string,
	path string,
	dir string,
	tmpPrefix string,
	originalExisted bool,
	originalContent string,
	intendedExisted bool,
	intendedContent string,
) (string, error) {
	currentExisted, currentContent, readErr := m.readDockerConfigState(sessionID, prefix, path)
	if readErr != nil {
		return "", fmt.Errorf("读取当前配置失败: %w", readErr)
	}
	matchesIntended := currentExisted == intendedExisted && (!intendedExisted || currentContent == intendedContent)
	if !matchesIntended {
		matchesOriginal := currentExisted == originalExisted && (!originalExisted || currentContent == originalContent)
		if matchesOriginal {
			return "", nil
		}
		return path + " 已被其他程序修改，跳过自动回滚", nil
	}
	expectedHash := ""
	if intendedExisted {
		expectedHash = sha256Hex(intendedContent)
	}
	if err := m.restoreDockerConfigFile(sessionID, prefix, path, dir, tmpPrefix, originalExisted, originalContent, expectedHash, !intendedExisted); err != nil {
		return "", err
	}
	return "", nil
}

func dedupeDockerStrings(values []string) []string {
	seen := map[string]struct{}{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

// dockerRegistrySave 写入加速源（daemon.json）与代理（专用 drop-in），可选重启 Docker。
// 写入前记录原文件；任一步失败（包括重启失败）都会尝试恢复原配置，避免把 Docker 留在停机状态。
func (m *SSHManager) dockerRegistrySave(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	if engine.Kind == containerEnginePodman {
		return dockerResult(false, containerRegistrySettingsUnsupported, "当前使用 Podman，镜像加速源与代理请在服务器上通过 registries.conf 与 containers.conf 配置；这里仅支持 Docker 守护进程。", false)
	}
	mirrors := []string{}
	_, hasMirrors := params["mirrors"]
	if hasMirrors {
		raw := params["mirrors"]
		list, ok := raw.([]interface{})
		if !ok || raw == nil {
			return dockerFailure(fmt.Errorf("加速源列表格式非法"))
		}
		mirrors = dockerToStringSlice(list)
		mirrors = dedupeDockerStrings(mirrors)
	}
	proxyValues := map[string]string{}
	proxyKeys := []string{"httpProxy", "httpsProxy", "noProxy"}
	hasProxy := false
	for _, key := range proxyKeys {
		if raw, ok := params[key]; ok {
			hasProxy = true
			proxyValues[key] = dockerParamString(map[string]interface{}{key: raw}, key)
		}
	}
	restart := true
	if _, ok := params["restart"]; ok {
		restart = dockerParamBool(params, "restart")
	}
	mergeMirrors := dockerParamBool(params, "mirrorsMerge")
	if !hasMirrors && !hasProxy {
		return dockerResult(true, "", "没有需要保存的配置", false)
	}

	for _, mirror := range mirrors {
		if err := validateDockerMirror(mirror); err != nil {
			return dockerFailure(err)
		}
	}
	for _, key := range []string{"httpProxy", "httpsProxy"} {
		if value, ok := proxyValues[key]; ok {
			if err := validateDockerProxyURL(value); err != nil {
				return dockerFailure(err)
			}
		}
	}
	if noProxy, ok := proxyValues["noProxy"]; ok && !dockerNoProxyPattern.MatchString(noProxy) {
		return dockerFailure(fmt.Errorf("NO_PROXY 包含非法字符"))
	}

	rootOutput, rootErr := m.runDockerShell(sessionID, "id -u", dockerListTimeout)
	if rootErr != nil {
		return dockerFailure(fmt.Errorf("读取当前用户权限失败: %w", rootErr))
	}
	isRoot := strings.TrimSpace(rootOutput) == "0"
	prefix := ""
	if !isRoot {
		if _, err := m.runDockerShell(sessionID, "sudo -n true", dockerListTimeout); err != nil {
			return dockerFailure(fmt.Errorf("修改系统配置需要 root 权限或免密 sudo"))
		}
		prefix = "sudo -n "
	}

	daemonExists, daemonContent, daemonReadErr := false, "", error(nil)
	updatedDaemon := ""
	if hasMirrors {
		daemonExists, daemonContent, daemonReadErr = m.readDockerConfigState(sessionID, prefix, dockerDaemonConfig)
		if daemonReadErr != nil {
			return dockerFailure(fmt.Errorf("读取 %s 失败，已取消保存: %v", dockerDaemonConfig, daemonReadErr))
		}
		if mergeMirrors {
			mirrors = dedupeDockerStrings(append(extractDockerDaemonMirrors(daemonContent), mirrors...))
		}
		for _, mirror := range mirrors {
			if err := validateDockerMirror(mirror); err != nil {
				return dockerFailure(err)
			}
		}
		var mergeErr error
		updatedDaemon, mergeErr = mergeDockerDaemonMirrors(daemonContent, mirrors)
		if mergeErr != nil {
			return dockerFailure(mergeErr)
		}
	}

	proxyExists, proxyContent, proxyReadErr := false, "", error(nil)
	httpProxy, httpsProxy, noProxy := "", "", ""
	proxyWarning := ""
	if hasProxy {
		proxyExists, proxyContent, proxyReadErr = m.readDockerConfigState(sessionID, prefix, dockerProxyDropIn)
		if proxyReadErr != nil {
			return dockerFailure(fmt.Errorf("读取 %s 失败，已取消保存: %v", dockerProxyDropIn, proxyReadErr))
		}
		existing := parseDockerProxyDropIn(proxyContent)
		values := map[string]string{
			"httpProxy":  existing["HTTP_PROXY"],
			"httpsProxy": existing["HTTPS_PROXY"],
			"noProxy":    existing["NO_PROXY"],
		}
		for _, key := range proxyKeys {
			if value, ok := proxyValues[key]; ok {
				values[key] = value
			}
		}
		httpProxy, httpsProxy, noProxy = values["httpProxy"], values["httpsProxy"], values["noProxy"]
		if noProxy != "" && !dockerNoProxyPattern.MatchString(noProxy) {
			return dockerFailure(fmt.Errorf("NO_PROXY 包含非法字符"))
		}
		if unitOut, unitErr := m.runDockerShell(sessionID, prefix+"systemctl show "+dockerServiceUnit+" -p EnvironmentFiles 2>/dev/null", dockerListTimeout); unitErr == nil {
			if _, _, _, files := parseDockerUnitInfo(unitOut); len(files) > 0 {
				proxyWarning = "已保存代理，但检测到 docker.service 使用 EnvironmentFile，环境文件中的同名变量会覆盖本应用的 drop-in。"
			}
		}
	}

	writeCommand := "true"
	newProxyContent := ""
	if hasMirrors {
		encoded := base64.StdEncoding.EncodeToString([]byte(updatedDaemon))
		writeCommand += " && " + prefix + "mkdir -p /etc/docker"
		if daemonExists {
			writeCommand += " && " + prefix + "cp -a " + dockerDaemonConfig + " " + dockerDaemonConfig + ".bak.$(date +%Y%m%d%H%M%S)"
		}
		writeCommand += " && " + dockerAtomicReplaceCommand(prefix, "/etc/docker", dockerDaemonConfig, ".lumeterm-daemon", encoded, sha256Hex(daemonContent), !daemonExists)
	}
	if hasProxy {
		newProxyContent = buildDockerProxyDropIn(httpProxy, httpsProxy, noProxy)
		if newProxyContent == "" {
			if proxyExists {
				writeCommand += " && if [ -f " + dockerProxyDropIn + " ]; then current=$(" + prefix + "sha256sum " + dockerProxyDropIn + " 2>/dev/null | cut -d' ' -f1); [ \"$current\" = \"" + sha256Hex(proxyContent) + "\" ] || { echo '代理配置已被其他程序修改，请刷新后重试'; exit 1; }; fi"
			} else {
				writeCommand += " && { [ ! -e " + dockerProxyDropIn + " ] || { echo '代理配置已被其他程序创建，请刷新后重试'; exit 1; }; }"
			}
			writeCommand += " && " + prefix + "rm -f " + dockerProxyDropIn
		} else {
			encoded := base64.StdEncoding.EncodeToString([]byte(newProxyContent))
			writeCommand += " && " + prefix + "mkdir -p " + dockerProxyDropInDir
			writeCommand += " && if [ -f " + dockerProxyDropIn + " ]; then " + prefix + "cp -a " + dockerProxyDropIn + " " + dockerProxyDropIn + ".bak.$(date +%Y%m%d%H%M%S); fi"
			writeCommand += " && " + dockerAtomicReplaceCommand(prefix, dockerProxyDropInDir, dockerProxyDropIn, ".lumeterm-proxy", encoded, sha256Hex(proxyContent), !proxyExists)
		}
	}
	output, err := m.runDockerShell(sessionID, writeCommand, dockerRegistryTimeout)
	restartAttempted := false
	if err == nil && restart {
		restartAttempted = true
		output, err = m.runDockerShell(sessionID, prefix+"systemctl daemon-reload && "+prefix+"systemctl restart "+dockerServiceUnit, dockerRegistryTimeout)
	}
	if err != nil {
		rollbackProblems := make([]string, 0)
		if hasMirrors {
			message, restoreErr := m.restoreDockerConfigFileIfChanged(sessionID, prefix, dockerDaemonConfig, "/etc/docker", ".lumeterm-daemon", daemonExists, daemonContent, true, updatedDaemon)
			if restoreErr != nil {
				rollbackProblems = append(rollbackProblems, "daemon.json 恢复失败: "+restoreErr.Error())
			} else if message != "" {
				rollbackProblems = append(rollbackProblems, message)
			}
		}
		if hasProxy {
			message, restoreErr := m.restoreDockerConfigFileIfChanged(sessionID, prefix, dockerProxyDropIn, dockerProxyDropInDir, ".lumeterm-proxy", proxyExists, proxyContent, newProxyContent != "", newProxyContent)
			if restoreErr != nil {
				rollbackProblems = append(rollbackProblems, "代理 drop-in 恢复失败: "+restoreErr.Error())
			} else if message != "" {
				rollbackProblems = append(rollbackProblems, message)
			}
		}
		if restartAttempted {
			if reloadOut, reloadErr := m.runDockerShell(sessionID, prefix+"systemctl daemon-reload", dockerListTimeout); reloadErr != nil {
				rollbackProblems = append(rollbackProblems, "daemon-reload 失败: "+dockerErrorMessage(reloadOut, reloadErr))
			} else {
				if startOut, startErr := m.runDockerShell(sessionID, prefix+"systemctl restart "+dockerServiceUnit, dockerRegistryTimeout); startErr != nil {
					rollbackProblems = append(rollbackProblems, "恢复配置后重启 Docker 失败: "+dockerErrorMessage(startOut, startErr))
				}
			}
		}
		message := dockerErrorMessage(output, err)
		if len(rollbackProblems) == 0 {
			if restartAttempted {
				message += "\n保存失败，已恢复原配置并重启 Docker。"
			} else {
				message += "\n保存失败，已恢复原配置。"
			}
		} else {
			message += "\n保存失败，回滚不完整:\n" + strings.Join(rollbackProblems, "\n") +
				"\n请检查 " + dockerDaemonConfig + "、 " + dockerProxyDropIn + " 及其同目录 .bak.* 备份，必要时手动恢复。"
		}
		return dockerResult(false, dockerErrorCode(output, err), message, isChannelOpenUnavailableError(err))
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.TrimSpace(output)
	if proxyWarning != "" {
		result["message"] = proxyWarning
	}
	return result
}
