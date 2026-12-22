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
	// Podman 4.x/5.x 的 `image ls --format json` 会先按标签展开数组，每个元素
	// 都带着完整的 Names，同时 RepoTags 被置空。逐个元素再展开 Names 会把
	// N 个标签的镜像变成 N*N 行；这里按 (ID, Repository, Tag) 全局去重。
	seen := make(map[string]struct{})
	appendUnique := func(row map[string]interface{}, repository string, tag string) {
		key := mapStringValue(row, "ID") + "\x00" + repository + "\x00" + tag
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		rows = append(rows, row)
	}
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
			appendUnique(row, repository, tag)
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
			appendUnique(row, "<none>", "<none>")
			continue
		}
		tagReferences := make([]string, 0, len(references))
		digestRepository := ""
		for _, reference := range references {
			if at := strings.IndexByte(reference, '@'); at >= 0 {
				// Podman 的 Names 可以包含 digest-only 引用（例如直接 pull repo@sha256:...）。
				// sha256: 后面的冒号不是 tag 分隔符；只保留 @ 前可能存在的真实 tag，
				// 纯 digest 名称最终显示为 repo:<none>，不能被前端当成可操作的真实标签。
				namePart := strings.TrimSpace(reference[:at])
				repo, refTag := splitDockerImageReference(namePart)
				if refTag != "<none>" {
					tagReferences = append(tagReferences, namePart)
				} else if digestRepository == "" {
					digestRepository = repo
				}
				continue
			}
			tagReferences = append(tagReferences, reference)
		}
		if len(tagReferences) == 0 {
			if digestRepository == "" {
				digestRepository = "<none>"
			}
			row := make(map[string]interface{}, len(base)+2)
			for key, value := range base {
				row[key] = value
			}
			row["Repository"] = digestRepository
			row["Tag"] = "<none>"
			appendUnique(row, digestRepository, "<none>")
			continue
		}
		for _, reference := range tagReferences {
			refRepo, refTag := splitDockerImageReference(reference)
			// 先查重再复制 base：Podman 会把 N 个标签的镜像按标签展开成 N 个条目，
			// 每个条目又带完整 Names，提前跳过可避免为注定丢弃的行复制映射。
			if _, exists := seen[id+"\x00"+refRepo+"\x00"+refTag]; exists {
				continue
			}
			row := make(map[string]interface{}, len(base)+2)
			for key, value := range base {
				row[key] = value
			}
			row["Repository"] = refRepo
			row["Tag"] = refTag
			appendUnique(row, refRepo, refTag)
		}
	}
	return rows
}

type podmanImageRemoval struct {
	ID   string
	Refs []string
}

// podmanUnusedImageRemoveArgs 只按镜像 ID 删除，绝不把可能被其它进程改指向的
// 标签名传给 rmi。调用方先通过 podmanUntagArgs 对指定 ID 摘掉快照中的标签，
// 这样标签漂移只可能使 untag 报 “tag not known”，不会误删或误摘其它镜像。
// --no-prune 防止 libimage 删除该镜像后顺带清理其它悬空父镜像；--ignore 允许
// 并发清理时目标已消失。禁止使用 --force，避免误删仍被容器引用的镜像。
func podmanUnusedImageRemoveArgs(id string) []string {
	if id == "" {
		return nil
	}
	return []string{"image", "rm", "--ignore", "--no-prune", id}
}

// podmanUntagArgs 使用明确的镜像 ID 作为主语，只移除确实属于该 ID 的标签。
// 即使参数里的某个标签已被并发迁移到另一个镜像，Podman 也会拒绝该标签，
// 而不会像把标签直接传给 rmi 那样摘掉其它镜像的标签。
func podmanUntagArgs(id string, refs []string) []string {
	tags := podmanImageTagRefs(id, refs)
	if id == "" || len(tags) == 0 {
		return nil
	}
	return append([]string{"untag", id}, tags...)
}

