#!/bin/sh
# 在已有镜像中验收真实 APISIX。所有端口仅在本次独立网络中可见。
set +x
set -eu
umask 077
root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$root"

prepare() {
  # 外层目录由 mktemp -d 创建，只有本次容器可读各自挂载的子目录。
  mkdir "$dir/gateway" "$dir/verify"
  openssl rand -hex 32 >"$dir/verify/admin.key"
  openssl req -new -x509 -nodes -days 1 -newkey ec -pkeyopt ec_paramgen_curve:P-256 \
    -subj "/CN=apisix" -addext 'subjectAltName=DNS:apisix' \
    -keyout "$dir/gateway/tls.key" -out "$dir/verify/admin.crt" 2>/dev/null
  cp "$dir/verify/admin.crt" "$dir/gateway/tls.crt"
  cat >"$dir/gateway/config.yaml" <<CONFIG
apisix:
  enable_ipv6: false
  ssl:
    enable: true
nginx_config:
  worker_processes: 1
deployment:
  role: traditional
  role_traditional:
    config_provider: etcd
  admin:
    allow_admin: ["0.0.0.0/0"]
    https_admin: true
    admin_api_mtls:
      admin_ssl_cert: /fixture/tls.crt
      admin_ssl_cert_key: /fixture/tls.key
    admin_key:
      - name: acceptance
        key: "$(cat "$dir/verify/admin.key")"
        role: admin
  etcd:
    host: ["http://etcd:2379"]
CONFIG
  chmod 755 "$dir/gateway"
  chmod 444 "$dir/gateway/"*
  cat >"$dir/compose.yaml" <<'COMPOSE'
services:
  etcd:
    networks: [edo-builder]
    image: gcr.io/etcd-development/etcd:v3.6.8
    entrypoint: ["/usr/local/bin/etcd"]
    command: ["--data-dir=/tmp/edo-etcd", "--listen-client-urls=http://0.0.0.0:2379", "--advertise-client-urls=http://etcd:2379"]
    healthcheck:
      test: ["CMD", "/usr/local/bin/etcdctl", "endpoint", "health"]
      interval: 2s
      timeout: 2s
      retries: 15
    cpus: 1
    mem_limit: 256m
    pids_limit: 96
  apisix:
    networks: [edo, edo-builder]
    image: apache/apisix:3.19.0-ubuntu
    depends_on:
      etcd:
        condition: service_healthy
    volumes:
      - ./gateway:/fixture:ro
      - ./gateway/config.yaml:/usr/local/apisix/conf/config.yaml:ro
    cpus: 1
    mem_limit: 512m
    pids_limit: 96
  verify:
    networks: [edo]
    image: alpine:3.22
    environment:
      EDO_APISIX_DOCKER_TEST: "1"
      SSL_CERT_FILE: /verify/admin.crt
    volumes:
      - ./verify:/verify:ro
    command: ["/verify/test", "-test.v", "-test.run", "^TestAPISIXDocker$", "-test.timeout", "100s"]
    cpus: 1
    mem_limit: 256m
    pids_limit: 96
networks:
  edo:
    internal: true
  edo-builder:
    internal: true
COMPOSE
}

# 供其他隔离联调复用，只接受预先创建的空临时目录。
if [ "$#" -eq 2 ] && [ "$1" = prepare ]; then
  dir=$2
  [ -d "$dir" ] && [ -z "$(ls -A "$dir")" ] || exit 2
  prepare
  exit
fi
[ "$#" -eq 0 ] || exit 2
project="edo-apisix-$(openssl rand -hex 8)"
if [ -d /private/tmp ]; then
  dir=$(mktemp -d /private/tmp/edo-apisix.XXXXXXXX)
else
  dir=$(mktemp -d)
fi
compose() {
  ./edo-compose --env-file /dev/null -p "$project" -f "$dir/compose.yaml" "$@"
}
cleanup() {
  status=$?
  trap - EXIT
  if [ -e "$dir/compose.yaml" ]; then
    compose down --timeout 5 || {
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
prepare
arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -o "$dir/verify/test" ./internal/domainproxy
compose up -d --pull never etcd apisix
compose run --rm --no-deps --pull never verify
