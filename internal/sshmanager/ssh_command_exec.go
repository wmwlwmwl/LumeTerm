package sshmanager

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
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
var errTerminalExecUnconfirmed = errors.New("无法确认终端已空闲，请检查终端，或切换终端、重新连接后重试。")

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
			m.mu.RLock()
			current := m.sessions[sessionID]
			unconfirmedAt := sessionData.execUnconfirmedAt
			m.mu.RUnlock()
			if current != sessionData {
				continue acquireLoop
			}
			if !unconfirmedAt.IsZero() && !time.Now().Before(unconfirmedAt) {
				if err := context.Cause(ctx); err != nil {
					return nil, nil, aitypes.ToolExecutionActionNone, "", err
				}
				if action := pollTerminalExecControl(controlChannel); action == aitypes.ToolExecutionActionTerminate {
					return nil, nil, action, "", nil
				}
				if nextSessionID, ok := pollTerminalExecReassign(&reassignChannel); ok && nextSessionID != sessionID {
					return nil, nil, aitypes.ToolExecutionActionNone, nextSessionID, nil
				}
				return nil, nil, aitypes.ToolExecutionActionNone, "", errTerminalExecUnconfirmed
			}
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

type terminalExecWriteResult struct {
	n   int
	err error
}

// 等待期限只控制后续请求的反馈，不是归还执行令牌的依据。
// userTerminated 表示本次收尾源于用户主动终止：结束标记可能随脚本被 Ctrl+C 打断而永远丢失，
// 此时允许用「shell 回到提示符」作为命令确实结束的依据，避免终端被永久锁在无法确认状态。
func (m *SSHManager) watchTerminalExecutionUntilDone(sessionID string, sessionData *SessionData, manualInputSeq uint64, release func(), outputChannel <-chan []byte, cancelTap func(), markerDone <-chan struct{}, pendingWrite <-chan terminalExecWriteResult, commandWritten bool, interrupt func() <-chan terminalExecWriteResult, cancelInterrupt context.CancelFunc, unconfirmedAt time.Time, userTerminated bool) {
	m.mu.Lock()
	sessionData.execUnconfirmedAt = unconfirmedAt
	m.mu.Unlock()
	go func() {
		defer func() {
			m.mu.Lock()
			sessionData.execUnconfirmedAt = time.Time{}
			release()
			m.mu.Unlock()
		}()
		defer cancelTap()
		defer cancelInterrupt()
		ticker := time.NewTicker(interactiveIdlePollInterval)
		defer ticker.Stop()
		completed := false
		abandoned := false
		for {
			if terminalEndMarkerSeen(markerDone) {
				completed, markerDone = true, nil
				cancelInterrupt()
			}
			if abandoned && interrupt != nil {
				// 终端已被用户接管或已回到提示符：不能再补发 Ctrl+C，否则会打断后续输入。
				cancelInterrupt()
				interrupt = nil
			}
			if pendingWrite == nil {
				if completed || abandoned || !commandWritten {
					break
				}
				if interrupt != nil {
					pendingWrite, interrupt = interrupt(), nil
				}
			}
			select {
			case <-markerDone:
			case write := <-pendingWrite:
				pendingWrite = nil
				commandWritten = commandWritten || write.n > 0 || write.err == nil
			case _, ok := <-outputChannel:
				if !ok {
					return
				}
			case <-ticker.C:
				m.mu.RLock()
				current := m.sessions[sessionID]
				manualSeq := sessionData.manualInputSeq
				promptReady := sessionData.RemoteHistoryActive && sessionData.PromptReady
				m.mu.RUnlock()
				if current != sessionData {
					return
				}
				// 手动输入 = 用户接管终端；主动终止后 shell 已回到提示符 = 前台命令确实结束。
				// 两种情况都放弃跟踪并释放令牌，否则该终端会永久卡在「无法确认终端已空闲」。
				if manualSeq != manualInputSeq || (userTerminated && promptReady) {
					abandoned = true
					cancelInterrupt()
				}
			}
		}
		if completed {
			m.markInteractiveSessionPromptReady(sessionID, sessionData, manualInputSeq)
		}
	}()
}

