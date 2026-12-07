package main

import (
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	discoverApiMu      sync.Mutex
	discoverApiRunning bool
)

func discoverTvboxApis(opts map[string]interface{}) map[string]interface{} {
	discoverApiMu.Lock()
	if discoverApiRunning {
		discoverApiMu.Unlock()
		return map[string]interface{}{"skipped": true, "reason": "上一次发现任务还在跑，请等它结束", "seeds": []interface{}{}, "total": 0, "results": []interface{}{}}
	}
	discoverApiRunning = true
	discoverApiMu.Unlock()
	defer func() {
		discoverApiMu.Lock()
		discoverApiRunning = false
		discoverApiMu.Unlock()
	}()
	return discoverTvboxApisInner(opts)
}

func discoverTvboxApisInner(opts map[string]interface{}) map[string]interface{} {
	var extra []string
	if arr, ok := opts["sources"].([]interface{}); ok {
		for _, s := range arr {
			if x, ok := s.(string); ok && reHasHTTP.MatchString(strings.TrimSpace(x)) {
				extra = append(extra, strings.TrimSpace(x))
			}
		}
		if len(extra) > 10 {
			extra = extra[:10]
		}
	}
	st := loadSettings()
	var saved []string
	useSaved := true
	if b, ok := opts["useSaved"].(bool); ok {
		useSaved = b
	}
	if useSaved {
		if arr, ok := st["tvboxCustomSources"].([]interface{}); ok {
			for _, s := range arr {
				if x, ok := s.(string); ok && reHasHTTP.MatchString(strings.TrimSpace(x)) {
					saved = append(saved, strings.TrimSpace(x))
				}
			}
		}
	}
	seeds := []string{}
	useSeed := true
	if b, ok := opts["useSeed"].(bool); ok {
		useSeed = b
	}
	if useSeed {
		seeds = append(seeds, tvboxSeedSources...)
	}
	seeds = append(seeds, saved...)
	seeds = append(seeds, extra...)

	seedReports := []interface{}{}
	found := map[string]map[string]interface{}{}
	var order []string
	for _, src := range seeds {
		page := fetchPage(src, boolOf(st, "githubMirror") || true, 20*time.Second)
		if page.Error != "" {
			seedReports = append(seedReports, map[string]interface{}{"src": src, "ok": false, "count": 0, "error": page.Error})
			continue
		}
		items := parseTvboxItems(page.Text)
		var apis []map[string]interface{}
		if len(items) > 0 {
			for _, it := range items {
				name := str(it, "name")
				if name == "" {
					name = hostOf(str(it, "url"))
				}
				apis = append(apis, map[string]interface{}{
					"name": name, "url": str(it, "url"), "hintedOk": boolOf(it, "ok"), "hintedMs": numOf(it, "ms"), "desc": str(it, "desc"),
				})
			}
		} else {
			apis = parseTvboxApis(page.Text)
		}
		for _, a := range apis {
			k := normUrl(str(a, "url"))
			if _, exists := found[k]; !exists {
				name := str(a, "name")
				if name == "" {
					name = hostOf(str(a, "url"))
				}
				found[k] = map[string]interface{}{
					"name": name, "url": str(a, "url"), "from": hostOf(src),
					"hintedOk": a["hintedOk"], "hintedMs": numOf(a, "hintedMs"),
				}
				order = append(order, k)
			} else if str(found[k], "name") == "" && str(a, "name") != "" {
				found[k]["name"] = str(a, "name")
			}
		}
		seedReports = append(seedReports, map[string]interface{}{"src": src, "ok": true, "count": len(apis), "error": "", "mirror": page.Mirror})
	}

	seedUrls := map[string]bool{}
	for _, s := range seeds {
		seedUrls[normUrl(s)] = true
	}
	candidates := []map[string]interface{}{}
	for _, k := range order {
		c := found[k]
		if seedUrls[normUrl(str(c, "url"))] {
			continue
		}
		candidates = append(candidates, c)
	}
	sort.SliceStable(candidates, func(a, b int) bool {
		ha := boolOf(candidates[a], "hintedOk")
		hb := boolOf(candidates[b], "hintedOk")
		if ha != hb {
			return ha
		}
		return numOf(candidates[a], "hintedMs") < numOf(candidates[b], "hintedMs")
	})
	limit := int(numOf(opts, "max"))
	if limit < 5 {
		limit = 40
	}
	if limit > 60 {
		limit = 60
	}
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	results := make([]map[string]interface{}, len(candidates))
	indexByURL := map[string]int{}
	for i, c := range candidates {
		indexByURL[normUrl(str(c, "url"))] = i
	}
	mapLimit(candidates, 6, func(c map[string]interface{}) {
		r := testTvboxApi(str(c, "url"), 0)
		if i, ok := indexByURL[normUrl(str(c, "url"))]; ok {
			results[i] = map[string]interface{}{
				"name": str(c, "name"), "url": str(c, "url"), "from": str(c, "from"),
				"ok": boolOf(r, "ok"), "ms": numOf(r, "ms"), "type": str(r, "type"), "error": str(r, "error"),
			}
		}
	})
	// 过滤掉 nil（mapLimit 里因为 stop 没执行的）
	final := []map[string]interface{}{}
	for _, r := range results {
		if r != nil {
			final = append(final, r)
		}
	}
	sort.SliceStable(final, func(a, b int) bool {
		if boolOf(final[a], "ok") != boolOf(final[b], "ok") {
			return boolOf(final[a], "ok")
		}
		return numOf(final[a], "ms") < numOf(final[b], "ms")
	})
	return map[string]interface{}{"seeds": seedReports, "total": len(candidates), "results": final}
}

