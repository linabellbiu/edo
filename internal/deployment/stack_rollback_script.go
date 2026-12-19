package deployment

import (
	"fmt"
	"strings"

	"github.com/google/uuid"

	"edo/internal/composeconfig"
	"edo/internal/configfile"
	"edo/internal/dockerengine"
)

// 仅在已核验并锁定的项目目录中捕获输出。Docker 必须由主 shell 直接调用，
// 否则命令替换或管道创建的子 shell 可能无法使用原 SSH 会话的 sudo 验证。
const composeCaptureScript = `edo_capture_root=$(pwd -P) || exit 21
edo_capture_file=$(mktemp "$edo_capture_root/$state/.edo-capture-XXXXXXXX") || exit 21
trap 'rm -f -- "$edo_capture_file"' EXIT
capture_docker() {
 [ -f "$edo_capture_file" ] && [ ! -L "$edo_capture_file" ] || return 1
 "$@" >"$edo_capture_file" || return 1
 edo_output=$(cat "$edo_capture_file") || return 1
}
`

// 只使用受管目录中已核实的两份 Compose 文件。生成固定操作，不重放历史部署脚本。
func stackRollbackScript(plan *stackRollbackPlan, attemptID string) (string, error) {
	if plan == nil || uuid.Validate(attemptID) != nil || uuid.Validate(plan.SourceID) != nil || uuid.Validate(plan.PreviousID) != nil ||
		!composeconfig.ValidProjectName(plan.Project) || !validStackHash(plan.CurrentFileHash) || !validStackHash(plan.TargetFileHash) ||
		plan.Timeout < 60 || plan.Timeout > 3600 || len(plan.Services) == 0 || len(plan.Services) > 64 {
		return "", ErrRollbackTargetChanged
	}
	lock, err := composeconfig.ProjectLockScript(0, 23)
	if err != nil {
		return "", err
	}
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }
	docker := "docker"
	if plan.UseSudo {
		docker = "sudo -n docker"
	}
	var envArgs, fileChecks strings.Builder
	if len(plan.Files) == 0 {
		envArgs.WriteString(" --env-file /dev/null")
	}
	for _, file := range plan.Files {
		if !configfile.ValidPath(file.Path) || !validStackHash(file.Hash) {
			return "", ErrRollbackTargetChanged
		}
		fmt.Fprintf(&envArgs, " --env-file %s", quote(file.Path))
		fmt.Fprintf(&fileChecks, " file_hash %s %s || return 1\n", quote(file.Path), quote(file.Hash))
	}
	var script strings.Builder
	fmt.Fprintf(&script, `set -eu
umask 077
unset COMPOSE_PROFILES COMPOSE_ENV_FILES
export COMPOSE_REMOVE_ORPHANS=0
project=%s
directory=%s
[ "$(pwd -P)" = "$directory" ] || exit 20
state=".edo/compose/$project"
source_dir="$state/%s"
prior_dir="$state/%s"
release="$state/%s"
for dir in .edo .edo/compose "$state" "$source_dir" "$prior_dir"; do
 [ -d "$dir" ] && [ ! -L "$dir" ] || exit 21
done
%s
current="$state/current.yml"
prior="$prior_dir/compose.yml"
file_hash() {
 hash_path=$1
 while [ "${hash_path%%/*}" != "$hash_path" ]; do
  hash_path=${hash_path%%/*}
  [ -d "$hash_path" ] && [ ! -L "$hash_path" ] || return 1
 done
 [ -f "$1" ] && [ ! -L "$1" ] || return 1
 value=$(sha256sum "$1") || return 1
 [ "${value%%%% *}" = "$2" ]
}
file_hash "$current" %s || exit 22
file_hash "$source_dir/compose.yml" %s || exit 22
file_hash "$prior" %s || exit 22
check_env_files() {
%s :
}
check_env_files || exit 22
docker_command() { %s "$@"; }
dc() {
 compose_file=$1
 shift
 docker_command compose --ansi never%s --project-name "$project" --project-directory "$directory" --file "$compose_file" "$@"
}
dc "$current" config --quiet >/dev/null 2>&1 || exit 25
dc "$prior" config --quiet >/dev/null 2>&1 || exit 25
`, quote(plan.Project), quote(plan.Directory), plan.SourceID, plan.PreviousID, attemptID, lock, quote(plan.CurrentFileHash), quote(plan.CurrentFileHash), quote(plan.TargetFileHash), fileChecks.String(), docker, envArgs.String())
	script.WriteString(composeCaptureScript)
	var services, scales []string
	var targetChecks, sourceChecks strings.Builder
	for _, change := range plan.Services {
		if change.Service == "" || !validStackHash(change.ConfigHash) || !dockerengine.IsValidImageID(change.CurrentID) || !dockerengine.IsValidImageID(change.TargetID) ||
			len(change.Containers) < 1 || len(change.Containers) != change.Replicas || strings.HasPrefix(change.Service, "-") {
			return "", ErrRollbackTargetChanged
		}
		for _, id := range change.Containers {
			if !validStackHash(id) {
				return "", ErrRollbackTargetChanged
			}
		}
		service := quote(change.Service)
		if change.TargetConfigHash != "" {
			if !validStackHash(change.TargetConfigHash) {
				return "", ErrRollbackTargetChanged
			}
			fmt.Fprintf(&script, "capture_docker dc \"$prior\" config --hash %s 2>/dev/null || exit 25\n[ \"${edo_output#* }\" = %s ] || exit 26\n", service, quote(change.TargetConfigHash))
		} else if len(plan.Files)+len(plan.Bindings) > 0 {
			return "", ErrRollbackTargetChanged
		}
		fmt.Fprintf(&script, `capture_docker dc "$current" ps --all --quiet %s 2>/dev/null || exit 24
ids=$edo_output
[ "$(printf '%%s\n' "$ids" | LC_ALL=C sort)" = %s ] || exit 24
capture_docker dc "$current" config --hash %s 2>/dev/null || exit 25
[ "${edo_output#* }" = %s ] || exit 26
capture_docker docker_command image inspect --format '{{.Id}}' %s && [ "$edo_output" = %s ] || exit 27
capture_docker docker_command image inspect --format '{{.Id}}' %s && [ "$edo_output" = %s ] || exit 27
for id in $ids; do
 capture_docker docker_command inspect --format '{{.Image}} {{.State.Running}} {{index .Config.Labels "com.docker.compose.config-hash"}}' "$id" && [ "$edo_output" = %s ] || exit 28
done
`, service, quote(strings.Join(change.Containers, "\n")), service, quote(change.ConfigHash), quote(change.Current), quote(change.CurrentID), quote(change.Target), quote(change.TargetID), quote(change.CurrentID+" true "+change.ConfigHash))
		if change.Current == change.Target {
			continue
		}
		services = append(services, service)
		scales = append(scales, "--scale "+quote(fmt.Sprintf("%s=%d", change.Service, change.Replicas)))
		fmt.Fprintf(&targetChecks, " verify_service \"$1\" %s %d %s %s %s || return 1\n", service, change.Replicas, quote(change.TargetID), quote(change.Target), quote(change.TargetConfigHash))
		fmt.Fprintf(&sourceChecks, " verify_service \"$1\" %s %d %s %s %s || return 1\n", service, change.Replicas, quote(change.CurrentID), quote(change.Current), quote(change.ConfigHash))
	}
	if len(services) == 0 {
		return "", ErrRollbackTargetChanged
	}
	fmt.Fprintf(&script, `mkdir "$release" || exit 29
cp "$prior" "$release/compose.yml"
file_hash "$release/compose.yml" %s || exit 22
verify_service() {
 capture_docker dc "$1" config --hash "$2" 2>/dev/null || return 1
 verified_hash=${edo_output#* }
 [ -n "$verified_hash" ] || return 1
 [ -z "$6" ] || [ "$verified_hash" = "$6" ] || return 1
 capture_docker dc "$1" ps --all --quiet "$2" 2>/dev/null || return 1
 verified_ids=$edo_output
 verified_count=0
 for item in $verified_ids; do
  capture_docker docker_command inspect --format '{{.Config.Image}} {{index .Config.Labels "com.docker.compose.config-hash"}}' "$item" && [ "$edo_output" = "$5 $verified_hash" ] || return 1
  capture_docker docker_command inspect --format '{{.Image}} {{.State.Running}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$item" || return 1
  case "$edo_output" in "$4 true healthy"|"$4 true none") ;; *) return 1;; esac
  verified_count=$((verified_count+1))
 done
 [ "$verified_count" = "$3" ]
}
apply() {
 check_env_files || return 1
 dc "$1" up --detach --no-build --no-deps --pull never --wait --wait-timeout %d %s %s >/dev/null 2>&1 || return 1
 check_env_files || return 1
 if [ "$2" = target ]; then
%s
 else
%s
 fi
}
if apply "$release/compose.yml" target && cp "$release/compose.yml" "$release/accepted.yml" && file_hash "$release/accepted.yml" %s && file_hash "$current" %s && mv "$release/accepted.yml" "$current"; then
 exit 0
fi
file_hash "$current" %s || exit 72
apply "$current" original || exit 72
exit 71
`, quote(plan.TargetFileHash), (plan.Timeout-20)/2, strings.Join(scales, " "), strings.Join(services, " "), targetChecks.String(), sourceChecks.String(), quote(plan.TargetFileHash), quote(plan.CurrentFileHash), quote(plan.CurrentFileHash))
	return script.String(), nil
}
