<!-- readme-skill:begin hero -->
<h1 align="center">EDO</h1>

<p align="center">自托管的 CI/CD 平台。从 Git 仓库构建镜像，审批发布，管理主机、Kubernetes 和域名证书。</p>

<p align="center">
  <a href="https://github.com/linabellbiu/edo/actions/workflows/ci.yml"><img alt="CI 状态" src="https://img.shields.io/github/actions/workflow/status/linabellbiu/edo/ci.yml?branch=main&amp;style=flat&amp;label=CI"></a>
  <a href="https://github.com/linabellbiu/edo/releases"><img alt="GitHub 发行版" src="https://img.shields.io/github/v/release/linabellbiu/edo?include_prereleases&amp;style=flat&amp;label=release"></a>
  <a href="docs/deployment.md"><img alt="支持 Linux AMD64 与 ARM64" src="https://img.shields.io/badge/Linux-AMD64%20%7C%20ARM64-2563eb?style=flat"></a>
  <a href="LICENSE"><img alt="AGPL-3.0 许可证" src="https://img.shields.io/badge/license-AGPL--3.0-16835b?style=flat"></a>
</p>

<p align="center">
  <a href="#快速开始">快速开始</a>　<a href="#界面演示">界面演示</a>　<a href="#分开部署">分开部署</a>　<a href="#文档">文档</a>
</p>
<!-- readme-skill:end hero -->

<!-- readme-skill:begin quick-start -->
## 快速开始

