<h1 align="center">EDO · EasyDevOps</h1>

<p align="center"><strong>自托管 CI/CD 与运维平台</strong><br>
覆盖代码构建、审批发布、主机与 Kubernetes 运维、域名证书管理的一体化工作台。</p>

<p align="center">
  <a href="https://github.com/linabellbiu/edo/actions/workflows/ci.yml"><img alt="EDO CI" src="https://github.com/linabellbiu/edo/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/linabellbiu/edo/releases"><img alt="GitHub 发行版" src="https://img.shields.io/github/v/release/linabellbiu/edo?include_prereleases&amp;label=release"></a>
  <a href="docs/deployment.md"><img alt="Linux AMD64 和 ARM64" src="https://img.shields.io/badge/Linux-AMD64%20%7C%20ARM64-2563eb"></a>
  <a href="LICENSE"><img alt="AGPL-3.0" src="https://img.shields.io/badge/license-AGPL--3.0-16835b"></a>
</p>

<p align="center">
  <a href="#快速开始">快速开始</a> ·
  <a href="#功能对比">功能对比</a> ·
  <a href="#发布流程">发布流程</a> ·
  <a href="#核心功能">核心功能</a> ·
  <a href="#独立构建机">独立构建机</a> ·
  <a href="#运行与维护">运行与维护</a> ·
  <a href="#本地开发">本地开发</a> ·
  <a href="#文档">文档</a>
</p>

- **一次构建，多次发布**：同一份已验证制品可跨流水线晋级，支持审批与人工放行，发布记录关联代码提交、制品与日志。
- **内网可构建**：主动拉取 Git 变更，不依赖代码平台回调；支持单机全量运行，也支持控制面与独立构建机分离部署。

## 快速开始

环境要求：Linux 或 macOS，Docker 及 Docker Compose **v2.24.0+**（自动匹配 AMD64 / ARM64）。

### Docker Compose 启动

```bash
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
docker compose up -d
```

默认从 `uswccr.ccs.tencentyun.com/easydevops/edo` 拉取 `api-latest` 和 `web-latest`，首次启动自动生成密钥、密码并初始化数据库，无需登录镜像仓库或手动创建 `.env`。

