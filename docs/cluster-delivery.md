# Helm Chart、蓝绿与金丝雀发布

在「Kubernetes → 工作负载 → 集群发布」选择集群、命名空间和现有发布资源。控制器负责执行，关闭抽屉不影响进度。再次打开后可从后台同步的快照查看状态。成功提交只代表集群接受了变更，最终结果以控制器状态为准。

## 接入范围

- **Helm Chart** 使用 [Flux HelmRelease v2](https://fluxcd.io/flux/components/helm/helmreleases/)。可查看最近尝试的版本和最多 10 条发布历史，输入完整的语义化版本号变更现有 Chart。仅支持资源、Chart 来源、目标与存储位于同一命名空间的 HelmRepository。远程集群引用、跨命名空间引用、挂起中的资源和独立 chartRef 只读。EDO 不读取并展示 values、Secret 或控制器诊断正文。
- **蓝绿发布** 使用 [Argo Rollouts 蓝绿策略](https://argo-rollouts.readthedocs.io/en/stable/features/bluegreen/)，可核对正式和预览 Service，在蓝绿暂停点推进。
- **金丝雀发布** 使用 [Argo Rollouts 金丝雀策略](https://argo-rollouts.readthedocs.io/en/stable/features/canary/)，可查看步骤和控制器报告的权重。未报告权重时不按副本数推算。只允许推进明确的暂停步骤，未通过的分析或实验不得跳过。
- 两种策略均要求已有 argoproj.io/v1alpha1 Rollout 和内联 Pod 模板，可为选定容器指定同一镜像仓库的明确标签或摘要。执行中可终止并让控制器恢复稳定版本流量，目标模板仍保留新镜像。控制器以外的 GitOps 同步可能重新覆盖变更，请同步核对上游声明。

EDO 不安装控制器、不接管原生 Deployment，也不创建任意 Chart 来源。管理员应限制 Flux 控制器及发布服务账户可修改的资源，并核对 Chart 仓库可信范围。

## 授权与确认

工作负载页面需要 `kubernetes.workload.read`。Helm 及 Rollout 分别使用 `kubernetes.helm.read` / `kubernetes.helm.update` 和 `kubernetes.rollout.read` / `kubernetes.rollout.update`。修改需同时具备对应的查看权限。启用集群 RBAC 映射时，将所需权限授予准确命名空间并完成同步。只读映射仅包含 get、list，修改增加 patch，Rollout 还需要对 status 子资源的 patch 权限。部署目标仍需满足项目基础设施授权。

提交之前，EDO 重新读取指定资源并核对 UID、resourceVersion、策略及控制器观察到的代际，再发送 Kubernetes 服务端 dry-run。确认时重新执行校验，写入携带 UID 和版本前提。资源发生变化时请刷新后重新预检。预检与正式变更分别记录审计。

## 实现选择

复用项目已有的 Kubernetes client-go 动态客户端、后台快照、原生 RBAC 和审计。直接使用控制器已发布的资源接口，避免维护独立 Helm 执行器、部署凭据或新的流量控制算法。相较于引入 Helm SDK 或 Argo 完整客户端，这种做法要求目标集群预装相应控制器，并在升级时复核 API 版本及暂停语义。推进和终止行为分别参照 Argo 官方 [promote](https://github.com/argoproj/argo-rollouts/blob/master/pkg/kubectl-argo-rollouts/cmd/promote/promote.go) 与 [abort](https://github.com/argoproj/argo-rollouts/blob/master/pkg/kubectl-argo-rollouts/cmd/abort/abort.go) 的状态子资源操作。

## 验收清单

- 运行 `go test ./internal/kube ./internal/httpapi ./internal/access -run 'Test(ProgressiveDelivery|RBACMapped|PermissionCatalog|KubernetesInventory|KubernetesResource)' -count=1`，覆盖真实 HTTP 路由和隔离的测试 API Server、身份映射、过期版本、跨项目与命名空间拒绝、预检后撤权、受限目标、快照脱敏和审计。
- 在 web 目录运行 `node --test tests/kubernetes-delivery.test.mjs` 和 `./node_modules/.bin/vue-tsc --noEmit --skipLibCheck`，检查只读及过期快照、确认参数锁定、切换命名空间后的迟到响应和类型。
- 在已授权的隔离测试集群中，分别核对没有控制器、只读、无命名空间授权的行为。对测试 HelmRelease 切换可用版本，核对历史和 Ready 条件。对蓝绿与金丝雀各发布一版镜像，分别验证暂停后推进及终止，检查实际 Service 流量和审计。隔离测试 API Server 不执行控制器调谐，无法替代这项集群联调。
