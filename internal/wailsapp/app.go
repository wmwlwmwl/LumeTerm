package wailsapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lumeterm/internal/config"
	"lumeterm/internal/externaledit"
	"lumeterm/internal/localopen"
	"lumeterm/internal/mcpbridge"
	"lumeterm/internal/ping"
	"lumeterm/internal/platformruntime"
	"lumeterm/internal/platformupdate"
	"lumeterm/internal/sshmanager"
	"lumeterm/internal/wailsevents"
	"lumeterm/internal/wsbuffer"
	"lumeterm/internal/wslocal"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type externalEditRemoteFiles struct {
	manager *sshmanager.SSHManager
}

func (r externalEditRemoteFiles) Size(sessionID string, remotePath string) (int64, error) {
	client, err := r.manager.GetSFTPClient(sessionID)
	if err != nil {
		return 0, err
	}
	info, err := client.Stat(remotePath)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (r externalEditRemoteFiles) Read(sessionID string, remotePath string) ([]byte, error) {
	return r.manager.ReadFileBytes(sessionID, remotePath)
}

func (r externalEditRemoteFiles) Write(sessionID string, remotePath string, data []byte) error {
	return r.manager.WriteFile(sessionID, remotePath, string(data))
}

type externalEditEventSink struct {
	app *App
}

func (s externalEditEventSink) Emit(event string, payload map[string]interface{}) {
	if s.app != nil {
		wailsevents.Emit(event, payload)
	}
}

type externalEditOpener struct{}

func (externalEditOpener) OpenDefault(localPath string) error {
	return localopen.OpenDocument(localPath)
}

func (externalEditOpener) OpenWith(editorPath string, localPath string) error {
	cleanedEditor := filepath.Clean(strings.TrimSpace(editorPath))
	cleanedFile := filepath.Clean(strings.TrimSpace(localPath))
	if cleanedEditor == "" {
		return fmt.Errorf("missing editor path")
	}
	if _, err := os.Stat(cleanedEditor); err != nil {
		return err
	}
	if _, err := os.Stat(cleanedFile); err != nil {
		return err
	}
	if goruntime.GOOS == "darwin" && strings.HasSuffix(strings.ToLower(cleanedEditor), ".app") {
		return exec.Command("open", "-a", cleanedEditor, cleanedFile).Start()
	}
	return exec.Command(cleanedEditor, cleanedFile).Start()
}

// App struct
type App struct {
	ctx                     context.Context
	sshManager              *sshmanager.SSHManager
	configManager           *config.ConfigManager
	wsManager               *wsbuffer.Manager
	wsServer                *wslocal.Server
	mainLivenessLockPath    string
	mainLivenessLockRelease func()
	quitting                atomic.Bool
	windowRestored          atomic.Bool
	shutdownOnce            sync.Once
	quitOnce                sync.Once
	onBeforeQuit            func() // 退出清理前钩子（仅测试注入，用于验证 shutdown 幂等；生产路径不再需要托盘清理）
	liveWorkspaceStateMu    sync.RWMutex
	liveWorkspaceState      string
	externalEdit            *externaledit.Manager
	icon                    []byte
	mainWindow              *application.WebviewWindow
	mcpReporter             *mcpActivityReporter
	pendingUpdateMu         sync.Mutex
	pendingUpdate           *pendingUpdateState
	applyPendingOnExit      bool
}

type pendingUpdateState struct {
	targetPath       string
	exePath          string
	filename         string
	isDeb            bool
	isRpm            bool
	isDmg            bool
	isSetup          bool
	needsElevated    bool
	portableReplaced bool
}

type GitHubContributorAuthor struct {
	Login  string `json:"login"`
	Avatar string `json:"avatar"`
	Path   string `json:"path"`
}

type GitHubContributorWeek struct {
	W int `json:"w"`
	A int `json:"a"`
	D int `json:"d"`
	C int `json:"c"`
}

type GitHubContributor struct {
	Author GitHubContributorAuthor `json:"author"`
	Total  int                     `json:"total"`
	Weeks  []GitHubContributorWeek `json:"weeks"`
}

const githubRepoURL = "https://github.com/wmwlwmwl/LumeTerm"

const githubContributorsAPIURL = githubRepoURL + "/graphs/contributors-data"

const githubContributorsRefererURL = githubRepoURL + "/graphs/contributors"

const githubContributorsRequestTimeout = 10 * time.Second

const githubContributorsMaxRetries = 5

const oldExecutableSuffix = ".old"

func cleanupOldExecutable(exePath string) {
	backupPath := exePath + oldExecutableSuffix
	if info, err := os.Lstat(backupPath); err == nil && info.Mode().IsRegular() {
		_ = os.Remove(backupPath)
	}
}

func replacePortableExecutable(targetPath, exePath string) error {
	oldPath := exePath + oldExecutableSuffix
	cleanupOldExecutable(exePath)
	if err := os.Rename(exePath, oldPath); err != nil {
		return fmt.Errorf("failed to rename current executable: %w", err)
	}
	if err := os.Rename(targetPath, exePath); err != nil {
		_ = os.Rename(oldPath, exePath)
		return fmt.Errorf("failed to apply update file: %w", err)
	}
	return nil
}

func (a *App) setPendingUpdate(state *pendingUpdateState) {
	a.pendingUpdateMu.Lock()
	a.pendingUpdate = state
	a.applyPendingOnExit = false
	a.pendingUpdateMu.Unlock()
}

func (a *App) takePendingUpdate() *pendingUpdateState {
	a.pendingUpdateMu.Lock()
	defer a.pendingUpdateMu.Unlock()
	state := a.pendingUpdate
	a.pendingUpdate = nil
	a.applyPendingOnExit = false
	return state
}

func (a *App) clearPendingUpdate() {
	a.pendingUpdateMu.Lock()
	a.pendingUpdate = nil
	a.applyPendingOnExit = false
	a.pendingUpdateMu.Unlock()
}

func parseExpectedSHA256(body []byte) (string, error) {
	fields := strings.Fields(strings.TrimSpace(string(body)))
	if len(fields) == 0 {
		return "", fmt.Errorf("empty .sha256 file")
	}
	expected := fields[0]
	if len(expected) != sha256.Size*2 {
		return "", fmt.Errorf("invalid SHA256 length: %d", len(expected))
	}
	if _, err := hex.DecodeString(expected); err != nil {
		return "", fmt.Errorf("invalid SHA256 hex: %w", err)
	}
	return strings.ToLower(expected), nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileMatchesSHA256(path, expected string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	actual, err := fileSHA256(path)
	if err != nil {
		return false
	}
	return strings.EqualFold(actual, expected)
}

func fetchExpectedSHA256(client *http.Client, tryUrls []string) (string, error) {
	var lastErr error
	for _, u := range tryUrls {
		resp, err := client.Get(u + ".sha256")
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf(".sha256 file returned %d", resp.StatusCode)
			continue
		}
		if readErr != nil {
			lastErr = fmt.Errorf("failed to read .sha256 file: %w", readErr)
			continue
		}
		expected, parseErr := parseExpectedSHA256(body)
		if parseErr != nil {
			lastErr = parseErr
			continue
		}
		return expected, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no download source available")
	}
	return "", lastErr
}

// NewApp creates a new App application struct
func NewApp() *App {
	app := &App{
		sshManager:    sshmanager.NewSSHManager(),
		configManager: config.NewConfigManager(),
		wsManager:     wsbuffer.NewManager(),
	}
	app.mcpReporter = newMCPActivityReporter(app)
	app.configManager.SetProgramDir(getProgramDirectory())
	app.configManager.SetOnDeleteConnection(ping.ClearPingHostState)
	app.externalEdit = externaledit.NewManager(
		externalEditRemoteFiles{manager: app.sshManager},
		externalEditEventSink{app: app},
		externalEditOpener{},
	)
	return app
}

// ServiceStartup 实现 Wails v3 的服务生命周期接口，先于窗口创建执行。
func (a *App) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	// 先挂托盘：startup 里 MCP 等可能阻塞，托盘若排后面会出现「窗口已能关到托盘但图标很久才出」。
	a.ctx = ctx
	a.startup(ctx)
	return nil
}

