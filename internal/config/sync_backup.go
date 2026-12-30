package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"lumeterm/internal/aitypes"
	"sort"
	"strings"
	"time"
)

// isBackupName 识别远端备份文件（.lumin2 为旧扩展名读兼容，退役计划见 config.go legacyLumin2Prefix 注释）
func isBackupName(name string) bool {
	return strings.HasPrefix(name, "connections_backup_") && (strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".lumeterm2") || strings.HasSuffix(name, ".lumin2"))
}

func isNoBackupError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "云端没有备份文件")
}

// isUnreadableBackupContentError 备份文件已读到但内容损坏/截断（非密码错、非网络错）。
// 改密/关加密时跳过该端远端合并，避免坏文件卡死。
func isUnreadableBackupContentError(err error) bool {
	if err == nil || errors.Is(err, errRecoveryPassword) || errors.Is(err, errRecoveryPasswordResetRequired) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "LUMETERM2 Base64 无效") ||
		strings.Contains(msg, "LUMETERM2 数据长度不足") ||
		strings.Contains(msg, "缺少 LUMETERM2 前缀") ||
		strings.Contains(msg, "不支持的 LUMETERM2 版本") ||
		strings.Contains(msg, "LUMETERM2 迭代次数无效") ||
		strings.Contains(msg, "解析最新备份") && (strings.Contains(msg, "LUMETERM2") || strings.Contains(msg, "invalid") || strings.Contains(msg, "截断"))
}

// errNoRemoteBackup 云端没有任何备份文件（区别于网络/鉴权失败）。
var errNoRemoteBackup = errors.New("云端没有备份文件")

// 同步轮次「安全放弃」的两类结果：AutoSync 视为正常（结束后补跑），手动入口必须报未完成，不能当成功。
var (
	errSyncStale                = errors.New("同步期间本地数据已变更，本轮未写入，请重新同步")
	errSyncNeedsManualTombstone = errors.New("首次同步该云端且本地删除记录会删掉云端数据，请到设置中手动合并同步确认")
)

// isBenignSyncSkip 自动同步路径下可静默忽略的放弃结果。
func isBenignSyncSkip(err error) bool {
	return errors.Is(err, errSyncStale) || errors.Is(err, errSyncNeedsManualTombstone)
}

// fetchLatestBackup 从远端严格下载并解密最新备份，不回退旧文件。
func (c *ConfigManager) fetchLatestBackup(s RemoteStorage, password string) (*SyncSnapshot, error) {
	files, err := s.ListFiles()
	if err != nil {
		return nil, fmt.Errorf("读取远程目录失败：%w", err)
	}

	var backups []string
	for _, f := range files {
		if !f.IsDir && isBackupName(f.Name) {
			backups = append(backups, f.Name)
		}
	}
	if len(backups) == 0 {
		return nil, errNoRemoteBackup
	}
	sort.Sort(sort.Reverse(sort.StringSlice(backups)))

	data, err := s.ReadFile(backups[0])
	if err != nil {
		return nil, fmt.Errorf("读取最新备份 %s 失败：%w", backups[0], err)
	}
	snap, err := c.decryptAndParseSnapshot(string(data), password)
	if err != nil {
		return nil, fmt.Errorf("解析最新备份 %s 失败：%w", backups[0], err)
	}
	if snap.Connections == nil {
		return nil, fmt.Errorf("最新备份 %s 缺少连接数据", backups[0])
	}
	return snap, nil
}

func (c *ConfigManager) localAIGlobalSettingsForSync() *aitypes.AIGlobalSettings {
	// ponytail: ai_global_settings 不再同步, 返回 nil 使上传快照不含此字段
	return nil
}

// backupConnections 上传本地所有可同步数据到远端，同时清理超出 maxBackups 的旧备份。
// 加密策略（与导出一致）：设置了恢复密码则上传 LUMETERM2 .lumeterm2；否则明文 JSON 上传 .json。
func (c *ConfigManager) backupConnections(s RemoteStorage, maxBackups int) (map[string]interface{}, error) {
	// 普通备份：上传前并远端墓碑，避免本机空墓碑盖掉云端删除记录
	return c.uploadSnapshot(s, c.localSyncSnapshot(), c.GetRecoveryPassword(), maxBackups, true)
}

func (c *ConfigManager) localSyncSnapshot() *SyncSnapshot {
	store := c.loadTombstoneStore()
	// 应用水位线：清理后的旧墓碑不应再出现在上传包里
	conns := filterTombstonesNotBefore(store.Connections, store.PrunedBefore)
	creds := filterTombstonesNotBefore(store.Credentials, store.PrunedBefore)
	// 上传包用规范化连接/凭据，避免与安卓默认字段形态互相覆盖造成乒乓
	if conns == nil {
		conns = []SyncTombstone{}
	}
	if creds == nil {
		creds = []SyncTombstone{}
	}
	return &SyncSnapshot{
		Connections:              normalizeConnectionsForSync(c.GetConnections()),
		Credentials:              normalizeCredentialsForSync(c.GetCredentials()),
		QuickCommands:            c.loadRawFile(c.quickCmdFile),
		AIProviders:              c.GetAIProviderRegistry().Providers,
		AIGlobalSettings:         c.localAIGlobalSettingsForSync(),
		ProxyNodes:               c.GetAIProxyNodes(),
		DeletedConnections:       conns,
		DeletedCredentials:       creds,
		TombstonePrunedBefore:    store.PrunedBefore,
		SnapshotTime:             c.loadSnapshotTime(),
		HasCredentials:           true,
		HasQuickCommands:         true,
		HasAIProviders:           true,
		HasAIGlobalSettings:      false, // ponytail: ai_global_settings 不再同步
		HasProxyNodes:            true,
		HasDeletedConnections:    true,
		HasDeletedCredentials:    true,
		HasTombstonePrunedBefore: true,
	}
}

