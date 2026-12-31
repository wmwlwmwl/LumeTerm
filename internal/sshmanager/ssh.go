package sshmanager

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lumeterm/internal/config"
	"lumeterm/internal/localsftp"
	"lumeterm/internal/terminalstream"
	"lumeterm/internal/transfer"
	"lumeterm/internal/wailsevents"

	"github.com/pkg/sftp"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	defaultTermRows = 24
	defaultTermCols = 80
)

// ─── 类型别名：引用 config 包类型 ──────────────────────────
type (
	Connection             = config.Connection
	TransferTuningSettings = config.TransferTuningSettings
	PersistedPortForward   = config.PersistedPortForward
)

// ErrHostKeyChanged 在远程主机密钥发生变化时返回，需要用户确认
var ErrHostKeyChanged = errors.New("host key has changed")

// ErrAuthFailed 在 SSH 认证失败时返回。此时连接本身是通的、主机密钥已校验过，
// 用户补上正确密码即可重试，因此不应连带丢弃「只接受本次」的临时密钥授权。
var ErrAuthFailed = errors.New("认证失败")

var sshHostKeyAlgorithms = []string{
	"ssh-ed25519",
	"ecdsa-sha2-nistp256",
	"ecdsa-sha2-nistp384",
	"ecdsa-sha2-nistp521",
	"rsa-sha2-512",
	"rsa-sha2-256",
}

func hostKeyAlgorithmsForConnection(conn Connection) []string {
	algorithms := append([]string(nil), sshHostKeyAlgorithms...)
	if conn.AllowLegacySSHRSA {
		algorithms = append(algorithms, ssh.KeyAlgoRSA)
	}
	return algorithms
}

const (
	postAuthSlowNoticeTimeout = 10 * time.Second
	postAuthChannelTimeout    = 30 * time.Second
	sftpInitWaitTimeout       = 5 * time.Second
	// ponytail: pkg/sftp 无 per-op deadline,SFTP subsystem 慢时会永久阻塞 getSystemInfo,
	// 致前端递归 setTimeout 链断裂(数据不刷新)。用 goroutine+timer 兜底放弃等待,
	// 残留 goroutine 随 keepalive 关连时退出。15s < 命令超时 30s,先暴露部署问题。
	probeDeployTimeout = 15 * time.Second
	// 保活略松：单次超时不立刻拆线，连续失败达阈值才清理共享连接。
	sshKeepaliveInterval = 15 * time.Second
	sshKeepaliveTimeout  = 20 * time.Second
	sshKeepaliveFailMax  = 3
)

// PendingHostKey 保存等待用户确认的主机密钥变更信息
type PendingHostKey struct {
	Conn           Connection
	Hostname       string
	NewKey         ssh.PublicKey
	NewFingerprint string
	OldKeys        []knownhosts.KnownKey
}

// sshClientEntry 保存单个 SSH 连接共享的 client 和 sftp 实例
// 同一服务器的多个终端复用同一 TCP 连接
type sshClientEntry struct {
	Client        *ssh.Client
	NetConn       net.Conn
	SFTP          *sftp.Client
	SFTPReady     chan struct{}
	SFTPReadyOnce sync.Once
	SFTPInitErr   error
	closing       bool // 由 m.mu 保护
}

// trackedSSHConn 记录 SSH transport 是否已读失败/被关闭。
// 整机断线时 x/crypto 读循环先收到错误再关闭所有 channel，各子终端的
// session.Wait 往往早于 client.Wait 的整机清理返回；靠该标记可确定性区分
// 「整机断线」与「单个 shell 退出」，避免前端把断线中的子终端逐个删除，
// 导致重连只能恢复根终端。
type trackedSSHConn struct {
	net.Conn
	dead atomic.Bool
}

func (c *trackedSSHConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil {
		c.dead.Store(true)
	}
	return n, err
}

func (c *trackedSSHConn) Close() error {
	c.dead.Store(true)
	return c.Conn.Close()
}

// isTransportDead 判断连接是否已记录 transport 断线；非 tracked 连接(如测试桩)
// 视为存活，保持原有行为。
func isTransportDead(conn net.Conn) bool {
	c, ok := conn.(*trackedSSHConn)
	return ok && c.dead.Load()
}

type SessionData struct {
	ConnKey             string // 共享客户端查找键: user@host:port
	Session             *ssh.Session
	Stdin               io.WriteCloser
	HistoryStream       *terminalstream.CommandHistoryParser
	RemoteHistoryActive bool
	GroupSessionId      string // 对子终端有效：父会话 sessionId（用于历史事件归组）
	ShellPath           string
	TerminalInitPath    string
	TerminalEncoding    string
	CurrentCwd          string
	PromptReady         bool
	manualInputSeq      uint64 // 由 m.mu 保护，用于阻止旧命令覆盖后续手动输入。
	// Local terminal & Serial support
	IsLocal         bool
	IsSerial        bool
	LocalPTYWindows any
	LocalPTYUnix    *os.File
	SerialPort      io.ReadWriteCloser
	Cmd             *exec.Cmd
	WSLDistro       string
	LocalSFTPSrv    *localsftp.Server            // embedded SFTP server; non-nil when file manager is available
	OSCCwdParser    *terminalstream.OSCCWDParser // WSL-only: parses ESC]733;<b64>BEL CWD markers from the ConPTY stream
	// Gen is a per-session-instance generation counter incremented each time a
	// local/serial session reuses the same sessionId (fast reconnect). Background
	// goroutines (the serial read loop, the local cmd-waiter, pipeLocalOutput)
	// capture gen at startup and, on teardown, only clean up if the entry still
	// carries the same gen — otherwise a newer instance has replaced it and the
	// old goroutine must leave the map alone to avoid killing the new session.
	Gen uint64
	// execGate 是受控命令的执行令牌:容量 1,在锁内按需创建。令牌绑定当前实例,
	// 同一终端同时只允许一条受控命令进入执行区;不同终端(即使共享 SSH 连接)互不阻塞。
	execGate          chan struct{}
	execUnconfirmedAt time.Time                          // 后台收尾超过此时刻后不再排队，由 m.mu 保护。
	outputTaps        map[chan []byte]*terminalEndMarker // 与 execGate 属于同一实例，由 m.mu 保护。
}

type transferBackend struct {
	manager *SSHManager
}

func (b transferBackend) ClientEntry(sessionID string) (*ssh.Client, *sftp.Client, error) {
	return b.manager.GetClientEntry(sessionID)
}

func (b transferBackend) SFTPClient(sessionID string) (*sftp.Client, error) {
	return b.manager.GetSFTPClient(sessionID)
}

func (b transferBackend) ExecuteCommand(ctx context.Context, client *ssh.Client, command string) (string, error) {
	return b.manager.ExecuteCmdWithClientContext(ctx, client, command)
}

func (b transferBackend) ExecuteLongCommand(ctx context.Context, client *ssh.Client, command string) (string, error) {
	return b.manager.ExecuteLongCmdWithClientContext(ctx, client, command)
}

func (b transferBackend) DeleteRemote(ctx context.Context, sessionID string, remotePath string, isDir bool) error {
	return b.manager.DeleteItemContext(ctx, sessionID, remotePath, isDir)
}

func (b transferBackend) MkdirRemote(ctx context.Context, sessionID string, remotePath string) error {
	return b.manager.MkdirContext(ctx, sessionID, remotePath)
}

func (b transferBackend) RenameRemote(ctx context.Context, sessionID string, oldPath string, newPath string) error {
	return b.manager.RenameItemContext(ctx, sessionID, oldPath, newPath)
}

func (b transferBackend) TryReserveUploadChannel(sessionID string) bool {
	return b.manager.tryReserveUploadChannel(sessionID)
}

func (b transferBackend) ReleaseUploadChannels(sessionID string, count int) {
	b.manager.releaseUploadChannels(sessionID, count)
}

type transferSink struct {
	manager *SSHManager
}

func (s transferSink) Emit(event string, payload any) {
	switch progress := payload.(type) {
	case transfer.DownloadProgress:
		s.manager.transferService.UpdateMCPTransferFromDownloadEvent(
			progress.SessionID,
			progress.DownloadID,
			progress.Mode,
			progress.Phase,
			progress.Status,
			progress.Progress,
			progress.BytesDone,
			progress.BytesTotal,
			progress.Current,
			progress.Detail,
		)
		payload = map[string]interface{}{
			"downloadId": progress.DownloadID,
			"mode":       progress.Mode,
			"phase":      progress.Phase,
			"status":     progress.Status,
			"progress":   progress.Progress,
			"bytesDone":  progress.BytesDone,
			"bytesTotal": progress.BytesTotal,
			"current":    progress.Current,
			"detail":     progress.Detail,
		}
	case transfer.CompressedUploadProgress:
		s.manager.transferService.UpdateMCPTransferFromCompressedUploadEvent(
			progress.SessionID,
			progress.UploadID,
			progress.Phase,
			progress.Progress,
			progress.BytesDone,
			progress.BytesTotal,
			progress.Current,
			progress.Detail,
		)
		payload = map[string]interface{}{
			"uploadId":      progress.UploadID,
			"phase":         progress.Phase,
			"progress":      progress.Progress,
			"phaseProgress": progress.PhaseProgress,
			"bytesDone":     progress.BytesDone,
			"bytesTotal":    progress.BytesTotal,
			"current":       progress.Current,
			"detail":        progress.Detail,
		}
	}
	if s.manager != nil {
		wailsevents.Emit(event, payload)
	}
}

// SSHAppBackend 抽象 SSHManager 对 App 的依赖（WebSocket 输出 + 缓冲清理）。
type SSHAppBackend interface {
	WriteWsOutput(sessionId string, data []byte)
	CleanupSession(sessionId string)
}

