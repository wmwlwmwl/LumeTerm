package sshmanager

import (
	"encoding/base64"
	"fmt"
	"path"
	"strings"
	"time"
)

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
