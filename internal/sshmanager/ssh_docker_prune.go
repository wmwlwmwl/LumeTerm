package sshmanager

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// dockerImagePruneArgs 返回镜像清理参数。默认只清理无标签的悬空镜像；
// all 为 true 时使用 -a，会同时清理未被任何容器使用的带标签镜像。
func dockerImagePruneArgs(all bool) []string {
	if all {
		return []string{"image", "prune", "-a", "-f"}
	}
	return []string{"image", "prune", "-f"}
}

// dockerImagePrune 先记录清理前的镜像 ID，再按输出中真正消失的镜像 ID 统计数量。
// Docker 的 prune 输出会为同一个镜像打印多条 `deleted:`（镜像本体与被删除的层），
// 直接按行数统计会把 1 个镜像误报成多个。
func (m *SSHManager) dockerImagePrune(sessionID string, engine containerEngine, all bool) map[string]interface{} {
	if engine.Kind == containerEnginePodman && all {
		if !dockerAPIVersionAtLeast(engine.Version, 4, 3) {
			return dockerFailure(fmt.Errorf("当前 Podman 版本为 %s，清理未使用镜像需要 Podman 4.3 或更高版本", strings.TrimSpace(engine.Version)))
		}
		return m.podmanUnusedImagePrune(sessionID, engine)
	}
	existingIDs, err := m.dockerImageIDsForPrune(sessionID, engine)
	if err != nil {
		return dockerResult(false, dockerErrorCode("", err), dockerErrorMessage("", err), isChannelOpenUnavailableError(err))
	}
	result := m.runDockerActionWithEngine(sessionID, engine, dockerImagePruneArgs(all), dockerPruneTimeout)
	if success, _ := result["success"].(bool); success {
		result["count"] = dockerImagePruneRemovedCount(toDockerString(result["output"]), existingIDs)
	}
	return result
}

const (
	podmanImagePruneJournalRoot      = "$HOME/.lumeterm/docker/podman-image-prune-journal"
	podmanImagePruneLockParent       = "$HOME/.lumeterm/docker"
	podmanImagePruneLockName         = "podman-image-prune.lock"
	podmanImagePruneUntagGuardName   = "podman-image-prune-untag.guard"
	podmanImagePruneLockedMarker     = "__LUMETERM_PRUNE_LOCKED__"
	podmanImagePruneLockLostMarker   = "__LUMETERM_PRUNE_LOCK_LOST__"
	podmanImagePruneUntagBusyMarker  = "__LUMETERM_PRUNE_UNTAG_BUSY__"
	podmanImagePruneLockStaleSeconds = 300
)

// podmanImagePruneLockExpr 是账户级远端清理锁目录的 shell 表达式。同一 SSH 账户的
// 所有终端共享 $HOME，因此不同终端/进程的清理、恢复与记录清理都会在这个锁上串行化。
// 过期时间必须大于清理流程中单条远端命令的最长超时（dockerPruneTimeout 2 分钟），
// 并留有裕量：每次带守卫的命令开始时都会刷新锁目录 mtime，持锁进程异常退出后
// 锁超过 5 分钟未更新即可安全回收。
func podmanImagePruneLockExpr() string {
	return `"` + podmanImagePruneLockParent + "/" + podmanImagePruneLockName + `"`
}

// podmanImagePruneUntagGuardExpr 是摘标签命令生命周期守卫的锁文件路径。该文件不在
// 清理锁目录内，清理锁被回收重建也不会换 inode；flock 在持有 fd 的进程（shell 与
// 其启动的 podman untag）全部退出后由内核自动释放，因此即使客户端超时并只发送了
// best-effort SIGTERM，后续命令也能通过它判断旧 untag 是否仍在远端执行。
func podmanImagePruneUntagGuardExpr() string {
	return `"` + podmanImagePruneLockParent + "/" + podmanImagePruneUntagGuardName + `"`
}