// ServiceShutdown 实现 Wails v3 的服务生命周期接口。
func (a *App) ServiceShutdown() error {
	a.shutdown()
	return nil
}

// startup 初始化各管理器与后台服务（由 ServiceStartup 调用）。
func (a *App) startup(ctx context.Context) {
	a.sshManager.SetLifecycleContext(ctx)
	a.sshManager.SetApp(a) // Give SSH manager access to WebSocket registry
	a.sshManager.ApplyTransferTuning(a.configManager.GetTransferTuningSettings())
	if err := a.ensureMainLivenessLock(); err != nil {
		log.Printf("failed to acquire main liveness lock: %v", err)
	}

	// ── 启动本地 WebSocket 终端服务器 ─────────────────────────────
	// 不经过 Wails IPC，直接走 TCP loopback，延迟极低
	wsServer := wslocal.NewServer(a.wsManager, a.sshManager)
	if err := wsServer.Start(); err != nil {
		log.Printf("failed to start local WebSocket server: %v", err)
	} else {
		a.wsServer = wsServer
	}

	if exePath, err := os.Executable(); err == nil {
		cleanupOldExecutable(exePath)
	}

	a.configManager.CleanupOrphanedHistory()
	go a.configManager.AutoSync()
	mcpbridge.InitOutputCompression(a.configManager.GetConfigDir())
	// MCP 客户端会连远端（内置 context7），同步握手会拖慢首屏；后台启动即可。
	go mcpbridge.StartServer(a.configManager.GetConfigDir(), newMCPHost(a))
}