type SSHManager struct {
	ctx                 context.Context
	app                 SSHAppBackend                 // reference to App for WebSocket output delivery
	configManager       *config.ConfigManager         // 端口转发持久化等配置管理
	sessions            map[string]*SessionData       // terminalId -> terminal session
	clients             map[string]*sshClientEntry    // connKey -> shared client+SFTP
	connTerminals       map[string][]string           // connKey -> terminal sessionIds
	probeDeployed       map[string]bool               // connKey -> probe.sh deployed
	probeFailed         map[string]int                // connKey -> probe.sh deploy fail count (max 3)
	probeRunFailed      map[string]int                // connKey -> probe script run fail count (reset on success)
	probeInFlight       map[string]*probeCall         // connKey|mode|client -> 正在执行的探针, 并发请求共享结果
	terminalCwdInFlight map[string]*terminalCwdCall   // sessionId -> 正在解析的终端 cwd, 并发调用共享结果
	remoteFeatures      map[string]map[string]int     // connKey -> 远端能力探测结果: 1 是 / -1 否（busybox/openwrt）
	pendingHostKeys     map[string]*PendingHostKey    // sessionId -> pending host key info
	tempAcceptedKeys    map[string]string             // sessionId -> fingerprint (accept this time only)
	pendingCancels      map[string]context.CancelFunc // sessionId -> cancel func for in-progress Connect
	transferService     *transfer.Service
	portForwards        map[string]*managedPortForward
	// recentDisconnects 整机断开(transport/keepalive)现场记录,parentSessionId 为键,
	// 供 MCP reconnect_server 定位并重连;mcpReconnectFailures 记录同一会话连续重连
	// 失败次数,每达阈值提醒用户。均由 mu 保护,详见 ssh_reconnect.go。
	recentDisconnects    map[string]*DisconnectedSessionRecord
	mcpReconnectFailures map[string]int
	// recentClosed 已关闭终端 id → 关闭现场记录(所属 connKey/时间),带 TTL 与容量
	// 上限,由 mu 保护。供外部 MCP「终端跟随最新」把已关闭标签的失效 session_id
	// 兜底解析到同服务器最新终端,未记录的 id 不会路由到任何连接。
	recentClosed map[string]closedTerminalRecord
	mu           sync.RWMutex
	// uploadGateMu 串行化上传通道额度的检查与扣减，保证并发上传池不会一起越过预留水位。
	uploadGateMu sync.Mutex
	pendingMu    sync.Mutex
	// ownershipCache 缓存 chmod 弹窗的账号/属组候选（sessionId → 结果 + 抓取时间），
	// 避免每次打开弹窗都远程执行 getent passwd/group。由 ownershipCacheMu 保护。
	ownershipCacheMu sync.Mutex
	ownershipCache   map[string]ownershipCacheEntry
	// connectLocks 按 connKey 串行化 Connect 的拨号流程:防止前端手动/自动重连与
	// MCP reconnect_server 并发对同一服务器各建一条 transport(重复连接泄漏)。
	// connectLocksMu 保护 connectLocks 表本身;表随服务器数量增长,量级很小(数百以内)。
	connectLocks   map[string]*sync.Mutex
	connectLocksMu sync.Mutex
	// reconnectLocks 按 connKey 串行化 MCP ReconnectDisconnectedSession 的完整恢复
	// 序列(解析配置→拨号→重开子终端→清理记录),避免并发 reconnect_server 拿到同一
	// 条断连记录后重复重开子终端。与 connectLocks 相互独立,不会与 Connect 内的锁死锁。
	reconnectLocks   map[string]*sync.Mutex
	reconnectLocksMu sync.Mutex
	bufPool          sync.Pool
	// nextGen is the monotonic source of SessionData.Gen values, used to tell
	// apart two local/serial sessions that reused the same sessionId (fast
	// reconnect). Guarded by mu.
	nextGen uint64
	// fileOps 是「右键压缩/解压/预览、递归 chmod、删除大目录」等同步等待型
	// 远端长操作的取消注册表（opID → cancel），由 Wails binding 传入 opID。
	fileOps *fileOperationRegistry
	// containerEngines 保存每个会话的容器引擎偏好与探测缓存，零值可用。
	containerEngines containerEngineRegistry
}

// dialAddr 拼接 host:port，自动处理 IPv6 地址
// 如果 host 本身已带 [] 会先去除，避免 net.JoinHostPort 重复包裹
func dialAddr(host string, port int) string {
	host = strings.TrimSpace(host)
	host = strings.Trim(host, "[]")
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// DialAddr 导出包装器
func DialAddr(host string, port int) string { return dialAddr(host, port) }

// ─── 导出包装器：供 package main 通过 ssh_alias.go 调用的工具函数 ──

func ShellQuotePath(path string) string { return shellQuotePath(path) }

func RunCommandWithSessionContext(ctx context.Context, session *ssh.Session, cmd string, timeout time.Duration) (string, error) {
	return runCommandWithSessionContext(ctx, session, cmd, timeout)
}

func EnsureContextActive(ctx context.Context) error { return ensureContextActive(ctx) }

func WriteStringChunksWithContext(ctx context.Context, writer io.Writer, content string) error {
	return writeStringChunksWithContext(ctx, writer, content)
}

const RemoteCmdLongTimeout = remoteCmdLongTimeout

func NewCommandExecutionToken() string { return newCommandExecutionToken() }

func NewSSHManager() *SSHManager {
	manager := &SSHManager{
		sessions:            make(map[string]*SessionData),
		clients:             make(map[string]*sshClientEntry),
		connTerminals:       make(map[string][]string),
		probeDeployed:       make(map[string]bool),
		probeFailed:         make(map[string]int),
		probeRunFailed:      make(map[string]int),
		probeInFlight:       make(map[string]*probeCall),
		terminalCwdInFlight: make(map[string]*terminalCwdCall),
		remoteFeatures:      make(map[string]map[string]int),
		pendingHostKeys:     make(map[string]*PendingHostKey),
		tempAcceptedKeys:    make(map[string]string),
		pendingCancels:      make(map[string]context.CancelFunc),
		connectLocks:        make(map[string]*sync.Mutex),
		reconnectLocks:      make(map[string]*sync.Mutex),
		portForwards:        make(map[string]*managedPortForward),
		recentClosed:        make(map[string]closedTerminalRecord),
		fileOps:             newFileOperationRegistry(),
		bufPool: sync.Pool{
			New: func() any {
				buf := make([]byte, 32768)
				return &buf
			},
		},
	}
	manager.transferService = transfer.NewService(transferBackend{manager: manager}, transferSink{manager: manager})
	return manager
}

// SetApp 注入 App 后端（用于 WebSocket 输出和缓冲清理）
func (m *SSHManager) SetApp(app SSHAppBackend) {
	m.app = app
}

// SetConfigManager 注入配置管理器（用于端口转发持久化等）
func (m *SSHManager) SetConfigManager(cm *config.ConfigManager) {
	m.configManager = cm
}

// SetLifecycleContext 注入应用生命周期上下文（连接与后台任务随应用退出取消）。
func (m *SSHManager) SetLifecycleContext(ctx context.Context) {
	m.ctx = ctx
}

// GetSession 返回指定会话的 SessionData（只读快照，调用方不得修改内部字段）。
func (m *SSHManager) GetSession(sessionId string) (*SessionData, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[sessionId]
	return s, ok
}

// SnapshotSessionsAndSftpAvailability 返回会话表快照和各 connKey 的 SFTP 可用性。
// 用于 mcp_bridge 列举会话描述符，避免外部直接访问 mu/sessions/clients。
func (m *SSHManager) SnapshotSessionsAndSftpAvailability() (map[string]*SessionData, map[string]bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sessions := make(map[string]*SessionData, len(m.sessions))
	for k, v := range m.sessions {
		sessions[k] = v
	}
	sftpAvail := make(map[string]bool, len(m.clients))
	for k, v := range m.clients {
		if v != nil && v.SFTP != nil {
			sftpAvail[k] = true
		}
	}
	return sessions, sftpAvail
}

// LatestTerminalIDsByConnKey 返回每个连接(connKey)上最新打开且仍存活的终端 id。
// connTerminals 按 setupSession/OpenTerminal 顺序追加、移除时保序，末尾即最新；
// 供外部 MCP 的「终端跟随最新」能力标记与重定向使用。
func (m *SSHManager) LatestTerminalIDsByConnKey() map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	latest := make(map[string]string, len(m.connTerminals))
	for connKey, terminals := range m.connTerminals {
		for i := len(terminals) - 1; i >= 0; i-- {
			if id := terminals[i]; id != "" && m.sessions[id] != nil {
				latest[connKey] = id
				break
			}
		}
	}
	return latest
}

const (
	// recentClosedTerminalTTL 限制「已关闭终端 id → 连接」映射的有效期:
	// 外部 AI 在终端被关闭后的短时间内仍可循此映射跟随到最新终端。
	recentClosedTerminalTTL = time.Hour
	// recentClosedTerminalCap 映射容量上限,超限淘汰最早关闭的记录。
	recentClosedTerminalCap = 256
)

// closedTerminalRecord 是已关闭终端的关闭现场,供失效 session_id 反查所属连接。
type closedTerminalRecord struct {
	ConnKey  string
	ClosedAt time.Time
}

// rememberClosedTerminal 在终端从 m.sessions 移除时登记其所属连接(需持有写锁)。
func (m *SSHManager) rememberClosedTerminal(sessionId, connKey string) {
	now := time.Now()
	if m.recentClosed == nil {
		m.recentClosed = make(map[string]closedTerminalRecord)
	}
	for id, rec := range m.recentClosed {
		if now.Sub(rec.ClosedAt) > recentClosedTerminalTTL {
			delete(m.recentClosed, id)
		}
	}
	m.recentClosed[sessionId] = closedTerminalRecord{ConnKey: connKey, ClosedAt: now}
	if len(m.recentClosed) > recentClosedTerminalCap {
		oldestID := ""
		var oldestAt time.Time
		for id, rec := range m.recentClosed {
			if oldestID == "" || rec.ClosedAt.Before(oldestAt) {
				oldestID, oldestAt = id, rec.ClosedAt
			}
		}
		if oldestID != "" {
			delete(m.recentClosed, oldestID)
		}
	}
}

// RecentClosedTerminalConnKey 返回最近关闭(未过期)终端 id 所属的连接键。
// 未记录或已过期的 id 返回 false,不会路由到任何连接。
func (m *SSHManager) RecentClosedTerminalConnKey(sessionID string) (string, bool) {
	m.mu.RLock()
	rec, ok := m.recentClosed[sessionID]
	m.mu.RUnlock()
	if !ok || time.Since(rec.ClosedAt) > recentClosedTerminalTTL {
		return "", false
	}
	return rec.ConnKey, true
}

func isTransientNetError(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "forcibly closed") ||
		strings.Contains(s, "connection reset") ||
		strings.Contains(s, "EOF") ||
		strings.Contains(s, "i/o timeout") ||
		strings.Contains(s, "wsarecv") ||
		strings.Contains(s, "wsasend") ||
		strings.Contains(s, "broken pipe") ||
		strings.Contains(s, "unexpected EOF")
}

