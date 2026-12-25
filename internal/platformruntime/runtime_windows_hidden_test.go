//go:build windows

package platformruntime

import (
	"sync"
	"syscall"
	"testing"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

func wailsClassWndProc(hwnd w32.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	return w32.DefWindowProc(hwnd, msg, wParam, lParam)
}

var (
	wailsClassProcOnce sync.Once
	wailsClassProc     = syscall.NewCallback(wailsClassWndProc)
	wailsClassErr      error
)

// ensureWailsWindowClass 注册 wails v3 默认窗口类 WailsWebviewWindow（只注册一次）。
func ensureWailsWindowClass(t *testing.T) *uint16 {
	t.Helper()
	className := w32.MustStringToUTF16Ptr(wailsFormClass)
	wailsClassProcOnce.Do(func() {
		wc := w32.WNDCLASSEX{
			Size:      uint32(unsafe.Sizeof(w32.WNDCLASSEX{})),
			WndProc:   wailsClassProc,
			Instance:  w32.GetModuleHandle(""),
			ClassName: className,
		}
		if w32.RegisterClassEx(&wc) == 0 {
			// 1410 = ERROR_CLASS_ALREADY_EXISTS：同一进程内重复注册同名窗口类，可忽略
			const errorClassAlreadyExists syscall.Errno = 1410
			if err := syscall.GetLastError(); err != errorClassAlreadyExists {
				wailsClassErr = err
			}
		}
	})
	if wailsClassErr != nil {
		t.Fatalf("RegisterClassEx(%s) 失败: %v", wailsFormClass, wailsClassErr)
	}
	return className
}

// TestFindMainWindowCandidatesExcludesWailsHiddenWindow 回归测试：
// wails v3 的隐藏主线程消息窗（顶层、类名 WailsWebviewWindow、标题
// "__wails_hidden_mainthread"、样式 WS_DISABLED）不能被当成本进程主窗候选，
// 否则托盘「显示主窗口」会对它 ShowWindowAsync(SW_RESTORE)，把它显示成
// 一个空白窗口挂在 Alt+Tab / 任务栏里。
func TestFindMainWindowCandidatesExcludesWailsHiddenWindow(t *testing.T) {
	className := ensureWailsWindowClass(t)
	module := w32.GetModuleHandle("")

	hidden := w32.CreateWindowEx(
		0, className,
		w32.MustStringToUTF16Ptr("__wails_hidden_mainthread"),
		w32.WS_DISABLED,
		w32.CW_USEDEFAULT, w32.CW_USEDEFAULT, 0, 0,
		0, 0, module, nil)
	if hidden == 0 {
		t.Fatalf("创建隐藏辅助窗失败: %v", syscall.GetLastError())
	}
	defer w32.DestroyWindow(hidden)

	// 真正的主窗：同窗口类，普通顶层窗样式（无 WS_DISABLED），初始隐藏模拟托盘隐藏态。
	mainWin := w32.CreateWindowEx(
		0, className,
		w32.MustStringToUTF16Ptr(mainWindowTitle),
		w32.WS_OVERLAPPEDWINDOW,
		w32.CW_USEDEFAULT, w32.CW_USEDEFAULT, 200, 200,
		0, 0, module, nil)
	if mainWin == 0 {
		t.Fatalf("创建主窗失败: %v", syscall.GetLastError())
	}
	defer w32.DestroyWindow(mainWin)

	if !isWailsHelperWindow(syscall.Handle(hidden)) {
		t.Fatalf("隐藏辅助窗应判定为 wails helper window")
	}
	if isWailsHelperWindow(syscall.Handle(mainWin)) {
		t.Fatalf("真正主窗不应判定为 wails helper window")
	}

	pid, _, _ := procGetCurrentProcessId.Call()
	cands := findMainWindowCandidates(uint32(pid))

	var gotMain, gotHidden bool
	for _, h := range cands {
		if h == syscall.Handle(hidden) {
			gotHidden = true
		}
		if h == syscall.Handle(mainWin) {
			gotMain = true
		}
	}
	if gotHidden {
		t.Fatalf("隐藏主线程窗不应出现在主窗候选中: cands=%v hidden=%v", cands, hidden)
	}
	if !gotMain {
		t.Fatalf("真正主窗应出现在主窗候选中: cands=%v main=%v", cands, mainWin)
	}
}
