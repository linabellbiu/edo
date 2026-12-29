---
id: kube_delivery
title: 预检并执行 Helm 或 Argo 集群发布
path: /kubernetes?view=workloads
keywords: 集群发布 Flux HelmRelease Chart 版本 HelmRepository Argo Rollouts 蓝绿 金丝雀 推进发布 终止发布
---
## 操作步骤
1. [kube-scope] 在工作负载页勾选集群和命名空间，确认范围内已有目标发布资源。
2. [kube-delivery] 点击「集群发布」，选择发布类型、集群、命名空间和具体的 HelmRelease 或 Rollout。
3. [dialog] Helm 发布核对仓库、Chart 和新版本。Rollout 核对稳定版、候选版、更新容器及新镜像。
4. [dialog] 点击「预检变更」，核对目标与变更内容，确认后提交并观察控制器状态。
## 常见问题
- **选不到发布资源？** 检查读取权限与查询范围。这里读取已有的 Flux HelmRelease v2 或 Argo Rollouts v1alpha1，普通 Deployment 不会出现在列表。
- **不能更新 Chart 版本？** 确认使用同一命名空间的 HelmRepository，并填写完整的目标 Chart 版本。
- **金丝雀发布停住？** 核对当前步骤、控制器权重和候选版本健康状况。若策略要求人工推进，确认影响后再选「推进发布」。
## 验证
刷新查看发布历史或稳定版与候选版变化，确认控制器已处理目标版本，再核对服务流量。
