# 第三方依赖选型

组织规则、权限边界、凭据加密与审计均由 EDO 自身维护，第三方库仅承担协议与通用基础设施能力。

## Ask Kit 三维渲染

选用 [Three.js](https://github.com/mrdoob/three.js) 0.188.0（MIT），与开发期类型包 `@types/three` 同步锁定。该项目持续发布，现成的场景树、材质、几何体和 WebGL 2 渲染器可直接用于关节动画。评估过的 OGL 1.0.11（Unlicense）体积更小，但需要额外维护曲面、光照和着色器。小狐狸的造型和动作由 EDO 定义，渲染器独立封装，可单独替换。

显示小狐狸时才加载渲染模块，本次生产构建压缩后约 141 kB（gzip）。浏览器缺少 WebGL 2 时保留二维显示。升级时核对 [Three.js 安全公告](https://github.com/advisories/GHSA-fq6p-x6j3-cmmq)、类型兼容性、显存释放和移动端帧率。模型由内置几何体生成，不加载外部模型或用户提供的材质。

## 核心依赖

| 领域 | 依赖 | 用途 |
| --- | --- | --- |
| 配置与加密 | `caarlos0/env/v11`、`matthewhartstonge/argon2` | 环境变量解析；Argon2id v1.3 密码摘要 |
| Git 与镜像仓库 | `go-git/go-git/v5`、`regclient/regclient` | 纯 Go Git 引用查询/检出/子模块；OCI Registry 认证 |
| 容器与编排 | Moby Client、Docker CLI/Buildx/Compose v2、`moby/patternmatcher`、`compose-go/v2/format`、`yaml/v3` | 容器构建、发布、`.dockerignore` 与 Compose YAML 校验 |
| 集群与终端 | `k8s.io/client-go`、`k8s.io/cluster-bootstrap`、`pkg/sftp`、`creack/pty`、`gorilla/websocket` | Kubernetes 操作、节点加入令牌、SFTP、PTY 与 WebSocket |
| 权限与协调 | `casbin/casbin/v3`、`casbin/redis-watcher/v2`、`go-redis/v9`、`bsm/redislock`、`nats.go` | RBAC 判定与多实例同步、会话/监控存储、分布式锁与任务队列 |
| 域名与证书 | `libdns/*`、`golang.org/x/crypto/acme` | 多厂商 DNS 记录驱动与 ACME DNS-01 证书签发 |
| 迁移与检查 | `pressly/goose/v3`；固定版本容器 `SQLFluff`、`Trivy`、`Gitleaks` | 应用 SQL 迁移；隔离容器执行 SQL/漏洞/密钥扫描 |
| 邮件与助手 | `wneessen/go-mail`、`cloudwego/eino` + OpenAI 兼容组件 | SMTP TLS 发信；实验性对话助手编排 |
| 监控与测试 | `shirou/gopsutil/v4`、`DATA-DOG/go-sqlmock`（仅测试） | 主机/进程指标采集；SQL 单元测试 Mock |
| 前端技术栈 | `vue` 3、`vue-router` 5、`pinia` 3、`ant-design-vue` 4、`vue-i18n` 11、`echarts` 6、`codemirror` 6、`yaml` 2、`sortablejs`、`uuid` 14 | 单页应用、按需 UI、监控图表、YAML 编辑器与拖拽排序 |

## 基础设施工具

- **K3s / k3d**：复用官方 K3s 安装脚本与固定版本官方 `k3d CLI v5.9.0`（SHA-256 校验），不自建集群安装器。
- **Compose 初始化**：复用官方 `postgres:18.6-trixie` 与 `alpine:3.22` BusyBox 完成首次随机密钥与数据库初始化。

## 评估后未采用

- `casbin/gorm-adapter`：无法共享外部业务事务，改用只读适配器投影 GORM 事务表。
- 四套 Git 平台完整 SDK / 飞书钉钉完整 SDK：当前仅调用少量只读或 OAuth 接口，改用标准库 HTTP + 契约测试控制依赖体积。
- 通用图编辑器（Vue Flow / X6 / LogicFlow）：流水线刻意采用受约束的阶段式结构，复用 `sortablejs`。
- Vben 完整 Monorepo / `dotenv` 完整解析器 / `Prometheus + Grafana`：分别因单应用构建、字面 `KEY=value` 约定与内置开箱监控需求未引入。

## 升级原则

- 升级必须通过 `go test -race ./...`、`go vet ./...` 与前端生产构建。
- Git、认证、授权、加密相关依赖升级需额外验证历史数据兼容性与拒绝路径。
- 不采用预发布主版本。
