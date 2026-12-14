package sshmanager

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Docker 加速源与代理配置：读取运行中 dockerd 的真实配置，写入时只改本应用的
// 专用 drop-in（99-lumeterm-proxy.conf），因此不依赖用户原有的文件路径与文件名。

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
	dockerMirrorPattern  = regexp.MustCompile(`^https?://[^\s"'\\]{1,512}$`)
	dockerProxyPattern   = regexp.MustCompile(`^(https?|socks5h?)://[^\s"'\\]{1,512}$`)
	dockerNoProxyPattern = regexp.MustCompile(`^[^"\\\r\n]{0,1000}$`)
)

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
		guard = " && { [ ! -e " + target + " ] || { rm -f \"$LUMETERM_TMP\"; echo '目标文件已被其他程序创建，请刷新后重试'; exit 1; }; }"
	case expectedHash != "":
		guard = " && { current=$(" + prefix + "sha256sum " + target + " 2>/dev/null | cut -d' ' -f1); [ \"$current\" = \"" + expectedHash + "\" ] || { rm -f \"$LUMETERM_TMP\"; echo 'daemon.json 已被其他程序修改，请刷新后重试'; exit 1; }; }"
	}
	preserve := " && if [ -f " + target + " ]; then mode=$(" + prefix + "stat -c %a " + target + " 2>/dev/null || " + prefix + "stat -f %Lp " + target + " 2>/dev/null); [ -z \"$mode\" ] || " + prefix + "chmod \"$mode\" \"$LUMETERM_TMP\"; owner=$(" + prefix + "stat -c %u:%g " + target + " 2>/dev/null || " + prefix + "stat -f %u:%g " + target + " 2>/dev/null); [ -z \"$owner\" ] || " + prefix + "chown \"$owner\" \"$LUMETERM_TMP\"; fi"
	mv := " && " + prefix + "mv \"$LUMETERM_TMP\" " + target
	return "{ " + content + " && " + create + " && " + write + guard + preserve + mv + "; }"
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

// parseDockerUnitInfo 解析 FragmentPath / DropInPaths / Environment 三行输出。
func parseDockerUnitInfo(output string) (fragment string, dropIns []string, environment string) {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "FragmentPath="):
			fragment = strings.TrimSpace(strings.TrimPrefix(line, "FragmentPath="))
		case strings.HasPrefix(line, "DropInPaths="):
			dropIns = strings.Fields(strings.TrimSpace(strings.TrimPrefix(line, "DropInPaths=")))
		case strings.HasPrefix(line, "Environment="):
			environment = strings.TrimPrefix(line, "Environment=")
		}
	}
	return fragment, dropIns, environment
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

// buildDockerProxyDropIn 生成专用 drop-in；空值时返回空字符串（表示删除该文件）。
func buildDockerProxyDropIn(httpProxy string, httpsProxy string, noProxy string) string {
	lines := make([]string, 0, 3)
	if httpProxy != "" {
		lines = append(lines, `Environment="HTTP_PROXY=`+httpProxy+`"`)
	}
	if httpsProxy != "" {
		lines = append(lines, `Environment="HTTPS_PROXY=`+httpsProxy+`"`)
	}
	if noProxy != "" {
		lines = append(lines, `Environment="NO_PROXY=`+noProxy+`"`)
	}
	if len(lines) == 0 {
		return ""
	}
	return "[Service]\n" + strings.Join(lines, "\n") + "\n"
}

