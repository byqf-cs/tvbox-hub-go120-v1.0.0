package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

/* ------------------------- 管理员账号 ------------------------- */

const (
	DEFAULT_USER = "admin"
	DEFAULT_PASS = "admin"
	COOKIE_NAME  = "admin_token"
)

var (
	authMu    sync.Mutex
	authCache map[string]interface{}
	secretMu  sync.Mutex
	secretVal string
)

var adminPermKeys = []string{"review", "viewConfigs", "editConfig", "deleteConfig", "check", "importExport", "manageSources"}

func defaultAdminPerms() map[string]interface{} {
	return map[string]interface{}{
		"review": true, "viewConfigs": true, "check": true,
		"editConfig": false, "deleteConfig": false, "importExport": false, "manageSources": false,
	}
}

func normalizePerms(p interface{}) map[string]interface{} {
	out := defaultAdminPerms()
	if m, ok := p.(map[string]interface{}); ok {
		for _, k := range adminPermKeys {
			if b, ok := m[k].(bool); ok {
				out[k] = b
			}
		}
	}
	return out
}

func loadAuth() map[string]interface{} {
	authMu.Lock()
	defer authMu.Unlock()
	if authCache != nil {
		return authCache
	}
	var a map[string]interface{}
	if err := readJSONFile(authF, &a); err == nil && a != nil && str(a, "hash") != "" {
		authCache = a
		return a
	}

	// 首次初始化管理员账号：
	// 云服务器（VPS）公网部署时，默认 admin/admin 等于裸奔，这里允许用环境变量
	// ADMIN_PASSWORD 或 config.ini 里的 admin_password 设初始密码；
	// 都没设置时才退回默认 admin/admin（本地单机场景）。
	pass := DEFAULT_PASS
	if env := strings.TrimSpace(os.Getenv("ADMIN_PASSWORD")); env != "" {
		pass = env
	} else if appCfg != nil && strings.TrimSpace(appCfg.AdminPassword) != "" {
		pass = strings.TrimSpace(appCfg.AdminPassword)
	}
	salt := randHex(16)
	a = map[string]interface{}{
		"username":  DEFAULT_USER,
		"salt":      salt,
		"hash":      hashPass(pass, salt),
		"changed":   pass != DEFAULT_PASS, // 用环境变量设过密码即视为已改，避免一直提示"默认密码"
		"updatedAt": nowISO(),
	}
	_ = writeJSONFile(authF, a, 0o600)
	authCache = a
	if pass == DEFAULT_PASS {
		log.Printf("[安全] 正在使用默认账号 admin/admin，公网部署请立即登录后台修改密码")
	}
	return a
}

func saveAuth(a map[string]interface{}) error {
	authMu.Lock()
	defer authMu.Unlock()
	if err := writeJSONFile(authF, a, 0o600); err != nil {
		return err
	}
	authCache = a
	return nil
}

func safeEqualHex(a, b string) bool {
	ba, err1 := hex.DecodeString(a)
	bb, err2 := hex.DecodeString(b)
	if err1 != nil || err2 != nil || len(ba) == 0 || len(ba) != len(bb) {
		return false
	}
	return subtle.ConstantTimeCompare(ba, bb) == 1
}

/* ------------------------- 会话令牌 ------------------------- */

func getSecret() string {
	secretMu.Lock()
	defer secretMu.Unlock()
	if secretVal != "" {
		return secretVal
	}
	if b, err := os.ReadFile(secretF); err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			secretVal = s
			return s
		}
	}
	secretVal = randHex(32)
	_ = os.WriteFile(secretF, []byte(secretVal), 0o600)
	return secretVal
}

func signSession(payload map[string]interface{}) string {
	b, _ := json.Marshal(payload)
	body := b64urlEncode(b)
	mac := hmac.New(sha256.New, []byte(getSecret()))
	mac.Write([]byte(body))
	return body + "." + b64urlEncode(mac.Sum(nil))
}

func verifySession(token string) map[string]interface{} {
	dot := strings.Index(token, ".")
	if dot <= 0 || dot >= len(token)-1 {
		return nil
	}
	body, sig := token[:dot], token[dot+1:]
	mac := hmac.New(sha256.New, []byte(getSecret()))
	mac.Write([]byte(body))
	expect := b64urlEncode(mac.Sum(nil))
	if len(sig) != len(expect) || subtle.ConstantTimeCompare([]byte(sig), []byte(expect)) != 1 {
		return nil
	}
	raw, err := b64urlDecode(body)
	if err != nil {
		return nil
	}
	var m map[string]interface{}
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func cookieSecureFlag() string {
	if b, _ := loadSettings()["cookieSecure"].(bool); b {
		return "; Secure"
	}
	return ""
}

func authCookie(token string) string {
	return COOKIE_NAME + "=" + token + "; Path=/; HttpOnly; SameSite=Lax" + cookieSecureFlag() + "; Max-Age=2592000"
}

func principalOf(r *http.Request) map[string]interface{} {
	token := ""
	if c, err := r.Cookie(COOKIE_NAME); err == nil {
		token = c.Value
	}
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-Admin-Token"))
	}
	if token == "" {
		return nil
	}
	return verifySession(token)
}

