package sshmanager

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"lumeterm/internal/config"
	"lumeterm/internal/localsftp"
	"lumeterm/internal/localsysinfo"
	"lumeterm/internal/terminalstream"
	"lumeterm/internal/wailsevents"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/ianaindex"
	"golang.org/x/text/transform"
)

func terminalEncodingCodec(terminalEncoding string) encoding.Encoding {
	normalized := config.NormalizeTerminalEncoding(terminalEncoding)
	if normalized == "utf-8" {
		return nil
	}
	codec, err := ianaindex.IANA.Encoding(normalized)
	if err != nil || codec == nil {
		return nil
	}
	return codec
}

func wrapTerminalOutputReader(reader io.Reader, terminalEncoding string) io.Reader {
	codec := terminalEncodingCodec(terminalEncoding)
	if reader == nil || codec == nil {
		return reader
	}
	return transform.NewReader(reader, codec.NewDecoder())
}

func decodeTerminalBytesToUTF8(data []byte, terminalEncoding string) ([]byte, error) {
	codec := terminalEncodingCodec(terminalEncoding)
	if len(data) == 0 || codec == nil {
		return data, nil
	}
	decoded, _, err := transform.Bytes(codec.NewDecoder(), data)
	if err != nil {
		return nil, err
	}
	return decoded, nil
}

func decodeTerminalText(data []byte, terminalEncoding string) string {
	decoded, err := decodeTerminalBytesToUTF8(data, terminalEncoding)
	if err != nil {
		return ""
	}
	return string(decoded)
}

