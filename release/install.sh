#!/usr/bin/env bash
# TVBox Hub（Go 版）一键部署脚本
#
# 用法：
#   1. 把本脚本 + 对应架构的二进制放在同一目录（tvbox-hub-linux-amd64 或 tvbox-hub-linux-arm64）
#   2. sudo bash install.sh
#
# 可选环境变量：
#   PORT=3000            监听端口（默认 3000）
#   HOST=0.0.0.0         监听地址（默认 0.0.0.0；经 Nginx 反代可改 127.0.0.1）
#   DATA_DIR=/opt/tvbox-hub/data   数据目录
#   ADMIN_PASSWORD=xxx   初始管理员密码（仅首次初始化生效；不设则自动生成随机密码）

set -euo pipefail

APP_NAME="tvbox-hub"
INSTALL_DIR="/opt/tvbox-hub"
SERVICE_USER="tvbox"
PORT="${PORT:-3000}"
HOST="${HOST:-0.0.0.0}"
DATA_DIR="${DATA_DIR:-${INSTALL_DIR}/data}"
ADMIN_PASSWORD="${ADMIN_PASSWORD:-}"

echo "==> TVBox Hub（Go 版）部署开始"

# 1. 必须 root
if [ "$(id -u)" -ne 0 ]; then
  echo "[错误] 请用 root 运行：sudo bash install.sh" >&2
  exit 1
fi

# 2. 检测架构
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64)  BIN="tvbox-hub-linux-amd64" ;;
  aarch64|arm64) BIN="tvbox-hub-linux-arm64" ;;
  *) echo "[错误] 不支持的架构：$ARCH（支持 x86_64 / arm64）" >&2; exit 1 ;;
esac

SRC="$(cd "$(dirname "$0")" && pwd)/$BIN"
if [ ! -f "$SRC" ]; then
  echo "[错误] 当前目录找不到二进制 $BIN" >&2
  echo "       请把 install.sh 与 $BIN 放在同一目录后重试。" >&2
  exit 1
fi

# 3. 创建运行用户（系统用户，无登录 shell）
if ! id "$SERVICE_USER" >/dev/null 2>&1; then
  useradd --system --no-create-home --shell /usr/sbin/nologin "$SERVICE_USER"
  echo "==> 已创建系统用户 $SERVICE_USER"
fi

# 4. 安装目录 + 二进制
mkdir -p "$INSTALL_DIR" "$DATA_DIR"
install -m 0755 "$SRC" "$INSTALL_DIR/$APP_NAME"
chown -R "$SERVICE_USER:$SERVICE_USER" "$INSTALL_DIR" "$DATA_DIR"
echo "==> 已安装二进制到 $INSTALL_DIR/$APP_NAME"

# 5. 初始管理员密码：全新安装时未指定则生成随机强密码
FRESH_INSTALL=0
if [ ! -f "$DATA_DIR/auth.json" ]; then
  FRESH_INSTALL=1
  if [ -z "$ADMIN_PASSWORD" ]; then
    ADMIN_PASSWORD="$(tr -dc 'A-Za-z0-9' < /dev/urandom | head -c 16)"
    echo "==> 未指定 ADMIN_PASSWORD，已生成随机初始密码（部署完成后请登录修改）"
  fi
fi

# 6. 写启动配置文件 config.ini（端口 / 监听地址 / 数据目录都在这里改，改完重启服务生效）
CONF_FILE="$INSTALL_DIR/config.ini"
cat > "$CONF_FILE" <<EOF
# ============================================================
#  配置源站 · 启动配置（由 install.sh 生成）
#  改完执行 systemctl restart ${APP_NAME} 生效。
#  注意：环境变量优先级高于本文件，本脚本只把初始密码放在 env 文件里，
#        所以这里改 port / host / data_dir 都会正常生效。
# ============================================================

# 监听端口
port = ${PORT}

# 监听地址：0.0.0.0 = 允许外部访问；前面有 Nginx 反代时可改 127.0.0.1
host = ${HOST}

# 数据目录（绝对路径）
data_dir = ${DATA_DIR}

# 启动后自动打开的网址（服务器上留空即可）
open_url =

# 服务器上不需要自动开浏览器
auto_open = false

# 初始管理员密码请改 ${INSTALL_DIR}/tvbox-hub.env，
# 这里留空即可（仅首次初始化时读取，已有账号不生效）
admin_password =
EOF
chmod 644 "$CONF_FILE"
chown "$SERVICE_USER:$SERVICE_USER" "$CONF_FILE"
echo "==> 已写入启动配置 $CONF_FILE"

# 6.1 敏感信息（初始密码）单独放 env，避免 config.ini 被随手拷走时泄露
ENV_FILE="$INSTALL_DIR/tvbox-hub.env"
{
  echo "ADMIN_PASSWORD=$ADMIN_PASSWORD"
} > "$ENV_FILE"
chmod 600 "$ENV_FILE"
chown "$SERVICE_USER:$SERVICE_USER" "$ENV_FILE"
echo "==> 已写入环境配置 $ENV_FILE（600 权限，只放初始密码）"

# 7. 写 systemd 服务
SERVICE_FILE="/etc/systemd/system/${APP_NAME}.service"
cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=TVBox Hub 配置源站（Go 版）
After=network.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_USER}
WorkingDirectory=${INSTALL_DIR}
ExecStart=${INSTALL_DIR}/${APP_NAME}
EnvironmentFile=${ENV_FILE}
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF
echo "==> 已写入服务 $SERVICE_FILE"

# 8. 启动
systemctl daemon-reload
systemctl enable --now "$APP_NAME"
sleep 1
systemctl is-active "$APP_NAME" || true

# 9. 汇总输出
IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
[ -z "$IP" ] && IP="<服务器IP>"
echo ""
echo "=================================================="
echo " 部署完成！"
echo " 首页：     http://${IP}:${PORT}/"
echo " 管理后台： http://${IP}:${PORT}/admin"
echo " 初始账号： admin"
if [ "$FRESH_INSTALL" = "1" ] && [ -n "$ADMIN_PASSWORD" ]; then
  echo " 初始密码： ${ADMIN_PASSWORD}"
fi
echo ""
echo " 常用命令："
echo "   查看状态： systemctl status ${APP_NAME}"
echo "   实时日志： journalctl -u ${APP_NAME} -f"
echo "   重启服务： systemctl restart ${APP_NAME}"
echo "   修改端口 / 数据目录： 编辑 ${INSTALL_DIR}/config.ini 后 systemctl restart ${APP_NAME}"
echo "=================================================="
echo ""
echo "[提醒] 首次登录后请立即到后台修改管理员密码；"
echo "       并检查防火墙只放行需要的端口。"
