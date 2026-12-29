//go:build windows

package platformruntime

import (
	"lumeterm/internal/apppaths"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows/registry"
)

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procIsWindow                 = user32.NewProc("IsWindow")
	procIsIconic                 = user32.NewProc("IsIconic")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procShowWindow               = user32.NewProc("ShowWindow")
	procShowWindowAsync          = user32.NewProc("ShowWindowAsync")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procBringWindowToTop         = user32.NewProc("BringWindowToTop")
	procSetFocus                 = user32.NewProc("SetFocus")
	procSetActiveWindow          = user32.NewProc("SetActiveWindow")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procAttachThreadInput        = user32.NewProc("AttachThreadInput")
	procAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
	procLockSetForegroundWindow  = user32.NewProc("LockSetForegroundWindow")
	procRedrawWindow             = user32.NewProc("RedrawWindow")
	procUpdateWindow             = user32.NewProc("UpdateWindow")
	procSendMessageTimeoutW      = user32.NewProc("SendMessageTimeoutW")
	procGetWindowLongW           = user32.NewProc("GetWindowLongW")
	procGetCurrentThreadId       = kernel32.NewProc("GetCurrentThreadId")
	procOpenMutexW               = kernel32.NewProc("OpenMutexW")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procIsZoomed                 = user32.NewProc("IsZoomed")
)

const (
	swShowNormal    = 1
	swShow          = 5
	swRestore       = 9
	hwndTopmost     = ^uintptr(0) // -1
	hwndNotopmost   = ^uintptr(1) // -2
	swpNosize       = 0x0001
	swpNomove       = 0x0002
	swpShowWindow   = 0x0040
	swpFramechanged = 0x0020
	// RedrawWindow
	rdwInvalidate  = 0x0001
	rdwErase       = 0x0004
	rdwFrame       = 0x0400
	rdwAllChildren = 0x0080
	rdwUpdatenow   = 0x0100
	// LockSetForegroundWindow
	lsfwUnlock = 2
	// AllowSetForegroundWindow(-1) = ASFW_ANY
	asfwAny = ^uint32(0)
	// OpenMutexW
	synchronize = 0x00100000
	// GetWindowLongW（GWL_STYLE = -16，按 uintptr 传参用补码表示）
	gwlStyle = ^uintptr(15)
	// 主窗口带 WS_CAPTION 且不带 WS_DISABLED；托盘/消息窗不带，用于从 WndProcInterceptor 中识别主窗口。
	wsCaption  = 0x00C00000
	wsDisabled = 0x08000000
	// 窗口消息
	wmNCCreate      = 0x0081
	wmNCHitTest     = 0x0084
	htClient        = 1
	wmGetTextLength = 14
	// SendMessageTimeoutW
	smtoBlock       = 0x0001
	smtoAbortifHung = 0x0002
)

var (
	capturedWindowsMu sync.Mutex
	capturedWindows   []syscall.Handle
)

func recordCapturedWindow(hwnd syscall.Handle) {
	capturedWindowsMu.Lock()
	defer capturedWindowsMu.Unlock()
	for _, existing := range capturedWindows {
		if existing == hwnd {
			return
		}
	}
	capturedWindows = append(capturedWindows, hwnd)
}

func snapshotCapturedWindows() []syscall.Handle {
	capturedWindowsMu.Lock()
	defer capturedWindowsMu.Unlock()
	result := make([]syscall.Handle, 0, len(capturedWindows))
	for _, hwnd := range capturedWindows {
		if alive, _, _ := procIsWindow.Call(uintptr(hwnd)); alive != 0 {
			result = append(result, hwnd)
		}
	}
	return result
}

// WndProcInterceptor 通过 Wails v3 原生 WindowsOptions.WndProcInterceptor 接入窗口消息：
// 记录主窗口 HWND 供托盘唤醒使用，并在最大化时屏蔽边缘缩放命中测试。
func WndProcInterceptor() func(hwnd uintptr, msg uint32, wParam, lParam uintptr) (uintptr, bool) {
	return func(hwnd uintptr, msg uint32, wParam, lParam uintptr) (uintptr, bool) {
		switch msg {
		case wmNCCreate:
			style, _, _ := procGetWindowLongW.Call(hwnd, gwlStyle)
			if style&wsDisabled == 0 && style&wsCaption != 0 {
				recordCapturedWindow(syscall.Handle(hwnd))
			}
		case wmNCHitTest:
			if zoomed, _, _ := procIsZoomed.Call(hwnd); zoomed != 0 {
				return htClient, true
			}
		}
		return 0, false
	}
}

