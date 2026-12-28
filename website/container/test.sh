#!/usr/bin/env bash
# 在官网目录之外运行检查，避免将测试文件打入镜像。
set -euo pipefail
cd "$(dirname "$0")/.."
image="edo-website-test:${GITHUB_RUN_ID:-local}-$$"
tmp=$(mktemp -d)
cleanup() {
  if [[ -n "${container:-}" ]]; then docker rm -f "$container" >/dev/null; fi
  docker image rm "$image" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

docker build -f container/Dockerfile -t "$image" .
container=$(docker run -d --read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges \
  -p 127.0.0.1::8080 "$image")
url="http://$(docker port "$container" 8080/tcp)"
# 端口映射可能早于 Nginx 就绪，首次连接被重置时也需要重试。
if ! curl --noproxy '*' --retry 5 --retry-all-errors --retry-delay 1 --max-time 5 -fsS "$url/" -o "$tmp/index.html"; then
  docker logs "$container"
  exit 1
fi
cmp index.html "$tmp/index.html"
for file in robots.txt sitemap.xml llms.txt styles.css main.js assets/* guides/*.css guides/*/index.html; do
  mkdir -p "$tmp/$(dirname "$file")"
  curl --noproxy '*' -fsS "$url/${file%index.html}" -o "$tmp/$file"
  cmp "$file" "$tmp/$file"
done
for file in index.html guides/*/index.html; do
  result=$(curl --noproxy '*' -fsS -o /dev/null -w '%{http_code} %{redirect_url}' "$url/$file?src=test")
  [[ "$result" == "301 https://www.easydevops.cn/${file%index.html}?src=test" ]]
done
for dir in guides/*/; do
  result=$(curl --noproxy '*' -fsS -o /dev/null -w '%{http_code} %{redirect_url}' "$url/${dir%/}")
  [[ "$result" == "301 $url/$dir" ]]
done
for path in artifact-promotion artifact-promotion/ artifact-promotion/index.html; do
  result=$(curl --noproxy '*' -fsS -o /dev/null -w '%{http_code} %{redirect_url}' "$url/guides/$path?src=test")
  [[ "$result" == "301 $url/guides/compose-rollback/?src=test" ]]
done
grep -Fq 'rel="canonical" href="https://www.easydevops.cn/"' "$tmp/index.html"
for path in missing guides/missing/ _headers container/Dockerfile; do
  status=$(curl --noproxy '*' -sS -o "$tmp/missing" -w '%{http_code}' "$url/$path")
  [[ "$status" == 404 ]]
  cmp 404.html "$tmp/missing"
done
echo '官网容器首页、指南、静态资源、规范网址和 404 校验通过'
