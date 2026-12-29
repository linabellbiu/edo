---
id: network
title: 域名代理与 HTTPS 证书
path: /kubernetes?view=network
keywords: 域名 证书 域名解析 网关 代理 dns tls https ingress service 502 503 域名代理 IngressClass cert-manager Issuer ClusterIssuer 真实端点
---
## 操作步骤
1. [kube-scope] 在「服务与网络」选择集群、命名空间和「服务」，打开目标 Service 的详情。
2. [dialog] 在「真实端点」确认存在就绪的后端，核对服务 TCP 端口和目标端口。
3. [dialog] 打开「配置域名代理」，填写已有 IngressClass 的名称，选择服务端口并输入域名。
4. [dialog] 需要 HTTPS 时选择 Issuer 或 ClusterIssuer，填写现有签发机构名称。点击「检查配置」，核对结果后点击「确认创建」。
5. [kube-types] 切换到「路由」，查看入口地址和证书状态。将域名实际解析到入口控制器。
## 常见问题
- **返回 502 或 503？** 先核对路由后端的服务名和服务端口，再查 Service 的目标端口、真实端点、Pod 就绪状态和网络策略。
- **证书迟迟未签发？** 在路由详情点击「检查证书」，核对集群中的 cert-manager 及签发机构。Issuer 需要与路由处于同一命名空间。
- **证书 Ready，公网仍打不开？** Ready 只表示证书已签发。核对 IngressClass、入口地址、实际 DNS 和外部到入口的连通性。EDO 中登记域名不能替代 DNS 验证。
## 验证
从实际访问网络查询域名并发起 HTTPS 请求，确认收到目标站点的证书和预期响应。
