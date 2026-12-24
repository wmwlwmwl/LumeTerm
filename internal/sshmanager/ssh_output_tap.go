package sshmanager

import (
	"strings"
	"sync"
)

type terminalEndMarker struct {
	mu            sync.Mutex
	text          string
	tail          string
	pendingPrefix int
	done          chan struct{}
	// 收尾数据仅在 done 关闭后读取。
	exitCode   *int
	lastOutput []byte
}

func terminalEndMarkerSeen(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (marker *terminalEndMarker) capture(channel chan<- []byte, payload []byte, stderr bool) {
	marker.mu.Lock()
	defer marker.mu.Unlock()
	if terminalEndMarkerSeen(marker.done) {
		return
	}
	// 主输出的结束标记不能被丢包缓冲区或独立的 stderr 流打断。
	if marker.text != "" && !stderr {
		const exitCodeLookbehind = 64
		text := marker.tail + string(payload)
		from := len(marker.tail) - marker.pendingPrefix
		if index := strings.Index(text, marker.text); index >= 0 {
			previous := text[max(0, index-exitCodeLookbehind):index]
			if exitIndex := strings.LastIndex(previous, "[LumeTerm_EXIT_CODE_"); exitIndex >= 0 {
				if code, ok := extractInteractiveExitCode(previous[exitIndex:]); ok {
					marker.exitCode = &code
				}
			}
			marker.lastOutput = []byte(text[from:index])
			marker.tail, marker.pendingPrefix = "", 0
			close(marker.done)
			return
		}
		// 先不入队可能属于结束标记的 stdout 后缀，避免与 stderr 混合后无法剥离。
		out := text[from:]
		suffix := out[max(0, len(out)-len(marker.text)+1):]
		marker.pendingPrefix = 0
		if start := strings.LastIndexByte(suffix, '['); start >= 0 && strings.HasPrefix(marker.text, suffix[start:]) {
			marker.pendingPrefix = len(suffix) - start
		}
		if from == len(marker.tail) {
			payload = payload[:len(payload)-marker.pendingPrefix]
		} else {
			payload = []byte(out[:len(out)-marker.pendingPrefix])
		}
		marker.tail = strings.Clone(text[max(0, len(text)-len(marker.text)-exitCodeLookbehind+1):])
	}
	if len(payload) != 0 {
		select {
		case channel <- payload:
		default:
		}
	}
}

func (marker *terminalEndMarker) pendingOutput() string {
	marker.mu.Lock()
	defer marker.mu.Unlock()
	return marker.tail[len(marker.tail)-marker.pendingPrefix:]
}

func (m *SSHManager) registerSessionOutputTap(sessionID string, session *SessionData, endMarker string) (<-chan []byte, *terminalEndMarker, func()) {
	channel := make(chan []byte, 256)
	marker := &terminalEndMarker{text: endMarker, done: make(chan struct{})}
	m.mu.Lock()
	if m.sessions[sessionID] != session {
		close(channel)
	} else {
		if session.outputTaps == nil {
			session.outputTaps = make(map[chan []byte]*terminalEndMarker)
		}
		session.outputTaps[channel] = marker
	}
	m.mu.Unlock()
	return channel, marker, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, ok := session.outputTaps[channel]; ok {
			delete(session.outputTaps, channel)
			close(channel)
		}
	}
}

func (m *SSHManager) emitSessionOutput(sessionID string, session *SessionData, data []byte) bool {
	return m.emitSessionOutputStream(sessionID, session, data, false)
}

func (m *SSHManager) emitSessionOutputStream(sessionID string, session *SessionData, data []byte, stderr bool) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sessions[sessionID] != session {
		return false
	}
	if len(session.outputTaps) == 0 {
		return true
	}
	payload := append([]byte(nil), data...)
	for channel, marker := range session.outputTaps {
		marker.capture(channel, payload, stderr)
	}
	return true
}

func (session *SessionData) closeOutputTapsLocked() {
	for channel := range session.outputTaps {
		close(channel)
	}
	session.outputTaps = nil
}
