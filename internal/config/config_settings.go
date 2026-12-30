package config

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"lumeterm/internal/atomicfile"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func sanitizeChmodDialogMode(mode string) string {
	filtered := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '7' {
			return r
		}
		return -1
	}, strings.TrimSpace(mode))
	if len(filtered) == 4 && filtered[0] == '0' {
		filtered = filtered[1:]
	}
	if len(filtered) != 3 {
		return ""
	}
	return filtered
}

const (
	defaultTransferMaxPacketKiB       = 128
	defaultTransferMaxRequestsPerFile = 16
	minTransferMaxPacketKiB           = 32
	maxTransferMaxPacketKiB           = 512
	minTransferMaxRequestsPerFile     = 1
	maxTransferMaxRequestsPerFile     = 1024
)

func clampIntSetting(value int, minValue int, maxValue int, fallback int) int {
	if value <= 0 {
		return fallback
	}
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func normalizeTransferTuningSettings(settings TransferTuningSettings) TransferTuningSettings {
	normalized := settings
	normalized.MaxPacketKiB = clampIntSetting(settings.MaxPacketKiB, minTransferMaxPacketKiB, maxTransferMaxPacketKiB, defaultTransferMaxPacketKiB)
	normalized.MaxRequestsPerFile = clampIntSetting(settings.MaxRequestsPerFile, minTransferMaxRequestsPerFile, maxTransferMaxRequestsPerFile, defaultTransferMaxRequestsPerFile)
	if !settings.Configured {
		normalized.ConcurrentWrites = true
		normalized.ApplyToSharedClient = true
	}
	return normalized
}

func normalizeFileManagerSmartUncompressConflictStrategy(value string) string {
	switch strings.TrimSpace(value) {
	case "overwrite":
		return "overwrite"
	case "prompt":
		return "prompt"
	default:
		return "auto_rename"
	}
}

// NormalizeFileManagerSmartUncompressConflictStrategy 导出包装器
func NormalizeFileManagerSmartUncompressConflictStrategy(value string) string {
	return normalizeFileManagerSmartUncompressConflictStrategy(value)
}

func (c *ConfigManager) getFileManagerSettingsLocked() FileManagerSettings {
	data, err := os.ReadFile(c.fileManagerSettingsFile)
	if err != nil {
		return FileManagerSettings{}
	}
	var settings FileManagerSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		log.Printf("[getFileManagerSettingsLocked] json.Unmarshal failed: %v", err)
		return FileManagerSettings{}
	}
	settings.ChmodDialog.Mode = sanitizeChmodDialogMode(settings.ChmodDialog.Mode)
	settings.SmartUncompressConflictStrategy = normalizeFileManagerSmartUncompressConflictStrategy(settings.SmartUncompressConflictStrategy)
	settings.MaxEditSizeMB = normalizeFileManagerMaxEditSizeMB(settings.MaxEditSizeMB)
	settings.TransferTuning = normalizeTransferTuningSettings(settings.TransferTuning)
	return settings
}

func (c *ConfigManager) saveFileManagerSettingsLocked(settings FileManagerSettings) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal file manager settings: %w", err)
	}
	return atomicfile.Write(c.fileManagerSettingsFile, data, 0600)
}

func (c *ConfigManager) getAppSettingsLocked() AppSettings {
	data, err := os.ReadFile(c.appSettingsFile)
	if err != nil {
		return AppSettings{}
	}
	var settings AppSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		log.Printf("[getAppSettingsLocked] json.Unmarshal failed: %v", err)
		return AppSettings{}
	}
	return settings
}

func (c *ConfigManager) saveAppSettingsLocked(settings AppSettings) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal app settings: %w", err)
	}
	return atomicfile.Write(c.appSettingsFile, data, 0600)
}

func (c *ConfigManager) GetWebviewGpuDisabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getAppSettingsLocked().WebviewGpuDisabled
}

func (c *ConfigManager) SetWebviewGpuDisabled(enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	settings := c.getAppSettingsLocked()
	settings.WebviewGpuDisabled = enabled
	return c.saveAppSettingsLocked(settings)
}

func (c *ConfigManager) GetTasksDir() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return strings.TrimSpace(c.getAppSettingsLocked().TasksDir)
}

func (c *ConfigManager) SetTasksDir(dir string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	appSettings := c.getAppSettingsLocked()
	appSettings.TasksDir = strings.TrimSpace(dir)
	return c.saveAppSettingsLocked(appSettings)
}

