package assistant

// 条目依据 docs/unified-delivery.md、build-agents.md、delivery-checks.md、
// application-versions.md 和 ingress-proxy.md。Path 仅指向已登记菜单。
var operationGuides = []knowledgeEntry{
	{
		Source: "edo_manual", ID: "delivery", Title: "首次发布应用与配置流水线", Path: "/applications",
		keywords: "新手 入门 上手 第一次 首次 开始 应用 发布流程 上线 配置流水线 新建流水线 创建流水线 部署应用 发布应用 onboarding started",
		Content: "先在「代码仓库」接入代码源，再创建应用。" +
			"打开应用的「配置发布流程」，选择构建方案、部署方案和目标主机或集群。" +
			"保存后得到停用的草稿，核对分支、触发条件与审批阶段后启用。" +
			"手动执行时选定真实版本，在「最近运行」核对记录和日志。",
	},
	{
		Source: "edo_manual", ID: "repositories", Title: "代码仓库接入与检出失败", Path: "/repositories",
		keywords: "代码仓库 接入仓库 私有仓库 拉取代码 拉取失败 检出 仓库连接 克隆 分支 同步失败 git github gitlab clone checkout repository",
		Content: "先核对仓库所在项目、启用状态、克隆协议和默认分支。" +
			"私有仓库检查 Git 凭据与仓库读取权限。" +
			"独立构建机本地检出需要匹配克隆地址和认证方式的凭据，SSH 还需校验主机指纹。" +
			"无匹配凭据时由控制面代检出。" +
			"不要在对话里发送令牌或私钥。",
	},
	{
		Source: "edo_manual", ID: "trigger", Title: "代码提交后流水线没有触发", Path: "/pipeline-plans",
		keywords: "没触发 没有触发 不触发 没有运行 没反应 自动触发 监听 提交代码 推送代码 push webhook tag",
		Content: "先核对应用、仓库和流水线是否启用，再检查代码源的分支或 Tag 条件、事件类型与最新提交。" +
			"仅允许手动执行的流水线不会随推送启动。" +
			"主动监听还需核对仓库访问权限和轮询情况。" +
			"若已有运行记录，继续按其阶段排查。",
	},
	{
		Source: "edo_manual", ID: "runs", Title: "流水线失败与运行日志", Path: "/release-plans?view=runs",
		keywords: "流水线 运行记录 运行日志 失败日志 哪里失败 流水线失败 运行失败 构建失败 编译失败 构建报错 失败原因 pipeline",
		Content: "按应用、流水线和时间定位运行，核对分支与 Commit。" +
			"找到首个失败任务，查看退出码、报错前后的日志及测试报告。" +
			"并行任务被取消可能由另一任务失败引起。" +
			"若只是等待审批，先核对审核阶段。" +
			"重试前确认触发原因已处理。",
	},
	{
		Source: "edo_manual", ID: "agents", Title: "独立构建机离线与任务排队", Path: "/settings",
		keywords: "构建机 构建器 心跳 排队 接单 离线 等待连接 负载 并发 agent runner queue queued offline",
		Content: "在「系统设置 → 构建设置」核对当前项目是否使用独立构建机，检查接收新任务、最后心跳、就绪状态、目标架构与有效并发。" +
			"CPU 或内存接近负载上限时会逐步降载。" +
			"无心跳时核对控制面地址、令牌网络范围和代理长轮询超时。" +
			"流水线的重复触发若选择阻塞，也会在构建机接单前排队。",
	},
	{
		Source: "edo_manual", ID: "agent_setup", Title: "添加独立构建机", Path: "/settings",
		keywords: "添加构建机 新增构建机 接入构建机 接入独立构建机 构建机接入 构建设置 登记 内网令牌 公网令牌",
		Content: "在目标项目进入「系统设置 → 构建设置 → 添加构建机」，填写名称、最大并发和负载上限。" +
			"按弹窗指引在同版本构建机上启动并登记，使用该机器可以访问的控制面地址，令牌的网络范围要与目标地址一致。" +
			"仅在登记终端输入令牌。回到原项目确认心跳持续更新，再核对独立构建机开关。",
	},
	{
		Source: "edo_manual", ID: "build", Title: "构建方案、运行镜像与打包", Path: "/build-plans",
		keywords: "构建方案 运行镜像 打包失败 依赖缺失 找不到命令 工具链 dockerfile buildkit",
		Content: "构建失败先区分检出、依赖安装、编译与制品收集。" +
			"Dockerfile 路径和构建上下文应对应本次提交，确认所需文件未被忽略。" +
			"独立构建机的自定义构建使用任务或构建方案中的运行镜像，检查工具版本、工作目录及制品路径。" +
			"更改构建方案后需核对新运行的快照。",
	},
	{
		Source: "edo_manual", ID: "registries", Title: "镜像推送与跨主机拉取", Path: "/image-registries",
		keywords: "镜像仓库 推送失败 推送镜像 拉取镜像 镜像拉取 imagepullbackoff errimagepull registry",
		Content: "核对镜像仓库、命名空间、推送和拉取权限，再比对制品摘要与目标架构。" +
			"独立构建机未配置推送时，镜像只留在该机 Docker 环境，其他主机不能直接拉取。" +
			"Kubernetes 出现 ImagePullBackOff 时查看 Pod 事件，区分镜像不存在、鉴权失败与连接超时。",
	},
	{
		Source: "edo_manual", ID: "deployment", Title: "部署失败与实例异常", Path: "/applications",
		keywords: "部署失败 发布失败 部署实例 服务挂了 无法访问 起不来 健康检查 端口冲突 容器退出",
		Content: "从应用「关联资源 → 部署实例」核对环境、部署目标、容器或工作负载、镜像与最近部署时间。" +
			"先查部署错误，再查实时状态。" +
			"容器异常退出时核对退出码、内存限制与日志，启动但不可访问时核对健康检查、端口映射与服务端点。" +
			"部署记录成功不能证明当前仍可用。",
	},
	{
		Source: "edo_manual", ID: "docker", Title: "Docker 与 Compose 部署", Path: "/deployment-plans",
		keywords: "docker compose dind 容器名 挂载 更新命令",
		Content: "Docker 单容器更新前会校验现有实例归属，不会接管同名外部容器。" +
			"自定义 Docker 命令替代表单参数，须含一条用 ${EDO_IMAGE} 指定镜像的 docker run，容器名可用 ${EDO_CONTAINER_NAME}。" +
			"先核对挂载、特权模式与端口。远端非 Docker 命令以 SSH 账号执行，本地在临时容器中执行。" +
			"DinD 路径相对于 Docker 守护进程所在环境。" +
			"多镜像 Compose 需核对各服务的构建输出、部署目录、目标机的 Compose 版本和已保存的方案。",
	},
	{
		Source: "edo_manual", ID: "hosts", Title: "主机连接与部署目标", Path: "/hosts",
		keywords: "添加主机 主机连接 连接主机 目标主机 主机离线 主机组 主机指纹 执行主机 ssh host",
		Content: "在「主机」核对目标及是否启用。远程主机先检查控制面能否到达 SSH 端口，再核对登录账号、认证方式和主机指纹。" +
			"SSH 可用后还要核对目标机的 Docker 或 Compose 能力。主机连接失败和独立构建机没有心跳是两种不同状况。",
	},
	{
		Source: "edo_manual", ID: "clusters", Title: "添加 Kubernetes 集群", Path: "/hosts?view=clusters",
		keywords: "接入集群 添加集群 集群连接 集群授权 连接集群 kubeconfig k3s k3d rbac",
		Content: "在「主机与集群」中选择集群入口，核对目标地址、当前上下文与证书，再测试连接。" +
			"连接成功后还需核对目标项目的集群授权，以及角色对相应命名空间和资源的读取权限。" +
			"请勿在对话中粘贴 kubeconfig、令牌或私钥。",
	},
	{
		Source: "edo_manual", ID: "kubernetes", Title: "Kubernetes 工作负载排障", Path: "/kubernetes?view=workloads",
		keywords: "kubernetes k8s pod crashloopbackoff deployment oomkilled 工作负载 容器重启 探针 集群 故障重启",
		Content: "按集群、命名空间、工作负载、Pod UID 和容器名定位。" +
			"Pod 反复重启时检查上次退出原因、上次日志、事件、启动探针与内存限制。" +
			"副本已就绪仍无法访问时核对 Service 端点。" +
			"发布应核对镜像摘要与拉取权限。" +
			"指标缺失不能按零处理。",
	},
	{
		Source: "edo_manual", ID: "network", Title: "域名代理与 HTTPS 证书", Path: "/kubernetes?view=network",
		keywords: "域名 证书 域名解析 网关 代理 dns tls https ingress service 502 503",
		Content: "从「服务与网络」核对 Service 的 TCP 端口、端点、IngressClass 和入口地址，再检查域名实际解析。" +
			"启用 HTTPS 时核对 Issuer 或 ClusterIssuer 与证书状态。" +
			"证书 Ready 只能证明证书已签发，不能证明公网连通。" +
			"EDO 中已登记域名也不能代替 DNS 验证。",
	},
	{
		Source: "edo_manual", ID: "monitor", Title: "平台监控与系统报错", Path: "/system-monitor",
		keywords: "运行观测 平台 监控 指标 系统日志 请求失败 卡顿 cpu 内存 磁盘 后台任务 队列 request_id",
		Content: "先记录异常时间、请求 ID 和受影响页面。" +
			"查看运行观测中的系统指标与同期系统日志，区分控制面错误、后台任务失败和应用容器故障。" +
			"后台任务还应检查状态、重试次数和错误码。" +
			"缺失或过期的采样不能用来判断服务正常。",
	},
	{
		Source: "edo_manual", ID: "artifacts", Title: "已有制品和重试", Path: "/release-plans?view=runs",
		keywords: "制品 重试 重跑 重新执行 artifact",
		Content: "手动执行可复用当前流水线的可用制品，跳过对应构建及后续脚本检查。" +
			"选择已有制品时不能同时选择代码版本。" +
			"默认失败重试沿用原 Ref 和 Commit，仍需重新经过当前审核任务，并保留原记录。",
	},
	{
		Source: "edo_manual", ID: "rollback", Title: "回退部署镜像", Path: "/applications",
		keywords: "回退 回滚 上一版 rollback",
		Content: "在应用的「部署实例」中选择目标，预检后核对当前和目标镜像。" +
			"多服务 Compose 还需核对受影响的所有服务与配置。" +
			"回退只切换镜像，不能恢复数据库、持久卷或外部存储。" +
			"失败或超时后需复查实际副本状态。" +
			"助手不会执行回退。",
	},
	{
		Source: "edo_manual", ID: "variables", Title: "变量与密钥的作用范围", Path: "/delivery-variables",
		keywords: "密钥 变量 环境变量 secret 构建参数 文件挂载",
		Content: "先看变量属于构建还是部署，再核对项目、应用、环境和分支范围。" +
			"局部范围优先。" +
			"运行会固定引用版本。" +
			"Dockerfile 构建的密钥和文件变量通过 BuildKit Secret 传入。" +
			"只需提供变量名、用途和脱敏报错，不要粘贴密钥值。",
	},
	{
		Source: "edo_manual", ID: "assistant", Title: "助手设置与模型连接", Path: "/settings",
		keywords: "助手设置 模型配置 模型连接 启用助手 对话失败 助手不可用 模型服务 模型名称 api_key openai responses",
		Content: "管理员在「系统设置 → 助手设置」填写兼容的服务地址、模型名称和 API Key，测试连接后保存并启用。只支持 Responses 的服务填写以 /v1/responses 结尾的完整接口地址，更换地址后重新填写密钥。" +
			"普通对话可用但诊断失败时，核对模型是否支持工具调用与流式响应，以及账号是否具备相应资源权限。" +
			"图片分析需要支持视觉输入的模型。请勿发送 API Key 或含有凭据的截图。",
	},
	{
		Source: "edo_manual", ID: "permissions", Title: "权限不足与项目范围", Path: "/projects",
		keywords: "权限 403 没权限 看不到 找不到应用 项目空间 跨项目 成员 授权 禁止 账号",
		Content: "先核对当前项目、成员分配、角色和个人规则。" +
			"分配应用到其他项目只提供基本信息，运行日志和部署实例需切回来源项目按权限查看。" +
			"助手的创建、启用、部署分别确认，不能代替用户授权、执行任意命令、读取密钥或删除资源。",
	},
}
