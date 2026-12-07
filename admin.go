package main

import (
	"net/http"
	"os"
	"time"
)

/* ------------------------- 数据概览 ------------------------- */

type ovFile struct {
	Key   string
	Label string
	Path  string
}

func handleDataOverview(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	files := []ovFile{
		{"configs.json", "接口列表", configsF},
		{"checks.json", "检测结果", checksF},
		{"sources.json", "抓取源", sourcesF},
		{"pending.json", "待审核投稿", pendingF},
		{"users.json", "注册用户", usersF},
		{"favorites.json", "前台收藏", favF},
		{"messages.json", "留言", msgF},
		{"settings.json", "站点设置", settingsF},
		{"site.json", "站点信息", siteF},
		{"abuse.json", "滥用日志", abuseF},
		{"bans.json", "IP 封禁名单", bansF},
		{"discover.json", "自动发现配置", discoverF},
	}

	out := []map[string]interface{}{}
	var totalBytes int64
	for _, f := range files {
		var size int64
		var mtime interface{}
		var count interface{}
		if st, err := os.Stat(f.Path); err == nil {
			size = st.Size()
			mtime = st.ModTime().UTC().Format("2006-01-02T15:04:05.000Z")
			totalBytes += size
			if b, err := os.ReadFile(f.Path); err == nil {
				var arr []interface{}
				if err := unmarshal(b, &arr); err == nil {
					count = len(arr)
				} else {
					var m map[string]interface{}
					if err := unmarshal(b, &m); err == nil {
						count = len(m)
					} else {
						count = 0
					}
				}
			}
		}
		out = append(out, map[string]interface{}{
			"name": f.Key, "label": f.Label, "exists": mtime != nil,
			"size": size, "mtime": mtime, "count": count,
		})
	}

	st := loadSettings()
	banList := loadBans()
	activeBans := 0
	for _, b := range banList {
		if banActive(b) {
			activeBans++
		}
	}

	jobsMu.Lock()
	running := 0
	for _, j := range jobs {
		if j.State == "queued" || j.State == "running" {
			running++
		}
	}
	jobsMu.Unlock()

	hitMu.Lock()
	rateBuckets := len(hitStore)
	hitMu.Unlock()

	quotaMu.Lock()
	quotaKeys := len(quotaStore)
	quotaMu.Unlock()

	egressMu.Lock()
	egressNow := egressUsed
	egressMu.Unlock()

	sendJSON(w, 200, map[string]interface{}{
		"dataDir":    dataDir,
		"totalBytes": totalBytes,
		"files":      out,
		"runtime": map[string]interface{}{
			"uptimeSec":         int(time.Since(bootAt).Seconds()),
			"rateBuckets":       rateBuckets,
			"checkAllQuotaKeys": quotaKeys,
			"runningJobs":       running,
			"egressUsedThisMin": egressNow,
			"egressPerMin":      int(numOf(st, "egressPerMin")),
			"bansTotal":         len(banList),
			"bansActive":        activeBans,
			"banDisabled":       banDisabled,
		},
	})
}
