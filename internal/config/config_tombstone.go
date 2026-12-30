package config

import (
	"encoding/json"
	"log"
	"log/slog"
	"lumeterm/internal/atomicfile"
	"os"
	"sort"
	"strings"
)

// SyncTombstone 同步删除墓碑：明确记录「某 id 在 deleted_at 被删」，跨后端/设备传播删除意图。
type SyncTombstone struct {
	ID        string `json:"id"`
	DeletedAt int64  `json:"deleted_at"`
}

type syncTombstoneStore struct {
	Connections []SyncTombstone `json:"connections,omitempty"`
	Credentials []SyncTombstone `json:"credentials,omitempty"`
	// PrunedBefore：清理删除记录时推进。合并远端墓碑时丢弃 deleted_at < PrunedBefore 的项，
	// 防止「本机已清理」又被另一端旧墓碑并回来。
	PrunedBefore int64 `json:"pruned_before,omitempty"`
}

func (c *ConfigManager) loadTombstoneStore() syncTombstoneStore {
	var store syncTombstoneStore
	if c == nil || c.tombstoneFile == "" {
		return store
	}
	data, err := os.ReadFile(c.tombstoneFile)
	if err != nil {
		return store
	}
	if err := json.Unmarshal(data, &store); err != nil {
		slog.Error("墓碑存储反序列化失败", "error", err)
	}
	if store.Connections == nil {
		store.Connections = []SyncTombstone{}
	}
	if store.Credentials == nil {
		store.Credentials = []SyncTombstone{}
	}
	return store
}

func (c *ConfigManager) saveTombstoneStore(store syncTombstoneStore) error {
	if c == nil || c.tombstoneFile == "" {
		return nil
	}
	if store.Connections == nil {
		store.Connections = []SyncTombstone{}
	}
	if store.Credentials == nil {
		store.Credentials = []SyncTombstone{}
	}
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.Write(c.tombstoneFile, data, 0600); err != nil {
		return err
	}
	c.bumpSyncDataVersion()
	return nil
}

func tombstoneMap(list []SyncTombstone) map[string]int64 {
	m := make(map[string]int64, len(list))
	for _, t := range list {
		id := strings.TrimSpace(t.ID)
		if id == "" || t.DeletedAt <= 0 {
			continue
		}
		if prev, ok := m[id]; !ok || t.DeletedAt > prev {
			m[id] = t.DeletedAt
		}
	}
	return m
}

func tombstonesFromMap(m map[string]int64) []SyncTombstone {
	if len(m) == 0 {
		return []SyncTombstone{}
	}
	out := make([]SyncTombstone, 0, len(m))
	for id, at := range m {
		out = append(out, SyncTombstone{ID: id, DeletedAt: at})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DeletedAt != out[j].DeletedAt {
			return out[i].DeletedAt > out[j].DeletedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func mergeTombstoneMaps(a, b map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(a)+len(b))
	for id, at := range a {
		out[id] = at
	}
	for id, at := range b {
		if prev, ok := out[id]; !ok || at > prev {
			out[id] = at
		}
	}
	return out
}

// filterTombstonesNotBefore 丢弃 deleted_at < prunedBefore 的墓碑（清理水位线）。
func filterTombstonesNotBefore(list []SyncTombstone, prunedBefore int64) []SyncTombstone {
	if prunedBefore <= 0 || len(list) == 0 {
		return list
	}
	m := tombstoneMap(list)
	for id, at := range m {
		if at < prunedBefore {
			delete(m, id)
		}
	}
	return tombstonesFromMap(m)
}

// maxTombstoneDeletedAt 返回列表中最大 deleted_at。
func maxTombstoneDeletedAt(lists ...[]SyncTombstone) int64 {
	var max int64
	for _, list := range lists {
		for _, t := range list {
			if t.DeletedAt > max {
				max = t.DeletedAt
			}
		}
	}
	return max
}

func (c *ConfigManager) addConnectionTombstonesLocked(ids []string, deletedAt int64) {
	if deletedAt <= 0 || len(ids) == 0 {
		return
	}
	store := c.loadTombstoneStore()
	// 新删除必须越过清理水位线，否则会被 filter 掉
	if deletedAt <= store.PrunedBefore {
		deletedAt = store.PrunedBefore + 1
	}
	m := tombstoneMap(store.Connections)
	changed := false
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if prev, ok := m[id]; !ok || deletedAt > prev {
			m[id] = deletedAt
			changed = true
		}
	}
	if !changed {
		return
	}
	store.Connections = tombstonesFromMap(m)
	if err := c.saveTombstoneStore(store); err != nil {
		log.Printf("[tombstone] save connections failed: %v", err)
	}
}

func (c *ConfigManager) addCredentialTombstonesLocked(ids []string, deletedAt int64) {
	if deletedAt <= 0 || len(ids) == 0 {
		return
	}
	store := c.loadTombstoneStore()
	if deletedAt <= store.PrunedBefore {
		deletedAt = store.PrunedBefore + 1
	}
	m := tombstoneMap(store.Credentials)
	changed := false
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if prev, ok := m[id]; !ok || deletedAt > prev {
			m[id] = deletedAt
			changed = true
		}
	}
	if !changed {
		return
	}
	store.Credentials = tombstonesFromMap(m)
	if err := c.saveTombstoneStore(store); err != nil {
		log.Printf("[tombstone] save credentials failed: %v", err)
	}
}

