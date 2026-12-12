#!/bin/sh
# 在独立网络中运行完整注册流程，测试区域、凭据及数据库仅在本次验收期间有效。
set +x
set -eu
umask 077
root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$root"
project="edo-domains-$(openssl rand -hex 8)"
if [ -d /private/tmp ]; then
  dir=$(mktemp -d /private/tmp/edo-domains.XXXXXXXX)
else
  dir=$(mktemp -d)
fi
compose() {
  ./edo-compose --env-file /dev/null -p "$project" -f "$dir/compose.yaml" -f "$dir/dns.yaml" "$@"
}
cleanup() {
  status=$?
  trap - EXIT
  if [ -e "$dir/dns.yaml" ]; then
    compose down --volumes --timeout 5 || {
      status=$?
      printf '隔离项目 %s 未能完整关闭，请核对临时容器及网络。\n' "$project" >&2
    }
  fi
  # Docker 不可用时仍要删除本次生成的密钥和证书。
  rm -rf "$dir" || status=$?
  exit "$status"
}
trap cleanup EXIT
trap 'exit 1' INT HUP TERM
sh internal/domainproxy/apisix_docker_test.sh prepare "$dir"
openssl rand -hex 32 >"$dir/verify/pdns.key"
cat >"$dir/pdns.conf" <<CONFIG
api=yes
api-key=$(cat "$dir/verify/pdns.key")
webserver=yes
webserver-address=0.0.0.0
webserver-port=8081
webserver-allow-from=0.0.0.0/0
cache-ttl=0
negquery-cache-ttl=0
query-cache-ttl=0
zone-cache-refresh-interval=0
CONFIG
cat >"$dir/demo.conf" <<'CONFIG'
server { listen 80; location /demo { return 200 "edo-domain-upstream"; } }
CONFIG
chmod 444 "$dir/pdns.conf" "$dir/demo.conf"
cat >"$dir/dns.yaml" <<'COMPOSE'
services:
  pdns:
    networks: [edo]
    image: powerdns/pdns-auth-50:latest
    volumes:
      - ./pdns.conf:/etc/powerdns/pdns.d/edo.conf:ro
    cpus: 0.5
    mem_limit: 192m
    pids_limit: 96
    healthcheck:
      test: ["CMD", "pdns_control", "rping"]
      interval: 2s
      timeout: 3s
      retries: 24
  demo:
    networks: [edo]
    image: nginx:alpine
    volumes:
      - ./demo.conf:/etc/nginx/conf.d/default.conf:ro
    cpus: 0.5
    mem_limit: 96m
    pids_limit: 96
  verify:
    environment:
      EDO_DOMAIN_DOCKER_TEST: "1"
    command: ["/verify/test", "-test.v", "-test.run", "^TestApplicationDomainDocker$", "-test.timeout", "100s"]
COMPOSE
arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -o "$dir/verify/test" ./internal/dns
compose up -d --wait --pull never etcd apisix pdns demo
compose exec -T pdns pdnsutil zone create edo.test ns.edo.test
compose exec -T pdns pdns_control rediscover
compose run --rm --no-deps --pull never verify
