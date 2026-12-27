package wailsapp

import (
	"os"
	"path/filepath"
	"testing"

	"lumeterm/internal/config"
)

func TestCleanupOldExecutable(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "LumeTerm.exe")
	backupPath := exePath + ".old"
	otherPath := filepath.Join(dir, "配置.old")
	for _, path := range []string{exePath, backupPath, otherPath} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}

	cleanupOldExecutable(exePath)

	if _, err := os.Lstat(backupPath); !os.IsNotExist(err) {
		t.Fatalf("更新备份未清除：%v", err)
	}
	for _, path := range []string{exePath, otherPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("不应删除 %s：%v", path, err)
		}
	}

	if err := os.Mkdir(backupPath, 0700); err != nil {
		t.Fatal(err)
	}
	cleanupOldExecutable(exePath)
	if info, err := os.Stat(backupPath); err != nil || !info.IsDir() {
		t.Fatalf("不应删除同名目录：%v", err)
	}
}

func TestShutdownRunsOnce(t *testing.T) {
	calls := 0
	app := &App{
		onBeforeQuit: func() {
			calls++
		},
	}

	app.shutdown()
	app.shutdown()

	if calls != 1 {
		t.Fatalf("退出清理回调执行次数 = %d，期望 1", calls)
	}
}

func TestLinuxUpdatePackageSuffix(t *testing.T) {
	for _, tc := range []struct {
		name, osRelease, arch, want string
	}{
		{"DEB 和 RPM 工具共存时选择 DEB", "ID=debian\n", "amd64", "-linux-amd64.deb"},
		{"DEB 和 RPM 工具共存时选择 RPM", `ID="fedora"`, "amd64", "-linux-amd64.rpm"},
		{"发行版衍生关系和架构", "ID=rocky\nID_LIKE='rhel centos fedora'\n", "arm64", "-linux-arm64.rpm"},
		{"未知发行版不选包", "ID=arch\n", "amd64", ""},
		{"包格式冲突不选包", "ID=custom\nID_LIKE=\"debian fedora\"\n", "amd64", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookPath := func(tool string) (string, error) { return tool, nil }
			if got := linuxUpdatePackageSuffix(tc.osRelease, tc.arch, lookPath); got != tc.want {
				t.Fatalf("更新包后缀 = %q，期望 %q", got, tc.want)
			}
		})
	}

	lookPath := func(tool string) (string, error) {
		if tool == "dpkg" || tool == "sudo" {
			return tool, nil
		}
		return "", os.ErrNotExist
	}
	if got := linuxUpdatePackageSuffix("ID=suse", "amd64", lookPath); got != "" {
		t.Fatalf("缺少本机安装工具时不应选包，得到 %q", got)
	}
	if got := linuxUpdatePackageSuffix("ID=debian", "amd64", lookPath); got != "-linux-amd64.deb" {
		t.Fatalf("sudo 可用时应选 DEB，得到 %q", got)
	}
	if got := linuxUpdatePackageSuffix("ID=debian", "amd64", func(tool string) (string, error) {
		if tool == "sudo" {
			return "", os.ErrNotExist
		}
		return lookPath(tool)
	}); got != "" {
		t.Fatalf("缺少提权工具时不应选包，得到 %q", got)
	}
}

func TestValidateConnectionForSave(t *testing.T) {
	valid := config.Connection{Host: "example.com", Port: 22, Username: "alice"}
	if err := validateConnectionForSave(valid); err != nil {
		t.Fatalf("valid connection rejected: %v", err)
	}
	for name, conn := range map[string]config.Connection{
		"missing host":     {Port: 22, Username: "alice"},
		"zero port":        {Host: "example.com", Username: "alice"},
		"oversized port":   {Host: "example.com", Port: 65536, Username: "alice"},
		"missing identity": {Host: "example.com", Port: 22},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateConnectionForSave(conn); err == nil {
				t.Fatal("invalid connection was accepted")
			}
		})
	}
	if err := validateConnectionForSave(config.Connection{Host: "example.com", Port: 22, CredentialID: "cred-1"}); err != nil {
		t.Fatalf("credential-backed connection rejected: %v", err)
	}
}

func TestValidateSerialConfig(t *testing.T) {
	if err := validateSerialConfig("session-1", "COM3", 115200, 8, 1, "none"); err != nil {
		t.Fatalf("valid serial config rejected: %v", err)
	}
	invalid := []struct {
		name      string
		sessionID string
		portName  string
		baudRate  int
		dataBits  int
		stopBits  float64
		parity    string
	}{
		{"missing session", "", "COM3", 9600, 8, 1, "none"},
		{"missing port", "s", "", 9600, 8, 1, "none"},
		{"bad baud", "s", "COM3", 0, 8, 1, "none"},
		{"bad data bits", "s", "COM3", 9600, 9, 1, "none"},
		{"bad stop bits", "s", "COM3", 9600, 8, 3, "none"},
		{"bad parity", "s", "COM3", 9600, 8, 1, "invalid"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateSerialConfig(tc.sessionID, tc.portName, tc.baudRate, tc.dataBits, tc.stopBits, tc.parity); err == nil {
				t.Fatal("invalid serial config was accepted")
			}
		})
	}
}

func TestShouldFallbackShow(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		restored, quitting, visible bool
		want                        bool
	}{
		{"前端未接管且窗口不可见", false, false, false, true},
		{"前端未接管但窗口已可见", false, false, true, false},
		{"前端已接管（隐藏到托盘）", true, false, false, false},
		{"退出中", false, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldFallbackShow(tc.restored, tc.quitting, tc.visible); got != tc.want {
				t.Fatalf("shouldFallbackShow(%v, %v, %v) = %v，期望 %v", tc.restored, tc.quitting, tc.visible, got, tc.want)
			}
		})
	}
}
