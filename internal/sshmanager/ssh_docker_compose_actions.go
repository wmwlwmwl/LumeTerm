package sshmanager

import (
	"fmt"
	"path"
	"strings"
)

func (m *SSHManager) dockerComposeSave(sessionID string, engine containerEngine, params map[string]interface{}) (result map[string]interface{}) {
	name, err := validateDockerComposeName(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(err)
	}
	if dockerParamBool(params, "registerOnly") {
		// 新建表单的 compose 文件已成功写入、仅位置记录失败时，重试只补登记，不重写文件；
		// 否则 createOnly 会因为同名配置已存在而永远挡住重试。
		return m.registerDockerComposeProject(sessionID, name, params)
	}
	content := toDockerString(params["content"])
	if strings.TrimSpace(content) == "" {
		return dockerFailure(fmt.Errorf("compose 文件内容为空"))
	}
	if len(content) > dockerMaxComposeSize {
		return dockerFailure(fmt.Errorf("compose 文件过大"))
	}
	// envContent 为原始 .env 文本（保留多行引号等写法）；envs 仅作为旧调用方的兼容回退。
	// 没有 envContent/envs 时不写 .env，避免任何调用方漏字段时把已有 .env 清空。
	writeEnv := dockerParamBool(params, "writeEnv")
	envContent := ""
	shouldWriteEnv := false
	if writeEnv {
		if raw, ok := params["envContent"]; ok {
			envContent = toDockerString(raw)
			shouldWriteEnv = true
		} else if raw, ok := params["envs"]; ok && raw != nil {
			var envBuilder strings.Builder
			for _, item := range dockerParamKeyValues(params, "envs") {
				envBuilder.WriteString(item.Key)
				envBuilder.WriteString("=")
				envBuilder.WriteString(item.Value)
				envBuilder.WriteString("\n")
			}
			envContent = envBuilder.String()
			shouldWriteEnv = true
		}
	}
	if len(envContent) > dockerMaxEnvSize {
		return dockerFailure(fmt.Errorf(".env 文件过大"))
	}
	dirExpr, err := composeDirExpr(params, name)
	if err != nil {
		return dockerFailure(err)
	}
	// 保存到编辑器实际读取的文件，避免托管目录里用 custom.yml 时改动写到默认文件。
	targetName := "docker-compose.yml"
	if fileName := strings.TrimSpace(dockerParamString(params, "fileName")); fileName != "" {
		if !dockerComposeFilePat.MatchString(fileName) {
			return dockerFailure(fmt.Errorf("compose 文件名非法"))
		}
		targetName = fileName
	}
	targetExpr := dirExpr + "/" + targetName
	envTargetExpr := dirExpr + "/.env"
	// 临时文件必须和目标在同一目录，mv 替换才是同一文件系统内的原子操作。
	fileDirExpr := dirExpr
	createOnly := dockerParamBool(params, "createOnly")
	if !createOnly {
		if editorTarget, editorEnv, editorDir, matched := composeEditorTargetExprs(params, targetName); matched {
			targetExpr, envTargetExpr, fileDirExpr = editorTarget, editorEnv, editorDir
		}
	}
	keepExternal := dockerParamBool(params, "keepExternal")
	if createOnly {
		releaseNameLock, lockErr := m.acquireDockerComposeNameLock(sessionID, name)
		if lockErr != nil {
			return dockerFailure(lockErr)
		}
		defer func() {
			releaseErr := releaseNameLock()
			if releaseErr == nil {
				return
			}
			lockMessage := "项目名称锁清理失败，同名创建可能暂时被占用: " + releaseErr.Error()
			if result == nil {
				result = dockerResult(false, "", lockMessage, false)
				return
			}
			if existing, _ := result["message"].(string); strings.TrimSpace(existing) != "" {
				result["message"] = existing + "\n" + lockMessage
			} else {
				result["message"] = lockMessage
			}
		}()
		if engine.Kind == containerEngineDocker || engine.composeListSupported() {
			statusOutput, statusErr := m.runDockerWithEngine(sessionID, engine, []string{"compose", "ls", "-a", "--format", "json"}, dockerListTimeout)
			if statusErr != nil {
				if code := dockerErrorCode(statusOutput, statusErr); engine.Kind == containerEngineDocker && code != "DOCKER_COMPOSE_UNAVAILABLE" {
					return dockerResult(false, code, "无法确认项目名是否已被占用: "+dockerErrorMessage(statusOutput, statusErr), isChannelOpenUnavailableError(statusErr))
				}
			} else {
				items, parseErr := parseDockerJSONArray(statusOutput)
				if parseErr != nil {
					if engine.Kind == containerEngineDocker {
						return dockerResult(false, "", "无法确认项目名是否已被占用: "+parseErr.Error(), false)
					}
				} else {
					for _, item := range items {
						if strings.TrimSpace(toDockerString(item["Name"])) == name {
							return dockerFailure(fmt.Errorf("项目已存在，请换一个名称"))
						}
					}
				}
			}
		}
		if engine.Kind == containerEnginePodman {
			// podman-compose 没有 `ls`（或其输出不可解析）时，继续用容器标签
			// 检查外部同名项目，避免创建出同名项目到不同目录。查询或解析失败
			// 都不能当作名称空闲继续创建，否则会在已有同名外部项目时静默创建
			// 第二份同名配置；有效的空列表才允许继续。
			output, psErr := m.runDockerWithEngine(sessionID, engine, []string{"ps", "-a", "--format", "json"}, dockerListTimeout)
			if psErr != nil {
				return dockerResult(false, dockerErrorCode(output, psErr), "无法确认项目名是否已被占用: "+dockerErrorMessage(output, psErr), isChannelOpenUnavailableError(psErr))
			}
			items, parseErr := parseDockerJSONArray(output)
			if parseErr != nil {
				return dockerResult(false, "", "无法确认项目名是否已被占用: "+parseErr.Error(), false)
			}
			for existing := range podmanComposeStatusFromContainerItems(items) {
				if existing == name {
					return dockerFailure(fmt.Errorf("项目已存在，请换一个名称"))
				}
			}
		}
		scanOutput, scanErr := m.runDockerShell(sessionID, composeListDirectoriesCommand(), dockerListTimeout)
		if scanErr != nil {
			return dockerResult(false, dockerErrorCode(scanOutput, scanErr), "无法确认项目名是否已被占用: "+dockerErrorMessage(scanOutput, scanErr), isChannelOpenUnavailableError(scanErr))
		}
		for _, line := range strings.Split(scanOutput, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if strings.TrimSpace(strings.SplitN(line, "\t", 2)[0]) == name {
				return dockerFailure(fmt.Errorf("项目已存在，请换一个名称"))
			}
		}
		records, recordErr := m.readDockerComposeProjectRecords(sessionID)
		if recordErr != nil {
			return dockerFailure(fmt.Errorf("无法读取自定义项目记录，已取消保存: %w", recordErr))
		}
		for _, record := range records {
			if record.Name == name {
				return dockerFailure(fmt.Errorf("项目已存在，请换一个名称"))
			}
		}
		existsOutput, existsErr := m.runDockerShell(sessionID, composeTargetExistsProbe(dirExpr, targetName), dockerListTimeout)
		if existsErr != nil {
			return dockerResult(false, dockerErrorCode(existsOutput, existsErr), dockerErrorMessage(existsOutput, existsErr), isChannelOpenUnavailableError(existsErr))
		}
		if strings.Contains(existsOutput, "yes") {
			return dockerFailure(fmt.Errorf("目标目录已存在 compose 配置文件，请换一个目录或项目名"))
		}
	}
	// 编辑器加载时的文件版本（前端随保存请求回传）。校验必须以加载时版本为基准：
	// 保存时重读会把编辑窗口内其他程序的修改当成“原文”，校验通过后草稿会静默覆盖
	// 那次修改。外部项目保存路径必须携带这两个版本。
	loadedYaml, hasLoadedYaml := "", false
	if raw, ok := params["originalContent"]; ok {
		loadedYaml = toDockerString(raw)
		hasLoadedYaml = true
	}
	loadedEnv, hasLoadedEnv := "", false
	if raw, ok := params["originalEnv"]; ok {
		loadedEnv = toDockerString(raw)
		hasLoadedEnv = true
	}
	loadedEnvExists := dockerParamBool(params, "originalEnvExists")
	if keepExternal && !createOnly && (!hasLoadedYaml || !hasLoadedEnv) {
		return dockerFailure(fmt.Errorf("缺少编辑器加载时的文件版本，请刷新项目后重试"))
	}
	if hasLoadedYaml && len(loadedYaml) > dockerMaxComposeSize {
		return dockerFailure(fmt.Errorf("加载时的 compose 文件过大，请刷新项目后重试"))
	}
	if hasLoadedEnv && len(loadedEnv) > dockerMaxEnvSize {
		return dockerFailure(fmt.Errorf("加载时的 .env 文件过大，请刷新项目后重试"))
	}
	originalExists, originalContent, originalErr := false, "", error(nil)
	envOriginalExists, envOriginalContent := false, ""
	if hasLoadedYaml && hasLoadedEnv {
		originalExists = true
		originalContent = loadedYaml
		envOriginalExists = loadedEnvExists
		envOriginalContent = loadedEnv
	} else if shouldWriteEnv {
		originalExists, originalContent, originalErr = m.readDockerRemoteFileExpr(sessionID, targetExpr)
		if originalErr != nil {
			return dockerFailure(fmt.Errorf("读取原 compose 文件失败，已取消保存: %w", originalErr))
		}
		envOriginalExists, envOriginalContent, originalErr = m.readDockerRemoteFileExpr(sessionID, envTargetExpr)
		if originalErr != nil {
			return dockerFailure(fmt.Errorf("读取原 .env 文件失败，已取消保存: %w", originalErr))
		}
	}
	if keepExternal && !createOnly {
		// 外部项目只允许在停止状态编辑；不能只信前端打开弹窗时的快照，
		// 写入前由服务端重新确认该项目没有运行/暂停/重启中的容器。
		if stopped, checkErr := m.dockerComposeProjectStopped(sessionID, engine, name); checkErr != nil {
			return dockerResult(false, dockerErrorCode("", checkErr), "无法确认外部项目是否已停止，已取消保存: "+checkErr.Error(), isChannelOpenUnavailableError(checkErr))
		} else if !stopped {
			return dockerResult(false, "", "外部项目仍有运行、暂停或重启中的容器，仅停止后可编辑配置文件", false)
		}
	}
	var output string
	var fileErr error
	if createOnly {
		output, fileErr = m.createDockerRemoteFileExclusive(sessionID, dirExpr, targetExpr, ".lumeterm-compose", content, dockerActionTimeout)
	} else if shouldWriteEnv || hasLoadedYaml {
		guard := dockerFileGuard{expectMissing: !originalExists}
		if originalExists {
			guard.expectedHash = sha256Hex(originalContent)
		}
		output, fileErr = m.writeDockerRemoteFileChecked(sessionID, fileDirExpr, targetExpr, ".lumeterm-compose", content, dockerActionTimeout, guard)
	} else {
		output, fileErr = m.writeDockerRemoteFileAtomic(sessionID, fileDirExpr, targetExpr, ".lumeterm-compose", content, dockerActionTimeout)
	}
	if fileErr != nil {
		return dockerResult(false, dockerErrorCode(output, fileErr), "写入 compose 文件失败\n"+dockerErrorMessage(output, fileErr), isChannelOpenUnavailableError(fileErr))
	}
	if shouldWriteEnv {
		envGuard := dockerFileGuard{expectMissing: !envOriginalExists}
		if envOriginalExists {
			envGuard.expectedHash = sha256Hex(envOriginalContent)
		}
		output, envErr := m.writeDockerRemoteFileChecked(sessionID, fileDirExpr, envTargetExpr, ".lumeterm-env", envContent, dockerActionTimeout, envGuard)
		if envErr != nil {
			rollbackStatus := m.rollbackDockerComposeFile(sessionID, fileDirExpr, targetExpr, originalContent, content, originalExists)
			if rollbackStatus == "" {
				rollbackStatus = "已回滚 compose 文件"
			}
			return dockerResult(false, dockerErrorCode(output, envErr), "写入 .env 失败\n"+dockerErrorMessage(output, envErr)+"\n"+rollbackStatus, isChannelOpenUnavailableError(envErr))
		}
	}
	result = dockerResult(true, "", "", false)
	// 新建项目无论是否位于默认托管目录都记录明确的配置文件路径，保证容器尚未
	// 创建（例如创建时未勾选立即启动）时卡片也能显式传 -f，不被后来出现的其它
	// 默认文件或 COMPOSE_FILE 影响。自定义目录同时依赖记录在未启动/down 后恢复条目。
	explicitDir := strings.TrimSpace(dockerParamString(params, "dir"))
	if !keepExternal && (createOnly || (explicitDir != "" && !isManagedComposeDir(explicitDir))) {
		if recordErr := m.saveDockerComposeProjectRecord(sessionID, name, dirExpr, targetName); recordErr != nil {
			if createOnly {
				// 文件写入与位置登记是两个独立步骤。新建项目时位置记录决定后续能否
				// 始终使用这份固定配置（自定义目录还决定能否重新出现在列表），所以
				// 登记失败不能返回 success；同时标出文件已写入，表单据此保留“仅补登记”重试。
				result["success"] = false
				result["fileSaved"] = true
				result["message"] = "compose 文件已保存，但记录项目位置失败: " + recordErr.Error() + "；请重试补登记项目位置，登记完成前不会启动项目"
				return result
			}
			result["message"] = "项目已保存，但记录项目位置失败: " + recordErr.Error()
		}
	}
	return result
}

