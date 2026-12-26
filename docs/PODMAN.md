# Podman 兼容说明

本分支在现有 Docker 管理功能之上增加 Podman 支持，Docker 的行为保持不变。Podman 支持范围为 **4.3+ / 5.x**（安全清理未使用镜像用到 Podman 4.3 才加入的 `--no-prune`；更低版本会明确提示升级且不会执行清理）。

## 引擎选择

- 打开 Docker/容器页签时自动探测 `docker` 与 `podman`。
- **自动检测**：优先使用可用的 Docker；如果 Docker CLI 存在但守护进程不可用，则回退到可用的 Podman。
- 也可以通过页签上方的下拉框明确选择 `Docker`、`Podman` 或恢复 `自动检测`。探测结果按 SSH 会话缓存，点击刷新或切换选项会重新探测；重连（含手动重连、断线自动重连、工作区恢复、换密码重连）保留用户上次明确选择的偏好，不会自动切回 Docker。探测缓存在会话断开时即回收。明确选择的偏好在标签页不再使用时回收：手动关闭标签页或关闭整条连接、子终端自己结束（例如输入 `exit`，稍后回收，给紧接着的重连留出重开同一终端的余地）、重连时未能重开；根终端自己结束时偏好保留，供以同一 id 重连沿用。重连让终端换了 id 时（MCP 重连、根标签页已不在时由剩下的标签页顶替根终端）偏好跟着标签页走；顶替的标签页自己没选过引擎时，沿用根终端留下的偏好。MCP 重连在后端锁内确认来源终端已退役、目标终端仍登记后再迁移；前端顶替根终端时会等迁移完成再发布恢复后的连接与终端状态，迁移失败会记录并在非静默恢复时提示（SSH 仍保持连接），后端也不会用迟到的迁移覆盖目标终端已经开始的探测或新选择。
- 变更请求会携带发起操作时的引擎类型；后端在执行前校验并在整个操作期间使用同一引擎快照。变更操作进行中、或 Compose 操作确认/保存期间，引擎切换与顶部刷新会被禁用，避免旧页面请求落到另一个引擎。
- 如果 `docker` 命令实际是 `podman-docker` 兼容脚本，并且原生 `podman` 可用，会自动改用原生 `podman` CLI，避免用 Docker 的模板和配置格式操作 Podman。
- 自动检测在 Docker 与 Podman 都可用时选择 Docker；需要管理 Podman 时请手动选择 `Podman`。

## 支持范围

| 功能 | Docker | Podman | 说明 |
| --- | --- | --- | --- |
| 容器列表、详情、启停、重启、暂停/恢复、强杀、重命名、删除、清理 | 支持 | 支持 | Podman 的 JSON 数组字段会归一化为现有 UI 使用的结构 |
| 容器创建 | 支持 | 支持 | 使用 `podman create/run` 兼容参数；rootless 下静态 IP、部分设备/网络能力仍受 Podman 本身限制 |
| 容器日志、Web 终端、复制 exec 命令 | 支持 | 支持 | 自动使用当前引擎生成 `docker exec` 或 `podman exec` |
| 容器资源占用 | 支持 | 支持 | 使用 `podman stats --no-stream --format json` |
| 编辑并重建容器 | 支持 | 暂不支持 | 会明确提示且不会停止/重命名现有容器；界面中隐藏“编辑”入口 |
| 镜像列表、拉取、删除、清理、导出、导入 | 支持 | 支持 | Podman 镜像按标签展开为多个列表行；真实 CLI 会对多标签镜像重复输出，列表会按镜像 ID + 仓库 + 标签去重 |
| 本地镜像更新检查 | 支持（`docker buildx`） | 支持（需安装 `skopeo`） | 未安装 `skopeo` 或无法取得远程摘要时标记为 `unknown`，不会误报为有新版本 |
| 网络列表、创建、删除、清理 | 支持 | 支持 | Podman 驱动仅开放 `bridge`、`macvlan`、`ipvlan`，不显示 `attachable` 选项 |
| 网络关联容器数量 | 支持 | 支持 | Podman 4.x 的 `network inspect` 缺少容器映射，会结合 `podman ps -a --format json` 补齐；Podman 5.x 的原生映射会归一化小写 `name` 并与 `ps -a` 合并，补上已停止容器 |
| 卷列表、创建、删除、清理 | 支持 | 支持 | Podman 清理时先筛选未使用的匿名卷，再在同一条远端命令里 `volume inspect` 核对 `Anonymous` 后立即 `volume rm`，兼容 Podman 4.x/5.x，不调用默认会删除命名卷的旧版 `volume prune`。`inspect` 的退出状态会保留：只有明确非匿名或卷已不存在才跳过，权限/存储/连接错误会如实上报，不会静默当成清理成功 |
| Compose 项目的新建、编辑、启动、停止、删除、强制拉取启动 | 支持 | 支持 | 自动探测 `podman compose`（外部 provider）或独立 `podman-compose` |
| 镜像加速源与代理设置 | 支持 | 暂不支持 | Podman 不使用 `docker.service` / `daemon.json`，页面会展示说明，不会写入 Docker 配置 |

