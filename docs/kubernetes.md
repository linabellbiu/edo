# Kubernetes

在「基础设施 → 主机与集群 → 集群」接入或创建集群，集群按项目隔离。

## 创建与接入

- **创建 K3s 集群**：支持原生 K3s（默认，系统服务）与 k3d（单机容器化集群），详见 [创建 K3s 集群与添加节点](k3s-provisioning.md)。
- **接入集群**：粘贴或导入 kubeconfig（加密保存，不接受 exec 插件、外部证书文件、代理、身份模拟或跳过 TLS 校验）；建议使用最小权限专用 ServiceAccount。
- **编辑与关联主机**：修改名称与默认命名空间不要求集群在线；更换 kubeconfig 需 `cluster.execute` 并重新校验连通性与已关联主机。主机关联为可选项（一台远程主机最多关联一个集群），保存前通过 SSH 与集群节点身份双向核对，不影响宿主机能力或集群资源。

## 管理入口

| 入口 | 能力 |
| --- | --- |
| 集群总览 | 资源统计、节点就绪、CPU/内存环图、Pod 状态分布 |
| 集群节点 | 状态/条件/用量、标签与污点、启停调度、添加节点、生成加入命令、移除离线节点、列表/拓扑切换 |
| 工作负载 | Deployment / StatefulSet / DaemonSet / Job / CronJob / Pod 的查看、创建、更新镜像、扩缩容、滚动重启、暂停、删除、日志与终端 |
| 命名空间 / 配置与存储 | Namespace、LimitRange、ResourceQuota、ServiceAccount、ConfigMap、Secret、PVC、PV、StorageClass |
| 服务与网络 | Service、Ingress、NetworkPolicy 配置与管理 |

- **用量与指标**：CPU / 内存实时用量来自 Kubernetes Metrics API（需安装 Metrics Server）；缺失或过期显示 `—`。Pod 用量按节点统计全部命名空间已分配记录。
- **列表与同步**：后端使用 `client-go` SharedIndexInformer 同步缓存并通过 SSE 推送变更，单观察器上限 10,000 对象；详情、编辑、UID/resourceVersion 校验与写后刷新直查 API Server。

## 添加与移除节点

- **添加节点**：原生 K3s 支持选择新 SSH 主机安装 Master 或 Worker，见 [创建 K3s 集群与添加节点](k3s-provisioning.md)。
- **手动加入命令**：支持生成短期 Bootstrap Token 加入命令（有效期 5–60 分钟，关闭抽屉后不再回显，可手动撤销）。
- **移除节点**：仅允许移除非 Ready 且心跳超过 2 分钟的离线工作节点（需确认无普通 Pod 且存在其他可用节点，不允许移除控制平面）；仅删除 Node 记录，不卸载软件。

## 权限与安全边界

- 节点、工作负载、配置、存储、网络按读/写/执行独立授权；查看 Secret 原文需单独权限并记审计；更新/删除校验 UID 与 `resourceVersion`。
- 禁止在控制台删除 `default` 与 `kube-*` 命名空间，不提供节点自动驱逐、强制删 Pod 或清空卷数据。
- **k3d 端口转发**：SSH 宿主机上的 k3d 集群就绪后，EDO 自动运行端口发布容器将 TCP NodePort 转发至宿主机绑定 IPv4，卸载时一并清理。
