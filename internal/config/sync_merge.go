package config

import (
	"errors"
	"fmt"
	"lumeterm/internal/aitypes"
	"reflect"
	"strings"
	"time"
)

// dedupTombstoneAt 给 host 去重挤掉的 id 生成 deleted_at：必须严格大于双方 LastModified，
// 否则 shouldDrop / 对端旧节点可能再次把被挤掉的 id 当新增加回来。
func dedupTombstoneAt(a, b int64) int64 {
	at := time.Now().UnixMilli()
	if a > b {
		b = a
	}
	if at <= b {
		return b + 1
	}
	return at
}

// inferredDeleteTombstoneAt 为「按 lastSync 判删」补墓碑时间：必须 > LastModified，
// 否则 shouldDrop 不成立，下一轮仍可能把该项当新增加回来。
func inferredDeleteTombstoneAt(lastModified, lastSyncTime int64) int64 {
	at := time.Now().UnixMilli()
	floor := lastModified
	if lastSyncTime > floor {
		floor = lastSyncTime
	}
	if at <= floor {
		return floor + 1
	}
	return at
}

// remoteOrderNewer 判断合并顺序骨架是否取远端：比较公共 ID 两侧 LastModified 的最大值。
func remoteOrderNewer(localConns, remoteConns []Connection) bool {
	remoteMap := make(map[string]Connection, len(remoteConns))
	for _, rc := range remoteConns {
		remoteMap[rc.ID] = rc
	}
	var localMax, remoteMax int64
	for _, lc := range localConns {
		rc, ok := remoteMap[lc.ID]
		if !ok {
			continue
		}
		if lc.LastModified > localMax {
			localMax = lc.LastModified
		}
		if rc.LastModified > remoteMax {
			remoteMax = rc.LastModified
		}
	}
	return remoteMax > localMax
}

