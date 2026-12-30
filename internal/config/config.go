package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/text/encoding/ianaindex"

	"lumeterm/internal/apppaths"
	"lumeterm/internal/atomicfile"
)

// parseIntOrDefault 解析字符串为整数，失败时返回默认值
// ponytail: 不区分"0"和解析失败（保持向后兼容），通过日志诊断
func parseIntOrDefault(s string, def int) int {
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		slog.Error("配置整数解析失败", "raw", s, "error", err)
		return def
	}
	return v
}

func normalizeTerminalEncoding(value string) string {
	normalized := strings.TrimSpace(value)
	if normalized == "" {
		return "utf-8"
	}
	if strings.EqualFold(normalized, "utf8") || strings.EqualFold(normalized, "utf-8") {
		return "utf-8"
	}
	encodingValue, err := ianaindex.IANA.Encoding(normalized)
	if err != nil || encodingValue == nil {
		return "utf-8"
	}
	name, err := ianaindex.IANA.Name(encodingValue)
	if err != nil || strings.TrimSpace(name) == "" {
		return "utf-8"
	}
	return strings.ToLower(strings.TrimSpace(name))
}

// Connection struct
type Connection struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Host                string `json:"host"`
	Port                int    `json:"port"`
	Username            string `json:"username"`
	Password            string `json:"password,omitempty"`
	AuthMethod          string `json:"authMethod"`
	PrivateKey          string `json:"privateKey,omitempty"`
	Passphrase          string `json:"passphrase,omitempty"`
	Group               string `json:"group,omitempty"` // 服务器分组，空=未分组
	Os                  string `json:"os,omitempty"`
	CredentialID        string `json:"credentialId,omitempty"` // ponytail: 非空时用 Credential 认证，忽略内联字段
	TerminalInitPath    string `json:"terminalInitPath,omitempty"`
	FileManagerInitPath string `json:"fileManagerInitPath,omitempty"`
	TerminalEncoding    string `json:"terminalEncoding,omitempty"`
	AllowLegacySSHRSA   bool   `json:"allowLegacySshRsa,omitempty"`
	// AutoReconnect 自动重连(按服务器粒度,默认关):传输/保活断开后前端自动重连该会话。
	AutoReconnect bool   `json:"autoReconnect,omitempty"`
	ProxyMode     string `json:"proxyMode,omitempty"`
	ProxyNodeID   string `json:"proxyNodeId,omitempty"`
	ProxyType     string `json:"proxyType,omitempty"`
	ProxyHost     string `json:"proxyHost,omitempty"`
	ProxyPort     int    `json:"proxyPort,omitempty"`
	ProxyUsername string `json:"proxyUsername,omitempty"`
	ProxyPassword string `json:"proxyPassword,omitempty"`
	// ProxyAllowInsecureTLS 允许 HTTPS 代理使用自签/不受信任证书：仅跳过代理本身的 TLS 校验，
	// 隧道内的 SSH 握手与 AI 请求的目标证书仍正常校验。
	ProxyAllowInsecureTLS bool  `json:"proxyAllowInsecureTls,omitempty"`
	LastModified          int64 `json:"last_modified,omitempty"` // Unix 毫秒时间戳，合并时判断新旧
}

// Credential 可复用的认证凭据，多个 Connection 可引用同一 Credential
type Credential struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	AuthMethod   string `json:"authMethod"` // "password" | "privateKey"
	Username     string `json:"username"`
	Password     string `json:"password,omitempty"`      // 加密存储
	PrivateKey   string `json:"privateKey,omitempty"`    // 加密存储
	Passphrase   string `json:"passphrase,omitempty"`    // 加密存储
	LastModified int64  `json:"last_modified,omitempty"` // Unix 毫秒时间戳
}

type ChmodDialogSettings struct {
	Mode                  string `json:"mode,omitempty"`
	IncludeSubdirectories bool   `json:"includeSubdirectories,omitempty"`
	AutoApplyLastSettings bool   `json:"autoApplyLastSettings,omitempty"`
	LastModified          int64  `json:"last_modified,omitempty"`
}

type TransferTuningSettings struct {
	MaxPacketKiB        int  `json:"maxPacketKiB,omitempty"`
	MaxRequestsPerFile  int  `json:"maxRequestsPerFile,omitempty"`
	ConcurrentWrites    bool `json:"concurrentWrites,omitempty"`
	ApplyToSharedClient bool `json:"applyToSharedClient,omitempty"`
	Configured          bool `json:"configured,omitempty"`
}

