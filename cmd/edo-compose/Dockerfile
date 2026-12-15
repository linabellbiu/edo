# 源码目录没有本机 Go 时，交叉编译宿主机工具。构建仅依赖标准库。
ARG EDO_GO_BUILD_IMAGE=docker.io/library/golang:1.26.10-alpine
FROM --platform=$BUILDPLATFORM ${EDO_GO_BUILD_IMAGE} AS build
ARG HOSTOS
ARG HOSTARCH
WORKDIR /src
COPY go.mod ./
COPY cmd/edo-compose/ ./cmd/edo-compose/
RUN --network=none CGO_ENABLED=0 GOOS="$HOSTOS" GOARCH="$HOSTARCH" \
    go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/edo-compose ./cmd/edo-compose

FROM scratch
COPY --from=build /out/edo-compose /edo-compose
