package main

import (
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

/* ------------------------- 时间工具 ------------------------- */

var reHhMm = regexp.MustCompile(`^(\d{1,2}):(\d{1,2})$`)

func parseHhMm(s string) (int, bool) {
	m := reHhMm.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	h := atoi(m[1])
	mi := atoi(m[2])
	if h < 0 || h > 23 || mi < 0 || mi > 59 {
		return 0, false
	}
	return h*60 + mi, true
}

func intIn(v interface{}, def, min_, max_ int) int {
	var n int
	switch x := v.(type) {
	case float64:
		n = int(x)
	case int:
		n = x
	case string:
		n = atoi(x)
	default:
		return def
	}
	if n < min_ || n > max_ {
		return def
	}
	return n
}

/* ------------------------- 调度 ------------------------- */

var (
	discTimerMu sync.Mutex
	discTimer   *time.Timer
)

func discClearTimer() {
	discTimerMu.Lock()
	if discTimer != nil {
		discTimer.Stop()
		discTimer = nil
	}
	discTimerMu.Unlock()
}

func discNextAutoAt(cfg map[string]interface{}, lastIso string, nowMs int64) int64 {
	daily, hasDaily := parseHhMm(str(cfg, "dailyAt"))
	interval := int64(numOf(cfg, "intervalMin")) * 60000
	now := time.UnixMilli(nowMs)
	anchorOf := func(base time.Time) int64 {
		if !hasDaily {
			return time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, base.Location()).UnixMilli()
		}
		return time.Date(base.Year(), base.Month(), base.Day(), daily/60, daily%60, 0, 0, base.Location()).UnixMilli()
	}
	todayAnchor := anchorOf(now)
	tomorrowAnchor := todayAnchor + 86400000
	if lastIso == "" {
		if todayAnchor > nowMs {
			return todayAnchor
		}
		return tomorrowAnchor
	}
	last, _ := parseJSDate(lastIso)
	if interval == 0 {
		if todayAnchor > nowMs {
			return todayAnchor
		}
		return tomorrowAnchor
	}
	next := last + interval
	for _, a := range []int64{todayAnchor, tomorrowAnchor} {
		if a > last && a <= next {
			next = a
			break
		}
	}
	if next < nowMs {
		next = nowMs + 1000
	}
	return next
}

func discScheduleNext() {
	discClearTimer()
	d := loadDiscover()
	st, _ := d["state"].(map[string]interface{})
	if str(st, "mode") != "auto" {
		return
	}
	cfg, _ := d["config"].(map[string]interface{})
	next := discNextAutoAt(cfg, str(st, "lastRoundAt"), time.Now().UnixMilli())
	editDiscover(func(dd map[string]interface{}) map[string]interface{} {
		s2, _ := dd["state"].(map[string]interface{})
		s2["nextRunAt"] = isoFromMillis(next)
		dd["state"] = s2
		return dd
	})
	wait := next - time.Now().UnixMilli()
	if wait < 1000 {
		wait = 1000
	}
	discTimerMu.Lock()
	discTimer = time.AfterFunc(time.Duration(wait)*time.Millisecond, func() {
		cur := loadDiscover()
		cs, _ := cur["state"].(map[string]interface{})
		if str(cs, "mode") != "auto" {
			return
		}
		runDiscoverRound("auto")
		discScheduleNext()
	})
	discTimerMu.Unlock()
}

func discManualTick() {
	discClearTimer()
	d := loadDiscover()
	st, _ := d["state"].(map[string]interface{})
	if str(st, "mode") != "manual" {
		return
	}
	phase, _, _, _, result, _ := discRunSnapshot()
	if phase == "awaiting" && result != nil {
		discTimerMu.Lock()
		discTimer = time.AfterFunc(5*time.Minute, func() { discManualTick() })
		discTimerMu.Unlock()
		return
	}
	runDiscoverRound("manual")
	cur := loadDiscover()
	cs, _ := cur["state"].(map[string]interface{})
	if str(cs, "mode") != "manual" {
		return
	}
	cfg, _ := cur["config"].(map[string]interface{})
	interval := int64(numOf(cfg, "intervalMin")) * 60000
	if interval == 0 {
		editDiscover(func(dd map[string]interface{}) map[string]interface{} {
			s2, _ := dd["state"].(map[string]interface{})
			s2["nextRunAt"] = nil
			dd["state"] = s2
			return dd
		})
		return
	}
	next := time.Now().Add(time.Duration(interval) * time.Millisecond).UnixMilli()
	editDiscover(func(dd map[string]interface{}) map[string]interface{} {
		s2, _ := dd["state"].(map[string]interface{})
		s2["nextRunAt"] = isoFromMillis(next)
		dd["state"] = s2
		return dd
	})
	discTimerMu.Lock()
	discTimer = time.AfterFunc(time.Duration(interval)*time.Millisecond, func() { discManualTick() })
	discTimerMu.Unlock()
}

