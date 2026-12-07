# TVBox Hub（Go 版）云服务器部署说明

把「配置源站」部署到自己的 Linux VPS 上，用浏览器随时访问。单文件、静态编译、零依赖，不装 Node、不装 Go、不装任何运行时。

## 文件清单

| 文件 | 说明 |
|---|---|
| `tvbox-hub-linux-amd64` | Linux x86_64 二进制（绝大多数 VPS：阿里云/腾讯云/华为云等） |
| `tvbox-hub-linux-arm64` | Linux ARM64 二进制（鲲鹏/树莓派/部分 ARM 服务器） |
| `deploy/install.sh` | 一键部署脚本 |
| `deploy/tvbox-hub.service` | systemd 服务文件模板（手动部署用） |
| `deploy/nginx.conf` | Nginx 反向代理 + HTTPS 示例（可选） |

> 二进制文件在上一级 `dist/` 目录里，`deploy/` 里是部署脚本与说明。

## 快速开始（推荐）

### 第一步：上传文件

把下面两个文件传到服务器的**同一个目录**（例如 `/root/tvbox`）：

- 按你的服务器架构选一个二进制：`tvbox-hub-linux-amd64`（x86_64）或 `tvbox-hub-linux-arm64`（ARM）
- `deploy/install.sh`

可以用任意 SFTP 工具，或用 `scp`：

```bash
scp tvbox-hub-linux-amd64 install.sh root@你的服务器IP:/root/tvbox/
```

### 第二步：一键安装

```bash
ssh root@你的服务器IP
cd /root/tvbox
sudo bash install.sh
```

脚本会自动：检测架构 → 创建专用用户 `tvbox` → 安装到 `/opt/tvbox-hub` → 生成随机初始管理员密码 → 写 systemd 服务 → 开机自启并启动。

安装完成后屏幕会打印访问地址和初始密码。

### 第三步：访问

浏览器打开 `http://你的服务器IP:3000/`，后台管理在 `http://你的服务器IP:3000/admin`。

> 若访问不了，先查服务器**安全组/防火墙**是否放行了 3000 端口（阿里云等需要在控制台「安全组」里加规则）。

## 启动配置文件 config.ini

程序会读自己**同目录**下的 `config.ini`。第一次启动时如果文件不存在，会自动生成一份带中文注释的默认文件，直接用文本编辑器改就行，换服务器时连这个文件一起拷过去即可。

```ini
# 监听端口（云面板注入了 PORT / SERVER_PORT 时，以面板的为准）
port = 3000

# 监听地址：0.0.0.0 = 允许外部访问；前面有 Nginx 反代时用 127.0.0.1
host = 0.0.0.0

# 数据目录，留空 = 程序目录下的 data
data_dir =

# 启动后自动打开的网址，留空 = http://127.0.0.1:端口/
open_url =

# 是否自动打开浏览器（服务器上建议 false）
auto_open = false

# 初始管理员密码（仅首次初始化生效，之后以后台修改为准）
admin_password =
```

改完 `systemctl restart tvbox-hub` 生效。

**优先级：环境变量 > config.ini > 内置默认值。** 所以放在 Pterodactyl 这类面板里时，面板注入的 `SERVER_PORT` 会覆盖文件里的 `port`，不用改文件也不会冲突。

也可以用 `-config /路径/config.ini` 指定别的位置，或设环境变量 `TVBOX_CONFIG`。

## 自定义安装参数

```bash
# 指定端口、数据目录、初始密码
sudo PORT=8080 \
     HOST=0.0.0.0 \
     DATA_DIR=/opt/tvbox-hub/data \
     ADMIN_PASSWORD='你的强密码' \
     bash install.sh
```

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `PORT` | `3000` | 监听端口 |
| `HOST` | `0.0.0.0` | 监听地址；经 Nginx 反代时可改 `127.0.0.1` |
| `DATA_DIR` | `/opt/tvbox-hub/data` | 数据目录（所有 json 数据都存在这里） |
| `ADMIN_PASSWORD` | 随机生成 | 初始管理员密码，**仅首次初始化生效**；之后以数据目录里的 `auth.json` 为准 |

## 常用运维命令

