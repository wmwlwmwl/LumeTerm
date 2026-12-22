package sshmanager

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

const (
	dockerComposeProjectsRoot     = "$HOME/.lumeterm/docker/projects"
	dockerComposeTrashRoot        = "$HOME/.lumeterm/docker/compose-trash"
	dockerComposeNameLockRoot     = "$HOME/.lumeterm/docker/projects/.locks"
	dockerComposeFlockGuardMarker = "__LUMETERM_FLOCK_GUARD__"
	// 补登记前的文件存在性探测必须用显式标记区分“命令成功且文件缺失”与
	// “SSH/通道失败”；后者不能返回 COMPOSE_FILE_MISSING，否则前端会丢弃待补登记快照。
	dockerComposeRegisterFileExistsMarker  = "__LUMETERM_COMPOSE_REGISTER_FILE_EXISTS__"
	dockerComposeRegisterFileMissingMarker = "__LUMETERM_COMPOSE_REGISTER_FILE_MISSING__"
)

type dockerComposeProjectRecord struct {
	Name     string
	Dir      string
	FileName string
}

// dockerComposeProjectRecordState 是一个原始项目记录及其目录/配置文件当前是否存在。
// 列表只展示仍然存在的记录；删除重试需要先识别目录或配置已被删掉的残留记录，
// 才能进入清理分支而不是再次尝试 stop/down。
type dockerComposeProjectRecordState struct {
	Record     dockerComposeProjectRecord
	DirExists  bool
	FileExists bool
}

// dockerComposeTrashDirGoneMarker 表示待移动的项目目录已不存在（例如上次删除
// 已移入回收站但记录清理失败后的重试），本次调用直接按成功返回。
const dockerComposeTrashDirGoneMarker = "__LUMETERM_COMPOSE_DIR_GONE__"

// dockerComposeRecordIsManagedDir 判断项目记录是否就是当前会话默认托管根下的
// 同名目录。必须用远端解析出的托管根物理路径做整路径比较：路径后缀匹配会把
// /srv/archive/.lumeterm/docker/compose/demo 这类同名自定义目录误判成托管项目，
// 删除时错误地把整个目录移入回收站，而自定义项目只应删除配置文件。
// 新项目即使位于默认目录也会保存记录，以便首次启动/停止时固定使用刚创建的
// 配置文件；删除时仍需沿用“整目录移入回收站”的托管语义。
func dockerComposeRecordIsManagedDir(record dockerComposeProjectRecord, managedRoot string) bool {
	root := strings.TrimRight(strings.TrimSpace(managedRoot), "/")
	if root == "" {
		return false
	}
	dir := strings.TrimRight(strings.TrimSpace(record.Dir), "/")
	return dir == root+"/"+record.Name
}

// managedComposeRoot 解析当前会话默认托管根的物理路径（pwd -P）。
// 托管根不存在或无法解析时返回 false，此时任何记录都不能按托管语义删除。
func (m *SSHManager) managedComposeRoot(sessionID string) (string, bool) {
	return m.canonicalDockerComposeDir(sessionID, dockerComposeRoot)
}

func dockerComposeRecordPathExpr(name string) string {
	return `"` + dockerComposeProjectsRoot + "/" + name + `"`
}

func dockerComposeNameLockExpr(name string) string {
	return `"` + dockerComposeNameLockRoot + "/" + name + `"`
}

func dockerComposeNameLockScript(name string, token string) string {
	return dockerRemoteTokenLockAcquireScript(
		dockerComposeNameLockRoot,
		dockerComposeNameLockExpr(name),
		token,
		3600,
		"__LUMETERM_NAME_LOCKED__",
		"项目锁",
	)
}

func dockerComposeNameLockReleaseScript(name string, token string) string {
	return dockerRemoteTokenLockReleaseScript(dockerComposeNameLockExpr(name), token)
}

const dockerRemoteLockReleaseFailedMarker = "__LUMETERM_LOCK_RELEASE_FAILED__"

