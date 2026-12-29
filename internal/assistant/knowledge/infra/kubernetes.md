---
id: kubernetes
title: Kubernetes 工作负载排障
path: /kubernetes?view=workloads
keywords: kubernetes k8s pod crashloopbackoff deployment oomkilled 工作负载 容器重启 探针 集群 故障重启 重启次数 容器日志 退出码
---
## 操作步骤
1. [kube-scope] 勾选集群与命名空间，按工作负载名称或镜像筛选，打开对应资源的「详情」。
2. [dialog] 定位异常副本的 Pod，核对 Pod UID 和容器名，查看重启次数、上次退出原因和退出码。
3. [dialog] 对照 Pod 事件、容器日志和上次实例日志，按发生时间定位第一次失败。
4. [dialog] 核对实际镜像摘要、镜像拉取权限、启动探针、存活探针和内存限制。
## 常见问题
- **反复出现 CrashLoopBackOff？** 先看容器在启动后多久退出，再检查命令、依赖配置和启动探针。若上次退出为 OOMKilled，结合内存限制和实际用量排查，未采集到指标不能当作零。
- **副本已就绪但无法访问？** 在「服务与网络」核对 Service 选择器、端点和目标端口，再检查路由及网络策略。
- **刚才的容器不见了？** 发布后 Pod 可能已替换。刷新资源，按新的 UID 重新选择容器，避免把其他副本的日志当成故障现场。
## 验证
修复后观察目标版本的就绪副本数，确认重启次数不再增长，且服务能返回预期响应。
