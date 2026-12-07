package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

/* ------------------------- 前台用户会话 ------------------------- */

const userCookieName = "user_token"

func pwKey() []byte {
	sum := sha256.Sum256([]byte("user-pw:" + getSecret()))
	return sum[:]
}

// encryptPassword 与 Node 的 AES-256-GCM 格式一致：v1:ivB64:tagB64:dataB64
func encryptPassword(plain string) string {
	key := pwKey()
	block, err := aes.NewCipher(key)
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		return ""
	}
	sealed := gcm.Seal(nil, iv, []byte(plain), nil)
	tag := sealed[len(sealed)-gcm.Overhead():]
	body := sealed[:len(sealed)-gcm.Overhead()]
	return "v1:" + base64.StdEncoding.EncodeToString(iv) + ":" +
		base64.StdEncoding.EncodeToString(tag) + ":" + base64.StdEncoding.EncodeToString(body)
}

func decryptPassword(blob string) string {
	if !strings.HasPrefix(blob, "v1:") {
		return ""
	}
	parts := strings.Split(blob, ":")
	if len(parts) != 4 {
		return ""
	}
	iv, err1 := base64.StdEncoding.DecodeString(parts[1])
	tag, err2 := base64.StdEncoding.DecodeString(parts[2])
	data, err3 := base64.StdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return ""
	}
	block, err := aes.NewCipher(pwKey())
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}
	sealed := append(append([]byte{}, data...), tag...)
	out, err := gcm.Open(nil, iv, sealed, nil)
	if err != nil {
		return ""
	}
	return string(out)
}

func userTokenOf(u map[string]interface{}) string {
	mac := hmac.New(sha256.New, []byte(getSecret()))
	mac.Write([]byte("user:" + str(u, "id") + ":" + str(u, "hash")))
	return hex.EncodeToString(mac.Sum(nil))
}

func userCookie(token string) string {
	return userCookieName + "=" + token + "; Path=/; HttpOnly; SameSite=Lax" + cookieSecureFlag() + "; Max-Age=7776000"
}

func currentUser(r *http.Request) map[string]interface{} {
	c, err := r.Cookie(userCookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	token, err := url.QueryUnescape(c.Value)
	if err != nil {
		token = c.Value
	}
	for _, u := range loadUsers() {
		if safeEqualHex(token, userTokenOf(u)) {
			return u
		}
	}
	return nil
}

func cleanFavorites(u map[string]interface{}) []interface{} {
	alive := map[string]bool{}
	for _, c := range loadConfigs() {
		alive[str(c, "id")] = true
	}
	out := []interface{}{}
	for _, v := range asSlice(u["favorites"]) {
		if s, ok := v.(string); ok && alive[s] {
			out = append(out, s)
		}
	}
	return out
}

/* ------------------------- 验证码 ------------------------- */

type captchaRec struct {
	Ans int
	Exp time.Time
}

var (
	captchaMu    sync.Mutex
	captchaStore = map[string]captchaRec{}
)

func handleCaptcha(w http.ResponseWriter, r *http.Request) {
	st := loadSettings()
	if !boolOf(st, "registerCaptcha") {
		sendJSON(w, 200, map[string]interface{}{"enabled": false})
		return
	}
	a := randInt(2, 9)
	b := randInt(2, 9)
	id := randHex(8)
	now := time.Now()
	captchaMu.Lock()
	captchaStore[id] = captchaRec{Ans: a + b, Exp: now.Add(5 * time.Minute)}
	if len(captchaStore) > 2000 {
		for k, v := range captchaStore {
			if now.After(v.Exp) {
				delete(captchaStore, k)
			}
		}
	}
	captchaMu.Unlock()
	sendJSON(w, 200, map[string]interface{}{
		"enabled": true, "id": id, "q": itoa(a) + " + " + itoa(b) + " = ?",
	})
}

/* ------------------------- 注册 / 登录 ------------------------- */

var (
	reUsername  = mustCompile(`^[A-Za-z0-9_]{3,20}$`)
	reEmailAddr2 = mustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	reQQ        = mustCompile(`^\d{5,12}$`)
)

func handleUserSendCode(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !hit("code:"+ip, 1, 8, time.Hour) {
		sendErr(w, 429, "获取验证码过于频繁，请稍后再试")
		return
	}
	s := loadSettings()
	if !boolOf(s, "emailVerify") || str(s, "smtpHost") == "" {
		sendErr(w, 400, "本站未启用邮箱验证")
		return
	}
	body := readBody(r, 8<<10)
	email := strings.TrimSpace(str(body, "email"))
	if !reEmailAddr2.MatchString(email) {
		sendErr(w, 400, "请先填写正确的邮箱地址")
		return
	}
	res, err := issueEmailCode(email)
	if err != nil {
		sendJSON(w, 502, map[string]interface{}{"error": "验证码发送失败：" + err.Error()})
		return
	}
	if e := str(res, "error"); e != "" {
		sendJSON(w, 429, map[string]interface{}{"error": e, "wait": res["wait"]})
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "cooldown": 60})
}