type FileManagerSettings struct {
	ChmodDialog                     ChmodDialogSettings    `json:"chmodDialog,omitempty"`
	DoubleClickUncompressArchive    bool                   `json:"doubleClickUncompressArchive,omitempty"`
	SmartUncompressConflictStrategy string                 `json:"smartUncompressConflictStrategy,omitempty"`
	AutoRefreshDisabled             bool                   `json:"autoRefreshDisabled,omitempty"`
	MaxEditSizeMB                   int                    `json:"maxEditSizeMB,omitempty"`
	TransferTuning                  TransferTuningSettings `json:"transferTuning,omitempty"`
}

// 文件编辑大小上限相关常量（单位 MB）。
const (
	fileManagerMaxEditSizeDefaultMB = 5
	fileManagerMaxEditSizeHardCapMB = 50 // 与底层 ReadFileBytes 的内存安全防线对齐，用户配置不可超过
)

// normalizeFileManagerMaxEditSizeMB 将用户配置的编辑大小上限归一化到合法范围 [1, 50]。
// 未配置（0）或越界时返回默认值 5MB，保证老配置文件行为不变。
func normalizeFileManagerMaxEditSizeMB(mb int) int {
	if mb < 1 || mb > fileManagerMaxEditSizeHardCapMB {
		return fileManagerMaxEditSizeDefaultMB
	}
	return mb
}

type AppSettings struct {
	WebviewGpuDisabled bool                 `json:"webviewGpuDisabled,omitempty"`
	ThemePackages      ThemePackageSettings `json:"themePackages,omitempty"`
	TasksDir           string               `json:"tasksDir,omitempty"` // ponytail: 自定义 AI 对话存储路径, 空则用默认 configDir/tasks
}

type WorkspacePrefs struct {
	RememberWorkspace         bool   `json:"rememberWorkspace"`
	WorkspacePersistenceLevel string `json:"workspacePersistenceLevel,omitempty"`
}

// PersistedPortForward 端口映射持久化记录, 按 serverId(=Connection.ID) 分组存储.
// Enabled=true 表示期望运行态, false 表示已停止. LastModified 供未来同步合并使用.
type PersistedPortForward struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	LocalHost    string `json:"localHost"`
	LocalPort    string `json:"localPort"`
	RemoteHost   string `json:"remoteHost"`
	RemotePort   string `json:"remotePort"`
	Enabled      bool   `json:"enabled"`
	LastModified int64  `json:"lastModified,omitempty"`
}

type ConfigManager struct {
	configDir                 string
	programDir                string
	connFile                  string
	credFile                  string
	davFile                   string
	key                       []byte
	gcm                       cipher.AEAD // ponytail: 仅用于解密旧版密文（明文存储过渡），不再用于加密
	syncModeFile              string
	autoSyncEnabledFile       string
	syncTimeFile              string // 本地快照时间戳文件
	lastSyncFile              string // 上次同步时间戳文件（仅在同步完成时更新）
	tombstoneFile             string // 同步删除墓碑（连接/凭据）
	recoveryPasswordFile      string // 恢复密码（明文存储，0600）
	quickCmdFile              string
	paramHistFile             string
	fileManagerSettingsFile   string
	workspaceStateFile        string
	workspacePrefsFile        string
	workspaceSessionStateFile string
	portForwardsFile          string
	appSettingsFile           string
	historyDir                string
	globalHistFile            string
	mu                        sync.RWMutex
	connCache                 []Connection // 缓存连接列表
	connCacheDirty            bool         // 缓存是否需要刷新
	credCache                 []Credential // 缓存凭据列表
	credCacheDirty            bool         // 凭据缓存是否需要刷新
	syncRunning               atomic.Bool  // AutoSync 并发去重
	syncPending               atomic.Bool  // 同步进行中又有新请求：结束后补跑
	syncStateMu               sync.Mutex   // 协调 syncRunning/syncPending 交接，避免补跑标记无人消费
	syncDataVersion           atomic.Int64 // 同步类数据（连接/凭据/快捷命令/AI/代理/墓碑）写入代次
	orderIntentVersion        atomic.Int64 // 手动排序代次：旧分组顺序迁移写入前核对，避免覆盖更新的手动排序
	syncDoneSinceStart        atomic.Bool  // 本次启动后已有同步完成（旧分组顺序迁移判定用）
	lastSyncRemoteOrderWon    atomic.Bool  // 最近一次同步是否采用了远端连接顺序（粘性，判定后失效）
	syncEventForTest          func(string, map[string]interface{})
	syncProvidersForTest      func() ([]providerEntry, []providerFailure)
	onDeleteConnection        func(string) // 删除连接时回调（清理 pingStates 等包级状态）
}