// mergeWithDeletionPropagation 合并本地和云端连接：
// 1. 重叠连接（两边都有）→ 按 per-connection LastModified 取最新
// 2. 单侧独有 → LastModified > lastSyncTime 则保留（新增），否则删除并写墓碑
// 3. 若 tombstones 中 deleted_at 新于节点 LastModified，则删除（跨后端/设备真删）
// 4. host:port+username 去重挤掉的 id → 写入 dedupTombs，避免对端再复活
// 5. 顺序骨架取公共 ID 中 LastModified 较新的一侧（重排会 bump LM），让新顺序同步到对端
// 返回值 dedupTombs 需并入调用方的连接墓碑列表。
func (c *ConfigManager) mergeWithDeletionPropagation(localConns, remoteConns []Connection, lastSyncTime int64, tombstones ...[]SyncTombstone) (mergedOut []Connection, dedupTombs []SyncTombstone) {
	deleted := map[string]int64{}
	for _, list := range tombstones {
		deleted = mergeTombstoneMaps(deleted, tombstoneMap(list))
	}
	shouldDrop := func(id string, lm int64) bool {
		at, ok := deleted[id]
		// 墓碑时间 >= 节点时间即删除；相等时也算删除，避免同毫秒/整表 touch 后复活
		return ok && at >= lm
	}
	// 启发式删除（单侧独有且 LM<=lastSync）必须落墓碑，否则会上传「人没了、墓碑也空」的包，对端又复活。
	noteInferredDelete := func(id string, lm int64) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		at := inferredDeleteTombstoneAt(lm, lastSyncTime)
		if prev, ok := deleted[id]; ok && prev >= at {
			return
		}
		deleted[id] = at
		dedupTombs = append(dedupTombs, SyncTombstone{ID: id, DeletedAt: at})
	}

	remoteMap := make(map[string]Connection, len(remoteConns))
	for _, rc := range remoteConns {
		remoteMap[rc.ID] = rc
	}
	localMap := make(map[string]Connection, len(localConns))
	for _, lc := range localConns {
		localMap[lc.ID] = lc
	}

	// 顺序骨架：取公共 ID 中 LastModified 较新的一侧。重排会 bump 所有连接的
	// LastModified，因此另一端的合并会采用新顺序，而不只是保留本地旧顺序。
	first, second := localConns, remoteConns
	firstPeer, secondPeer := remoteMap, localMap
	if remoteOrderNewer(localConns, remoteConns) {
		first, second = remoteConns, localConns
		firstPeer, secondPeer = localMap, remoteMap
	}

	merged := make([]Connection, 0, len(localConns)+len(remoteConns))
	added := make(map[string]bool)

	processConnection := func(conn Connection, peerMap map[string]Connection) {
		if added[conn.ID] {
			return
		}
		if peer, hasPeer := peerMap[conn.ID]; hasPeer {
			chosen := conn
			if peer.LastModified > chosen.LastModified {
				chosen = peer
			}
			if !shouldDrop(chosen.ID, chosen.LastModified) {
				merged = append(merged, chosen)
			}
		} else if conn.LastModified > lastSyncTime {
			if !shouldDrop(conn.ID, conn.LastModified) {
				merged = append(merged, conn)
			}
		} else if !shouldDrop(conn.ID, conn.LastModified) {
			// 单侧独有且视为已删除：补墓碑，防止对端再合回来
			noteInferredDelete(conn.ID, conn.LastModified)
		}
		added[conn.ID] = true
	}

	for _, conn := range first {
		processConnection(conn, firstPeer)
	}
	for _, conn := range second {
		processConnection(conn, secondPeer)
	}

	// host:port+username 去重（按 LastModified 保留最新的）。
	// 业务上同一账号同一入口视为同一节点，避免多端新增产生重复节点。
	// 被挤掉的 id 记墓碑，否则对端仍带着旧 id 时会在下一轮合并中复活。
	type hpKey struct {
		host string
		port int
		user string
	}
	hostPortMap := make(map[hpKey]int)
	var deduped []Connection
	for _, v := range merged {
		key := hpKey{v.Host, v.Port, v.Username}
		if idx, ok := hostPortMap[key]; ok {
			kept := deduped[idx]
			if v.LastModified > kept.LastModified {
				if kept.ID != "" && kept.ID != v.ID {
					dedupTombs = append(dedupTombs, SyncTombstone{ID: kept.ID, DeletedAt: dedupTombstoneAt(kept.LastModified, v.LastModified)})
				}
				deduped[idx] = v
			} else if v.ID != "" && v.ID != kept.ID {
				dedupTombs = append(dedupTombs, SyncTombstone{ID: v.ID, DeletedAt: dedupTombstoneAt(v.LastModified, kept.LastModified)})
			}
		} else {
			hostPortMap[key] = len(deduped)
			deduped = append(deduped, v)
		}
	}
	return deduped, dedupTombs
}

