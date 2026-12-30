package wailsapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"lumeterm/internal/config"
	"lumeterm/internal/sshmanager"
	"os"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// GetConnections returns all saved SSH connections
func (a *App) GetConnections() []config.Connection {
	return a.configManager.GetConnections()
}

// GetConnectionsMasked 返回掩码后的连接列表，用于前端显示
func (a *App) GetConnectionsMasked() []config.Connection {
	return a.configManager.GetConnectionsMasked()
}

// GetConnectionByID 返回指定连接的真实数据（含解密密码），供克隆等场景使用
func (a *App) GetConnectionByID(id string) (config.Connection, error) {
	conn, ok := a.configManager.GetConnectionByID(id)
	if !ok {
		return config.Connection{}, fmt.Errorf("connection not found")
	}
	return conn, nil
}

func (a *App) GetConnectionPassword(id string) (string, error) {
	conn, ok := a.configManager.GetConnectionByID(id)
	if !ok {
		return "", fmt.Errorf("connection not found")
	}
	resolvedConn, err := a.configManager.ResolveConnectionRuntime(conn)
	if err != nil {
		return "", err
	}
	if resolvedConn.AuthMethod != "password" {
		return "", fmt.Errorf("current connection does not use password auth")
	}
	if strings.TrimSpace(resolvedConn.Password) == "" {
		return "", fmt.Errorf("password is empty")
	}
	return resolvedConn.Password, nil
}

// SaveConnection saves a new or existing connection.
// Wails bindings are a trust boundary: callers can bypass the React form, so
// reject malformed endpoints before they are persisted and later retried.
func (a *App) SaveConnection(conn config.Connection, noSync bool) (config.Connection, error) {
	if a == nil || a.configManager == nil {
		return config.Connection{}, fmt.Errorf("config manager unavailable")
	}
	if err := validateConnectionForSave(conn); err != nil {
		return config.Connection{}, err
	}
	return a.configManager.SaveConnectionWithError(conn, noSync)
}

func validateConnectionForSave(conn config.Connection) error {
	if strings.TrimSpace(conn.Host) == "" {
		return fmt.Errorf("host is required")
	}
	if conn.Port < 1 || conn.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	if strings.TrimSpace(conn.CredentialID) == "" && strings.TrimSpace(conn.Username) == "" {
		return fmt.Errorf("username is required when no credential is selected")
	}
	return nil
}

// DeleteConnection removes a connection by ID
func (a *App) DeleteConnection(id string) bool {
	return a.configManager.DeleteConnection(id)
}

// BatchDeleteConnections removes multiple connections at once
func (a *App) BatchDeleteConnections(ids []string) {
	a.configManager.BatchDeleteConnections(ids)
}

// ExportConnections 导出全部节点到用户选择的文件。
// useEncryption=false 导出明文 .json（含真实密码/私钥）；true 导出密文 .lumeterm2。
// password 非空时用于 LUMETERM2 PBKDF2 派生；空则用本机恢复密码（与云端同步加密口径一致）。
// 弹出保存对话框；用户取消时返回 ("", nil)。返回写入的文件路径。
func (a *App) ExportConnections(useEncryption bool, password string) (string, error) {
	if useEncryption && strings.TrimSpace(password) == "" {
		password = a.configManager.GetRecoveryPassword()
		if password == "" {
			return "", fmt.Errorf("未设置恢复密码，请输入自定义密码或先在同步设置中设置恢复密码")
		}
	}

	// 保存对话框
	ext := ".json"
	title := "导出节点"
	if useEncryption {
		ext = ".lumeterm2"
	}
	timestamp := time.Now().Format("20060102_150405.000_-0700")
	defaultName := fmt.Sprintf("lumeterm-connections-%s%s", timestamp, ext)
	filters := []application.FileFilter{
		{DisplayName: fmt.Sprintf("LumeTerm (*%s)", ext), Pattern: "*" + ext},
	}
	path, err := saveFileDialog(title, defaultName, "", filters)
	if err != nil {
		return "", err
	}
	if path == "" {
		// 用户取消，非错误
		return "", nil
	}

	conns := a.configManager.GetConnections()
	creds := a.configManager.GetCredentials()
	proxyNodes := a.configManager.GetAIProxyNodes()
	exp := config.BuildConnectionsExportWithProxyNodes(conns, creds, proxyNodes)

	if !useEncryption {
		// 明文：序列化后直接写文件
		data, err := json.MarshalIndent(exp, "", "  ")
		if err != nil {
			return "", fmt.Errorf("导出失败: %w", err)
		}
		if err := config.AtomicWriteFile(path, data, 0600); err != nil {
			return "", fmt.Errorf("导出失败: %w", err)
		}
		return path, nil
	}

	// 密文：序列化 → LUMETERM2 加密
	encrypted, err := a.configManager.EncryptExportData(exp, password)
	if err != nil {
		return "", fmt.Errorf("导出失败: %w", err)
	}
	if err := config.AtomicWriteFile(path, []byte(encrypted), 0600); err != nil {
		return "", fmt.Errorf("导出失败: %w", err)
	}
	return path, nil
}

