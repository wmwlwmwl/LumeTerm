package sshmanager

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"path"
	"regexp"
	"sort"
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

// ListDockerResources 返回统一 payload：success/code/message/items/channelBusy。
func (m *SSHManager) ListDockerResources(sessionID string, kind string) (map[string]interface{}, error) {
	switch kind {
	case "containers", "images", "networks", "volumes":
	case "compose":
		return m.listDockerCompose(sessionID), nil
	default:
		return dockerFailure(fmt.Errorf("不支持的 Docker 资源类型: %s", kind)), nil
	}
	engine, engineErr := m.containerEngine(sessionID)
	if engineErr != nil {
		result := dockerResult(false, dockerErrorCode("", engineErr), dockerErrorMessage("", engineErr), isChannelOpenUnavailableError(engineErr))
		result["items"] = []interface{}{}
		return result, nil
	}
	args := dockerListArgsForEngine(engine, kind)
	output, err := m.runDockerWithEngine(sessionID, engine, args, dockerListTimeout)
	if err != nil {
		result := dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
		result["items"] = []interface{}{}
		return result, nil
	}
	var items []map[string]interface{}
	switch kind {
	case "containers", "images":
		if engine.Kind == containerEnginePodman {
			items, err = parseDockerJSONArray(output)
			if err == nil {
				if kind == "containers" {
					items = normalizePodmanContainerRows(items)
				} else {
					items = normalizePodmanImageRows(items)
				}
			}
		} else {
			items, err = parseDockerJSONLines(output)
		}
	case "networks":
		items, err = m.inspectDockerIDs(sessionID, engine, "network", output)
		if err == nil && engine.Kind == containerEnginePodman {
			items = normalizePodmanNetworkRows(items)
			m.attachPodmanNetworkContainers(sessionID, engine, items)
		}
	case "volumes":
		items, err = m.inspectDockerIDs(sessionID, engine, "volume", output)
	}
	if err != nil {
		result := dockerResult(false, "", strings.TrimSpace(err.Error()), false)
		result["items"] = []interface{}{}
		return result, nil
	}
	result := dockerResult(true, "", "", false)
	result["items"] = dockerItemsToInterface(items)
	return result, nil
}

// inspectDockerIDs 先拿到 ID 列表，再一次性 inspect，补齐子网/挂载点等字段。
func (m *SSHManager) inspectDockerIDs(sessionID string, engine containerEngine, kind string, listOutput string) ([]map[string]interface{}, error) {
	ids := make([]string, 0)
	for _, line := range strings.Split(listOutput, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			ids = append(ids, line)
		}
	}
	if len(ids) == 0 {
		return []map[string]interface{}{}, nil
	}
	args := append([]string{kind, "inspect"}, ids...)
	output, err := m.runDockerWithEngine(sessionID, engine, args, dockerListTimeout)
	if err != nil && strings.TrimSpace(output) == "" {
		return nil, err
	}
	return parseDockerJSONArray(output)
}

func (m *SSHManager) listDockerCompose(sessionID string) map[string]interface{} {
	engine, engineErr := m.containerEngine(sessionID)
	if engineErr != nil {
		result := dockerResult(false, dockerErrorCode("", engineErr), dockerErrorMessage("", engineErr), isChannelOpenUnavailableError(engineErr))
		result["items"] = []interface{}{}
		return result
	}
	if engine.Kind == containerEnginePodman && !engine.Ready {
		result := dockerResult(false, "DOCKER_DAEMON_UNAVAILABLE", engine.Error, false)
		result["items"] = []interface{}{}
		return result
	}
	statusByName := make(map[string]map[string]interface{})
	statusFromContainerLabels := false
	if engine.Kind == containerEngineDocker || engine.composeListSupported() {
		output, err := m.runDockerWithEngine(sessionID, engine, []string{"compose", "ls", "-a", "--format", "json"}, dockerListTimeout)
		code := dockerErrorCode(output, err)
		if err == nil {
			if items, parseErr := parseDockerJSONArray(output); parseErr == nil {
				statusByName = indexComposeStatus(items)
			}
		} else if engine.Kind == containerEngineDocker && code != "DOCKER_COMPOSE_UNAVAILABLE" {
			result := dockerResult(false, code, dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
			result["items"] = []interface{}{}
			return result
		}
	}
	if engine.Kind == containerEnginePodman && len(statusByName) == 0 && engine.Ready {
		// 独立 podman-compose 不支持 ls 时，容器标签是发现外部项目的唯一来源。
		// 查询/解析失败不能把结果当成“完整的空列表”返回，否则没有应用记录的
		// 外部项目会静默消失，用户看到的是可重试错误之外的错误列表状态。
		output, err := m.runDockerWithEngine(sessionID, engine, []string{"ps", "-a", "--format", "json"}, dockerListTimeout)
		if err != nil {
			result := dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
			result["items"] = []interface{}{}
			return result
		}
		items, parseErr := parseDockerJSONArray(output)
		if parseErr != nil {
			result := dockerResult(false, "", "解析容器列表失败: "+parseErr.Error(), false)
			result["items"] = []interface{}{}
			return result
		}
		statusByName = podmanComposeStatusFromContainerItems(items)
		statusFromContainerLabels = len(statusByName) > 0
	}
	if statusFromContainerLabels {
		m.verifyPodmanComposeConfigFiles(sessionID, statusByName)
	}

	dirOutput, dirErr := m.runDockerShell(sessionID, composeListDirectoriesCommand(), dockerListTimeout)
	if dirErr != nil {
		result := dockerResult(false, dockerErrorCode(dirOutput, dirErr), dockerErrorMessage(dirOutput, dirErr), isChannelOpenUnavailableError(dirErr))
		result["items"] = []interface{}{}
		return result
	}
	records, recordErr := m.readDockerComposeProjectRecords(sessionID)
	if recordErr != nil {
		result := dockerResult(false, "", "读取自定义项目记录失败: "+recordErr.Error(), isChannelOpenUnavailableError(recordErr))
		result["items"] = []interface{}{}
		return result
	}
	m.reconcileDockerComposeRecordPaths(sessionID, statusByName, records)
	// 托管根物理路径只解析一次，供合并逻辑判断记录是否属于默认托管目录。
	managedRoot := ""
	if len(records) > 0 {
		if root, ok := m.managedComposeRoot(sessionID); ok {
			managedRoot = root
		}
	}
	itemsRaw := buildDockerComposeItems(dirOutput, statusByName)
	itemsRaw = applyDockerComposeProjectRecords(itemsRaw, records, statusByName, managedRoot)
	applyDockerComposeConfigConflicts(itemsRaw, statusByName)
	items := make([]interface{}, 0)
	for _, item := range itemsRaw {
		items = append(items, item)
	}
	result := dockerResult(true, "", "", false)
	result["items"] = items
	return result
}

// verifyPodmanComposeConfigFiles 校验从容器标签还原出的候选路径确实存在。
// 标签只能反推候选路径；实际文件不存在（典型是首文件为软链接且真实文件名不同）时
// 清空 ConfigFiles，让项目降级成“路径未知、不可操作”，不能把错误 -f 交给 Compose。
func (m *SSHManager) verifyPodmanComposeConfigFiles(sessionID string, statusByName map[string]map[string]interface{}) {
	for _, item := range statusByName {
		if conflict, _ := item["ConfigConflict"].(bool); conflict {
			continue
		}
		rawFiles := strings.TrimSpace(toDockerString(item["ConfigFiles"]))
		if rawFiles == "" {
			continue
		}
		checks := make([]string, 0)
		for _, file := range strings.Split(rawFiles, ",") {
			if file = strings.TrimSpace(file); file != "" {
				checks = append(checks, "test -f "+shellQuotePath(file))
			}
		}
		if len(checks) == 0 {
			item["ConfigFiles"] = ""
			continue
		}
		if _, checkErr := m.runDockerShell(sessionID, strings.Join(checks, " && "), dockerListTimeout); checkErr != nil {
			item["ConfigFiles"] = ""
		}
	}
}

// applyDockerComposeConfigConflicts 把 Podman 容器标签中互相冲突的配置集传播到最终列表项，
// 包括项目记录合并/补齐出来的卡片。冲突项目保留名称与状态用于展示，但不携带可执行路径，
// 前端据此禁用详情、编辑、启动、停止和删除，直到用户用命令行解决标签分歧。
func applyDockerComposeConfigConflicts(items []map[string]interface{}, statusByName map[string]map[string]interface{}) {
	for _, item := range items {
		status := statusByName[toDockerString(item["Name"])]
		if conflict, _ := status["ConfigConflict"].(bool); !conflict {
			continue
		}
		item["ConfigConflict"] = true
		item["ConfigFiles"] = ""
		item["ConfigFileList"] = []string{}
	}
}

func indexComposeStatus(items []map[string]interface{}) map[string]map[string]interface{} {
	statusByName := make(map[string]map[string]interface{}, len(items))
	for _, item := range items {
		name := strings.TrimSpace(toDockerString(item["Name"]))
		if name != "" {
			statusByName[name] = item
		}
	}
	return statusByName
}

// buildDockerComposeItems 合并目录列表与 docker compose ls 状态。
// compose ls 里不在托管目录下的项目也会列出（从 ConfigFiles 推导目录）。
func buildDockerComposeItems(dirOutput string, statusByName map[string]map[string]interface{}) []map[string]interface{} {
	items := make([]map[string]interface{}, 0)
	merged := make(map[string]bool)
	for _, line := range strings.Split(dirOutput, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		name := strings.TrimSpace(parts[0])
		if name == "" {
			continue
		}
		createdAt := int64(0)
		if len(parts) > 1 {
			if parsed, parseErr := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64); parseErr == nil {
				createdAt = parsed
			}
		}
		managedDir := ""
		if len(parts) > 2 {
			managedDir = strings.TrimRight(strings.TrimSpace(parts[2]), "/")
		}
		status := "unknown"
		configFiles := ""
		if matched, ok := statusByName[name]; ok {
			configFiles = toDockerString(matched["ConfigFiles"])
			// 只有配置路径确实在这个托管目录里才合并；同名外部项目不能借走 Managed 身份。
			if configFiles == "" || managedDir == "" || dockerComposeConfigFilesInDir(configFiles, managedDir) {
				status = toDockerString(matched["Status"])
				merged[name] = true
			} else {
				configFiles = ""
			}
		}
		items = append(items, map[string]interface{}{
			"Name":           name,
			"Path":           dockerComposeRoot + "/" + name,
			"Status":         status,
			"ConfigFiles":    configFiles,
			"ConfigFileList": dockerComposeConfigFileListInDir(configFiles, managedDir),
			"CreatedAt":      createdAt,
			"Managed":        true,
		})
	}
	externalNames := make([]string, 0)
	for name := range statusByName {
		if !merged[name] && name != "" {
			externalNames = append(externalNames, name)
		}
	}
	sort.Strings(externalNames)
	for _, name := range externalNames {
		matched := statusByName[name]
		configFiles := toDockerString(matched["ConfigFiles"])
		items = append(items, map[string]interface{}{
			"Name":           name,
			"Path":           composeDirOfConfigFiles(configFiles),
			"Status":         toDockerString(matched["Status"]),
			"ConfigFiles":    configFiles,
			"ConfigFileList": splitDockerComposeConfigFiles(configFiles),
			"CreatedAt":      int64(0),
			"Managed":        false,
		})
	}
	return items
}

// splitDockerComposeConfigFiles 把 compose ls 的逗号分隔 ConfigFiles 拆成列表。
// 仅用于没有项目记录、无法用记录目录消歧的场景：单文件路径本身含逗号时 Compose
// 的输出无法无歧义还原，有项目记录的项目走 dockerComposeConfigFileListInDir。
func splitDockerComposeConfigFiles(configFiles string) []string {
	files := make([]string, 0)
	for _, part := range strings.Split(configFiles, ",") {
		if item := strings.TrimSpace(part); item != "" {
			files = append(files, item)
		}
	}
	return files
}

// dockerComposeConfigFileListInDir 在已知项目目录时还原配置文件列表，避免目录名里的
// 逗号被当成列表分隔符。目录前缀匹配成功时只拆分目录之后的部分再拼回目录；否则回落
// 到普通逗号拆分。
func dockerComposeConfigFileListInDir(configFiles string, dir string) []string {
	trimmedFiles := strings.TrimSpace(configFiles)
	trimmedDir := strings.TrimRight(strings.TrimSpace(dir), "/")
	if trimmedFiles == "" {
		return []string{}
	}
	if trimmedDir != "" && strings.HasPrefix(trimmedFiles, trimmedDir+"/") {
		rest := trimmedFiles[len(trimmedDir)+1:]
		first := rest
		if comma := strings.IndexByte(rest, ','); comma >= 0 {
			first = rest[:comma]
		}
		if first != "" && first != "." && first != ".." && !strings.HasPrefix(first, "/") && !strings.Contains("/"+first, "/../") {
			files := make([]string, 0)
			// 列表里后续的绝对路径（如 /srv/a,b/override.yaml）本身也可能含逗号：
			// 只有逗号后面紧跟 "/" 才是下一项的开头，不能把所有逗号都当分隔符。
			for len(rest) > 0 {
				cut := -1
				for i := 0; i < len(rest); i++ {
					if rest[i] == ',' && i+1 < len(rest) && rest[i+1] == '/' {
						cut = i
						break
					}
				}
				item := rest
				if cut >= 0 {
					item = rest[:cut]
				}
				if item = strings.TrimSpace(item); item != "" {
					if strings.HasPrefix(item, "/") {
						files = append(files, item)
					} else {
						files = append(files, trimmedDir+"/"+item)
					}
				}
				if cut < 0 {
					break
				}
				rest = rest[cut+1:]
			}
			return files
		}
	}
	return splitDockerComposeConfigFiles(trimmedFiles)
}

// dockerComposeConfigFilesInDir 判断 compose ls 报告的 ConfigFiles 是否位于 dir 中。
// 除了按路径目录比较，也接受 dir+"/" 前缀：目录名本身含逗号时按逗号拆分会得到错误
// 目录，前缀匹配才能正确识别项目记录对应的项目。
func dockerComposeConfigFilesInDir(configFiles string, dir string) bool {
	trimmedFiles := strings.TrimSpace(configFiles)
	trimmedDir := strings.TrimRight(strings.TrimSpace(dir), "/")
	if trimmedFiles == "" {
		return true
	}
	if trimmedDir == "" {
		return false
	}
	if strings.HasPrefix(trimmedFiles, trimmedDir+"/") {
		rest := trimmedFiles[len(trimmedDir)+1:]
		first := rest
		if comma := strings.IndexByte(rest, ','); comma >= 0 {
			first = rest[:comma]
		}
		if first != "" && first != "." && first != ".." && !strings.HasPrefix(first, "/") && !strings.Contains("/"+first, "/../") {
			return true
		}
	}
	return path.Dir(composeFirstConfigFile(trimmedFiles)) == trimmedDir
}

// composeFirstConfigFile 取 docker compose ls 的 ConfigFiles（可能逗号分隔）里的第一个文件。
func composeFirstConfigFile(configFiles string) string {
	for _, part := range strings.Split(configFiles, ",") {
		if part = strings.TrimSpace(part); part != "" {
			return part
		}
	}
	return ""
}

// composeDirOfConfigFiles 从 compose ls 的 ConfigFiles（可能逗号分隔多个）取第一个文件所在目录。
func composeDirOfConfigFiles(configFiles string) string {
	if first := composeFirstConfigFile(configFiles); first != "" {
		return path.Dir(first)
	}
	return ""
}

func composeListDirectoriesCommand() string {
	// 只列出仍含 compose 文件的目录：删除项目后若目录里还有用户数据，
	// 不应继续作为空项目出现在列表里。
	return "for d in \"$HOME\"/.lumeterm/docker/compose/*/; do [ -d \"$d\" ] || continue; has=0; for f in \"$d\"docker-compose.yml \"$d\"docker-compose.yaml \"$d\"compose.yml \"$d\"compose.yaml \"$d\"*.yml \"$d\"*.yaml; do [ -f \"$f\" ] && has=1 && break; done; [ \"$has\" = \"1\" ] || continue; n=${d%/}; n=${n##*/}; t=$(stat -c %Y \"$d\" 2>/dev/null || echo 0); printf '%s\\t%s\\t%s\\n' \"$n\" \"$t\" \"${d%/}\"; done"
}

// composeDefaultFileNames 是 docker compose 自动识别的配置文件名（含自动合并的 override）。
// 新建项目必须全部避开，否则 compose.yaml 的优先级会让写好的 docker-compose.yml 被忽略。
var composeDefaultFileNames = []string{
	"docker-compose.yml", "docker-compose.yaml", "docker-compose.override.yml", "docker-compose.override.yaml",
	"compose.yaml", "compose.yml", "compose.override.yaml", "compose.override.yml",
	// podman-compose 1.x 还会自动加载这些默认文件；新建项目若漏检会与已有栈合并。
	"podman-compose.yaml", "podman-compose.yml", "podman-compose.override.yaml", "podman-compose.override.yml",
	"container-compose.yml", "container-compose.yaml", "container-compose.override.yml", "container-compose.override.yaml",
}

func composeFileExistsProbe(dirExpr string) string {
	probe := ""
	for _, name := range composeDefaultFileNames {
		probe += "if [ -e " + dirExpr + "/" + name + " ]; then printf yes; fi; "
	}
	return probe
}