## Podman Compose

探测顺序：

1. `podman compose version` 可用：使用 `podman compose`（provider 可以是 Docker Compose 或 podman-compose）。
2. 否则如果 `podman-compose` 存在：直接使用独立的 `podman-compose`。
3. 两者都不可用：列表仍展示本应用管理的项目，启动等操作会提示 Compose 不可用。

补充行为：

- provider 支持 `compose ls --help` 时，优先使用 `compose ls -a --format json` 获取项目状态与外部项目。
- 独立 `podman-compose`（如 1.0.6）没有 `ls` 子命令。此时会从容器上的 `com.docker.compose.project` / `io.podman.compose.project` 等标签还原项目和配置文件路径，同时保留本应用托管目录与自定义项目记录。
- 新建项目会预检 `podman-compose.yaml` / `podman-compose.yml`、`container-compose.yaml` / `container-compose.yml` 及其 override 文件，避免与已有栈合并；新建项目（包括默认托管目录）会记录刚创建的明确配置文件路径，首次启动以及之后的启动/停止都通过 `-f` 固定使用该文件，不依赖自动发现或 `COMPOSE_FILE` 环境变量。若文件已写入但位置记录失败，接口返回失败并标记 `fileSaved=true`；新建表单把待补登记的草稿快照保留在当前前端进程的模块级存储中，切换页签或关闭弹窗后重新打开同一会话的新建表单会恢复该草稿，下一次确认只补登记项目位置，不重写文件，补登记成功前不会启动项目。登记成功或确认配置文件已不存在后清除这份待登记快照（SSH 断开、超时等无法确认文件状态时会保留快照，可稍后重试）；重启前端进程后快照不保留，需要按原路径手工处理。
- 外部项目的容器标签无法唯一还原多文件 `-f` 的原始调用目录时（例如首文件为绝对路径或包含 `..`、后续仍有相对文件），应用会保留项目展示但将其标记为不可操作，避免猜测出错误路径后把无关 Compose 文件传给 `up/down/remove`。同一个 Podman 项目按名称聚合的多条容器记录若给出不同的配置文件集，或存在非空却无法无歧义还原的 `config_files` 标签，应用会标记 `ConfigConflict`、清空候选路径并让该行保持只读（详情、编辑、启动、停止、删除均禁用）；即使已有项目记录或目录存在也不会恢复为可操作，需先在命令行核对并统一容器标签后再刷新。此时可继续用命令行管理，或在需要纳入界面管理时用绝对 `-f` 路径重新创建项目容器以生成完整绝对 `config_files` 标签。
- Compose 列表里的配置文件路径由后端拆好后以数组 `ConfigFileList` 交给前端，启动/停止/删除/强制拉取/详情弹窗均原样回传数组，不再把路径拼成逗号分隔字符串再拆开；本应用创建或有项目记录的目录即使名称含逗号也能正常管理。仅有 `docker compose ls` 发现、没有项目记录的外部项目仍受 Compose 输出本身的逗号分隔格式限制，路径含逗号时无法可靠还原，请改用命令行管理这类项目。
- 强制拉取并启动会按 provider 处理：Docker Compose v2 使用 `up -d --pull always`；旧版 `docker-compose` v1 先执行 `pull` 再 `up -d`；podman-compose 1.x 的 `pull` 默认跳过本地已有镜像，而且旧版本不检查底层 `podman pull` 的退出码，因此本应用会先执行 `compose config` 展开服务镜像（包括解析内联/外部 `extends` 继承的镜像），跳过仅本地构建/`localhost/` 镜像，再逐个执行 `podman pull` 并严格检查退出码，全部成功后才执行 `up -d`。同时配置 `build` 和带仓库路径的远程 `image`（如 `registry.example.com/team/web:dev`）的服务在强制拉取时同样必须拉取成功，不会静默回退本地构建；未限定仓库的镜像名（不含 `/`，如 `nginx:latest`）与 `build` 同时存在时按 podman-compose 的本地镜像语义处理，强制拉取不会刷新它；该跳过按镜像引用整体生效，同一短镜像名即使被另一个未配置 `build` 的服务复用也会一起跳过拉取，需要刷新请改用带仓库的完整镜像名。任何一个远程镜像拉取失败都会中止，不会继续启动。外部 `extends` 文件目前不展开 `${VAR}` 环境变量：检测到未展开的镜像变量时会明确报错并要求改用已解析的镜像引用。
- 删除会真正移除共享文件的 Compose 项目前（自定义目录的配置文件、默认托管目录移入回收站，包括清理残留记录的重试），除当前引擎外还会重新探测同一 SSH 账户下的另一个独立引擎。Docker 与 Podman 同时安装且 Docker 不是 Podman 兼容脚本时，只有另一引擎未安装才跳过检查；另一引擎已安装但当前不可用（例如探测超时、daemon 不可达）时无法确认其容器状态，会保留配置与项目记录并返回失败；另一引擎已就绪但仍有同名项目处于运行/暂停/重启中，也同样保留并失败。不能把引擎未就绪当成没有运行中的容器：Docker live-restore 或 daemonless Podman 的容器可能在引擎无法探测时继续运行。请先停止另一引擎上的项目再重试；只停掉一个引擎并不会授权删除另一个引擎仍在使用的配置文件。