// dockerRemoteTokenLockAcquireScript 生成远端 mkdir + token 互斥锁的获取脚本。
// 锁目录内含本次请求的随机令牌；远端有 flock 时才会在互斥守卫内回收超时的陈旧锁，
// 没有 flock 时只保留 mkdir 原子互斥，不按时间清锁。
func dockerRemoteTokenLockAcquireScript(lockRoot string, lockExpr string, token string, staleSeconds int, lockedMarker string, label string) string {
	tokenExpr := shellQuotePath(token)
	return `mkdir -p "` + lockRoot + `" || { echo '创建` + label + `目录失败' >&2; exit 1; }
lock=` + lockExpr + `
guard="$lock.guard"
use_flock=0
if command -v flock >/dev/null 2>&1; then
  exec 9>"$guard" || { echo '打开` + label + `守卫失败' >&2; exit 1; }
  if ! flock -w 10 9; then echo '` + lockedMarker + `' >&2; exit 1; fi
  use_flock=1
  if [ -d "$lock" ]; then
    now=$(date +%s)
    age=$(stat -c %Y "$lock" 2>/dev/null || stat -f %m "$lock" 2>/dev/null || echo "")
    if [ -n "$age" ] && [ "$age" -gt 0 ] && [ $((now - age)) -gt ` + strconv.Itoa(staleSeconds) + ` ]; then
      rm -rf "$lock" || { echo '清理陈旧` + label + `失败' >&2; exit 1; }
    fi
  fi
fi
if mkdir "$lock" 2>/dev/null; then
  printf '%s' ` + tokenExpr + ` > "$lock/token" || { rm -rf "$lock"; exit 1; }
  if [ "$use_flock" = 1 ]; then echo '` + dockerComposeFlockGuardMarker + `'; fi
  exit 0
fi
echo '` + lockedMarker + `' >&2
exit 1`
}

func dockerRemoteTokenLockReleaseScript(lockExpr string, token string) string {
	return `lock=` + lockExpr + `
if [ ! -e "$lock" ] && [ ! -L "$lock" ]; then exit 0; fi
guard="$lock.guard"
if command -v flock >/dev/null 2>&1; then
  exec 9>"$guard" || { echo '` + dockerRemoteLockReleaseFailedMarker + `' >&2; exit 1; }
  flock -w 10 9 || { echo '` + dockerRemoteLockReleaseFailedMarker + `' >&2; exit 1; }
fi
current=$(cat "$lock/token" 2>/dev/null) || {
  if [ ! -e "$lock" ] && [ ! -L "$lock" ]; then exit 0; fi
  echo '` + dockerRemoteLockReleaseFailedMarker + `' >&2
  exit 1
}
if [ -z "$current" ]; then echo '` + dockerRemoteLockReleaseFailedMarker + `' >&2; exit 1; fi
if [ "$current" = ` + shellQuotePath(token) + ` ]; then
  rm -rf "$lock" || { echo '` + dockerRemoteLockReleaseFailedMarker + `' >&2; exit 1; }
fi`
}

func dockerRemoteTokenLockReleaseAttempts(acquireOutput string) int {
	if strings.Contains(acquireOutput, dockerComposeFlockGuardMarker) {
		return 3
	}
	return 1
}

