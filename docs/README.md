# EDO 文档索引

阅读时请以**当前有效**文档与代码为准；历史验收记录不代表当前最终行为。

## 当前有效

| 文档 | 内容 |
| --- | --- |
| [部署说明](deployment.md) | Compose、发布包、镜像、更新、备份与恢复 |
| [运行配置](runtime-configuration.md) | 系统设置、环境变量与项目分布式构建 |
| [独立构建机](build-agents.md) | 控制面与构建机分离部署、检出与调度 |
| [本地开发](development.md) | 工具准备、Mage 命令与排查 |
| [测试说明](testing.md) | 测试分层、CI 任务与本地验证命令 |
| [应用与交付](unified-delivery.md) | 统一发布模型、多镜像 Compose 与资源生命周期 |
| [流水线检查](delivery-checks.md) | 项目边界、变量与密钥、报告、安全扫描与环境保护 |
| [交付操作](delivery-workbench.md) | 概览、快速发布、权限诊断与制品晋级 |
| [版本与回退](application-versions.md) | 版本比较、实例用量、晋级与 Compose 镜像回退 |
| [流水线任务配置](pipeline-task-configuration.md) | 各类流水线任务的配置项 |
| [自动注册域名](application-domains.md) | 流水线注册域名、权限与回收 |
| [应用期限](application-lifetime.md) | 有效期、到期回收与多渠道提醒 |
| [网关与证书](domain-gateways.md) | ACME 证书签发同步、Nginx 与 APISIX 接入 |
| [域名代理与 PR 预览](ingress-proxy.md) | IngressClass、证书签发与 PR 预览入口 |
| [权限说明](access-control.md) | 组织、项目、默认项目、令牌与 RBAC |
| [Kubernetes](kubernetes.md) | 集群接入、资源管理、节点与同步一致性 |
| [Kubernetes RBAC](kubernetes-rbac.md) | Kubernetes 集群授权映射 |
| [K3s 集群安装](k3s-provisioning.md) | 原生 K3s / k3d 创建、添加节点与卸载 |
| [终端工作区](terminal-workspace.md) | 主机、容器与 Pod 终端、文件操作与安全边界 |
| [对话助手](assistant.md) | 实验性助手能力、二次确认与安全边界 |
| [架构说明](refactor.md) | 运行组件、数据/队列、实时同步与安全边界 |
| [依赖说明](dependencies.md) | 第三方依赖选型与升级原则 |

## 专题设计

- [迁移说明](migration.md) · [性能说明](performance.md) · [前端框架迁移](frontend-vben-migration.md) · [分段标签与按钮规范](segmented-tabs-ui.md)

## 历史验收

`docs/acceptance/` 目录及 `*-acceptance*.md` 为历史阶段验收记录，不随代码持续更新；如与当前有效文档冲突，以当前有效文档和代码为准。