func (m *SSHManager) ExecuteCommandInTerminal(sessionID string, command string, purpose string, isMutating bool, cwd string, shellType string, timeout time.Duration) (mcpserver.CommandExecutionResult, error) {
	result, _, err := m.ExecuteCommandInTerminalControlledContext(context.Background(), sessionID, command, purpose, isMutating, cwd, shellType, timeout, nil, nil, nil, nil, nil)
	return result, err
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

func (m *SSHManager) markInteractiveSessionPromptReady(sessionID string, sessionData *SessionData, manualInputSeq uint64) {
	m.mu.Lock()
	if m.sessions[sessionID] == sessionData && sessionData.RemoteHistoryActive && sessionData.manualInputSeq == manualInputSeq {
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
	var terminalMarker *terminalEndMarker
	var cancelTap func()
	var releaseExec func()
	var sessionData *SessionData
	var manualInputSeq uint64
	var wrappedCommand string
	var cleanupUnstartedScript func()
	defer func() {
		if cleanupUnstartedScript != nil {
			cleanupUnstartedScript()
		}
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

		nextOutputChannel, nextMarker, nextCancel := m.registerSessionOutputTap(currentSessionID, acquiredSessionData, endMarker)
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
		preparedCommand, cleanup, prepareErr := m.prepareInteractiveCommandWrapper(ctx, currentSessionID, acquiredSessionData, command, cwd, shellType, startMarker, endMarker)
		cleanupUnstartedScript = cleanup
		m.mu.RLock()
		currentSessionData := m.sessions[currentSessionID]
		manualInputSeq = acquiredSessionData.manualInputSeq
		m.mu.RUnlock()
		if prepareErr != nil || currentSessionData != acquiredSessionData {
			nextCancel()
			releaseExec()
			releaseExec = nil
			if prepareErr != nil && !errors.Is(prepareErr, errTerminalSessionChanged) {
				return result, aitypes.ToolExecutionActionNone, prepareErr
			}
			if cleanupUnstartedScript != nil {
				cleanupUnstartedScript()
				cleanupUnstartedScript = nil
			}
			continue acquireLoop
		}

		outputChannel = nextOutputChannel
		terminalMarker = nextMarker
		cancelTap = nextCancel
		sessionData = acquiredSessionData
		wrappedCommand = preparedCommand
		break
	}
	cancelWait()

	if !strings.HasSuffix(wrappedCommand, "\n") {
		wrappedCommand += "\n"
	}
	if queuedDuringWait && onCommandStarted != nil {
		onCommandStarted()
	}
	if pollTerminalExecControl(control) == aitypes.ToolExecutionActionTerminate {
		return result, aitypes.ToolExecutionActionTerminate, nil
	}
	// 排队和执行分别计时，执行时限包含可能阻塞的终端写入。
	execCtx, cancelExec := context.WithTimeout(ctx, timeout)
	defer cancelExec()
	// 中断可能由接管执行令牌的后台任务发出，不能随前台等待结束而取消。
	interruptCtx, cancelInterrupt := context.WithCancel(context.Background())
	defer func() {
		if releaseExec != nil {
			cancelInterrupt()
		}
	}()
	writeInput := func(writeCtx context.Context, input []byte, markerDone <-chan struct{}, cleanup func()) <-chan terminalExecWriteResult {
		done := make(chan terminalExecWriteResult, 1)
		go func() {
			n, attempted, err := m.writeTerminalInput(writeCtx, currentSessionID, sessionData, input, markerDone)
			// 一旦开始写入，远端可能已启动脚本，由脚本自行清理。
			if !attempted && cleanup != nil {
				cleanup()
			}
			done <- terminalExecWriteResult{n, err}
		}()
		return done
	}
	commandCtx, cancelCommandWrite := context.WithCancel(execCtx)
	defer cancelCommandWrite()
	pendingWrite := writeInput(commandCtx, []byte(wrappedCommand), nil, cleanupUnstartedScript)
	cleanupUnstartedScript = nil
	commandWritten := false
	var interrupt func() <-chan terminalExecWriteResult
	var terminateTimer *time.Timer
	var terminateDeadline <-chan time.Time
	handOffExecution := func(unconfirmedAt time.Time) {
		if pendingWrite != nil || commandWritten {
			if grace := time.Now().Add(interactiveIdleGraceDuration); unconfirmedAt.Before(grace) {
				unconfirmedAt = grace
			}
			m.watchTerminalExecutionUntilDone(currentSessionID, sessionData, manualInputSeq, releaseExec, outputChannel, cancelTap, terminalMarker.done, pendingWrite, commandWritten, interrupt, cancelInterrupt, unconfirmedAt, terminateTimer != nil)
			releaseExec, cancelTap = nil, nil
		}
	}

	requestTermination := func() {
		if terminateTimer == nil {
			cancelCommandWrite()
			terminateTimer = time.NewTimer(3 * time.Second)
			terminateDeadline = terminateTimer.C
			interrupt = func() <-chan terminalExecWriteResult {
				return writeInput(interruptCtx, []byte{3}, terminalMarker.done, nil)
			}
		}
	}
	defer func() {
		if terminateTimer != nil {
			terminateTimer.Stop()
		}
	}()

	var captured strings.Builder
	partialOutput := func() string {
		writeLimitedInteractiveOutput(&captured, []byte(terminalMarker.pendingOutput()))
		return captured.String()
	}
	decisionRequired := false
	finishFromOutput := func(completed bool) (mcpserver.CommandExecutionResult, aitypes.ToolExecutionAction, error) {
		if completed {
			cancelInterrupt()
			for range len(outputChannel) {
				writeLimitedInteractiveOutput(&captured, <-outputChannel)
			}
			writeLimitedInteractiveOutput(&captured, terminalMarker.lastOutput)
			result.ExitCode = terminalMarker.exitCode
		} else {
			partialOutput()
		}
		raw := captured.String()
		if result.ExitCode == nil {
			if exitCode, ok := extractInteractiveExitCode(raw); ok {
				result.ExitCode = &exitCode
			}
		}
		result.Output = sanitizeInteractiveCommandOutput(raw, startMarker, endMarker)
		if completed {
			if pendingWrite != nil {
				handOffExecution(time.Time{})
			} else {
				m.markInteractiveSessionPromptReady(currentSessionID, sessionData, manualInputSeq)
			}
			if terminateTimer != nil {
				return result, aitypes.ToolExecutionActionTerminate, nil
			}
			return result, aitypes.ToolExecutionActionNone, nil
		}
		if terminateTimer != nil {
			return result, aitypes.ToolExecutionActionTerminateUnconfirmed, nil
		}
		return result, aitypes.ToolExecutionActionNone, errTerminalSessionChanged
	}

	for {
		if terminalEndMarkerSeen(terminalMarker.done) {
			return finishFromOutput(true)
		}
		if interrupt != nil && pendingWrite == nil && commandWritten && execCtx.Err() == nil {
			pendingWrite, interrupt = interrupt(), nil
		}
		select {
		case <-terminalMarker.done:
			return finishFromOutput(true)
		case <-execCtx.Done():
			if terminateTimer == nil && pollTerminalExecControl(control) == aitypes.ToolExecutionActionTerminate {
				requestTermination()
			}
			if terminalEndMarkerSeen(terminalMarker.done) {
				return finishFromOutput(true)
			}
			raw := partialOutput()
			result.Output = sanitizeInteractiveCommandOutput(raw, startMarker, endMarker)
			handOffExecution(time.Time{})
			if err := ctx.Err(); err != nil {
				return result, aitypes.ToolExecutionActionNone, err
			}
			if exitCode, ok := extractInteractiveExitCode(raw); ok {
				result.ExitCode = &exitCode
			}
			result.TimedOut = true
			if terminateTimer != nil {
				return result, aitypes.ToolExecutionActionTerminateUnconfirmed, nil
			}
			return result, aitypes.ToolExecutionActionNone, nil
		case write := <-pendingWrite:
			pendingWrite = nil
			if terminalEndMarkerSeen(terminalMarker.done) {
				return finishFromOutput(true)
			}
			if !commandWritten {
				commandWritten = write.n > 0 || write.err == nil
				if write.err != nil {
					if terminateTimer == nil && pollTerminalExecControl(control) == aitypes.ToolExecutionActionTerminate {
						requestTermination()
					}
					if terminateTimer != nil && !commandWritten {
						return result, aitypes.ToolExecutionActionTerminate, nil
					}
					if terminateTimer == nil && execCtx.Err() == nil {
						handOffExecution(time.Time{})
						return result, aitypes.ToolExecutionActionNone, write.err
					}
				}
			} else if errors.Is(write.err, errTerminalSessionChanged) {
				return finishFromOutput(false)
			}
		case action, ok := <-control:
			if !ok {
				control = nil
				continue
			}
			switch action {
			case aitypes.ToolExecutionActionContinue:
				if decisionRequired && terminateTimer == nil {
					if terminalEndMarkerSeen(terminalMarker.done) {
						return finishFromOutput(true)
					}
					result.Output = sanitizeInteractiveCommandOutput(partialOutput(), startMarker, endMarker)
					deadline, _ := execCtx.Deadline()
					handOffExecution(deadline)
					return result, aitypes.ToolExecutionActionContinue, nil
				}
			case aitypes.ToolExecutionActionTerminate:
				requestTermination()
			}
		case chunk, ok := <-outputChannel:
			if !ok {
				return finishFromOutput(terminalEndMarkerSeen(terminalMarker.done))
			}
			writeLimitedInteractiveOutput(&captured, chunk)
			if !decisionRequired && terminateTimer == nil && !terminalEndMarkerSeen(terminalMarker.done) {
				snapshot := sanitizeInteractiveCommandOutput(captured.String(), startMarker, endMarker)
				if strings.TrimSpace(snapshot) != "" {
					decisionRequired = true
					if onCommandOutput != nil {
						onCommandOutput(snapshot)
					}
				}
			}
		case <-terminateDeadline:
			if terminalEndMarkerSeen(terminalMarker.done) {
				return finishFromOutput(true)
			}
			result.Output = sanitizeInteractiveCommandOutput(partialOutput(), startMarker, endMarker)
			handOffExecution(time.Time{})
			return result, aitypes.ToolExecutionActionTerminateUnconfirmed, nil
		}
	}
}

type unixInteractiveCommandPlan struct {
	scriptPath      string
	scriptContent   string
	terminalCommand string
}

func (m *SSHManager) prepareInteractiveCommandWrapper(ctx context.Context, sessionID string, expected *SessionData, command string, cwd string, shellType string, startMarker string, endMarker string) (string, func(), error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	normalizedShellType := strings.TrimSpace(shellType)
	if normalizedShellType == "" {
		normalizedShellType = "zsh"
	}
	switch normalizedShellType {
	case "zsh":
		plan := buildUnixInteractiveCommandPlan(command, cwd, startMarker, endMarker)
		cleanup, err := m.stageUnixInteractiveCommandScript(ctx, sessionID, expected, plan)
		return plan.terminalCommand, cleanup, err
	case "powershell":
		return buildPowerShellInteractiveCommandWrapper(command, cwd, startMarker, endMarker), nil, nil
	case "cmd":
		return buildCmdInteractiveCommandWrapper(command, cwd, startMarker, endMarker), nil, nil
	default:
		return "", nil, fmt.Errorf("unsupported shellType: %s", normalizedShellType)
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

func (m *SSHManager) stageUnixInteractiveCommandScript(ctx context.Context, sessionID string, expected *SessionData, plan unixInteractiveCommandPlan) (func(), error) {
	m.mu.RLock()
	sameSession := m.sessions[sessionID] == expected
	entry := m.clients[expected.ConnKey]
	m.mu.RUnlock()
	if !sameSession {
		return nil, errTerminalSessionChanged
	}
	if entry == nil {
		return nil, errors.New("client not found for session")
	}

	sftpClient, sftpErr := m.GetSFTPClient(sessionID)
	m.mu.RLock()
	// 等待 SFTP 初始化期间可能已重连，暂存和清理都只能使用原连接。
	sameSession = m.sessions[sessionID] == expected && m.clients[expected.ConnKey] == entry && (sftpErr != nil || entry.SFTP == sftpClient)
	client := entry.Client
	m.mu.RUnlock()
	if !sameSession {
		return nil, errTerminalSessionChanged
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := plan.scriptPath
	if sftpErr == nil {
		stageCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		sftpErr = writeFileWithSFTPContext(stageCtx, sftpClient, path, plan.scriptContent)
		cancel()
		if sftpErr == nil {
			// 写入成功后即使请求已取消，也要收紧脚本权限。
			sftpErr = sftpClient.Chmod(path, 0o700)
			if sftpErr != nil {
				_ = sftpClient.Remove(path)
			}
		}
	}
	cleanup := func() {
		const cleanupTimeout = 3 * time.Second
		cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		if sftpErr == nil {
			// Remove 不支持取消，超时只停止等待，不能关闭共享的 SFTP 通道。
			removed := make(chan error, 1)
			go func() { removed <- sftpClient.Remove(path) }()
			select {
			case err := <-removed:
				if err == nil || errors.Is(err, fs.ErrNotExist) {
					return
				}
			case <-cleanupCtx.Done():
				return
			}
		}
		_, _ = m.ExecuteCmdWithClientContextTimeout(cleanupCtx, client, "rm -f "+quotePOSIX(path), cleanupTimeout)
	}
	if err := ctx.Err(); err != nil {
		return cleanup, err
	}
	if sftpErr != nil {
		stageCommand := buildUnixInteractiveCommandStageExecCommand(path, plan.scriptContent)
		_, execErr := m.ExecuteCmdWithClientContextTimeout(ctx, client, stageCommand, 30*time.Second)
		if err := ctx.Err(); err != nil {
			return cleanup, err
		}
		if execErr != nil {
			return cleanup, fmt.Errorf("stage via sftp failed: %v; fallback exec failed: %w", sftpErr, execErr)
		}
	}
	return cleanup, nil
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
