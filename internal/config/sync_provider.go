package config

import (
	"errors"
	"fmt"
	"log"
	"lumeterm/internal/aitypes"
	"lumeterm/internal/atomicfile"
	"lumeterm/internal/wailsevents"
	"os"
	"strings"
	"time"
)

// syncFromProvider 手动合并同步：下载远端 → 合并连接+命令 → 保存本地 → 条件上传
func (c *ConfigManager) syncFromProvider(s RemoteStorage, maxBackups int, password string, provider string) (map[string]interface{}, error) {
	version := c.syncDataVersion.Load()
	remoteSnap, err := c.fetchLatestBackup(s, password)
	if err != nil {
		return nil, err
	}

	// 合并连接（重叠按 LastModified 取最新，单侧独有按 lastSyncTime 判断删除；墓碑传播真删）
	localConns := c.GetConnections()
	lastSyncTime := c.loadLastSyncTime(provider)
	localTombs := c.loadTombstoneStore()
	mergedConnTombs, mergedCredTombs, mergedPrunedBefore := mergeTombsWithPruneWatermark(
		localTombs.Connections, remoteSnap.DeletedConnections,
		localTombs.Credentials, remoteSnap.DeletedCredentials,
		localTombs.PrunedBefore, remoteSnap.TombstonePrunedBefore,
	)
	deduped, dedupTombs := c.mergeWithDeletionPropagation(localConns, remoteSnap.Connections, lastSyncTime, mergedConnTombs)
	mergedConnTombs = pruneConnectionTombstones(mergeConnectionTombstones(mergedConnTombs, dedupTombs), deduped)
	// 加锁保存并失效缓存（saveConnectionsFile 要求调用方持有 c.mu）
	c.mu.Lock()
	// 持锁复查代次：读云端期间本地被改过就放弃，不能拿旧合并结果覆盖刚保存的新改动
	if c.syncDataVersion.Load() != version {
		c.mu.Unlock()
		return nil, errSyncStale
	}
	if err := c.saveConnectionsFile(deduped); err != nil {
		c.mu.Unlock()
		return nil, fmt.Errorf("保存连接失败: %w", err)
	}
	c.connCacheDirty = true
	// 连接顺序已落盘：立即记录来源，后续上传失败重试也能继承该判定
	c.noteSyncOrderOutcome(localConns, remoteSnap.Connections)
	// 合并凭据
	var mergedCreds []Credential
	if remoteSnap.HasCredentials {
		localCreds := c.getCredentialsLocked()
		var credInferred []SyncTombstone
		mergedCreds, credInferred = c.mergeCredentials(localCreds, remoteSnap.Credentials, lastSyncTime, mergedCredTombs)
		mergedCredTombs = pruneCredentialTombstones(mergeCredentialTombstones(mergedCredTombs, credInferred), mergedCreds)
		if err := c.saveCredentialsFile(mergedCreds); err != nil {
			c.mu.Unlock()
			return nil, fmt.Errorf("保存凭据失败: %w", err)
		}
		c.credCacheDirty = true
	} else {
		var credInferred []SyncTombstone
		_, credInferred = c.mergeCredentials(c.getCredentialsLocked(), nil, lastSyncTime, mergedCredTombs)
		mergedCredTombs = pruneCredentialTombstones(mergeCredentialTombstones(mergedCredTombs, credInferred), c.getCredentialsLocked())
	}
	if err := c.saveTombstoneStore(syncTombstoneStore{Connections: mergedConnTombs, Credentials: mergedCredTombs, PrunedBefore: mergedPrunedBefore}); err != nil {
		log.Printf("[syncFromProvider] save tombstones: %v", err)
	}
	c.mu.Unlock()
	c.CleanupOrphanedHistory() // 清理已不存在的连接的历史文件

	// 合并快捷命令（按 last_modified 取最新，单侧独有按 lastSyncTime 判断删除）
	localQuickCmds := c.loadRawFile(c.quickCmdFile)
	mergedQuickCmds := localQuickCmds
	if remoteSnap.HasQuickCommands {
		mergedQuickCmds = c.mergeQuickCommands(localQuickCmds, remoteSnap.QuickCommands, lastSyncTime)
		if err := atomicfile.Write(c.quickCmdFile, []byte(mergedQuickCmds), 0600); err != nil {
			log.Printf("[syncFromProvider] failed to write quick commands: %v", err)
		}
	}

	localAIProviders := c.GetAIProviderRegistry().Providers
	mergedAIProviders := c.mergeAIProviders(localAIProviders, remoteSnap.AIProviders, lastSyncTime)
	if remoteSnap.HasAIProviders {
		if err := c.SaveAIProviderRegistry(aitypes.AIProviderRegistry{Providers: mergedAIProviders}); err != nil {
			log.Printf("[syncFromProvider] failed to save AI providers: %v", err)
		}
	}
	localAIGlobalSettings := c.localAIGlobalSettingsForSync()
	var mergedAIGlobalSettings aitypes.AIGlobalSettings
	if localAIGlobalSettings != nil {
		mergedAIGlobalSettings = *localAIGlobalSettings
	}
	if remoteSnap.HasAIGlobalSettings {
		mergedAIGlobalSettings = mergeAIGlobalSettings(mergedAIGlobalSettings, remoteSnap.AIGlobalSettings)
		if err := c.SaveAIGlobalSettings(mergedAIGlobalSettings); err != nil {
			log.Printf("[syncFromProvider] failed to save AI global settings: %v", err)
		}
	}
	localProxyNodes := c.GetAIProxyNodes()
	mergedProxyNodes := c.mergeAIProxyNodes(localProxyNodes, remoteSnap.ProxyNodes, lastSyncTime)
	if remoteSnap.HasProxyNodes {
		if err := c.SaveAIProxyNodes(mergedProxyNodes); err != nil {
			log.Printf("[syncFromProvider] failed to save AI proxy nodes: %v", err)
		}
	}

	var backupResult interface{}
	changed := !connsEqual(deduped, remoteSnap.Connections) ||
		(remoteSnap.HasQuickCommands && !quickCmdsEqual(mergedQuickCmds, remoteSnap.QuickCommands)) ||
		(mergedCreds != nil && !credsEqual(mergedCreds, remoteSnap.Credentials)) ||
		(remoteSnap.HasAIProviders && !aiProvidersEqual(mergedAIProviders, remoteSnap.AIProviders)) ||
		(remoteSnap.HasAIGlobalSettings && !aiGlobalSettingsEqual(&mergedAIGlobalSettings, remoteSnap.AIGlobalSettings)) ||
		(remoteSnap.HasProxyNodes && !aiProxyNodesEqual(mergedProxyNodes, remoteSnap.ProxyNodes)) ||
		!tombstonesEqual(mergedConnTombs, remoteSnap.DeletedConnections) ||
		!tombstonesEqual(mergedCredTombs, remoteSnap.DeletedCredentials) ||
		mergedPrunedBefore != remoteSnap.TombstonePrunedBefore
	if changed {
		c.bumpSnapshotTime() // 手动同步后更新总时间戳，确保下次自动同步方向正确
		uploadSnap := c.localSyncSnapshot()
		uploadSnap.Connections = deduped
		if mergedCreds != nil {
			uploadSnap.Credentials = mergedCreds
		}
		uploadSnap.QuickCommands = mergedQuickCmds
		uploadSnap.AIProviders = mergedAIProviders
		uploadSnap.ProxyNodes = mergedProxyNodes
		uploadSnap.DeletedConnections = mergedConnTombs
		uploadSnap.DeletedCredentials = mergedCredTombs
		uploadSnap.TombstonePrunedBefore = mergedPrunedBefore
		uploadSnap.SnapshotTime = c.loadSnapshotTime()
		br, berr := c.uploadSnapshot(s, uploadSnap, password, maxBackups, true)
		if berr != nil {
			return nil, fmt.Errorf("上传合并快照失败: %w", berr)
		}
		backupResult = br
	} else if maxBackups > 0 {
		if err := c.pruneOldBackups(s, maxBackups); err != nil {
			return nil, fmt.Errorf("清理旧备份失败: %w", err)
		}
	}
	c.recordSyncCompleted(provider)

	return map[string]interface{}{
		"success":     true,
		"localCount":  len(localConns),
		"remoteCount": len(remoteSnap.Connections),
		"mergedCount": len(deduped),
		"backup":      backupResult,
	}, nil
}