func (m *SSHManager) runPostAuthStep(ctx context.Context, cancel context.CancelFunc, sessionId string, fn func() (terminalChannel, error)) (terminalChannel, error) {
	done := make(chan terminalChannelResult)
	// 调用方放弃等待后，晚到的通道只关闭自己，不能关闭共享连接。
	go func() {
		channel, err := fn()
		select {
		case done <- terminalChannelResult{channel, err}:
		case <-ctx.Done():
			if channel.session != nil {
				_ = channel.session.Close()
			}
		}
	}()

	noticeTimer := time.NewTimer(postAuthSlowNoticeTimeout)
	defer noticeTimer.Stop()
	timeoutTimer := time.NewTimer(postAuthChannelTimeout)
	defer timeoutTimer.Stop()

	for {
		select {
		case result := <-done:
			return result.terminalChannel, result.err
		case <-ctx.Done():
			return terminalChannel{}, fmt.Errorf("连接已取消")
		case <-noticeTimer.C:
			if m != nil {
				wailsevents.Emit("ssh-status", map[string]interface{}{
					"sessionId": sessionId,
					"status":    "post-auth-slow",
					"message":   "SSH 已认证，但打开终端通道响应较慢，服务器可能正在恢复或负载较高。",
				})
			}
		case <-timeoutTimer.C:
			cancel()
			return terminalChannel{}, fmt.Errorf("SSH 已认证，但打开终端通道超时。服务器可能暂时无法创建终端会话，请稍后重试")
		}
	}
}

func (m *SSHManager) Connect(sessionId string, conn Connection) error {
	// 去除密码首尾空白（防止复制粘贴带入不可见字符）
	conn.Password = strings.TrimSpace(conn.Password)
	conn.TerminalEncoding = config.NormalizeTerminalEncoding(conn.TerminalEncoding)
	// 诊断：密码为空时记录日志，帮助定位"记住密码后重启密码错误"问题
	if conn.AuthMethod == "password" && conn.Password == "" {
		log.Printf("[Connect] WARNING: password is empty for %s@%s:%d (connId=%s)", conn.Username, conn.Host, conn.Port, conn.ID)
	}
	// ponytail: connKey 包含服务器 ID，防止不同服务器条目共享连接
	connKey := conn.ID
	if connKey == "" {
		connKey = fmt.Sprintf("%s@%s", conn.Username, dialAddr(conn.Host, conn.Port))
	}

	// 按 connKey 串行化拨号:同一服务器的并发 Connect(前端自动/手动重连 vs MCP
	// reconnect_server)只会建一条 transport,后到者复用先建好的 client。
	m.connectLocksMu.Lock()
	connLock := m.connectLocks[connKey]
	if connLock == nil {
		connLock = &sync.Mutex{}
		m.connectLocks[connKey] = connLock
	}
	m.connectLocksMu.Unlock()
	connLock.Lock()
	defer connLock.Unlock()

	parent := context.Background()
	if m.ctx != nil {
		parent = m.ctx
	}
	cancelCtx, cancelConnect := context.WithCancel(parent)
	defer cancelConnect()
	m.pendingMu.Lock()
	m.pendingCancels[sessionId] = cancelConnect
	m.pendingMu.Unlock()
	defer func() {
		m.pendingMu.Lock()
		delete(m.pendingCancels, sessionId)
		m.pendingMu.Unlock()
	}()

	m.mu.RLock()
	existingEntry, clientExists := m.clients[connKey]
	m.mu.RUnlock()

	var client *ssh.Client
	var transportConn net.Conn
	clientCreated := false

	if clientExists {
		client = existingEntry.Client
	} else {
		// Setup auth methods
		// keyboard-interactive 优先，因为部分服务器不提供 password 方法
		var authMethods []ssh.AuthMethod
		if conn.AuthMethod == "password" {
			authMethods = append(authMethods, ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) (answers []string, err error) {
				answers = make([]string, len(questions))
				for i := range answers {
					answers[i] = conn.Password
				}
				return answers, nil
			}))
			authMethods = append(authMethods, ssh.Password(conn.Password))
		} else if conn.AuthMethod == "privateKey" {
			var signer ssh.Signer
			var err error
			if conn.Passphrase != "" {
				signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(conn.PrivateKey), []byte(conn.Passphrase))
			} else {
				signer, err = ssh.ParsePrivateKey([]byte(conn.PrivateKey))
			}
			if err != nil {
				return fmt.Errorf("invalid private key: %w", err)
			}
			authMethods = append(authMethods, ssh.PublicKeys(signer))
		}

		hostKeyCallback, err := initKnownHostsCallback()
		if err != nil {
			return err
		}

		customHostKeyCallback := func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			err := hostKeyCallback(hostname, remote, key)
			if err == nil {
				return nil
			}

			var keyErr *knownhosts.KeyError
			if !errors.As(err, &keyErr) {
				return err
			}

			fingerprint := ssh.FingerprintSHA256(key)
			// ponytail: 临时密钥检查统一放在分支前
			m.mu.RLock()
			if fp, ok := m.tempAcceptedKeys[sessionId]; ok && fp == fingerprint {
				m.mu.RUnlock()
				return nil
			}
			m.mu.RUnlock()

			m.mu.Lock()
			m.pendingHostKeys[sessionId] = &PendingHostKey{
				Conn:           conn,
				Hostname:       hostname,
				NewKey:         key,
				NewFingerprint: fingerprint,
				OldKeys:        keyErr.Want, // nil when first connection
			}
			m.mu.Unlock()
			return ErrHostKeyChanged
		}

		sshConfig := &ssh.ClientConfig{
			User:              conn.Username,
			Auth:              authMethods,
			HostKeyCallback:   customHostKeyCallback,
			Timeout:           10 * time.Second,
			HostKeyAlgorithms: hostKeyAlgorithmsForConnection(conn),
		}

		target := dialAddr(conn.Host, conn.Port)

		// ponytail: 瞬态网络错误自动重试最多2次
		const maxRetries = 2
		for attempt := 0; attempt <= maxRetries; attempt++ {
			if attempt > 0 {
				time.Sleep(time.Duration(attempt) * time.Second)
				log.Printf("[Connect] 瞬态网络错误重试 %d/%d: %s", attempt, maxRetries, conn.Host)
			}

			netConn, dialErr := config.DialConnectionTargetContext(cancelCtx, conn, target, sshConfig.Timeout)
			if dialErr != nil {
				if errors.Is(dialErr, context.Canceled) || cancelCtx.Err() != nil {
					return fmt.Errorf("连接已取消")
				}
				errStr := dialErr.Error()
				if strings.Contains(errStr, "connection refused") {
					wailsevents.Emit("ssh-connection-failed", map[string]interface{}{
						"sessionId": sessionId,
						"connId":    conn.ID,
						"host":      conn.Host,
						"port":      conn.Port,
						"username":  conn.Username,
						"error":     errStr,
					})
					return fmt.Errorf("连接被拒绝")
				}
				if attempt < maxRetries && isTransientNetError(dialErr) {
					continue
				}
				return dialErr
			}

			// 包装 transport，记录读失败/关闭状态（整机断线判定依据）
			netConn = &trackedSSHConn{Conn: netConn}

			if cancelCtx.Err() != nil {
				netConn.Close()
				return fmt.Errorf("连接已取消")
			}

			stopClose := context.AfterFunc(cancelCtx, func() { _ = netConn.Close() })
			sshConn, chans, reqs, handshakeErr := ssh.NewClientConn(netConn, target, sshConfig)
			stopClose()

			if handshakeErr != nil {
				if cancelCtx.Err() != nil {
					netConn.Close()
					return fmt.Errorf("连接已取消")
				}
				if errors.Is(handshakeErr, ErrHostKeyChanged) {
					netConn.Close()
					m.mu.RLock()
					pending, ok := m.pendingHostKeys[sessionId]
					if !ok || pending == nil {
						m.mu.RUnlock()
						return fmt.Errorf("主机密钥已变更，但未找到待确认信息")
					}
					hostname := pending.Hostname
					newFingerprint := pending.NewFingerprint
					oldFingerprints := make([]string, 0, len(pending.OldKeys))
					for _, k := range pending.OldKeys {
						oldFingerprints = append(oldFingerprints, ssh.FingerprintSHA256(k.Key))
					}
					isNew := len(pending.OldKeys) == 0
					m.mu.RUnlock()
					wailsevents.Emit("ssh-host-key-changed", map[string]interface{}{
						"sessionId":       sessionId,
						"hostname":        hostname,
						"host":            conn.Host,
						"port":            conn.Port,
						"newFingerprint":  newFingerprint,
						"oldFingerprints": oldFingerprints,
						"isNew":           isNew,
					})
					return fmt.Errorf("主机密钥已变更，请在弹窗中确认")
				}

				errStr := handshakeErr.Error()
				if strings.Contains(errStr, "unable to authenticate") ||
					strings.Contains(errStr, "no supported methods remain") {
					wailsevents.Emit("ssh-auth-failed", map[string]interface{}{
						"sessionId": sessionId,
						"connId":    conn.ID,
						"host":      conn.Host,
						"port":      conn.Port,
						"username":  conn.Username,
						"error":     errStr,
					})
					return ErrAuthFailed
				}

				// 瞬态错误关闭连接后重试
				if attempt < maxRetries && isTransientNetError(handshakeErr) {
					netConn.Close()
					continue
				}
				netConn.Close()
				return handshakeErr
			}

			// 握手成功
			client = ssh.NewClient(sshConn, chans, reqs)
			transportConn = netConn
			clientCreated = true
			break
		}

		// 重新检查 connKey 是否已被并发 Connect 写入；若是则丢弃新连接，复用已有连接
		m.mu.Lock()
		if existing, ok := m.clients[connKey]; ok && existing.Client != nil {
			m.mu.Unlock()
			// 关闭刚刚新建的连接，改用已存在的连接
			transportConn.Close()
			client.Close()
			client = existing.Client
			transportConn = existing.NetConn
			clientCreated = false
		} else {
			m.clients[connKey] = &sshClientEntry{Client: client, NetConn: transportConn, SFTPReady: make(chan struct{})}
			m.connTerminals[connKey] = []string{}
			m.mu.Unlock()

			go m.watchClient(connKey, client)
			go func() {
				waitErr := client.Wait()
				log.Printf("[disconnect] 共享 transport client.Wait 返回 connKey=%s err=%v（触发 cleanupClientTransport(reason=transport)）", connKey, waitErr)
				m.cleanupClientTransport(connKey, client, "transport")
			}()
		}
	}

	var shellPath string
	var remoteHistoryActive bool
	opened, err := m.runPostAuthStep(cancelCtx, cancelConnect, sessionId, func() (terminalChannel, error) {
		shellPath = detectRemoteShell(client)
		launchCmd, historyActive := buildShellLaunchCommand(shellPath, conn.TerminalInitPath)
		remoteHistoryActive = historyActive
		channel, err := prepareTerminalChannel(cancelCtx, client, sessionId, launchCmd, conn.TerminalEncoding)
		if err != nil {
			return terminalChannel{}, err
		}
		stopClose := context.AfterFunc(cancelCtx, func() { _ = channel.session.Close() })
		probeErr := m.waitForCommandChannel(cancelCtx, client)
		if !stopClose() {
			return terminalChannel{}, cancelCtx.Err()
		}
		return channel, probeErr
	})
	// 保留先打开根通道再探测的顺序，但探测成功前不让 MCP 从新根终端创建子终端。
	if err == nil {
		err = m.registerTerminalChannel(cancelCtx, client, connKey, sessionId, "", remoteHistoryActive, shellPath, conn.TerminalInitPath, conn.TerminalEncoding, opened)
	} else if opened.session != nil {
		go opened.session.Close()
	}
	if err != nil {
		if clientCreated {
			m.mu.Lock()
			entry := m.clients[connKey]
			closeClient := entry != nil && entry.Client == client && len(m.connTerminals[connKey]) == 0
			if closeClient {
				entry.SFTPReadyOnce.Do(func() { close(entry.SFTPReady) })
				delete(m.clients, connKey)
				delete(m.connTerminals, connKey)
			}
			m.mu.Unlock()
			if closeClient {
				_ = transportConn.Close()
				_ = client.Close()
			}
		}
		return err
	}
	if clientCreated {
		go m.initSFTPClient(sessionId, connKey, conn, client)
	}
	wailsevents.Emit("ssh-command-ready", map[string]interface{}{
		"sessionId": sessionId,
	})
	return nil
}

