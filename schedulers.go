package main

import (
	"net/http"
	"time"
)

/* ------------------------- 自动导入（按配置的抓取源定期入库） ------------------------- */

var autoImportRunning bool

// runAutoImport 复刻 server.js：按 autoImportSourceIds 挑抓取源，抓回后解析出新地址入库。
func runAutoImport(reason string) map[string]interface{} {
	if autoImportRunning {
		return map[string]interface{}{"skipped": true, "reason": "已有导入任务在跑"}
	}
	autoImportRunning = true
	defer func() { autoImportRunning = false }()

	s := loadSettings()
	ids := asSlice(s["autoImportSourceIds"])
	idSet := map[string]bool{}
	for _, v := range ids {
		if sv, ok := v.(string); ok && sv != "" {
			idSet[sv] = true
		}
	}
	var sources []map[string]interface{}
	for _, x := range loadSources() {
		if idSet[str(x, "id")] {
			sources = append(sources, x)
		}
	}
	emptySummary := func() map[string]interface{} {
		return map[string]interface{}{
			"at": nowISO(), "reason": reason, "sources": len(sources),
			"scanned": 0, "added": 0, "dropped": 0, "reports": []interface{}{},
		}
	}
	if len(sources) == 0 {
		return emptySummary()
	}

	scanned, added, dropped := 0, 0, 0
	reports := []interface{}{}
	seenRun := map[string]bool{}
	for _, c := range loadConfigs() {
		seenRun[normURL(str(c, "url"))] = true
	}
	mirrorOn := boolOf(s, "githubMirror")

	for _, src := range sources {
		page := fetchPage(str(src, "url"), mirrorOn, 30*time.Second)
		if page.Error != "" {
			reports = append(reports, map[string]interface{}{
				"name": str(src, "name"), "url": str(src, "url"), "error": page.Error,
				"scanned": 0, "added": 0, "dropped": 0, "mirror": "",
			})
			continue
		}
		var items []map[string]interface{}
		if page.IsHTML {
			items = extractLinksFromHTML(page.Text, str(src, "url"))
		} else {
			for _, x := range parseImportText(page.Text) {
				items = append(items, map[string]interface{}{"name": x.Name, "url": x.URL})
			}
		}
		scanned += len(items)

		var fresh []map[string]interface{}
		for _, it := range items {
			k := normURL(str(it, "url"))
			if k == "" || seenRun[k] {
				continue
			}
			seenRun[k] = true
			fresh = append(fresh, it)
		}

		// 所有导入入口统一走格式过滤：
		// 只认「允许的导入格式」，明显是网页/图片/脚本/压缩包的一律丢弃。
		// 每轮最多实测 80 个地址，避免抓取源里链接太多时把服务器拖死。
		fr := filterImportItems(fresh, s, 80)
		toAdd := fr.Kept
		dropThis := len(fr.Dropped)

		nAdded := 0
		if len(toAdd) > 0 {
			editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
				exist := map[string]bool{}
				for _, it := range list {
					exist[normURL(str(it, "url"))] = true
				}
				for _, it := range toAdd {
					k := normURL(str(it, "url"))
					if k == "" || exist[k] {
						continue
					}
					exist[k] = true
					list = append(list, newItem(str(it, "name"), str(it, "url"), ""))
					nAdded++
				}
				r2 := enforceRetention(list)
				return r2.List
			})
		}
		added += nAdded
		dropped += dropThis
		reports = append(reports, map[string]interface{}{
			"name": str(src, "name"), "url": str(src, "url"), "error": "",
			"scanned": len(items), "added": nAdded, "dropped": dropThis, "mirror": page.Mirror,
		})
	}

	at := nowISO()
	summary := map[string]interface{}{
		"at": at, "reason": reason, "sources": len(sources),
		"scanned": scanned, "added": added, "dropped": dropped, "reports": reports,
	}
	_ = patchSettings(map[string]interface{}{
		"lastImport": map[string]interface{}{
			"at": at, "reason": reason, "sources": len(sources),
			"scanned": scanned, "added": added, "dropped": dropped,
		},
	})
	return summary
}

/* ------------------------- 后台定时调度（读设置自驱动，无需在设置变更时重置） ------------------------- */

// startAutoImportLoop 每 autoImportMin 分钟执行一次自动导入。
func startAutoImportLoop() {
	go func() {
		for {
			s := loadSettings()
			min := int(numOf(s, "autoImportMin"))
			if min <= 0 || len(asSlice(s["autoImportSourceIds"])) == 0 {
				time.Sleep(30 * time.Second)
				continue
			}
			time.Sleep(time.Duration(maxInt(min, 1)) * time.Minute)
			if int(numOf(loadSettings(), "autoImportMin")) <= 0 {
				continue
			}
			runAutoImport("interval")
		}
	}()
}

// startTvboxAutoFetchLoop 每 30 秒检查一次是否到点，到点则自动抓取。
func startTvboxAutoFetchLoop() {
	go func() {
		for {
			time.Sleep(30 * time.Second)
			st := loadSettings()
			if !boolOf(st, "tvboxAutoFetch") {
				continue
			}
			now := time.Now()
			if !tvboxIsDue(st, now) {
				continue
			}
			slot := tvboxDailySlot(st, now)
			isDaily := slot != 0 && abs64(now.UnixMilli()-slot) <= tvboxToleranceMs(st)
			runTvboxAutoFetch("interval", false)
			if isDaily {
				_ = patchSettings(map[string]interface{}{"tvboxLastDailySlot": isoFromMillis(slot)})
			}
		}
	}()
}

// startGithubAutoDiscoverLoop 定期实测镜像候选池并更新内置镜像。
func startGithubAutoDiscoverLoop() {
	go func() {
		for {
			time.Sleep(60 * time.Second)
			st := loadSettings()
			if !boolOf(st, "githubAutoDiscover") {
				continue
			}
			min := int(numOf(st, "githubAutoDiscoverMin"))
			if min <= 0 {
				min = 30 // 0 视为 30 分钟，避免频繁实测
			}
			var last int64
			if str(st, "githubAutoDiscoverAt") != "" {
				last, _ = parseJSDate(str(st, "githubAutoDiscoverAt"))
			}
			if last > 0 && time.Now().UnixMilli()-last < int64(min)*60000 {
				continue
			}
			runAutoDiscover("interval")
		}
	}()
}

/* ------------------------- 立即执行一次自动导入（手动触发） ------------------------- */

func handleRunImport(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if !hasPerm(r, "importExport") {
		sendErr(w, 403, "该管理员账号无权导入（需系统用户分配权限）")
		return
	}
	summary := runAutoImport("manual")
	if skipped, _ := summary["skipped"].(bool); skipped {
		sendJSON(w, 200, map[string]interface{}{"skipped": true, "reason": str(summary, "reason")})
		return
	}
	sendJSON(w, 200, summary)
}
