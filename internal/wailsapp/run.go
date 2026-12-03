package wailsapp

// ponytail: 应用入口逻辑（v3 迁移：wails.Run(options) → application.New + Window + Run）。
// main.go 仅保留 //go:embed（路径相对根目录）并把资源注入 Run。
// v2 的 OnStartup/OnBeforeClose 分别由 App.ServiceStartup 与
// 窗口 WindowClosing 钩子（e.Cancel 拦截）承接；Bind 改为 Services。

import (
	"embed"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"lumeterm/internal/apppaths"
	"lumeterm/internal/mcpbridge"
	"lumeterm/internal/platformruntime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// forceShowWindow 唤醒隐藏到托盘/久置最小化的窗口。
// 不先 Restore 再 Show 会失败的场景：久置后 Show 失败会把窗口永久卡在隐藏态。
// 先走平台原生激活抢前台（Windows 久置后 SetForeground 常被拒），再异步走 Wails 恢复。
// 原生激活放前后各一次：覆盖「仅最小化」和「托盘隐藏」两种状态。
// ponytail: 托盘回调只做调度，绝不在这里同步执行窗口调用。
// wails 内置托盘（此前为 energye/systray）的点击回调在托盘/主消息线程上同步触发；
// 若同步执行 platformruntime.ForceShowWindow（内部含 EnumWindows/ShowWindow/
// SetWindowPos/SetForegroundWindow/RedrawWindow 等向主窗口线程的
// 消息发送，无超时），主线程一旦卡死（SSH 断线等）消息泵会无限期阻塞，
// 单击/双击/右键全部无响应，只能重启软件恢复。全部异步化后即使窗口操作
// 阻塞，消息泵也能立即返回继续响应。
func forceShowWindow() {
	defer func() { recover() }()
	go func() {
		defer func() { recover() }()
		platformruntime.ForceShowWindow()
	}()
	go func() {
		defer func() { recover() }()
		if app := application.Get(); app != nil {
			if w := app.Window.Current(); w != nil {
				w.Restore() // 等价 v2 WindowUnminimise
				w.Show()
			}
		}
	}()
	go func() {
		defer func() { recover() }()
		platformruntime.ForceShowWindow()
	}()
}

var systrayOnce sync.Once

// setupSystray 用 wails 内置 SystemTray 创建托盘，替代第三方 energye/systray
// （上游 wails#6375 判定第三方托盘引发的退出竞态不在支持范围，只支持内置托盘）。
// 须在 wailsApp.Run 之前调用：SystemTray.New 经 runOrDeferToAppRun 挂起，
// 事件循环启动后自动 Run，图标出现时机与旧实现（ServiceStartup 内启动）基本一致。
func setupSystray(app *App, wailsApp *application.App) {
	systrayOnce.Do(func() {
		log.Println("[Systray] setupSystray initializing... (wails built-in SystemTray)")
		tray := wailsApp.SystemTray.New()
		tray.SetIcon(app.icon)
		// macOS：托盘图标旁文本（等价旧 SetTitle）；Windows/Linux 无侧文本，
		// 仅作 tooltip 兜底（tooltipOrLabel）。
		tray.SetLabel("LumeTerm")
		tray.SetTooltip("LumeTerm")

		menu := application.NewMenu()
		menu.Add("显示主窗口").OnClick(func(*application.Context) {
			log.Println("[Systray] Menu item 'Show Main Window' clicked")
			forceShowWindow()
		})
		menu.Add("完全退出").OnClick(func(*application.Context) {
			log.Println("[Systray] Menu item 'Quit LumeTerm' clicked")
			app.DoQuit()
		})
		tray.SetMenu(menu)

		if runtime.GOOS == "darwin" {
			// macOS 惯例：左键/右键均弹菜单（等价旧 CreateMenu 行为）。
			// 不设 OnClick：默认 clickHandler 在无挂靠窗口时 OpenMenu；
			// rightClickHandler 经 applySmartDefaults 自动设为 ShowMenu。
			log.Println("[Systray] macOS menu-on-click (default) configured")
		} else {
			// Windows/Linux：左键直接显示窗口；右键不设处理器，默认弹菜单
			// （wails 的 Win32Menu.ShowAt 弹菜单前自带 SetForegroundWindow，
			// 不再需要 energye 时代的 PrepareTrayMenu 前台解锁 hack）。
			tray.OnClick(func() {
				log.Println("[Systray] Left click received, showing main window")
				forceShowWindow()
			})
			log.Println("[Systray] Windows/Linux OnClick configured, right click defaults to menu")
		}

		app.tray = tray
		log.Println("[Systray] setupSystray completed successfully")
	})
}

// maxLogFileSize 日志单文件上限：超过则轮转（lumeterm.log → lumeterm.log.1），
// 防止长期运行无限增长；保留一份历史便于回溯。
const maxLogFileSize = 5 << 20 // 5MB

// rotatingFileWriter 带大小轮转的文件 writer。按本进程写入量累计，
// 超过上限时把当前文件改名为 .1 并重开新文件，保证单次运行内也会轮转
// （仅启动时检查的话，长跑几天单文件会无限膨胀）。
type rotatingFileWriter struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	written int64
}

