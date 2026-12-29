---
id: compose
title: 使用 Docker Compose 与 Tag 发布多个镜像
path: /applications
keywords: 多镜像 多服务 Docker Compose Tag compose.yaml docker-compose.yaml env_file 读取服务列表 镜像标签变量 启动服务 EDO_IMAGE_TAG
---
## 操作步骤
1. [application-create] 点击「新建应用」，选择仓库，留空关联流水线后保存。
2. [dialog] 在「配置发布流程」将部署方式选为「Docker Compose 与 Tag」。
3. [dialog] 在「docker-compose.yaml」填入服务配置，核对 image 中的标签变量与「YAML 中的镜像标签变量」一致，例如 ${EDO_IMAGE_TAG}。
4. [dialog] 点击「读取服务列表」，为要构建的服务分别选择已绑定镜像仓库的构建方案和输出镜像名称。
5. [dialog] 选择执行主机，按需设置健康检查，点击「创建发布草稿」。
6. [list](/pipeline-plans) 到「流水线」核对部署任务的镜像仓库、部署目录和启动服务，配置代码源的 Tag 规则后启用。

## 常见问题
- **已有部署方案怎么改？** 在「部署方案」编辑保存的 Docker Compose 配置，再核对流水线引用的方案、文件来源和目标主机。不要把构建步骤混入部署 YAML。
- **共享镜像是否重复构建？** 多个服务使用相同构建方案和相同输出镜像名称时只构建一次。不同镜像需分别对应构建输出。
- **.env 如何处理？** 核对 Compose 插值和容器环境变量的用途。通过「配置和秘钥」管理敏感变量及 env_file，检查目标机的 Compose 插件版本和文件路径。
- **只想启动部分服务？** 在部署任务的「启动服务」指定服务名，留空会执行整个项目。接管已有项目之前务必核对原服务和目录。

## 验证
对照运行记录检查各镜像是否推送成功，再到部署实例逐个核对服务、镜像标签、运行副本和健康状态。