// pullPodmanComposeImages 通过配置展开得到真实镜像引用，再逐个执行
// podman pull。强制拉取不做静默回退：即使服务同时配置了 build 和远程 image，
// 拉取失败也必须中止，不能把本地构建成功当成强制拉取成功。
func (m *SSHManager) pullPodmanComposeImages(sessionID string, engine containerEngine, dirExpr string, name string, fileFlags string) (string, error) {
	configOutput, configErr := m.runDockerShell(sessionID, composeShellCommandForEngine(engine, dirExpr, name, "config", "", fileFlags), dockerListTimeout)
	if configErr != nil {
		return configOutput, configErr
	}
	loadExtendsFile := func(file string) (string, error) {
		file = strings.TrimSpace(file)
		if file == "" || strings.ContainsAny(file, "\x00\n\r") {
			return "", fmt.Errorf("extends 文件路径非法")
		}
		clean := path.Clean(file)
		if strings.HasPrefix(clean, "/") {
			return m.runDockerShell(sessionID, "cat "+shellQuotePath(clean), dockerListTimeout)
		}
		if strings.HasPrefix(clean, "-") {
			clean = "./" + clean
		}
		return m.runDockerShell(sessionID, "cd "+dirExpr+" && cat "+shellQuotePath(clean), dockerListTimeout)
	}
	targets, parseErr := podmanComposeImagesFromConfigWithLoader(configOutput, loadExtendsFile)
	if parseErr != nil {
		return configOutput, parseErr
	}
	outputs := make([]string, 0, len(targets))
	for _, target := range targets {
		output, pullErr := m.runDockerWithEngine(sessionID, engine, []string{"pull", target.Image}, dockerComposeTimeout)
		if pullErr != nil {
			return output, pullErr
		}
		if trimmed := strings.TrimSpace(output); trimmed != "" {
			outputs = append(outputs, trimmed)
		}
	}
	return strings.Join(outputs, "\n"), nil
}

