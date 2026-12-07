package main

import (
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

/* ------------------------- 自动发现 v2：数据层 ------------------------- */

const ghBuiltinClientID = ""

func discDefaultConfig() map[string]interface{} {
	return map[string]interface{}{
		"keywords":     []interface{}{"tvbox 影视仓 配置", "tvbox json 接口", "影视仓 直播源"},
		"combine":      "single",
		"dailyAt":      "03:00",
		"intervalMin":  float64(360),
		"savePages":    true,
		"autoImport":   true,
		"useWebSearch": true,
		"maxQueries":   float64(8),
		"maxPages":     float64(40),
		"maxApis":      float64(120),
		"timeoutMin":   float64(8),
		"skipDays":     float64(7),
		"extraBlock":   "",
		"ghClientId":   "",
	}
}

var discDenyHost = []string{
	"zhihu.com", "csdn.net", "jianshu.com", "bilibili.com", "weibo.com", "douyin.com",
	"baidu.com", "sohu.com", "163.com", "qq.com", "toutiao.com", "cnblogs.com",
	"segmentfault.com", "juejin.cn", "52pojie.cn", "tieba.baidu.com", "zhuanlan.zhihu.com",
	"youtube.com", "twitter.com", "x.com", "facebook.com", "t.me", "pan.baidu.com",
	"github.com", "gitee.com", "gitlab.com", "gitee.io",
}

var (
	discMu    sync.Mutex
	discCache map[string]interface{}
)

func loadDiscover() map[string]interface{} {
	discMu.Lock()
	defer discMu.Unlock()
	return loadDiscoverLocked()
}

func loadDiscoverLocked() map[string]interface{} {
	if discCache != nil {
		return discCache
	}
	raw := map[string]interface{}{}
	_ = readJSONFile(discoverF, &raw)

	cfg := discDefaultConfig()
	if rc, ok := raw["config"].(map[string]interface{}); ok {
		for k, v := range rc {
			cfg[k] = v
		}
	}
	if kw, ok := cfg["keywords"].([]interface{}); !ok || len(kw) == 0 {
		cfg["keywords"] = discDefaultConfig()["keywords"]
	}

	st := map[string]interface{}{}
	if rs, ok := raw["state"].(map[string]interface{}); ok {
		st = rs
	}
	mode := str(st, "mode")
	if mode != "auto" && mode != "manual" {
		mode = "off"
	}
	state := map[string]interface{}{
		"mode":         mode,
		"phase":        "idle",
		"nextRunAt":    orNil(st["nextRunAt"]),
		"lastRoundAt":  orNil(st["lastRoundAt"]),
		"lastRound":    orNil(st["lastRound"]),
		"pausedAuto":   boolOf(st, "pausedAuto"),
		"manualRounds": numOf(st, "manualRounds"),
	}

	log := []interface{}{}
	if rl, ok := raw["log"].([]interface{}); ok {
		if len(rl) > 500 {
			rl = rl[len(rl)-500:]
		}
		log = rl
	}
	known := map[string]interface{}{}
	if rk, ok := raw["known"].(map[string]interface{}); ok {
		known = rk
	}

	discCache = map[string]interface{}{
		"config": cfg,
		"state":  state,
		"log":    log,
		"known":  known,
	}
	return discCache
}

func orNil(v interface{}) interface{} {
	if v == nil {
		return nil
	}
	return v
}

func saveDiscoverNowLocked() {
	if discCache == nil {
		return
	}
	_ = writeJSONFile(discoverF, discCache, 0o644)
}

func editDiscover(fn func(map[string]interface{}) map[string]interface{}) map[string]interface{} {
	discMu.Lock()
	defer discMu.Unlock()
	d := loadDiscoverLocked()
	next := fn(d)
	if next != nil {
		discCache = next
	}
	saveDiscoverNowLocked()
	return discCache
}

/* ------------------------- 运行时状态 ------------------------- */

type discRunState struct {
	mu        sync.Mutex
	phase     string
	trigger   string
	startedAt string
	progress  map[string]interface{}
	result    map[string]interface{}
	stop      bool
	lastError string
}

var discRun = &discRunState{phase: "idle"}

func discSetProgress(step, text string, done, total int) {
	discRun.mu.Lock()
	discRun.progress = map[string]interface{}{"step": step, "text": text, "done": done, "total": total}
	discRun.mu.Unlock()
}

func discRunSnapshot() (phase, trigger, lastError string, progress, result map[string]interface{}, stop bool) {
	discRun.mu.Lock()
	defer discRun.mu.Unlock()
	return discRun.phase, discRun.trigger, discRun.lastError, discRun.progress, discRun.result, discRun.stop
}

func discRunSetResult(r map[string]interface{}) {
	discRun.mu.Lock()
	discRun.result = r
	discRun.mu.Unlock()
}

/* ------------------------- 日志 ------------------------- */

func discLogLimits() (keep, show int) {
	s := loadSettings()
	keep = int(numOf(s, "discLogKeep"))
	if keep < 5 || keep > 500 {
		keep = 20
	}
	show = int(numOf(s, "discLogShow"))
	if show < 1 || show > keep {
		show = 10
	}
	return
}

func discLogId() string {
	return strconv.FormatInt(time.Now().UnixMilli(), 36) + "-" + randHex(3)
}

func discAppendLog(entry map[string]interface{}) map[string]interface{} {
	keep, _ := discLogLimits()
	row := copyMapStr(entry)
	if str(row, "id") == "" {
		row["id"] = discLogId()
	}
	editDiscover(func(d map[string]interface{}) map[string]interface{} {
		log := d["log"]
		var arr []interface{}
		if a, ok := log.([]interface{}); ok {
			arr = a
		}
		arr = append(arr, row)
		if len(arr) > keep {
			arr = arr[len(arr)-keep:]
		}
		d["log"] = arr
		return d
	})
	return row
}

func discPushLog(entry map[string]interface{}) map[string]interface{} {
	return discAppendLog(entry)
}

func discDeleteLog(body map[string]interface{}) map[string]interface{} {
	ids := map[string]bool{}
	if arr, ok := body["ids"].([]interface{}); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok && s != "" {
				ids[s] = true
			}
		}
	}
	var from, to int64
	hasFrom, hasTo := false, false
	if s := str(body, "from"); s != "" {
		if t, ok := parseJSDate(s); ok {
			from, hasFrom = t, true
		}
	}
	if s := str(body, "to"); s != "" {
		if t, ok := parseJSDate(s); ok {
			to, hasTo = t, true
		}
	}
	if len(ids) == 0 && !hasFrom && !hasTo {
		return map[string]interface{}{"error": "请先勾选记录，或选一个时间段"}
	}
	removed := 0
	editDiscover(func(d map[string]interface{}) map[string]interface{} {
		arr, _ := d["log"].([]interface{})
		kept := []interface{}{}
		for _, x := range arr {
			m, ok := x.(map[string]interface{})
			if !ok {
				kept = append(kept, x)
				continue
			}
			key := str(m, "id")
			if key == "" {
				key = str(m, "startedAt")
			}
			if key == "" {
				key = str(m, "at")
			}
			del := ids[key]
			if !del && (hasFrom || hasTo) {
				ts := str(m, "startedAt")
				if ts == "" {
					ts = str(m, "at")
				}
				t, _ := parseJSDate(ts)
				if hasFrom && hasTo {
					del = t >= from && t <= to
				} else if hasFrom {
					del = t >= from
				} else {
					del = t <= to
				}
			}
			if del {
				removed++
			} else {
				kept = append(kept, x)
			}
		}
		d["log"] = kept
		return d
	})
	return map[string]interface{}{"ok": true, "removed": removed}
}

