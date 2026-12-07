package main

import (
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

/* ------------------------- URL 工具 ------------------------- */

func normURL(u string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
}

// normUrl 与 Node 版 normUrl 语义完全一致，作为别名保留以对齐迁移代码。
func normUrl(u string) string {
	return normURL(u)
}

var (
	reHasHTTP  = regexp.MustCompile(`(?i)^https?://`)
	reMissSl   = regexp.MustCompile(`(?i)^https?:/{1,2}`)
	reAnyProto = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`)
)

func normalizeURLInput(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if reHasHTTP.MatchString(s) {
		return s
	}
	if reMissSl.MatchString(s) {
		// http:/example.com → http://example.com
		i := strings.Index(s, ":")
		scheme := s[:i]
		rest := strings.TrimLeft(s[i+1:], "/")
		return scheme + "://" + rest
	}
	if reAnyProto.MatchString(s) {
		return s
	}
	return "http://" + strings.TrimLeft(s, "/")
}

func hostOf(u string) string {
	if h, ok := hostFromURL(u); ok {
		return h
	}
	if len(u) > 40 {
		return u[:40]
	}
	if u == "" {
		return "未命名"
	}
	return u
}

func newItem(name, url, note string) map[string]interface{} {
	nm := strings.TrimSpace(name)
	if nm == "" {
		nm = hostOf(url)
	}
	// published=false：新进来的（导入 / 自动抓取 / 手动添加 / 投稿审核）一律只进后台，
	// 必须由管理员在后台点「发布」才会出现在前台主页。
	return map[string]interface{}{
		"id":        randHex(8),
		"name":      nm,
		"url":       strings.TrimSpace(url),
		"note":      strings.TrimSpace(note),
		"createdAt": nowISO(),
		"recommend": false,
		"hidden":    false,
		"published": false,
	}
}

// publishedOf 读取发布状态。老数据没有该字段时视为「已发布」，
// 避免升级后前台列表突然被清空（启动迁移会把这些条目补成 true）。
func publishedOf(c map[string]interface{}) bool {
	if v, ok := c["published"].(bool); ok {
		return v
	}
	return true
}

// sanitizeConfigForPublic 去掉后台专用字段（发布状态本身不需要给前台看）。
func sanitizeConfigForPublic(c map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(c))
	for k, v := range c {
		out[k] = v
	}
	delete(out, "published")
	return out
}

/* ------------------------- 公开列表缓存 ------------------------- */

type listCacheT struct {
	mu    sync.Mutex
	at    time.Time
	etag  string
	body  []byte
	valid bool
}

var publicCache listCacheT

func dropPublicListCache() {
	publicCache.mu.Lock()
	publicCache.valid = false
	publicCache.body = nil
	publicCache.mu.Unlock()
}

/* ------------------------- 处理函数 ------------------------- */

func handleConfigsList(w http.ResponseWriter, r *http.Request) {
	publicScope := r.URL.Query().Get("scope") == "public"
	if !publicScope {
		sendJSON(w, 200, map[string]interface{}{"items": loadConfigs()})
		return
	}
	st := loadSettings()
	ttl := int(numOf(st, "listCacheSec"))
	if ttl < 0 {
		ttl = 0
	}
	if ttl > 600 {
		ttl = 600
	}

	publicCache.mu.Lock()
	defer publicCache.mu.Unlock()
	now := time.Now()
	need := !publicCache.valid || publicCache.body == nil || ttl == 0 || now.Sub(publicCache.at) > time.Duration(ttl)*time.Second
	if need {
		all := loadConfigs()
		list := make([]map[string]interface{}, 0, len(all))
		for _, c := range all {
			if b, _ := c["hidden"].(bool); b {
				continue
			}
			// 只把管理员点过「发布」的条目放到前台
			if !publishedOf(c) {
				continue
			}
			list = append(list, sanitizeConfigForPublic(c))
		}
		// 推荐优先（稳定排序）
		rec, nor := make([]map[string]interface{}, 0, len(list)), make([]map[string]interface{}, 0, len(list))
		for _, c := range list {
			if b, _ := c["recommend"].(bool); b {
				rec = append(rec, c)
			} else {
				nor = append(nor, c)
			}
		}
		body := mustJSON(map[string]interface{}{"items": append(rec, nor...)})
		sum := sha1.Sum(body)
		publicCache.at = now
		publicCache.body = body
		publicCache.etag = `"` + hex.EncodeToString(sum[:])[:16] + `"`
		publicCache.valid = true
	}

	cache := "no-cache"
	if ttl > 0 {
		cache = "public, max-age=" + itoa(ttl)
	}
	if r.Header.Get("If-None-Match") == publicCache.etag {
		w.Header().Set("ETag", publicCache.etag)
		w.Header().Set("Cache-Control", cache)
		w.WriteHeader(304)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("ETag", publicCache.etag)
	w.WriteHeader(200)
	_, _ = w.Write(publicCache.body)
}

func handleConfigsCreate(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 1<<20)
	rawURL := normalizeURLInput(str(body, "url"))
	if strings.TrimSpace(rawURL) == "" {
		sendErr(w, 400, "缺少 url")
		return
	}
	key := normURL(rawURL)

	var duplicate map[string]interface{}
	var created map[string]interface{}
	trimmed := 0

	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		for _, it := range list {
			if normURL(str(it, "url")) == key {
				duplicate = map[string]interface{}{
					"id": str(it, "id"), "name": str(it, "name"), "url": str(it, "url"),
					"note": str(it, "note"), "createdAt": str(it, "createdAt"),
				}
				return list
			}
		}
		it := newItem(str(body, "name"), rawURL, str(body, "note"))
		// 手动添加时可以直接勾选「立即发布到前台」
		if v, ok := body["published"].(bool); ok {
			it["published"] = v
		}
		created = it
		next := append([]map[string]interface{}{it}, list...)
		r := enforceRetention(next)
		trimmed = r.DeletedOver
		return r.List
	})

	if duplicate != nil {
		sendJSON(w, 409, map[string]interface{}{
			"error": "列表里已经有相同的接口地址了", "duplicate": duplicate,
		})
		return
	}
	dropPublicListCache()
	sendJSON(w, 200, map[string]interface{}{"item": created, "trimmed": trimmed, "cleanedBad": 0})
}

func handleConfigsBatch(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 32<<20)
	rows, _ := body["items"].([]interface{})
	added := 0
	var final []map[string]interface{}

	// 先按「允许的导入格式」过滤，再入库
	cands := make([]map[string]interface{}, 0, len(rows))
	for _, raw := range rows {
		row, _ := raw.(map[string]interface{})
		u := strings.TrimSpace(str(row, "url"))
		if u == "" {
			continue
		}
		cands = append(cands, map[string]interface{}{
			"name": str(row, "name"), "url": u, "note": str(row, "note"),
		})
	}
	fr := filterImportItems(cands, loadSettings(), 300)

	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		exist := map[string]bool{}
		for _, it := range list {
			exist[normURL(str(it, "url"))] = true
		}
		for _, row := range fr.Kept {
			u := strings.TrimSpace(str(row, "url"))
			key := normURL(u)
			if u == "" || exist[key] {
				continue
			}
			exist[key] = true
			list = append(list, newItem(str(row, "name"), u, str(row, "note")))
			added++
		}
		r := enforceRetention(list)
		final = r.List
		return r.List
	})
	dropPublicListCache()
	sendJSON(w, 200, map[string]interface{}{
		"added": added, "total": len(final),
		"dropped": len(fr.Dropped), "droppedItems": fr.Dropped,
	})
}

func handleConfigsBatchDelete(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if !hasPerm(r, "deleteConfig") {
		sendErr(w, 403, "该管理员账号无权删除接口（需系统用户分配权限）")
		return
	}
	body := readBody(r, 4<<20)
	rawIDs, _ := body["ids"].([]interface{})
	ids := map[string]bool{}
	for _, v := range rawIDs {
		if s, ok := v.(string); ok {
			ids[s] = true
		}
	}
	if len(ids) == 0 {
		sendErr(w, 400, "没有选中任何条目")
		return
	}
	skipFav := true
	if v, ok := body["skipFavorites"].(bool); ok {
		skipFav = v
	}
	prot := map[string]bool{}
	if skipFav {
		prot = protectedIDs()
	}

	deleted, skipped := 0, 0
	var final []map[string]interface{}
	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		before := len(list)
		kept := make([]map[string]interface{}, 0, len(list))
		for _, it := range list {
			if ids[str(it, "id")] {
				if prot[str(it, "id")] {
					skipped++
					kept = append(kept, it)
					continue
				}
				continue
			}
			kept = append(kept, it)
		}
		deleted = before - len(kept) - skipped
		final = kept
		return kept
	})
	dropPublicListCache()
	sendJSON(w, 200, map[string]interface{}{"deleted": deleted, "skipped": skipped, "total": len(final)})
}

/* ------------------------- 发布到前台 ------------------------- */

// handleConfigsPublish 批量设置 / 取消「发布到前台」。
// 取消发布时顺手清掉推荐位，避免前台出现一条推荐却看不见的条目。
func handleConfigsPublish(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 4<<20)
	rawIDs, _ := body["ids"].([]interface{})
	val, _ := body["value"].(bool)
	ids := map[string]bool{}
	for _, v := range rawIDs {
		if s, ok := v.(string); ok && s != "" {
			ids[s] = true
		}
	}
	if len(ids) == 0 {
		sendErr(w, 400, "没有选中任何条目")
		return
	}
	changed := 0
	var final []map[string]interface{}
	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		for _, it := range list {
			if !ids[str(it, "id")] {
				continue
			}
			// 被隐藏的条目不能直接发布，必须先取消隐藏（避免前台看不到又占着发布位）
			if val {
				if b, _ := it["hidden"].(bool); b {
					continue
				}
			}
			if publishedOf(it) != val {
				it["published"] = val
				it["updatedAt"] = nowISO()
				changed++
			}
			if !val {
				it["recommend"] = false
			}
		}
		final = list
		return list
	})
	dropPublicListCache()
	published := 0
	for _, it := range final {
		if publishedOf(it) {
			published++
		}
	}
	sendJSON(w, 200, map[string]interface{}{
		"ok": true, "changed": changed, "published": published, "total": len(final),
	})
}

// handleConfigsPublishOne 单条发布 / 取消发布（行内按钮用）。
func handleConfigsPublishOne(w http.ResponseWriter, r *http.Request, id string) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 2<<10)
	val, _ := body["value"].(bool)
	var out map[string]interface{}
	found := false
	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		for _, it := range list {
			if str(it, "id") != id {
				continue
			}
			found = true
			if val {
				if b, _ := it["hidden"].(bool); b {
					return list
				}
			}
			it["published"] = val
			it["updatedAt"] = nowISO()
			if !val {
				it["recommend"] = false
			}
			out = it
			break
		}
		return list
	})
	dropPublicListCache()
	if !found {
		sendErr(w, 404, "该接口不存在（可能已被删除）")
		return
	}
	if out == nil {
		sendErr(w, 400, "该接口已隐藏，请先取消隐藏再发布")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "id": id, "published": val})
}

// migratePublishFlag 老数据升级：没有 published 字段的条目补成 true（保持原样在前台显示），
// 之后新进来的一切都默认 false，必须管理员手动发布。
func migratePublishFlag() {
	st := loadSettings()
	if boolOf(st, "publishMigrated") {
		return
	}
	list := loadConfigs()
	changed := false
	for _, it := range list {
		if _, ok := it["published"].(bool); !ok {
			it["published"] = true
			changed = true
		}
	}
	if changed {
		_ = saveConfigs(list)
	}
	_ = patchSettings(map[string]interface{}{"publishMigrated": true})
}

func handleConfigsUpdate(w http.ResponseWriter, r *http.Request, id string) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 64<<10)
	var out map[string]interface{}
	var found bool
	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		for _, it := range list {
			if str(it, "id") != id {
				continue
			}
			found = true
			if v, ok := body["name"]; ok {
				if s, _ := v.(string); strings.TrimSpace(s) != "" {
					it["name"] = strings.TrimSpace(s)
				}
			}
			if v, ok := body["url"]; ok {
				if s, _ := v.(string); strings.TrimSpace(s) != "" {
					it["url"] = normalizeURLInput(s)
				}
			}
			if v, ok := body["note"]; ok {
				if s, _ := v.(string); true {
					it["note"] = strings.TrimSpace(s)
				}
			}
			if v, ok := body["published"].(bool); ok {
				it["published"] = v
				if !v {
					it["recommend"] = false
				}
			}
			it["updatedAt"] = nowISO()
			out = it
			break
		}
		return list
	})
	dropPublicListCache()
	if !found {
		sendErr(w, 404, "该接口不存在（可能已被删除）")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"item": out})
}

func handleConfigsDelete(w http.ResponseWriter, r *http.Request, id string) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if !hasPerm(r, "deleteConfig") {
		sendErr(w, 403, "该管理员账号无权删除接口（需系统用户分配权限）")
		return
	}
	removed := false
	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		kept := make([]map[string]interface{}, 0, len(list))
		for _, it := range list {
			if str(it, "id") == id {
				removed = true
				continue
			}
			kept = append(kept, it)
		}
		return kept
	})
	dropPublicListCache()
	if !removed {
		sendErr(w, 404, "该接口不存在（可能已被删除）")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true})
}

var reFlagPath = regexp.MustCompile(`^/api/configs/([a-f0-9]{8,})/(recommend|hide|hidden)$`)

func handleConfigFlag(w http.ResponseWriter, r *http.Request, id, field string) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 2<<10)
	val, _ := body["value"].(bool)
	key := "hidden"
	if field == "recommend" {
		key = "recommend"
	}
	var out map[string]interface{}
	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		for _, it := range list {
			if str(it, "id") != id {
				continue
			}
			it[key] = val
			if val && key == "recommend" {
				it["hidden"] = false
			}
			if val && key == "hidden" {
				it["recommend"] = false
			}
			out = it
			break
		}
		return list
	})
	dropPublicListCache()
	if out == nil {
		sendErr(w, 404, "该接口不存在（可能已被删除）")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true, "id": id, key: out[key]})
}