func newRotatingFileWriter(path string) (*rotatingFileWriter, error) {
	w := &rotatingFileWriter{path: path}
	if err := w.reopen(); err != nil {
		return nil, err
	}
	return w, nil
}

// reopen 以追加模式打开文件，并把当前大小作为已写基线（跨进程追加的历史计入）。
func (w *rotatingFileWriter) reopen() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if info, err := f.Stat(); err == nil {
		w.written = info.Size()
	}
	w.f = f
	return nil
}

func (w *rotatingFileWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		// 上次轮转后重开失败（罕见），下次写入再试
		if err := w.reopen(); err != nil {
			return len(p), nil
		}
	}
	if w.written+int64(len(p)) > maxLogFileSize {
		// 先改名再重开：改名失败（如被其它进程占用）继续写旧文件，最多超限一次
		if os.Rename(w.path, w.path+".1") == nil {
			if err := w.reopen(); err != nil {
				w.f = nil
			}
		}
	}
	n, err := w.f.Write(p)
	w.written += int64(n)
	return n, err
}

func (w *rotatingFileWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// teeLogWriter 把日志扇出到多个 sink，每个 sink 独立写入并忽略其错误。
// 不用 io.MultiWriter：MultiWriter 任一 sink 返回 error 会短路后续 sink
// （标准库 io.MultiWriter 源码如此），而 GUI 进程无控制台时 os.Stderr.Write
// 会失败（句柄无效 ERROR_INVALID_HANDLE），会导致排在 stderr 之后的文件 sink
// 全部不执行 → 日志落不了盘，恰好与「落盘便于远程排查」的目的相悖。
// 日志场景允许个别 sink 丢条，绝不能因一个 sink 失败而连累其它 sink。
type teeLogWriter struct {
	writers []io.Writer
}

func (t teeLogWriter) Write(p []byte) (int, error) {
	for _, w := range t.writers {
		_, _ = w.Write(p)
	}
	return len(p), nil
}

// logExeDirSeam 仅测试注入：覆盖 exe 同级日志目录，避免测试在构建缓存目录留下 lumeterm.log。
var logExeDirSeam = ""

// initLogFile 把标准 log 输出重定向（控制台 + 文件双写）：
//  1. os.Stderr —— 从终端/调试器启动时日志仍可见；窗口应用没有控制台时静默丢弃
//  2. %AppData%\LumeTerm\config\lumeterm.log —— 主日志，始终写入
//  3. exe 同级目录 lumeterm.log —— 便携版场景：对方解压运行后日志就在运行目录，
//     无需进入隐藏的 %AppData%，直接取回即可；安装版（Program Files）写失败自动忽略
//
// 追加模式，0600，单文件 5MB 运行期轮转。
// 返回清理函数（关闭文件句柄），应在应用 Run 返回后调用。
func initLogFile() func() {
	var writers []io.Writer
	var closers []io.Closer

	writers = append(writers, os.Stderr)

	// 触发数据目录迁移（Lumin → LumeTerm）：必须在打开任何旧目录文件句柄之前
	dir := filepath.Join(apppaths.DataRoot(), "config")
	if err := os.MkdirAll(dir, 0700); err == nil {
		if w, err := newRotatingFileWriter(filepath.Join(dir, "lumeterm.log")); err == nil {
			writers = append(writers, w)
			closers = append(closers, w)
		}
	}
	if exePath, err := os.Executable(); err == nil {
		dir := filepath.Dir(exePath)
		if logExeDirSeam != "" {
			dir = logExeDirSeam
		}
		if w, err := newRotatingFileWriter(filepath.Join(dir, "lumeterm.log")); err == nil {
			writers = append(writers, w)
			closers = append(closers, w)
		}
	}
	if len(closers) == 0 {
		return func() {}
	}
	log.SetOutput(teeLogWriter{writers})
	log.Printf("[LumeTerm] Logger initialized. Log files: %d", len(closers))
	return func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}
}

