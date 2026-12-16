# Compose 可覆盖基础镜像来源，不将数据库配置或密钥作为构建参数。
ARG EDO_NODE_BUILD_IMAGE=node:24.16.0-bookworm-slim
ARG EDO_WEB_BASE_IMAGE=nginx:1.30.6-alpine-slim
FROM --platform=$BUILDPLATFORM ${EDO_NODE_BUILD_IMAGE} AS web-builder
ARG EDO_NPM_REGISTRY=https://registry.npmjs.org
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
COPY web/patches/ ./patches/
RUN npm ci --registry="${EDO_NPM_REGISTRY}"
COPY web/ ./
# 在构建阶段统一设置只读可访问权限，避免运行层再次 chmod 复制整份静态资源。
RUN npm run build && chmod -R a=rX /src/web/dist

# 使用 NGINX 官方稳定精简版，运行时不携带额外动态模块、Node、源码或后端二进制。
FROM ${EDO_WEB_BASE_IMAGE} AS web-runtime
# 私有归档可能保留 0600/0700，运行时公开文件需显式设置为非 root 可读且不可写。
COPY --chmod=0444 web/nginx.conf /etc/nginx/nginx.conf
COPY --from=web-builder /src/web/dist/ /usr/share/nginx/html/
# 官方镜像的 nginx 用户为 101；配置中的 PID 和临时目录统一写入 /tmp。
USER 101:101
EXPOSE 8080
# 配置已在构建时固定，跳过需要修改 /etc 的官方模板入口脚本。
ENTRYPOINT ["nginx"]
CMD ["-g", "daemon off;"]
