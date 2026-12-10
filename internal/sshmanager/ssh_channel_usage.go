package sshmanager

import (
	"strconv"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const defaultSSHMaxSessions = 10

type sshChannelUsage struct {
	Terminals   int `json:"terminals"`
	SharedSFTP  int `json:"sharedSftp"`
	UploadPool  int `json:"uploadPool"`
	Total       int `json:"total"`
	MaxSessions int `json:"maxSessions"`
}

type sshChannelUsageTracker struct {
	mu           sync.Mutex
	uploadPool   map[string]int
	maxSessions  map[string]int
	probedLimits map[string]bool
}

var globalSSHChannelUsage = &sshChannelUsageTracker{
	uploadPool:   make(map[string]int),
	maxSessions:  make(map[string]int),
	probedLimits: make(map[string]bool),
}

func (t *sshChannelUsageTracker) addUploadChannels(connKey string, delta int) {
	if connKey == "" || delta == 0 {
		return
	}
	t.mu.Lock()
	next := t.uploadPool[connKey] + delta
	if next <= 0 {
		delete(t.uploadPool, connKey)
	} else {
		t.uploadPool[connKey] = next
	}
	t.mu.Unlock()
}

func (t *sshChannelUsageTracker) uploadChannels(connKey string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.uploadPool[connKey]
}

func (t *sshChannelUsageTracker) setMaxSessions(connKey string, limit int) {
	if connKey == "" || limit <= 0 {
		return
	}
	t.mu.Lock()
	t.maxSessions[connKey] = limit
	t.mu.Unlock()
}

func (t *sshChannelUsageTracker) getMaxSessions(connKey string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if limit, ok := t.maxSessions[connKey]; ok && limit > 0 {
		return limit
	}
	return defaultSSHMaxSessions
}

func (t *sshChannelUsageTracker) markLimitProbed(connKey string) bool {
	if connKey == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.probedLimits[connKey] {
		return false
	}
	t.probedLimits[connKey] = true
	return true
}

func (t *sshChannelUsageTracker) forget(connKey string) {
	if connKey == "" {
		return
	}
	t.mu.Lock()
	delete(t.uploadPool, connKey)
	delete(t.maxSessions, connKey)
	delete(t.probedLimits, connKey)
	t.mu.Unlock()
}

func parseSSHMaxSessionsOutput(output string) int {
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lower := strings.ToLower(line)
		if !strings.HasPrefix(lower, "maxsessions") {
			continue
		}
		fields := strings.FieldsFunc(line, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '='
		})
		if len(fields) < 2 {
			continue
		}
		if parsed, err := strconv.Atoi(strings.TrimSpace(fields[len(fields)-1])); err == nil && parsed > 0 {
			return parsed
		}
	}
	return 0
}

func (m *SSHManager) collectSSHChannelUsage(connKey string) sshChannelUsage {
	usage := sshChannelUsage{}
	if connKey == "" {
		usage.MaxSessions = defaultSSHMaxSessions
		return usage
	}
	m.mu.RLock()
	usage.Terminals = len(m.connTerminals[connKey])
	if entry, ok := m.clients[connKey]; ok && entry.SFTP != nil {
		usage.SharedSFTP = 1
	}
	m.mu.RUnlock()
	usage.UploadPool = globalSSHChannelUsage.uploadChannels(connKey)
	usage.Total = usage.Terminals + usage.SharedSFTP + usage.UploadPool
	usage.MaxSessions = globalSSHChannelUsage.getMaxSessions(connKey)
	return usage
}