## 使用注意

- **rootless Podman 按 SSH 登录用户隔离**：每个用户只能看到自己的 rootless 容器、镜像、卷和网络。rootful Podman 需要以有权限的账号（通常为 root）登录。
- **短镜像名可能被 Podman 拒绝**：服务器开启 `short-name-mode="enforcing"` 时，`podman pull nginx` 这类未限定仓库的名称可能无法解析。镜像仓库页在 Podman 下会自动补全为 `docker.io/library/...`；手动拉取或创建容器时请使用带仓库的完整镜像名（如 `docker.io/library/nginx:latest`）。
- **删除被容器引用的镜像会被拒绝**：镜像仍被容器（包括已停止的容器）引用时，Podman/Docker 会拒绝删除，界面会提示先删除关联容器。本应用不会自动强制删除，因为 `podman rmi --force` 会连同使用该镜像的容器一起删除。Podman 原始错误 `image used by <id>` 中的 `<id>` 是容器 ID，不是镜像 ID；如果容器列表里找不到该容器，可能是 Buildah/CRI-O 等工具创建的外部容器，可在服务器终端用 `podman ps -a --external` 查看。
- **“清理镜像”按钮默认只清理悬空镜像**：带标签的镜像（如 `docker.io/library/alpine:3.20`）即使当前没有容器使用，也不属于悬空镜像，不会被 `image prune -f` 清理。界面会在清理前显示悬空镜像数量并说明区别，清理后按镜像 ID 统计实际删除的镜像，避免把 Docker 输出中的镜像层删除记录重复计数。如需批量删除所有未被容器使用的镜像（包括带标签的），可在“清理镜像”弹窗中选择“清理未使用镜像”；该操作可能删除打算稍后使用的镜像，执行前会再次确认。Podman 下该操作按未使用镜像逐个删除（不使用 `podman image prune --all`），避免 Podman 5.3+ 顺带清空 `--mount=type=cache` 的持久构建缓存。整个清理流程（恢复待恢复记录、写记录、摘标签、删除、清记录）会在同一 SSH 账户共享的远端锁目录 `$HOME/.lumeterm/docker/podman-image-prune.lock` 内串行执行：另一终端正在清理时本次会直接提示稍后重试；每次远端命令前都会校验锁令牌并刷新锁时间，持锁进程异常退出后锁目录超过 5 分钟未更新会被下一次清理回收（未安装 `flock` 的主机不会自动回收陈旧锁，需要手动删除该锁目录）。摘标签命令本身用远端 `flock` 守卫（`$HOME/.lumeterm/docker/podman-image-prune-untag.guard`）包住，锁随 shell 与 `podman untag` 子进程退出由内核释放；恢复标签、清除恢复记录及后续清理命令执行前都会先确认该守卫空闲。即使 SSH 超时后客户端只发送了 best-effort SIGTERM、旧 `podman untag` 仍在远端继续执行，后续流程也无法取得守卫，会保留恢复记录并中止本次清理，等旧命令结束后由下次清理核对恢复。未安装 `flock` 的主机无法做这一确认，只能依赖 SSH 命令返回状态（远端命令在超时或连接断开后是否继续执行尚未在真实 Podman 主机验证，属于残余边界）。删除前先用显式镜像 ID 执行 `podman untag <id> <快照标签...>`，再用 `podman image rm --ignore --no-prune <id>` 只按 ID 删除：并发 `pull/tag` 迁移标签时 Podman 会拒绝不属于该 ID 的标签，不会误摘其它镜像；若删除期间被容器占用、出现新标签或其它错误，会恢复仍属于该镜像的快照标签后跳过或报错。每次摘标签前还会先原子写入远端恢复记录（`$HOME/.lumeterm/docker/podman-image-prune-journal/`，包含镜像 ID 与原标签快照）；只有镜像确认删除或标签确认恢复后才清除。应用退出、SSH 断开或即时恢复失败时记录会保留，下次执行“清理未使用镜像”会先补回仍缺失且未指向其它镜像的标签再继续，恢复仍失败则中止新的清理并继续保留记录。若清理中断后不再执行清理，请按该目录中的快照手动核对并恢复标签。
- **Docker 专属设置不写入 Podman 配置**：Podman 的镜像加速源与代理应直接在服务器上通过 `registries.conf`、`containers.conf` 或运行环境配置。界面中的镜像仓库搜索仍可使用，拉取时由服务器端 Podman 自己决定加速源与代理。
- **编辑重建限制**：Podman 的 inspect 字段（例如 `Entrypoint` 的类型）与 Docker 并不完全一致，直接复用 Docker 的重建流程有静默改配置的风险。因此在补齐 Podman 专用的无损重建逻辑前，仅禁用“编辑”操作；新建、启停、删除、终端等不受影响。
- **旧版 Podman 的卷清理语义**：Podman 4.x/5.x 的 `volume prune --filter anonymous=true` 会直接报错（该过滤器到 Podman 6.0 才加入），且不带过滤器的 `volume prune` 旧版默认会删除命名卷。本应用因此不依赖该过滤器，而是先查询 dangling 卷并只删除 `Anonymous=true` 的卷。