// ExportConnectionsByIDs 按 ID 列表导出节点到用户选择的文件。
// ids 为空时等同导出全部（向后兼容 ExportConnections）。
// useEncryption=false 导出明文 .json；true 导出密文 .lumeterm2。
// password 非空时用于 LUMETERM2 PBKDF2 派生；空则用本机恢复密码。
func (a *App) ExportConnectionsByIDs(ids []string, useEncryption bool, password string) (string, error) {
	if useEncryption && strings.TrimSpace(password) == "" {
		password = a.configManager.GetRecoveryPassword()
		if password == "" {
			return "", fmt.Errorf("未设置恢复密码，请输入自定义密码或先在同步设置中设置恢复密码")
		}
	}

	// 保存对话框
	ext := ".json"
	title := "导出节点"
	if useEncryption {
		ext = ".lumeterm2"
	}
	timestamp := time.Now().Format("20060102_150405.000_-0700")
	defaultName := fmt.Sprintf("lumeterm-connections-%s%s", timestamp, ext)
	filters := []application.FileFilter{
		{DisplayName: fmt.Sprintf("LumeTerm (*%s)", ext), Pattern: "*" + ext},
	}
	path, err := saveFileDialog(title, defaultName, "", filters)
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", nil
	}

	allConns := a.configManager.GetConnections()

	// 按 ID 过滤（空列表 = 全部）
	var conns []config.Connection
	if len(ids) == 0 {
		conns = allConns
	} else {
		idSet := make(map[string]struct{}, len(ids))
		for _, id := range ids {
			idSet[id] = struct{}{}
		}
		for _, c := range allConns {
			if _, ok := idSet[c.ID]; ok {
				conns = append(conns, c)
			}
		}
	}

	creds := a.configManager.GetCredentials()
	proxyNodes := a.configManager.GetAIProxyNodes()
	exp := config.BuildConnectionsExportWithProxyNodes(conns, creds, proxyNodes)

	if !useEncryption {
		data, err := json.MarshalIndent(exp, "", "  ")
		if err != nil {
			return "", fmt.Errorf("导出失败: %w", err)
		}
		if err := config.AtomicWriteFile(path, data, 0600); err != nil {
			return "", fmt.Errorf("导出失败: %w", err)
		}
		return path, nil
	}

	// 密文：序列化 → LUMETERM2 加密
	encrypted, err := a.configManager.EncryptExportData(exp, password)
	if err != nil {
		return "", fmt.Errorf("导出失败: %w", err)
	}
	if err := config.AtomicWriteFile(path, []byte(encrypted), 0600); err != nil {
		return "", fmt.Errorf("导出失败: %w", err)
	}
	return path, nil
}

// SelectImportFile 弹出打开对话框让用户选择导入文件，返回文件路径（用户取消返回空串）。
// 与 ImportConnections 分离，便于密文导入需要密码时无需重新选文件。
func (a *App) SelectImportFile() (string, error) {
	path, err := openFileDialog("导入节点", "", []application.FileFilter{
		{DisplayName: "LumeTerm (*.json;*.lumeterm2;*.lumin2)", Pattern: "*.json;*.lumeterm2;*.lumin2"},
	})
	if err != nil {
		return "", err
	}
	return path, nil
}

// ImportConnections 从指定文件导入节点（合并，跳过重复）。
// filePath 由前端通过 SelectImportFile 获取；password 为弹窗输入的自定义解密密码（可空）。
// 智能识别明文 JSON / LUMETERM2 密文：
//   - 明文直接解析
//   - 密文优先用本机恢复密码，失败返回 config.ErrNeedPassword，前端弹窗输入自定义密码后再试
func (a *App) ImportConnections(filePath string, password string) (config.ImportResult, error) {
	if filePath == "" {
		return config.ImportResult{}, nil
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return config.ImportResult{}, fmt.Errorf("导入失败: %w", err)
	}

	if strings.TrimSpace(password) == "" {
		password = a.configManager.GetRecoveryPassword()
	}

	exp, err := a.configManager.ParseImportData(data, password)
	if err != nil {
		if errors.Is(err, config.ErrNeedPassword) {
			// 原样返回，前端识别此 sentinel 并弹密码框
			return config.ImportResult{}, err
		}
		return config.ImportResult{}, fmt.Errorf("导入失败: %w", err)
	}
	return a.configManager.ImportConnections(exp.Connections, exp.Credentials, exp.ProxyNodes)
}