func NewConfigManager() *ConfigManager {
	dir := filepath.Join(apppaths.DataRoot(), "config")

	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Fatalf("无法创建配置目录 %s: %v", dir, err)
	}

	var key []byte

	connFile := filepath.Join(dir, "connections.json")
	credFile := filepath.Join(dir, "credentials.json")
	davFile := filepath.Join(dir, "webdav.json")
	quickCmdFile := filepath.Join(dir, "quick_commands.json")
	paramHistFile := filepath.Join(dir, "param_history.json")
	fileManagerSettingsFile := filepath.Join(dir, "file_manager_settings.json")
	workspaceStateFile := filepath.Join(dir, "workspace_state.json")
	workspacePrefsFile := filepath.Join(dir, "workspace_prefs.json")
	workspaceSessionStateFile := filepath.Join(dir, "workspace_sessions.json")
	portForwardsFile := filepath.Join(dir, "port_forwards.json")
	appSettingsFile := filepath.Join(dir, "app_settings.json")
	historyDir := filepath.Join(dir, "history")
	if err := os.MkdirAll(historyDir, 0755); err != nil {
		log.Printf("[NewConfigManager] 无法创建历史目录 %s: %v", historyDir, err)
	}

	// 配置明文存储：密钥文件与密文本就同目录，本地加密无真实防护，已退役。
	// 旧版密钥文件（lumin.key）存在时加载，仅用于解密旧密文（读兼容过渡）；全新用户用随机占位 key（不落盘）。
	// 退役计划：v1.4.0 起明文化写入；存量用户任何一次配置保存即完成密文→明文迁移。
	// v1.5.0 起可删除本兼容分支与 decrypt 的旧密文路径（届时活跃用户均已经过 1.4.x 完成迁移；
	// 直接从 1.3.x 跳到删除版的用户需重填凭据密码，属可接受的边缘损失）。
	if data, err := os.ReadFile(filepath.Join(dir, "lumin.key")); err == nil && len(data) == 32 {
		key = data
	} else {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			log.Fatalf("无法生成占位密钥: %v", err)
		}
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		log.Fatalf("无法创建 AES cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		log.Fatalf("无法创建 GCM: %v", err)
	}

	return &ConfigManager{
		configDir:                 dir,
		connFile:                  connFile,
		credFile:                  credFile,
		davFile:                   davFile,
		key:                       key,
		gcm:                       gcm,
		syncModeFile:              filepath.Join(dir, "sync_mode.json"),
		autoSyncEnabledFile:       filepath.Join(dir, "auto_sync_enabled.json"),
		syncTimeFile:              filepath.Join(dir, "snapshot_time"),
		lastSyncFile:              filepath.Join(dir, "last_sync_time"),
		tombstoneFile:             filepath.Join(dir, "sync_tombstones.json"),
		recoveryPasswordFile:      filepath.Join(dir, "recovery_password"),
		quickCmdFile:              quickCmdFile,
		paramHistFile:             paramHistFile,
		fileManagerSettingsFile:   fileManagerSettingsFile,
		workspaceStateFile:        workspaceStateFile,
		workspacePrefsFile:        workspacePrefsFile,
		workspaceSessionStateFile: workspaceSessionStateFile,
		portForwardsFile:          portForwardsFile,
		appSettingsFile:           appSettingsFile,
		historyDir:                historyDir,
		globalHistFile:            filepath.Join(historyDir, "global.json"),
	}
}

func (c *ConfigManager) GetConnections() []Connection {
	c.mu.RLock()
	if !c.connCacheDirty && c.connCache != nil {
		result := make([]Connection, len(c.connCache))
		copy(result, c.connCache)
		c.mu.RUnlock()
		return result
	}
	c.mu.RUnlock()

	// 缓存未命中，升级为写锁刷新缓存
	c.mu.Lock()
	// double-check：另一个 goroutine 可能已经刷新了
	if !c.connCacheDirty && c.connCache != nil {
		result := make([]Connection, len(c.connCache))
		copy(result, c.connCache)
		c.mu.Unlock()
		return result
	}
	conns := c.getConnectionsLocked()
	c.connCache = conns
	c.connCacheDirty = false
	result := make([]Connection, len(conns))
	copy(result, conns)
	c.mu.Unlock()
	return result
}