func composeProjectDir(name string) string {
	return `"$HOME/.lumeterm/docker/compose/` + name + `"`
}

// escapeDoubleQuoted 转义双引号内的 shell 特殊字符，避免路径注入。
func escapeDoubleQuoted(value string) string {
	replacer := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "$", "\\$", "`", "\\`")
	return replacer.Replace(value)
}

// composePathExpr 把目录转成安全的 shell 表达式：支持绝对路径、~/ 与 $HOME/。
func composePathExpr(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("目录为空")
	}
	if len(trimmed) > 4096 {
		return "", fmt.Errorf("目录过长")
	}
	if strings.ContainsAny(trimmed, "\x00\n\r") {
		return "", fmt.Errorf("目录包含非法字符")
	}
	switch {
	case trimmed == "~" || trimmed == "$HOME":
		return `"$HOME"`, nil
	case strings.HasPrefix(trimmed, "~/"):
		return `"$HOME/` + escapeDoubleQuoted(trimmed[2:]) + `"`, nil
	case strings.HasPrefix(trimmed, "$HOME/"):
		return `"$HOME/` + escapeDoubleQuoted(trimmed[len("$HOME/"):]) + `"`, nil
	case strings.HasPrefix(trimmed, "/"):
		if strings.Contains(trimmed, "/..") {
			// ".."段可能在远端跨符号链接解析，提前折叠会把路径指向另一个恰好
			// 同名的文件；保留原样，让远端按与原始调用一致的语义解析。
			return shellQuotePath(trimmed), nil
		}
		return shellQuotePath(path.Clean(trimmed)), nil
	default:
		return "", fmt.Errorf("目录必须是绝对路径或以 ~ 开头")
	}
}

// composeAdjacentFilePath 取 Compose 文件同目录相邻文件（如 .env）的原始路径。
// 不能用 path.Dir 先生成目录：path.Dir 会词法清理 "link/.."，而 Compose 文件本身
// 保留原始路径交给远端按符号链接语义解析，两者会落到不同目录。这里只去掉最后的
// 文件名段，其余原样交给 composePathExpr。
func composeAdjacentFilePath(filePath string, name string) string {
	trimmed := strings.TrimSpace(filePath)
	if slash := strings.LastIndex(trimmed, "/"); slash >= 0 {
		return trimmed[:slash] + "/" + name
	}
	return name
}

// composeRawDirPath 取 Compose 文件所在的原始目录段：与 composeAdjacentFilePath 一样
// 只去掉最后的文件名段，不做词法清理，供保存时把 .env 和临时文件放到目标文件真正
// 所在的目录。
func composeRawDirPath(filePath string) string {
	trimmed := strings.TrimSpace(filePath)
	slash := strings.LastIndex(trimmed, "/")
	switch {
	case slash < 0:
		return ""
	case slash == 0:
		return "/"
	default:
		return trimmed[:slash]
	}
}

// composeEditorTargetExprs 在调用方带上编辑器实际读取的配置文件路径（configPath）时，
// 返回与之一致的写入表达式：compose 文件、同目录 .env 以及放置临时文件的目录。
// 外部项目的配置路径可能带 "link/.." 段：列表给出的 dir 是词法清理后的目录，按
// dir/fileName 写入会落到另一个文件，也对不上 ReadDockerCompose 按原始路径读取的
// 同目录 .env。原始路径必须与 dir/fileName 词法一致才采用，否则返回 ok=false，
// 不让 configPath 把写入范围扩大到别的目录或文件。
func composeEditorTargetExprs(params map[string]interface{}, targetName string) (target string, env string, fileDir string, ok bool) {
	rawFile := strings.TrimSpace(dockerParamString(params, "configPath"))
	dir := strings.TrimSpace(dockerParamString(params, "dir"))
	if rawFile == "" || dir == "" {
		return "", "", "", false
	}
	if path.Base(rawFile) != targetName || path.Dir(rawFile) != path.Clean(dir) {
		return "", "", "", false
	}
	rawDir := composeRawDirPath(rawFile)
	fileExpr, err := composePathExpr(rawFile)
	if err != nil {
		return "", "", "", false
	}
	envExpr, err := composePathExpr(rawDir + "/.env")
	if err != nil {
		return "", "", "", false
	}
	dirExpr, err := composePathExpr(rawDir)
	if err != nil {
		return "", "", "", false
	}
	return fileExpr, envExpr, dirExpr, true
}

// composeDirExpr 取参数里的项目目录；缺省回落到托管目录。
func composeDirExpr(params map[string]interface{}, name string) (string, error) {
	dir := dockerParamString(params, "dir")
	if dir == "" {
		return composeProjectDir(name), nil
	}
	return composePathExpr(dir)
}

// isManagedComposeDir 判断项目目录是否由本应用托管（可安全删除）。
// 必须是托管根目录的子目录，根目录本身或同前缀的其他目录都不算。
func isManagedComposeDir(dir string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(dir), "/")
	if trimmed == "" {
		// 空目录无法证明归属，不能据此删除/移动任何目录。
		return false
	}
	for _, root := range []string{"$HOME/.lumeterm/docker/compose", "~/.lumeterm/docker/compose"} {
		if strings.HasPrefix(trimmed, root+"/") {
			// 托管根之后出现 .. 会逃逸到根外，不能按托管目录删除。
			if strings.Contains("/"+strings.TrimPrefix(trimmed, root+"/")+"/", "/../") {
				return false
			}
			return true
		}
	}
	return false
}

// InspectDockerResource 返回原始 JSON 与第一项解析结果。
func (m *SSHManager) InspectDockerResource(sessionID string, kind string, ref string) (map[string]interface{}, error) {
	var normalizedRef string
	var err error
	switch kind {
	case "containers", "networks", "volumes":
		normalizedRef, err = validateDockerRef(ref)
	case "images":
		normalizedRef, err = validateDockerImage(ref)
	default:
		return dockerFailure(fmt.Errorf("不支持的 Docker 资源类型: %s", kind)), nil
	}
	if err != nil {
		return dockerFailure(err), nil
	}
	output, commandErr := m.runDocker(sessionID, []string{"inspect", normalizedRef}, dockerListTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr)), nil
	}
	items, parseErr := parseDockerJSONArray(output)
	if parseErr != nil {
		return dockerFailure(parseErr), nil
	}
	result := dockerResult(true, "", "", false)
	result["raw"] = output
	if len(items) > 0 {
		result["item"] = items[0]
	}
	return result, nil
}

// ReadDockerCompose 读取指定 compose 文件与同目录下的 .env。
func (m *SSHManager) ReadDockerCompose(sessionID string, filePath string) (map[string]interface{}, error) {
	cleaned := strings.TrimSpace(filePath)
	if cleaned == "" {
		return dockerFailure(fmt.Errorf("路径为空")), nil
	}
	fileExpr, err := composePathExpr(cleaned)
	if err != nil {
		return dockerFailure(err), nil
	}
	envExpr, err := composePathExpr(composeAdjacentFilePath(cleaned, ".env"))
	if err != nil {
		return dockerFailure(err), nil
	}
	// YAML 必须能读到；.env 允许不存在，但存在却读不了也要报错，不能显示成空白。
	// 分两次读取，避免用固定分隔符时被 YAML 内容自身的文本碰撞截断。
	output, commandErr := m.runDockerShell(sessionID, "cat "+fileExpr+" || exit 1", dockerListTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr)), nil
	}
	envOutput, envErr := m.runDockerShell(sessionID, "if [ -f "+envExpr+" ]; then printf E; cat "+envExpr+" || exit 1; else printf M; fi", dockerListTimeout)
	if envErr != nil {
		return dockerResult(false, dockerErrorCode(envOutput, envErr), dockerErrorMessage(envOutput, envErr), isChannelOpenUnavailableError(envErr)), nil
	}
	env := ""
	envExists := false
	if strings.HasPrefix(envOutput, "E") {
		env = envOutput[1:]
		envExists = true
	} else if envOutput != "M" {
		return dockerFailure(fmt.Errorf("无法读取 .env 内容")), nil
	}
	result := dockerResult(true, "", "", false)
	result["content"] = output
	result["env"] = env
	// .env 不存在与存在但为空是两种加载状态；保存时据此校验“加载时不存在的
	// 文件仍不存在”，不能把空内容误当成已存在的空文件。
	result["envExists"] = envExists
	return result, nil
}

// dockerOperationMutates 标记会改变远端容器、镜像、网络、卷、文件或守护进程配置的操作。
// 这些操作在执行开始时锁定一次引擎，并校验前端声明的期望引擎，避免 engine.select
// 并发切换后把旧页面针对 Docker 的请求执行到 Podman（或反过来）。
func dockerOperationMutates(action string) bool {
	switch action {
	case "container.start", "container.stop", "container.restart", "container.pause", "container.unpause", "container.kill",
		"container.rename", "container.remove", "container.prune", "container.create", "container.update",
		"image.pull", "image.remove", "image.prune", "image.export", "image.import",
		"network.create", "network.remove", "network.prune",
		"volume.create", "volume.remove", "volume.prune",
		"compose.save", "compose.up", "compose.down", "compose.remove",
		"registry.save":
		return true
	}
	return false
}

// DockerOperation 统一执行所有修改类操作。
func (m *SSHManager) DockerOperation(sessionID string, action string, params map[string]interface{}) (map[string]interface{}, error) {
	var engine containerEngine
	if dockerOperationMutates(action) {
		var engineErr error
		engine, engineErr = m.containerEngine(sessionID)
		if engineErr != nil {
			// 探测失败也要保留错误码与通道繁忙分类，前端才能给出可重试的本地化提示，
			// 不能降级成无码的 dockerFailure。
			return dockerResult(false, dockerErrorCode("", engineErr), dockerErrorMessage("", engineErr), isChannelOpenUnavailableError(engineErr)), nil
		}
		if err := validateExpectedContainerEngine(engine, params); err != nil {
			return dockerFailure(err), nil
		}
	}
	switch action {
	case "engine.info":
		return m.containerEngineInfo(sessionID), nil
	case "engine.select":
		return m.selectContainerEngine(sessionID, dockerParamString(params, "engine")), nil
	case "engine.transfer":
		// 终端重连后换了 id（根标签页已关闭时，剩下的第一个标签页顶替根终端）：把 params.from
		// 指出的旧 id 上明确选择的偏好转到 sessionID，后端同时回收旧 id 的记录。
		if err := m.transferContainerEnginePreference(dockerParamString(params, "from"), sessionID); err != nil {
			return dockerFailure(err), nil
		}
		return dockerResult(true, "", "", false), nil
	case "engine.forget":
		// 终端 id 退役之后（终端自己结束、重连时未能重开）回收它们留下的引擎状态。这些终端
		// 已经不在，不需要断开；也不能走 DisconnectAndForget，那会连带清掉所属连接的重连记录。
		// sessionID 不参与：动作不依赖任何在线会话。
		ids := dockerParamStringList(params, "ids")
		if len(ids) == 0 {
			return dockerFailure(fmt.Errorf("终端 id 不能为空")), nil
		}
		for _, id := range ids {
			m.forgetContainerEngineState(id)
		}
		return dockerResult(true, "", "", false), nil
	case "container.start", "container.stop", "container.restart", "container.pause", "container.unpause", "container.kill":
		return m.dockerContainerSimpleAction(sessionID, engine, action, params), nil
	case "container.rename":
		return m.dockerContainerRename(sessionID, engine, params), nil
	case "container.remove":
		ref, err := dockerParamRef(params, "id")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"rm", "-f", ref}, dockerActionTimeout), nil
	case "container.prune":
		return m.runDockerActionWithEngine(sessionID, engine, []string{"container", "prune", "-f"}, dockerPruneTimeout), nil
	case "container.create":
		return m.dockerContainerCreate(sessionID, engine, params), nil
	case "container.update":
		return m.dockerContainerUpdate(sessionID, engine, params), nil
	case "container.logs":
		return m.dockerContainerLogs(sessionID, params), nil
	case "container.stats":
		return m.dockerContainerStats(sessionID), nil
	case "image.pull":
		ref, err := dockerParamImage(params, "ref")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"pull", ref}, dockerPullTimeout), nil
	case "image.remove":
		ref, err := dockerParamImage(params, "ref")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"rmi", ref}, dockerActionTimeout), nil
	case "image.prune":
		return m.dockerImagePrune(sessionID, engine, dockerParamBool(params, "all")), nil
	case "image.export":
		return m.dockerImageExport(sessionID, engine, params), nil
	case "image.import":
		return m.dockerImageImport(sessionID, engine, params), nil
	case "image.updates":
		return m.dockerImageUpdates(sessionID), nil
	case "network.create":
		return m.dockerNetworkCreate(sessionID, engine, params), nil
	case "network.remove":
		ref, err := dockerParamRef(params, "id")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"network", "rm", ref}, dockerActionTimeout), nil
	case "network.prune":
		return m.runDockerActionWithEngine(sessionID, engine, []string{"network", "prune", "-f"}, dockerPruneTimeout), nil
	case "volume.create":
		return m.dockerVolumeCreate(sessionID, engine, params), nil
	case "volume.remove":
		ref, err := dockerParamRef(params, "name")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"volume", "rm", ref}, dockerActionTimeout), nil
	case "volume.prune":
		return m.dockerVolumePrune(sessionID, engine), nil
	case "compose.save":
		return m.dockerComposeSave(sessionID, engine, params), nil
	case "compose.up":
		return m.dockerComposeUp(sessionID, engine, params), nil
	case "compose.down":
		return m.dockerComposeDown(sessionID, engine, params), nil
	case "compose.remove":
		return m.dockerComposeRemove(sessionID, engine, params), nil
	case "compose.browse":
		return m.dockerComposeBrowse(sessionID, params), nil
	case "registry.info":
		return m.dockerRegistryInfo(sessionID), nil
	case "registry.save":
		return m.dockerRegistrySave(sessionID, engine, params), nil
	}
	return dockerFailure(fmt.Errorf("不支持的操作: %s", action)), nil
}

// dockerImagePruneArgs 返回镜像清理参数。默认只清理无标签的悬空镜像；
// all 为 true 时使用 -a，会同时清理未被任何容器使用的带标签镜像。
func dockerImagePruneArgs(all bool) []string {
	if all {
		return []string{"image", "prune", "-a", "-f"}
	}
	return []string{"image", "prune", "-f"}
}

// dockerImagePrune 先记录清理前的镜像 ID，再按输出中真正消失的镜像 ID 统计数量。
// Docker 的 prune 输出会为同一个镜像打印多条 `deleted:`（镜像本体与被删除的层），
// 直接按行数统计会把 1 个镜像误报成多个。
func (m *SSHManager) dockerImagePrune(sessionID string, engine containerEngine, all bool) map[string]interface{} {
	if engine.Kind == containerEnginePodman && all {
		if !dockerAPIVersionAtLeast(engine.Version, 4, 3) {
			return dockerFailure(fmt.Errorf("当前 Podman 版本为 %s，清理未使用镜像需要 Podman 4.3 或更高版本", strings.TrimSpace(engine.Version)))
		}
		return m.podmanUnusedImagePrune(sessionID, engine)
	}
	existingIDs, err := m.dockerImageIDsForPrune(sessionID, engine)
	if err != nil {
		return dockerResult(false, dockerErrorCode("", err), dockerErrorMessage("", err), isChannelOpenUnavailableError(err))
	}
	result := m.runDockerActionWithEngine(sessionID, engine, dockerImagePruneArgs(all), dockerPruneTimeout)
	if success, _ := result["success"].(bool); success {
		result["count"] = dockerImagePruneRemovedCount(toDockerString(result["output"]), existingIDs)
	}
	return result
}

const (
	podmanImagePruneJournalRoot      = "$HOME/.lumeterm/docker/podman-image-prune-journal"
	podmanImagePruneLockParent       = "$HOME/.lumeterm/docker"
	podmanImagePruneLockName         = "podman-image-prune.lock"
	podmanImagePruneUntagGuardName   = "podman-image-prune-untag.guard"
	podmanImagePruneLockedMarker     = "__LUMETERM_PRUNE_LOCKED__"
	podmanImagePruneLockLostMarker   = "__LUMETERM_PRUNE_LOCK_LOST__"
	podmanImagePruneUntagBusyMarker  = "__LUMETERM_PRUNE_UNTAG_BUSY__"
	podmanImagePruneLockStaleSeconds = 300
)

// podmanImagePruneLockExpr 是账户级远端清理锁目录的 shell 表达式。同一 SSH 账户的
// 所有终端共享 $HOME，因此不同终端/进程的清理、恢复与记录清理都会在这个锁上串行化。
// 过期时间必须大于清理流程中单条远端命令的最长超时（dockerPruneTimeout 2 分钟），
// 并留有裕量：每次带守卫的命令开始时都会刷新锁目录 mtime，持锁进程异常退出后
// 锁超过 5 分钟未更新即可安全回收。
func podmanImagePruneLockExpr() string {
	return `"` + podmanImagePruneLockParent + "/" + podmanImagePruneLockName + `"`
}

