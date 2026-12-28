//go:build windows

package platformruntime

import (
	"errors"
	"syscall"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

func TestPickBestCandidate(t *testing.T) {
	tests := []struct {
		name       string
		candidates []windowCandidate
		want       syscall.Handle
	}{
		{name: "empty"},
		{
			name: "visible beats earlier iconic",
			candidates: []windowCandidate{
				{handle: 1, visible: true, iconic: true},
				{handle: 2, visible: true},
			},
			want: 2,
		},
		{
			name: "iconic beats hidden",
			candidates: []windowCandidate{
				{handle: 3},
				{handle: 4, iconic: true},
			},
			want: 4,
		},
		{
			name: "first valid fallback",
			candidates: []windowCandidate{
				{},
				{handle: 5},
				{handle: 6},
			},
			want: 5,
		},
		{
			name: "first visible wins",
			candidates: []windowCandidate{
				{handle: 7, visible: true},
				{handle: 8, visible: true},
			},
			want: 7,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickBestCandidate(tt.candidates); got != tt.want {
				t.Fatalf("候选窗口 = %v，期望 %v", got, tt.want)
			}
		})
	}
}

func TestWndProcInterceptorCapturesMainWindow(t *testing.T) {
	capturedWindowsMu.Lock()
	capturedWindows = nil
	capturedWindowsMu.Unlock()
	t.Cleanup(func() {
		capturedWindowsMu.Lock()
		capturedWindows = nil
		capturedWindowsMu.Unlock()
	})

	className := w32.MustStringToUTF16Ptr("STATIC")
	module := w32.GetModuleHandle("")
	mainWin := w32.CreateWindowEx(
		0, className, w32.MustStringToUTF16Ptr("LumeTerm"),
		w32.WS_OVERLAPPEDWINDOW,
		w32.CW_USEDEFAULT, w32.CW_USEDEFAULT, 200, 200,
		0, 0, module, nil)
	if mainWin == 0 {
		t.Fatalf("创建主窗失败: %v", syscall.GetLastError())
	}
	defer w32.DestroyWindow(mainWin)

	helperWin := w32.CreateWindowEx(
		0, className, w32.MustStringToUTF16Ptr("__wails_hidden_mainthread"),
		w32.WS_DISABLED,
		w32.CW_USEDEFAULT, w32.CW_USEDEFAULT, 0, 0,
		0, 0, module, nil)
	if helperWin == 0 {
		t.Fatalf("创建辅助窗失败: %v", syscall.GetLastError())
	}
	defer w32.DestroyWindow(helperWin)

	interceptor := WndProcInterceptor()
	interceptor(uintptr(mainWin), wmNCCreate, 0, 0)
	interceptor(uintptr(helperWin), wmNCCreate, 0, 0)

	cands := snapshotCapturedWindows()
	var gotMain, gotHelper bool
	for _, h := range cands {
		if h == syscall.Handle(mainWin) {
			gotMain = true
		}
		if h == syscall.Handle(helperWin) {
			gotHelper = true
		}
	}
	if !gotMain {
		t.Fatalf("主窗应被 WndProcInterceptor 捕获: cands=%v main=%v", cands, mainWin)
	}
	if gotHelper {
		t.Fatalf("WS_DISABLED 辅助窗不应被捕获: cands=%v helper=%v", cands, helperWin)
	}
}

func TestIsWebView2UnavailableError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil"},
		{name: "missing runtime", err: errors.New("error calling Webview2Loader: no webview2 found"), want: true},
		{name: "init failed", err: errors.New(`unable to initialise WebView2 for window "LumeTerm"`), want: true},
		{name: "other error", err: errors.New("some unrelated failure")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsWebView2UnavailableError(tt.err); got != tt.want {
				t.Fatalf("IsWebView2UnavailableError(%v) = %v，期望 %v", tt.err, got, tt.want)
			}
		})
	}
}