// mergeCredentials 合并本地和云端凭据；启发式删除同样补墓碑（第二返回值）。
func (c *ConfigManager) mergeCredentials(localCreds, remoteCreds []Credential, lastSyncTime int64, tombstones ...[]SyncTombstone) (mergedOut []Credential, inferredTombs []SyncTombstone) {
	deleted := map[string]int64{}
	for _, list := range tombstones {
		deleted = mergeTombstoneMaps(deleted, tombstoneMap(list))
	}
	shouldDrop := func(id string, lm int64) bool {
		at, ok := deleted[id]
		// 墓碑时间 >= 节点时间即删除；相等时也算删除，避免同毫秒/整表 touch 后复活
		return ok && at >= lm
	}
	noteInferredDelete := func(id string, lm int64) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		at := inferredDeleteTombstoneAt(lm, lastSyncTime)
		if prev, ok := deleted[id]; ok && prev >= at {
			return
		}
		deleted[id] = at
		inferredTombs = append(inferredTombs, SyncTombstone{ID: id, DeletedAt: at})
	}

	remoteMap := make(map[string]Credential, len(remoteCreds))
	for _, rc := range remoteCreds {
		remoteMap[rc.ID] = rc
	}

	merged := make([]Credential, 0, len(localCreds)+len(remoteCreds))
	added := make(map[string]bool)

	for _, lc := range localCreds {
		if added[lc.ID] {
			continue
		}
		if rc, hasRemote := remoteMap[lc.ID]; hasRemote {
			chosen := lc
			if rc.LastModified > lc.LastModified {
				chosen = rc
			}
			if !shouldDrop(chosen.ID, chosen.LastModified) {
				merged = append(merged, chosen)
			}
			added[lc.ID] = true
		} else {
			if lc.LastModified > lastSyncTime && !shouldDrop(lc.ID, lc.LastModified) {
				merged = append(merged, lc)
			} else if !shouldDrop(lc.ID, lc.LastModified) {
				noteInferredDelete(lc.ID, lc.LastModified)
			}
			added[lc.ID] = true
		}
	}
	for _, rc := range remoteCreds {
		if !added[rc.ID] {
			if rc.LastModified > lastSyncTime && !shouldDrop(rc.ID, rc.LastModified) {
				merged = append(merged, rc)
			} else if !shouldDrop(rc.ID, rc.LastModified) {
				noteInferredDelete(rc.ID, rc.LastModified)
			}
			added[rc.ID] = true
		}
	}
	return merged, inferredTombs
}

func tombstonesEqual(a, b []SyncTombstone) bool {
	return reflect.DeepEqual(tombstoneMap(a), tombstoneMap(b))
}

func mergeTombstoneLists(local, remote []SyncTombstone) []SyncTombstone {
	return tombstonesFromMap(mergeTombstoneMaps(tombstoneMap(local), tombstoneMap(remote)))
}

func mergeConnectionTombstones(local, remote []SyncTombstone) []SyncTombstone {
	return mergeTombstoneLists(local, remote)
}

func mergeCredentialTombstones(local, remote []SyncTombstone) []SyncTombstone {
	return mergeTombstoneLists(local, remote)
}

// mergeTombsWithPruneWatermark 合并墓碑并应用清理水位线：
// prunedBefore = max(local, remote)；丢弃 deleted_at < prunedBefore 的项。
// 这样「清理删除记录」后，对端旧墓碑不会再被并回来。
func mergeTombsWithPruneWatermark(localConn, remoteConn, localCred, remoteCred []SyncTombstone, localPB, remotePB int64) (conn, cred []SyncTombstone, prunedBefore int64) {
	prunedBefore = localPB
	if remotePB > prunedBefore {
		prunedBefore = remotePB
	}
	conn = filterTombstonesNotBefore(mergeConnectionTombstones(localConn, remoteConn), prunedBefore)
	cred = filterTombstonesNotBefore(mergeCredentialTombstones(localCred, remoteCred), prunedBefore)
	return conn, cred, prunedBefore
}

// pruneTombstonesByAlive 去掉「仍存在且 LastModified > deleted_at」对应的墓碑。
// 仅当节点严格新于删除时间才视为重建；相等时间戳不能清墓碑，否则会复活。
func pruneTombstonesByAlive(tombs []SyncTombstone, alive map[string]int64) []SyncTombstone {
	m := tombstoneMap(tombs)
	for id, at := range m {
		if lm, ok := alive[id]; ok && lm > at {
			delete(m, id)
		}
	}
	return tombstonesFromMap(m)
}

func pruneConnectionTombstones(tombs []SyncTombstone, conns []Connection) []SyncTombstone {
	alive := make(map[string]int64, len(conns))
	for _, c := range conns {
		alive[c.ID] = c.LastModified
	}
	return pruneTombstonesByAlive(tombs, alive)
}

func pruneCredentialTombstones(tombs []SyncTombstone, creds []Credential) []SyncTombstone {
	alive := make(map[string]int64, len(creds))
	for _, c := range creds {
		alive[c.ID] = c.LastModified
	}
	return pruneTombstonesByAlive(tombs, alive)
}

