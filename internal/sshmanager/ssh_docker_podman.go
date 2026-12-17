package sshmanager

import (
	"fmt"
	"math"
	"net"
	"path"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Podman 的多个列表命令提供的是 JSON 数组与 snake_case/lowercase 字段，
// 而现有前端按 Docker CLI 的 JSON lines 和字段名渲染。下面只做展示层
// 归一化，不回写远端数据。

func dockerListArgsForEngine(engine containerEngine, kind string) []string {
	if engine.Kind == containerEnginePodman {
		switch kind {
		case "containers":
			return []string{"ps", "-a", "--format", "json"}
		case "images":
			return []string{"image", "ls", "--format", "json"}
		}
	}
	return dockerListArgs(kind)
}

func dockerStatsArgsForEngine(engine containerEngine) []string {
	if engine.Kind == containerEnginePodman {
		return []string{"stats", "--no-stream", "--format", "json"}
	}
	return []string{"stats", "--no-stream", "--format", "{{json .}}"}
}

func mapStringValue(mapped map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		if value, ok := mapped[key]; ok && value != nil {
			text := strings.TrimSpace(toDockerString(value))
			if text != "" {
				return text
			}
		}
	}
	return ""
}

func mapStringSlice(mapped map[string]interface{}, keys ...string) []string {
	for _, key := range keys {
		raw, ok := mapped[key]
		if !ok || raw == nil {
			continue
		}
		items := dockerToStringSlice(raw)
		if len(items) > 0 {
			return items
		}
	}
	return nil
}

func sortedDockerLabels(raw interface{}) string {
	switch typed := raw.(type) {
	case map[string]interface{}:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, key+"="+toDockerString(typed[key]))
		}
		return strings.Join(parts, ",")
	case string:
		return typed
	default:
		return toDockerString(raw)
	}
}

func podmanPortsDisplay(raw interface{}) string {
	switch typed := raw.(type) {
	case string:
		return typed
	case []interface{}:
		parts := make([]string, 0, len(typed))
		for _, entry := range typed {
			mapped, ok := entry.(map[string]interface{})
			if !ok {
				if text := strings.TrimSpace(toDockerString(entry)); text != "" {
					parts = append(parts, text)
				}
				continue
			}
			containerPort := mapStringValue(mapped, "container_port", "containerPort", "ContainerPort")
			if containerPort == "" {
				continue
			}
			hostPort := mapStringValue(mapped, "host_port", "hostPort", "HostPort")
			hostIP := mapStringValue(mapped, "host_ip", "hostIP", "hostIp", "HostIP", "HostIp")
			protocol := mapStringValue(mapped, "protocol", "Protocol")
			if protocol == "" {
				protocol = "tcp"
			}
			if portRange, err := strconv.Atoi(mapStringValue(mapped, "range", "Range")); err == nil && portRange > 1 && hostPort != "" {
				if start, parseErr := strconv.Atoi(hostPort); parseErr == nil {
					hostPort = fmt.Sprintf("%d-%d", start, start+portRange-1)
				}
			}
			if hostPort == "" || hostPort == "0" {
				parts = append(parts, fmt.Sprintf("%s/%s", containerPort, protocol))
				continue
			}
			binding := hostPort + "->" + containerPort + "/" + protocol
			if hostIP != "" {
				binding = hostIP + ":" + binding
			}
			parts = append(parts, binding)
		}
		return strings.Join(parts, ", ")
	default:
		return toDockerString(raw)
	}
}

func normalizePodmanContainerRow(item map[string]interface{}) map[string]interface{} {
	row := make(map[string]interface{}, len(item)+4)
	for key, value := range item {
		row[key] = value
	}
	row["ID"] = mapStringValue(item, "ID", "Id", "id")
	delete(row, "Id")

	switch names := item["Names"].(type) {
	case []interface{}:
		values := make([]string, 0, len(names))
		for _, name := range names {
			if text := strings.TrimSpace(toDockerString(name)); text != "" {
				values = append(values, text)
			}
		}
		row["Names"] = strings.Join(values, ",")
	default:
		row["Names"] = strings.TrimSpace(toDockerString(names))
	}
	row["Labels"] = sortedDockerLabels(item["Labels"])
	row["Ports"] = podmanPortsDisplay(item["Ports"])
	state := strings.ToLower(strings.TrimSpace(mapStringValue(item, "State")))
	switch state {
	case "stopped", "configured":
		state = "exited"
	}
	row["State"] = state
	return row
}