// requestUTF8LocaleEnv 请求在远端会话设置 LANG=C.UTF-8，与 OpenSSH/Xshell 等主流
// 客户端发送 locale 环境变量的行为对齐。未配置默认 locale 的服务器（精简镜像/VPS
// 常见）会以 C locale 运行会话，ls 把中文文件名转成八进制转义、TUI 程序把中文渲染
// 成横杠（#370）。仅对 UTF-8 终端编码的连接发送：sshd 开启 AcceptEnv 时生效，
// 未开启或拒绝时无副作用；GBK 等遗留编码连接的 locale 由服务器与用户的转码设置
// 管理，不发送。
// 必须以 want_reply=0 发送（与 OpenSSH 客户端一致）：x/crypto 的 Setenv 是
// want_reply=1，遇到只应答 pty/shell 却不理会 env 请求的不良固件会永久阻塞在建连
// 阶段；免回复发送对拒绝场景不可感知，属可接受的诊断信息损失。
func requestUTF8LocaleEnv(session *ssh.Session, terminalEncoding, sessionId string) {
	if config.NormalizeTerminalEncoding(terminalEncoding) != "utf-8" {
		return
	}
	payload := ssh.Marshal(&struct{ Name, Value string }{Name: "LANG", Value: "C.UTF-8"})
	if _, err := session.SendRequest("env", false, payload); err != nil {
		log.Printf("[setupSession] 发送 LANG=C.UTF-8 环境变量失败(%s): %v", sessionId, err)
	}
}

type terminalChannel struct {
	session        *ssh.Session
	stdin          io.WriteCloser
	stdout, stderr io.Reader
}

func prepareTerminalChannel(ctx context.Context, client *ssh.Client, sessionId, launchCmd, terminalEncoding string) (_ terminalChannel, err error) {
	if err := ctx.Err(); err != nil {
		return terminalChannel{}, err
	}
	session, err := client.NewSession()
	if err != nil {
		return terminalChannel{}, err
	}
	stopClose := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer func() {
		if stopClose() && err != nil {
			_ = session.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return terminalChannel{}, err
	}

	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 115200,
		ssh.TTY_OP_OSPEED: 115200,
	}
	if err := session.RequestPty("xterm-256color", defaultTermRows, defaultTermCols, modes); err != nil {
		return terminalChannel{}, err
	}
	if err := ctx.Err(); err != nil {
		return terminalChannel{}, err
	}
	requestUTF8LocaleEnv(session, terminalEncoding, sessionId)
	if err := ctx.Err(); err != nil {
		return terminalChannel{}, err
	}

	stdin, err := session.StdinPipe()
	if err != nil {
		return terminalChannel{}, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return terminalChannel{}, err
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return terminalChannel{}, err
	}

	if launchCmd != "" {
		err = session.Start(launchCmd)
	} else {
		err = session.Shell()
	}
	if err != nil {
		return terminalChannel{}, err
	}
	if err := ctx.Err(); err != nil {
		return terminalChannel{}, err
	}
	return terminalChannel{session: session, stdin: stdin, stdout: stdout, stderr: stderr}, nil
}

type terminalChannelResult struct {
	terminalChannel
	err error
}

func (m *SSHManager) setupSession(ctx context.Context, client *ssh.Client, connKey, sessionId, groupSessionId, launchCmd string, remoteHistoryActive bool, shellPath string, terminalInitPath string, terminalEncoding string) error {
	ready := make(chan terminalChannelResult)
	// NewSession 不支持取消：只能放弃等待，通道晚到时单独关闭，不拆共享连接。
	go func() {
		channel, err := prepareTerminalChannel(ctx, client, sessionId, launchCmd, terminalEncoding)
		select {
		case ready <- terminalChannelResult{channel, err}:
		case <-ctx.Done():
			if channel.session != nil {
				_ = channel.session.Close()
			}
		}
	}()
	select {
	case opened := <-ready:
		if opened.err != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			return opened.err
		}
		return m.registerTerminalChannel(ctx, client, connKey, sessionId, groupSessionId, remoteHistoryActive, shellPath, terminalInitPath, terminalEncoding, opened.terminalChannel)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// registerTerminalChannel 只在调用方仍在等待、且原共享连接未开始断开时登记新终端。
func (m *SSHManager) registerTerminalChannel(ctx context.Context, client *ssh.Client, connKey, sessionId, groupSessionId string, remoteHistoryActive bool, shellPath, terminalInitPath, terminalEncoding string, opened terminalChannel) error {
	session, stdin, stdout, stderr := opened.session, opened.stdin, opened.stdout, opened.stderr

	var historyStream *terminalstream.CommandHistoryParser
	if remoteHistoryActive {
		encoding := config.NormalizeTerminalEncoding(terminalEncoding)
		historyStream = terminalstream.NewCommandHistoryParser(func(data []byte) string {
			return decodeTerminalText(data, encoding)
		})
	}

	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		go session.Close()
		return err
	}
	entry := m.clients[connKey]
	if entry == nil || entry.Client != client || entry.closing || isTransportDead(entry.NetConn) {
		m.mu.Unlock()
		go session.Close()
		return fmt.Errorf("SSH 连接已关闭或正在断开")
	}
	sd := &SessionData{
		ConnKey:             connKey,
		Session:             session,
		Stdin:               stdin,
		HistoryStream:       historyStream,
		RemoteHistoryActive: remoteHistoryActive,
		ShellPath:           strings.TrimSpace(shellPath),
		TerminalInitPath:    strings.TrimSpace(terminalInitPath),
		TerminalEncoding:    config.NormalizeTerminalEncoding(terminalEncoding),
		PromptReady:         !remoteHistoryActive,
	}
	if groupSessionId != "" {
		sd.GroupSessionId = groupSessionId
	}
	// ponytail: 登记幂等化。工作区恢复与用户手动进入并发时，同一 sessionId
	// 可能被两次 setupSession 登记：旧条目必须释放（其 Wait goroutine 因
	// expected 不匹配不会再清理），且 connTerminals 中残留的旧 id 要去重，
	// 否则通道占用虚高且关闭后残留。
	var staleStdin io.WriteCloser
	var staleSession *ssh.Session
	if stale, ok := m.sessions[sessionId]; ok {
		stale.closeOutputTapsLocked()
		staleStdin = stale.Stdin
		staleSession = stale.Session
		// 防御性：旧条目挂在另一个 connKey 上（同 id 跨连接重登记，正常 id
		// 含时间戳不会发生）时，把旧 key 里的 id 也摘掉，避免旧连接计数残留 +1。
		if stale.ConnKey != "" && stale.ConnKey != connKey {
			if old := m.connTerminals[stale.ConnKey]; len(old) > 0 {
				next := old[:0]
				for _, tid := range old {
					if tid != sessionId {
						next = append(next, tid)
					}
				}
				m.connTerminals[stale.ConnKey] = next
			}
		}
		next := m.connTerminals[connKey][:0]
		for _, tid := range m.connTerminals[connKey] {
			if tid != sessionId {
				next = append(next, tid)
			}
		}
		m.connTerminals[connKey] = next
	}
	m.sessions[sessionId] = sd
	m.connTerminals[connKey] = append(m.connTerminals[connKey], sessionId)
	// 重连复用旧 terminal id 时清掉断连现场记录，避免 MCP「终端跟随」把它当已关闭终端。
	delete(m.recentClosed, sessionId)
	m.mu.Unlock()
	if staleSession != nil {
		if staleStdin != nil {
			_ = staleStdin.Close()
		}
		_ = staleSession.Close()
	}
	m.emitSSHChannelUsage(connKey)

	go m.pipeOutput(sessionId, sd, stdout, historyStream, false)
	go m.pipeOutput(sessionId, sd, stderr, nil, true)
	go func(expected *ssh.Session) {
		waitErr := expected.Wait()
		log.Printf("[disconnect] session.Wait 返回 sessionId=%s err=%v（shell 结束，触发 session_end）", sessionId, waitErr)
		m.disconnectAndNotify(sessionId, expected, "session_end")
	}(session)

	return nil
}

func (m *SSHManager) ApplyTransferTuning(settings TransferTuningSettings) {
	m.transferService.SetTuning(transfer.Tuning{
		MaxPacketKiB:        settings.MaxPacketKiB,
		MaxRequestsPerFile:  settings.MaxRequestsPerFile,
		ConcurrentWrites:    settings.ConcurrentWrites,
		ApplyToSharedClient: settings.ApplyToSharedClient,
		Configured:          settings.Configured,
	})
}

func (m *SSHManager) newSharedSFTPClient(client *ssh.Client) (*sftp.Client, error) {
	if m.transferService.Tuning().ApplyToSharedClient {
		// 共享 client 读方向固定 32KB 互操作安全长度,避免部分服务器对超长
		// READ 返回短读/提前 EOF 造成下载静默截断(issue #334)。
		return m.transferService.NewSharedSFTPClient(client)
	}
	return sftp.NewClient(client)
}