// getConnectionsLocked 读取连接列表，调用方需持有 c.mu
func (c *ConfigManager) getConnectionsLocked() []Connection {
	data, err := os.ReadFile(c.connFile)
	if err != nil {
		return []Connection{}
	}
	var conns []Connection
	if err := json.Unmarshal(data, &conns); err != nil {
		log.Printf("[getConnectionsLocked] json.Unmarshal failed: %v", err)
		return []Connection{}
	}
	for i := range conns {
		conns[i].Password = c.decrypt(conns[i].Password)
		conns[i].Passphrase = c.decrypt(conns[i].Passphrase)
		conns[i].PrivateKey = c.decryptOrPassthrough(conns[i].PrivateKey)
		conns[i].ProxyPassword = c.decrypt(conns[i].ProxyPassword)
		sanitizeConnectionProxyConfig(&conns[i])
		conns[i].TerminalEncoding = normalizeTerminalEncoding(conns[i].TerminalEncoding)
	}
	return conns
}

// decryptOrPassthrough 尝试解密 PrivateKey，失败则原样返回
// 用于明文私钥到加密私钥的平滑迁移：旧配置里 PrivateKey 是明文 PEM，加密后是 hex
// ponytail: 用 "-----BEGIN" 前缀区分明文与密文，PEM 头固定以此开头，hex 不含
func (c *ConfigManager) decryptOrPassthrough(text string) string {
	if text == "" {
		return ""
	}
	if strings.HasPrefix(text, "-----BEGIN") {
		return text
	}
	return c.decrypt(text)
}

// GetConnectionByID 按 ID 返回连接的深拷贝。
// 返回值语义避免返回指向内部临时切片的指针，防止调用方修改的是副本而非真实配置。
func (c *ConfigManager) GetConnectionByID(id string) (Connection, bool) {
	conns := c.GetConnections()
	for _, conn := range conns {
		if conn.ID == id {
			return conn, true
		}
	}
	return Connection{}, false
}

// GetConnectionsMasked 返回掩码后的连接列表，用于前端显示
func (c *ConfigManager) GetConnectionsMasked() []Connection {
	conns := c.GetConnections()
	for i := range conns {
		if conns[i].Password != "" {
			conns[i].Password = "****"
		}
		if conns[i].PrivateKey != "" {
			conns[i].PrivateKey = "[key configured]"
		}
		if conns[i].Passphrase != "" {
			conns[i].Passphrase = "****"
		}
		if conns[i].ProxyPassword != "" {
			conns[i].ProxyPassword = "****"
		}
	}
	return conns
}

// SaveConnection 保留给不处理错误的内部兼容调用；Wails 等交互入口应使用
// SaveConnectionWithError，避免把写盘失败误报成保存成功。
func (c *ConfigManager) SaveConnection(conn Connection, noSync bool) Connection {
	saved, err := c.SaveConnectionWithError(conn, noSync)
	if err != nil {
		log.Printf("[SaveConnection] failed to save connections: %v", err)
	}
	return saved
}

func (c *ConfigManager) SaveConnectionWithError(conn Connection, noSync bool) (Connection, error) {
	sanitizeConnectionProxyConfig(&conn)
	conn.TerminalEncoding = normalizeTerminalEncoding(conn.TerminalEncoding)
	c.mu.Lock()
	defer c.mu.Unlock()
	conns := c.getConnectionsLocked()
	if conn.ID == "" {
		// ponytail: 用 crypto/rand 替代 UnixNano，避免 Windows 精度不足导致 ID 冲突
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			conn.ID = strconv.FormatInt(time.Now().UnixNano(), 10)
		} else {
			conn.ID = fmt.Sprintf("%x", b)
		}
		conns = append(conns, conn)
	} else {
		found := false
		for i, existing := range conns {
			if existing.ID == conn.ID {
				// If no new password provided, keep old
				if conn.Password == "" && existing.Password != "" {
					conn.Password = existing.Password
				}
				// If no new private key provided, keep old
				if conn.PrivateKey == "" && existing.PrivateKey != "" {
					conn.PrivateKey = existing.PrivateKey
				}
				// If no new passphrase provided, keep old
				if conn.Passphrase == "" && existing.Passphrase != "" {
					conn.Passphrase = existing.Passphrase
				}
				if conn.ProxyMode == "custom" && conn.ProxyPassword == "" && existing.ProxyPassword != "" {
					conn.ProxyPassword = existing.ProxyPassword
				}
				conns[i] = conn
				found = true
				break
			}
		}
		if !found {
			conns = append(conns, conn)
		}
	}

	conn.LastModified = time.Now().UnixMilli()
	// 更新 conns 中对应条目的时间戳
	for i, s := range conns {
		if s.ID == conn.ID {
			conns[i].LastModified = conn.LastModified
			break
		}
	}

	if err := c.saveConnectionsFile(conns); err != nil {
		return conn, err
	}
	// 同 id 重新保存视为复活：清掉旧墓碑，避免被同步再压回去
	c.clearConnectionTombstonesLocked([]string{conn.ID})
	c.connCacheDirty = true // 标记缓存需要刷新
	if noSync {
		// ponytail: 连接前仅写盘不触发同步，等 OS 更新后一起同步，避免两次上传
	} else {
		c.bumpSnapshotTime()
		go c.AutoSync()
	}
	return conn, nil
}