func normalizePodmanContainerRows(items []map[string]interface{}) []map[string]interface{} {
	rows := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		rows = append(rows, normalizePodmanContainerRow(item))
	}
	return rows
}

func splitDockerImageReference(reference string) (string, string) {
	trimmed := strings.TrimSpace(reference)
	if trimmed == "" {
		return "<none>", "<none>"
	}
	lastSlash := strings.LastIndexByte(trimmed, '/')
	lastColon := strings.LastIndexByte(trimmed, ':')
	if lastColon > lastSlash {
		return trimmed[:lastColon], trimmed[lastColon+1:]
	}
	return trimmed, "<none>"
}

func formatPodmanImageSize(size int64) string {
	if size <= 0 {
		return "0B"
	}
	units := []string{"B", "kB", "MB", "GB", "TB"}
	value := float64(size)
	unit := 0
	for value >= 1000 && unit < len(units)-1 {
		value /= 1000
		unit++
	}
	if unit == 0 {
		return strconv.FormatInt(size, 10) + "B"
	}
	formatted := strconv.FormatFloat(math.Round(value*10)/10, 'f', 1, 64)
	formatted = strings.TrimSuffix(formatted, ".0")
	return formatted + units[unit]
}

func normalizePodmanImageRows(items []map[string]interface{}) []map[string]interface{} {
	rows := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		base := make(map[string]interface{}, len(item)+5)
		for key, value := range item {
			base[key] = value
		}
		id := mapStringValue(item, "ID", "Id", "id")
		base["ID"] = id
		delete(base, "Id")
		if rawSize, ok := item["Size"]; ok {
			switch typed := rawSize.(type) {
			case float64:
				base["Size"] = formatPodmanImageSize(int64(typed))
			case int64:
				base["Size"] = formatPodmanImageSize(typed)
			case int:
				base["Size"] = formatPodmanImageSize(int64(typed))
			case string:
				if parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil {
					base["Size"] = formatPodmanImageSize(parsed)
				}
			}
		}
		if createdAt := mapStringValue(item, "CreatedAt", "createdAt"); createdAt != "" {
			base["CreatedAt"] = createdAt
		} else if created, ok := item["Created"]; ok {
			base["CreatedAt"] = created
		}

		repository := mapStringValue(item, "Repository", "repository")
		tag := mapStringValue(item, "Tag", "tag")
		if repository != "" || tag != "" {
			if repository == "" {
				repository = "<none>"
			}
			if tag == "" {
				tag = "<none>"
			}
			row := make(map[string]interface{}, len(base)+2)
			for key, value := range base {
				row[key] = value
			}
			row["Repository"] = repository
			row["Tag"] = tag
			rows = append(rows, row)
			continue
		}

		references := mapStringSlice(item, "RepoTags")
		if len(references) == 0 {
			references = mapStringSlice(item, "Names")
		}
		if len(references) == 0 {
			row := make(map[string]interface{}, len(base)+2)
			for key, value := range base {
				row[key] = value
			}
			row["Repository"] = "<none>"
			row["Tag"] = "<none>"
			rows = append(rows, row)
			continue
		}
		for _, reference := range references {
			refRepo, refTag := splitDockerImageReference(reference)
			row := make(map[string]interface{}, len(base)+2)
			for key, value := range base {
				row[key] = value
			}
			row["Repository"] = refRepo
			row["Tag"] = refTag
			rows = append(rows, row)
		}
	}
	return rows
}

