# 独立构建机

构建机通过 HTTPS 主动长轮询领取任务，无需开放入站端口，控制面也无需访问内网 Docker。两端使用同版本发布包或源码，并安装 Docker 和 Compose **v2.24.4+**。Git 仓库和发布包均自带网络检查工具。仅从源码构建 EDO 时需要 Docker Buildx。

## 一键管理

在各自部署目录执行 `./edo.sh <角色> <操作>`。即使目录中有源码，`start` 也使用已发布的镜像。需要构建当前源码时，在角色名后使用 `build start`。

| 操作 | 控制面 | 独立构建机 |
| --- | --- | --- |
| 使用成品镜像启动 | `./edo.sh control start` | `./edo.sh agent start` |
| 源码构建并启动 | `./edo.sh control build start` | `./edo.sh agent build start` |
| 重启并重读配置 | `./edo.sh control restart` | `./edo.sh agent restart` |
| 停止（保留卷） | `./edo.sh control stop` | `./edo.sh agent stop` |
| 仅准备镜像 | `./edo.sh control build` | `./edo.sh agent build` |
| 状态 / 日志 / 检查 | `status` / `logs` / `check` | `status` / `logs` / `check` |

`build` 单独执行时，源码目录只构建，发布包只拉取。发布包不支持 `build start`。`restart` 沿用现有容器的镜像来源。控制面和构建机默认项目名分别为 `edo` 与 `edo-agent`。同机联调请使用独立目录或 `.env.agent`。停止或重启前先暂停接单并等待运行中任务结束。

## 启动控制面

执行 `./edo.sh control start` 启动轻量控制面（关闭内置 DinD，所有项目均使用独立构建机）。已有部署也可保留内置构建器，按项目单独启用独立构建机。

控制面需通过 HTTPS 对构建机可访问，反向代理应允许长轮询、流式上传/下载，且空闲超时大于长轮询等待时间。

## 接入一台内网构建机

1. 在目标项目进入「系统设置 → 构建设置」（需 `config.update` 权限），点击「添加构建机」，配置名称、最大并发（1–32）与负载上限，下载一次性 `edo-agent-token`（仅保存摘要，勿共用或泄露）。
2. 在构建机解压同版本发布包，将令牌放至 `docker-compose.agent.yml` 同级目录，仅限容器 UID `10001` 只读（Linux：`chown 10001:10001 edo-agent-token && chmod 400 edo-agent-token`）。
3. 在构建机目录 `.env` 配置控制面地址：

```dotenv
EDO_AGENT_URL=https://control.example.org
```

4. 执行 `./edo.sh agent start`（仅启动 Agent 与带 mTLS 的独立 DinD，不挂载宿主机 Docker Socket），用 `./edo.sh agent logs` 确认连接。
5. 返回「构建设置」确认在线后，按项目启用独立构建机。暂停后停止派发新任务，移除前须先暂停并等待任务结束。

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
