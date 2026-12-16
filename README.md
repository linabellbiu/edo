<!-- readme-skill:begin hero -->
<h1 align="center">EDO · EasyDevOps</h1>

<p align="center">面向工程团队的自托管 CI/CD 与运维平台，在一个工作台内完成代码构建、审批发布、主机与 Kubernetes 管理及域名证书自动化。</p>

<p align="center">
  <a href="https://github.com/linabellbiu/edo/actions/workflows/ci.yml"><img alt="CI 状态" src="https://img.shields.io/github/actions/workflow/status/linabellbiu/edo/ci.yml?branch=main&amp;style=flat&amp;label=CI"></a>
  <a href="https://github.com/linabellbiu/edo/releases"><img alt="GitHub 发行版" src="https://img.shields.io/github/v/release/linabellbiu/edo?include_prereleases&amp;style=flat&amp;label=release"></a>
  <a href="docs/deployment.md"><img alt="支持 Linux AMD64 与 ARM64" src="https://img.shields.io/badge/Linux-AMD64%20%7C%20ARM64-2563eb?style=flat"></a>
  <a href="LICENSE"><img alt="AGPL-3.0 许可证" src="https://img.shields.io/badge/license-AGPL--3.0-16835b?style=flat"></a>
</p>

<p align="center">
  <a href="#快速开始">快速开始</a> ·
  <a href="#架构与运行流">架构与运行流</a> ·
  <a href="#核心功能">核心功能</a> ·
  <a href="#文档">文档</a>
</p>

![应用列表中的代码仓库、最近运行、任务状态与关联资源](docs/images/applications.jpg)
<!-- readme-skill:end hero -->

<!-- readme-skill:begin quick-start -->
## 快速开始

### 脚本启动

在 Linux 或 macOS 上准备 Git、Docker 和 Docker Compose **v2.24.0+**。AMD64 与 ARM64 使用同一套命令。

```sh
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
./edo.sh start
```

[`edo.sh`](edo.sh) 自动检查网络，使用已发布的 Docker 镜像启动控制面和内置构建器。本地缺少镜像时自动拉取。首次启动会生成密钥和数据库密码并初始化数据库，无需手动创建 `.env`。

