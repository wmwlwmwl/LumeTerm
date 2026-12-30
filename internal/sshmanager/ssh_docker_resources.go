package sshmanager

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
)

// ListDockerResources 返回统一 payload：success/code/message/items/channelBusy。
func (m *SSHManager) ListDockerResources(sessionID string, kind string) (map[string]interface{}, error) {
	switch kind {
	case "containers", "images", "networks", "volumes":
	case "compose":
		return m.listDockerCompose(sessionID), nil
	default:
		return dockerFailure(fmt.Errorf("不支持的 Docker 资源类型: %s", kind)), nil
	}
	engine, engineErr := m.containerEngine(sessionID)
	if engineErr != nil {
		result := dockerResult(false, dockerErrorCode("", engineErr), dockerErrorMessage("", engineErr), isChannelOpenUnavailableError(engineErr))
		result["items"] = []interface{}{}
		return result, nil
	}
	args := dockerListArgsForEngine(engine, kind)
	output, err := m.runDockerWithEngine(sessionID, engine, args, dockerListTimeout)
	if err != nil {
		result := dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
		result["items"] = []interface{}{}
		return result, nil
	}
	var items []map[string]interface{}
	switch kind {
	case "containers", "images":
		if engine.Kind == containerEnginePodman {
			items, err = parseDockerJSONArray(output)
			if err == nil {
				if kind == "containers" {
					items = normalizePodmanContainerRows(items)
				} else {
					items = normalizePodmanImageRows(items)
				}
			}
		} else {
			items, err = parseDockerJSONLines(output)
		}
	case "networks":
		items, err = m.inspectDockerIDs(sessionID, engine, "network", output)
		if err == nil && engine.Kind == containerEnginePodman {
			items = normalizePodmanNetworkRows(items)
			m.attachPodmanNetworkContainers(sessionID, engine, items)
		}
	case "volumes":
		items, err = m.inspectDockerIDs(sessionID, engine, "volume", output)
	}
	if err != nil {
		result := dockerResult(false, "", strings.TrimSpace(err.Error()), false)
		result["items"] = []interface{}{}
		return result, nil
	}
	result := dockerResult(true, "", "", false)
	result["items"] = dockerItemsToInterface(items)
	return result, nil
}

// inspectDockerIDs 先拿到 ID 列表，再一次性 inspect，补齐子网/挂载点等字段。
func (m *SSHManager) inspectDockerIDs(sessionID string, engine containerEngine, kind string, listOutput string) ([]map[string]interface{}, error) {
	ids := make([]string, 0)
	for _, line := range strings.Split(listOutput, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			ids = append(ids, line)
		}
	}
	if len(ids) == 0 {
		return []map[string]interface{}{}, nil
	}
	args := append([]string{kind, "inspect"}, ids...)
	output, err := m.runDockerWithEngine(sessionID, engine, args, dockerListTimeout)
	if err != nil && strings.TrimSpace(output) == "" {
		return nil, err
	}
	return parseDockerJSONArray(output)
}

// InspectDockerResource 返回原始 JSON 与第一项解析结果。
func (m *SSHManager) InspectDockerResource(sessionID string, kind string, ref string) (map[string]interface{}, error) {
	var normalizedRef string
	var err error
	switch kind {
	case "containers", "networks", "volumes":
		normalizedRef, err = validateDockerRef(ref)
	case "images":
		normalizedRef, err = validateDockerImage(ref)
	default:
		return dockerFailure(fmt.Errorf("不支持的 Docker 资源类型: %s", kind)), nil
	}
	if err != nil {
		return dockerFailure(err), nil
	}
	output, commandErr := m.runDocker(sessionID, []string{"inspect", normalizedRef}, dockerListTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr)), nil
	}
	items, parseErr := parseDockerJSONArray(output)
	if parseErr != nil {
		return dockerFailure(parseErr), nil
	}
	result := dockerResult(true, "", "", false)
	result["raw"] = output
	if len(items) > 0 {
		result["item"] = items[0]
	}
	return result, nil
}

// dockerOperationMutates 标记会改变远端容器、镜像、网络、卷、文件或守护进程配置的操作。
// 这些操作在执行开始时锁定一次引擎，并校验前端声明的期望引擎，避免 engine.select
// 并发切换后把旧页面针对 Docker 的请求执行到 Podman（或反过来）。
func dockerOperationMutates(action string) bool {
	switch action {
	case "container.start", "container.stop", "container.restart", "container.pause", "container.unpause", "container.kill",
		"container.rename", "container.remove", "container.prune", "container.create", "container.update",
		"image.pull", "image.remove", "image.prune", "image.export", "image.import",
		"network.create", "network.remove", "network.prune",
		"volume.create", "volume.remove", "volume.prune",
		"compose.save", "compose.up", "compose.down", "compose.remove",
		"registry.save":
		return true
	}
	return false
}