func encodeTerminalInputBytes(data []byte, terminalEncoding string) ([]byte, error) {
	codec := terminalEncodingCodec(terminalEncoding)
	if len(data) == 0 || codec == nil {
		return data, nil
	}
	encoded, _, err := transform.Bytes(codec.NewEncoder(), data)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

// ponytail: 判断是否为瞬态网络错误（连接重置、EOF、超时等），这类错误可重试
func (m *SSHManager) pipeOutput(sessionId string, session *SessionData, r io.Reader, historyStream *terminalstream.CommandHistoryParser, stderr bool) {
	bufPtr := m.bufPool.Get().(*[]byte)
	defer m.bufPool.Put(bufPtr)
	buf := *bufPtr

	eventSessionId := sessionId
	if session.GroupSessionId != "" {
		eventSessionId = session.GroupSessionId
	}
	reader := wrapTerminalOutputReader(r, session.TerminalEncoding)

	for {
		n, err := reader.Read(buf)
		if n > 0 {
			var data []byte
			if historyStream != nil {
				visible, commands, cwd, promptSeen := historyStream.Process(buf[:n])
				data = visible
				if cwd != "" || promptSeen {
					shouldEmitCwd := false
					m.mu.Lock()
					if m.sessions[sessionId] != session {
						m.mu.Unlock()
						return
					}
					if cwd != "" && session.CurrentCwd != cwd {
						session.CurrentCwd = cwd
						shouldEmitCwd = true
					}
					if promptSeen && session.RemoteHistoryActive {
						session.PromptReady = true
					}
					m.mu.Unlock()
					if shouldEmitCwd {
						wailsevents.Emit("ssh-terminal-cwd-"+sessionId, cwd)
					}
				}
				for _, command := range commands {
					if command == "" {
						continue
					}
					wailsevents.Emit("ssh-command-executed", map[string]string{
						"sessionId": eventSessionId,
						"command":   command,
						"time":      time.Now().Format(time.RFC3339),
						"source":    "remote",
					})
				}
			} else {
				data = buf[:n]
			}
			if len(data) == 0 {
				if err != nil {
					return
				}
				continue
			}
			if !m.emitSessionOutputStream(sessionId, session, data, stderr) {
				return
			}
			if m.app != nil {
				m.app.WriteWsOutput(sessionId, data)
			} else {
				wailsevents.Emit("terminal-data-"+sessionId, string(data))
			}
		}
		if err != nil {
			return
		}
	}
}

// pipeLocalOutput pumps bytes from a local PTY/pipe to the frontend. For WSL
// sessions it runs the bytes through the terminalstream OSC CWD parser (which strips the OSC 733
// CWD markers emitted by the PROMPT_COMMAND hook and decodes the CWD), so the
// file manager can follow the shell's working directory. cptyHandle is the
// Windows ConPTY handle (opaque); stdoutPipe is the fallback non-ConPTY reader.
// Exactly one of them is non-nil.
func (m *SSHManager) pipeLocalOutput(sessionId string, session *SessionData, cptyHandle any, stdoutPipe io.Reader) {
	go func() {
		bufPtr := m.bufPool.Get().(*[]byte)
		defer m.bufPool.Put(bufPtr)
		buf := *bufPtr

		for {
			var n int
			var err error
			if c, ok := cptyHandle.(interface{ Read([]byte) (int, error) }); ok && c != nil {
				n, err = c.Read(buf)
			} else {
				if stdoutPipe == nil {
					return
				}
				n, err = stdoutPipe.Read(buf)
			}
			if n <= 0 {
				if err != nil {
					return
				}
				continue
			}

			var data []byte
			if oscParser := session.OSCCwdParser; oscParser != nil {
				visible, cwd, promptSeen := oscParser.Process(buf[:n])
				data = visible
				if cwd != "" || promptSeen {
					shouldEmitCwd := false
					m.mu.Lock()
					if m.sessions[sessionId] != session {
						m.mu.Unlock()
						return
					}
					if cwd != "" && session.CurrentCwd != cwd {
						session.CurrentCwd = cwd
						shouldEmitCwd = true
					}
					if promptSeen && session.RemoteHistoryActive {
						session.PromptReady = true
					}
					m.mu.Unlock()
					if shouldEmitCwd {
						wailsevents.Emit("ssh-terminal-cwd-"+sessionId, cwd)
					}
				}
			} else {
				data = make([]byte, n)
				copy(data, buf[:n])
			}

			if len(data) == 0 {
				if err != nil {
					return
				}
				continue
			}
			if !m.emitSessionOutput(sessionId, session, data) {
				return
			}
			if m.app != nil {
				m.app.WriteWsOutput(sessionId, data)
			} else {
				wailsevents.Emit("terminal-data-"+sessionId, string(data))
			}
			if err != nil {
				return
			}
		}
	}()
}

// getClientEntry 查找 session 对应的共享客户端
type terminalCwdCall struct {
	done    chan struct{}
	session *SessionData
	cwd     string
	err     error
}

// terminalCwdScript 通过 /proc 定位当前 SSH 连接对应的交互 shell 并读取 cwd。
// 只做一次 /proc/*/status 全量扫描(单 awk),避免每个进程 fork 一次 awk;
// 连接瞬间多个前端组件会并发调用 GetTerminalCwd,逐进程 fork 会把 2 核服务器打满。
const terminalCwdScript = `gp(){ [ -r "/proc/$1/status" ] || return 0; while read -r k v _; do case "$k" in PPid:) printf '%s' "$v"; return;; esac; done < "/proc/$1/status"; }
gn(){ [ -r "/proc/$1/comm" ] || return 0; IFS= read -r c < "/proc/$1/comm"; printf '%s' "$c"; }
gc(){ cat /proc/[0-9]*/status 2>/dev/null | awk -v t="$1" '/^Pid:/{p=$2} /^PPid:/{if($2==t) print p}'; }
gs(){ cat /proc/[0-9]*/status 2>/dev/null | awk -v u="$1" '
  function flush(){ if (pid != "" && ok && name ~ /^Name:[ \t]*(sh|bash|zsh|dash|ash|ksh)[ \t]*$/) print pid }
  /^Name:/ { flush(); name=$0; pid=""; ok=0 }
  /^Pid:/ { pid=$2 }
  /^Uid:/ { if ($2==u) ok=1 }
  END { flush() }
'; }
CUR_PID=$$; SSHD_PID=""
while [ -n "$CUR_PID" ] && [ "$CUR_PID" -gt 1 ]; do
  CUR_PID=$(gp "$CUR_PID")
  [ -z "$CUR_PID" ] && break
  case "$(gn "$CUR_PID")" in sshd*) SSHD_PID=$CUR_PID; break;; esac
done
SHELL_PID=""
MY_MNT=$(readlink /proc/$$/ns/mnt 2>/dev/null)
ISS(){ case "$(gn "$1")" in sh|bash|zsh|dash|ash|ksh) return 0;; esac; return 1; }
FCS(){ for child in $(gc "$1"); do [ "$child" = "$$" ] || [ "$child" = "$PPID" ] && continue; ISS "$child" || continue; PID_MNT=$(readlink /proc/$child/ns/mnt 2>/dev/null); if [ -z "$MY_MNT" ] || [ -z "$PID_MNT" ] || [ "$MY_MNT" = "$PID_MNT" ]; then echo "$child"; return; fi; done; }
if [ -n "$SSHD_PID" ]; then SHELL_PID=$(FCS "$SSHD_PID"); fi
if [ -z "$SHELL_PID" ]; then
  PORT={{PORT}}
  SSHD_PID_PORT=$(ss -ntp 2>/dev/null | grep ":$PORT " | grep -oE 'pid=[0-9]+' | cut -d= -f2 | head -n1)
  [ -z "$SSHD_PID_PORT" ] && SSHD_PID_PORT=$(netstat -ntp 2>/dev/null | grep ":$PORT " | grep -oE '[0-9]+/sshd' | cut -d/ -f1 | head -n1)
  if [ -n "$SSHD_PID_PORT" ]; then SHELL_PID=$(FCS "$SSHD_PID_PORT"); fi
fi
if [ -z "$SHELL_PID" ]; then
  MY_UID=$(id -u 2>/dev/null)
  CAND=$(gs "$MY_UID")
  for p in $CAND; do
    [ -d "/proc/$p" ] || continue
    [ "$p" = "$$" ] || [ "$p" = "$PPID" ] && continue
    PID_MNT=$(readlink /proc/$p/ns/mnt 2>/dev/null)
    if [ -z "$MY_MNT" ] || [ -z "$PID_MNT" ] || [ "$MY_MNT" = "$PID_MNT" ]; then SHELL_PID=$p; fi
  done
fi
if [ -n "$SHELL_PID" ]; then readlink /proc/$SHELL_PID/cwd 2>/dev/null || echo "/"; else echo "/"; fi`

func (m *SSHManager) GetTerminalCwd(sessionId string) (string, error) {
	m.mu.RLock()
	sessionData, ok := m.sessions[sessionId]
	if !ok {
		m.mu.RUnlock()
		return "", fmt.Errorf("session not found")
	}
	if strings.TrimSpace(sessionData.CurrentCwd) != "" {
		cwd := strings.TrimSpace(sessionData.CurrentCwd)
		m.mu.RUnlock()
		return cwd, nil
	}
	// For local sessions, query OS process tree instead of SSH.
	if sessionData.IsLocal {
		m.mu.RUnlock()
		return m.getLocalCwdForSession(sessionData)
	}
	m.mu.RUnlock()

	m.mu.Lock()
	if m.terminalCwdInFlight == nil {
		m.terminalCwdInFlight = make(map[string]*terminalCwdCall)
	}
	if call, ok := m.terminalCwdInFlight[sessionId]; ok && call.session == sessionData {
		m.mu.Unlock()
		<-call.done
		return call.cwd, call.err
	}
	call := &terminalCwdCall{done: make(chan struct{}), session: sessionData}
	m.terminalCwdInFlight[sessionId] = call
	m.mu.Unlock()

	cwd, err := m.resolveRemoteTerminalCwd(sessionId)
	m.mu.Lock()
	call.cwd, call.err = cwd, err
	if m.terminalCwdInFlight[sessionId] == call {
		delete(m.terminalCwdInFlight, sessionId)
	}
	m.mu.Unlock()
	close(call.done)
	return cwd, err
}

func (m *SSHManager) resolveRemoteTerminalCwd(sessionId string) (string, error) {
	client, _, err := m.GetClientEntry(sessionId)
	if err != nil {
		return "", err
	}

	localAddr := client.LocalAddr().String()
	_, portStr, err := net.SplitHostPort(localAddr)
	if err != nil || portStr == "" {
		return "", fmt.Errorf("invalid local address format")
	}
	if _, err := strconv.Atoi(portStr); err != nil {
		return "", fmt.Errorf("invalid local port: %s", portStr)
	}

	cmd := strings.ReplaceAll(terminalCwdScript, "{{PORT}}", portStr)
	out, err := m.executeCmdWithClient(client, cmd)
	if err != nil {
		return "", err
	}
	cwd := strings.TrimSpace(out)
	if cwd == "" || cwd == "/" {
		homeOut, homeErr := m.executeCmdWithClient(client, "echo $HOME")
		if homeErr == nil {
			homeDir := strings.TrimSpace(homeOut)
			if homeDir != "" && homeDir != "/" {
				return homeDir, nil
			}
		}
	}
	if cwd == "" {
		cwd = "/"
	}
	return cwd, nil
}

// getLocalCwdForSession returns the CWD for a local terminal session by
// querying the OS process tree (platform-specific implementation).
func (m *SSHManager) getLocalCwdForSession(s *SessionData) (string, error) {
	if s == nil {
		home, _ := os.UserHomeDir()
		return home, nil
	}
	m.mu.RLock()
	wslDistro := s.WSLDistro
	pid := 0
	if s.Cmd != nil && s.Cmd.Process != nil {
		pid = s.Cmd.Process.Pid
	}
	m.mu.RUnlock()
	return localsftp.CurrentWorkingDirectory(wslDistro, pid)
}

func localSysinfoDependencies() localsysinfo.Dependencies {
	return localsysinfo.Dependencies{
		ProbeScript:      dynamicProbeScript,
		ParseProbe:       parseProbeOutput,
		ParseProcessList: parseFullProcessListOutput,
		ParseStaticInfo:  parseServerStaticInfoOutput,
	}
}

func localSysinfoSession(session *SessionData) localsysinfo.Session {
	if session == nil {
		return localsysinfo.Session{}
	}
	return localsysinfo.Session{WSLDistro: session.WSLDistro}
}

// On Unix/WSL it runs ps; on Windows-native shells it is not yet supported.
func getLocalFullProcessList(s *SessionData) ([]map[string]interface{}, error) {
	return localsysinfo.FullProcessList(localSysinfoSession(s), localSysinfoDependencies())
}

// StartLocalCwdMonitor starts a background polling loop to track the CWD of local sessions
// (WSL and Unix shells) and notify the frontend of updates.
func (m *SSHManager) StartLocalCwdMonitor(sessionId string) {
	var managerDone <-chan struct{}
	if m.ctx != nil {
		managerDone = m.ctx.Done()
	}
	go func() {
		ticker := time.NewTicker(1200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-managerDone:
				return
			case <-ticker.C:
				m.mu.RLock()
				s, ok := m.sessions[sessionId]
				m.mu.RUnlock()
				// Sessions that report CWD via a marker stream (WSL via
				// RemoteHistoryActive, PowerShell via an OSCCwdParser) are driven by
				// pipeLocalOutput instead of this poll loop. Without this guard the
				// poller would overwrite their CurrentCwd with the home-dir fallback.
				// CMD/Unix-local still rely on this poll loop.
				if !ok || !s.IsLocal || s.RemoteHistoryActive || s.OSCCwdParser != nil {
					return
				}
				cwd, err := m.getLocalCwdForSession(s)
				if err != nil {
					continue
				}
				cwd = strings.TrimSpace(cwd)
				if cwd == "" {
					continue
				}
				m.mu.Lock()
				// Re-verify session is still active
				s, ok = m.sessions[sessionId]
				if !ok {
					m.mu.Unlock()
					return
				}
				changed := s.CurrentCwd != cwd
				if changed {
					s.CurrentCwd = cwd
				}
				m.mu.Unlock()
				if changed {
					wailsevents.Emit("ssh-terminal-cwd-"+sessionId, cwd)
				}
			}
		}
	}()
}