func handleSmtpTest(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	if !hit("smtptest:"+clientIP(r), 1, 5, 5*time.Minute) {
		sendErr(w, 429, "测试过于频繁，请稍后再试")
		return
	}
	body := readBody(r, 8<<10)
	to := strings.TrimSpace(str(body, "to"))
	if !reEmailAddr2.MatchString(to) {
		sendErr(w, 400, "收件邮箱格式不正确")
		return
	}
	s := loadSettings()
	pick := func(key string) interface{} {
		if v, ok := body[key]; ok && v != nil {
			return v
		}
		return s[key]
	}
	host := strings.TrimSpace(asString(pick("smtpHost")))
	user := strings.TrimSpace(asString(pick("smtpUser")))
	pass := asString(pick("smtpPass"))
	if pass == "" {
		pass = str(s, "smtpPass")
	}
	from := strings.TrimSpace(asString(pick("smtpFrom")))
	if from == "" {
		from = user
	}
	port := int(toNum(pick("smtpPort")))
	if port == 0 {
		port = 465
	}
	secure := pick("smtpSecure") != false
	cfg := smtpConfig{
		Host: host, Port: port, Secure: secure, User: user, Pass: pass, From: from, To: to,
		Subject: siteNameOf() + " SMTP 测试邮件",
		Text: "这是一封测试邮件。\n如果你收到它，说明邮件配置可用，可以在「功能设置」里开启「注册需要邮箱验证」。\n\n" +
			"发送时间：" + time.Now().Format("2006/1/2 15:04:05"),
	}
	if err := smtpSend(cfg); err != nil {
		sendJSON(w, 502, map[string]interface{}{"error": err.Error()})
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "to": to, "host": host, "port": port, "secure": secure})
}