// DockerOperation 统一执行所有修改类操作。
func (m *SSHManager) DockerOperation(sessionID string, action string, params map[string]interface{}) (map[string]interface{}, error) {
	var engine containerEngine
	if dockerOperationMutates(action) {
		var engineErr error
		engine, engineErr = m.containerEngine(sessionID)
		if engineErr != nil {
			// 探测失败也要保留错误码与通道繁忙分类，前端才能给出可重试的本地化提示，
			// 不能降级成无码的 dockerFailure。
			return dockerResult(false, dockerErrorCode("", engineErr), dockerErrorMessage("", engineErr), isChannelOpenUnavailableError(engineErr)), nil
		}
		if err := validateExpectedContainerEngine(engine, params); err != nil {
			return dockerFailure(err), nil
		}
	}
	switch action {
	case "engine.info":
		return m.containerEngineInfo(sessionID), nil
	case "engine.select":
		return m.selectContainerEngine(sessionID, dockerParamString(params, "engine")), nil
	case "engine.transfer":
		// 终端重连后换了 id（根标签页已关闭时，剩下的第一个标签页顶替根终端）：把 params.from
		// 指出的旧 id 上明确选择的偏好转到 sessionID，后端同时回收旧 id 的记录。
		if err := m.transferContainerEnginePreference(dockerParamString(params, "from"), sessionID); err != nil {
			return dockerFailure(err), nil
		}
		return dockerResult(true, "", "", false), nil
	case "engine.forget":
		// 终端 id 退役之后（终端自己结束、重连时未能重开）回收它们留下的引擎状态。这些终端
		// 已经不在，不需要断开；也不能走 DisconnectAndForget，那会连带清掉所属连接的重连记录。
		// sessionID 不参与：动作不依赖任何在线会话。
		ids := dockerParamStringList(params, "ids")
		if len(ids) == 0 {
			return dockerFailure(fmt.Errorf("终端 id 不能为空")), nil
		}
		for _, id := range ids {
			m.forgetContainerEngineState(id)
		}
		return dockerResult(true, "", "", false), nil
	case "container.start", "container.stop", "container.restart", "container.pause", "container.unpause", "container.kill":
		return m.dockerContainerSimpleAction(sessionID, engine, action, params), nil
	case "container.rename":
		return m.dockerContainerRename(sessionID, engine, params), nil
	case "container.remove":
		ref, err := dockerParamRef(params, "id")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"rm", "-f", ref}, dockerActionTimeout), nil
	case "container.prune":
		return m.runDockerActionWithEngine(sessionID, engine, []string{"container", "prune", "-f"}, dockerPruneTimeout), nil
	case "container.create":
		return m.dockerContainerCreate(sessionID, engine, params), nil
	case "container.update":
		return m.dockerContainerUpdate(sessionID, engine, params), nil
	case "container.logs":
		return m.dockerContainerLogs(sessionID, params), nil
	case "container.stats":
		return m.dockerContainerStats(sessionID), nil
	case "image.pull":
		ref, err := dockerParamImage(params, "ref")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"pull", ref}, dockerPullTimeout), nil
	case "image.remove":
		ref, err := dockerParamImage(params, "ref")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"rmi", ref}, dockerActionTimeout), nil
	case "image.prune":
		return m.dockerImagePrune(sessionID, engine, dockerParamBool(params, "all")), nil
	case "image.export":
		return m.dockerImageExport(sessionID, engine, params), nil
	case "image.import":
		return m.dockerImageImport(sessionID, engine, params), nil
	case "image.updates":
		return m.dockerImageUpdates(sessionID), nil
	case "network.create":
		return m.dockerNetworkCreate(sessionID, engine, params), nil
	case "network.remove":
		ref, err := dockerParamRef(params, "id")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"network", "rm", ref}, dockerActionTimeout), nil
	case "network.prune":
		return m.runDockerActionWithEngine(sessionID, engine, []string{"network", "prune", "-f"}, dockerPruneTimeout), nil
	case "volume.create":
		return m.dockerVolumeCreate(sessionID, engine, params), nil
	case "volume.remove":
		ref, err := dockerParamRef(params, "name")
		if err != nil {
			return dockerFailure(err), nil
		}
		return m.runDockerActionWithEngine(sessionID, engine, []string{"volume", "rm", ref}, dockerActionTimeout), nil
	case "volume.prune":
		return m.dockerVolumePrune(sessionID, engine), nil
	case "compose.save":
		return m.dockerComposeSave(sessionID, engine, params), nil
	case "compose.up":
		return m.dockerComposeUp(sessionID, engine, params), nil
	case "compose.down":
		return m.dockerComposeDown(sessionID, engine, params), nil
	case "compose.remove":
		return m.dockerComposeRemove(sessionID, engine, params), nil
	case "compose.browse":
		return m.dockerComposeBrowse(sessionID, params), nil
	case "registry.info":
		return m.dockerRegistryInfo(sessionID), nil
	case "registry.save":
		return m.dockerRegistrySave(sessionID, engine, params), nil
	}
	return dockerFailure(fmt.Errorf("不支持的操作: %s", action)), nil
}

