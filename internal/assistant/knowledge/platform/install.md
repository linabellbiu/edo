---
id: install
title: 用 edo.sh 启动 EDO
path: /
keywords: 安装 首次启动 怎么部署 单机 控制面 NAS 自托管 edo.sh start docker compose 8080 镜像 本地构建 国内镜像源 拉取超时 registry-1.docker.io
---
## 操作步骤
1. [page] 在部署机准备 Git、Docker 和 Docker Compose 插件，单机至少需要 Compose 2.24.0，分开部署至少需要 2.24.4。
2. [page] 在终端用 `git clone --branch main https://github.com/linabellbiu/edo.git` 获取源码，进入 `edo` 目录。
3. [page] 单机运行 `./edo.sh start`。如果只在 NAS 上运行控制面，改用 `./edo.sh control start`。
4. [page] 打开部署机的 8080 端口，按首次登录提示修改管理员密码。
## 常见问题
- **需要编译吗？** 普通 `start` 使用本地已有镜像，缺失时拉取。只有显式执行 `./edo.sh build start` 或 `./edo.sh control build start` 才从源码构建。
- **启动时拉取镜像超时？** 启动依赖默认从 DaoCloud 国内镜像源拉取。如果仍连接 Docker Hub，检查安装目录里的 Compose 文件和环境变量。可在 `.env` 单独指定完整镜像地址，例如用 `EDO_NATS_IMAGE` 更换 NATS 镜像，再执行原启动命令。
- **页面打不开？** 在原目录运行 `./edo.sh status`，分开部署用 `./edo.sh control status`。核对端口映射，远程访问要把 localhost 换成部署机地址。
## 验证
确认控制台可登录，概览中数据服务、缓存服务和任务服务均正常。分开部署还需在构建设置中核对独立构建机心跳。
