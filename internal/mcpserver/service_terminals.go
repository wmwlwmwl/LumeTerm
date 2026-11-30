package mcpserver

import (
	"sort"
	"strings"
)

// ListTerminals 返回所有存活终端及其运行状态,并尽力附上界面标签名。
// 与 ListConnectedSessions 不同,这里不做「终端跟随最新」的重定向。
func (s *Service) ListTerminals() ([]TerminalInfo, error) {
	if s == nil || s.sessionProvider == nil {
		return nil, ErrSessionProviderUnavailable
	}
	descriptors, err := s.sessionProvider.ListConnectedSessions()
	if err != nil {
		return nil, err
	}
	titles := terminalTitles(s.sessionProvider)
	result := make([]TerminalInfo, 0, len(descriptors))
	for _, descriptor := range descriptors {
		sessionID := descriptor.GroupSessionID
		if sessionID == "" {
			sessionID = descriptor.SessionID
		}
		serverName := ""
		if len(descriptor.Tags) > 0 {
			serverName = descriptor.Tags[0]
		}
		result = append(result, TerminalInfo{
			TerminalID:       descriptor.SessionID,
			SessionID:        sessionID,
			ConnectionRef:    descriptor.ConnectionRef,
			ConnectionID:     descriptor.ConnectionID,
			Address:          descriptor.Address,
			ServerName:       serverName,
			Title:            titles[descriptor.SessionID],
			Cwd:              descriptor.Cwd,
			Busy:             descriptor.Busy,
			PromptReady:      descriptor.PromptReady,
			IsLatestTerminal: descriptor.IsLatestTerminal,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].ConnectionRef != result[j].ConnectionRef {
			return result[i].ConnectionRef < result[j].ConnectionRef
		}
		if result[i].SessionID != result[j].SessionID {
			return result[i].SessionID < result[j].SessionID
		}
		return result[i].TerminalID < result[j].TerminalID
	})
	return result, nil
}

// terminalTitles 从前端 workspace state 提取 terminalID -> 标签名。
// 拿不到或解析失败时静默降级,不影响终端定位。
func terminalTitles(provider SessionProvider) map[string]string {
	titles := map[string]string{}
	stateProvider, ok := provider.(workPathStateProvider)
	if !ok {
		return titles
	}
	snapshot, err := parseWorkPathState(stateProvider.GetWorkspaceState())
	if err != nil {
		return titles
	}
	for _, session := range snapshot.Sessions {
		for _, terminal := range session.Terminals {
			id := strings.TrimSpace(terminal.ID)
			label := strings.TrimSpace(terminal.Label)
			if id != "" && label != "" {
				titles[id] = label
			}
		}
	}
	return titles
}