/* ------------------------- 启动 / 停止 ------------------------- */

func discStart(mode string) map[string]interface{} {
	phase, _, _, _, _, _ := discRunSnapshot()
	if phase == "running" {
		return map[string]interface{}{"error": "正在运行中，请先停止"}
	}
	d := loadDiscover()
	st, _ := d["state"].(map[string]interface{})
	wasAuto := str(st, "mode") == "auto"
	if mode == "manual" {
		editDiscover(func(dd map[string]interface{}) map[string]interface{} {
			s2, _ := dd["state"].(map[string]interface{})
			s2["mode"] = "manual"
			s2["phase"] = "running"
			s2["pausedAuto"] = wasAuto || boolOf(s2, "pausedAuto")
			s2["manualRounds"] = float64(0)
			dd["state"] = s2
			return dd
		})
		discClearTimer()
		discManualTick()
		return map[string]interface{}{"ok": true, "mode": "manual"}
	}
	editDiscover(func(dd map[string]interface{}) map[string]interface{} {
		s2, _ := dd["state"].(map[string]interface{})
		s2["mode"] = "auto"
		s2["phase"] = "idle"
		s2["pausedAuto"] = false
		dd["state"] = s2
		return dd
	})
	discScheduleNext()
	return map[string]interface{}{"ok": true, "mode": "auto"}
}

func discStop() map[string]interface{} {
	discClearTimer()
	phase, _, _, _, _, _ := discRunSnapshot()
	if phase == "running" {
		discRun.mu.Lock()
		discRun.stop = true
		discRun.phase = "stopping"
		discRun.mu.Unlock()
		editDiscover(func(dd map[string]interface{}) map[string]interface{} {
			s2, _ := dd["state"].(map[string]interface{})
			s2["mode"] = "off"
			s2["phase"] = "stopping"
			s2["nextRunAt"] = nil
			dd["state"] = s2
			return dd
		})
		return map[string]interface{}{"ok": true, "stopping": true}
	}
	discRun.mu.Lock()
	discRun.phase = "idle"
	discRun.stop = false
	discRun.mu.Unlock()
	editDiscover(func(dd map[string]interface{}) map[string]interface{} {
		s2, _ := dd["state"].(map[string]interface{})
		s2["mode"] = "off"
		s2["phase"] = "idle"
		s2["nextRunAt"] = nil
		dd["state"] = s2
		return dd
	})
	return map[string]interface{}{"ok": true, "stopping": false}
}

/* ------------------------- 视图 ------------------------- */

func discView() map[string]interface{} {
	d := loadDiscover()
	cfg, _ := d["config"].(map[string]interface{})
	dstate, _ := d["state"].(map[string]interface{})
	auth := loadGhAuth()
	keep, show := discLogLimits()

	allLog, _ := d["log"].([]interface{})
	if len(allLog) > keep {
		allLog = allLog[len(allLog)-keep:]
	}

	phase, trigger, lastError, progress, result, _ := discRunSnapshot()

	state := copyMapStr(dstate)
	state["phase"] = phase
	state["trigger"] = trigger
	state["progress"] = progress
	state["lastError"] = lastError
	state["running"] = phase == "running" || phase == "stopping"

	quota := ghQuotaSnapshot()
	clientID := strings.TrimSpace(str(cfg, "ghClientId"))
	if clientID == "" {
		clientID = ghBuiltinClientID
	}
	tokenIneffective := false
	if str(auth, "mode") == "token" && quota.Core.Limit != nil && *quota.Core.Limit > 0 && *quota.Core.Limit < 1000 {
		tokenIneffective = true
	}

	gh := map[string]interface{}{
		"mode":             str(auth, "mode"),
		"login":            str(auth, "login"),
		"mask":             maskToken(str(auth, "token")),
		"clientIdSet":      strings.TrimSpace(clientID) != "",
		"quota":            quota,
		"flagged":          str(auth, "flaggedAt") != "" || ghFlagActive(),
		"flaggedAt":        str(auth, "flaggedAt"),
		"tokenIneffective": tokenIneffective,
		"pending":          ghDevicePending(),
	}

	logView := []interface{}{}
	for i := len(allLog) - 1; i >= 0; i-- {
		logView = append(logView, allLog[i])
		if len(logView) >= show {
			break
		}
	}

	return map[string]interface{}{
		"config":    cfg,
		"state":     state,
		"result":    result,
		"gh":        gh,
		"logLimits": map[string]interface{}{"keep": keep, "show": show},
		"logTotal":  len(allLog),
		"log":       logView,
	}
}

