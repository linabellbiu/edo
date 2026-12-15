# EDO 部署说明

EDO 的 Web 与 Go API 独立构建和运行，API 单进程处理 HTTP、WebSocket 和后台任务。正式部署推荐 Docker Compose，本地开发默认 SQLite，见 [README](../README.md#本地开发)。

## Docker Compose

要求：Docker 与 Docker Compose **v2.24.0+**（自动匹配 AMD64 / ARM64）。默认使用腾讯云公有镜像 `uswccr.ccs.tencentyun.com/easydevops/edo`，无需登录镜像仓库。

### 使用发布包安装

从 [GitHub Releases](https://github.com/linabellbiu/edo/releases) 下载 `edo-compose-<tag>.tar.gz`，解压后在目录内执行（内含锁定版本的 `docker-compose.yml`）：

```bash
./edo-compose up -d   # 推荐，启动前自动检查子网冲突；也可直接 docker compose up -d
```

### 使用 Git 仓库安装

```bash
git clone --branch main https://github.com/linabellbiu/edo.git
cd edo
docker compose up -d
```

### 使用 edo.sh 单机启动

在部署目录执行 `./edo.sh start`。脚本调用 Docker Compose 启动控制面和内置构建器，启动前自动检查网络，服务就绪后退出。

- **发布包目录**使用固定版本镜像。包内附带 Linux 和 macOS 的 AMD64、ARM64 网络检查工具，自动选择与宿主机匹配的版本。
- **源码目录**使用 Docker Buildx 在本机构建 API 和 Web。网络检查工具优先用本机已有的 Go 工具链编译，未安装或版本不满足时通过 Docker Buildx 构建。结果保存在 `bin/`，源码变化后自动重新构建。
- 常用子命令有 `status`、`logs`、`restart`、`stop`、`check`。分离部署请按[独立构建机](build-agents.md)使用 `control` 或 `agent` 角色。

可用 `./edo-compose check` 只检查网络。检查工具在宿主机上读取路由和本机 Docker 网络，使用 Go 标准库 `net/netip` 判断重叠。只为新建网络选择空闲子网。已有网络冲突时会报告冲突双方，保留原网络和数据卷。直接用 `docker compose up -d` 时由 Docker 自行分配子网。

### 启动验证与初始账号

首次启动自动初始化 PostgreSQL 18、Redis、NATS JetStream 和隔离构建器。验证命令：

```bash
docker compose ps -a
docker compose logs --tail 100 bootstrap migrate api web
curl --fail http://localhost:8080/healthz
curl --fail http://localhost:8080/api/v1/health/ready
```

`bootstrap` 与 `migrate` 退出码为 `0` 属正常，其余服务应保持健康。访问 `http://localhost:8080`，空库默认账号 `admin` / `123456`（登录后请立即修改，已有账号不会被覆盖）。

### 初始化与安全边界

- **数据库与密钥**：内置 `postgres:18.6-trixie`（库/用户 `edo`，时区 `Asia/Shanghai`）。首次启动由 `bootstrap` 随机生成 32 字节 Base64 密钥和数据库密码，写入 `data/bootstrap/`，后续固定复用；PG 仅只读挂载密码子目录。已有数据库缺失密钥时拒绝启动，不会静默重建。
- **数据卷**：默认 PostgreSQL 卷名为 `edo_edo-postgres-data`。**务必连同 `.env`、`data/bootstrap` 与数据库卷一起备份**，切勿删除 `data/bootstrap` 或使用 `down -v`。
- **隔离性**：Web 不访问业务卷或密钥；API 仅通过只读 mTLS 客户端证书访问隔离构建器，不挂载宿主机 Docker Socket。

### 镜像与构建平台

| 用途 | 默认标签 | 固定版本示例 |
| --- | --- | --- |
| API、迁移 | `api-latest` | `api-v0.1.0-beta.7` |
| Web | `web-latest` | `web-v0.1.0-beta.7` |

基础依赖镜像：`alpine:3.22`、`postgres:18.6-trixie`、`redis:7.4.9`、`nats:2.12.12-alpine`、`docker:29.8.2-cli` / `dind`、`golang:1.26.10-alpine`、`debian:bookworm-slim`、`node:24.16.0-trixie-slim`、`nginx:1.30.6-alpine3.24`。可在 `.env` 通过 [`EDO_*_IMAGE`](runtime-configuration.md#compose-配置) 覆盖。

### 本地源码构建

需安装 Docker Buildx，在仓库根目录执行（默认构建 `edo:local` 与 `edo-web:local`）：

```bash
docker compose -f docker-compose-build.yaml up -d --build
```

可通过 `EDO_GO_PROXY`、`EDO_NPM_REGISTRY`、`EDO_DEBIAN_MIRROR` 覆盖构建依赖源。

### 发布镜像到腾讯云

发布者在 GitHub Actions Secrets 配置 `TCR_USERNAME` 和 `TCR_PASSWORD` 后，推送 `v*` 标签即可由 [EDO Release](../.github/workflows/release.yml) 自动构建推送多架构镜像并生成 Release 包。

### 访问与配置覆盖

仅需在 `.env` 填写需覆盖项，修改后执行 `docker compose up -d`。应用运行配置在系统设置页面保存，后端进程参数见 [运行配置](runtime-configuration.md)。

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `EDO_HTTP_BIND` | `0.0.0.0` | Web 监听地址（仅本机代理可设 `127.0.0.1`） |
| `EDO_HTTP_PORT` | `8080` | Web 对外端口 |
| `EDO_AUTH_COOKIE_SECURE` | `false` | 启用 HTTPS 代理后改为 `true` |
| `EDO_COMPOSE_DATABASE_DRIVER` | `postgres` | 首次初始化数据库类型 |
| `EDO_COMPOSE_DATABASE_DSN` | 留空 | 留空使用内置 PG；外部库或旧 SQLite 填实际 DSN |
| `EDO_SECRETS_KEY` | 留空 | 正式 Compose 首次自动生成；已有部署可提供原密钥 |

- **部署文件目录**：默认挂载宿主机 `~/edo/deply` 到容器 `/app/data/edo/deply`，可通过 `EDO_DEPLOY_HOST_DIRECTORY` 修改。
- **命名卷布局**：宿主机共享目录无法保留 Linux 权限时，首次安装前可启用 `docker-compose.volumes.yml`（`COMPOSE_FILE=docker-compose.yml:docker-compose.volumes.yml`），需 Docker 支持卷子路径挂载。
- **反向代理**：仅 Web 暴露端口，上游需支持 WebSocket Upgrade 与大文件上传。需要真实客户端 IP 时，通过 `EDO_COMPOSE_SERVER_TRUSTED_PROXIES` 填写受控代理 IP/CIDR（切勿填 `/0`）。
- **监控历史**：持久化于 `./data/redis`（AOF 按秒同步），最多保留最近 72 小时并自动轮转；7 天视图超出保留期部分留空，切换范围仅读历史。

## 更新发布

更新前确认无运行中任务，保留原项目名、`-f` 参数、挂载与密钥。

```bash
docker compose pull api web && docker compose up -d
docker compose ps -a
curl --fail http://localhost:8080/api/v1/health/ready
```

- 使用网络检查入口时替换为 `./edo-compose`。源码部署按[本地源码构建](#本地源码构建)重建。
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

仅支持首次初始化时选择数据库，不支持运行后跨库切换。

```text
# 外部 PostgreSQL
postgres://edo:password@postgres.example.com:5432/edo?sslmode=require&TimeZone=Asia%2FShanghai

# 外部 MySQL（服务器需预装 Asia/Shanghai 时区表）
edo:password@tcp(mysql.example.com:3306)/edo?charset=utf8mb4&parseTime=True&loc=Asia%2FShanghai&tls=true

# 保留原 Compose SQLite
EDO_COMPOSE_DATABASE_DRIVER=sqlite
EDO_COMPOSE_DATABASE_DSN=/app/data/edo.db
```

## 主机 SSH 私钥

添加/编辑远程主机时支持粘贴或上传本地 OpenSSH/PEM 私钥（≤ 64 KiB），测试连接通过后加密保存。目标主机需将对应公钥写入登录用户的 `~/.ssh/authorized_keys`。若普通用户执行 Docker 需要 sudo，可勾选「使用 sudo 执行 Docker / 安装操作」（免密 sudo 可留空密码）；该选项仅用于已登记的 Docker 与安装操作，不影响 SSH 部署脚本。

## 探针与停机

- `/healthz`：Web 存活
- `/api/v1/health/live`：API 存活
- `/api/v1/health/ready`：数据库、Redis、NATS JetStream 就绪
- 停机时统一关闭 HTTP/WebSocket、停止消费新任务并在超时上限内等待后台任务结束。