func (m *SSHManager) acquirePodmanImagePruneLock(sessionID string) (string, func() error, error) {
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", nil, fmt.Errorf("生成镜像清理锁令牌失败: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)
	script := dockerRemoteTokenLockAcquireScript(
		podmanImagePruneLockParent,
		podmanImagePruneLockExpr(),
		token,
		podmanImagePruneLockStaleSeconds,
		podmanImagePruneLockedMarker,
		"镜像清理锁",
	)
	output, err := m.runDockerShell(sessionID, script, dockerListTimeout)
	if err != nil {
		if strings.Contains(output+" "+err.Error(), podmanImagePruneLockedMarker) {
			return "", nil, fmt.Errorf("另一个终端正在清理未使用镜像，请稍后重试（若上次清理异常中断，锁会在 5 分钟内自动回收；未安装 flock 时请手动删除远端锁目录 podman-image-prune.lock）")
		}
		return "", nil, fmt.Errorf("占用镜像清理锁失败: %s", dockerErrorMessage(output, err))
	}
	releaseAttempts := dockerRemoteTokenLockReleaseAttempts(output)
	release := func() error {
		var lastErr error
		for attempt := 0; attempt < releaseAttempts; attempt++ {
			output, err := m.runDockerShell(sessionID, dockerRemoteTokenLockReleaseScript(podmanImagePruneLockExpr(), token), dockerListTimeout)
			if err == nil {
				return nil
			}
			lastErr = fmt.Errorf("释放镜像清理锁失败: %s", dockerErrorMessage(output, err))
		}
		return lastErr
	}
	return token, release, nil
}

// podmanImagePruneRun 持有远端清理锁执行一次完整的未使用镜像清理。
// 所有会读取/修改恢复记录、摘标签、删除镜像或恢复标签的命令都带上锁令牌守卫：
// 锁被回收或令牌不匹配时立即中止，避免旧持锁者在新清理开始后继续改动标签。
type podmanImagePruneRun struct {
	manager   *SSHManager
	sessionID string
	engine    containerEngine
	lockToken string
}

func (r *podmanImagePruneRun) pruneLockCheckPrefix() string {
	return `lock=` + podmanImagePruneLockExpr() + `; ` +
		`if [ ! -d "$lock" ] || [ "$(cat "$lock/token" 2>/dev/null)" != ` + shellQuotePath(r.lockToken) + ` ]; then ` +
		`echo '` + podmanImagePruneLockLostMarker + `' >&2; exit 97; fi; ` +
		`touch "$lock" 2>/dev/null || true; `
}

// untagIdleGuardPrefix 在非 untag 命令执行前确认没有上一次的 podman untag 仍在远端
// 运行。flock 锁随进程退出由内核释放，比命令开始前的令牌检查更能确认旧命令已经结束；
// 无法取得锁（旧命令仍在跑）时立即失败，调用方会保留恢复记录并中止本次清理。
// 未安装 flock 的主机无法做这一确认，退回仅依赖 SSH 命令返回状态。
func (r *podmanImagePruneRun) untagIdleGuardPrefix() string {
	return `if command -v flock >/dev/null 2>&1; then exec 8>` + podmanImagePruneUntagGuardExpr() +
		` || { echo '` + podmanImagePruneUntagBusyMarker + `' >&2; exit 96; }; ` +
		`if ! flock -w 5 8; then echo '` + podmanImagePruneUntagBusyMarker + `' >&2; exit 96; fi; fi; `
}

func (r *podmanImagePruneRun) runShell(command string, timeout time.Duration) (string, error) {
	// 等待 untag 守卫后再次校验清理锁令牌，避免在阻塞期间锁已被回收/换主。
	guarded := r.pruneLockCheckPrefix() + r.untagIdleGuardPrefix() + r.pruneLockCheckPrefix() + command
	output, err := r.manager.runDockerShell(r.sessionID, guarded, timeout)
	if podmanImagePruneLockLost(output, err) {
		return output, fmt.Errorf("镜像清理锁已失效（可能已被超时回收），已中止本次清理")
	}
	if podmanImagePruneUntagBusy(output, err) {
		return output, fmt.Errorf("上一次摘标签命令仍在远端执行，尚未确认完成；已保留待恢复记录，请稍后重试")
	}
	return output, err
}

func (r *podmanImagePruneRun) runEngine(args []string, timeout time.Duration) (string, error) {
	return r.runShell(r.engine.command(args), timeout)
}