func (m *SSHManager) initSFTPClient(sessionId string, connKey string, conn Connection, client *ssh.Client) {
	sftpClient, err := m.newSharedSFTPClient(client)
	m.mu.Lock()
	entry, ok := m.clients[connKey]
	if !ok || entry.Client != client {
		m.mu.Unlock()
		if sftpClient != nil {
			sftpClient.Close()
		}
		return
	}
	entry.SFTP = sftpClient
	entry.SFTPInitErr = err
	if entry.SFTPReady != nil {
		entry.SFTPReadyOnce.Do(func() { close(entry.SFTPReady) })
	}
	m.mu.Unlock()
	m.emitSSHChannelUsage(connKey)
	if err == nil {
		go m.probeSSHMaxSessions(connKey)
	}

	if err != nil {
		event := map[string]interface{}{
			"sessionId": sessionId,
			"status":    "sftp-unavailable",
			"host":      conn.Host,
			"port":      conn.Port,
			"username":  conn.Username,
			"error":     err.Error(),
		}
		// OpenWrt/Dropbear 缺省无 SFTP 子系统,附上可复制的安装命令
		if m.remoteFeatureIs(client, connKey, featureOpenWrt) {
			event["openwrt"] = true
			event["installCmd"] = sftpInstallCmd
		}
		wailsevents.Emit("ssh-status", event)
	}
}

// sftpInstallCmd OpenWrt 上安装 SFTP 子系统的命令(Dropbear 需 openssh-sftp-server)。
const sftpInstallCmd = "opkg update && opkg install openssh-sftp-server"

func (m *SSHManager) disconnectAndNotify(sessionId string, expectedSession *ssh.Session, reason string) {
	if reason == "" {
		reason = "session_end"
	}
	m.mu.RLock()
	expected := m.sessions[sessionId]
	if expected == nil || (expectedSession != nil && expected.Session != expectedSession) {
		m.mu.RUnlock()
		return
	}
	parentSessionId := sessionId
	if expected.GroupSessionId != "" {
		parentSessionId = expected.GroupSessionId
	}
	connKey := expected.ConnKey
	terminalsBefore := len(m.connTerminals[connKey])
	// 共享 transport 已断：该终端结束是整机断线的一部分，交给
	// cleanupClientTransport 按完整 connTerminals 快照统一发一次整机断开事件
	// （携带全部 terminalIds）。此处不发逐终端 session_end，避免前端把断线中
	// 的子终端逐个删除，导致重连只能恢复根终端。
	if entry := m.clients[connKey]; entry != nil && isTransportDead(entry.NetConn) {
		m.mu.RUnlock()
		return
	}
	m.mu.RUnlock()

	if !m.disconnect(sessionId, expected) {
		return
	}

	connectionClosed := false
	if connKey != "" {
		m.mu.RLock()
		_, clientAlive := m.clients[connKey]
		terminalsAfter := len(m.connTerminals[connKey])
		m.mu.RUnlock()
		// 断开前是该连接上最后一个终端，或 client 已不在
		connectionClosed = !clientAlive || (terminalsBefore > 0 && terminalsAfter == 0)
	}

	wailsevents.Emit("ssh-disconnected", map[string]interface{}{
		"sessionId":        sessionId,
		"parentSessionId":  parentSessionId,
		"terminalIds":      []string{sessionId},
		"reason":           reason,
		"connectionClosed": connectionClosed,
	})
}

// disconnectCurrentGen tears down the session for sessionId, but only if the
// entry currently in the map is still the same generation (gen) the caller
// started with. Local/serial sessions reuse the same sessionId on fast
// reconnect, so a stale background goroutine (e.g. the previous serial read
// loop) would otherwise find the *new* session under that id and kill it.
// If a newer instance has taken over, this is a no-op.
//
// 事件载荷与 disconnectAndNotify 对齐（对象而非纯 string）：本地/串口单会话，
// connectionClosed 恒 true；reason=session_end，避免前端把 string 兼容路径
// 当成 transport 误报「SSH 连接已意外断开」。
func (m *SSHManager) disconnectCurrentGen(sessionId string, gen uint64) {
	m.mu.RLock()
	cur, ok := m.sessions[sessionId]
	if !ok || cur.Gen != gen {
		m.mu.RUnlock()
		return
	}
	parentSessionId := sessionId
	if cur.GroupSessionId != "" {
		parentSessionId = cur.GroupSessionId
	}
	m.mu.RUnlock()

	if !m.Disconnect(sessionId) {
		return
	}
	wailsevents.Emit("ssh-disconnected", map[string]interface{}{
		"sessionId":        sessionId,
		"parentSessionId":  parentSessionId,
		"terminalIds":      []string{sessionId},
		"reason":           "session_end",
		"connectionClosed": true,
	})
}

func (m *SSHManager) GetClientEntry(sessionId string) (*ssh.Client, *sftp.Client, error) {
	m.mu.RLock()
	s, ok := m.sessions[sessionId]
	if !ok {
		m.mu.RUnlock()
		return nil, nil, fmt.Errorf("session not found")
	}
	entry, ok := m.clients[s.ConnKey]
	if !ok {
		m.mu.RUnlock()
		return nil, nil, fmt.Errorf("client not found for session")
	}
	client, sftpClient := entry.Client, entry.SFTP
	m.mu.RUnlock()
	return client, sftpClient, nil
}

// getSFTPClient 查找 session 对应的 SFTP 客户端；初始化中时短暂等待。
func (m *SSHManager) GetSFTPClient(sessionId string) (*sftp.Client, error) {
	m.mu.RLock()
	s, ok := m.sessions[sessionId]
	if !ok {
		m.mu.RUnlock()
		return nil, fmt.Errorf("session not found")
	}
	entry, ok := m.clients[s.ConnKey]
	if !ok {
		m.mu.RUnlock()
		return nil, fmt.Errorf("client not found for session")
	}
	if entry.SFTP != nil {
		sftpClient := entry.SFTP
		m.mu.RUnlock()
		return sftpClient, nil
	}
	ready := entry.SFTPReady
	m.mu.RUnlock()

	if ready == nil {
		return nil, fmt.Errorf("SFTP not available")
	}
	select {
	case <-ready:
	case <-time.After(sftpInitWaitTimeout):
		return nil, fmt.Errorf("SFTP initialization timed out")
	}

	// 等待后的二次读取同样必须在 RLock 内:等待超时路径与 initSFTPClient
	// 对 entry.SFTP 的写入并发时,锁外读属于数据竞态(-race 检出)。
	m.mu.RLock()
	entry, ok = m.clients[s.ConnKey]
	var initErr error
	var sftpClient *sftp.Client
	var client *ssh.Client
	if ok {
		initErr = entry.SFTPInitErr
		sftpClient = entry.SFTP
		client = entry.Client
	}
	connKey := s.ConnKey
	m.mu.RUnlock()

	if !ok || sftpClient == nil {
		if initErr != nil {
			// OpenWrt/Dropbear 缺省无 SFTP 子系统,给出可执行的安装提示;
			// 探测在锁外进行,失败时按非 OpenWrt 处理,保持原错误透传。
			if m.remoteFeatureIs(client, connKey, featureOpenWrt) {
				return nil, fmt.Errorf("OpenWrt device detected: file manager requires the SFTP subsystem. Install with: %s (original error: %w)", sftpInstallCmd, initErr)
			}
			return nil, fmt.Errorf("SFTP not available: %w", initErr)
		}
		return nil, fmt.Errorf("SFTP not available")
	}
	return sftpClient, nil
}

// DisconnectConnection 关闭 sessionId 所属共享连接的全部终端。
func (m *SSHManager) DisconnectConnection(sessionId string, terminalIds []string) {
	m.mu.Lock()
	root := m.sessions[sessionId]
	connKey := ""
	if root != nil {
		connKey = root.ConnKey
	}
	cancelPendingRoot := connKey == ""
	if cancelPendingRoot && sessionId != "" {
		// 根终端退出后，后端仍可通过子终端定位连接，不依赖前端已收到所有标签事件。
		for _, child := range m.sessions {
			if child.GroupSessionId == sessionId && child.ConnKey != "" {
				connKey = child.ConnKey
				break
			}
		}
	}
	if connKey == "" {
		m.mu.Unlock()
		// 会话尚未登记：Connect 正在进行 dial/握手/认证（如等待密码输入），
		// 此时仅凭 m.sessions 收集 targets 会整体 no-op，在途 Connect 完成后
		// 该 session 与共享 client 永久泄漏（通道占用虚高）。Disconnect 的
		// expected=nil 会取消 pendingCancels[sessionId]，使 Connect 在检查点
		// 提前退出、不再登记。terminalIds 里的子终端仍逐个兜底清理。
		// 这是前端关闭整条连接的永久关闭路径（取消连接、强制关闭、全部关闭），同时回收
		// 这些终端的引擎状态，避免已关闭的 sessionId 在引擎注册表里留下偏好/世代记录。
		m.DisconnectAndForget(sessionId)
		for _, id := range terminalIds {
			if id != "" && id != sessionId {
				m.DisconnectAndForget(id)
			}
		}
		return
	}
	// 拒绝新登记与取得快照必须在同一把锁下，否则新终端会逃过关闭名单。
	if entry := m.clients[connKey]; entry != nil {
		entry.closing = true
	}
	ids := append([]string{sessionId}, m.connTerminals[connKey]...)
	for _, id := range terminalIds {
		if id != "" {
			ids = append(ids, id)
		}
	}
	targets := make(map[string]*SessionData, len(ids))
	for _, id := range ids {
		if current := m.sessions[id]; current != nil {
			targets[id] = current
		}
	}
	if cancelPendingRoot {
		m.cancelPendingConnect(sessionId)
		delete(m.tempAcceptedKeys, sessionId)
		delete(m.pendingHostKeys, sessionId)
	}
	m.mu.Unlock()
	if cancelPendingRoot {
		m.clearDisconnectedRecordsForSession(sessionId)
	}
	closed := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || closed[id] {
			continue
		}
		closed[id] = true
		if expected, registered := targets[id]; registered {
			m.disconnectWithEngineCleanup(id, expected, true)
			continue
		}
		// 已先行退出的终端（例如根终端自己结束）不在 targets 里，但整条连接正在永久
		// 关闭，它留下的引擎偏好同样要回收，不能因为会话已移除而漏掉。只回收引擎状态：
		// 名单快照之后若恰好有同 id 的新会话登记（本地/串口重连会复用 id），不在这里拆它。
		m.forgetContainerEngineState(id)
	}
}

// forgetContainerEngineState 回收已经不在 m.sessions 里的终端 id 留下的引擎状态；id 上仍有
// 登记的会话时不动，它的状态由自己的生命周期管理。用于已经退役的终端 id（终端自己结束、
// 重连时未能重开）：这些终端不需要断开，也不能走 DisconnectAndForget——那会按 id 清掉所属
// 连接的重连记录。
func (m *SSHManager) forgetContainerEngineState(sessionId string) {
	m.mu.Lock()
	if _, registered := m.sessions[sessionId]; !registered {
		m.containerEngines.forget(sessionId)
	}
	m.mu.Unlock()
}