**只有一台机器，执行下方三行即可。** 如果准备在 NAS 上运行控制面、用自己的电脑构建，请直接跳到[分开部署](#分开部署)，不用先启动单机版。

准备好 Git、Docker 和 Docker Compose 插件（单机 v2.24.0+，分开部署 v2.24.4+）。Linux 和 macOS、AMD64 和 ARM64 使用相同命令。

```sh
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
./edo.sh start
```

脚本检查网络，拉取本机缺少的镜像，启动控制面、数据库和内置构建器。首次启动自动生成密钥和数据库密码，无需创建 `.env`，也无需安装 Go 或 Node.js。

打开 [http://localhost:8080](http://localhost:8080)。在服务器上部署时，将 `localhost` 换成服务器地址。空库首次登录使用 `admin` 和 `123456`，登录后请立即修改密码。
<!-- readme-skill:end quick-start -->

<!-- readme-skill:begin screenshots -->
## 界面演示

以下截图来自早期版本，点击图片可查看大图。

<table>
  <tr>
    <td width="50%" align="center" valign="top">
      <strong>应用管理</strong><br>
      <a href="docs/images/applications.jpg"><img src="docs/images/applications.jpg" alt="查看应用的代码仓库、最近运行和部署实例数量"></a>
    </td>
    <td width="50%" align="center" valign="top">
      <strong>流水线编排</strong><br>
      <a href="docs/images/pipeline.jpg"><img src="docs/images/pipeline.jpg" alt="从代码触发开始，依次编排构建和部署任务"></a>
    </td>
  </tr>
  <tr>
    <td align="center" valign="top">
      <strong>K8s 工作负载</strong><br>
      <a href="docs/images/kubernetes.jpg"><img src="docs/images/kubernetes.jpg" alt="按集群和命名空间查看 Kubernetes 工作负载、就绪副本和镜像"></a>
    </td>
    <td align="center" valign="top">
      <strong>登录方式</strong><br>
      <a href="docs/images/login-methods.jpg"><img src="docs/images/login-methods.jpg" alt="配置飞书、钉钉和 LDAP 等登录方式"></a>
    </td>
  </tr>
  <tr>
    <td align="center" valign="top">
      <strong>系统监控</strong><br>
      <a href="docs/images/monitoring.jpg"><img src="docs/images/monitoring.jpg" alt="查看 CPU、内存、任务队列和数据库连接趋势"></a>
    </td>
    <td align="center" valign="top">
      <strong>账号登录</strong><br>
      <a href="docs/images/login.png"><img src="docs/images/login.png" alt="使用用户名和密码登录 EDO"></a>
    </td>
  </tr>
</table>
<!-- readme-skill:end screenshots -->

<!-- readme-skill:begin build-agents -->
## 分开部署

以 NAS 和一台电脑为例。NAS 运行控制台和调度服务，电脑主动领取构建任务。电脑需要能访问 NAS 和代码仓库，无需开放入站端口。

### 1. 在 NAS 上启动控制面

通过 SSH 登录 NAS，进入用于长期保存 EDO 数据的目录，执行以下命令。

```sh
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
./edo.sh control start
./edo.sh control status
```

在电脑浏览器打开 NAS 的地址，例如 `http://192.168.1.10:8080`。将示例 IP 换成 NAS 实际地址。首次登录使用 `admin` 和 `123456`，立即修改密码。

### 2. 在控制台添加构建机

切换到要运行流水线的项目，进入 **系统设置 → 构建设置 → 添加构建机**。填写名称，例如 `mac-builder`，同一局域网选择 **内网令牌**。先保留弹窗，等电脑准备好后再生成令牌。

### 3. 在电脑上启动构建机

在电脑的终端执行以下命令。两端使用同一版本的 EDO。

```sh
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
./edo.sh agent start
```

等镜像准备完成，按终端提示依次输入以下两项。

| 提示 | 填写内容 |
| --- | --- |
| 控制面地址 | 填写浏览器访问 NAS 的完整地址，例如 `http://192.168.1.10:8080`。不要填 `localhost` 或 `127.0.0.1`。 |
| 令牌 | 回到刚才的弹窗，点击 **创建并复制令牌**，粘贴到终端并回车。输入时不显示字符。 |

登记成功后再关闭弹窗。下次执行 `./edo.sh agent start` 会复用登记信息。HTTP 仅适用于可信内网，跨公网接入请使用 HTTPS 和公网令牌。

### 4. 确认构建机在线

回到当前项目的 **构建设置**，确认构建机已在线且最后心跳持续更新。控制面模式已关闭内置构建器，电脑离线时构建任务会排队。应用部署到哪台主机或哪个集群，由流水线的部署任务单独指定。
<!-- readme-skill:end build-agents -->

<!-- readme-skill:begin operations -->
## 日常管理

在各自的 `edo` 目录执行对应命令。

| 操作 | 单机 | NAS 控制面 | 独立构建机 |
| --- | --- | --- | --- |
| 启动 | `./edo.sh start` | `./edo.sh control start` | `./edo.sh agent start` |
| 查看状态 | `./edo.sh status` | `./edo.sh control status` | `./edo.sh agent status` |
| 跟踪日志 | `./edo.sh logs` | `./edo.sh control logs` | `./edo.sh agent logs` |
| 重启 | `./edo.sh restart` | `./edo.sh control restart` | `./edo.sh agent restart` |
| 拉取镜像并升级 | `./edo.sh upgrade` | `./edo.sh control upgrade` | `./edo.sh agent upgrade` |
| 停止并保留数据 | `./edo.sh stop` | `./edo.sh control stop` | `./edo.sh agent stop` |

- **如何判断启动成功？** 打开控制台地址下的 `/api/v1/health/ready`，应返回 HTTP 200。`bootstrap` 和 `migrate` 是一次性任务，`Exited (0)` 表示成功。
- **8080 被占用怎么办？** 在单机或控制面的 `edo` 目录中，将 `EDO_HTTP_PORT=18080` 写入或更新到 `.env`，再执行对应的启动命令。访问和登记时都使用新端口。
- **升级时要保留什么？** 保留原目录、`data/`（含 `data/bootstrap/`）、已有的 `.env` 和 Docker 数据卷。分开部署时，等在途任务完成后先升级控制面，再逐台升级构建机。

[脚本命令速查](docs/deployment.md#脚本命令速查)　[构建机重新登记](docs/build-agents.md#保存和更换令牌)　[备份与恢复](docs/deployment.md#备份与恢复)
<!-- readme-skill:end operations -->

<!-- readme-skill:begin architecture -->
## 第一次发布

在项目中连接代码仓库，创建应用和流水线。在构建任务中配置镜像仓库，在部署任务中选择目标主机或集群。需要人工确认时，在部署前添加审批阶段。

```mermaid
flowchart LR
    Git["Git 提交"] --> Plan["流水线"]
    Plan --> Build["内置或独立构建机"]
    Build --> Image["镜像仓库"]
    Image --> Review{"需要审批？"}
    Review -->|是| Approve["审批通过"]
    Review -->|否| Deploy["部署到主机或集群"]
    Approve --> Deploy
    Deploy --> Instances["查看部署实例"]
```

在应用列表点击「最近运行」查看流水线记录和日志。需要回退时，打开「部署实例」，选中目标实例并[核对可回退的镜像](docs/application-versions.md)。镜像回退不会恢复数据库或外部存储。

<!-- readme-skill:end architecture -->

<!-- readme-skill:begin docs -->
## 文档

| 分类 | 文档 |
| --- | --- |
| 安装与运维 | [部署说明](docs/deployment.md)　[运行配置](docs/runtime-configuration.md)　[独立构建机](docs/build-agents.md) |
| 构建与交付 | [应用与交付](docs/unified-delivery.md)　[流水线检查](docs/delivery-checks.md)　[交付操作](docs/delivery-workbench.md)　[部署实例与镜像回退](docs/application-versions.md) |
| 域名与证书 | [自动注册](docs/application-domains.md)　[应用期限](docs/application-lifetime.md)　[证书同步](docs/domain-gateways.md)　[域名代理](docs/ingress-proxy.md) |
| 基础设施 | [Kubernetes](docs/kubernetes.md)　[K3s 安装](docs/k3s-provisioning.md)　[终端工作区](docs/terminal-workspace.md) |
| 团队与辅助 | [访问控制](docs/access-control.md)　[对话助手（实验功能）](docs/assistant.md)　[架构说明](docs/refactor.md) |
| 参与开发 | [本地开发](docs/development.md)　[测试说明](docs/testing.md)　[安全问题反馈](SECURITY.md) |
<!-- readme-skill:end docs -->

<!-- readme-skill:begin license -->
## 许可

[AGPL-3.0](LICENSE)
<!-- readme-skill:end license -->