// podmanImagePruneUntagGuardExpr 是摘标签命令生命周期守卫的锁文件路径。该文件不在
// 清理锁目录内，清理锁被回收重建也不会换 inode；flock 在持有 fd 的进程（shell 与
// 其启动的 podman untag）全部退出后由内核自动释放，因此即使客户端超时并只发送了
// best-effort SIGTERM，后续命令也能通过它判断旧 untag 是否仍在远端执行。
func podmanImagePruneUntagGuardExpr() string {
	return `"` + podmanImagePruneLockParent + "/" + podmanImagePruneUntagGuardName + `"`
}

func (m *SSHManager) acquirePodmanImagePruneLock(sessionID string) (string, func() error, error) {
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", nil, fmt.Errorf("生成镜像清理锁令牌失败: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)
	script := dockerRemoteTokenLockAcquireScript(
		podmanImagePruneLockParent,
		podmanImagePruneLockExpr(),
		token,
		podmanImagePruneLockStaleSeconds,
		podmanImagePruneLockedMarker,
		"镜像清理锁",
	)
	output, err := m.runDockerShell(sessionID, script, dockerListTimeout)
	if err != nil {
		if strings.Contains(output+" "+err.Error(), podmanImagePruneLockedMarker) {
			return "", nil, fmt.Errorf("另一个终端正在清理未使用镜像，请稍后重试（若上次清理异常中断，锁会在 5 分钟内自动回收；未安装 flock 时请手动删除远端锁目录 podman-image-prune.lock）")
		}
		return "", nil, fmt.Errorf("占用镜像清理锁失败: %s", dockerErrorMessage(output, err))
	}
	releaseAttempts := dockerRemoteTokenLockReleaseAttempts(output)
	release := func() error {
		var lastErr error
		for attempt := 0; attempt < releaseAttempts; attempt++ {
			output, err := m.runDockerShell(sessionID, dockerRemoteTokenLockReleaseScript(podmanImagePruneLockExpr(), token), dockerListTimeout)
			if err == nil {
				return nil
			}
			lastErr = fmt.Errorf("释放镜像清理锁失败: %s", dockerErrorMessage(output, err))
		}
		return lastErr
	}
	return token, release, nil
}

// podmanImagePruneRun 持有远端清理锁执行一次完整的未使用镜像清理。
// 所有会读取/修改恢复记录、摘标签、删除镜像或恢复标签的命令都带上锁令牌守卫：
// 锁被回收或令牌不匹配时立即中止，避免旧持锁者在新清理开始后继续改动标签。
type podmanImagePruneRun struct {
	manager   *SSHManager
	sessionID string
	engine    containerEngine
	lockToken string
}

func (r *podmanImagePruneRun) pruneLockCheckPrefix() string {
	return `lock=` + podmanImagePruneLockExpr() + `; ` +
		`if [ ! -d "$lock" ] || [ "$(cat "$lock/token" 2>/dev/null)" != ` + shellQuotePath(r.lockToken) + ` ]; then ` +
		`echo '` + podmanImagePruneLockLostMarker + `' >&2; exit 97; fi; ` +
		`touch "$lock" 2>/dev/null || true; `
}

// untagIdleGuardPrefix 在非 untag 命令执行前确认没有上一次的 podman untag 仍在远端
// 运行。flock 锁随进程退出由内核释放，比命令开始前的令牌检查更能确认旧命令已经结束；
// 无法取得锁（旧命令仍在跑）时立即失败，调用方会保留恢复记录并中止本次清理。
// 未安装 flock 的主机无法做这一确认，退回仅依赖 SSH 命令返回状态。
func (r *podmanImagePruneRun) untagIdleGuardPrefix() string {
	return `if command -v flock >/dev/null 2>&1; then exec 8>` + podmanImagePruneUntagGuardExpr() +
		` || { echo '` + podmanImagePruneUntagBusyMarker + `' >&2; exit 96; }; ` +
		`if ! flock -w 5 8; then echo '` + podmanImagePruneUntagBusyMarker + `' >&2; exit 96; fi; fi; `
}

func (r *podmanImagePruneRun) runShell(command string, timeout time.Duration) (string, error) {
	// 等待 untag 守卫后再次校验清理锁令牌，避免在阻塞期间锁已被回收/换主。
	guarded := r.pruneLockCheckPrefix() + r.untagIdleGuardPrefix() + r.pruneLockCheckPrefix() + command
	output, err := r.manager.runDockerShell(r.sessionID, guarded, timeout)
	if podmanImagePruneLockLost(output, err) {
		return output, fmt.Errorf("镜像清理锁已失效（可能已被超时回收），已中止本次清理")
	}
	if podmanImagePruneUntagBusy(output, err) {
		return output, fmt.Errorf("上一次摘标签命令仍在远端执行，尚未确认完成；已保留待恢复记录，请稍后重试")
	}
	return output, err
}

func (r *podmanImagePruneRun) runEngine(args []string, timeout time.Duration) (string, error) {
	return r.runShell(r.engine.command(args), timeout)
}

// runUntag 在清理锁与 untag 生命周期守卫内执行 podman untag。fd 8 会被 podman 子进程
// 继承，直到 shell 与 podman 都退出才由内核释放 flock，客户端超时或断开不会提前解锁。
// 取得守卫后再校验一次清理锁令牌，防止等待期间锁已被其它终端回收重建。
func (r *podmanImagePruneRun) runUntag(args []string, timeout time.Duration) (string, error) {
	command := r.pruneLockCheckPrefix() +
		`if command -v flock >/dev/null 2>&1; then exec 8>` + podmanImagePruneUntagGuardExpr() +
		` || { echo '` + podmanImagePruneUntagBusyMarker + `' >&2; exit 96; }; ` +
		`if ! flock -w 5 8; then echo '` + podmanImagePruneUntagBusyMarker + `' >&2; exit 96; fi; fi; ` +
		r.pruneLockCheckPrefix() + r.engine.command(args)
	output, err := r.manager.runDockerShell(r.sessionID, command, timeout)
	if podmanImagePruneLockLost(output, err) {
		return output, fmt.Errorf("镜像清理锁已失效（可能已被超时回收），已中止本次清理")
	}
	if podmanImagePruneUntagBusy(output, err) {
		return output, fmt.Errorf("上一次摘标签命令仍在远端执行，尚未确认完成；已保留待恢复记录，请稍后重试")
	}
	return output, err
}

func podmanImagePruneLockLost(output string, err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(output, podmanImagePruneLockLostMarker) ||
		strings.Contains(err.Error(), podmanImagePruneLockLostMarker)
}

func podmanImagePruneUntagBusy(output string, err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(output, podmanImagePruneUntagBusyMarker) ||
		strings.Contains(err.Error(), podmanImagePruneUntagBusyMarker)
}

// podmanImagePruneJournal 是远端持久化的标签恢复记录。在摘标签前先原子写入镜像 ID 与
// 原始标签快照；只有镜像确认删除或标签确认恢复后才清除。进程退出、SSH 断线或即时恢复
// 失败都不会丢失恢复依据，下次清理未使用镜像时先读取并完成恢复。
type podmanImagePruneJournal struct {
	ID   string   `json:"id"`
	Refs []string `json:"refs"`
}

func podmanImagePruneJournalPath(id string) string {
	return podmanImagePruneJournalRoot + "/" + sha256Hex(normalizeDockerImageID(id)) + ".json"
}

func (r *podmanImagePruneRun) writeJournal(id string, refs []string) error {
	refs = podmanImageTagRefs(id, refs)
	if len(refs) == 0 {
		return nil
	}
	normalizedID := normalizeDockerImageID(id)
	if !isDockerImageID(normalizedID) {
		return fmt.Errorf("镜像 ID 非法，无法保存待恢复标签记录")
	}
	for _, ref := range refs {
		if _, err := validateDockerImage(ref); err != nil {
			return fmt.Errorf("镜像标签 %q 非法，无法保存待恢复记录", ref)
		}
	}
	payload, err := json.Marshal(podmanImagePruneJournal{ID: id, Refs: refs})
	if err != nil {
		return fmt.Errorf("编码镜像标签恢复记录失败: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(payload)
	command := `umask 077; mkdir -p "` + podmanImagePruneJournalRoot + `" || exit 1; ` +
		`tmp=$(mktemp "` + podmanImagePruneJournalRoot + `/.pending.XXXXXX") || exit 1; ` +
		`printf '%s' ` + shellQuotePath(encoded) + ` | base64 -d > "$tmp" || { rm -f "$tmp"; exit 1; }; ` +
		`mv -f "$tmp" "` + podmanImagePruneJournalPath(id) + `"`
	output, writeErr := r.runShell(command, dockerListTimeout)
	if writeErr != nil {
		return fmt.Errorf("保存待恢复标签记录失败: %w", dockerCommandFailure(output, writeErr))
	}
	return nil
}

func (r *podmanImagePruneRun) clearJournal(id string) error {
	command := `rm -f "` + podmanImagePruneJournalPath(id) + `"`
	output, err := r.runShell(command, dockerListTimeout)
	if err != nil {
		return fmt.Errorf("清除镜像标签恢复记录失败: %w", dockerCommandFailure(output, err))
	}
	return nil
}

func (r *podmanImagePruneRun) pendingJournals() ([]podmanImageRemoval, error) {
	script := `dir="` + podmanImagePruneJournalRoot + `"
[ -d "$dir" ] || exit 0
for f in "$dir"/*.json; do
  [ -f "$f" ] || continue
  b=$(base64 < "$f" | tr -d '\n') || exit 1
  printf '%s\t%s\n' "${f##*/}" "$b"
done`
	output, err := r.runShell(script, dockerListTimeout)
	if err != nil {
		return nil, fmt.Errorf("读取镜像标签恢复记录失败: %w", dockerCommandFailure(output, err))
	}
	journals := make([]podmanImageRemoval, 0)
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		name, encoded, ok := strings.Cut(line, "\t")
		if !ok || len(name) != 69 || !strings.HasSuffix(name, ".json") {
			continue
		}
		stem := strings.TrimSuffix(name, ".json")
		if len(stem) != 64 || strings.Trim(stem, "0123456789abcdef") != "" {
			continue
		}
		decoded, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if decodeErr != nil {
			return nil, fmt.Errorf("解析镜像标签恢复记录 %s 失败: %w", name, decodeErr)
		}
		var journal podmanImagePruneJournal
		if decodeErr := json.Unmarshal(decoded, &journal); decodeErr != nil {
			return nil, fmt.Errorf("解析镜像标签恢复记录 %s 失败: %w", name, decodeErr)
		}
		normalizedID := normalizeDockerImageID(journal.ID)
		if !isDockerImageID(normalizedID) || name != sha256Hex(normalizedID)+".json" {
			return nil, fmt.Errorf("镜像标签恢复记录 %s 的镜像 ID 非法", name)
		}
		refs := podmanImageTagRefs(journal.ID, journal.Refs)
		if len(refs) == 0 {
			return nil, fmt.Errorf("镜像标签恢复记录 %s 没有可恢复的标签", name)
		}
		for _, ref := range refs {
			if _, refErr := validateDockerImage(ref); refErr != nil {
				return nil, fmt.Errorf("镜像标签恢复记录 %s 包含非法标签 %q", name, ref)
			}
		}
		journals = append(journals, podmanImageRemoval{ID: journal.ID, Refs: refs})
	}
	return journals, nil
}

func (r *podmanImagePruneRun) recoverTagJournals() error {
	journals, err := r.pendingJournals()
	if err != nil {
		return err
	}
	for _, journal := range journals {
		if restoreErr := r.restoreImageTags(journal); restoreErr != nil {
			return fmt.Errorf("恢复镜像 %s 的待恢复标签失败: %w", journal.ID, restoreErr)
		}
		if clearErr := r.clearJournal(journal.ID); clearErr != nil {
			return clearErr
		}
	}
	return nil
}

// podmanUnusedImagePrune 逐个删除未被容器使用的镜像。
// 不使用 `podman image prune --all`，避免 Podman 5.3+ 的 CleanCacheMount 副作用。
// 每个镜像先写远端标签恢复记录，再摘标签并删除；中断或即时恢复失败时记录保留，
// 下次清理开始时自动补回仍缺失且未指向其它镜像的标签。已知并发限制：Podman CLI
// 没有“摘掉快照标签 + 确认镜像已无标签 + 按 ID 删除”的原子操作，并发修改同一镜像
// 的标签仍存在固有窗口（见 docs/PODMAN.md）。
func (m *SSHManager) podmanUnusedImagePrune(sessionID string, engine containerEngine) (result map[string]interface{}) {
	token, release, lockErr := m.acquirePodmanImagePruneLock(sessionID)
	if lockErr != nil {
		return dockerResult(false, "", "无法开始清理未使用镜像: "+lockErr.Error(), false)
	}
	defer func() {
		releaseErr := release()
		if releaseErr == nil {
			return
		}
		lockMessage := "镜像清理锁释放失败，后续清理可能暂时被占用: " + releaseErr.Error()
		if result == nil {
			result = dockerResult(false, "", lockMessage, false)
			return
		}
		if success, _ := result["success"].(bool); success {
			// 清理本身已完成，但锁未释放必须让用户看见：转成失败结果并保留已清理数量，
			// 前端失败分支会刷新列表并提示，不能只写进成功分支不会展示的 message。
			result["success"] = false
			if count, ok := result["count"].(int); ok && count > 0 {
				result["message"] = fmt.Sprintf("已清理 %d 个镜像，但%s", count, lockMessage)
			} else {
				result["message"] = lockMessage
			}
			return
		}
		if existing, _ := result["message"].(string); strings.TrimSpace(existing) != "" {
			result["message"] = existing + "\n" + lockMessage
		} else {
			result["message"] = lockMessage
		}
	}()
	run := &podmanImagePruneRun{manager: m, sessionID: sessionID, engine: engine, lockToken: token}
	return run.prune()
}

func (r *podmanImagePruneRun) prune() map[string]interface{} {
	if recoverErr := r.recoverTagJournals(); recoverErr != nil {
		return dockerResult(false, "", "上次未完成的镜像标签恢复失败，已中止本次清理: "+recoverErr.Error(), isChannelOpenUnavailableError(recoverErr))
	}
	output, err := r.runEngine([]string{"image", "ls", "--format", "json"}, dockerListTimeout)
	if err != nil {
		return dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
	}
	removals, parseErr := podmanUnusedImageRemovals(output)
	if parseErr != nil {
		return dockerFailure(parseErr)
	}
	removed := 0
	outputs := make([]string, 0, len(removals))
	for _, removal := range removals {
		needsJournal := len(podmanImageTagRefs(removal.ID, removal.Refs)) > 0
		clearJournal := func() error {
			if !needsJournal {
				return nil
			}
			return r.clearJournal(removal.ID)
		}
		if needsJournal {
			if journalErr := r.writeJournal(removal.ID, removal.Refs); journalErr != nil {
				return dockerResult(false, "",
					fmt.Sprintf("已删除 %d 个镜像后清理失败，已取消目标镜像清理: %v", removed, journalErr),
					isChannelOpenUnavailableError(journalErr))
			}
		}
		// 先对明确的镜像 ID 摘掉快照标签。untag 会校验每个标签确实属于该 ID：
		// 如果标签已被其它进程迁移，不会动新镜像的标签，只会在恢复本镜像后跳过。
		if args := podmanUntagArgs(removal.ID, removal.Refs); len(args) > 0 {
			untagOutput, untagErr := r.runUntag(args, dockerPruneTimeout)
			if untagErr != nil {
				if restoreErr := r.restoreImageTags(removal); restoreErr != nil {
					return dockerResult(false, dockerErrorCode(untagOutput, untagErr),
						fmt.Sprintf("镜像标签校验失败，且恢复原标签失败（待恢复记录已保留，可重新执行清理重试）: %v\n%s", restoreErr, dockerErrorMessage(untagOutput, untagErr)),
						isChannelOpenUnavailableError(untagErr))
				}
				if journalErr := clearJournal(); journalErr != nil {
					return dockerResult(false, dockerErrorCode(untagOutput, untagErr),
						fmt.Sprintf("原标签已恢复，但%s", journalErr.Error()),
						isChannelOpenUnavailableError(untagErr))
				}
				if podmanImageConcurrentChange(untagOutput, untagErr) {
					// 标签已被迁移或删除：已恢复仍缺失的快照标签，原本指向其它镜像的标签不会被抢回。
					continue
				}
				return dockerResult(false, dockerErrorCode(untagOutput, untagErr),
					fmt.Sprintf("已删除 %d 个镜像后清理失败（目标镜像原标签已恢复）: %s", removed, dockerErrorMessage(untagOutput, untagErr)),
					isChannelOpenUnavailableError(untagErr))
			}
		}
		rmOutput, rmErr := r.runEngine(podmanUnusedImageRemoveArgs(removal.ID), dockerPruneTimeout)
		if rmErr != nil {
			restoreErr := r.restoreImageTags(removal)
			if restoreErr != nil {
				return dockerResult(false, dockerErrorCode(rmOutput, rmErr),
					fmt.Sprintf("已删除 %d 个镜像后清理失败，且恢复目标镜像标签失败（待恢复记录已保留，可重新执行清理重试）: %v\n%s", removed, restoreErr, dockerErrorMessage(rmOutput, rmErr)),
					isChannelOpenUnavailableError(rmErr))
			}
			if journalErr := clearJournal(); journalErr != nil {
				return dockerResult(false, dockerErrorCode(rmOutput, rmErr),
					fmt.Sprintf("原标签已恢复，但%s", journalErr.Error()),
					isChannelOpenUnavailableError(rmErr))
			}
			if dockerErrorCode(rmOutput, rmErr) == "DOCKER_IMAGE_IN_USE" || podmanImageConcurrentChange(rmOutput, rmErr) {
				// 列表后被并发占用或新增标签：标签已恢复，按 prune 语义跳过并继续。
				continue
			}
			return dockerResult(false, dockerErrorCode(rmOutput, rmErr),
				fmt.Sprintf("已删除 %d 个镜像后清理失败（目标镜像原标签已恢复）: %s", removed, dockerErrorMessage(rmOutput, rmErr)),
				isChannelOpenUnavailableError(rmErr))
		}
		if !podmanImageDeleted(rmOutput, removal.ID) {
			exists, existsErr := r.imageExists(removal.ID)
			if existsErr != nil {
				restoreNote := ""
				if restoreErr := r.restoreImageTags(removal); restoreErr != nil {
					restoreNote = "；恢复原标签失败（待恢复记录已保留，可重新执行清理重试）: " + restoreErr.Error()
				} else if journalErr := clearJournal(); journalErr != nil {
					restoreNote = "；清除恢复记录失败: " + journalErr.Error()
				}
				return dockerResult(false, dockerErrorCode("", existsErr),
					fmt.Sprintf("已删除 %d 个镜像后无法确认镜像是否已删除: %s%s", removed, dockerErrorMessage("", existsErr), restoreNote),
					isChannelOpenUnavailableError(existsErr))
			}
			if exists {
				// 成功输出里没有 Deleted，且镜像 ID 仍存在：恢复快照标签后跳过，不能静默丢标签。
				if restoreErr := r.restoreImageTags(removal); restoreErr != nil {
					return dockerResult(false, "",
						fmt.Sprintf("镜像未能完整删除，且恢复原标签失败（待恢复记录已保留，可重新执行清理重试）: %v", restoreErr), false)
				}
				if journalErr := clearJournal(); journalErr != nil {
					return dockerResult(false, "", "原标签已恢复，但"+journalErr.Error(), isChannelOpenUnavailableError(journalErr))
				}
				if trimmed := strings.TrimSpace(rmOutput); trimmed != "" {
					outputs = append(outputs, trimmed)
				}
				continue
			}
			// ID 已不可查但输出格式未出现标准 Deleted 行：以实际状态为准计入删除。
		}
		if journalErr := clearJournal(); journalErr != nil {
			return dockerResult(false, "", "镜像已删除，但"+journalErr.Error(), isChannelOpenUnavailableError(journalErr))
		}
		removed++
		if trimmed := strings.TrimSpace(rmOutput); trimmed != "" {
			outputs = append(outputs, trimmed)
		}
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.Join(outputs, "\n")
	result["count"] = removed
	return result
}

func (r *podmanImagePruneRun) imageExists(id string) (bool, error) {
	output, err := r.runEngine([]string{"image", "inspect", "--format", "{{.Id}}", id}, dockerListTimeout)
	if err == nil {
		return true, nil
	}
	message := strings.ToLower(output + " " + err.Error())
	if strings.Contains(message, "image not known") || strings.Contains(message, "no such image") || strings.Contains(message, "image not found") {
		return false, nil
	}
	return false, err
}

// restoreImageTags 在清理失败后把仍缺失的快照标签补回目标镜像。
// 已知并发限制：Podman CLI 没有“仅当引用不存在时才打标签”的条件写原语，
// 下面的 image inspect → podman tag 之间仍有极窄窗口：若其它进程恰好在这期间
// 新建同名引用，podman tag 会把它重指回本镜像。inspect 只用于区分“引用确定不存在”
// 与“检查失败”，不能当作原子冲突保护；打标签后再检查也无法撤销已发生的覆盖。
// 该路径只在清理失败后的恢复阶段触发，不删除镜像数据（见 docs/PODMAN.md）。
func (r *podmanImagePruneRun) restoreImageTags(removal podmanImageRemoval) error {
	refs := podmanImageTagRefs(removal.ID, removal.Refs)
	if len(refs) == 0 {
		return nil
	}
	exists, err := r.imageExists(removal.ID)
	if err != nil {
		return fmt.Errorf("确认目标镜像是否仍存在失败: %w", err)
	}
	if !exists {
		// 目标镜像已被并发删除：没有可恢复的标签，由调用方按并发变化跳过，
		// 不能把 podman tag 对已消失 ID 的失败误报成“原标签恢复失败”。
		return nil
	}
	for _, ref := range refs {
		inspectOutput, inspectErr := r.runEngine([]string{"image", "inspect", ref}, dockerListTimeout)
		if inspectErr == nil {
			continue
		}
		// 只有明确“引用不存在”时才补回标签；超时、断线、权限、存储错误都不能
		// 当作标签缺失后执行 podman tag，否则可能覆盖并发刚创建的新标签。
		if !podmanImageReferenceMissing(inspectOutput, inspectErr) {
			return fmt.Errorf("检查标签 %s 是否存在失败: %s", ref, dockerErrorMessage(inspectOutput, inspectErr))
		}
		out, tagErr := r.runEngine([]string{"tag", removal.ID, ref}, dockerActionTimeout)
		if tagErr != nil {
			return fmt.Errorf("%s: %s", ref, dockerErrorMessage(out, tagErr))
		}
	}
	return nil
}

func podmanImageReferenceMissing(output string, err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(output + " " + err.Error())
	return strings.Contains(message, "image not known") ||
		strings.Contains(message, "no such image") ||
		strings.Contains(message, "image not found") ||
		strings.Contains(message, "tag not known")
}

// dockerImageIDsForPrune 读取当前可见镜像的完整 ID，用于区分镜像本体与镜像层。
func (m *SSHManager) dockerImageIDsForPrune(sessionID string, engine containerEngine) (map[string]struct{}, error) {
	output, err := m.runDockerWithEngine(sessionID, engine, []string{"image", "ls", "--no-trunc", "-q"}, dockerListTimeout)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]struct{})
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if id := normalizeDockerImageID(line); isDockerImageID(id) {
			ids[id] = struct{}{}
		}
	}
	return ids, nil
}