func discSaveConfig(body map[string]interface{}) map[string]interface{} {
	d := loadDiscover()
	cur, _ := d["config"].(map[string]interface{})
	next := copyMapStr(cur)

	if v, ok := body["keywords"]; ok {
		var arr []string
		switch x := v.(type) {
		case []interface{}:
			for _, e := range x {
				if s, ok := e.(string); ok {
					s = strings.TrimSpace(s)
					if s != "" {
						arr = append(arr, s)
					}
				}
			}
		case string:
			arr = strings.FieldsFunc(x, func(r rune) bool {
				return r == '\n' || r == ',' || r == ';' || r == '，' || r == '；'
			})
			for i := range arr {
				arr[i] = strings.TrimSpace(arr[i])
			}
		}
		if len(arr) > 12 {
			arr = arr[:12]
		}
		if len(arr) == 0 {
			return map[string]interface{}{"error": "关键词不能为空"}
		}
		kw := make([]interface{}, len(arr))
		for i, s := range arr {
			kw[i] = s
		}
		next["keywords"] = kw
	}
	if v, ok := body["combine"]; ok {
		if str(map[string]interface{}{"v": v}, "v") == "pair" {
			next["combine"] = "pair"
		} else {
			next["combine"] = "single"
		}
	}
	if v, ok := body["dailyAt"]; ok {
		s := str(map[string]interface{}{"v": v}, "v")
		if _, ok2 := parseHhMm(s); !ok2 {
			return map[string]interface{}{"error": "每日时间格式应为 HH:MM"}
		}
		next["dailyAt"] = s
	}
	if v, ok := body["intervalMin"]; ok {
		next["intervalMin"] = float64(intIn(v, 360, 0, 10080))
	}
	if v, ok := body["savePages"]; ok {
		next["savePages"] = v
	}
	if v, ok := body["autoImport"]; ok {
		next["autoImport"] = v
	}
	if v, ok := body["useWebSearch"]; ok {
		next["useWebSearch"] = v
	}
	if v, ok := body["maxQueries"]; ok {
		next["maxQueries"] = float64(intIn(v, 8, 1, 40))
	}
	if v, ok := body["maxPages"]; ok {
		next["maxPages"] = float64(intIn(v, 40, 1, 200))
	}
	if v, ok := body["maxApis"]; ok {
		next["maxApis"] = float64(intIn(v, 120, 1, 600))
	}
	if v, ok := body["timeoutMin"]; ok {
		next["timeoutMin"] = float64(intIn(v, 8, 1, 60))
	}
	if v, ok := body["skipDays"]; ok {
		next["skipDays"] = float64(intIn(v, 7, 0, 365))
	}
	if v, ok := body["extraBlock"]; ok {
		next["extraBlock"] = clipRunes(str(map[string]interface{}{"v": v}, "v"), 500)
	}
	if v, ok := body["ghClientId"]; ok {
		s := strings.TrimSpace(str(map[string]interface{}{"v": v}, "v"))
		if s != "" && !reClientID.MatchString(s) {
			return map[string]interface{}{"error": "Client ID 格式不对（应为一串字母数字，不要带空格）"}
		}
		next["ghClientId"] = s
	}

	editDiscover(func(dd map[string]interface{}) map[string]interface{} {
		dd["config"] = next
		return dd
	})
	cur2 := loadDiscover()
	if s, _ := cur2["state"].(map[string]interface{}); str(s, "mode") == "auto" {
		discScheduleNext()
	}
	return map[string]interface{}{"ok": true, "config": next}
}

