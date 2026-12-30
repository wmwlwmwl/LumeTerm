package config

import (
	"encoding/json"
	"fmt"
	"lumeterm/internal/atomicfile"
	"os"
	"strings"
	"time"
)

// loadSnapshotTime 读取本地快照时间戳
func (c *ConfigManager) loadSnapshotTime() int64 {
	data, err := os.ReadFile(c.syncTimeFile)
	if err != nil {
		return 0
	}
	var t int64
	fmt.Sscanf(string(data), "%d", &t)
	return t
}

// bumpSnapshotTime 更新本地快照时间戳为当前时间
func (c *ConfigManager) bumpSnapshotTime() int64 {
	now := time.Now().UnixMilli()
	atomicfile.Write(c.syncTimeFile, []byte(fmt.Sprintf("%d", now)), 0600)
	return now
}

// bumpSyncDataVersion 递增同步类数据的写入代次（连接/凭据/快捷命令/AI/代理/墓碑）。
// 同步流程开始时记下代次，回写前再比对：不一致说明期间本地被改过，旧快照不得覆盖。
func (c *ConfigManager) bumpSyncDataVersion() {
	c.syncDataVersion.Add(1)
}

// loadLastSyncTimeMap 读取各同步后端的上次同步时间。
// 兼容旧版纯数字文件：仅归属到当前同步模式对应后端，避免跨后端误判删除。
func (c *ConfigManager) loadLastSyncTimeMap() map[string]int64 {
	data, err := os.ReadFile(c.lastSyncFile)
	if err != nil {
		return map[string]int64{}
	}
	raw := strings.TrimSpace(string(data))
	if raw == "" {
		return map[string]int64{}
	}
	var asMap map[string]int64
	if err := json.Unmarshal([]byte(raw), &asMap); err == nil && asMap != nil {
		return asMap
	}
	// 旧版全局数字时间戳无法区分后端；直接丢弃，避免 R2 的 lastSync 污染 WebDAV 删除判定。
	// 首次同步后会改写为 {"provider": ts} 格式。
	return map[string]int64{}
}

// loadLastSyncTime 读取指定后端的上次同步时间；从未同步过该后端则返回 0。
func (c *ConfigManager) loadLastSyncTime(provider string) int64 {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return 0
	}
	return c.loadLastSyncTimeMap()[provider]
}

// loadLastSyncTimeMin 取多个后端中最小的上次同步时间；任一为 0 则返回 0（更保守，少误删）。
func (c *ConfigManager) loadLastSyncTimeMin(providers ...string) int64 {
	if len(providers) == 0 {
		return 0
	}
	m := c.loadLastSyncTimeMap()
	var min int64
	for i, p := range providers {
		p = strings.TrimSpace(p)
		t := m[p]
		if t <= 0 {
			return 0
		}
		if i == 0 || t < min {
			min = t
		}
	}
	return min
}

// loadLastSyncTimeMax 取所有已记录后端中最大的上次同步时间，供 UI 展示。
func (c *ConfigManager) loadLastSyncTimeMax() int64 {
	m := c.loadLastSyncTimeMap()
	var max int64
	for _, t := range m {
		if t > max {
			max = t
		}
	}
	return max
}

// saveLastSyncTime 保存指定后端的上次同步时间戳。
func (c *ConfigManager) saveLastSyncTime(provider string, t int64) {
	provider = strings.TrimSpace(provider)
	if provider == "" || t <= 0 {
		return
	}
	m := c.loadLastSyncTimeMap()
	m[provider] = t
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	atomicfile.Write(c.lastSyncFile, data, 0600)
}

// saveLastSyncTimes 批量写入多个后端的同一同步完成时间。
func (c *ConfigManager) saveLastSyncTimes(providers []string, t int64) {
	if t <= 0 || len(providers) == 0 {
		return
	}
	m := c.loadLastSyncTimeMap()
	changed := false
	for _, p := range providers {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		m[p] = t
		changed = true
	}
	if !changed {
		return
	}
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	atomicfile.Write(c.lastSyncFile, data, 0600)
}

// GetSyncMode 获取自动同步模式：webdav / r2 / ftp / sftp / all
func (c *ConfigManager) GetSyncMode() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(c.syncModeFile)
	if err != nil {
		return "webdav"
	}
	var mode string
	if json.Unmarshal(data, &mode) != nil {
		return "webdav"
	}
	if normalized, ok := normalizeSyncMode(mode); ok {
		return normalized
	}
	return "webdav"
}

// SetSyncMode 设置自动同步模式
func (c *ConfigManager) SetSyncMode(mode string) error {
	mode, ok := normalizeSyncMode(mode)
	if !ok {
		return fmt.Errorf("invalid sync mode: %q", mode)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	data, _ := json.Marshal(mode)
	return atomicfile.Write(c.syncModeFile, data, 0600)
}

func normalizeSyncMode(mode string) (string, bool) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "webdav", "r2", "ftp", "sftp", "all":
		return mode, true
	default:
		return mode, false
	}
}

func (c *ConfigManager) GetAutoSyncEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(c.autoSyncEnabledFile)
	if err != nil {
		return false
	}
	var enabled bool
	if json.Unmarshal(data, &enabled) != nil {
		return false
	}
	return enabled
}

func (c *ConfigManager) SetAutoSyncEnabled(enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, _ := json.Marshal(enabled)
	return atomicfile.Write(c.autoSyncEnabledFile, data, 0600)
}

// GetRecoveryPassword 获取恢复密码（明文，供前端回显"已设置"状态）；未设置返回空串。
func (c *ConfigManager) GetRecoveryPassword() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(c.recoveryPasswordFile)
	if err != nil {
		return ""
	}
	return c.decrypt(string(data))
}

func normalizeRecoveryPassword(password string) string {
	if strings.TrimSpace(password) == "" {
		return ""
	}
	return password
}

// SetRecoveryPassword 设置恢复密码；空串或纯空白则清除。
// 密码用主密钥加密后原子写入。
func (c *ConfigManager) SetRecoveryPassword(password string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	password = normalizeRecoveryPassword(password)
	if password == "" {
		if err := os.Remove(c.recoveryPasswordFile); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清除恢复密码失败: %w", err)
		}
		return nil
	}
	enc, err := c.encrypt(password)
	if err != nil {
		return fmt.Errorf("加密恢复密码失败: %w", err)
	}
	return atomicfile.Write(c.recoveryPasswordFile, []byte(enc), 0600)
}
