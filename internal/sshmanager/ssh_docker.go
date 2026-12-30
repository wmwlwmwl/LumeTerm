package sshmanager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Docker 管理全部通过 SSH exec + docker CLI 实现，不引入 Docker SDK。
// 这里只负责：参数白名单校验、命令构造、执行、JSON 解析。

const (
	dockerListTimeout     = 20 * time.Second
	dockerActionTimeout   = 60 * time.Second
	dockerPruneTimeout    = 2 * time.Minute
	dockerPullTimeout     = 30 * time.Minute
	dockerTransferTimeout = 10 * time.Minute
	dockerComposeTimeout  = 5 * time.Minute
	dockerComposeRoot     = "$HOME/.lumeterm/docker/compose"
	dockerMaxComposeSize  = 512 * 1024
	dockerMaxEnvSize      = 512 * 1024
	// base64 分块上限，避免单个 shell 参数超过内核 MAX_ARG_STRLEN(128KiB) 触发 E2BIG。
	dockerComposeChunkSize = 48 * 1024
)

var (
	dockerRefPattern       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	dockerImagePattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,255}$`)
	dockerComposeNamePat   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	dockerComposeFilePat   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}\.(ya?ml)$`)
	dockerHostnamePattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)
	dockerHostValuePattern = regexp.MustCompile(`^[A-Za-z0-9_.:\[\]-]+$`)
	dockerExtraHostPattern = regexp.MustCompile(`^[A-Za-z0-9_.:\[\]-]+$`)
	dockerDevicePattern    = regexp.MustCompile(`^[A-Za-z0-9_./:@-]+$`)
	dockerUlimitPattern    = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	dockerRestartPattern   = regexp.MustCompile(`^(no|always|unless-stopped|on-failure(:[0-9]+)?)$`)
)

// DockerPortSpec 端口映射；Host 为 0 表示随机宿主端口，HostIP 为空表示所有网卡。
type DockerPortSpec struct {
	Host      int
	Container int
	Protocol  string
	HostIP    string
}

type DockerVolumeMountSpec struct {
	Host      string
	Container string
	Mode      string
}

type DockerKeyValue struct {
	Key   string
	Value string
}

type DockerUlimitSpec struct {
	Name string
	Soft int64
	Hard int64
}

// DockerContainerSpec 容器创建/更新参数。
type DockerContainerSpec struct {
	Name              string
	Image             string
	Command           string
	Entrypoint        []string
	ClearEntrypoint   bool
	RestartPolicy     string
	TTY               bool
	OpenStdin         bool
	AutoRemove        bool
	Privileged        bool
	Init              bool
	ReadOnlyRootfs    bool
	Hostname          string
	Network           string
	NetworkMode       string
	StaticIP          string
	StaticIPv6        string
	NetworkAliases    []string
	NetworkGwPriority int
	DNS               []string
	ExtraHosts        []string
	Ports             []DockerPortSpec
	Volumes           []DockerVolumeMountSpec
	Env               []DockerKeyValue
	Labels            []DockerKeyValue
	Devices           []string
	Ulimits           []DockerUlimitSpec
}

func validateDockerRef(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("容器 ID 或名称为空")
	}
	if !dockerRefPattern.MatchString(trimmed) {
		return "", fmt.Errorf("容器 ID 或名称包含非法字符")
	}
	return trimmed, nil
}

func validateDockerImage(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("镜像名称为空")
	}
	if !dockerImagePattern.MatchString(trimmed) {
		return "", fmt.Errorf("镜像名称包含非法字符")
	}
	return trimmed, nil
}

func validateDockerComposeName(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("编排名称为空")
	}
	if !dockerComposeNamePat.MatchString(trimmed) {
		return "", fmt.Errorf("编排名称包含非法字符")
	}
	return trimmed, nil
}

func validateDockerRemotePath(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("路径为空")
	}
	if strings.IndexByte(trimmed, 0) >= 0 {
		return "", fmt.Errorf("路径包含非法字符")
	}
	if !strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("路径必须是绝对路径")
	}
	cleaned := path.Clean(trimmed)
	if cleaned != "/" && strings.HasPrefix(cleaned, "/..") {
		return "", fmt.Errorf("路径包含非法片段")
	}
	return cleaned, nil
}

