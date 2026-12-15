package sshmanager

import (
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
)

const (
	dockerComposeProjectsRoot = "$HOME/.lumeterm/docker/projects"
	dockerComposeTrashRoot    = "$HOME/.lumeterm/docker/compose-trash"
)

type dockerComposeProjectRecord struct {
	Name     string
	Dir      string
	FileName string
}

func dockerComposeRecordPathExpr(name string) string {
	return dockerComposeProjectsRoot + "/" + name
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
	command := "mkdir -p " + dockerComposeProjectsRoot +
		" && tmp=$(mktemp " + dockerComposeProjectsRoot + "/.record.XXXXXX) || exit 1" +
		" && printf '%s' " + shellQuotePath(payload) + " | base64 -d > \"$tmp\"" +
		" && mv -f \"$tmp\" " + recordExpr
	output, err := m.runDockerShell(sessionID, command, dockerListTimeout)
	if err != nil {
		return fmt.Errorf("记录项目位置失败: %s", dockerErrorMessage(output, err))
	}
	return nil
}

func (m *SSHManager) removeDockerComposeProjectRecord(sessionID string, name string) {
	_, _ = m.runDockerShell(sessionID, "rm -f "+dockerComposeRecordPathExpr(name), dockerListTimeout)
}

func (m *SSHManager) readDockerComposeProjectRecords(sessionID string) ([]dockerComposeProjectRecord, error) {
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
  [ -d "$d" ] || continue
  [ -f "$d/$fn" ] || continue
  printf '%s\t%s\n' "$n" "$b"
done`
	output, err := m.runDockerShell(sessionID, script, dockerListTimeout)
	if err != nil {
		return nil, err
	}
	records := make([]dockerComposeProjectRecord, 0)
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "\t", 2)
		if len(parts) != 2 {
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
		records = append(records, dockerComposeProjectRecord{Name: name, Dir: dir, FileName: fileName})
	}
	sort.Slice(records, func(left, right int) bool { return records[left].Name < records[right].Name })
	return records, nil
}

// applyDockerComposeProjectRecords 合并本应用记录的项目：
// - 已运行的外部项目升级为 Managed，路径改为记录目录；
// - 未运行的记录项目补一条 Managed 卡片。
func applyDockerComposeProjectRecords(items []map[string]interface{}, records []dockerComposeProjectRecord, statusByName map[string]map[string]interface{}) []map[string]interface{} {
	indexByName := make(map[string]int, len(items))
	for index, item := range items {
		indexByName[toDockerString(item["Name"])] = index
	}
	for _, record := range records {
		status := statusByName[record.Name]
		configFile := record.Dir + "/" + record.FileName
		statusText := "unknown"
		if status != nil {
			if value := toDockerString(status["Status"]); value != "" {
				statusText = value
			}
			if value := toDockerString(status["ConfigFiles"]); value != "" {
				configFile = value
			}
		}
		if index, ok := indexByName[record.Name]; ok {
			item := items[index]
			if managed, _ := item["Managed"].(bool); managed {
				// 同名托管目录优先，避免记录冲突制造重复卡片。
				continue
			}
			item["Path"] = record.Dir
			item["Managed"] = true
			item["Status"] = statusText
			item["ConfigFiles"] = configFile
			continue
		}
		items = append(items, map[string]interface{}{
			"Name":        record.Name,
			"Path":        record.Dir,
			"Status":      statusText,
			"ConfigFiles": configFile,
			"CreatedAt":   int64(0),
			"Managed":     true,
		})
		indexByName[record.Name] = len(items) - 1
	}
	return items
}

func dockerComposeTrashTargetExpr(name string) string {
	return dockerComposeTrashRoot + "/" + name + "-$(date +%Y%m%d%H%M%S)"
}

func dockerComposeTrashMoveCommand(dirExpr string, name string) string {
	target := dockerComposeTrashTargetExpr(name)
	return "mkdir -p " + dockerComposeTrashRoot +
		" && dest=" + target +
		" && if [ -e \"$dest\" ]; then dest=\"$dest-$$\"; fi" +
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