func handleUserRegister(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !hit("reg:"+ip, 1, 12, time.Hour) {
		logAbuse(ip, "register-rate", "同一 IP 一小时内注册超过 12 次")
		sendErr(w, 429, "注册过于频繁，请稍后再试")
		return
	}
	body := readBody(r, 8<<10)

	st0 := loadSettings()
	if boolOf(st0, "registerCaptcha") {
		cid := str(body, "captchaId")
		captchaMu.Lock()
		rec, ok := captchaStore[cid]
		delete(captchaStore, cid)
		captchaMu.Unlock()
		if !ok || time.Now().After(rec.Exp) {
			logAbuse(ip, "register-captcha", "校验题过期或不存在")
			sendErr(w, 400, "校验题已过期，请刷新后重试")
			return
		}
		if int(numOf(body, "captcha")+0.5) != rec.Ans {
			logAbuse(ip, "register-captcha", "校验题答错")
			sendErr(w, 400, "校验题答案不正确")
			return
		}
	}

	username := strings.TrimSpace(str(body, "username"))
	password := str(body, "password")
	if !reUsername.MatchString(username) {
		sendErr(w, 400, "用户名需 3-20 位字母、数字或下划线")
		return
	}
	if len([]rune(password)) < 6 {
		sendErr(w, 400, "密码至少 6 位")
		return
	}
	qq := clipRunes(strings.TrimSpace(str(body, "qq")), 12)
	wechat := clipRunes(strings.TrimSpace(str(body, "wechat")), 40)
	email := clipRunes(strings.TrimSpace(str(body, "email")), 80)
	if qq != "" && !reQQ.MatchString(qq) {
		sendErr(w, 400, "QQ 号应为 5-12 位数字")
		return
	}
	if email != "" && !reEmailAddr2.MatchString(email) {
		sendErr(w, 400, "邮箱格式不正确")
		return
	}
	cfg := loadSettings()
	emailVerifyOn := boolOf(cfg, "emailVerify") && str(cfg, "smtpHost") != ""
	if emailVerifyOn {
		if email == "" {
			sendErr(w, 400, "本站开启了邮箱验证，请填写邮箱并获取验证码")
			return
		}
		if ok, msg := checkEmailCode(email, str(body, "code")); !ok {
			sendErr(w, 400, msg)
			return
		}
	}
	for _, u := range loadUsers() {
		if strings.EqualFold(str(u, "username"), username) {
			sendErr(w, 409, "该用户名已被注册")
			return
		}
	}

	salt := randHex(16)
	verified := ""
	if emailVerifyOn {
		verified = nowISO()
	}
	user := map[string]interface{}{
		"id": randHex(8), "username": username, "salt": salt,
		"hash": hashPass(password, salt), "pwEnc": encryptPassword(password),
		"qq": qq, "wechat": wechat, "email": email,
		"emailVerifiedAt": verified, "favorites": []interface{}{}, "createdAt": nowISO(),
	}
	editUsers(func(list []map[string]interface{}) []map[string]interface{} {
		return append(list, user)
	})

	sent, mailErr := false, "没有填写邮箱，未发送账号信息邮件"
	if email != "" {
		sent, mailErr = sendWelcomeMail(username, password, email)
	}
	sendJSON(w, 200, map[string]interface{}{
		"ok": true, "username": username, "favorites": []interface{}{},
		"mailSent": sent, "mailError": pickStr(!sent, mailErr, ""),
	}, "Set-Cookie", userCookie(userTokenOf(user)))
}

func handleUserLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !hit("ulogin:"+ip, 1, 15, 5*time.Minute) {
		sendErr(w, 429, "尝试过多，请 5 分钟后再试")
		return
	}
	body := readBody(r, 8<<10)
	username := strings.TrimSpace(str(body, "username"))
	password := str(body, "password")
	var found map[string]interface{}
	for _, u := range loadUsers() {
		if strings.EqualFold(str(u, "username"), username) {
			found = u
			break
		}
	}
	if found == nil || !safeEqualHex(hashPass(password, str(found, "salt")), str(found, "hash")) {
		sendErr(w, 401, "用户名或密码错误")
		return
	}
	if str(found, "pwEnc") == "" {
		enc := encryptPassword(password)
		editUsers(func(list []map[string]interface{}) []map[string]interface{} {
			for _, u := range list {
				if str(u, "id") == str(found, "id") {
					u["pwEnc"] = enc
				}
			}
			return list
		})
	}
	sendJSON(w, 200, map[string]interface{}{
		"ok": true, "username": str(found, "username"), "favorites": cleanFavorites(found),
	}, "Set-Cookie", userCookie(userTokenOf(found)))
}

func handleUserLogout(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, 200, map[string]interface{}{"ok": true},
		"Set-Cookie", userCookieName+"=; Path=/; HttpOnly; SameSite=Lax"+cookieSecureFlag()+"; Max-Age=0")
}

