# 应用配置的部署用途与权限验收

2026-12-12 在本机隔离环境验证。使用测试应用、普通成员和合成配置，未触发业务流水线。

## 配置如何生效

| 在 EDO 中保存的内容 | 部署设置 | 容器实测结果 |
| --- | --- | --- |
| 通用 env 文本含 `APP_MODE=common` 和 `COMMON_ONLY=default`，目标主机组的同名 env 文本只含 `APP_MODE=group-only` | 两条均允许自动部署 | 容器中 `APP_MODE=group-only`，没有 `COMMON_ONLY`。主机组的同名文本整条覆盖通用文本 |
| 通用变量 `REGION=east` | 逐条添加，允许自动部署 | 容器仍收到 `REGION=east` |
| ENV 配置文件 `release.env` | 生成到 `prod/.env`，指定 `--env-file prod/.env`，在 Compose 的 `environment` 中写 `HTTP_PORT: ${APP_PORT}` | 容器收到 `HTTP_PORT=7135`，文件中的 `APP_PORT` 和未引用的 `FILE_ONLY` 都没有自动进入容器 |
| YAML 配置文件 `settings.yaml` | 生成到 `app.yaml`，通过 `${EDO_APP_CONFIG_PATH}/app.yaml:/etc/app.yaml:ro` 挂载 | 容器从 `/etc/app.yaml` 读到预期内容 |
| 未在部署方案中选择的 INI 文件 | 无 | 运行未绑定该文件，待生成文件集合中也没有它 |

应用配置根目录为目标执行用户的 `~/edo/应用名称/config`。希望通用键和主机组专用键各自保留时，可把通用键逐条添加。希望整个文件进入容器环境时，可在 Compose 服务中显式引用 `env_file`。

## 权限边界

项目成员资格和角色权限共同决定操作范围。应用与主机组控制部署选用和抽屉筛选。同一项目中，具备配置查看权限的成员可从项目配置目录看到不同应用、不同主机组的普通配置正文。需要分开授权时，应使用不同项目并分别分配成员。

| 验收项 | 结果 |
| --- | --- |
| 只读成员 | 可查看普通配置和历史版本，密钥默认隐藏，新增、修改、删除和读取密钥正文均受限 |
| 配置使用者 | 已拥有流水线与镜像仓库执行权限时，授予 `delivery_variable.execute` 可使用方案已选配置。未授予 `delivery_variable.read` 时没有配置入口，不能读取列表或明文 |
| 原文查看者 | `delivery_variable.read` 和 `delivery_variable.reveal` 同时具备时，主动读取才显示密钥正文。关闭后页面清除正文。该组合不授予部署使用权 |
| 同部门非成员、其他部门非成员 | 即使角色包含查看、原文和使用权限，也不能访问目标项目配置 |
| 撤权 | 未授权或明确拒绝使用配置时，部署任务不会入队。移除角色、取消项目成员资格及停用用户的回归检查通过 |

## 复测范围

- 浏览器使用 `ca0bea46` 的 EDO Web 和隔离的 Go API，核对只读、发布、原文查看三个账号的操作入口、主机组筛选和历史正文显示。
- 更新到 `4036b637` 后复测。应用与配置相关前端测试 87 项通过，后端测试在 SQLite、MySQL 上各 75 项通过，无跳过。项目访问撤销后，状态长连接关闭或停止发送已撤权的资源。
- HTTP 测试使用两个应用、两个主机组和五个独立普通账号。SQLite、MySQL 分别验证配置目录与原文权限。另有回归覆盖同名变量跨项目隔离、受保护版本、版本冻结、日志脱敏和重启时读取最新配置。
- 部署测试实际保存方案、生成运行快照、解析配置，在临时目录执行 EDO 的文件生成脚本，并用 Docker Compose 启动本地容器核对结果。未连接远程主机，未验证真实 SSH、Kubernetes 发布或生产集群。

按[测试指南](../testing.md)配置独立 PostgreSQL 测试库，并准备好 Docker Compose 和 `alpine:3.22` 镜像后，可单独运行新增测试。容器使用独立项目名和临时目录，测试结束后清理。

```sh
EDO_TEST_BUSINESS_DRIVER=postgres EDO_TEST_DOCKER_INTEGRATION=1 \
  go test -count=1 -timeout=8m ./internal/httpapi ./internal/pipeline -run '^TestAppConfig'
```

切换 MySQL 验收时，使用专用测试实例，将驱动改为 `mysql` 并通过 `EDO_TEST_MYSQL_ADMIN_DSN` 提供测试连接。测试框架为每个用例创建并清理独立数据库。