// acquireDockerComposeNameLock 先在远端原子占用项目名，避免两个不同目录的
// createOnly 请求同时通过名称检查、随后互相覆盖项目记录。锁目录内含本次
// 请求的随机令牌；远端有 flock 时才会在互斥守卫内回收超时的陈旧锁。
func (m *SSHManager) acquireDockerComposeNameLock(sessionID string, name string) (func() error, error) {
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("生成项目锁令牌失败: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)
	script := dockerComposeNameLockScript(name, token)
	output, err := m.runDockerShell(sessionID, script, dockerListTimeout)
	if err != nil {
		if strings.Contains(output, "__LUMETERM_NAME_LOCKED__") {
			return nil, fmt.Errorf("同名项目正在创建中，请稍后重试")
		}
		return nil, fmt.Errorf("占用项目名称失败: %s", dockerErrorMessage(output, err))
	}
	releaseAttempts := dockerComposeNameLockReleaseAttempts(output)
	release := func() error {
		var lastErr error
		// 有 flock 时重试是安全的：获取和释放共用同一个 guard，重叠的释放
		// 会被串行化。没有 flock 时只尝试一次，避免超时后仍在运行的旧释放
		// 进程与重试各自删除一次，进而误删随后取得的同名新锁。
		for attempt := 0; attempt < releaseAttempts; attempt++ {
			output, err := m.runDockerShell(sessionID, dockerComposeNameLockReleaseScript(name, token), dockerListTimeout)
			if err == nil {
				return nil
			}
			lastErr = fmt.Errorf("释放项目名称锁失败: %s", dockerErrorMessage(output, err))
		}
		return lastErr
	}
	return release, nil
}

// dockerComposeNameLockReleaseAttempts 只在确认获取锁时使用了 flock 守卫才重试。
// 没有守卫时重试会与可能仍在运行的旧释放进程重叠，存在误删新锁的竞态。
func dockerComposeNameLockReleaseAttempts(acquireOutput string) int {
	return dockerRemoteTokenLockReleaseAttempts(acquireOutput)
}

// saveDockerComposeProjectRecord 记录由本应用创建、但不在默认托管目录下的项目。
// 记录使用绝对路径 + 配置文件名，项目停止/容器被删除后仍能从列表恢复。
func (m *SSHManager) saveDockerComposeProjectRecord(sessionID string, name string, dirExpr string, fileName string) error {
	if _, err := validateDockerComposeName(name); err != nil {
		return err
	}
	if !dockerComposeFilePat.MatchString(fileName) {
		return fmt.Errorf("compose 文件名非法")
	}
	resolvedOutput, resolveErr := m.runDockerShell(sessionID, "cd "+dirExpr+" && pwd -P", dockerListTimeout)
	if resolveErr != nil {
		return fmt.Errorf("解析项目目录失败: %s", dockerErrorMessage(resolvedOutput, resolveErr))
	}
	dir := strings.TrimSpace(resolvedOutput)
	if !strings.HasPrefix(dir, "/") || strings.ContainsAny(dir, "\t\n\r\x00") {
		return fmt.Errorf("项目目录非法")
	}
	payload := base64.StdEncoding.EncodeToString([]byte(dir + "\t" + fileName))
	recordExpr := dockerComposeRecordPathExpr(name)
	command := `mkdir -p "` + dockerComposeProjectsRoot +
		`" && tmp=$(mktemp "` + dockerComposeProjectsRoot + `/.record.XXXXXX") || exit 1` +
		" && printf '%s' " + shellQuotePath(payload) + " | base64 -d > \"$tmp\"" +
		" && mv -f \"$tmp\" " + recordExpr
	output, err := m.runDockerShell(sessionID, command, dockerListTimeout)
	if err != nil {
		return fmt.Errorf("记录项目位置失败: %s", dockerErrorMessage(output, err))
	}
	return nil
}

// registerDockerComposeProject 仅补登记已经落盘的项目位置，不读取或重写 compose 内容。
// 供新建表单在“文件已写入、位置登记失败”后重试；必须确认目标文件仍存在，并在同名锁
// 内拒绝覆盖指向其它目录/文件的记录，避免补登记变成位置劫持。
func (m *SSHManager) registerDockerComposeProject(sessionID string, name string, params map[string]interface{}) (result map[string]interface{}) {
	dirExpr, err := composeDirExpr(params, name)
	if err != nil {
		return dockerFailure(err)
	}
	targetName := "docker-compose.yml"
	if fileName := strings.TrimSpace(dockerParamString(params, "fileName")); fileName != "" {
		if !dockerComposeFilePat.MatchString(fileName) {
			return dockerFailure(fmt.Errorf("compose 文件名非法"))
		}
		targetName = fileName
	}
	releaseNameLock, lockErr := m.acquireDockerComposeNameLock(sessionID, name)
	if lockErr != nil {
		return dockerFailure(lockErr)
	}
	defer func() {
		releaseErr := releaseNameLock()
		if releaseErr == nil {
			return
		}
		lockMessage := "项目名称锁清理失败，同名操作可能暂时被占用: " + releaseErr.Error()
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

	targetExpr := dirExpr + "/" + targetName
	// 用显式标记而不是直接依赖 test -f 的退出码：SSH 断开、通道重试耗尽或超时
	// 也会让命令返回错误，不能把它们误判成文件已删除并丢掉补登记快照。
	existsOutput, existsErr := m.runDockerShell(sessionID,
		"if [ -f "+targetExpr+" ]; then printf '%s\\n' "+dockerComposeRegisterFileExistsMarker+
			"; else printf '%s\\n' "+dockerComposeRegisterFileMissingMarker+"; fi",
		dockerListTimeout)
	if existsErr != nil {
		result = dockerResult(false, dockerErrorCode(existsOutput, existsErr),
			"无法确认待登记的项目配置文件是否存在，已保留补登记入口: "+dockerErrorMessage(existsOutput, existsErr),
			isChannelOpenUnavailableError(existsErr))
		return result
	}
	switch strings.TrimSpace(existsOutput) {
	case dockerComposeRegisterFileExistsMarker:
	case dockerComposeRegisterFileMissingMarker:
		result = dockerResult(false, "COMPOSE_FILE_MISSING",
			"待登记的项目配置文件不存在，请重新创建项目", false)
		return result
	default:
		result = dockerResult(false, "",
			"无法确认待登记的项目配置文件是否存在，已保留补登记入口: 远端返回了无法识别的结果", false)
		return result
	}
	resolvedOutput, resolveErr := m.runDockerShell(sessionID, "cd "+dirExpr+" && pwd -P", dockerListTimeout)
	if resolveErr != nil {
		result = dockerFailure(fmt.Errorf("解析项目目录失败: %s", dockerErrorMessage(resolvedOutput, resolveErr)))
		return result
	}
	physicalDir := strings.TrimSpace(resolvedOutput)
	if !strings.HasPrefix(physicalDir, "/") || strings.ContainsAny(physicalDir, "\t\n\r\x00") {
		result = dockerFailure(fmt.Errorf("项目目录非法"))
		return result
	}
	states, stateErr := m.readDockerComposeProjectRecordStates(sessionID)
	if stateErr != nil {
		result = dockerFailure(fmt.Errorf("无法读取已有项目记录，已取消补登记: %w", stateErr))
		return result
	}
	for _, state := range states {
		if state.Record.Name != name {
			continue
		}
		if strings.TrimRight(state.Record.Dir, "/") == strings.TrimRight(physicalDir, "/") && state.Record.FileName == targetName {
			result = dockerResult(true, "", "", false)
			return result
		}
		result = dockerFailure(fmt.Errorf("同名项目位置记录已存在且指向其它文件或目录，已取消补登记；请刷新项目列表"))
		return result
	}
	if recordErr := m.saveDockerComposeProjectRecord(sessionID, name, dirExpr, targetName); recordErr != nil {
		result = dockerFailure(recordErr)
		return result
	}
	result = dockerResult(true, "", "", false)
	return result
}

// removeDockerComposeProjectRecord 删除项目的位置记录。记录清理失败必须返回
// 错误：残留记录会把已删除的项目重新加回列表，不能静默当成删除完成。
func (m *SSHManager) removeDockerComposeProjectRecord(sessionID string, name string) error {
	if _, err := m.runDockerShell(sessionID, "rm -f "+dockerComposeRecordPathExpr(name), dockerListTimeout); err != nil {
		return fmt.Errorf("%s", dockerErrorMessage("", err))
	}
	return nil
}

// readDockerComposeProjectRecordStates 读取全部项目记录（不过滤目录/配置已不存在的残留记录），
// 并在同一次远端命令里带上目录与配置文件是否存在，供删除重试识别残留状态。
func (m *SSHManager) readDockerComposeProjectRecordStates(sessionID string) ([]dockerComposeProjectRecordState, error) {
	script := `root="` + dockerComposeProjectsRoot + `"
[ -d "$root" ] || exit 0
for f in "$root"/*; do
  [ -f "$f" ] || continue
  n=${f##*/}
  b=$(base64 < "$f" | tr -d '\n') || continue
  c=$(printf '%s' "$b" | base64 -d 2>/dev/null) || continue
  d=$(printf '%s' "$c" | cut -f1)
  fn=$(printf '%s' "$c" | cut -f2)
  [ -n "$d" ] && [ -n "$fn" ] || continue
  hasd=0; [ -d "$d" ] && hasd=1
  hasf=0; [ -f "$d/$fn" ] && hasf=1
  printf '%s\t%s\t%s\t%s\n' "$n" "$b" "$hasd" "$hasf"
done`
	output, err := m.runDockerShell(sessionID, script, dockerListTimeout)
	if err != nil {
		return nil, err
	}
	states := make([]dockerComposeProjectRecordState, 0)
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "\t", 4)
		if len(parts) != 4 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		if _, err := validateDockerComposeName(name); err != nil {
			continue
		}
		decoded, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(parts[1]))
		if decodeErr != nil {
			continue
		}
		contentParts := strings.SplitN(string(decoded), "\t", 2)
		if len(contentParts) != 2 {
			continue
		}
		dir := strings.TrimSpace(contentParts[0])
		fileName := strings.TrimSpace(contentParts[1])
		if !strings.HasPrefix(dir, "/") || !dockerComposeFilePat.MatchString(fileName) {
			continue
		}
		states = append(states, dockerComposeProjectRecordState{
			Record:     dockerComposeProjectRecord{Name: name, Dir: dir, FileName: fileName},
			DirExists:  strings.TrimSpace(parts[2]) == "1",
			FileExists: strings.TrimSpace(parts[3]) == "1",
		})
	}
	sort.Slice(states, func(left, right int) bool { return states[left].Record.Name < states[right].Record.Name })
	return states, nil
}