// WriteBytes sends raw bytes to the SSH PTY stdin (used by WebSocket handler)
func (m *SSHManager) WriteBytes(sessionId string, data []byte) {
	_, _, _ = m.writeTerminalInput(context.Background(), sessionId, nil, data, nil)
}

func (m *SSHManager) writeTerminalInput(ctx context.Context, sessionId string, expected *SessionData, data []byte, markerDone <-chan struct{}) (n int, attempted bool, err error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	m.mu.RLock()
	s := m.sessions[sessionId]
	if s == nil || s.Stdin == nil || (expected != nil && s != expected) {
		m.mu.RUnlock()
		return 0, false, errTerminalSessionChanged
	}
	stdin, terminalEncoding := s.Stdin, s.TerminalEncoding
	m.mu.RUnlock()

	payload, err := encodeTerminalInputBytes(data, terminalEncoding)
	if err != nil {
		log.Printf("[WriteBytes] encode terminal input failed for %s: %v", sessionId, err)
		payload = data
	}
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return 0, false, err
	}
	if m.sessions[sessionId] != s {
		m.mu.Unlock()
		return 0, false, errTerminalSessionChanged
	}
	// 与主输出的标记发布使用同一把锁，避免延迟的 Ctrl+C 打断已完成的命令。
	if terminalEndMarkerSeen(markerDone) {
		m.mu.Unlock()
		return 0, false, context.Canceled
	}
	if s.RemoteHistoryActive && len(data) > 0 {
		// xterm.js 自动回复的终端查询和无害编辑键不提交命令，不能把终端标成忙碌。
		if !terminalInputKeepsPromptClean(data) {
			s.PromptReady = false
		}
		if expected == nil && !isTerminalReportSequence(data) {
			s.manualInputSeq++
		}
	}
	m.mu.Unlock()
	n, err = stdin.Write(payload)
	return n, true, err
}

