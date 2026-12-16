#!/usr/bin/env bash
# 仅在更新网络检查工具和校验发布包时编译。固定工具链及构建参数，方便跨平台逐字节校验。
set -euo pipefail
cd "$(dirname "$0")/.."
output=${1:-deploy/compose-tools}
mkdir -p "$output"
export GOTOOLCHAIN="go$(awk '$1 == "go" {print $2; exit}' go.mod)"
export GOENV=off GOWORK=off GOFLAGS= GOEXPERIMENT= CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0
for os in linux darwin; do
  for arch in amd64 arm64; do
    GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" \
      -o "$output/edo-compose-$os-$arch" ./cmd/edo-compose
  done
done
