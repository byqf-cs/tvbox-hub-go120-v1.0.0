package main

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

/* ------------------------- GitHub 授权（匿名 / 令牌 / 设备码） ------------------------- */

var (
	ghAuthMu    sync.Mutex
	ghAuthCache map[string]interface{}
)

func loadGhAuth() map[string]interface{} {
	ghAuthMu.Lock()
	defer ghAuthMu.Unlock()
	if ghAuthCache != nil {
		return ghAuthCache
	}
	m := map[string]interface{}{}
	if err := readJSONFile(ghAuthF, &m); err == nil && m != nil {
		ghAuthCache = m
	} else {
		ghAuthCache = map[string]interface{}{}
	}
	if str(ghAuthCache, "mode") != "token" || str(ghAuthCache, "token") == "" {
		ghAuthCache["mode"] = "anon"
	}
	return ghAuthCache
}

func saveGhAuth(next map[string]interface{}) error {
	ghAuthMu.Lock()
	defer ghAuthMu.Unlock()
	if err := writeJSONFile(ghAuthF, next, 0o600); err != nil {
		return err
	}
	ghAuthCache = next
	return nil
}

// maskToken 令牌只回掩码，明文永远不出后端。
func maskToken(t string) string {
	if t == "" {
		return ""
	}
	if len(t) <= 8 {
		return "****"
	}
	return t[:4] + "****" + t[len(t)-4:]
}

/* ------------------------- 配额 ------------------------- */

type ghQuotaBucket struct {
	Limit     *int `json:"limit"`
	Remaining *int `json:"remaining"`
	Reset     int  `json:"reset"`
}

type ghQuotaState struct {
	Core       ghQuotaBucket `json:"core"`
	Search     ghQuotaBucket `json:"search"`
	CodeSearch ghQuotaBucket `json:"code_search"`
	At         int64         `json:"at"`
}

var (
	ghQuotaMu   sync.Mutex
	ghQuotaCur  = ghQuotaState{}
)

func ghQuotaSnapshot() ghQuotaState {
	ghQuotaMu.Lock()
	defer ghQuotaMu.Unlock()
	return ghQuotaCur
}

func ghQuotaFromHeaders(h http.Header) {
	if h == nil {
		return
	}
	limit := h.Get("x-ratelimit-limit")
	if limit == "" {
		return
	}
	res := h.Get("x-ratelimit-resource")
	if res == "" {
		res = "core"
	}
	var key int // 0 core 1 search 2 code_search
	switch res {
	case "search":
		key = 1
	case "code_search":
		key = 2
	}
	li := intOr(h.Get("x-ratelimit-limit"))
	rem := intOr(h.Get("x-ratelimit-remaining"))
	rst := atoi(h.Get("x-ratelimit-reset"))
	ghQuotaMu.Lock()
	defer ghQuotaMu.Unlock()
	b := ghQuotaBucket{Limit: li, Remaining: rem, Reset: rst}
	switch key {
	case 1:
		ghQuotaCur.Search = b
	case 2:
		ghQuotaCur.CodeSearch = b
	default:
		ghQuotaCur.Core = b
	}
	ghQuotaCur.At = time.Now().UnixMilli()
}

func intOr(s string) *int {
	if s == "" {
		return nil
	}
	n := atoi(s)
	return &n
}

/* ------------------------- flagged 识别 ------------------------- */

const ghFlagMsg = "这个 GitHub 账号被标记为 spam（flagged as spammy），搜索接口会被直接拒绝，已自动改回匿名模式。" +
	"请到 support.github.com 申诉解除，或换一个正常使用的账号重新生成令牌。"

var (
	ghFlagMu sync.Mutex
	ghFlagOn = struct {
		active bool
		at     int64
		note   string
	}{}
)

var reGhFlagged = regexp.MustCompile(`(?i)flagged as spammy|user is flagged|account\s+(?:has been\s+|is\s+)?flagged`)

func ghBodyFlagged(txt string) bool {
	return reGhFlagged.MatchString(txt)
}

func ghErrDetail(raw string) string {
	var j struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal([]byte(raw), &j); err == nil {
		if len(j.Errors) > 0 && j.Errors[0].Message != "" {
			return j.Errors[0].Message
		}
		if j.Message != "" {
			return j.Message
		}
	}
	s := strings.Join(strings.Fields(raw), " ")
	return clipLen(s, 140)
}