func (c *ConfigManager) clearConnectionTombstonesLocked(ids []string) {
	if len(ids) == 0 {
		return
	}
	store := c.loadTombstoneStore()
	m := tombstoneMap(store.Connections)
	changed := false
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if _, ok := m[id]; ok {
			delete(m, id)
			changed = true
		}
	}
	if !changed {
		return
	}
	store.Connections = tombstonesFromMap(m)
	if err := c.saveTombstoneStore(store); err != nil {
		slog.Error("墓碑连接记录保存失败", "error", err)
	}
}

func (c *ConfigManager) clearCredentialTombstonesLocked(ids []string) {
	if len(ids) == 0 {
		return
	}
	store := c.loadTombstoneStore()
	m := tombstoneMap(store.Credentials)
	changed := false
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if _, ok := m[id]; ok {
			delete(m, id)
			changed = true
		}
	}
	if !changed {
		return
	}
	store.Credentials = tombstonesFromMap(m)
	if err := c.saveTombstoneStore(store); err != nil {
		slog.Error("墓碑凭证记录保存失败", "error", err)
	}
}

// SyncTombstoneStats 同步删除记录条数（供设置页展示）。
type SyncTombstoneStats struct {
	Connections int `json:"connections"`
	Credentials int `json:"credentials"`
}

// SyncTombstonePruneResult 按天数清理墓碑的结果。
type SyncTombstonePruneResult struct {
	RemovedConnections   int `json:"removedConnections"`
	RemovedCredentials   int `json:"removedCredentials"`
	RemainingConnections int `json:"remainingConnections"`
	RemainingCredentials int `json:"remainingCredentials"`
	Uploaded             int `json:"uploaded"`
}

// GetSyncTombstoneStats 返回本地墓碑条数。
func (c *ConfigManager) GetSyncTombstoneStats() SyncTombstoneStats {
	store := c.loadTombstoneStore()
	return SyncTombstoneStats{
		Connections: len(tombstoneMap(store.Connections)),
		Credentials: len(tombstoneMap(store.Credentials)),
	}
}

// pruneTombstonesOlderThan 去掉 deleted_at 早于 cutoff 的墓碑；days<=0 表示全部清理。
func pruneTombstonesOlderThan(list []SyncTombstone, cutoff int64, clearAll bool) (kept []SyncTombstone, removed int) {
	if len(list) == 0 {
		return []SyncTombstone{}, 0
	}
	kept = make([]SyncTombstone, 0, len(list))
	for _, t := range list {
		id := strings.TrimSpace(t.ID)
		if id == "" || t.DeletedAt <= 0 {
			continue
		}
		if clearAll || t.DeletedAt < cutoff {
			removed++
			continue
		}
		kept = append(kept, SyncTombstone{ID: id, DeletedAt: t.DeletedAt})
	}
	return tombstonesFromMap(tombstoneMap(kept)), removed
}