func discCommit(body map[string]interface{}) map[string]interface{} {
	_, _, _, _, result, _ := discRunSnapshot()
	res := result
	if res == nil {
		return map[string]interface{}{"error": "没有待确认的结果，请先跑一轮"}
	}
	pages, _ := res["pages"].([]map[string]interface{})
	if pages == nil {
		return map[string]interface{}{"error": "没有待确认的结果，请先跑一轮"}
	}
	if b, _ := res["running"].(bool); b {
		return map[string]interface{}{"error": "本轮还在跑，等跑完再保存"}
	}
	wantAll := boolOf(body, "all")
	pickPages := map[string]bool{}
	if arr, ok := body["pages"].([]interface{}); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok {
				pickPages[normUrl(s)] = true
			}
		}
	}
	pickApis := map[string]bool{}
	if arr, ok := body["apis"].([]interface{}); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok {
				pickApis[normUrl(s)] = true
			}
		}
	}
	pagesSaved := 0
	added := 0
	savedPages := []interface{}{}
	savedApis := []interface{}{}
	for _, p := range pages {
		takePage := wantAll && numOf(p, "usableNew") > 0 || pickPages[normUrl(str(p, "url"))]
		var usable []map[string]interface{}
		if arr, ok := p["apis"].([]interface{}); ok {
			for _, x := range arr {
				xm, _ := x.(map[string]interface{})
				if boolOf(xm, "ok") && boolOf(xm, "isNew") {
					usable = append(usable, xm)
				}
			}
		}
		var takeApis []map[string]interface{}
		if wantAll {
			takeApis = usable
		} else {
			for _, a := range usable {
				if pickApis[normUrl(str(a, "url"))] {
					takeApis = append(takeApis, a)
				}
			}
		}
		if takePage && !boolOf(p, "inSources") {
			if discSavePageToSources(str(p, "url"), str(p, "title"), str(p, "keyword")) {
				p["saved"] = true
				pagesSaved++
				savedPages = append(savedPages, map[string]interface{}{"url": str(p, "url"), "title": str(p, "title"), "keyword": str(p, "keyword")})
			}
		}
		if len(takeApis) > 0 {
			var picked []map[string]interface{}
			for _, a := range takeApis {
				picked = append(picked, map[string]interface{}{"name": str(a, "name"), "url": str(a, "url")})
			}
			got := discSaveApis(picked, str(p, "url"))
			added += len(got)
			for _, g := range got {
				savedApis = append(savedApis, map[string]interface{}{"url": str(g, "url"), "name": str(g, "name"), "from": str(p, "url")})
			}
			for _, a := range takeApis {
				a["isNew"] = false
			}
		}
	}
	discRun.mu.Lock()
	discRun.phase = "idle"
	if res != nil {
		if lk, ok := res["logKey"].(string); ok && lk != "" {
			editDiscover(func(dd map[string]interface{}) map[string]interface{} {
				if arr, ok := dd["log"].([]interface{}); ok {
					for _, x := range arr {
						if xm, ok2 := x.(map[string]interface{}); ok2 && str(xm, "id") == lk {
							xm["savedPages"] = savedPages
							xm["savedApis"] = savedApis
							xm["pendingConfirm"] = false
							xm["confirmedAt"] = nowISO()
							xm["pagesSaved"] = int(numOf(xm, "pagesSaved")) + len(savedPages)
							xm["added"] = int(numOf(xm, "added")) + added
						}
					}
				}
				return dd
			})
		}
	}
	discRun.mu.Unlock()
	return map[string]interface{}{"ok": true, "pagesSaved": pagesSaved, "added": added}
}

func discSkip() map[string]interface{} {
	discRun.mu.Lock()
	discRun.result = nil
	if discRun.phase == "awaiting" {
		discRun.phase = "idle"
	}
	discRun.mu.Unlock()
	return map[string]interface{}{"ok": true}
}

/* ------------------------- handler ------------------------- */

func handleDiscoverGet(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	sendJSON(w, 200, discView())
}

func handleDiscoverConfig(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	b := readBody(r, 32<<10)
	res := discSaveConfig(b)
	if e := str(res, "error"); e != "" {
		sendErr(w, 400, e)
		return
	}
	sendJSON(w, 200, discView())
}