func normalizePodmanStatsRow(item map[string]interface{}) map[string]interface{} {
	row := make(map[string]interface{}, len(item)+8)
	for key, value := range item {
		row[key] = value
	}
	row["ID"] = mapStringValue(item, "ID", "Id", "id", "container_id", "ContainerID", "Container")
	row["Name"] = mapStringValue(item, "Name", "name")
	row["CPUPerc"] = mapStringValue(item, "CPUPerc", "cpu_percent", "cpuPercent")
	row["MemUsage"] = mapStringValue(item, "MemUsage", "mem_usage", "memUsage")
	row["MemPerc"] = mapStringValue(item, "MemPerc", "mem_percent", "memPercent")
	row["NetIO"] = mapStringValue(item, "NetIO", "netio", "net_io")
	row["BlockIO"] = mapStringValue(item, "BlockIO", "blocki", "block_io")
	row["PIDs"] = mapStringValue(item, "PIDs", "pids", "pid_count")
	return row
}

func normalizePodmanStatsRows(items []map[string]interface{}) []map[string]interface{} {
	rows := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		rows = append(rows, normalizePodmanStatsRow(item))
	}
	return rows
}

func parseDockerStatsOutput(engine containerEngine, output string) ([]map[string]interface{}, error) {
	if engine.Kind != containerEnginePodman {
		return parseDockerJSONLines(output)
	}
	items, err := parseDockerJSONArray(output)
	if err != nil {
		return nil, err
	}
	return normalizePodmanStatsRows(items), nil
}

func normalizePodmanNetworkRow(item map[string]interface{}) map[string]interface{} {
	if _, hasUpperName := item["Name"]; hasUpperName {
		return item
	}
	row := make(map[string]interface{}, len(item)+8)
	for key, value := range item {
		row[key] = value
	}
	row["Name"] = mapStringValue(item, "name", "Name")
	row["Id"] = mapStringValue(item, "id", "Id", "ID")
	row["Driver"] = mapStringValue(item, "driver", "Driver")
	row["Scope"] = "local"
	if scope := mapStringValue(item, "scope", "Scope"); scope != "" {
		row["Scope"] = scope
	}
	if created := mapStringValue(item, "created", "Created"); created != "" {
		row["Created"] = created
	}
	if value, ok := item["internal"].(bool); ok {
		row["Internal"] = value
	}
	if value, ok := item["ipv6_enabled"].(bool); ok {
		row["EnableIPv6"] = value
	}
	if labels, ok := item["labels"].(map[string]interface{}); ok {
		row["Labels"] = labels
	} else if row["Labels"] == nil {
		row["Labels"] = map[string]interface{}{}
	}
	if options, ok := item["options"].(map[string]interface{}); ok {
		row["Options"] = options
	} else if row["Options"] == nil {
		row["Options"] = map[string]interface{}{}
	}
	subnets, ok := item["subnets"].([]interface{})
	if ok {
		configs := make([]interface{}, 0, len(subnets))
		for _, entry := range subnets {
			subnetMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			config := map[string]interface{}{
				"Subnet":  mapStringValue(subnetMap, "subnet", "Subnet"),
				"Gateway": mapStringValue(subnetMap, "gateway", "Gateway"),
			}
			if lease, ok := subnetMap["lease_range"].(map[string]interface{}); ok {
				start := mapStringValue(lease, "start_ip", "StartIP")
				end := mapStringValue(lease, "end_ip", "EndIP")
				if start != "" && end != "" {
					config["IPRange"] = start + "-" + end
				}
			}
			configs = append(configs, config)
		}
		row["IPAM"] = map[string]interface{}{"Config": configs}
	}
	if containers, ok := item["containers"].(map[string]interface{}); ok {
		row["Containers"] = containers
	} else if row["Containers"] == nil {
		row["Containers"] = map[string]interface{}{}
	}
	return row
}

func normalizePodmanNetworkRows(items []map[string]interface{}) []map[string]interface{} {
	rows := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		rows = append(rows, normalizePodmanNetworkRow(item))
	}
	return rows
}

