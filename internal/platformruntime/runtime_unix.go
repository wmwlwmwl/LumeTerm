//go:build linux || darwin

package platformruntime

import (
	"os"
	"sync"
	"syscall"
)

// AcquireMainLivenessLock 获取主进程存活锁。
func AcquireMainLivenessLock(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Truncate(0); err == nil {
		_, _ = file.Write([]byte("1"))
		_, _ = file.Seek(0, 0)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
			_ = file.Close()
		})
	}, nil
}

// ForceShowWindow 在 Unix 平台依赖 Wails 自身恢复窗口。
func ForceShowWindow() {}

// WndProcInterceptor 仅 Windows 使用。
func WndProcInterceptor() func(hwnd uintptr, msg uint32, wParam, lParam uintptr) (uintptr, bool) {
	return nil
}

// EnsureWebView2Runtime 仅 Windows 需要 WebView2。
func EnsureWebView2Runtime(string) bool { return true }

// WebView2RuntimeAvailable 仅 Windows 需要 WebView2。
func WebView2RuntimeAvailable() bool { return true }
