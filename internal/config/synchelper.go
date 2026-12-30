package config

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	aitypes "lumeterm/internal/aitypes"
)

// ─── 通用接口 ─────────────────────────────────────────────

// RemoteFile 远端文件元信息
type RemoteFile struct {
	Name    string
	ModTime time.Time
	IsDir   bool
	Size    int64
}

// RemoteStorage 远端存储接口
type RemoteStorage interface {
	ListFiles() ([]RemoteFile, error)
	ReadFile(name string) ([]byte, error)
	WriteFile(name string, data []byte) error
	DeleteFile(name string) error
}

// remoteDirEnsurer 可选：远端根目录被删除时，可主动重建后再同步。
// WebDAV/SFTP/FTP 支持；R2 等对象存储通常不需要。
type remoteDirEnsurer interface {
	EnsureRemoteDir() error
}

// storageCloser 是可选接口：后端若持有需要显式释放的底层连接（如 SFTP/FTP），
// 调用方应在使用完毕后 defer Close() 以避免连接泄漏。webdav/r2 等基于 HTTP 的后端无需实现。
type storageCloser interface {
	Close() error
}

// SyncSnapshot 同步快照，包含连接和快捷命令等所有可同步数据
type SyncSnapshot struct {
	Connections      []Connection                `json:"connections"`
	Credentials      []Credential                `json:"credentials"`
	QuickCommands    string                      `json:"quick_commands"`
	AIProviders      []aitypes.AIProviderProfile `json:"ai_providers"`
	AIGlobalSettings *aitypes.AIGlobalSettings   `json:"-"` // ponytail: ai_global_settings 不再同步, 字段保留仅供本地读写
	ProxyNodes       []aitypes.AIProxyNode       `json:"proxy_nodes"`
	// PortForwards 端口映射持久化(按 serverId 分组)。不同设备端口占用不同, 不同步。
	PortForwards map[string][]PersistedPortForward `json:"-"` // ponytail: 端口映射不同步, 设备运行时状态
	// deleted_* 始终写出（含 []），与安卓 desktopSnapshotJson 一致，避免「字段缺失 vs 空数组」语义分叉。
	DeletedConnections []SyncTombstone `json:"deleted_connections"`
	DeletedCredentials []SyncTombstone `json:"deleted_credentials"`
	// TombstonePrunedBefore：清理删除记录水位线。合并时远端 deleted_at 早于此值的墓碑丢弃。
	TombstonePrunedBefore    int64 `json:"tombstone_pruned_before,omitempty"`
	SnapshotTime             int64 `json:"snapshot_time,omitempty"` // 快照总时间戳（Unix 毫秒），用于判断同步方向
	HasCredentials           bool  `json:"-"`
	HasQuickCommands         bool  `json:"-"`
	HasAIProviders           bool  `json:"-"`
	HasAIGlobalSettings      bool  `json:"-"`
	HasProxyNodes            bool  `json:"-"`
	HasPortForwards          bool  `json:"-"`
	HasDeletedConnections    bool  `json:"-"`
	HasDeletedCredentials    bool  `json:"-"`
	HasTombstonePrunedBefore bool  `json:"-"`
}

func (s *SyncSnapshot) UnmarshalJSON(data []byte) error {
	type alias SyncSnapshot
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	var snap alias
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	*s = SyncSnapshot(snap)
	_, s.HasCredentials = raw["credentials"]
	_, s.HasQuickCommands = raw["quick_commands"]
	_, s.HasAIProviders = raw["ai_providers"]
	_, s.HasAIGlobalSettings = raw["ai_global_settings"]
	s.HasAIGlobalSettings = false // ponytail: ai_global_settings 不再同步, 强制忽略远端
	_, s.HasProxyNodes = raw["proxy_nodes"]
	_, s.HasPortForwards = raw["port_forwards"]
	s.HasPortForwards = false // ponytail: 端口映射不同步, 强制忽略远端
	_, s.HasDeletedConnections = raw["deleted_connections"]
	_, s.HasDeletedCredentials = raw["deleted_credentials"]
	_, s.HasTombstonePrunedBefore = raw["tombstone_pruned_before"]
	return nil
}