// podmanComposeStatusFromContainers 在 Compose provider 不支持 `ls` 时
// 从容器标签还原项目列表。podman-compose 会写 com.docker.compose.project、
// working_dir 与 config_files（可能为相对路径）。
func podmanComposeStatusFromContainers(output string) map[string]map[string]interface{} {
	items, err := parseDockerJSONArray(output)
	if err != nil {
		return map[string]map[string]interface{}{}
	}
	type projectState struct {
		configFiles string
		running     int
		exited      int
		total       int
	}
	projects := map[string]*projectState{}
	for _, item := range items {
		labels, ok := item["Labels"].(map[string]interface{})
		if !ok {
			continue
		}
		label := func(key string) string {
			if value, exists := labels[key]; exists {
				return strings.TrimSpace(toDockerString(value))
			}
			return ""
		}
		name := label("com.docker.compose.project")
		if name == "" {
			name = label("io.podman.compose.project")
		}
		if name == "" {
			continue
		}
		state := projects[name]
		if state == nil {
			state = &projectState{}
			projects[name] = state
		}
		state.total++
		if strings.EqualFold(mapStringValue(item, "State"), "running") {
			state.running++
		} else {
			state.exited++
		}
		if state.configFiles == "" {
			workingDir := label("com.docker.compose.project.working_dir")
			rawFiles := label("com.docker.compose.project.config_files")
			files := make([]string, 0)
			for _, file := range strings.Split(rawFiles, ",") {
				file = strings.TrimSpace(file)
				if file == "" {
					continue
				}
				if !strings.HasPrefix(file, "/") {
					if !strings.HasPrefix(workingDir, "/") {
						continue
					}
					file = podmanComposeConfigPath(workingDir, file)
				}
				files = append(files, file)
			}
			state.configFiles = strings.Join(files, ",")
		}
	}
	result := make(map[string]map[string]interface{}, len(projects))
	for name, state := range projects {
		status := fmt.Sprintf("exited(%d)", state.exited)
		if state.running > 0 {
			status = fmt.Sprintf("running(%d)", state.running)
		}
		result[name] = map[string]interface{}{
			"Name":        name,
			"Status":      status,
			"ConfigFiles": state.configFiles,
		}
	}
	return result
}

// podmanComposeConfigPath 还原 config_files 标签中的相对路径。
// podman-compose 1.0.6 记录的是调用命令行时传入的原始 -f 值：应用自身
// 总是在项目目录内执行，此时相对 working_dir 拼接；用户手工在父目录执行
// `podman-compose -f sub/compose.yaml` 时，相对路径则相对于 working_dir 的父目录。
func podmanComposeConfigPath(workingDir string, file string) string {
	if strings.HasPrefix(file, "/") {
		return file
	}
	workingDir = strings.TrimRight(workingDir, "/")
	if !strings.HasPrefix(workingDir, "/") {
		return ""
	}
	if first, _, nested := strings.Cut(file, "/"); nested && first == path.Base(workingDir) {
		return path.Join(path.Dir(workingDir), file)
	}
	return path.Join(workingDir, file)
}

type podmanComposeServiceConfig struct {
	Image string `yaml:"image"`
}

type podmanComposeConfig struct {
	Services map[string]podmanComposeServiceConfig `yaml:"services"`
}

// podmanComposeImagesFromConfig 从 `podman-compose config` 输出的合并 YAML
// 中提取需要拉取的镜像。podman-compose 1.x 的 pull 不检查底层 podman pull
// 的退出码，因此强制拉取必须由后端逐个执行 podman pull 并严格判错。
func podmanComposeImagesFromConfig(output string) ([]string, error) {
	var config podmanComposeConfig
	if err := yaml.Unmarshal([]byte(output), &config); err != nil {
		return nil, fmt.Errorf("解析 Compose 配置失败: %w", err)
	}
	if len(config.Services) == 0 {
		return nil, fmt.Errorf("Compose 配置中没有可识别的服务")
	}
	seen := make(map[string]struct{})
	images := make([]string, 0, len(config.Services))
	for _, service := range config.Services {
		image := strings.TrimSpace(service.Image)
		if image == "" {
			continue
		}
		if _, exists := seen[image]; exists {
			continue
		}
		seen[image] = struct{}{}
		images = append(images, image)
	}
	sort.Strings(images)
	return images, nil
}