// MigrateAITasksDir 将 AI 对话数据从当前目录迁移到目标目录。
// 成功后更新 TasksDir 设置并删除旧目录数据。
func (c *ConfigManager) MigrateAITasksDir(targetDir string) error {
	targetDir = strings.TrimSpace(targetDir)
	if targetDir == "" {
		return fmt.Errorf("目标目录不能为空")
	}
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		return fmt.Errorf("无法解析目标路径: %w", err)
	}
	// 获取当前 tasks 目录（自定义路径或默认 configDir/tasks）
	currentTasksDir := c.GetTasksDir()
	var sourceDir string
	if currentTasksDir != "" {
		sourceDir = currentTasksDir
	} else {
		sourceDir = filepath.Join(c.configDir, "tasks")
	}
	absSource, err := filepath.Abs(sourceDir)
	if err != nil {
		return fmt.Errorf("无法解析当前路径: %w", err)
	}
	if samePath(absTarget, absSource) {
		return fmt.Errorf("目标目录与当前目录相同")
	}
	// 目标若位于源目录内，Walk 会不断把刚复制出的目标再次当成源内容，
	// 最终形成递归目录树；而后续 RemoveAll(sourceDir) 也会把目标一起删除。
	if isPathWithin(absTarget, absSource) {
		return fmt.Errorf("目标目录不能位于当前目录内部")
	}
	// 确保目标目录存在
	if err := os.MkdirAll(absTarget, 0755); err != nil {
		return fmt.Errorf("无法创建目标目录: %w", err)
	}
	// 目标目录必须为空或仅含隐藏文件, 避免覆盖已有数据
	entries, err := os.ReadDir(absTarget)
	if err != nil {
		return fmt.Errorf("无法读取目标目录: %w", err)
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			return fmt.Errorf("目标目录不为空, 请选择一个空目录")
		}
	}
	// 源目录不存在或为空时直接切换路径
	sourceEntries, err := os.ReadDir(absSource)
	if err != nil || len(sourceEntries) == 0 {
		return c.SetTasksDir(absTarget)
	}
	// 复制全部内容
	if err := copyDir(absSource, absTarget); err != nil {
		return fmt.Errorf("迁移失败: %w", err)
	}
	// 验证: 对比新旧目录条目数一致
	newEntries, err := os.ReadDir(absTarget)
	if err != nil {
		return fmt.Errorf("迁移后验证失败: %w", err)
	}
	if len(newEntries) != len(sourceEntries) {
		return fmt.Errorf("迁移后验证失败: 文件数量不一致 (%d → %d)", len(sourceEntries), len(newEntries))
	}
	// 更新设置
	if err := c.SetTasksDir(absTarget); err != nil {
		return err
	}
	// 删除旧目录数据, 失败仅记录不阻断（数据已在新目录）
	if err := os.RemoveAll(absSource); err != nil {
		log.Printf("[MigrateAITasksDir] 清理旧目录失败: %v (数据已迁移到 %s)", err, absTarget)
	}
	return nil
}

func samePath(a, b string) bool {
	rel, err := filepath.Rel(a, b)
	return err == nil && rel == "."
}

func isPathWithin(path, parent string) bool {
	rel, err := filepath.Rel(parent, path)
	if err != nil || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func copyDir(source, target string) error {
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		targetPath := filepath.Join(target, rel)
		if info.IsDir() {
			return os.MkdirAll(targetPath, info.Mode())
		}
		return copyFile(path, targetPath, info.Mode())
	})
}

func copyFile(source, target string, mode os.FileMode) error {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer dst.Close()
	_, err = io.Copy(dst, src)
	return err
}

func (c *ConfigManager) GetChmodDialogSettings() map[string]interface{} {
	c.mu.RLock()
	defer c.mu.RUnlock()
	settings := c.getFileManagerSettingsLocked()
	return map[string]interface{}{
		"mode":                  settings.ChmodDialog.Mode,
		"includeSubdirectories": settings.ChmodDialog.IncludeSubdirectories,
		"autoApplyLastSettings": settings.ChmodDialog.AutoApplyLastSettings,
	}
}

