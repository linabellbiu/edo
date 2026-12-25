# EDO 本地开发

正式部署见 [部署说明](deployment.md)。

## 环境准备

需要 Go 1.26.10（与 [go.mod](../go.mod) 一致）、Node.js 24、npm、Docker 及 Mage（任务定义统一在根目录 `mage_file.go`）：

```bash
go install github.com/magefile/mage@v1.17.2
export PATH="$(go env GOPATH)/bin:$PATH"
```

开发环境需准备独立的 PostgreSQL 18 或 MySQL 8.4 数据库。首次配置时在 `.env` 中设置 32 字节 Base64 密钥 `EDO_SECRETS_KEY`，已有密钥请保留。

```bash
test -e .env || cp .env.example .env
chmod 600 .env
openssl rand -base64 32
```

`mage start --dev` 使用宿主机连接。默认连接 `127.0.0.1:5432` 上的 `edo` 库，用户为 `edo`。可用 `EDO_DATABASE_DRIVER` 和 `EDO_DATABASE_DSN` 指定其他开发库。

`mage start --docker` 需要容器可达的数据库。请在 `.env` 设置 `EDO_DEV_COMPOSE_DATABASE_DRIVER` 和 `EDO_DEV_COMPOSE_DATABASE_DSN`，格式见[数据库 DSN 示例](deployment.md#数据库-dsn-示例)。开发容器不会创建数据库。

正式 Compose（项目 `edo`）与本地开发（项目 `edo-dev`）应使用独立数据目录；同目录切换前先停止正式 Compose。

## 启动方式

### 开发模式（前台热更新）

```bash
mage start --dev
```

自动启动 Redis / NATS、迁移数据库并在当前终端运行前后端：前端 [http://127.0.0.1:5173](http://127.0.0.1:5173)（热更新），API `http://127.0.0.1:8080`（改 Go 源码需重启），`Ctrl+C` 停止前后端。

### 后台运行

```bash
docker compose --env-file .env -f deploy/compose.dev.yml up -d --wait redis nats
mage start
```

分别构建前后端并在后台启动两个独立进程（访问端口同上）；`mage build` 与 `mage start` 会同步构建 `bin/terminal-tools/` 下的 Docker 受控终端工具。

### 容器开发环境

```bash
mage start --docker
```

使用 `deploy/compose.dev.yml` 在容器内运行前后端及依赖（停止全部容器执行 `docker compose --env-file .env -f deploy/compose.dev.yml down`）。

## Mage 常用命令

格式：`mage start [--dev | --docker] [--server | --web]`（`--dev` 与 `--docker` 互斥，默认同时启动前后端）。

| 命令 | 说明 |
| --- | --- |
| `mage status` | 查看本地前后端 PID、就绪状态及 Compose 服务状态 |
| `mage log --tail 100` | 持续跟踪本地日志（日志存于 `logs/`，PID 存于 `data/run/`） |
| `mage stop` / `mage kill` | 安全停止 / 强制结束本地前后端（保留依赖容器与数据） |
| `mage migrate` | 仅执行 `.env` 对应数据库的迁移 |
| `mage -l` | 查看全部 Mage 任务 |

## 常见问题

| 现象 | 排查方式 |
| --- | --- |
| 密钥缺失或无效 | 检查 `.env` 的 `EDO_SECRETS_KEY`（正式 Compose 检查 `data/bootstrap/`） |
| 8080 / 5173 / 6379 / 4222 被占用 | 排查占用进程；Mage 本地探测固定使用 8080 和 5173 |
| 目录 `permission denied` | Linux 检查挂载目录归属（API 容器 UID `10001`），勿设为 `777` |
| API 未就绪 | 检查 `/api/v1/health/ready` 及数据库、Redis、NATS JetStream 状态 |
| 本地提示 Redis / NATS 连接失败 | `mage start` 不自动启动依赖，先用 `compose.dev.yml` 启动 `redis nats` |