// splitCommandArgs 解析用户输入的容器命令，支持单/双引号与反斜杠转义。
// 结果会逐项做 shell 引用后再拼进远端命令，避免命令注入到宿主机 shell。
func splitCommandArgs(input string) ([]string, error) {
	var args []string
	var current strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	hasToken := false
	for _, r := range input {
		if r == 0 {
			return nil, fmt.Errorf("命令包含非法字符")
		}
		if escaped {
			current.WriteRune(r)
			escaped = false
			hasToken = true
			continue
		}
		if inSingle {
			if r == '\'' {
				inSingle = false
			} else {
				current.WriteRune(r)
				hasToken = true
			}
			continue
		}
		if inDouble {
			switch r {
			case '"':
				inDouble = false
			case '\\':
				escaped = true
			default:
				current.WriteRune(r)
				hasToken = true
			}
			continue
		}
		switch r {
		case '\\':
			escaped = true
		case '\'':
			inSingle = true
			hasToken = true
		case '"':
			inDouble = true
			hasToken = true
		case ' ', '\t', '\n', '\r':
			if hasToken {
				args = append(args, current.String())
				current.Reset()
				hasToken = false
			}
		default:
			current.WriteRune(r)
			hasToken = true
		}
	}
	if escaped {
		return nil, fmt.Errorf("命令以转义符结尾")
	}
	if inSingle || inDouble {
		return nil, fmt.Errorf("命令引号未闭合")
	}
	if hasToken {
		args = append(args, current.String())
	}
	return args, nil
}

func buildDockerCommand(args []string) string {
	return buildContainerEngineCommand("docker", args)
}

// buildDockerRunArgs 生成 docker run 参数；镜像之后是拆分后的用户命令。
func buildDockerRunArgs(spec DockerContainerSpec) ([]string, error) {
	return buildDockerRunArgsWithExtra(spec, nil)
}