// DownloadImportTemplate 下载导入模板（含样例的明文 JSON），方便用户批量录入。
// 弹出保存对话框；用户取消时返回 ("", nil)。返回写入的文件路径。
func (a *App) DownloadImportTemplate(lang string) (string, error) {
	title := "保存导入模板"
	if lang == "en-US" {
		title = "Save Import Template"
	}
	path, err := saveFileDialog(title, "lumeterm-import-template.json", "", []application.FileFilter{
		{DisplayName: "JSON (*.json)", Pattern: "*.json"},
	})
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", nil
	}
	tmpl := config.BuildImportTemplate(lang)
	data, err := json.MarshalIndent(tmpl, "", "  ")
	if err != nil {
		if lang == "en-US" {
			return "", fmt.Errorf("failed to generate template: %w", err)
		}
		return "", fmt.Errorf("生成模板失败: %w", err)
	}
	if err := config.AtomicWriteFile(path, data, 0600); err != nil {
		if lang == "en-US" {
			return "", fmt.Errorf("failed to save template: %w", err)
		}
		return "", fmt.Errorf("保存模板失败: %w", err)
	}
	return path, nil
}

// HasRecoveryPassword 返回是否设置了恢复密码（供前端导出 UI 决定是否允许"复用恢复密码"）。
func (a *App) HasRecoveryPassword() bool {
	return a.configManager.GetRecoveryPassword() != ""
}

// SetConnectionGroup 仅更新服务器分组
func (a *App) SetConnectionGroup(id string, group string) error {
	return a.configManager.SetConnectionGroup(id, group)
}

// BatchSetConnectionGroup 批量更新服务器分组
func (a *App) BatchSetConnectionGroup(ids []string, group string) error {
	return a.configManager.BatchSetConnectionGroup(ids, group)
}

// RenameConnectionGroup 重命名服务器分组（批量更新该组下所有连接的 group）
func (a *App) RenameConnectionGroup(oldName, newName string) error {
	return a.configManager.RenameConnectionGroup(oldName, newName)
}

// ReorderConnections 按给定 ID 顺序重排服务器列表（顺序即 connections.json 数组顺序）
func (a *App) ReorderConnections(orderedIDs []string) error {
	return a.configManager.ReorderConnections(orderedIDs)
}

// MigrateLegacyGroupOrder 旧分组顺序一次性迁移：先拉取判断云端是否更新，
// 返回 "skipped"/"applied"/"pending" 表示放弃、已推送、待下次重试
func (a *App) MigrateLegacyGroupOrder(orderedIDs []string) (string, error) {
	return a.configManager.MigrateLegacyGroupOrder(orderedIDs)
}

// MoveConnectionToGroup 把服务器移动到目标分组并按给定 ID 顺序重排列表
func (a *App) MoveConnectionToGroup(id string, group string, orderedIDs []string) error {
	return a.configManager.MoveConnectionToGroup(id, group, orderedIDs)
}

// SetConnectionOS 仅更新服务器操作系统
func (a *App) SetConnectionOS(id string, os string) error {
	return a.configManager.SetConnectionOS(id, os)
}

// ConnectSSH establishes an SSH connection
func (a *App) ConnectSSH(sessionId string, connId string) error {
	if strings.TrimSpace(sessionId) == "" || strings.TrimSpace(connId) == "" {
		return fmt.Errorf("sessionId and connId are required")
	}
	if a == nil || a.configManager == nil || a.sshManager == nil {
		return fmt.Errorf("SSH service unavailable")
	}
	conn, ok := a.configManager.GetConnectionByID(connId)
	if !ok {
		return fmt.Errorf("connection not found")
	}
	resolvedConn, err := a.configManager.ResolveConnectionRuntime(conn)
	if err != nil {
		return err
	}
	return a.sshManager.Connect(sessionId, resolvedConn)
}

func (a *App) StartLocalPortForward(sessionId string, localAddr string, remoteAddr string) (string, error) {
	connKey := a.sshManager.ConnKeyForSession(sessionId)
	if connKey == "" {
		return "", fmt.Errorf("session not found")
	}
	return a.sshManager.StartLocalPortForward(connKey, localAddr, remoteAddr)
}

func (a *App) StartRemotePortForward(sessionId string, remoteAddr string, localAddr string) (string, error) {
	connKey := a.sshManager.ConnKeyForSession(sessionId)
	if connKey == "" {
		return "", fmt.Errorf("session not found")
	}
	return a.sshManager.StartRemotePortForward(connKey, remoteAddr, localAddr)
}

func (a *App) ListPortForwards(sessionId string) ([]sshmanager.PortForwardInfo, error) {
	connKey := a.sshManager.ConnKeyForSession(sessionId)
	if connKey == "" {
		return nil, fmt.Errorf("session not found")
	}
	return a.sshManager.ListPortForwardsForSession(sessionId)
}

