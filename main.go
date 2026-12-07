package main

import (
	"context"
	"embed"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed public
var assets embed.FS

func main() {
	// 先读 config.ini（含端口 / 监听地址 / 数据目录），再初始化各路径。
	// 优先级：环境变量 > config.ini > 内置默认值。
	cfg, port, host := initAppConfig()
	initPaths()
	st := loadSettings()
	loadAuth()
	// 老数据升级：已有条目保持「已发布」，之后新导入的一律先进后台
	migratePublishFlag()

	// 与 server.js 首启迁移一致：老数据没有 dataUpdatedAt 时写入本次启动时刻
	if v := st["dataUpdatedAt"]; v == nil || v == "" {
		st["dataUpdatedAt"] = nowISO()
		_ = saveSettings(st)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", dispatch)

	// 启动后按设置跑一次检测 / 起定时任务线程
	startStartupCheck()
	startAutoCheckLoop()
	startAutoImportLoop()
	startTvboxAutoFetchLoop()
	startGithubAutoDiscoverLoop()

	srv := &http.Server{
		Addr:              host + ":" + port,
		Handler:           withAccessLog(mux),
		ReadHeaderTimeout: 20 * time.Second,
	}

	localURL := "http://127.0.0.1:" + port + "/"
	adminURL := localURL + "admin"
	// 自动打开用配置里的 open_url（留空则用本机地址）；托盘菜单始终用本机地址
	autoURL := localURL
	if strings.TrimSpace(cfg.OpenURL) != "" {
		autoURL = strings.TrimSpace(cfg.OpenURL)
	}

	// 服务放到后台 goroutine，主流程交给托盘/信号循环
	go func() {
		log.Printf("配置源站（Go 版）已启动：http://%s:%s/  | 数据目录 %s", host, port, dataDir)
		if cfg.Path != "" {
			log.Printf("配置文件：%s", cfg.Path)
		}
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			showError("配置源站启动失败",
				"无法启动服务，端口 "+port+" 可能已被占用。\n\n"+
					"如果程序已经在后台运行，请直接访问：\n"+localURL+"\n\n"+
					"如需重新启动，请先关闭占用该端口的程序后再双击运行。")
			log.Fatalf("启动失败：%v", err)
		}
	}()

	// 无窗口模式下双击 exe 没有任何可见反馈，稍候自动打开后台首页。
	// 部署在服务器上不需要弹浏览器时，把 config.ini 里的 auto_open 改成 false。
	if cfg.AutoOpen {
		go func() {
			time.Sleep(400 * time.Millisecond)
			openBrowser(autoURL)
		}()
	}

	// 系统托盘（Windows）或等待信号（Linux）：阻塞直到用户点「退出」。
	quit := runTray(localURL, adminURL)
	<-quit

	// 优雅关闭
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

// withAccessLog 先放在这里，后续接 abuse 审计时替换。
func withAccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
	})
}