## 已知并发限制

Podman CLI 没有条件写/条件删除原语，以下几处是 CLI 能力边界内的残余窗口。应用已把核对与操作尽量放进同一条远端命令，并在失败时给出明确提示，但无法做到数学意义上的原子：

- **清理未使用镜像（并发标签变化）**：先持久化标签恢复记录，再执行 `podman untag <id> <快照标签...>`，成功后再 `podman image rm --ignore --no-prune <id>`。两步之间如果其它进程恰好只给该镜像新增了一个标签，不带 `--force` 的按 ID 删除仍会把这个新标签连同镜像一起删除（只有镜像带多个标签时 Podman 才会拒绝按 ID 删除；恰好只剩一个标签时不会被拒绝）。不使用 `podman image prune --all` 是为了避开 Podman 5.3+ 清理构建缓存的副作用。本应用不同终端/进程的清理会通过远端清理锁串行化，但恢复记录只修复中断后的标签缺失，不锁定外部进程并发的标签修改。超时后旧 `untag` 是否继续执行取决于远端 sshd/Podman 行为，本应用通过远端 `flock` 守卫在恢复/清除记录前确认其已结束（未安装 `flock` 的主机无法确认）。
- **清理失败或中断后的标签恢复**：只有在 `image inspect` 明确确认引用不存在时才 `podman tag` 补回标签；如果其它进程恰好在 inspect 与 tag 之间把同名引用指向了别的镜像，`tag` 会把它重新指回旧镜像。即时恢复或下次清理开始时的延迟恢复都遵循这一检查，不会删除镜像数据。远端恢复记录覆盖应用退出、SSH 断线以及即时恢复失败，不会因为重启应用而丢失；它仍不能消除上面 inspect 与 tag 之间的并发窗口。
- **匿名卷清理**：`volume inspect`（确认 `Anonymous=true`）与 `volume rm` 已合并为同一条远端命令，消除了跨 SSH 往返的窗口；同一主机上恰好在两次 Podman 调用之间用同名命名卷替换旧匿名卷的极窄窗口仍然存在。

## 验证

后端单元测试位于 `internal/sshmanager/ssh_docker_podman_test.go`，覆盖引擎探测/偏好、缓存、命令构造、Podman JSON 解析（含真实多标签镜像字段和 Podman 5 网络映射）、网络参数约束、Compose 路径与 `extends` 解析、安全清理选择、镜像更新脚本与错误码。前端单元测试位于 `frontend/tests/dockerEngine.test.ts` 等，覆盖引擎类型归一化、`exec` 命令生成、Compose 忙碌状态与外部项目编辑状态。

上述测试使用构造的 Podman CLI 输出与命令参数验证兼容逻辑；当前开发环境没有可用的真实 Podman 主机，尚未做端到端实机验证。
