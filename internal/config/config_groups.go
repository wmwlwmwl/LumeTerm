package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SetConnectionGroup 仅更新服务器的分组字段，不影响密码等敏感数据
func (c *ConfigManager) SetConnectionGroup(id string, group string) error {
	return c.updateConnectionField(id, func(conn *Connection) { conn.Group = group })
}

// BatchSetConnectionGroup 批量更新服务器的分组字段，仅触发一次写入和云同步
func (c *ConfigManager) BatchSetConnectionGroup(ids []string, group string) error {
	if len(ids) == 0 {
		return nil
	}
	idMap := make(map[string]bool, len(ids))
	for _, id := range ids {
		idMap[id] = true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	conns := c.getConnectionsLocked()
	modified := false
	now := time.Now().UnixMilli()
	for i, conn := range conns {
		if idMap[conn.ID] {
			conns[i].Group = group
			conns[i].LastModified = now
			modified = true
		}
	}
	if !modified {
		return nil
	}
	if err := c.saveConnectionsFile(conns); err != nil {
		return err
	}
	c.bumpSnapshotTime()
	c.connCacheDirty = true
	go c.AutoSync()
	return nil
}

// RenameConnectionGroup 将 oldName 分组下所有服务器的 group 改为 newName。
// 与已有分组重名时拒绝；未分组（空名）不可作为 oldName；同名 no-op。
func (c *ConfigManager) RenameConnectionGroup(oldName, newName string) error {
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if oldName == "" {
		return fmt.Errorf("不能重命名未分组")
	}
	if newName == "" {
		return fmt.Errorf("分组名称不能为空")
	}
	if oldName == newName {
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	conns := c.getConnectionsLocked()

	for _, conn := range conns {
		if conn.Group == newName {
			return fmt.Errorf("分组名称已存在")
		}
	}

	now := time.Now().UnixMilli()
	modified := false
	for i, conn := range conns {
		if conn.Group == oldName {
			conns[i].Group = newName
			conns[i].LastModified = now
			modified = true
		}
	}
	if !modified {
		return nil
	}
	if err := c.saveConnectionsFile(conns); err != nil {
		return err
	}
	c.bumpSnapshotTime()
	c.connCacheDirty = true
	go c.AutoSync()
	return nil
}

// reorderConnectionsLocked 按 orderedIDs 重排连接。bumpLastModified 为 true 表示用户主动重排，
// 需要让同步感知新顺序；false 用于旧偏好迁移，避免本地旧顺序冒充最新时间戳。
func (c *ConfigManager) reorderConnectionsLocked(orderedIDs []string, bumpLastModified bool) ([]Connection, error) {
	conns := c.getConnectionsLocked()
	if len(orderedIDs) != len(conns) {
		return nil, fmt.Errorf("重排服务器数量不一致：期望 %d，实际 %d", len(conns), len(orderedIDs))
	}

	byID := make(map[string]Connection, len(conns))
	for _, conn := range conns {
		byID[conn.ID] = conn
	}

	reordered := make([]Connection, 0, len(conns))
	seen := make(map[string]bool, len(orderedIDs))
	now := time.Now().UnixMilli()
	for _, id := range orderedIDs {
		if seen[id] {
			return nil, fmt.Errorf("重排服务器 ID 重复：%s", id)
		}
		seen[id] = true
		conn, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("重排服务器 ID 不存在：%s", id)
		}
		if bumpLastModified {
			conn.LastModified = now
		}
		reordered = append(reordered, conn)
	}
	return reordered, nil
}

// ReorderConnections 按 orderedIDs 给出的顺序重排连接列表并写盘。
// 顺序即数据文件顺序：重排时不新增排序字段，只调整数组位置并 bump LastModified，
// 让同步把新顺序传播到其它设备（connsEqual 会感知 LastModified 变化）。
func (c *ConfigManager) ReorderConnections(orderedIDs []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	reordered, err := c.reorderConnectionsLocked(orderedIDs, true)
	if err != nil {
		return err
	}
	if err := c.saveConnectionsFile(reordered); err != nil {
		return err
	}
	c.orderIntentVersion.Add(1)
	c.bumpSnapshotTime()
	c.connCacheDirty = true
	go c.AutoSync()
	return nil
}

// MigrateLegacyGroupOrder 旧分组顺序一次性迁移：先拉取云端判断是否已有更新的顺序。
// 返回 "skipped"（云端更新，放弃旧偏好）、"applied"（已应用且已成功上传新顺序）、
// "pending"（无法判定或未能上传，仅本机生效，保留偏好待下次重试）。
func (c *ConfigManager) MigrateLegacyGroupOrder(orderedIDs []string) (string, error) {
	// 迁移可能在等同步/读远端期间让出执行；期间用户手动排序过就放弃这份旧排列
	intent := c.orderIntentVersion.Load()
	// 判定所依据的同步目标：期间切换了同步模式或改了后端端点，这次判定不再代表新目标
	target := c.syncTargetFingerprint()
	// 等启动中的自动同步结束，避免与它交叉读写顺序
	for i := 0; i < 50 && c.syncRunning.Load(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	var newer, decided bool
	if c.syncDoneSinceStart.Load() {
		// 已有同步跑完：直接用它的结果判定，避免同步后远端与本地时间戳相同导致误判
		newer, decided = c.lastSyncRemoteOrderWon.Load(), true
	} else {
		newer, decided = c.remoteConnectionsOrderNewer(c.GetConnections())
	}
	if c.syncTargetFingerprint() != target {
		// 目标变了：不能把旧目标的判定结果（含 skipped）用于新目标，保留偏好下次重试
		return "pending", nil
	}
	if decided && newer {
		// 云端顺序更新：放弃旧偏好，交给正常同步采用云端顺序
		go c.AutoSync()
		return "skipped", nil
	}

	// 只有在能真正把顺序推上去时才 bump，否则按 pending 仅本机生效
	push := decided && c.GetAutoSyncEnabled()

	c.mu.Lock()
	if c.orderIntentVersion.Load() != intent {
		// 期间用户已保存新的手动排序：放弃旧偏好，别把它盖回去
		c.mu.Unlock()
		return "skipped", nil
	}
	// 判定云端不是更新时，迁移顺序即当前最新意图：bump 后推上去，双端收敛；
	// 无法判定/推送不了时只改本机顺序，避免压掉看不见的云端新顺序。
	reordered, err := c.reorderConnectionsLocked(orderedIDs, push)
	if err != nil {
		c.mu.Unlock()
		return "", err
	}
	if err := c.saveConnectionsFile(reordered); err != nil {
		c.mu.Unlock()
		return "", err
	}
	c.connCacheDirty = true
	if push {
		c.bumpSnapshotTime()
	}
	c.mu.Unlock()

	if !push {
		return "pending", nil
	}
	if c.syncTargetFingerprint() != target {
		return "pending", nil
	}
	// 同步确认成功后才算 applied，失败则保留偏好下次重试
	if !c.beginSync() {
		return "pending", nil
	}
	msg := c.retrySync(false, true)
	c.releaseAutoSync()
	if msg != "" {
		log.Printf("[MigrateLegacyGroupOrder] sync failed: %s", msg)
		return "pending", nil
	}
	return "applied", nil
}

// syncTargetFingerprint 同步目标身份：同步模式 + 各后端配置，用于发现判定期间目标被切换/改端点。
func (c *ConfigManager) syncTargetFingerprint() string {
	return fmt.Sprintf("%s|%v|%v|%v|%v", c.GetSyncMode(),
		c.GetWebdavConfig(), c.GetR2Config(), c.GetFTPConfig(), c.GetSFTPConfig())
}

// noteSyncOrderOutcome 记录本次同步是否采用了远端顺序，供旧分组顺序迁移判定。
// 直接按合并用的骨架判据（remoteOrderNewer）记录来源，而不是用合并结果是否变化推断。
func (c *ConfigManager) noteSyncOrderOutcome(localBefore, remote []Connection) {
	c.syncDoneSinceStart.Store(true)
	// 粘性：一旦远端顺序胜出就保持，避免后续两端已一致时把结论冲掉
	if remoteOrderNewer(localBefore, remote) {
		c.lastSyncRemoteOrderWon.Store(true)
	}
}

// remoteConnectionsOrderNewer 拉取已配置后端的最新备份，判断云端是否已有更新的连接顺序。
// decided=false 表示无法判定（未配置后端、拉取失败），调用方应退化为仅本机生效。
func (c *ConfigManager) remoteConnectionsOrderNewer(local []Connection) (newer bool, decided bool) {
	providers, failures := c.getSyncProviders()
	if len(failures) > 0 || len(providers) == 0 {
		closeProviders(providers)
		return false, false
	}
	defer closeProviders(providers)

	password := c.GetRecoveryPassword()
	for _, p := range providers {
		snap, err := c.fetchLatestBackup(p.storage, password)
		if err != nil {
			if errors.Is(err, errNoRemoteBackup) {
				// 云端没有备份：本地即权威，按「不更新」处理
				continue
			}
			return false, false
		}
		if remoteOrderNewer(local, snap.Connections) {
			return true, true
		}
	}
	return false, true
}

// MoveConnectionToGroup 把指定连接移动到目标分组（空字符串表示未分组），
// 并按 orderedIDs 重排整个列表；分组变更与顺序在一次写盘内完成。
func (c *ConfigManager) MoveConnectionToGroup(id, group string, orderedIDs []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	conns := c.getConnectionsLocked()
	if len(orderedIDs) != len(conns) {
		return fmt.Errorf("移动服务器数量不一致：期望 %d，实际 %d", len(conns), len(orderedIDs))
	}

	byID := make(map[string]Connection, len(conns))
	for _, conn := range conns {
		byID[conn.ID] = conn
	}

	reordered := make([]Connection, 0, len(conns))
	seen := make(map[string]bool, len(orderedIDs))
	now := time.Now().UnixMilli()
	moved := false
	for _, oid := range orderedIDs {
		if seen[oid] {
			return fmt.Errorf("移动服务器 ID 重复：%s", oid)
		}
		seen[oid] = true
		conn, ok := byID[oid]
		if !ok {
			return fmt.Errorf("移动服务器 ID 不存在：%s", oid)
		}
		if oid == id {
			conn.Group = group
			moved = true
		}
		conn.LastModified = now
		reordered = append(reordered, conn)
	}
	if !moved {
		return fmt.Errorf("移动服务器 ID 不存在：%s", id)
	}

	if err := c.saveConnectionsFile(reordered); err != nil {
		return err
	}
	c.orderIntentVersion.Add(1)
	c.bumpSnapshotTime()
	c.connCacheDirty = true
	go c.AutoSync()
	return nil
}

// SetConnectionOS 更新服务器的操作系统字段；即使值未变化，也会触发一次同步。
func (c *ConfigManager) SetConnectionOS(id string, osValue string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	conns := c.getConnectionsLocked()
	for i, conn := range conns {
		if conn.ID == id {
			if conn.Os != osValue {
				conns[i].Os = osValue
				conns[i].LastModified = time.Now().UnixMilli()
				if err := c.saveConnectionsFile(conns); err != nil {
					return err
				}
				c.bumpSnapshotTime()
				c.connCacheDirty = true
			}
			go c.AutoSync()
			return nil
		}
	}
	return fmt.Errorf("connection not found: %s", id)
}

// updateConnectionField 通用：按 ID 查找并更新单个字段
func (c *ConfigManager) updateConnectionField(id string, apply func(*Connection)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	conns := c.getConnectionsLocked()
	for i, conn := range conns {
		if conn.ID == id {
			apply(&conns[i])
			conns[i].LastModified = time.Now().UnixMilli()
			if err := c.saveConnectionsFile(conns); err != nil {
				return err
			}
			c.bumpSnapshotTime()
			c.connCacheDirty = true
			go c.AutoSync()
			return nil
		}
	}
	return fmt.Errorf("connection not found: %s", id)
}

func (c *ConfigManager) DeleteConnection(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	conns := c.getConnectionsLocked()
	filtered := make([]Connection, 0, len(conns))
	found := false
	for _, conn := range conns {
		if conn.ID != id {
			filtered = append(filtered, conn)
			continue
		}
		found = true
	}
	if !found {
		return false
	}
	if err := c.saveConnectionsFile(filtered); err != nil {
		log.Printf("[DeleteConnection] failed to save connections: %v", err)
	}
	c.addConnectionTombstonesLocked([]string{id}, time.Now().UnixMilli())
	if err := c.deleteWorkspaceSessionStateLocked(id); err != nil {
		log.Printf("[DeleteConnection] failed to delete workspace session state: %v", err)
	}
	if err := c.deletePortForwardsLocked(id); err != nil {
		log.Printf("[DeleteConnection] failed to delete port forwards: %v", err)
	}
	c.bumpSnapshotTime()
	c.connCacheDirty = true // 标记缓存需要刷新

	// 清理该连接的延迟检测 Banner 状态，避免 pingStates 无限增长。
	if c.onDeleteConnection != nil {
		c.onDeleteConnection(id)
	}

	// 清理该服务器的历史文件
	histPath := filepath.Join(c.historyDir, id+".json")
	os.Remove(histPath)

	go c.AutoSync()
	return true
}

// BatchDeleteConnections 批量删除多个连接，清理历史文件，触发同步
func (c *ConfigManager) BatchDeleteConnections(ids []string) {
	if len(ids) == 0 {
		return
	}
	deleteSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		deleteSet[id] = true
	}
	c.mu.Lock()
	conns := c.getConnectionsLocked()
	filtered := make([]Connection, 0, len(conns))
	for _, conn := range conns {
		if !deleteSet[conn.ID] {
			filtered = append(filtered, conn)
		}
	}
	if len(filtered) == len(conns) {
		c.mu.Unlock()
		return
	}
	if err := c.saveConnectionsFile(filtered); err != nil {
		log.Printf("[BatchDeleteConnections] failed to save connections: %v", err)
	}
	removed := make([]string, 0, len(ids))
	for _, id := range ids {
		for _, conn := range conns {
			if conn.ID == id {
				removed = append(removed, id)
				break
			}
		}
	}
	c.addConnectionTombstonesLocked(removed, time.Now().UnixMilli())
	states := c.getWorkspaceSessionStatesLocked()
	if len(states) > 0 {
		changed := false
		for _, id := range ids {
			if _, ok := states[id]; ok {
				delete(states, id)
				changed = true
			}
		}
		if changed {
			if err := c.saveWorkspaceSessionStatesLocked(states); err != nil {
				log.Printf("[BatchDeleteConnections] failed to delete workspace session states: %v", err)
			}
		}
	}
	pfStates := c.getPortForwardsLocked()
	if len(pfStates) > 0 {
		pfChanged := false
		for _, id := range ids {
			if _, ok := pfStates[id]; ok {
				delete(pfStates, id)
				pfChanged = true
			}
		}
		if pfChanged {
			if err := c.savePortForwardsLocked(pfStates); err != nil {
				log.Printf("[BatchDeleteConnections] failed to delete port forwards: %v", err)
			}
		}
	}
	c.bumpSnapshotTime()
	c.connCacheDirty = true
	c.mu.Unlock()

	for _, id := range ids {
		os.Remove(filepath.Join(c.historyDir, id+".json"))
		if c.onDeleteConnection != nil {
			c.onDeleteConnection(id) // 清理延迟检测 Banner 状态，避免 pingStates 无限增长。
		}
	}
	go c.AutoSync()
}
