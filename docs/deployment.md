# EDO 部署说明

推荐使用 [`edo.sh`](../edo.sh) 管理部署。脚本调用 Docker Compose，默认启动控制面和内置构建器。分开部署请参考[独立构建机](build-agents.md)，开发环境请参考[本地开发](development.md)。

## Docker Compose

Linux 和 macOS 均支持 AMD64、ARM64。单机部署需要 Docker 和 Docker Compose **v2.24.0+**，分开部署需要 Compose **v2.24.4+**。

### 使用 Git 仓库安装

使用 Git 获取部署文件，默认启动已发布的 EDO 镜像。

```sh
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
./edo.sh start
```

脚本使用仓库自带的工具检查宿主机网络，随后由 Compose 拉取本地缺少的镜像并等待服务就绪。单机、控制面和独立构建机的 `start`、`restart` 和 `check` 均无需 Go 或 Buildx。

要从当前源码构建 EDO，请准备 Docker Buildx，将最后一行换成 `./edo.sh build start`。

### 使用发布包安装

从 [GitHub Releases](https://github.com/linabellbiu/edo/releases) 下载 `edo-compose-<tag>.tar.gz`，解压后进入部署目录。执行 `./edo.sh --help` 确认支持单机启动后，运行 `./edo.sh start`。脚本使用包内的网络检查工具和指定版本的镜像。旧包若没有单机命令，请按对应标签的说明安装。

### 脚本命令速查

在部署目录中执行命令，后续操作沿用启动时的角色。独立构建机首次启动时在终端输入控制面地址，再粘贴[内网或公网令牌](build-agents.md#接入一台内网构建机)，验证成功后在构建机本地保存。

| 操作 | 单机（含构建器） | 控制面 | 独立构建机 |
| --- | --- | --- | --- |
| 使用成品镜像启动 | `./edo.sh start` | `./edo.sh control start` | `./edo.sh agent start` |
| 拉取成品镜像并升级 | `./edo.sh upgrade` | `./edo.sh control upgrade` | `./edo.sh agent upgrade` |
| 源码构建并启动 | `./edo.sh build start` | `./edo.sh control build start` | `./edo.sh agent build start` |
| 重启 | `./edo.sh restart` | `./edo.sh control restart` | `./edo.sh agent restart` |
| 停止 | `./edo.sh stop` | `./edo.sh control stop` | `./edo.sh agent stop` |
| 仅准备镜像 | `./edo.sh build` | `./edo.sh control build` | `./edo.sh agent build` |
| 查看状态 | `./edo.sh status` | `./edo.sh control status` | `./edo.sh agent status` |
| 跟踪日志 | `./edo.sh logs` | `./edo.sh control logs` | `./edo.sh agent logs` |
| 检查配置和网络 | `./edo.sh check` | `./edo.sh control check` | `./edo.sh agent check` |

`restart` 从现有容器识别上次使用的镜像来源，重读配置，不重新构建。切换来源时明确执行 `start` 或 `build start`。单独执行 `build` 只准备镜像，源码目录执行构建，发布包拉取指定版本。

`check` 检查 Compose 配置、宿主机路由和 Docker 网络。启动时，脚本为新网络选择空闲子网。已有网络发生冲突时，脚本会指出冲突双方并停止启动，保留原网络和数据卷。

### 启动验证与初始账号

单机首次启动会初始化 PostgreSQL 18、Redis、NATS JetStream 和隔离构建器。可用以下命令确认服务就绪。

```bash
./edo.sh status
curl --fail http://localhost:8080/healthz
curl --fail http://localhost:8080/api/v1/health/ready
```

`bootstrap` 与 `migrate` 退出码为 `0` 属正常，其余服务应保持健康。初始化失败时可用 `docker compose logs --tail 100 bootstrap migrate` 排查。访问 `http://localhost:8080`，空库默认账号 `admin` / `123456`（登录后请立即修改，已有账号不会被覆盖）。

### 初始化与安全边界

- **数据库与密钥**：内置 `postgres:18.6-trixie`（库/用户 `edo`，时区 `Asia/Shanghai`）。首次启动由 `bootstrap` 随机生成 32 字节 Base64 密钥和数据库密码，写入 `data/bootstrap/`，后续固定复用；PG 仅只读挂载密码子目录。已有数据库缺失密钥时拒绝启动，不会静默重建。
- **数据卷**：默认 PostgreSQL 卷名为 `edo_edo-postgres-data`。**务必连同 `.env`、`data/bootstrap` 与数据库卷一起备份**，切勿删除 `data/bootstrap` 或使用 `down -v`。
- **隔离性**：Web 不访问业务卷或密钥；API 仅通过只读 mTLS 客户端证书访问隔离构建器，不挂载宿主机 Docker Socket。

### 镜像与构建平台

预构建镜像来自腾讯云公有仓库 `uswccr.ccs.tencentyun.com/easydevops/edo`，无需登录。下表列出 `docker-compose.yml` 的默认标签和发布包的版本示例。

| 用途 | 默认标签 | 固定版本示例 |
| --- | --- | --- |
| API、迁移 | `api-latest` | `api-v0.1.0-beta.7` |
| Web | `web-latest` | `web-v0.1.0-beta.7` |

启动依赖默认从 [DaoCloud 国内镜像源](https://github.com/DaoCloud/public-image-mirror) 拉取。Compose 固定 Docker 官方多架构索引的 SHA256，Docker 自动选择 AMD64 或 ARM64。升级依赖时须同时核对版本、索引摘要和两种架构。

| 启动依赖 | 镜像版本 | 覆盖变量 |
| --- | --- | --- |
| 初始化 | `alpine:3.22` | `EDO_BOOTSTRAP_IMAGE` |
| 数据库 | `postgres:18.6-trixie` | `EDO_POSTGRES_IMAGE` |
| 缓存 | `redis:7.4.9` | `EDO_REDIS_IMAGE` |
| 消息队列 | `nats:2.12.12-alpine` | `EDO_NATS_IMAGE` |
| 构建器 | `docker:29.8.2-dind` | `EDO_DOCKER_BUILDER_IMAGE` |

如启动时仍访问 `registry-1.docker.io`，检查安装目录中的旧版 Compose 文件、Shell 环境和 `.env` 中的镜像覆盖。独立构建机有 `.env.agent` 时使用该文件。保留其他配置，只修改需要换源的变量，再执行原来的启动命令。无需修改 Docker 全局配置。

[Aityp](https://docker.aityp.com/) 提供的部分镜像只有一种架构。已核对 Redis 和 DinD 的 AMD64 副本与官方镜像的配置及各层内容一致，完整地址见 [环境变量示例](../.env.example)。这两个地址仅适用于 AMD64。控制面不启动 DinD，独立构建机仅需 DinD 和 EDO 的 Agent 镜像。

### 本地源码构建

在完整的 Git 仓库中执行 `./edo.sh build start`，脚本先检查网络，再构建 `edo:local` 和 `edo-web:local` 并启动服务。迁移复用 API 镜像。独立构建机只构建 Agent 使用的后端镜像。发布包不含源码，无法执行 `build start`。

源码构建的 Docker CLI、Go、Alpine、Node.js 和 NGINX 基础镜像通过[构建镜像变量](runtime-configuration.md#compose-配置)单独覆盖。可通过 `EDO_GO_PROXY`、`EDO_NPM_REGISTRY`、`EDO_ALPINE_MIRROR` 覆盖构建依赖源。

### 发布镜像到腾讯云

在 GitHub Actions Secrets 配置 `TCR_USERNAME` 和 `TCR_PASSWORD`。确认目标提交的 [EDO CI](../.github/workflows/ci.yml) 全部通过，再为该提交推送 `v*` 标签。

[EDO Release](../.github/workflows/release.yml) 复用同一次发布的 Linux 二进制和前端静态文件组装镜像。API 和 Web 的 AMD64、ARM64 清单都通过校验后，才更新 `api-latest` 和 `web-latest`。手动补发历史版本会保留当前默认镜像。

### 访问与配置覆盖

`.env` 只需填写要覆盖的配置。修改后，单机执行 `./edo.sh restart`，分开部署时使用[对应角色的重启命令](#脚本命令速查)。应用运行配置在系统设置页面保存，后端进程参数见[运行配置](runtime-configuration.md)。

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `EDO_HTTP_BIND` | `0.0.0.0` | Web 监听地址（仅本机代理可设 `127.0.0.1`） |
| `EDO_HTTP_PORT` | `8080` | Web 对外端口 |
| `EDO_AUTH_COOKIE_SECURE` | `false` | 启用 HTTPS 代理后改为 `true` |
| `EDO_COMPOSE_DATABASE_DRIVER` | `postgres` | 仅支持 `postgres` |
| `EDO_COMPOSE_DATABASE_DSN` | 留空 | 使用内置 PostgreSQL 时留空，使用外部 PostgreSQL 时填写实际 DSN |
| `EDO_SECRETS_KEY` | 留空 | 正式 Compose 首次自动生成；已有部署可提供原密钥 |

- **部署文件目录**：默认挂载宿主机 `~/edo/deply` 到容器 `/app/data/edo/deply`，可通过 `EDO_DEPLOY_HOST_DIRECTORY` 修改。
- **命名卷布局**：宿主机共享目录无法保留 Linux 权限时，首次安装前可启用 `docker-compose.volumes.yml`（`COMPOSE_FILE=docker-compose.yml:docker-compose.volumes.yml`），需 Docker 支持卷子路径挂载。
- **反向代理**：仅 Web 暴露端口，上游需支持 WebSocket Upgrade 与大文件上传。需要真实客户端 IP 时，通过 `EDO_COMPOSE_SERVER_TRUSTED_PROXIES` 填写受控代理 IP/CIDR（切勿填 `/0`）。
- **监控历史**：持久化于 `./data/redis`（AOF 按秒同步），最多保留最近 72 小时并自动轮转；7 天视图超出保留期部分留空，切换范围仅读历史。

## 管理本机和 SSH 主机的带宽

在「基础设施 → 主机 → 带宽管理」中填写名称和总带宽，点击「创建带宽」。在拓扑图中点「添加主机」，勾选使用同一出口的服务器并确认。无需云账号或云厂商接口。

新建带宽默认不限速。需要限速时，在图中设置[手动或动态限速](host-runtime-ui.md#主机带宽管理)，核对出口网卡后再确认启用。配置过程中可继续添加主机，未保存的限速设置会保留。限速生效后也可直接添加主机。

- **Linux 单机版和控制面** 默认启动 `bandwidth-executor`，无需设置 `COMPOSE_PROFILES=bandwidth` 或为本机配置 SSH。执行器与 API 使用同一镜像，采用宿主机网络，移除全部 Linux 能力后仅授予 `NET_ADMIN`。执行器不监听 TCP 端口，也不挂载应用密钥或 Docker 套接字。API 以只读方式挂载专用卷 `edo-bandwidth`，通过 `/run/edo-bandwidth` 中的 Unix 套接字请求执行器操作网卡。API 无需宿主机网络和网络管理权限。
- **地址识别** 新版 `./edo.sh` 在 Linux 上从默认出口识别宿主机 IPv4，无法确定时留空。必要时可在部署前用 `EDO_HOST_ADDRESS` 指定展示地址。识别不会查询外部 IP 服务。云厂商通过 NAT 映射的公网地址可能不在主机网卡上，无需为限速填写公网地址。
- **macOS** 使用随包启动器时，本机仅供预览，不启动本机执行器。仍可管理远程 Linux 主机。
- **远程主机** 启用「SSH 命令部署」，测试并保存连接。EDO 复用已验证的 SSH 指纹和凭据。修改流控需 root 或已配置的 sudo，目标 Linux 需支持 iproute2 的 `tc`、HTB、u32 和 `flock`，并允许写入 `/run`。仅需允许 API 所在网络访问 SSH 端口。

**升级前请先核对现有策略的执行方式。** 若旧版仅通过 SSH 管理运行 EDO 的主机，请先在旧版停用涉及该主机的限速，确认规则已撤销后再升级。旧独立执行器管理的策略和仅涉及远程主机的策略可延续，升级后可在「带宽管理」中停用。改用新配额流程时，先撤销旧策略，等待主机解除占用后再关联新带宽。保留数据卷和原部署项目名，按原角色同步更新 Compose、启动工具及镜像。

## 更新发布

**升级前请先确认现有数据库是 PostgreSQL。** 如果旧版使用其他数据库，请先停止写入，自行将数据迁入 PostgreSQL 并核对数据及原加密密钥，再配置目标连接。EDO 不会自动迁移或删除旧库。不要直接清空连接配置或把驱动改成 `postgres`，以免连接到空库。

升级前先暂停接单并等待运行中的任务结束。保留原项目名、配置、挂载和密钥。Git 安装首次使用新脚本时，在原部署目录执行 `git pull --ff-only origin main`。后续只需更新镜像时，按原角色执行上表的 `upgrade` 命令。

例如，控制面使用以下命令升级和验证。

```sh
./edo.sh control upgrade
./edo.sh control status
```

`upgrade` 先检查配置和网络，再拉取 Compose 中指定的镜像。单机和控制面拉取 API、Web，迁移与 API 共用镜像。独立构建机只拉取 Agent 镜像，复用已有登记。检查或拉取失败时原容器保持运行。拉取成功后由 Compose 应用变更并等待就绪，期间可能短暂中断服务。固定版本部署要先更新发布包或镜像标签。

`start` 会复用本地已有镜像，适合离线启动。新 API 镜像内置 `edo healthcheck`，仅访问容器内的就绪接口。使用旧缓存镜像时，检查会选用该镜像已有的 HTTP 工具。

需要从源码构建时，在仓库根目录执行以下命令。

```sh
git pull --ff-only origin main
./edo.sh build start
./edo.sh status
curl --fail http://localhost:8080/api/v1/health/ready
```

- 使用发布包时，在原部署目录更新包内文件，保留 `.env` 和 `data/`，再按[原角色](#脚本命令速查)执行 `start`。分开部署时，控制面和构建机使用同一版本。
- 有自定义 Compose 文件的部署沿用原来的 `-f` 参数和镜像来源。
- PostgreSQL 跨大版本升级需先 `pg_dump -Fc` 导出，再用 `pg_restore` 导入新库。
- systemd 独立部署可参考 [EDO 保护发布](../tools/release-activate/README.md)。

## 重置管理员密码

```bash
docker compose exec api /app/docker-entrypoint.sh admin reset-password --username admin
```

## 备份与恢复

逻辑备份（限制文件权限）：

```bash
umask 077
docker compose exec -T postgres pg_dump -U edo -d edo -Fc > edo-postgres.dump
```

同时备份 `.env`、`data/` 与宿主机部署目录（命名卷布局需备份对应命名卷）。如需文件级打包 PGDATA，先执行 `docker compose down` 停止写入：

```bash
docker compose run --rm --no-deps --user 0 --entrypoint tar -v "$PWD:/backup" postgres -C /var/lib/postgresql -czf /backup/edo-postgres-data.tar.gz .
```

- **切勿使用 `down -v` 或清空 `data/` 重启**。
- 隔离构建器在空闲时自动回收构建缓存与悬空镜像（默认保留 7 天 / 5 GiB），可通过 `EDO_DOCKER_BUILDER_GC_*` 调整。

## 数据库 DSN 示例

首次初始化默认使用内置 PostgreSQL。使用外部 PostgreSQL 时，将 `EDO_COMPOSE_DATABASE_DSN` 设为容器可访问的连接地址。

```text
postgres://edo:password@postgres.example.com:5432/edo?sslmode=require&TimeZone=Asia%2FShanghai
```

## 主机 SSH 私钥

添加/编辑远程主机时支持粘贴或上传本地 OpenSSH/PEM 私钥（≤ 64 KiB），测试连接通过后加密保存。目标主机需将对应公钥写入登录用户的 `~/.ssh/authorized_keys`。若普通用户执行 Docker 需要 sudo，可勾选「使用 sudo 执行 Docker / 安装操作」（免密 sudo 可留空密码）；该选项仅用于已登记的 Docker 与安装操作，不影响 SSH 部署脚本。

## 探针与停机

- `/healthz`：Web 存活
- `/api/v1/health/live`：API 存活
- `/api/v1/health/ready`：数据库、Redis、NATS JetStream 就绪
- 停机时统一关闭 HTTP/WebSocket、停止消费新任务并在超时上限内等待后台任务结束。
