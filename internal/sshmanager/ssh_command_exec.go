package sshmanager

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	aitypes "lumeterm/internal/aitypes"
	"lumeterm/internal/mcp"
	"lumeterm/internal/mcpserver"
)

var lumetermExitCodePattern = regexp.MustCompile(`\[LumeTerm_EXIT_CODE_(\d+)\]`)
var errTerminalSessionChanged = errors.New("终端已断开或重新连接")
var errTerminalExecWaitTimeout = errors.New("等待终端空闲超时，请等待当前命令结束或切换终端后重试")

const maxInteractiveCapturedOutputBytes = 1 << 20
const interactiveIdlePollInterval = 200 * time.Millisecond
const interactiveIdleGraceDuration = 600 * time.Millisecond

// acquireTerminalExecGate 占用终端实例的执行令牌,保证同一真实终端同时只有一条
// 受控命令进入执行区。令牌绑定 *SessionData:同服务器的不同终端各有独立令牌,
// 互不阻塞;实例被重连替换后等待者会转到新实例,不继承旧实例的占用。
// control/reassign 可为 nil;排队期间收到终止立即返回,改派到其他终端则放弃当前目标。
func (m *SSHManager) acquireTerminalExecGate(ctx context.Context, sessionID string, control <-chan aitypes.ToolExecutionAction, reassign <-chan string, onQueued func()) (*SessionData, func(), aitypes.ToolExecutionAction, string, error) {
	reassignChannel := reassign
	controlChannel := control
	queuedNotified := false
	graceDeadline := time.Now().Add(interactiveIdleGraceDuration)
	ticker := time.NewTicker(interactiveIdlePollInterval)
	defer ticker.Stop()

acquireLoop:
	for {
		if err := context.Cause(ctx); err != nil {
			return nil, nil, aitypes.ToolExecutionActionNone, "", err
		}
		m.mu.Lock()
		sessionData, ok := m.sessions[sessionID]
		if ok && sessionData != nil && sessionData.execGate == nil {
			sessionData.execGate = make(chan struct{}, 1)
		}
		m.mu.Unlock()
		if !ok || sessionData == nil || sessionData.Stdin == nil {
			return nil, nil, aitypes.ToolExecutionActionNone, "", fmt.Errorf("session not found")
		}
		gate := sessionData.execGate
		for {
			select {
			case <-ctx.Done():
				return nil, nil, aitypes.ToolExecutionActionNone, "", context.Cause(ctx)
			case gate <- struct{}{}:
				if err := context.Cause(ctx); err != nil {
					<-gate
					return nil, nil, aitypes.ToolExecutionActionNone, "", err
				}
				// 抢占后先处理已经排队的终止/改派,避免把命令落到旧目标上。
				if action := pollTerminalExecControl(controlChannel); action == aitypes.ToolExecutionActionTerminate {
					<-gate
					return nil, nil, action, "", nil
				}
				if nextSessionID, ok := pollTerminalExecReassign(&reassignChannel); ok && nextSessionID != sessionID {
					<-gate
					return nil, nil, aitypes.ToolExecutionActionNone, nextSessionID, nil
				}
				m.mu.RLock()
				current, exists := m.sessions[sessionID]
				m.mu.RUnlock()
				if !exists || current != sessionData {
					<-gate
					continue acquireLoop
				}
				if !queuedNotified && onQueued != nil && !time.Now().Before(graceDeadline) {
					queuedNotified = true
					onQueued()
				}
				return sessionData, newTerminalExecRelease(gate), aitypes.ToolExecutionActionNone, "", nil
			case nextSessionID, ok := <-reassignChannel:
				if !ok {
					reassignChannel = nil
					continue
				}
				trimmedSessionID := strings.TrimSpace(nextSessionID)
				if trimmedSessionID == "" || trimmedSessionID == sessionID {
					continue
				}
				return nil, nil, aitypes.ToolExecutionActionNone, trimmedSessionID, nil
			case action, ok := <-controlChannel:
				if !ok {
					controlChannel = nil
					continue
				}
				if action == aitypes.ToolExecutionActionTerminate {
					return nil, nil, action, "", nil
				}
			case <-ticker.C:
				if !queuedNotified && time.Now().After(graceDeadline) {
					queuedNotified = true
					if onQueued != nil {
						onQueued()
					}
				}
				m.mu.RLock()
				current, exists := m.sessions[sessionID]
				m.mu.RUnlock()
				if !exists || current != sessionData {
					continue acquireLoop
				}
			}
		}
	}
}

