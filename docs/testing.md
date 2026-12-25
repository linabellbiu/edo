# 测试与 CI

## 测试分层

- **单元测试**：使用 `internal/testutil.NewSQLMock`（`go-sqlmock`）验证参数校验、默认值与错误分支。
- **业务集成测试**：使用真实 PostgreSQL 18 或 MySQL 8.4（`EDO_TEST_BUSINESS_DRIVER` 切换，默认 PostgreSQL），每用例独立数据库与完整权限回调。
- **数据库兼容与迁移测试**：`internal/database` 在独立空库上分别验证 PostgreSQL 18 和 MySQL 8.4 的全新建库、重复迁移与升级。
- **Docker 链路测试**：验证真实构建、缓存、发布与停止回收（`EDO_TEST_DOCKER_INTEGRATION=1` / `EDO_TEST_DOCKER_STOP=1`）。

## CI 流水线

分支推送和 PR 运行应用检查。发布时选用检查全部通过的提交，推送 `v*` 标签只触发 [EDO Release](../.github/workflows/release.yml)，不会再跑一遍相同的应用测试。

`.github/workflows/ci.yml` 包含五类独立任务，汇总到 `test` 门禁检查：

1. **业务测试**：PostgreSQL 与 MySQL 分别并行运行核心、基础设施、流水线、HTTP 接口、Kubernetes 和仓库测试（`-race`，单包超时 20m）。HTTP 接口按同一正则的匹配与补集分成两组。临时业务库使用上限为 2 GiB 的内存盘，仍为每个用例单独建库。
2. **真实数据库**：PostgreSQL 18 和 MySQL 8.4 迁移、升级与行标识测试。
3. **Go 检查**：`go vet`、全量构建、Docker 打包契约测试与 `mage_file.go` 检查。
4. **前端**：Node 回归测试、类型检查与生产构建。
5. **Docker**：真实构建、缓存与发布链路回归。

## 官网发布

[EDO 官网](https://www.easydevops.cn/) 通过 Cloudflare Tunnel 访问 NAS 上的只读 Nginx 容器。推送到 `main` 的改动包含 `website/` 文件时，[EDO Website](https://github.com/linabellbiu/edo/actions/workflows/website.yml) 会核对页面、搜索元数据和容器响应。校验通过后，独立发布 AMD64 与 ARM64 官网镜像。此流程不再向 Pages 发布。

镜像仓库使用 GitHub Actions 的 `TCR_USERNAME` 与 `TCR_PASSWORD`。根据发布摘要核对 `website-<提交 SHA>` 和 `website-latest`，在 NAS 的官网 Compose 服务中固定镜像摘要，仅更新 `edo-website`。流水线完成后仍须确认 NAS 上的版本和健康状态，逐页核对公开站点地图中的网址。

手动发布时选择 **Run workflow → main**。勾选「仅校验官网，不发布」可在没有发布凭据的情况下检查页面。也可以在仓库根目录用 Node.js 24 执行以下命令。

```sh
node --check website/main.js
node tools/check-website.mjs
# 需要本机 Docker
bash website/container/test.sh
```

## 本地常用验证命令

基础回归需要一个独立、可丢弃的 PostgreSQL 18 实例。测试管理连接只能指向该实例的 `postgres` 库，需要建库权限。每个用例创建独立随机库，结束后清理。以下示例假设本地测试实例已为当前用户配置认证。

```sh
export EDO_TEST_POSTGRES_ADMIN_DSN='postgresql://edo@127.0.0.1:5432/postgres?sslmode=disable'

# 可选加速。在全新的测试实例上预迁移一次，测试期间不要占用模板连接。
createdb --maintenance-db="$EDO_TEST_POSTGRES_ADMIN_DSN" edo_test_template
EDO_DATABASE_DRIVER=postgres EDO_DATABASE_DSN="${EDO_TEST_POSTGRES_ADMIN_DSN%/*}/edo_test_template?sslmode=disable" \
  EDO_SECRETS_KEY="$(openssl rand -base64 32)" go run ./cmd/edo migrate
export EDO_TEST_POSTGRES_TEMPLATE=edo_test_template

go test -race -p 2 -count=1 -timeout=20m ./...
go vet ./...
go vet -tags mage mage_file.go
node --test web/tests/*.test.mjs
npm run build --prefix web
```

修改 `cmd/edo-compose` 的工具代码或升级 Go 版本后，执行 `bash tools/build-compose-tools.sh`，一并提交 `deploy/compose-tools/` 中变更的文件。CI 打包时使用 `go.mod` 指定的 Go 版本重新交叉编译，逐字节比对 Linux、macOS 的 AMD64 和 ARM64 工具。部署端只运行本机对应的文件。

MySQL 业务集成（需独立可丢弃 MySQL 8.4 及管理 DSN `EDO_TEST_MYSQL_ADMIN_DSN`）：

```sh
EDO_TEST_BUSINESS_DRIVER=mysql go test -race -p 2 -count=1 -timeout=20m $(go list ./... | grep -v '^edo/internal/database$')
```

外部数据库迁移与行标识测试（**必须使用独立空库，切勿指向开发或生产库**）：

```sh
# 迁移与升级（postgres / mysql 二选一，先设置对应 EDO_TEST_*_DSN）
EDO_TEST_DATABASE_DRIVER=postgres go test -race -count=1 -timeout=20m ./internal/database -run '^TestExternal(Database|Assistant)Migration$'

# 行标识测试（fresh 与 upgrade 必须使用两个不同空库）
export EDO_ID_TEST_DRIVER=postgres
EDO_ID_TEST_DSN="$FRESH_DSN" go test -race -count=1 -timeout=20m ./internal/database -run '^TestRowIdentitiesFresh$'
EDO_ID_TEST_DSN="$UPGRADE_DSN" go test -race -count=1 -timeout=20m ./internal/database -run '^TestRowIdentitiesUpgrade$'
```

正式 Compose 初始化回归（仅创建临时卷与短时容器并自动清理）：

```bash
docker pull alpine:3.22
EDO_TEST_COMPOSE_BOOTSTRAP=1 go test -race -count=1 -timeout=4m .
```
