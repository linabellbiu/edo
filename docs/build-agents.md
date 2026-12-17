# 独立构建机

构建机通过 HTTP 或 HTTPS 主动长轮询领取任务，无需开放入站端口，控制面也无需访问内网 Docker。两端使用同版本发布包或源码，并安装 Docker 和 Compose **v2.24.4+**。Git 仓库和发布包均自带网络检查工具。仅从源码构建 EDO 时需要 Docker Buildx。

## 一键管理

在各自部署目录执行 `./edo.sh <角色> <操作>`。即使目录中有源码，`start` 也使用已发布的镜像。需要构建当前源码时，在角色名后使用 `build start`。

| 操作 | 控制面 | 独立构建机 |
| --- | --- | --- |
| 使用成品镜像启动 | `./edo.sh control start` | `./edo.sh agent start` |
| 源码构建并启动 | `./edo.sh control build start` | `./edo.sh agent build start` |
| 拉取成品镜像并升级 | `./edo.sh control upgrade` | `./edo.sh agent upgrade` |
| 重启并重读配置 | `./edo.sh control restart` | `./edo.sh agent restart` |
| 停止（保留卷） | `./edo.sh control stop` | `./edo.sh agent stop` |
| 仅准备镜像 | `./edo.sh control build` | `./edo.sh agent build` |
| 状态 / 日志 / 检查 | `status` / `logs` / `check` | `status` / `logs` / `check` |

`build` 单独执行时，源码目录只构建，发布包只拉取。发布包不支持 `build start`。`restart` 沿用现有容器的镜像来源。控制面和构建机默认项目名分别为 `edo` 与 `edo-agent`。同机联调请使用独立目录或 `.env.agent`。停止、重启或升级前先暂停接单并等待运行中任务结束。

`upgrade` 先检查网络，再拉取对应角色的成品镜像并启动。先升级控制面，再逐台升级构建机，保留已有登记。使用固定版本发布包时，先将两端的部署文件更新到同一版本。

## 启动控制面

执行 `./edo.sh control start` 启动轻量控制面（关闭内置 DinD，所有项目均使用独立构建机）。已有部署也可保留内置构建器，按项目单独启用独立构建机。

使用构建机实际可达的控制面 IP 或域名。跨主机接入时，控制面需监听对应网卡和端口。`localhost` 和 `127.0.0.1` 在容器内指向容器自身。EDO 拒绝 Docker 宿主机别名，旧令牌如绑定了该别名，请重新登记。反向代理应允许长轮询和流式上传下载，空闲超时应大于长轮询等待时间。

推荐使用 HTTPS，构建机会正常校验证书。HTTP 会明文传输令牌和构建数据，仅限可信内网使用。

## 接入一台内网构建机

1. 在目标项目进入「系统设置 → 构建设置 → 添加构建机」（需要 `config.update` 权限），填写名称、最大并发（1–32）和负载上限。在同一弹窗中复制启动命令。
2. 在构建机的同版本 EDO 目录执行 `./edo.sh agent start`。脚本会先拉取缺少的 Agent 和 DinD 镜像，已有镜像可直接复用。镜像就绪后，在终端输入控制面地址并回车，例如 `http://192.168.1.10:8080` 或 `https://edo.example.com`。请替换为真实地址。
3. 在原弹窗选择**内网令牌**（默认）或**公网令牌**，点击「创建并复制令牌」。在终端粘贴令牌并回车，输入不回显。复制失败可在原处重试，关闭弹窗后无法再次查看。验证通过后启动 Agent 与本机 DinD，后续启动无需重复输入。
4. 返回「构建设置」确认在线，按项目启用独立构建机。用 `./edo.sh agent logs` 查看连接状态。

直接使用 Docker Compose 时，在同一目录执行以下命令，按提示输入地址，再粘贴令牌。后续启动只需执行最后一行。