/* ------------------------- 组词 / 黑名单 / 预算 ------------------------- */

func buildDiscQueries(cfg map[string]interface{}) []string {
	var kws []string
	if arr, ok := cfg["keywords"].([]interface{}); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" {
					kws = append(kws, s)
				}
			}
		}
	}
	if len(kws) > 12 {
		kws = kws[:12]
	}
	if len(kws) == 0 {
		return []string{"tvbox 影视仓 配置"}
	}
	out := append([]string{}, kws...)
	if str(cfg, "combine") == "pair" {
		for i := 0; i < len(kws); i++ {
			for j := i + 1; j < len(kws); j++ {
				out = append(out, kws[i]+" "+kws[j])
			}
		}
	}
	max := int(numOf(cfg, "maxQueries"))
	if max < 1 || max > 40 {
		max = 8
	}
	seen := map[string]bool{}
	uniq := []string{}
	for _, q := range out {
		if !seen[q] {
			seen[q] = true
			uniq = append(uniq, q)
			if len(uniq) >= max {
				break
			}
		}
	}
	return uniq
}

func discHostBlocked(u string, cfg map[string]interface{}) bool {
	host := ""
	if h, ok := hostFromURL(u); ok {
		host = strings.ToLower(h)
	}
	if host == "" {
		return true
	}
	for _, bad := range discDenyHost {
		if host == bad || strings.HasSuffix(host, "."+bad) {
			return true
		}
	}
	extra := strings.FieldsFunc(str(cfg, "extraBlock"), func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == '，' || r == '；'
	})
	for _, bad := range extra {
		bad = strings.ToLower(strings.TrimSpace(bad))
		if bad == "" {
			continue
		}
		if host == bad || strings.HasSuffix(host, "."+bad) {
			return true
		}
	}
	if reMediaExt.MatchString(u) {
		return true
	}
	return false
}