// uploadSnapshot 上传快照。
// mergeRemoteTombs=true：先与远端最新包做墓碑并集（防止误覆盖删除）。
// mergeRemoteTombs=false：严格按 snap 内容上传（清理删除记录必须用这个，否则清完又并回来）。
func (c *ConfigManager) uploadSnapshot(s RemoteStorage, snap *SyncSnapshot, password string, maxBackups int, mergeRemoteTombs bool) (map[string]interface{}, error) {
	if snap != nil && mergeRemoteTombs {
		if remote, err := c.fetchLatestBackup(s, password); err == nil && remote != nil {
			// 水位线取本包与远端较大值，避免把已清理的旧墓碑又并回来
			pb := snap.TombstonePrunedBefore
			if remote.TombstonePrunedBefore > pb {
				pb = remote.TombstonePrunedBefore
			}
			snap.TombstonePrunedBefore = pb
			snap.DeletedConnections = filterTombstonesNotBefore(
				pruneConnectionTombstones(
					mergeConnectionTombstones(snap.DeletedConnections, remote.DeletedConnections),
					snap.Connections,
				),
				pb,
			)
			snap.DeletedCredentials = filterTombstonesNotBefore(
				pruneCredentialTombstones(
					mergeCredentialTombstones(snap.DeletedCredentials, remote.DeletedCredentials),
					snap.Credentials,
				),
				pb,
			)
		}
	}
	if snap != nil {
		// 上传线格式稳定：规范化连接/凭据；墓碑 nil → [] 始终写出
		snap.Connections = normalizeConnectionsForSync(snap.Connections)
		snap.Credentials = normalizeCredentialsForSync(snap.Credentials)
		if snap.DeletedConnections == nil {
			snap.DeletedConnections = []SyncTombstone{}
		}
		if snap.DeletedCredentials == nil {
			snap.DeletedCredentials = []SyncTombstone{}
		}
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化同步快照失败：%w", err)
	}

	timestamp := time.Now().Format("20060102_150405.000_-0700")
	var payload []byte
	var fileName string
	if password != "" {
		encrypted, err := encryptLUMETERM2(string(data), password)
		if err != nil {
			return nil, fmt.Errorf("加密同步快照失败：%w", err)
		}
		payload = []byte(encrypted)
		fileName = fmt.Sprintf("connections_backup_%s.lumeterm2", timestamp)
	} else {
		payload = data
		fileName = fmt.Sprintf("connections_backup_%s.json", timestamp)
	}
	result := map[string]interface{}{
		"path":  fileName,
		"time":  time.Now().Format("2006-01-02 15:04:05 -0700"),
		"count": len(snap.Connections),
	}
	if err := s.WriteFile(fileName, payload); err != nil {
		return result, err
	}
	if maxBackups > 0 {
		if err := c.pruneOldBackups(s, maxBackups); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// pruneOldBackups 删除超出数量的最旧备份文件
func (c *ConfigManager) pruneOldBackups(s RemoteStorage, maxBackups int) error {
	files, err := s.ListFiles()
	if err != nil {
		return fmt.Errorf("读取备份列表失败: %w", err)
	}

	type backupEntry struct {
		name string
	}
	var backups []backupEntry
	for _, f := range files {
		if !f.IsDir && isBackupName(f.Name) {
			backups = append(backups, backupEntry{f.Name})
		}
	}
	if len(backups) <= maxBackups {
		return nil
	}
	sort.Slice(backups, func(i, j int) bool {
		return backups[i].name < backups[j].name
	})
	for i := 0; i < len(backups)-maxBackups; i++ {
		if err := s.DeleteFile(backups[i].name); err != nil {
			return fmt.Errorf("删除旧备份 %s 失败: %w", backups[i].name, err)
		}
	}
	return nil
}

// listBackupFiles 列出远端备份文件及其元信息
func (c *ConfigManager) listBackupFiles(s RemoteStorage) ([]map[string]interface{}, error) {
	files, err := s.ListFiles()
	if err != nil {
		return nil, err
	}

	var backups []map[string]interface{}
	for _, f := range files {
		if !f.IsDir && isBackupName(f.Name) {
			// 从文件名解析时间：优先新格式（带时区），fallback 旧格式（无时区用本地时间）
			timeStr := ""
			base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(f.Name, ".lumeterm2"), ".lumin2"), ".json")
			if t, err := time.Parse("connections_backup_20060102_150405.000_-0700", base); err == nil {
				timeStr = t.Local().Format("2006-01-02 15:04:05 -0700")
			} else if t, err := time.ParseInLocation("connections_backup_20060102_150405.000", base, time.Local); err == nil {
				timeStr = t.Format("2006-01-02 15:04:05 -0700")
			} else {
				timeStr = f.ModTime.In(time.Local).Format("2006-01-02 15:04:05 -0700")
			}
			backups = append(backups, map[string]interface{}{
				"name": f.Name,
				"size": f.Size,
				"time": timeStr,
			})
		}
	}

	sort.Slice(backups, func(i, j int) bool {
		return backups[i]["name"].(string) > backups[j]["name"].(string)
	})
	return backups, nil
}