func searchTvboxSources(query string, limit int) map[string]interface{} {
	if limit < 1 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}
	q := strings.TrimSpace(query)
	tries := []interface{}{}

	type repoCand struct {
		owner, repo, url, title, from string
		stars                         float64
	}
	var repoCandidates []repoCand
	repoSeen := map[string]bool{}
	addRepo := func(owner, repo, title, from string, stars float64) {
		key := strings.ToLower(owner + "/" + repo)
		if repoSeen[key] {
			return
		}
		repoSeen[key] = true
		if title == "" {
			title = owner + "/" + repo
		}
		repoCandidates = append(repoCandidates, repoCand{owner, repo, "https://github.com/" + owner + "/" + repo, title, from, stars})
	}

	ghQueries := []string{q}
	if q == "" {
		ghQueries = []string{"tvbox 影视仓 配置", "tvbox config 接口", "tvbox json 源"}
	}
	for _, gq := range ghQueries {
		r := ghSearchRepos(gq, 12)
		repos, _ := r["repos"].([]interface{})
		tries = append(tries, map[string]interface{}{"via": "github", "query": gq, "ok": boolOf(r, "ok"), "count": len(repos), "error": str(r, "error")})
		for _, it := range repos {
			im, _ := it.(map[string]interface{})
			addRepo(str(im, "owner"), str(im, "repo"), str(im, "full"), "github", numOf(im, "stars"))
		}
		if len(repoCandidates) >= limit {
			break
		}
	}

	seenFile := map[string]bool{}
	var fileCandidates []map[string]interface{}
	webQueries := []string{q}
	if q == "" {
		webQueries = []string{"site:github.com tvbox 影视仓 配置 json", "github tvbox 影视仓 配置 仓库"}
	}
	for _, one := range webQueries {
		r := webSearch(one, 20, nil)
		results, _ := r["results"].([]map[string]interface{})
		tries = append(tries, map[string]interface{}{"via": "web", "query": one, "ok": boolOf(r, "ok"), "count": len(results), "error": str(r, "error")})
		for _, it := range results {
			repo := parseGithubRepo(str(it, "url"))
			if repo != nil && !regexp.MustCompile(`(?i)github\.com/[^/]+/[^/]+/(blob|tree|raw)\b`).MatchString(str(it, "url")) {
				addRepo(repo.owner, repo.repo, str(it, "title"), str(it, "engine"), 0)
				continue
			}
			if !looksLikeTvboxSource(str(it, "url")) {
				continue
			}
			key := strings.TrimRight(str(it, "url"), "/")
			if seenFile[key] {
				continue
			}
			seenFile[key] = true
			fileCandidates = append(fileCandidates, map[string]interface{}{
				"kind": "file", "url": str(it, "url"), "title": str(it, "title"),
				"snippet": str(it, "snippet"), "from": str(it, "engine"),
			})
		}
		if len(repoCandidates) >= limit {
			break
		}
	}

	expanded := append([]map[string]interface{}{}, fileCandidates...)
	maxExpand := limit
	if maxExpand < 10 {
		maxExpand = 10
	}
	for ci := 0; ci < len(repoCandidates) && ci < maxExpand; ci++ {
		c := repoCandidates[ci]
		files := ghListJson(c.url, 4)
		for _, f := range files {
			fm, _ := f.(map[string]interface{})
			key := str(fm, "url")
			if seenFile[key] {
				continue
			}
			seenFile[key] = true
			expanded = append(expanded, map[string]interface{}{
				"kind": "file", "url": key, "title": c.owner + "/" + c.repo + "/" + str(fm, "path"),
				"snippet": "仓库 " + c.owner + "/" + c.repo + " 内的 " + str(fm, "path"), "from": c.from, "size": numOf(fm, "size"),
			})
		}
	}

	sources := []map[string]interface{}{}
	for hi := 0; hi < len(expanded) && hi < limit*4; hi++ {
		h := expanded[hi]
		st := loadSettings()
		page := fetchPage(str(h, "url"), boolOf(st, "githubMirror") || true, 12*time.Second)
		if page.Error != "" {
			h["ok"] = false
			h["count"] = 0
			h["error"] = page.Error
			sources = append(sources, h)
			continue
		}
		items := parseTvboxItems(page.Text)
		var apis []map[string]interface{}
		if len(items) > 0 {
			for _, it := range items {
				name := str(it, "name")
				if name == "" {
					name = hostOf(str(it, "url"))
				}
				apis = append(apis, map[string]interface{}{"name": name, "url": str(it, "url")})
			}
		} else {
			apis = parseTvboxApis(page.Text)
		}
		h["ok"] = len(apis) > 0
		h["count"] = len(apis)
		if len(apis) == 0 {
			h["error"] = "能抓到但没解析出接口"
		} else {
			h["error"] = ""
		}
		sources = append(sources, h)
	}

	sort.SliceStable(sources, func(a, b int) bool {
		if boolOf(sources[a], "ok") != boolOf(sources[b], "ok") {
			return boolOf(sources[a], "ok")
		}
		return numOf(sources[a], "count") > numOf(sources[b], "count")
	})

	repoOf := func(s map[string]interface{}) string {
		m := regexp.MustCompile(`(?i)raw\.githubusercontent\.com/([^/]+/[^/]+)/`).FindStringSubmatch(str(s, "url"))
		if m != nil {
			return strings.ToLower(m[1])
		}
		return ""
	}
	byRepo := map[string][]map[string]interface{}{}
	var repoOrder []string
	for _, s := range sources {
		k := repoOf(s)
		if k == "" {
			k = str(s, "url")
		}
		if _, exists := byRepo[k]; !exists {
			repoOrder = append(repoOrder, k)
		}
		byRepo[k] = append(byRepo[k], s)
	}
	interleaved := []map[string]interface{}{}
	queues := [][]map[string]interface{}{}
	for _, k := range repoOrder {
		queues = append(queues, byRepo[k])
	}
	for len(queues) > 0 {
		q2 := queues[0]
		queues = queues[1:]
		if len(q2) == 0 {
			continue
		}
		interleaved = append(interleaved, q2[0])
		q2 = q2[1:]
		if len(q2) > 0 {
			queues = append(queues, q2)
		}
	}
	var valid []map[string]interface{}
	for _, s := range interleaved {
		if boolOf(s, "ok") {
			valid = append(valid, s)
		}
	}
	return map[string]interface{}{"ok": len(valid) > 0, "sources": interleaved, "valid": valid, "tries": tries}
}