func readDockerComposeProjectRecordsFromStates(states []dockerComposeProjectRecordState) []dockerComposeProjectRecord {
	records := make([]dockerComposeProjectRecord, 0, len(states))
	for _, state := range states {
		if state.DirExists && state.FileExists {
			records = append(records, state.Record)
		}
	}
	return records
}

func (m *SSHManager) readDockerComposeProjectRecords(sessionID string) ([]dockerComposeProjectRecord, error) {
	states, err := m.readDockerComposeProjectRecordStates(sessionID)
	if err != nil {
		return nil, err
	}
	return readDockerComposeProjectRecordsFromStates(states), nil
}

// rewriteDockerComposeConfigDirs 对每个 Compose 配置文件目录应用 resolve；
// resolve 返回空或原目录时保持原字符串，便于列表比较逻辑统一到物理路径。
func rewriteDockerComposeConfigDirs(configFiles string, resolve func(string) string) string {
	parts := strings.Split(configFiles, ",")
	changed := false
	for index, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		dir := path.Dir(item)
		resolved := strings.TrimSpace(resolve(dir))
		if resolved == "" || resolved == dir {
			parts[index] = item
			continue
		}
		parts[index] = path.Join(resolved, path.Base(item))
		changed = true
	}
	if !changed {
		return configFiles
	}
	return strings.Join(parts, ",")
}

