# Compose 正文来自本次冻结配置；按其中的镜像引用执行，不读取主机其他 Compose 文件。
set -eu
umask 077
exec 3>&1
printf '执行目录：%s\n' "$(pwd -P)" >&3
: "${EDO_DEPLOYMENT_ID:?缺少部署记录}"
: "${EDO_DEPLOYMENT_TARGET_ID:?缺少部署目标}"
case "$EDO_DEPLOYMENT_ID:$EDO_DEPLOYMENT_TARGET_ID" in *[!a-zA-Z0-9:-]*) echo '部署标识无效' >&2; exit 1;; esac
project_name=__EDO_PROJECT_NAME__
for dir in .edo .edo/compose ".edo/compose/$project_name"; do
 [ ! -L "$dir" ] || { echo '部署状态目录不能是符号链接' >&2; exit 1; }
 mkdir -p "$dir"
done
state=".edo/compose/$project_name"
__EDO_PROJECT_LOCK__
release="$state/$EDO_DEPLOYMENT_ID"
mkdir "$release"
log="$release/compose.log"
current="$state/current.yml"
[ ! -L "$current" ] || { echo 'Compose 状态文件不能是符号链接' >&2; exit 1; }
# 仅记录受控命令的参数，不能使用 set -x 输出配置正文或凭据。
trace_command() {
 printf '\033[36m执行命令：' >&3
 for argument do
  quoted=$(printf '%s' "$argument" | sed "s/'/'\"'\"'/g")
  printf " '%s'" "$quoted" >&3
 done
 printf '\033[0m\n' >&3
}
run_command() { trace_command "$@"; "$@"; }
docker_command() { run_command __EDO_DOCKER__ "$@"; }
dc() { file=$1; shift; docker_command compose __EDO_COMPOSE_ARGS__ --file "$file" "$@"; }
expected_image() { case "$1" in __EDO_EXPECTED_IMAGES__ *) return 1;; esac; }
show_error_details() {
 printf '%s\n' '--- Compose 执行错误详情 ---' >&2
 if [ -f "$log" ] && [ ! -L "$log" ] && [ -s "$log" ]; then
  edo_log_size=$(wc -c <"$log") || return 0
  if [ "$edo_log_size" -gt 65536 ]; then
   printf '%s\n' '日志较长，仅显示最后 64 KiB 内的最近 80 行，忽略不完整首行。' >&2
   tail -c 65536 "$log" | sed '1d' | tail -n 80 >&2 || true
  else
   tail -n 80 "$log" >&2 || true
  fi
 else
  printf '%s\n' '未取得主机端错误详情。' >&2
 fi
 printf '\n%s\n' '--- Compose 错误详情结束 ---' >&2
 return 0
}
error() { edo_command_exit=$?; printf '%s（退出码 %s）\n' "$1" "$edo_command_exit" >&2; show_error_details; exit 1; }
# 部分主机按父进程缓存 sudo 验证结果。Docker 始终由当前 shell 调用，只有读取结果时才使用命令替换。
edo_result_file=$(mktemp "$release/.docker-result-XXXXXXXX" 2>>"$log") || error '无法创建 Docker 结果文件'
trap 'rm -f "$edo_result_file"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
capture_docker() {
 "$@" >"$edo_result_file" 2>>"$log" || return $?
 edo_result=$(cat "$edo_result_file" 2>>"$log") || return $?
 : >"$edo_result_file"
}
__EDO_WRITE_ENV_FILES__
__EDO_WRITE_COMPOSE__
printf '生成 Compose 文件：%s\n' "$release/compose.yml" >&3
dc "$release/compose.yml" config --quiet >>"$log" 2>&1 || error 'EDO Compose 配置或变量校验失败'
printf 'services:\n' >"$release/old-images.yml"
: >"$release/old-restarts"
: >"$release/old-services"
existing=false
for service in __EDO_SERVICES__; do
 capture_docker dc "$release/compose.yml" ps --all --quiet "$service" || error '无法读取原服务实例'
 ids=$edo_result
 if [ -z "$ids" ]; then
  [ __EDO_ADOPT_EXISTING__ != true ] || error '所选服务不存在，已停止接管已有项目'
  continue
 fi
 existing=true
 previous=''
 replicas=0
 reference=''
 config_hash=''
 for id in $ids; do
  capture_docker docker_command inspect --format '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$id" || error '无法核对原 Compose 工作目录'
  original_directory=$edo_result
  case "$original_directory" in /*) ;; *) error '原 Compose 工作目录无效';; esac
  original_path=$(CDPATH= cd "$original_directory" && pwd -P) || error '原 Compose 工作目录不可访问'
  [ "$original_path" = "$(pwd -P)" ] || error '原 Compose 工作目录与所选目录不一致'
  capture_docker docker_command inspect --format '{{.Image}}' "$id" || error '无法记录原镜像'
  image=$edo_result
  printf '%s' "$image" | grep -Eq '^sha256:[a-f0-9]{64}$' || error '原镜像身份无效'
  [ -z "$previous" ] || [ "$image" = "$previous" ] || error '同一服务存在不同版本，请先核对基线'
  if [ -f "$current" ]; then
   capture_docker docker_command inspect --format '{{.Config.Image}} {{index .Config.Labels "com.docker.compose.config-hash"}}' "$id" || error '无法核对原服务配置'
   if [ "$replicas" = 0 ]; then
    reference=${edo_result%% *}
    config_hash=${edo_result#* }
    case "$reference" in -*|*[[:space:]]*) reference=''; config_hash='';; esac
    case "$config_hash" in *[!a-f0-9]*) config_hash='';; esac
   elif [ "$edo_result" != "$reference $config_hash" ]; then
    config_hash=''
   fi
  fi
  replicas=$((replicas+1))
  previous=$image
  capture_docker docker_command inspect --format '{{.RestartCount}}' "$id" || error '无法读取原服务运行状态'
  restarts=$edo_result
  printf '%s %s\n' "$id" "$restarts" >>"$release/old-restarts"
 done
 printf '  "%s":\n    image: "%s"\n' "$service" "$previous" >>"$release/old-images.yml"
 printf '%s %s %s %s %s\n' "$service" "$replicas" "$previous" "$reference" "$config_hash" >>"$release/old-services"
done
if [ -f "$current" ]; then
 if [ "$existing" = true ]; then
  cp "$current" "$release/original.yml"
  dc "$current" --file "$release/old-images.yml" config --no-interpolate --no-env-resolution --no-path-resolution --format json >"$release/previous.yml" 2>>"$log" || error '无法记录上一镜像配置'
  printf '%s\n' '回滚配置已记录原容器的实际镜像 ID。' >&3
 else
  cp "$current" "$release/previous.yml"
 fi
elif [ "$existing" = true ]; then
 dc "$release/compose.yml" --file "$release/old-images.yml" config --no-interpolate --no-env-resolution --no-path-resolution --format json >"$release/previous.yml" 2>>"$log" || error '无法记录上一镜像配置'
fi
echo '正在准备本次 Compose 镜像'
dc "$release/compose.yml" pull --policy missing --include-deps __EDO_UP_SERVICES__ >>"$log" 2>&1 || error '镜像拉取失败，请检查镜像及主机网络'
cp "$release/compose.yml" "$current"
# 原引用仍对应旧镜像，且当前插值结果与现场配置一致时，保留原始文件和未变化的服务。
# 标签已移动或首次接管时，只能使用发布前记录的镜像 ID。
original_matches() {
 [ -f "$release/original.yml" ] || return 1
 while read -r service replicas image reference config_hash; do
  [ -n "$reference" ] && [ -n "$config_hash" ] || return 1
  capture_docker dc "$release/original.yml" config --hash "$service" || return 1
  [ "${edo_result#* }" = "$config_hash" ] || return 1
  capture_docker docker_command image inspect --format '{{.Id}}' "$reference" || return 1
  [ "$edo_result" = "$image" ] || return 1
 done <"$release/old-services"
}
# 端口冲突后再次启动旧容器时，Docker 可能报告健康但没有恢复端口映射。
# 对实际运行的容器逐个核对发布端口，跳过不使用端口映射的网络模式。
inspect_image_and_ports() {
 capture_docker docker_command inspect --format '{{.Image}}{{if and .State.Running (ne .HostConfig.NetworkMode "host") (ne .HostConfig.NetworkMode "none")}}{{range $port, $bindings := .HostConfig.PortBindings}}{{if and $bindings (not (index $.NetworkSettings.Ports $port))}} missing{{end}}{{end}}{{end}}' "$1"
}
restore_previous() {
 cp "$1" "$current" || return 1
 shift
 while read -r service replicas image reference config_hash; do
  set -- "$@" --scale "$service=$replicas"
 done <"$release/old-services"
 dc "$current" up -d --no-build --pull never --wait --wait-timeout __EDO_TIMEOUT__ "$@" __EDO_UP_SERVICES__ >>"$log" 2>&1 || return 1
 while read -r service replicas image reference config_hash; do
  capture_docker dc "$current" ps --all --quiet "$service" || return 1
  restored_count=0
  for id in $edo_result; do
   inspect_image_and_ports "$id" || return 1
   [ "$edo_result" = "$image" ] || return 1
   restored_count=$((restored_count+1))
  done
  [ "$restored_count" = "$replicas" ] || return 1
 done <"$release/old-services"
}
rollback() {
 edo_command_exit=$?
 printf '%s（退出码 %s）\n' "${1:-Compose 部署或验收失败}" "$edo_command_exit" >&2
 show_error_details
 if [ -f "$release/previous.yml" ]; then
  restore_file="$release/previous.yml"
  if original_matches; then restore_file="$release/original.yml"; fi
  printf '恢复上一 Compose 配置：%s\n' "$restore_file" >&3
  if restore_previous "$restore_file"; then
   echo '本次发布失败，已恢复上一镜像配置' >&2
  else
   echo '本次发布失败，恢复上一镜像也失败，请检查现场' >&2
   show_error_details
  fi
 else
  echo '本次发布失败；没有上一版本，已保留现场' >&2
 fi
 exit 1
}
printf '使用 Compose 文件：%s\n' "$current" >&3
echo '开始启动 Compose 服务'
dc "$current" up -d --no-build --pull never --wait --wait-timeout __EDO_TIMEOUT__ __EDO_UP_SERVICES__ >>"$log" 2>&1 || rollback 'Compose 启动失败'
for service in __EDO_SERVICES__; do
 expected=$(expected_image "$service") || expected=''
 expected_id=''
 if [ -n "$expected" ]; then
  capture_docker docker_command image inspect --format '{{.Id}}' "$expected" || rollback '读取目标镜像失败'
  expected_id=$edo_result
 fi
 for attempt in 1 2; do
  capture_docker dc "$current" ps --all --quiet "$service" || rollback '读取部署后服务实例失败'
  ids=$edo_result
  [ -n "$ids" ] || rollback '部署后未找到服务实例'
  missing_ports=false
  count=0
  for id in $ids; do
   count=$((count+1))
   inspect_image_and_ports "$id" || rollback '读取部署后容器镜像和端口失败'
   actual=${edo_result%% *}
   [ -z "$expected_id" ] || [ "$actual" = "$expected_id" ] || rollback '部署后容器镜像与目标镜像不一致'
   if [ "$actual" != "$edo_result" ]; then
    printf '服务 %s 的容器 %s 缺少端口映射\n' "$service" "$id" >>"$log"
    [ "$attempt" = 1 ] && awk -v id="$id" '$1==id {found=1} END {exit !found}' "$release/old-restarts" || rollback '容器端口映射未生效'
    missing_ports=true
   fi
  done
  [ "$missing_ports" = true ] || break
  printf '服务 %s 复用了端口未绑定的容器，正在单独重建该服务\n' "$service" >&3
  dc "$current" up -d --no-deps --no-build --pull never --force-recreate --scale "$service=$count" --wait --wait-timeout __EDO_TIMEOUT__ "$service" >>"$log" 2>&1 || rollback '重建端口映射异常的服务失败'
 done
 for id in $ids; do
  capture_docker docker_command inspect --format '{{.RestartCount}}' "$id" || rollback '读取部署后容器重启次数失败'
  restarts=$edo_result
  previous_restarts=$(awk -v id="$id" '$1 == id {print $2}' "$release/old-restarts")
  [ "$restarts" = "${previous_restarts:-0}" ] || rollback '部署后容器发生异常重启'
  printf '%s %s\n' "$id" "$restarts" >>"$release/verified-instances"
 done
done
sleep 2
while read -r id previous_restarts; do
 capture_docker docker_command inspect --format '{{.RestartCount}}' "$id" || rollback '读取验收时容器重启次数失败'
 restarts=$edo_result
 [ "$restarts" = "$previous_restarts" ] || rollback '验收期间容器发生异常重启'
 capture_docker docker_command inspect --format '{{.State.Status}} {{.State.ExitCode}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$id" || rollback '读取容器运行状态失败'
 status=$edo_result
 case "$status" in 'running 0 '| 'running 0 healthy' | 'exited 0 ') ;; *) rollback '容器运行状态或健康检查未通过';; esac
done <"$release/verified-instances"
__EDO_HEALTH_CHECK__ >>"$log" 2>&1 || rollback '健康检查地址访问失败'
printf '%s\n' "$EDO_COMMIT_SHA" >"$release/commit"
echo 'Compose 部署与镜像验收完成'
