# Podman 兼容说明

本分支在现有 Docker 管理功能之上增加 Podman 支持，Docker 的行为保持不变。

## 引擎选择

- 打开 Docker/容器页签时自动探测 `docker` 与 `podman`。
- **自动检测**：优先使用可用的 Docker；如果 Docker CLI 存在但守护进程不可用，则回退到可用的 Podman。
- 也可以通过页签上方的下拉框明确选择 `Docker`、`Podman` 或恢复 `自动检测`。探测结果按 SSH 会话缓存，点击刷新或切换选项会重新探测。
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
| 镜像列表、拉取、删除、清理、导出、导入 | 支持 | 支持 | Podman 镜像按标签展开为多个列表行 |
| 本地镜像更新检查 | 支持（`docker buildx`） | 支持（需安装 `skopeo`） | 未安装 `skopeo` 或无法取得远程摘要时标记为 `unknown`，不会误报为有新版本 |
| 网络列表、创建、删除、清理 | 支持 | 支持 | Podman 驱动仅开放 `bridge`、`macvlan`、`ipvlan`，不显示 `attachable` 选项 |
| 网络关联容器数量 | 支持 | 支持 | Podman 4.x 的 `network inspect` 缺少容器映射，会结合 `podman ps -a --format json` 补齐 |
| 卷列表、创建、删除、清理 | 支持 | 支持 | Podman 只清理匿名卷：`podman volume prune --force --filter anonymous=true`；不支持该过滤器的旧版 Podman 会报错且不会删除命名卷 |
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
- 强制拉取并启动会按 provider 处理：Docker Compose v2 使用 `up -d --pull always`；旧版 `docker-compose` v1 先执行 `pull` 再 `up -d`；podman-compose 1.x 的 `pull` 默认跳过本地已有镜像，而且不检查底层 `podman pull` 的退出码，因此本应用会先执行 `compose config` 展开服务镜像，再逐个执行 `podman pull` 并严格检查退出码，全部成功后才执行 `up -d`。任何一个镜像拉取失败都不会继续启动。

## 使用注意

- **rootless Podman 按 SSH 登录用户隔离**：每个用户只能看到自己的 rootless 容器、镜像、卷和网络。rootful Podman 需要以有权限的账号（通常为 root）登录。
- **短镜像名可能被 Podman 拒绝**：服务器开启 `short-name-mode="enforcing"` 时，`podman pull nginx` 这类未限定仓库的名称可能无法解析。镜像仓库页在 Podman 下会自动补全为 `docker.io/library/...`；手动拉取或创建容器时请使用带仓库的完整镜像名（如 `docker.io/library/nginx:latest`）。
- **删除被容器引用的镜像会被拒绝**：镜像仍被容器（包括已停止的容器）引用时，Podman/Docker 会拒绝删除，界面会提示先删除关联容器。本应用不会自动强制删除，因为 `podman rmi --force` 会连同使用该镜像的容器一起删除。Podman 原始错误 `image used by <id>` 中的 `<id>` 是容器 ID，不是镜像 ID；如果容器列表里找不到该容器，可能是 Buildah/CRI-O 等工具创建的外部容器，可在服务器终端用 `podman ps -a --external` 查看。
- **“清理镜像”按钮默认只清理悬空镜像**：带标签的镜像（如 `docker.io/library/alpine:3.20`）即使当前没有容器使用，也不属于悬空镜像，不会被 `image prune -f` 清理。界面会在清理前显示悬空镜像数量并说明区别，清理后按镜像 ID 统计实际删除的镜像，避免把 Docker 输出中的镜像层删除记录重复计数。如需批量删除所有未被容器使用的镜像（包括带标签的），可在“清理镜像”弹窗中选择“清理未使用镜像”（对应 `image prune -a -f`）；该操作可能删除打算稍后使用的镜像，执行前会再次确认。
- **Docker 专属设置不写入 Podman 配置**：Podman 的镜像加速源与代理应直接在服务器上通过 `registries.conf`、`containers.conf` 或运行环境配置。界面中的镜像仓库搜索仍可使用，拉取时由服务器端 Podman 自己决定加速源与代理。
- **编辑重建限制**：Podman 的 inspect 字段（例如 `Entrypoint` 的类型）与 Docker 并不完全一致，直接复用 Docker 的重建流程有静默改配置的风险。因此在补齐 Podman 专用的无损重建逻辑前，仅禁用“编辑”操作；新建、启停、删除、终端等不受影响。
- **旧版 Podman 的列表与清理语义**：如果 `volume prune` 不认识 `anonymous=true` 过滤器，会返回错误并保持卷不变；升级 Podman 后即可只清理匿名卷。

## 验证

后端单元测试位于 `internal/sshmanager/ssh_docker_podman_test.go`，覆盖引擎探测/偏好、缓存、命令构造、Podman JSON 解析、网络参数约束、Compose 状态还原、安全清理参数、镜像更新脚本与错误码。前端单元测试位于 `frontend/tests/dockerEngine.test.ts`，覆盖引擎类型归一化与 `exec` 命令生成。

上述测试使用构造的 Podman CLI 输出与命令参数验证兼容逻辑；当前开发环境没有可用的真实 Podman 主机，尚未做端到端实机验证。