// runUntag 在清理锁与 untag 生命周期守卫内执行 podman untag。fd 8 会被 podman 子进程
// 继承，直到 shell 与 podman 都退出才由内核释放 flock，客户端超时或断开不会提前解锁。
// 取得守卫后再校验一次清理锁令牌，防止等待期间锁已被其它终端回收重建。
func (r *podmanImagePruneRun) runUntag(args []string, timeout time.Duration) (string, error) {
	command := r.pruneLockCheckPrefix() +
		`if command -v flock >/dev/null 2>&1; then exec 8>` + podmanImagePruneUntagGuardExpr() +
		` || { echo '` + podmanImagePruneUntagBusyMarker + `' >&2; exit 96; }; ` +
		`if ! flock -w 5 8; then echo '` + podmanImagePruneUntagBusyMarker + `' >&2; exit 96; fi; fi; ` +
		r.pruneLockCheckPrefix() + r.engine.command(args)
	output, err := r.manager.runDockerShell(r.sessionID, command, timeout)
	if podmanImagePruneLockLost(output, err) {
		return output, fmt.Errorf("镜像清理锁已失效（可能已被超时回收），已中止本次清理")
	}
	if podmanImagePruneUntagBusy(output, err) {
		return output, fmt.Errorf("上一次摘标签命令仍在远端执行，尚未确认完成；已保留待恢复记录，请稍后重试")
	}
	return output, err
}

func podmanImagePruneLockLost(output string, err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(output, podmanImagePruneLockLostMarker) ||
		strings.Contains(err.Error(), podmanImagePruneLockLostMarker)
}

func podmanImagePruneUntagBusy(output string, err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(output, podmanImagePruneUntagBusyMarker) ||
		strings.Contains(err.Error(), podmanImagePruneUntagBusyMarker)
}

// podmanImagePruneJournal 是远端持久化的标签恢复记录。在摘标签前先原子写入镜像 ID 与
// 原始标签快照；只有镜像确认删除或标签确认恢复后才清除。进程退出、SSH 断线或即时恢复
// 失败都不会丢失恢复依据，下次清理未使用镜像时先读取并完成恢复。
type podmanImagePruneJournal struct {
	ID   string   `json:"id"`
	Refs []string `json:"refs"`
}

func podmanImagePruneJournalPath(id string) string {
	return podmanImagePruneJournalRoot + "/" + sha256Hex(normalizeDockerImageID(id)) + ".json"
}