// dockerImagePruneRemovedCount 统计 prune 输出中实际删除的镜像数量。
// Podman 每行输出一个被删除镜像的 ID；Docker 用 `deleted: sha256:...` 输出镜像本体
// 和镜像层，只有出现在清理前镜像列表里的 ID 才是真正被删除的镜像。
// `untagged:` 只是移除标签，不单独计数。
func dockerImagePruneRemovedCount(output string, existingIDs map[string]struct{}) int {
	removedIDs := dockerImagePruneRemovedIDs(output)
	count := 0
	for id := range removedIDs {
		if _, ok := existingIDs[id]; ok {
			count++
		}
	}
	return count
}

func dockerImagePruneRemovedIDs(output string) map[string]struct{} {
	ids := make(map[string]struct{})
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if len(line) >= 8 && strings.EqualFold(line[:8], "deleted:") {
			line = strings.TrimSpace(line[8:])
		}
		if id := normalizeDockerImageID(line); isDockerImageID(id) {
			ids[id] = struct{}{}
		}
	}
	return ids
}

func normalizeDockerImageID(value string) string {
	id := strings.TrimPrefix(strings.TrimSpace(value), "sha256:")
	return strings.ToLower(id)
}

func isDockerImageID(id string) bool {
	if len(id) < 12 || len(id) > 64 {
		return false
	}
	for _, char := range id {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'f':
		default:
			return false
		}
	}
	return true
}

// dockerContainerStats 返回一次性的 docker stats 快照（--no-stream，不常驻）。
func (m *SSHManager) dockerContainerStats(sessionID string) map[string]interface{} {
	engine, engineErr := m.containerEngine(sessionID)
	if engineErr != nil {
		result := dockerResult(false, dockerErrorCode("", engineErr), dockerErrorMessage("", engineErr), isChannelOpenUnavailableError(engineErr))
		result["items"] = []interface{}{}
		return result
	}
	output, err := m.runDockerWithEngine(sessionID, engine, dockerStatsArgsForEngine(engine), dockerListTimeout)
	if err != nil {
		result := dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
		result["items"] = []interface{}{}
		return result
	}
	items, parseErr := parseDockerStatsOutput(engine, output)
	if parseErr != nil {
		result := dockerResult(false, "", strings.TrimSpace(parseErr.Error()), false)
		result["items"] = []interface{}{}
		return result
	}
	result := dockerResult(true, "", "", false)
	result["items"] = dockerItemsToInterface(items)
	return result
}

func dockerParamString(params map[string]interface{}, key string) string {
	if params == nil {
		return ""
	}
	return strings.TrimSpace(toDockerString(params[key]))
}

func toDockerString(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return typed
	case fmt.Stringer:
		return typed.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(value)
	}
}

func dockerParamRef(params map[string]interface{}, key string) (string, error) {
	return validateDockerRef(dockerParamString(params, key))
}

func dockerParamImage(params map[string]interface{}, key string) (string, error) {
	return validateDockerImage(dockerParamString(params, key))
}

func (m *SSHManager) dockerContainerSimpleAction(sessionID string, engine containerEngine, action string, params map[string]interface{}) map[string]interface{} {
	ref, err := dockerParamRef(params, "id")
	if err != nil {
		return dockerFailure(err)
	}
	verb := strings.TrimPrefix(action, "container.")
	return m.runDockerActionWithEngine(sessionID, engine, []string{verb, ref}, dockerActionTimeout)
}

func (m *SSHManager) dockerContainerRename(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	ref, err := dockerParamRef(params, "id")
	if err != nil {
		return dockerFailure(err)
	}
	name, err := validateDockerRef(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(fmt.Errorf("新名称非法"))
	}
	return m.runDockerActionWithEngine(sessionID, engine, []string{"rename", ref, name}, dockerActionTimeout)
}

func (m *SSHManager) dockerContainerCreate(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	spec, err := dockerSpecFromParams(params["spec"])
	if err != nil {
		return dockerFailure(err)
	}
	args, err := buildDockerRunArgs(spec)
	if err != nil {
		return dockerFailure(err)
	}
	return m.runDockerActionWithEngine(sessionID, engine, args, dockerTransferTimeout)
}

// dockerContainerUpdate 重建容器：旧容器改名保留，新容器启动成功后才删除；
// 新容器失败时恢复旧名称与运行状态，避免镜像/参数错误直接丢失容器。
func (m *SSHManager) dockerContainerUpdate(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	if engine.Kind == containerEnginePodman {
		// Podman inspect 的 Entrypoint 等字段与 Docker 类型不同，直接沿用
		// Docker 的重建逻辑会有静默改配置风险；在补齐 Podman 专用复刻前
		// 明确拒绝，避免停止或重命名现有容器。
		return dockerResult(false, containerUpdateUnsupported, "当前使用 Podman，暂不支持编辑并重建容器；现有容器未做任何修改，请创建新容器替代。", false)
	}
	ref, err := dockerParamRef(params, "id")
	if err != nil {
		return dockerFailure(err)
	}
	spec, err := dockerSpecFromParams(params["spec"])
	if err != nil {
		return dockerFailure(err)
	}
	inspectOutput, infoErr := m.runDockerWithEngine(sessionID, engine, []string{"inspect", ref}, dockerActionTimeout)
	if infoErr != nil {
		return dockerResult(false, dockerErrorCode(inspectOutput, infoErr), dockerErrorMessage(inspectOutput, infoErr), isChannelOpenUnavailableError(infoErr))
	}
	inspect, parseErr := parseDockerInspectContainer(inspectOutput)
	if parseErr != nil {
		return dockerFailure(fmt.Errorf("无法读取容器状态，已取消更新: %w", parseErr))
	}
	oldName := strings.TrimPrefix(strings.TrimSpace(inspect.Name), "/")
	if oldName == "" {
		return dockerFailure(fmt.Errorf("无法读取容器名称，已取消更新"))
	}
	wasRunning := inspect.State.Running || inspect.State.Restarting
	if inspect.HostConfig.AutoRemove {
		// --rm 容器一停止就被 Docker 删除，无法保留旧容器做回滚。
		return dockerFailure(fmt.Errorf("该容器启用了自动删除（--rm），不支持编辑更新，请手动重建"))
	}
	if strings.TrimSpace(spec.Name) == "" {
		spec.Name = oldName
	}
	oldShortID := dockerShortContainerID(inspect.ID)
	if spec.Hostname != "" && inspect.Config.Hostname == oldShortID && spec.Hostname == inspect.Config.Hostname {
		// Docker 默认把短 ID 作为 hostname；重建时不应把旧 ID 固定成显式 hostname。
		spec.Hostname = ""
	}
	if spec.RestartPolicy == inspect.HostConfig.RestartPolicy.Name &&
		spec.RestartPolicy == "on-failure" && inspect.HostConfig.RestartPolicy.MaximumRetryCount > 0 {
		spec.RestartPolicy = "on-failure:" + strconv.Itoa(inspect.HostConfig.RestartPolicy.MaximumRetryCount)
	}
	imageChanged := strings.TrimSpace(spec.Image) != strings.TrimSpace(inspect.Config.Image)
	if imageChanged {
		// 改镜像时不要冻结旧镜像的入口点和健康检查，让新镜像默认配置生效。
		spec.Entrypoint = nil
		spec.ClearEntrypoint = false
	} else if inspect.Config.Entrypoint != nil {
		spec.Entrypoint = append([]string(nil), inspect.Config.Entrypoint...)
		spec.ClearEntrypoint = len(inspect.Config.Entrypoint) == 0
	} else {
		spec.Entrypoint = nil
		spec.ClearEntrypoint = false
	}
	networkPlan, planErr := planDockerUpdateNetwork(inspect, spec)
	if planErr != nil {
		return dockerFailure(planErr)
	}
	if hostnameErr := resolveDockerUpdateHostname(inspect, &spec, networkPlan.PrimaryNetwork); hostnameErr != nil {
		return dockerFailure(hostnameErr)
	}
	spec.Network = networkPlan.PrimaryNetwork
	spec.NetworkGwPriority = networkPlan.PrimaryGwPriority
	preservedInspect := inspect
	expectedImageID := ""
	if imageChanged {
		preservedInspect.Config.Healthcheck = nil
		preservedInspect.Config.ExposedPorts = nil
	} else if dockerHealthcheckIsExecForm(inspect.Config.Healthcheck) {
		// Docker CLI 的 --health-cmd 只能写 CMD-SHELL，exec 形式只能省略 Test、
		// 让 daemon 从镜像回填。Test 与镜像一致时置空 Test，时间/重试字段仍按
		// 原值传递；同时记下镜像 ID，创建后核对实际镜像，避免标签在更新期间漂移。
		imageID, imageHealth, healthErr := m.dockerImageHealthcheck(sessionID, engine, spec.Image)
		if healthErr != nil {
			return dockerResult(false, "", "读取镜像健康检查失败，已取消更新: "+healthErr.Error(), isChannelOpenUnavailableError(healthErr))
		}
		if dockerHealthcheckCanInheritExecTest(inspect.Config.Healthcheck, imageHealth) {
			health := *preservedInspect.Config.Healthcheck
			health.Test = nil
			preservedInspect.Config.Healthcheck = &health
			expectedImageID = imageID
		}
	}
	extraArgs, preserveErr := dockerPreservedCreateArgs(preservedInspect, &spec)
	if preserveErr != nil {
		return dockerFailure(preserveErr)
	}
	args, err := buildDockerRunArgsWithExtra(spec, extraArgs)
	if err != nil {
		return dockerFailure(err)
	}
	// 无论快照时是否在运行都必须 stop：inspect 之后旧容器可能被外部启动，
	// 直接 rename/create 会让新容器保持停止，并把运行中的旧容器备份强删。
	if output, stopErr := m.runDockerWithEngine(sessionID, engine, []string{"stop", ref}, dockerActionTimeout); stopErr != nil {
		if !dockerStopAlreadyStopped(output, stopErr) {
			return dockerResult(false, dockerErrorCode(output, stopErr), dockerErrorMessage(output, stopErr), isChannelOpenUnavailableError(stopErr))
		}
	}
	backupName := oldName + ".lumeterm-old-" + strconv.FormatInt(time.Now().Unix(), 10)
	if output, renameErr := m.runDockerWithEngine(sessionID, engine, []string{"rename", ref, backupName}, dockerActionTimeout); renameErr != nil {
		recovery := ""
		if wasRunning {
			startOutput, startErr := m.runDockerWithEngine(sessionID, engine, []string{"start", ref}, dockerActionTimeout)
			if startErr != nil {
				recovery = "\n原容器重新启动失败: " + dockerErrorMessage(startOutput, startErr)
			}
		}
		return dockerResult(false, dockerErrorCode(output, renameErr), "备份旧容器失败，已取消更新\n"+dockerErrorMessage(output, renameErr)+recovery, isChannelOpenUnavailableError(renameErr))
	}
	// 先 create 拿到本次容器的 ID，再 start；失败清理只按这个 ID，绝不碰同名容器。
	createArgs := append([]string{"create"}, args[2:]...)
	createOutput, createErr := m.runDockerWithEngine(sessionID, engine, createArgs, dockerTransferTimeout)
	if createErr != nil {
		return dockerResult(false, dockerErrorCode(createOutput, createErr), dockerErrorMessage(createOutput, createErr)+m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning), isChannelOpenUnavailableError(createErr))
	}
	newID := lastDockerContainerID(createOutput)
	if newID == "" {
		// create 成功但没解析到 ID 时，按本次指定的名称清理新容器，避免它占住原名导致恢复失败。
		_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", spec.Name}, dockerActionTimeout)
		return dockerFailure(fmt.Errorf("无法确认新容器 ID，已取消更新%s", m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning)))
	}
	if expectedImageID != "" {
		imageOutput, imageErr := m.runDockerWithEngine(sessionID, engine, []string{"inspect", "-f", "{{.Image}}", newID}, dockerActionTimeout)
		actualImageID := strings.TrimSpace(imageOutput)
		if imageErr != nil || actualImageID != expectedImageID {
			_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
			message := "镜像在更新期间发生变化，已取消更新"
			if imageErr != nil {
				message += ": " + dockerErrorMessage(imageOutput, imageErr)
			} else if actualImageID != "" {
				message += "（实际镜像 " + actualImageID + "）"
			}
			return dockerFailure(fmt.Errorf("%s%s", message, m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning)))
		}
	}
	if connectErr := m.connectDockerUpdateNetworks(sessionID, engine, newID, networkPlan); connectErr != nil {
		_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
		return dockerFailure(fmt.Errorf("新容器连接原网络失败: %v%s", connectErr, m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning)))
	}
	if !wasRunning {
		if names := dockerUpdateNetworkNames(networkPlan); len(names) > 0 {
			args := append([]string{"network", "inspect", "--format", "{{.Name}}"}, names...)
			checkOutput, checkErr := m.runDockerWithEngine(sessionID, engine, args, dockerActionTimeout)
			if checkErr != nil {
				_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
				return dockerResult(false, dockerErrorCode(checkOutput, checkErr), "新容器网络配置校验失败: "+dockerErrorMessage(checkOutput, checkErr)+m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning), isChannelOpenUnavailableError(checkErr))
			}
		}
	}
	if wasRunning {
		if startOutput, startErr := m.runDockerWithEngine(sessionID, engine, []string{"start", newID}, dockerActionTimeout); startErr != nil {
			_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
			return dockerResult(false, dockerErrorCode(startOutput, startErr), "新容器启动失败"+dockerErrorMessage(startOutput, startErr)+m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning), isChannelOpenUnavailableError(startErr))
		}
		// docker start 成功不代表服务可用：容器可能在入口点/依赖错误后立即退出。
		// 一次性任务正常执行完退出码 0 属于成功，不能按失败回滚。
		time.Sleep(800 * time.Millisecond)
		stateOutput, stateErr := m.runDockerWithEngine(sessionID, engine, []string{"inspect", "-f", "{{.State.Status}}|{{.State.ExitCode}}", newID}, dockerActionTimeout)
		if !dockerReplacementStartedSuccessfully(stateOutput, stateErr) {
			_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
			message := "新容器启动后未保持运行，已回滚"
			if stateErr != nil {
				message += ": " + dockerErrorMessage(stateOutput, stateErr)
			}
			return dockerFailure(fmt.Errorf("%s%s", message, m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning)))
		}
	}
	cleanupMessage := ""
	if output, removeErr := m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", backupName}, dockerActionTimeout); removeErr != nil {
		cleanupMessage = "旧容器备份清理失败，请手动删除 " + backupName + ": " + dockerErrorMessage(output, removeErr)
	}
	result := dockerResult(true, "", "", false)
	result["output"] = newID
	if cleanupMessage != "" {
		result["message"] = cleanupMessage
	}
	return result
}