// pollTerminalExecControl 非阻塞读取一次控制通道,只关心终止。
func pollTerminalExecControl(control <-chan aitypes.ToolExecutionAction) aitypes.ToolExecutionAction {
	if control == nil {
		return aitypes.ToolExecutionActionNone
	}
	select {
	case action, ok := <-control:
		if ok && action == aitypes.ToolExecutionActionTerminate {
			return action
		}
	default:
	}
	return aitypes.ToolExecutionActionNone
}

// pollTerminalExecReassign 非阻塞读取一次改派通道,返回新的目标终端。
func pollTerminalExecReassign(reassign *<-chan string) (string, bool) {
	if *reassign == nil {
		return "", false
	}
	select {
	case nextSessionID, ok := <-*reassign:
		if !ok {
			*reassign = nil
			return "", false
		}
		trimmedSessionID := strings.TrimSpace(nextSessionID)
		if trimmedSessionID == "" {
			return "", false
		}
		return trimmedSessionID, true
	default:
	}
	return "", false
}

// newTerminalExecRelease 返回幂等的令牌归还函数,避免重复调用偷走后来者的令牌。
func newTerminalExecRelease(gate chan struct{}) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			select {
			case <-gate:
			default:
			}
		})
	}
}

// watchTerminalExecutionUntilDone 在命令调用已返回但远端可能仍在运行时继续持有执行令牌,
// 直到看到本条命令的结束标记、输出关闭或终端实例被替换后才释放,避免下一条受控命令
// 在同一终端上并发进入执行区。
func (m *SSHManager) watchTerminalExecutionUntilDone(sessionID string, sessionData *SessionData, release func(), outputChannel <-chan []byte, cancelTap func(), endMarker string, captured string) {
	// 结束标记可能跨越前后台交接点，只保留仍能参与匹配的末尾字节。
	tailLimit := len(endMarker) - 1
	tail := strings.Clone(captured[max(0, len(captured)-tailLimit):])
	go func() {
		defer release()
		defer cancelTap()
		ticker := time.NewTicker(interactiveIdlePollInterval)
		defer ticker.Stop()
		for {
			select {
			case chunk, ok := <-outputChannel:
				if !ok {
					return
				}
				tail += string(chunk)
				if strings.Contains(tail, endMarker) {
					m.markInteractiveSessionPromptReady(sessionID, sessionData)
					return
				}
				if len(tail) > tailLimit {
					tail = tail[len(tail)-tailLimit:]
				}
			case <-ticker.C:
				m.mu.RLock()
				current := m.sessions[sessionID]
				m.mu.RUnlock()
				if current != sessionData {
					return
				}
			}
		}
	}()
}

