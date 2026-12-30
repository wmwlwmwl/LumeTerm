package wailsapp

import (
	"crypto/rand"
	"fmt"
	"log"
	"path/filepath"
	"strings"
)

// AcceptHostKeyChange 用户确认主机密钥变更
// action: 0=取消, 1=仅本次接受, 2=接受并保存
func (a *App) AcceptHostKeyChange(sessionId string, action int) error {
	return a.sshManager.AcceptHostKeyChange(sessionId, action)
}

// OpenTerminal 在当前服务器连接上打开新的终端标签页
func (a *App) OpenTerminal(sessionId string) (string, error) {
	existing, ok := a.sshManager.GetSession(sessionId)
	if !ok {
		return "", fmt.Errorf("session not found")
	}

	if existing.IsLocal {
		randomId := make([]byte, 8)
		if _, err := rand.Read(randomId); err != nil {
			return "", fmt.Errorf("生成 session ID 失败: %w", err)
		}
		newId := fmt.Sprintf("term_%x", randomId)

		err := a.sshManager.ConnectLocal(newId, filepath.Base(existing.ShellPath), existing.ShellPath, "")
		if err != nil {
			return "", err
		}
		return newId, nil
	}

	newTermId, err := a.sshManager.OpenTerminal(sessionId)
	if err != nil {
		log.Printf("[OpenTerminal] 打开新终端失败 sessionId=%s err=%v", sessionId, err)
	}
	return newTermId, err
}

// OpenTerminalWithID 在当前服务器连接上以指定 id 打开终端。
// 断线重连沿用旧 id，前端终端实例不重建，滚动历史与分屏布局得以保留。
func (a *App) OpenTerminalWithID(sessionId, terminalId string) (string, error) {
	existing, ok := a.sshManager.GetSession(sessionId)
	if !ok {
		return "", fmt.Errorf("session not found")
	}
	if existing.IsLocal {
		return a.OpenTerminal(sessionId)
	}
	newTermId, err := a.sshManager.OpenTerminalWithID(sessionId, terminalId)
	if err != nil {
		log.Printf("[OpenTerminal] 复用 id 打开终端失败 sessionId=%s terminalId=%s err=%v", sessionId, terminalId, err)
	}
	return newTermId, err
}

// WriteTerminal sends input to the SSH PTY (fallback, primary path is WebSocket)
func (a *App) WriteTerminal(sessionId string, data string) {
	a.sshManager.WriteBytes(sessionId, []byte(data))
}

// ResizeTerminal resizes the SSH PTY
func (a *App) ResizeTerminal(sessionId string, cols, rows int) {
	a.sshManager.Resize(sessionId, cols, rows)
}

// GetLocalShells lists detected shells on the local system.
func (a *App) GetLocalShells() ([]string, error) {
	return a.sshManager.GetLocalShells()
}

// ListSerialPorts returns the list of available serial port names.
func (a *App) ListSerialPorts() ([]string, error) {
	return a.sshManager.ListSerialPorts()
}

// ConnectLocal spawns a local command process and pipes it to the WebSocket path.
func (a *App) ConnectLocal(sessionId string, name string, shellPath string, cwd string) error {
	if strings.TrimSpace(sessionId) == "" || strings.TrimSpace(shellPath) == "" {
		return fmt.Errorf("sessionId and shellPath are required")
	}
	if a == nil || a.sshManager == nil {
		return fmt.Errorf("SSH service unavailable")
	}
	return a.sshManager.ConnectLocal(sessionId, name, shellPath, cwd)
}

// ConnectSerial connects to a local serial port and pipes it to the WebSocket path.
func (a *App) ConnectSerial(sessionId string, name string, portName string, baudRate int, dataBits int, stopBits float64, parity string) error {
	if err := validateSerialConfig(sessionId, portName, baudRate, dataBits, stopBits, parity); err != nil {
		return err
	}
	if a == nil || a.sshManager == nil {
		return fmt.Errorf("SSH service unavailable")
	}
	return a.sshManager.ConnectSerial(sessionId, name, portName, baudRate, dataBits, stopBits, parity)
}

func validateSerialConfig(sessionID, portName string, baudRate, dataBits int, stopBits float64, parity string) error {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(portName) == "" {
		return fmt.Errorf("sessionId and portName are required")
	}
	if baudRate <= 0 {
		return fmt.Errorf("baudRate must be positive")
	}
	if dataBits < 5 || dataBits > 8 {
		return fmt.Errorf("dataBits must be between 5 and 8")
	}
	if stopBits != 1 && stopBits != 1.5 && stopBits != 2 {
		return fmt.Errorf("stopBits must be 1, 1.5, or 2")
	}
	switch strings.ToLower(strings.TrimSpace(parity)) {
	case "none", "odd", "even", "mark", "space":
		return nil
	default:
		return fmt.Errorf("unsupported parity %q", parity)
	}
}

// SystemInfo retrieves basic system probe info
func (a *App) SystemInfo(sessionId string) (map[string]interface{}, error) {
	return a.sshManager.GetSystemInfo(sessionId)
}

// SystemInfoLite retrieves CPU, memory, disk, network, and uptime metrics for the big-screen view.
func (a *App) SystemInfoLite(sessionId string) (map[string]interface{}, error) {
	return a.sshManager.GetSystemInfoLite(sessionId)
}

// NetworkInfo retrieves full network probe info including connection details.
func (a *App) NetworkInfo(sessionId string) (map[string]interface{}, error) {
	return a.sshManager.GetNetworkInfo(sessionId)
}

// GetServerStaticInfo retrieves static server info (OS/timezone/hostname/CPU model)
func (a *App) GetServerStaticInfo(sessionId string) (map[string]interface{}, error) {
	return a.sshManager.GetServerStaticInfo(sessionId)
}

// GetFullProcessList retrieves all process list from the remote server
func (a *App) GetFullProcessList(sessionId string) ([]map[string]interface{}, error) {
	return a.sshManager.GetFullProcessList(sessionId)
}

// KillProcess kills a process by PID on the remote server
func (a *App) KillProcess(sessionId string, pid string) error {
	return a.sshManager.KillProcess(sessionId, pid)
}

// GetProcessEnv returns environment variables of a remote process
func (a *App) GetProcessEnv(sessionId string, pid string) ([]string, error) {
	return a.sshManager.GetProcessEnv(sessionId, pid)
}

// GetTerminalCwd retrieves current working directory of the shell
func (a *App) GetTerminalCwd(sessionId string) (string, error) {
	return a.sshManager.GetTerminalCwd(sessionId)
}

// GetSSHChannelUsage 返回当前会话占用的 SSH 通道数量明细
func (a *App) GetSSHChannelUsage(sessionId string) map[string]interface{} {
	return a.sshManager.GetSSHChannelUsage(sessionId)
}
