# 与 EDO 控制台复用相同的 Nginx 版本，官网无需编译控制台或启动 API。
ARG NGINX_IMAGE=nginx:1.30.6-alpine-slim
FROM --platform=$BUILDPLATFORM ${NGINX_IMAGE} AS content
WORKDIR /site
COPY index.html 404.html main.js styles.css robots.txt sitemap.xml llms.txt ./
COPY assets/ ./assets/
# Pages 继续使用原地址；独立镜像中的搜索、分享和站点地图使用自有域名。
RUN sed -i 's|https://edo-2ub\.pages\.dev|https://www.easydevops.cn|g' \
        index.html 404.html robots.txt sitemap.xml llms.txt \
    && chmod -R a=rX /site

FROM ${NGINX_IMAGE}
COPY --chmod=0444 container/nginx.conf /etc/nginx/nginx.conf
COPY --from=content /site/ /srv/website/
USER 101:101
EXPOSE 8080
ENTRYPOINT ["nginx"]
CMD ["-g", "daemon off;"]
