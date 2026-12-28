package wailsapp

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseExpectedSHA256(t *testing.T) {
	hash := strings.Repeat("a1", sha256.Size)
	got, err := parseExpectedSHA256([]byte(strings.ToUpper(hash) + "  LumeTerm-setup.exe\n"))
	if err != nil {
		t.Fatalf("合法 SHA256 解析失败: %v", err)
	}
	if got != hash {
		t.Fatalf("SHA256 = %q，期望 %q", got, hash)
	}

	for _, body := range []string{"", "   \n", "abc", strings.Repeat("z", sha256.Size*2)} {
		if _, err := parseExpectedSHA256([]byte(body)); err == nil {
			t.Fatalf("非法 SHA256 内容应报错: %q", body)
		}
	}
}

func TestFileMatchesSHA256(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "LumeTerm-setup.exe")
	content := []byte("downloaded update package")
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	expected := hex.EncodeToString(sum[:])

	if !fileMatchesSHA256(path, expected) {
		t.Fatal("内容匹配时应复用")
	}
	if !fileMatchesSHA256(path, strings.ToUpper(expected)) {
		t.Fatal("SHA256 比较应忽略大小写")
	}
	if fileMatchesSHA256(path, strings.Repeat("0", sha256.Size*2)) {
		t.Fatal("内容不匹配时不应复用")
	}
	if fileMatchesSHA256(filepath.Join(dir, "missing.exe"), expected) {
		t.Fatal("文件不存在时不应复用")
	}
	if fileMatchesSHA256(dir, expected) {
		t.Fatal("目录不应被当作更新包复用")
	}
}

func TestPendingUpdateState(t *testing.T) {
	app := &App{}
	if err := app.ApplyUpdate(); err == nil {
		t.Fatal("没有待应用更新时应报错")
	}

	state := &pendingUpdateState{targetPath: filepath.Join(t.TempDir(), "missing.exe")}
	app.setPendingUpdate(state)
	if got := app.takePendingUpdate(); got != state {
		t.Fatalf("取出的待应用更新 = %#v，期望 %#v", got, state)
	}
	if got := app.takePendingUpdate(); got != nil {
		t.Fatalf("待应用更新只能取一次，得到 %#v", got)
	}

	app.setPendingUpdate(state)
	if err := app.ApplyUpdate(); err == nil {
		t.Fatal("更新包不存在时应报错")
	}
	if got := app.takePendingUpdate(); got != nil {
		t.Fatalf("应用失败后不应残留待应用更新，得到 %#v", got)
	}
}

func TestFetchExpectedSHA256(t *testing.T) {
	hash := strings.Repeat("b2", sha256.Size)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/LumeTerm-setup.exe.sha256" {
			_, _ = w.Write([]byte(hash + "  LumeTerm-setup.exe\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	got, err := fetchExpectedSHA256(server.Client(), []string{
		server.URL + "/missing.exe",
		server.URL + "/LumeTerm-setup.exe",
	})
	if err != nil {
		t.Fatalf("应从后续源取到 SHA256: %v", err)
	}
	if got != hash {
		t.Fatalf("SHA256 = %q，期望 %q", got, hash)
	}

	if _, err := fetchExpectedSHA256(server.Client(), []string{server.URL + "/missing.exe"}); err == nil {
		t.Fatal("所有源都失败时应报错")
	}
}

func TestReplacePortableExecutable(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "LumeTerm.exe")
	targetPath := exePath + ".update"
	if err := os.WriteFile(exePath, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetPath, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := replacePortableExecutable(targetPath, exePath); err != nil {
		t.Fatalf("替换便携版失败: %v", err)
	}
	if got, err := os.ReadFile(exePath); err != nil || string(got) != "new" {
		t.Fatalf("替换后的程序内容 = %q, err = %v", got, err)
	}
	if _, err := os.Stat(targetPath); !os.IsNotExist(err) {
		t.Fatalf("替换后不应残留更新包: %v", err)
	}
	if got, err := os.ReadFile(exePath + oldExecutableSuffix); err != nil || string(got) != "old" {
		t.Fatalf("旧程序备份内容 = %q, err = %v", got, err)
	}
}

func TestDeferUpdate(t *testing.T) {
	app := &App{}
	if err := app.DeferUpdate(); err != nil {
		t.Fatalf("没有待应用更新时 DeferUpdate 应安全返回: %v", err)
	}

	state := &pendingUpdateState{targetPath: filepath.Join(t.TempDir(), "update.exe")}
	app.setPendingUpdate(state)
	if err := app.DeferUpdate(); err != nil {
		t.Fatalf("DeferUpdate 失败: %v", err)
	}
	app.pendingUpdateMu.Lock()
	deferred := app.applyPendingOnExit
	app.pendingUpdateMu.Unlock()
	if !deferred {
		t.Fatal("DeferUpdate 应标记退出时应用更新")
	}

	if got := app.takePendingUpdate(); got != state {
		t.Fatalf("取出的待应用更新 = %#v，期望 %#v", got, state)
	}
	app.pendingUpdateMu.Lock()
	deferred = app.applyPendingOnExit
	app.pendingUpdateMu.Unlock()
	if deferred {
		t.Fatal("取出待应用更新后应清除退出时应用标记")
	}
}

func TestApplyPendingUpdateOnExit(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "LumeTerm.exe")
	targetPath := exePath + ".update"
	if err := os.WriteFile(exePath, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetPath, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}

	app := &App{}
	app.setPendingUpdate(&pendingUpdateState{targetPath: targetPath, exePath: exePath})
	if err := app.DeferUpdate(); err != nil {
		t.Fatal(err)
	}
	app.applyPendingUpdateOnExit()

	if got, err := os.ReadFile(exePath); err != nil || string(got) != "new" {
		t.Fatalf("退出时替换后的程序内容 = %q, err = %v", got, err)
	}
	if got := app.takePendingUpdate(); got != nil {
		t.Fatalf("退出应用更新后不应残留待应用更新: %#v", got)
	}

	// 已替换的 Windows 便携版在退出时不应再次替换或启动安装器。
	app.setPendingUpdate(&pendingUpdateState{targetPath: filepath.Join(dir, "missing"), exePath: exePath, portableReplaced: true})
	if err := app.DeferUpdate(); err != nil {
		t.Fatal(err)
	}
	app.applyPendingUpdateOnExit()
	if got := app.takePendingUpdate(); got != nil {
		t.Fatalf("已替换的便携版退出后不应残留待应用更新: %#v", got)
	}
}
