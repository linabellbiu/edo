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
mkdir -p "$target/deploy" "$output"
cp docker-compose.yml docker-compose.control.yml docker-compose.volumes.yml edo-compose edo.sh .env.example LICENSE "$target/"
cp deploy/compose.agent-git.yml deploy/compose.agent-legacy.yml deploy/compose-init.sh deploy/compose-runtime.env "$target/deploy/"
# 发布包从源码重建，同时验证 Git 安装使用的每个工具与本次构建一致。
bash tools/build-compose-tools.sh "$target/deploy/compose-tools"
for binary in "$target"/deploy/compose-tools/*; do
  bundled="deploy/compose-tools/${binary##*/}"
  if [[ ! -x "$bundled" ]] || ! cmp -s "$binary" "$bundled"; then
    echo "$bundled 与源码不一致，请执行 bash tools/build-compose-tools.sh 并提交更新。" >&2
    exit 1
  fi
done
awk -v version="$version" '
  { gsub(/:api-latest$/, ":api-" version); gsub(/:web-latest$/, ":web-" version); print }
' docker-compose.yml > "$target/docker-compose.yml"
awk -v version="$version" '{ gsub(/:api-latest$/, ":api-" version); print }' docker-compose.agent.yml > "$target/docker-compose.agent.yml"
cp docs/build-agents.md "$target/"
tar -czf "$output/$name.tar.gz" -C "$temp" "$name"
