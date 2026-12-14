# EDO 部署说明

EDO 的 Web 与 Go API 分别构建和运行，API 一个进程同时处理 HTTP、WebSocket 和后台任务。正式部署推荐 Docker Compose；本地开发仍默认 SQLite，见 [README](../README.md#本地启动)。

## Docker Compose

准备 Docker 和 Compose v2.24.0 或更新版本，确认当前账户可运行 Docker。默认使用腾讯云公有镜像，支持 AMD64 和 ARM64（含 Apple Silicon），无需登录仓库或安装 Buildx。选择下列一种方式安装。

### 使用发布包安装

从 [GitHub Releases](https://github.com/linabellbiu/edo/releases) 下载 `edo-compose-<Git 标签>.tar.gz`，解压到新目录，进入包含 `docker-compose.yml` 的目录。包内的 `docker-compose.yml` 已锁定该版本的 API 和 Web 镜像。

```bash
docker compose up -d
```

建议使用带网络检查的 `./edo-compose up -d`。不要覆盖已有配置。

### 使用 Git 仓库安装

已安装 Git 时可直接使用仓库中的 Compose 文件。首次启动会拉取最新发布的镜像，无需创建 `.env`。

```bash
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
docker compose up -d
```

### 使用 edo.sh 单机启动

在部署目录执行 `./edo.sh start` 即可启动包含内置构建器的单机环境。脚本需要 Python 3.8 或更高版本，会通过 `./edo-compose` 检查网络并等待服务就绪。单机启动沿用同目录的 `docker-compose.override.yml`（如有）。

- **发布包**使用包内固定版本的镜像。若旧版本的 `./edo.sh --help` 未列出单机命令，可执行 `./edo-compose up -d`。
- **源码目录**需要 Docker Buildx，启动时自动构建 API 和 Web。希望直接拉取公有镜像时，使用上面的 `docker compose up -d`。

日常使用 `./edo.sh status` 查看状态，`./edo.sh logs` 跟踪日志，`./edo.sh restart` 重读配置并重启 API 和 Web，`./edo.sh stop` 停止整套服务并保留数据。选择[独立构建机](build-agents.md)时按角色启动，避免在同一项目中混用单机和轻量控制面命令。

### 网络检查与启动验证

macOS 和 Linux 本机 Docker 用户推荐使用 `./edo-compose up -d` 启动。该入口需要 Python 3.8 或更高版本，会在创建网络前自动选择空闲子网。直接使用 `docker compose up -d` 时由 Docker 自行分配地址。

宿主机能连接目标，但容器里的 SSH 和集群请求同时超时时，沿用启动时的项目名、环境文件和 Compose 文件执行 `./edo-compose check`。检查会列出冲突网络和主机路由，已有环境沿用原网络。详见[网络检查与适用范围](../README.md#避免-docker-网络与局域网冲突)。

首次启动会初始化 PostgreSQL 18、Redis、NATS JetStream 和隔离构建器。迁移成功且 API 健康后，打开 `http://localhost:8080` 或服务器的相同端口。

空账户库自动创建 `admin`，初始密码 `123456`。登录后可通过头像菜单修改密码，不限制最小长度，不能为空；创建与重置本地账户采用相同规则。已有账户不会被覆盖。

```bash
docker compose ps -a
docker compose logs --tail 100 bootstrap migrate api web
curl --fail http://localhost:8080/healthz
curl --fail http://localhost:8080/api/v1/health/ready
```

`bootstrap` 与 `migrate` 成功后显示 `Exited (0)` 正常，其他服务应保持健康。仍需实际打开登录页；API 正常不能代替 Web 验收。初始化失败不绕过，修复配置或恢复备份后再次执行启动命令。

### 初始化与默认值

- 数据库：官方镜像 `postgres:18.6-trixie`，库及用户为 `edo`，随机密码通过官方 `POSTGRES_PASSWORD_FILE` 传入，端口仅在容器网络内可用。`TZ`、`PGTZ`、数据库 `TimeZone` 和 `log_timezone` 均为 `Asia/Shanghai`。
- 加密密钥：首次随机生成 32 字节 Base64，保存到 `data/bootstrap/secrets-key`；数据库密码及连接分别保存到同目录的 `postgres-password`、`postgres-dsn`。PG 仅挂载单独的 `data/bootstrap/postgres/` 密码子目录，不获得 API 密钥。配置不输出到日志或写入镜像，后续启动固定复用。
- 自带 PostgreSQL 的 DSN：`.env` 中 `EDO_COMPOSE_DATABASE_DSN` 留空，从持久化连接文件读取。可在首次初始化前填写外部数据库 DSN；该值优先于文件，内置 PostgreSQL 仍由当前 Compose 启动。使用其他数据库驱动时必须同时提供 DSN。
- 一次性 `bootstrap` 使用官方 Alpine/BusyBox 和系统随机源准备配置与顶层目录权限，无网络、不安装软件、不递归修改已有子目录。初始化读取挂载卷中的 `PG_VERSION`，兼容旧卷根目录、`data` 子目录和按大版本分目录的官方布局。API 与迁移仍使用 `10001:10001`，Web 使用 `101:101`，无需手工创建或修改 data 权限。
- 已有 `.env` 的 `EDO_SECRETS_KEY` 会在首次接管时固定保存；以后必须与保存值一致。已有数据库或初始化记录缺少密钥、密码时拒绝启动，不静默生成替代值。已有 SQLite 不自动迁入 PostgreSQL，应保留原 DRIVER、DSN 和密钥。

PostgreSQL 使用默认名为 `edo_edo-postgres-data` 的 Docker 持久卷（自定义项目名时前缀相应变化），兼容 Docker Desktop 的文件身份映射。`data/bootstrap`、数据库卷和 `.env` 必须一起备份。配置目录权限受限，Linux 备份通常需要 sudo。不要重新复制模板覆盖已有 `.env`，不要删除配置目录解决启动错误。中断遗留的 `data/bootstrap/.init-lock` 会阻断初始化，先核对没有其他初始化进程，再由管理员处理遗留锁。

构建上下文排除真实 `.env`、data 与备份变体，只保留公开 `.env.example`。密钥不得放入 Dockerfile、构建参数或前端配置。Web 不读取业务卷或密钥；API 仅持有隔离构建器的只读 mTLS 客户端证书，不挂载宿主机 Docker Socket。

### 镜像与构建平台

默认仓库为 `uswccr.ccs.tencentyun.com/easydevops/edo`。API 和数据库迁移共用后端镜像，Web 使用独立镜像。默认配置不指定 `platform`，由 Docker 选择当前主机架构。若启动环境中设置了 `DOCKER_DEFAULT_PLATFORM`，请确认它没有强制使用其他架构。

| 用途 | 默认标签 | 固定版本示例 |
| --- | --- | --- |
| API、迁移 | `api-latest` | `api-v0.1.0-beta.7` |
| Web | `web-latest` | `web-v0.1.0-beta.7` |

`docker-compose.yml` 默认直接使用 `api-latest` 和 `web-latest`。如需锁定历史版本，可下载对应标签的发布包，或直接修改 `docker-compose.yml` 中的镜像标签。

流水线的「镜像构建 → 高级配置」只决定应用镜像的架构，默认 `linux/amd64`，也可选择 `linux/arm64`。Dockerfile 需要运行其他架构的程序时，构建环境须具备相应的跨架构执行能力。EDO 不会修改宿主机仿真配置。

运行依赖和本地源码构建使用以下 Docker Hub 官方镜像。

| 用途 | 默认镜像 |
| --- | --- |
| 初始化 | `alpine:3.22` |
| PostgreSQL | `postgres:18.6-trixie` |
| Redis | `redis:7.4.9` |
| NATS JetStream | `nats:2.12.12-alpine` |
| Docker CLI / DinD | `docker:29.8.2-cli` / `docker:29.8.2-dind` |
| Go 编译 | `golang:1.26.10-alpine`，仍为 CGO 关闭的 Go 构建 |
| API 运行层 | `debian:bookworm-slim` |
| Node 编译 | `node:24.16.0-trixie-slim` |
| Web 运行层 | `nginx:1.30.6-alpine3.24` |

可在 `.env` 中通过 [`EDO_*_IMAGE`](runtime-configuration.md#compose-配置) 覆盖单个镜像，例如使用内部镜像仓库。请确认镜像保留了所需平台，尤其是 Docker CLI 和 DinD。

### 本地源码构建

需要运行本地修改时，请先安装 Buildx，再到完整 Git 仓库中执行以下命令。启用网络检查时将 `docker compose` 换成 `./edo-compose`，保留后面的参数。

```bash
docker compose -f docker-compose-build.yaml up -d --build
```

默认构建 `edo:local` 和 `edo-web:local`。源码更新后重复此命令，日常启停也要沿用 `-f docker-compose-build.yaml`。Go 和 npm 分别默认使用 `https://goproxy.cn,direct` 与 `https://registry.npmmirror.com`，API 运行层使用华为云 Debian 镜像。通过 `EDO_GO_PROXY`、`EDO_NPM_REGISTRY` 和 `EDO_DEBIAN_MIRROR` 覆盖下载源，只在构建时生效。

### 发布镜像到腾讯云

仅发布者需要在 GitHub 仓库的 **Settings → Secrets and variables → Actions** 添加仓库密钥 `TCR_USERNAME` 和 `TCR_PASSWORD`，分别填写具备推送权限的镜像仓库用户名和访问密码。部署机器无需这两个密钥。

确认目标提交的 CI 通过后，推送以 `v` 开头的 Git 标签。[EDO Release](../.github/workflows/release.yml) 会自动构建并推送 API 和 Web 的 AMD64、ARM64 镜像，发布对应的版本标签和最新标签，同时生成 GitHub Release 安装包。

### 访问与配置覆盖

`.env` 只需要填写要覆盖的部署配置，修改后执行 `docker compose up -d`。应用运行设置在页面内保存，进程启动专用参数可写入 `.env.runtime`。[完整参数与生效方式](runtime-configuration.md)

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `EDO_HTTP_BIND` | `0.0.0.0` | Web 监听地址，仅供本机代理时改为 `127.0.0.1` |
| `EDO_HTTP_PORT` | `8080` | Web 对外端口 |
| `EDO_AUTH_COOKIE_SECURE` | `false` | 配置 HTTPS 代理后改为 `true` |
| `EDO_COMPOSE_DATABASE_DRIVER` | `postgres` | 首次选择数据库类型 |
| `EDO_COMPOSE_DATABASE_DSN` | 留空 | 使用自带 PostgreSQL；外部库或旧 SQLite 填写实际连接 |
| `EDO_SECRETS_KEY` | 留空 | 正式 Compose 首次自动生成；已有部署可提供原密钥 |

云服务器需在安全组放行 `EDO_HTTP_PORT` 对应的 TCP 端口，默认 `8080`。服务器本机访问正常但公网请求无法到达 Web 时，单独核对云入口和网络策略，不通过重建数据库或重启 Docker 解决。

本地部署生成的配置默认保存在宿主机执行 Compose 用户的 `~/edo/deply`，通过独立 bind 挂载映射到 API 容器的 `/app/data/edo/deply`；容器内 HOME 为 `/app/data`。可以在根 `.env` 设置 `EDO_DEPLOY_HOST_DIRECTORY` 为其他绝对目录。bootstrap 只初始化新空目录的顶层权限，不接管其他用户已有的非空目录；升级既有安装时可单独执行 `docker compose run --rm --no-deps bootstrap sh /usr/local/bin/edo-compose-init.sh --deployment-directory-only`，不重新初始化数据库或密钥。远程 SSH 部署继续使用所选目标用户的 `~/edo/deply`。

如宿主机共享目录无法保留 Linux 文件归属，可在**首次安装前**选择 Docker 命名卷。直接使用 `docker compose` 时可在 `.env` 中设置 `COMPOSE_FILE=docker-compose.yml:docker-compose.volumes.yml`。使用网络检查入口时显式指定 `./edo-compose -f docker-compose.yml -f docker-compose.volumes.yml up -d`，后续操作保留相同的文件顺序。该布局要求 Docker 和 Compose 支持[卷子路径挂载](https://docs.docker.com/engine/storage/volumes/#mount-a-volume-subdirectory)。应用数据、部署文件、Redis 和 NATS 使用项目下的 `edo-data`、`edo-deployment-files`、`edo-redis-data` 和 `edo-nats-data` 卷，忽略 `EDO_DEPLOY_HOST_DIRECTORY`。PostgreSQL 仍只读挂载独立密码子目录。

API、数据库、Redis、NATS 和构建器不直接暴露宿主机端口。生产访问可通过 HTTPS 代理转发到 Web，保留 WebSocket Upgrade、上传限制与长连接；`EDO_WEB_PORT` 只影响开发 Compose。默认不信任转发头；需要真实客户端地址时，通过 `EDO_COMPOSE_SERVER_TRUSTED_PROXIES` 仅填写受控代理 IP/CIDR，不能填写 `/0` 或整个 Docker 私网。NGINX 覆盖来路的 `X-Forwarded-For`、`X-Real-IP` 并清除 `Forwarded`，不继承伪造地址。Web 前若还有代理，其信任需单独配置。

按产品约定，HTTP API 和终端 WebSocket 不检查 Origin、Host 或 Sec-Fetch-Site，仍保留会话和权限校验。通过 HTTPS、强密码和网络访问控制保护公开部署。

宿主机/Mage 使用 `EDO_DATABASE_*`、`EDO_REDIS_URL`、`EDO_NATS_URL`；容器使用 `.env` 的 `EDO_COMPOSE_*` 映射，避免把宿主机 `127.0.0.1` 当成容器服务地址。开发 Compose 通过 `EDO_DEV_COMPOSE_DATABASE_*` 独立使用 SQLite，且仍需手填固定 `EDO_SECRETS_KEY`，不执行正式部署的自动初始化。

### 监控历史与宿主机目录

默认 Compose 把宿主机的 `./data/redis` 绑定到 Redis 的 `/data`，应用实例、系统和 Kubernetes 节点的监控历史共用这里的持久化存储。正常重建时保留原挂载目录、Compose 项目名和 API 数据目录，后台重新确认资源身份后即可继续读取。选择了命名卷布局或外部 Redis 的安装，存储位置由该配置决定。已有数据时不要直接切换挂载源。

监控最多保留最近 72 小时，自动轮转。选择「最近 7 天」时仍显示完整时间轴，超出保留期或没有采样的时段留空。应用实例最近 1 小时保留细粒度采样，更早的每 5 分钟保留 CPU、内存各自达到峰值的实测点。查看 3 天或 7 天时，较早的数据按 15 分钟汇总返回。切换范围只查询历史，不会向主机或集群发起新的采集。

Redis 使用 AOF 按秒同步。正常停止与重建可以恢复已写入的数据，宿主机突然断电可能损失最后约一秒的写入。过期记录退出查询后，AOF 占用的磁盘空间在日志重写时回收。

## 更新发布

升级应保留原项目名、存储挂载、密钥和连接配置。原来使用命名卷的安装继续保留 `COMPOSE_FILE`，旧覆盖文件名仍指向同一份卷配置。切换挂载不会自动迁移数据。旧的 EDO 运行平台变量已停用，原有自定义镜像地址仍然生效。

默认启动只拉取本地缺少的镜像。更新前确认没有正在执行的发布任务，并保留原安装目录及 `-p`、`-f` 等参数。通过 Git 更新部署文件时使用 `git pull --ff-only origin main`。使用发布包时先解压到单独目录，核对后更新部署文件，保留现有配置和数据。

```bash
docker compose pull api web && docker compose up -d
docker compose ps -a
curl --fail http://localhost:8080/api/v1/health/ready
```

使用网络检查入口时执行 `./edo-compose pull api web && ./edo-compose up -d`。源码部署按[本地源码构建](#本地源码构建)重建。更新后记录版本或 Commit，检查页面及 Web/API 健康。切换旧版本前核对数据库迁移兼容性。

已有数据库跨大版本升级时，先用 `pg_dump -Fc` 导出，再用 `pg_restore` 将数据迁入独立的 PostgreSQL 18 实例。保留原加密密钥，核对业务数据后再切换 Compose 配置。

自行使用 systemd 部署时，Web 与 API 仍需分别发布，可以使用 Release 中的 `edo-web-*.tar.gz` 和 API 二进制。[EDO 保护发布](../tools/release-activate/README.md) 提供 Go API 的备份、切换及回滚步骤。

## 重置管理员密码

忘记管理员密码时，在服务器终端执行，按隐藏输入提示设置新密码：

```bash
docker compose exec api /app/docker-entrypoint.sh admin reset-password --username admin
```

## 备份与恢复

运行中 PostgreSQL 使用官方工具备份，备份包含业务与凭据，请限制权限：

```bash
umask 077
docker compose exec -T postgres pg_dump -U edo -d edo -Fc > edo-postgres.dump
```

同时备份实际使用的 `.env`、整个 `data/` 和宿主机部署文件。使用命名卷布局时，需备份上文的四个数据卷，单独复制仓库目录无法恢复。若选择文件级完整备份，先 `docker compose down` 停止所有写入，再将数据库卷单独归档：

```bash
docker compose run --rm --no-deps --user 0 --entrypoint tar -v "$PWD:/backup" postgres -C /var/lib/postgresql -czf /backup/edo-postgres-data.tar.gz .
```

归档包含完整数据库，应限制访问。恢复完整环境时需恢复数据库卷、`.env` 与原有挂载中的业务数据，保持 PostgreSQL 大版本一致；由管理员在隔离环境核对，不直接覆盖现有库。外部 PostgreSQL/MySQL 还需独立备份。不要对正在写入的 PGDATA 直接打包并声称可恢复。

`docker compose down` 保留 bind 数据和命名卷；构建器命名卷另有镜像、缓存和本地发布的应用运行环境，其应用数据要独立备份。不要使用 `down -v` 或清空 `data/` 重启系统。

隔离构建器会在没有构建任务时回收构建缓存和悬空镜像，默认保留最近 7 天、最多 5 GiB，不影响正在运行的应用容器。需要放宽或关闭时调整 `EDO_DOCKER_BUILDER_GC_*`，见 [运行时配置](runtime-configuration.md)。

## 数据库 DSN 示例

只在首次初始化选择数据库；不支持运行后的跨库复制、转换或切换。

```text
# 外部 PostgreSQL
postgres://edo:password@postgres.example.com:5432/edo?sslmode=require&TimeZone=Asia%2FShanghai

# 外部 MySQL
edo:password@tcp(mysql.example.com:3306)/edo?charset=utf8mb4&parseTime=True&loc=Asia%2FShanghai&tls=true

# 保留原 Compose SQLite
EDO_COMPOSE_DATABASE_DRIVER=sqlite
EDO_COMPOSE_DATABASE_DSN=/app/data/edo.db
```

外部数据库先准备库及账号。迁移需要建表、索引权限；DSN 可包含认证信息，不得提交真实 `.env`。MySQL 新建和重连会话统一使用 `Asia/Shanghai`，服务器须预装对应时区表，参考 [MySQL 官方说明](https://dev.mysql.com/doc/refman/8.4/en/time-zone-support.html)。EDO 不自动改服务器或退回其他时区。

## 主机 SSH 私钥

添加或编辑远程主机时，可粘贴私钥，也可通过“上传私钥”选择本地 OpenSSH 或 PEM 文件（非空、最多 64 KiB，文件名无需扩展名）。文件只载入当前表单，仍需测试连接后保存；读取期间不能测试或提交，关闭抽屉、切换主机或撤销权限后不会回填迟到的文件内容。

公钥放在目标服务器对应登录用户的 `~/.ssh/authorized_keys`，私钥由 EDO 发起认证并在保存时加密。将公钥保存在 `.pub` 文件中不会自动授权登录；需要将其内容加入目标用户的授权文件。排查时分别核对 SSH 网络、登录用户名、公钥授权和私钥口令，不把账号公钥当作服务器主机指纹。EDO 与目标 SSH 主机在同一台服务器时也沿用这些规则。

若 SSH 已成功，但普通用户执行 Docker 报权限错误，而 `sudo -n docker version` 正常，在主机表单勾选“使用 sudo 执行 Docker / 安装操作”。免密 sudo 的目标可将 sudo 密码留空。该选项只影响已登记的受限 Docker 和安装操作，SSH 部署脚本仍不自动提权。

## 探针与停机

- `/healthz`：Web 存活。
- `/api/v1/health/live`：API 进程存活。
- `/api/v1/health/ready`：数据库、Redis、NATS JetStream 就绪。
- 停机统一关闭 HTTP/WebSocket、停止领取新消息，并在配置上限内等待后台任务。

不要让多个主机通过 NFS 共享 SQLite 文件，不要把 Docker Socket、kubeconfig、数据库密码或密钥写进镜像。
