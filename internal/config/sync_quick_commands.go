package config

import (
	"encoding/json"
	"lumeterm/internal/aitypes"
	"strings"
)

func snapshotHasQuickCommands(snap *SyncSnapshot) bool {
	return snap.HasQuickCommands
}

func latestSnapshotHasItem(itemUpdatedAt int64, snaps []*SyncSnapshot, hasField func(*SyncSnapshot) bool, contains func(*SyncSnapshot) bool) bool {
	if itemUpdatedAt <= 0 {
		return true
	}
	var latest *SyncSnapshot
	for _, snap := range snaps {
		if hasField(snap) && snap.SnapshotTime > itemUpdatedAt && (latest == nil || snap.SnapshotTime > latest.SnapshotTime) {
			latest = snap
		}
	}
	return latest == nil || contains(latest)
}

func filterRemoteDeletedAIProviders(providers []aitypes.AIProviderProfile, snaps []*SyncSnapshot) []aitypes.AIProviderProfile {
	out := providers[:0]
	for _, provider := range providers {
		if latestSnapshotHasItem(provider.UpdatedAt, snaps, func(snap *SyncSnapshot) bool { return snap.HasAIProviders }, func(snap *SyncSnapshot) bool { return aiProviderInSnapshot(snap.AIProviders, provider.ID) }) {
			out = append(out, provider)
		}
	}
	return out
}

func aiProviderInSnapshot(providers []aitypes.AIProviderProfile, id string) bool {
	for _, provider := range providers {
		if provider.ID == id {
			return true
		}
	}
	return false
}

func filterRemoteDeletedAIProxyNodes(nodes []aitypes.AIProxyNode, snaps []*SyncSnapshot) []aitypes.AIProxyNode {
	out := nodes[:0]
	for _, node := range nodes {
		if latestSnapshotHasItem(node.UpdatedAt, snaps, func(snap *SyncSnapshot) bool { return snap.HasProxyNodes }, func(snap *SyncSnapshot) bool { return aiProxyNodeInSnapshot(snap.ProxyNodes, node.ID) }) {
			out = append(out, node)
		}
	}
	return out
}

func aiProxyNodeInSnapshot(nodes []aitypes.AIProxyNode, id string) bool {
	for _, node := range nodes {
		if node.ID == id {
			return true
		}
	}
	return false
}

func (c *ConfigManager) filterRemoteDeletedQuickCommands(raw string, snaps []*SyncSnapshot) string {
	if strings.TrimSpace(raw) == "" {
		return raw
	}
	var arr []interface{}
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		return raw
	}
	filtered := filterQuickCommandArray(arr, snaps)
	data, err := json.MarshalIndent(filtered, "", "  ")
	if err != nil {
		return raw
	}
	return string(data)
}

func filterQuickCommandArray(arr []interface{}, snaps []*SyncSnapshot) []interface{} {
	out := arr[:0]
	for _, item := range arr {
		cmd, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if children, ok := cmd["children"].([]interface{}); ok {
			cmd["children"] = filterQuickCommandArray(children, snaps)
		}
		key := cmdKey(cmd)
		if latestSnapshotHasItem(cmdLastModified(cmd), snaps, snapshotHasQuickCommands, func(snap *SyncSnapshot) bool { return quickCommandInSnapshot(snap.QuickCommands, key) }) {
			out = append(out, cmd)
		}
	}
	return out
}

func quickCommandInSnapshot(raw, key string) bool {
	var arr []interface{}
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		return false
	}
	return quickCommandInArray(arr, key)
}

func quickCommandInArray(arr []interface{}, key string) bool {
	for _, item := range arr {
		cmd, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if cmdKey(cmd) == key {
			return true
		}
		if children, ok := cmd["children"].([]interface{}); ok && quickCommandInArray(children, key) {
			return true
		}
	}
	return false
}

// cmdKey 生成去重键：名称+命令（命令相同的项视为重复）
func cmdKey(m map[string]interface{}) string {
	name, _ := m["name"].(string)
	cmd, _ := m["command"].(string)
	return name + "|||" + cmd
}