// decryptAndParseSnapshot 解析同步备份：先试明文 JSON，失败后用恢复密码解密 LUMETERM2。
func (c *ConfigManager) decryptAndParseSnapshot(data string, password string) (*SyncSnapshot, error) {
	// ponytail: 先试明文（新默认），不行再按密文解密
	var snap SyncSnapshot
	if err := json.Unmarshal([]byte(data), &snap); err == nil && snap.Connections != nil {
		return &snap, nil
	}
	var conns []Connection
	if err := json.Unmarshal([]byte(data), &conns); err == nil && len(conns) > 0 {
		return &SyncSnapshot{Connections: conns}, nil
	}
	trimmed := strings.TrimSpace(data)
	if !hasBackupPrefix(trimmed) {
		return nil, fmt.Errorf("不支持的备份格式：仅支持明文 JSON 与 LUMETERM2 密文（.lumeterm2/.lumin2）")
	}
	if password == "" {
		return nil, fmt.Errorf("%w：LUMETERM2 备份需要恢复密码", errRecoveryPassword)
	}
	decrypted, err := decryptLUMETERM2(trimmed, password)
	if err != nil {
		return nil, fmt.Errorf("LUMETERM2 解密失败：%w", err)
	}
	// 尝试新格式（快照）
	if err := json.Unmarshal([]byte(decrypted), &snap); err == nil && snap.Connections != nil {
		return &snap, nil
	}
	// 回退旧格式（纯连接列表）
	if err := json.Unmarshal([]byte(decrypted), &conns); err != nil {
		return nil, fmt.Errorf("解析备份文件出错：%w", err)
	}
	return &SyncSnapshot{Connections: conns}, nil
}

// connsEqual 比较两个连接列表是否内容一致（按 ID 建 map 逐字段比较）
func connsEqual(a, b []Connection) bool {
	if len(a) != len(b) {
		return false
	}
	m := make(map[string]Connection, len(a))
	for _, c := range a {
		n := normalizeConnectionForSync(c)
		m[n.ID] = n
	}
	for _, c := range b {
		n := normalizeConnectionForSync(c)
		e, ok := m[n.ID]
		if !ok {
			return false
		}
		if e != n {
			return false
		}
	}
	return true
}

// snapshotEqual 比较本地快照和远端快照是否一致
func snapshotEqual(s1, s2 *SyncSnapshot) bool {
	if s1 == nil || s2 == nil {
		return s1 == nil && s2 == nil
	}
	if !connsEqual(s1.Connections, s2.Connections) {
		return false
	}
	if !credsEqual(s1.Credentials, s2.Credentials) {
		return false
	}
	if !quickCmdsEqual(s1.QuickCommands, s2.QuickCommands) {
		return false
	}
	if !aiProvidersEqual(s1.AIProviders, s2.AIProviders) {
		return false
	}
	if !aiGlobalSettingsEqual(s1.AIGlobalSettings, s2.AIGlobalSettings) {
		return false
	}
	if !aiProxyNodesEqual(s1.ProxyNodes, s2.ProxyNodes) {
		return false
	}
	// 墓碑必须参与比较：否则 all 模式「只合并到新删除记录」会被当成无变化而跳过上传
	if !tombstonesEqual(s1.DeletedConnections, s2.DeletedConnections) {
		return false
	}
	if !tombstonesEqual(s1.DeletedCredentials, s2.DeletedCredentials) {
		return false
	}
	if s1.TombstonePrunedBefore != s2.TombstonePrunedBefore {
		return false
	}
	return true
}