// Run 启动应用。embed 资源由 main 包注入（//go:embed 路径必须相对根目录的 main.go）。
func Run(assets embed.FS, icon []byte) {
	// 日志落盘：先于一切业务日志，保证 [channel-diag] 等诊断可追溯
	closeLogs := initLogFile()

	// 单实例检查（平台特定实现）
	platformruntime.EnsureSingleInstance()

	app := NewApp()
	app.icon = icon

	// 退出编排：托盘 Destroy 内部同步 NIM_DELETE 删图标再拆窗，避免幽灵图标
	// （等价旧 RemoveTrayIconSync + systray.Quit）。tray 由 setupSystray 稍后填充，
	// 闭包在退出时才读，因此可先声明。
	// [Quit] 系列埋点：退出竞态卡死（wails#6375）的定位日志——
	// 正常应依次出现 Destroy begin→done → OnShutdown begin→done → Run returned → main 收尾。
	// 若停在某一行为其后，即卡在该段；全部打完仍僵死 = 卡在 runtime.exit/ExitProcess 内。
	var trayCleanupOnce sync.Once
	cleanupTray := func() {
		trayCleanupOnce.Do(func() {
			if app.tray != nil {
				log.Println("[Quit] cleanupTray: tray.Destroy begin")
				app.tray.Destroy()
				log.Println("[Quit] cleanupTray: tray.Destroy done")
			}
		})
	}
	app.onBeforeQuit = cleanupTray

	// v3：窗口级 GPU 禁用改由 WebView2 启动参数实现（v2 的 WebviewGpuIsDisabled 已移除）
	gpuDisabled := app.configManager != nil && app.configManager.GetWebviewGpuDisabled()

	wailsApp := application.New(application.Options{
		Name:        "LumeTerm",
		Description: "Lightweight Terminal Client",
		Icon:        icon,
		Services: []application.Service{
			application.NewService(app),
			application.NewService(NewAIBindings(app)),
			application.NewService(NewAIProviderBindings(app.configManager)),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Windows: application.WindowsOptions{
			// 固定 WebView2 用户数据根目录（apppaths.DataRoot，含旧目录迁移），避免便携包改名后
			// 按 exe 名多出 LumeTerm-x.y.z-portable.exe/EBWebView。引擎会在其下自建 EBWebView，与 config 同级。
			WebviewUserDataPath:   platformruntime.WebviewUserDataPath(),
			AdditionalBrowserArgs: platformruntime.WebviewGPUArgs(gpuDisabled),
		},
		OnShutdown: func() {
			log.Println("[Quit] OnShutdown begin")
			app.shutdown()
			platformruntime.StopSingletonServer()
			mcpbridge.StopServer(newMCPHost(app))
			cleanupTray()
			log.Println("[Quit] OnShutdown done")
		},
	})

	// 托盘改用 wails 内置 SystemTray（替代 energye/systray，见 setupSystray 注释）：
	// New 会被挂起（runOrDeferToAppRun），事件循环启动后自动 Run。
	setupSystray(app, wailsApp)

	// 根据屏幕分辨率自适应窗口大小（Windows 上按屏幕 90% 收缩，其它平台原样返回）
	width, height := platformruntime.AdjustWindowSize(1440, 900)

	_, devtools := os.LookupEnv("LUMIN_OPEN_DEVTOOLS")

	mainWindow := wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:                   "main",
		Title:                  "LumeTerm",
		Width:                  width,
		Height:                 height,
		Frameless:              true,
		EnableFileDrop:         true,
		BackgroundType:         application.BackgroundTypeSolid,
		BackgroundColour:       application.NewRGBA(8, 12, 20, 255), // #080c14
		OpenInspectorOnStartup: devtools,
		DevToolsEnabled:        devtools,
		Mac: application.MacWindow{
			// 等价 v2 mac.TitleBarHiddenInset()：透明标题栏 + 隐藏标题 + 内容满窗
			TitleBar: application.MacTitleBar{
				AppearsTransparent: true,
				HideTitle:          true,
				FullSizeContent:    true,
			},
			Appearance: application.DefaultAppearance,
		},
		Windows: application.WindowsWindow{
			Theme: application.Dark,
		},
	})

	// 文件拖放（v3 机制）：拖放落到 data-file-drop-target 元素后由 WebView 转给 Go 的
	// WindowFilesDropped 窗口事件。这里把文件路径转发回前端 "wails:file-drop" 事件，
	// 配合前端 wailsjs/runtime 兼容层复刻 v2 的 OnFileDrop(x, y, paths) 语义。
	mainWindow.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		files := e.Context().DroppedFiles()
		x, y := 0, 0
		if details := e.Context().DropTargetDetails(); details != nil {
			x, y = details.X, details.Y
		}
		wailsApp.Event.Emit("wails:file-drop", x, y, files)
	})

	// 拦截窗口关闭（等价 v2 OnBeforeClose）：弹前端对话框让用户选择退出 / 系统托盘 / 取消。
	// v3 机制：Hook 先于内部强制关闭监听器执行，Cancel 后本次 WM_CLOSE 被吞掉；
	// 用户确认退出（DoQuit → app.Quit）时不 Cancel，走内部监听器正常关闭。
	mainWindow.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if app.quitting.Load() {
			return // 用户确认退出，放行
		}
		app.closeAck.Store(false) // 重置，等待本次前端响应
		wailsApp.Event.Emit("close-request")
		// 超时兜底：仅当前端 5 秒内无响应（崩溃/JS 异常）时强制退出；
		// 前端选 tray/cancel 会调 AckClose 置位 closeAck，跳过强制退出
		go func() {
			time.Sleep(5 * time.Second)
			if !app.quitting.Load() && !app.closeAck.Load() {
				// 前端无响应时也必须复用统一退出清理，先断开 SSH 再退出。
				log.Println("[Quit] 5s fallback fired (frontend did not ack close-request)")
				app.DoQuit()
			}
		}()
		e.Cancel()
	})

	err := wailsApp.Run()
	log.Printf("[Quit] wailsApp.Run() returned, err=%v", err)
	// 最后一行文件日志：下一站 main 返回 → runtime.exit(0) → ExitProcess。
	// 此行之后若静默僵死（无 fatal dump、无退出），即崩溃点在进程终止 syscall 内部
	// —— 退出竞态的最后一环（wails#6375 的 dump 实锤位置），应用层已无事可做。
	log.Println("[Quit] main() about to return, next: runtime.exit")
	// 退出后关闭日志文件句柄，避免残留
	closeLogs()

	if err != nil {
		println("Error:", err.Error())
	}
}