func (c *ConfigManager) GetFileManagerSettings() map[string]interface{} {
	c.mu.RLock()
	defer c.mu.RUnlock()
	settings := c.getFileManagerSettingsLocked()
	return map[string]interface{}{
		"doubleClickUncompressArchive":    settings.DoubleClickUncompressArchive,
		"smartUncompressConflictStrategy": settings.SmartUncompressConflictStrategy,
		"autoRefreshDisabled":             settings.AutoRefreshDisabled,
		"maxEditSizeMB":                   settings.MaxEditSizeMB,
		"transferMaxPacketKiB":            settings.TransferTuning.MaxPacketKiB,
		"transferMaxRequestsPerFile":      settings.TransferTuning.MaxRequestsPerFile,
		"transferConcurrentWrites":        settings.TransferTuning.ConcurrentWrites,
		"transferApplyToSharedClient":     settings.TransferTuning.ApplyToSharedClient,
	}
}

func (c *ConfigManager) GetTransferTuningSettings() TransferTuningSettings {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getFileManagerSettingsLocked().TransferTuning
}

func (c *ConfigManager) SaveTransferTuningSettings(maxPacketKiB int, maxRequestsPerFile int, concurrentWrites bool, applyToSharedClient bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	settings := c.getFileManagerSettingsLocked()
	settings.TransferTuning = normalizeTransferTuningSettings(TransferTuningSettings{
		MaxPacketKiB:        maxPacketKiB,
		MaxRequestsPerFile:  maxRequestsPerFile,
		ConcurrentWrites:    concurrentWrites,
		ApplyToSharedClient: applyToSharedClient,
		Configured:          true,
	})
	err := c.saveFileManagerSettingsLocked(settings)
	if err == nil {
		c.bumpSnapshotTime()
		go c.AutoSync()
	}
	return err
}

func (c *ConfigManager) SaveChmodDialogSettings(mode string, includeSubdirectories bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	sanitizedMode := sanitizeChmodDialogMode(mode)
	if sanitizedMode == "" {
		sanitizedMode = "644"
	}
	settings := c.getFileManagerSettingsLocked()
	settings.ChmodDialog.Mode = sanitizedMode
	settings.ChmodDialog.IncludeSubdirectories = includeSubdirectories
	settings.ChmodDialog.LastModified = time.Now().UnixMilli()
	err := c.saveFileManagerSettingsLocked(settings)
	if err == nil {
		c.bumpSnapshotTime()
		go c.AutoSync()
	}
	return err
}

func (c *ConfigManager) SetChmodAutoApplyLastSettings(enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	settings := c.getFileManagerSettingsLocked()
	settings.ChmodDialog.AutoApplyLastSettings = enabled
	settings.ChmodDialog.LastModified = time.Now().UnixMilli()
	err := c.saveFileManagerSettingsLocked(settings)
	if err == nil {
		c.bumpSnapshotTime()
		go c.AutoSync()
	}
	return err
}

func (c *ConfigManager) SetFileManagerDoubleClickUncompressArchive(enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	settings := c.getFileManagerSettingsLocked()
	settings.DoubleClickUncompressArchive = enabled
	err := c.saveFileManagerSettingsLocked(settings)
	if err == nil {
		c.bumpSnapshotTime()
		go c.AutoSync()
	}
	return err
}

func (c *ConfigManager) SetFileManagerAutoRefreshDisabled(disabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	settings := c.getFileManagerSettingsLocked()
	settings.AutoRefreshDisabled = disabled
	err := c.saveFileManagerSettingsLocked(settings)
	if err == nil {
		c.bumpSnapshotTime()
		go c.AutoSync()
	}
	return err
}

func (c *ConfigManager) SetFileManagerSmartUncompressConflictStrategy(strategy string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	settings := c.getFileManagerSettingsLocked()
	settings.SmartUncompressConflictStrategy = normalizeFileManagerSmartUncompressConflictStrategy(strategy)
	err := c.saveFileManagerSettingsLocked(settings)
	if err == nil {
		c.bumpSnapshotTime()
		go c.AutoSync()
	}
	return err
}

// SetFileManagerMaxEditSize 设置文件编辑大小上限（MB），自动归一化到 [1, 50]。
func (c *ConfigManager) SetFileManagerMaxEditSize(mb int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	settings := c.getFileManagerSettingsLocked()
	settings.MaxEditSizeMB = normalizeFileManagerMaxEditSizeMB(mb)
	err := c.saveFileManagerSettingsLocked(settings)
	if err == nil {
		c.bumpSnapshotTime()
		go c.AutoSync()
	}
	return err
}

// GetFileManagerMaxEditSizeBytes 返回当前编辑大小上限（字节），供 external_edit 校验使用。
func (c *ConfigManager) GetFileManagerMaxEditSizeBytes() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	mb := normalizeFileManagerMaxEditSizeMB(c.getFileManagerSettingsLocked().MaxEditSizeMB)
	return int64(mb) * 1024 * 1024
}