func (m *SSHManager) ExecuteCommandInTerminal(sessionID string, command string, purpose string, isMutating bool, cwd string, shellType string, timeout time.Duration) (mcpserver.CommandExecutionResult, error) {
	result := mcpserver.CommandExecutionResult{
		SessionID:  sessionID,
		Command:    command,
		Purpose:    purpose,
		IsMutating: isMutating,
		CWD:        cwd,
		ShellType:  shellType,
	}
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	// 排队和实际执行各有独立时限；排队超时不影响正在运行的命令。
	waitCtx, cancelWait := context.WithTimeoutCause(context.Background(), timeout, errTerminalExecWaitTimeout)
	defer cancelWait()
	sessionData, release, _, _, err := m.acquireTerminalExecGate(waitCtx, sessionID, nil, nil, nil)
	if err != nil {
		return result, err
	}
	releaseExec := release
	var cancelTap func()
	defer func() {
		if releaseExec != nil {
			releaseExec()
		}
		if cancelTap != nil {
			cancelTap()
		}
	}()
	startMarker := "[LumeTerm_START_" + newCommandExecutionToken() + "]"
	endMarker := "[LumeTerm_END_" + newCommandExecutionToken() + "]"
	outputChannel, cancel := m.registerSessionOutputTap(sessionID, sessionData)
	cancelTap = cancel
	if _, _, _, err := m.waitForInteractiveSessionIdle(waitCtx, sessionID, sessionData, nil, nil, outputChannel, nil); err != nil {
		return result, err
	}
	cancelWait()
	drainInteractiveOutputChannel(outputChannel)
	wrappedCommand, err := m.prepareInteractiveCommandWrapper(context.Background(), sessionID, command, cwd, shellType, startMarker, endMarker)
	if err != nil {
		return result, err
	}
	if !strings.HasSuffix(wrappedCommand, "\n") {
		wrappedCommand += "\n"
	}
	if n, err := m.writeTerminalInput(context.Background(), sessionID, sessionData, []byte(wrappedCommand)); err != nil {
		if n > 0 {
			m.watchTerminalExecutionUntilDone(sessionID, sessionData, releaseExec, outputChannel, cancelTap, endMarker, "")
			releaseExec, cancelTap = nil, nil
		}
		return result, err
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	var captured strings.Builder
	for {
		select {
		case chunk, ok := <-outputChannel:
			raw := captured.String()
			if ok {
				writeLimitedInteractiveOutput(&captured, chunk)
				raw = captured.String()
			}
			completed := strings.Contains(raw, endMarker)
			if completed || !ok {
				if completed {
					m.markInteractiveSessionPromptReady(sessionID, sessionData)
				}
				exitCode, hasExitCode := extractInteractiveExitCode(raw)
				if hasExitCode {
					result.ExitCode = &exitCode
				}
				result.Output = sanitizeInteractiveCommandOutput(raw, startMarker, endMarker)
				if !completed {
					return result, errTerminalSessionChanged
				}
				return result, nil
			}
		case <-deadline.C:
			raw := captured.String()
			exitCode, hasExitCode := extractInteractiveExitCode(raw)
			if hasExitCode {
				result.ExitCode = &exitCode
			}
			result.TimedOut = true
			result.Output = sanitizeInteractiveCommandOutput(raw, startMarker, endMarker)
			// 超时只代表调用返回,远端命令可能仍在跑:继续占用终端直到看到结束标记。
			m.watchTerminalExecutionUntilDone(sessionID, sessionData, releaseExec, outputChannel, cancelTap, endMarker, raw)
			releaseExec = nil
			cancelTap = nil
			return result, nil
		}
	}
}

func (m *SSHManager) waitForInteractiveSessionIdle(ctx context.Context, sessionID string, sessionData *SessionData, control <-chan aitypes.ToolExecutionAction, reassign <-chan string, outputChannel <-chan []byte, onWaitStart func()) (aitypes.ToolExecutionAction, bool, string, error) {
	waitingNotified := false
	reassignChannel := reassign
	graceDeadline := time.Time{}

	waitOnce := func(waitDuration time.Duration) (aitypes.ToolExecutionAction, string, error) {
		select {
		case <-ctx.Done():
			return aitypes.ToolExecutionActionNone, "", context.Cause(ctx)
		case nextSessionID, ok := <-reassignChannel:
			if !ok {
				reassignChannel = nil
				return aitypes.ToolExecutionActionNone, "", nil
			}
			trimmedSessionID := strings.TrimSpace(nextSessionID)
			if trimmedSessionID == "" || trimmedSessionID == sessionID {
				return aitypes.ToolExecutionActionNone, "", nil
			}
			return aitypes.ToolExecutionActionNone, trimmedSessionID, nil
		case action, ok := <-control:
			if !ok {
				return aitypes.ToolExecutionActionNone, "", nil
			}
			if action == aitypes.ToolExecutionActionTerminate {
				return aitypes.ToolExecutionActionTerminate, "", nil
			}
			return aitypes.ToolExecutionActionNone, "", nil
		case _, ok := <-outputChannel:
			if !ok {
				return aitypes.ToolExecutionActionNone, "", errTerminalSessionChanged
			}
			return aitypes.ToolExecutionActionNone, "", nil
		case <-time.After(waitDuration):
			return aitypes.ToolExecutionActionNone, "", nil
		}
	}

	for {
		if err := context.Cause(ctx); err != nil {
			return aitypes.ToolExecutionActionNone, waitingNotified, "", err
		}
		m.mu.RLock()
		sameSession := m.sessions[sessionID] == sessionData
		shouldWait := sessionData.RemoteHistoryActive && !sessionData.PromptReady
		m.mu.RUnlock()
		if !sameSession {
			return aitypes.ToolExecutionActionNone, waitingNotified, "", errTerminalSessionChanged
		}
		if !shouldWait {
			return aitypes.ToolExecutionActionNone, waitingNotified, "", nil
		}
		if !waitingNotified {
			if graceDeadline.IsZero() {
				graceDeadline = time.Now().Add(interactiveIdleGraceDuration)
			}
			if remaining := time.Until(graceDeadline); remaining > 0 {
				waitDuration := interactiveIdlePollInterval
				if remaining < waitDuration {
					waitDuration = remaining
				}
				action, reassignedSessionID, err := waitOnce(waitDuration)
				if err != nil {
					return aitypes.ToolExecutionActionNone, waitingNotified, "", err
				}
				if action == aitypes.ToolExecutionActionTerminate {
					return aitypes.ToolExecutionActionTerminate, waitingNotified, "", nil
				}
				if reassignedSessionID != "" {
					return aitypes.ToolExecutionActionNone, waitingNotified, reassignedSessionID, nil
				}
				continue
			}
			waitingNotified = true
			if onWaitStart != nil {
				onWaitStart()
			}
		}
		action, reassignedSessionID, err := waitOnce(interactiveIdlePollInterval)
		if err != nil {
			return aitypes.ToolExecutionActionNone, waitingNotified, "", err
		}
		if action == aitypes.ToolExecutionActionTerminate {
			return aitypes.ToolExecutionActionTerminate, waitingNotified, "", nil
		}
		if reassignedSessionID != "" {
			return aitypes.ToolExecutionActionNone, waitingNotified, reassignedSessionID, nil
		}
	}
}

func (m *SSHManager) markInteractiveSessionPromptReady(sessionID string, sessionData *SessionData) {
	m.mu.Lock()
	if m.sessions[sessionID] == sessionData && sessionData.RemoteHistoryActive {
		sessionData.PromptReady = true
	}
	m.mu.Unlock()
}

func drainInteractiveOutputChannel(outputChannel <-chan []byte) {
	for {
		select {
		case _, ok := <-outputChannel:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

func (m *SSHManager) ExecuteCommandInTerminalControlled(sessionID string, command string, purpose string, isMutating bool, cwd string, shellType string, timeout time.Duration, control <-chan aitypes.ToolExecutionAction, reassign <-chan string, onCommandQueued func(), onCommandStarted func(), onCommandOutput func(string)) (mcpserver.CommandExecutionResult, aitypes.ToolExecutionAction, error) {
	return m.ExecuteCommandInTerminalControlledContext(context.Background(), sessionID, command, purpose, isMutating, cwd, shellType, timeout, control, reassign, onCommandQueued, onCommandStarted, onCommandOutput)
}

func (m *SSHManager) ExecuteCommandInTerminalControlledContext(ctx context.Context, sessionID string, command string, purpose string, isMutating bool, cwd string, shellType string, timeout time.Duration, control <-chan aitypes.ToolExecutionAction, reassign <-chan string, onCommandQueued func(), onCommandStarted func(), onCommandOutput func(string)) (mcpserver.CommandExecutionResult, aitypes.ToolExecutionAction, error) {
	result := mcpserver.CommandExecutionResult{
		SessionID:  sessionID,
		Command:    command,
		Purpose:    purpose,
		IsMutating: isMutating,
		CWD:        cwd,
		ShellType:  shellType,
	}
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}

	waitCtx, cancelWait := context.WithTimeoutCause(ctx, timeout, errTerminalExecWaitTimeout)
	defer cancelWait()
	currentSessionID := sessionID
	startMarker := "[LumeTerm_START_" + newCommandExecutionToken() + "]"
	endMarker := "[LumeTerm_END_" + newCommandExecutionToken() + "]"
	queuedDuringWait := false

	notifyQueued := func() {
		if queuedDuringWait {
			return
		}
		queuedDuringWait = true
		if onCommandQueued != nil {
			onCommandQueued()
		}
	}

	var outputChannel <-chan []byte
	var cancelTap func()
	var releaseExec func()
	var sessionData *SessionData
	var wrappedCommand string
	defer func() {
		if releaseExec != nil {
			releaseExec()
		}
		if cancelTap != nil {
			cancelTap()
		}
	}()

acquireLoop:
	for {
		acquiredSessionData, release, gateOutcome, reassignedSessionID, err := m.acquireTerminalExecGate(waitCtx, currentSessionID, control, reassign, notifyQueued)
		if err != nil {
			return result, aitypes.ToolExecutionActionNone, err
		}
		if gateOutcome == aitypes.ToolExecutionActionTerminate {
			return result, aitypes.ToolExecutionActionTerminate, nil
		}
		if reassignedSessionID != "" && reassignedSessionID != currentSessionID {
			currentSessionID = reassignedSessionID
			continue
		}
		releaseExec = release
		result.SessionID = currentSessionID

		nextOutputChannel, nextCancel := m.registerSessionOutputTap(currentSessionID, acquiredSessionData)
		waitOutcome, waited, idleReassignedSessionID, err := m.waitForInteractiveSessionIdle(
			waitCtx,
			currentSessionID,
			acquiredSessionData,
			control,
			reassign,
			nextOutputChannel,
			func() {
				if queuedDuringWait {
					return
				}
				if onCommandQueued != nil {
					onCommandQueued()
				}
			},
		)
		if waited {
			queuedDuringWait = true
		}
		if err != nil {
			nextCancel()
			releaseExec()
			releaseExec = nil
			if errors.Is(err, errTerminalSessionChanged) {
				continue acquireLoop
			}
			return result, aitypes.ToolExecutionActionNone, err
		}
		if waitOutcome == aitypes.ToolExecutionActionTerminate {
			nextCancel()
			releaseExec()
			releaseExec = nil
			return result, aitypes.ToolExecutionActionTerminate, nil
		}
		if idleReassignedSessionID != "" && idleReassignedSessionID != currentSessionID {
			nextCancel()
			releaseExec()
			releaseExec = nil
			currentSessionID = idleReassignedSessionID
			continue acquireLoop
		}

		drainInteractiveOutputChannel(nextOutputChannel)
		preparedCommand, prepareErr := m.prepareInteractiveCommandWrapper(ctx, currentSessionID, command, cwd, shellType, startMarker, endMarker)
		if prepareErr != nil {
			nextCancel()
			releaseExec()
			releaseExec = nil
			return result, aitypes.ToolExecutionActionNone, prepareErr
		}
		m.mu.RLock()
		currentSessionData := m.sessions[currentSessionID]
		m.mu.RUnlock()
		if currentSessionData != acquiredSessionData {
			// 等待期间终端实例被重连替换:丢弃旧实例的令牌,重新按新实例排队。
			nextCancel()
			releaseExec()
			releaseExec = nil
			continue acquireLoop
		}

		outputChannel = nextOutputChannel
		cancelTap = nextCancel
		sessionData = acquiredSessionData
		wrappedCommand = preparedCommand
		break
	}
	cancelWait()

	// handOffExecution 把调用返回后仍可能运行中的命令交给后台看守:
	// 继续占用终端并监听结束标记,避免下一条受控命令写进忙碌的 shell。
	handOffExecution := func(raw string) {
		m.watchTerminalExecutionUntilDone(currentSessionID, sessionData, releaseExec, outputChannel, cancelTap, endMarker, raw)
		releaseExec, cancelTap = nil, nil
	}

	if !strings.HasSuffix(wrappedCommand, "\n") {
		wrappedCommand += "\n"
	}
	if queuedDuringWait && onCommandStarted != nil {
		onCommandStarted()
	}
	if n, err := m.writeTerminalInput(ctx, currentSessionID, sessionData, []byte(wrappedCommand)); err != nil {
		if n > 0 {
			handOffExecution("")
		}
		return result, aitypes.ToolExecutionActionNone, err
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	var terminateTimer *time.Timer
	var terminateDeadline <-chan time.Time
	defer func() {
		if terminateTimer != nil {
			terminateTimer.Stop()
		}
	}()

	var captured strings.Builder
	decisionRequired := false
	terminationRequested := false

	for {
		select {
		case <-ctx.Done():
			raw := captured.String()
			result.Output = sanitizeInteractiveCommandOutput(raw, startMarker, endMarker)
			// 调用方取消不等于远端任务终止，仍须等到结束标记才归还令牌。
			handOffExecution(raw)
			return result, aitypes.ToolExecutionActionNone, ctx.Err()
		case action, ok := <-control:
			if !ok {
				control = nil
				continue
			}
			switch action {
			case aitypes.ToolExecutionActionContinue:
				if decisionRequired {
					raw := captured.String()
					result.Output = sanitizeInteractiveCommandOutput(raw, startMarker, endMarker)
					handOffExecution(raw)
					return result, aitypes.ToolExecutionActionContinue, nil
				}
			case aitypes.ToolExecutionActionTerminate:
				terminationRequested = true
				if _, err := m.writeTerminalInput(ctx, currentSessionID, sessionData, []byte{3}); errors.Is(err, errTerminalSessionChanged) {
					result.Output = sanitizeInteractiveCommandOutput(captured.String(), startMarker, endMarker)
					return result, aitypes.ToolExecutionActionTerminate, nil
				}
				if terminateTimer == nil {
					terminateTimer = time.NewTimer(3 * time.Second)
					terminateDeadline = terminateTimer.C
				}
			}
		case chunk, ok := <-outputChannel:
			raw := captured.String()
			if ok {
				writeLimitedInteractiveOutput(&captured, chunk)
				raw = captured.String()
			}
			snapshot := sanitizeInteractiveCommandOutput(raw, startMarker, endMarker)
			completed := strings.Contains(raw, endMarker)
			if !decisionRequired && strings.TrimSpace(snapshot) != "" && !completed {
				decisionRequired = true
				if onCommandOutput != nil {
					onCommandOutput(snapshot)
				}
			}
			if completed || !ok {
				if completed {
					m.markInteractiveSessionPromptReady(currentSessionID, sessionData)
				}
				exitCode, hasExitCode := extractInteractiveExitCode(raw)
				if hasExitCode {
					result.ExitCode = &exitCode
				}
				result.Output = snapshot
				if terminationRequested {
					return result, aitypes.ToolExecutionActionTerminate, nil
				}
				if !completed {
					return result, aitypes.ToolExecutionActionNone, errTerminalSessionChanged
				}
				return result, aitypes.ToolExecutionActionNone, nil
			}
		case <-terminateDeadline:
			raw := captured.String()
			result.Output = sanitizeInteractiveCommandOutput(raw, startMarker, endMarker)
			handOffExecution(raw)
			return result, aitypes.ToolExecutionActionTerminate, nil
		case <-deadline.C:
			raw := captured.String()
			exitCode, hasExitCode := extractInteractiveExitCode(raw)
			if hasExitCode {
				result.ExitCode = &exitCode
			}
			result.TimedOut = true
			result.Output = sanitizeInteractiveCommandOutput(raw, startMarker, endMarker)
			handOffExecution(raw)
			if terminationRequested {
				return result, aitypes.ToolExecutionActionTerminate, nil
			}
			return result, aitypes.ToolExecutionActionNone, nil
		}
	}
}

type unixInteractiveCommandPlan struct {
	scriptPath      string
	scriptContent   string
	terminalCommand string
}

func (m *SSHManager) prepareInteractiveCommandWrapper(ctx context.Context, sessionID string, command string, cwd string, shellType string, startMarker string, endMarker string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	normalizedShellType := strings.TrimSpace(shellType)
	if normalizedShellType == "" {
		normalizedShellType = "zsh"
	}
	switch normalizedShellType {
	case "zsh":
		plan := buildUnixInteractiveCommandPlan(command, cwd, startMarker, endMarker)
		if err := m.stageUnixInteractiveCommandScript(ctx, sessionID, plan.scriptPath, plan.scriptContent); err != nil {
			return "", err
		}
		return plan.terminalCommand, nil
	case "powershell":
		return buildPowerShellInteractiveCommandWrapper(command, cwd, startMarker, endMarker), nil
	case "cmd":
		return buildCmdInteractiveCommandWrapper(command, cwd, startMarker, endMarker), nil
	default:
		return "", fmt.Errorf("unsupported shellType: %s", normalizedShellType)
	}
}

func buildUnixInteractiveCommandPlan(command string, cwd string, startMarker string, endMarker string) unixInteractiveCommandPlan {
	token := newCommandExecutionToken()
	scriptPath := "/tmp/lumeterm_mcp_" + token + ".sh"
	scriptLines := []string{
		"#!/bin/sh",
		"cleanup() {",
		"  lumeterm_mcp_exit=$?",
		"  rm -f " + quotePOSIX(scriptPath),
		`  printf '%s\n' "[LumeTerm_EXIT_CODE_${lumeterm_mcp_exit}]"`,
		"  printf '%s\\n' " + quotePOSIX(endMarker),
		"  exit 0",
		"}",
		"trap cleanup EXIT",
	}
	if strings.TrimSpace(cwd) != "" {
		scriptLines = append(scriptLines, "cd "+quotePOSIX(cwd))
	}
	scriptLines = append(scriptLines, "printf '%s\\n' "+quotePOSIX(startMarker))
	scriptLines = append(scriptLines, command)
	return unixInteractiveCommandPlan{
		scriptPath:      scriptPath,
		scriptContent:   strings.Join(scriptLines, "\n"),
		terminalCommand: "sh " + quotePOSIX(scriptPath),
	}
}

func (m *SSHManager) stageUnixInteractiveCommandScript(ctx context.Context, sessionID string, scriptPath string, scriptContent string) error {
	sftpErr := m.stageUnixInteractiveCommandScriptViaSFTP(ctx, sessionID, scriptPath, scriptContent)
	if err := ctx.Err(); err != nil {
		return err
	}
	if sftpErr == nil {
		return nil
	}
	execErr := m.stageUnixInteractiveCommandScriptViaExec(ctx, sessionID, scriptPath, scriptContent)
	if err := ctx.Err(); err != nil {
		return err
	}
	if execErr != nil {
		return fmt.Errorf("stage via sftp failed: %v; fallback exec failed: %w", sftpErr, execErr)
	}
	return nil
}

func (m *SSHManager) stageUnixInteractiveCommandScriptViaSFTP(ctx context.Context, sessionID string, scriptPath string, scriptContent string) error {
	stageCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := m.WriteFileContext(stageCtx, sessionID, scriptPath, scriptContent); err != nil {
		return err
	}
	// 写入成功后即使请求已取消，也要收紧脚本权限。
	sftpClient, err := m.GetSFTPClient(sessionID)
	if err != nil {
		return err
	}
	if err := sftpClient.Chmod(scriptPath, 0o700); err != nil {
		_ = sftpClient.Remove(scriptPath)
		return err
	}
	return nil
}

func (m *SSHManager) stageUnixInteractiveCommandScriptViaExec(ctx context.Context, sessionID string, scriptPath string, scriptContent string) error {
	client, _, err := m.GetClientEntry(sessionID)
	if err != nil {
		return err
	}
	stageCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	stageCommand := buildUnixInteractiveCommandStageExecCommand(scriptPath, scriptContent)
	if err := stageCtx.Err(); err != nil {
		return err
	}
	_, err = m.ExecuteCmdWithClientContext(stageCtx, client, stageCommand)
	return err
}

func buildUnixInteractiveCommandStageExecCommand(scriptPath string, scriptContent string) string {
	encodedScript := base64.StdEncoding.EncodeToString([]byte(scriptContent))
	pythonCode := fmt.Sprintf("import base64, os; path = %q; content = base64.b64decode(%q); handle = open(path, 'wb'); handle.write(content); handle.close(); os.chmod(path, 0o700)", scriptPath, encodedScript)
	return strings.Join([]string{
		"set -e",
		"rm -f " + quotePOSIX(scriptPath),
		"if command -v python3 >/dev/null 2>&1; then",
		"python3 -c " + quotePOSIX(pythonCode),
		"elif command -v python >/dev/null 2>&1; then",
		"python -c " + quotePOSIX(pythonCode),
		"else",
		"printf '%s' " + quotePOSIX(encodedScript) + " | base64 -d > " + quotePOSIX(scriptPath),
		"chmod 700 " + quotePOSIX(scriptPath),
		"fi",
	}, "\n")
}

func buildPowerShellInteractiveCommandWrapper(command string, cwd string, startMarker string, endMarker string) string {
	token := newCommandExecutionToken()
	scriptLines := []string{
		`$ErrorActionPreference = "Continue"`,
		`try {`,
	}
	if strings.TrimSpace(cwd) != "" {
		scriptLines = append(scriptLines, "Set-Location -LiteralPath '"+escapePowerShellSingleQuoted(cwd)+"'")
	}
	scriptLines = append(scriptLines, "Write-Output '"+escapePowerShellSingleQuoted(startMarker)+"'")
	scriptLines = append(scriptLines, command)
	scriptLines = append(scriptLines,
		`} finally {`,
		`  $lumeterm_mcp_exit = $LASTEXITCODE`,
		`  if ($lumeterm_mcp_exit -eq $null) { $lumeterm_mcp_exit = if ($?) { 0 } else { 1 } }`,
		`  Remove-Item -LiteralPath $MyInvocation.MyCommand.Path -Force -ErrorAction SilentlyContinue`,
		`  Write-Output ("[LumeTerm_EXIT_CODE_" + $lumeterm_mcp_exit + "]")`,
		`  Write-Output '`+escapePowerShellSingleQuoted(endMarker)+`'`,
		`  exit 0`,
		`}`,
	)
	encodedScript := base64.StdEncoding.EncodeToString([]byte(strings.Join(scriptLines, "\r\n")))
	return strings.Join([]string{
		"$__lumeterm_path = Join-Path $env:TEMP 'lumeterm_mcp_" + token + ".ps1'",
		"$__lumeterm_bytes = [System.Convert]::FromBase64String('" + encodedScript + "')",
		"[System.IO.File]::WriteAllBytes($__lumeterm_path, $__lumeterm_bytes)",
		"& $__lumeterm_path",
	}, "\r\n")
}

func buildCmdInteractiveCommandWrapper(command string, cwd string, startMarker string, endMarker string) string {
	token := newCommandExecutionToken()
	scriptLines := []string{
		"@echo off",
	}
	if strings.TrimSpace(cwd) != "" {
		scriptLines = append(scriptLines, `cd /d "`+escapeCmdQuoted(cwd)+`"`)
	}
	scriptLines = append(scriptLines,
		"echo "+startMarker,
		command,
		`set "__LUMETERM_EXIT=%ERRORLEVEL%"`,
		`echo [LumeTerm_EXIT_CODE_%__LUMETERM_EXIT%]`,
		"echo "+endMarker,
		`(goto) 2>nul & del "%~f0"`,
		`exit /b 0`,
	)
	encodedScript := base64.StdEncoding.EncodeToString([]byte(strings.Join(scriptLines, "\r\n")))
	return strings.Join([]string{
		`powershell -NoProfile -Command "$p = Join-Path $env:TEMP 'lumeterm_mcp_` + token + `.cmd'; [System.IO.File]::WriteAllBytes($p, [System.Convert]::FromBase64String('` + encodedScript + `'))"`,
		`call "%TEMP%\lumeterm_mcp_` + token + `.cmd"`,
	}, "\r\n")
}

func writeLimitedInteractiveOutput(captured *strings.Builder, chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	if captured.Len()+len(chunk) <= maxInteractiveCapturedOutputBytes {
		captured.Write(chunk)
		return
	}
	combined := captured.String() + string(chunk)
	if len(combined) > maxInteractiveCapturedOutputBytes {
		combined = combined[len(combined)-maxInteractiveCapturedOutputBytes:]
	}
	captured.Reset()
	captured.WriteString(combined)
}

func sanitizeInteractiveCommandOutput(output string, startMarker string, endMarker string) string {
	if startIndex := strings.Index(output, startMarker); startIndex >= 0 {
		output = output[startIndex+len(startMarker):]
	}
	if endIndex := strings.Index(output, endMarker); endIndex >= 0 {
		output = output[:endIndex]
	}
	output = lumetermExitCodePattern.ReplaceAllString(output, "")
	output = strings.ReplaceAll(output, "\r\n", "\n")
	output = strings.Trim(output, "\n\r\t ")
	if output == "" {
		return ""
	}
	return compressTerminalOutput(output, mcp.CurrentTerminalOutputLineLimit(), mcp.CurrentTerminalOutputCharacterLimit())
}

func extractInteractiveExitCode(output string) (int, bool) {
	match := lumetermExitCodePattern.FindStringSubmatch(output)
	if len(match) != 2 {
		return 0, false
	}
	exitCode := 0
	for _, ch := range match[1] {
		exitCode = exitCode*10 + int(ch-'0')
	}
	return exitCode, true
}

func quotePOSIX(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func escapePowerShellSingleQuoted(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}

func escapeCmdQuoted(value string) string {
	return strings.ReplaceAll(value, `"`, `""`)
}

func newCommandExecutionToken() string {
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		return hex.EncodeToString([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
	}
	return hex.EncodeToString(buffer)
}