func (m *SSHManager) canonicalDockerComposeDir(sessionID string, dir string) (string, bool) {
	expr, err := composePathExpr(dir)
	if err != nil {
		return "", false
	}
	output, err := m.runDockerShell(sessionID, "cd "+expr+" && pwd -P", dockerListTimeout)
	if err != nil {
		return "", false
	}
	resolved := strings.TrimSpace(output)
	if !strings.HasPrefix(resolved, "/") || strings.ContainsAny(resolved, "\t\n\r\x00") {
		return "", false
	}
	return resolved, true
}

// reconcileDockerComposeRecordPaths 把 Compose 报告的逻辑配置路径解析成物理目录，
// 避免符号链接目录创建的项目与项目记录被当成两个不同项目。
func (m *SSHManager) reconcileDockerComposeRecordPaths(sessionID string, statusByName map[string]map[string]interface{}, records []dockerComposeProjectRecord) {
	if len(records) == 0 {
		return
	}
	resolvedDirs := map[string]string{}
	for _, record := range records {
		status, ok := statusByName[record.Name]
		if !ok {
			continue
		}
		configFiles := toDockerString(status["ConfigFiles"])
		if configFiles == "" {
			continue
		}
		rewritten := rewriteDockerComposeConfigDirs(configFiles, func(dir string) string {
			if strings.TrimRight(dir, "/") == strings.TrimRight(record.Dir, "/") {
				return ""
			}
			if value, ok := resolvedDirs[dir]; ok {
				return value
			}
			value := ""
			if physical, ok := m.canonicalDockerComposeDir(sessionID, dir); ok {
				value = physical
			}
			resolvedDirs[dir] = value
			return value
		})
		if rewritten != configFiles {
			status["ConfigFiles"] = rewritten
		}
	}
}

