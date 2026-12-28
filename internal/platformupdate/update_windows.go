//go:build windows

package platformupdate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// LaunchInstaller 启动安装向导
func LaunchInstaller(targetPath string) error {
	cmd := exec.Command("cmd.exe", "/C", "start", "", targetPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start setup: %w", err)
	}
	return nil
}

// Restart 重启应用（使用 start 命令确保完全脱离父进程）
func Restart(exePath string) error {
	cmd := exec.Command("cmd.exe", "/C", "start", "", exePath)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to restart application: %w", err)
	}
	return nil
}

func quoteBatchArg(value string) string {
	replacer := strings.NewReplacer(
		"^", "^^",
		"%", "%%",
		"&", "^&",
		"|", "^|",
		"<", "^<",
		">", "^>",
		"\"", "^\"",
	)
	return replacer.Replace(value)
}

// ApplyElevated 通过临时批处理提权替换便携版（只替换，不重启）。
func ApplyElevated(targetPath, exePath string) error {
	targetArg := quoteBatchArg(targetPath)
	exeArg := quoteBatchArg(exePath)
	oldArg := quoteBatchArg(exePath + ".old")
	script := fmt.Sprintf(`@echo off
del /F /Q "%s" >NUL 2>NUL
move /Y "%s" "%s" >NUL
if errorlevel 1 exit /b 1
move /Y "%s" "%s" >NUL
if errorlevel 1 (
    move /Y "%s" "%s" >NUL
    exit /b 1
)`, oldArg, exeArg, oldArg, targetArg, exeArg, oldArg, exeArg)

	scriptPath := filepath.Join(os.TempDir(), "lumeterm-update.bat")
	if err := os.WriteFile(scriptPath, []byte(script), 0644); err != nil {
		return fmt.Errorf("failed to create updater script: %w", err)
	}
	defer os.Remove(scriptPath)

	psScript := fmt.Sprintf(
		`$p = Start-Process -FilePath 'cmd.exe' -ArgumentList '/C', '"%s"' -Verb RunAs -Wait -PassThru -WindowStyle Hidden; exit $p.ExitCode`,
		strings.ReplaceAll(scriptPath, "'", "''"),
	)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", psScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to apply elevated update: %w", err)
	}
	return nil
}

// ponytail: Windows 平台 stubs — Linux 专属的更新路径不会走到
func InstallDeb(_ string) error    { return nil }
func InstallRPM(_ string) error    { return nil }
func InstallDMG(_, _ string) error { return nil }
