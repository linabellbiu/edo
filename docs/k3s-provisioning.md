# 创建 K3s 集群与添加节点

在「基础设施 → 主机与集群 → 集群」点击「创建集群」；已有集群通过「接入集群」导入 kubeconfig。一台主机仅能归属一个集群。

## 安装模式

| 模式 | 运行方式 | 前提条件 | 适用说明 |
| --- | --- | --- | --- |
| 原生 K3s（默认） | Linux 主机 systemd / OpenRC 服务 | 已启用 SSH 主机、root 或 sudo | 支持跨主机部署控制平面与工作节点 |
| k3d | 单台主机 Docker 容器 | 运行中 Docker ≥ 20.10.5、明确 IPv4 与空闲端口 | 单机容器化集群（1 Server + 0–8 Worker） |

切换模式后需重新生成并确认计划；两种模式不互相转换已有集群。

### 原生 K3s

1. 填写集群名称，选择控制平面主机和工作节点主机（同机仅安装一次 Server 并兼任 Agent，除非配置 `disable-agent: true`）。
2. 选择数据存储（SQLite 单控制面 / 内嵌 etcd 多控制面，高可用建议 3 或 5 节点）及「默认安装」或「自定义安装」。
3. 下载源默认采用 K3s 官方文档推荐国内源，可切换为官方源；自定义系统镜像仓库通过 `system-default-registry` 传递。
4. 生成安装计划并核对主机、版本与命令，确认后后台执行 [K3s 官方安装器](https://docs.k3s.io/zh/quick-start)（固定精确版本，配置写入 `/etc/rancher/k3s/config.yaml`，完成后加密保存 `/etc/rancher/k3s/k3s.yaml`）。

权限要求：主机读取权限、`cluster.create`、`cluster.execute`、`cluster.update`；注册节点另需 `kubernetes.node.create`。非 root 账号需在主机表单启用「使用 sudo 执行 Docker / 安装操作」并测试通过。

### 自定义配置与 YAML 覆盖

自定义安装提供基于 `v1.37.1+k3s1` 官方参数的分组配置，支持通过 YAML 覆盖 `server`、`agent`、`installer` 三个范围（优先级高于表单，`null` 恢复默认，列表整体替换）：

```yaml
server:
  https-listen-port: 7443
  disable: [traefik]
agent:
  node-label: [role=worker]
installer:
  version: v1.37.1+k3s1
```

### k3d

- **目标与端口**：支持当前项目具备 Docker 能力的本地主机或 SSH 宿主机；指定 Worker 数量（默认 1）、API 绑定 IPv4 与端口（默认 `16443`，k3d v5.9.0 不支持 IPv6）。
- **预检与工具**：遵循「安装前检测 → 生成计划 → 开始安装」。工具使用固定版本官方 k3d CLI（SHA-256 校验，隔离存于 `/var/lib/edo/k3d/v5.9.0/`），不改动宿主机默认 kubeconfig。
- **镜像与资源**：支持国内源（默认，动态读取镜像源稳定标签）、Docker Hub 或手动填写完整镜像地址（须带标签或摘要）。Server（默认 2 核 / 2048 MiB）与 Worker（默认 1 核 / 1024 MiB）资源可分别配置并核验。
- **NodePort 转发**：SSH 宿主机上的 k3d 集群就绪后，EDO 自动运行端口发布容器，将集群 TCP NodePort 转发至宿主机绑定 IPv4（本地隔离 Docker 内不生效）。

## 添加节点

在目标集群「集群节点」点击「添加节点」，选择 Worker（单次最多 20 台）或 Master（单次 1 台，串行执行）。

- **版本一致性**：默认跟随目标集群精确版本，自定义版本受 [Kubernetes 版本偏差策略](https://kubernetes.io/releases/version-skew-policy/)约束。
- **Master 加入**：仅支持内嵌 etcd 集群，须手动输入完整 Server Token（加密保存于计划快照，不回显），严格校验目标集群配置与成员状态。
- 权限要求：`kubernetes.node.create`、`cluster.execute`、`cluster.update` 及主机读取权限（启用集群 RBAC 映射时另需对应授权）。

## 任务、日志与验收

- **后台执行与验收**：安装计划 10 分钟内有效，后台任务上限 45 分钟（主机锁防并发）。原生安装须同时通过官方脚本退出、精确版本、系统服务、节点 Ready 及核心组件就绪校验后才标记成功。
- **实时脱敏日志**：批量保存真实执行输出（最近 2 MiB），过滤敏感凭据与控制符；抽屉配置页默认收起展示「上一次安装失败日志」。
- **失败处理**：失败保留现场与真实错误，不把未确认状态记为成功；「移除节点」仅删除 Kubernetes Node 记录，不卸载 K3s。

## 卸载

需要独立权限 `kubernetes.k3s.uninstall` 与 `cluster.read`，所有卸载均需手动输入精确口令「我已确认卸载」。

### 原生 K3s 官方卸载

在主机操作菜单选择「卸载 K3s」并指定原生安装记录，后台原样执行官方卸载脚本（`/usr/local/bin/k3s-uninstall.sh` 或 `k3s-agent-uninstall.sh`）。成功后自动移除主机集群关联（无其他关联节点时一并移除集群连接），会删除本机集群数据与本地持久卷（不影响外部存储）。

### k3d 手动卸载指引

在集群更多菜单选择「k3d 手动卸载指引」（只读接口 `GET /api/v1/kubernetes/k3s/manual-uninstall-guide?cluster_id=<id>`），不依赖安装记录或集群连通性。复用 EDO 已下载的官方 k3d 工具查看真实集群 `NAME`，确认后生成单集群官方 `k3d cluster delete` 命令（隔离临时环境，不生成 `--all` 或自制清理脚本）。若宿主机存在端口发布容器（前缀 `edo-k3d-nodeport-`），可一并删除。
