package sshmanager

func (m *SSHManager) registerSessionOutputTap(sessionID string, session *SessionData) (<-chan []byte, func()) {
	channel := make(chan []byte, 256)
	m.mu.Lock()
	if m.sessions[sessionID] != session {
		close(channel)
	} else {
		if session.outputTaps == nil {
			session.outputTaps = make(map[chan []byte]struct{})
		}
		session.outputTaps[channel] = struct{}{}
	}
	m.mu.Unlock()
	return channel, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if _, ok := session.outputTaps[channel]; ok {
			delete(session.outputTaps, channel)
			close(channel)
		}
	}
}

func (m *SSHManager) emitSessionOutput(sessionID string, session *SessionData, data []byte) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sessions[sessionID] != session {
		return false
	}
	if len(session.outputTaps) == 0 {
		return true
	}
	payload := append([]byte(nil), data...)
	for channel := range session.outputTaps {
		select {
		case channel <- payload:
		default:
		}
	}
	return true
}

func (session *SessionData) closeOutputTapsLocked() {
	for channel := range session.outputTaps {
		close(channel)
	}
	session.outputTaps = nil
}