// isTerminalReportSequence 判断 data 是否完全由 xterm.js 自动回复的终端查询组成。
// 这些应答由终端生成，不代表用户输入，不能计入忙碌状态或用户接管。
func isTerminalReportSequence(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	for i := 0; i < len(data); {
		n := terminalReportSequenceLen(data[i:])
		if n <= 0 {
			return false
		}
		i += n
	}
	return true
}

// terminalInputKeepsPromptClean 判断 data 是否只包含自动应答和不会插入文本/执行命令的按键。
// 干净提示符下收到这类数据仍保持空闲；已经忙碌时不会因此恢复空闲。
func terminalInputKeepsPromptClean(data []byte) bool {
	if len(data) == 0 {
		return true
	}
	for i := 0; i < len(data); {
		if n := terminalReportSequenceLen(data[i:]); n > 0 {
			i += n
			continue
		}
		if n := noOpEditKeyLen(data[i:]); n > 0 {
			i += n
			continue
		}
		return false
	}
	return true
}

func terminalReportSequenceLen(data []byte) int {
	if len(data) < 3 || data[0] != 0x1b {
		return 0
	}
	switch data[1] {
	case '[':
		return csiReportLen(data)
	case ']':
		return oscColorReportLen(data)
	case 'P':
		return dcsReportLen(data)
	}
	return 0
}