// shutdown 清理应用持有的资源，可由主动退出和 Wails OnShutdown 重复调用。
func (a *App) shutdown() {
	a.shutdownOnce.Do(func() {
		if a.onBeforeQuit != nil {
			a.onBeforeQuit()
		}
		if a.externalEdit != nil {
			a.externalEdit.StopAll()
		}
		// 断开所有 SSH 会话，避免服务器侧遗留僵尸会话。
		if a.sshManager != nil {
			a.sshManager.DisconnectAll()
		}
		// 关闭本地 WebSocket 服务器，释放端口。
		if a.wsServer != nil {
			a.wsServer.Stop()
			a.wsServer = nil
		}
		a.applyPendingUpdateOnExit()
		a.releaseMainLivenessLock()
	})
}

// applyPendingUpdateOnExit 在用户选择“稍后”并正常退出时应用已下载的更新。
func (a *App) applyPendingUpdateOnExit() {
	a.pendingUpdateMu.Lock()
	if !a.applyPendingOnExit || a.pendingUpdate == nil {
		a.pendingUpdateMu.Unlock()
		return
	}
	pending := a.pendingUpdate
	a.pendingUpdate = nil
	a.applyPendingOnExit = false
	a.pendingUpdateMu.Unlock()

	if pending.portableReplaced {
		return
	}
	if _, err := os.Stat(pending.targetPath); err != nil {
		log.Printf("[Update] 退出时应用更新失败，更新包不存在: %v", err)
		return
	}

	switch {
	case pending.isDeb:
		if err := platformupdate.InstallDeb(pending.targetPath); err != nil {
			log.Printf("[Update] 退出时安装 deb 失败: %v", err)
		}
	case pending.isRpm:
		if err := platformupdate.InstallRPM(pending.targetPath); err != nil {
			log.Printf("[Update] 退出时安装 rpm 失败: %v", err)
		}
	case pending.isDmg:
		if err := platformupdate.InstallDMG(pending.targetPath, pending.exePath); err != nil {
			log.Printf("[Update] 退出时启动 macOS 更新失败: %v", err)
		}
	case pending.isSetup:
		if err := platformupdate.LaunchInstaller(pending.targetPath); err != nil {
			log.Printf("[Update] 退出时启动安装程序失败: %v", err)
		}
	case pending.needsElevated:
		if err := platformupdate.ApplyElevated(pending.targetPath, pending.exePath); err != nil {
			log.Printf("[Update] 退出时替换便携版失败: %v", err)
		}
	default:
		oldPath := pending.exePath + oldExecutableSuffix
		cleanupOldExecutable(pending.exePath)
		if err := os.Rename(pending.exePath, oldPath); err != nil {
			log.Printf("[Update] 退出时重命名当前程序失败: %v", err)
			return
		}
		if err := os.Rename(pending.targetPath, pending.exePath); err != nil {
			_ = os.Rename(oldPath, pending.exePath)
			log.Printf("[Update] 退出时替换便携版失败: %v", err)
		}
	}
}

// DoQuit 用户确认退出，设标记让 WindowClosing 钩子放行并清理应用资源。
func (a *App) DoQuit() {
	log.Println("[Quit] DoQuit invoked")
	a.quitting.Store(true)
	a.shutdown()
	a.quitOnce.Do(func() {
		if app := application.Get(); app != nil {
			log.Println("[Quit] calling application.Quit()")
			app.Quit()
			// Quit 内部 InvokeSync 等待拆除完成；若此行未打印而进程存活，
			// 即卡在 wails 拆除阶段（窗口/WebView2 destroy）。
			log.Println("[Quit] application.Quit() returned")
		}
	})
}