func (c *ConfigManager) mergeAIProviders(localProviders, remoteProviders []aitypes.AIProviderProfile, lastSyncTime int64) []aitypes.AIProviderProfile {
	if remoteProviders == nil {
		return localProviders
	}
	remoteMap := make(map[string]aitypes.AIProviderProfile, len(remoteProviders))
	for _, p := range remoteProviders {
		remoteMap[p.ID] = p
	}
	merged := make([]aitypes.AIProviderProfile, 0, len(localProviders)+len(remoteProviders))
	added := make(map[string]bool)
	for _, lp := range localProviders {
		if added[lp.ID] {
			continue
		}
		if rp, hasRemote := remoteMap[lp.ID]; hasRemote {
			if lp.UpdatedAt >= rp.UpdatedAt {
				merged = append(merged, lp)
			} else {
				merged = append(merged, rp)
			}
		} else if lp.UpdatedAt > lastSyncTime {
			merged = append(merged, lp)
		}
		added[lp.ID] = true
	}
	for _, rp := range remoteProviders {
		if !added[rp.ID] {
			if rp.UpdatedAt > lastSyncTime {
				merged = append(merged, rp)
			}
			added[rp.ID] = true
		}
	}
	return merged
}

func (c *ConfigManager) mergeAIProxyNodes(localNodes, remoteNodes []aitypes.AIProxyNode, lastSyncTime int64) []aitypes.AIProxyNode {
	if remoteNodes == nil {
		return localNodes
	}
	remoteMap := make(map[string]aitypes.AIProxyNode, len(remoteNodes))
	for _, n := range remoteNodes {
		remoteMap[n.ID] = n
	}
	merged := make([]aitypes.AIProxyNode, 0, len(localNodes)+len(remoteNodes))
	added := make(map[string]bool)
	for _, ln := range localNodes {
		if added[ln.ID] {
			continue
		}
		if rn, hasRemote := remoteMap[ln.ID]; hasRemote {
			if ln.UpdatedAt >= rn.UpdatedAt {
				merged = append(merged, ln)
			} else {
				merged = append(merged, rn)
			}
		} else if ln.UpdatedAt > lastSyncTime {
			merged = append(merged, ln)
		}
		added[ln.ID] = true
	}
	for _, rn := range remoteNodes {
		if !added[rn.ID] {
			if rn.UpdatedAt > lastSyncTime {
				merged = append(merged, rn)
			}
			added[rn.ID] = true
		}
	}
	return merged
}

// TombstoneConflictItem 预检：本地墓碑会从目标云删掉的项。
type TombstoneConflictItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Host string `json:"host,omitempty"`
}

// TombstoneConflictPreview 合并同步前预检结果：先读远端再算「墓碑 ∩ 远端仍在」。
type TombstoneConflictPreview struct {
	Providers              []string                `json:"providers"`
	WouldDeleteConnections []TombstoneConflictItem `json:"wouldDeleteConnections"`
	WouldDeleteCredentials []TombstoneConflictItem `json:"wouldDeleteCredentials"`
}