// buildDockerRunArgsWithExtra 把旧容器保留参数插到镜像之前。
func buildDockerRunArgsWithExtra(spec DockerContainerSpec, extra []string) ([]string, error) {
	image, err := validateDockerImage(spec.Image)
	if err != nil {
		return nil, err
	}
	args := []string{"run", "-d"}
	if len(spec.Entrypoint) > 0 {
		args = append(args, "--entrypoint", spec.Entrypoint[0])
	} else if spec.ClearEntrypoint {
		args = append(args, "--entrypoint", "")
	}
	if name := strings.TrimSpace(spec.Name); name != "" {
		if _, err = validateDockerRef(name); err != nil {
			return nil, fmt.Errorf("容器名称非法")
		}
		args = append(args, "--name", name)
	}
	if policy := strings.TrimSpace(spec.RestartPolicy); policy != "" {
		if !dockerRestartPattern.MatchString(policy) {
			return nil, fmt.Errorf("重启策略非法")
		}
		args = append(args, "--restart", policy)
	}
	if spec.TTY {
		args = append(args, "-t")
	}
	if spec.OpenStdin {
		args = append(args, "-i")
	}
	if spec.AutoRemove {
		args = append(args, "--rm")
	}
	if spec.Privileged {
		args = append(args, "--privileged")
	}
	if spec.Init {
		args = append(args, "--init")
	}
	if spec.ReadOnlyRootfs {
		args = append(args, "--read-only")
	}
	if hostname := strings.TrimSpace(spec.Hostname); hostname != "" {
		if !dockerHostnamePattern.MatchString(hostname) {
			return nil, fmt.Errorf("主机名非法")
		}
		args = append(args, "--hostname", hostname)
	}
	network := strings.TrimSpace(spec.Network)
	if network == "" && dockerNetworkModeIsSpecial(spec.NetworkMode) {
		network = strings.TrimSpace(spec.NetworkMode)
	}
	if network != "" {
		if strings.HasPrefix(network, "container:") {
			if _, err = validateDockerRef(strings.TrimPrefix(network, "container:")); err != nil {
				return nil, fmt.Errorf("网络名称非法")
			}
		} else if _, err = validateDockerRef(network); err != nil {
			return nil, fmt.Errorf("网络名称非法")
		}
		networkArg := network
		if spec.NetworkGwPriority != 0 && !dockerNetworkModeIsSpecial(network) {
			networkArg = "name=" + network + ",gw-priority=" + strconv.Itoa(spec.NetworkGwPriority)
		}
		args = append(args, "--network", networkArg)
	}
	if ip := strings.TrimSpace(spec.StaticIP); ip != "" {
		parsed := net.ParseIP(ip)
		if parsed == nil || parsed.To4() == nil {
			return nil, fmt.Errorf("静态 IP 非法")
		}
		args = append(args, "--ip", ip)
	}
	if ip := strings.TrimSpace(spec.StaticIPv6); ip != "" {
		if err = validateDockerStaticIPv6(ip); err != nil {
			return nil, err
		}
		args = append(args, "--ip6", ip)
	}
	for _, alias := range spec.NetworkAliases {
		alias = strings.TrimSpace(alias)
		if alias == "" {
			continue
		}
		if !dockerRefPattern.MatchString(alias) {
			return nil, fmt.Errorf("网络别名非法")
		}
		args = append(args, "--network-alias", alias)
	}
	for _, dns := range spec.DNS {
		dns = strings.TrimSpace(dns)
		if dns == "" {
			continue
		}
		if !dockerHostValuePattern.MatchString(dns) {
			return nil, fmt.Errorf("DNS 非法")
		}
		args = append(args, "--dns", dns)
	}
	for _, host := range spec.ExtraHosts {
		host = strings.TrimSpace(host)
		if host == "" {
			continue
		}
		if !dockerExtraHostPattern.MatchString(host) {
			return nil, fmt.Errorf("额外主机非法")
		}
		args = append(args, "--add-host", host)
	}
	for _, port := range spec.Ports {
		if port.Container < 1 || port.Container > 65535 {
			return nil, fmt.Errorf("容器端口非法")
		}
		protocol := strings.ToLower(strings.TrimSpace(port.Protocol))
		if protocol == "" {
			protocol = "tcp"
		}
		if protocol != "tcp" && protocol != "udp" && protocol != "sctp" {
			return nil, fmt.Errorf("端口协议非法")
		}
		hostIP := strings.TrimSpace(port.HostIP)
		if hostIP != "" {
			if net.ParseIP(hostIP) == nil {
				return nil, fmt.Errorf("宿主 IP 非法")
			}
			if strings.Contains(hostIP, ":") {
				hostIP = "[" + hostIP + "]"
			}
		}
		publish := fmt.Sprintf("%d/%s", port.Container, protocol)
		if port.Host > 0 {
			if port.Host > 65535 {
				return nil, fmt.Errorf("宿主端口非法")
			}
			publish = fmt.Sprintf("%d:%d/%s", port.Host, port.Container, protocol)
		} else if hostIP != "" {
			// 随机宿主端口也要保留绑定地址：-p 127.0.0.1::80/tcp。
			publish = ":" + publish
		}
		if hostIP != "" {
			publish = hostIP + ":" + publish
		}
		args = append(args, "-p", publish)
	}
	for _, mount := range spec.Volumes {
		host := strings.TrimSpace(mount.Host)
		containerPath := strings.TrimSpace(mount.Container)
		if host == "" || containerPath == "" {
			return nil, fmt.Errorf("挂载参数不完整")
		}
		if strings.IndexByte(host, 0) >= 0 || strings.IndexByte(containerPath, 0) >= 0 {
			return nil, fmt.Errorf("挂载参数包含非法字符")
		}
		if strings.HasPrefix(host, "/") {
			if _, err = validateDockerRemotePath(host); err != nil {
				return nil, fmt.Errorf("挂载宿主机路径非法")
			}
		} else if !dockerRefPattern.MatchString(host) {
			return nil, fmt.Errorf("挂载卷名称非法")
		}
		if !strings.HasPrefix(containerPath, "/") {
			return nil, fmt.Errorf("容器内路径必须是绝对路径")
		}
		mode := strings.ToLower(strings.TrimSpace(mount.Mode))
		if mode == "" {
			mode = "rw"
		}
		if mode != "rw" && mode != "ro" {
			return nil, fmt.Errorf("挂载模式非法")
		}
		args = append(args, "-v", host+":"+containerPath+":"+mode)
	}
	for _, item := range spec.Env {
		if strings.TrimSpace(item.Key) == "" || strings.ContainsAny(item.Key, "=\x00\n") {
			return nil, fmt.Errorf("环境变量名称非法")
		}
		if strings.IndexByte(item.Value, 0) >= 0 {
			return nil, fmt.Errorf("环境变量值非法")
		}
		args = append(args, "-e", item.Key+"="+item.Value)
	}
	for _, item := range spec.Labels {
		if strings.TrimSpace(item.Key) == "" || strings.ContainsAny(item.Key, "=\x00\n") {
			return nil, fmt.Errorf("标签名称非法")
		}
		if strings.IndexByte(item.Value, 0) >= 0 {
			return nil, fmt.Errorf("标签值非法")
		}
		args = append(args, "--label", item.Key+"="+item.Value)
	}
	for _, device := range spec.Devices {
		device = strings.TrimSpace(device)
		if device == "" {
			continue
		}
		if !dockerDevicePattern.MatchString(device) {
			return nil, fmt.Errorf("设备参数非法")
		}
		args = append(args, "--device", device)
	}
	for _, limit := range spec.Ulimits {
		name := strings.TrimSpace(limit.Name)
		if name == "" || !dockerUlimitPattern.MatchString(name) {
			return nil, fmt.Errorf("Ulimit 名称非法")
		}
		if limit.Soft < -1 || limit.Hard < -1 {
			return nil, fmt.Errorf("Ulimit 数值非法")
		}
		value := fmt.Sprintf("%s=%d", name, limit.Soft)
		if limit.Hard != 0 {
			value = fmt.Sprintf("%s=%d:%d", name, limit.Soft, limit.Hard)
		}
		args = append(args, "--ulimit", value)
	}
	args = append(args, extra...)
	args = append(args, image)
	if len(spec.Entrypoint) > 1 {
		args = append(args, spec.Entrypoint[1:]...)
	}
	if command := strings.TrimSpace(spec.Command); command != "" {
		tokens, err := splitCommandArgs(command)
		if err != nil {
			return nil, err
		}
		args = append(args, tokens...)
	}
	return args, nil
}

