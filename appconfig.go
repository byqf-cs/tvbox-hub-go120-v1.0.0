package main

/* =========================================================================
   启动配置文件（config.ini）
   - 放在程序（exe）同目录，换服务器时连文件一起拷过去即可
   - 优先级：命令行 -config > 环境变量 TVBOX_CONFIG > exe 目录 config.ini
   - 环境变量（PORT / SERVER_PORT / HOST / TVBOX_DATA_DIR / ADMIN_PASSWORD）
     优先级高于本文件，这样云面板注入的端口不会被文件里的值覆盖
   ========================================================================= */

import (
	"os"
	"path/filepath"
	"strings"
)

type appConfig struct {
	Port          string
	Host          string
	DataDir       string
	OpenURL       string
	AdminPassword string
	AutoOpen      bool
	Path          string
}

var appCfg = &appConfig{Port: "3000", Host: "0.0.0.0", AutoOpen: true}

const defaultConfigFile = `# ============================================================
#  配置源站 · 启动配置
#  改完保存后重启程序生效。这个文件跟着程序走，换服务器时一起拷过去即可。
#  注意：环境变量优先级高于本文件（云面板注入的 PORT / SERVER_PORT 会覆盖 port）。
# ============================================================

# 监听端口。本机双击运行时用它；放到云服务器上若面板分配了端口，
# 程序会优先用面板给的端口，这里的值自动忽略。
port = 3000

# 监听地址。0.0.0.0 = 允许外部访问（云服务器用这个）；
# 127.0.0.1 = 只允许本机访问（前面有 nginx 反代时用这个）。
host = 0.0.0.0

# 数据目录。留空 = 程序目录下的 data 文件夹（推荐留空）。
# 也可写绝对路径，例如 /var/lib/tvbox-hub
data_dir =

# 启动后自动打开的网址。留空 = http://127.0.0.1:端口/
# 部署在服务器上不需要自动开浏览器时，把下面的 auto_open 改成 false。
open_url =

# 是否在启动后自动打开浏览器（Windows 双击运行时用）
auto_open = true

# 后台初始管理员密码。只在第一次启动、还没有账号时生效；
# 之后改密码请到后台「修改密码」，改这里不会覆盖已有密码。
# 留空 = 使用默认密码 admin（本机自用可以；放到公网必须改成强密码）。
admin_password =
`

// parseINI 极简 INI 解析：支持 # / ; 注释和 [section]（节名忽略）。
// 值里允许出现 # 和 =，所以不做行尾注释处理（URL / 密码里有这些字符很常见）。
func parseINI(text string) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		i := strings.IndexAny(line, "=:")
		if i <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:i]))
		v := strings.TrimSpace(line[i+1:])
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func configPathFromArgs() (string, bool) {
	for i, a := range os.Args {
		switch {
		case a == "-config" || a == "--config":
			if i+1 < len(os.Args) && strings.TrimSpace(os.Args[i+1]) != "" {
				return strings.TrimSpace(os.Args[i+1]), true
			}
		case strings.HasPrefix(a, "-config="):
			return strings.TrimSpace(strings.TrimPrefix(a, "-config=")), true
		case strings.HasPrefix(a, "--config="):
			return strings.TrimSpace(strings.TrimPrefix(a, "--config=")), true
		}
	}
	return "", false
}

func findConfigPath() (path string, explicit bool) {
	if p, ok := configPathFromArgs(); ok {
		return p, true
	}
	if p := strings.TrimSpace(os.Getenv("TVBOX_CONFIG")); p != "" {
		return p, true
	}
	return filepath.Join(exeDir(), "config.ini"), false
}

func envOr(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// loadAppConfig 读配置；没找到且不是显式指定时，顺手在 exe 目录生成一份带注释的默认文件。
func loadAppConfig() *appConfig {
	cfg := &appConfig{Port: "3000", Host: "0.0.0.0", AutoOpen: true}
	path, explicit := findConfigPath()
	cfg.Path = path

	b, err := os.ReadFile(path)
	if err != nil {
		if !explicit {
			// 生成默认配置，方便用户直接改端口
			if werr := os.WriteFile(path, []byte(defaultConfigFile), 0o644); werr == nil {
				b = []byte(defaultConfigFile)
			}
		}
	}
	m := parseINI(string(b))

	if v := m["port"]; v != "" {
		cfg.Port = v
	}
	if v := m["host"]; v != "" {
		cfg.Host = v
	}
	cfg.DataDir = m["data_dir"]
	cfg.OpenURL = m["open_url"]
	cfg.AdminPassword = m["admin_password"]
	if v, ok := m["auto_open"]; ok {
		lv := strings.ToLower(strings.TrimSpace(v))
		cfg.AutoOpen = !(lv == "false" || lv == "0" || lv == "no" || lv == "off")
	}
	return cfg
}

// initAppConfig 在 main 最前面调用，返回实际生效的端口 / 地址。
func initAppConfig() (*appConfig, string, string) {
	cfg := loadAppConfig()
	appCfg = cfg
	// 环境变量优先：Pterodactyl 等面板会注入 SERVER_PORT，不能被文件里的 3000 覆盖
	port := envOr("SERVER_PORT", "PORT")
	if port == "" {
		port = cfg.Port
	}
	port = strings.TrimSpace(port)
	if port == "" {
		port = "3000"
	}
	host := envOr("HOST")
	if host == "" {
		host = cfg.Host
	}
	if strings.TrimSpace(host) == "" {
		host = "0.0.0.0"
	}
	return cfg, port, host
}