// dockerContainerStats 返回一次性的 docker stats 快照（--no-stream，不常驻）。
func (m *SSHManager) dockerContainerStats(sessionID string) map[string]interface{} {
	engine, engineErr := m.containerEngine(sessionID)
	if engineErr != nil {
		result := dockerResult(false, dockerErrorCode("", engineErr), dockerErrorMessage("", engineErr), isChannelOpenUnavailableError(engineErr))
		result["items"] = []interface{}{}
		return result
	}
	output, err := m.runDockerWithEngine(sessionID, engine, dockerStatsArgsForEngine(engine), dockerListTimeout)
	if err != nil {
		result := dockerResult(false, dockerErrorCode(output, err), dockerErrorMessage(output, err), isChannelOpenUnavailableError(err))
		result["items"] = []interface{}{}
		return result
	}
	items, parseErr := parseDockerStatsOutput(engine, output)
	if parseErr != nil {
		result := dockerResult(false, "", strings.TrimSpace(parseErr.Error()), false)
		result["items"] = []interface{}{}
		return result
	}
	result := dockerResult(true, "", "", false)
	result["items"] = dockerItemsToInterface(items)
	return result
}

func dockerParamString(params map[string]interface{}, key string) string {
	if params == nil {
		return ""
	}
	return strings.TrimSpace(toDockerString(params[key]))
}

func toDockerString(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return typed
	case fmt.Stringer:
		return typed.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(value)
	}
}

func dockerParamRef(params map[string]interface{}, key string) (string, error) {
	return validateDockerRef(dockerParamString(params, key))
}

func dockerParamImage(params map[string]interface{}, key string) (string, error) {
	return validateDockerImage(dockerParamString(params, key))
}

func (m *SSHManager) dockerContainerSimpleAction(sessionID string, engine containerEngine, action string, params map[string]interface{}) map[string]interface{} {
	ref, err := dockerParamRef(params, "id")
	if err != nil {
		return dockerFailure(err)
	}
	verb := strings.TrimPrefix(action, "container.")
	return m.runDockerActionWithEngine(sessionID, engine, []string{verb, ref}, dockerActionTimeout)
}

func (m *SSHManager) dockerContainerRename(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	ref, err := dockerParamRef(params, "id")
	if err != nil {
		return dockerFailure(err)
	}
	name, err := validateDockerRef(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(fmt.Errorf("新名称非法"))
	}
	return m.runDockerActionWithEngine(sessionID, engine, []string{"rename", ref, name}, dockerActionTimeout)
}

func (m *SSHManager) dockerContainerCreate(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	spec, err := dockerSpecFromParams(params["spec"])
	if err != nil {
		return dockerFailure(err)
	}
	args, err := buildDockerRunArgs(spec)
	if err != nil {
		return dockerFailure(err)
	}
	return m.runDockerActionWithEngine(sessionID, engine, args, dockerTransferTimeout)
}