// podmanImageConcurrentChange 判断失败是否来自列表之后的标签并发变化：
// 标签已不再属于目标 ID，或目标 ID 又多了新标签导致无 --force 无法按 ID 删除。
func podmanImageConcurrentChange(output string, err error) bool {
	message := strings.ToLower(output)
	if err != nil {
		message += " " + strings.ToLower(err.Error())
	}
	return strings.Contains(message, "tag not known") ||
		strings.Contains(message, "image not known") ||
		strings.Contains(message, "by id with more than one tag")
}

func podmanImageTagRefs(id string, refs []string) []string {
	tags := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref == "" || strings.Contains(ref, "@") || strings.HasPrefix(ref, "sha256:") || ref == id {
			continue
		}
		tags = append(tags, ref)
	}
	return tags
}

// podmanImageDeleted 判断 image rm 输出里是否真的出现了目标镜像的 Deleted 记录。
// 带标签父镜像仍被其它镜像依赖时，Podman 可能只 Untagged 并返回成功，不能算已删除。
func podmanImageDeleted(output string, id string) bool {
	want := normalizeDockerImageID(id)
	if want == "" {
		return false
	}
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if len(line) < 8 || !strings.EqualFold(line[:8], "deleted:") {
			continue
		}
		got := normalizeDockerImageID(line[8:])
		if got == want || (isDockerImageID(got) && strings.HasPrefix(want, got)) {
			return true
		}
	}
	return false
}