// syncAllProviders 合并同步到多个后端。
// flags[0]=strict：任一下载失败整批失败。
// flags[1]=blockFirstContactTombstone：AutoSync 用；首次接触某后端且墓碑会静默删远端项时跳过。
func (c *ConfigManager) syncAllProviders(entries []providerEntry, password string, flags ...bool) (map[string]interface{}, error) {
	if len(entries) == 0 {
		return nil, errors.New("没有可用同步目标")
	}
	_ = len(flags) > 0 && flags[0] // strict 保留 flags 槽位兼容
	blockFirstContactTombstone := len(flags) > 1 && flags[1]
	defer func() {
		for _, p := range entries {
			if cl, ok := p.storage.(storageCloser); ok {
				cl.Close()
			}
		}
	}()

	providerNames := make([]string, 0, len(entries))
	for _, p := range entries {
		providerNames = append(providerNames, p.provider)
	}
	// 多后端合并时取最小 lastSync：任一后端从未同步过则返回 0，避免误删本地新增
	lastSyncTime := c.loadLastSyncTimeMin(providerNames...)
	// 记下读取本地数据前的写入代次，回写前比对，避免旧快照覆盖同步期间的新改动
	version := c.syncDataVersion.Load()
	localConns := c.GetConnections()
	localCreds := c.GetCredentials()
	localQuickCmds := c.loadRawFile(c.quickCmdFile)
	localAIProviders := c.GetAIProviderRegistry().Providers
	localAIGlobalSettings := c.localAIGlobalSettingsForSync()
	localProxyNodes := c.GetAIProxyNodes()

	remoteConns := []Connection{}
	var remoteCreds []Credential
	var remoteConnTombs []SyncTombstone
	var remoteCredTombs []SyncTombstone
	remoteQuickCmds := ""
	var remoteAIProviders []aitypes.AIProviderProfile
	var remoteAIGlobalSettings aitypes.AIGlobalSettings
	var remoteProxyNodes []aitypes.AIProxyNode
	remoteHasCreds := false
	remoteHasQuick := false
	remoteHasAIProviders := false
	remoteHasAIGlobalSettingsValue := false
	remoteHasProxyNodes := false
	type providerSnapshot struct {
		providerEntry
		snapshot *SyncSnapshot
		noBackup bool
	}
	downloaded := 0
	var remoteSnaps []*SyncSnapshot
	providerSnaps := make([]providerSnapshot, 0, len(entries))

	for _, p := range entries {
		remoteSnap, err := c.fetchLatestBackup(p.storage, password)
		if isNoBackupError(err) {
			providerSnaps = append(providerSnaps, providerSnapshot{providerEntry: p, noBackup: true})
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s 下载失败：%w", p.provider, err)
		}
		downloaded++
		remoteSnaps = append(remoteSnaps, remoteSnap)
		providerSnaps = append(providerSnaps, providerSnapshot{providerEntry: p, snapshot: remoteSnap})
		// AutoSync 且首次接触该后端：墓碑会静默删远端项时整批跳过，改由手动合并确认
		if blockFirstContactTombstone && c.shouldSkipAutoSyncForTombstoneConflict(p.provider, remoteSnap) {
			log.Printf("[syncAllProviders] skip auto: tombstone conflicts on %s need manual sync", p.provider)
			c.emitSyncEvent("sync-status", map[string]interface{}{
				"action":   "skip",
				"reason":   "tombstone_conflict_needs_manual_sync",
				"provider": p.provider,
			})
			return nil, errSyncNeedsManualTombstone
		}
		var remoteDedupTombs []SyncTombstone
		remoteConns, remoteDedupTombs = c.mergeWithDeletionPropagation(remoteConns, remoteSnap.Connections, -1, remoteSnap.DeletedConnections)
		if remoteSnap.HasDeletedConnections {
			remoteConnTombs = mergeConnectionTombstones(remoteConnTombs, remoteSnap.DeletedConnections)
		}
		if len(remoteDedupTombs) > 0 {
			remoteConnTombs = mergeConnectionTombstones(remoteConnTombs, remoteDedupTombs)
		}
		if remoteSnap.HasCredentials {
			remoteHasCreds = true
			var credInferred []SyncTombstone
			remoteCreds, credInferred = c.mergeCredentials(remoteCreds, remoteSnap.Credentials, -1, remoteSnap.DeletedCredentials)
			remoteCredTombs = mergeCredentialTombstones(remoteCredTombs, credInferred)
		}
		if remoteSnap.HasDeletedCredentials {
			remoteCredTombs = mergeCredentialTombstones(remoteCredTombs, remoteSnap.DeletedCredentials)
		}
		if remoteSnap.HasQuickCommands {
			remoteHasQuick = true
			remoteQuickCmds = c.mergeQuickCommands(remoteQuickCmds, remoteSnap.QuickCommands, -1)
		}
		if remoteSnap.HasAIProviders {
			remoteHasAIProviders = true
			remoteAIProviders = c.mergeAIProviders(remoteAIProviders, remoteSnap.AIProviders, -1)
		}
		if remoteSnap.HasAIGlobalSettings {
			if remoteSnap.AIGlobalSettings != nil {
				remoteHasAIGlobalSettingsValue = true
				remoteAIGlobalSettings = mergeAIGlobalSettings(remoteAIGlobalSettings, remoteSnap.AIGlobalSettings)
			}
		}
		if remoteSnap.HasProxyNodes {
			remoteHasProxyNodes = true
			remoteProxyNodes = c.mergeAIProxyNodes(remoteProxyNodes, remoteSnap.ProxyNodes, -1)
		}
	}

	// 连接/凭据删除已由墓碑负责；不再用 snapshot_time 启发式二次过滤，避免与墓碑语义冲突。
	// 快捷命令 / AI / 代理仍无墓碑，保留旧过滤。
	remoteQuickCmds = c.filterRemoteDeletedQuickCommands(remoteQuickCmds, remoteSnaps)
	remoteAIProviders = filterRemoteDeletedAIProviders(remoteAIProviders, remoteSnaps)
	remoteProxyNodes = filterRemoteDeletedAIProxyNodes(remoteProxyNodes, remoteSnaps)

	localTombs := c.loadTombstoneStore()
	var remotePrunedBefore int64
	for _, snap := range remoteSnaps {
		if snap != nil && snap.TombstonePrunedBefore > remotePrunedBefore {
			remotePrunedBefore = snap.TombstonePrunedBefore
		}
	}
	mergedConnTombs, mergedCredTombs, mergedPrunedBefore := mergeTombsWithPruneWatermark(
		localTombs.Connections, remoteConnTombs,
		localTombs.Credentials, remoteCredTombs,
		localTombs.PrunedBefore, remotePrunedBefore,
	)
	var dedupTombs []SyncTombstone
	mergedConns := localConns
	if downloaded > 0 {
		mergedConns, dedupTombs = c.mergeWithDeletionPropagation(localConns, remoteConns, lastSyncTime, mergedConnTombs)
	} else {
		mergedConns, dedupTombs = c.mergeWithDeletionPropagation(localConns, nil, lastSyncTime, mergedConnTombs)
	}
	mergedCreds := localCreds
	var credInferred []SyncTombstone
	if remoteHasCreds {
		mergedCreds, credInferred = c.mergeCredentials(localCreds, remoteCreds, lastSyncTime, mergedCredTombs)
	} else {
		mergedCreds, credInferred = c.mergeCredentials(localCreds, nil, lastSyncTime, mergedCredTombs)
	}
	// dedupTombs 含 host 去重挤掉的 id + 启发式删除补写的墓碑
	mergedConnTombs = pruneConnectionTombstones(mergeConnectionTombstones(mergedConnTombs, dedupTombs), mergedConns)
	mergedCredTombs = pruneCredentialTombstones(mergeCredentialTombstones(mergedCredTombs, credInferred), mergedCreds)
	mergedQuickCmds := localQuickCmds
	if remoteHasQuick {
		mergedQuickCmds = c.mergeQuickCommands(localQuickCmds, remoteQuickCmds, lastSyncTime)
	}
	mergedAIProviders := localAIProviders
	if remoteHasAIProviders {
		mergedAIProviders = c.mergeAIProviders(localAIProviders, remoteAIProviders, lastSyncTime)
	}
	var mergedAIGlobalSettings aitypes.AIGlobalSettings
	if localAIGlobalSettings != nil {
		mergedAIGlobalSettings = *localAIGlobalSettings
	}
	if remoteHasAIGlobalSettingsValue {
		mergedAIGlobalSettings = mergeAIGlobalSettings(mergedAIGlobalSettings, &remoteAIGlobalSettings)
	}
	mergedProxyNodes := localProxyNodes
	if remoteHasProxyNodes {
		mergedProxyNodes = c.mergeAIProxyNodes(localProxyNodes, remoteProxyNodes, lastSyncTime)
	}
	if downloaded > 0 {
		mergedQuickCmds = c.filterRemoteDeletedQuickCommands(mergedQuickCmds, remoteSnaps)
		mergedAIProviders = filterRemoteDeletedAIProviders(mergedAIProviders, remoteSnaps)
		mergedProxyNodes = filterRemoteDeletedAIProxyNodes(mergedProxyNodes, remoteSnaps)
	}

	var finalAIGlobalSettings *aitypes.AIGlobalSettings
	if localAIGlobalSettings != nil || remoteHasAIGlobalSettingsValue {
		finalAIGlobalSettings = &mergedAIGlobalSettings
	}
	final := &SyncSnapshot{
		Connections:              mergedConns,
		Credentials:              mergedCreds,
		QuickCommands:            mergedQuickCmds,
		AIProviders:              mergedAIProviders,
		AIGlobalSettings:         finalAIGlobalSettings,
		ProxyNodes:               mergedProxyNodes,
		DeletedConnections:       mergedConnTombs,
		DeletedCredentials:       mergedCredTombs,
		TombstonePrunedBefore:    mergedPrunedBefore,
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
	local := c.localSyncSnapshot()
	localChanged := !snapshotEqual(final, local)
	uploadTargets := make([]providerSnapshot, 0, len(providerSnaps))
	for _, p := range providerSnaps {
		if p.noBackup || !snapshotEqual(final, p.snapshot) {
			uploadTargets = append(uploadTargets, p)
		}
	}
	cloudChanged := len(uploadTargets) > 0
	if !localChanged && !cloudChanged {
		c.recordSyncCompleted(providerNames...)
		return map[string]interface{}{"success": true, "action": "skip", "localCount": len(localConns), "remoteCount": downloaded, "mergedCount": len(mergedConns), "uploaded": 0, "skipped": true}, nil
	}

	// 同步期间本地数据又被改过：本轮基于旧快照算出的结果会覆盖新改动，放弃并补跑；
	// 返回错误让手动入口（RetrySync / 迁移）知道自己没提交，不能显示为成功
	if c.syncDataVersion.Load() != version {
		log.Printf("[syncAllProviders] local data changed during sync, skip stale writeback")
		c.syncPending.Store(true)
		return nil, errSyncStale
	}

	final.SnapshotTime = time.Now().UnixMilli()
	var uploaded []uploadedSnapshot
	for _, p := range uploadTargets {
		result, err := c.uploadSnapshot(p.storage, final, password, 0, true)
		name := snapshotUploadPath(result)
		if err == nil && name != "" {
			uploaded = append(uploaded, uploadedSnapshot{p.storage, name})
			continue
		}
		if name != "" {
			_ = p.storage.DeleteFile(name)
		}
		rollbackUploadedSnapshots(uploaded)
		if err == nil {
			err = errors.New("上传结果缺少备份文件名")
		}
		return nil, fmt.Errorf("%s 上传合并快照失败：%w", p.provider, err)
	}
	// 上传期间本地可能又被改过：先回滚云端已上传文件，再放弃本轮
	if c.syncDataVersion.Load() != version {
		log.Printf("[syncAllProviders] local data changed during upload, rollback and skip")
		rollbackUploadedSnapshots(uploaded)
		c.syncPending.Store(true)
		return nil, errSyncStale
	}
	if err := c.persistSyncSnapshotOnConnectionsSaved(final, func() {
		// 连接顺序已落盘：立即记录来源，后续写盘/清理失败或重试都能继承该判定
		c.noteSyncOrderOutcome(localConns, remoteConns)
	}, version); err != nil {
		rollbackUploadedSnapshots(uploaded)
		if errors.Is(err, errSyncStale) {
			log.Printf("[syncAllProviders] local data changed before commit, skip writeback")
			c.syncPending.Store(true)
		}
		return nil, err
	}
	for _, p := range uploadTargets {
		if p.maxBackups > 0 {
			if err := c.pruneOldBackups(p.storage, p.maxBackups); err != nil {
				return nil, fmt.Errorf("%s 清理旧备份失败：%w", p.provider, err)
			}
		}
	}
	c.CleanupOrphanedHistory()
	c.recordSyncCompleted(providerNames...)
	action := "merge"
	if !localChanged {
		action = "upload"
	} else if !cloudChanged {
		action = "download"
	}
	return map[string]interface{}{
		"success":     true,
		"action":      action,
		"localCount":  len(localConns),
		"remoteCount": downloaded,
		"mergedCount": len(mergedConns),
		"uploaded":    len(uploaded),
	}, nil
}

// emitSyncEvent 向前端发送同步状态事件（应用未启动时由 wailsevents 静默丢弃）
func (c *ConfigManager) emitSyncEvent(event string, data map[string]interface{}) {
	if c.syncEventForTest != nil {
		c.syncEventForTest(event, data)
		return
	}
	wailsevents.Emit(event, data)
}

// recordSyncCompleted 记录指定后端的同步完成时间；多后端时批量写入同一时间戳。
func (c *ConfigManager) recordSyncCompleted(providers ...string) int64 {
	timestamp := time.Now().UnixMilli()
	if len(providers) == 1 {
		c.saveLastSyncTime(providers[0], timestamp)
	} else if len(providers) > 1 {
		c.saveLastSyncTimes(providers, timestamp)
	}
	c.emitSyncEvent("sync-completed", map[string]interface{}{"timestamp": timestamp})
	return timestamp
}

// autoSyncProvider 自动同步：
// - 所有方向：重叠连接/快捷命令按 per-item last_modified 取最新，单侧独有按 lastSyncTime 判断删除
// - 无变化 → 静默跳过
func (c *ConfigManager) autoSyncProvider(s RemoteStorage, maxBackups int, provider string) error {
	// 记下读取本地数据前的写入代次，回写前比对，避免旧快照覆盖同步期间的新改动
	version := c.syncDataVersion.Load()
	remoteSnap, err := c.fetchLatestBackup(s, c.GetRecoveryPassword())
	if err != nil {
		if !isNoBackupError(err) {
			return err
		}
		if _, berr := c.backupConnections(s, maxBackups); berr != nil {
			return fmt.Errorf("云端访问失败: %w", berr)
		}
		c.recordSyncCompleted(provider)
		c.emitSyncEvent("sync-status", map[string]interface{}{
			"action": "upload",
			"reason": "no_remote_backup",
		})
		return nil
	}

	localSnapTime := c.loadSnapshotTime()
	remoteSnapTime := remoteSnap.SnapshotTime
	lastSyncTime := c.loadLastSyncTime(provider)

	// 首次接触该后端且本地墓碑会静默删掉远端项：跳过 AutoSync，请用户手动合并同步并确认
	if c.shouldSkipAutoSyncForTombstoneConflict(provider, remoteSnap) {
		log.Printf("[autoSyncProvider] skip %s: tombstone conflicts need manual sync confirmation", provider)
		c.emitSyncEvent("sync-status", map[string]interface{}{
			"action":   "skip",
			"reason":   "tombstone_conflict_needs_manual_sync",
			"provider": provider,
		})
		return errSyncNeedsManualTombstone
	}

	localConns := c.GetConnections()

	// 连接合并：重叠按 LastModified 取最新，单侧独有按 lastSyncTime 判断删除；墓碑传播真删
	localTombs := c.loadTombstoneStore()
	mergedConnTombs, mergedCredTombs, mergedPrunedBefore := mergeTombsWithPruneWatermark(
		localTombs.Connections, remoteSnap.DeletedConnections,
		localTombs.Credentials, remoteSnap.DeletedCredentials,
		localTombs.PrunedBefore, remoteSnap.TombstonePrunedBefore,
	)
	merged, dedupTombs := c.mergeWithDeletionPropagation(localConns, remoteSnap.Connections, lastSyncTime, mergedConnTombs)
	mergedConnTombs = pruneConnectionTombstones(mergeConnectionTombstones(mergedConnTombs, dedupTombs), merged)

	// 凭据合并
	var mergedCreds []Credential
	localCreds := c.GetCredentials()
	var credInferred []SyncTombstone
	if remoteSnap.HasCredentials {
		mergedCreds, credInferred = c.mergeCredentials(localCreds, remoteSnap.Credentials, lastSyncTime, mergedCredTombs)
	} else {
		mergedCreds, credInferred = c.mergeCredentials(localCreds, nil, lastSyncTime, mergedCredTombs)
	}
	mergedCredTombs = pruneCredentialTombstones(mergeCredentialTombstones(mergedCredTombs, credInferred), mergedCreds)

	// 快捷命令合并：重叠按 last_modified 取最新，单侧独有按 lastSyncTime 判断删除
	localQuickCmds := c.loadRawFile(c.quickCmdFile)
	mergedQuickCmds := localQuickCmds
	if remoteSnap.HasQuickCommands {
		mergedQuickCmds = c.mergeQuickCommands(localQuickCmds, remoteSnap.QuickCommands, lastSyncTime)
	}

	localAIProviders := c.GetAIProviderRegistry().Providers
	mergedAIProviders := localAIProviders
	if remoteSnap.HasAIProviders {
		mergedAIProviders = c.mergeAIProviders(localAIProviders, remoteSnap.AIProviders, lastSyncTime)
	}
	localAIGlobalSettings := c.localAIGlobalSettingsForSync()
	var mergedAIGlobalSettings aitypes.AIGlobalSettings
	var mergedAIGlobalSettingsPtr *aitypes.AIGlobalSettings
	if localAIGlobalSettings != nil {
		mergedAIGlobalSettings = *localAIGlobalSettings
		mergedAIGlobalSettingsPtr = &mergedAIGlobalSettings
	}
	if remoteSnap.HasAIGlobalSettings && (localAIGlobalSettings != nil || remoteSnap.AIGlobalSettings != nil) {
		mergedAIGlobalSettings = mergeAIGlobalSettings(mergedAIGlobalSettings, remoteSnap.AIGlobalSettings)
		mergedAIGlobalSettingsPtr = &mergedAIGlobalSettings
	}
	localProxyNodes := c.GetAIProxyNodes()
	mergedProxyNodes := localProxyNodes
	if remoteSnap.HasProxyNodes {
		mergedProxyNodes = c.mergeAIProxyNodes(localProxyNodes, remoteSnap.ProxyNodes, lastSyncTime)
	}

	// 本地有变化 → 保存
	quickChanged := remoteSnap.HasQuickCommands && !quickCmdsEqual(mergedQuickCmds, localQuickCmds)
	credsChanged := remoteSnap.HasCredentials && !credsEqual(mergedCreds, localCreds)
	aiProvidersChanged := remoteSnap.HasAIProviders && !aiProvidersEqual(mergedAIProviders, localAIProviders)
	aiGlobalSettingsChanged := remoteSnap.HasAIGlobalSettings && !aiGlobalSettingsEqual(mergedAIGlobalSettingsPtr, localAIGlobalSettings)
	proxyNodesChanged := remoteSnap.HasProxyNodes && !aiProxyNodesEqual(mergedProxyNodes, localProxyNodes)
	tombLocalChanged := !tombstonesEqual(mergedConnTombs, localTombs.Connections) ||
		!tombstonesEqual(mergedCredTombs, localTombs.Credentials) ||
		mergedPrunedBefore != localTombs.PrunedBefore
	localChanged := !connsEqual(merged, localConns) || quickChanged || credsChanged || aiProvidersChanged || aiGlobalSettingsChanged || proxyNodesChanged || tombLocalChanged

	// 云端有变化 → 需要上传
	cloudQuickChanged := remoteSnap.HasQuickCommands && !quickCmdsEqual(mergedQuickCmds, remoteSnap.QuickCommands)
	cloudCredsChanged := remoteSnap.HasCredentials && !credsEqual(mergedCreds, remoteSnap.Credentials)
	cloudAIProvidersChanged := remoteSnap.HasAIProviders && !aiProvidersEqual(mergedAIProviders, remoteSnap.AIProviders)
	cloudAIGlobalSettingsChanged := remoteSnap.HasAIGlobalSettings && !aiGlobalSettingsEqual(mergedAIGlobalSettingsPtr, remoteSnap.AIGlobalSettings)
	if cloudAIGlobalSettingsChanged {
		log.Printf("[autoSyncProvider] aiGlobal diff %s", aiGlobalSettingsDiffSummary(mergedAIGlobalSettingsPtr, remoteSnap.AIGlobalSettings))
	}
	cloudProxyNodesChanged := remoteSnap.HasProxyNodes && !aiProxyNodesEqual(mergedProxyNodes, remoteSnap.ProxyNodes)
	cloudConnsChanged := !connsEqual(merged, remoteSnap.Connections)
	cloudTombChanged := !tombstonesEqual(mergedConnTombs, remoteSnap.DeletedConnections) ||
		!tombstonesEqual(mergedCredTombs, remoteSnap.DeletedCredentials) ||
		mergedPrunedBefore != remoteSnap.TombstonePrunedBefore
	cloudChanged := cloudConnsChanged || cloudQuickChanged || cloudCredsChanged || cloudAIProvidersChanged || cloudAIGlobalSettingsChanged || cloudProxyNodesChanged || cloudTombChanged

	// 无变化 → 静默跳过
	if !localChanged && !cloudChanged {
		c.recordSyncCompleted(provider)
		return nil
	}

	// 同步期间本地数据又被改过：本轮基于旧快照算出的 merged 会覆盖新改动，放弃并补跑；
	// 返回错误让手动入口知道自己没提交，不能显示为成功
	if c.syncDataVersion.Load() != version {
		log.Printf("[autoSyncProvider] local data changed during sync, skip stale writeback")
		c.syncPending.Store(true)
		return errSyncStale
	}

	// 确定同步方向（用于前端通知）
	var action string
	if cloudChanged && localChanged {
		action = "merge"
	} else if cloudChanged {
		action = "upload"
	} else {
		action = "download"
	}
	if localChanged {
		c.mu.Lock()
		// 持锁复查代次：检查放锁外时，检查后用户刚保存的新改动仍会被旧 merged 覆盖
		if c.syncDataVersion.Load() != version {
			c.mu.Unlock()
			c.syncPending.Store(true)
			return errSyncStale
		}
		if err := c.saveConnectionsFile(merged); err != nil {
			c.mu.Unlock()
			return fmt.Errorf("保存连接失败：%w", err)
		}
		c.connCacheDirty = true
		if err := c.saveTombstoneStore(syncTombstoneStore{Connections: mergedConnTombs, Credentials: mergedCredTombs, PrunedBefore: mergedPrunedBefore}); err != nil {
			c.mu.Unlock()
			return fmt.Errorf("保存同步墓碑失败：%w", err)
		}
		if credsChanged || tombLocalChanged {
			if err := c.saveCredentialsFile(mergedCreds); err != nil {
				c.mu.Unlock()
				return fmt.Errorf("保存凭据失败：%w", err)
			}
			c.credCacheDirty = true
		}
		if quickChanged {
			// staleness check: 重读文件确认没有被并发 SaveQuickCommands 覆盖
			// ponytail: 已持写锁，不能再调 loadRawFile（它会 RLock 自死锁），直接 os.ReadFile
			data, _ := os.ReadFile(c.quickCmdFile)
			if quickCmdsEqual(string(data), localQuickCmds) {
				if err := atomicfile.Write(c.quickCmdFile, []byte(mergedQuickCmds), 0600); err != nil {
					c.mu.Unlock()
					return fmt.Errorf("保存快捷命令失败：%w", err)
				}
			}
		}
		c.mu.Unlock()
		if aiProvidersChanged {
			if err := c.SaveAIProviderRegistry(aitypes.AIProviderRegistry{Providers: mergedAIProviders}); err != nil {
				return fmt.Errorf("保存 AI 供应商失败：%w", err)
			}
		}
		if aiGlobalSettingsChanged {
			if err := c.SaveAIGlobalSettings(mergedAIGlobalSettings); err != nil {
				return fmt.Errorf("保存 AI 全局设置失败：%w", err)
			}
		}
		if proxyNodesChanged {
			if err := c.SaveAIProxyNodes(mergedProxyNodes); err != nil {
				return fmt.Errorf("保存 AI 代理节点失败：%w", err)
			}
		}
		c.CleanupOrphanedHistory()
		// 连接顺序已落盘：立即记录来源，后续上传失败重试也能继承该判定
		c.noteSyncOrderOutcome(localConns, remoteSnap.Connections)
	}

	// 云端有变化 → 上传（显式带合并墓碑，避免仅读本地文件时漏掉）
	syncTimeUpdated := false
	if cloudChanged {
		c.bumpSnapshotTime()
		syncTimeUpdated = true
		uploadSnap := c.localSyncSnapshot()
		uploadSnap.Connections = merged
		uploadSnap.Credentials = mergedCreds
		uploadSnap.QuickCommands = mergedQuickCmds
		uploadSnap.AIProviders = mergedAIProviders
		if mergedAIGlobalSettingsPtr != nil {
			uploadSnap.AIGlobalSettings = mergedAIGlobalSettingsPtr
		}
		uploadSnap.ProxyNodes = mergedProxyNodes
		uploadSnap.DeletedConnections = mergedConnTombs
		uploadSnap.DeletedCredentials = mergedCredTombs
		uploadSnap.TombstonePrunedBefore = mergedPrunedBefore
		uploadSnap.SnapshotTime = c.loadSnapshotTime()
		if _, berr := c.uploadSnapshot(s, uploadSnap, c.GetRecoveryPassword(), maxBackups, true); berr != nil {
			return fmt.Errorf("上传合并快照失败: %w", berr)
		}
	} else if localChanged {
		c.bumpSnapshotTime()
		syncTimeUpdated = true
	}

	// 仅在本轮没有生成新本地快照时，才用较新的远端时间校准本地时间戳。
	if !syncTimeUpdated && remoteSnapTime > localSnapTime {
		atomicfile.Write(c.syncTimeFile, []byte(fmt.Sprintf("%d", remoteSnapTime)), 0600)
	}
	// 本地写回路径已在落盘时记录来源；此处兜底「仅上传、无本地写回」的轮次
	c.noteSyncOrderOutcome(localConns, remoteSnap.Connections)
	c.recordSyncCompleted(provider)

	c.emitSyncEvent("sync-status", map[string]interface{}{
		"action":       action,
		"localCount":   len(localConns),
		"remoteCount":  len(remoteSnap.Connections),
		"mergedCount":  len(merged),
		"localChanged": localChanged,
		"cloudChanged": cloudChanged,
	})

	return nil
}

// getSyncProviders 返回当前同步模式下所有已配置的提供商及初始化失败。
func (c *ConfigManager) getSyncProviders() ([]providerEntry, []providerFailure) {
	if c.syncProvidersForTest != nil {
		return c.syncProvidersForTest()
	}
	return c.configuredSyncProviders(c.GetSyncMode())
}

func (c *ConfigManager) configuredSyncProviders(mode string) ([]providerEntry, []providerFailure) {
	var entries []providerEntry
	var failures []providerFailure
	add := func(id string, configured bool, storageFn func() (RemoteStorage, int, error)) {
		if !configured || (mode != id && mode != "all") {
			return
		}
		s, max, err := storageFn()
		if err != nil {
			failures = append(failures, providerFailure{provider: id, err: err})
			return
		}
		entries = append(entries, providerEntry{provider: id, storage: s, maxBackups: max})
	}

	webdav := c.GetWebdavConfig()
	r2 := c.GetR2Config()
	ftpConfig := c.GetFTPConfig()
	sftpConfig := c.GetSFTPConfig()
	add("webdav", webdav != nil && webdav["url"] != "", c.newWebdavStorage)
	add("r2", r2 != nil && r2.Bucket != "" && r2.Endpoint != "", c.newR2Storage)
	add("ftp", ftpConfig != nil && ftpConfig.Host != "", c.newFTPStorage)
	add("sftp", sftpConfig != nil && sftpConfig.Host != "", c.newSFTPStorage)
	return entries, failures
}

type providerEntry struct {
	provider   string
	storage    RemoteStorage
	maxBackups int
}

type providerFailure struct {
	provider string
	err      error
}

func providerFailuresError(failures []providerFailure) error {
	if len(failures) == 0 {
		return nil
	}
	errs := make([]error, 0, len(failures))
	for _, failure := range failures {
		errs = append(errs, fmt.Errorf("%s: %w", failure.provider, failure.err))
	}
	return errors.Join(errs...)
}

func (c *ConfigManager) emitSyncFailure(provider string, err error) {
	if err == nil {
		return
	}
	payload := map[string]interface{}{"provider": provider, "error": err.Error(), "category": "sync"}
	if errors.Is(err, errRecoveryPassword) {
		payload["category"] = "password"
		payload["reason"] = "recovery_password_incorrect"
	} else if reason, ok := syncTrustFailureReason(err); ok {
		payload["category"] = "trust"
		payload["reason"] = reason
	}
	c.emitSyncEvent("sync-failed", payload)
}

func (c *ConfigManager) SyncAllProviders() (map[string]interface{}, error) {
	providers, failures := c.getSyncProviders()
	if err := providerFailuresError(failures); err != nil {
		closeProviders(providers)
		return nil, err
	}
	return c.syncAllProviders(providers, c.GetRecoveryPassword())
}

// SyncWithRecoveryPassword 先用候选密码纯读取预检；确认可解最新备份后持久化，再进入同次严格同步。
func (c *ConfigManager) SyncWithRecoveryPassword(password string) (map[string]interface{}, error) {
	providers, failures := c.getSyncProviders()
	if err := providerFailuresError(failures); err != nil {
		closeProviders(providers)
		return nil, err
	}
	if len(providers) == 0 {
		return nil, errors.New("没有可用同步目标")
	}
	for _, p := range providers {
		_, err := c.fetchLatestBackup(p.storage, password)
		if isNoBackupError(err) {
			continue
		}
		if err != nil {
			closeProviders(providers)
			return nil, fmt.Errorf("%s 密码预检失败：%w", p.provider, err)
		}
	}
	if err := c.SetRecoveryPassword(password); err != nil {
		closeProviders(providers)
		return nil, fmt.Errorf("保存恢复密码失败：%w", err)
	}
	if c.GetSyncMode() == "all" {
		return c.syncAllProviders(providers, password, true)
	}
	defer closeProviders(providers)
	return c.syncFromProvider(providers[0].storage, providers[0].maxBackups, password, providers[0].provider)
}

// ChangeRecoveryPassword 对当前同步模式目标预检成功后，以新密码各上传一次合并快照，最后持久化密码。
// 空密码表示关闭加密（改明文）。未选用的后端（如配了 FTP 但模式是 WebDAV）不会参与。
// 某后端最新备份损坏/不可读时跳过该端合并，仍尽量用本机+可读端合并后回写，避免单端坏文件卡死关加密。
func (c *ConfigManager) ChangeRecoveryPassword(newPassword string) error {
	newPassword = normalizeRecoveryPassword(newPassword)
	providers, failures := c.getSyncProviders()
	if err := providerFailuresError(failures); err != nil {
		closeProviders(providers)
		return err
	}
	if len(providers) == 0 {
		return c.SetRecoveryPassword(newPassword)
	}
	defer closeProviders(providers)

	oldPassword := c.GetRecoveryPassword()
	remoteSnaps := make([]*SyncSnapshot, 0, len(providers))
	for _, p := range providers {
		snap, oldErr := c.fetchLatestBackup(p.storage, oldPassword)
		if errors.Is(oldErr, errRecoveryPassword) {
			var newErr error
			snap, newErr = c.fetchLatestBackup(p.storage, newPassword)
			if errors.Is(newErr, errRecoveryPassword) {
				return fmt.Errorf("%w：%s 的云端备份无法使用旧密码或新密码解密", errRecoveryPasswordResetRequired, p.provider)
			}
			oldErr = newErr
		}
		if isNoBackupError(oldErr) {
			continue
		}
		if oldErr != nil {
			// 传输/网络错误仍失败；备份内容损坏（截断、Base64 坏）跳过该端，避免关加密被坏文件卡住
			if isUnreadableBackupContentError(oldErr) {
				log.Printf("[ChangeRecoveryPassword] %s 预检跳过损坏备份：%v", p.provider, oldErr)
				continue
			}
			return fmt.Errorf("%s 预检失败：%w", p.provider, oldErr)
		}
		remoteSnaps = append(remoteSnaps, snap)
	}

	merged := c.localSyncSnapshot()
	for _, snap := range remoteSnaps {
		mergeSnapshot(c, merged, snap)
	}
	merged.SnapshotTime = time.Now().UnixMilli()
	return c.uploadRecoveryPasswordSnapshot(providers, merged, newPassword, true)
}

// ResetRecoveryPassword 放弃读取云端，以本机快照覆盖当前同步模式目标。
func (c *ConfigManager) ResetRecoveryPassword(newPassword string) error {
	newPassword = normalizeRecoveryPassword(newPassword)
	providers, failures := c.getSyncProviders()
	if err := providerFailuresError(failures); err != nil {
		closeProviders(providers)
		return err
	}
	if len(providers) == 0 {
		return c.SetRecoveryPassword(newPassword)
	}
	defer closeProviders(providers)

	snap := c.localSyncSnapshot()
	snap.SnapshotTime = time.Now().UnixMilli()
	return c.uploadRecoveryPasswordSnapshot(providers, snap, newPassword, false)
}

func (c *ConfigManager) uploadRecoveryPasswordSnapshot(providers []providerEntry, snap *SyncSnapshot, password string, persistSnapshot bool) error {
	var uploaded []uploadedSnapshot
	for _, p := range providers {
		result, err := c.uploadSnapshot(p.storage, snap, password, 0, true)
		name := snapshotUploadPath(result)
		if err == nil && name != "" {
			uploaded = append(uploaded, uploadedSnapshot{p.storage, name})
			continue
		}
		if name != "" {
			_ = p.storage.DeleteFile(name)
		}
		rollbackUploadedSnapshots(uploaded)
		if err == nil {
			err = errors.New("上传结果缺少备份文件名")
		}
		return fmt.Errorf("%s 上传新密码快照失败：%w", p.provider, err)
	}
	if persistSnapshot {
		if err := c.persistSyncSnapshot(snap); err != nil {
			rollbackUploadedSnapshots(uploaded)
			return err
		}
	}
	if err := c.SetRecoveryPassword(password); err != nil {
		rollbackUploadedSnapshots(uploaded)
		return fmt.Errorf("保存恢复密码失败：%w", err)
	}
	names := make([]string, 0, len(providers))
	for _, p := range providers {
		names = append(names, p.provider)
	}
	c.recordSyncCompleted(names...)
	return nil
}

type uploadedSnapshot struct {
	storage RemoteStorage
	name    string
}

func snapshotUploadPath(result map[string]interface{}) string {
	if result == nil {
		return ""
	}
	name, _ := result["path"].(string)
	return name
}

func rollbackUploadedSnapshots(uploaded []uploadedSnapshot) {
	for _, file := range uploaded {
		_ = file.storage.DeleteFile(file.name)
	}
}

func closeProviders(providers []providerEntry) {
	for _, p := range providers {
		if closer, ok := p.storage.(storageCloser); ok {
			_ = closer.Close()
		}
	}
}

func ensureProvidersRemoteDirs(providers []providerEntry) error {
	var errs []string
	for _, p := range providers {
		ensurer, ok := p.storage.(remoteDirEnsurer)
		if !ok {
			continue
		}
		if err := ensurer.EnsureRemoteDir(); err != nil {
			errs = append(errs, fmt.Sprintf("%s: 重建远程目录失败: %v", p.provider, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}
