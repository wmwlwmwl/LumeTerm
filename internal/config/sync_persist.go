package config

import (
	"errors"
	"fmt"
	"log"
	"lumeterm/internal/aitypes"
	"lumeterm/internal/atomicfile"
	"strings"
	"sync"
	"time"
)

func mergeSnapshot(c *ConfigManager, dst, src *SyncSnapshot) {
	dst.DeletedConnections = mergeConnectionTombstones(dst.DeletedConnections, src.DeletedConnections)
	dst.DeletedCredentials = mergeCredentialTombstones(dst.DeletedCredentials, src.DeletedCredentials)
	var dedupTombs []SyncTombstone
	dst.Connections, dedupTombs = c.mergeWithDeletionPropagation(dst.Connections, src.Connections, -1, dst.DeletedConnections)
	dst.DeletedConnections = pruneConnectionTombstones(mergeConnectionTombstones(dst.DeletedConnections, dedupTombs), dst.Connections)
	if src.HasCredentials {
		var credInferred []SyncTombstone
		dst.Credentials, credInferred = c.mergeCredentials(dst.Credentials, src.Credentials, -1, dst.DeletedCredentials)
		dst.DeletedCredentials = pruneCredentialTombstones(mergeCredentialTombstones(dst.DeletedCredentials, credInferred), dst.Credentials)
	}
	if src.HasQuickCommands {
		dst.QuickCommands = c.mergeQuickCommands(dst.QuickCommands, src.QuickCommands, -1)
	}
	if src.HasAIProviders {
		dst.AIProviders = c.mergeAIProviders(dst.AIProviders, src.AIProviders, -1)
	}
	if src.HasAIGlobalSettings {
		var local aitypes.AIGlobalSettings
		if dst.AIGlobalSettings != nil {
			local = *dst.AIGlobalSettings
		}
		settings := mergeAIGlobalSettings(local, src.AIGlobalSettings)
		dst.AIGlobalSettings = &settings
	}
	if src.HasProxyNodes {
		dst.ProxyNodes = c.mergeAIProxyNodes(dst.ProxyNodes, src.ProxyNodes, -1)
	}
}

func (c *ConfigManager) persistSyncSnapshot(snap *SyncSnapshot, expectVersion ...int64) error {
	return c.persistSyncSnapshotOnConnectionsSaved(snap, nil, expectVersion...)
}

// onConnectionsSaved 在连接顺序成功落盘后立即回调：之后凭据/快捷命令/AI 等写盘失败也不丢这次已提交的顺序来源。
func (c *ConfigManager) persistSyncSnapshotOnConnectionsSaved(snap *SyncSnapshot, onConnectionsSaved func(), expectVersion ...int64) error {
	c.mu.Lock()
	// 与大锁同一临界区复查数据代次：校验在锁外时，校验后到加锁前保存的新改动仍会被旧快照覆盖
	if len(expectVersion) > 0 && c.syncDataVersion.Load() != expectVersion[0] {
		c.mu.Unlock()
		return errSyncStale
	}
	if err := c.saveConnectionsFile(snap.Connections); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("保存连接失败：%w", err)
	}
	if onConnectionsSaved != nil {
		onConnectionsSaved()
	}
	if err := c.saveCredentialsFile(snap.Credentials); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("保存凭据失败：%w", err)
	}
	if err := atomicfile.Write(c.quickCmdFile, []byte(snap.QuickCommands), 0600); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("保存快捷命令失败：%w", err)
	}
	if err := c.saveTombstoneStore(syncTombstoneStore{
		Connections:  pruneConnectionTombstones(snap.DeletedConnections, snap.Connections),
		Credentials:  pruneCredentialTombstones(snap.DeletedCredentials, snap.Credentials),
		PrunedBefore: snap.TombstonePrunedBefore,
	}); err != nil {
		c.mu.Unlock()
		return fmt.Errorf("保存同步墓碑失败：%w", err)
	}
	c.connCacheDirty, c.credCacheDirty = true, true
	c.mu.Unlock()

	if err := c.SaveAIProviderRegistry(aitypes.AIProviderRegistry{Providers: snap.AIProviders}); err != nil {
		return fmt.Errorf("保存 AI 供应商失败：%w", err)
	}
	// ponytail: ai_global_settings 不再同步, 不在 persistSyncSnapshot 中保存/清除
	if err := c.SaveAIProxyNodes(snap.ProxyNodes); err != nil {
		return fmt.Errorf("保存 AI 代理节点失败：%w", err)
	}
	if err := atomicfile.Write(c.syncTimeFile, []byte(fmt.Sprintf("%d", snap.SnapshotTime)), 0600); err != nil {
		return fmt.Errorf("保存同步时间失败：%w", err)
	}
	return nil
}