// dockerStopAlreadyStopped 判断 docker stop 是否只是因为容器原本已停止而失败。
// 新版 daemon 返回 304 "container is already stopped"，旧版/其他路径可能返回
// "is not running"；两者都表示目标状态已经满足，可以继续更新。
func dockerStopAlreadyStopped(output string, err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(output + " " + err.Error())
	return strings.Contains(message, "is not running") || strings.Contains(message, "already stopped")
}

func dockerReplacementStartedSuccessfully(stateOutput string, err error) bool {
	if err != nil {
		return false
	}
	parts := strings.SplitN(strings.TrimSpace(stateOutput), "|", 2)
	if len(parts) != 2 {
		return false
	}
	status := strings.TrimSpace(parts[0])
	exitCode := strings.TrimSpace(parts[1])
	if status == "running" || status == "restarting" {
		return true
	}
	return status == "exited" && exitCode == "0"
}

// restoreContainer 把备份容器改回原名并按原状态启动；返回给用户看的恢复结果。
func (m *SSHManager) restoreContainer(sessionID string, engine containerEngine, backupName string, oldName string, wasRunning bool) string {
	if _, restoreErr := m.runDockerWithEngine(sessionID, engine, []string{"rename", backupName, oldName}, dockerActionTimeout); restoreErr != nil {
		return "\n原容器恢复失败，请手动执行 docker rename " + backupName + " " + oldName
	}
	if wasRunning {
		if output, startErr := m.runDockerWithEngine(sessionID, engine, []string{"start", oldName}, dockerActionTimeout); startErr != nil {
			return "\n原容器已恢复名称，但重新启动失败: " + dockerErrorMessage(output, startErr)
		}
	}
	return "\n已恢复原容器"
}

// lastDockerContainerID 取 docker create 输出的最后一行容器 ID。
func lastDockerContainerID(output string) string {
	fields := strings.Fields(output)
	for index := len(fields) - 1; index >= 0; index-- {
		value := fields[index]
		if len(value) >= 12 && len(value) <= 64 && dockerRefPattern.MatchString(value) {
			return value
		}
	}
	return ""
}

func (m *SSHManager) dockerContainerLogs(sessionID string, params map[string]interface{}) map[string]interface{} {
	ref, err := dockerParamRef(params, "id")
	if err != nil {
		return dockerFailure(err)
	}
	tail := 500
	if raw, ok := params["tail"]; ok {
		if parsed := int(toDockerFloat(raw)); parsed > 0 {
			tail = parsed
		}
	}
	if tail > 5000 {
		tail = 5000
	}
	command, commandBuildErr := m.dockerCommandForSession(sessionID, []string{"logs", "--tail", strconv.Itoa(tail), ref})
	if commandBuildErr != nil {
		return dockerResult(false, dockerErrorCode("", commandBuildErr), dockerErrorMessage("", commandBuildErr), isChannelOpenUnavailableError(commandBuildErr))
	}
	command += " 2>&1"
	output, commandErr := m.runDockerShell(sessionID, command, dockerActionTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	result := dockerResult(true, "", "", false)
	result["output"] = output
	return result
}

func toDockerFloat(value interface{}) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
	case string:
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64); err == nil {
			return parsed
		}
	}
	return 0
}

// dockerParseIntValue 严格解析整数字段。空值只在 allowEmpty 时视为 0，
// 避免把 "808O"、负端口等输入静默当成“随机端口”。
func dockerParseIntValue(value interface{}, allowEmpty bool) (int64, error) {
	switch typed := value.(type) {
	case nil:
		if allowEmpty {
			return 0, nil
		}
		return 0, fmt.Errorf("数值为空")
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			if allowEmpty {
				return 0, nil
			}
			return 0, fmt.Errorf("数值为空")
		}
		parsed, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return 0, err
		}
		return parsed, nil
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed != math.Trunc(typed) {
			return 0, fmt.Errorf("数值必须是整数")
		}
		if typed > float64(1<<62) || typed < -float64(1<<62) {
			return 0, fmt.Errorf("数值超出范围")
		}
		return int64(typed), nil
	case float32:
		return dockerParseIntValue(float64(typed), allowEmpty)
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case int32:
		return int64(typed), nil
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, err
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("数值类型非法")
	}
}

// dockerImageTarName 用稳定散列后缀区分清理后同名的镜像引用（team/app:1 与 team_app:1）。
func dockerImageTarName(ref string) string {
	fileName := strings.NewReplacer("/", "_", ":", "_", "@", "_").Replace(ref)
	fileName = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		default:
			return '_'
		}
	}, fileName)
	if fileName == "" {
		fileName = "image"
	}
	sum := sha256.Sum256([]byte(ref))
	return fileName + "-" + hex.EncodeToString(sum[:4])
}