// applyDockerComposeProjectRecords 合并本应用记录的项目：
// - 已运行的外部项目升级为 Managed，路径改为记录目录；
// - 未运行的记录项目补一条 Managed 卡片。
// managedRoot 是当前会话托管根的物理路径（可为空表示无法解析），仅用于判断
// 记录是否属于默认托管目录，绝不能按路径后缀猜测。
func applyDockerComposeProjectRecords(items []map[string]interface{}, records []dockerComposeProjectRecord, statusByName map[string]map[string]interface{}, managedRoot string) []map[string]interface{} {
	for _, record := range records {
		status := statusByName[record.Name]
		recordConfigFile := record.Dir + "/" + record.FileName
		statusText := "unknown"
		statusConfigFile := recordConfigFile
		statusMatchesDir := false
		if status != nil {
			statusConfig := toDockerString(status["ConfigFiles"])
			if dockerComposeConfigFilesInDir(statusConfig, record.Dir) {
				statusMatchesDir = true
				if value := toDockerString(status["Status"]); value != "" {
					statusText = value
				}
				if statusConfig != "" {
					statusConfigFile = statusConfig
				}
			}
		}
		skipRecord := false
		converted := false
		for _, item := range items {
			if toDockerString(item["Name"]) != record.Name {
				continue
			}
			if managed, _ := item["Managed"].(bool); managed {
				// 同名托管目录优先，避免记录冲突制造重复卡片。若记录本身就是默认托管目录
				// 中由应用创建的项目，则用记录补上明确的配置文件（容器尚未创建时列表状态
				// 里没有 ConfigFiles，卡片仍能显式传 -f，避免加载目录里后来出现的其它文件）。
				if dockerComposeRecordIsManagedDir(record, managedRoot) && toDockerString(item["ConfigFiles"]) == "" {
					item["ConfigFiles"] = recordConfigFile
					item["ConfigFileList"] = dockerComposeConfigFileListInDir(recordConfigFile, record.Dir)
				}
				skipRecord = true
				break
			}
			configFiles := toDockerString(item["ConfigFiles"])
			if !dockerComposeConfigFilesInDir(configFiles, record.Dir) {
				// 同名但不同目录：绝不能把外部项目的状态/配置路径混进记录项目。
				continue
			}
			item["Path"] = record.Dir
			item["Managed"] = true
			if statusMatchesDir {
				item["Status"] = statusText
				item["ConfigFiles"] = statusConfigFile
			} else {
				item["Status"] = "unknown"
				item["ConfigFiles"] = recordConfigFile
			}
			item["ConfigFileList"] = dockerComposeConfigFileListInDir(toDockerString(item["ConfigFiles"]), record.Dir)
			converted = true
			break
		}
		if skipRecord || converted {
			continue
		}
		itemStatus := "unknown"
		itemConfigFile := recordConfigFile
		if statusMatchesDir {
			itemStatus = statusText
			itemConfigFile = statusConfigFile
		}
		items = append(items, map[string]interface{}{
			"Name":           record.Name,
			"Path":           record.Dir,
			"Status":         itemStatus,
			"ConfigFiles":    itemConfigFile,
			"ConfigFileList": dockerComposeConfigFileListInDir(itemConfigFile, record.Dir),
			"CreatedAt":      int64(0),
			"Managed":        true,
		})
	}
	return items
}

// dockerComposeTrashMoveCommand 把托管项目目录移入回收站。目录已不存在时按
// 成功返回并输出 dockerComposeTrashDirGoneMarker：上次删除可能已移动目录但
// 记录清理失败，重试必须能只清理残留记录，不能因为原目录消失而失败。
func dockerComposeTrashMoveCommand(dirExpr string, name string) string {
	return `if [ ! -e ` + dirExpr + ` ] && [ ! -L ` + dirExpr + ` ]; then printf '%s' "` + dockerComposeTrashDirGoneMarker + `"; exit 0; fi` +
		` && mkdir -p "` + dockerComposeTrashRoot + `"` +
		` && dest="` + dockerComposeTrashRoot + `/` + name + `-$(date +%Y%m%d%H%M%S)"` +
		` && if [ -e "$dest" ]; then dest="$dest-$$"; fi` +
		" && mv " + dirExpr + " \"$dest\" && printf '%s' \"$dest\""
}

func dockerComposeSafeDeleteCommand(dirExpr string, fileName string) string {
	target := dirExpr + "/" + fileName
	return "rm -f " + target + " || exit 1; rmdir " + dirExpr + " 2>/dev/null || true"
}

func dockerComposeRecordMatches(record dockerComposeProjectRecord, name string, dir string) bool {
	if record.Name != name {
		return false
	}
	if strings.TrimSpace(dir) == "" {
		return true
	}
	return strings.TrimRight(record.Dir, "/") == strings.TrimRight(strings.TrimSpace(dir), "/")
}
