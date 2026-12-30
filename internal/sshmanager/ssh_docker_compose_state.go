package sshmanager

import (
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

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