func handleUserMe(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		sendJSON(w, 200, map[string]interface{}{
			"authed": false, "username": "", "favorites": []interface{}{}, "autoDiscover": false,
		})
		return
	}
	ad, _ := u["autoDiscover"].(bool)
	sendJSON(w, 200, map[string]interface{}{
		"authed": true, "username": str(u, "username"), "favorites": cleanFavorites(u), "autoDiscover": ad,
	})
}

func handleUserAutoDiscover(w http.ResponseWriter, r *http.Request) {
	body := readBody(r, 4<<10)
	on := boolOf(body, "on")
	if u := currentUser(r); u != nil {
		editUsers(func(list []map[string]interface{}) []map[string]interface{} {
			for _, x := range list {
				if str(x, "id") == str(u, "id") {
					x["autoDiscover"] = on
				}
			}
			return list
		})
	}
	if !on {
		sendJSON(w, 200, map[string]interface{}{"ok": true, "autoDiscover": false, "triggered": false})
		return
	}
	if !hit("discover:"+clientIP(r), 1, 3, 10*time.Minute) {
		sendJSON(w, 200, map[string]interface{}{
			"ok": true, "autoDiscover": true, "triggered": false, "message": "触发太频繁，稍后再试",
		})
		return
	}
	st := loadSettings()
	min := int(numOf(st, "githubAutoDiscoverMin"))
	if min < 1 {
		min = 30
	}
	last := int64(0)
	if t, ok := parseJSDate(str(st, "githubAutoDiscoverAt")); ok {
		last = t
	}
	if last == 0 || time.Now().UnixMilli()-last >= int64(min)*60000 {
		go func() { _ = runAutoDiscover("user") }()
		sendJSON(w, 200, map[string]interface{}{
			"ok": true, "autoDiscover": true, "triggered": true, "message": "已开始自动获取有效镜像代理",
		})
		return
	}
	sendJSON(w, 200, map[string]interface{}{
		"ok": true, "autoDiscover": true, "triggered": false, "message": "最近刚获取过，稍后自动更新",
	})
}

func handleUserFavorite(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		sendErr(w, 401, "请先登录")
		return
	}
	body := readBody(r, 4<<10)
	id := str(body, "id")
	configs := loadConfigs()
	exists := false
	for _, c := range configs {
		if str(c, "id") == id {
			exists = true
			break
		}
	}
	if !exists {
		sendErr(w, 404, "该接口不存在（可能已被删除）")
		return
	}
	favorited := false
	var me map[string]interface{}
	editUsers(func(list []map[string]interface{}) []map[string]interface{} {
		for _, x := range list {
			if str(x, "id") != str(u, "id") {
				continue
			}
			me = x
			favs := asSlice(x["favorites"])
			idx := -1
			for i, v := range favs {
				if s, _ := v.(string); s == id {
					idx = i
					break
				}
			}
			if idx == -1 {
				favs = append(favs, id)
				favorited = true
			} else {
				favs = append(favs[:idx], favs[idx+1:]...)
			}
			x["favorites"] = favs
		}
		return list
	})
	if me == nil {
		sendErr(w, 401, "请先登录")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"favorited": favorited, "favorites": cleanFavorites(me)})
}

/* ------------------------- 后台收藏 ------------------------- */

func saveAdminFavIDs(ids []string) error {
	list := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		list = append(list, id)
	}
	return writeJSONFile(favF, list, 0o644)
}

func aliveConfigIDs() map[string]bool {
	out := map[string]bool{}
	for _, c := range loadConfigs() {
		out[str(c, "id")] = true
	}
	return out
}

func filterAlive(ids []string) []interface{} {
	alive := aliveConfigIDs()
	out := []interface{}{}
	for _, id := range ids {
		if alive[id] {
			out = append(out, id)
		}
	}
	return out
}

func handleAdminFavoritesGet(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ids": filterAlive(loadAdminFavIDs())})
}