func (m *SSHManager) dockerImageExport(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	ref, err := dockerParamImage(params, "ref")
	if err != nil {
		return dockerFailure(err)
	}
	dir, err := validateDockerRemotePath(dockerParamString(params, "dir"))
	if err != nil {
		return dockerFailure(err)
	}
	target := path.Join(dir, dockerImageTarName(ref)+".tar")
	saveCommand := engine.command([]string{"save", "-o", target, ref})
	command := "mkdir -p " + shellQuotePath(dir) + " && " + saveCommand
	output, commandErr := m.runDockerShell(sessionID, command, dockerTransferTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	result := dockerResult(true, "", "", false)
	result["path"] = target
	return result
}

func (m *SSHManager) dockerImageImport(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	target, err := validateDockerRemotePath(dockerParamString(params, "path"))
	if err != nil {
		return dockerFailure(err)
	}
	return m.runDockerActionWithEngine(sessionID, engine, []string{"load", "-i", target}, dockerTransferTimeout)
}

func (m *SSHManager) dockerNetworkCreate(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	args, err := buildDockerNetworkCreateArgs(engine, params)
	if err != nil {
		return dockerFailure(err)
	}
	return m.runDockerActionWithEngine(sessionID, engine, args, dockerActionTimeout)
}

func dockerParamBool(params map[string]interface{}, key string) bool {
	if params == nil {
		return false
	}
	switch typed := params[key].(type) {
	case bool:
		return typed
	case string:
		return typed == "true"
	case float64:
		return typed != 0
	}
	return false
}

func dockerParamKeyValues(params map[string]interface{}, key string) []DockerKeyValue {
	if params == nil {
		return nil
	}
	raw, ok := params[key]
	if !ok || raw == nil {
		return nil
	}
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	items := make([]DockerKeyValue, 0, len(list))
	for _, entry := range list {
		mapped, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		keyValue := DockerKeyValue{
			Key:   strings.TrimSpace(toDockerString(dockerMapValue(mapped, "Key", "key"))),
			Value: toDockerString(dockerMapValue(mapped, "Value", "value")),
		}
		if keyValue.Key == "" {
			continue
		}
		items = append(items, keyValue)
	}
	return items
}

func dockerMapValue(mapped map[string]interface{}, keys ...string) interface{} {
	for _, key := range keys {
		if value, ok := mapped[key]; ok {
			return value
		}
	}
	return nil
}

func (m *SSHManager) dockerVolumeCreate(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	name, err := validateDockerRef(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(fmt.Errorf("卷名称非法"))
	}
	driver := strings.TrimSpace(dockerParamString(params, "driver"))
	if driver == "" {
		driver = "local"
	}
	if !dockerRefPattern.MatchString(driver) {
		return dockerFailure(fmt.Errorf("卷驱动非法"))
	}
	args := []string{"volume", "create", "--driver", driver}
	for _, item := range dockerParamKeyValues(params, "labels") {
		args = append(args, "--label", item.Key+"="+item.Value)
	}
	for _, item := range dockerParamKeyValues(params, "options") {
		args = append(args, "--opt", item.Key+"="+item.Value)
	}
	args = append(args, name)
	return m.runDockerActionWithEngine(sessionID, engine, args, dockerActionTimeout)
}

func dockerAPIVersionAtLeast(version string, wantMajor int, wantMinor int) bool {
	trimmed := strings.TrimPrefix(strings.TrimSpace(version), "v")
	parts := strings.SplitN(trimmed, ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, majorErr := strconv.Atoi(parts[0])
	minor, minorErr := strconv.Atoi(parts[1])
	if majorErr != nil || minorErr != nil {
		return false
	}
	return major > wantMajor || (major == wantMajor && minor >= wantMinor)
}

// dockerVolumePrune 只清理匿名卷：Docker CLI 与 Engine 的实际 API 版本都达到
// 1.42 时，原生 prune 才默认保留命名卷；旧客户端连接新服务端时 Moby 仍会按旧
// API 语义删除命名卷，所以必须同时校验两端版本。
func (m *SSHManager) dockerVolumePrune(sessionID string, engine containerEngine) map[string]interface{} {
	if engine.Kind == containerEnginePodman {
		return m.podmanVolumePrune(sessionID, engine)
	}
	versionOutput, versionErr := m.runDockerWithEngine(sessionID, engine, []string{"version", "--format", "{{.Client.APIVersion}} {{.Server.APIVersion}}"}, dockerListTimeout)
	if versionErr != nil {
		return dockerResult(false, dockerErrorCode(versionOutput, versionErr), dockerErrorMessage(versionOutput, versionErr), isChannelOpenUnavailableError(versionErr))
	}
	fields := strings.Fields(versionOutput)
	if len(fields) != 2 || !dockerAPIVersionAtLeast(fields[0], 1, 42) || !dockerAPIVersionAtLeast(fields[1], 1, 42) {
		return dockerFailure(fmt.Errorf("当前 Docker 客户端或服务端 API 版本不支持安全清理匿名卷，请升级 Docker 后重试"))
	}
	return m.runDockerActionWithEngine(sessionID, engine, []string{"volume", "prune", "-f"}, dockerPruneTimeout)
}

// podmanVolumePrune 不依赖 Podman 6.0 才有的 anonymous prune filter：
// 先列出未使用卷，再只删除 Podman 标记为 Anonymous 的卷。Podman 4.x/5.x
// 的 `volume prune` 默认会删命名卷，因此不能降级成不带过滤器的 prune。
// 删除与匿名核对在同一条远端命令里执行：列表与删除之间，同名命名卷可能把
// 旧匿名卷顶掉，仅凭旧名称 rm 会误删新卷。
func (m *SSHManager) podmanVolumePrune(sessionID string, engine containerEngine) map[string]interface{} {
	output, err := m.runDockerWithEngine(sessionID, engine, []string{"volume", "ls", "--filter", "dangling=true", "--format", "json"}, dockerListTimeout)
	if err != nil {
		return dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
	}
	items, parseErr := parseDockerJSONArray(output)
	if parseErr != nil {
		return dockerFailure(parseErr)
	}
	removed := 0
	outputs := make([]string, 0)
	for _, name := range podmanAnonymousVolumeNames(items) {
		rmOutput, rmErr := m.runDockerShell(sessionID, podmanAnonymousVolumeRemoveCommand(engine, name), dockerPruneTimeout)
		if rmErr != nil {
			rawMessage := rmOutput + " " + rmErr.Error()
			message := strings.ToLower(rawMessage)
			if strings.Contains(rawMessage, podmanVolumeNotAnonymousMarker) ||
				strings.Contains(message, "in use") || strings.Contains(message, "being used") ||
				strings.Contains(message, "no such volume") || strings.Contains(message, "volume not found") {
				// 列表后卷被并发挂载/删除/改名重建：按 prune 语义跳过，继续清理其它匿名卷。
				continue
			}
			return dockerResult(false, dockerErrorCode(rmOutput, rmErr),
				fmt.Sprintf("已清理 %d 个匿名卷后失败: %s", removed, dockerErrorMessage(rmOutput, rmErr)),
				isChannelOpenUnavailableError(rmErr))
		}
		removed++
		if trimmed := strings.TrimSpace(rmOutput); trimmed != "" {
			outputs = append(outputs, trimmed)
		}
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.Join(outputs, "\n")
	result["count"] = removed
	return result
}

// podmanVolumeNotAnonymousMarker 表示删除前的匿名核对未通过（卷已消失或已被
// 同名命名卷替换），调用方按并发变化跳过。
const podmanVolumeNotAnonymousMarker = "__LUMETERM_VOLUME_NOT_ANONYMOUS__"

// podmanAnonymousVolumeRemoveCommand 生成“核对匿名属性并删除”的单条远端命令，
// 核对与 rm 之间没有跨命令的并发窗口。
// inspect 的退出码必须保留：只有明确确认为匿名卷（输出 true）才删除；明确输出
// false（已被同名命名卷替换）才输出可跳过标记；inspect 失败时原样退出并透传
// stderr，由调用方区分“卷已不存在”（跳过）与权限、存储、连接等错误（上报失败）。
func podmanAnonymousVolumeRemoveCommand(engine containerEngine, name string) string {
	inspect := buildContainerEngineCommand(engine.binaryName(), []string{"volume", "inspect", "--format", "{{.Anonymous}}", name})
	remove := buildContainerEngineCommand(engine.binaryName(), []string{"volume", "rm", name})
	return "inspect_out=$(" + inspect + "); inspect_rc=$?; " +
		"if [ $inspect_rc -ne 0 ]; then exit $inspect_rc; fi; " +
		"if [ \"$inspect_out\" = \"true\" ]; then " + remove + "; exit $?; fi; " +
		"if [ \"$inspect_out\" = \"false\" ]; then printf '%s\\n' " + podmanVolumeNotAnonymousMarker + "; exit 1; fi; " +
		"printf '%s\\n' \"volume inspect returned unexpected result: $inspect_out\" >&2; exit 1"
}

type dockerFileGuard struct {
	expectMissing bool
	expectedHash  string
}

const dockerShellHashFunc = `hash_file() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" 2>/dev/null | cut -d' ' -f1; elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" 2>/dev/null | cut -d' ' -f1; fi; }; `

func dockerFileGuardCommand(targetExpr string, guard *dockerFileGuard) string {
	if guard == nil {
		return ""
	}
	if guard.expectMissing {
		return "{ [ ! -e " + targetExpr + " ] || { echo '目标文件已被其他程序创建，请刷新后重试' >&2; exit 1; }; } && "
	}
	if guard.expectedHash == "" {
		return "{ echo '目标文件校验参数缺失，已取消写入' >&2; exit 1; } && "
	}
	return dockerShellHashFunc + "current=$(hash_file " + targetExpr + "); [ \"$current\" = \"" + guard.expectedHash + "\" ] || { echo '目标文件已被其他程序修改，请刷新后重试' >&2; exit 1; } && "
}

// dockerReplaceTempFileCommand 只替换准确目标文件；目标为目录时 GNU mv 会把
// 临时文件塞进目录并返回成功，所以写入前拒绝目录，写入后再确认目标仍是普通文件。
func dockerReplaceTempFileCommand(targetExpr string, tmpExpr string, tmpPath string, preserve string) string {
	overflow := targetExpr + "/" + path.Base(tmpPath)
	return "if [ -d " + targetExpr + " ]; then echo '目标路径已被目录占用，无法保存文件' >&2; exit 1; fi; " +
		preserve + " && mv -f " + tmpExpr + " " + targetExpr + " || exit 1; " +
		"if [ ! -f " + targetExpr + " ]; then rm -f " + overflow + " >/dev/null 2>&1 || true; echo '目标路径已被目录占用，无法保存文件' >&2; exit 1; fi"
}

// writeDockerRemoteFileAtomic 把内容分块写入远端临时文件，保留原文件权限/属主后
// 原子替换目标，避免 shell 重定向先截断旧文件。
func (m *SSHManager) writeDockerRemoteFileAtomic(sessionID string, dirExpr string, targetExpr string, tmpPrefix string, content string, timeout time.Duration) (string, error) {
	return m.writeDockerRemoteFile(sessionID, dirExpr, targetExpr, tmpPrefix, content, timeout, false, nil)
}

// writeDockerRemoteFileChecked 在替换前校验目标仍是调用方读到的那份内容（或仍不存在）。
func (m *SSHManager) writeDockerRemoteFileChecked(sessionID string, dirExpr string, targetExpr string, tmpPrefix string, content string, timeout time.Duration, guard dockerFileGuard) (string, error) {
	return m.writeDockerRemoteFile(sessionID, dirExpr, targetExpr, tmpPrefix, content, timeout, false, &guard)
}

// createDockerRemoteFileExclusive 与 writeDockerRemoteFileAtomic 类似，但只在
// 目标不存在时原子创建；用于 createOnly，避免并发请求互相覆盖。
func (m *SSHManager) createDockerRemoteFileExclusive(sessionID string, dirExpr string, targetExpr string, tmpPrefix string, content string, timeout time.Duration) (string, error) {
	return m.writeDockerRemoteFile(sessionID, dirExpr, targetExpr, tmpPrefix, content, timeout, true, nil)
}

func (m *SSHManager) writeDockerRemoteTempFile(sessionID string, dirExpr string, tmpPrefix string, content string) (string, string, error) {
	tmpOutput, tmpErr := m.runDockerShell(sessionID, "mkdir -p "+dirExpr+" && mktemp "+dirExpr+"/"+tmpPrefix+".XXXXXX", dockerListTimeout)
	if tmpErr != nil {
		return "", tmpOutput, tmpErr
	}
	tmpPath := strings.TrimSpace(tmpOutput)
	if !strings.HasPrefix(tmpPath, "/") {
		return "", "", fmt.Errorf("创建临时文件失败，请重试")
	}
	tmpExpr := shellQuotePath(tmpPath)
	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	for offset := 0; offset < len(encoded); offset += dockerComposeChunkSize {
		end := offset + dockerComposeChunkSize
		if end > len(encoded) {
			end = len(encoded)
		}
		output, chunkErr := m.runDockerShell(sessionID, "printf '%s' "+shellQuotePath(encoded[offset:end])+" | base64 -d >> "+tmpExpr, dockerActionTimeout)
		if chunkErr != nil {
			_, _ = m.runDockerShell(sessionID, "rm -f "+tmpExpr, dockerListTimeout)
			return "", output, chunkErr
		}
	}
	return tmpPath, "", nil
}

// dockerRemoteFilePreserveCommand 把 target 的权限/属主复制到临时文件。
func dockerRemoteFilePreserveCommand(targetExpr string, fileExpr string) string {
	return "if [ -e " + targetExpr + " ]; then mode=$(stat -c %a " + targetExpr + " 2>/dev/null || stat -f %Lp " + targetExpr + " 2>/dev/null); [ -z \"$mode\" ] || chmod \"$mode\" " + fileExpr + " 2>/dev/null || true; owner=$(stat -c %u:%g " + targetExpr + " 2>/dev/null || stat -f %u:%g " + targetExpr + " 2>/dev/null); [ -z \"$owner\" ] || chown \"$owner\" " + fileExpr + " 2>/dev/null || true; fi"
}

func (m *SSHManager) writeDockerRemoteFile(sessionID string, dirExpr string, targetExpr string, tmpPrefix string, content string, timeout time.Duration, exclusive bool, guard *dockerFileGuard) (string, error) {
	tmpPath, output, tmpErr := m.writeDockerRemoteTempFile(sessionID, dirExpr, tmpPrefix, content)
	if tmpErr != nil {
		return output, tmpErr
	}
	tmpExpr := shellQuotePath(tmpPath)
	if exclusive {
		// ln 在目标已存在为文件时失败；但目标是目录时 GNU ln 会把链接建到目录
		// 里面并返回成功，因此必须再确认目标本身是普通文件，并清理误建的链接。
		overflow := targetExpr + "/" + path.Base(tmpPath)
		command := "if ln " + tmpExpr + " " + targetExpr + " 2>&1; then " +
			"if [ -f " + targetExpr + " ]; then rm -f " + tmpExpr + " >/dev/null 2>&1 || true; exit 0; fi; " +
			"rm -f " + overflow + " >/dev/null 2>&1 || true; " +
			"rm -f " + tmpExpr + " >/dev/null 2>&1 || true; " +
			"echo '目标路径已被目录占用，创建 compose 文件失败' >&2; exit 1; " +
			"else rc=$?; rm -f " + tmpExpr + " >/dev/null 2>&1 || true; exit $rc; fi"
		output, linkErr := m.runDockerShell(sessionID, command, timeout)
		if linkErr != nil {
			return output, linkErr
		}
		return "", nil
	}
	preserve := dockerRemoteFilePreserveCommand(targetExpr, tmpExpr)
	command := dockerFileGuardCommand(targetExpr, guard) + dockerReplaceTempFileCommand(targetExpr, tmpExpr, tmpPath, preserve)
	if output, mvErr := m.runDockerShell(sessionID, command, timeout); mvErr != nil {
		_, _ = m.runDockerShell(sessionID, "rm -f "+tmpExpr, dockerListTimeout)
		return output, mvErr
	}
	return "", nil
}

func (m *SSHManager) readDockerRemoteFileExpr(sessionID string, fileExpr string) (bool, string, error) {
	output, err := m.runDockerShell(sessionID, "if [ -f "+fileExpr+" ]; then printf E; base64 < "+fileExpr+"; else printf M; fi", dockerActionTimeout)
	if err != nil {
		return false, "", fmt.Errorf("%w: %s", err, dockerErrorMessage(output, nil))
	}
	if output == "M" {
		return false, "", nil
	}
	if !strings.HasPrefix(output, "E") {
		return false, "", fmt.Errorf("读取远端文件失败")
	}
	encoded := strings.Join(strings.Fields(output[1:]), "")
	if encoded == "" {
		return true, "", nil
	}
	decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if decodeErr != nil {
		return false, "", fmt.Errorf("读取远端文件失败: %w", decodeErr)
	}
	return true, string(decoded), nil
}

// rollbackDockerComposeFile 在 .env 写入失败后恢复 compose 文件。恢复内容先
// 上传到临时文件，再在同一次远端 shell 中比较当前内容哈希并立即 mv/rm，
// 避免“先读取确认、再上传/删除”之间较长的并发修改窗口。
// 返回空字符串表示回滚成功；否则返回给用户看的说明。
func (m *SSHManager) rollbackDockerComposeFile(sessionID string, dirExpr string, targetExpr string, originalContent string, writtenContent string, originalExists bool) string {
	const changedMarker = "__LUMETERM_COMPOSE_CHANGED__"
	expectedHash := sha256Hex(writtenContent)
	if originalExists {
		tmpPath, tmpOutput, tmpErr := m.writeDockerRemoteTempFile(sessionID, dirExpr, ".lumeterm-compose-restore", originalContent)
		if tmpErr != nil {
			return "回滚 compose 文件失败: " + dockerErrorMessage(tmpOutput, tmpErr)
		}
		tmpExpr := shellQuotePath(tmpPath)
		preserve := dockerRemoteFilePreserveCommand(targetExpr, tmpExpr)
		command := dockerShellHashFunc + "current=$(hash_file " + targetExpr + "); if [ \"$current\" = \"" + expectedHash + "\" ]; then " +
			dockerReplaceTempFileCommand(targetExpr, tmpExpr, tmpPath, preserve) + "; else rm -f " + tmpExpr + " >/dev/null 2>&1 || true; echo " + changedMarker + " >&2; exit 1; fi"
		output, rollbackErr := m.runDockerShell(sessionID, command, dockerListTimeout)
		if rollbackErr == nil {
			return ""
		}
		if strings.Contains(output+" "+rollbackErr.Error(), changedMarker) {
			return "compose 文件已被其他程序修改或删除，跳过自动回滚"
		}
		_, _ = m.runDockerShell(sessionID, "rm -f "+tmpExpr, dockerListTimeout)
		return "回滚 compose 文件失败: " + dockerErrorMessage(output, rollbackErr)
	}
	command := dockerShellHashFunc + "current=$(hash_file " + targetExpr + "); if [ \"$current\" = \"" + expectedHash + "\" ]; then rm -f " + targetExpr + "; else echo " + changedMarker + " >&2; exit 1; fi"
	output, rollbackErr := m.runDockerShell(sessionID, command, dockerListTimeout)
	if rollbackErr == nil {
		return ""
	}
	if strings.Contains(output+" "+rollbackErr.Error(), changedMarker) {
		return "compose 文件已被其他程序修改或删除，跳过自动回滚"
	}
	return "回滚新 compose 文件失败: " + dockerErrorMessage(output, rollbackErr)
}

func composeTargetExistsProbe(dirExpr string, targetName string) string {
	probe := composeFileExistsProbe(dirExpr)
	for _, name := range composeDefaultFileNames {
		if name == targetName {
			return probe
		}
	}
	return probe + "if [ -e " + dirExpr + "/" + targetName + " ]; then printf yes; fi; "
}

func dockerComposeProjectFromLabelText(labels string) string {
	for _, part := range strings.Split(labels, ",") {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "com.docker.compose.project" || key == "io.podman.compose.project" {
			if name := strings.TrimSpace(value); name != "" {
				return name
			}
		}
	}
	return ""
}

func dockerComposeStateIsStopped(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "exited", "dead", "created", "configured", "stopped":
		return true
	}
	return false
}

// dockerComposeProjectStopped 在服务端重新查询项目容器状态，供外部项目保存前授权。
func (m *SSHManager) dockerComposeProjectStopped(sessionID string, engine containerEngine, name string) (bool, error) {
	if engine.Kind == containerEnginePodman {
		output, err := m.runDockerWithEngine(sessionID, engine, []string{"ps", "-a", "--format", "json"}, dockerListTimeout)
		if err != nil {
			return false, dockerCommandFailure(output, err)
		}
		items, parseErr := parseDockerJSONArray(output)
		if parseErr != nil {
			return false, parseErr
		}
		for _, item := range items {
			labels, _ := item["Labels"].(map[string]interface{})
			project := strings.TrimSpace(toDockerString(labels["com.docker.compose.project"]))
			if project == "" {
				project = strings.TrimSpace(toDockerString(labels["io.podman.compose.project"]))
			}
			if project != name {
				continue
			}
			if !dockerComposeStateIsStopped(mapStringValue(item, "State")) {
				return false, nil
			}
		}
		return true, nil
	}
	output, err := m.runDockerWithEngine(sessionID, engine, []string{"ps", "-a", "--format", "{{json .}}"}, dockerListTimeout)
	if err != nil {
		return false, dockerCommandFailure(output, err)
	}
	items, parseErr := parseDockerJSONLines(output)
	if parseErr != nil {
		return false, parseErr
	}
	for _, item := range items {
		if dockerComposeProjectFromLabelText(toDockerString(item["Labels"])) != name {
			continue
		}
		if !dockerComposeStateIsStopped(toDockerString(item["State"])) {
			return false, nil
		}
	}
	return true, nil
}

// dockerComposeProjectStoppedOnPeerEngine 在删除共享的 Compose 文件或托管目录前，
// 检查同一 SSH 账户下另一个独立运行时是否仍有同名项目未停止。Docker 与 Podman
// 各自维护容器，但项目记录和配置文件是共享的；只停止当前引擎不能授权删除仍被
// 另一个引擎使用的文件。这里重新探测两个引擎，避免使用页面打开时的旧可用性快照。
func (m *SSHManager) dockerComposeProjectStoppedOnPeerEngine(sessionID string, selected containerEngine, name string) (string, bool, error) {
	output, err := m.runDockerShell(sessionID, containerEngineProbeScript, dockerListTimeout)
	if err != nil {
		return "", false, dockerCommandFailure(output, err)
	}
	if !strings.Contains(output, "docker_ready=") || !strings.Contains(output, "podman_ready=") {
		return "", false, fmt.Errorf("其他容器引擎探测输出无法解析")
	}
	probe := parseContainerEngineProbe(output)
	if probe.DockerIsPodman {
		// docker 兼容脚本与原生 Podman 指向同一运行时，不需要重复检查。
		return "", true, nil
	}
	peerKind := containerEnginePodman
	if selected.Kind == containerEnginePodman {
		peerKind = containerEngineDocker
	}
	peerName := "Docker"
	peerInstalled, peerReady := probe.DockerInstalled, probe.DockerReady
	if peerKind == containerEnginePodman {
		peerName = "Podman"
		peerInstalled, peerReady = probe.PodmanInstalled, probe.PodmanReady
	}
	if !peerInstalled {
		return "", true, nil
	}
	if !peerReady {
		// 已安装但探测失败不能当作“没有运行中的容器”：Docker live-restore 或
		// daemonless Podman 的容器都可能在 daemon/info 不可用时继续运行。无法确认
		// 同名项目状态时必须失败关闭，保留共享文件与记录。
		return peerName, false, fmt.Errorf("%s 已安装但当前不可用，无法确认同名项目的运行状态", peerName)
	}
	peer := containerEngine{Kind: peerKind, Binary: peerKind, Ready: true}
	stopped, checkErr := m.dockerComposeProjectStopped(sessionID, peer, name)
	if checkErr != nil {
		return peer.displayName(), false, checkErr
	}
	return peer.displayName(), stopped, nil
}

func (m *SSHManager) dockerComposeSave(sessionID string, engine containerEngine, params map[string]interface{}) (result map[string]interface{}) {
	name, err := validateDockerComposeName(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(err)
	}
	if dockerParamBool(params, "registerOnly") {
		// 新建表单的 compose 文件已成功写入、仅位置记录失败时，重试只补登记，不重写文件；
		// 否则 createOnly 会因为同名配置已存在而永远挡住重试。
		return m.registerDockerComposeProject(sessionID, name, params)
	}
	content := toDockerString(params["content"])
	if strings.TrimSpace(content) == "" {
		return dockerFailure(fmt.Errorf("compose 文件内容为空"))
	}
	if len(content) > dockerMaxComposeSize {
		return dockerFailure(fmt.Errorf("compose 文件过大"))
	}
	// envContent 为原始 .env 文本（保留多行引号等写法）；envs 仅作为旧调用方的兼容回退。
	// 没有 envContent/envs 时不写 .env，避免任何调用方漏字段时把已有 .env 清空。
	writeEnv := dockerParamBool(params, "writeEnv")
	envContent := ""
	shouldWriteEnv := false
	if writeEnv {
		if raw, ok := params["envContent"]; ok {
			envContent = toDockerString(raw)
			shouldWriteEnv = true
		} else if raw, ok := params["envs"]; ok && raw != nil {
			var envBuilder strings.Builder
			for _, item := range dockerParamKeyValues(params, "envs") {
				envBuilder.WriteString(item.Key)
				envBuilder.WriteString("=")
				envBuilder.WriteString(item.Value)
				envBuilder.WriteString("\n")
			}
			envContent = envBuilder.String()
			shouldWriteEnv = true
		}
	}
	if len(envContent) > dockerMaxEnvSize {
		return dockerFailure(fmt.Errorf(".env 文件过大"))
	}
	dirExpr, err := composeDirExpr(params, name)
	if err != nil {
		return dockerFailure(err)
	}
	// 保存到编辑器实际读取的文件，避免托管目录里用 custom.yml 时改动写到默认文件。
	targetName := "docker-compose.yml"
	if fileName := strings.TrimSpace(dockerParamString(params, "fileName")); fileName != "" {
		if !dockerComposeFilePat.MatchString(fileName) {
			return dockerFailure(fmt.Errorf("compose 文件名非法"))
		}
		targetName = fileName
	}
	targetExpr := dirExpr + "/" + targetName
	envTargetExpr := dirExpr + "/.env"
	// 临时文件必须和目标在同一目录，mv 替换才是同一文件系统内的原子操作。
	fileDirExpr := dirExpr
	createOnly := dockerParamBool(params, "createOnly")
	if !createOnly {
		if editorTarget, editorEnv, editorDir, matched := composeEditorTargetExprs(params, targetName); matched {
			targetExpr, envTargetExpr, fileDirExpr = editorTarget, editorEnv, editorDir
		}
	}
	keepExternal := dockerParamBool(params, "keepExternal")
	if createOnly {
		releaseNameLock, lockErr := m.acquireDockerComposeNameLock(sessionID, name)
		if lockErr != nil {
			return dockerFailure(lockErr)
		}
		defer func() {
			releaseErr := releaseNameLock()
			if releaseErr == nil {
				return
			}
			lockMessage := "项目名称锁清理失败，同名创建可能暂时被占用: " + releaseErr.Error()
			if result == nil {
				result = dockerResult(false, "", lockMessage, false)
				return
			}
			if existing, _ := result["message"].(string); strings.TrimSpace(existing) != "" {
				result["message"] = existing + "\n" + lockMessage
			} else {
				result["message"] = lockMessage
			}
		}()
		if engine.Kind == containerEngineDocker || engine.composeListSupported() {
			statusOutput, statusErr := m.runDockerWithEngine(sessionID, engine, []string{"compose", "ls", "-a", "--format", "json"}, dockerListTimeout)
			if statusErr != nil {
				if code := dockerErrorCode(statusOutput, statusErr); engine.Kind == containerEngineDocker && code != "DOCKER_COMPOSE_UNAVAILABLE" {
					return dockerResult(false, code, "无法确认项目名是否已被占用: "+dockerErrorMessage(statusOutput, statusErr), isChannelOpenUnavailableError(statusErr))
				}
			} else {
				items, parseErr := parseDockerJSONArray(statusOutput)
				if parseErr != nil {
					if engine.Kind == containerEngineDocker {
						return dockerResult(false, "", "无法确认项目名是否已被占用: "+parseErr.Error(), false)
					}
				} else {
					for _, item := range items {
						if strings.TrimSpace(toDockerString(item["Name"])) == name {
							return dockerFailure(fmt.Errorf("项目已存在，请换一个名称"))
						}
					}
				}
			}
		}
		if engine.Kind == containerEnginePodman {
			// podman-compose 没有 `ls`（或其输出不可解析）时，继续用容器标签
			// 检查外部同名项目，避免创建出同名项目到不同目录。查询或解析失败
			// 都不能当作名称空闲继续创建，否则会在已有同名外部项目时静默创建
			// 第二份同名配置；有效的空列表才允许继续。
			output, psErr := m.runDockerWithEngine(sessionID, engine, []string{"ps", "-a", "--format", "json"}, dockerListTimeout)
			if psErr != nil {
				return dockerResult(false, dockerErrorCode(output, psErr), "无法确认项目名是否已被占用: "+dockerErrorMessage(output, psErr), isChannelOpenUnavailableError(psErr))
			}
			items, parseErr := parseDockerJSONArray(output)
			if parseErr != nil {
				return dockerResult(false, "", "无法确认项目名是否已被占用: "+parseErr.Error(), false)
			}
			for existing := range podmanComposeStatusFromContainerItems(items) {
				if existing == name {
					return dockerFailure(fmt.Errorf("项目已存在，请换一个名称"))
				}
			}
		}
		scanOutput, scanErr := m.runDockerShell(sessionID, composeListDirectoriesCommand(), dockerListTimeout)
		if scanErr != nil {
			return dockerResult(false, dockerErrorCode(scanOutput, scanErr), "无法确认项目名是否已被占用: "+dockerErrorMessage(scanOutput, scanErr), isChannelOpenUnavailableError(scanErr))
		}
		for _, line := range strings.Split(scanOutput, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if strings.TrimSpace(strings.SplitN(line, "\t", 2)[0]) == name {
				return dockerFailure(fmt.Errorf("项目已存在，请换一个名称"))
			}
		}
		records, recordErr := m.readDockerComposeProjectRecords(sessionID)
		if recordErr != nil {
			return dockerFailure(fmt.Errorf("无法读取自定义项目记录，已取消保存: %w", recordErr))
		}
		for _, record := range records {
			if record.Name == name {
				return dockerFailure(fmt.Errorf("项目已存在，请换一个名称"))
			}
		}
		existsOutput, existsErr := m.runDockerShell(sessionID, composeTargetExistsProbe(dirExpr, targetName), dockerListTimeout)
		if existsErr != nil {
			return dockerResult(false, dockerErrorCode(existsOutput, existsErr), dockerErrorMessage(existsOutput, existsErr), isChannelOpenUnavailableError(existsErr))
		}
		if strings.Contains(existsOutput, "yes") {
			return dockerFailure(fmt.Errorf("目标目录已存在 compose 配置文件，请换一个目录或项目名"))
		}
	}
	// 编辑器加载时的文件版本（前端随保存请求回传）。校验必须以加载时版本为基准：
	// 保存时重读会把编辑窗口内其他程序的修改当成“原文”，校验通过后草稿会静默覆盖
	// 那次修改。外部项目保存路径必须携带这两个版本。
	loadedYaml, hasLoadedYaml := "", false
	if raw, ok := params["originalContent"]; ok {
		loadedYaml = toDockerString(raw)
		hasLoadedYaml = true
	}
	loadedEnv, hasLoadedEnv := "", false
	if raw, ok := params["originalEnv"]; ok {
		loadedEnv = toDockerString(raw)
		hasLoadedEnv = true
	}
	loadedEnvExists := dockerParamBool(params, "originalEnvExists")
	if keepExternal && !createOnly && (!hasLoadedYaml || !hasLoadedEnv) {
		return dockerFailure(fmt.Errorf("缺少编辑器加载时的文件版本，请刷新项目后重试"))
	}
	if hasLoadedYaml && len(loadedYaml) > dockerMaxComposeSize {
		return dockerFailure(fmt.Errorf("加载时的 compose 文件过大，请刷新项目后重试"))
	}
	if hasLoadedEnv && len(loadedEnv) > dockerMaxEnvSize {
		return dockerFailure(fmt.Errorf("加载时的 .env 文件过大，请刷新项目后重试"))
	}
	originalExists, originalContent, originalErr := false, "", error(nil)
	envOriginalExists, envOriginalContent := false, ""
	if hasLoadedYaml && hasLoadedEnv {
		originalExists = true
		originalContent = loadedYaml
		envOriginalExists = loadedEnvExists
		envOriginalContent = loadedEnv
	} else if shouldWriteEnv {
		originalExists, originalContent, originalErr = m.readDockerRemoteFileExpr(sessionID, targetExpr)
		if originalErr != nil {
			return dockerFailure(fmt.Errorf("读取原 compose 文件失败，已取消保存: %w", originalErr))
		}
		envOriginalExists, envOriginalContent, originalErr = m.readDockerRemoteFileExpr(sessionID, envTargetExpr)
		if originalErr != nil {
			return dockerFailure(fmt.Errorf("读取原 .env 文件失败，已取消保存: %w", originalErr))
		}
	}
	if keepExternal && !createOnly {
		// 外部项目只允许在停止状态编辑；不能只信前端打开弹窗时的快照，
		// 写入前由服务端重新确认该项目没有运行/暂停/重启中的容器。
		if stopped, checkErr := m.dockerComposeProjectStopped(sessionID, engine, name); checkErr != nil {
			return dockerResult(false, dockerErrorCode("", checkErr), "无法确认外部项目是否已停止，已取消保存: "+checkErr.Error(), isChannelOpenUnavailableError(checkErr))
		} else if !stopped {
			return dockerResult(false, "", "外部项目仍有运行、暂停或重启中的容器，仅停止后可编辑配置文件", false)
		}
	}
	var output string
	var fileErr error
	if createOnly {
		output, fileErr = m.createDockerRemoteFileExclusive(sessionID, dirExpr, targetExpr, ".lumeterm-compose", content, dockerActionTimeout)
	} else if shouldWriteEnv || hasLoadedYaml {
		guard := dockerFileGuard{expectMissing: !originalExists}
		if originalExists {
			guard.expectedHash = sha256Hex(originalContent)
		}
		output, fileErr = m.writeDockerRemoteFileChecked(sessionID, fileDirExpr, targetExpr, ".lumeterm-compose", content, dockerActionTimeout, guard)
	} else {
		output, fileErr = m.writeDockerRemoteFileAtomic(sessionID, fileDirExpr, targetExpr, ".lumeterm-compose", content, dockerActionTimeout)
	}
	if fileErr != nil {
		return dockerResult(false, dockerErrorCode(output, fileErr), "写入 compose 文件失败\n"+dockerErrorMessage(output, fileErr), isChannelOpenUnavailableError(fileErr))
	}
	if shouldWriteEnv {
		envGuard := dockerFileGuard{expectMissing: !envOriginalExists}
		if envOriginalExists {
			envGuard.expectedHash = sha256Hex(envOriginalContent)
		}
		output, envErr := m.writeDockerRemoteFileChecked(sessionID, fileDirExpr, envTargetExpr, ".lumeterm-env", envContent, dockerActionTimeout, envGuard)
		if envErr != nil {
			rollbackStatus := m.rollbackDockerComposeFile(sessionID, fileDirExpr, targetExpr, originalContent, content, originalExists)
			if rollbackStatus == "" {
				rollbackStatus = "已回滚 compose 文件"
			}
			return dockerResult(false, dockerErrorCode(output, envErr), "写入 .env 失败\n"+dockerErrorMessage(output, envErr)+"\n"+rollbackStatus, isChannelOpenUnavailableError(envErr))
		}
	}
	result = dockerResult(true, "", "", false)
	// 新建项目无论是否位于默认托管目录都记录明确的配置文件路径，保证容器尚未
	// 创建（例如创建时未勾选立即启动）时卡片也能显式传 -f，不被后来出现的其它
	// 默认文件或 COMPOSE_FILE 影响。自定义目录同时依赖记录在未启动/down 后恢复条目。
	explicitDir := strings.TrimSpace(dockerParamString(params, "dir"))
	if !keepExternal && (createOnly || (explicitDir != "" && !isManagedComposeDir(explicitDir))) {
		if recordErr := m.saveDockerComposeProjectRecord(sessionID, name, dirExpr, targetName); recordErr != nil {
			if createOnly {
				// 文件写入与位置登记是两个独立步骤。新建项目时位置记录决定后续能否
				// 始终使用这份固定配置（自定义目录还决定能否重新出现在列表），所以
				// 登记失败不能返回 success；同时标出文件已写入，表单据此保留“仅补登记”重试。
				result["success"] = false
				result["fileSaved"] = true
				result["message"] = "compose 文件已保存，但记录项目位置失败: " + recordErr.Error() + "；请重试补登记项目位置，登记完成前不会启动项目"
				return result
			}
			result["message"] = "项目已保存，但记录项目位置失败: " + recordErr.Error()
		}
	}
	return result
}

// composeFileFlags 用 docker compose ls 报告的配置文件生成 -f 参数，
// 外部项目使用自定义文件名时也能正确操作，而不是碰运气找默认文件。
// configFiles 允许传数组：单个路径本身可能含逗号，字符串仍按逗号拆分仅为
// 兼容旧调用方。
func composeFileFlags(params map[string]interface{}) (string, error) {
	flags := ""
	for _, item := range dockerParamStringList(params, "configFiles") {
		expr, err := composePathExpr(item)
		if err != nil {
			return "", err
		}
		flags += " -f " + expr
	}
	return flags, nil
}

// dockerParamStringList 读取字符串列表参数。数组逐项取值（无歧义，路径含逗号也
// 不会被拆开）；字符串按逗号拆分并去掉空项，保持旧行为。
func dockerParamStringList(params map[string]interface{}, key string) []string {
	if params == nil {
		return nil
	}
	if list, ok := params[key].([]string); ok {
		items := make([]string, 0, len(list))
		for _, entry := range list {
			if value := strings.TrimSpace(entry); value != "" {
				items = append(items, value)
			}
		}
		return items
	}
	if list, ok := params[key].([]interface{}); ok {
		items := make([]string, 0, len(list))
		for _, entry := range list {
			if value := strings.TrimSpace(toDockerString(entry)); value != "" {
				items = append(items, value)
			}
		}
		return items
	}
	items := make([]string, 0)
	for _, item := range strings.Split(dockerParamString(params, key), ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func composeShellCommandForEngine(engine containerEngine, dirExpr string, name string, action string, extra string, fileFlags string) string {
	return "cd " + dirExpr + " && LC_ALL=C " + engine.composePrefix() + " -p " + shellQuotePath(name) + fileFlags + " " + action + extra
}

// composeForcePullPlan 返回强制拉取所需的前置 pull 及 up 附加参数。
// podman-compose 1.x 的 up 不支持 --pull always，且 pull 默认跳过本地已有镜像，
// 且不向上传递 pull 失败；旧版 docker-compose v1 也没有 up --pull，但 pull
// 本身就强制拉取并正确返回错误；Docker Compose v2 保持 up --pull always。
func composeForcePullPlan(engine containerEngine, forcePull bool) (pullNeeded bool, upExtra string) {
	if !forcePull {
		return false, ""
	}
	if engine.Kind == containerEnginePodman && (engine.composeUsesPodmanCompose() || engine.ComposeKind == containerComposePodmanWrapperLegacy) {
		return true, ""
	}
	return false, " --pull always"
}

// pullPodmanComposeImages 通过配置展开得到真实镜像引用，再逐个执行
// podman pull。强制拉取不做静默回退：即使服务同时配置了 build 和远程 image，
// 拉取失败也必须中止，不能把本地构建成功当成强制拉取成功。
func (m *SSHManager) pullPodmanComposeImages(sessionID string, engine containerEngine, dirExpr string, name string, fileFlags string) (string, error) {
	configOutput, configErr := m.runDockerShell(sessionID, composeShellCommandForEngine(engine, dirExpr, name, "config", "", fileFlags), dockerListTimeout)
	if configErr != nil {
		return configOutput, configErr
	}
	loadExtendsFile := func(file string) (string, error) {
		file = strings.TrimSpace(file)
		if file == "" || strings.ContainsAny(file, "\x00\n\r") {
			return "", fmt.Errorf("extends 文件路径非法")
		}
		clean := path.Clean(file)
		if strings.HasPrefix(clean, "/") {
			return m.runDockerShell(sessionID, "cat "+shellQuotePath(clean), dockerListTimeout)
		}
		if strings.HasPrefix(clean, "-") {
			clean = "./" + clean
		}
		return m.runDockerShell(sessionID, "cd "+dirExpr+" && cat "+shellQuotePath(clean), dockerListTimeout)
	}
	targets, parseErr := podmanComposeImagesFromConfigWithLoader(configOutput, loadExtendsFile)
	if parseErr != nil {
		return configOutput, parseErr
	}
	outputs := make([]string, 0, len(targets))
	for _, target := range targets {
		output, pullErr := m.runDockerWithEngine(sessionID, engine, []string{"pull", target.Image}, dockerComposeTimeout)
		if pullErr != nil {
			return output, pullErr
		}
		if trimmed := strings.TrimSpace(output); trimmed != "" {
			outputs = append(outputs, trimmed)
		}
	}
	return strings.Join(outputs, "\n"), nil
}

func (m *SSHManager) dockerComposeUp(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	name, err := validateDockerComposeName(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(err)
	}
	dirExpr, err := composeDirExpr(params, name)
	if err != nil {
		return dockerFailure(err)
	}
	fileFlags, err := composeFileFlags(params)
	if err != nil {
		return dockerFailure(err)
	}
	pullNeeded, upExtra := composeForcePullPlan(engine, dockerParamBool(params, "forcePull"))
	pullOutput := ""
	if pullNeeded {
		// 拉取失败时不继续启动，保持“强制拉取并启动”的语义。
		var pullErr error
		if engine.Kind == containerEnginePodman && engine.composeUsesPodmanCompose() {
			pullOutput, pullErr = m.pullPodmanComposeImages(sessionID, engine, dirExpr, name, fileFlags)
		} else {
			pullOutput, pullErr = m.runDockerShell(sessionID, composeShellCommandForEngine(engine, dirExpr, name, "pull", "", fileFlags), dockerComposeTimeout)
		}
		if pullErr != nil {
			return dockerResult(false, dockerErrorCode(pullOutput, pullErr), "强制拉取镜像失败\n"+dockerErrorMessage(pullOutput, pullErr), isChannelOpenUnavailableError(pullErr))
		}
	}
	command := composeShellCommandForEngine(engine, dirExpr, name, "up", " -d"+upExtra, fileFlags)
	output, commandErr := m.runDockerShell(sessionID, command, dockerComposeTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.TrimSpace(strings.TrimSpace(pullOutput) + "\n" + strings.TrimSpace(output))
	return result
}

func (m *SSHManager) dockerComposeDown(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	name, err := validateDockerComposeName(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(err)
	}
	dirExpr, err := composeDirExpr(params, name)
	if err != nil {
		return dockerFailure(err)
	}
	fileFlags, err := composeFileFlags(params)
	if err != nil {
		return dockerFailure(err)
	}
	// “停止项目”只停止容器，不删除容器/网络；删除项目由 compose.remove 负责 down。
	output, commandErr := m.runDockerShell(sessionID, composeShellCommandForEngine(engine, dirExpr, name, "stop", "", fileFlags), dockerComposeTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.TrimSpace(output)
	return result
}

func (m *SSHManager) dockerComposeRemove(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	name, err := validateDockerComposeName(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(err)
	}
	dir := dockerParamString(params, "dir")
	dirExpr, err := composeDirExpr(params, name)
	if err != nil {
		return dockerFailure(err)
	}
	fileFlags, err := composeFileFlags(params)
	if err != nil {
		return dockerFailure(err)
	}
	// 删除重试要能识别“目录/配置已被上次删除移除、只剩记录没删掉”的残留记录：
	// readDockerComposeProjectRecords 会过滤掉这类记录，所以这里读取带存在状态的原始记录。
	states, stateErr := m.readDockerComposeProjectRecordStates(sessionID)
	if stateErr != nil {
		return dockerResult(false, dockerErrorCode("", stateErr), "读取自定义项目记录失败，已取消删除: "+stateErr.Error(), isChannelOpenUnavailableError(stateErr))
	}
	var matchedRecord *dockerComposeProjectRecord
	var matchedState *dockerComposeProjectRecordState
	matchedManagedRecord := false
	for index := range states {
		if dockerComposeRecordMatches(states[index].Record, name, dir) {
			matchedRecord = &states[index].Record
			matchedState = &states[index]
			// 必须与当前会话托管根的物理路径整路径比较：路径后缀匹配会把
			// /srv/archive/.lumeterm/docker/compose/demo 这类自定义目录误判成
			// 托管项目，删除时把整个目录连同用户其他数据移入回收站。
			if root, rootOk := m.managedComposeRoot(sessionID); rootOk {
				matchedManagedRecord = dockerComposeRecordIsManagedDir(states[index].Record, root)
			}
			break
		}
	}
	if matchedRecord != nil && strings.TrimSpace(dir) == "" {
		// 防止直接调用绑定且不传 dir 时在默认托管目录执行了错误的项目。
		dirExpr, err = composePathExpr(matchedRecord.Dir)
		if err != nil {
			return dockerFailure(err)
		}
	}
	var downOutput string
	var downErr error
	// down 没有成功执行时（目录已不在原位置、配置文件已不存在、目录里没有 compose 文件），
	// 不能只凭“文件不在”就推断上次删除已经停掉项目：它们也可能是在项目运行期间被外部
	// 改动（删除目录、给配置改名）。继续清理前必须由服务端确认项目没有运行中的容器，
	// 否则用户会以为项目已经停止。仍在运行时照常执行 down，down 不成功就保留一切并报错。
	projectStopped := func() (bool, map[string]interface{}) {
		stopped, checkErr := m.dockerComposeProjectStopped(sessionID, engine, name)
		if checkErr != nil {
			return false, dockerResult(false, dockerErrorCode("", checkErr), "无法确认项目是否仍在运行，已取消删除: "+checkErr.Error(), isChannelOpenUnavailableError(checkErr))
		}
		return stopped, nil
	}
	runningFailure := func(reason string) map[string]interface{} {
		message := "项目仍有运行中的容器，" + reason + "，无法执行 " + engine.composePrefix() + " down 停止项目；请先手动停止项目后重试"
		code := ""
		channelBusy := false
		if downErr != nil {
			// down 确实执行过却失败时带上原因（例如守护进程不可用），否则用户无从判断该怎么办。
			message += "\n" + dockerErrorMessage(downOutput, downErr)
			code = dockerErrorCode(downOutput, downErr)
			channelBusy = isChannelOpenUnavailableError(downErr)
		}
		return dockerResult(false, code, message, channelBusy)
	}
	skipDown := false
	dirGone := false
	if !skipDown {
		// 目录已经不在原位置时（例如上次已把托管目录移入回收站，只是记录清理失败），
		// `cd` 失败会让每次重试都停在 down 失败分支，永远到不了残留记录清理。守卫只
		// 输出标记、不执行 down。
		downScript := "if [ ! -e " + dirExpr + " ] && [ ! -L " + dirExpr + " ]; then printf '%s' '" + dockerComposeTrashDirGoneMarker + "'; exit 0; fi; " +
			composeShellCommandForEngine(engine, dirExpr, name, "down", "", fileFlags)
		downOutput, downErr = m.runDockerShell(sessionID, downScript, dockerComposeTimeout)
		if downErr == nil && strings.Contains(downOutput, dockerComposeTrashDirGoneMarker) {
			dirGone = true
		}
	}
	if dirGone {
		stopped, failure := projectStopped()
		if failure != nil {
			return failure
		}
		if !stopped {
			return runningFailure("项目目录已不存在")
		}
		skipDown = true
	}
	if matchedRecord == nil && !isManagedComposeDir(dir) {
		if downErr != nil {
			return dockerResult(false, dockerErrorCode(downOutput, downErr), dockerErrorMessage(downOutput, downErr), isChannelOpenUnavailableError(downErr))
		}
		result := dockerResult(true, "", "", false)
		if skipDown {
			result["output"] = "项目目录不存在，未执行 " + engine.composePrefix() + " down；项目当前没有运行中的容器"
		} else {
			result["output"] = "外部项目仅执行 " + engine.composePrefix() + " down，未删除文件"
		}
		return result
	}
	// down 失败可能只是守护进程不可用；此时删掉项目文件会让用户无法用原配置重试。
	// 只有两种“没有资源可停”的情况才继续清理，且同样都要先确认项目已经停止：
	// 记录里的配置文件确实已经不在（服务端事实，down 用它必然失败，例如显式 -f 指向
	// 已删除的文件时 compose 报 stat … no such file or directory）；或者报错表明目录里
	// 没有 compose 文件（未传 -f 且文件名不是默认名）。确认不了项目状态（例如守护进程
	// 不可用）时一律保留，残留记录要等能确认后再清理。
	if downErr != nil {
		recordedConfigMissing := matchedState != nil && !matchedState.FileExists
		if !recordedConfigMissing && !strings.Contains(strings.ToLower(downOutput+downErr.Error()), "no configuration file provided") {
			return dockerResult(false, dockerErrorCode(downOutput, downErr), "已保留项目文件\n"+dockerErrorMessage(downOutput, downErr), isChannelOpenUnavailableError(downErr))
		}
		stopped, failure := projectStopped()
		if failure != nil {
			failure["message"] = "已保留项目文件\n" + toDockerString(failure["message"])
			return failure
		}
		if !stopped {
			return runningFailure("且目录中没有可用的 compose 配置文件")
		}
	}
	// 到这里当前引擎上的 stop/down 已成功或已确认项目停止，且接下来确实会删除共享的
	// 配置文件或移动托管目录。删除前必须确认另一个独立容器引擎没有运行同名项目；
	// 否则另一个引擎的容器仍依赖该路径，单边 down 成功不能授权删除。检查失败时保持
	// 文件与记录不变；仅有运行但未落盘的外部项目不会走到这里。
	if peerName, stopped, peerErr := m.dockerComposeProjectStoppedOnPeerEngine(sessionID, engine, name); peerErr != nil {
		return dockerResult(false, dockerErrorCode("", peerErr),
			"无法确认其他容器引擎上的同名项目是否已停止，已保留项目文件与记录: "+dockerErrorMessage("", peerErr),
			isChannelOpenUnavailableError(peerErr))
	} else if !stopped {
		return dockerResult(false, "", peerName+" 上仍有同名项目在运行、暂停或重启中，已保留共享的项目配置文件与记录；请先停止该引擎上的项目后重试", false)
	}
	if matchedRecord != nil && !matchedManagedRecord {
		output, commandErr := m.runDockerShell(sessionID, dockerComposeSafeDeleteCommand(dirExpr, matchedRecord.FileName), dockerActionTimeout)
		if commandErr != nil {
			return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
		}
		if recordErr := m.removeDockerComposeProjectRecord(sessionID, name); recordErr != nil {
			// 配置已删但记录还在：必须让用户知道需要重试清理，不能报告删除完成，
			// 否则残留记录会把项目重新加回列表并指向原路径。
			return dockerResult(false, "", "已停止项目并删除 compose 配置，但项目记录清理失败: "+recordErr.Error()+"；重试删除将只清理残留记录", false)
		}
		result := dockerResult(true, "", "", false)
		switch {
		case matchedState != nil && !matchedState.DirExists:
			result["output"] = "项目目录已不在原位置，已清理残留项目记录"
		case matchedState != nil && !matchedState.FileExists:
			if downErr == nil && !skipDown {
				// 记录里的配置文件已不在，但项目仍在运行：这次是用列表给出的配置文件把它停下来的。
				// 只有记录里的那个文件名会被删除；实际用来停止项目的配置文件（例如被用户改过名）保留。
				result["output"] = "已停止项目并清理项目记录；记录中的 compose 配置文件已不存在，目录内其他文件保留"
			} else {
				result["output"] = "项目配置已不存在，已清理残留项目记录"
			}
		default:
			result["output"] = "已停止项目并删除 compose 配置，目录内其他文件保留"
		}
		return result
	}
	// 默认托管目录：移动到回收站而不是 rm -rf，避免连带删除相对挂载数据。
	output, commandErr := m.runDockerShell(sessionID, dockerComposeTrashMoveCommand(dirExpr, name), dockerActionTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	trimmedOutput := strings.TrimSpace(output)
	if strings.Contains(trimmedOutput, dockerComposeTrashDirGoneMarker) {
		// 目录已不在原位置：上次删除已移动目录但记录清理失败的重试。这次只需
		// 清理残留记录，不能因原目录消失而报错。
		if recordErr := m.removeDockerComposeProjectRecord(sessionID, name); recordErr != nil {
			return dockerResult(false, "", "项目目录已不在原位置，但项目记录清理失败: "+recordErr.Error()+"；请再次重试删除以清理残留记录", false)
		}
		result := dockerResult(true, "", "", false)
		if matchedRecord != nil {
			result["output"] = "项目目录已不在原位置，已清理残留项目记录"
		} else {
			result["output"] = "项目目录已不在原位置"
		}
		return result
	}
	if recordErr := m.removeDockerComposeProjectRecord(sessionID, name); recordErr != nil {
		// 目录已进回收站但记录没删掉：明确告知两边的状态，不能报告删除完成，
		// 否则残留记录会把项目重新加回列表并指向原路径。
		return dockerResult(false, "", fmt.Sprintf("目录已移入回收站: %s\n但项目记录清理失败: %s；重试删除将只清理残留记录", trimmedOutput, recordErr.Error()), false)
	}
	result := dockerResult(true, "", "", false)
	result["output"] = "项目已停止，目录已移入回收站: " + trimmedOutput
	return result
}

// dockerComposeBrowse 列出远程目录下的子目录，供目录选择器使用。
func (m *SSHManager) dockerComposeBrowse(sessionID string, params map[string]interface{}) map[string]interface{} {
	dirValue := dockerParamString(params, "path")
	if dirValue == "" {
		dirValue = "~"
	}
	dirExpr, err := composePathExpr(dirValue)
	if err != nil {
		return dockerFailure(err)
	}
	output, commandErr := m.runDockerShell(sessionID, "LC_ALL=C ls -1Ap "+dirExpr, dockerListTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	items := make([]interface{}, 0)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasSuffix(line, "/") {
			continue
		}
		name := strings.TrimSuffix(line, "/")
		if name == "" || name == "." || name == ".." {
			continue
		}
		items = append(items, map[string]interface{}{"Name": name, "IsDir": true})
	}
	result := dockerResult(true, "", "", false)
	result["items"] = items
	result["path"] = dirValue
	return result
}

func dockerSpecFromParams(raw interface{}) (DockerContainerSpec, error) {
	var spec DockerContainerSpec
	mapped, ok := raw.(map[string]interface{})
	if !ok || mapped == nil {
		return spec, fmt.Errorf("容器参数为空")
	}
	spec.Name = dockerParamString(mapped, "name")
	spec.Image = dockerParamString(mapped, "image")
	spec.Command = toDockerString(mapped["command"])
	spec.RestartPolicy = dockerParamString(mapped, "restartPolicy")
	spec.TTY = dockerParamBool(mapped, "tty")
	spec.OpenStdin = dockerParamBool(mapped, "openStdin")
	spec.AutoRemove = dockerParamBool(mapped, "autoRemove")
	spec.Privileged = dockerParamBool(mapped, "privileged")
	spec.Init = dockerParamBool(mapped, "init")
	spec.ReadOnlyRootfs = dockerParamBool(mapped, "readOnlyRootfs")
	spec.Hostname = dockerParamString(mapped, "hostname")
	spec.Network = dockerParamString(mapped, "network")
	spec.NetworkMode = dockerParamString(mapped, "networkMode")
	spec.StaticIP = dockerParamString(mapped, "staticIP")
	if spec.StaticIP == "" {
		spec.StaticIP = dockerParamString(mapped, "staticIp")
	}
	spec.StaticIPv6 = dockerParamString(mapped, "staticIPv6")
	if spec.StaticIPv6 == "" {
		spec.StaticIPv6 = dockerParamString(mapped, "staticIp6")
	}
	if list, ok := mapped["entrypoint"].([]interface{}); ok {
		for _, entry := range list {
			if value := strings.TrimSpace(toDockerString(entry)); value != "" {
				spec.Entrypoint = append(spec.Entrypoint, value)
			}
		}
	}
	spec.NetworkAliases = dockerToStringSlice(mapped["networkAliases"])
	spec.DNS = dockerToStringSlice(mapped["dns"])
	spec.ExtraHosts = dockerToStringSlice(mapped["extraHosts"])
	spec.Devices = dockerToStringSlice(mapped["devices"])
	if list, ok := mapped["ports"].([]interface{}); ok {
		for _, entry := range list {
			portMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			hostPort, parseErr := dockerParseIntValue(dockerMapValue(portMap, "Host", "host"), true)
			if parseErr != nil || hostPort < 0 || hostPort > 65535 {
				return spec, fmt.Errorf("宿主端口非法")
			}
			containerPort, parseErr := dockerParseIntValue(dockerMapValue(portMap, "Container", "container"), false)
			if parseErr != nil || containerPort < 1 || containerPort > 65535 {
				return spec, fmt.Errorf("容器端口非法")
			}
			spec.Ports = append(spec.Ports, DockerPortSpec{
				Host:      int(hostPort),
				Container: int(containerPort),
				Protocol:  strings.TrimSpace(toDockerString(dockerMapValue(portMap, "Protocol", "protocol"))),
				HostIP:    strings.TrimSpace(toDockerString(dockerMapValue(portMap, "HostIP", "HostIp", "hostIP", "hostIp"))),
			})
		}
	}
	if list, ok := mapped["volumes"].([]interface{}); ok {
		for _, entry := range list {
			mountMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			spec.Volumes = append(spec.Volumes, DockerVolumeMountSpec{
				Host:      strings.TrimSpace(toDockerString(dockerMapValue(mountMap, "Host", "host"))),
				Container: strings.TrimSpace(toDockerString(dockerMapValue(mountMap, "Container", "container"))),
				Mode:      strings.TrimSpace(toDockerString(dockerMapValue(mountMap, "Mode", "mode"))),
			})
		}
	}
	if list, ok := mapped["env"].([]interface{}); ok {
		for _, entry := range list {
			envMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			spec.Env = append(spec.Env, DockerKeyValue{
				Key:   strings.TrimSpace(toDockerString(dockerMapValue(envMap, "Key", "key"))),
				Value: toDockerString(dockerMapValue(envMap, "Value", "value")),
			})
		}
	}
	if list, ok := mapped["labels"].([]interface{}); ok {
		for _, entry := range list {
			labelMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			spec.Labels = append(spec.Labels, DockerKeyValue{
				Key:   strings.TrimSpace(toDockerString(dockerMapValue(labelMap, "Key", "key"))),
				Value: toDockerString(dockerMapValue(labelMap, "Value", "value")),
			})
		}
	}
	if list, ok := mapped["ulimits"].([]interface{}); ok {
		for _, entry := range list {
			limitMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			soft, parseErr := dockerParseIntValue(dockerMapValue(limitMap, "Soft", "soft"), true)
			if parseErr != nil {
				return spec, fmt.Errorf("Ulimit Soft 数值非法")
			}
			hard, parseErr := dockerParseIntValue(dockerMapValue(limitMap, "Hard", "hard"), true)
			if parseErr != nil {
				return spec, fmt.Errorf("Ulimit Hard 数值非法")
			}
			spec.Ulimits = append(spec.Ulimits, DockerUlimitSpec{
				Name: strings.TrimSpace(toDockerString(dockerMapValue(limitMap, "Name", "name"))),
				Soft: soft,
				Hard: hard,
			})
		}
	}
	return spec, nil
}

func dockerToStringSlice(raw interface{}) []string {
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	items := make([]string, 0, len(list))
	for _, entry := range list {
		value := strings.TrimSpace(toDockerString(entry))
		if value != "" {
			items = append(items, value)
		}
	}
	return items
}
