# 构建镜像可由 Compose 传入用户指定的同步源；直接 docker build 保留官方默认值。
ARG EDO_DOCKER_CLI_IMAGE=docker:29.8.2-cli
ARG EDO_GO_BUILD_IMAGE=golang:1.26.10-bookworm
ARG EDO_API_BASE_IMAGE=alpine:3.22
FROM ${EDO_DOCKER_CLI_IMAGE} AS docker-cli

# 多架构发布在构建机上交叉编译，运行层仍使用目标平台的 CLI 和基础镜像。
FROM --platform=$BUILDPLATFORM ${EDO_GO_BUILD_IMAGE} AS go-source
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
WORKDIR /src
# Buildx 负责与 Docker-in-Docker 中的 BuildKit 建立双向 session；仅调用 HTTP build API 无法传输上下文和认证。
COPY --from=docker-cli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=docker-cli /usr/local/libexec/docker/cli-plugins/docker-buildx /usr/local/libexec/docker/cli-plugins/docker-buildx
COPY --from=docker-cli /usr/local/libexec/docker/cli-plugins/docker-compose /usr/local/libexec/docker/cli-plugins/docker-compose
COPY go.mod go.sum ./
# Go 模块代理的暂态断连只在镜像构建阶段有限重试，避免一次 EOF 让整条流水线直接失败。
RUN set -eu; \
    attempt=1; \
    until go mod download; do \
      if [ "$attempt" -ge 3 ]; then \
        exit 1; \
      fi; \
      wait_seconds=$((attempt * 2)); \
      echo "Go 模块下载失败，${wait_seconds} 秒后进行第 $((attempt + 1)) 次尝试" >&2; \
      sleep "$wait_seconds"; \
      attempt=$((attempt + 1)); \
    done
# 只复制后端编译所需源码，前端或文档变化不使 Go 编译层失效。
COPY cmd/ ./cmd/
COPY internal/ ./internal/

# 开发 Compose 只构建 Go，不等待生产 Web 打包。
FROM go-source AS go-builder
ARG EDO_VERSION=dev
ARG TARGETOS
ARG TARGETARCH
# 关闭未使用的 Gin msgpack 编解码并合并编译层，减小后端二进制与中间层体积。
RUN set -eu; \
    CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -trimpath -tags=nomsgpack -buildvcs=false -ldflags="-s -w -X main.version=${EDO_VERSION}" -o /out/edo ./cmd/edo; \
    for arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false -ldflags="-s -w" \
        -o "/out/terminal-tools/linux-$arch/edo-terminal-session" ./cmd/edo-terminal-session; \
    done

# 源码构建与发布包使用相同的目录布局。发布时 Buildx 用同名上下文提供已编译的文件。
FROM scratch AS api-binaries
ARG TARGETARCH
COPY --from=go-builder /out/edo /out/${TARGETARCH}/edo
COPY --from=go-builder /out/terminal-tools /out/terminal-tools

# API 镜像只编译 Go；生产与开发 Web 均由 web/Dockerfile 独立构建。
FROM ${EDO_API_BASE_IMAGE} AS api-runtime
ARG EDO_ALPINE_MIRROR=https://dl-cdn.alpinelinux.org
COPY --from=docker-cli /usr/local/bin/docker /usr/local/bin/docker
COPY --from=docker-cli /usr/local/libexec/docker/cli-plugins/docker-buildx /usr/local/libexec/docker/cli-plugins/docker-buildx
COPY --from=docker-cli /usr/local/libexec/docker/cli-plugins/docker-compose /usr/local/libexec/docker/cli-plugins/docker-compose
# 提供内置健康检查的统一命令入口，保留 /app/edo 供启动脚本使用。
RUN sed -i "s|https://dl-cdn.alpinelinux.org|${EDO_ALPINE_MIRROR}|g" /etc/apk/repositories \
    && apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 -S edo \
    && adduser -u 10001 -S -G edo -H -h /app -s /sbin/nologin edo \
    && mkdir -p /app/data /app/agent-auth \
    && ln -s /app/edo /usr/local/bin/edo \
    && chmod 700 /app/agent-auth \
    && chown -R edo:edo /app
WORKDIR /app
ARG TARGETARCH
COPY --from=api-binaries --chown=edo:edo /out/${TARGETARCH}/edo /app/edo
COPY --from=api-binaries --chown=edo:edo /out/terminal-tools /app/terminal-tools
COPY --chmod=0555 deploy/docker-entrypoint.sh /app/docker-entrypoint.sh
# 应用配置和本地部署目录使用既有数据卷，不能落到只读的 /app 根目录。
ENV HOME=/app/data \
    EDO_DATABASE_DRIVER=sqlite \
    EDO_DATABASE_DSN=/app/data/edo.db
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/app/docker-entrypoint.sh"]
CMD ["server"]