// credsEqual 比较两个凭据列表是否内容一致（规范化后，空 privateKey 等与缺失等价）
func credsEqual(a, b []Credential) bool {
	if len(a) != len(b) {
		return false
	}
	m := make(map[string]Credential, len(a))
	for _, c := range a {
		n := normalizeCredentialForSync(c)
		m[n.ID] = n
	}
	for _, c := range b {
		n := normalizeCredentialForSync(c)
		e, ok := m[n.ID]
		if !ok {
			return false
		}
		if e != n {
			return false
		}
	}
	return true
}

func aiProvidersEqual(a, b []aitypes.AIProviderProfile) bool {
	if len(a) != len(b) {
		return false
	}
	m := make(map[string]aitypes.AIProviderProfile, len(a))
	for _, p := range a {
		m[p.ID] = p
	}
	for _, p := range b {
		e, ok := m[p.ID]
		if !ok || !reflect.DeepEqual(e, p) {
			return false
		}
	}
	return true
}

// AIProvidersEqual 导出包装器
func AIProvidersEqual(a, b []aitypes.AIProviderProfile) bool {
	return aiProvidersEqual(a, b)
}

func normalizeAIGlobalSettingsForCompare(settings aitypes.AIGlobalSettings) aitypes.AIGlobalSettings {
	settings.CurrentProviderID = strings.TrimSpace(settings.CurrentProviderID)
	settings.AIRequestProxyID = strings.TrimSpace(settings.AIRequestProxyID)
	settings.CollaborationExtraPrompt = strings.TrimSpace(strings.ReplaceAll(settings.CollaborationExtraPrompt, "\r\n", "\n"))
	settings.ProxyNodes = nil
	settings.UpdatedAt = 0
	if settings.AllowedCommands == nil {
		settings.AllowedCommands = []string{}
	}
	if settings.DeniedCommands == nil {
		settings.DeniedCommands = []string{}
	}
	if settings.SlashCommands == nil {
		settings.SlashCommands = []aitypes.AISlashCommand{}
	}
	// omitempty 上传后远端缺失字段解成 nil；本地 Load 会规范成空切片。比较必须等价，否则每次启动都误判 cloudChanged。
	if settings.CollaborationPromptPresets == nil {
		settings.CollaborationPromptPresets = []aitypes.AICollaborationPromptPreset{}
	}
	return settings
}

func aiGlobalSettingsEqual(a, b *aitypes.AIGlobalSettings) bool {
	// ponytail: ai_global_settings 不再同步, 始终返回 true 跳过变更检测
	return true
}

func aiGlobalSettingsDiffSummary(a, b *aitypes.AIGlobalSettings) string {
	if a == nil || b == nil {
		return fmt.Sprintf("nil a=%v b=%v", a == nil, b == nil)
	}
	aa := normalizeAIGlobalSettingsForCompare(*a)
	bb := normalizeAIGlobalSettingsForCompare(*b)
	parts := []string{}
	if aa.UpdatedAt != bb.UpdatedAt {
		parts = append(parts, fmt.Sprintf("updatedAt local=%d remote=%d", aa.UpdatedAt, bb.UpdatedAt))
	}
	if aa.CurrentProviderID != bb.CurrentProviderID {
		parts = append(parts, fmt.Sprintf("provider local=%q remote=%q", aa.CurrentProviderID, bb.CurrentProviderID))
	}
	if aa.AIRequestProxyID != bb.AIRequestProxyID {
		parts = append(parts, fmt.Sprintf("proxyId local=%q remote=%q", aa.AIRequestProxyID, bb.AIRequestProxyID))
	}
	if aa.AutoApprovalEnabled != bb.AutoApprovalEnabled || aa.AlwaysAllowReadOnly != bb.AlwaysAllowReadOnly || aa.AlwaysAllowWrite != bb.AlwaysAllowWrite || aa.AlwaysAllowExecute != bb.AlwaysAllowExecute {
		parts = append(parts, "approval flags differ")
	}
	if !reflect.DeepEqual(aa.AllowedCommands, bb.AllowedCommands) || !reflect.DeepEqual(aa.DeniedCommands, bb.DeniedCommands) || !reflect.DeepEqual(aa.SlashCommands, bb.SlashCommands) {
		parts = append(parts, fmt.Sprintf("commands allowed=%d/%d denied=%d/%d slash=%d/%d", len(aa.AllowedCommands), len(bb.AllowedCommands), len(aa.DeniedCommands), len(bb.DeniedCommands), len(aa.SlashCommands), len(bb.SlashCommands)))
	}
	if !reflect.DeepEqual(aa.CollaborationPromptPresets, bb.CollaborationPromptPresets) || aa.CollaborationExtraPrompt != bb.CollaborationExtraPrompt {
		parts = append(parts, fmt.Sprintf("collaboration presets=%d/%d extra=%q/%q", len(aa.CollaborationPromptPresets), len(bb.CollaborationPromptPresets), aa.CollaborationExtraPrompt, bb.CollaborationExtraPrompt))
	}
	if len(parts) == 0 && !reflect.DeepEqual(aa, bb) {
		parts = append(parts, "other fields differ")
	}
	return strings.Join(parts, "; ")
}