// podmanUnusedImageRemovals 从 `podman image ls --format json` 提取未被容器
// 使用的可删镜像。这里不直接调用 `podman image prune -a`：Podman 5.3+ 的
// prune --all 会顺带 CleanCacheMount() 删除 --mount=type=cache 的构建缓存，
// 而本应用的确认文案只承诺删除镜像。逐个镜像按全部标签 untag/删除不会触发
// 该副作用；真正被容器（包括列表未统计的外部容器）占用的镜像会在 rmi 时被
// 拒绝，由调用方跳过。
func podmanUnusedImageRemovals(output string) ([]podmanImageRemoval, error) {
	items, err := parseDockerJSONArray(output)
	if err != nil {
		return nil, err
	}
	type imageRecord struct {
		id       string
		names    map[string]struct{}
		used     bool
		readOnly bool
	}
	records := make(map[string]*imageRecord)
	order := make([]string, 0, len(items))
	for _, item := range items {
		id := mapStringValue(item, "Id", "ID", "id")
		if id == "" {
			continue
		}
		record := records[id]
		if record == nil {
			record = &imageRecord{id: id, names: make(map[string]struct{})}
			records[id] = record
			order = append(order, id)
		}
		for _, name := range mapStringSlice(item, "Names", "RepoTags") {
			if name != "" && !strings.HasPrefix(name, "-") {
				record.names[name] = struct{}{}
			}
		}
		if raw, ok := item["Containers"]; ok {
			if count, parseErr := dockerParseIntValue(raw, true); parseErr == nil && count > 0 {
				record.used = true
			}
		}
		if readOnly, ok := item["ReadOnly"].(bool); ok && readOnly {
			record.readOnly = true
		}
	}
	removals := make([]podmanImageRemoval, 0, len(order))
	for _, id := range order {
		record := records[id]
		if record.used || record.readOnly {
			continue
		}
		refs := make([]string, 0, len(record.names))
		for name := range record.names {
			refs = append(refs, name)
		}
		sort.Strings(refs)
		if len(refs) == 0 {
			refs = []string{id}
		}
		removals = append(removals, podmanImageRemoval{ID: id, Refs: refs})
	}
	return removals, nil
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
		normalized := make(map[string]interface{}, len(containers))
		for containerID, raw := range containers {
			entry, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			attachment := make(map[string]interface{}, len(entry)+1)
			for key, value := range entry {
				attachment[key] = value
			}
			// Podman 5 原生 network inspect 的容器名称字段是小写 name；
			// 前端网络详情读取的是 Docker 兼容的 Name。
			if name := mapStringValue(entry, "Name", "name"); name != "" {
				attachment["Name"] = name
			}
			normalized[containerID] = attachment
		}
		row["Containers"] = normalized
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
// 调用方需要区分“解析失败”与“确实没有项目”时，应先自行 parseDockerJSONArray
// 再调用 podmanComposeStatusFromContainerItems。
func podmanComposeStatusFromContainers(output string) map[string]map[string]interface{} {
	items, err := parseDockerJSONArray(output)
	if err != nil {
		return map[string]map[string]interface{}{}
	}
	return podmanComposeStatusFromContainerItems(items)
}

func podmanComposeStatusFromContainerItems(items []map[string]interface{}) map[string]map[string]interface{} {
	type projectState struct {
		configFiles    string
		configConflict bool
		running        int
		stopped        int
		active         int
		activeState    string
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
		containerState := strings.ToLower(mapStringValue(item, "State"))
		switch containerState {
		case "running":
			state.running++
		case "exited", "dead", "created", "configured", "stopped":
			state.stopped++
		default:
			state.active++
			if state.activeState == "" {
				state.activeState = containerState
				if state.activeState == "" {
					state.activeState = "unknown"
				}
			}
		}
		// 按项目名聚合多个容器时，配置文件集必须一致才能继续使用标签还原出的
		// -f 路径。旧容器可能保留另一组配置；只要有一个容器给出不同的配置集，
		// 或给出非空标签却无法无歧义还原，就把整个项目视为配置冲突并保持只读，
		// 不能按第一条可解析记录操作其余容器。
		workingDir := label("com.docker.compose.project.working_dir")
		rawFiles := label("com.docker.compose.project.config_files")
		if rawFiles != "" {
			candidate := podmanComposeConfigFiles(workingDir, rawFiles)
			if candidate == "" {
				state.configConflict = true
			} else if state.configFiles == "" {
				state.configFiles = candidate
			} else if state.configFiles != candidate {
				state.configConflict = true
			}
		}
	}
	result := make(map[string]map[string]interface{}, len(projects))
	for name, state := range projects {
		status := fmt.Sprintf("exited(%d)", state.stopped)
		if state.running > 0 {
			status = fmt.Sprintf("running(%d)", state.running)
		} else if state.active > 0 {
			// paused/restarting 等不能伪装成 exited，否则零容器回退会被误判为可编辑。
			status = fmt.Sprintf("%s(%d)", state.activeState, state.active)
		}
		configFiles := state.configFiles
		if state.configConflict {
			configFiles = ""
		}
		result[name] = map[string]interface{}{
			"Name":        name,
			"Status":      status,
			"ConfigFiles": configFiles,
		}
		if state.configConflict {
			result[name]["ConfigConflict"] = true
		}
	}
	return result
}

// podmanComposeInvocationDir 从首个配置文件的原始 -f 值和 working_dir 反推
// podman-compose 启动时的 cwd。podman-compose 1.x 写入的 working_dir 是首个
// 配置文件的 realpath 目录，而 config_files 保留调用命令行时传入的原始值。
func podmanComposeInvocationDir(workingDir string, firstFile string) string {
	rawWorkingDir := strings.TrimSpace(workingDir)
	if !strings.HasPrefix(rawWorkingDir, "/") {
		return ""
	}
	workingDir = strings.TrimRight(rawWorkingDir, "/")
	if workingDir == "" {
		workingDir = "/"
	}
	clean := path.Clean(strings.TrimSpace(firstFile))
	if strings.HasPrefix(clean, "/") || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return ""
	}
	dirPart := path.Dir(clean)
	if dirPart == "." {
		return workingDir
	}
	suffix := "/" + dirPart
	if strings.HasSuffix(workingDir, suffix) {
		root := strings.TrimSuffix(workingDir, suffix)
		if root == "" {
			return "/"
		}
		return root
	}
	return ""
}