func isAuthed(r *http.Request) bool { return principalOf(r) != nil }

func isSystemAdmin(r *http.Request) bool {
	p := principalOf(r)
	return p != nil && str(p, "sub") == "system"
}

func hasPerm(r *http.Request, perm string) bool {
	p := principalOf(r)
	if p == nil {
		return false
	}
	if str(p, "sub") == "system" {
		return true
	}
	perms, _ := p["perms"].(map[string]interface{})
	if perms == nil {
		return false
	}
	b, _ := perms[perm].(bool)
	return b
}

func issueToken() string { return signSession(map[string]interface{}{"sub": "system"}) }

/* ------------------------- 处理函数 ------------------------- */

func handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r)
	if p == nil {
		sendJSON(w, 200, map[string]interface{}{"authed": false, "kind": nil, "username": "", "defaultPassword": false})
		return
	}
	if str(p, "sub") == "system" {
		a := loadAuth()
		ch, _ := a["changed"].(bool)
		sendJSON(w, 200, map[string]interface{}{
			"authed": true, "kind": "system", "username": str(a, "username"),
			"defaultPassword": !ch, "perms": nil,
		})
		return
	}
	sendJSON(w, 200, map[string]interface{}{
		"authed": true, "kind": "admin", "username": str(p, "username"),
		"defaultPassword": false, "perms": normalizePerms(p["perms"]),
	})
}

func handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !hit("login:"+ip, 1, 10, 5*time.Minute) {
		sendErr(w, 429, "登录尝试过多，请 5 分钟后再试")
		return
	}
	body := readBody(r, 8*1024)
	user := strings.TrimSpace(str(body, "username"))
	pass := str(body, "password")

	a := loadAuth()
	if strings.EqualFold(user, str(a, "username")) && safeEqualHex(hashPass(pass, str(a, "salt")), str(a, "hash")) {
		ch, _ := a["changed"].(bool)
		sendJSON(w, 200, map[string]interface{}{
			"ok": true, "kind": "system", "username": str(a, "username"), "defaultPassword": !ch,
		}, "Set-Cookie", authCookie(issueToken()))
		return
	}
	for _, u := range loadUsers() {
		if str(u, "role") != "admin" || !strings.EqualFold(user, str(u, "username")) {
			continue
		}
		if safeEqualHex(hashPass(pass, str(u, "salt")), str(u, "hash")) {
			perms := normalizePerms(u["perms"])
			tok := signSession(map[string]interface{}{
				"sub": "admin", "uid": str(u, "id"), "username": str(u, "username"), "perms": perms,
			})
			sendJSON(w, 200, map[string]interface{}{
				"ok": true, "kind": "admin", "username": str(u, "username"), "perms": perms,
			}, "Set-Cookie", authCookie(tok))
			return
		}
	}
	sendErr(w, 401, "账号或密码错误")
}

func handleLogout(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, 200, map[string]interface{}{"ok": true},
		"Set-Cookie", COOKIE_NAME+"=; Path=/; HttpOnly; SameSite=Lax"+cookieSecureFlag()+"; Max-Age=0")
}

func handlePassword(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	body := readBody(r, 8*1024)
	a := loadAuth()
	if !safeEqualHex(hashPass(str(body, "oldPassword"), str(a, "salt")), str(a, "hash")) {
		sendErr(w, 400, "当前密码不正确")
		return
	}
	nextUser := strings.TrimSpace(str(body, "username"))
	if nextUser == "" {
		nextUser = str(a, "username")
	}
	nextPass := str(body, "password")
	if !validUsername(nextUser) {
		sendErr(w, 400, "用户名需 2-24 位，仅字母数字 _ . @ -")
		return
	}
	if len([]rune(nextPass)) < 4 {
		sendErr(w, 400, "新密码至少 4 位")
		return
	}
	salt := randHex(16)
	_ = saveAuth(map[string]interface{}{
		"username": nextUser, "salt": salt, "hash": hashPass(nextPass, salt),
		"changed": true, "updatedAt": nowISO(),
	})
	sendJSON(w, 200, map[string]interface{}{"ok": true, "username": nextUser},
		"Set-Cookie", authCookie(issueToken()))
}

func validUsername(s string) bool {
	n := len([]rune(s))
	if n < 2 || n > 24 {
		return false
	}
	for _, c := range s {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '@' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}
