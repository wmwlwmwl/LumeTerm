package wailsapp

import (
	"encoding/json"
	"fmt"
	ai "lumeterm/internal/ai"
	"lumeterm/internal/config"
	"strconv"
	"strings"
)

// WebDAV Methods
func (a *App) GetWebdavConfig() map[string]string {
	return a.configManager.GetWebdavConfig()
}

func (a *App) SaveWebdavConfig(config map[string]string) error {
	return a.configManager.SaveWebdavConfig(config)
}

func (a *App) TestWebdavConnection(url, username, password string) error {
	return a.configManager.TestWebdavConnection(url, username, password)
}

func (a *App) BackupToWebdav() (map[string]interface{}, error) {
	return a.configManager.BackupToWebdav()
}

func (a *App) ListWebdavBackups() ([]map[string]interface{}, error) {
	return a.configManager.ListWebdavBackups()
}

func (a *App) RestoreFromWebdavFile(filename string) (map[string]interface{}, error) {
	return a.configManager.RestoreFromWebdavFile(filename)
}

func (a *App) RestoreFromWebdavFileWithPassword(filename string, password string) (map[string]interface{}, error) {
	return a.configManager.RestoreFromWebdavFileWithPassword(filename, password)
}

func (a *App) SyncFromWebdav() (map[string]interface{}, error) {
	return a.configManager.SyncFromWebdav()
}

// R2 Methods
func (a *App) GetR2Config() map[string]interface{} {
	conf := a.configManager.GetR2Config()
	if conf == nil {
		return nil
	}
	return map[string]interface{}{
		"accessKeyId":     conf.AccessKeyID,
		"secretAccessKey": conf.SecretAccessKey,
		"bucket":          conf.Bucket,
		"endpoint":        conf.Endpoint,
		"region":          conf.Region,
		"prefix":          conf.Prefix,
		"maxBackups":      strconv.Itoa(conf.MaxBackups),
	}
}

func (a *App) SaveR2Config(config map[string]string) error {
	return a.configManager.SaveR2Config(config)
}

func (a *App) TestR2Connection(accessKeyId, secretAccessKey, bucket, endpoint string) error {
	return a.configManager.TestR2Connection(accessKeyId, secretAccessKey, bucket, endpoint)
}

func (a *App) BackupToR2() (map[string]interface{}, error) {
	return a.configManager.BackupToR2()
}

func (a *App) ListR2Backups() ([]map[string]interface{}, error) {
	return a.configManager.ListR2Backups()
}

func (a *App) RestoreFromR2File(objectKey string) (map[string]interface{}, error) {
	return a.configManager.RestoreFromR2File(objectKey)
}

func (a *App) RestoreFromR2FileWithPassword(objectKey string, password string) (map[string]interface{}, error) {
	return a.configManager.RestoreFromR2FileWithPassword(objectKey, password)
}

func (a *App) SyncFromR2() (map[string]interface{}, error) {
	return a.configManager.SyncFromR2()
}

// SyncMode methods
func (a *App) GetSyncMode() string {
	return a.configManager.GetSyncMode()
}

func (a *App) SetSyncMode(mode string) error {
	return a.configManager.SetSyncMode(mode)
}

func (a *App) GetAutoSyncEnabled() bool {
	return a.configManager.GetAutoSyncEnabled()
}

func (a *App) GetLastSyncTime() int64 {
	if a == nil || a.configManager == nil {
		return 0
	}
	return a.configManager.LoadLastSyncTimeMax()
}

// GetSyncTombstoneStats 返回本地同步删除记录条数。
func (a *App) GetSyncTombstoneStats() config.SyncTombstoneStats {
	if a == nil || a.configManager == nil {
		return config.SyncTombstoneStats{}
	}
	return a.configManager.GetSyncTombstoneStats()
}

// PruneSyncTombstones 按天数清理删除记录并上传到已配置云端。
// days <= 0 表示清理全部。
func (a *App) PruneSyncTombstones(days int) (config.SyncTombstonePruneResult, error) {
	if a == nil || a.configManager == nil {
		return config.SyncTombstonePruneResult{}, fmt.Errorf("配置未初始化")
	}
	return a.configManager.PruneSyncTombstones(days)
}

// PreviewTombstoneConflicts 合并同步前：先读目标云，列出本地墓碑将删掉的远端项。
func (a *App) PreviewTombstoneConflicts() (config.TombstoneConflictPreview, error) {
	if a == nil || a.configManager == nil {
		return config.TombstoneConflictPreview{}, fmt.Errorf("配置未初始化")
	}
	return a.configManager.PreviewTombstoneConflicts()
}

// ClearTombstoneConflicts 放弃删除意图（保留云端项）后应再执行合并同步。
func (a *App) ClearTombstoneConflicts(connectionIDs []string, credentialIDs []string) {
	if a == nil || a.configManager == nil {
		return
	}
	a.configManager.ClearTombstoneConflicts(connectionIDs, credentialIDs)
}

func (a *App) SetAutoSyncEnabled(enabled bool) error {
	return a.configManager.SetAutoSyncEnabled(enabled)
}

// RecoveryPassword methods
func (a *App) GetRecoveryPassword() string {
	return a.configManager.GetRecoveryPassword()
}

func (a *App) SetRecoveryPassword(password string) error {
	return a.configManager.SetRecoveryPassword(password)
}

func (a *App) ChangeRecoveryPassword(newPassword string) error {
	return a.configManager.ChangeRecoveryPassword(newPassword)
}