// dockerContainerUpdate 重建容器：旧容器改名保留，新容器启动成功后才删除；
// 新容器失败时恢复旧名称与运行状态，避免镜像/参数错误直接丢失容器。
func (m *SSHManager) dockerContainerUpdate(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	if engine.Kind == containerEnginePodman {
		// Podman inspect 的 Entrypoint 等字段与 Docker 类型不同，直接沿用
		// Docker 的重建逻辑会有静默改配置风险；在补齐 Podman 专用复刻前
		// 明确拒绝，避免停止或重命名现有容器。
		return dockerResult(false, containerUpdateUnsupported, "当前使用 Podman，暂不支持编辑并重建容器；现有容器未做任何修改，请创建新容器替代。", false)
	}
	ref, err := dockerParamRef(params, "id")
	if err != nil {
		return dockerFailure(err)
	}
	spec, err := dockerSpecFromParams(params["spec"])
	if err != nil {
		return dockerFailure(err)
	}
	inspectOutput, infoErr := m.runDockerWithEngine(sessionID, engine, []string{"inspect", ref}, dockerActionTimeout)
	if infoErr != nil {
		return dockerResult(false, dockerErrorCode(inspectOutput, infoErr), dockerErrorMessage(inspectOutput, infoErr), isChannelOpenUnavailableError(infoErr))
	}
	inspect, parseErr := parseDockerInspectContainer(inspectOutput)
	if parseErr != nil {
		return dockerFailure(fmt.Errorf("无法读取容器状态，已取消更新: %w", parseErr))
	}
	oldName := strings.TrimPrefix(strings.TrimSpace(inspect.Name), "/")
	if oldName == "" {
		return dockerFailure(fmt.Errorf("无法读取容器名称，已取消更新"))
	}
	wasRunning := inspect.State.Running || inspect.State.Restarting
	if inspect.HostConfig.AutoRemove {
		// --rm 容器一停止就被 Docker 删除，无法保留旧容器做回滚。
		return dockerFailure(fmt.Errorf("该容器启用了自动删除（--rm），不支持编辑更新，请手动重建"))
	}
	if strings.TrimSpace(spec.Name) == "" {
		spec.Name = oldName
	}
	oldShortID := dockerShortContainerID(inspect.ID)
	if spec.Hostname != "" && inspect.Config.Hostname == oldShortID && spec.Hostname == inspect.Config.Hostname {
		// Docker 默认把短 ID 作为 hostname；重建时不应把旧 ID 固定成显式 hostname。
		spec.Hostname = ""
	}
	if spec.RestartPolicy == inspect.HostConfig.RestartPolicy.Name &&
		spec.RestartPolicy == "on-failure" && inspect.HostConfig.RestartPolicy.MaximumRetryCount > 0 {
		spec.RestartPolicy = "on-failure:" + strconv.Itoa(inspect.HostConfig.RestartPolicy.MaximumRetryCount)
	}
	imageChanged := strings.TrimSpace(spec.Image) != strings.TrimSpace(inspect.Config.Image)
	if imageChanged {
		// 改镜像时不要冻结旧镜像的入口点和健康检查，让新镜像默认配置生效。
		spec.Entrypoint = nil
		spec.ClearEntrypoint = false
	} else if inspect.Config.Entrypoint != nil {
		spec.Entrypoint = append([]string(nil), inspect.Config.Entrypoint...)
		spec.ClearEntrypoint = len(inspect.Config.Entrypoint) == 0
	} else {
		spec.Entrypoint = nil
		spec.ClearEntrypoint = false
	}
	networkPlan, planErr := planDockerUpdateNetwork(inspect, spec)
	if planErr != nil {
		return dockerFailure(planErr)
	}
	if hostnameErr := resolveDockerUpdateHostname(inspect, &spec, networkPlan.PrimaryNetwork); hostnameErr != nil {
		return dockerFailure(hostnameErr)
	}
	spec.Network = networkPlan.PrimaryNetwork
	spec.NetworkGwPriority = networkPlan.PrimaryGwPriority
	preservedInspect := inspect
	expectedImageID := ""
	if imageChanged {
		preservedInspect.Config.Healthcheck = nil
		preservedInspect.Config.ExposedPorts = nil
	} else if dockerHealthcheckIsExecForm(inspect.Config.Healthcheck) {
		// Docker CLI 的 --health-cmd 只能写 CMD-SHELL，exec 形式只能省略 Test、
		// 让 daemon 从镜像回填。Test 与镜像一致时置空 Test，时间/重试字段仍按
		// 原值传递；同时记下镜像 ID，创建后核对实际镜像，避免标签在更新期间漂移。
		imageID, imageHealth, healthErr := m.dockerImageHealthcheck(sessionID, engine, spec.Image)
		if healthErr != nil {
			return dockerResult(false, "", "读取镜像健康检查失败，已取消更新: "+healthErr.Error(), isChannelOpenUnavailableError(healthErr))
		}
		if dockerHealthcheckCanInheritExecTest(inspect.Config.Healthcheck, imageHealth) {
			health := *preservedInspect.Config.Healthcheck
			health.Test = nil
			preservedInspect.Config.Healthcheck = &health
			expectedImageID = imageID
		}
	}
	extraArgs, preserveErr := dockerPreservedCreateArgs(preservedInspect, &spec)
	if preserveErr != nil {
		return dockerFailure(preserveErr)
	}
	args, err := buildDockerRunArgsWithExtra(spec, extraArgs)
	if err != nil {
		return dockerFailure(err)
	}
	// 无论快照时是否在运行都必须 stop：inspect 之后旧容器可能被外部启动，
	// 直接 rename/create 会让新容器保持停止，并把运行中的旧容器备份强删。
	if output, stopErr := m.runDockerWithEngine(sessionID, engine, []string{"stop", ref}, dockerActionTimeout); stopErr != nil {
		if !dockerStopAlreadyStopped(output, stopErr) {
			return dockerResult(false, dockerErrorCode(output, stopErr), dockerErrorMessage(output, stopErr), isChannelOpenUnavailableError(stopErr))
		}
	}
	backupName := oldName + ".lumeterm-old-" + strconv.FormatInt(time.Now().Unix(), 10)
	if output, renameErr := m.runDockerWithEngine(sessionID, engine, []string{"rename", ref, backupName}, dockerActionTimeout); renameErr != nil {
		recovery := ""
		if wasRunning {
			startOutput, startErr := m.runDockerWithEngine(sessionID, engine, []string{"start", ref}, dockerActionTimeout)
			if startErr != nil {
				recovery = "\n原容器重新启动失败: " + dockerErrorMessage(startOutput, startErr)
			}
		}
		return dockerResult(false, dockerErrorCode(output, renameErr), "备份旧容器失败，已取消更新\n"+dockerErrorMessage(output, renameErr)+recovery, isChannelOpenUnavailableError(renameErr))
	}
	// 先 create 拿到本次容器的 ID，再 start；失败清理只按这个 ID，绝不碰同名容器。
	createArgs := append([]string{"create"}, args[2:]...)
	createOutput, createErr := m.runDockerWithEngine(sessionID, engine, createArgs, dockerTransferTimeout)
	if createErr != nil {
		return dockerResult(false, dockerErrorCode(createOutput, createErr), dockerErrorMessage(createOutput, createErr)+m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning), isChannelOpenUnavailableError(createErr))
	}
	newID := lastDockerContainerID(createOutput)
	if newID == "" {
		// create 成功但没解析到 ID 时，按本次指定的名称清理新容器，避免它占住原名导致恢复失败。
		_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", spec.Name}, dockerActionTimeout)
		return dockerFailure(fmt.Errorf("无法确认新容器 ID，已取消更新%s", m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning)))
	}
	if expectedImageID != "" {
		imageOutput, imageErr := m.runDockerWithEngine(sessionID, engine, []string{"inspect", "-f", "{{.Image}}", newID}, dockerActionTimeout)
		actualImageID := strings.TrimSpace(imageOutput)
		if imageErr != nil || actualImageID != expectedImageID {
			_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
			message := "镜像在更新期间发生变化，已取消更新"
			if imageErr != nil {
				message += ": " + dockerErrorMessage(imageOutput, imageErr)
			} else if actualImageID != "" {
				message += "（实际镜像 " + actualImageID + "）"
			}
			return dockerFailure(fmt.Errorf("%s%s", message, m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning)))
		}
	}
	if connectErr := m.connectDockerUpdateNetworks(sessionID, engine, newID, networkPlan); connectErr != nil {
		_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
		return dockerFailure(fmt.Errorf("新容器连接原网络失败: %v%s", connectErr, m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning)))
	}
	if !wasRunning {
		if names := dockerUpdateNetworkNames(networkPlan); len(names) > 0 {
			args := append([]string{"network", "inspect", "--format", "{{.Name}}"}, names...)
			checkOutput, checkErr := m.runDockerWithEngine(sessionID, engine, args, dockerActionTimeout)
			if checkErr != nil {
				_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
				return dockerResult(false, dockerErrorCode(checkOutput, checkErr), "新容器网络配置校验失败: "+dockerErrorMessage(checkOutput, checkErr)+m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning), isChannelOpenUnavailableError(checkErr))
			}
		}
	}
	if wasRunning {
		if startOutput, startErr := m.runDockerWithEngine(sessionID, engine, []string{"start", newID}, dockerActionTimeout); startErr != nil {
			_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
			return dockerResult(false, dockerErrorCode(startOutput, startErr), "新容器启动失败"+dockerErrorMessage(startOutput, startErr)+m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning), isChannelOpenUnavailableError(startErr))
		}
		// docker start 成功不代表服务可用：容器可能在入口点/依赖错误后立即退出。
		// 一次性任务正常执行完退出码 0 属于成功，不能按失败回滚。
		time.Sleep(800 * time.Millisecond)
		stateOutput, stateErr := m.runDockerWithEngine(sessionID, engine, []string{"inspect", "-f", "{{.State.Status}}|{{.State.ExitCode}}", newID}, dockerActionTimeout)
		if !dockerReplacementStartedSuccessfully(stateOutput, stateErr) {
			_, _ = m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", newID}, dockerActionTimeout)
			message := "新容器启动后未保持运行，已回滚"
			if stateErr != nil {
				message += ": " + dockerErrorMessage(stateOutput, stateErr)
			}
			return dockerFailure(fmt.Errorf("%s%s", message, m.restoreContainer(sessionID, engine, backupName, oldName, wasRunning)))
		}
	}
	cleanupMessage := ""
	if output, removeErr := m.runDockerWithEngine(sessionID, engine, []string{"rm", "-f", backupName}, dockerActionTimeout); removeErr != nil {
		cleanupMessage = "旧容器备份清理失败，请手动删除 " + backupName + ": " + dockerErrorMessage(output, removeErr)
	}
	result := dockerResult(true, "", "", false)
	result["output"] = newID
	if cleanupMessage != "" {
		result["message"] = cleanupMessage
	}
	return result
}