func handleDiscoverStart(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	b := readBody(r, 4<<10)
	mode := str(b, "mode")
	if mode != "manual" {
		mode = "auto"
	}
	res := discStart(mode)
	if e := str(res, "error"); e != "" {
		sendErr(w, 429, e)
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "mode": mode, "view": discView()})
}

func handleDiscoverStop(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	res := discStop()
	sendJSON(w, 200, map[string]interface{}{"ok": true, "stopping": boolOf(res, "stopping"), "view": discView()})
}

func handleDiscoverCommit(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	b := readBody(r, 64<<10)
	res := discCommit(b)
	if e := str(res, "error"); e != "" {
		sendErr(w, 400, e)
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "pagesSaved": numOf(res, "pagesSaved"), "added": numOf(res, "added"), "view": discView()})
}

func handleDiscoverLogDelete(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	b := readBody(r, 64<<10)
	res := discDeleteLog(b)
	if e := str(res, "error"); e != "" {
		sendErr(w, 400, e)
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "removed": numOf(res, "removed"), "view": discView()})
}

func handleDiscoverSkip(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	discSkip()
	sendJSON(w, 200, map[string]interface{}{"ok": true, "view": discView()})
}

func handleDiscoverGh(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if r.Method == "GET" {
		sendJSON(w, 200, discView()["gh"])
		return
	}
	b := readBody(r, 8<<10)
	if str(b, "mode") == "anon" {
		prev := loadGhAuth()
		_ = saveGhAuth(map[string]interface{}{
			"mode": "anon", "token": "", "login": "", "addedAt": nowISO(),
			"flaggedAt": str(prev, "flaggedAt"), "flaggedNote": str(prev, "flaggedNote"),
		})
		sendJSON(w, 200, discView()["gh"])
		return
	}
	if str(b, "mode") == "token" {
		token := strings.TrimSpace(str(b, "token"))
		if !regexp.MustCompile(`^[A-Za-z0-9_]{20,}$`).MatchString(token) {
			sendErr(w, 400, "令牌格式不对（应以 ghp_ / gho_ / github_pat_ 开头）")
			return
		}
		prev := loadGhAuth()
		_ = saveGhAuth(copyMapStr(prev))
		// 先带上令牌验证身份
		next := copyMapStr(prev)
		next["mode"] = "token"
		next["token"] = token
		next["addedAt"] = nowISO()
		_ = saveGhAuth(next)
		info := ghRequest("/user", 12*time.Second)
		if !info.OK {
			_ = saveGhAuth(map[string]interface{}{"mode": "anon", "token": "", "login": ""})
			sendErr(w, 400, "令牌验证失败："+info.Error)
			return
		}
		login := ""
		if m, ok := info.Data.(map[string]interface{}); ok {
			login = str(m, "login")
		}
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
			_ = saveGhAuth(map[string]interface{}{
				"mode": "anon", "token": token, "login": login,
				"addedAt": str(prev, "addedAt"), "flaggedAt": nowISO(), "flaggedNote": "core limit " + itoa64(coreLimit),
			})
			sendErr(w, 400, "令牌本身有效（@"+login+"），但这个账号的 API 配额只有 "+itoa64(coreLimit)+
				" 次/小时（正常应为 5,000），说明账号被 GitHub 限制了（多半是 flagged as spammy）。已保持匿名模式：带着这个令牌反而会让搜索接口报 422。"+
				"建议到 support.github.com 申诉，或换一个正常使用的账号重新生成令牌。")
			return
		}
		ghFlagMu.Lock()
		ghFlagOn.active = false
		ghFlagMu.Unlock()
		_ = saveGhAuth(map[string]interface{}{
			"mode": "token", "token": token, "login": login, "addedAt": nowISO(), "flaggedAt": "", "flaggedNote": "",
		})
		sendJSON(w, 200, discView()["gh"])
		return
	}
	sendErr(w, 400, "mode 只能是 anon 或 token")
}

func handleDiscoverGhDevice(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	b := readBody(r, 4<<10)
	action := str(b, "action")
	if action == "poll" {
		res := ghDevicePoll()
		if e := str(res, "error"); e != "" {
			sendErr(w, 400, e)
			return
		}
		if _, ok := res["pending"].(bool); ok {
			sendJSON(w, 200, map[string]interface{}{"pending": true, "view": discView()})
			return
		}
		sendJSON(w, 200, map[string]interface{}{"ok": true, "login": str(res, "login"), "mask": str(res, "mask"), "view": discView()})
		return
	}
	res := ghDeviceStart()
	if e := str(res, "error"); e != "" {
		sendErr(w, 400, e)
		return
	}
	sendJSON(w, 200, res)
}

