package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
)

/* ------------------------- 全量配置备份 / 恢复 / 恢复默认 ------------------------- */

// 参与全量备份的数据文件（不含 .secret 会话签名密钥，避免备份文件外泄后被伪造会话）。
var backupDataFiles = []string{
	"configs.json", "pending.json", "sources.json", "settings.json",
	"checks.json", "favorites.json", "site.json", "auth.json",
	"users.json", "messages.json", "abuse.json", "bans.json",
	"discover.json", "gh.json",
}

// readAllData 读取数据目录下所有备份文件的内容，文件不存在或损坏则跳过。
func readAllData() map[string]interface{} {
	out := map[string]interface{}{}
	for _, name := range backupDataFiles {
		fp := filepath.Join(dataDir, name)
		b, err := os.ReadFile(fp)
		if err != nil || len(b) == 0 {
			continue
		}
		var v interface{}
		if json.Unmarshal(b, &v) == nil {
			out[name] = v
		}
	}
	return out
}

// writeAllData 把备份里的每个文件原子写回；只接受白名单内的固定文件名，避免路径穿越。
func writeAllData(data map[string]interface{}) error {
	for _, name := range backupDataFiles {
		v, ok := data[name]
		if !ok {
			continue
		}
		if err := writeJSONFile(filepath.Join(dataDir, name), v, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// resetAllCaches 导入后清空各内存缓存，让后续读取重新从磁盘加载。
func resetAllCaches() {
	authMu.Lock()
	authCache = nil
	authMu.Unlock()

	settingsMu.Lock()
	settingsCache = nil
	settingsMu.Unlock()

	discMu.Lock()
	discCache = nil
	discMu.Unlock()

	ghAuthMu.Lock()
	ghAuthCache = nil
	ghAuthMu.Unlock()

	dropPublicListCache()
}

// handleConfigExport 导出全部站点数据（完整备份）为 JSON 文件，仅系统用户。
func handleConfigExport(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	payload := map[string]interface{}{
		"app":        "tvbox-hub",
		"version":    1,
		"exportedAt": nowISO(),
		"data":       readAllData(),
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		sendErr(w, 500, "序列化失败")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="tvbox-hub-backup.json"`)
	w.Header().Set("Content-Length", itoa(len(b)))
	w.WriteHeader(200)
	_, _ = w.Write(b)
}

// handleConfigImport 从备份文件恢复全部站点数据，仅系统用户。
func handleConfigImport(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	body := readBody(r, 64<<20)
	data, _ := body["data"].(map[string]interface{})
	if len(data) == 0 {
		sendErr(w, 400, "备份文件缺少 data 字段或内容为空")
		return
	}
	if err := writeAllData(data); err != nil {
		sendErr(w, 500, "写入失败："+err.Error())
		return
	}
	resetAllCaches()
	sendJSON(w, 200, map[string]interface{}{"ok": true, "count": len(data)})
}

// handleConfigReset 恢复默认配置：设置回默认 + 抓取源恢复为内置清单（接口列表及其余数据保留）。
func handleConfigReset(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	if err := saveSettings(defaultSettings()); err != nil {
		sendErr(w, 500, "重置设置失败："+err.Error())
		return
	}
	builtin := make([]map[string]interface{}, 0, len(tvboxSeedSources))
	for _, u := range tvboxSeedSources {
		builtin = append(builtin, mkBuiltinSource(u))
	}
	if err := saveSources(builtin); err != nil {
		sendErr(w, 500, "恢复抓取源失败："+err.Error())
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "sources": len(builtin)})
}