// AutoSync 自动同步：下载云端 → 双向合并(本地优先) → 上传到所有已配置的云端。
// 启动时也会调用，确保多设备间数据一致。
// 失败时最多重试 3 次（间隔 2s/4s/8s），仍失败则通过 Wails 事件通知前端。
func (c *ConfigManager) AutoSync() {
	if !c.GetAutoSyncEnabled() {
		return
	}
	// ponytail: 并发去重，避免多入口同时触发浪费网络资源
	if !c.beginSync() {
		return
	}
	defer c.releaseAutoSync()

	providers, failures := c.getSyncProviders()
	for _, failure := range failures {
		log.Printf("autoSync provider %s initialization failed: %v", failure.provider, failure.err)
		c.emitSyncFailure(failure.provider, failure.err)
	}
	if c.GetSyncMode() == "all" {
		if len(failures) > 0 {
			closeProviders(providers)
			return
		}
		if _, err := c.syncAllProviders(providers, c.GetRecoveryPassword(), false, true); err != nil {
			if isBenignSyncSkip(err) {
				log.Printf("autoSync all skipped: %v", err)
				return
			}
			log.Printf("autoSync all failed: %v", err)
			c.emitSyncFailure("all", err)
		}
		return
	}
	const maxRetries = 3

	var wg sync.WaitGroup
	for _, p := range providers {
		wg.Add(1)
		go func(p providerEntry) {
			defer wg.Done()
			if cl, ok := p.storage.(storageCloser); ok {
				defer cl.Close()
			}

			var lastErr error
			for attempt := 0; attempt < maxRetries; attempt++ {
				if attempt > 0 {
					time.Sleep(time.Duration(1<<uint(attempt)) * time.Second) // 2s, 4s, 8s
				}
				lastErr = c.autoSyncProvider(p.storage, p.maxBackups, p.provider)
				if lastErr == nil {
					return
				}
				log.Printf("autoSync attempt %d/%d failed: %v", attempt+1, maxRetries, lastErr)
				if errors.Is(lastErr, errRecoveryPassword) || isBenignSyncSkip(lastErr) {
					break
				}
			}

			// 全部重试失败，通知前端
			if lastErr != nil && !isBenignSyncSkip(lastErr) {
				log.Printf("autoSync all %d attempts failed for %s: %v", maxRetries, p.provider, lastErr)
				c.emitSyncFailure(p.provider, lastErr)
			}
		}(p)
	}
	wg.Wait()
}

// beginSync 尝试接管一轮同步；已有同步在跑时登记补跑请求。
// 与 releaseAutoSync 共用 syncStateMu：要么在释放前登记（释放方会消费并补跑），
// 要么在释放后成功接管，不会留下无人消费的补跑标记。
func (c *ConfigManager) beginSync() bool {
	c.syncStateMu.Lock()
	defer c.syncStateMu.Unlock()
	if c.syncRunning.Load() {
		c.syncPending.Store(true)
		return false
	}
	c.syncRunning.Store(true)
	return true
}

// releaseAutoSync 结束一轮自动同步：释放运行标记；期间攒下的新请求结束后补跑。
func (c *ConfigManager) releaseAutoSync() {
	c.syncStateMu.Lock()
	c.syncRunning.Store(false)
	again := c.syncPending.Swap(false)
	c.syncStateMu.Unlock()
	if again {
		go c.AutoSync()
	}
}

// RetrySync 前端手动重试同步，返回错误信息供前端展示
func (c *ConfigManager) RetrySync() string {
	return c.retrySync(false, false)
}

// EnsureRemoteDirAndRetrySync 先尝试重建远端同步目录，再重试同步。
// 用于「远程目录 404/被删除」场景；返回空字符串表示成功。
func (c *ConfigManager) EnsureRemoteDirAndRetrySync() string {
	return c.retrySync(true, false)
}

// blockFirstContact 仅旧分组顺序迁移推送时开启：与 AutoSync 一样，首次接触云端且墓碑会删远端项时跳过，
// 不能借迁移之名替用户决定删除云端数据。手动重试由用户在同步页确认后再执行。
func (c *ConfigManager) retrySync(ensureDir, blockFirstContact bool) string {
	providers, failures := c.getSyncProviders()
	if c.GetSyncMode() == "all" {
		if err := providerFailuresError(failures); err != nil {
			closeProviders(providers)
			return err.Error()
		}
		if ensureDir {
			if err := ensureProvidersRemoteDirs(providers); err != nil {
				closeProviders(providers)
				return err.Error()
			}
		}
		_, err := c.syncAllProviders(providers, c.GetRecoveryPassword(), false, blockFirstContact)
		if err != nil {
			return err.Error()
		}
		return ""
	}
	// 没有任何可用目标时不能当成功：迁移据此会误判已推送并丢掉旧偏好
	if len(providers) == 0 && len(failures) == 0 {
		return "没有可用同步目标"
	}
	var errs []string
	for _, failure := range failures {
		errs = append(errs, fmt.Sprintf("%s: %v", failure.provider, failure.err))
	}
	for _, p := range providers {
		func() {
			if cl, ok := p.storage.(storageCloser); ok {
				defer cl.Close()
			}
			if ensureDir {
				if ensurer, ok := p.storage.(remoteDirEnsurer); ok {
					if err := ensurer.EnsureRemoteDir(); err != nil {
						errs = append(errs, fmt.Sprintf("%s: 重建远程目录失败: %v", p.provider, err))
						return
					}
				}
			}
			if err := c.autoSyncProvider(p.storage, p.maxBackups, p.provider); err != nil {
				errs = append(errs, fmt.Sprintf("%T: %v", p.storage, err))
			}
		}()
	}
	if len(errs) > 0 {
		return strings.Join(errs, "; ")
	}
	return ""
}
