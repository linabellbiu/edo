<h1 align="center">EDO · EasyDevOps</h1>

<p align="center"><strong>面向中小团队的自托管 CI/CD 与运维平台</strong><br>
从 Git 提交到 Docker 和 Kubernetes 发布，在一个工作台里完成构建、审批、部署和排障。</p>

<p align="center">
  <a href="https://github.com/linabellbiu/edo/actions/workflows/ci.yml"><img alt="EDO CI" src="https://github.com/linabellbiu/edo/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/linabellbiu/edo/releases"><img alt="GitHub 发行版" src="https://img.shields.io/github/v/release/linabellbiu/edo?include_prereleases&amp;label=release"></a>
  <a href="docs/deployment.md"><img alt="Linux AMD64 和 ARM64" src="https://img.shields.io/badge/Linux-AMD64%20%7C%20ARM64-2563eb"></a>
  <a href="LICENSE"><img alt="AGPL-3.0" src="https://img.shields.io/badge/license-AGPL--3.0-16835b"></a>
</p>

<p align="center">
  <a href="#快速开始">快速开始</a> ·
  <a href="#脚本启动">脚本启动</a> ·
  <a href="#功能对比">功能对比</a> ·
  <a href="#第一次发布">第一次发布</a> ·
  <a href="#功能与界面">功能与界面</a> ·
  <a href="#独立构建机">独立构建机</a> ·
  <a href="#本地启动">本地开发</a> ·
  <a href="#文档">文档</a>
</p>

**一次构建，多次发布。** 测试通过后，将同一份制品晋级到生产环境，保留生产审批。每次发布都能追溯到对应的代码提交、制品和任务日志。

**在内网构建。** EDO 主动检查 Git 仓库变更，代码平台无需回调内网。可以在一台机器上运行全部服务，也可以把控制面放在云端，让内网构建机主动领取任务。

## 快速开始

在 Linux 或 macOS 上准备 Docker 和 Docker Compose **v2.24.0** 或更高版本。Docker 会自动选用 AMD64 或 ARM64 镜像，Apple Silicon 同样适用。以下两种启动方式任选一种。

### Docker Compose 启动