// activateHWND 久置后强拉主窗到前台。
// Windows 最小化/托盘隐藏久了，纯 SetForegroundWindow 常被拒；
// 再叠加透明 WebView，可能出现「任务栏有项但点了空白/无响应」。
//
// 本函数由托盘消息线程（systray goroutine）调用。SetWindowPos /
// BringWindowToTop / SetActiveWindow / SetFocus / RedrawWindow(RDW_UPDATENOW) /
// UpdateWindow 均同步发送消息到主窗口线程——若主线程卡死（SSH 断开等），
// 这些同步发送会阻塞托盘消息泵，导致托盘单击/双击/右键全部无响应。
// 用 SendMessageTimeoutW(WM_GETTEXTLENGTH, SMTO_ABORTIFHUNG) 探测主线程存活：
// 存活则返回非零（"LumeTerm" 标题长度），hung/超时返回 0。
func activateHWND(hwnd syscall.Handle) {
	if hwnd == 0 {
		return
	}

	// 放宽前台锁，降低久置后 SetForeground 被拒概率
	_, _, _ = procLockSetForegroundWindow.Call(uintptr(lsfwUnlock))
	_, _, _ = procAllowSetForegroundWindow.Call(uintptr(asfwAny))

	// 主窗口线程存活检查：SMTO_ABORTIFHUNG 在主线程 hung 时立即返回 0；
	// SMTO_BLOCK 阻止调用方消息泵重入。最多等 500ms。
	aliveRet, _, _ := procSendMessageTimeoutW.Call(
		uintptr(hwnd), uintptr(wmGetTextLength), 0, 0,
		uintptr(smtoAbortifHung|smtoBlock), 500, 0, // lpdwResult=NULL
	)
	mainThreadAlive := aliveRet != 0

	iconic, _, _ := procIsIconic.Call(uintptr(hwnd))
	visible, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
	if iconic != 0 {
		// 任务栏最小化：先异步再同步 restore，覆盖部分 WebView 卡住场景
		procShowWindowAsync.Call(uintptr(hwnd), uintptr(swRestore))
		if mainThreadAlive {
			procShowWindow.Call(uintptr(hwnd), uintptr(swRestore))
		}
	} else if visible == 0 {
		// 托盘 SW_HIDE：restore + show
		procShowWindowAsync.Call(uintptr(hwnd), uintptr(swRestore))
		if mainThreadAlive {
			procShowWindow.Call(uintptr(hwnd), uintptr(swRestore))
			procShowWindow.Call(uintptr(hwnd), uintptr(swShow))
			procShowWindow.Call(uintptr(hwnd), uintptr(swShowNormal))
		}
	} else {
		// 已显示但无前台/内容空白：仍走 restore/show 刷新
		procShowWindowAsync.Call(uintptr(hwnd), uintptr(swRestore))
		if mainThreadAlive {
			procShowWindow.Call(uintptr(hwnd), uintptr(swRestore))
			procShowWindow.Call(uintptr(hwnd), uintptr(swShow))
		}
	}

	if !mainThreadAlive {
		// 主线程卡死：ShowWindowAsync 已投递恢复指令到主线程消息队列。
		// 跳过所有同步消息发送，避免阻塞托盘消息泵。
		// 主线程恢复后窗口会自行处理队列中的指令。
		return
	}

	flags := uintptr(swpNomove | swpNosize | swpShowWindow | swpFramechanged)
	procSetWindowPos.Call(uintptr(hwnd), hwndTopmost, 0, 0, 0, 0, flags)
	procSetWindowPos.Call(uintptr(hwnd), hwndNotopmost, 0, 0, 0, 0, flags)

	fg, _, _ := procGetForegroundWindow.Call()
	curThread, _, _ := procGetCurrentThreadId.Call()
	var fgPid uint32
	fgThread, _, _ := procGetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&fgPid)))
	var targetPid uint32
	targetThread, _, _ := procGetWindowThreadProcessId.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&targetPid)))

	attachedFG := false
	attachedTarget := false
	if fgThread != 0 && fgThread != curThread {
		r, _, _ := procAttachThreadInput.Call(curThread, fgThread, 1)
		attachedFG = r != 0
	}
	if targetThread != 0 && targetThread != curThread && targetThread != fgThread {
		r, _, _ := procAttachThreadInput.Call(curThread, targetThread, 1)
		attachedTarget = r != 0
	}

	procBringWindowToTop.Call(uintptr(hwnd))
	procSetForegroundWindow.Call(uintptr(hwnd))
	procSetActiveWindow.Call(uintptr(hwnd))
	procSetFocus.Call(uintptr(hwnd))
	// 强制重绘，缓解透明 WebView 久置后「窗在但内容不刷」
	rdwFlags := uintptr(rdwInvalidate | rdwErase | rdwFrame | rdwAllChildren | rdwUpdatenow)
	procRedrawWindow.Call(uintptr(hwnd), 0, 0, rdwFlags)
	procUpdateWindow.Call(uintptr(hwnd))

	if attachedTarget {
		procAttachThreadInput.Call(curThread, targetThread, 0)
	}
	if attachedFG {
		procAttachThreadInput.Call(curThread, fgThread, 0)
	}
}

