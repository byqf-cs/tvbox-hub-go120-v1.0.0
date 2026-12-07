package main

import (
	"sync"
	"time"
)

// DEFAULT_SETTINGS 与 server.js 的 DEFAULT_SETTINGS 逐字段对齐。
// 顺序不重要，但字段名必须一字不差，否则前端读不到。
func defaultSettings() map[string]interface{} {
	return map[string]interface{}{
		"autoCheckOnStart":       false,
		"autoDeleteOnStart":      false,
		"autoCheckIntervalMin":   float64(0),
		"autoDeleteOnInterval":   false,
		"autoImportMin":          float64(0),
		"autoImportSourceIds":    []interface{}{},
		// 允许导入的格式（后缀名，不含点）。m3u / m3u8 即「节目列表」。
		// 所有导入入口共用：不在这个清单里的地址一律不入库。
		"importAllowedExts": []interface{}{"json", "txt", "m3u", "m3u8"},
		// 校验模式：smart（默认，未知类型才拉取判断）/ deep（全部拉取验证）/ off（只看后缀）
		"importVerifyMode": "smart",
		// 线上老数据是否已完成「发布状态」迁移
		"publishMigrated":        false,
		"githubMirror":           true,
		"githubMirrors":          nil,
		"githubAutoDiscover":     false,
		"githubAutoDiscoverMin":  float64(60),
		"githubAutoDiscoverAt":   nil,
		"tvboxAutoFetch":         false,
		"tvboxAutoMode":          "auto",
		"tvboxManualDelaySec":    float64(60),
		"tvboxManualFireAt":      nil,
		"tvboxAutoFetchAt":       "03:00",
		"tvboxAutoFetchMin":      float64(360),
		"tvboxAutoImport":        true,
		"tvboxAutoEnabledAt":     nil,
		"tvboxLastFetchAt":       nil,
		"tvboxLastFetch":         nil,
		"tvboxLastFetchItems":    []interface{}{},
		"tvboxLastFetchSeeds":    []interface{}{},
		"tvboxCustomSources":     []interface{}{},
		"srcSeedsSeeded":         false,
		"emailVerify":            false,
		"welcomeMail":            true,
		"smtpHost":               "",
		"smtpPort":               float64(465),
		"smtpSecure":             true,
		"smtpUser":               "",
		"smtpPass":               "",
		"smtpFrom":               "",
		"lastRun":                nil,
		"lastImport":             nil,
		"checkOnlyKnown":         true,
		"maxConfigs":             float64(0),
		"autoCleanBadDays":       float64(0),
		"autoCleanBadTimes":      float64(0),
		"checkKeepDays":          float64(30),
		"discLogKeep":            float64(20),
		"discLogShow":            float64(10),
		"cookieSecure":           false,
		"insecureTls":            false,
		"tvboxDailyToleranceMin": float64(3),
		"tvboxLastDailySlot":     nil,
		"autoImportSourceMeta":   map[string]interface{}{},
		"trustProxy":             false,
		"proxyHops":              float64(1),
		"guestCheckKnownOnly":    true,
		"egressPerMin":           float64(60),
		"registerCaptcha":        false,
		"abuseLogKeep":           float64(500),
		"listCacheSec":           float64(5),
		"checkAllBatch":          float64(30),
		"checkAllIntervalSec":    float64(1),
		"checkAllWindowMin":      float64(5),
		"checkAllTimes":          float64(1),
		"checkAllMaxItems":       float64(200),
		"checkAllMaxConcurrent":  float64(6),
		"checkAllStaleFirst":     true,
		"homeTimeMode":           "content",
		"dataUpdatedAt":          nil,
		"dataCheckedAt":          nil,
	}
}

var (
	settingsMu    sync.Mutex
	settingsCache map[string]interface{}
)

func loadSettings() map[string]interface{} {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	if settingsCache != nil {
		return settingsCache
	}
	merged := defaultSettings()
	var disk map[string]interface{}
	if err := readJSONFile(settingsF, &disk); err == nil && disk != nil {
		for k, v := range disk {
			merged[k] = v
		}
	}
	settingsCache = merged
	return merged
}

func currentSettings() map[string]interface{} { return loadSettings() }

func saveSettings(next map[string]interface{}) error {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	if err := writeJSONFile(settingsF, next, 0o644); err != nil {
		return err
	}
	settingsCache = next
	return nil
}

// patchSettings 合并部分字段（对应 PUT /api/settings 的语义）
func patchSettings(patch map[string]interface{}) error {
	cur := loadSettings()
	next := make(map[string]interface{}, len(cur)+len(patch))
	for k, v := range cur {
		next[k] = v
	}
	for k, v := range patch {
		next[k] = v
	}
	return saveSettings(next)
}

// bumpDataUpdatedAt 对应 JS 里 editConfigs 自动维护的「内容更新时间」
func bumpDataUpdatedAt() {
	cur := loadSettings()
	cur["dataUpdatedAt"] = nowISO()
	_ = saveSettings(cur)
}

var bootAt = time.Now()