// podmanNetworkContainers 从 `podman ps -a --format json` 的 Networks 字段
// 构造网络→容器映射。Podman 4.x 的 network inspect 不含 Docker 的
// Containers 字段，列表页依赖它展示关联数量并在删除前拦截。
func podmanNetworkContainers(output string) map[string]map[string]interface{} {
	result := map[string]map[string]interface{}{}
	items, err := parseDockerJSONArray(output)
	if err != nil {
		return result
	}
	for _, item := range items {
		containerID := mapStringValue(item, "ID", "Id", "id")
		if containerID == "" {
			continue
		}
		names := mapStringSlice(item, "Names")
		name := strings.Join(names, ",")
		if name == "" {
			name = containerID
		}
		for _, network := range mapStringSlice(item, "Networks") {
			network = strings.TrimSpace(network)
			if network == "" {
				continue
			}
			if result[network] == nil {
				result[network] = map[string]interface{}{}
			}
			result[network][containerID] = map[string]interface{}{"Name": name}
		}
	}
	return result
}

func attachPodmanNetworkContainers(networks []map[string]interface{}, usage map[string]map[string]interface{}) {
	for _, network := range networks {
		existing, _ := network["Containers"].(map[string]interface{})
		if len(existing) > 0 {
			continue
		}
		name := mapStringValue(network, "Name")
		id := mapStringValue(network, "Id", "ID")
		containers := usage[name]
		if len(containers) == 0 {
			containers = usage[id]
		}
		if len(containers) > 0 {
			network["Containers"] = containers
		}
	}
}

func (m *SSHManager) attachPodmanNetworkContainers(sessionID string, networks []map[string]interface{}) {
	// 列表本身已经成功；补充关联容器失败不应让整个网络页签失效。
	output, err := m.runDocker(sessionID, []string{"ps", "-a", "--format", "json"}, dockerListTimeout)
	if err != nil {
		return
	}
	attachPodmanNetworkContainers(networks, podmanNetworkContainers(output))
}

func podmanVolumePruneArgs() []string {
	// 老版本 Podman 的 volume prune 默认会删除命名卷；显式限定 anonymous=true，
	// 不支持该过滤器的版本会直接报错而不会执行删除。
	return []string{"volume", "prune", "--force", "--filter", "anonymous=true"}
}

func podmanNetworkDriver(driver string) bool {
	switch driver {
	case "bridge", "macvlan", "ipvlan":
		return true
	}
	return false
}