// PreviewTombstoneConflicts 先 fetch 当前同步模式对应后端，再列出本地墓碑会删掉的远端项。
// 无远端备份或无冲突时返回空列表（不弹窗）。
func (c *ConfigManager) PreviewTombstoneConflicts() (TombstoneConflictPreview, error) {
	var out TombstoneConflictPreview
	providers, failures := c.getSyncProviders()
	defer closeProviders(providers)
	if len(failures) > 0 && len(providers) == 0 {
		return out, providerFailuresError(failures)
	}
	store := c.loadTombstoneStore()
	connTombs := filterTombstonesNotBefore(store.Connections, store.PrunedBefore)
	credTombs := filterTombstonesNotBefore(store.Credentials, store.PrunedBefore)
	if len(connTombs) == 0 && len(credTombs) == 0 {
		return out, nil
	}
	connMap := tombstoneMap(connTombs)
	credMap := tombstoneMap(credTombs)
	seenConn := map[string]bool{}
	seenCred := map[string]bool{}
	password := c.GetRecoveryPassword()

	for _, p := range providers {
		out.Providers = append(out.Providers, p.provider)
		remote, err := c.fetchLatestBackup(p.storage, password)
		if err != nil {
			if isNoBackupError(err) {
				continue
			}
			return out, fmt.Errorf("%s 读取失败：%w", p.provider, err)
		}
		if remote == nil {
			continue
		}
		for _, rc := range remote.Connections {
			at, ok := connMap[rc.ID]
			if !ok || seenConn[rc.ID] {
				continue
			}
			// 与 shouldDrop 一致：deleted_at >= last_modified 才会被墓碑删掉
			if at < rc.LastModified {
				continue
			}
			seenConn[rc.ID] = true
			name := strings.TrimSpace(rc.Name)
			if name == "" {
				name = rc.Host
			}
			out.WouldDeleteConnections = append(out.WouldDeleteConnections, TombstoneConflictItem{
				ID: rc.ID, Name: name, Host: rc.Host,
			})
		}
		if remote.HasCredentials || len(remote.Credentials) > 0 {
			for _, rc := range remote.Credentials {
				at, ok := credMap[rc.ID]
				if !ok || seenCred[rc.ID] {
					continue
				}
				if at < rc.LastModified {
					continue
				}
				seenCred[rc.ID] = true
				name := strings.TrimSpace(rc.Name)
				if name == "" {
					name = rc.ID
				}
				out.WouldDeleteCredentials = append(out.WouldDeleteCredentials, TombstoneConflictItem{
					ID: rc.ID, Name: name,
				})
			}
		}
	}
	return out, nil
}

// ClearTombstoneConflicts 放弃对指定 id 的删除意图（保留云端项时调用），再同步即可留下远端数据。
func (c *ConfigManager) ClearTombstoneConflicts(connectionIDs, credentialIDs []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearConnectionTombstonesLocked(connectionIDs)
	c.clearCredentialTombstonesLocked(credentialIDs)
}

// remoteHasTombstoneConflicts 本地墓碑是否会删掉远端仍存在的连接/凭据（与 shouldDrop 一致）。
func remoteHasTombstoneConflicts(remote *SyncSnapshot, connTombs, credTombs []SyncTombstone) bool {
	if remote == nil {
		return false
	}
	connMap := tombstoneMap(connTombs)
	credMap := tombstoneMap(credTombs)
	if len(connMap) == 0 && len(credMap) == 0 {
		return false
	}
	for _, rc := range remote.Connections {
		if at, ok := connMap[rc.ID]; ok && at >= rc.LastModified {
			return true
		}
	}
	if remote.HasCredentials || len(remote.Credentials) > 0 {
		for _, rc := range remote.Credentials {
			if at, ok := credMap[rc.ID]; ok && at >= rc.LastModified {
				return true
			}
		}
	}
	return false
}

// shouldSkipAutoSyncForTombstoneConflict 首次接触该后端且墓碑会静默删远端项时，跳过 AutoSync，改由手动同步确认。
func (c *ConfigManager) shouldSkipAutoSyncForTombstoneConflict(provider string, remote *SyncSnapshot) bool {
	if c.loadLastSyncTime(provider) != 0 {
		return false
	}
	store := c.loadTombstoneStore()
	connTombs := filterTombstonesNotBefore(store.Connections, store.PrunedBefore)
	credTombs := filterTombstonesNotBefore(store.Credentials, store.PrunedBefore)
	return remoteHasTombstoneConflicts(remote, connTombs, credTombs)
}

