# 终端与文件工作区

## 使用方式

- **主机终端**：在主机列表点击 SSH / 本地执行图标打开，停靠页面底部并支持最小化与多会话分组（最多 8 个会话，每个保留 1000 行回滚，不写入浏览器存储）。
- **容器与 Pod 终端**：在抽屉中打开，均提供左侧文件浏览、UTF-8 文本预览/编辑（≤ 1 MiB）及流式上传/下载（≤ 64 MiB，单层目录最多 1000 项；不提供删除、递归扫描或目录批量上传）。
- 所有终端与文件入口支持在新标签页独立打开。

## RBAC

| 权限 | 能力 |
| --- | --- |
| `host.terminal.open` | 打开主机交互终端 |
| `terminal.open` | 打开容器与 Pod 终端（含按需安装 Docker 会话工具） |
| `terminal.file.read` | 列目录、预览与下载文件 |
| `terminal.file.upload` | 上传新文件 |
| `terminal.file.edit` | 编辑已有文件（需同时具备读取权限） |

覆盖上传需同时具备上传、读取、编辑权限并二次确认（校验原文件 SHA256 防覆盖）。所有权限均为项目级，另需对应目标读取权限（Pod 文件传输还需命名空间 `pods.execute`）。主机连接不自动 sudo，身份或权限变更立即断开过期会话，不自动重连或重放输入。

## Docker 受控会话

Docker Engine API 缺少单个 Exec 停止接口，EDO 通过随包携带的静态工具 `edo-terminal-session`（Linux amd64 / arm64）管理容器终端生命周期：

- **前置条件**：容器需启用 `--init` 与独立 PID 命名空间（EDO 新建 Compose 与 Docker 部署默认补充 `init: true`；只读容器通过 `/run/edo-terminal` 只读工具卷挂载）。
- **安全与回收**：首次授权连接时按真实架构写入工具并校验摘要；会话进程启用 `no_new_privs`、seccomp 与 `PTRACE_SEIZE` + `PTRACE_O_EXITKILL`，断开、超时或撤权时自动回收整个会话进程树（输入/输出缓冲各上限 256 KiB，不记录终端内容）。
- 源码构建通过 `mage build` / `mage start` 自动准备 `bin/terminal-tools/`。

## 文件安全与连接校验

- **传输协议**：主机文件使用 SSH/SFTP；容器与 Pod 使用官方 Moby / client-go 非交互文件协议（需目标具备 `sh/stat/dd` 等基础工具）。
- **原子写入与目录保护**：采用「暂存 → 复核原文件 → 再次鉴权 → 原子发布」，拒绝符号链接、设备文件与 FIFO；容器/Pod 拒绝在无 sticky 位的全局可写目录（如 `0777`）中写入（返回 `409 unsafe_file_directory`）。单操作超时 120 秒，单进程并发上限 8，动作均记审计（不记文件内容）。
- **WebSocket 来源校验**：终端、日志与实时状态 WebSocket 统一校验浏览器 `Origin` 与请求 `Host` 一致；反向代理需保留真实 `Host`。
