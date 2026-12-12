# 域名代理、自动 HTTPS 和 PR 预览

## 配置入口

1. 打开「Kubernetes → 服务与网络 → Service」，进入目标服务详情，选择「配置域名代理」。服务必须有 TCP 端口，暂不支持 ExternalName。
2. 填写当前集群实际存在的 IngressClass 名称，选择服务端口并填写域名。EDO 使用标准 Ingress 的 Prefix 根路径，适配处理该资源的 [NGINX](https://docs.nginx.com/nginx-ingress-controller/configuration/policy-resource/applying-policies/) 或 [APISIX](https://apisix.apache.org/docs/ingress-controller/reference/apisix-ingress-controller/annotation/) 控制器。核对检查结果中返回的实际控制器，确认流量将到达预期网关。
3. 需要自动 HTTPS 时选择已就绪的命名空间 Issuer 或集群级 ClusterIssuer。签发和续期通过 [cert-manager 的 Ingress 支持](https://cert-manager.io/docs/usage/ingress/) 完成。将 DNS 解析到控制器入口，确认该域名符合签发机构的验证条件。EDO 不安装控制器、不修改 DNS，也不读取证书私钥。
4. 检查并确认后创建规则。创建前会校验连接、服务 UID、资源版本、端口、入口类和可选签发机构，执行 Kubernetes dry-run。规则按域名生成稳定名称，遇到同名资源会报告冲突，不接管旧规则。请在入口控制器侧核对其他命名空间的同域名冲突。
5. 进入「服务与网络 → Ingress → 域名代理」。详情展示当前入口地址，「检查证书」核对 cert-manager 的 Certificate 归属和 Ready 状态。证书就绪仅反映签发状态，公网解析、网关配置和实际连通性需要独立核验。

## PR 预览

- 使用应用已有的 PR 主动监听规则，将开放 PR 的工作负载发布到专用命名空间或独立的 EDO Kubernetes 模板目标。每个 PR 应使用独立 Service，避免对外暴露正式环境；预览启用后服务的新版本也会接收该域名的流量。
- 成功发布后，在这个 Service 的「配置域名代理」中勾选「为当前 PR 创建预览域名」。填写根域名后，EDO 依据平台元数据生成带 PR 编号的子域名。EDO 复核所属项目、应用、目标、当前工作负载 UID、镜像、流水线、仓库、源分支、目标分支和提交。代码平台未返回可靠的开放 PR 记录或提交已改变时，不能创建预览。
- 「Ingress → PR 预览」只列出所选集群和命名空间中带预览标记的入口。打开详情并选择「核对 PR」可区分已合并、提交变化和不在开放列表。元数据接口故障会提示读取失败，不能据此判断 PR 已关闭。
- PR 合并或关闭后，选择「关闭预览」并确认删除对应 Ingress。该操作不删除工作负载和 Service。若先删除专用 Service，Kubernetes 会依据精确 UID 的 ownerReference 回收预览入口。PR 状态变化本身不会自动删除资源。DNS 和 TLS Secret 的清理由对应运维策略负责。

## 权限

创建需要 EDO 网络读取及创建权限，关闭需要独立删除权限。启用集群 RBAC 映射时，命名空间级网络读取授权包含指定 Issuer 和 Certificate 的 get，集群级网络读取授权包含指定 IngressClass 和 ClusterIssuer 的 get。应按实际目标授权、同步并核对原生权限。PR 预览还需要应用、运行记录、代码仓库、部署和 Kubernetes 工作负载的读取权限。