/* ------------------------- 自动抓取调度 ------------------------- */

func tvboxNextRunAt(s map[string]interface{}, now time.Time) interface{} {
	if !boolOf(s, "tvboxAutoFetch") {
		return nil
	}
	if str(s, "tvboxAutoMode") == "manual" {
		fire := str(s, "tvboxManualFireAt")
		if fire == "" {
			return nil
		}
		if t, ok := parseJSDate(fire); ok {
			return t
		}
		return nil
	}
	minN := int(numOf(s, "tvboxAutoFetchMin"))
	daily, hasDaily := parseHhMm(str(s, "tvboxAutoFetchAt"))
	var cands []int64
	if minN > 0 {
		var last int64
		if str(s, "tvboxLastFetchAt") != "" {
			last, _ = parseJSDate(str(s, "tvboxLastFetchAt"))
		}
		base := last
		if base == 0 {
			if str(s, "tvboxAutoEnabledAt") != "" {
				base, _ = parseJSDate(str(s, "tvboxAutoEnabledAt"))
			}
			if base == 0 {
				base = now.UnixMilli()
			}
		}
		cands = append(cands, base+int64(minN)*60000)
	}
	if hasDaily {
		d := time.Date(now.Year(), now.Month(), now.Day(), daily/60, daily%60, 0, 0, now.Location())
		if d.UnixMilli() <= now.UnixMilli() {
			d = d.AddDate(0, 0, 1)
		}
		cands = append(cands, d.UnixMilli())
	}
	if len(cands) == 0 {
		return nil
	}
	next := cands[0]
	for _, c := range cands[1:] {
		if c < next {
			next = c
		}
	}
	return next
}