func (m *SSHManager) dockerComposeUp(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	name, err := validateDockerComposeName(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(err)
	}
	dirExpr, err := composeDirExpr(params, name)
	if err != nil {
		return dockerFailure(err)
	}
	fileFlags, err := composeFileFlags(params)
	if err != nil {
		return dockerFailure(err)
	}
	pullNeeded, upExtra := composeForcePullPlan(engine, dockerParamBool(params, "forcePull"))
	pullOutput := ""
	if pullNeeded {
		// 拉取失败时不继续启动，保持“强制拉取并启动”的语义。
		var pullErr error
		if engine.Kind == containerEnginePodman && engine.composeUsesPodmanCompose() {
			pullOutput, pullErr = m.pullPodmanComposeImages(sessionID, engine, dirExpr, name, fileFlags)
		} else {
			pullOutput, pullErr = m.runDockerShell(sessionID, composeShellCommandForEngine(engine, dirExpr, name, "pull", "", fileFlags), dockerComposeTimeout)
		}
		if pullErr != nil {
			return dockerResult(false, dockerErrorCode(pullOutput, pullErr), "强制拉取镜像失败\n"+dockerErrorMessage(pullOutput, pullErr), isChannelOpenUnavailableError(pullErr))
		}
	}
	command := composeShellCommandForEngine(engine, dirExpr, name, "up", " -d"+upExtra, fileFlags)
	output, commandErr := m.runDockerShell(sessionID, command, dockerComposeTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.TrimSpace(strings.TrimSpace(pullOutput) + "\n" + strings.TrimSpace(output))
	return result
}

func (m *SSHManager) dockerComposeDown(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	name, err := validateDockerComposeName(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(err)
	}
	dirExpr, err := composeDirExpr(params, name)
	if err != nil {
		return dockerFailure(err)
	}
	fileFlags, err := composeFileFlags(params)
	if err != nil {
		return dockerFailure(err)
	}
	// “停止项目”只停止容器，不删除容器/网络；删除项目由 compose.remove 负责 down。
	output, commandErr := m.runDockerShell(sessionID, composeShellCommandForEngine(engine, dirExpr, name, "stop", "", fileFlags), dockerComposeTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	result := dockerResult(true, "", "", false)
	result["output"] = strings.TrimSpace(output)
	return result
}

func (m *SSHManager) dockerComposeRemove(sessionID string, engine containerEngine, params map[string]interface{}) map[string]interface{} {
	name, err := validateDockerComposeName(dockerParamString(params, "name"))
	if err != nil {
		return dockerFailure(err)
	}
	dir := dockerParamString(params, "dir")
	dirExpr, err := composeDirExpr(params, name)
	if err != nil {
		return dockerFailure(err)
	}
	fileFlags, err := composeFileFlags(params)
	if err != nil {
		return dockerFailure(err)
	}
	// 删除重试要能识别“目录/配置已被上次删除移除、只剩记录没删掉”的残留记录：
	// readDockerComposeProjectRecords 会过滤掉这类记录，所以这里读取带存在状态的原始记录。
	states, stateErr := m.readDockerComposeProjectRecordStates(sessionID)
	if stateErr != nil {
		return dockerResult(false, dockerErrorCode("", stateErr), "读取自定义项目记录失败，已取消删除: "+stateErr.Error(), isChannelOpenUnavailableError(stateErr))
	}
	var matchedRecord *dockerComposeProjectRecord
	var matchedState *dockerComposeProjectRecordState
	matchedManagedRecord := false
	for index := range states {
		if dockerComposeRecordMatches(states[index].Record, name, dir) {
			matchedRecord = &states[index].Record
			matchedState = &states[index]
			// 必须与当前会话托管根的物理路径整路径比较：路径后缀匹配会把
			// /srv/archive/.lumeterm/docker/compose/demo 这类自定义目录误判成
			// 托管项目，删除时把整个目录连同用户其他数据移入回收站。
			if root, rootOk := m.managedComposeRoot(sessionID); rootOk {
				matchedManagedRecord = dockerComposeRecordIsManagedDir(states[index].Record, root)
			}
			break
		}
	}
	if matchedRecord != nil && strings.TrimSpace(dir) == "" {
		// 防止直接调用绑定且不传 dir 时在默认托管目录执行了错误的项目。
		dirExpr, err = composePathExpr(matchedRecord.Dir)
		if err != nil {
			return dockerFailure(err)
		}
	}
	var downOutput string
	var downErr error
	// down 没有成功执行时（目录已不在原位置、配置文件已不存在、目录里没有 compose 文件），
	// 不能只凭“文件不在”就推断上次删除已经停掉项目：它们也可能是在项目运行期间被外部
	// 改动（删除目录、给配置改名）。继续清理前必须由服务端确认项目没有运行中的容器，
	// 否则用户会以为项目已经停止。仍在运行时照常执行 down，down 不成功就保留一切并报错。
	projectStopped := func() (bool, map[string]interface{}) {
		stopped, checkErr := m.dockerComposeProjectStopped(sessionID, engine, name)
		if checkErr != nil {
			return false, dockerResult(false, dockerErrorCode("", checkErr), "无法确认项目是否仍在运行，已取消删除: "+checkErr.Error(), isChannelOpenUnavailableError(checkErr))
		}
		return stopped, nil
	}
	runningFailure := func(reason string) map[string]interface{} {
		message := "项目仍有运行中的容器，" + reason + "，无法执行 " + engine.composePrefix() + " down 停止项目；请先手动停止项目后重试"
		code := ""
		channelBusy := false
		if downErr != nil {
			// down 确实执行过却失败时带上原因（例如守护进程不可用），否则用户无从判断该怎么办。
			message += "\n" + dockerErrorMessage(downOutput, downErr)
			code = dockerErrorCode(downOutput, downErr)
			channelBusy = isChannelOpenUnavailableError(downErr)
		}
		return dockerResult(false, code, message, channelBusy)
	}
	skipDown := false
	dirGone := false
	if !skipDown {
		// 目录已经不在原位置时（例如上次已把托管目录移入回收站，只是记录清理失败），
		// `cd` 失败会让每次重试都停在 down 失败分支，永远到不了残留记录清理。守卫只
		// 输出标记、不执行 down。
		downScript := "if [ ! -e " + dirExpr + " ] && [ ! -L " + dirExpr + " ]; then printf '%s' '" + dockerComposeTrashDirGoneMarker + "'; exit 0; fi; " +
			composeShellCommandForEngine(engine, dirExpr, name, "down", "", fileFlags)
		downOutput, downErr = m.runDockerShell(sessionID, downScript, dockerComposeTimeout)
		if downErr == nil && strings.Contains(downOutput, dockerComposeTrashDirGoneMarker) {
			dirGone = true
		}
	}
	if dirGone {
		stopped, failure := projectStopped()
		if failure != nil {
			return failure
		}
		if !stopped {
			return runningFailure("项目目录已不存在")
		}
		skipDown = true
	}
	if matchedRecord == nil && !isManagedComposeDir(dir) {
		if downErr != nil {
			return dockerResult(false, dockerErrorCode(downOutput, downErr), dockerErrorMessage(downOutput, downErr), isChannelOpenUnavailableError(downErr))
		}
		result := dockerResult(true, "", "", false)
		if skipDown {
			result["output"] = "项目目录不存在，未执行 " + engine.composePrefix() + " down；项目当前没有运行中的容器"
		} else {
			result["output"] = "外部项目仅执行 " + engine.composePrefix() + " down，未删除文件"
		}
		return result
	}
	// down 失败可能只是守护进程不可用；此时删掉项目文件会让用户无法用原配置重试。
	// 只有两种“没有资源可停”的情况才继续清理，且同样都要先确认项目已经停止：
	// 记录里的配置文件确实已经不在（服务端事实，down 用它必然失败，例如显式 -f 指向
	// 已删除的文件时 compose 报 stat … no such file or directory）；或者报错表明目录里
	// 没有 compose 文件（未传 -f 且文件名不是默认名）。确认不了项目状态（例如守护进程
	// 不可用）时一律保留，残留记录要等能确认后再清理。
	if downErr != nil {
		recordedConfigMissing := matchedState != nil && !matchedState.FileExists
		if !recordedConfigMissing && !strings.Contains(strings.ToLower(downOutput+downErr.Error()), "no configuration file provided") {
			return dockerResult(false, dockerErrorCode(downOutput, downErr), "已保留项目文件\n"+dockerErrorMessage(downOutput, downErr), isChannelOpenUnavailableError(downErr))
		}
		stopped, failure := projectStopped()
		if failure != nil {
			failure["message"] = "已保留项目文件\n" + toDockerString(failure["message"])
			return failure
		}
		if !stopped {
			return runningFailure("且目录中没有可用的 compose 配置文件")
		}
	}
	// 到这里当前引擎上的 stop/down 已成功或已确认项目停止，且接下来确实会删除共享的
	// 配置文件或移动托管目录。删除前必须确认另一个独立容器引擎没有运行同名项目；
	// 否则另一个引擎的容器仍依赖该路径，单边 down 成功不能授权删除。检查失败时保持
	// 文件与记录不变；仅有运行但未落盘的外部项目不会走到这里。
	if peerName, stopped, peerErr := m.dockerComposeProjectStoppedOnPeerEngine(sessionID, engine, name); peerErr != nil {
		return dockerResult(false, dockerErrorCode("", peerErr),
			"无法确认其他容器引擎上的同名项目是否已停止，已保留项目文件与记录: "+dockerErrorMessage("", peerErr),
			isChannelOpenUnavailableError(peerErr))
	} else if !stopped {
		return dockerResult(false, "", peerName+" 上仍有同名项目在运行、暂停或重启中，已保留共享的项目配置文件与记录；请先停止该引擎上的项目后重试", false)
	}
	if matchedRecord != nil && !matchedManagedRecord {
		output, commandErr := m.runDockerShell(sessionID, dockerComposeSafeDeleteCommand(dirExpr, matchedRecord.FileName), dockerActionTimeout)
		if commandErr != nil {
			return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
		}
		if recordErr := m.removeDockerComposeProjectRecord(sessionID, name); recordErr != nil {
			// 配置已删但记录还在：必须让用户知道需要重试清理，不能报告删除完成，
			// 否则残留记录会把项目重新加回列表并指向原路径。
			return dockerResult(false, "", "已停止项目并删除 compose 配置，但项目记录清理失败: "+recordErr.Error()+"；重试删除将只清理残留记录", false)
		}
		result := dockerResult(true, "", "", false)
		switch {
		case matchedState != nil && !matchedState.DirExists:
			result["output"] = "项目目录已不在原位置，已清理残留项目记录"
		case matchedState != nil && !matchedState.FileExists:
			if downErr == nil && !skipDown {
				// 记录里的配置文件已不在，但项目仍在运行：这次是用列表给出的配置文件把它停下来的。
				// 只有记录里的那个文件名会被删除；实际用来停止项目的配置文件（例如被用户改过名）保留。
				result["output"] = "已停止项目并清理项目记录；记录中的 compose 配置文件已不存在，目录内其他文件保留"
			} else {
				result["output"] = "项目配置已不存在，已清理残留项目记录"
			}
		default:
			result["output"] = "已停止项目并删除 compose 配置，目录内其他文件保留"
		}
		return result
	}
	// 默认托管目录：移动到回收站而不是 rm -rf，避免连带删除相对挂载数据。
	output, commandErr := m.runDockerShell(sessionID, dockerComposeTrashMoveCommand(dirExpr, name), dockerActionTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	trimmedOutput := strings.TrimSpace(output)
	if strings.Contains(trimmedOutput, dockerComposeTrashDirGoneMarker) {
		// 目录已不在原位置：上次删除已移动目录但记录清理失败的重试。这次只需
		// 清理残留记录，不能因原目录消失而报错。
		if recordErr := m.removeDockerComposeProjectRecord(sessionID, name); recordErr != nil {
			return dockerResult(false, "", "项目目录已不在原位置，但项目记录清理失败: "+recordErr.Error()+"；请再次重试删除以清理残留记录", false)
		}
		result := dockerResult(true, "", "", false)
		if matchedRecord != nil {
			result["output"] = "项目目录已不在原位置，已清理残留项目记录"
		} else {
			result["output"] = "项目目录已不在原位置"
		}
		return result
	}
	if recordErr := m.removeDockerComposeProjectRecord(sessionID, name); recordErr != nil {
		// 目录已进回收站但记录没删掉：明确告知两边的状态，不能报告删除完成，
		// 否则残留记录会把项目重新加回列表并指向原路径。
		return dockerResult(false, "", fmt.Sprintf("目录已移入回收站: %s\n但项目记录清理失败: %s；重试删除将只清理残留记录", trimmedOutput, recordErr.Error()), false)
	}
	result := dockerResult(true, "", "", false)
	result["output"] = "项目已停止，目录已移入回收站: " + trimmedOutput
	return result
}

// dockerComposeBrowse 列出远程目录下的子目录，供目录选择器使用。
func (m *SSHManager) dockerComposeBrowse(sessionID string, params map[string]interface{}) map[string]interface{} {
	dirValue := dockerParamString(params, "path")
	if dirValue == "" {
		dirValue = "~"
	}
	dirExpr, err := composePathExpr(dirValue)
	if err != nil {
		return dockerFailure(err)
	}
	output, commandErr := m.runDockerShell(sessionID, "LC_ALL=C ls -1Ap "+dirExpr, dockerListTimeout)
	if commandErr != nil {
		return dockerResult(false, dockerErrorCode(output, commandErr), dockerErrorMessage(output, commandErr), isChannelOpenUnavailableError(commandErr))
	}
	items := make([]interface{}, 0)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasSuffix(line, "/") {
			continue
		}
		name := strings.TrimSuffix(line, "/")
		if name == "" || name == "." || name == ".." {
			continue
		}
		items = append(items, map[string]interface{}{"Name": name, "IsDir": true})
	}
	result := dockerResult(true, "", "", false)
	result["items"] = items
	result["path"] = dirValue
	return result
}
