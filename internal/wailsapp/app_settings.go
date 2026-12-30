package wailsapp

import (
	"encoding/json"
	"fmt"
	"lumeterm/internal/ping"
	"path/filepath"
	goruntime "runtime"
	"strings"
)

// GetQuickCommands 获取快捷命令列表
func (a *App) GetQuickCommands() string {
	return a.configManager.GetQuickCommands()
}

// SaveQuickCommands 保存快捷命令列表
func (a *App) SaveQuickCommands(jsonStr string) error {
	return a.configManager.SaveQuickCommands(jsonStr)
}

// SaveQuickCommandsLocal 保存快捷命令列表到本地，不触发云端同步
func (a *App) SaveQuickCommandsLocal(jsonStr string) error {
	return a.configManager.SaveQuickCommandsLocal(jsonStr)
}

func (a *App) GetRememberWorkspace() bool {
	return a.configManager.GetRememberWorkspace()
}

func (a *App) SetRememberWorkspace(enabled bool) error {
	return a.configManager.SetRememberWorkspace(enabled)
}

func (a *App) GetWorkspacePersistenceLevel() string {
	return a.configManager.GetWorkspacePersistenceLevel()
}

func (a *App) SetWorkspacePersistenceLevel(level string) error {
	return a.configManager.SetWorkspacePersistenceLevel(level)
}

func (a *App) SupportsWebviewGpuDisable() bool {
	return goruntime.GOOS == "windows"
}

func (a *App) GetWebviewGpuDisabled() bool {
	if !a.SupportsWebviewGpuDisable() || a.configManager == nil {
		return false
	}
	return a.configManager.GetWebviewGpuDisabled()
}

func (a *App) SetWebviewGpuDisabled(enabled bool) error {
	if !a.SupportsWebviewGpuDisable() || a.configManager == nil {
		return fmt.Errorf("current platform does not support disabling webview gpu acceleration")
	}
	return a.configManager.SetWebviewGpuDisabled(enabled)
}

// GetTasksDir 返回当前 AI 对话存储目录（自定义路径或默认 configDir/tasks）
func (a *App) GetTasksDir() string {
	if a == nil || a.configManager == nil {
		return ""
	}
	tasksDir := a.configManager.GetTasksDir()
	if tasksDir != "" {
		return tasksDir
	}
	return filepath.Join(a.configManager.GetConfigDir(), "tasks")
}

// IsCustomTasksDir 返回是否使用了自定义 AI 对话存储目录
func (a *App) IsCustomTasksDir() bool {
	if a == nil || a.configManager == nil {
		return false
	}
	tasksDir := a.configManager.GetTasksDir()
	if tasksDir == "" {
		return false
	}
	// 存储路径与默认路径相同时不算自定义
	defaultDir := filepath.Join(a.configManager.GetConfigDir(), "tasks")
	absTasks, err1 := filepath.Abs(tasksDir)
	absDefault, err2 := filepath.Abs(defaultDir)
	if err1 != nil || err2 != nil {
		return true // 无法比较时按自定义处理
	}
	return absTasks != absDefault
}

// SelectTasksDirectory 弹出目录选择对话框，返回用户选择的目录路径
func (a *App) SelectTasksDirectory() (string, error) {
	return openDirectoryDialog("选择 AI 对话存储目录", "")
}

// MigrateAITasksDir 将 AI 对话数据迁移到目标目录
func (a *App) MigrateAITasksDir(targetDir string) error {
	if a == nil || a.configManager == nil {
		return fmt.Errorf("config manager unavailable")
	}
	return a.configManager.MigrateAITasksDir(targetDir)
}

// ResetTasksDir 重置为默认目录（迁移数据后清除自定义路径设置）
func (a *App) ResetTasksDir() error {
	if a == nil || a.configManager == nil {
		return fmt.Errorf("config manager unavailable")
	}
	defaultDir := filepath.Join(a.configManager.GetConfigDir(), "tasks")
	if err := a.configManager.MigrateAITasksDir(defaultDir); err != nil {
		return err
	}
	// 迁移成功后清除自定义路径，使其回到默认
	return a.configManager.SetTasksDir("")
}

func (a *App) GetLiveWorkspaceState() string {
	if a == nil {
		return ""
	}
	a.liveWorkspaceStateMu.RLock()
	defer a.liveWorkspaceStateMu.RUnlock()
	return a.liveWorkspaceState
}

func (a *App) SetLiveWorkspaceState(jsonStr string) error {
	if a == nil {
		return nil
	}
	trimmed := strings.TrimSpace(jsonStr)
	if trimmed != "" && !json.Valid([]byte(trimmed)) {
		return fmt.Errorf("invalid live workspace state")
	}
	a.liveWorkspaceStateMu.Lock()
	a.liveWorkspaceState = trimmed
	a.liveWorkspaceStateMu.Unlock()
	return nil
}

func (a *App) GetWorkspaceState() string {
	if liveState := a.GetLiveWorkspaceState(); liveState != "" {
		return liveState
	}
	if a == nil || a.configManager == nil {
		return ""
	}
	return a.configManager.GetWorkspaceState()
}

func (a *App) SaveWorkspaceState(jsonStr string) error {
	err := a.configManager.SaveWorkspaceState(jsonStr)
	return err
}

func (a *App) GetWorkspaceSessionState(serverId string) string {
	return a.configManager.GetWorkspaceSessionState(serverId)
}

func (a *App) SaveWorkspaceSessionState(serverId string, jsonStr string) error {
	err := a.configManager.SaveWorkspaceSessionState(serverId, jsonStr)
	return err
}

func (a *App) ClearWorkspaceState() error {
	err := a.configManager.ClearWorkspaceState()
	return err
}

// GetParamHistory 获取参数历史
func (a *App) GetParamHistory() string {
	return a.configManager.GetParamHistory()
}

// SaveParamHistory 保存参数历史
func (a *App) SaveParamHistory(jsonStr string) error {
	return a.configManager.SaveParamHistory(jsonStr)
}

// GetCommandHistory 获取指定会话的命令历史
func (a *App) GetCommandHistory(sessionId string) string {
	return a.configManager.GetCommandHistory(sessionId)
}

// SaveCommandHistory 保存指定会话的命令历史
func (a *App) SaveCommandHistory(sessionId, jsonStr string) error {
	return a.configManager.SaveCommandHistory(sessionId, jsonStr)
}

// GetGlobalCommandHistory 获取全局命令历史
func (a *App) GetGlobalCommandHistory() string {
	return a.configManager.GetGlobalCommandHistory()
}

// SaveGlobalCommandHistory 保存全局命令历史
func (a *App) SaveGlobalCommandHistory(jsonStr string) error {
	return a.configManager.SaveGlobalCommandHistory(jsonStr)
}

// PingServer pings a server. mode 为延迟检测方式：auto / banner / tcp（见 ping.go normalizePingMode）。
func (a *App) PingServer(connId string, mode string) map[string]interface{} {
	conn, ok := a.configManager.GetConnectionByID(connId)
	if !ok {
		return map[string]interface{}{
			"online":  false,
			"latency": 0,
		}
	}
	resolvedConn, err := a.configManager.ResolveConnectionProxy(conn)
	if err != nil {
		return map[string]interface{}{
			"online":  false,
			"latency": 0,
		}
	}
	return ping.PingServer(resolvedConn, mode)
}