func parseDockerJSONLines(output string) ([]map[string]interface{}, error) {
	items := make([]map[string]interface{}, 0)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var item map[string]interface{}
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("解析 Docker 输出失败: %w", err)
		}
		items = append(items, item)
	}
	return items, nil
}

func parseDockerJSONArray(output string) ([]map[string]interface{}, error) {
	trimmed := strings.TrimSpace(output)
	start := strings.IndexByte(trimmed, '[')
	end := strings.LastIndexByte(trimmed, ']')
	if start < 0 || end <= start {
		return []map[string]interface{}{}, nil
	}
	var items []map[string]interface{}
	if err := json.Unmarshal([]byte(trimmed[start:end+1]), &items); err != nil {
		return nil, fmt.Errorf("解析 Docker 输出失败: %w", err)
	}
	if items == nil {
		return []map[string]interface{}{}, nil
	}
	return items, nil
}

func dockerErrorCode(output string, err error) string {
	var exitErr *ssh.ExitError
	exitStatus := -1
	if errors.As(err, &exitErr) {
		exitStatus = exitErr.ExitStatus()
	}
	message := strings.ToLower(output)
	if err != nil {
		message += " " + strings.ToLower(err.Error())
	}
	switch {
	case strings.Contains(message, "permission denied"):
		return "DOCKER_PERMISSION_DENIED"
	case isDockerHubAuthNetworkError(message):
		return "DOCKER_REGISTRY_AUTH_NETWORK"
	case strings.Contains(message, "cannot connect to the docker daemon") ||
		strings.Contains(message, "is the docker daemon running") ||
		strings.Contains(message, "cannot connect to podman") ||
		strings.Contains(message, "unable to connect to podman") ||
		strings.Contains(message, "looking up podman socket"):
		return "DOCKER_DAEMON_UNAVAILABLE"
	case strings.Contains(message, "docker: 'compose' is not a docker command") ||
		strings.Contains(message, "unknown command: compose") ||
		strings.Contains(message, "unknown command \"compose\"") ||
		strings.Contains(message, "looking up compose provider failed") ||
		strings.Contains(message, "no compose provider") ||
		strings.Contains(message, "podman-compose: not found") ||
		strings.Contains(message, "podman-compose: command not found") ||
		strings.Contains(message, "docker-compose: not found") ||
		strings.Contains(message, "docker-compose: command not found"):
		return "DOCKER_COMPOSE_UNAVAILABLE"
	case strings.Contains(message, "docker: not found") ||
		strings.Contains(message, "docker: command not found") ||
		strings.Contains(message, "podman: not found") ||
		strings.Contains(message, "podman: command not found") ||
		exitStatus == 127:
		return "DOCKER_UNAVAILABLE"
	case strings.Contains(message, "has active endpoints") ||
		(strings.Contains(message, "network") && (strings.Contains(message, "is in use") || strings.Contains(message, "is being used"))):
		return "DOCKER_NETWORK_IN_USE"
	case strings.Contains(message, "image is in use by a container") ||
		strings.Contains(message, "image is being used by") ||
		strings.Contains(message, "is using its referenced image") ||
		strings.Contains(message, "image used by"):
		// Podman 共享存储中的容器（含已停止与 Buildah/CRI-O 创建的外部容器）
		// 以及 Docker 的 stopped/running container 冲突都归为镜像被占用。
		return "DOCKER_IMAGE_IN_USE"
	}
	return ""
}