var reMediaExt = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|svg|webp|ico|mp4|mp3|zip|rar|7z|apk|exe)(\?|$)`)

func discEgress() bool {
	per := int(numOf(loadSettings(), "egressPerMin"))
	if per <= 0 {
		return true
	}
	for i := 0; i < 3; i++ {
		if egressTake(1, per) {
			return true
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false
}

func discApiLabel(u, name string) string {
	n := strings.TrimSpace(name)
	if n != "" {
		return clipRunes(n, 60)
	}
	if p, err := url.Parse(u); err == nil {
		segs := strings.Split(strings.Trim(p.Path, "/"), "/")
		if len(segs) > 0 && segs[len(segs)-1] != "" {
			return clipRunes(segs[len(segs)-1], 40)
		}
		return p.Host
	}
	return hostOf(u)
}

/* ------------------------- 网页体检 ------------------------- */

func discInspectPage(c map[string]interface{}) map[string]interface{} {
	st := loadSettings()
	if !discEgress() {
		return map[string]interface{}{"ok": false, "apis": []interface{}{}, "error": "全站出站预算用尽，本轮跳过"}
	}
	page := fetchPage(str(c, "url"), boolOf(st, "githubMirror") || true, 15*time.Second)
	if page.Error != "" {
		return map[string]interface{}{"ok": false, "apis": []interface{}{}, "error": page.Error}
	}
	text := page.Text
	items := parseTvboxItems(text)
	var apis []map[string]interface{}
	if len(items) > 0 {
		for _, it := range items {
			apis = append(apis, map[string]interface{}{
				"name": str(it, "name"), "url": str(it, "url"),
				"hintedOk": boolOf(it, "ok"), "hintedMs": numOf(it, "ms"),
			})
		}
	} else {
		apis = parseTvboxApis(text)
	}
	filtered := []map[string]interface{}{}
	seen := map[string]bool{}
	for _, a := range apis {
		u := str(a, "url")
		if !reHasHTTP.MatchString(u) || normUrl(u) == normUrl(str(c, "url")) {
			continue
		}
		if !seen[normUrl(u)] {
			seen[normUrl(u)] = true
			filtered = append(filtered, a)
		}
	}
	return map[string]interface{}{
		"ok":    len(filtered) > 0,
		"apis":  filtered,
		"title": clipRunes(page.Title, 120),
		"size":  len(text),
		"error": func() string {
			if len(filtered) > 0 {
				return ""
			}
			return "抓到了，但不是 TVBox 配置（没解析出接口）"
		}(),
	}
}

/* ------------------------- 保存 ------------------------- */

func discSavePageToSources(pageURL, title, keyword string) bool {
	added := false
	noteText := "关键词命中：" + func() string {
		if keyword == "" {
			return "—"
		}
		return keyword
	}()
	editSources(func(list []map[string]interface{}) []map[string]interface{} {
		for _, s := range list {
			if normUrl(str(s, "url")) == normUrl(pageURL) {
				return list
			}
		}
		now := nowISO()
		list = append(list, map[string]interface{}{
			"id":        randHex(8),
			"name":      srcNameOf(pageURL),
			"url":       pageURL,
			"note":      noteText,
			"addedAt":   now,
			"createdAt": now,
			"fav":       false,
		})
		added = true
		return list
	})
	return added
}

func discSaveApis(apis []map[string]interface{}, fromPage string) []map[string]interface{} {
	var list []map[string]interface{}
	for _, a := range apis {
		if reHasHTTP.MatchString(str(a, "url")) {
			list = append(list, a)
		}
	}
	if len(list) == 0 {
		return []map[string]interface{}{}
	}
	out := []map[string]interface{}{}
	noteText := "来源：" + hostOf(fromPage)
	editConfigs(func(cur []map[string]interface{}) []map[string]interface{} {
		have := map[string]bool{}
		for _, i := range cur {
			have[normUrl(str(i, "url"))] = true
		}
		for _, a := range list {
			k := normUrl(str(a, "url"))
			if k == "" || have[k] {
				continue
			}
			have[k] = true
			name := str(a, "name")
			if name == "" {
				name = hostOf(str(a, "url"))
			}
			cur = append(cur, newItem(name, str(a, "url"), noteText))
			out = append(out, map[string]interface{}{"name": name, "url": str(a, "url")})
		}
		r2 := enforceRetention(cur)
		return r2.List
	})
	return out
}

/* ------------------------- 流水线 ------------------------- */

func mapLimit(list []map[string]interface{}, concurrency int, fn func(map[string]interface{})) {
	if concurrency < 1 {
		concurrency = 1
	}
	if len(list) == 0 {
		return
	}
	if concurrency > len(list) {
		concurrency = len(list)
	}
	var idx int
	var mu sync.Mutex
	var wg sync.WaitGroup
	worker := func() {
		defer wg.Done()
		for {
			mu.Lock()
			if idx >= len(list) {
				mu.Unlock()
				return
			}
			i := idx
			idx++
			mu.Unlock()
			fn(list[i])
		}
	}
	wg.Add(concurrency)
	for i := 0; i < concurrency; i++ {
		go worker()
	}
	wg.Wait()
}

func discStopFn() bool {
	discRun.mu.Lock()
	defer discRun.mu.Unlock()
	return discRun.stop
}

func runDiscoverRound(trigger string) map[string]interface{} {
	discRun.mu.Lock()
	if discRun.phase == "running" {
		discRun.mu.Unlock()
		return map[string]interface{}{"skipped": true, "reason": "上一轮还在跑"}
	}
	discRun.phase = "running"
	discRun.trigger = trigger
	discRun.stop = false
	discRun.startedAt = nowISO()
	discRun.lastError = ""
	discRun.mu.Unlock()

	d := loadDiscover()
	cfg, _ := d["config"].(map[string]interface{})
	t0 := time.Now()
	timeoutMin := int(numOf(cfg, "timeoutMin"))
	if timeoutMin < 1 || timeoutMin > 60 {
		timeoutMin = 8
	}
	deadline := t0.Add(time.Duration(timeoutMin) * time.Minute)

	auth := loadGhAuth()
	stats := map[string]interface{}{
		"trigger": trigger, "startedAt": discRun.startedAt, "ms": 0,
		"ghAuth": str(auth, "mode"), "ghCalls": 0, "anon": str(auth, "mode") != "token",
		"queries": 0, "candidates": 0, "pooled": 0, "skippedKnown": 0, "blocked": 0,
		"pages": 0, "pagesOk": 0, "apis": 0, "apisOk": 0, "apisNew": 0, "pagesSaved": 0, "added": 0,
		"warnings": []interface{}{},
	}
	stopNow := func() bool { return discStopFn() || time.Now().After(deadline) }
	discSetProgress("准备", "", 0, 0)

	var pages []map[string]interface{}
	err := func() error {
		queries := buildDiscQueries(cfg)
		stats["queries"] = len(queries)
		discSetProgress("组词", "共 "+itoa(len(queries))+" 个查询串", 0, len(queries))

		type foundItem struct {
			url, title, from, keyword string
		}
		var found []foundItem
		seen := map[string]bool{}
		push := func(u, title, from, keyword string) {
			k := normUrl(u)
			if k == "" || seen[k] {
				return
			}
			seen[k] = true
			found = append(found, foundItem{u, clipRunes(title, 120), from, keyword})
		}

		for qi, q := range queries {
			if stopNow() {
				break
			}
			discSetProgress("检索", q, qi, len(queries))
			gr := ghSearchRepos(q, 8)
			stats["ghCalls"] = int(numOf(stats, "ghCalls")) + 1
			if !boolOf(gr, "ok") {
				if numOf(gr, "retryAfterMs") > 0 {
					appendWarning(stats, str(gr, "error"))
					break
				}
				appendWarning(stats, str(gr, "error"))
			} else {
				if repos, ok := gr["repos"].([]interface{}); ok {
					for ri := 0; ri < len(repos) && ri < 4; ri++ {
						if stopNow() {
							break
						}
						rm, _ := repos[ri].(map[string]interface{})
						files := ghListJson(str(rm, "url"), 4)
						stats["ghCalls"] = int(numOf(stats, "ghCalls")) + 1
						for _, f := range files {
							fm, _ := f.(map[string]interface{})
							push(str(fm, "url"), str(rm, "full")+"/"+str(fm, "path"), "GitHub", q)
						}
					}
				}
			}
			if boolOf(cfg, "useWebSearch") || str(cfg, "useWebSearch") == "" {
				discSetProgress("检索", q+"（搜索引擎）", qi, len(queries))
				w := webSearch(q, 15, nil)
				if !boolOf(w, "ok") {
					appendWarning(stats, str(w, "error"))
				}
				if results, ok := w["results"].([]map[string]interface{}); ok {
					for _, it := range results {
						repo := parseGithubRepo(str(it, "url"))
						if repo != nil {
							if len(found) > 200 {
								continue
							}
							files := ghListJson("https://github.com/"+repo.owner+"/"+repo.repo, 3)
							stats["ghCalls"] = int(numOf(stats, "ghCalls")) + 1
							for _, f := range files {
								fm, _ := f.(map[string]interface{})
								push(str(fm, "url"), repo.owner+"/"+repo.repo+"/"+str(fm, "path"), "搜索", q)
							}
							continue
						}
						if looksLikeTvboxSource(str(it, "url")) {
							push(str(it, "url"), str(it, "title"), "搜索", q)
						}
					}
				}
			}
		}
		stats["candidates"] = len(found)

		srcList := loadSources()
		inSources := map[string]bool{}
		for _, s := range srcList {
			inSources[normUrl(str(s, "url"))] = true
		}
		known, _ := d["known"].(map[string]interface{})
		skipMs := int64(numOf(cfg, "skipDays")) * 86400000
		if skipMs < 0 {
			skipMs = 0
		}
		pool := []foundItem{}
		for _, c := range found {
			if trigger == "auto" {
				if discHostBlocked(c.url, cfg) {
					stats["blocked"] = int(numOf(stats, "blocked")) + 1
					continue
				}
				if inSources[normUrl(c.url)] {
					stats["skippedKnown"] = int(numOf(stats, "skippedKnown")) + 1
					continue
				}
				if kn, ok := known[normUrl(c.url)].(map[string]interface{}); ok && skipMs > 0 {
					if t, ok2 := parseJSDate(str(kn, "at")); ok2 && time.Now().UnixMilli()-t < skipMs {
						stats["skippedKnown"] = int(numOf(stats, "skippedKnown")) + 1
						continue
					}
				}
			}
			pool = append(pool, c)
		}
		stats["pooled"] = len(pool)
		maxPages := int(numOf(cfg, "maxPages"))
		if maxPages < 1 || maxPages > 200 {
			maxPages = 40
		}
		if len(pool) > maxPages {
			pool = pool[:maxPages]
		}

		liveOn := trigger == "manual"
		var live map[string]interface{}
		liveRowOf := map[string]map[string]interface{}{}
		if liveOn {
			live = map[string]interface{}{
				"at": nowISO(), "pages": []interface{}{}, "running": true, "phase": "pages", "stopped": false,
			}
			discRunSetResult(live)
		}

		cfgList := loadConfigs()
		haveApis := map[string]bool{}
		for _, i := range cfgList {
			haveApis[normUrl(str(i, "url"))] = true
		}

		var cursor int
		var done int
		var pagesMu sync.Mutex
		var wg sync.WaitGroup
		worker := func() {
			defer wg.Done()
			for {
				pagesMu.Lock()
				if cursor >= len(pool) {
					pagesMu.Unlock()
					return
				}
				c := pool[cursor]
				cursor++
				pagesMu.Unlock()
				if stopNow() {
					return
				}
				r := discInspectPage(map[string]interface{}{"url": c.url})
				page := map[string]interface{}{"url": c.url, "title": c.title, "from": c.from, "keyword": c.keyword}
				for k, v := range r {
					page[k] = v
				}
				pagesMu.Lock()
				pages = append(pages, page)
				if liveOn {
					row := map[string]interface{}{
						"url": c.url, "title": orStr(str(r, "title"), c.title), "from": c.from, "keyword": c.keyword,
						"ok": boolOf(r, "ok"), "error": str(r, "error"), "apis": []interface{}{}, "skipped": 0,
						"okCount": 0, "newCount": 0, "usableNew": 0, "pending": boolOf(r, "ok"),
						"inSources": inSources[normUrl(c.url)], "saved": false,
					}
					liveRowOf[normUrl(c.url)] = row
					if lp, ok := live["pages"].([]interface{}); ok {
						live["pages"] = append(lp, row)
					}
				}
				done++
				pagesMu.Unlock()
				discSetProgress("网页体检", c.url, done, len(pool))
			}
		}
		wg.Add(4)
		for i := 0; i < 4; i++ {
			go worker()
		}
		wg.Wait()
		stats["pages"] = len(pages)
		pagesOk := 0
		for _, p := range pages {
			if boolOf(p, "ok") {
				pagesOk++
			}
		}
		stats["pagesOk"] = pagesOk

		apiPool := map[string]map[string]interface{}{}
		var apiOrder []string
		for _, p := range pages {
			if arr, ok := p["apis"].([]map[string]interface{}); ok {
				for _, a := range arr {
					k := normUrl(str(a, "url"))
					if _, exists := apiPool[k]; !exists {
						apiPool[k] = map[string]interface{}{
							"url": str(a, "url"), "name": discApiLabel(str(a, "url"), str(a, "name")),
							"fromPage": str(p, "url"), "hintedOk": a["hintedOk"],
						}
						apiOrder = append(apiOrder, k)
					}
				}
			}
		}
		maxApis := int(numOf(cfg, "maxApis"))
		if maxApis < 1 || maxApis > 600 {
			maxApis = 120
		}
		if len(apiOrder) > maxApis {
			apiOrder = apiOrder[:maxApis]
		}
		stats["apis"] = len(apiOrder)
		discSetProgress("接口体检", "共 "+itoa(len(apiOrder))+" 个接口", 0, len(apiOrder))

		tested := map[string]map[string]interface{}{}
		var testedN int
		var testedMu sync.Mutex
		if liveOn {
			live["phase"] = "apis"
		}
		apiList := make([]map[string]interface{}, 0, len(apiOrder))
		for _, k := range apiOrder {
			apiList = append(apiList, apiPool[k])
		}
		mapLimit(apiList, 6, func(a map[string]interface{}) {
			if stopNow() {
				return
			}
			if !discEgress() {
				testedMu.Lock()
				tested[normUrl(str(a, "url"))] = map[string]interface{}{"ok": false, "error": "出站预算用尽"}
				testedMu.Unlock()
				return
			}
			r := testTvboxApi(str(a, "url"), 0)
			testedMu.Lock()
			tested[normUrl(str(a, "url"))] = r
			testedN++
			if liveOn {
				if row := liveRowOf[normUrl(str(a, "fromPage"))]; row != nil {
					if apis, ok := row["apis"].([]interface{}); ok {
						row["apis"] = append(apis, map[string]interface{}{
							"url": str(a, "url"), "name": str(a, "name"), "ok": boolOf(r, "ok"),
							"ms": numOf(r, "ms"), "type": str(r, "type"), "error": str(r, "error"),
							"isNew": !haveApis[normUrl(str(a, "url"))],
						})
					}
					row["okCount"] = countOkApis(row["apis"])
					row["newCount"] = countNewApis(row["apis"])
					row["usableNew"] = row["newCount"]
				}
			}
			testedMu.Unlock()
			discSetProgress("接口体检", str(a, "url"), testedN, len(apiOrder))
		})
		apisOk := 0
		for _, r := range tested {
			if boolOf(r, "ok") {
				apisOk++
			}
		}
		stats["apisOk"] = apisOk

		// 汇总
		roundPages := []map[string]interface{}{}
		apisNew := 0
		for _, p := range pages {
			list := []interface{}{}
			skipped := 0
			if arr, ok := p["apis"].([]map[string]interface{}); ok {
				for _, a := range arr {
					t := tested[normUrl(str(a, "url"))]
					if t == nil {
						skipped++
						continue
					}
					isNew := !haveApis[normUrl(str(a, "url"))]
					if boolOf(t, "ok") && isNew {
						apisNew++
					}
					list = append(list, map[string]interface{}{
						"url": str(a, "url"), "name": discApiLabel(str(a, "url"), str(a, "name")),
						"ok": boolOf(t, "ok"), "ms": numOf(t, "ms"), "type": str(t, "type"),
						"error": str(t, "error"), "isNew": isNew,
					})
				}
			}
			okCount := 0
			newCount := 0
			for _, x := range list {
				xm, _ := x.(map[string]interface{})
				if boolOf(xm, "ok") {
					okCount++
					if boolOf(xm, "isNew") {
						newCount++
					}
				}
			}
			roundPages = append(roundPages, map[string]interface{}{
				"url": str(p, "url"), "title": str(p, "title"), "from": str(p, "from"), "keyword": str(p, "keyword"),
				"ok": boolOf(p, "ok"), "error": str(p, "error"), "apis": list, "skipped": skipped,
				"okCount": okCount, "newCount": newCount, "usableNew": newCount,
				"inSources": inSources[normUrl(str(p, "url"))], "saved": false,
			})
		}
		stats["apisNew"] = apisNew
		stats["ms"] = time.Since(t0).Milliseconds()
		discSetProgress("落库", func() string {
			if trigger == "auto" {
				return "写入抓取源 / 接口列表"
			}
			return "等待你勾选"
		}(), 0, 0)

		savedPages := []interface{}{}
		savedApis := []interface{}{}
		if trigger == "auto" {
			for _, p := range roundPages {
				if stopNow() {
					break
				}
				if numOf(p, "usableNew") < 1 {
					continue
				}
				if boolOf(cfg, "savePages") && !boolOf(p, "inSources") {
					if discSavePageToSources(str(p, "url"), str(p, "title"), str(p, "keyword")) {
						p["saved"] = true
						stats["pagesSaved"] = int(numOf(stats, "pagesSaved")) + 1
						savedPages = append(savedPages, map[string]interface{}{"url": str(p, "url"), "title": str(p, "title"), "keyword": str(p, "keyword")})
					}
				}
				if boolOf(cfg, "autoImport") {
					var picked []map[string]interface{}
					if arr, ok := p["apis"].([]interface{}); ok {
						for _, x := range arr {
							xm, _ := x.(map[string]interface{})
							if boolOf(xm, "ok") && boolOf(xm, "isNew") {
								picked = append(picked, map[string]interface{}{"name": str(xm, "name"), "url": str(xm, "url")})
							}
						}
					}
					got := discSaveApis(picked, str(p, "url"))
					stats["added"] = int(numOf(stats, "added")) + len(got)
					for _, g := range got {
						savedApis = append(savedApis, map[string]interface{}{"url": str(g, "url"), "name": str(g, "name"), "from": str(p, "url")})
					}
				}
			}
			discRun.mu.Lock()
			discRun.phase = "idle"
			discRun.mu.Unlock()
		} else {
			stopped := discStopFn()
			discRun.mu.Lock()
			if stopped {
				discRun.phase = "idle"
			} else {
				discRun.phase = "awaiting"
			}
			discRun.result = map[string]interface{}{
				"at": nowISO(), "pages": roundPages, "keyword": trigger,
				"running": false, "stopped": stopped,
			}
			discRun.mu.Unlock()
		}

		// 记住测过时间
		editDiscover(func(dd map[string]interface{}) map[string]interface{} {
			kn := map[string]interface{}{}
			if k, ok := dd["known"].(map[string]interface{}); ok {
				for kk, vv := range k {
					kn[kk] = vv
				}
			}
			for _, p := range roundPages {
				kn[normUrl(str(p, "url"))] = map[string]interface{}{"at": nowISO(), "ok": numOf(p, "okCount") > 0}
			}
			if len(kn) > 800 {
				// 淘汰最旧
				type kv struct {
					k string
					t int64
				}
				var kvs []kv
				for k, v := range kn {
					t := int64(0)
					if vm, ok := v.(map[string]interface{}); ok {
						t, _ = parseJSDate(str(vm, "at"))
					}
					kvs = append(kvs, kv{k, t})
				}
				sort.Slice(kvs, func(i, j int) bool { return kvs[i].t > kvs[j].t })
				for _, x := range kvs[800:] {
					delete(kn, x.k)
				}
			}
			dd["known"] = kn
			return dd
		})

		summary := copyMapStr(stats)
		summary["id"] = discLogId()
		summary["stopped"] = discStopFn()
		summary["pages"] = len(roundPages)
		summary["pageItems"] = len(roundPages)
		summary["savedPages"] = savedPages
		summary["savedApis"] = savedApis
		summary["pendingConfirm"] = trigger != "auto" && !discStopFn()

		discRun.mu.Lock()
		if trigger != "auto" && discRun.result != nil {
			discRun.result["logKey"] = summary["id"]
		}
		discRun.mu.Unlock()

		editDiscover(func(dd map[string]interface{}) map[string]interface{} {
			st2, _ := dd["state"].(map[string]interface{})
			if st2 == nil {
				st2 = map[string]interface{}{}
			}
			st2["lastRoundAt"] = nowISO()
			st2["lastRound"] = summary
			dd["state"] = st2
			return dd
		})
		discAppendLog(summary)
		return nil
	}()

	if err != nil {
		discRun.mu.Lock()
		discRun.phase = "idle"
		discRun.lastError = err.Error()
		if discRun.result != nil {
			if r, ok := discRun.result["running"].(bool); ok && r {
				discRun.result["running"] = false
				discRun.result["stopped"] = true
				discRun.result["error"] = discRun.lastError
			}
		}
		discRun.mu.Unlock()
		stats["ms"] = time.Since(t0).Milliseconds()
		stats["error"] = discRun.lastError
		discPushLog(map[string]interface{}{"type": "error", "at": nowISO(), "error": discRun.lastError})
	}
	return stats
}

func appendWarning(stats map[string]interface{}, w string) {
	if w == "" {
		return
	}
	arr, _ := stats["warnings"].([]interface{})
	stats["warnings"] = append(arr, w)
}

func countOkApis(v interface{}) int {
	n := 0
	if arr, ok := v.([]interface{}); ok {
		for _, x := range arr {
			if xm, ok2 := x.(map[string]interface{}); ok2 && boolOf(xm, "ok") {
				n++
			}
		}
	}
	return n
}

func countNewApis(v interface{}) int {
	n := 0
	if arr, ok := v.([]interface{}); ok {
		for _, x := range arr {
			if xm, ok2 := x.(map[string]interface{}); ok2 && boolOf(xm, "ok") && boolOf(xm, "isNew") {
				n++
			}
		}
	}
	return n
}
