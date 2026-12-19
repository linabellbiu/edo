# 域名网关与证书管理

在「域名解析」中可独立使用「证书管理」（签发与同步证书）与「自动注册」（为流水线开放域名与网关配置），网关可复用已签发的通配证书。

## 独立申请证书

在「证书管理 → 申请证书」填写证书域名、联系邮箱、ACME 目录（留空默认 Let's Encrypt 正式环境；测试可用 staging 目录）并确认条款。

| 填写值（以 `example.com` 为例） | 证书名称 | 覆盖范围 |
| --- | --- | --- |
| `@` | `example.com` | 根域名 |
| `*` | `*.example.com` | 一级子域（不含根域及多级子域） |
| `*.dev` | `*.dev.example.com` | `dev` 下的单级子域 |
| `app.dev` | `app.dev.example.com` | 精确匹配该域名 |

通过 [ACME DNS-01](https://letsencrypt.org/docs/challenge-types/) 验证（写入临时 `_acme-challenge.<域名>` TXT 记录，传播等待上限 2 分钟），每次签发生成新 ECDSA P-256 密钥。到期前自动续期（提前量取 30 天与有效期三分之一的较小值）。

### 验证记录已写入，签发仍然超时

EDO 写入验证记录后先等 12 秒，再查询本次 TXT 值，减少权威服务器尚未同步时产生的负缓存。等待和查询合计最多 2 分钟。若解析器此前已经缓存了「记录不存在」，可等缓存过期后重试。

如果控制面所在主机的 DNS 仍缓存「记录不存在」的结果，可在部署目录的 `.env.runtime` 中单独设置 `EDO_ACME_DNS_RESOLVERS`。填写控制面可访问、允许查询证书域名的可信 DNS 服务器 IP，多个地址用英文逗号分隔，最多 4 个。默认端口为 53，指定端口时可用 `IPv4:端口` 或 `[IPv6]:端口`。保存后执行 `./edo.sh control restart`，单机部署执行 `./edo.sh restart`，再重试签发。

签发和续期默认使用系统解析器。配置后，仅在检查验证记录时并发查询所列服务器，任一服务器返回本次 TXT 验证值后，EDO 才提交给签发机构验证。所有项目共用这项配置，请确保这些服务器可接收相关域名的查询。其他服务和网络连接沿用原有解析设置。

## 证书同步目标

单张证书最多配置 24 个同步目标，续期后自动重新分发，失败目标独立重试（移除配置停止后续同步，不删除远端已有文件）：

| 目标 | 配置与行为 |
| --- | --- |
| SSH 主机 | 填写证书链与私钥的绝对路径（目录须存在、非软链接），仅更新本目标托管文件 |
| Nginx | 按 SSH 主机方式写入后执行配置校验并重载 |
| APISIX | 填写受信任的 HTTPS Admin API 地址与密钥，仅写独立 SSL 资源，不建路由 |
| Kubernetes / K3s | 选择集群、命名空间与 TLS Secret 名称 |

权限要求：主机/Nginx 目标需 `cluster.read`、`host.terminal.open` 及终端文件权限；Kubernetes 目标需 `cluster.read`、`kubernetes.config.read`、`kubernetes.secret.read` 及目标命名空间写权限。

## 网关接入（用于自动注册）

### Nginx

选择已启用且核验 SSH 指纹的 Linux 主机，配置已存在的绝对目录（如 `/etc/nginx/edo.d`），并在已有 Nginx 的 `http` 块中包含：

```nginx
include /etc/nginx/edo.d/*.conf;
```

- 宿主机需具备 `nginx`、`sh`、`tar`、`flock`、`awk`、`sha256sum`、`mktemp`（不支持仅容器内安装 Nginx）。
- 写入 `edo-<binding-uuid>.conf`、校验清单及 TLS 文件（私钥 `0600`），支持 WebSocket，按 `nginx -t` 校验并检测 `server_name` 冲突后重载；失败自动回滚。不覆盖被人工修改或未托管的文件。

### Apache APISIX

接入 [APISIX 3.x Admin API](https://apisix.apache.org/docs/apisix/admin-api/)（受信任的 HTTPS 根地址 + 具备 `routes` / `ssls` 权限的管理密钥，EDO 自动追加 `/apisix/admin/`）。按绑定 UUID 创建路由与 SSL 资源，支持 WebSocket，写入前校验同名冲突，释放时先删路由再删证书。

## 测试命令

```sh
go test ./internal/domainproxy
EDO_NGINX_TEST_IMAGE=nginx:alpine go test -count=1 ./internal/domainproxy -run TestNginxExistingGateway
sh internal/domainproxy/apisix_docker_test.sh
sh internal/dns/registration_docker_test.sh
```
