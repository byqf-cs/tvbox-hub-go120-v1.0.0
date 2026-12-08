# TVBox Hub — Docker 镜像
# 做法：直接下载你仓库 Release v1.0.0 里已经发布好的二进制，不重新编译 Go 源码。
# 放到仓库根目录就叫 Dockerfile（不要改名），构建时按机器架构自动选文件：
#   amd64 机器 -> tvbox-hub-linux-amd64
#   arm64 机器 -> tvbox-hub-linux-arm64
#
# 本地构建（在仓库根目录跑）：
#   docker build -t tvbox-hub:1.0.0 .
# 本地运行（第一次启动前，先把 ADMIN_PASSWORD 换成你自己的密码）：
#   docker run -d --name tvbox-hub -p 3000:3000 \
#     -e ADMIN_PASSWORD=你第一次用的密码 \
#     -v tvbox-data:/data tvbox-hub:1.0.0
# 然后浏览器打开 http://服务器IP:3000/ ，后台在 /admin
#
# 关键点（都已按源码核对过）：
# - 程序是静态编译的 Go 二进制，零依赖，数据存在 TVBOX_DATA_DIR 指定的目录（默认 /data），
#   所以 /data 必须挂卷，否则删容器就丢数据。
# - 端口：环境变量 SERVER_PORT / PORT 优先，默认 3000；Pterodactyl 这类面板注入 SERVER_PORT 时自动认。
# - ADMIN_PASSWORD 只在第一次启动、还没有 data/auth.json 时生效，改密码要去 /admin 里改，
#   改环境变量不会重置已有密码。密码不要写进这个文件。

# ---- 第 1 段：只负责下载二进制 ----
FROM alpine:3.20 AS downloader
ARG TARGETARCH
RUN apk add --no-cache curl ca-certificates
RUN curl -fsSL -o /tvbox-hub \
      "https://github.com/byqf-cs/tvbox-hub-go120-v1.0.0/releases/download/v1.0.0/tvbox-hub-linux-${TARGETARCH}" \
    && chmod +x /tvbox-hub

# ---- 第 2 段：真正运行的镜像 ----
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata wget \
    && adduser -D -H -u 10001 tvbox
WORKDIR /app
COPY --from=downloader /tvbox-hub /app/tvbox-hub
RUN mkdir -p /data && chown -R tvbox:tvbox /app /data
USER tvbox
ENV HOST=0.0.0.0 PORT=3000 TVBOX_DATA_DIR=/data
EXPOSE 3000
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:3000/ || exit 1
CMD ["/app/tvbox-hub"]
