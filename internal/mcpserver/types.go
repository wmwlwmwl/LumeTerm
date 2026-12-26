package mcpserver

import "context"

type SessionDescriptor struct {
	SessionID      string
	GroupSessionID string
	ConnectionRef  string
	ConnectionID   string
	// Address 是 user@host:port 形式的服务器地址，用于区分同名服务器。
	Address       string
	Tags          []string
	SFTPAvailable bool
	// IsLatestTerminal 表示该会话是其所在服务器上最新打开且仍存活的终端。
	IsLatestTerminal bool
	// Cwd 是该终端当前工作目录（尽力而为，可能为空）。
	Cwd string
	// Busy 表示终端疑似仍在执行命令。当前仅 bash 的 history hook 能准确维护，
	// 其余 shell 恒为 false。
	Busy bool
	// PromptReady 表示终端已回到可接受命令的提示符。
	PromptReady bool
}

type ConnectedSession struct {
	SessionID      string `json:"session_id"`
	GroupSessionID string `json:"group_session_id,omitempty"`
	ConnectionRef  string `json:"connection_ref"`
	ConnectionID   string `json:"connection_id,omitempty"`
	// Address 是 user@host:port 形式的服务器地址，用于区分同名服务器。
	Address         string   `json:"address,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	SFTPAvailable   bool     `json:"sftp_available"`
	IsChildTerminal bool     `json:"is_child_terminal"`
	// IsLatestTerminal 表示该终端是同服务器上最新打开的，外部 AI 应优先使用。
	IsLatestTerminal bool `json:"is_latest_terminal"`
}

type SessionProvider interface {
	ListConnectedSessions() ([]SessionDescriptor, error)
}

// StaleSessionGroupResolver 由宿主实现：把已关闭终端的失效 session_id 映射回
// 其所属连接分组(connKey),用于「终端跟随最新」的兜底解析。未记录的 id 必须
// 返回 false,避免任意未知 id 被路由到无关连接。
type StaleSessionGroupResolver interface {
	StaleSessionConnKey(sessionID string) (string, bool)
}

// DisconnectedSessionInfo 描述一个已断开且可一键重连的会话,用于向 AI 返回可操作的错误信息。
type DisconnectedSessionInfo struct {
	// SessionID 是父会话 id,重连时复用。
	SessionID string
	ConnKey   string
	Reason    string
	ClosedAt  string
}

// DisconnectTracker 查询会话是否处于「已断开且可重连」状态。由宿主(sshmanager)实现。
type DisconnectTracker interface {
	LookupDisconnectedSession(sessionID string) (DisconnectedSessionInfo, bool)
}

// ReconnectResult reconnect_server 工具的返回结果。
type ReconnectResult struct {
	SessionID string `json:"session_id"`
	ConnKey   string `json:"conn_key,omitempty"`
	// OldToNew 是旧终端 id → 新终端 id 的映射;父会话 id 重连后保持不变。
	OldToNew         map[string]string `json:"old_to_new,omitempty"`
	TerminalCount    int               `json:"terminal_count"`
	AlreadyConnected bool              `json:"already_connected"`
	// FailedTerminals 重连后未能重新打开的旧子终端 id,调用方应提示用户这些终端已失效。
	FailedTerminals []string `json:"failed_terminals,omitempty"`
}

// ReconnectProvider 由宿主实现:按断连记录重连会话(复用原父会话 id,重开子终端)。
type ReconnectProvider interface {
	ReconnectDisconnectedSession(sessionID string) (ReconnectResult, error)
}

// TerminalInfo 是 list_terminals 返回的单个终端信息。
type TerminalInfo struct {
	// TerminalID 是终端的稳定标识,可直接传给 execute_command 的 terminal_id。
	TerminalID string `json:"terminal_id"`
	// SessionID 是终端所属的父会话 id;根终端则等于 TerminalID。
	SessionID        string `json:"session_id"`
	ConnectionRef    string `json:"connection_ref"`
	ConnectionID     string `json:"connection_id,omitempty"`
	Address          string `json:"address,omitempty"`
	ServerName       string `json:"server_name,omitempty"`
	Title            string `json:"title,omitempty"`
	Cwd              string `json:"cwd,omitempty"`
	Busy             bool   `json:"busy"`
	PromptReady      bool   `json:"prompt_ready"`
	IsLatestTerminal bool   `json:"is_latest_terminal"`
}

// CreateTerminalResult 是 create_terminal 工具的返回结果。
type CreateTerminalResult struct {
	// SessionID 是新建终端所属的父会话 id(根终端 id)。
	SessionID     string `json:"session_id"`
	TerminalID    string `json:"terminal_id"`
	ConnectionRef string `json:"connection_ref,omitempty"`
	Title         string `json:"title,omitempty"`
}

// TerminalProvider 由宿主实现:在同一 SSH 连接上新建一个终端标签页。
type TerminalProvider interface {
	CreateTerminal(ctx context.Context, sessionID string, title string) (CreateTerminalResult, error)
}