- **固定版本**：从 [GitHub Releases](https://github.com/linabellbiu/edo/releases) 下载 [Compose 发布包](docs/deployment.md#使用发布包安装)，解压后直接执行 `docker compose up -d`。
- **局域网 / VPN**：建议改用 `./edo-compose up -d`，启动前自动[检查子网冲突](#避免-docker-网络与局域网冲突)。

### 脚本启动

需 Python 3.8+，在 EDO 目录执行 [`edo.sh`](edo.sh)：

```sh
./edo.sh start
```

- 在源码目录运行会使用 Docker Buildx 本地构建镜像；在 Compose 发布包目录运行直接使用包内指定版本镜像。
- 分离部署时，控制面执行 `./edo.sh control start`，构建机配置后执行 `./edo.sh agent start`。

### 首次登录

访问 **[http://localhost:8080](http://localhost:8080)**（服务器部署替换 `localhost`）。默认账号 `admin`，初始密码 `123456`，登录后请立即修改。

## 功能对比

✅ 表示内置能力（部分功能需接入已有基础设施），**—** 表示引用文档未明确说明。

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

## 发布流程

1. **关联仓库**：创建应用并绑定 Git 仓库（私有仓库配置读取凭据）。
2. **创建流水线**：通过「概览 → 快速发布」自动推荐模板，或从「应用模板市场」生成流水线草稿。
3. **构建与部署**：配置分支 / Tag / Pull Request 触发规则、构建与部署任务，指定本地 Docker、远程主机或 Kubernetes 目标并启用执行。
4. **制品晋级与回退**：在「应用 → 更多操作 → 发布版本」中选择已验证版本晋级到目标流水线，支持[版本比较](docs/delivery-workbench.md#重试比较和晋级)及 [Compose 镜像回退](docs/application-versions.md)（镜像回退不影响数据库与外部存储）。

![应用列表中的代码仓库、最近运行、任务状态和关联资源](docs/images/applications.jpg)

## 核心功能

### 可视化流水线

阶段串行执行、阶段内任务支持并行；内置测试报告检查、审批、人工放行，以及多应用串并行发布计划。

![流水线中的阶段、任务与执行顺序](docs/images/pipeline.jpg)

[应用与交付](docs/unified-delivery.md) · [变量、密钥与发布保护](docs/delivery-checks.md)

### 域名与证书

- **域名自动注册**：接入已有 DNS 区域和 Nginx / APISIX 网关，在 Docker 或 Compose 部署后通过「注册域名」任务自动绑定域名与路由。
- **应用有效期**：默认长期，支持设置 1 天、3 天、7 天或 1 个月；到期前通过飞书、钉钉、企业微信或邮件提醒，支持续期或转为长期；到期后停用应用，回收托管的 DNS 记录和网关路由，**保留已部署实例和数据**。
- **证书管理与同步**：无需绑定应用或网关，支持通过 ACME DNS-01 自动签发和续期，并将证书同步到多台 SSH 主机、Nginx、APISIX 或 Kubernetes TLS Secret。
- **PR 预览入口**：Kubernetes 部署后，可选择对应 Service 手动创建预览域名，并在「Ingress → PR 预览」手动关闭入口。

[注册域名](docs/application-domains.md) · [应用期限](docs/application-lifetime.md) · [证书管理](docs/domain-gateways.md) · [PR 预览](docs/ingress-proxy.md#pr-预览)

### 主机与 Kubernetes

- **主机管理**：通过 SSH 接入主机，查看 Docker 容器状态、日志与资源占用；按权限在浏览器打开[主机、容器或 Pod 终端](docs/terminal-workspace.md)。
- **Kubernetes 管理**：跨集群、多命名空间管理工作负载、配置、网络与存储；支持接入已有集群或通过[原生 K3s / k3d](docs/k3s-provisioning.md) 创建集群。

![Kubernetes 工作区中的集群、命名空间和工作负载](docs/images/kubernetes.jpg)

### 团队、权限与监控

- **组织与权限**：按公司、部门、项目组织成员，支持项目角色授权与个人权限限制；支持按需开启飞书、钉钉或邮箱验证码登录。
- **系统监控**：采集 CPU、内存、Go GC、任务、消息队列与数据库连接池指标，保留最近 72 小时历史。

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

控制面与构建机分离部署时，两端需使用同版本 Compose 发布包或源码，并满足 Docker、Compose v2.24.4+、Python 3.8+。

| 顺序 | 位置 | 操作 |
| :---: | --- | --- |
| 1 | 控制面 | 执行 `./edo.sh control start`，配置构建机可访问的 HTTPS 地址。 |
| 2 | EDO 页面 | 进入「系统设置 → 构建设置 → 添加构建机」，设置并发与负载上限并下载一次性 `edo-agent-token`。 |
| 3 | 构建机 | 按[接入说明](docs/build-agents.md#接入一台内网构建机)设置令牌权限，在 `.env` 配置 `EDO_AGENT_URL` 后执行 `./edo.sh agent start`。 |
| 4 | EDO 页面 | 确认构建机在线，按项目启用独立构建机。 |

控制面按 CPU、内存和并发占用调度任务，支持直接检出代码与复用本地缓存。构建机无需开放入站端口，主动长轮询领取任务并上报心跳。详见[私有仓库接入与构建机管理](docs/build-agents.md)。

## 运行与维护

通过 `edo.sh` 启动的环境按部署模式使用对应命令（`./edo.sh --help` 查看完整用法）；直接用 `docker compose` 启动公有镜像的环境继续使用 Docker Compose 管理。

| 操作 | 单机（含构建器） | 控制面 | 独立构建机 |
| --- | --- | --- | --- |
| 启动 | `./edo.sh start` | `./edo.sh control start` | `./edo.sh agent start` |
| 重启 | `./edo.sh restart` | `./edo.sh control restart` | `./edo.sh agent restart` |
| 停止 | `./edo.sh stop` | `./edo.sh control stop` | `./edo.sh agent stop` |
| 构建 / 拉取 | `./edo.sh build` | `./edo.sh control build` | `./edo.sh agent build` |
| 状态 | `./edo.sh status` | `./edo.sh control status` | `./edo.sh agent status` |
| 日志 | `./edo.sh logs` | `./edo.sh control logs` | `./edo.sh agent logs` |
| 检查配置与网络 | `./edo.sh check` | `./edo.sh control check` | `./edo.sh agent check` |

默认 Compose 包含 Web、Go API、PostgreSQL 18、Redis、NATS JetStream 和独立 Docker 构建器；仅 Web 暴露 `8080` 端口并反代 API / WebSocket，内置构建器通过 mTLS 与 API 通信，不挂载宿主机 Docker Socket。

<details>
<summary>检查启动状态和日志</summary>

```bash
docker compose ps -a
curl --fail http://localhost:8080/healthz
curl --fail http://localhost:8080/api/v1/health/ready
docker compose logs --tail 100 bootstrap migrate api web
```

`bootstrap` 和 `migrate` 为一次性任务，`Exited (0)` 属正常。

</details>

<details>
<summary>停止、更新与备份</summary>

停止与启动：`docker compose stop` / `docker compose up -d`。使用默认 `latest` 镜像更新前请确认无运行中任务：

```bash
docker compose pull api web
docker compose up -d
```

固定版本和源码更新见[更新说明](docs/deployment.md#更新发布)。备份需保留 PostgreSQL、应用数据、`data/bootstrap/`（或对应命名卷中的默认密钥）、部署文件及 `.env`；**请勿使用 `down -v` 或清空 `data/` 重启**。详见[备份与恢复](docs/deployment.md#备份与恢复)。

</details>

### 避免 Docker 网络与局域网冲突

需 Python 3.8+。执行 `./edo-compose check` 可检测宿主机路由、VPN 与 Docker 已用子网；使用 `./edo-compose up -d` 启动时会为新建网络自动分配空闲子网，不改动已有网络和 Docker 全局配置。

## 本地开发

依赖：Go 1.26.10、Node.js 24、npm、Mage、Docker。默认使用 SQLite，支持 PostgreSQL 与 MySQL。

首次配置（已有 `.env` 可跳过）：

```bash
test -e .env || cp .env.example .env
chmod 600 .env
openssl rand -base64 32
```

将生成的密钥写入 `.env` 中的 `EDO_SECRETS_KEY`，然后启动前后端：

```bash
mage start --dev
```

访问 [http://127.0.0.1:5173](http://127.0.0.1:5173)（`Ctrl+C` 停止）。正式 Compose 与本地开发请使用独立数据目录。

## 文档

| 分类 | 文档 |
| --- | --- |
| 安装与运维 | [部署说明](docs/deployment.md) · [运行配置与环境变量](docs/runtime-configuration.md) · [独立构建机](docs/build-agents.md) |
| 构建与交付 | [应用与交付](docs/unified-delivery.md) · [流水线检查](docs/delivery-checks.md) · [交付操作](docs/delivery-workbench.md) · [版本回退](docs/application-versions.md) |
| 域名与证书 | [自动注册](docs/application-domains.md) · [应用期限](docs/application-lifetime.md) · [证书同步](docs/domain-gateways.md) · [域名代理](docs/ingress-proxy.md) |
| 基础设施 | [Kubernetes](docs/kubernetes.md) · [K3s 安装](docs/k3s-provisioning.md) · [终端工作区](docs/terminal-workspace.md) |
| 团队与辅助 | [访问控制](docs/access-control.md) · [对话助手（实验功能）](docs/assistant.md) |
| 参与开发 | [本地开发](docs/development.md) · [贡献指南](CONTRIBUTING.md) · [安全问题反馈](SECURITY.md) · [变更记录](CHANGELOG.md) |

## 许可

[AGPL-3.0](LICENSE)
