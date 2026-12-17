#!/bin/sh
# start 使用 Compose 的成品镜像，build start 显式构建后启动。
set -eu
cd "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"

usage() {
  cat <<'EOF'
用法  ./edo.sh [control|agent] <操作>
                 使用成品镜像              从源码构建并启动
  单机           ./edo.sh start            ./edo.sh build start
  控制面         ./edo.sh control start    ./edo.sh control build start
  独立构建机     ./edo.sh agent start      ./edo.sh agent build start
  升级成品镜像   ./edo.sh upgrade          ./edo.sh control upgrade    ./edo.sh agent upgrade
  重新登记       ./edo.sh agent register

  start        使用 Compose 配置的镜像启动，缺少时拉取
  upgrade      检查网络，拉取当前角色的成品镜像并启动
  build start  先构建镜像再启动，仅限源码目录
  build        仅准备镜像，源码目录构建，发布包拉取
  restart      沿用上次的镜像来源，重启应用并重读配置
  stop         停止当前角色，保留数据和缓存
  status       查看服务状态
  logs         查看最近 100 行日志并跟随
  check        检查 Compose 配置和本机网络

独立构建机首次启动先输入控制面地址，再粘贴内网或公网令牌。验证通过后自动复用。
EOF
}

case ${1:-} in
  help|-h|--help|'') usage; exit 0 ;;
  control|agent) role=$1; shift ;;
  *) role=standalone ;;
esac
source_build=false
if [ "$#" -eq 2 ] && [ "$1" = build ] && [ "$2" = start ]; then
  source_build=true
  shift
fi
if [ "$#" -ne 1 ]; then usage >&2; exit 2; fi
action=$1
apps="api web"
build_file=deploy/compose.build.yml
if [ "$role" = agent ]; then
  apps="agent"
  build_file=deploy/compose.agent-build.yml
fi
case "$action" in
  start|upgrade|restart|check|build|status|logs|stop) ;;
  register)
    if [ "$role" != agent ]; then usage >&2; exit 2; fi
    if [ -s ./edo-agent-token ]; then
      echo '仍在使用旧令牌文件，请先停止构建机并移走 edo-agent-token，再重新登记。' >&2
      exit 1
    fi ;;
  *) usage >&2; exit 2 ;;
esac

compose() {
  operation=$1
  if [ "$role" != agent ]; then
    if [ "$role" = standalone ] && [ -f docker-compose.override.yml ]; then
      set -- -f docker-compose.override.yml "$@"
    fi
    if "$source_build"; then set -- -f "$build_file" "$@"; fi
    if [ "$role" = control ]; then set -- -f docker-compose.control.yml "$@"; fi
    set -- -f docker-compose.yml "$@"
  else
    if [ -d ./edo-agent-git ]; then set -- -f deploy/compose.agent-git.yml "$@"; fi
    if [ -s ./edo-agent-token ]; then set -- -f deploy/compose.agent-legacy.yml "$@"; fi
    if "$source_build"; then set -- -f "$build_file" "$@"; fi
    set -- -p "${COMPOSE_PROJECT_NAME:-edo-agent}" -f docker-compose.agent.yml "$@"
    if [ -f .env.agent ]; then set -- --env-file .env.agent "$@"; fi
  fi
  case "$operation" in
    check|up|run) ./edo-compose "$@" ;;
    *) docker compose "$@" ;;
  esac
}

register_agent() {
  # 登记成功会持久化令牌。先拉齐 Agent 和 DinD，避免输入后才发现镜像不可用。
  # 源码模式使用本地构建的 Agent，upgrade 已经显式拉取过 Agent。
  if "$source_build" || [ "$action" = upgrade ]; then
    compose pull --policy missing docker-builder
  else
    compose pull --policy missing agent docker-builder
  fi
  set -- register "$@"
  if [ ! -t 0 ]; then set -- -T "$@"; fi
  compose run --rm "$@"
}

if [ "$action" = build ] && [ -f Dockerfile ]; then
  source_build=true
elif [ "$action" = restart ] || [ "$action" = register ]; then
  # 以当前项目的容器为准，停止后仍可恢复上次的构建配置，不在工作目录记录状态。
  container=$(compose ps --all --quiet "${apps%% *}")
  if [ -n "$container" ]; then
    files=$(docker inspect --format '{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$container")
    case ",$files," in
      *"/$build_file,"*|*",$build_file,"*) source_build=true ;;
    esac
  fi
fi

if "$source_build"; then
  if [ ! -f Dockerfile ] || [ ! -f deploy/compose.build.yml ] || [ ! -f "$build_file" ] ||
     { [ "$role" != agent ] && [ ! -f web/Dockerfile ]; }; then
    echo '源码构建文件不完整，请在完整的 EDO 源码目录执行。发布包请使用 start。' >&2
    exit 1
  fi
fi

case "$action" in
  build|start|upgrade)
    if "$source_build"; then
      # up 自带网络检查，源码构建前先检查以免白跑。migrate 复用 api。
      if [ "$action" = start ]; then compose check; fi
      compose build $apps
    elif [ "$action" = build ] || [ "$action" = upgrade ]; then
      # 先完成检查和拉取，任一步失败都不停止当前服务。
      if [ "$action" = upgrade ]; then compose check; fi
      compose pull $apps
    fi
    if [ "$action" != build ]; then
      if [ "$role" = agent ] && [ ! -s ./edo-agent-token ]; then register_agent --if-missing; fi
      compose up -d --no-build --wait
    fi ;;
  register) register_agent ;;
  restart)
    compose check
    compose stop $apps
    compose up -d --no-build --wait ;;
  stop) compose stop ;;
  status) compose ps -a ;;
  logs) compose logs --tail=100 -f $apps ;;
  check) compose check ;;
esac