func (r *podmanImagePruneRun) writeJournal(id string, refs []string) error {
	refs = podmanImageTagRefs(id, refs)
	if len(refs) == 0 {
		return nil
	}
	normalizedID := normalizeDockerImageID(id)
	if !isDockerImageID(normalizedID) {
		return fmt.Errorf("镜像 ID 非法，无法保存待恢复标签记录")
	}
	for _, ref := range refs {
		if _, err := validateDockerImage(ref); err != nil {
			return fmt.Errorf("镜像标签 %q 非法，无法保存待恢复记录", ref)
		}
	}
	payload, err := json.Marshal(podmanImagePruneJournal{ID: id, Refs: refs})
	if err != nil {
		return fmt.Errorf("编码镜像标签恢复记录失败: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(payload)
	command := `umask 077; mkdir -p "` + podmanImagePruneJournalRoot + `" || exit 1; ` +
		`tmp=$(mktemp "` + podmanImagePruneJournalRoot + `/.pending.XXXXXX") || exit 1; ` +
		`printf '%s' ` + shellQuotePath(encoded) + ` | base64 -d > "$tmp" || { rm -f "$tmp"; exit 1; }; ` +
		`mv -f "$tmp" "` + podmanImagePruneJournalPath(id) + `"`
	output, writeErr := r.runShell(command, dockerListTimeout)
	if writeErr != nil {
		return fmt.Errorf("保存待恢复标签记录失败: %w", dockerCommandFailure(output, writeErr))
	}
	return nil
}

func (r *podmanImagePruneRun) clearJournal(id string) error {
	command := `rm -f "` + podmanImagePruneJournalPath(id) + `"`
	output, err := r.runShell(command, dockerListTimeout)
	if err != nil {
		return fmt.Errorf("清除镜像标签恢复记录失败: %w", dockerCommandFailure(output, err))
	}
	return nil
}

func (r *podmanImagePruneRun) pendingJournals() ([]podmanImageRemoval, error) {
	script := `dir="` + podmanImagePruneJournalRoot + `"
[ -d "$dir" ] || exit 0
for f in "$dir"/*.json; do
  [ -f "$f" ] || continue
  b=$(base64 < "$f" | tr -d '\n') || exit 1
  printf '%s\t%s\n' "${f##*/}" "$b"
done`
	output, err := r.runShell(script, dockerListTimeout)
	if err != nil {
		return nil, fmt.Errorf("读取镜像标签恢复记录失败: %w", dockerCommandFailure(output, err))
	}
	journals := make([]podmanImageRemoval, 0)
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		name, encoded, ok := strings.Cut(line, "\t")
		if !ok || len(name) != 69 || !strings.HasSuffix(name, ".json") {
			continue
		}
		stem := strings.TrimSuffix(name, ".json")
		if len(stem) != 64 || strings.Trim(stem, "0123456789abcdef") != "" {
			continue
		}
		decoded, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if decodeErr != nil {
			return nil, fmt.Errorf("解析镜像标签恢复记录 %s 失败: %w", name, decodeErr)
		}
		var journal podmanImagePruneJournal
		if decodeErr := json.Unmarshal(decoded, &journal); decodeErr != nil {
			return nil, fmt.Errorf("解析镜像标签恢复记录 %s 失败: %w", name, decodeErr)
		}
		normalizedID := normalizeDockerImageID(journal.ID)
		if !isDockerImageID(normalizedID) || name != sha256Hex(normalizedID)+".json" {
			return nil, fmt.Errorf("镜像标签恢复记录 %s 的镜像 ID 非法", name)
		}
		refs := podmanImageTagRefs(journal.ID, journal.Refs)
		if len(refs) == 0 {
			return nil, fmt.Errorf("镜像标签恢复记录 %s 没有可恢复的标签", name)
		}
		for _, ref := range refs {
			if _, refErr := validateDockerImage(ref); refErr != nil {
				return nil, fmt.Errorf("镜像标签恢复记录 %s 包含非法标签 %q", name, ref)
			}
		}
		journals = append(journals, podmanImageRemoval{ID: journal.ID, Refs: refs})
	}
	return journals, nil
}

func (r *podmanImagePruneRun) recoverTagJournals() error {
	journals, err := r.pendingJournals()
	if err != nil {
		return err
	}
	for _, journal := range journals {
		if restoreErr := r.restoreImageTags(journal); restoreErr != nil {
			return fmt.Errorf("恢复镜像 %s 的待恢复标签失败: %w", journal.ID, restoreErr)
		}
		if clearErr := r.clearJournal(journal.ID); clearErr != nil {
			return clearErr
		}
	}
	return nil
}

// podmanUnusedImagePrune 逐个删除未被容器使用的镜像。
// 不使用 `podman image prune --all`，避免 Podman 5.3+ 的 CleanCacheMount 副作用。
// 每个镜像先写远端标签恢复记录，再摘标签并删除；中断或即时恢复失败时记录保留，
// 下次清理开始时自动补回仍缺失且未指向其它镜像的标签。已知并发限制：Podman CLI
// 没有“摘掉快照标签 + 确认镜像已无标签 + 按 ID 删除”的原子操作，并发修改同一镜像
// 的标签仍存在固有窗口（见 docs/PODMAN.md）。
func (m *SSHManager) podmanUnusedImagePrune(sessionID string, engine containerEngine) (result map[string]interface{}) {
	token, release, lockErr := m.acquirePodmanImagePruneLock(sessionID)
	if lockErr != nil {
		return dockerResult(false, "", "无法开始清理未使用镜像: "+lockErr.Error(), false)
	}
	defer func() {
		releaseErr := release()
		if releaseErr == nil {
			return
		}
		lockMessage := "镜像清理锁释放失败，后续清理可能暂时被占用: " + releaseErr.Error()
		if result == nil {
			result = dockerResult(false, "", lockMessage, false)
			return
		}
		if success, _ := result["success"].(bool); success {
			// 清理本身已完成，但锁未释放必须让用户看见：转成失败结果并保留已清理数量，
			// 前端失败分支会刷新列表并提示，不能只写进成功分支不会展示的 message。
			result["success"] = false
			if count, ok := result["count"].(int); ok && count > 0 {
				result["message"] = fmt.Sprintf("已清理 %d 个镜像，但%s", count, lockMessage)
			} else {
				result["message"] = lockMessage
			}
			return
		}
		if existing, _ := result["message"].(string); strings.TrimSpace(existing) != "" {
			result["message"] = existing + "\n" + lockMessage
		} else {
			result["message"] = lockMessage
		}
	}()
	run := &podmanImagePruneRun{manager: m, sessionID: sessionID, engine: engine, lockToken: token}
	return run.prune()
}

func (r *podmanImagePruneRun) prune() map[string]interface{} {
	if recoverErr := r.recoverTagJournals(); recoverErr != nil {
		return dockerResult(false, "", "上次未完成的镜像标签恢复失败，已中止本次清理: "+recoverErr.Error(), isChannelOpenUnavailableError(recoverErr))
	}
	output, err := r.runEngine([]string{"image", "ls", "--format", "json"}, dockerListTimeout)
	if err != nil {
		return dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
	}
	removals, parseErr := podmanUnusedImageRemovals(output)
	if parseErr != nil {
		return dockerFailure(parseErr)
	}
	removed := 0
	outputs := make([]string, 0, len(removals))
	for _, removal := range removals {
		needsJournal := len(podmanImageTagRefs(removal.ID, removal.Refs)) > 0
		clearJournal := func() error {
			if !needsJournal {
				return nil
			}
			return r.clearJournal(removal.ID)
		}
		if needsJournal {
			if journalErr := r.writeJournal(removal.ID, removal.Refs); journalErr != nil {
				return dockerResult(false, "",
					fmt.Sprintf("已删除 %d 个镜像后清理失败，已取消目标镜像清理: %v", removed, journalErr),
					isChannelOpenUnavailableError(journalErr))
			}
		}
		// 先对明确的镜像 ID 摘掉快照标签。untag 会校验每个标签确实属于该 ID：
		// 如果标签已被其它进程迁移，不会动新镜像的标签，只会在恢复本镜像后跳过。
		if args := podmanUntagArgs(removal.ID, removal.Refs); len(args) > 0 {
			untagOutput, untagErr := r.runUntag(args, dockerPruneTimeout)
			if untagErr != nil {
				if restoreErr := r.restoreImageTags(removal); restoreErr != nil {
					return dockerResult(false, dockerErrorCode(untagOutput, untagErr),
						fmt.Sprintf("镜像标签校验失败，且恢复原标签失败（待恢复记录已保留，可重新执行清理重试）: %v\n%s", restoreErr, dockerErrorMessage(untagOutput, untagErr)),
						isChannelOpenUnavailableError(untagErr))
				}
				if journalErr := clearJournal(); journalErr != nil {
					return dockerResult(false, dockerErrorCode(untagOutput, untagErr),
						fmt.Sprintf("原标签已恢复，但%s", journalErr.Error()),
						isChannelOpenUnavailableError(untagErr))
				}
				if podmanImageConcurrentChange(untagOutput, untagErr) {
					// 标签已被迁移或删除：已恢复仍缺失的快照标签，原本指向其它镜像的标签不会被抢回。
					continue
				}
				return dockerResult(false, dockerErrorCode(untagOutput, untagErr),
					fmt.Sprintf("已删除 %d 个镜像后清理失败（目标镜像原标签已恢复）: %s", removed, dockerErrorMessage(untagOutput, untagErr)),
					isChannelOpenUnavailableError(untagErr))
			}
		}
		rmOutput, rmErr := r.runEngine(podmanUnusedImageRemoveArgs(removal.ID), dockerPruneTimeout)
		if rmErr != nil {
			restoreErr := r.restoreImageTags(removal)
			if restoreErr != nil {
				return dockerResult(false, dockerErrorCode(rmOutput, rmErr),
					fmt.Sprintf("已删除 %d 个镜像后清理失败，且恢复目标镜像标签失败（待恢复记录已保留，可重新执行清理重试）: %v\n%s", removed, restoreErr, dockerErrorMessage(rmOutput, rmErr)),
					isChannelOpenUnavailableError(rmErr))
			}
			if journalErr := clearJournal(); journalErr != nil {
				return dockerResult(false, dockerErrorCode(rmOutput, rmErr),
					fmt.Sprintf("原标签已恢复，但%s", journalErr.Error()),
					isChannelOpenUnavailableError(rmErr))
			}
			if dockerErrorCode(rmOutput, rmErr) == "DOCKER_IMAGE_IN_USE" || podmanImageConcurrentChange(rmOutput, rmErr) {
				// 列表后被并发占用或新增标签：标签已恢复，按 prune 语义跳过并继续。
				continue
			}
			return dockerResult(false, dockerErrorCode(rmOutput, rmErr),
				fmt.Sprintf("已删除 %d 个镜像后清理失败（目标镜像原标签已恢复）: %s", removed, dockerErrorMessage(rmOutput, rmErr)),
				isChannelOpenUnavailableError(rmErr))
		}
		if !podmanImageDeleted(rmOutput, removal.ID) {
			exists, existsErr := r.imageExists(removal.ID)
			if existsErr != nil {
				restoreNote := ""
				if restoreErr := r.restoreImageTags(removal); restoreErr != nil {
					restoreNote = "；恢复原标签失败（待恢复记录已保留，可重新执行清理重试）: " + restoreErr.Error()
				} else if journalErr := clearJournal(); journalErr != nil {
					restoreNote = "；清除恢复记录失败: " + journalErr.Error()
				}
				return dockerResult(false, dockerErrorCode("", existsErr),
					fmt.Sprintf("已删除 %d 个镜像后无法确认镜像是否已删除: %s%s", removed, dockerErrorMessage("", existsErr), restoreNote),
					isChannelOpenUnavailableError(existsErr))
			}
			if exists {
				// 成功输出里没有 Deleted，且镜像 ID 仍存在：恢复快照标签后跳过，不能静默丢标签。
				if restoreErr := r.restoreImageTags(removal); restoreErr != nil {
					return dockerResult(false, "",
						fmt.Sprintf("镜像未能完整删除，且恢复原标签失败（待恢复记录已保留，可重新执行清理重试）: %v", restoreErr), false)
				}
				if journalErr := clearJournal(); journalErr != nil {
					return dockerResult(false, "", "原标签已恢复，但"+journalErr.Error(), isChannelOpenUnavailableError(journalErr))
				}
				if trimmed := strings.TrimSpace(rmOutput); trimmed != "" {
					outputs = append(outputs, trimmed)
				}
				continue
			}
			// ID 已不可查但输出格式未出现标准 Deleted 行：以实际状态为准计入删除。
		}
		if journalErr := clearJournal(); journalErr != nil {
			return dockerResult(false, "", "镜像已删除，但"+journalErr.Error(), isChannelOpenUnavailableError(journalErr))
		}
		removed++
		if trimmed := strings.TrimSpace(rmOutput); trimmed != "" {
			outputs = append(outputs, trimmed)
		}
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.Join(outputs, "\n")
	result["count"] = removed
	return result
}

func (r *podmanImagePruneRun) imageExists(id string) (bool, error) {
	output, err := r.runEngine([]string{"image", "inspect", "--format", "{{.Id}}", id}, dockerListTimeout)
	if err == nil {
		return true, nil
	}
	message := strings.ToLower(output + " " + err.Error())
	if strings.Contains(message, "image not known") || strings.Contains(message, "no such image") || strings.Contains(message, "image not found") {
		return false, nil
	}
	return false, err
}

// restoreImageTags 在清理失败后把仍缺失的快照标签补回目标镜像。
// 已知并发限制：Podman CLI 没有“仅当引用不存在时才打标签”的条件写原语，
// 下面的 image inspect → podman tag 之间仍有极窄窗口：若其它进程恰好在这期间
// 新建同名引用，podman tag 会把它重指回本镜像。inspect 只用于区分“引用确定不存在”
// 与“检查失败”，不能当作原子冲突保护；打标签后再检查也无法撤销已发生的覆盖。
// 该路径只在清理失败后的恢复阶段触发，不删除镜像数据（见 docs/PODMAN.md）。
func (r *podmanImagePruneRun) restoreImageTags(removal podmanImageRemoval) error {
	refs := podmanImageTagRefs(removal.ID, removal.Refs)
	if len(refs) == 0 {
		return nil
	}
	exists, err := r.imageExists(removal.ID)
	if err != nil {
		return fmt.Errorf("确认目标镜像是否仍存在失败: %w", err)
	}
	if !exists {
		// 目标镜像已被并发删除：没有可恢复的标签，由调用方按并发变化跳过，
		// 不能把 podman tag 对已消失 ID 的失败误报成“原标签恢复失败”。
		return nil
	}
	for _, ref := range refs {
		inspectOutput, inspectErr := r.runEngine([]string{"image", "inspect", ref}, dockerListTimeout)
		if inspectErr == nil {
			continue
		}
		// 只有明确“引用不存在”时才补回标签；超时、断线、权限、存储错误都不能
		// 当作标签缺失后执行 podman tag，否则可能覆盖并发刚创建的新标签。
		if !podmanImageReferenceMissing(inspectOutput, inspectErr) {
			return fmt.Errorf("检查标签 %s 是否存在失败: %s", ref, dockerErrorMessage(inspectOutput, inspectErr))
		}
		out, tagErr := r.runEngine([]string{"tag", removal.ID, ref}, dockerActionTimeout)
		if tagErr != nil {
			return fmt.Errorf("%s: %s", ref, dockerErrorMessage(out, tagErr))
		}
	}
	return nil
}

func podmanImageReferenceMissing(output string, err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(output + " " + err.Error())
	return strings.Contains(message, "image not known") ||
		strings.Contains(message, "no such image") ||
		strings.Contains(message, "image not found") ||
		strings.Contains(message, "tag not known")
}

// dockerImageIDsForPrune 读取当前可见镜像的完整 ID，用于区分镜像本体与镜像层。
func (m *SSHManager) dockerImageIDsForPrune(sessionID string, engine containerEngine) (map[string]struct{}, error) {
	output, err := m.runDockerWithEngine(sessionID, engine, []string{"image", "ls", "--no-trunc", "-q"}, dockerListTimeout)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]struct{})
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if id := normalizeDockerImageID(line); isDockerImageID(id) {
			ids[id] = struct{}{}
		}
	}
	return ids, nil
}

