# 运行配置

首次安装和基础部署见 [部署说明](deployment.md)。

## 系统设置

数据库中保存的页面设置优先于启动默认值；未保存过时沿用 `.env` / 环境变量。

| 入口 | 配置项 | 生效方式 |
| --- | --- | --- |
| 日志设置 | 最低日志级别、HTTP 访问日志、文件日志开关/目录/切分大小/压缩天数 | 保存后当前进程立即生效 |
| 日志设置 | 流水线日志与审计日志保留时间 | 下次清理时生效 |
| 存储设置 | 仓库工作区、构建目录、Git 缓存、本地产物目录、单文件制品大小上限（1 B – 1 TiB，默认 1 GiB） | 对新任务与上传生效 |
| 安全与接入、登录方式、界面设置、助手设置 | 登录锁定、接入方式、界面显示及助手开关等 | 保存后由对应功能读取 |

默认日志级别为 `info`，开启 HTTP 访问日志与文件日志（单文件 100 MiB，3 天后压缩）。Compose 运行目录均位于 `/app/data/` 下；宿主机运行默认位于 `logs/` 与 `data/`。

## Compose 配置

在部署目录 `.env` 填写要覆盖的项，修改后执行对应角色的 [`restart` 命令](deployment.md#脚本命令速查)。修改构建参数后，用 `build start` 重新构建并启动。

| 变量 | 默认值 / 用途 |
| --- | --- |
| `EDO_HTTP_BIND`、`EDO_HTTP_PORT` | `0.0.0.0`、`8080` |
| `EDO_WEB_PORT`、`EDO_REDIS_PORT`、`EDO_NATS_PORT`、`EDO_NATS_MONITOR_PORT` | 开发 Compose 映射端口（`5173`、`6379`、`4222`、`8222`） |
| `EDO_VERSION`、`EDO_IMAGE`、`EDO_WEB_IMAGE` | 本地源码构建使用的版本和镜像名（`dev`、`edo:local`、`edo-web:local`），适用于 `build`、`build start` 和 `docker-compose-build.yaml` |
| `EDO_BOOTSTRAP_IMAGE`、`EDO_POSTGRES_IMAGE`、`EDO_REDIS_IMAGE`、`EDO_NATS_IMAGE`、`EDO_DOCKER_BUILDER_IMAGE` | [启动依赖](deployment.md#镜像与构建平台)默认使用 DaoCloud 国内镜像源。按需填写完整镜像地址，留空继承默认值 |
| `EDO_DOCKER_CLI_IMAGE`、`EDO_GO_BUILD_IMAGE`、`EDO_API_BASE_IMAGE`、`EDO_NODE_BUILD_IMAGE`、`EDO_WEB_BASE_IMAGE` | 本地源码构建基础镜像覆盖 |
| `EDO_GO_PROXY`、`EDO_ALPINE_MIRROR`、`EDO_NPM_REGISTRY` | 构建依赖下载源 |
| `EDO_COMPOSE_DATABASE_DRIVER`、`EDO_COMPOSE_DATABASE_DSN` | 仅支持 `postgres`。未设置 DSN 时从持久化连接文件读取内置 PostgreSQL 连接 |
| `EDO_DEV_COMPOSE_DATABASE_DRIVER`、`EDO_DEV_COMPOSE_DATABASE_DSN` | 开发容器仅支持 `postgres`，必须提供容器可达的 DSN。未设置时沿用 `EDO_COMPOSE_DATABASE_*` |
| `EDO_COMPOSE_REDIS_URL`、`EDO_COMPOSE_NATS_URL` | `redis://redis:6379/0`、`nats://nats:4222` |
| `EDO_SECRETS_KEY` | 32 字节 Base64 加密密钥（正式 Compose 首次自动生成） |
| `EDO_AUTH_COOKIE_SECURE` | 默认 `false`，HTTPS 部署设为 `true` |
| `EDO_COMPOSE_SERVER_TRUSTED_PROXIES` | 受控反向代理 IP/CIDR（逗号分隔，默认空） |
| `EDO_DEPLOY_HOST_DIRECTORY` | 宿主机部署文件目录（默认 `~/edo/deply`，命名卷布局下不生效） |

旧 `.env` 中的日志与目录变量（`EDO_LOG_*`、`EDO_ARTIFACTS_MAX_BYTES`、`EDO_COMPOSE_*_DIRECTORY`）继续作为启动默认值兼容。

## 后端启动参数

在根目录创建 `.env.runtime` 可覆盖 API 与迁移服务的启动参数（宿主机运行读 `.env` 或进程环境），修改后执行 `docker compose up -d` 生效。

| 变量 | 默认值 / 说明 |
| --- | --- |
| `EDO_ENV`、`EDO_SERVER_ADDRESS`、`EDO_SERVER_TRUSTED_PROXIES` | `development`、`:8080`、空 |
| `EDO_SERVER_READ_TIMEOUT`、`WRITE_TIMEOUT`、`IDLE_TIMEOUT`、`SHUTDOWN_TIMEOUT` | `15s`、`30s`、`60s`、`15s` |
| `EDO_AUTH_SESSION_TTL`、`EDO_AUTH_COOKIE_NAME`、`EDO_AUTH_COOKIE_SECURE` | `8h`、`edo_session`、宿主机生产模式 `true` |
| `EDO_AUTH_LOGIN_MAX_FAILURE`、`EDO_AUTH_LOGIN_WINDOW` | `5`、`15m` |
| `EDO_DATABASE_DRIVER`、`EDO_DATABASE_DSN` | 仅支持 `postgres`。宿主机默认连接为 `host=127.0.0.1 port=5432 user=edo dbname=edo sslmode=disable` |
| `EDO_DATABASE_MAX_OPEN_CONNS`、`MAX_IDLE_CONNS`、`CONN_MAX_LIFETIME` | `25`、`5`、`1h` |
| `EDO_REDIS_URL`、`EDO_REDIS_KEY_PREFIX`、`EDO_REDIS_TIMEOUT` | `redis://127.0.0.1:6379/0`、`edo:`、`3s` |
| `EDO_NATS_URL`、`EDO_NATS_TIMEOUT`、`EDO_NATS_MAX_ATTEMPTS` | `nats://127.0.0.1:4222`、`5s`、`4` |
| `EDO_NATS_STREAM`、`DEAD_STREAM`、`SUBJECT_PREFIX`、`DEAD_SUBJECT` | `edo_tasks`、`edo_dead`、`edo.task`、`edo.dead.task.v1` |
| `EDO_NATS_MAX_AGE`、`MAX_BYTES`、`DEAD_MAX_BYTES`、`REPLICAS` | `168h`、`536870912`、`268435456`、`1` |
| `EDO_WORKER_CONCURRENCY`、`TASK_TIMEOUT`、`LEASE_DURATION`、`SHUTDOWN_TIMEOUT` | `8`、`30m`、`45s`、`30s` |
| `EDO_GIT_TIMEOUT`、`EDO_GIT_KNOWN_HOSTS_FILE` | `30s`、空 |
| `EDO_ACME_DNS_RESOLVERS` | [证书验证记录的专用解析器](domain-gateways.md#验证记录已写入签发仍然超时)，默认使用系统解析器。最多 4 个 IPv4 或 IPv6 地址，逗号分隔，可指定端口 |
| `EDO_RUNTIME_CONNECT_TIMEOUT`、`REQUEST_TIMEOUT`、`TERMINAL_MAX_DURATION` | `10s`、`30s`、`2h` |
| `EDO_AGENT_ONLY` | 默认 `false`；轻量控制面设为 `true`，强制使用独立构建机 |
| `EDO_AGENT_CACHE_DIRECTORY`、`EDO_AGENT_GIT_DIRECTORY` | 构建机缓存目录与本地只读 Git 配置目录（默认 `/run/secrets/edo-agent-git`），见 [私有仓库](build-agents.md#私有仓库) |
| `EDO_AGENT_TOKEN_FILE` | 构建机登记文件，保存令牌和终端输入的控制面地址。Compose 在专用卷使用 `/app/agent-auth/token`，直接运行二进制时默认 `/run/secrets/edo-agent` |
| `EDO_AGENT_URL` | 仅用于旧版文件令牌。[新登记](build-agents.md#接入一台内网构建机)在终端输入地址，忽略此变量 |
| `EDO_DOCKER_BUILDER_POOLS` | 可选，按项目 UUID 分配专用 Docker 构建器 |
| `EDO_DOCKER_BUILDER_HOST`、`EDO_DOCKER_BUILDER_TLS_CERT_PATH` | 构建器地址与 mTLS 证书目录 |
| `EDO_DOCKER_BUILDER_GC_INTERVAL`、`GC_KEEP`、`GC_MAX_BYTES` | `24h`、`168h`、`5368709120`（间隔 `0s` 关闭，仅回收 EDO 管理的构建器） |
| `EDO_SCHEDULER_POLL_INTERVAL` | `15s` |

## 项目分布式构建

按项目 UUID 通过 `EDO_DOCKER_BUILDER_POOLS` 指定专用 Docker 构建器（仅影响推送到镜像仓库的 Dockerfile 构建）：

```dotenv
EDO_DOCKER_BUILDER_POOLS='[{"project_id":"<project-uuid>","host":"tcp://build-a.example.org:2376","tls_cert_path":"/certs/build-a","capacity":2}]'
```

- TCP 端点必须启用双向 TLS（证书目录含 `ca.pem`、`cert.pem`、`key.pem`，在 Compose 中只读挂载到 API 容器）；本机专用 Unix Socket 可填 `unix:///绝对路径` 并省略证书路径。
- `capacity` 范围 `1–32`，按空闲容量分配并轮转，故障节点暂停接单 15 秒；构建失败保留日志，不自动切换端点重试。修改后需重建 API 容器。