func clipLen(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func ghMarkFlagged(note string) {
	ghFlagMu.Lock()
	if ghFlagOn.active {
		ghFlagMu.Unlock()
		return
	}
	ghFlagOn.active = true
	ghFlagOn.at = time.Now().UnixMilli()
	ghFlagOn.note = note
	ghFlagMu.Unlock()

	prev := loadGhAuth()
	if str(prev, "mode") == "token" && str(prev, "token") != "" {
		next := copyMapStr(prev)
		next["mode"] = "anon"
		next["flaggedAt"] = isoFromMillis(ghFlagOn.at)
		next["flaggedNote"] = ghFlagOn.note
		_ = saveGhAuth(next)
	}
}

func ghFlagActive() bool {
	ghFlagMu.Lock()
	defer ghFlagMu.Unlock()
	return ghFlagOn.active
}

func copyMapStr(m map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

/* ------------------------- HTTP 客户端（含 insecureTls） ------------------------- */

var (
	ghSecureClient = &http.Client{
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			MaxIdleConns:        20,
			IdleConnTimeout:     30 * time.Second,
			TLSHandshakeTimeout: 8 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ghInsecureClient = &http.Client{
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			MaxIdleConns:        20,
			IdleConnTimeout:     30 * time.Second,
			TLSHandshakeTimeout: 8 * time.Second,
			TLSClientConfig:     &tls.Config{InsecureSkipVerify: true},
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
)

func ghClient() *http.Client {
	if boolOf(loadSettings(), "insecureTls") {
		return ghInsecureClient
	}
	return ghSecureClient
}

/* ------------------------- 请求 ------------------------- */

type ghResult struct {
	OK           bool        `json:"ok"`
	Status       int         `json:"status"`
	Data         interface{} `json:"data"`
	Error        string      `json:"error"`
	RetryAfterMs int64       `json:"retryAfterMs,omitempty"`
	Flagged      bool        `json:"flagged,omitempty"`
}

// ghRequest 调 GitHub API。有令牌自动带上，没有就匿名。固定域名，无 SSRF 面。
func ghRequest(pathname string, timeout time.Duration) ghResult {
	auth := loadGhAuth()
	req, err := http.NewRequest("GET", "https://api.github.com"+pathname, nil)
	if err != nil {
		return ghResult{Error: "地址格式不正确"}
	}
	req.Header.Set("User-Agent", fetchUA)
	req.Header.Set("Accept", "application/vnd.github+json")
	if str(auth, "mode") == "token" && str(auth, "token") != "" {
		req.Header.Set("Authorization", "Bearer "+str(auth, "token"))
	}
	if timeout < 3*time.Second {
		timeout = 12 * time.Second
	}
	ctx, cancel := contextWithTimeout(timeout)
	defer cancel()
	req = req.WithContext(ctx)

	res, err := ghClient().Do(req)
	if err != nil {
		return ghResult{Error: ghNetError(err)}
	}
	defer res.Body.Close()
	ghQuotaFromHeaders(res.Header)

	if res.StatusCode == 403 || res.StatusCode == 422 || res.StatusCode == 429 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		txt := string(raw)
		if res.StatusCode != 429 && ghBodyFlagged(txt) {
			ghMarkFlagged(txt)
			return ghResult{OK: false, Status: res.StatusCode, Flagged: true, Error: ghFlagMsg}
		}
		if res.StatusCode == 422 {
			return ghResult{OK: false, Status: 422, Error: "GitHub 返回 422" + func() string {
				if d := ghErrDetail(txt); d != "" {
					return "：" + d
				}
				return ""
			}()}
		}
		retryAfter := int64(0)
		if v := res.Header.Get("retry-after"); v != "" {
			retryAfter = parseInt64(v)
		}
		reset := int64(0)
		if v := res.Header.Get("x-ratelimit-reset"); v != "" {
			reset = parseInt64(v)
		}
		errMsg := "GitHub 配额已用完"
		if reset > 0 {
			errMsg += "（约 " + fmtClock(reset*1000) + " 恢复）"
		}
		wait := retryAfter * 1000
		if wait <= 0 && reset > 0 {
			wait = reset*1000 - time.Now().UnixMilli()
		}
		if wait < 0 {
			wait = 0
		}
		return ghResult{OK: false, Status: res.StatusCode, Error: errMsg, RetryAfterMs: wait}
	}
	if res.StatusCode == 401 {
		return ghResult{OK: false, Status: 401, Error: "令牌无效或已过期，请重新生成一个再粘贴"}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ghResult{OK: false, Status: res.StatusCode, Error: "GitHub 返回 " + itoa(res.StatusCode)}
	}
	var data interface{}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&data); err != nil {
		data = nil
	}
	return ghResult{OK: true, Status: res.StatusCode, Data: data}
}

// fmtClock 形如 03:05 的时钟字符串（本地时区）。
func fmtClock(ms int64) string {
	if ms <= 0 {
		ms = time.Now().UnixMilli()
	}
	return time.UnixMilli(ms).Format("15:04")
}

// ghNetError 把底层报错翻译成人话。
func ghNetError(err error) string {
	if err == nil {
		return "无法联系 GitHub"
	}
	msg := err.Error()
	all := msg
	if ue, ok := err.(*url.Error); ok && ue.Err != nil {
		all = msg + " " + ue.Err.Error()
	}
	low := strings.ToLower(all)
	if strings.Contains(low, "x509") || strings.Contains(low, "certificate") || strings.Contains(low, "tls") ||
		strings.Contains(low, "verify_leaf") || strings.Contains(low, "self_signed") || strings.Contains(low, "unknown authority") {
		return "连不上 GitHub：HTTPS 证书校验失败。你电脑上应该开着 FastGithub / Clash 这类加速或抓包工具，" +
			"它用自己的证书转发流量，本程序不认。请到「功能设置 → 安全」勾上「忽略 HTTPS 证书校验」，保存后再点一次「一键授权」。"
	}
	if strings.Contains(low, "no such host") || strings.Contains(low, "lookup") || strings.Contains(low, "timeout") ||
		strings.Contains(low, "refused") || strings.Contains(low, "unreachable") || strings.Contains(low, "eof") {
		return "连不上 GitHub（网络不通）。请检查网络，或关掉/切换代理后重试。"
	}
	if strings.Contains(low, "context deadline") || strings.Contains(low, "deadline exceeded") {
		return "请求超时"
	}
	if msg != "" {
		return msg
	}
	return "无法联系 GitHub"
}

/* ------------------------- 搜索 / 列文件 ------------------------- */

func ghSearchRepos(query string, limit int) map[string]interface{} {
	q := url.QueryEscape(query)
	per := limit
	if per > 30 {
		per = 30
	}
	r := ghRequest("/search/repositories?q="+q+"&sort=updated&order=desc&per_page="+itoa(per), 12*time.Second)
	if !r.OK {
		return map[string]interface{}{"ok": false, "repos": []interface{}{}, "error": r.Error, "retryAfterMs": r.RetryAfterMs}
	}
	items := []interface{}{}
	if m, ok := r.Data.(map[string]interface{}); ok {
		if arr, ok := m["items"].([]interface{}); ok {
			items = arr
		}
	}
	repos := []interface{}{}
	for _, it := range items {
		m, ok := it.(map[string]interface{})
		if !ok {
			continue
		}
		full := str(m, "full_name")
		owner := ""
		if om, ok := m["owner"].(map[string]interface{}); ok {
			owner = str(om, "login")
		}
		if owner == "" && strings.Contains(full, "/") {
			owner = strings.Split(full, "/")[0]
		}
		repo := str(m, "name")
		if owner == "" || repo == "" {
			continue
		}
		repos = append(repos, map[string]interface{}{
			"owner": owner, "repo": repo, "full": full,
			"stars":   numOf(m, "stargazers_count"),
			"updated": str(m, "updated_at"),
			"desc":    clipRunes(str(m, "description"), 120),
			"url":     "https://github.com/" + full,
		})
	}
	return map[string]interface{}{"ok": true, "repos": repos}
}

func ghListJson(repoURL string, limit int) []interface{} {
	r := parseGithubRepo(repoURL)
	if r == nil {
		return []interface{}{}
	}
	res := ghRequest("/repos/"+url.PathEscape(r.owner)+"/"+url.PathEscape(r.repo)+"/git/trees/HEAD?recursive=1", 15*time.Second)
	if !res.OK {
		return []interface{}{}
	}
	tree := []interface{}{}
	if m, ok := res.Data.(map[string]interface{}); ok {
		if arr, ok := m["tree"].([]interface{}); ok {
			tree = arr
		}
	}
	out := []interface{}{}
	for _, t := range tree {
		tm, ok := t.(map[string]interface{})
		if !ok {
			continue
		}
		p := str(tm, "path")
		if !strings.HasSuffix(strings.ToLower(p), ".json") {
			continue
		}
		if tp := str(tm, "type"); tp != "" && tp != "blob" {
			continue
		}
		if sz := numOf(tm, "size"); sz > 3*1024*1024 {
			continue
		}
		if rePackageJSON.MatchString(p) {
			continue
		}
		if strings.Contains(p, "node_modules/") {
			continue
		}
		out = append(out, map[string]interface{}{
			"url":  "https://raw.githubusercontent.com/" + r.owner + "/" + r.repo + "/HEAD/" + p,
			"path": p,
			"size": numOf(tm, "size"),
		})
		if len(out) >= limit {
			break
		}
	}
	return out
}

var rePackageJSON = regexp.MustCompile(`(?i)^(package|tsconfig|manifest|package-lock)\.json$`)

func parseGithubRepo(u string) *struct{ owner, repo string } {
	m := reGithubRepo.FindStringSubmatch(u)
	if m == nil {
		return nil
	}
	repo := strings.TrimSuffix(m[2], ".git")
	repo = strings.TrimSuffix(repo, "/")
	if repo == "" {
		return nil
	}
	return &struct{ owner, repo string }{owner: m[1], repo: repo}
}

var reGithubRepo = regexp.MustCompile(`(?i)github\.com/([^/]+)/([^/#?]+)`)

/* ------------------------- 设备码授权 ------------------------- */

type ghDeviceState struct {
	deviceCode string
	interval   int
	expiresAt  int64
	clientId   string
}

var (
	ghDeviceMu sync.Mutex
	ghDevice   ghDeviceState
)

func resetGhDevice() {
	ghDeviceMu.Lock()
	ghDevice = ghDeviceState{}
	ghDeviceMu.Unlock()
}

func ghDeviceStart() map[string]interface{} {
	d := loadDiscover()
	cid := strings.TrimSpace(str(d["config"].(map[string]interface{}), "ghClientId"))
	if !reClientID.MatchString(cid) {
		return map[string]interface{}{"error": "还没填 Client ID。请先按页面上的 4 步建一个 OAuth App（勾上 Enable Device Flow），把 Client ID 填进来。"}
	}
	form := url.Values{}
	form.Set("client_id", cid)
	form.Set("scope", "")
	req, _ := http.NewRequest("POST", "https://github.com/login/device/code", strings.NewReader(form.Encode()))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", fetchUA)
	res, err := ghClient().Do(req)
	if err != nil {
		return map[string]interface{}{"error": ghNetError(err)}
	}
	defer res.Body.Close()
	var j map[string]interface{}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&j)
	if j == nil {
		j = map[string]interface{}{}
	}
	if str(j, "device_code") == "" {
		if res.StatusCode == 404 {
			return map[string]interface{}{"error": "GitHub 返回 404：这个 Client ID 在 GitHub 侧没有「生效的」设备流。" +
				"GitHub 用同一个 404 表示两件事：① 没勾 Enable Device Flow；② 这串 Client ID 不属于任何应用（复制时 I / l / 1 极易搞错）。" +
				"最快的办法：点下面的「一键授权老是报 404？」→ 粘贴一个令牌，立刻就能用（配额同样是 5,000 次/小时）。" +
				"或者回到应用页重新确认：勾上 Enable Device Flow → 点 Update application，必须看到页顶弹出绿色的 Application updated.，再用 Client ID 右侧的复制按钮重新复制一次。"}
		}
		msg := str(j, "error_description")
		if msg == "" {
			msg = str(j, "error")
		}
		if msg == "" {
			msg = "GitHub 拒绝：" + itoa(res.StatusCode)
		}
		return map[string]interface{}{"error": msg}
	}
	interval := int(numOf(j, "interval"))
	if interval < 5 {
		interval = 5
	}
	expires := int64(numOf(j, "expires_in"))
	if expires <= 0 {
		expires = 900
	}
	ghDeviceMu.Lock()
	ghDevice.deviceCode = str(j, "device_code")
	ghDevice.interval = interval
	ghDevice.expiresAt = time.Now().Add(time.Duration(expires) * time.Second).UnixMilli()
	ghDevice.clientId = cid
	ghDeviceMu.Unlock()
	return map[string]interface{}{
		"ok":              true,
		"userCode":        str(j, "user_code"),
		"verificationUri": orStr(str(j, "verification_uri"), "https://github.com/login/device"),
		"expiresIn":       expires,
		"interval":        interval,
	}
}

var reClientID = regexp.MustCompile(`^[A-Za-z0-9._-]{8,}$`)

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func ghDevicePoll() map[string]interface{} {
	ghDeviceMu.Lock()
	dev := ghDevice
	ghDeviceMu.Unlock()
	if dev.deviceCode == "" {
		return map[string]interface{}{"error": "请先点「开始授权」"}
	}
	if time.Now().UnixMilli() > dev.expiresAt {
resetGhDevice()
		return map[string]interface{}{"error": "验证码已过期（15 分钟），请重新开始授权"}
	}
	form := url.Values{}
	form.Set("client_id", dev.clientId)
	form.Set("device_code", dev.deviceCode)
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
	req, _ := http.NewRequest("POST", "https://github.com/login/oauth/access_token", strings.NewReader(form.Encode()))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", fetchUA)
	res, err := ghClient().Do(req)
	if err != nil {
		return map[string]interface{}{"error": ghNetError(err)}
	}
	defer res.Body.Close()
	var j map[string]interface{}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&j)
	if j == nil {
		j = map[string]interface{}{}
	}
	if str(j, "access_token") != "" {
		token := str(j, "access_token")
		info := ghRequest("/user", 12*time.Second)
		login := ""
		if info.OK {
			if m, ok := info.Data.(map[string]interface{}); ok {
				login = str(m, "login")
			}
		}
		addedAt := nowISO()
		_ = saveGhAuth(map[string]interface{}{
			"mode":         "token",
			"token":        token,
			"login":        login,
			"refreshToken": str(j, "refresh_token"),
			"expiresAt": func() interface{} {
				if str(j, "expires_in") != "" {
					return isoFromMillis(time.Now().Add(time.Duration(int64(numOf(j, "expires_in"))) * time.Second).UnixMilli())
				}
				return nil
			}(),
			"addedAt": addedAt,
		})
		rl := ghRequest("/rate_limit", 12*time.Second)
		coreLimit := int64(0)
		if rl.OK {
			if m, ok := rl.Data.(map[string]interface{}); ok {
				if res, ok := m["resources"].(map[string]interface{}); ok {
					if c, ok := res["core"].(map[string]interface{}); ok {
						coreLimit = int64(numOf(c, "limit"))
					}
				}
			}
		}
		if coreLimit > 0 && coreLimit < 1000 {
resetGhDevice()
			_ = saveGhAuth(map[string]interface{}{
				"mode":        "anon",
				"token":       token,
				"login":       login,
				"addedAt":     addedAt,
				"flaggedAt":   nowISO(),
				"flaggedNote": "core limit " + itoa64(coreLimit),
			})
			return map[string]interface{}{
				"error": "授权拿到了令牌（@" + login + "），但这个账号的 API 配额只有 " + itoa64(coreLimit) +
					" 次/小时（正常应为 5,000），说明账号被 GitHub 限制了（多半是 flagged as spammy）。已保持匿名模式：带着这个令牌反而会让搜索接口报 422。" +
					"建议到 support.github.com 申诉，或换一个正常使用的账号。",
			}
		}
resetGhDevice()
		discPushLog(map[string]interface{}{"type": "gh-auth", "login": login, "at": nowISO()})
		return map[string]interface{}{"ok": true, "login": login, "mask": maskToken(token)}
	}
	errCode := str(j, "error")
	switch errCode {
	case "authorization_pending":
		return map[string]interface{}{"pending": true}
	case "slow_down":
		ghDeviceMu.Lock()
		ghDevice.interval += 5
		iv := ghDevice.interval
		ghDeviceMu.Unlock()
		return map[string]interface{}{"pending": true, "slowDown": true, "interval": iv}
	case "expired_token", "token_expired":
resetGhDevice()
		return map[string]interface{}{"error": "验证码已过期，请重新开始授权"}
	case "access_denied":
resetGhDevice()
		return map[string]interface{}{"error": "你在 GitHub 上点了取消，授权已中止"}
	case "device_flow_disabled":
		return map[string]interface{}{"error": "这个 OAuth App 没有勾选「Enable Device Flow」，去应用设置里勾上再试"}
	case "incorrect_client_credentials":
		return map[string]interface{}{"error": "Client ID 不正确，请检查是否复制完整"}
	}
	msg := str(j, "error_description")
	if msg == "" {
		msg = errCode
	}
	if msg == "" {
		msg = "授权失败"
	}
	return map[string]interface{}{"error": msg}
}

func ghDevicePending() interface{} {
	ghDeviceMu.Lock()
	defer ghDeviceMu.Unlock()
	if ghDevice.deviceCode == "" {
		return nil
	}
	return map[string]interface{}{
		"expiresAt": isoFromMillis(ghDevice.expiresAt),
		"interval":  ghDevice.interval,
	}
}