// cmdLastModified 从 map 中读取 last_modified（JSON 数字是 float64）
func cmdLastModified(m map[string]interface{}) int64 {
	v, _ := m["last_modified"].(float64)
	return int64(v)
}

// stripQuickExpanded 递归去掉快捷命令树里的 expanded（纯 UI 折叠态，不应驱动云同步乒乓）。
func stripQuickExpanded(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, val := range t {
			if k == "expanded" {
				continue
			}
			out[k] = stripQuickExpanded(val)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(t))
		for i, val := range t {
			out[i] = stripQuickExpanded(val)
		}
		return out
	default:
		return v
	}
}

// quickCmdsEqual JSON 语义比较（忽略 key 顺序与 expanded），避免前端/安卓序列化差异导致误判
func quickCmdsEqual(a, b string) bool {
	if a == b {
		return true
	}
	var va, vb interface{}
	if err := json.Unmarshal([]byte(a), &va); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(b), &vb); err != nil {
		return false
	}
	va = stripQuickExpanded(va)
	vb = stripQuickExpanded(vb)
	da, _ := json.Marshal(va)
	db, _ := json.Marshal(vb)
	return string(da) == string(db)
}

// mergeQuickCommands 合并本地和远端的快捷命令列表：
// - 顺序跟随 last_modified 较新的一边（移动后该边 max 更大）
// - 重叠项（同 name+command）：按 last_modified 取最新
// - 单侧独有：last_modified > lastSyncTime → 保留，否则视为已删除
// - 组内 children 同样逻辑
func (c *ConfigManager) mergeQuickCommands(localStr, remoteStr string, lastSyncTime int64) string {
	parseQuick := func(raw string) ([]interface{}, bool) {
		if strings.TrimSpace(raw) == "" {
			return []interface{}{}, true
		}
		var arr []interface{}
		if err := json.Unmarshal([]byte(raw), &arr); err != nil {
			return nil, false
		}
		return arr, true
	}

	local, ok := parseQuick(localStr)
	if !ok {
		return localStr
	}
	remote, ok := parseQuick(remoteStr)
	if !ok {
		return localStr
	}

	// build key-indexed maps
	type cmdEntry struct {
		item map[string]interface{}
		key  string
	}
	localMap := make(map[string]cmdEntry)
	for _, item := range local {
		if m, ok := item.(map[string]interface{}); ok {
			key := cmdKey(m)
			localMap[key] = cmdEntry{m, key}
		}
	}
	remoteMap := make(map[string]cmdEntry)
	for _, item := range remote {
		if m, ok := item.(map[string]interface{}); ok {
			key := cmdKey(m)
			remoteMap[key] = cmdEntry{m, key}
		}
	}

	// 顺序跟随 last_modified 较新的一边（移动后该边 max 更大）
	baseIsRemote := maxQuickLastModified(remote) > maxQuickLastModified(local)
	var base, other []interface{}
	var otherMap map[string]cmdEntry
	if baseIsRemote {
		base, other, otherMap = remote, local, localMap
	} else {
		base, other, otherMap = local, remote, remoteMap
	}

	result := make([]interface{}, 0)
	added := make(map[string]bool)

	for _, item := range base {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		key := cmdKey(m)
		if added[key] {
			continue
		}
		if re, inOther := otherMap[key]; inOther {
			// 重叠：按 last_modified 取最新
			if cmdLastModified(re.item) > cmdLastModified(m) {
				if lCh, ok := m["children"]; ok {
					if rCh, ok := re.item["children"]; ok {
						re.item["children"] = c.mergeCmdChildren(lCh, rCh, lastSyncTime)
					}
				}
				result = append(result, re.item)
			} else {
				if lCh, ok := m["children"]; ok {
					if rCh, ok := re.item["children"]; ok {
						m["children"] = c.mergeCmdChildren(lCh, rCh, lastSyncTime)
					}
				}
				result = append(result, m)
			}
			added[key] = true
		} else {
			// 独有：last_modified > lastSyncTime → 保留（新增），否则删除
			if cmdLastModified(m) > lastSyncTime {
				result = append(result, m)
			}
			added[key] = true
		}
	}

	// 另一边独有（按其原始顺序）：last_modified > lastSyncTime → 保留
	for _, item := range other {
		if m, ok := item.(map[string]interface{}); ok {
			key := cmdKey(m)
			if !added[key] && cmdLastModified(m) > lastSyncTime {
				result = append(result, m)
			}
		}
	}

	data, _ := json.MarshalIndent(result, "", "  ")
	return string(data)
}

