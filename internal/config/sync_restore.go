package config

import (
	"fmt"
	"log"
	"lumeterm/internal/aitypes"
	"lumeterm/internal/atomicfile"
	"path/filepath"
	"time"
)

// restoreSnapshotToLocal 将快照中的所有数据恢复到本地文件
func (c *ConfigManager) restoreSnapshotToLocal(snap *SyncSnapshot) {
	if snap == nil {
		return
	}
	c.mu.Lock()
	if err := c.saveConnectionsFile(snap.Connections); err != nil {
		log.Printf("[restoreSnapshotToLocal] failed to save connections: %v", err)
	}
	c.connCacheDirty = true
	if snap.Credentials != nil {
		if err := c.saveCredentialsFile(snap.Credentials); err != nil {
			log.Printf("[restoreSnapshotToLocal] failed to save credentials: %v", err)
		}
		c.credCacheDirty = true
	}
	if err := c.saveTombstoneStore(syncTombstoneStore{
		Connections:  pruneConnectionTombstones(snap.DeletedConnections, snap.Connections),
		Credentials:  pruneCredentialTombstones(snap.DeletedCredentials, snap.Credentials),
		PrunedBefore: snap.TombstonePrunedBefore,
	}); err != nil {
		log.Printf("[restoreSnapshotToLocal] failed to save tombstones: %v", err)
	}
	c.mu.Unlock()
	if snap.HasQuickCommands {
		if err := atomicfile.Write(c.quickCmdFile, []byte(snap.QuickCommands), 0600); err != nil {
			log.Printf("[restoreSnapshotToLocal] failed to write quick commands: %v", err)
		}
	}
	if snap.AIProviders != nil {
		if err := c.SaveAIProviderRegistry(aitypes.AIProviderRegistry{Providers: snap.AIProviders}); err != nil {
			log.Printf("[restoreSnapshotToLocal] failed to write AI providers: %v", err)
		}
	}
	if snap.AIGlobalSettings != nil {
		if err := c.SaveAIGlobalSettings(*snap.AIGlobalSettings); err != nil {
			log.Printf("[restoreSnapshotToLocal] failed to write AI global settings: %v", err)
		}
	}
	if snap.ProxyNodes != nil {
		if err := c.SaveAIProxyNodes(snap.ProxyNodes); err != nil {
			log.Printf("[restoreSnapshotToLocal] failed to write AI proxy nodes: %v", err)
		}
	}
}

// restoreFromProvider 是 RestoreFromXxxFile 的共享实现：
// 读取远端文件 → 解密解析快照 → 写回本地。
// 统一用 filepath.Base 防止路径穿越。
func (c *ConfigManager) restoreFromProvider(s RemoteStorage, filename string, maxBackups int, password string, provider string) error {
	filename = filepath.Base(filename) // 防止路径穿越
	data, err := s.ReadFile(filename)
	if err != nil {
		return err
	}
	snap, err := c.decryptAndParseSnapshot(string(data), password)
	if err != nil {
		return err
	}
	restoreTime := time.Now().UnixMilli()
	markSnapshotRestored(snap, restoreTime)
	c.restoreSnapshotToLocal(snap)
	atomicfile.Write(c.syncTimeFile, []byte(fmt.Sprintf("%d", restoreTime)), 0600)
	c.saveLastSyncTime(provider, restoreTime-1)
	if _, err := c.backupConnections(s, maxBackups); err != nil {
		return err
	}
	c.recordSyncCompleted(provider)
	return nil
}

// restoreResult 将 restoreFromProvider 的 error 结果包装为各 Restore 方法统一的返回值
func restoreResult(err error) (map[string]interface{}, error) {
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"success": true}, nil
}

// backupTo 创建存储、备份、关闭连接
func (c *ConfigManager) backupTo(provider string, storageFn func() (RemoteStorage, int, error)) (map[string]interface{}, error) {
	s, max, err := storageFn()
	if err != nil {
		return nil, err
	}
	if cl, ok := s.(storageCloser); ok {
		defer cl.Close()
	}
	result, err := c.backupConnections(s, max)
	if err != nil {
		return nil, err
	}
	c.recordSyncCompleted(provider)
	return result, nil
}

// listBackupsFrom 创建存储、列出备份、关闭连接
func (c *ConfigManager) listBackupsFrom(storageFn func() (RemoteStorage, int, error)) ([]map[string]interface{}, error) {
	s, _, err := storageFn()
	if err != nil {
		return nil, err
	}
	if cl, ok := s.(storageCloser); ok {
		defer cl.Close()
	}
	return c.listBackupFiles(s)
}

// syncFrom 创建存储、同步、关闭连接
func (c *ConfigManager) syncFrom(provider string, storageFn func() (RemoteStorage, int, error)) (map[string]interface{}, error) {
	s, max, err := storageFn()
	if err != nil {
		return nil, err
	}
	if cl, ok := s.(storageCloser); ok {
		defer cl.Close()
	}
	return c.syncFromProvider(s, max, c.GetRecoveryPassword(), provider)
}

// restoreFrom 创建存储、恢复、关闭连接。
// password 为空时仅尝试明文和旧版云端派生密钥；非空时用于 .lumin2 或旧 hex 解密。
func (c *ConfigManager) restoreFrom(provider string, storageFn func() (RemoteStorage, int, error), filename string, password string) (map[string]interface{}, error) {
	s, max, err := storageFn()
	if err != nil {
		return nil, err
	}
	if cl, ok := s.(storageCloser); ok {
		defer cl.Close()
	}
	return restoreResult(c.restoreFromProvider(s, filename, max, password, provider))
}