// dockerStopAlreadyStopped 判断 docker stop 是否只是因为容器原本已停止而失败。
// 新版 daemon 返回 304 "container is already stopped"，旧版/其他路径可能返回
// "is not running"；两者都表示目标状态已经满足，可以继续更新。
func dockerStopAlreadyStopped(output string, err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(output + " " + err.Error())
	return strings.Contains(message, "is not running") || strings.Contains(message, "already stopped")
}

func dockerReplacementStartedSuccessfully(stateOutput string, err error) bool {
	if err != nil {
		return false
	}
	parts := strings.SplitN(strings.TrimSpace(stateOutput), "|", 2)
	if len(parts) != 2 {
		return false
	}
	status := strings.TrimSpace(parts[0])
	exitCode := strings.TrimSpace(parts[1])
	if status == "running" || status == "restarting" {
		return true
	}
	return status == "exited" && exitCode == "0"
}

// restoreContainer 把备份容器改回原名并按原状态启动；返回给用户看的恢复结果。
func (m *SSHManager) restoreContainer(sessionID string, engine containerEngine, backupName string, oldName string, wasRunning bool) string {
	if _, restoreErr := m.runDockerWithEngine(sessionID, engine, []string{"rename", backupName, oldName}, dockerActionTimeout); restoreErr != nil {
		return "\n原容器恢复失败，请手动执行 docker rename " + backupName + " " + oldName
	}
	if wasRunning {
		if output, startErr := m.runDockerWithEngine(sessionID, engine, []string{"start", oldName}, dockerActionTimeout); startErr != nil {
			return "\n原容器已恢复名称，但重新启动失败: " + dockerErrorMessage(output, startErr)
		}
	}
	return "\n已恢复原容器"
}