// dockerRegistryInfo 读取当前加速源、代理（运行中 dockerd 的实际环境）与相关配置文件。
func (m *SSHManager) dockerRegistryInfo(sessionID string) map[string]interface{} {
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
	if output, err := m.runDocker(sessionID, []string{"info", "--format", "{{json .RegistryConfig.Mirrors}}"}, dockerListTimeout); err == nil {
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
	proxyKnown := true
	procScript := `pid=$(pgrep -x dockerd | head -n1); if [ -n "$pid" ] && [ -r "/proc/$pid/environ" ]; then tr '\0' '\n' < "/proc/$pid/environ" | grep -iE '^(http_proxy|https_proxy|no_proxy)='; fi`
	if output, err := m.runDockerShell(sessionID, procScript, dockerListTimeout); err == nil {
		proxyEnv = parseDockerProxyLines(output, proxyEnv)
	} else {
		proxyKnown = false
	}

	unitOutput, unitErr := m.runDockerShell(sessionID, "systemctl show "+dockerServiceUnit+" -p FragmentPath -p DropInPaths -p Environment 2>/dev/null", dockerListTimeout)
	if unitErr != nil {
		proxyKnown = false
	}
	fragment, dropIns, systemdEnv := parseDockerUnitInfo(unitOutput)
	result["unitFile"] = fragment
	result["dropInFiles"] = dropIns
	result["systemdEnvironment"] = systemdEnv
	if len(proxyEnv) == 0 {
		proxyEnv = parseSystemdEnvironment(systemdEnv)
	}
	result["proxy"] = proxyEnv
	// 读取失败不等于代理为空：前端据此避免把空代理写回并删掉现有 drop-in。
	result["proxyKnown"] = proxyKnown

	rootOutput, _ := m.runDockerShell(sessionID, "id -u", dockerListTimeout)
	result["isRoot"] = strings.TrimSpace(rootOutput) == "0"

	proxyFiles := make([]interface{}, 0)
	for _, file := range dropIns {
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
	script := `run_limit() {
  if command -v timeout >/dev/null 2>&1; then timeout 10 "$@"; else "$@"; fi
}
images=$(docker image ls --format '{{.Repository}}:{{.Tag}}') || exit 1
printf '%s\n' "$images" | while IFS= read -r ref; do
  [ -n "$ref" ] || continue
  case "$ref" in *"<none>"*) continue ;; esac
  local_digests=$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$ref" 2>/dev/null)
  if [ -z "$local_digests" ]; then printf '%s\tunknown\n' "$ref"; continue; fi
  remote_digest=$(run_limit docker buildx imagetools inspect "$ref" 2>/dev/null | sed -n 's/^Digest: *//p' | head -n1)
  if [ -z "$remote_digest" ]; then printf '%s\tunknown\n' "$ref"
  elif printf '%s\n' "$local_digests" | grep -Fq "@$remote_digest"; then printf '%s\tlatest\n' "$ref"
  else printf '%s\tupdate\n' "$ref"; fi
done`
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

// dockerRegistrySave 写入加速源（daemon.json）与代理（专用 drop-in），可选重启 Docker。
func (m *SSHManager) dockerRegistrySave(sessionID string, params map[string]interface{}) map[string]interface{} {
	mirrors := dockerToStringSlice(params["mirrors"])
	_, hasMirrors := params["mirrors"]
	httpProxy := dockerParamString(params, "httpProxy")
	httpsProxy := dockerParamString(params, "httpsProxy")
	noProxy := dockerParamString(params, "noProxy")
	hasProxy := false
	for _, key := range []string{"httpProxy", "httpsProxy", "noProxy"} {
		if _, ok := params[key]; ok {
			hasProxy = true
		}
	}
	restart := true
	if _, ok := params["restart"]; ok {
		restart = dockerParamBool(params, "restart")
	}

	for _, mirror := range mirrors {
		if !dockerMirrorPattern.MatchString(mirror) {
			return dockerFailure(fmt.Errorf("加速源地址非法: %s", mirror))
		}
	}
	for _, proxy := range []string{httpProxy, httpsProxy} {
		if proxy != "" && !dockerProxyPattern.MatchString(proxy) {
			return dockerFailure(fmt.Errorf("代理地址非法: %s", proxy))
		}
	}
	if !dockerNoProxyPattern.MatchString(noProxy) {
		return dockerFailure(fmt.Errorf("NO_PROXY 包含非法字符"))
	}

	rootOutput, _ := m.runDockerShell(sessionID, "id -u", dockerListTimeout)
	isRoot := strings.TrimSpace(rootOutput) == "0"
	prefix := ""
	if !isRoot {
		if _, err := m.runDockerShell(sessionID, "sudo -n true", dockerListTimeout); err != nil {
			return dockerFailure(fmt.Errorf("修改系统配置需要 root 权限或免密 sudo"))
		}
		prefix = "sudo -n "
	}

	command := "true"
	if hasMirrors {
		// 保存时用同权限读取，避免文件不可读时把原有配置覆盖成只剩加速源；
		// 读取失败必须中止保存，不能把“未知”当成空配置。
		// 整个探测都走同一权限，避免非 root 时 [ -f ] 判定不到只有 root 可读的配置。
		daemonProbe := "sh -c 'if [ -f " + dockerDaemonConfig + " ]; then cat " + dockerDaemonConfig + "; else printf __LUMETERM_NO_DAEMON_JSON__; fi'"
		daemonOutput, daemonErr := m.runDockerShell(sessionID, prefix+daemonProbe, dockerListTimeout)
		if daemonErr != nil {
			return dockerFailure(fmt.Errorf("读取 %s 失败，已取消保存: %v", dockerDaemonConfig, daemonErr))
		}
		daemonExists := strings.TrimSpace(daemonOutput) != "__LUMETERM_NO_DAEMON_JSON__"
		if !daemonExists {
			daemonOutput = ""
		}
		updated, err := mergeDockerDaemonMirrors(daemonOutput, mirrors)
		if err != nil {
			return dockerFailure(err)
		}
		encoded := base64.StdEncoding.EncodeToString([]byte(updated))
		command += " && " + prefix + "mkdir -p /etc/docker"
		if daemonExists {
			command += " && " + prefix + "cp -a " + dockerDaemonConfig + " " + dockerDaemonConfig + ".bak.$(date +%Y%m%d%H%M%S)"
		}
		command += " && " + dockerAtomicReplaceCommand(prefix, "/etc/docker", dockerDaemonConfig, ".lumeterm-daemon", encoded, sha256Hex(daemonOutput), !daemonExists)
	}
	if hasProxy {
		proxyContent := buildDockerProxyDropIn(httpProxy, httpsProxy, noProxy)
		if proxyContent == "" {
			command += " && " + prefix + "rm -f " + dockerProxyDropIn
		} else {
			encoded := base64.StdEncoding.EncodeToString([]byte(proxyContent))
			command += " && " + prefix + "mkdir -p " + dockerProxyDropInDir
			command += " && if [ -f " + dockerProxyDropIn + " ]; then " + prefix + "cp -a " + dockerProxyDropIn + " " + dockerProxyDropIn + ".bak.$(date +%Y%m%d%H%M%S); fi"
			command += " && " + dockerAtomicReplaceCommand(prefix, dockerProxyDropInDir, dockerProxyDropIn, ".lumeterm-proxy", encoded, "", false)
		}
	}
	if restart {
		command += " && " + prefix + "systemctl daemon-reload && " + prefix + "systemctl restart " + dockerServiceUnit
	}

	output, err := m.runDockerShell(sessionID, command, dockerRegistryTimeout)
	if err != nil {
		return dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.TrimSpace(output)
	return result
}