func handleAdminFavoritesPost(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 4<<10)
	id := str(body, "id")
	if !aliveConfigIDs()[id] {
		sendErr(w, 404, "该接口不存在")
		return
	}
	ids := loadAdminFavIDs()
	idx := -1
	for i, v := range ids {
		if v == id {
			idx = i
			break
		}
	}
	favorited := idx == -1
	if favorited {
		ids = append(ids, id)
	} else {
		ids = append(ids[:idx], ids[idx+1:]...)
	}
	_ = saveAdminFavIDs(ids)
	sendJSON(w, 200, map[string]interface{}{"favorited": favorited, "ids": filterAlive(ids)})
}

/* ------------------------- 用户管理（后台） ------------------------- */

func handleUsersList(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	alive := aliveConfigIDs()
	items := []map[string]interface{}{}
	for _, u := range loadUsers() {
		favCount := 0
		for _, v := range asSlice(u["favorites"]) {
			if s, ok := v.(string); ok && alive[s] {
				favCount++
			}
		}
		role := str(u, "role")
		if role == "" {
			role = "user"
		}
		var perms interface{}
		if role == "admin" {
			perms = normalizePerms(u["perms"])
		}
		items = append(items, map[string]interface{}{
			"id": str(u, "id"), "username": str(u, "username"),
			"password": decryptPassword(str(u, "pwEnc")),
			"qq": str(u, "qq"), "wechat": str(u, "wechat"), "email": str(u, "email"),
			"verified": str(u, "emailVerifiedAt") != "",
			"favorites": favCount, "createdAt": u["createdAt"], "role": role, "perms": perms,
		})
	}
	sendJSON(w, 200, map[string]interface{}{"items": items})
}

func handleUserRole(w http.ResponseWriter, r *http.Request, id string) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	body := readBody(r, 4<<10)
	role := "user"
	if str(body, "role") == "admin" {
		role = "admin"
	}
	var outRole string
	var outPerms interface{}
	found := false
	editUsers(func(list []map[string]interface{}) []map[string]interface{} {
		for _, u := range list {
			if str(u, "id") != id {
				continue
			}
			found = true
			u["role"] = role
			if role == "admin" {
				u["perms"] = normalizePerms(body["perms"])
			} else {
				delete(u, "perms")
			}
			outRole = role
			outPerms = u["perms"]
		}
		return list
	})
	if !found {
		sendErr(w, 404, "用户不存在")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "role": outRole, "perms": outPerms})
}

func handleUserDelete(w http.ResponseWriter, r *http.Request, id string) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	var removedName string
	total := 0
	editUsers(func(list []map[string]interface{}) []map[string]interface{} {
		idx := findIndexByID(list, id)
		if idx == -1 {
			return list
		}
		removedName = str(list[idx], "username")
		list = append(list[:idx], list[idx+1:]...)
		total = len(list)
		return list
	})
	if removedName == "" {
		sendErr(w, 404, "用户不存在")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "username": removedName, "total": total})
}

func handleUserPassword(w http.ResponseWriter, r *http.Request, id string) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	body := readBody(r, 4<<10)
	password := str(body, "password")
	if len([]rune(password)) < 6 {
		sendErr(w, 400, "新密码至少 6 位")
		return
	}
	var name string
	editUsers(func(list []map[string]interface{}) []map[string]interface{} {
		for _, u := range list {
			if str(u, "id") != id {
				continue
			}
			salt := randHex(16)
			u["salt"] = salt
			u["hash"] = hashPass(password, salt)
			u["pwEnc"] = encryptPassword(password)
			name = str(u, "username")
		}
		return list
	})
	if name == "" {
		sendErr(w, 404, "用户不存在")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "username": name})
}

/* ------------------------- 小工具 ------------------------- */

func asString(v interface{}) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func toNum(v interface{}) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case string:
		n := 0.0
		for _, c := range strings.TrimSpace(x) {
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + float64(c-'0')
		}
		return n
	}
	return 0
}

func randInt(min, max int) int {
	if max <= min {
		return min
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max-min+1)))
	if err != nil {
		return min
	}
	return min + int(n.Int64())
}