type windowCandidate struct {
	handle  syscall.Handle
	visible bool
	iconic  bool
}

func pickBestCandidate(candidates []windowCandidate) syscall.Handle {
	var bestVisible, bestIconic, bestAny syscall.Handle
	for _, candidate := range candidates {
		if candidate.handle == 0 {
			continue
		}
		if bestAny == 0 {
			bestAny = candidate.handle
		}
		if candidate.visible && !candidate.iconic && bestVisible == 0 {
			bestVisible = candidate.handle
		}
		if candidate.iconic && bestIconic == 0 {
			bestIconic = candidate.handle
		}
	}
	if bestVisible != 0 {
		return bestVisible
	}
	if bestIconic != 0 {
		return bestIconic
	}
	return bestAny
}

// pickBestMainWindow 多窗口时选最该激活的那个：可见且非最小化 > 仅最小化 > 其它。
func pickBestMainWindow(windows []syscall.Handle) syscall.Handle {
	candidates := make([]windowCandidate, 0, len(windows))
	for _, hwnd := range windows {
		iconic, _, _ := procIsIconic.Call(uintptr(hwnd))
		visible, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
		candidates = append(candidates, windowCandidate{
			handle:  hwnd,
			visible: visible != 0,
			iconic:  iconic != 0,
		})
	}
	return pickBestCandidate(candidates)
}

// ForceShowWindow 托盘/任务栏久置后唤醒：激活本进程主窗，并尽量恢复其它最小化副本。
func ForceShowWindow() {
	cands := snapshotCapturedWindows()
	if len(cands) == 0 {
		return
	}
	best := pickBestMainWindow(cands)
	activateHWND(best)
	// 多次点击可能留下多个最小化条目：一并 restore，减少「点了没反应/点到空白副本」
	// 只用 ShowWindowAsync（非阻塞），避免主线程卡死时 ShowWindow 同步发送阻塞托盘
	for _, hwnd := range cands {
		if hwnd == 0 || hwnd == best {
			continue
		}
		iconic, _, _ := procIsIconic.Call(uintptr(hwnd))
		visible, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
		if iconic != 0 || visible == 0 {
			procShowWindowAsync.Call(uintptr(hwnd), uintptr(swRestore))
		}
	}
}

func AcquireMainLivenessLock(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Truncate(0); err == nil {
		_, _ = file.Write([]byte("1"))
		_, _ = file.Seek(0, 0)
	}
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx := kernel32.NewProc("LockFileEx")
	procUnlockFileEx := kernel32.NewProc("UnlockFileEx")
	const lockfileExclusiveLock = 0x00000002
	var overlapped syscall.Overlapped
	locked, _, lockErr := procLockFileEx.Call(
		file.Fd(),
		uintptr(lockfileExclusiveLock),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	if locked == 0 {
		_ = file.Close()
		if lockErr != syscall.Errno(0) {
			return nil, lockErr
		}
		return nil, syscall.EINVAL
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_, _, _ = procUnlockFileEx.Call(
				file.Fd(),
				0,
				1,
				0,
				uintptr(unsafe.Pointer(&overlapped)),
			)
			_ = file.Close()
		})
	}, nil
}

// AdjustWindowSize 根据屏幕分辨率自适应窗口尺寸（超过屏幕 90% 时收缩，留 10% 边距）。
func AdjustWindowSize(screenWidth, screenHeight, width, height int) (int, int) {
	if screenWidth <= 0 || screenHeight <= 0 {
		return width, height
	}
	targetW := int(float64(screenWidth) * 0.9)
	targetH := int(float64(screenHeight) * 0.9)
	if width > targetW {
		width = targetW
	}
	if height > targetH {
		height = targetH
	}
	return width, height
}

// WebviewUserDataPath 固定 WebView2 用户数据根目录（apppaths.DataRoot，含旧目录迁移），
// 避免便携包改名后按 exe 名多出 LumeTerm-x.y.z-portable.exe/EBWebView。
// 引擎会在其下自建 EBWebView，与 config 同级。
func WebviewUserDataPath() string {
	dir := apppaths.DataRoot()
	_ = os.MkdirAll(dir, 0700)
	return dir
}

// WebviewGPUArgs v3 移除了 WebviewGpuIsDisabled 选项，GPU 加速禁用改由
// WebView2 启动参数实现（应用级 AdditionalBrowserArgs）。
func WebviewGPUArgs(disabled bool) []string {
	if disabled {
		return []string{"--disable-gpu"}
	}
	return nil
}