安装 Git 后，执行以下命令直接使用已发布的镜像。若要[用脚本启动](#脚本启动)，只执行前两行。

```bash
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
docker compose up -d
```

默认从腾讯云公有仓库 `uswccr.ccs.tencentyun.com/easydevops/edo` 拉取 `api-latest` 和 `web-latest`。首次启动自动生成密钥和数据库密码、初始化数据库，无需登录镜像仓库、创建 `.env` 或编译源码。

- **固定版本**　从 [GitHub Releases](https://github.com/linabellbiu/edo/releases) 下载 [Compose 部署包](docs/deployment.md#使用发布包安装)，解压后直接运行 `docker compose up -d`，无需 Git。
- **局域网或 VPN**　建议将最后一条命令换成 `./edo-compose up -d`，先[检查子网冲突](#避免-docker-网络与局域网冲突)。

### 脚本启动

安装 Python 3.8 或更高版本，在 EDO 目录运行 [`edo.sh`](edo.sh)。单机模式会检查网络，启动控制面和内置构建器，等待服务就绪。

```sh
./edo.sh start
```

在 **Git 源码目录**运行时，脚本用 Docker Buildx 构建 API 和 Web。在 **Compose 发布包**中运行时，脚本使用包内指定版本的镜像。旧包若未提供单机命令，可用 `./edo-compose up -d`。

分开部署时，云端执行 `./edo.sh control start`，内网构建机[配置地址和令牌](#独立构建机)后执行 `./edo.sh agent start`。查看[重启、停止、构建和日志命令](#运行与维护)。

### 首次登录

打开 **[http://localhost:8080](http://localhost:8080)**，服务器部署时将 `localhost` 换成服务器地址。全新安装的初始账号为 `admin`，密码为 `123456`。登录后请立即修改密码。已有账号不会被覆盖。

## 功能对比

✅ 表示内置能力，使用时可能需要接入已有服务。**—** 表示所引用的项目文档未明确说明。

| 能力 | **EDO** | [Jenkins](https://www.jenkins.io/doc/book/pipeline/) | **Drone + Ansible + Portainer** |
| :--- | :---: | :---: | :---: |
| 安装方式 | Compose / [edo.sh](#脚本启动) | [Docker](https://www.jenkins.io/doc/book/installing/docker/) | 分别部署 |
| 流水线编排 | ✅ 可视化 | Pipeline 脚本 | YAML |
| 流水线定义 | 平台保存 | `Jenkinsfile` | `.drone.yml` |
| 构建执行 | 内置或独立构建机 | [Agent](https://www.jenkins.io/doc/book/using/using-agents/) | [Runner](https://docs.drone.io/runner/overview/) |
| 发布确认 | ✅ 人工放行 | [input 步骤](https://www.jenkins.io/doc/pipeline/steps/pipeline-input-step/) | [手动晋级](https://docs.drone.io/promote/) |
| SSH 部署 | ✅ 内置 | [SSH 插件](https://plugins.jenkins.io/ssh-steps/) | Ansible |
| 容器运维 | ✅ 日志与终端 | — | Portainer |
| Kubernetes | ✅ 多集群发布 | [kubectl 插件](https://plugins.jenkins.io/kubernetes-cli/) | [Portainer](https://docs.portainer.io/user/kubernetes) |
| 发布回退 | ✅ Compose | — | — |
| 自动 HTTPS | ✅&nbsp;Nginx&nbsp;/&nbsp;APISIX | — | — |
| PR 预览 | 手动创建 | — | — |
| AI 排障 | 实验功能 | — | — |

[Drone](https://docs.drone.io/pipeline/configuration/) 执行流水线，[Ansible](https://docs.ansible.com/ansible/latest/getting_started/introduction.html) 通过 SSH 部署到主机，[Portainer](https://docs.portainer.io/user/docker/containers) 管理容器。表中仅列出各方案的常见用法。

## 第一次发布

以带有 `Dockerfile` 的订单服务 `orders` 为例，先发布到测试环境，再把验证过的镜像用于生产。

1. **关联仓库。** 创建应用 `orders`，选择 Git 仓库。私有仓库需要配置读取凭据。
2. **生成草稿。** 打开「概览 → 快速发布」，选择应用。EDO 检查默认分支并推荐模板，也可以从「应用模板市场」选择。新草稿默认停用。
3. **发布到测试环境。** 选择分支、Tag 或 Pull Request 触发规则，配置测试、镜像构建和部署任务。选择本地 Docker、远程主机或 Kubernetes 部署目标，核对后启用流水线。提交代码，在运行记录里查看每一步的日志。
4. **晋级到生产环境。** 准备好同一应用下使用该制品的生产流水线。在「应用 → 更多操作 → 发布版本」选择测试通过的版本，点击「晋级」。核对镜像摘要、目标和审批步骤后执行，沿用已验证的镜像。

![应用列表中的代码仓库、最近运行、任务状态和关联资源](docs/images/applications.jpg)

可以[比较两次发布](docs/delivery-workbench.md#重试比较和晋级)，或在符合条件时[回退 Compose 镜像](docs/application-versions.md)。镜像回退不会恢复数据库和外部存储。

## 功能与界面

### 可视化流水线

阶段依次执行，同一阶段的任务可以并行。例如先并行构建前端和 API 镜像，再用 Compose 一起部署。生产发布前可以加入测试报告检查、审批或人工放行。多个应用一起上线时，使用发布计划安排并行或顺序执行。

![流水线中的阶段、任务与执行顺序](docs/images/pipeline.jpg)

[应用与交付](docs/unified-delivery.md) · [变量、密钥与发布保护](docs/delivery-checks.md)

### 临时环境、域名与证书

- **同一应用，不同域名。** 具备域名权限的成员配置已有 DNS 区域和 Nginx 或 APISIX 网关。开发者在 Docker 或 Compose 部署后添加「注册域名」任务，测试和生产流水线可分别使用 `orders-test.example.com` 和 `orders.example.com`。
- **给演示应用设期限。** 默认长期，也可选 1 天、3 天、7 天或 1 个月。到期前通过飞书、钉钉、企业微信或邮件提醒，可续期或改为长期。到期后停用应用，回收托管的 DNS 记录和网关路由，**保留已部署的实例和数据**。
- **只管理证书。** 无需绑定应用或网关。通过 ACME DNS-01 签发和续期，一张证书可同步到多台 SSH 主机、Nginx、APISIX 或 Kubernetes TLS Secret。
- **给 PR 提供预览地址。** 发布到 Kubernetes 后，选择该 PR 独立的 Service，确认创建预览域名。合并或关闭 PR 后，在「Ingress → PR 预览」手动关闭入口。

[注册域名](docs/application-domains.md) · [应用期限](docs/application-lifetime.md) · [证书管理](docs/domain-gateways.md) · [PR 预览](docs/ingress-proxy.md#pr-预览)

### 主机与 Kubernetes

通过 SSH 接入主机，查看 Docker 容器状态、日志和资源占用。具备相应权限的成员可在浏览器打开[主机、容器或 Pod 终端](docs/terminal-workspace.md)。

在多个集群和命名空间中查看工作负载、配置、网络和存储。可以接入已有集群，也可以用[原生 K3s 或 k3d](docs/k3s-provisioning.md) 创建集群。使用 Flux 或 Argo Rollouts 的团队还可以管理 [Helm 版本、蓝绿和金丝雀发布](docs/cluster-delivery.md)。

![Kubernetes 工作区中的集群、命名空间和工作负载](docs/images/kubernetes.jpg)

### 团队、权限与监控

按公司、部门和项目组织成员，在项目内分配角色并单独限制个人操作。管理员可按需开启飞书、钉钉或邮箱验证码登录。系统监控记录 CPU、内存、Go GC、任务、消息队列和数据库连接池的变化，保留最近 72 小时的历史。

<details>
<summary>查看登录页和登录方式设置</summary>

![登录页](docs/images/login.png)

![登录方式设置](docs/images/login-methods.jpg)

</details>

<details>
<summary>查看系统监控</summary>

![系统监控中的资源占用和历史趋势](docs/images/monitoring.jpg)

</details>

## 独立构建机

默认安装自带构建器。要让云端只运行控制面，在两台机器上分别解压包含 `edo.sh` 的**同版本** [Compose 发布包](https://github.com/linabellbiu/edo/releases)。两端均需 Docker、Compose v2.24.4+ 和 Python 3.8+。也可以在同版本源码目录运行以下脚本，脚本会先在本机编译镜像。

| 顺序 | 位置 | 操作 |
| :---: | --- | --- |
| 1 | 云端控制面 | 执行 `./edo.sh control start`，配置内网构建机可访问的 HTTPS 地址。 |
| 2 | EDO 页面 | 进入目标项目的「系统设置 → 构建设置 → 添加构建机」，设置并发和负载上限，下载一次性提供的 `edo-agent-token`。 |
| 3 | 内网构建机 | 按[接入说明](docs/build-agents.md#接入一台内网构建机)设置令牌文件权限，在该机的 `.env` 填写 `EDO_AGENT_URL`，执行 `./edo.sh agent start`。 |
| 4 | EDO 页面 | 确认构建机在线，按项目启用独立构建机。 |

控制面按 CPU、内存和并发占用分配任务。每台构建机可以同时执行多个任务，同一流水线是否允许多次运行并行由流水线设置决定。默认长轮询最多等待 5 秒，每 5 秒上报一次心跳，10 秒未收到心跳即判定离线。

配置直接检出后，构建机从 Git 拉取指定提交并复用本地依赖缓存。控制面仍需检查仓库变更、连接部署目标并保存最终文件制品。构建机无需开放入站端口，领取新任务时需要连通控制面。详见[私有仓库接入与构建机管理](docs/build-agents.md)。

## 运行与维护

用 `edo.sh` 启动后，按部署方式选择同一列的命令，执行 `./edo.sh --help` 可查看用法。通过 `docker compose up -d` 直接运行公有镜像的环境，请继续用 Docker Compose 管理，避免切换到本地构建的镜像。

| 操作 | 单机（含构建器） | 云端控制面 | 独立构建机 |
| --- | --- | --- | --- |
| 启动 | `./edo.sh start` | `./edo.sh control start` | `./edo.sh agent start` |
| 重启应用 | `./edo.sh restart` | `./edo.sh control restart` | `./edo.sh agent restart` |
| 停止 | `./edo.sh stop` | `./edo.sh control stop` | `./edo.sh agent stop` |
| 构建或拉取镜像 | `./edo.sh build` | `./edo.sh control build` | `./edo.sh agent build` |
| 查看状态 | `./edo.sh status` | `./edo.sh control status` | `./edo.sh agent status` |
| 跟踪日志 | `./edo.sh logs` | `./edo.sh control logs` | `./edo.sh agent logs` |
| 检查配置和网络 | `./edo.sh check` | `./edo.sh control check` | `./edo.sh agent check` |

`build` 在源码目录构建镜像，在发布包目录拉取镜像。`restart` 使用已有镜像并重读配置，`stop` 保留数据卷和缓存。重启或停止前，请等待正在执行的任务结束。

默认 Compose 启动 Web、Go API、PostgreSQL 18、Redis、NATS JetStream 和独立 Docker 构建器。仅 Web 对外开放 `8080` 端口，转发 API 和 WebSocket。内置构建器以特权模式运行，使用 mTLS 与 API 通信，宿主机 Docker Socket 不挂入容器。

<details>
<summary>检查启动状态和日志</summary>

```bash
docker compose ps -a
curl --fail http://localhost:8080/healthz
curl --fail http://localhost:8080/api/v1/health/ready
docker compose logs --tail 100 bootstrap migrate api web
```

`bootstrap` 和 `migrate` 是一次性任务，显示 `Exited (0)` 正常。其余服务应保持健康。最后打开登录页确认可以访问。

</details>

<details>
<summary>停止、更新与备份</summary>

在原安装目录执行 `docker compose stop` 停止服务，使用 `docker compose up -d` 再次启动。沿用原项目名、环境文件和卷配置。

使用默认 `latest` 镜像时，确认没有正在执行的发布任务，再拉取新版并启动。固定版本和源码部署请按[更新说明](docs/deployment.md#更新发布)操作。

```bash
docker compose pull api web
docker compose up -d
```

更新后检查健康接口和页面。备份时保留 PostgreSQL、应用数据、部署文件和实际使用的 `.env`。默认密钥保存在 `data/bootstrap/`，使用命名卷时保存在应用数据卷内。丢失密钥会导致已有凭据无法解密。**不要使用 `down -v` 或清空 `data/` 来重启服务。** 详见[备份与恢复](docs/deployment.md#备份与恢复)。

</details>

### 避免 Docker 网络与局域网冲突

在 macOS 或 Linux 上使用本机 Docker 时，安装 Python 3.8 或更高版本即可运行 `./edo-compose check` 检查 IPv4 路由、VPN 路由和 Docker 已用子网。使用 `./edo-compose up -d` 启动时，工具会为新建的应用网络和构建器网络分别选择空闲子网。

已有网络沿用原子网。当前项目冲突时停止启动，其他项目冲突时提示受影响的网络和网段。工具不会修改 Docker 全局配置或迁移已有网络。直接运行 `docker compose up -d` 时由 Docker 分配子网。切换网络或 VPN 后可重新检查。

并行部署使用独立项目名（`-p`）、端口和存储。通过 `-f` 指定自定义 Compose 文件。

## 本地启动

开发环境使用 Go 1.26.10、Node.js 24、npm、Mage 和 Docker。默认数据库为 SQLite，也支持 PostgreSQL 和 MySQL。

在独立开发目录首次配置时运行以下命令。已有 `.env` 和密钥的环境直接保留原配置，跳到启动步骤。

```bash
test -e .env || cp .env.example .env
chmod 600 .env
openssl rand -base64 32
```

把生成的完整值填入 `.env` 的 `EDO_SECRETS_KEY`，再启动开发服务。

```bash
mage start --dev
```

打开 [http://127.0.0.1:5173](http://127.0.0.1:5173)。Mage 会准备 Redis 和 NATS，在当前终端启动前后端。前端支持热更新，修改 Go 源码后需重启，按 `Ctrl+C` 停止前后端。正式 Compose 和开发后端应使用独立的数据目录。

## 文档

| 想做什么 | 相关指南 |
| --- | --- |
| 安装、配置与升级 | [部署说明](docs/deployment.md) · [运行配置与环境变量](docs/runtime-configuration.md) · [独立构建机](docs/build-agents.md) |
| 构建、发布与回退 | [应用与交付](docs/unified-delivery.md) · [流水线检查](docs/delivery-checks.md) · [交付操作](docs/delivery-workbench.md) · [版本回退](docs/application-versions.md) |
| 管理域名和证书 | [自动注册](docs/application-domains.md) · [应用期限](docs/application-lifetime.md) · [证书同步](docs/domain-gateways.md) · [域名代理](docs/ingress-proxy.md) |
| 管理基础设施 | [Kubernetes](docs/kubernetes.md) · [集群发布](docs/cluster-delivery.md) · [K3s 安装](docs/k3s-provisioning.md) · [终端工作区](docs/terminal-workspace.md) |
| 管理团队和权限 | [访问控制](docs/access-control.md) · [对话助手（实验功能）](docs/assistant.md) |
| 参与开发 | [本地开发](docs/development.md) · [贡献指南](CONTRIBUTING.md) · [安全问题反馈](SECURITY.md) · [变更记录](CHANGELOG.md) |

## 许可

[AGPL-3.0](LICENSE)