```bash
systemctl status  tvbox-hub      # 查看状态
journalctl -u tvbox-hub -f       # 实时日志
systemctl restart tvbox-hub      # 重启
systemctl stop    tvbox-hub      # 停止

# 修改端口 / 数据目录：编辑 config.ini 后重启
vim /opt/tvbox-hub/config.ini
systemctl restart tvbox-hub

# 初始密码单独放在 env 文件里（600 权限）
vim /opt/tvbox-hub/tvbox-hub.env
```

## 手动部署（不用脚本）

1. 上传对应架构二进制，改名放 `/opt/tvbox-hub/tvbox-hub`，`chmod +x`
2. 创建运行用户：`useradd --system --no-create-home --shell /usr/sbin/nologin tvbox`
3. 建数据目录：`mkdir -p /opt/tvbox-hub/data && chown -R tvbox:tvbox /opt/tvbox-hub`
4. 写 `/opt/tvbox-hub/config.ini`：

   ```ini
   port = 3000
   host = 0.0.0.0
   data_dir = /opt/tvbox-hub/data
   open_url =
   auto_open = false
   admin_password =
   ```
5. 敏感信息写 env 文件 `/opt/tvbox-hub/tvbox-hub.env`（600 权限）：

   ```
   ADMIN_PASSWORD=你的强密码
   ```

6. 把 `tvbox-hub.service` 复制到 `/etc/systemd/system/`，`systemctl daemon-reload && systemctl enable --now tvbox-hub`

## 安全建议（公网必读）

1. **首次登录立即改密码**：后台 → 修改管理员密码，别用默认/随机密码长期跑。
2. **改掉默认端口**：别用 3000，换成不常见的高位端口，减少被扫描。
3. **防火墙最小化**：只放行你要用的端口，其余全关。
4. **推荐上 HTTPS + 域名**：见 `nginx.conf` 与下方「Nginx 反向代理」。
5. **数据目录权限**：`/opt/tvbox-hub` 及 `data/` 应属 `tvbox:tvbox`，`tvbox-hub.env` 为 600。

## Nginx 反向代理 + HTTPS（可选）

用域名 + 80/443 对外、程序只监听 `127.0.0.1:3000`：

1. 安装 Nginx：`apt install -y nginx`
2. 按 `nginx.conf` 内容建 `/etc/nginx/conf.d/tvbox-hub.conf`，改 `server_name`
3. 把程序监听改回内网：编辑 env 文件设 `HOST=127.0.0.1`，重启服务
4. 验证并加载：`nginx -t && systemctl reload nginx`
5. 上 HTTPS（自动续期证书）：

   ```bash
   apt install -y certbot python3-certbot-nginx
   certbot --nginx
   ```

## 数据备份与迁移

所有数据都在 `DATA_DIR`（默认 `/opt/tvbox-hub/data`）下的 json 文件里，直接打包整个目录即可：

```bash
# 备份
tar -czf tvbox-hub-backup-$(date +%F).tar.gz -C /opt/tvbox-hub data
# 迁移到新机器：新机器装好后，把 data 目录覆盖过去，再 systemctl restart tvbox-hub
```

程序后台也内置了「导出配置」功能（打包全部数据成一个 json 文件下载）。

## 常见问题

**Q：启动后访问不了？**
先看日志 `journalctl -u tvbox-hub -f`，再看服务器安全组/防火墙是否放行端口。

**Q：忘记管理员密码怎么办？**
停止服务，删除 `DATA_DIR/auth.json`（只删这个），在 env 里设新的 `ADMIN_PASSWORD`，重启服务即可重置。

**Q：如何升级到新版本？**
用新的二进制覆盖 `/opt/tvbox-hub/tvbox-hub`（`install -m 0755 新文件 /opt/tvbox-hub/tvbox-hub`），`systemctl restart tvbox-hub`。数据目录不动，数据不丢。

**Q：能同时跑 Windows 版和 Linux 版吗？**
可以，两版数据格式完全一致，把 `data/` 目录互拷即可迁移。

**Q：端口 / 数据目录在哪里改？**
程序同目录的 `config.ini`（第一次启动会自动生成）。改完重启服务。如果你在面板里注入了 `PORT` / `SERVER_PORT`，那个优先级更高。

**Q：换一台服务器部署，怎样最省事？**
把 `程序 + config.ini + data/` 三样一起拷过去，改一下 `config.ini` 里的 `port`（如果端口不同），启动即可，账号和数据都在。