// dockerImagePruneRemovedCount 统计 prune 输出中实际删除的镜像数量。
// Podman 每行输出一个被删除镜像的 ID；Docker 用 `deleted: sha256:...` 输出镜像本体
// 和镜像层，只有出现在清理前镜像列表里的 ID 才是真正被删除的镜像。
// `untagged:` 只是移除标签，不单独计数。
func dockerImagePruneRemovedCount(output string, existingIDs map[string]struct{}) int {
	removedIDs := dockerImagePruneRemovedIDs(output)
	count := 0
	for id := range removedIDs {
		if _, ok := existingIDs[id]; ok {
			count++
		}
	}
	return count
}

func dockerImagePruneRemovedIDs(output string) map[string]struct{} {
	ids := make(map[string]struct{})
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if len(line) >= 8 && strings.EqualFold(line[:8], "deleted:") {
			line = strings.TrimSpace(line[8:])
		}
		if id := normalizeDockerImageID(line); isDockerImageID(id) {
			ids[id] = struct{}{}
		}
	}
	return ids
}

func normalizeDockerImageID(value string) string {
	id := strings.TrimPrefix(strings.TrimSpace(value), "sha256:")
	return strings.ToLower(id)
}

func isDockerImageID(id string) bool {
	if len(id) < 12 || len(id) > 64 {
		return false
	}
	for _, char := range id {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'f':
		default:
			return false
		}
	}
	return true
}