// saveConnectionsFile 加密并原子写入连接列表，调用方需持有 c.mu
func (c *ConfigManager) saveConnectionsFile(conns []Connection) error {
	toSave := make([]Connection, len(conns))
	copy(toSave, conns)
	for i := range toSave {
		encPass, err := c.encrypt(toSave[i].Password)
		if err != nil {
			return fmt.Errorf("encrypt password: %w", err)
		}
		encPhrase, err := c.encrypt(toSave[i].Passphrase)
		if err != nil {
			return fmt.Errorf("encrypt passphrase: %w", err)
		}
		encKey, err := c.encrypt(toSave[i].PrivateKey)
		if err != nil {
			return fmt.Errorf("encrypt privateKey: %w", err)
		}
		encProxyPass, err := c.encrypt(toSave[i].ProxyPassword)
		if err != nil {
			return fmt.Errorf("encrypt proxyPassword: %w", err)
		}
		toSave[i].Password = encPass
		toSave[i].Passphrase = encPhrase
		toSave[i].PrivateKey = encKey
		toSave[i].ProxyPassword = encProxyPass
	}
	data, err := json.MarshalIndent(toSave, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal connections: %w", err)
	}
	// 原子写入：先写临时文件，再 rename 覆盖，避免中断损坏原文件
	if err := atomicfile.Write(c.connFile, data, 0600); err != nil {
		return err
	}
	c.bumpSyncDataVersion()
	return nil
}

// loadRawFile 读取配置文件的原始 JSON 字符串（用于同步快照）
func (c *ConfigManager) loadRawFile(path string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// SetProgramDir 注入程序目录路径（用于内置主题包等需要程序路径的场景）
func (c *ConfigManager) SetProgramDir(dir string) {
	c.programDir = dir
}

// SetOnDeleteConnection 注入删除连接回调（清理 pingStates 等包级状态）
func (c *ConfigManager) SetOnDeleteConnection(fn func(string)) {
	c.onDeleteConnection = fn
}

// GetConfigDir 返回配置目录路径
func (c *ConfigManager) GetConfigDir() string {
	return c.configDir
}

// BumpSnapshotTime 导出包装器：更新本地快照时间戳
func (c *ConfigManager) BumpSnapshotTime() int64 { return c.bumpSnapshotTime() }

// LoadLastSyncTimeMax 导出包装器：取所有后端最大同步时间
func (c *ConfigManager) LoadLastSyncTimeMax() int64 { return c.loadLastSyncTimeMax() }

// dialAddr 拼接 host:port，自动处理 IPv6 地址。
// ponytail: 与 ssh.go 中的 dialAddr 重复；config 簇迁移到 internal/config 后无法直接调用 package main 的版本。
// 升级路径：未来下沉到共享 netutil 包后两处统一引用。
func dialAddr(host string, port int) string {
	host = strings.TrimSpace(host)
	host = strings.Trim(host, "[]")
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// getKnownHostsPath 返回跨平台的 known_hosts 文件路径。
// ponytail: 与 ssh.go 中的 getKnownHostsPath 重复；config 簇迁移后 sftp.go 需要独立调用。
// 升级路径：同 dialAddr，下沉到共享包后统一。
func getKnownHostsPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ssh", "known_hosts")
}

func NormalizeTerminalEncoding(value string) string {
	return normalizeTerminalEncoding(value)
}

func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return atomicfile.Write(path, data, perm)
}