// PruneSyncTombstones 按天数清理本地删除记录，并上传到当前同步模式对应的后端，避免下次同步又从云端并回来。
// days <= 0：清理全部；days > 0：清理 deleted_at 早于「现在 - days 天」的记录。
// 自动同步模式为 all 时推全部已配置后端；为 r2/webdav 等时只推该后端。
func (c *ConfigManager) PruneSyncTombstones(days int) (SyncTombstonePruneResult, error) {
	var result SyncTombstonePruneResult
	store := c.loadTombstoneStore()
	beforeConn := len(tombstoneMap(store.Connections))
	beforeCred := len(tombstoneMap(store.Credentials))

	clearAll := days <= 0
	var cutoff int64
	if !clearAll {
		cutoff = time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
	}
	var removedConn, removedCred int
	beforeConnList := append([]SyncTombstone(nil), store.Connections...)
	beforeCredList := append([]SyncTombstone(nil), store.Credentials...)
	store.Connections, removedConn = pruneTombstonesOlderThan(store.Connections, cutoff, clearAll)
	store.Credentials, removedCred = pruneTombstonesOlderThan(store.Credentials, cutoff, clearAll)
	// 推进清理水位线：之后合并时丢弃更早的远端墓碑，避免「清理后又被对端并回来」
	if removedConn > 0 || removedCred > 0 {
		var pb int64
		if clearAll {
			pb = time.Now().UnixMilli()
			if m := maxTombstoneDeletedAt(beforeConnList, beforeCredList); m >= pb {
				pb = m + 1
			}
		} else {
			pb = cutoff
		}
		if pb > store.PrunedBefore {
			store.PrunedBefore = pb
		}
	}
	result.RemovedConnections = removedConn
	result.RemovedCredentials = removedCred
	result.RemainingConnections = len(tombstoneMap(store.Connections))
	result.RemainingCredentials = len(tombstoneMap(store.Credentials))

	if removedConn == 0 && removedCred == 0 {
		// 没有变化时仍返回当前条数，方便前端刷新
		if result.RemainingConnections == 0 {
			result.RemainingConnections = beforeConn
		}
		if result.RemainingCredentials == 0 {
			result.RemainingCredentials = beforeCred
		}
		return result, nil
	}
	if err := c.saveTombstoneStore(store); err != nil {
		return result, fmt.Errorf("保存删除记录失败：%w", err)
	}

	// 只推当前同步模式对应的后端：选 R2 就只上 R2，不会去碰已配置但未选用的 FTP/WebDAV。
	// 模式为 all 时再推全部；单个后端失败不整单回滚（本地已清完），汇总错误返回。
	providers, failures := c.getSyncProviders()
	defer closeProviders(providers)
	password := c.GetRecoveryPassword()
	c.bumpSnapshotTime()
	var uploadErrs []error
	for _, failure := range failures {
		uploadErrs = append(uploadErrs, fmt.Errorf("%s: %w", failure.provider, failure.err))
	}
	for _, p := range providers {
		// 清理删除记录：严格按本机已裁剪的墓碑上传，禁止再与远端并集
		if _, err := c.uploadSnapshot(p.storage, c.localSyncSnapshot(), password, p.maxBackups, false); err != nil {
			uploadErrs = append(uploadErrs, fmt.Errorf("%s 上传失败：%w", p.provider, err))
			continue
		}
		result.Uploaded++
		c.recordSyncCompleted(p.provider)
	}
	if len(uploadErrs) > 0 {
		if result.Uploaded == 0 {
			return result, fmt.Errorf("清理后上传失败：%w", errors.Join(uploadErrs...))
		}
		return result, fmt.Errorf("已清理并上传 %d 个目标，部分失败：%w", result.Uploaded, errors.Join(uploadErrs...))
	}
	return result, nil
}

func mergeAIGlobalSettings(localSettings aitypes.AIGlobalSettings, remoteSettings *aitypes.AIGlobalSettings) aitypes.AIGlobalSettings {
	// ponytail: ai_global_settings 不再同步, 保留本地设置不变
	return localSettings
}