// lastDockerContainerID 取 docker create 输出的最后一行容器 ID。
func lastDockerContainerID(output string) string {
	fields := strings.Fields(output)
	for index := len(fields) - 1; index >= 0; index-- {
		value := fields[index]
		if len(value) >= 12 && len(value) <= 64 && dockerRefPattern.MatchString(value) {
			return value
		}
	}
	return ""
}

func (m *SSHManager) dockerContainerLogs(sessionID string, params map[string]interface{}) map[string]interface{} {
	ref, err := dockerParamRef(params, "id")
	if err != nil {
		return dockerFailure(err)
	}
	tail := 500
	if raw, ok := params["tail"]; ok {
		if parsed := int(toDockerFloat(raw)); parsed > 0 {
			tail = parsed
		}
	}
	if tail > 5000 {
		tail = 5000
	}
	command, commandBuildErr := m.dockerCommandForSession(sessionID, []string{"logs", "--tail", strconv.Itoa(tail), ref})
	if commandBuildErr != nil {
		return dockerResult(false, dockerErrorCode("", commandBuildErr), dockerErrorMessage("", commandBuildErr), isChannelOpenUnavailableError(commandBuildErr))
	}
	command += " 2>&1"
	output, commandErr := m.runDockerShell(sessionID, command, dockerActionTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	result := dockerResult(true, "", "", false)
	result["output"] = output
	return result
}

func toDockerFloat(value interface{}) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed
		}
	case string:
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64); err == nil {
			return parsed
		}
	}
	return 0
}

// dockerParseIntValue 严格解析整数字段。空值只在 allowEmpty 时视为 0，
// 避免把 "808O"、负端口等输入静默当成“随机端口”。
func dockerParseIntValue(value interface{}, allowEmpty bool) (int64, error) {
	switch typed := value.(type) {
	case nil:
		if allowEmpty {
			return 0, nil
		}
		return 0, fmt.Errorf("数值为空")
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			if allowEmpty {
				return 0, nil
			}
			return 0, fmt.Errorf("数值为空")
		}
		parsed, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return 0, err
		}
		return parsed, nil
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed != math.Trunc(typed) {
			return 0, fmt.Errorf("数值必须是整数")
		}
		if typed > float64(1<<62) || typed < -float64(1<<62) {
			return 0, fmt.Errorf("数值超出范围")
		}
		return int64(typed), nil
	case float32:
		return dockerParseIntValue(float64(typed), allowEmpty)
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case int32:
		return int64(typed), nil
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, err
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("数值类型非法")
	}
}

// dockerImageTarName 用稳定散列后缀区分清理后同名的镜像引用（team/app:1 与 team_app:1）。
func dockerImageTarName(ref string) string {
	fileName := strings.NewReplacer("/", "_", ":", "_", "@", "_").Replace(ref)
	fileName = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		default:
			return '_'
		}
	}, fileName)
	if fileName == "" {
		fileName = "image"
	}
	sum := sha256.Sum256([]byte(ref))
	return fileName + "-" + hex.EncodeToString(sum[:4])
}