```sh
docker compose -f docker-compose.agent.yml pull --policy missing agent docker-builder &&
docker compose -f docker-compose.agent.yml run --rm register --if-missing &&
docker compose -f docker-compose.agent.yml up -d
```

### 保存和更换令牌

新令牌只标记网络范围，不包含控制面地址。内网令牌允许 IPv4 私网、IPv6 本地唯一区域地址和回环地址，公网令牌只能连接公网。构建机每次新建 TCP 连接都会检查解析后的目标 IP，不使用系统 HTTP 代理，不跟随重定向。控制面也拒绝来自公网的内网令牌请求。部署在反向代理后时，请配置可信代理并确保转发真实来源。

控制面只保存令牌摘要。登记容器验证成功后将地址与令牌一起写入专用卷 `edo-agent-auth`，文件权限为 `0600`。Agent 只读挂载，任务容器不可见。不要把令牌写入命令参数或共享给其他构建机。

更换地址时，先暂停接单并等待任务结束，依次执行 `./edo.sh agent stop`、`./edo.sh agent register` 和 `./edo.sh agent restart`。重新登记需要输入地址和令牌，失败时保留原配置。更改网络范围或遗失令牌时，在控制面移除已暂停的构建机，再重新添加并登记。移除后旧令牌失效。

已配置 `edo-agent-token` 和 `EDO_AGENT_URL` 的旧构建机可继续用脚本启动。直接使用 Compose 时还需加 `-f deploy/compose.agent-legacy.yml`。改用交互登记前，先停止旧构建机并移走旧文件。

## 源码检出与缓存

公开仓库默认由构建机按固定 Commit SHA 直接拉取，无需经控制面传输源码。

### 私有仓库

在构建机部署目录创建 `edo-agent-git/config.json`（键须与 EDO 克隆地址及认证方式完全一致），凭据文件放在同目录（SSH 另需 `known_hosts`），权限仅限 UID `10001` 只读：

```json
{
  "https://git.example.org/team/repo.git": {
    "username": "read-only",
    "token_file": "repo.token"
  },
  "git@git.example.org:team/repo.git": {
    "ssh_key_file": "repo.key"
  }
}
```

执行 `./edo.sh agent restart` 自动只读挂载到 Agent（任务容器不可见）。控制面不会将保存的仓库凭据下发给 Agent；无匹配本机凭据时自动回退为控制面代检出（源码与制品归档上限各 1 GiB）。

### 本地缓存与回传

- Git 对象与依赖缓存存于 `edo-agent-work` 卷，按控制面、构建机、项目与仓库隔离；单依赖缓存上限 256 MiB，保留 7 天 / 总量 2 GiB。
- 构建机直接推送镜像到仓库并由控制面校验登记摘要；日志、报告和最终文件制品回传至控制面集中保存。

## 流水线重复触发

在「流水线 → 编辑 → 代码源 → 常规配置 → 重复触发」配置：

- **非阻塞（默认）**：允许同一流水线多次运行并行，阶段依赖、审批与部署目标互斥仍生效。
- **阻塞**：前次运行未结束时后续运行排队等待，不占构建机名额，支持手动停止排队项；控制面重启后自动续推队列。

## 单机并发、负载与调度

- **动态降载**：取心跳 CPU/内存使用率的较高值，在负载上限（默认 90%）前 20 个百分点内按比例线性缩减可用并发，达到上限停止接单，回落后自动恢复（不中断已运行任务）。
- **调度参数**（在构建设置热更新）：长轮询等待默认 5 秒（1–60 秒）、心跳间隔默认 5 秒（1–60 秒）、离线判定默认 10 秒（须大于心跳间隔，最长 600 秒）。
- **选机策略**：按项目、平台、就绪状态与并发余量筛选，优先选择 CPU/内存/并发最大压力最低的构建机。
- **执行限制**：Dockerfile 构建需配置镜像仓库（单任务单架构）；自定义构建在独立容器中使用项目配置的工具链镜像，不挂载 Agent 令牌或 Docker 证书；已开始的任务不因短时断连自动重派。