func handleDiscoverGhRate(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	r2 := ghRequest("/rate_limit", 12*time.Second)
	if r2.OK {
		if m, ok := r2.Data.(map[string]interface{}); ok {
			if res, ok := m["resources"].(map[string]interface{}); ok {
				for _, k := range []string{"core", "search", "code_search"} {
					if c, ok := res[k].(map[string]interface{}); ok {
						b := ghQuotaBucket{
							Limit:     intOr(""),
							Remaining: intOr(""),
							Reset:     int(numOf(c, "reset")),
						}
						if v, ok := c["limit"].(float64); ok {
							iv := int(v)
							b.Limit = &iv
						}
						if v, ok := c["remaining"].(float64); ok {
							iv := int(v)
							b.Remaining = &iv
						}
						ghQuotaMu.Lock()
						switch k {
						case "search":
							ghQuotaCur.Search = b
						case "code_search":
							ghQuotaCur.CodeSearch = b
						default:
							ghQuotaCur.Core = b
						}
						ghQuotaCur.At = time.Now().UnixMilli()
						ghQuotaMu.Unlock()
					}
				}
			}
		}
	}
	sendJSON(w, 200, map[string]interface{}{"ok": r2.OK, "error": r2.Error, "quota": ghQuotaSnapshot()})
}

func handleGhMirrorSort(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	st := loadSettings()
	cur := ghMirrorsOf(st)
	var target []map[string]interface{}
	for _, m := range cur {
		if boolOf(m, "enabled") || !boolOf(m, "enabled") && m["enabled"] == nil {
			target = append(target, m)
		}
	}
	if len(target) == 0 {
		sendErr(w, 400, "没有启用中的镜像可检测")
		return
	}
	var list []map[string]interface{}
	for _, m := range target {
		list = append(list, map[string]interface{}{"tpl": str(m, "tpl"), "label": str(m, "label")})
	}
	results := testMirrorPool(list, 6)
	byTpl := map[string]map[string]interface{}{}
	for _, r := range results {
		byTpl[str(r, "tpl")] = r
	}
	sort.SliceStable(target, func(a, b int) bool {
		oa := int64(1) << 60
		ob := int64(1) << 60
		if ra, ok := byTpl[str(target[a], "tpl")]; ok && boolOf(ra, "ok") {
			oa = int64(numOf(ra, "ms"))
		}
		if rb, ok := byTpl[str(target[b], "tpl")]; ok && boolOf(rb, "ok") {
			ob = int64(numOf(rb, "ms"))
		}
		return oa < ob
	})
	var disabled []map[string]interface{}
	for _, m := range cur {
		if b, ok := m["enabled"].(bool); ok && !b {
			disabled = append(disabled, m)
		}
	}
	merged := normalizeGhMirrors(toIfaceSlice(append(target, disabled...)))
	st["githubMirrors"] = merged
	_ = saveSettings(st)
	ok := 0
	for _, r := range results {
		if boolOf(r, "ok") {
			ok++
		}
	}
	sendJSON(w, 200, map[string]interface{}{
		"tested": len(results), "ok": ok, "results": results, "githubMirrors": ghMirrorsOf(loadSettings()),
	})
}

func toIfaceSlice(m []map[string]interface{}) []interface{} {
	out := make([]interface{}, len(m))
	for i, v := range m {
		out[i] = v
	}
	return out
}

func handleGhMirrorTest(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	b := readBody(r, 4<<10)
	tpl := strings.TrimSpace(str(b, "tpl"))
	if tpl == "" || !reHasHTTP.MatchString(tpl) {
		sendErr(w, 400, "请填写 http(s) 开头的代理地址")
		return
	}
	target := applyMirrorTpl(tpl, "https://raw.githubusercontent.com/torvalds/linux/master/README")
	t0 := time.Now()
	res := fetchPageOnce(target, 8*time.Second)
	ms := time.Since(t0).Milliseconds()
	if res.Error != "" {
		sendJSON(w, 200, map[string]interface{}{"ok": false, "url": target, "error": res.Error, "ms": ms})
		return
	}
	looksRight := strings.Contains(strings.ToLower(res.Text), "linux")
	sendJSON(w, 200, map[string]interface{}{
		"ok": looksRight, "url": target, "ms": ms,
		"error": func() string {
			if looksRight {
				return ""
			}
			return "有响应，但内容不像目标文件（可能是代理的错误页）"
		}(),
	})
}