要从源码构建 EDO，请准备 Docker Buildx，将最后一行换成 `./edo.sh build start`。需要分开部署时，见[独立构建机](#独立构建机)。

### 首次访问与验证

服务就绪后访问 [http://localhost:8080](http://localhost:8080)（服务器部署将 `localhost` 替换为实际地址）：

- 默认管理员账号 `admin`，初始密码 `123456`（登录后请立即修改，已有账号不会被覆盖）。
- 健康检查：`http://localhost:8080/healthz`（Web）与 `http://localhost:8080/api/v1/health/ready`（数据库、Redis、NATS 就绪）。
<!-- readme-skill:end quick-start -->

<!-- readme-skill:begin architecture -->
## 架构与运行流

NGINX 提供 Web 静态资源并反向代理 HTTP API 与 WebSocket。Go 后端在同一进程中处理 API 请求、调度流水线并执行后台任务。

两种部署方式默认都使用 Docker-in-Docker（DinD）构建。单机部署时，控制面直接调用内置 DinD。分开部署时，每台独立构建机都运行 Agent 和自己的 DinD。Agent 通过 HTTPS 长轮询向控制面领取任务，再通过 mTLS 调用本机 DinD。

```mermaid
flowchart LR
    Browser["Web 控制台<br/>Vue 3 · NGINX :8080"] -->|HTTP / WebSocket| API["Go API 与调度服务<br/>edo server"]
    API -->|业务数据| PG[("PostgreSQL 18<br/>SQLite / MySQL")]
    API -->|会话 · 锁 · 监控| Redis[("Redis 7")]
    API -->|任务队列| NATS["NATS JetStream"]
    API -->|mTLS :2376| Builder["内置 DinD 构建器"]
    Agent["独立构建机<br/>Agent + DinD"] -->|HTTPS 长轮询| API
    API -->|SSH · Docker · K8s · DNS| Targets["目标主机 · 集群 · 网关"]

    classDef client fill:#3B82F6,stroke:#2563EB,color:#fff,stroke-width:2px
    classDef service fill:#10B981,stroke:#059669,color:#fff,stroke-width:2px
    classDef data fill:#8B5CF6,stroke:#7C3AED,color:#fff,stroke-width:2px
    classDef queue fill:#06B6D4,stroke:#0891B2,color:#fff,stroke-width:2px
    classDef gateway fill:#F59E0B,stroke:#D97706,color:#fff,stroke-width:2px

    class Browser client
    class API,Builder,Agent service
    class PG,Redis data
    class NATS queue
    class Targets gateway
```

- **一次构建，多次发布**：同一份已验证制品可跨流水线晋级，支持审批与人工放行，发布记录关联代码提交、制品摘要与执行日志。
- **内网可构建**：主动检查 Git 仓库变更，不依赖代码平台回调；支持单机全量运行，也支持控制面与内网构建机分离部署。
<!-- readme-skill:end architecture -->

<!-- readme-skill:begin capabilities -->
## 核心功能

### 可视化流水线与交付

- **交付流程**：关联 Git 仓库后通过「概览 → 快速发布」或「应用模板市场」创建流水线；阶段串行执行、阶段内任务支持并行，支持分支 / Tag / Pull Request 触发与多应用发布计划。
- **检查与保护**：内置测试覆盖率报告门槛、SQLFluff / Trivy / Gitleaks 扫描、Goose 数据库迁移、变量密钥分级管理、审批与人工放行。
- **版本与回退**：在「应用 → 更多操作 → 发布版本」支持版本对比、跨流水线[制品晋级](docs/delivery-workbench.md#重试比较和晋级)以及 [Compose 镜像回退](docs/application-versions.md)（镜像回退不影响数据库与外部存储）。

![流水线中的阶段、任务与执行顺序](docs/images/pipeline.jpg)

[应用与交付](docs/unified-delivery.md) · [变量、密钥与发布保护](docs/delivery-checks.md)

### 域名与证书

- **域名自动注册**：接入已有 DNS 区域和 Nginx / APISIX 网关，在 Docker 或 Compose 部署后通过「注册域名」任务自动绑定域名与路由。
- **应用有效期**：默认长期，支持设置 1 天、3 天、7 天或 1 个月；到期前通过飞书、钉钉、企业微信或邮件提醒，支持续期或转为长期；到期后停用应用，回收托管的 DNS 记录和网关路由，保留已部署实例和数据。
- **证书管理与同步**：无需绑定应用或网关，支持通过 ACME DNS-01 自动签发和续期，并将证书同步到多台 SSH 主机、Nginx、APISIX 或 Kubernetes TLS Secret。
- **PR 预览入口**：Kubernetes 部署后，可选择对应 Service 手动创建预览域名，并在「Ingress → PR 预览」手动关闭入口。

[注册域名](docs/application-domains.md) · [应用期限](docs/application-lifetime.md) · [证书管理](docs/domain-gateways.md) · [PR 预览](docs/ingress-proxy.md#pr-预览)

### 主机与 Kubernetes

- **主机运维**：通过 SSH 接入主机，查看 Docker 容器状态、日志与资源占用；按权限在浏览器打开[主机、容器或 Pod 终端](docs/terminal-workspace.md)并操作文件。
- **Kubernetes 管理**：跨集群、多命名空间管理工作负载、配置、网络与存储；支持接入已有集群或通过[原生 K3s / k3d](docs/k3s-provisioning.md) 创建集群。

![Kubernetes 工作区中的集群、命名空间与工作负载](docs/images/kubernetes.jpg)

### 团队、权限与监控

- **组织与权限**：按公司、部门、项目组织成员，支持项目角色授权、个人权限限制与全局默认项目兜底；支持按需开启飞书、钉钉、LDAP、OAuth 或邮箱验证码登录。
- **系统监控**：内置采集 CPU、内存、Go GC、任务、消息队列与数据库连接池指标，持久化保留最近 72 小时历史。

<details>
<summary>查看登录页、登录方式与系统监控界面</summary>

![登录页界面](docs/images/login.png)

![登录方式设置界面](docs/images/login-methods.jpg)

![系统监控中的资源占用与历史趋势](docs/images/monitoring.jpg)

</details>
<!-- readme-skill:end capabilities -->

<!-- readme-skill:begin comparison -->
## 功能对比

下表对比常见自托管方案的开箱能力（部分能力需接入已有基础设施，“—”表示引用文档未明确说明）：

| 能力 | **EDO** | [Jenkins](https://www.jenkins.io/doc/book/pipeline/) | **Drone + Ansible + Portainer** |
| :--- | :---: | :---: | :---: |
| 安装方式 | [`./edo.sh start`](#脚本启动) | [Docker](https://www.jenkins.io/doc/book/installing/docker/) | 分别部署 |
| 流水线编排 | 内置可视化 | Pipeline 脚本 | YAML |
| 流水线定义 | 平台保存 | `Jenkinsfile` | `.drone.yml` |
| 构建执行 | 内置 DinD 或 Agent + DinD | [Agent](https://www.jenkins.io/doc/book/using/using-agents/) | [Runner](https://docs.drone.io/runner/overview/) |
| 发布确认 | 内置人工放行 | [input 步骤](https://www.jenkins.io/doc/pipeline/steps/pipeline-input-step/) | [手动晋级](https://docs.drone.io/promote/) |
| SSH 部署 | 内置 | [SSH 插件](https://plugins.jenkins.io/ssh-steps/) | Ansible |
| 容器运维 | 内置日志与终端 | — | Portainer |
| Kubernetes | 内置多集群发布 | [kubectl 插件](https://plugins.jenkins.io/kubernetes-cli/) | [Portainer](https://docs.portainer.io/user/kubernetes) |
| 发布回退 | 内置（Compose） | — | — |
| 自动 HTTPS | 内置（Nginx / APISIX） | — | — |
| PR 预览 | 手动创建 | — | — |
| AI 排障 | 实验功能 | — | — |
<!-- readme-skill:end comparison -->

<!-- readme-skill:begin build-agents -->
## 独立构建机

控制面与构建机分离部署时，两端使用同版本的 Compose 发布包或源码，并安装 Docker 和 Compose **v2.24.4+**。下表默认使用已发布的镜像。从源码构建并启动时，两端分别执行 `./edo.sh control build start` 和 `./edo.sh agent build start`。

| 顺序 | 位置 | 操作 |
| :---: | --- | --- |
| 1 | 控制面 | 执行 `./edo.sh control start` 启动控制面（不启动内置 DinD），配置构建机可访问的 HTTPS 地址。 |
| 2 | EDO 页面 | 进入「系统设置 → 构建设置 → 添加构建机」，配置并发与负载上限并下载一次性 `edo-agent-token`。 |
| 3 | 构建机 | 按[接入说明](docs/build-agents.md#接入一台内网构建机)设置令牌权限，在 `.env` 配置 `EDO_AGENT_URL` 后执行 `./edo.sh agent start`，启动 Agent 和本机 DinD。 |
| 4 | EDO 页面 | 确认构建机在线，按项目启用独立构建机。 |

控制面按 CPU、内存与并发压力动态调度任务；构建机无需开放入站端口，支持直接检出源码与复用本地依赖缓存。详见 [独立构建机](docs/build-agents.md)。
<!-- readme-skill:end build-agents -->

<!-- readme-skill:begin operations -->
## 运行与维护

单机部署执行 `./edo.sh status` 查看状态，执行 `./edo.sh logs` 跟踪日志。`bootstrap` 和 `migrate` 是一次性任务，显示 `Exited (0)` 属正常。

[脚本命令速查](docs/deployment.md#脚本命令速查) · [更新发布](docs/deployment.md#更新发布) · [备份与恢复](docs/deployment.md#备份与恢复)
<!-- readme-skill:end operations -->

<!-- readme-skill:begin development -->
## 本地开发

依赖：Go **1.26.10**、Node.js **24**、npm、Mage、Docker。默认使用 SQLite，支持 PostgreSQL 与 MySQL。

首次配置（已有 `.env` 可跳过）：

```bash
test -e .env || cp .env.example .env
chmod 600 .env
openssl rand -base64 32
```

将生成的 32 字节 Base64 密钥填入 `.env` 中的 `EDO_SECRETS_KEY`，在仓库根目录启动前后端：

```bash
mage start --dev
```

访问 [http://127.0.0.1:5173](http://127.0.0.1:5173)（`Ctrl+C` 停止）。正式 Compose 与本地开发请使用独立数据目录。完整开发说明见 [本地开发](docs/development.md)。
<!-- readme-skill:end development -->

<!-- readme-skill:begin docs -->
## 文档

| 分类 | 文档 |
| --- | --- |
| 安装与运维 | [部署说明](docs/deployment.md) · [运行配置](docs/runtime-configuration.md) · [独立构建机](docs/build-agents.md) |
| 构建与交付 | [应用与交付](docs/unified-delivery.md) · [流水线检查](docs/delivery-checks.md) · [交付操作](docs/delivery-workbench.md) · [版本与回退](docs/application-versions.md) |
| 域名与证书 | [自动注册](docs/application-domains.md) · [应用期限](docs/application-lifetime.md) · [证书同步](docs/domain-gateways.md) · [域名代理](docs/ingress-proxy.md) |
| 基础设施 | [Kubernetes](docs/kubernetes.md) · [K3s 安装](docs/k3s-provisioning.md) · [终端工作区](docs/terminal-workspace.md) |
| 团队与辅助 | [访问控制](docs/access-control.md) · [对话助手（实验功能）](docs/assistant.md) · [架构说明](docs/refactor.md) |
| 参与开发 | [本地开发](docs/development.md) · [测试说明](docs/testing.md) · [安全问题反馈](SECURITY.md) |
<!-- readme-skill:end docs -->

<!-- readme-skill:begin license -->
## 许可

[AGPL-3.0](LICENSE)
<!-- readme-skill:end license -->
