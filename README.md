# EDO

EDO（EasyDevOps）是一个简单、轻量的自动发布工具，面向没有专职运维平台团队的中小企业和小型技术团队。可以装在自己的电脑或公司内网服务器上，代码、配置、凭据和发布记录都保存在自己的环境中。

连接代码仓库，选好触发条件，再配置测试、构建和部署步骤。提交代码后，EDO 按流水线执行，在页面上就能查看进度、日志和结果，省去反复手工打包、传文件和登录服务器发布的操作。

[快速开始](#快速开始) · [第一次发布](#第一次发布) · [功能与界面](#功能与界面) · [本地启动](#本地启动) · [文档](#文档)

![应用与部署状态](docs/images/applications.jpg)

## 快速开始

准备好 Git、Docker 和 Compose v2.24.0 或更新版本。Linux 和 macOS 均可使用，AMD64 和 ARM64（含 Apple Silicon）共用一套命令。

```bash
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
docker compose up -d
```

首次启动会从腾讯云公有仓库 `uswccr.ccs.tencentyun.com/easydevops/edo` 拉取 `api-latest` 和 `web-latest`，自动生成加密密钥和数据库密码并初始化数据库。无需登录镜像仓库、编译源码或创建 `.env`。

建议在有局域网或 VPN 路由的主机上使用 `./edo-compose up -d` 启动，先[检查网络冲突](#避免-docker-网络与局域网冲突)。也可以从 [GitHub Releases](https://github.com/linabellbiu/edo/releases) 下载对应版本的 [Compose 部署包](docs/deployment.md#使用发布包安装)，无需克隆源码。

启动后打开 [http://localhost:8080](http://localhost:8080)。安装在服务器上时，使用 `http://服务器IP:8080`。默认账户为 `admin`，初始密码为 `123456`，登录后从头像菜单修改密码。已有账户不会被覆盖。

检查启动结果：

```bash
docker compose ps -a
curl --fail http://localhost:8080/healthz
curl --fail http://localhost:8080/api/v1/health/ready
```

`bootstrap` 和 `migrate` 是一次性任务，显示 `Exited (0)` 正常，其余服务应保持健康。启动失败时查看日志：

```bash
docker compose logs --tail 100 bootstrap migrate api web
```

端口、镜像源、外部数据库和 HTTPS 配置见[部署说明](docs/deployment.md)。

### 避免 Docker 网络与局域网冲突

在 macOS 或 Linux 上使用本机 Docker 时，`./edo-compose` 会在启动前检查 IPv4 路由、VPN 具体路由及 Docker 已用子网，为新建的应用网络和构建器网络各选择一个空闲子网。只需 Python 3.8 或更高版本的标准库。用 `./edo-compose check` 可只检查，不启动服务。新建并行环境请使用独立项目名（`-p`）、端口和存储。自定义 Compose 文件通过 `-f` 指定。

已有网络会沿用原子网。检查发现本项目网络与主机路由冲突时停止启动，其他项目冲突会提示网络名称和受影响的网段。切换局域网或 VPN 后可重新检查。工具不改 Docker 全局配置，也不迁移已有网络。

直接运行 `docker compose up -d` 时由 Docker 自行分配网络。其他项目、直接运行的 Compose 命令和启动后新增的路由不受此入口保护。

## 第一次发布

1. 创建应用，关联代码仓库和 Git 凭据。
2. 在概览页点击「快速发布」，选好应用，根据仓库识别结果选择模板并创建草稿。也可从「应用 → 应用模板市场」手动选择。
3. 在草稿中设置分支、Tag 或 Pull Request 触发条件，配置测试和构建任务，选择部署方案，填好部署位置。
4. 启用流水线，提交代码，在运行记录中查看执行过程。

默认使用 Pull 模式：EDO 主动检查仓库变化，命中规则后执行流水线。仓库无需访问 EDO，放在内网也能使用；EDO 需要能访问仓库和部署目标。

应用可以发布到当前 EDO 的本地 Docker 环境，也可以发布到远程主机或 Kubernetes 集群。多个应用需要一起发布时，可以建立发布计划，选择并行或顺序执行。具体配置见[应用与交付](docs/unified-delivery.md)。

在「应用 → 更多操作 → 发布版本」中查看发布记录、比较版本，或将已验证的制品晋级到另一个部署位置。详见[交付操作指南](docs/delivery-workbench.md)。

## 功能与界面

### 流水线

从模板开始配置测试、构建和部署，阶段依次执行，同阶段的任务可以并行。需要审核或人工放行时，加入对应任务。每次运行保留代码版本、配置和执行日志，失败后可以按原版本重新执行。

变量、密钥、测试报告和发布检查按需配置，见[流水线检查与发布保护](docs/delivery-checks.md)。

![流水线编排](docs/images/pipeline.jpg)

### 主机与 Kubernetes

接入主机后，可以查看 Docker 容器、日志和运行状态。具有 Exec 权限的用户首次打开 Docker 终端时，EDO 自动准备会话工具，运行条件见[终端工作区](docs/terminal-workspace.md#docker-受控会话)。

Kubernetes 工作区按集群和命名空间浏览节点、工作负载、配置、存储与网络资源，提供详情、日志和编辑入口。也可以从页面创建原生 K3s 或 k3d 集群：原生 K3s 使用官方安装脚本，k3d 在单台 Docker 主机中创建容器集群。安装前先检测，再核对计划并确认，后台进度可随时重新打开查看。详见 [Kubernetes 管理](docs/kubernetes.md)和 [K3s 安装](docs/k3s-provisioning.md)。

![Kubernetes 工作负载](docs/images/kubernetes.jpg)

### 团队与权限

按公司、部门和项目组织团队，应用、流水线和发布记录按项目隔离。项目内可以分配不同角色，也可以针对个人限制操作，详见[权限说明](docs/access-control.md)。

管理员可在系统设置中启用飞书、钉钉或邮箱验证码等登录方式，未启用的方式不会出现在登录页。

<details>
<summary>查看登录界面</summary>

![登录页](docs/images/login.png)

![登录方式设置](docs/images/login-methods.jpg)

</details>

### 系统监控

在 EDO 内查看进程内存、CPU、Go GC、任务、消息队列和数据库连接池的当前值与历史趋势。后台持续采集，历史保留最近 3 天，无需另外安装监控平台。

![系统监控](docs/images/monitoring.jpg)

## 运行与维护

Web 和 Go API 分别运行，Web 提供页面并转发 API 与 WebSocket。Go API 只运行一个进程，同时处理接口和后台任务。

云端轻量控制面使用 `./edo.sh control start`。在「系统设置 → 构建设置」登记内网构建机，准备令牌文件和控制面地址后，在构建机执行 `./edo.sh agent start`。将 `start` 换成 `restart`、`stop`、`build`、`status` 或 `logs` 即可管理对应服务。支持构建机直接检出固定提交并复用本地依赖缓存。默认长轮询 5 秒、心跳 5 秒、离线判定 10 秒。详见[独立构建机与私有仓库接入](docs/build-agents.md)。

默认 Compose 一起管理 Web、API、PostgreSQL 18、Redis、NATS JetStream 和 Docker 构建器，只有 Web 的 `8080` 端口对外开放。构建器需要特权模式，在独立容器中运行 Docker，通过 mTLS 与 API 通信，不挂载宿主机 Docker Socket。

日常查看状态和日志：

```bash
docker compose ps -a
docker compose logs --tail 100 -f api web
```

默认启动会复用本地已有镜像。更新前确认没有正在执行的发布任务，在原安装目录拉取新版并启动。

```bash
docker compose pull api web && docker compose up -d
```

更新后重新检查健康接口和页面。停止服务使用 `docker compose down`，再次启动使用 `docker compose up -d`。使用过自定义项目名、环境文件或卷配置时，每次操作沿用原参数。固定版本、源码构建和升级步骤见[部署说明](docs/deployment.md#更新发布)。

备份时需要保留 PostgreSQL 数据库、实际使用的 `.env`、应用数据与部署文件。默认布局下加密密钥保存在 `data/bootstrap/`，使用命名卷时保存在应用数据卷内，丢失后无法解密已有凭据。不要用 `down -v` 或清空 `data/` 来重启服务。完整步骤见[备份与恢复](docs/deployment.md#备份与恢复)。

## 本地启动

开发环境需要 Go 1.26.10、Node.js 24、npm、Mage 和 Docker 工具，数据库默认使用 SQLite，也支持 PostgreSQL 和 MySQL。

在独立的开发目录中准备配置：

```bash
cp .env.example .env
chmod 600 .env
openssl rand -base64 32
```

把生成的完整值填入 `.env` 的 `EDO_SECRETS_KEY=`，然后启动：

```bash
mage start --dev
```

访问 [http://127.0.0.1:5173](http://127.0.0.1:5173)。这个命令会准备 Redis、NATS，并在当前终端运行前后端，前端支持热更新。修改 Go 源码后需要重启，按 `Ctrl+C` 停止前后端。

本地开发需要手工配置固定密钥，已有环境请保留原密钥和 `.env`。不要在同一数据目录同时运行正式 Compose 与本地后端。Mage 安装、后台运行、完整开发容器及常见问题见[本地开发](docs/development.md)。

## 文档

| 文档 | 内容 |
| --- | --- |
| [部署说明](docs/deployment.md) | Compose、端口与镜像源、数据库、更新和备份 |
| [应用自动注册域名](docs/application-domains.md) | 申请和回收子域名、接入 Nginx 或 APISIX、自动续签证书 |
| [应用期限与到期提醒](docs/application-lifetime.md) | 设置演示期限、配置飞书、钉钉、企业微信和邮件提醒 |
| [运行配置](docs/runtime-configuration.md) | 系统设置、环境变量、默认值和生效方式 |
| [本地开发](docs/development.md) | 工具安装、Mage 命令、进程管理和启动排查 |
| [应用与交付](docs/unified-delivery.md) | 应用、流水线、构建与部署方案 |
| [交付操作指南](docs/delivery-workbench.md) | 发布统计、权限诊断、重试、版本比较与晋级 |
| [集群发布](docs/cluster-delivery.md) | Helm 版本管理、蓝绿和金丝雀发布 |
| [域名代理](docs/ingress-proxy.md) | NGINX、APISIX、自动 HTTPS 和 PR 预览 |
| [流水线检查](docs/delivery-checks.md) | 测试报告、变量与密钥、检查和发布保护 |
| [权限说明](docs/access-control.md) | 组织、项目、角色与个人权限 |
| [Kubernetes](docs/kubernetes.md) | 集群接入、资源管理及相关专题 |
| [终端工作区](docs/terminal-workspace.md) | 主机、容器与 Pod 终端及文件操作 |
| [对话助手](docs/assistant.md) | 默认关闭的开发测试功能，由管理员配置启用 |

## 许可

[AGPL-3.0](LICENSE)