// dockerVolumePrune 只清理匿名卷：Docker CLI 与 Engine 的实际 API 版本都达到
// 1.42 时，原生 prune 才默认保留命名卷；旧客户端连接新服务端时 Moby 仍会按旧
// API 语义删除命名卷，所以必须同时校验两端版本。
func (m *SSHManager) dockerVolumePrune(sessionID string, engine containerEngine) map[string]interface{} {
	if engine.Kind == containerEnginePodman {
		return m.podmanVolumePrune(sessionID, engine)
	}
	versionOutput, versionErr := m.runDockerWithEngine(sessionID, engine, []string{"version", "--format", "{{.Client.APIVersion}} {{.Server.APIVersion}}"}, dockerListTimeout)
	if versionErr != nil {
		return dockerResult(false, dockerErrorCode(versionOutput, versionErr), dockerErrorMessage(versionOutput, versionErr), isChannelOpenUnavailableError(versionErr))
	}
	fields := strings.Fields(versionOutput)
	if len(fields) != 2 || !dockerAPIVersionAtLeast(fields[0], 1, 42) || !dockerAPIVersionAtLeast(fields[1], 1, 42) {
		return dockerFailure(fmt.Errorf("当前 Docker 客户端或服务端 API 版本不支持安全清理匿名卷，请升级 Docker 后重试"))
	}
	return m.runDockerActionWithEngine(sessionID, engine, []string{"volume", "prune", "-f"}, dockerPruneTimeout)
}