// buildDockerNetworkCreateArgs 生成 network create 参数。Podman 不支持
// --attachable，且 --gateway/--ip-range 必须与对应 --subnet 成对并按序出现。
func buildDockerNetworkCreateArgs(engine containerEngine, params map[string]interface{}) ([]string, error) {
	name, err := validateDockerRef(dockerParamString(params, "name"))
	if err != nil {
		return nil, fmt.Errorf("网络名称非法")
	}
	driver := strings.ToLower(dockerParamString(params, "driver"))
	if driver == "" {
		driver = "bridge"
	}
	if engine.Kind == containerEnginePodman {
		if !podmanNetworkDriver(driver) {
			return nil, fmt.Errorf("Podman 网络仅支持 bridge、macvlan、ipvlan 驱动")
		}
	} else {
		switch driver {
		case "bridge", "host", "overlay", "macvlan", "ipvlan", "none":
		default:
			return nil, fmt.Errorf("网络驱动非法")
		}
	}
	args := []string{"network", "create", "--driver", driver}
	if dockerParamBool(params, "internal") {
		args = append(args, "--internal")
	}
	if engine.Kind != containerEnginePodman && dockerParamBool(params, "attachable") {
		args = append(args, "--attachable")
	}
	if dockerParamBool(params, "ipv6") {
		args = append(args, "--ipv6")
	}
	if engine.Kind != containerEnginePodman {
		for _, key := range []string{"ipv4Subnet", "ipv4Gateway", "ipv4Range", "ipv6Subnet", "ipv6Gateway", "ipv6Range"} {
			value := dockerParamString(params, key)
			if value == "" {
				continue
			}
			var flag string
			switch {
			case strings.HasSuffix(key, "Subnet"):
				flag = "--subnet"
				if _, _, err := net.ParseCIDR(value); err != nil {
					return nil, fmt.Errorf("子网格式非法")
				}
			case strings.HasSuffix(key, "Gateway"):
				flag = "--gateway"
				if net.ParseIP(value) == nil {
					return nil, fmt.Errorf("网关格式非法")
				}
			default:
				flag = "--ip-range"
				if _, _, err := net.ParseCIDR(value); err != nil {
					return nil, fmt.Errorf("IP 范围格式非法")
				}
			}
			args = append(args, flag, value)
		}
	} else {
		type networkFamily struct {
			subnet  string
			gateway string
			ipRange string
		}
		families := []networkFamily{
			{dockerParamString(params, "ipv4Subnet"), dockerParamString(params, "ipv4Gateway"), dockerParamString(params, "ipv4Range")},
			{dockerParamString(params, "ipv6Subnet"), dockerParamString(params, "ipv6Gateway"), dockerParamString(params, "ipv6Range")},
		}
		for index, family := range families {
			if family.subnet == "" && (family.gateway != "" || family.ipRange != "") {
				return nil, fmt.Errorf("Podman 配置网关或 IP 范围时必须同时填写对应子网")
			}
			if index == 1 && family.subnet != "" && family.gateway != "" && families[0].subnet != "" && families[0].gateway == "" {
				return nil, fmt.Errorf("Podman 同时配置 IPv4/IPv6 子网时，指定 IPv6 网关也需要填写 IPv4 网关")
			}
			if index == 1 && family.subnet != "" && family.ipRange != "" && families[0].subnet != "" && families[0].ipRange == "" {
				return nil, fmt.Errorf("Podman 同时配置 IPv4/IPv6 子网时，指定 IPv6 范围也需要填写 IPv4 范围")
			}
			if family.subnet == "" {
				continue
			}
			if _, _, err := net.ParseCIDR(family.subnet); err != nil {
				return nil, fmt.Errorf("子网格式非法")
			}
			args = append(args, "--subnet", family.subnet)
			if family.gateway != "" {
				if net.ParseIP(family.gateway) == nil {
					return nil, fmt.Errorf("网关格式非法")
				}
				args = append(args, "--gateway", family.gateway)
			}
			if family.ipRange != "" {
				if _, _, err := net.ParseCIDR(family.ipRange); err != nil {
					return nil, fmt.Errorf("IP 范围格式非法")
				}
				args = append(args, "--ip-range", family.ipRange)
			}
		}
	}
	for _, item := range dockerParamKeyValues(params, "labels") {
		args = append(args, "--label", item.Key+"="+item.Value)
	}
	for _, item := range dockerParamKeyValues(params, "options") {
		args = append(args, "--opt", item.Key+"="+item.Value)
	}
	args = append(args, name)
	return args, nil
}

func dockerImageUpdatesScript(engine containerEngine) string {
	if engine.Kind == containerEnginePodman {
		return `run_limit() {
  if command -v timeout >/dev/null 2>&1; then timeout 15 "$@"; else "$@"; fi
}
images=$(podman image ls --format '{{.Repository}}:{{.Tag}}') || exit 1
has_skopeo=0
if command -v skopeo >/dev/null 2>&1; then has_skopeo=1; fi
printf '%s\n' "$images" | while IFS= read -r ref; do
  [ -n "$ref" ] || continue
  case "$ref" in *"<none>"*) continue ;; esac
  local_digests=$(podman image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$ref" 2>/dev/null)
  if [ -z "$local_digests" ]; then printf '%s\tunknown\n' "$ref"; continue; fi
  if [ "$has_skopeo" != 1 ]; then printf '%s\tunknown\n' "$ref"; continue; fi
  remote_digest=$(run_limit skopeo inspect --format '{{.Digest}}' "docker://$ref" 2>/dev/null | head -n1)
  if [ -z "$remote_digest" ]; then printf '%s\tunknown\n' "$ref"
  elif printf '%s\n' "$local_digests" | grep -Fq "@$remote_digest"; then printf '%s\tlatest\n' "$ref"
  else printf '%s\tupdate\n' "$ref"; fi
done`
	}
	return `run_limit() {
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
}