func (m *SSHManager) ConnKeyForSession(sessionId string) string {
	if strings.TrimSpace(sessionId) == "" {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if session, ok := m.sessions[sessionId]; ok && session != nil {
		return session.ConnKey
	}
	return ""
}

func (m *SSHManager) sessionIdsForConnKey(connKey string) []string {
	if connKey == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	terminals := m.connTerminals[connKey]
	result := make([]string, len(terminals))
	copy(result, terminals)
	return result
}

func (m *SSHManager) emitSSHChannelUsage(connKey string) {
	if m.ctx == nil || connKey == "" {
		return
	}
	usage := m.collectSSHChannelUsage(connKey)
	sessionIds := m.sessionIdsForConnKey(connKey)
	runtime.EventsEmit(m.ctx, "ssh-channel-usage", map[string]interface{}{
		"connKey":     connKey,
		"sessionIds":  sessionIds,
		"terminals":   usage.Terminals,
		"sharedSftp":  usage.SharedSFTP,
		"uploadPool":  usage.UploadPool,
		"total":       usage.Total,
		"maxSessions": usage.MaxSessions,
	})
}

// uploadChannelReserve 是给探针/其它 exec 通道预留的余量。
// 上传通道再多也不能占满全部 MaxSessions，否则系统监控、进程、网络等需要临时
// 开 exec 通道的功能会被饿死，只能等上传结束。
const uploadChannelReserve = 1

// uploadChannelConnKey 解析上传通道所属连接；终端已关闭时用最近关闭记录兜底，
// 避免上传池在终端关闭后释放额度失败、把通道预算永久占住。
func (m *SSHManager) uploadChannelConnKey(sessionId string) string {
	if connKey := m.ConnKeyForSession(sessionId); connKey != "" {
		return connKey
	}
	if connKey, ok := m.RecentClosedTerminalConnKey(sessionId); ok {
		return connKey
	}
	return ""
}

// tryReserveUploadChannel 原子地检查并预占一个上传专用 SFTP 通道额度。
// 返回 false 表示当前通道已到预留水位，上传池应等待而不是继续硬开新通道。
func (m *SSHManager) tryReserveUploadChannel(sessionId string) bool {
	connKey := m.uploadChannelConnKey(sessionId)
	if connKey == "" {
		return false
	}
	m.uploadGateMu.Lock()
	defer m.uploadGateMu.Unlock()
	usage := m.collectSSHChannelUsage(connKey)
	limit := usage.MaxSessions - uploadChannelReserve
	if limit < 1 {
		limit = 1
	}
	if usage.Total >= limit {
		return false
	}
	globalSSHChannelUsage.addUploadChannels(connKey, 1)
	m.emitSSHChannelUsage(connKey)
	return true
}

// releaseUploadChannels 归还上传通道额度（上传池关闭通道或打开失败时调用）。
func (m *SSHManager) releaseUploadChannels(sessionId string, count int) {
	if count <= 0 {
		return
	}
	connKey := m.uploadChannelConnKey(sessionId)
	if connKey == "" {
		return
	}
	m.uploadGateMu.Lock()
	globalSSHChannelUsage.addUploadChannels(connKey, -count)
	m.uploadGateMu.Unlock()
	m.emitSSHChannelUsage(connKey)
}

// ensureTerminalChannelHeadroom 在新建终端前保证仍给监控/exec 留 1 个通道。
// 只剩预留槽位时先让上传任务关闭空闲通道；仍无余量则拒绝新建终端，
// 避免「上传中新建终端」把监控挤掉。
func (m *SSHManager) ensureTerminalChannelHeadroom(sessionId string) bool {
	connKey := m.uploadChannelConnKey(sessionId)
	if connKey == "" {
		return true
	}
	usage := m.collectSSHChannelUsage(connKey)
	// 没有上传占用时不额外限制终端，避免无谓阻止用户开终端。
	if usage.UploadPool <= 0 {
		return true
	}
	limit := usage.MaxSessions - uploadChannelReserve
	if limit < 1 {
		limit = 1
	}
	need := usage.Total - (limit - 1)
	if need <= 0 {
		return true
	}
	if m.transferService != nil {
		m.transferService.ReleaseIdleUploadChannels(sessionId, need)
	}
	usage = m.collectSSHChannelUsage(connKey)
	return usage.Total < limit
}

func (m *SSHManager) probeSSHMaxSessions(connKey string) {
	if !globalSSHChannelUsage.markLimitProbed(connKey) {
		return
	}
	m.mu.RLock()
	entry, ok := m.clients[connKey]
	m.mu.RUnlock()
	if !ok || entry == nil || entry.Client == nil {
		return
	}
	command := "sshd -T 2>/dev/null | grep -i '^maxsessions' || grep -iE '^[[:space:]]*MaxSessions' /etc/ssh/sshd_config 2>/dev/null || true"
	output, err := m.executeCmdWithClient(entry.Client, command)
	if err != nil {
		return
	}
	if limit := parseSSHMaxSessionsOutput(output); limit > 0 {
		globalSSHChannelUsage.setMaxSessions(connKey, limit)
		m.emitSSHChannelUsage(connKey)
	}
}

func (m *SSHManager) GetSSHChannelUsage(sessionId string) map[string]interface{} {
	usage := m.collectSSHChannelUsage(m.ConnKeyForSession(sessionId))
	return map[string]interface{}{
		"terminals":   usage.Terminals,
		"sharedSftp":  usage.SharedSFTP,
		"uploadPool":  usage.UploadPool,
		"total":       usage.Total,
		"maxSessions": usage.MaxSessions,
	}
}