// isDockerHubAuthNetworkError 识别 Docker Hub 匿名 token 请求阶段的连接失败。
// 公共镜像也需要向 auth.docker.io 获取匿名 token；EOF/超时通常表示服务器端
// 网络、代理或镜像加速配置异常，而不是账号密码错误。
func isDockerHubAuthNetworkError(message string) bool {
	if !strings.Contains(message, "auth.docker.io") && !strings.Contains(message, "registry-1.docker.io") {
		return false
	}
	// HTTP 401/403/429 是认证、权限或限流响应，即使正文带有
	// "failed to authorize"/"failed to fetch anonymous token" 也不能归为代理网络错误。
	if strings.Contains(message, "401 unauthorized") || strings.Contains(message, "403 forbidden") ||
		strings.Contains(message, "429 too many requests") ||
		strings.Contains(message, "status code 401") || strings.Contains(message, "status code 403") ||
		strings.Contains(message, "status code 429") {
		return false
	}
	// 在排除明确 HTTP 拒绝后，认证 token 请求失败/EOF/超时/DNS/路由/TLS 等
	// 都说明传输链路或代理配置有问题。
	return strings.Contains(message, "failed to authorize") ||
		strings.Contains(message, "failed to fetch anonymous token") ||
		strings.Contains(message, "eof") ||
		strings.Contains(message, "timeout") ||
		strings.Contains(message, "timed out") ||
		strings.Contains(message, "context deadline exceeded") ||
		strings.Contains(message, "no such host") ||
		strings.Contains(message, "server misbehaving") ||
		strings.Contains(message, "network is unreachable") ||
		strings.Contains(message, "no route to host") ||
		strings.Contains(message, "connection refused") ||
		strings.Contains(message, "connection reset") ||
		strings.Contains(message, "tls:") ||
		strings.Contains(message, "x509:") ||
		strings.Contains(message, "handshake failure")
}