func (m *SSHManager) Disconnect(sessionId string) bool {
	// 主动断开(用户关闭/换密码重连等)时清除断连记录与连续失败计数,
	// 避免 MCP reconnect_server 之后误重连一个用户已放弃的会话。
	m.clearDisconnectedRecordsForSession(sessionId)
	return m.disconnect(sessionId, nil)
}

// DisconnectAndForget 用于终端永久关闭：在 Disconnect 的基础上回收该 sessionId
// 的容器引擎偏好、探测缓存与世代记录，并使在途探测的令牌失效；sessionId 不会复用，
// 留着这些记录只会随终端数量增长。调用方必须保证该 id 不会被重连复用（前端关闭
// 标签页/面板、清理未提交的终端、关闭整条连接）。可重连的断开仍走 Disconnect：
// 前端重连流程会先用同一个 sessionId 拆掉旧连接再重新拨号，此外还有换密码重连、
// 断线保活清理，这些都必须保留用户明确选择的引擎。已经自行结束或重连时未能重开的
// 终端不走这里（会按 id 清掉所属连接的重连记录），由 engine.forget 只回收引擎状态；
// 重连后换了 id 的终端由 containerEngineRegistry.rename 把偏好带到新 id。
func (m *SSHManager) DisconnectAndForget(sessionId string) bool {
	m.clearDisconnectedRecordsForSession(sessionId)
	return m.disconnectWithEngineCleanup(sessionId, nil, true)
}

func (m *SSHManager) cancelPendingConnect(sessionId string) {
	m.pendingMu.Lock()
	if cancel, ok := m.pendingCancels[sessionId]; ok {
		cancel()
		delete(m.pendingCancels, sessionId)
	}
	m.pendingMu.Unlock()
}

func (m *SSHManager) disconnect(sessionId string, expected *SessionData) bool {
	return m.disconnectWithEngineCleanup(sessionId, expected, false)
}

// disconnectWithEngineCleanup 断开并移除终端。releaseEngineState 为 true 表示该
// sessionId 永久关闭，同时回收容器引擎偏好/缓存；false 只清当前连接的探测缓存并
// 保留偏好，供同 sessionId 重连后继续使用。
func (m *SSHManager) disconnectWithEngineCleanup(sessionId string, expected *SessionData, releaseEngineState bool) bool {
	disconnected := false
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[Disconnect] panic recovered: %v\n%s", r, debug.Stack())
		}
	}()

	// 先取消正在进行的连接（Connect 还没完成的情况）。迟到的旧 Session.Wait
	// 带 expected 身份，不得取消同 ID 的新连接。
	if expected == nil {
		m.cancelPendingConnect(sessionId)
	}

	// 1. 在锁内完成 map 清理，收集需要关闭的资源
	m.mu.Lock()
	s, ok := m.sessions[sessionId]
	if expected != nil && (!ok || s != expected) {
		if !ok && releaseEngineState {
			// 永久关闭的名单快照之后，这个会话已被可重连的断开路径先行移除（例如终端恰好
			// 自己结束）：id 不会复用，它留下的引擎偏好同样要回收，不能因为会话已不在而漏掉。
			m.containerEngines.forget(sessionId)
		}
		m.mu.Unlock()
		return false
	}
	delete(m.tempAcceptedKeys, sessionId)
	delete(m.pendingHostKeys, sessionId)
	if !ok {
		if releaseEngineState {
			// 会话可能已被自动断线清理移除；永久关闭仍要回收其引擎状态。
			m.containerEngines.forget(sessionId)
		}
		m.mu.Unlock()
		return false
	}
	disconnected = true
	connKey := s.ConnKey
	delete(m.sessions, sessionId)
	s.closeOutputTapsLocked()
	// 会话关闭时取消该会话绑定的文件操作（压缩/解压/删除等），
	// 避免远端 shell 命令继续占用失效连接。
	m.abortSessionFileOperations(sessionId)
	m.rememberClosedTerminal(sessionId, connKey)
	isLocal := s.IsLocal
	isSerial := s.IsSerial

	// 收集需要关闭的资源（避免在锁内执行可能阻塞的 Close 操作）
	stdin := s.Stdin
	sshSess := s.Session

	// 从 connTerminals 中移除（去掉全部同 id 条目：并发重入可能残留重复登记）
	terminals := m.connTerminals[connKey]
	next := terminals[:0]
	for _, t := range terminals {
		if t != sessionId {
			next = append(next, t)
		}
	}
	m.connTerminals[connKey] = next
	defer m.emitSSHChannelUsage(connKey)

	var netConnToClose net.Conn
	var sftpToClose *sftp.Client
	var clientToClose *ssh.Client
	stopForwardsConnKey := ""
	forgetChannelUsage := false

	if len(m.connTerminals[connKey]) == 0 {
		if entry, ok := m.clients[connKey]; ok {
			netConnToClose = entry.NetConn
			sftpToClose = entry.SFTP
			clientToClose = entry.Client
			if entry.SFTPReady != nil {
				entry.SFTPReadyOnce.Do(func() { close(entry.SFTPReady) })
			}
			delete(m.clients, connKey)
		}
		delete(m.connTerminals, connKey)
		delete(m.probeDeployed, connKey)
		delete(m.probeFailed, connKey)
		delete(m.probeRunFailed, connKey)
		delete(m.remoteFeatures, connKey)
		forgetChannelUsage = true
		// 即使 transport 清理已先删掉 client，也要回收连接索引和转发。
		// stopPortForwardsForConnKey 幂等，和 cleanupClientTransport 重复调用无害。
		stopForwardsConnKey = connKey
	}
	// 必须仍在 m.mu 内处理引擎状态，否则释放锁后同 sessionId 的新连接已完成探测时，
	// 旧连接会清掉新连接的缓存。永久关闭时连偏好一起回收，否则只清当前连接的探测缓存、
	// 保留用户明确选择的引擎偏好；两种做法都会删除世代条目，使旧探测令牌失效。
	if releaseEngineState {
		m.containerEngines.forget(sessionId)
	} else {
		m.containerEngines.forgetProbe(sessionId)
	}
	m.mu.Unlock() // 尽早释放锁，避免 Close 阻塞影响其他操作
	if forgetChannelUsage {
		// 连接已销毁：清掉通道占用与 MaxSessions 探测缓存，
		// 下次重连按服务器最新 sshd_config 重新探测（否则改了配置重连仍用旧值）。
		globalSSHChannelUsage.forget(connKey)
	}
	// 只有成功摘除目标 session 后才取消其传输；旧 Wait 不能误取消重连后的任务。
	m.transferService.DisconnectSession(sessionId)
	// 最后一个终端先关闭底层 transport，解除半死连接上的 SFTP、远程转发
	// cancel 请求等阻塞；共享连接还有其它终端时 netConnToClose 为 nil。
	if netConnToClose != nil {
		_ = netConnToClose.Close()
	}
	if stopForwardsConnKey != "" {
		m.stopPortForwardsForConnKey(stopForwardsConnKey)
	}
	// 会话彻底销毁：同步清理 WebSocket、外部编辑等旁路资源。
	if m.app != nil {
		m.app.CleanupSession(sessionId)
	}

	// 2. 在锁外关闭资源（服务器挂了时这些操作可能阻塞，但不会锁住其他 goroutine）
	if isLocal {
		// Close the embedded SFTP server and remove its client entry from the map.
		// The sshClientEntry's SFTP client and underlying ssh.Client were dialed
		// into the in-process server; LocalSFTPSrv.Close only stops the listener,
		// so we must also close them or the per-session TCP conn + goroutines leak.
		if s.ConnKey != "" {
			m.mu.Lock()
			localEntry, entryOk := m.clients[s.ConnKey]
			if entryOk {
				delete(m.clients, s.ConnKey)
			}
			m.mu.Unlock()
			if entryOk {
				if localEntry.SFTP != nil {
					closeWithTimeout(localEntry.SFTP, 3*time.Second)
				}
				if localEntry.Client != nil {
					closeWithTimeout(localEntry.Client, 3*time.Second)
				}
			}
		}
		if s.LocalSFTPSrv != nil {
			_ = s.LocalSFTPSrv.Close()
		}
		m.CloseLocal(s)
	} else if isSerial {
		if s.SerialPort != nil {
			_ = s.SerialPort.Close()
			s.SerialPort = nil
		}
	}

	if stdin != nil && !isLocal && !isSerial {
		stdin.Close()
	}
	if sshSess != nil {
		sshSess.Close()
	}
	if sftpToClose != nil {
		closeWithTimeout(sftpToClose, 3*time.Second)
	}
	if clientToClose != nil {
		closeWithTimeout(clientToClose, 3*time.Second)
	}
	return disconnected
}