const (
	webview2DownloadURL    = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
	webview2MinVersion     = "86.0.616.0"
	webview2InstallKeyPath = `Software\Microsoft\EdgeUpdate\ClientState\`
)

// WebView2 运行时检测与缺失提示。
// 检测规则与 Wails v3 webviewloader 保持一致（ClientState 下的 EBWebView 路径、
// 相对路径按 exe 目录解析、最低版本 86.0.616.0、对应架构的 EmbeddedBrowserWebView.dll），
// 避免注册表判定已安装但 Wails 实际找不到。
var webview2ChannelGUIDs = []string{
	"{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}", // stable
	"{2CD8A007-E189-409D-A2C8-9AF4EF3C72AA}", // beta
	"{0D50BFEC-CD6A-4F9A-964C-C7416E3ACB10}", // dev
	"{65C35B14-6C1D-4122-AC46-7148CC9D6497}", // canary
}

func webview2DLLPath(folder, arch string) string {
	return filepath.Join(folder, "EBWebView", arch, "EmbeddedBrowserWebView.dll")
}

func parseWebView2Version(s string) ([4]int, bool) {
	var v [4]int
	if i := strings.Index(s, " "); i > 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) > 4 {
		return v, false
	}
	for i, part := range parts {
		n, err := strconv.ParseInt(part, 10, 32)
		if err != nil {
			return v, false
		}
		v[i] = int(n)
	}
	return v, true
}

func webView2VersionAtLeast(v, min [4]int) bool {
	for i := 0; i < 4; i++ {
		if v[i] != min[i] {
			return v[i] > min[i]
		}
	}
	return true
}

func webview2RuntimeInstalled() bool {
	arch := ""
	switch runtime.GOARCH {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "arm64"
	case "386":
		arch = "x86"
	default:
		return false
	}
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	minVersion, _ := parseWebView2Version(webview2MinVersion)
	for _, guid := range webview2ChannelGUIDs {
		subKey := webview2InstallKeyPath + guid
		for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
			key, err := registry.OpenKey(root, subKey, registry.READ|registry.WOW64_32KEY)
			if err != nil {
				continue
			}
			folder, _, err := key.GetStringValue("EBWebView")
			_ = key.Close()
			if err != nil || folder == "" {
				continue
			}
			if !filepath.IsAbs(folder) && exeDir != "" {
				folder = filepath.Join(exeDir, folder)
			}
			version, ok := parseWebView2Version(filepath.Base(folder))
			if !ok || !webView2VersionAtLeast(version, minVersion) {
				continue
			}
			if _, err := os.Stat(webview2DLLPath(folder, arch)); err == nil {
				return true
			}
		}
	}
	return false
}

var webview2PromptOnce sync.Once

// PromptWebView2Install 弹窗提示安装 WebView2，用户确认后打开官方下载页。
func PromptWebView2Install() {
	webview2PromptOnce.Do(func() {
		text := "未检测到 Microsoft Edge WebView2 运行时，LumeTerm 无法启动。\n\n是否现在打开下载页面安装 WebView2？安装完成后请重新打开 LumeTerm。"
		if w32.MessageBox(0, text, "LumeTerm", w32.MB_YESNO|w32.MB_ICONWARNING) == w32.IDYES {
			_ = w32.ShellExecute(0, "open", webview2DownloadURL, "", "", w32.SW_SHOWNORMAL)
		}
	})
}

// anotherInstanceRunning 检查 Wails 单实例互斥体是否已存在。
// 互斥体命名跟随 Wails v3.2.0（wails-app-<UniqueID>-sim）；已有实例时跳过预检，
// 让 Wails 自己走单实例通知并退出，避免预检拦住对已有窗口的唤醒。
func anotherInstanceRunning(uniqueID string) bool {
	name, err := syscall.UTF16PtrFromString("wails-app-" + uniqueID + "-sim")
	if err != nil {
		return false
	}
	handle, _, _ := procOpenMutexW.Call(synchronize, 0, uintptr(unsafe.Pointer(name)))
	if handle == 0 {
		return false
	}
	_ = syscall.CloseHandle(syscall.Handle(handle))
	return true
}

// WebView2RuntimeAvailable 检查 WebView2 运行时；缺失时弹窗提示并可打开下载页。
// 返回 false 表示运行时缺失，调用方应退出（便携版没有安装器兜底）。
func WebView2RuntimeAvailable() bool {
	if webview2RuntimeInstalled() {
		return true
	}
	PromptWebView2Install()
	return false
}

// EnsureWebView2Runtime 启动前预检：已有实例运行时跳过（交给 Wails 单实例唤醒），
// 否则检查运行时。
func EnsureWebView2Runtime(uniqueID string) bool {
	if anotherInstanceRunning(uniqueID) {
		return true
	}
	return WebView2RuntimeAvailable()
}
