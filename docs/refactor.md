# EDO 架构说明

## 运行组件

EDO 采用前后端分离架构，由独立 Web 静态站点与单一 Go 后端组成：

- **Web（`web/`）**：Vue 3、TypeScript、Vite、Pinia、Ant Design Vue（遵循 Vben Admin 5 `web-antd` 基线），由 NGINX 提供静态资源并反代 API 与 WebSocket。
- **`edo migrate`**：显式执行版本化 GORM 数据库迁移；服务端启动仅校验迁移版本，不自动改表。
- **`edo server`**：单进程提供 Gin HTTP API、WebSocket 终端/日志、NATS JetStream 任务消费、Outbox 投递、监控采集与定时调度；关键后台协程异常退出时主进程安全退出，避免半失效状态。

## 数据、缓存与消息队列

- **数据库**仅支持 PostgreSQL，内置版本为 PostgreSQL 18，使用版本化 GORM 迁移。
- **Redis（`go-redis/v9`）**：存储会话 Token SHA-256 摘要、登录失败锁定计数、分布式发布锁（`redislock`）、RBAC 多实例同步（Casbin Redis Watcher）、Pub/Sub 实时通知与 72 小时监控历史（Sorted Set）。
- **NATS JetStream**：业务写入与 Outbox 同事务提交，按消息 ID 去重投递；常规任务默认最多尝试 4 次（含首次），发布/回滚类带副作用任务默认仅执行 1 次，耗尽后进入死信 Stream。

## 实时同步与 WebSocket

- **状态同步（`/api/v1/events/ws`）** 同一浏览器标签页的当前项目共用一条状态连接。列表只订阅当前页，展开详情时并入目标，关闭时释放。翻页、筛选和切换项目后不沿用旧范围。页面隐藏清空订阅，恢复可见或连接重建时核对快照。空闲时无需轮询。
- **订阅协议** 客户端发送 `{"type":"subscribe","revision":1,"scope":{"clusters":["c1","c2"],"pipeline_runs":["app:a1"]}}`。每帧完整替换订阅，服务端只确认版本号，推送前复核权限。直接 ID 表示一条记录，`app:` 和 `workflow:` 按应用和流水线匹配，空数组仅接收列表结构变化，概览通过 `summary` 指定统计项，只收到失效信号。新增运行通过 `pipeline_run_list` 通知运行列表，避免无关应用刷新。前端合并变更后通过原有鉴权接口读取快照。
- **分页与详情** 集群、主机、应用、流水线、发布计划和执行记录按当前页与详情的 ID 合并去重。变化后的批量读取再次核对可见范围。增删、重连和恢复可见时允许核对目录，翻页不重读整套目录。Docker 容器订阅端点的列表变化、筛选分组和可见容器。仅加载一次的检索目录与实时订阅分开处理。
- **Kubernetes 资源** `kube_inventory` 的每个选择条件包含集群、命名空间和按资源类型分组的可见对象。命名空间内使用 `namespace/name`，集群级使用 `/name`。节点拓扑按页，总览订阅所选范围的统计变化。服务端复用后台缓存，变更合并后按当前权限通知相关资源类型。浏览器不会为每个集群单开连接。
- **直接推送的快照** `build_agents` 按 `页码:每页条数` 返回本页构建机和总数，页外心跳不推送整页。`system_metrics` 订阅 `current` 接收新采样，首次打开和重连时核对历史。构建机接单、服务端采样和会话心跳独立于页面刷新。
- **选型依据** 沿用 Vue 的响应式监听、现有 WebSocket 和 Redis Pub/Sub，参考 [Grafana Live 的单连接复用](https://grafana.com/docs/grafana/latest/setup-grafana/set-up-grafana-live/) 与 [RTK Query 的分页失效策略](https://redux.js.org/toolkit/rtk-query/usage/pagination)。EDO 已有项目隔离、授权复核和快照接口，引入另一套状态库会重复管理缓存与会话。订阅范围取决于各页面的分页和详情状态，新增列表须覆盖翻页、无数据、断线及撤权测试。
- **流水线日志（`edo-pipeline-logs-v1`）**：基于日志 ID 增量补读与 Redis Pub/Sub 唤醒。运行日志与容器日志仅在抽屉打开且页面可见时跟随。恢复可见时，运行日志从上次位置补读，容器日志重读选定范围的尾部。
- **交互终端与容器日志**：通过 WebSocket 承载双向 PTY 数据、resize 与实时日志，受会话、RBAC、Origin 校验与审计保护，详见 [终端工作区](terminal-workspace.md)。

## 持续交付与基础设施边界

- **交付模型**：统一为「应用 → 流水线 → 部署方案 → 运行资源」；流水线为「唯一代码源 + 串行阶段 + 阶段内并行任务」，运行固定启动时快照，支持停止（持久化停止标记并取消进程组/容器/远程调用）与沿用历史制品重试。
- **构建与制品**：Dockerfile 构建输出不可变镜像 ID / Digest；脚本构建输出 SHA-256 校验的文件制品。支持内置隔离 DinD 构建器、项目专用构建池与独立构建机。
- **基础设施**：SSH 主机（强校验指纹）、Docker（Unix Socket 或 mTLS，拒绝明文 TCP）、Kubernetes（加密 kubeconfig，拒绝 exec 插件与跳过 TLS）。
- **DNS 解析**：静态集成 Cloudflare、阿里云、腾讯云 DNSPod、Route 53、华为云、Azure、GCP、DigitalOcean、Gandi、GoDaddy、Namecheap、Hetzner、PowerDNS 及 RFC 2136/TSIG；敏感字段统一加密，SOA 与根 NS 只读。

## 身份、RBAC、监控与审计

- **登录方式**：本地账户 + 可选 LDAP（默认 LDAPS/StartTLS）、通用 OAuth（PKCE + 一次性 state）、飞书、钉钉、邮箱验证码（SMTP TLS）、Google、GitHub、GitLab；外部身份按「登录方式 + 外部唯一 ID」绑定，不按同邮箱自动合并。
- **权限模型**：基于 Casbin（deny-override）与数据库一致只读快照判定，详细规则见 [组织与项目权限](access-control.md)。
- **内置监控**：`gopsutil/v4` + Go 运行时 + NATS/DB 指标每 5 秒采集，Redis 持久化保留最近 72 小时，前端按需加载 ECharts 折线图。
- **错误与审计**：内部错误与调用栈仅写结构化日志，客户端仅返回稳定中文错误与请求 ID；关键操作均记录审计。