// closeWithTimeout 关闭资源，最多等待 timeout，超时放弃避免半死服务端卡住调用方
// ponytail: 超时后底层 goroutine 仍在 Close 上阻塞，等连接真正断开或进程退出才回收；
// SSH client 无 CloseWithDeadline，这是唯一能保证调用方不卡死的轻量手段
func closeWithTimeout(c io.Closer, timeout time.Duration) {
	done := make(chan struct{})
	go func() { c.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// DisconnectAll 断开所有 SSH 连接，用于应用退出时清理资源
func (m *SSHManager) DisconnectAll() {
	// 先取消所有正在进行的连接
	m.pendingMu.Lock()
	for id, cancel := range m.pendingCancels {
		cancel()
		delete(m.pendingCancels, id)
	}
	m.pendingMu.Unlock()

	m.mu.RLock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.RUnlock()
	for _, id := range ids {
		m.Disconnect(id)
	}
	m.transferService.Close()
}

// OpenTerminal 为已有连接创建新的终端通道
// 复用同一个 SSH 客户端，创建新的 shell session
func (m *SSHManager) OpenTerminal(sessionId string) (string, error) {
	return m.OpenTerminalWithID(sessionId, "")
}

// OpenTerminalWithID 同 OpenTerminal，但可用指定 id 重开终端：
// 断线重连时沿用旧 id，前端 xterm 不重挂，滚动历史与分屏布局得以保留。
// preferredId 为空时随机生成。
func (m *SSHManager) OpenTerminalWithID(sessionId string, preferredId string) (string, error) {
	m.mu.RLock()
	existing, ok := m.sessions[sessionId]
	if !ok {
		m.mu.RUnlock()
		return "", fmt.Errorf("session not found")
	}
	entry, ok := m.clients[existing.ConnKey]
	if !ok {
		m.mu.RUnlock()
		return "", fmt.Errorf("client not found for session")
	}
	groupSessionId := m.parentForSessionIdLocked(sessionId)
	m.mu.RUnlock()
	return m.openTerminal(context.Background(), sessionId, existing, entry.Client, groupSessionId, preferredId)
}

func (m *SSHManager) openTerminal(ctx context.Context, sessionId string, anchor *SessionData, client *ssh.Client, groupSessionId string, preferredId string) (string, error) {
	if !m.ensureTerminalChannelHeadroom(sessionId) {
		return "", fmt.Errorf("TERMINAL_CHANNEL_LIMIT|服务器通道已接近上限，请等待上传完成或减少上传通道后重试")
	}
	newId := strings.TrimSpace(preferredId)
	if newId != "" {
		if !validTerminalID(newId) {
			return "", fmt.Errorf("终端 id 不合法")
		}
	} else {
		// 生成新 session ID
		randomId := make([]byte, 8)
		if _, err := rand.Read(randomId); err != nil {
			return "", fmt.Errorf("生成 session ID 失败: %w", err)
		}
		newId = fmt.Sprintf("term_%x", randomId)
	}
	launchCmd, remoteHistoryActive := buildShellLaunchCommand(anchor.ShellPath, anchor.TerminalInitPath)
	ctx, cancel := context.WithTimeout(ctx, postAuthChannelTimeout)
	defer cancel()

	err := m.setupSession(ctx, client, anchor.ConnKey, newId, groupSessionId, launchCmd, remoteHistoryActive, anchor.ShellPath, anchor.TerminalInitPath, anchor.TerminalEncoding)
	if errors.Is(err, context.DeadlineExceeded) {
		return "", fmt.Errorf("打开 SSH 终端超时: %w", err)
	}
	if errors.Is(err, context.Canceled) {
		return "", fmt.Errorf("打开 SSH 终端已取消: %w", err)
	}
	if err != nil {
		return "", err
	}

	return newId, nil
}

// validTerminalID 限制终端 id 字符集：它会成为 map key 与 WebSocket 路径段，
// 只允许字母数字与 _-，长度上限 64。
func validTerminalID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

func (m *SSHManager) executeCmdWithClient(client *ssh.Client, cmd string) (string, error) {
	return m.ExecuteCmdWithClientContext(context.Background(), client, cmd)
}

// executeLongCmdWithClient 执行已知可能超过 30s 的远端命令（压缩/解压/递归删除/git 等）。
func (m *SSHManager) executeLongCmdWithClient(client *ssh.Client, cmd string) (string, error) {
	return m.ExecuteCmdWithClientContextTimeout(context.Background(), client, cmd, remoteCmdLongTimeout)
}

// executeLongCmdWithClientContext 同上，但保留 ctx 取消能力（用户点取消立即关 session）。
func (m *SSHManager) executeLongCmdWithClientContext(ctx context.Context, client *ssh.Client, cmd string) (string, error) {
	return m.ExecuteCmdWithClientContextTimeout(ctx, client, cmd, remoteCmdLongTimeout)
}

func (m *SSHManager) waitForCommandChannel(ctx context.Context, client *ssh.Client) error {
	if ctx == nil {
		ctx = context.Background()
	}
	readyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var lastErr error
	for {
		_, err := m.ExecuteCmdWithClientContext(readyCtx, client, "true")
		if err == nil {
			return nil
		}
		var exitErr *ssh.ExitError
		if errors.As(err, &exitErr) {
			return nil
		}
		lastErr = err
		timer := time.NewTimer(150 * time.Millisecond)
		select {
		case <-readyCtx.Done():
			timer.Stop()
			if lastErr != nil {
				return fmt.Errorf("SSH 命令通道未就绪: %w", lastErr)
			}
			return readyCtx.Err()
		case <-timer.C:
		}
	}
}

// remoteCmdShortTimeout 是「秒级短命令」的兜底超时：stat/ls/mkdir/探测脚本这类命令
// 30s 仍未返回基本可判定链路卡死。压缩/解压/递归删除/git 等合法长耗时操作不要用
// 这个默认值，改走 ExecuteLongCmdWithClientContext（remoteCmdLongTimeout）。
const remoteCmdShortTimeout = 30 * time.Second

// remoteCmdCancelGrace 是取消/超时后等待远端进程退出的上限。
//
// 为什么需要：Session.Close() 只是发一个 SSH_MSG_CHANNEL_CLOSE（x/crypto 的
// channel.Close() 是 fire-and-forget，不等对端确认），而 OpenSSH 的
// session_close_by_channel() 在「子进程还活着」时只 detach、不 kill。也就是说
// 无 PTY 的 exec 会话里，tar/rm/unzip 这些进程在关闭 channel 后会继续跑。
// RFC 4254 §6.9 的 signal 请求在 OpenSSH 上是 killpg(pid, sig)，能带走整组
// 子孙进程，所以取消时先发 SIGTERM，再等这么久让它真正退出；进程不响应
// （非 OpenSSH 服务端、Windows cmd/PowerShell、ForceCommand 受限会话等）时
// 才退回关闭 channel，行为与旧实现一致。
const remoteCmdCancelGrace = time.Second

// terminateRemoteCommand 尽力终止远端命令所在的进程组，并在 grace 内等待其退出。
//
// 这是 best-effort：Signal 以 wantReply=false 发送，拿不到服务端是否执行的确认；
// ForceCommand/subsystem 会话会被 sshd 直接拒绝；调用方仍应把它当作「可能没停住」
// 处理（返回的仍应是 ctx 错误，而不是命令执行结果）。
func terminateRemoteCommand(session *ssh.Session, exited <-chan error) {
	if session == nil {
		return
	}
	_ = session.Signal(ssh.SIGTERM)
	timer := time.NewTimer(remoteCmdCancelGrace)
	defer timer.Stop()
	select {
	case <-exited:
	case <-timer.C:
	}
}

func (m *SSHManager) ExecuteCmdWithClientContext(ctx context.Context, client *ssh.Client, cmd string) (string, error) {
	return m.ExecuteCmdWithClientContextTimeout(ctx, client, cmd, remoteCmdShortTimeout)
}

// ExecuteLongCmdWithClientContext 用长超时执行可能很耗时的远端命令。
// 仍然受 ctx 取消约束：ctx 结束时立刻关闭 session，不会把远端任务留到超时。
func (m *SSHManager) ExecuteLongCmdWithClientContext(ctx context.Context, client *ssh.Client, cmd string) (string, error) {
	return m.ExecuteCmdWithClientContextTimeout(ctx, client, cmd, remoteCmdLongTimeout)
}

// ExecuteCmdWithClientContextTimeout 在 client 上新开 session 执行命令，
// 以 timeout 兜底（<=0 时回落到短命令默认超时），并响应 ctx 取消。
func (m *SSHManager) ExecuteCmdWithClientContextTimeout(ctx context.Context, client *ssh.Client, cmd string, timeout time.Duration) (string, error) {
	if client == nil {
		return "", fmt.Errorf("ssh client unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = remoteCmdShortTimeout
	}
	deadline := time.Now().Add(timeout)

	type sessionResult struct {
		session *ssh.Session
		err     error
	}
	// client.NewSession() 走 SSH channel open，库本身不接受 ctx、也没有超时：
	// 服务器卡住或 MaxSessions 打满时会永久阻塞。放到 goroutine 里，让超时/取消
	// 能先返回；事后才打开的 session 由发送方负责关闭，避免泄漏。
	sessionCh := make(chan sessionResult)
	abandon := make(chan struct{})
	go func() {
		session, err := client.NewSession()
		select {
		case sessionCh <- sessionResult{session: session, err: err}:
		case <-abandon:
			if session != nil {
				_ = session.Close()
			}
		}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case res := <-sessionCh:
		if res.err != nil {
			return "", res.err
		}
		if res.session == nil {
			return "", fmt.Errorf("ssh session unavailable")
		}
		defer res.session.Close()
		return runCommandWithSessionDeadline(ctx, res.session, cmd, timeout, deadline)
	case <-ctx.Done():
		close(abandon)
		return "", ctx.Err()
	case <-timer.C:
		close(abandon)
		return "", fmt.Errorf("command timed out after %v", timeout)
	}
}

// runCommandWithSession 在 session 上执行命令，带超时控制
func runCommandWithSession(session *ssh.Session, cmd string, timeout time.Duration) (string, error) {
	return runCommandWithSessionContext(context.Background(), session, cmd, timeout)
}

func runCommandWithSessionContext(ctx context.Context, session *ssh.Session, cmd string, timeout time.Duration) (string, error) {
	return runCommandWithSessionDeadline(ctx, session, cmd, timeout, time.Now().Add(timeout))
}

// runCommandWithSessionDeadline 与 runCommandWithSessionContext 相同，但使用调用方
// 给定的绝对截止时间：这样「打开 session + 执行命令」共享同一份超时预算，
// 又能在错误信息里保留原始 timeout。
func runCommandWithSessionDeadline(ctx context.Context, session *ssh.Session, cmd string, timeout time.Duration, deadline time.Time) (string, error) {
	var stdoutBuf bytes.Buffer
	var stderrBuf bytes.Buffer
	session.Stdout = &stdoutBuf
	session.Stderr = &stderrBuf

	errCh := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				errCh <- fmt.Errorf("panic in session.Run: %v", r)
			}
		}()
		errCh <- session.Run(cmd)
	}()

	remaining := time.Until(deadline)
	if remaining <= 0 {
		terminateRemoteCommand(session, errCh)
		go session.Close()
		return "", fmt.Errorf("command timed out after %v", timeout)
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()

	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}

	select {
	case err := <-errCh:
		// 取消与命令结束可能同时就绪：优先按取消返回，避免前端把
		// 「用户已终止」误判成 EOF/连接错误。
		if ctx != nil && ctx.Err() != nil {
			return "", ctx.Err()
		}
		stdout := stdoutBuf.String()
		stderr := strings.TrimSpace(stderrBuf.String())
		if err != nil && stderr != "" {
			return stdout, fmt.Errorf("%w: %s", err, stderr)
		}
		return stdout, err
	case <-ctxDone:
		terminateRemoteCommand(session, errCh)
		go session.Close()
		return "", ctx.Err()
	case <-timer.C:
		terminateRemoteCommand(session, errCh)
		go session.Close()
		return "", fmt.Errorf("command timed out after %v", timeout)
	}
}