func (m *SSHManager) dockerImageExport(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	ref, err := dockerParamImage(params, "ref")
	if err != nil {
		return dockerFailure(err)
	}
	dir, err := validateDockerRemotePath(dockerParamString(params, "dir"))
	if err != nil {
		return dockerFailure(err)
	}
	target := path.Join(dir, dockerImageTarName(ref)+".tar")
	saveCommand := engine.command([]string{"save", "-o", target, ref})
	command := "mkdir -p " + shellQuotePath(dir) + " && " + saveCommand
	output, commandErr := m.runDockerShell(sessionID, command, dockerTransferTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	result := dockerResult(true, "", "", false)
	result["path"] = target
	return result
}

func (m *SSHManager) dockerImageImport(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	target, err := validateDockerRemotePath(dockerParamString(params, "path"))
	if err != nil {
		return dockerFailure(err)
	}
	return m.runDockerActionWithEngine(sessionID, engine, []string{"load", "-i", target}, dockerTransferTimeout)
}

func (m *SSHManager) dockerNetworkCreate(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	args, err := buildDockerNetworkCreateArgs(engine, params)
	if err != nil {
		return dockerFailure(err)
	}
	return m.runDockerActionWithEngine(sessionID, engine, args, dockerActionTimeout)
}

func dockerParamBool(params map[string]interface{}, key string) bool {
	if params == nil {
		return false
	}
	switch typed := params[key].(type) {
	case bool:
		return typed
	case string:
		return typed == "true"
	case float64:
		return typed != 0
	}
	return false
}

func dockerParamKeyValues(params map[string]interface{}, key string) []DockerKeyValue {
	if params == nil {
		return nil
	}
	raw, ok := params[key]
	if !ok || raw == nil {
		return nil
	}
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	items := make([]DockerKeyValue, 0, len(list))
	for _, entry := range list {
		mapped, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		keyValue := DockerKeyValue{
			Key:   strings.TrimSpace(toDockerString(dockerMapValue(mapped, "Key", "key"))),
			Value: toDockerString(dockerMapValue(mapped, "Value", "value")),
		}
		if keyValue.Key == "" {
			continue
		}
		items = append(items, keyValue)
	}
	return items
}

func dockerMapValue(mapped map[string]interface{}, keys ...string) interface{} {
	for _, key := range keys {
		if value, ok := mapped[key]; ok {
			return value
		}
	}
	return nil
}

func (m *SSHManager) dockerVolumeCreate(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	name, err := validateDockerRef(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(fmt.Errorf("卷名称非法"))
	}
	driver := strings.TrimSpace(dockerParamString(params, "driver"))
	if driver == "" {
		driver = "local"
	}
	if !dockerRefPattern.MatchString(driver) {
		return dockerFailure(fmt.Errorf("卷驱动非法"))
	}
	args := []string{"volume", "create", "--driver", driver}
	for _, item := range dockerParamKeyValues(params, "labels") {
		args = append(args, "--label", item.Key+"="+item.Value)
	}
	for _, item := range dockerParamKeyValues(params, "options") {
		args = append(args, "--opt", item.Key+"="+item.Value)
	}
	args = append(args, name)
	return m.runDockerActionWithEngine(sessionID, engine, args, dockerActionTimeout)
}

func dockerAPIVersionAtLeast(version string, wantMajor int, wantMinor int) bool {
	trimmed := strings.TrimPrefix(strings.TrimSpace(version), "v")
	parts := strings.SplitN(trimmed, ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, majorErr := strconv.Atoi(parts[0])
	minor, minorErr := strconv.Atoi(parts[1])
	if majorErr != nil || minorErr != nil {
		return false
	}
	return major > wantMajor || (major == wantMajor && minor >= wantMinor)
}

func dockerSpecFromParams(raw interface{}) (DockerContainerSpec, error) {
	var spec DockerContainerSpec
	mapped, ok := raw.(map[string]interface{})
	if !ok || mapped == nil {
		return spec, fmt.Errorf("容器参数为空")
	}
	spec.Name = dockerParamString(mapped, "name")
	spec.Image = dockerParamString(mapped, "image")
	spec.Command = toDockerString(mapped["command"])
	spec.RestartPolicy = dockerParamString(mapped, "restartPolicy")
	spec.TTY = dockerParamBool(mapped, "tty")
	spec.OpenStdin = dockerParamBool(mapped, "openStdin")
	spec.AutoRemove = dockerParamBool(mapped, "autoRemove")
	spec.Privileged = dockerParamBool(mapped, "privileged")
	spec.Init = dockerParamBool(mapped, "init")
	spec.ReadOnlyRootfs = dockerParamBool(mapped, "readOnlyRootfs")
	spec.Hostname = dockerParamString(mapped, "hostname")
	spec.Network = dockerParamString(mapped, "network")
	spec.NetworkMode = dockerParamString(mapped, "networkMode")
	spec.StaticIP = dockerParamString(mapped, "staticIP")
	if spec.StaticIP == "" {
		spec.StaticIP = dockerParamString(mapped, "staticIp")
	}
	spec.StaticIPv6 = dockerParamString(mapped, "staticIPv6")
	if spec.StaticIPv6 == "" {
		spec.StaticIPv6 = dockerParamString(mapped, "staticIp6")
	}
	if list, ok := mapped["entrypoint"].([]interface{}); ok {
		for _, entry := range list {
			if value := strings.TrimSpace(toDockerString(entry)); value != "" {
				spec.Entrypoint = append(spec.Entrypoint, value)
			}
		}
	}
	spec.NetworkAliases = dockerToStringSlice(mapped["networkAliases"])
	spec.DNS = dockerToStringSlice(mapped["dns"])
	spec.ExtraHosts = dockerToStringSlice(mapped["extraHosts"])
	spec.Devices = dockerToStringSlice(mapped["devices"])
	if list, ok := mapped["ports"].([]interface{}); ok {
		for _, entry := range list {
			portMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			hostPort, parseErr := dockerParseIntValue(dockerMapValue(portMap, "Host", "host"), true)
			if parseErr != nil || hostPort < 0 || hostPort > 65535 {
				return spec, fmt.Errorf("宿主端口非法")
			}
			containerPort, parseErr := dockerParseIntValue(dockerMapValue(portMap, "Container", "container"), false)
			if parseErr != nil || containerPort < 1 || containerPort > 65535 {
				return spec, fmt.Errorf("容器端口非法")
			}
			spec.Ports = append(spec.Ports, DockerPortSpec{
				Host:      int(hostPort),
				Container: int(containerPort),
				Protocol:  strings.TrimSpace(toDockerString(dockerMapValue(portMap, "Protocol", "protocol"))),
				HostIP:    strings.TrimSpace(toDockerString(dockerMapValue(portMap, "HostIP", "HostIp", "hostIP", "hostIp"))),
			})
		}
	}
	if list, ok := mapped["volumes"].([]interface{}); ok {
		for _, entry := range list {
			mountMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			spec.Volumes = append(spec.Volumes, DockerVolumeMountSpec{
				Host:      strings.TrimSpace(toDockerString(dockerMapValue(mountMap, "Host", "host"))),
				Container: strings.TrimSpace(toDockerString(dockerMapValue(mountMap, "Container", "container"))),
				Mode:      strings.TrimSpace(toDockerString(dockerMapValue(mountMap, "Mode", "mode"))),
			})
		}
	}
	if list, ok := mapped["env"].([]interface{}); ok {
		for _, entry := range list {
			envMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			spec.Env = append(spec.Env, DockerKeyValue{
				Key:   strings.TrimSpace(toDockerString(dockerMapValue(envMap, "Key", "key"))),
				Value: toDockerString(dockerMapValue(envMap, "Value", "value")),
			})
		}
	}
	if list, ok := mapped["labels"].([]interface{}); ok {
		for _, entry := range list {
			labelMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			spec.Labels = append(spec.Labels, DockerKeyValue{
				Key:   strings.TrimSpace(toDockerString(dockerMapValue(labelMap, "Key", "key"))),
				Value: toDockerString(dockerMapValue(labelMap, "Value", "value")),
			})
		}
	}
	if list, ok := mapped["ulimits"].([]interface{}); ok {
		for _, entry := range list {
			limitMap, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			soft, parseErr := dockerParseIntValue(dockerMapValue(limitMap, "Soft", "soft"), true)
			if parseErr != nil {
				return spec, fmt.Errorf("Ulimit Soft 数值非法")
			}
			hard, parseErr := dockerParseIntValue(dockerMapValue(limitMap, "Hard", "hard"), true)
			if parseErr != nil {
				return spec, fmt.Errorf("Ulimit Hard 数值非法")
			}
			spec.Ulimits = append(spec.Ulimits, DockerUlimitSpec{
				Name: strings.TrimSpace(toDockerString(dockerMapValue(limitMap, "Name", "name"))),
				Soft: soft,
				Hard: hard,
			})
		}
	}
	return spec, nil
}

func dockerToStringSlice(raw interface{}) []string {
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	items := make([]string, 0, len(list))
	for _, entry := range list {
		value := strings.TrimSpace(toDockerString(entry))
		if value != "" {
			items = append(items, value)
		}
	}
	return items
}
