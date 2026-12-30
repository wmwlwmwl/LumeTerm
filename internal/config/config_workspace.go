package config

import (
	"encoding/json"
	"fmt"
	"lumeterm/internal/atomicfile"
	"os"
	"path/filepath"
	"strings"
)

// GetQuickCommands 读取快捷命令列表
func (c *ConfigManager) GetQuickCommands() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(c.quickCmdFile)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// SaveQuickCommands 保存快捷命令列表（JSON 字符串），触发云端同步
func (c *ConfigManager) SaveQuickCommands(jsonStr string) error {
	if !json.Valid([]byte(strings.TrimSpace(jsonStr))) {
		return fmt.Errorf("invalid quick commands JSON")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	err := atomicfile.Write(c.quickCmdFile, []byte(jsonStr), 0600)
	if err == nil {
		c.bumpSyncDataVersion()
		c.bumpSnapshotTime()
		go c.AutoSync()
	}
	return err
}

// SaveQuickCommandsLocal 保存快捷命令列表到本地，不触发云端同步
func (c *ConfigManager) SaveQuickCommandsLocal(jsonStr string) error {
	if !json.Valid([]byte(strings.TrimSpace(jsonStr))) {
		return fmt.Errorf("invalid quick commands JSON")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := atomicfile.Write(c.quickCmdFile, []byte(jsonStr), 0600); err != nil {
		return err
	}
	c.bumpSyncDataVersion()
	return nil
}

// GetParamHistory 读取参数历史
func (c *ConfigManager) GetParamHistory() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(c.paramHistFile)
	if err != nil {
		return "{}"
	}
	return string(data)
}

// SaveParamHistory 保存参数历史
func (c *ConfigManager) SaveParamHistory(jsonStr string) error {
	if !json.Valid([]byte(strings.TrimSpace(jsonStr))) {
		return fmt.Errorf("invalid parameter history JSON")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return atomicfile.Write(c.paramHistFile, []byte(jsonStr), 0600)
}

func normalizeWorkspacePersistenceLevel(level string) string {
	if strings.TrimSpace(level) == "session" {
		return "session"
	}
	return "program"
}

func (c *ConfigManager) getWorkspacePrefsLocked() WorkspacePrefs {
	prefs := WorkspacePrefs{WorkspacePersistenceLevel: "program"}
	data, err := os.ReadFile(c.workspacePrefsFile)
	if err != nil {
		return prefs
	}
	var enabled bool
	if err := json.Unmarshal(data, &enabled); err == nil {
		prefs.RememberWorkspace = enabled
		return prefs
	}
	var payload WorkspacePrefs
	if err := json.Unmarshal(data, &payload); err == nil {
		prefs.RememberWorkspace = payload.RememberWorkspace
		prefs.WorkspacePersistenceLevel = normalizeWorkspacePersistenceLevel(payload.WorkspacePersistenceLevel)
		return prefs
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err == nil {
		if enabledValue, ok := raw["rememberWorkspace"].(bool); ok {
			prefs.RememberWorkspace = enabledValue
		}
		if levelValue, ok := raw["workspacePersistenceLevel"].(string); ok {
			prefs.WorkspacePersistenceLevel = normalizeWorkspacePersistenceLevel(levelValue)
		}
	}
	return prefs
}

func (c *ConfigManager) saveWorkspacePrefsLocked(prefs WorkspacePrefs) error {
	prefs.WorkspacePersistenceLevel = normalizeWorkspacePersistenceLevel(prefs.WorkspacePersistenceLevel)
	data, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	return atomicfile.Write(c.workspacePrefsFile, data, 0600)
}

func (c *ConfigManager) getWorkspaceSessionStatesLocked() map[string]json.RawMessage {
	data, err := os.ReadFile(c.workspaceSessionStateFile)
	if err != nil {
		return map[string]json.RawMessage{}
	}
	var states map[string]json.RawMessage
	if err := json.Unmarshal(data, &states); err != nil || states == nil {
		return map[string]json.RawMessage{}
	}
	return states
}

func (c *ConfigManager) saveWorkspaceSessionStatesLocked(states map[string]json.RawMessage) error {
	if len(states) == 0 {
		if err := os.Remove(c.workspaceSessionStateFile); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(states, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(c.workspaceSessionStateFile, data, 0600)
}

func (c *ConfigManager) deleteWorkspaceSessionStateLocked(serverId string) error {
	serverId = strings.TrimSpace(serverId)
	if serverId == "" {
		return nil
	}
	states := c.getWorkspaceSessionStatesLocked()
	if len(states) == 0 {
		return nil
	}
	if _, ok := states[serverId]; !ok {
		return nil
	}
	delete(states, serverId)
	return c.saveWorkspaceSessionStatesLocked(states)
}

func (c *ConfigManager) getPortForwardsLocked() map[string][]PersistedPortForward {
	data, err := os.ReadFile(c.portForwardsFile)
	if err != nil {
		return map[string][]PersistedPortForward{}
	}
	var states map[string][]PersistedPortForward
	if err := json.Unmarshal(data, &states); err != nil || states == nil {
		return map[string][]PersistedPortForward{}
	}
	return states
}

func (c *ConfigManager) savePortForwardsLocked(states map[string][]PersistedPortForward) error {
	cleaned := make(map[string][]PersistedPortForward, len(states))
	for serverId, list := range states {
		if strings.TrimSpace(serverId) == "" || len(list) == 0 {
			continue
		}
		cleaned[serverId] = list
	}
	if len(cleaned) == 0 {
		if err := os.Remove(c.portForwardsFile); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(cleaned, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(c.portForwardsFile, data, 0600)
}

func (c *ConfigManager) GetPortForwards(serverId string) []PersistedPortForward {
	c.mu.RLock()
	defer c.mu.RUnlock()
	states := c.getPortForwardsLocked()
	list, ok := states[strings.TrimSpace(serverId)]
	if !ok {
		return []PersistedPortForward{}
	}
	result := make([]PersistedPortForward, len(list))
	copy(result, list)
	return result
}

func (c *ConfigManager) SavePortForwards(serverId string, list []PersistedPortForward) error {
	serverId = strings.TrimSpace(serverId)
	if serverId == "" {
		return fmt.Errorf("missing serverId")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	states := c.getPortForwardsLocked()
	if len(list) == 0 {
		delete(states, serverId)
	} else {
		states[serverId] = list
	}
	if err := c.savePortForwardsLocked(states); err != nil {
		return err
	}
	c.bumpSnapshotTime()
	return nil
}

func (c *ConfigManager) deletePortForwardsLocked(serverId string) error {
	serverId = strings.TrimSpace(serverId)
	if serverId == "" {
		return nil
	}
	states := c.getPortForwardsLocked()
	if _, ok := states[serverId]; !ok {
		return nil
	}
	delete(states, serverId)
	return c.savePortForwardsLocked(states)
}

func (c *ConfigManager) GetRememberWorkspace() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getWorkspacePrefsLocked().RememberWorkspace
}

func (c *ConfigManager) GetWorkspacePersistenceLevel() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getWorkspacePrefsLocked().WorkspacePersistenceLevel
}

func (c *ConfigManager) SetRememberWorkspace(enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefs := c.getWorkspacePrefsLocked()
	prefs.RememberWorkspace = enabled
	if err := c.saveWorkspacePrefsLocked(prefs); err != nil {
		return err
	}
	if !enabled {
		if err := os.Remove(c.workspaceStateFile); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.Remove(c.workspaceSessionStateFile); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (c *ConfigManager) SetWorkspacePersistenceLevel(level string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefs := c.getWorkspacePrefsLocked()
	prefs.WorkspacePersistenceLevel = normalizeWorkspacePersistenceLevel(level)
	return c.saveWorkspacePrefsLocked(prefs)
}

func (c *ConfigManager) GetWorkspaceState() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(c.workspaceStateFile)
	if err != nil {
		return ""
	}
	return string(data)
}

func (c *ConfigManager) SaveWorkspaceState(jsonStr string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	trimmed := strings.TrimSpace(jsonStr)
	if trimmed == "" {
		if err := os.Remove(c.workspaceStateFile); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if !json.Valid([]byte(trimmed)) {
		return fmt.Errorf("invalid workspace state")
	}
	return atomicfile.Write(c.workspaceStateFile, []byte(trimmed), 0600)
}

func (c *ConfigManager) GetWorkspaceSessionState(serverId string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	states := c.getWorkspaceSessionStatesLocked()
	raw, ok := states[strings.TrimSpace(serverId)]
	if !ok {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (c *ConfigManager) SaveWorkspaceSessionState(serverId string, jsonStr string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	serverId = strings.TrimSpace(serverId)
	if serverId == "" {
		return fmt.Errorf("missing serverId")
	}
	trimmed := strings.TrimSpace(jsonStr)
	if trimmed == "" {
		return c.deleteWorkspaceSessionStateLocked(serverId)
	}
	if !json.Valid([]byte(trimmed)) {
		return fmt.Errorf("invalid workspace session state")
	}
	states := c.getWorkspaceSessionStatesLocked()
	states[serverId] = json.RawMessage(trimmed)
	return c.saveWorkspaceSessionStatesLocked(states)
}

func (c *ConfigManager) ClearWorkspaceState() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.Remove(c.workspaceStateFile); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// historyFileName 把会话 id 规整为历史文件名（不含扩展名），同时防止路径穿越。
//
// 不能用 filepath.Base：它在 Linux 上会把 "local_/bin/bash" 裁成 "bash"，
// 丢掉 local_/serial_ 前缀，导致 CleanupOrphanedHistory 把它当孤儿删掉
// （本地/串口终端的历史在每次启动后被清空，重启即丢失）。Windows 的 shell
// 名（pwsh.exe / wsl://Ubuntu）不含路径分隔符，filepath.Base 不会改它们，
// 这正是 PowerShell/WSL 正常、Linux bash 丢失的根因。
//
// 这里直接把所有平台上的路径分隔符与路径相关字符（/ \ :）统一替换为下划线：
// 替换后不再含任何分隔符，天然杜绝路径穿越（"../../etc/passwd" 也会被改成
// 形如 "______etc_passwd" 的扁平名字），同时完整保留 local_/serial_ 前缀契约，
// 使清理孤儿逻辑能正确豁免本地/串口终端历史。
// 对既有 id（SSH 连接的 hex ID、Windows shell 名等不含分隔符的 id）结果不变，
// 向后兼容。
func historyFileName(id string) string {
	if id == "" {
		return ""
	}
	return strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(id)
}

// GetCommandHistory 读取指定会话的命令历史
func (c *ConfigManager) GetCommandHistory(sessionId string) string {
	// 防止路径穿越：保留 local_/serial_ 前缀（见 historyFileName）
	sessionId = historyFileName(sessionId)
	path := filepath.Join(c.historyDir, sessionId+".json")
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// SaveCommandHistory 保存指定会话的命令历史
func (c *ConfigManager) SaveCommandHistory(sessionId, jsonStr string) error {
	// 防止路径穿越：保留 local_/serial_ 前缀（见 historyFileName）
	sessionId = historyFileName(sessionId)
	if strings.TrimSpace(sessionId) == "" {
		return fmt.Errorf("missing sessionId")
	}
	if !json.Valid([]byte(strings.TrimSpace(jsonStr))) {
		return fmt.Errorf("invalid command history JSON")
	}
	path := filepath.Join(c.historyDir, sessionId+".json")
	c.mu.Lock()
	defer c.mu.Unlock()
	return atomicfile.Write(path, []byte(jsonStr), 0600)
}

// GetGlobalCommandHistory 读取全局命令历史
func (c *ConfigManager) GetGlobalCommandHistory() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(c.globalHistFile)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// SaveGlobalCommandHistory 保存全局命令历史
func (c *ConfigManager) SaveGlobalCommandHistory(jsonStr string) error {
	if !json.Valid([]byte(strings.TrimSpace(jsonStr))) {
		return fmt.Errorf("invalid global command history JSON")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return atomicfile.Write(c.globalHistFile, []byte(jsonStr), 0600)
}

// CleanupOrphanedHistory 清理已不存在的连接的历史文件
func (c *ConfigManager) CleanupOrphanedHistory() {
	// 安全阀：historyDir 必须是独立子目录。测试/误配若指向 configDir，
	// 会把 sync_tombstones.json 等配置文件当成「孤儿历史」删掉。
	if c == nil || c.historyDir == "" || c.configDir == "" || filepath.Clean(c.historyDir) == filepath.Clean(c.configDir) {
		return
	}
	conns := c.GetConnections()
	active := make(map[string]bool)
	for _, conn := range conns {
		active[conn.ID] = true
	}

	entries, err := os.ReadDir(c.historyDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		// 跳过 global.json
		if e.Name() == "global.json" {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if strings.HasPrefix(id, "local_") || strings.HasPrefix(id, "serial_") {
			continue
		}
		if !active[id] {
			path := filepath.Join(c.historyDir, e.Name())
			os.Remove(path)
		}
	}
}
