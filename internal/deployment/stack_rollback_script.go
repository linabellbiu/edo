package deployment

import (
	"fmt"
	"strings"

	"github.com/google/uuid"

	"edo/internal/composeconfig"
	"edo/internal/dockerengine"
)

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
	var script strings.Builder
	fmt.Fprintf(&script, `set -eu
umask 077
unset COMPOSE_REMOVE_ORPHANS COMPOSE_PROFILES COMPOSE_ENV_FILES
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
 [ -f "$1" ] && [ ! -L "$1" ] || return 1
 value=$(sha256sum "$1") || return 1
 [ "${value%%%% *}" = "$2" ]
}
file_hash "$current" %s || exit 22
file_hash "$source_dir/compose.yml" %s || exit 22
file_hash "$prior" %s || exit 22
docker_command() { %s "$@"; }
dc() {
 compose_file=$1
 shift
 docker_command compose --ansi never --env-file /dev/null --project-name "$project" --project-directory "$directory" --file "$compose_file" "$@"
}
dc "$current" config --quiet >/dev/null 2>&1 || exit 25
dc "$prior" config --quiet >/dev/null 2>&1 || exit 25
`, quote(plan.Project), quote(plan.Directory), plan.SourceID, plan.PreviousID, attemptID, lock, quote(plan.CurrentFileHash), quote(plan.CurrentFileHash), quote(plan.TargetFileHash), docker)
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
		fmt.Fprintf(&script, `ids=$(dc "$current" ps --all --quiet %s 2>/dev/null) || exit 24
[ "$(printf '%%s\n' "$ids" | LC_ALL=C sort)" = %s ] || exit 24
hash=$(dc "$current" config --hash %s 2>/dev/null) || exit 25
[ "${hash#* }" = %s ] || exit 26
[ "$(docker_command image inspect --format '{{.Id}}' %s)" = %s ] || exit 27
[ "$(docker_command image inspect --format '{{.Id}}' %s)" = %s ] || exit 27
for id in $ids; do
 [ "$(docker_command inspect --format '{{.Image}} {{.State.Running}} {{index .Config.Labels "com.docker.compose.config-hash"}}' "$id")" = %s ] || exit 28
done
`, service, quote(strings.Join(change.Containers, "\n")), service, quote(change.ConfigHash), quote(change.Current), quote(change.CurrentID), quote(change.Target), quote(change.TargetID), quote(change.CurrentID+" true "+change.ConfigHash))
		if change.Current == change.Target {
			continue
		}
		services = append(services, service)
		scales = append(scales, "--scale "+quote(fmt.Sprintf("%s=%d", change.Service, change.Replicas)))
		fmt.Fprintf(&targetChecks, " verify_service \"$1\" %s %d %s %s || return 1\n", service, change.Replicas, quote(change.TargetID), quote(change.Target))
		fmt.Fprintf(&sourceChecks, " verify_service \"$1\" %s %d %s %s || return 1\n", service, change.Replicas, quote(change.CurrentID), quote(change.Current))
	}
	if len(services) == 0 {
		return "", ErrRollbackTargetChanged
	}
	fmt.Fprintf(&script, `mkdir "$release" || exit 29
cp "$prior" "$release/compose.yml"
file_hash "$release/compose.yml" %s || exit 22
verify_service() {
 verified_hash=$(dc "$1" config --hash "$2" 2>/dev/null) || return 1
 verified_hash=${verified_hash#* }
 [ -n "$verified_hash" ] || return 1
 verified_ids=$(dc "$1" ps --all --quiet "$2" 2>/dev/null) || return 1
 verified_count=0
 for item in $verified_ids; do
  [ "$(docker_command inspect --format '{{.Config.Image}} {{index .Config.Labels "com.docker.compose.config-hash"}}' "$item")" = "$5 $verified_hash" ] || return 1
  actual=$(docker_command inspect --format '{{.Image}} {{.State.Running}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$item") || return 1
  case "$actual" in "$4 true healthy"|"$4 true none") ;; *) return 1;; esac
  verified_count=$((verified_count+1))
 done
 [ "$verified_count" = "$3" ]
}
apply() {
 dc "$1" up --detach --no-build --no-deps --pull never --wait --wait-timeout %d %s %s >/dev/null 2>&1 || return 1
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
