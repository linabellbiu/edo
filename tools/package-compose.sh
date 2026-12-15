#!/usr/bin/env bash
# 只打包运行所需的公开文件，不带工作目录中的部署配置或业务数据。
set -euo pipefail
version=${1:?请指定发布标签}
output=${2:?请指定输出目录}
if [[ ! "$version" =~ ^v[0-9][a-zA-Z0-9_.-]{0,122}$ ]]; then
  echo "无效的发布标签" >&2
  exit 1
fi

name="edo-compose-$version"
temp=$(mktemp -d)
trap 'rm -rf "$temp"' EXIT
target="$temp/$name"
mkdir -p "$target/deploy" "$target/bin" "$output"
cp docker-compose.yml docker-compose.control.yml docker-compose.volumes.yml edo-compose edo.sh .env.example LICENSE "$target/"
cp deploy/compose.agent-git.yml deploy/compose-init.sh deploy/compose-runtime.env "$target/deploy/"
# 网络检查必须在宿主机读取路由，部署端无需安装编译器。
for os in linux darwin; do
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags="-s -w" \
      -o "$target/bin/edo-compose-$os-$arch" ./cmd/edo-compose
  done
done
awk -v version="$version" '
  { gsub(/:api-latest$/, ":api-" version); gsub(/:web-latest$/, ":web-" version); print }
' docker-compose.yml > "$target/docker-compose.yml"
awk -v version="$version" '{ gsub(/:api-latest$/, ":api-" version); print }' docker-compose.agent.yml > "$target/docker-compose.agent.yml"
cp docs/build-agents.md "$target/"
tar -czf "$output/$name.tar.gz" -C "$temp" "$name"
