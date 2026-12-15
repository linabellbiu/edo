#!/bin/sh
# 源码目录自动构建，发布包使用随包固定的镜像版本。
set -eu
cd "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"

usage() {
  cat <<'EOF'
用法  ./edo.sh [control|agent] start|restart|stop|build|status|logs|check
  ./edo.sh start          单机启动，包含内置构建器
  ./edo.sh control start  启动轻量控制面，不启动本地构建器
  ./edo.sh agent start    启动独立构建机，需准备 .env 和 edo-agent-token

  start    启动并应用配置，源码目录会先构建镜像
  restart  重启应用并重读配置，沿用已有镜像
  stop     停止当前角色，保留数据和缓存
  build    只构建镜像，发布包则拉取对应版本
  status   查看服务状态
  logs     查看最近 100 行日志并跟随
  check    检查 Compose 配置和本机网络
EOF
}

case ${1:-} in
  help|-h|--help|'') usage; exit 0 ;;
  control|agent) role=$1; shift ;;
  *) role=standalone ;;
esac
if [ "$#" -ne 1 ]; then usage >&2; exit 2; fi
action=$1
apps="api web"
if [ "$role" = agent ]; then apps="agent"; fi
case "$action" in
  start|restart|check)
    if [ "$role" = agent ] && [ ! -s ./edo-agent-token ]; then
      echo '请在「系统设置 → 构建设置」添加构建机，将非空令牌文件保存为 ./edo-agent-token。' >&2
      exit 1
    fi ;;
  build|status|logs|stop)
    # 仅渲染配置，不启动容器。这些操作不需要控制面地址和令牌。
    if [ "$role" = agent ]; then export EDO_AGENT_URL=unused; fi ;;
  *) usage >&2; exit 2 ;;
esac

source_build=false
if [ -f Dockerfile ] && [ -f deploy/compose.build.yml ]; then source_build=true; fi

compose() {
  operation=$1
  if [ "$role" != agent ]; then
    if [ "$role" = standalone ] && [ -f docker-compose.override.yml ]; then
      set -- -f docker-compose.override.yml "$@"
    fi
    if "$source_build"; then set -- -f deploy/compose.build.yml "$@"; fi
    if [ "$role" = control ]; then set -- -f docker-compose.control.yml "$@"; fi
    set -- -f docker-compose.yml "$@"
  else
    if [ -d ./edo-agent-git ]; then set -- -f deploy/compose.agent-git.yml "$@"; fi
    if "$source_build"; then set -- -f deploy/compose.agent-build.yml "$@"; fi
    set -- -p "${COMPOSE_PROJECT_NAME:-edo-agent}" -f docker-compose.agent.yml "$@"
    if [ -f .env.agent ]; then set -- --env-file .env.agent "$@"; fi
  fi
  case "$operation" in
    check|up) ./edo-compose "$@" ;;
    *) docker compose "$@" ;;
  esac
}

build() {
  # migrate 复用 api，避免两个构建任务并发写入同一个镜像标签。
  if "$source_build"; then compose build $apps; else compose pull $apps; fi
}

case "$action" in
  build) build ;;
  start)
    # up 自带网络检查。源码构建耗时较长，提前检查一次，避免冲突时白跑。
    if "$source_build"; then compose check; build; fi
    compose up -d --no-build --wait ;;
  restart)
    compose check
    compose stop $apps
    compose up -d --no-build --wait ;;
  stop) compose stop ;;
  status) compose ps -a ;;
  logs) compose logs --tail=100 -f $apps ;;
  check) compose check ;;
esac
