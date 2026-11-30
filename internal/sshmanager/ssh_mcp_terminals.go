package sshmanager

import (
	"fmt"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// SessionRuntimeStatus 是单个终端的运行状态快照。
type SessionRuntimeStatus struct {
	Cwd         string
	Busy        bool
	PromptReady bool
}

// SnapshotSessionRuntimeStatus 在锁内拷贝各终端的运行状态,供 MCP 工具展示。
// ponytail: Busy 沿用 RemoteHistoryActive && !PromptReady 的既有启发式,只有 bash
// 的 history hook 会维护 PromptReady;zsh/sh 等恒为 false。升级路径:基于输出静默
// 时间或 shell 集成注入做通用忙闲检测。
func (m *SSHManager) SnapshotSessionRuntimeStatus() map[string]SessionRuntimeStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make(map[string]SessionRuntimeStatus, len(m.sessions))
	for sessionID, sessionData := range m.sessions {
		if sessionData == nil {
			continue
		}
		cwd := strings.TrimSpace(sessionData.CurrentCwd)
		if cwd == "" {
			cwd = strings.TrimSpace(sessionData.TerminalInitPath)
		}
		result[sessionID] = SessionRuntimeStatus{
			Cwd:         cwd,
			Busy:        sessionData.RemoteHistoryActive && !sessionData.PromptReady,
			PromptReady: sessionData.PromptReady,
		}
	}
	return result
}

// MCPTerminalCreationOutcome 描述一次 MCP 新建终端的结果。
type MCPTerminalCreationOutcome struct {
	ParentSessionID string
	TerminalID      string
	ConnKey         string
}

// CreateTerminalForMCP 在同一 SSH 连接上新建终端,并通知前端收编为可见标签页。
// 仅支持 SSH 远程终端;本地/串口终端返回明确错误。
func (m *SSHManager) CreateTerminalForMCP(sessionID string, title string) (MCPTerminalCreationOutcome, error) {
	trimmedSessionID := strings.TrimSpace(sessionID)
	if trimmedSessionID == "" {
		return MCPTerminalCreationOutcome{}, fmt.Errorf("缺少会话 id")
	}

	m.mu.RLock()
	sessionData, ok := m.sessions[trimmedSessionID]
	if !ok || sessionData == nil {
		m.mu.RUnlock()
		return MCPTerminalCreationOutcome{}, fmt.Errorf("会话不存在或已断开，请先调用 list_connected_sessions 获取有效 session_id")
	}
	if sessionData.IsLocal || sessionData.IsSerial {
		m.mu.RUnlock()
		return MCPTerminalCreationOutcome{}, fmt.Errorf("本地终端或串口终端暂不支持由 MCP 新建标签页")
	}
	connKey := sessionData.ConnKey
	rootSessionID := trimmedSessionID
	// 沿 GroupSessionId 回溯到仍存活的根终端,保证前端能按会话 id 收编标签页。
	for depth := 0; depth < 8; depth++ {
		current, exists := m.sessions[rootSessionID]
		if !exists || current == nil || current.GroupSessionId == "" || current.GroupSessionId == rootSessionID {
			break
		}
		nextID := current.GroupSessionId
		if next, nextExists := m.sessions[nextID]; !nextExists || next == nil {
			break
		}
		rootSessionID = nextID
	}
	m.mu.RUnlock()

	newTerminalID, err := m.OpenTerminal(rootSessionID)
	if err != nil {
		return MCPTerminalCreationOutcome{}, err
	}
	if m.ctx != nil {
		runtime.EventsEmit(m.ctx, "ssh-mcp-terminal-created", map[string]interface{}{
			"sessionId":  rootSessionID,
			"terminalId": newTerminalID,
			"label":      strings.TrimSpace(title),
			"connKey":    connKey,
		})
	}
	return MCPTerminalCreationOutcome{
		ParentSessionID: rootSessionID,
		TerminalID:      newTerminalID,
		ConnKey:         connKey,
	}, nil
}