func csiReportLen(data []byte) int {
	if len(data) < 3 || data[0] != 0x1b || data[1] != '[' {
		return 0
	}
	paramsEnd := 2
	for paramsEnd < len(data) && data[paramsEnd] >= 0x30 && data[paramsEnd] <= 0x3f {
		paramsEnd++
	}
	interEnd := paramsEnd
	for interEnd < len(data) && data[interEnd] >= 0x20 && data[interEnd] <= 0x2f {
		interEnd++
	}
	if interEnd >= len(data) {
		return 0
	}
	final := data[interEnd]
	if final < 0x40 || final > 0x7e {
		return 0
	}
	params := string(data[2:paramsEnd])
	inter := string(data[paramsEnd:interEnd])
	if !isTerminalCSIFinal(params, inter, final) {
		return 0
	}
	return interEnd + 1
}

func isTerminalCSIFinal(params, inter string, final byte) bool {
	if inter == "" {
		switch final {
		case 'I', 'O':
			return params == ""
		case 'c':
			return isDigitsOrSemicolons(strings.TrimLeft(params, "?=>"))
		case 'n':
			return params == "0"
		case 'R':
			return isCoordinateParams(strings.TrimPrefix(params, "?"))
		case 't':
			return strings.HasPrefix(params, "4;") || strings.HasPrefix(params, "6;") || strings.HasPrefix(params, "8;")
		}
	}
	if inter == "$" && final == 'y' {
		return isCoordinateParams(strings.TrimPrefix(params, "?"))
	}
	return false
}