// podmanComposeConfigFiles 还原整组 config_files：用第一个文件恢复原始调用 cwd，
// 其余相对文件都相对于同一个 cwd 解析。标签并不总能唯一确定原始 cwd，例如首个 -f
// 是绝对路径或带 ..，而后续文件仍是相对路径；此时宁可返回空串并禁用该项目操作，
// 也不能猜出一个可能存在的错误 -f 路径交给 Compose 执行。
func podmanComposeConfigFiles(workingDir string, rawFiles string) string {
	parts := make([]string, 0)
	for _, file := range strings.Split(rawFiles, ",") {
		if file = strings.TrimSpace(file); file != "" {
			parts = append(parts, file)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	firstAbsolute := strings.HasPrefix(parts[0], "/")
	hasRelativeTail := false
	for _, file := range parts[1:] {
		if !strings.HasPrefix(file, "/") {
			hasRelativeTail = true
			break
		}
	}
	cwd := podmanComposeInvocationDir(workingDir, parts[0])
	if hasRelativeTail && cwd == "" {
		return ""
	}
	rawWorkingDir := strings.TrimSpace(workingDir)
	if !firstAbsolute && !strings.HasPrefix(rawWorkingDir, "/") {
		return ""
	}
	resolved := make([]string, 0, len(parts))
	for index, file := range parts {
		if strings.HasPrefix(file, "/") {
			resolved = append(resolved, file)
			continue
		}
		if index == 0 {
			// working_dir 是首个配置文件 realpath 的目录；首个文件的真实路径
			// = working_dir + 原始 basename。能覆盖 ../、目录符号链接等 cwd 后缀猜不准的情况。
			resolved = append(resolved, path.Join(rawWorkingDir, path.Base(path.Clean(file))))
			continue
		}
		if cwd == "" {
			// 正常情况下前面的 hasRelativeTail 检查已拦截；保留防御式返回。
			return ""
		}
		resolved = append(resolved, joinComposeRelativePath(cwd, file))
	}
	return strings.Join(resolved, ",")
}

// joinComposeRelativePath 把原始相对路径拼到基准目录下，只去掉 "."/空段，
// 保留 ".." 段：这些段可能在远端跨符号链接解析，提前折叠（path.Clean）会把
// 路径改指向另一个恰好同名的文件，而原始语义正是当初 podman-compose 打开
// 文件时内核使用的解析顺序。
func joinComposeRelativePath(base string, relative string) string {
	segments := make([]string, 0, 8)
	for _, segment := range strings.Split(relative, "/") {
		switch segment {
		case "", ".":
			continue
		default:
			segments = append(segments, segment)
		}
	}
	if len(segments) == 0 {
		return base
	}
	return base + "/" + strings.Join(segments, "/")
}

type podmanComposeServiceConfig struct {
	Image   string    `yaml:"image"`
	Build   yaml.Node `yaml:"build"`
	Extends yaml.Node `yaml:"extends"`
}

type podmanComposeConfig struct {
	Services map[string]podmanComposeServiceConfig `yaml:"services"`
}

func parsePodmanComposeServices(output string) (map[string]podmanComposeServiceConfig, error) {
	var config podmanComposeConfig
	if err := yaml.Unmarshal([]byte(output), &config); err != nil {
		return nil, fmt.Errorf("解析 Compose 配置失败: %w", err)
	}
	if len(config.Services) == 0 {
		return nil, fmt.Errorf("Compose 配置中没有可识别的服务")
	}
	return config.Services, nil
}

// parsePodmanComposeExternalServices 外部 extends 文件既可以是带 services
// 顶层的 Compose 文件，也可以是顶层直接以服务名为键的旧格式。
func parsePodmanComposeExternalServices(output string) (map[string]podmanComposeServiceConfig, error) {
	services, err := parsePodmanComposeServices(output)
	if err == nil {
		return services, nil
	}
	var legacy map[string]podmanComposeServiceConfig
	if legacyErr := yaml.Unmarshal([]byte(output), &legacy); legacyErr == nil && len(legacy) > 0 {
		return legacy, nil
	}
	return nil, err
}

func parsePodmanComposeExtends(node yaml.Node) (file string, service string, ok bool, err error) {
	if node.Kind == 0 {
		return "", "", false, nil
	}
	switch node.Kind {
	case yaml.ScalarNode:
		var name string
		if decodeErr := node.Decode(&name); decodeErr != nil {
			return "", "", false, fmt.Errorf("解析 Compose extends 失败: %w", decodeErr)
		}
		return "", strings.TrimSpace(name), true, nil
	case yaml.MappingNode:
		var raw struct {
			File    string `yaml:"file"`
			Service string `yaml:"service"`
		}
		if decodeErr := node.Decode(&raw); decodeErr != nil {
			return "", "", false, fmt.Errorf("解析 Compose extends 失败: %w", decodeErr)
		}
		return strings.TrimSpace(raw.File), strings.TrimSpace(raw.Service), true, nil
	default:
		return "", "", false, fmt.Errorf("Compose extends 格式非法")
	}
}

type podmanComposeResolver struct {
	services map[string]podmanComposeServiceConfig
	load     func(file string) (string, error)
}

func (r *podmanComposeResolver) resolveService(name string, depth int) (podmanComposeServiceConfig, error) {
	if depth > 16 {
		return podmanComposeServiceConfig{}, fmt.Errorf("Compose extends 嵌套过深")
	}
	service, ok := r.services[name]
	if !ok {
		return podmanComposeServiceConfig{}, fmt.Errorf("extends 引用的服务不存在: %s", name)
	}
	file, parent, hasExtends, err := parsePodmanComposeExtends(service.Extends)
	if err != nil {
		return podmanComposeServiceConfig{}, err
	}
	if !hasExtends || parent == "" {
		return service, nil
	}
	if service.Image != "" && podmanComposeServiceHasBuild(service) {
		// image/build 都已在当前服务显式定义，继承不会改变镜像选择。
		return service, nil
	}
	var base podmanComposeServiceConfig
	if file != "" {
		if r.load == nil {
			return podmanComposeServiceConfig{}, fmt.Errorf("服务 %s 通过外部文件 %s 继承配置，无法展开镜像", name, file)
		}
		content, loadErr := r.load(file)
		if loadErr != nil {
			return podmanComposeServiceConfig{}, fmt.Errorf("读取 extends 文件 %s 失败: %w", file, loadErr)
		}
		services, parseErr := parsePodmanComposeExternalServices(content)
		if parseErr != nil {
			return podmanComposeServiceConfig{}, fmt.Errorf("解析 extends 文件 %s 失败: %w", file, parseErr)
		}
		sub := &podmanComposeResolver{services: services, load: r.load}
		base, err = sub.resolveService(parent, depth+1)
	} else {
		base, err = r.resolveService(parent, depth+1)
	}
	if err != nil {
		return podmanComposeServiceConfig{}, err
	}
	if strings.TrimSpace(service.Image) == "" {
		service.Image = base.Image
	}
	if !podmanComposeServiceHasBuild(service) {
		service.Build = base.Build
	}
	return service, nil
}

func podmanComposeServiceHasBuild(service podmanComposeServiceConfig) bool {
	// yaml.Node.Kind 在键缺失时为 0；显式 `build: null` 仍是非零节点，
	// 与 podman-compose 用 `"build" in service` 判断键存在保持一致。
	return service.Build.Kind != 0
}

// podmanComposeServiceImageIsLocal 与 podman-compose 的 is_local 保持同一语义：
// 带 build 且未限定仓库的镜像，以及 localhost/ 下的镜像都属于本地构建/本地仓库，
// 强制拉取应跳过而不是向远端 registry 请求。
func podmanComposeServiceImageIsLocal(service podmanComposeServiceConfig) bool {
	image := strings.TrimSpace(service.Image)
	if image == "" {
		return false
	}
	if strings.Contains(image, "$") {
		// 外部 extends 文件是原始 YAML，可能含有尚未展开的 ${VAR}；
		// 这时不能按字面量判断成本地镜像，交给 podman pull 明确报错更安全。
		return false
	}
	if podmanComposeServiceHasBuild(service) && !strings.Contains(image, "/") {
		return true
	}
	return strings.HasPrefix(image, "localhost/")
}

type podmanComposeImagePull struct {
	Image string
}

// podmanComposeImagesFromConfig 从 `podman-compose config` 输出的合并 YAML
// 中提取需要拉取的镜像。podman-compose 1.x 的 pull 不检查底层 podman pull
// 的退出码，因此需要后端逐个执行 podman pull 并严格检查退出码；强制拉取不得
// 因服务同时带有 build 配置而把本地构建当作拉取成功。
func podmanComposeImagesFromConfig(output string) ([]podmanComposeImagePull, error) {
	return podmanComposeImagesFromConfigWithLoader(output, nil)
}

func podmanComposeImagesFromConfigWithLoader(output string, load func(file string) (string, error)) ([]podmanComposeImagePull, error) {
	services, err := parsePodmanComposeServices(output)
	if err != nil {
		return nil, err
	}
	resolver := &podmanComposeResolver{services: services, load: load}
	seenImage := make(map[string]struct{})
	localImages := make(map[string]struct{})
	images := make([]string, 0, len(services))
	for name := range services {
		service, resolveErr := resolver.resolveService(name, 0)
		if resolveErr != nil {
			return nil, fmt.Errorf("解析服务 %s 的 extends 失败: %w", name, resolveErr)
		}
		image := strings.TrimSpace(service.Image)
		if image == "" {
			continue
		}
		if strings.Contains(image, "$") {
			return nil, fmt.Errorf("服务 %s 的镜像引用 %q 包含未展开的变量，无法安全强制拉取", name, image)
		}
		if _, exists := seenImage[image]; !exists {
			seenImage[image] = struct{}{}
			images = append(images, image)
		}
		// 与 podman-compose 的集合语义一致：同一镜像只要被任一本地构建/
		// localhost 服务使用，就整体跳过拉取，供所有复用它的服务使用。
		if podmanComposeServiceImageIsLocal(service) {
			localImages[image] = struct{}{}
		}
	}
	remoteImages := make([]podmanComposeImagePull, 0, len(images))
	for _, image := range images {
		if _, local := localImages[image]; !local {
			remoteImages = append(remoteImages, podmanComposeImagePull{Image: image})
		}
	}
	sort.Slice(remoteImages, func(i, j int) bool { return remoteImages[i].Image < remoteImages[j].Image })
	return remoteImages, nil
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
		if existing == nil {
			existing = make(map[string]interface{})
		}
		name := mapStringValue(network, "Name")
		id := mapStringValue(network, "Id", "ID")
		containers := usage[name]
		if len(containers) == 0 {
			containers = usage[id]
		}
		// Podman 5 的 inspect 只带仍有网络状态的容器，不能因为非空就跳过
		// ps -a 的补全；这里按容器 ID 合并，保留已有信息并补上停止的容器。
		for containerID, info := range containers {
			current, ok := existing[containerID].(map[string]interface{})
			if !ok || current == nil {
				existing[containerID] = info
				continue
			}
			if mapStringValue(current, "Name") == "" {
				if infoMap, ok := info.(map[string]interface{}); ok {
					if containerName := mapStringValue(infoMap, "Name"); containerName != "" {
						current["Name"] = containerName
					}
				}
			}
		}
		if len(existing) > 0 {
			network["Containers"] = existing
		}
	}
}

func (m *SSHManager) attachPodmanNetworkContainers(sessionID string, engine containerEngine, networks []map[string]interface{}) {
	// 列表本身已经成功；补充关联容器失败不应让整个网络页签失效。
	output, err := m.runDockerWithEngine(sessionID, engine, []string{"ps", "-a", "--format", "json"}, dockerListTimeout)
	if err != nil {
		return
	}
	attachPodmanNetworkContainers(networks, podmanNetworkContainers(output))
}

// podmanAnonymousVolumeNames 从 `podman volume ls --filter dangling=true --format json`
// 的结果中提取匿名卷名称。Podman 4.x/5.x 不认识 prune 的 anonymous 过滤器，
// 所以由调用方逐个删除，避免降到不带过滤器的 prune 后误删命名卷。
func podmanAnonymousVolumeNames(items []map[string]interface{}) []string {
	seen := make(map[string]struct{})
	names := make([]string, 0)
	for _, item := range items {
		anonymous, _ := item["Anonymous"].(bool)
		if !anonymous {
			continue
		}
		name := mapStringValue(item, "Name", "name")
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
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