// podmanVolumePrune 不依赖 Podman 6.0 才有的 anonymous prune filter：
// 先列出未使用卷，再只删除 Podman 标记为 Anonymous 的卷。Podman 4.x/5.x
// 的 `volume prune` 默认会删命名卷，因此不能降级成不带过滤器的 prune。
// 删除与匿名核对在同一条远端命令里执行：列表与删除之间，同名命名卷可能把
// 旧匿名卷顶掉，仅凭旧名称 rm 会误删新卷。
func (m *SSHManager) podmanVolumePrune(sessionID string, engine containerEngine) map[string]interface{} {
	output, err := m.runDockerWithEngine(sessionID, engine, []string{"volume", "ls", "--filter", "dangling=true", "--format", "json"}, dockerListTimeout)
	if err != nil {
		return dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
	}
	items, parseErr := parseDockerJSONArray(output)
	if parseErr != nil {
		return dockerFailure(parseErr)
	}
	removed := 0
	outputs := make([]string, 0)
	for _, name := range podmanAnonymousVolumeNames(items) {
		rmOutput, rmErr := m.runDockerShell(sessionID, podmanAnonymousVolumeRemoveCommand(engine, name), dockerPruneTimeout)
		if rmErr != nil {
			rawMessage := rmOutput + " " + rmErr.Error()
			message := strings.ToLower(rawMessage)
			if strings.Contains(rawMessage, podmanVolumeNotAnonymousMarker) ||
				strings.Contains(message, "in use") || strings.Contains(message, "being used") ||
				strings.Contains(message, "no such volume") || strings.Contains(message, "volume not found") {
				// 列表后卷被并发挂载/删除/改名重建：按 prune 语义跳过，继续清理其它匿名卷。
				continue
			}
			return dockerResult(false, dockerErrorCode(rmOutput, rmErr),
				fmt.Sprintf("已清理 %d 个匿名卷后失败: %s", removed, dockerErrorMessage(rmOutput, rmErr)),
				isChannelOpenUnavailableError(rmErr))
		}
		removed++
		if trimmed := strings.TrimSpace(rmOutput); trimmed != "" {
			outputs = append(outputs, trimmed)
		}
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.Join(outputs, "\n")
	result["count"] = removed
	return result
}

// podmanVolumeNotAnonymousMarker 表示删除前的匿名核对未通过（卷已消失或已被
// 同名命名卷替换），调用方按并发变化跳过。
const podmanVolumeNotAnonymousMarker = "__LUMETERM_VOLUME_NOT_ANONYMOUS__"

// podmanAnonymousVolumeRemoveCommand 生成“核对匿名属性并删除”的单条远端命令，
// 核对与 rm 之间没有跨命令的并发窗口。
// inspect 的退出码必须保留：只有明确确认为匿名卷（输出 true）才删除；明确输出
// false（已被同名命名卷替换）才输出可跳过标记；inspect 失败时原样退出并透传
// stderr，由调用方区分“卷已不存在”（跳过）与权限、存储、连接等错误（上报失败）。
func podmanAnonymousVolumeRemoveCommand(engine containerEngine, name string) string {
	inspect := buildContainerEngineCommand(engine.binaryName(), []string{"volume", "inspect", "--format", "{{.Anonymous}}", name})
	remove := buildContainerEngineCommand(engine.binaryName(), []string{"volume", "rm", name})
	return "inspect_out=$(" + inspect + "); inspect_rc=$?; " +
		"if [ $inspect_rc -ne 0 ]; then exit $inspect_rc; fi; " +
		"if [ \"$inspect_out\" = \"true\" ]; then " + remove + "; exit $?; fi; " +
		"if [ \"$inspect_out\" = \"false\" ]; then printf '%s\\n' " + podmanVolumeNotAnonymousMarker + "; exit 1; fi; " +
		"printf '%s\\n' \"volume inspect returned unexpected result: $inspect_out\" >&2; exit 1"
}
