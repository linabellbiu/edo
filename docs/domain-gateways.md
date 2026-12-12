# 应用域名、已有网关与证书

在「域名解析」选择已接入的区域。签发和同步证书使用「证书管理」，开放流水线注册使用「自动注册」。两者可以独立使用，也可以让网关复用已经签发的通配证书。

## 独立申请证书

在「证书管理 → 申请证书」填写证书域名、联系邮箱和签发机构，阅读并确认服务条款。一个区域可以分别管理多张证书。申请时名称必填，保存后固定。

| 在 `example.com` 下填写 | 证书名称 | 适用范围 |
| --- | --- | --- |
| `@` | `example.com` | 根域名 |
| `*` | `*.example.com` | 包括 `orders.example.com`，不包含根域名和更深层名称 |
| `*.dev` | `*.dev.example.com` | 包括 `orders.dev.example.com` |
| `orders.dev` | `orders.dev.example.com` | 只覆盖该完整名称 |

[TLS 通配符只匹配一个标签](https://www.rfc-editor.org/rfc/rfc9525.html#section-6.3)。[ACME 通配授权](https://www.rfc-editor.org/rfc/rfc8555.html#section-7.1.4) 在基础域名上验证，例如 `*.dev.example.com` 使用 `_acme-challenge.dev.example.com`。EDO 不会创建通配解析记录。

## 选择同步目标

可以只签发，也可为同一张证书添加多个同步目标。每张证书最多配置 24 个目标。续期后自动重新分发，失败目标独立重试，其他目标可继续使用。移除配置会停止后续同步，已部署的远端副本保留。移除证书前需先解除自动注册策略中的引用。

| 目标 | 配置与行为 |
| --- | --- |
| SSH 主机 | 选择启用的主机，填写证书链和私钥两个文件的绝对路径。目录须已存在，不能通过软链接访问。只更新同一目标已托管的文件。 |
| Nginx | 按主机方式写入证书，然后校验配置并重载。已有站点需引用指定路径。 |
| APISIX | 提供受信任的 HTTPS 管理地址及管理密钥，仅写入独立的 SSL 资源，不创建路由。 |
| Kubernetes 或 K3s | 选择集群、命名空间和 TLS Secret 名称。引用该 Secret 的 Ingress 等资源由应用自行配置。 |

主机目标和 Nginx 网关需 `cluster.read`、`host.terminal.open` 和终端文件读取、上传、编辑权限。集群需 `cluster.read`、`kubernetes.config.read`、`kubernetes.secret.read` 及实际创建或更新权限，并在指定命名空间检查集群授权。APISIX 的密钥只写，变更管理地址须重新输入。

## 开放流水线自动注册

1. 有域名修改权限的成员预留一段子域空间，核对解析账号有权读取区域、增加和删除对应记录。启用证书还需 TXT 记录权限。为不同环境使用独立的前缀，避免与已有通配符、正则路由或默认站点竞争。
2. 将「网关解析值」填为网关对外提供服务的 IPv4 地址（A）、IPv6 地址（AAAA）或完整主机名（CNAME）。对外流量需要抵达网关的 HTTP 端口，启用证书后还需 HTTPS 端口。管理端口仅供受信任的 EDO 后端访问。
3. 在已有 Nginx 与 Apache APISIX 中选一种。网关需能访问部署主机发布的 HTTP 服务端口。部署在 EDO 内置本地主机时，另填网关可以访问的「本地主机地址」。EDO 从部署记录中选择上游。Compose Stack 仅使用当前部署的有效运行快照，等待采集期间不会主动连接 Docker。
4. 需要 HTTPS 时选择覆盖当前范围的通配证书。保存后，在应用流水线的部署阶段之后添加「注册域名」任务。保存设置只校验配置和引用，实际下发在后台执行。

## Nginx

选择本项目已启用、已核验 SSH 指纹的 Linux 主机。SSH 用户须有权写入指定配置目录并执行 Nginx 校验和重载。提权沿用主机的 sudo 配置。目录须已存在，使用真实绝对路径，不含软链接、空格或尾斜杠。只允许受信任的管理员修改该目录。

已有 Nginx 的 `http` 块须包含这个目录中的 `*.conf`。例如可以使用下面的指令，并在 EDO 中填写 `/etc/nginx/edo.d`。如果现有配置已经加载相应目录，则无需重复添加。

```nginx
include /etc/nginx/edo.d/*.conf;
```

主机须可直接使用 `sh`、`tar`、`flock`、`awk`、`sha256sum`、`mktemp` 等常用工具。确保 SSH 会话中的 `nginx` 与正在运行的主进程使用同一套配置和 PID 文件。仅在容器中安装 Nginx、宿主机没有对应命令时，不能直接选择该宿主机作为网关。

- EDO 对配置目录加锁，在该目录写入 `edo-<绑定 UUID>.conf` 和校验清单。启用 TLS 时同时写入 `.crt` 和 `.key`。私钥经 SSH 标准输入传递，文件权限为 `0600`。
- 路由保留原始主机名和路径，支持 WebSocket。默认监听 IPv4 的 80 端口，启用 TLS 时增加 443。AAAA 策略额外监听 IPv6。CNAME 应指向能匹配这些监听地址的入口。
- 使用 [Nginx 原生命令](https://nginx.org/en/docs/switches.html) 校验配置、确认文件已加载且没有同名的精确 `server_name`，再执行平滑重载。校验或重载命令失败时恢复本次替换前的文件。重载命令成功表示已发送信号，仍需从客户端验收实际转发。
- 已被人工改写、校验清单不匹配、同名未托管的文件不会被覆盖或删除。恢复原配置、处理冲突后重试。暂停自动注册后，仍在策略中使用的主机保持删除、停用及连接身份保护。

## Apache APISIX

使用支持 [APISIX 3.x Admin API](https://apisix.apache.org/docs/apisix/admin-api/) 的已有网关。填写 HTTPS 根地址，如 `https://admin.example.com:9180`，以及有权读取和写入 `routes`、`ssls` 的管理密钥。EDO 自动追加 `/apisix/admin/`。管理端可使用内网地址，证书须受 EDO 后端信任。仅开放 HTTP 的管理端可以先接入受信任的 HTTPS 反向代理。管理端请求不跟随重定向。

EDO 按绑定 UUID 创建路由，匹配精确主机名和 `/*`，启用 WebSocket。开启 TLS 时先创建同一 UUID 的 SSL 资源，再发布路由。监听端口、外部到网关的端口映射和全局 TLS 策略沿用现有网关。两种网关启用 TLS 后仍支持 HTTP，强制跳转可由已有入口统一配置。

写入前按页核对同名记录，最多读取每类 100 页，每页 100 条。修改或释放前核对资源 ID、`edo_site` 标签和域名。释放时先移除路由，再移除证书。不同资源的 Admin API 请求分步执行，部分失败时由后台重试。不要与 EDO 并发修改相同 UUID 的资源或手工复用托管标签。

## 证书签发和续期

证书使用 [ACME DNS-01 验证](https://letsencrypt.org/docs/challenge-types/)。ACME 目录留空使用 Let's Encrypt 正式环境。首次验证流程可使用 [Let's Encrypt 测试环境](https://letsencrypt.org/docs/staging-environment/) 的 `https://acme-staging-v02.api.letsencrypt.org/directory`，浏览器默认不信任测试证书。更换签发机构或联系邮箱后需重新确认条款并签发。自定义机构须能通过公网 HTTPS 访问，并兼容无外部账户绑定的 ACME DNS-01 签发。

每份证书配置复用加密保存的账户密钥，每次签发都生成新的 ECDSA P-256 密钥。后台将临时 TXT 写入 `_acme-challenge.<验证域名>`，通过后端 DNS 解析器确认生效后再请求机构验证，传播等待上限 2 分钟，整次申请上限 4 分钟。独立的清理步骤只删除本次匹配的验证值。遇到同名旧记录、委派或所有权不明确时暂停处理，管理员应核实记录来源后再重试。

后台在证书到期前自动续期。提前量取 30 天和签发时剩余有效期三分之一中的较小值。签发失败后约 1 小时重试，已取得证书但网关下发失败时优先复用已保存的新证书。暂停自动注册仅停止新申请，已有绑定继续续期和回收。释放域名或删除应用后，后台清理绑定对应的解析记录、网关路由与站点证书，保留独立证书配置、同步副本、DNS 区域、厂商账号和其他应用。

## 验收与实现边界

先检查解析结果，再从客户端分别请求 HTTP 和 HTTPS，核对证书中的域名、有效期、服务响应及 WebSocket。释放测试绑定后，确认对应网关资源和解析记录消失，已有站点仍可用。解析缓存可能持续到 TTL 结束。

`go test ./internal/domainproxy` 使用本机 TLS 测试服务验证 ACME 和 APISIX 协议。额外指定本机已有、含上述工具和 `wget` 的 Alpine Nginx 镜像，可验证真实配置、HTTP 与 HTTPS 转发、证书轮换、失败恢复及释放。此测试使用无外部网络、无目录挂载的临时容器，禁止自动拉取镜像。

```sh
EDO_NGINX_TEST_IMAGE=nginx:alpine go test -count=1 ./internal/domainproxy -run TestNginxExistingGateway
```

Nginx 的 SSH 验收还需要镜像内的 `nc`、`sed`、`stat`，通过临时回环 SSH 服务在隔离容器中执行网关命令。另有两组测试使用仓库的 `./edo-compose` 做网络检查，不开放宿主机端口。先准备 Go、OpenSSL、Docker Compose 和下列本地镜像，脚本不会自动拉取镜像。

| 验收命令 | 所需镜像 | 检查项目 |
| --- | --- | --- |
| `sh internal/domainproxy/apisix_docker_test.sh` | `apache/apisix:3.19.0-ubuntu`、`gcr.io/etcd-development/etcd:v3.6.8`、`alpine:3.22` | 空网关首次发布、HTTP 与 HTTPS 转发、换证、冲突保护和重复释放 |
| `sh internal/dns/registration_docker_test.sh` | 上述镜像以及 `powerdns/pdns-auth-50:latest`、`nginx:alpine` | 厂商凭据保存、等待部署、权威 A 和 TXT 查询、APISIX 转发至 Nginx、暂停注册和释放 |

测试使用独立凭据、临时数据库、测试部署记录和保留域名。网关换证使用临时证书，不会向公网证书机构下单。验收结束后核对脚本退出状态，若容器清理失败，按脚本提示检查对应临时项目。

实现复用项目已有的 [Go ACME 客户端](https://pkg.go.dev/golang.org/x/crypto/acme)、[libdns](https://pkg.go.dev/github.com/libdns/libdns) 和 SSH 连接层。网关侧使用 Nginx 自带命令及 APISIX 官方 HTTP 接口，无需额外部署证书代理或引入新的 SDK。EDO 维护绑定归属、写入顺序、冲突校验与恢复逻辑。升级网关时应复查 APISIX 的分页和资源封装格式，以及 Nginx 配置展开格式。