func dispatch(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	m := r.Method

	if !strings.HasPrefix(p, "/api/") {
		serveStatic(w, r)
		return
	}

	switch {
	// ---- 健康检查（无需鉴权，供负载均衡/监控探活） ----
	case p == "/api/health" && m == "GET":
		sendJSON(w, 200, map[string]interface{}{"ok": true, "app": "tvbox-hub", "time": nowISO()})

	// ---- 站点信息 ----
	case p == "/api/meta" && m == "GET":
		handleMeta(w, r)
	case p == "/api/auth/status" && m == "GET":
		handleAuthStatus(w, r)
	case p == "/api/login" && m == "POST":
		handleLogin(w, r)
	case p == "/api/logout" && m == "POST":
		handleLogout(w, r)
	case p == "/api/auth/password" && m == "POST":
		handlePassword(w, r)

	// ---- 接口列表 ----
	case p == "/api/configs" && m == "GET":
		handleConfigsList(w, r)
	case p == "/api/configs" && m == "POST":
		handleConfigsCreate(w, r)
	case p == "/api/configs/batch" && m == "POST":
		handleConfigsBatch(w, r)
	case p == "/api/configs/batch-delete" && m == "POST":
		handleConfigsBatchDelete(w, r)
	case p == "/api/configs/publish" && m == "POST":
		handleConfigsPublish(w, r)
	case p == "/api/configs/audit" && m == "POST":
		handleConfigsAudit(w, r)
	case p == "/api/configs/audit-clean" && m == "POST":
		handleConfigsAuditClean(w, r)

	// ---- 检测 ----
	case p == "/api/check" && m == "GET":
		handleCheck(w, r)
	case p == "/api/check/batch" && m == "POST":
		handleCheckBatch(w, r)
	case p == "/api/check-all" && m == "POST":
		handleCheckAll(w, r)
	case strings.HasPrefix(p, "/api/check-all/") && m == "GET":
		rest := strings.TrimPrefix(p, "/api/check-all/")
		if strings.HasSuffix(rest, "/cancel") {
			sendErr(w, 405, "方法不允许")
			return
		}
		handleCheckAllGet(w, r, rest)
	case strings.HasPrefix(p, "/api/check-all/") && strings.HasSuffix(p, "/cancel") && m == "POST":
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/api/check-all/"), "/cancel")
		handleCheckAllCancel(w, r, id)

	// ---- 检测结果 ----
	case p == "/api/checks" && m == "GET":
		handleChecks(w, r)
	case p == "/api/checks" && m == "DELETE":
		handleChecksDelete(w, r)

	// ---- 设置 ----
	case p == "/api/settings" && m == "GET":
		handleSettingsGet(w, r)
	case p == "/api/settings" && m == "PUT":
		handleSettingsPut(w, r)

	// ---- 全量配置备份 / 恢复 / 恢复默认（仅系统用户） ----
	case p == "/api/config/export" && m == "GET":
		handleConfigExport(w, r)
	case p == "/api/config/import" && m == "POST":
		handleConfigImport(w, r)
	case p == "/api/config/reset" && m == "POST":
		handleConfigReset(w, r)

	// ---- 前台投稿 / 留言 ----
	case p == "/api/submit" && m == "POST":
		handleSubmit(w, r)
	case p == "/api/messages" && m == "POST":
		handleMessageCreate(w, r)
	case p == "/api/messages" && m == "GET":
		handleMessagesList(w, r)

	// ---- 待审核投稿 ----
	case p == "/api/pending" && m == "GET":
		handlePendingList(w, r)

	// ---- 抓取源 ----
	case p == "/api/sources" && m == "GET":
		handleSourcesList(w, r)
	case p == "/api/sources" && m == "POST":
		handleSourcesCreate(w, r)
	case p == "/api/sources/restore-builtin" && m == "POST":
		handleSourcesRestoreBuiltin(w, r)
	case p == "/api/sources/batch-delete" && m == "POST":
		handleSourcesBatchDelete(w, r)

	// ---- 导入导出 ----
	case p == "/api/import" && m == "POST":
		handleImport(w, r)
	case p == "/api/export" && m == "GET":
		handleExport(w, r)
	case p == "/api/run-import" && m == "POST":
		handleRunImport(w, r)

	// ---- 服务端定时检测 ----
	case p == "/api/run-check" && m == "POST":
		handleRunCheck(w, r)
	case p == "/api/last-check" && m == "GET":
		handleLastCheck(w, r)

	// ---- 网页抓取 ----
	case p == "/api/fetch-page" && m == "POST":
		handleFetchPage(w, r)
	case p == "/api/fetch-many" && m == "POST":
		handleFetchMany(w, r)

	// ---- 前台用户 ----
	case p == "/api/user/send-code" && m == "POST":
		handleUserSendCode(w, r)
	case p == "/api/user/register" && m == "POST":
		handleUserRegister(w, r)
	case p == "/api/user/login" && m == "POST":
		handleUserLogin(w, r)
	case p == "/api/user/logout" && m == "POST":
		handleUserLogout(w, r)
	case p == "/api/user/me" && m == "GET":
		handleUserMe(w, r)
	case p == "/api/user/auto-discover" && m == "POST":
		handleUserAutoDiscover(w, r)
	case p == "/api/user/favorite" && m == "POST":
		handleUserFavorite(w, r)

	// ---- 后台用户管理 / 收藏 ----
	case p == "/api/users" && m == "GET":
		handleUsersList(w, r)
	case p == "/api/admin-favorites" && m == "GET":
		handleAdminFavoritesGet(w, r)
	case p == "/api/admin-favorites" && m == "POST":
		handleAdminFavoritesPost(w, r)

	// ---- 数据概览 / 审计 / 封禁 / 验证码 / SMTP ----
	case p == "/api/data-overview" && m == "GET":
		handleDataOverview(w, r)
	case p == "/api/abuse" && m == "GET":
		handleAbuse(w, r)
	case p == "/api/bans" && m == "GET":
		handleBansList(w, r)
	case p == "/api/bans" && m == "POST":
		handleBansAdd(w, r)
	case p == "/api/bans/remove" && m == "POST":
		handleBansRemove(w, r)
	case p == "/api/bans/clear" && m == "POST":
		handleBansClear(w, r)
	case p == "/api/captcha" && m == "GET":
		handleCaptcha(w, r)
	case p == "/api/smtp-test" && m == "POST":
		handleSmtpTest(w, r)

	// ---- 自动发现 v2 / GitHub 授权 / 镜像代理 / 影视仓 / 联网搜索 ----
	case p == "/api/discover" && m == "GET":
		handleDiscoverGet(w, r)
	case p == "/api/discover/config" && m == "PUT":
		handleDiscoverConfig(w, r)
	case p == "/api/discover/start" && m == "POST":
		handleDiscoverStart(w, r)
	case p == "/api/discover/stop" && m == "POST":
		handleDiscoverStop(w, r)
	case p == "/api/discover/commit" && m == "POST":
		handleDiscoverCommit(w, r)
	case p == "/api/discover/log/delete" && m == "POST":
		handleDiscoverLogDelete(w, r)
	case p == "/api/discover/skip" && m == "POST":
		handleDiscoverSkip(w, r)
	case p == "/api/discover/gh" && (m == "GET" || m == "PUT"):
		handleDiscoverGh(w, r)
	case p == "/api/discover/gh/device" && m == "POST":
		handleDiscoverGhDevice(w, r)
	case p == "/api/discover/gh/rate" && m == "GET":
		handleDiscoverGhRate(w, r)
	case p == "/api/gh-mirror-sort" && m == "POST":
		handleGhMirrorSort(w, r)
	case p == "/api/gh-mirror-test" && m == "POST":
		handleGhMirrorTest(w, r)
	case p == "/api/gh-mirror-discover" && m == "POST":
		handleGhMirrorDiscover(w, r)
	case p == "/api/web-search" && m == "POST":
		handleWebSearch(w, r)
	case p == "/api/tvbox-search-sources" && m == "POST":
		handleTvboxSearchSources(w, r)
	case p == "/api/tvbox-discover" && m == "POST":
		handleTvboxDiscover(w, r)
	case p == "/api/tvbox-auto-run" && m == "POST":
		handleTvboxAutoRun(w, r)

	default:
		if handled := dispatchConfigItem(w, r, p, m); handled {
			return
		}
		if handled := dispatchSubItem(w, r, p, m); handled {
			return
		}
		if handled := dispatchUserItem(w, r, p, m); handled {
			return
		}
		sendErr(w, 404, "接口不存在")
	}
}

