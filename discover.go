package main

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ghDiscoverBuiltin 与 server.js 的 GH_DISCOVER_BUILTIN 保持一致：自动发现镜像代理时的候选池。
var ghDiscoverBuiltin = []string{
	"https://ghfast.top/{url}",
	"https://gh-proxy.com/{url}",
	"https://gh-proxy.org/{url}",
	"https://v6.gh-proxy.org/{url}",
	"https://ghproxy.net/{url}",
	"https://ghproxy.homeboyc.cn/{url}",
	"https://mirror.ghproxy.com/{url}",
	"https://gh.llkk.cc/{url}",
	"https://moeyy.cn/gh-proxy/{url}",
	"https://hub.gitmirror.com/{url}",
	"https://ghp.ci/{url}",
	"https://github.akams.cn/{url}",
	"https://gh-proxy.at9.net/{url}",
	"https://ghproxy.cn/{url}",
	"https://ghproxy.cc/{url}",
	"https://toolwa.com/github/{url}",
	"https://d.serctl.com/{url}",
	"https://g.blfrp.cn/{url}",
	"https://mip.cnzzla.com/{url}",
}

// ghTestRaw 实测用的目标文件：小、稳定、含特征字样（linux）。
const ghTestRaw = "https://raw.githubusercontent.com/torvalds/linux/master/README"

var reMirrorIdClean = regexp.MustCompile(`[^a-z0-9.-]`)

var (
	discoverMu      sync.Mutex
	discoverRunning bool
)

// testMirrorTemplate 实测一个代理模板是否可用（与 server.js 的 testMirrorTemplate 对齐）。
func testMirrorTemplate(tpl string, timeout time.Duration) map[string]interface{} {
	raw := applyMirrorTpl(tpl, ghTestRaw)
	t0 := time.Now()
	r := fetchPageOnce(raw, timeout)
	ms := time.Since(t0).Milliseconds()
	if r.Error != "" {
		return map[string]interface{}{"ok": false, "error": r.Error, "ms": ms, "url": raw}
	}
	if !strings.Contains(strings.ToLower(r.Text), "linux") {
		return map[string]interface{}{"ok": false, "error": "有响应但内容不是目标文件（可能是代理错误页）", "ms": ms, "url": raw}
	}
	return map[string]interface{}{"ok": true, "error": "", "ms": ms, "url": raw}
}

// testMirrorPool 并发跑一批候选（池大小 poolSize）。
func testMirrorPool(list []map[string]interface{}, poolSize int) []map[string]interface{} {
	results := make([]map[string]interface{}, len(list))
	n := len(list)
	if n == 0 {
		return results
	}
	if poolSize < 1 {
		poolSize = 1
	}
	if poolSize > n {
		poolSize = n
	}
	var (
		idx int
		mu  sync.Mutex
		wg  sync.WaitGroup
	)
	worker := func() {
		defer wg.Done()
		for {
			mu.Lock()
			if idx >= n {
				mu.Unlock()
				return
			}
			i := idx
			idx++
			mu.Unlock()
			item := list[i]
			r := testMirrorTemplate(str(item, "tpl"), 8*time.Second)
			results[i] = map[string]interface{}{
				"tpl":   str(item, "tpl"),
				"label": str(item, "label"),
				"ok":    r["ok"],
				"error": r["error"],
				"ms":    r["ms"],
				"url":   r["url"],
			}
		}
	}
	wg.Add(poolSize)
	for i := 0; i < poolSize; i++ {
		go worker()
	}
	wg.Wait()
	return results
}

// runAutoDiscover 自动实测候选镜像池，把能用的加入设置，停用这次实测失败的已自动项。
func runAutoDiscover(reason string) map[string]interface{} {
	discoverMu.Lock()
	if discoverRunning {
		discoverMu.Unlock()
		return map[string]interface{}{"skipped": true, "reason": "已有任务在跑"}
	}
	discoverRunning = true
	discoverMu.Unlock()
	defer func() {
		discoverMu.Lock()
		discoverRunning = false
		discoverMu.Unlock()
	}()

	list := make([]map[string]interface{}, 0, len(ghDiscoverBuiltin))
	for _, tpl := range ghDiscoverBuiltin {
		list = append(list, map[string]interface{}{
			"tpl":   tpl,
			"label": hostOf(strings.ReplaceAll(tpl, "/{url}", "")),
		})
	}
	results := testMirrorPool(list, 6)
	st := loadSettings()
	cur := ghMirrorsOf(st)
	have := map[string]bool{}
	for _, m := range cur {
		have[str(m, "tpl")] = true
	}
	okSet := map[string]bool{}
	okCount := 0
	for _, r := range results {
		if b, _ := r["ok"].(bool); b {
			okSet[str(r, "tpl")] = true
			okCount++
		}
	}

	// 新加入且这次实测成功的项
	var fresh []map[string]interface{}
	for _, r := range results {
		if b, _ := r["ok"].(bool); !b || have[str(r, "tpl")] {
			continue
		}
		fresh = append(fresh, r)
	}
	sort.SliceStable(fresh, func(a, b int) bool {
		return numOf(fresh[a], "ms") < numOf(fresh[b], "ms")
	})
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
			"id":      "auto-" + clean,
			"label":   label,
			"tpl":     str(r, "tpl"),
			"builtin": true,
			"auto":    true,
			"enabled": true,
		}
	}

	mergedInput := make([]interface{}, 0, len(fresh)+len(cur))
	for _, m := range fresh {
		mergedInput = append(mergedInput, m)
	}
	disabled := 0
	for _, m := range cur {
		auto, _ := m["auto"].(bool)
		if auto && !okSet[str(m, "tpl")] {
			cp := make(map[string]interface{}, len(m))
			for k, v := range m {
				cp[k] = v
			}
			cp["enabled"] = false
			mergedInput = append(mergedInput, cp)
			disabled++
		} else {
			mergedInput = append(mergedInput, m)
		}
	}
	merged := normalizeGhMirrors(mergedInput)

	next := make(map[string]interface{}, len(st)+2)
	for k, v := range st {
		next[k] = v
	}
	next["githubMirrors"] = merged
	next["githubAutoDiscoverAt"] = nowISO()
	_ = saveSettings(next)

	return map[string]interface{}{
		"ok": okCount, "total": len(results), "added": len(fresh), "disabled": disabled, "reason": reason,
	}
}