func (a *App) ResetRecoveryPassword(newPassword string) error {
	return a.configManager.ResetRecoveryPassword(newPassword)
}

func (a *App) SyncWithRecoveryPassword(password string) (map[string]interface{}, error) {
	return a.configManager.SyncWithRecoveryPassword(password)
}

func (a *App) GetProxyNodes() []ai.AIProxyNode {
	if a == nil || a.configManager == nil {
		return []ai.AIProxyNode{}
	}
	return a.configManager.GetAIProxyNodes()
}

func (a *App) SaveProxyNodes(jsonStr string) error {
	if a == nil || a.configManager == nil {
		return nil
	}
	var nodes []ai.AIProxyNode
	if strings.TrimSpace(jsonStr) != "" {
		if err := json.Unmarshal([]byte(jsonStr), &nodes); err != nil {
			return err
		}
	}
	if err := a.configManager.SaveAIProxyNodes(nodes); err != nil {
		return err
	}
	a.configManager.BumpSnapshotTime()
	go a.configManager.AutoSync()
	return nil
}

func (a *App) SyncAllProviders() (map[string]interface{}, error) {
	return a.configManager.SyncAllProviders()
}

// FTP Methods
func (a *App) GetFTPConfig() map[string]interface{} {
	conf := a.configManager.GetFTPConfig()
	if conf == nil {
		return nil
	}
	return map[string]interface{}{
		"mode":       conf.Mode,
		"host":       conf.Host,
		"port":       conf.Port,
		"username":   conf.Username,
		"password":   conf.Password,
		"remoteDir":  conf.RemoteDir,
		"maxBackups": conf.MaxBackups,
	}
}

func (a *App) SaveFTPConfig(config map[string]string) error {
	return a.configManager.SaveFTPConfig(config)
}

func (a *App) TestFTPConnection(host string, port int, username, password, mode string) (*config.FTPConnectionTestResult, error) {
	return a.configManager.TestFTPConnection(host, port, username, password, mode)
}

func (a *App) TestFTPConnectionWithCertificateApproval(host string, port int, username, password, mode, approvedFingerprint, expectedPinnedFingerprint string) (*config.FTPConnectionTestResult, error) {
	return a.configManager.TestFTPConnectionWithCertificateApproval(host, port, username, password, mode, approvedFingerprint, expectedPinnedFingerprint)
}

func (a *App) BackupToFTP() (map[string]interface{}, error) {
	return a.configManager.BackupToFTP()
}

func (a *App) ListFTPBackups() ([]map[string]interface{}, error) {
	return a.configManager.ListFTPBackups()
}

func (a *App) RestoreFromFTPFile(filename string) (map[string]interface{}, error) {
	return a.configManager.RestoreFromFTPFile(filename)
}

func (a *App) RestoreFromFTPFileWithPassword(filename string, password string) (map[string]interface{}, error) {
	return a.configManager.RestoreFromFTPFileWithPassword(filename, password)
}

func (a *App) SyncFromFTP() (map[string]interface{}, error) {
	return a.configManager.SyncFromFTP()
}

// SFTP Methods
func (a *App) GetSFTPConfig() map[string]interface{} {
	conf := a.configManager.GetSFTPConfig()
	if conf == nil {
		return nil
	}
	return map[string]interface{}{
		"host":       conf.Host,
		"port":       conf.Port,
		"username":   conf.Username,
		"authMethod": conf.AuthMethod,
		"password":   conf.Password,
		"privateKey": conf.PrivateKey,
		"remoteDir":  conf.RemoteDir,
		"maxBackups": conf.MaxBackups,
	}
}

func (a *App) SaveSFTPConfig(config map[string]string) error {
	return a.configManager.SaveSFTPConfig(config)
}

func (a *App) TestSFTPConnection(host string, port int, username, password, authMethod, privateKey, passphrase string) (*config.SFTPConnectionTestResult, error) {
	return a.configManager.TestSFTPConnection(host, port, username, password, authMethod, privateKey, passphrase)
}

func (a *App) TestSFTPConnectionWithHostKeyApproval(host string, port int, username, password, authMethod, privateKey, passphrase, approvedFingerprint string) (*config.SFTPConnectionTestResult, error) {
	return a.configManager.TestSFTPConnectionWithHostKeyApproval(host, port, username, password, authMethod, privateKey, passphrase, approvedFingerprint)
}

func (a *App) BackupToSFTP() (map[string]interface{}, error) {
	return a.configManager.BackupToSFTP()
}

func (a *App) ListSFTPBackups() ([]map[string]interface{}, error) {
	return a.configManager.ListSFTPBackups()
}

func (a *App) RestoreFromSFTPFile(filename string) (map[string]interface{}, error) {
	return a.configManager.RestoreFromSFTPFile(filename)
}

func (a *App) RestoreFromSFTPFileWithPassword(filename string, password string) (map[string]interface{}, error) {
	return a.configManager.RestoreFromSFTPFileWithPassword(filename, password)
}

func (a *App) SyncFromSFTP() (map[string]interface{}, error) {
	return a.configManager.SyncFromSFTP()
}

// RetrySync 手动重试云端同步，返回空字符串表示成功，非空为错误信息
func (a *App) RetrySync() string {
	return a.configManager.RetrySync()
}

// EnsureRemoteDirAndRetrySync 先重建远端同步目录再重试同步（目录 404/被删时使用）
func (a *App) EnsureRemoteDirAndRetrySync() string {
	return a.configManager.EnsureRemoteDirAndRetrySync()
}