// dispatchSubItem 处理 /api/<模块>/<id>[/<动作>] 这类带 id 的路径。
func dispatchSubItem(w http.ResponseWriter, r *http.Request, p, m string) bool {
	if rest, ok := strings.CutPrefix(p, "/api/sources/"); ok && rest != "" && !strings.Contains(rest, "/") {
		if m == "PUT" || m == "DELETE" {
			handleSourceItem(w, r, rest)
			return true
		}
		return false
	}
	if rest, ok := strings.CutPrefix(p, "/api/messages/"); ok && rest != "" && !strings.Contains(rest, "/") {
		if m == "PUT" || m == "DELETE" {
			handleMessageItem(w, r, rest)
			return true
		}
		return false
	}
	if rest, ok := strings.CutPrefix(p, "/api/pending/"); ok && rest != "" {
		if id, action, found := strings.Cut(rest, "/"); found {
			if action == "approve" && m == "POST" {
				handlePendingApprove(w, r, id)
				return true
			}
			return false
		}
		if m == "PUT" || m == "DELETE" {
			handlePendingItem(w, r, rest)
			return true
		}
	}
	return false
}

// dispatchUserItem 处理 /api/users/{id}[/role|/password] 这类后台用户管理路径。
func dispatchUserItem(w http.ResponseWriter, r *http.Request, p, m string) bool {
	rest, ok := strings.CutPrefix(p, "/api/users/")
	if !ok || rest == "" {
		return false
	}
	parts := strings.Split(rest, "/")
	id := parts[0]
	if id == "" {
		return false
	}
	if len(parts) == 1 && m == "DELETE" {
		handleUserDelete(w, r, id)
		return true
	}
	if len(parts) == 2 && m == "POST" {
		switch parts[1] {
		case "role":
			handleUserRole(w, r, id)
			return true
		case "password":
			handleUserPassword(w, r, id)
			return true
		}
	}
	return false
}

// dispatchConfigItem 处理带 id 的路径：/api/configs/{id} 与 /api/configs/{id}/{action}
func dispatchConfigItem(w http.ResponseWriter, r *http.Request, p, m string) bool {
	rest := strings.TrimPrefix(p, "/api/configs/")
	if rest == p || rest == "" {
		return false
	}
	parts := strings.Split(rest, "/")
	id := parts[0]
	if id == "" {
		return false
	}
	if len(parts) == 1 {
		switch m {
		case "PUT":
			handleConfigsUpdate(w, r, id)
			return true
		case "DELETE":
			handleConfigsDelete(w, r, id)
			return true
		}
		return false
	}
	if len(parts) == 2 && m == "POST" {
		switch parts[1] {
		case "recommend", "hide", "hidden":
			handleConfigFlag(w, r, id, parts[1])
			return true
		case "publish":
			handleConfigsPublishOne(w, r, id)
			return true
		}
	}
	return false
}

/* ------------------------- 静态资源 ------------------------- */

var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "application/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".ico":  "image/x-icon",
	".txt":  "text/plain; charset=utf-8",
}

func serveStatic(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if rel == "" || rel == "." {
		rel = "index.html"
	} else if rel == "admin" || rel == "admin/" {
		rel = "admin.html"
	}
	if strings.Contains(rel, "..") {
		http.Error(w, "Forbidden", 403)
		return
	}

	f, err := assets.Open("public/" + rel)
	if err != nil {
		http.Error(w, "404 Not Found", 404)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.Error(w, "404 Not Found", 404)
		return
	}

	ct := contentTypes[strings.ToLower(path.Ext(rel))]
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	if strings.HasSuffix(rel, ".html") {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("Content-Length", fmt.Sprintf("%d", info.Size()))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = io.Copy(w, f)
	}
}