// portForwardBelongsToSession 校验某端口映射是否归属给定会话对应的连接, 防止仅凭全局 id 越权操作。
func (a *App) portForwardBelongsToSession(sessionId string, id string) bool {
	return a.sshManager.PortForwardBelongsToSession(sessionId, id)
}

func (a *App) StopPortForward(id string) error {
	return a.sshManager.StopPortForward(id)
}

func (a *App) StopPortForwardForSession(sessionId string, id string) error {
	if !a.portForwardBelongsToSession(sessionId, id) {
		return fmt.Errorf("port forward not found for session")
	}
	return a.sshManager.StopPortForward(id)
}

func (a *App) DeletePortForwardForSession(sessionId string, id string) error {
	if !a.portForwardBelongsToSession(sessionId, id) {
		return fmt.Errorf("port forward not found for session")
	}
	return a.sshManager.DeletePortForward(id)
}

func (a *App) RestartPortForwardForSession(sessionId string, id string) (string, error) {
	if !a.portForwardBelongsToSession(sessionId, id) {
		return "", fmt.Errorf("port forward not found for session")
	}
	return a.sshManager.RestartPortForward(id)
}

// ReconnectWithPassword 更新密码并重连（认证失败后使用）
// persist: true=保存密码, false=仅本次会话使用
func (a *App) ReconnectWithPassword(sessionId string, connId string, newPassword string, persist bool) error {
	conn, ok := a.configManager.GetConnectionByID(connId)
	if !ok {
		return fmt.Errorf("connection not found")
	}

	resolved, err := a.configManager.ResolveConnectionRuntime(conn)
	if err != nil {
		return err
	}
	resolved.Password = newPassword

	// 清理旧会话。Disconnect 会清掉「只接受本次」的临时密钥授权，
	// 但换密码重连仍是同一会话，须跨重连保留，否则主机密钥确认会二次弹出。
	tempKey, hadTempKey := a.sshManager.TempAcceptedKey(sessionId)
	a.sshManager.Disconnect(sessionId)
	if hadTempKey {
		a.sshManager.RestoreTempAcceptedKey(sessionId, tempKey)
	}

	// 重新连接
	err = a.sshManager.Connect(sessionId, resolved)
	// 重连失败且非认证失败（认证失败会再弹密码框继续重试）时清除临时密钥，
	// 与 AcceptHostKeyChange 的失败处理保持一致，避免残留导致静默绕过校验。
	if hadTempKey && err != nil && !errors.Is(err, sshmanager.ErrAuthFailed) {
		a.sshManager.ClearTempAcceptedKey(sessionId)
	}
	if err != nil || !persist {
		return err
	}

	// 仅在认证成功后持久化密码，避免将错误密码写入配置；连接成功收尾会统一触发同步。
	if conn.CredentialID != "" {
		cred, credOk := a.configManager.GetCredentialByID(conn.CredentialID)
		if credOk {
			cred.Password = newPassword
			a.configManager.SaveCredentialNoSync(cred)
		}
	} else {
		conn.Password = newPassword
		a.configManager.SaveConnection(conn, true)
	}
	return nil
}

// DisconnectSSH closes an SSH connection
func (a *App) DisconnectSSHConnection(sessionId string, terminalIds []string) {
	a.sshManager.DisconnectConnection(sessionId, terminalIds)
}

// DisconnectSSH 断开终端但保留可重连的状态。前端的重连流程（手动重连、断线自动重连、
// 工作区恢复）会先拆掉旧连接，再用同一个 sessionId 重新拨号，用户明确选择的容器引擎
// 偏好必须跨重连保留，因此这里不能回收引擎状态。永久关闭终端请使用 DisconnectAndForgetSSH。
func (a *App) DisconnectSSH(sessionId string) {
	a.sshManager.Disconnect(sessionId)
}

// DisconnectAndForgetSSH 永久关闭终端：除断开外，同时回收该 sessionId 的容器引擎
// 偏好与探测缓存，并使在途探测的令牌失效。仅用于 id 不会再被复用的路径（关闭标签页/
// 面板、清理未提交的终端）；关闭整条连接走 DisconnectSSHConnection，已经自行结束的终端
// 走 DockerOperation 的 engine.forget（只回收引擎状态）。
func (a *App) DisconnectAndForgetSSH(sessionId string) {
	a.sshManager.DisconnectAndForget(sessionId)
}

func (a *App) GetCredentials() []config.Credential {
	return a.configManager.GetCredentialsMasked()
}

func (a *App) SaveCredential(cred config.Credential) config.Credential {
	return a.configManager.SaveCredential(cred)
}

func (a *App) DeleteCredential(id string) error {
	return a.configManager.DeleteCredential(id)
}