func isDigitsOrSemicolons(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if (value[i] < '0' || value[i] > '9') && value[i] != ';' {
			return false
		}
	}
	return true
}

func isCoordinateParams(value string) bool {
	return strings.Contains(value, ";") && isDigitsOrSemicolons(value)
}

func oscColorReportLen(data []byte) int {
	if len(data) < 6 || data[0] != 0x1b || data[1] != ']' {
		return 0
	}
	rest := data[2:]
	payloadStart := 0
	switch {
	case bytes.HasPrefix(rest, []byte("10;")),
		bytes.HasPrefix(rest, []byte("11;")),
		bytes.HasPrefix(rest, []byte("12;")):
		payloadStart = 5
	case bytes.HasPrefix(rest, []byte("4;")):
		i := 4
		for i < len(data) && data[i] >= '0' && data[i] <= '9' {
			i++
		}
		if i == 4 || i >= len(data) || data[i] != ';' {
			return 0
		}
		payloadStart = i + 1
	default:
		return 0
	}
	if payloadStart >= len(data) {
		return 0
	}
	for i := payloadStart; i < len(data); i++ {
		if data[i] == 0x07 {
			if i > payloadStart {
				return i + 1
			}
			return 0
		}
		if data[i] == 0x1b && i+1 < len(data) && data[i+1] == '\\' {
			if i > payloadStart {
				return i + 2
			}
			return 0
		}
		if data[i] < 0x20 || data[i] > 0x7e {
			return 0
		}
	}
	return 0
}

func dcsReportLen(data []byte) int {
	if len(data) < 8 || data[0] != 0x1b || data[1] != 'P' {
		return 0
	}
	if !bytes.HasPrefix(data[2:], []byte("1$r")) && !bytes.HasPrefix(data[2:], []byte("1+r")) {
		return 0
	}
	for i := 5; i < len(data); i++ {
		if data[i] == 0x1b && i+1 < len(data) && data[i+1] == '\\' {
			return i + 2
		}
	}
	return 0
}

func noOpEditKeyLen(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	switch data[0] {
	// Ctrl+A/B/E/F/K/L 在 bash vi 插入模式下是 self-insert，会往命令行写入控制字节，不能当作无害按键。
	case 0x15, 0x17, 0x7f, 0x08:
		return 1
	case 0x1b:
		if len(data) >= 3 && data[1] == 'O' && (data[2] == 'C' || data[2] == 'D' || data[2] == 'H' || data[2] == 'F') {
			return 3
		}
		if len(data) < 3 || data[1] != '[' {
			return 0
		}
		paramsEnd := 2
		for paramsEnd < len(data) && data[paramsEnd] >= 0x30 && data[paramsEnd] <= 0x3f {
			paramsEnd++
		}
		if paramsEnd >= len(data) {
			return 0
		}
		final := data[paramsEnd]
		params := string(data[2:paramsEnd])
		switch final {
		case 'C', 'D', 'H', 'F':
			if params == "" {
				return paramsEnd + 1
			}
		case '~':
			switch params {
			case "1", "3", "4", "7", "8":
				return paramsEnd + 1
			}
		}
	}
	return 0
}

func (m *SSHManager) Resize(sessionId string, cols, rows int) {
	m.mu.RLock()
	s, ok := m.sessions[sessionId]
	m.mu.RUnlock()
	if ok {
		if s.IsLocal {
			m.ResizeLocal(s, cols, rows)
		} else if s.IsSerial {
			// No resize for serial port
		} else if s.Session != nil {
			if err := s.Session.WindowChange(rows, cols); err != nil {
				log.Printf("[Resize] WindowChange failed for %s: %v", sessionId, err)
			}
		}
	}
}

// executeCmdWithClient executes a command on a separate temporary session using the given client
