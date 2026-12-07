package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

func mustJSON(v interface{}) []byte {
	b, _ := json.Marshal(v)
	return b
}

func itoa(n int) string { return strconv.Itoa(n) }

func hostFromURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	return u.Host, true
}

/* ------------------------- /api/meta ------------------------- */

func handleMeta(w http.ResponseWriter, r *http.Request) {
	site := loadSite()
	st := loadSettings()

	out := map[string]interface{}{}
	for k, v := range site {
		out[k] = v
	}
	out["adminProtected"] = true

	// 上次更新：settings.dataUpdatedAt，缺失时按条目时间推算
	updatedAt := st["dataUpdatedAt"]
	if updatedAt == nil || updatedAt == "" {
		var last int64
		for _, c := range loadConfigs() {
			for _, k := range []string{"createdAt", "updatedAt"} {
				if t, ok := parseJSDate(str(c, k)); ok && t > last {
					last = t
				}
			}
		}
		if last > 0 {
			updatedAt = isoFromMillis(last)
		} else {
			updatedAt = nil
		}
	}
	out["updatedAt"] = updatedAt

	// 状态检测于：settings.dataCheckedAt，缺失时按 checks[].at 推算
	checkedAt := st["dataCheckedAt"]
	if checkedAt == nil || checkedAt == "" {
		var last int64
		for _, v := range loadChecks() {
			if t, ok := parseJSDate(str(v, "at")); ok && t > last {
				last = t
			}
		}
		if last > 0 {
			checkedAt = isoFromMillis(last)
		} else {
			checkedAt = nil
		}
	}
	out["checkedAt"] = checkedAt

	mode := str(st, "homeTimeMode")
	if mode != "content" && mode != "check" && mode != "both" {
		mode = "content"
	}
	out["homeTimeMode"] = mode
	emailOn, _ := st["emailVerify"].(bool)
	out["emailVerify"] = emailOn && str(st, "smtpHost") != ""
	capOn, _ := st["registerCaptcha"].(bool)
	out["registerCaptcha"] = capOn

	principal := principalOf(r)
	times := int(numOf(st, "checkAllTimes"))
	windowMin := int(numOf(st, "checkAllWindowMin"))
	maxItems := int(numOf(st, "checkAllMaxItems"))
	out["checkAll"] = map[string]interface{}{
		"unlimited":     principal != nil,
		"left":          pick(principal != nil, -1, times),
		"times":         times,
		"windowMin":     windowMin,
		"retryAfterSec": 0,
		"maxItems":      maxItems,
	}

	mirrors := ghMirrorsOf(st)
	enabledCount := 0
	for _, m := range mirrors {
		if b, ok := m["enabled"].(bool); !ok || b {
			enabledCount++
		}
	}
	autoOn, _ := st["githubAutoDiscover"].(bool)
	out["mirrorAuto"] = map[string]interface{}{
		"enabled":   autoOn,
		"min":       int(numOf(st, "githubAutoDiscoverMin")),
		"updatedAt": st["githubAutoDiscoverAt"],
		"count":     enabledCount,
		"total":     len(mirrors),
	}

	tvAuto, _ := st["tvboxAutoFetch"].(bool)
	delay := int(numOf(st, "tvboxManualDelaySec"))
	if delay < 5 {
		delay = 5
	}
	if delay > 86400 {
		delay = 86400
	}
	modeT := "auto"
	if str(st, "tvboxAutoMode") == "manual" {
		modeT = "manual"
	}
	out["tvboxAuto"] = map[string]interface{}{
		"enabled":       tvAuto,
		"mode":          modeT,
		"delaySec":      delay,
		"at":            pickStr(str(st, "tvboxAutoFetchAt") != "", str(st, "tvboxAutoFetchAt"), "03:00"),
		"min":           int(numOf(st, "tvboxAutoFetchMin")),
		"lastAt":        st["tvboxLastFetchAt"],
		"nextAt":        tvboxNextRunAt(st, time.Now()),
		"customSources": len(asSlice(st["tvboxCustomSources"])),
	}

	sendJSON(w, 200, out)
}

func pick(cond bool, a, b int) int {
	if cond {
		return a
	}
	return b
}

func pickStr(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

func asSlice(v interface{}) []interface{} {
	if s, ok := v.([]interface{}); ok {
		return s
	}
	return nil
}

func parseJSDate(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000Z", "2006-01-02T15:04:05Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli(), true
		}
	}
	return 0, false
}

/* ------------------------- /api/settings ------------------------- */

func handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	st := loadSettings()
	out := make(map[string]interface{}, len(st))
	for k, v := range st {
		out[k] = v
	}
	// 密码不回传，只告诉前端「有没有设置」
	out["smtpPass"] = ""
	out["smtpPassSet"] = str(st, "smtpPass") != ""
	sendJSON(w, 200, out)
}

func handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	body := readBody(r, 1<<20)
	cur := loadSettings()
	next := make(map[string]interface{}, len(cur))
	for k, v := range cur {
		next[k] = v
	}
	for k, v := range body {
		if k == "smtpPass" && v == "" {
			continue // 留空表示不修改已有授权码
		}
		if _, known := cur[k]; known {
			next[k] = v
		}
	}
	if err := saveSettings(next); err != nil {
		sendErr(w, 500, "保存失败："+err.Error())
		return
	}
	handleSettingsGet(w, r)
}

/* ------------------------- /api/checks ------------------------- */