func aiProxyNodesEqual(a, b []aitypes.AIProxyNode) bool {
	if len(a) != len(b) {
		return false
	}
	m := make(map[string]aitypes.AIProxyNode, len(a))
	for _, n := range a {
		m[n.ID] = n
	}
	for _, n := range b {
		e, ok := m[n.ID]
		if !ok || !reflect.DeepEqual(e, n) {
			return false
		}
	}
	return true
}

func normalizeSyncAIProviders(providers []aitypes.AIProviderProfile) []aitypes.AIProviderProfile {
	if providers == nil {
		return []aitypes.AIProviderProfile{}
	}
	now := time.Now().UnixMilli()
	normalized := make([]aitypes.AIProviderProfile, 0, len(providers))
	seen := make(map[string]struct{}, len(providers))
	for i, provider := range providers {
		provider.ID = strings.TrimSpace(provider.ID)
		if provider.ID == "" {
			provider.ID = fmt.Sprintf("ai-provider-%d-%d", now, i)
		}
		if _, ok := seen[provider.ID]; ok {
			continue
		}
		seen[provider.ID] = struct{}{}
		provider.Name = strings.TrimSpace(provider.Name)
		if provider.Name == "" {
			provider.Name = "未命名供应商"
		}
		provider.BaseURL = strings.TrimSpace(provider.BaseURL)
		provider.APIKey = strings.TrimSpace(provider.APIKey)
		provider.DedicatedProxyID = strings.TrimSpace(provider.DedicatedProxyID)
		if provider.UpdatedAt <= 0 {
			provider.UpdatedAt = now
		}
		normalized = append(normalized, provider)
	}
	return normalized
}

func normalizeSyncAIProxyNodes(nodes []aitypes.AIProxyNode) []aitypes.AIProxyNode {
	if nodes == nil {
		return []aitypes.AIProxyNode{}
	}
	now := time.Now().UnixMilli()
	normalized := make([]aitypes.AIProxyNode, 0, len(nodes))
	seen := make(map[string]struct{}, len(nodes))
	for i, node := range nodes {
		node.Host = strings.TrimSpace(node.Host)
		if node.Host == "" {
			continue
		}
		node.ID = strings.TrimSpace(node.ID)
		if node.ID == "" {
			node.ID = fmt.Sprintf("proxy-%d-%d", now, i)
		}
		if _, ok := seen[node.ID]; ok {
			continue
		}
		seen[node.ID] = struct{}{}
		node.Name = strings.TrimSpace(node.Name)
		node.Type = aitypes.NormalizeAIProxyType(node.Type)
		if node.Port <= 0 || node.Port > 65535 {
			node.Port = 1080
		}
		node.Username = strings.TrimSpace(node.Username)
		if node.UpdatedAt <= 0 {
			node.UpdatedAt = now
		}
		normalized = append(normalized, node)
	}
	return normalized
}