const dynamicProbeScript = `#!/bin/sh
# LumeTerm Dynamic Probe - auto generated
# Collects dynamic metrics via /proc

# ── 进程双采样 + 远端选 CPU Top6 / 内存 Top6 并集(最多 12 条)──
# sample_procs 逐进程 read /proc/[pid]/stat(不逐 PID fork),输出 6 字段
# (pid comm utime stime starttime rss,\x1f 分隔)。供 pass1 落盘与 pass2 流式输入。
# sample_procs_select 用 awk 按 pid 配对双采样,算 CPU delta,同时选 CPU delta
# Top6 与 RSS Top6 的并集(按 pid 去重)。Go 端再分别按 CPU / 内存排序取前 6。
# emit_procs_pass 把选出的进程转成 Go 端 parseProcStatSample 的 6 字段格式,
# 分 PROC1(pass1)/PROC2(pass2)两段输出——Go 端 parseProbeProcSections 照旧
# 算 delta 并校验 starttime(PID 复用);远端只负责「选哪些进程」,不越权算 cpu%。
sample_procs() {
  IFS= read -r selfstat < /proc/self/stat
  selfpid=${selfstat%% *}
  for f in /proc/[0-9]*/stat; do
    [ -r "$f" ] || continue
    IFS= read -r s < "$f" || continue
    pid=${s%% *}
    [ "$pid" = "$selfpid" ] || [ "$pid" = "$$" ] && continue
    comm=${s#*\(}; comm=${comm%)*}
    rest=${s##*)}
    set -- $rest
    # $1=state $12=utime $13=stime $20=starttime $22=rss (1-based in rest)
    # ${12} 而非 $12: POSIX sh 中 $12 等价于 ${1}2,必须用 ${} 引用两位数参数
    printf '%s\037%s\037%s\037%s\037%s\037%s\n' "$pid" "$comm" "${12}" "${13}" "${20}" "${22}"
  done
}

# sample_procs_select: pass1 文件($1)载入 awk 关联数组,pass2(stdin)逐条按
# pid 配对,算 CPU delta,在 awk 内同时维护 CPU Top6 与 RSS Top6 两个有序数组。
# 出参(stdout): 至多 12 行,CPU Top6 在前、仅内存 Top6 的进程在后(按 pid 去重),
# 每行 10 个 \x1f 字段: delta pid comm ut1 st1 start1 ut2 st2 start2 rss2
# CPU Top6 候选只从双侧均有的 pid 且 starttime 一致的进程里选(PID 复用剔除);
# RSS Top6 额外纳入只出现在 pass2 的新进程/复用 PID(delta 记 0,两段用同一组
# pass2 数值),避免采样窗口内启动的大内存进程漏出内存榜。仅内存榜记录在
# Go 端重排时若配对进程不足 6 个,可能以 0% 补入 CPU 榜(不挤占有 delta 的进程)。
# ponytail: 配对用 BusyBox awk(OpenWrt 默认编入,BUSYBOX_DEFAULT_AWK=y),
# 不得依赖 join——OpenWrt 官方 BusyBox 配置树(main/24.10/23.05)不含 join
# applet,stock OpenWrt 上 join 缺失会让进程段静默为空(系统监控
# top6 不显示任何进程且不报错)。awk 缺失同理降级为空,与无 /proc 的非
# Linux 同路径(进程列表空,不报错)。BEGIN+getline 读 pass1 而非 FILENAME
# 判别输入流:对 "-" 的 FILENAME 取值各 awk 实现有差异,getline 语义无歧义。
sample_procs_select() {
  sep=$(printf '\037')
  awk -F"$sep" -v SEP="$sep" -v F1="$1" '
    BEGIN {
      while ((getline line < F1) > 0) {
        split(line, a, SEP)
        ut1[a[1]] = a[3]; st1[a[1]] = a[4]; start1[a[1]] = a[5]
      }
      close(F1)
    }
    {
      if (($1 in ut1) && start1[$1] == $5) {
        d = $3 + $4 - ut1[$1] - st1[$1]
        if (d < 0) d = 0
        line = d SEP $1 SEP $2 SEP ut1[$1] SEP st1[$1] SEP start1[$1] SEP $3 SEP $4 SEP $5 SEP $6
        if (cn < 6) { cn++; i = cn } else if (d > cv[6]) { i = 6 } else { i = 0 }
        if (i > 0) {
          while (i > 1 && d > cv[i-1]) { cv[i] = cv[i-1]; cl[i] = cl[i-1]; cpid[i] = cpid[i-1]; i-- }
          cv[i] = d; cl[i] = line; cpid[i] = $1
        }
      } else {
        line = 0 SEP $1 SEP $2 SEP $3 SEP $4 SEP $5 SEP $3 SEP $4 SEP $5 SEP $6
      }
      r = $6 + 0
      if (mn < 6) { mn++; i = mn } else if (r > mv[6]) { i = 6 } else { i = 0 }
      if (i > 0) {
        while (i > 1 && r > mv[i-1]) { mv[i] = mv[i-1]; ml[i] = ml[i-1]; mpid[i] = mpid[i-1]; i-- }
        mv[i] = r; ml[i] = line; mpid[i] = $1
      }
    }
    END {
      for (i = 1; i <= cn; i++) { print cl[i]; seen[cpid[i]] = 1 }
      for (i = 1; i <= mn; i++) if (!(mpid[i] in seen)) print ml[i]
    }
  ' -
}

# emit_procs_pass: 将 sample_procs_select 输出($1 文件)按采样($2=1|2)转成
# Go 端 parseProcStatSample 的 6 字段格式: pid comm utime stime starttime rss。
# pass1 的 comm/rss Go 端不取(parseProbeProcSections 只用 p2 的 comm/rss),
# 借 pass2 的值保证 6 字段齐全;配对进程 utime/stime/starttime 用各自采样值
# (Go 端 delta + PID 复用检测依赖这两项,必须正确);窗口内新建/复用 PID 的
# 进程在 select 输出里两段已是同一组 pass2 值,delta=0 且 starttime 一致。
# pass2 的 comm 字段替换为 argv[0] basename:Linux 内核 comm 截断为 15 字符
# (TASK_COMM_LEN=16 含 \0),/proc/$pid/cmdline 含完整 argv[0] 及参数,取其
# argv[0](第一个空格前)再取 basename(最后 / 后),既不截断(ps、openclaw-gateway)
# 又显示短进程名(与进程管理 name 列一致);内核线程 cmdline 为空回退 comm。
# 仅选中的进程 fork tr,basename 用参数展开(${%%}、${##})无 fork,流量与 1.2.7 持平。
emit_procs_pass() {
  sep=$(printf '\037')
  while IFS="$sep" read -r d pid comm ut1 st1 start1 ut2 st2 start2 rss2; do
    if [ "$2" = "1" ]; then
      printf '%s\037%s\037%s\037%s\037%s\037%s\n' "$pid" "$comm" "$ut1" "$st1" "$start1" "$rss2"
    else
      cmd=$(tr '\0\n' '  ' < /proc/$pid/cmdline 2>/dev/null)
      if [ -n "$cmd" ]; then
        case $cmd in *' '*) cmd=${cmd%% *};; esac
        case $cmd in *'/'*) cmd=${cmd##*/};; esac
      else
        cmd=$comm
      fi
      printf '%s\037%s\037%s\037%s\037%s\037%s\n' "$pid" "$cmd" "$ut2" "$st2" "$start2" "$rss2"
    fi
  done < "$1"
}

if [ "$1" != "network" ]; then cat /proc/uptime; fi
echo ---LOAD---
if [ "$1" != "network" ]; then cat /proc/loadavg 2>/dev/null; fi
echo ---MEM---
if [ "$1" != "network" ]; then grep -E '^MemTotal:|^MemFree:|^MemAvailable:|^Buffers:|^Cached:|^SReclaimable:|^SwapTotal:|^SwapFree:' /proc/meminfo; fi
echo ---DF---
if [ "$1" != "network" ]; then LC_ALL=C df -k | grep -vE '^tmpfs|^udev|^devtmpfs|^Filesystem'; fi
echo ---CPU1---
if [ "$1" != "network" ]; then grep '^cpu' /proc/stat; fi
echo ---NET1---
if [ -r /proc/net/dev ]; then cat /proc/net/dev; elif command -v ifconfig >/dev/null 2>&1; then ifconfig -a; elif command -v ip >/dev/null 2>&1; then ip -s link; fi
echo ---NETCONN1---
if [ "$1" = "network" ]; then out=""; if command -v ss >/dev/null 2>&1; then out=$(ss -H -tuanpi 2>/dev/null); fi; if [ -n "$out" ]; then printf '%s\n' "$out"; elif command -v netstat >/dev/null 2>&1; then out=$(netstat -tunapn 2>/dev/null); if [ -z "$out" ]; then out=$(netstat -tunan 2>/dev/null); fi; if [ -n "$out" ]; then printf '%s\n' "$out" | tail -n +3; fi; fi; fi
echo ---DISKIO1---
if [ "$1" != "network" ]; then cat /proc/diskstats; fi
if [ "$1" = "procs" ]; then
mkdir -p /tmp/.lumeterm 2>/dev/null
proctmp=/tmp/.lumeterm/.ptop.$$
ts1p=$(cut -d' ' -f1 /proc/uptime 2>/dev/null || date +%s)
sample_procs > "$proctmp"
fi
sleep 1
echo ---CPU2---
if [ "$1" != "network" ]; then grep '^cpu' /proc/stat; fi
echo ---NET2---
if [ -r /proc/net/dev ]; then cat /proc/net/dev; elif command -v ifconfig >/dev/null 2>&1; then ifconfig -a; elif command -v ip >/dev/null 2>&1; then ip -s link; fi
echo ---NETCONN2---
if [ "$1" = "network" ]; then out=""; if command -v ss >/dev/null 2>&1; then out=$(ss -H -tuanpi 2>/dev/null); fi; if [ -n "$out" ]; then printf '%s\n' "$out"; elif command -v netstat >/dev/null 2>&1; then out=$(netstat -tunapn 2>/dev/null); if [ -z "$out" ]; then out=$(netstat -tunan 2>/dev/null); fi; if [ -n "$out" ]; then printf '%s\n' "$out" | tail -n +3; fi; fi; fi
echo ---DISKIO2---
if [ "$1" != "network" ]; then cat /proc/diskstats; fi
if [ "$1" = "procs" ]; then
ts2p=$(cut -d' ' -f1 /proc/uptime 2>/dev/null || date +%s)
proctop=/tmp/.lumeterm/.ptop6.$$
sample_procs | sample_procs_select "$proctmp" > "$proctop"
rm -f "$proctmp"
echo ---PROC1---
printf '%s\n' "$ts1p"
emit_procs_pass "$proctop" 1
echo ---PROC2---
printf '%s\n' "$ts2p"
emit_procs_pass "$proctop" 2
rm -f "$proctop"
fi
echo ---DONE---
`

func ensureContextActive(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func writeStringChunksWithContext(ctx context.Context, writer io.Writer, content string) error {
	const chunkSize = 32768
	for offset := 0; offset < len(content); {
		if err := ensureContextActive(ctx); err != nil {
			return err
		}
		end := offset + chunkSize
		if end > len(content) {
			end = len(content)
		}
		written, err := writer.Write([]byte(content[offset:end]))
		if err != nil {
			return err
		}
		offset += written
	}
	return ensureContextActive(ctx)
}
