//go:build windows

package platformruntime

import (
	"path/filepath"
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

func TestParseWebView2Version(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want [4]int
		ok   bool
	}{
		{name: "full", in: "159.0.4402.78", want: [4]int{159, 0, 4402, 78}, ok: true},
		{name: "short", in: "86.0.616", want: [4]int{86, 0, 616, 0}, ok: true},
		{name: "channel suffix", in: "159.0.4402.78 beta", want: [4]int{159, 0, 4402, 78}, ok: true},
		{name: "not a version", in: "Application"},
		{name: "too many parts", in: "1.2.3.4.5"},
		{name: "negative", in: "1.-2.3.4", want: [4]int{1, -2, 3, 4}, ok: true},
		{name: "out of int32", in: "9999999999.0.0.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseWebView2Version(tt.in)
			if ok != tt.ok || (ok && got != tt.want) {
				t.Fatalf("parseWebView2Version(%q) = %v, %v，期望 %v, %v", tt.in, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestWebView2VersionAtLeast(t *testing.T) {
	min, _ := parseWebView2Version(webview2MinVersion)
	tests := []struct {
		in   string
		want bool
	}{
		{in: "86.0.616.0", want: true},
		{in: "159.0.4402.78", want: true},
		{in: "86.0.615.99", want: false},
		{in: "85.0.0.0", want: false},
	}
	for _, tt := range tests {
		v, ok := parseWebView2Version(tt.in)
		if !ok {
			t.Fatalf("parseWebView2Version(%q) 失败", tt.in)
		}
		if got := webView2VersionAtLeast(v, min); got != tt.want {
			t.Fatalf("webView2VersionAtLeast(%q) = %v，期望 %v", tt.in, got, tt.want)
		}
	}
}

func TestWebview2DLLPath(t *testing.T) {
	dir := t.TempDir()
	got := webview2DLLPath(dir, "x64")
	want := filepath.Join(dir, "EBWebView", "x64", "EmbeddedBrowserWebView.dll")
	if got != want {
		t.Fatalf("webview2DLLPath = %q，期望 %q", got, want)
	}
}