// mergeCmdChildren 合并两个 children 数组（同 mergeQuickCommands 逻辑）
func (c *ConfigManager) mergeCmdChildren(localCh, remoteCh interface{}, lastSyncTime int64) interface{} {
	lArr, lok := localCh.([]interface{})
	rArr, rok := remoteCh.([]interface{})
	if !lok || !rok {
		return remoteCh
	}

	lMap := make(map[string]map[string]interface{})
	for _, item := range lArr {
		if m, ok := item.(map[string]interface{}); ok {
			lMap[cmdKey(m)] = m
		}
	}
	rMap := make(map[string]map[string]interface{})
	for _, item := range rArr {
		if m, ok := item.(map[string]interface{}); ok {
			rMap[cmdKey(m)] = m
		}
	}

	// 顺序跟随 last_modified 较新的一边
	baseIsRemote := maxQuickLastModified(rArr) > maxQuickLastModified(lArr)
	var base, other []interface{}
	var otherMap map[string]map[string]interface{}
	if baseIsRemote {
		base, other, otherMap = rArr, lArr, lMap
	} else {
		base, other, otherMap = lArr, rArr, rMap
	}

	var result []interface{}
	added := make(map[string]bool)
	for _, item := range base {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		key := cmdKey(m)
		if added[key] {
			continue
		}
		if rm, inOther := otherMap[key]; inOther {
			if cmdLastModified(rm) > cmdLastModified(m) {
				result = append(result, rm)
			} else {
				result = append(result, m)
			}
			added[key] = true
		} else {
			if cmdLastModified(m) > lastSyncTime {
				result = append(result, m)
			}
			added[key] = true
		}
	}
	for _, item := range other {
		if m, ok := item.(map[string]interface{}); ok {
			key := cmdKey(m)
			if !added[key] && cmdLastModified(m) > lastSyncTime {
				result = append(result, m)
			}
		}
	}
	return result
}

// maxQuickLastModified 递归计算数组中最大的 last_modified（含 children）
func maxQuickLastModified(arr []interface{}) int64 {
	var max int64
	for _, item := range arr {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if lm := cmdLastModified(m); lm > max {
			max = lm
		}
		if ch, ok := m["children"].([]interface{}); ok {
			if childMax := maxQuickLastModified(ch); childMax > max {
				max = childMax
			}
		}
	}
	return max
}

func markSnapshotRestored(snap *SyncSnapshot, t int64) {
	if snap == nil {
		return
	}
	for i := range snap.Connections {
		snap.Connections[i].LastModified = t
	}
	for i := range snap.Credentials {
		snap.Credentials[i].LastModified = t
	}
	if snap.QuickCommands != "" {
		snap.QuickCommands = touchQuickCommands(snap.QuickCommands, t)
	}
	for i := range snap.AIProviders {
		snap.AIProviders[i].UpdatedAt = t
	}
	if snap.AIGlobalSettings != nil {
		snap.AIGlobalSettings.UpdatedAt = t
		snap.AIGlobalSettings.ProxyNodes = nil
	}
	for i := range snap.ProxyNodes {
		snap.ProxyNodes[i].UpdatedAt = t
	}
	snap.SnapshotTime = t
}

func touchQuickCommands(raw string, t int64) string {
	var arr []interface{}
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		return raw
	}
	touchQuickArray(arr, t)
	data, err := json.MarshalIndent(arr, "", "  ")
	if err != nil {
		return raw
	}
	return string(data)
}

func touchQuickArray(arr []interface{}, t int64) {
	for _, item := range arr {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		m["last_modified"] = t
		if children, ok := m["children"].([]interface{}); ok {
			touchQuickArray(children, t)
		}
	}
}