func tvboxToleranceMs(s map[string]interface{}) int64 {
	n := numOf(s, "tvboxDailyToleranceMin")
	if n <= 0 || n > 120 {
		n = 3
	}
	return int64(n) * 60000
}

func tvboxDailySlot(s map[string]interface{}, now time.Time) int64 {
	daily, hasDaily := parseHhMm(str(s, "tvboxAutoFetchAt"))
	if !hasDaily {
		return 0
	}
	d := time.Date(now.Year(), now.Month(), now.Day(), daily/60, daily%60, 0, 0, now.Location())
	slot := d.UnixMilli()
	if slot-now.UnixMilli() > 12*3600000 {
		slot -= 86400000
	} else if now.UnixMilli()-slot > 12*3600000 {
		slot += 86400000
	}
	return slot
}

func tvboxIsDue(s map[string]interface{}, now time.Time) bool {
	if !boolOf(s, "tvboxAutoFetch") {
		return false
	}
	if str(s, "tvboxAutoMode") == "manual" {
		fire := str(s, "tvboxManualFireAt")
		if fire == "" {
			return false
		}
		t, _ := parseJSDate(fire)
		return t > 0 && now.UnixMilli() >= t
	}
	minN := int(numOf(s, "tvboxAutoFetchMin"))
	var last int64
	if str(s, "tvboxLastFetchAt") != "" {
		last, _ = parseJSDate(str(s, "tvboxLastFetchAt"))
	}
	if minN > 0 {
		base := last
		if base == 0 {
			if str(s, "tvboxAutoEnabledAt") != "" {
				base, _ = parseJSDate(str(s, "tvboxAutoEnabledAt"))
			}
		}
		if base > 0 && now.UnixMilli()-base >= int64(minN)*60000 {
			return true
		}
	}
	slot := tvboxDailySlot(s, now)
	if slot != 0 {
		tol := tvboxToleranceMs(s)
		var handled int64
		if str(s, "tvboxLastDailySlot") != "" {
			handled, _ = parseJSDate(str(s, "tvboxLastDailySlot"))
		}
		if abs64(now.UnixMilli()-slot) <= tol && slot > handled {
			return true
		}
	}
	return false
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

var tvboxAutoRunning bool

func runTvboxAutoFetch(reason string, keepOpen bool) map[string]interface{} {
	if tvboxAutoRunning {
		return map[string]interface{}{"skipped": true, "reason": "已有任务在跑"}
	}
	tvboxAutoRunning = true
	defer func() { tvboxAutoRunning = false }()

	st := loadSettings()
	r := discoverTvboxApis(map[string]interface{}{"sources": []interface{}{}, "useSeed": true, "max": float64(40)})
	if skipped, _ := r["skipped"].(bool); skipped {
		return map[string]interface{}{"skipped": true, "reason": str(r, "reason")}
	}
	results, _ := r["results"].([]map[string]interface{})
	seedReports, _ := r["seeds"].([]interface{})
	var okList []map[string]interface{}
	for _, x := range results {
		if boolOf(x, "ok") {
			okList = append(okList, x)
		}
	}
	added := 0
	existed := map[string]bool{}
	addedSet := map[string]bool{}
	if len(okList) > 0 {
		editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
			exist := map[string]bool{}
			for _, i := range list {
				exist[normUrl(str(i, "url"))] = true
			}
			for _, it := range okList {
				k := normUrl(str(it, "url"))
				if k == "" {
					continue
				}
				if exist[k] {
					existed[k] = true
					continue
				}
				exist[k] = true
				if !boolOf(st, "tvboxAutoImport") {
					continue
				}
				addedSet[k] = true
				name := str(it, "name")
				if name == "" {
					name = hostOf(str(it, "url"))
				}
				list = append(list, newItem(name, str(it, "url"), "影视仓接口自动发现"))
				added++
			}
			r2 := enforceRetention(list)
			return r2.List
		})
	}
	at := nowISO()
	items := []interface{}{}
	for _, x := range results {
		k := normUrl(str(x, "url"))
		name := str(x, "name")
		if name == "" {
			name = hostOf(str(x, "url"))
		}
		items = append(items, map[string]interface{}{
			"name": name, "url": str(x, "url"), "from": str(x, "from"),
			"ok": boolOf(x, "ok"), "ms": numOf(x, "ms"), "type": str(x, "type"), "error": str(x, "error"),
			"added": addedSet[k], "existed": existed[k],
		})
	}
	seedsOk := 0
	for _, s := range seedReports {
		if sm, ok := s.(map[string]interface{}); ok && boolOf(sm, "ok") {
			seedsOk++
		}
	}
	summary := map[string]interface{}{
		"at": at, "reason": reason, "seeds": len(seedReports), "seedsOk": seedsOk,
		"total": numOf(r, "total"), "ok": len(okList), "added": added,
	}
	closeAfter := str(st, "tvboxAutoMode") == "manual" && !keepOpen
	next := copyMapStr(st)
	if closeAfter {
		next["tvboxAutoFetch"] = false
		next["tvboxManualFireAt"] = nil
	}
	next["tvboxLastFetchAt"] = at
	next["tvboxLastFetch"] = summary
	next["tvboxLastFetchItems"] = items
	seedDetails := []interface{}{}
	for _, s := range seedReports {
		sm, _ := s.(map[string]interface{})
		seedDetails = append(seedDetails, map[string]interface{}{
			"src": str(sm, "src"), "ok": boolOf(sm, "ok"), "count": numOf(sm, "count"),
			"error": str(sm, "error"), "mirror": str(sm, "mirror"),
		})
	}
	next["tvboxLastFetchSeeds"] = seedDetails
	_ = saveSettings(next)

	out := copyMapStr(summary)
	out["items"] = items
	return out
}

