package sshmanager

import (
	"strings"
	"sync"
)

type terminalEndMarker struct {
	mu         sync.Mutex
	text       string
	tail       string
	queuedTail int
	done       chan struct{}
	// 收尾数据仅在 done 关闭后读取。
	exitCode   *int
	lastOutput []byte
	split      int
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
		if index := strings.Index(text, marker.text); index >= 0 {
			previous := text[max(0, index-exitCodeLookbehind):index]
			if exitIndex := strings.LastIndex(previous, "[LumeTerm_EXIT_CODE_"); exitIndex >= 0 {
				if code, ok := extractInteractiveExitCode(previous[exitIndex:]); ok {
					marker.exitCode = &code
				}
			}
			if offset := index - len(marker.tail); offset > 0 {
				marker.lastOutput = payload[:offset]
			} else if -offset <= marker.queuedTail {
				marker.split = -offset
			}
			marker.tail = ""
			close(marker.done)
			return
		}
		marker.tail = strings.Clone(text[max(0, len(text)-len(marker.text)-exitCodeLookbehind+1):])
	}
	select {
	case channel <- payload:
		if !stderr {
			marker.queuedTail = min(len(marker.tail), marker.queuedTail+len(payload))
		}
	default:
		if !stderr {
			marker.queuedTail = 0
		}
	}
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
