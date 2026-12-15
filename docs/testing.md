# 测试与 CI

## 测试分层

- **单元测试**：使用 `internal/testutil.NewSQLMock`（`go-sqlmock`）验证参数校验、默认值与错误分支。
- **业务集成测试**：使用真实 SQLite 或 MySQL 8.4（`EDO_TEST_BUSINESS_DRIVER` 切换，默认 SQLite），每用例独立数据库与完整权限回调。
- **数据库兼容与迁移测试**：`internal/database` 在独立空库上分别验证 SQLite、PostgreSQL 18、MySQL 8.4 的全新建库、重复迁移与升级。
- **Docker 链路测试**：验证真实构建、缓存、发布与停止回收（`EDO_TEST_DOCKER_INTEGRATION=1` / `EDO_TEST_DOCKER_STOP=1`）。

## CI 流水线

`.github/workflows/ci.yml` 包含五类独立任务，汇总到 `test` 门禁检查：

1. **业务测试**：分片运行 SQLite 与 MySQL（`-race`，单包超时 20m）。
2. **真实数据库**：SQLite、PostgreSQL 18、MySQL 8.4 迁移、升级与行标识测试。
3. **Go 检查**：`go vet`、全量构建、Docker 打包契约测试与 `mage_file.go` 检查。
4. **前端**：Node 回归测试、类型检查与生产构建。
5. **Docker**：真实构建、缓存与发布链路回归。

## 本地常用验证命令

基础回归（无需外部数据库）：

```sh
go test -race -count=1 -timeout=20m ./...
go vet ./...
go vet -tags mage mage_file.go
node --test web/tests/*.test.mjs
npm run build --prefix web
```

MySQL 业务集成（需独立可丢弃 MySQL 8.4 及管理 DSN `EDO_TEST_MYSQL_ADMIN_DSN`）：

```sh
EDO_TEST_BUSINESS_DRIVER=mysql go test -race -p 2 -count=1 -timeout=20m ./...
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