/* ------------------------- handler ------------------------- */

func handleTvboxSearchSources(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if !hit("tvsrc:"+clientIP(r), 2, 12, 2*time.Minute) {
		sendErr(w, 429, "搜索过于频繁，请稍后再试")
		return
	}
	b := readBody(r, 8<<10)
	q := str(b, "query")
	if q == "" {
		q = str(b, "q")
	}
	limit := int(numOf(b, "limit"))
	res := searchTvboxSources(q, limit)
	sendJSON(w, 200, res)
}

func handleTvboxDiscover(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if !hit("tvbox:"+clientIP(r), 2, 12, 2*time.Minute) {
		sendErr(w, 429, "发现过于频繁，请稍后再试")
		return
	}
	b := readBody(r, 32<<10)
	var sources []string
	if s := str(b, "sources"); s != "" {
		sources = strings.FieldsFunc(s, func(r rune) bool {
			return r == ' ' || r == ',' || r == ';' || r == '，' || r == '；'
		})
		for i := range sources {
			sources[i] = strings.TrimSpace(sources[i])
		}
	}
	filtered := []interface{}{}
	for _, s := range sources {
		if _, ok := safeHttpUrl(s); ok {
			filtered = append(filtered, s)
			if len(filtered) >= 10 {
				break
			}
		}
	}
	useSeed := true
	if bv, ok := b["useSeed"].(bool); ok {
		useSeed = bv
	}
	opts := map[string]interface{}{"sources": filtered, "useSeed": useSeed}
	if v, ok := b["max"]; ok {
		opts["max"] = v
	}
	res := discoverTvboxApis(opts)
	sendJSON(w, 200, res)
}

func handleTvboxAutoRun(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	summary := runTvboxAutoFetch("manual", true)
	if skipped, _ := summary["skipped"].(bool); skipped {
		sendJSON(w, 200, map[string]interface{}{"skipped": true, "reason": str(summary, "reason")})
		return
	}
	st := loadSettings()
	next := tvboxNextRunAt(st, time.Now())
	var nextIso interface{}
	if t, ok := next.(int64); ok {
		nextIso = isoFromMillis(t)
	}
	items, _ := st["tvboxLastFetchItems"].([]interface{})
	seedDetails, _ := st["tvboxLastFetchSeeds"].([]interface{})
	out := map[string]interface{}{
		"at":          str(summary, "at"),
		"reason":      str(summary, "reason"),
		"seeds":       numOf(summary, "seeds"),
		"seedsOk":     numOf(summary, "seedsOk"),
		"total":       numOf(summary, "total"),
		"ok":          numOf(summary, "ok"),
		"added":       numOf(summary, "added"),
		"items":       items,
		"seedDetails": seedDetails,
		"lastFetchAt": str(st, "tvboxLastFetchAt"),
		"nextRunAt":   nextIso,
	}
	sendJSON(w, 200, out)
}