func dockerErrorMessage(output string, err error) string {
	message := strings.TrimSpace(output)
	if err != nil {
		if message == "" {
			message = strings.TrimSpace(err.Error())
		} else {
			message += "\n" + strings.TrimSpace(err.Error())
		}
	}
	if runes := []rune(message); len(runes) > 4000 {
		// 恢复/回滚指令追加在尾部，截断中间而不是只留头部。
		head := string(runes[:3000])
		tail := string(runes[len(runes)-900:])
		message = head + "\n…\n" + tail
	}
	return message
}

// dockerCommandError 对外只暴露合成后的消息（与 dockerErrorMessage 相同），同时保留原始
// 错误：dockerErrorCode 与 isChannelOpenUnavailableError 都靠 errors.As 识别退出码和
// 通道错误，用 %s 重新包装会把这些信息丢掉。
type dockerCommandError struct {
	message string
	cause   error
}

func (e *dockerCommandError) Error() string { return e.message }

func (e *dockerCommandError) Unwrap() error { return e.cause }

func dockerCommandFailure(output string, err error) error {
	return &dockerCommandError{message: dockerErrorMessage(output, err), cause: err}
}

func dockerResult(success bool, code string, message string, channelBusy bool) map[string]interface{} {
	return map[string]interface{}{
		"success":     success,
		"code":        code,
		"message":     message,
		"channelBusy": channelBusy,
	}
}

func dockerFailure(err error) map[string]interface{} {
	return dockerResult(false, "", strings.TrimSpace(err.Error()), false)
}

// runDockerShell 执行已构造好的完整命令（调用方负责引用所有外部输入）。
func (m *SSHManager) runDockerShell(sessionID string, command string, timeout time.Duration) (string, error) {
	client, _, err := m.GetClientEntry(sessionID)
	if err != nil {
		return "", err
	}
	var output string
	var commandErr error
	for attempt := 0; attempt < 3; attempt++ {
		output, commandErr = m.ExecuteCmdWithClientContextTimeout(context.Background(), client, command, timeout)
		if commandErr == nil || !isChannelOpenUnavailableError(commandErr) {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 180 * time.Millisecond)
	}
	return output, commandErr
}

func (m *SSHManager) runDocker(sessionID string, args []string, timeout time.Duration) (string, error) {
	engine, err := m.containerEngine(sessionID)
	if err != nil {
		return "", err
	}
	return m.runDockerShell(sessionID, engine.command(args), timeout)
}

// runDockerWithEngine 使用调用方已快照的引擎执行命令。多步操作必须复用它，
// 不能在处理中途再次解析缓存，否则用户切换引擎会把同一事务拆到两个后端。
func (m *SSHManager) runDockerWithEngine(sessionID string, engine containerEngine, args []string, timeout time.Duration) (string, error) {
	return m.runDockerShell(sessionID, engine.command(args), timeout)
}

func (m *SSHManager) runDockerActionWithEngine(sessionID string, engine containerEngine, args []string, timeout time.Duration) map[string]interface{} {
	output, err := m.runDockerWithEngine(sessionID, engine, args, timeout)
	if err != nil {
		return dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.TrimSpace(output)
	return result
}

func (m *SSHManager) dockerCommandForSession(sessionID string, args []string) (string, error) {
	engine, err := m.containerEngine(sessionID)
	if err != nil {
		return "", err
	}
	return engine.command(args), nil
}

func dockerItemsToInterface(items []map[string]interface{}) []interface{} {
	result := make([]interface{}, 0, len(items))
	for _, item := range items {
		result = append(result, item)
	}
	return result
}

// dockerListArgs 返回各类资源列表命令；network/volume 子命令是单数形式。
func dockerListArgs(kind string) []string {
	switch kind {
	case "containers":
		return []string{"ps", "-a", "--format", "{{json .}}"}
	case "images":
		return []string{"image", "ls", "--format", "{{json .}}"}
	case "volumes":
		return []string{"volume", "ls", "-q"}
	default:
		return []string{"network", "ls", "-q"}
	}
}