// GetWsPort 返回本地 WebSocket 服务器端口，前端用于连接终端
func (a *App) GetWsPort() int {
	if a.wsServer == nil {
		return 0
	}
	return a.wsServer.Port()
}

// GetWsToken 返回 WebSocket 鉴权 token，前端连接时通过 ?token=xxx 携带
func (a *App) GetWsToken() string {
	if a.wsServer == nil {
		return ""
	}
	return a.wsServer.Token()
}

// WriteWsOutput 将 WebSocket 输出写入给指定 session 的 WS 连接
func (a *App) WriteWsOutput(sessionId string, data []byte) {
	a.wsManager.WriteOutput(sessionId, data)
}

// CleanupSession 在会话彻底销毁时清理所有旁路资源。
func (a *App) CleanupSession(sessionId string) {
	if a.externalEdit != nil {
		a.externalEdit.StopSessionSilently(sessionId)
	}
	if a.wsManager != nil {
		a.wsManager.CloseSession(sessionId)
	}
}

// IsPortableVersion checks if the current executable is the portable version
// 开发构建默认视为便携版（exe 名不含 installer/setup）
func (a *App) IsPortableVersion() bool {
	exePath, err := os.Executable()
	if err != nil {
		return true // 无法确定时默认便携版
	}
	exeName := strings.ToLower(filepath.Base(exePath))
	if strings.Contains(exeName, "installer") || strings.Contains(exeName, "setup") {
		return false
	}
	// 安装在 Program Files 下的一定是安装版
	return !strings.Contains(strings.ToLower(filepath.Dir(exePath)), "program files")
}

// GetLinuxUpdatePackageSuffix 返回和发行资产命名一致的后缀；无法确认包格式时返回空串。
func (a *App) GetLinuxUpdatePackageSuffix() string {
	if goruntime.GOOS != "linux" {
		return ""
	}
	data, err := os.ReadFile("/etc/os-release")
	if errors.Is(err, os.ErrNotExist) {
		data, err = os.ReadFile("/usr/lib/os-release")
	}
	if err != nil {
		return ""
	}
	return linuxUpdatePackageSuffix(string(data), goruntime.GOARCH, exec.LookPath)
}

func linuxUpdatePackageSuffix(osRelease, arch string, lookPath func(string) (string, error)) string {
	var id, idLike string
	for line := range strings.SplitSeq(osRelease, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "ID":
			id = strings.Trim(value, `"'`)
		case "ID_LIKE":
			idLike = strings.Trim(value, `"'`)
		}
	}

	family := func(id string) string {
		switch id {
		case "debian", "ubuntu":
			return "deb"
		case "fedora", "rhel", "centos", "suse", "opensuse", "opensuse-leap", "opensuse-tumbleweed":
			return "rpm"
		}
		return ""
	}
	format := family(id)
	if format == "" {
		for _, id := range strings.Fields(idLike) {
			if like := family(id); like != "" {
				if format != "" && format != like {
					return ""
				}
				format = like
			}
		}
	}
	var tool string
	switch format {
	case "deb":
		tool = "dpkg"
	case "rpm":
		tool = "rpm"
	default:
		return ""
	}
	if _, err := lookPath(tool); err != nil {
		return ""
	}
	if _, err := lookPath("pkexec"); err != nil {
		if _, err := lookPath("sudo"); err != nil {
			return ""
		}
	}
	return "-linux-" + arch + "." + format
}

func getProgramDirectory() string {
	exePath, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exePath)
}

func (a *App) ensureMainLivenessLock() error {
	if a == nil || a.configManager == nil {
		return fmt.Errorf("config manager unavailable")
	}
	if a.mainLivenessLockRelease != nil && strings.TrimSpace(a.mainLivenessLockPath) != "" {
		return nil
	}
	lockPath := filepath.Join(a.configManager.GetConfigDir(), "lumeterm-main.lock")
	release, err := platformruntime.AcquireMainLivenessLock(lockPath)
	if err != nil {
		return err
	}
	a.mainLivenessLockPath = lockPath
	a.mainLivenessLockRelease = release
	return nil
}

func (a *App) releaseMainLivenessLock() {
	if a == nil || a.mainLivenessLockRelease == nil {
		return
	}
	a.mainLivenessLockRelease()
	a.mainLivenessLockRelease = nil
}