func handleGhMirrorDiscover(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 32<<10)
	var sources []string
	if s := str(body, "sources"); s != "" {
		sources = strings.FieldsFunc(s, func(r rune) bool {
			return r == ' ' || r == ',' || r == ';' || r == '，' || r == '；'
		})
		for i := range sources {
			sources[i] = strings.TrimSpace(sources[i])
		}
	}
	filtered := []string{}
	for _, s := range sources {
		if _, ok := safeHttpUrl(s); ok {
			filtered = append(filtered, s)
		}
		if len(filtered) >= 10 {
			break
		}
	}
	sources = filtered
	includeBuiltin := true
	if b, ok := body["includeBuiltin"].(bool); ok {
		includeBuiltin = b
	}

	m := map[string]map[string]interface{}{}
	var order []string
	if includeBuiltin {
		for _, tpl := range ghDiscoverBuiltin {
			m[tpl] = map[string]interface{}{"tpl": tpl, "label": hostOf(strings.ReplaceAll(tpl, "/{url}", "")), "from": "内置候选库"}
			order = append(order, tpl)
		}
	}
	pages := []interface{}{}
	for _, src := range sources {
		r := fetchPage(src, true, 15*time.Second)
		if r.Error != "" {
			pages = append(pages, map[string]interface{}{"src": src, "ok": false, "error": r.Error})
			continue
		}
		found := extractMirrorTemplates(r.Text)
		for _, f := range found {
			tpl := str(f, "tpl")
			if _, exists := m[tpl]; !exists {
				m[tpl] = map[string]interface{}{"tpl": tpl, "label": str(f, "label"), "from": src}
				order = append(order, tpl)
			}
		}
		pages = append(pages, map[string]interface{}{"src": src, "ok": true, "found": len(found)})
	}
	list := []map[string]interface{}{}
	for _, k := range order {
		list = append(list, m[k])
		if len(list) >= 60 {
			break
		}
	}
	results := testMirrorPool(list, 6)

	merged := ghMirrorsOf(loadSettings())
	added := 0
	if autoAdd, ok := body["autoAdd"].(bool); !ok || autoAdd {
		st := loadSettings()
		cur := ghMirrorsOf(st)
		have := map[string]bool{}
		for _, mm := range cur {
			have[str(mm, "tpl")] = true
		}
		var fresh []map[string]interface{}
		for _, r := range results {
			if boolOf(r, "ok") && !have[str(r, "tpl")] {
				fresh = append(fresh, r)
			}
		}
		sort.SliceStable(fresh, func(a, b int) bool { return numOf(fresh[a], "ms") < numOf(fresh[b], "ms") })
		for i, r := range fresh {
			label := str(r, "label")
			clean := reMirrorIdClean.ReplaceAllString(strings.ToLower(label), "")
			if len(clean) > 30 {
				clean = clean[:30]
			}
			if clean == "" {
				clean = strconv.FormatInt(time.Now().UnixMilli(), 36)
			}
			fresh[i] = map[string]interface{}{
				"id": "auto-" + clean, "label": label, "tpl": str(r, "tpl"),
				"builtin": true, "auto": true, "enabled": true,
			}
		}
		added = len(fresh)
		merged = normalizeGhMirrors(toIfaceSlice(append(fresh, cur...)))
		st["githubMirrors"] = merged
		_ = saveSettings(st)
	}
	sendJSON(w, 200, map[string]interface{}{
		"at": nowISO(), "pages": pages, "total": len(list), "results": results, "added": added,
		"githubMirrors": merged,
	})
}

func handleWebSearch(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if !hit("websearch:"+clientIP(r), 3, 20, time.Minute) {
		sendErr(w, 429, "搜索过于频繁，请稍后再试")
		return
	}
	b := readBody(r, 8<<10)
	q := str(b, "query")
	if q == "" {
		q = str(b, "q")
	}
	limit := int(numOf(b, "limit"))
	res := webSearch(q, limit, nil)
	sendJSON(w, 200, res)
}
