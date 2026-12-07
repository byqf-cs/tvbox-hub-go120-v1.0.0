package main

import (
	"net/http"
	"sort"
	"sync"
	"time"
)

/* ------------------------- 收藏保护 ------------------------- */

func loadAdminFavIDs() []string {
	var raw []interface{}
	if err := readJSONFile(favF, &raw); err != nil {
		// 兼容 {items:[...]} 结构
		var m map[string]interface{}
		if err2 := readJSONFile(favF, &m); err2 == nil {
			raw = asSlice(m["items"])
		}
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// protectedIDs 后台收藏 + 前台用户收藏，这些条目不允许被自动清除。
func protectedIDs() map[string]bool {
	set := map[string]bool{}
	for _, id := range loadAdminFavIDs() {
		set[id] = true
	}
	for _, u := range loadUsers() {
		for _, id := range asSlice(u["favorites"]) {
			if s, ok := id.(string); ok {
				set[s] = true
			}
		}
	}
	return set
}

/* ------------------------- 容量控制 ------------------------- */

type retentionResult struct {
	List      []map[string]interface{}
	DeletedBad int
	DeletedOver int
	RemovedIDs []string
}

// enforceRetention 复刻 server.js：
// ① 连续失效清理（autoCleanBadDays 天内连续 autoCleanBadTimes 次失效）
// ② 条数上限（超出从最旧的开始删），收藏一律跳过。
func enforceRetention(list []map[string]interface{}) retentionResult {
	s := loadSettings()
	days := int(numOf(s, "autoCleanBadDays"))
	times := int(numOf(s, "autoCleanBadTimes"))
	maxN := int(numOf(s, "maxConfigs"))
	res := retentionResult{List: list, RemovedIDs: []string{}}
	if (days <= 0 || times <= 0) && maxN <= 0 {
		return res
	}

	prot := protectedIDs()
	cur := list

	if days > 0 && times > 0 {
		cm := loadChecks()
		windowStart := time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
		kept := make([]map[string]interface{}, 0, len(cur))
		for _, it := range cur {
			if prot[str(it, "id")] {
				kept = append(kept, it)
				continue
			}
			c := cm[normURL(str(it, "url"))]
			streak := 0
			first := int64(0)
			if c != nil {
				if okv, ok := c["ok"].(bool); ok && !okv {
					streak = int(numOf(c, "badStreak"))
				}
				if f := str(c, "firstBadAt"); f != "" {
					if t, ok := parseJSDate(f); ok {
						first = t
					}
				}
			}
			if streak >= times && first > 0 && first >= windowStart {
				res.DeletedBad++
				res.RemovedIDs = append(res.RemovedIDs, str(it, "id"))
				continue
			}
			kept = append(kept, it)
		}
		cur = kept
	}

	if maxN > 0 && len(cur) > maxN {
		need := len(cur) - maxN
		type pair struct {
			i  int
			it map[string]interface{}
		}
		cands := make([]pair, 0, len(cur))
		for i, it := range cur {
			if prot[str(it, "id")] {
				continue
			}
			cands = append(cands, pair{i, it})
		}
		sort.SliceStable(cands, func(a, b int) bool {
			return str(cands[a].it, "createdAt") < str(cands[b].it, "createdAt")
		})
		if need > len(cands) {
			need = len(cands)
		}
		drop := map[int]bool{}
		for _, c := range cands[:need] {
			drop[c.i] = true
			res.RemovedIDs = append(res.RemovedIDs, str(c.it, "id"))
		}
		if len(drop) > 0 {
			kept := make([]map[string]interface{}, 0, len(cur)-len(drop))
			for i, it := range cur {
				if drop[i] {
					continue
				}
				kept = append(kept, it)
			}
			cur = kept
			res.DeletedOver = len(drop)
		}
	}
	res.List = cur
	return res
}

func pruneChecks() int {
	s := loadSettings()
	days := int(numOf(s, "checkKeepDays"))
	if days <= 0 {
		return 0
	}
	deadline := time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
	m := loadChecks()
	removed := 0
	for k, v := range m {
		at, ok := parseJSDate(str(v, "at"))
		if !ok || at < deadline {
			delete(m, k)
			removed++
		}
	}
	if removed > 0 {
		_ = saveChecks(m)
	}
	return removed
}

/* ------------------------- 自动检测 ------------------------- */

type lastCheckState struct {
	mu      sync.Mutex
	at      string
	reason  string
	summary map[string]interface{}
	results map[string]map[string]interface{}
}

var lastCheck = &lastCheckState{results: map[string]map[string]interface{}{}}

func runAutoCheck(reason string) map[string]interface{} {
	list := loadConfigs()
	pruneChecks()
	if len(list) == 0 {
		empty := map[string]interface{}{
			"total": 0, "ok": 0, "bad": 0, "deleted": 0,
			"cleanedBad": 0, "trimmed": 0, "protected": 0,
		}
		lastCheck.mu.Lock()
		lastCheck.summary = empty
		lastCheck.mu.Unlock()
		return empty
	}

	type pair struct {
		it map[string]interface{}
		r  checkResult
	}
	results := make([]pair, len(list))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i := range list {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = pair{list[i], checkOneOnce(str(list[i], "url"), true)}
		}(i)
	}
	wg.Wait()

	okN, badN := 0, 0
	badURLs := map[string]bool{}
	resMap := map[string]map[string]interface{}{}
	for _, p := range results {
		if p.r.OK {
			okN++
		} else {
			badN++
			badURLs[normURL(str(p.it, "url"))] = true
		}
		resMap[str(p.it, "id")] = map[string]interface{}{
			"ok": p.r.OK, "status": p.r.Status, "ms": p.r.MS, "kind": p.r.Kind, "error": p.r.Error,
		}
	}

	at := nowISO()
	lastCheck.mu.Lock()
	lastCheck.at = at
	lastCheck.reason = reason
	lastCheck.results = resMap
	lastCheck.mu.Unlock()

	for _, p := range results {
		recordCheck(str(p.it, "url"), p.r)
	}

	s := loadSettings()
	shouldDelete := false
	switch reason {
	case "startup":
		shouldDelete = boolOf(s, "autoDeleteOnStart")
	case "interval":
		shouldDelete = boolOf(s, "autoDeleteOnInterval")
	}

	deleted, protectedCount := 0, 0
	var final []map[string]interface{}
	editConfigs(func(cur []map[string]interface{}) []map[string]interface{} {
		prot := protectedIDs()
		keep := make([]map[string]interface{}, 0, len(cur))
		for _, it := range cur {
			if shouldDelete && badURLs[normURL(str(it, "url"))] {
				if prot[str(it, "id")] {
					protectedCount++
					keep = append(keep, it)
					continue
				}
				deleted++
				delete(resMap, str(it, "id"))
				continue
			}
			keep = append(keep, it)
		}
		r2 := enforceRetention(keep)
		for _, id := range r2.RemovedIDs {
			delete(resMap, id)
		}
		final = r2.List
		lastCheck.mu.Lock()
		lastCheck.summary = map[string]interface{}{
			"total": len(list), "ok": okN, "bad": badN, "deleted": deleted,
			"protected": protectedCount, "cleanedBad": r2.DeletedBad, "trimmed": r2.DeletedOver,
		}
		lastCheck.mu.Unlock()
		return r2.List
	})

	summary := map[string]interface{}{
		"total": len(list), "ok": okN, "bad": badN, "deleted": deleted,
		"protected": protectedCount,
	}
	lastCheck.mu.Lock()
	if lastCheck.summary != nil {
		summary = lastCheck.summary
	}
	lastCheck.mu.Unlock()

	// lastRun 摘要写进设置，首页/后台据此显示
	st := loadSettings()
	run := map[string]interface{}{"at": at, "reason": reason}
	for k, v := range summary {
		run[k] = v
	}
	st["lastRun"] = run
	_ = saveSettings(st)
	_ = final
	return summary
}

/* ------------------------- 处理函数 ------------------------- */

func handleRunCheck(w http.ResponseWriter, r *http.Request) {
	if !hasPerm(r, "check") {
		sendErr(w, 403, "该管理员账号无权检测（需系统用户分配权限）")
		return
	}
	summary := runAutoCheck("manual")
	lastCheck.mu.Lock()
	at := lastCheck.at
	results := lastCheck.results
	lastCheck.mu.Unlock()
	out := map[string]interface{}{}
	for k, v := range summary {
		out[k] = v
	}
	out["at"] = at
	out["results"] = results
	sendJSON(w, 200, out)
}

func handleLastCheck(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	lastCheck.mu.Lock()
	at := lastCheck.at
	reason := lastCheck.reason
	summary := lastCheck.summary
	results := lastCheck.results
	lastCheck.mu.Unlock()
	if at == "" {
		results = map[string]map[string]interface{}{}
	}
	var atOut interface{} = at
	if at == "" {
		atOut = nil
	}
	sendJSON(w, 200, map[string]interface{}{
		"at": atOut, "reason": reason, "summary": summary, "results": results,
	})
}

/* ------------------------- 定时检测 ------------------------- */

func startAutoCheckLoop() {
	go func() {
		for {
			s := loadSettings()
			min := int(numOf(s, "autoCheckIntervalMin"))
			if min <= 0 {
				time.Sleep(30 * time.Second)
				continue
			}
			time.Sleep(time.Duration(maxInt(min, 1)) * time.Minute)
			// 睡眠期间设置可能被改，醒来重新判断
			if int(numOf(loadSettings(), "autoCheckIntervalMin")) <= 0 {
				continue
			}
			runAutoCheck("interval")
		}
	}()
}

func startStartupCheck() {
	s := loadSettings()
	if !boolOf(s, "autoCheckOnStart") {
		return
	}
	go func() {
		time.Sleep(2 * time.Second)
		runAutoCheck("startup")
	}()
}
