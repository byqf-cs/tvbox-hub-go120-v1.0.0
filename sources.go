package main

import (
	"net/http"
	"net/url"
	"strings"
)

/* ------------------------- 抓取源：内置清单与命名 ------------------------- */

const (
	srcNoteBuiltin = "内置源"
	srcNoteWeb     = "网络检索获得"
)

// TVBOX_SEED_SOURCES 与 server.js 逐条一致。
var tvboxSeedSources = []string{
	"https://raw.githubusercontent.com/TVboxorg/TVbox/main/dist/list.json",
	"https://raw.githubusercontent.com/TVboxorg/TVbox/main/dist/tvbox.json",
	"https://raw.githubusercontent.com/TVboxorg/TVbox/main/dist/official.json",
	"https://raw.githubusercontent.com/gitoscc/maintv/main/x.json",
	"https://raw.githubusercontent.com/wzh15802/tvbox/main/tv.json",
	"https://raw.githubusercontent.com/keluo8824-cell/tvbox/refs/heads/main/moyu.json",
	"https://raw.githubusercontent.com/keluo8824-cell/tvbox/refs/heads/main/quan.json",
	"https://raw.githubusercontent.com/liu673cn/box/main/m.json",
	"https://raw.githubusercontent.com/xyq254245/xyqonlinerule/main/XYQTVBox.json",
	"https://raw.githubusercontent.com/gaotianliuyun/gao/master/js.json",
	"https://raw.githubusercontent.com/Newtxin/tvbox/main/2.json",
	"https://raw.githubusercontent.com/wxrjck/-YSC-/refs/heads/main/wx.json",
	"https://raw.liucn.cc/box/m.json",
	"https://dxawi.github.io/0/0.json",
	"http://cdn.qiaoji8.com/tvbox.json",
	"http://pandown.pro/tvbox/tvbox.json",
	"https://zzzzz.tv/tv/ys.json",
	"https://weixine.net/ysc.json",
	"https://kjsc0310.github.io/tvy/jk9.json",
}

var reSrcSkipOwner = []string{"dist", "main", "master", "refs", "heads", "js", "box", "tv"}

// srcNameOf 复刻 server.js：取路径最后一段，仓库名有意义时拼成「仓库/文件」。
func srcNameOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return clipRunes(raw, 60)
	}
	segs := []string{}
	for _, s := range strings.Split(u.Path, "/") {
		if s != "" {
			segs = append(segs, s)
		}
	}
	name := ""
	if len(segs) > 0 {
		name = segs[len(segs)-1]
	}
	if len(segs) > 1 {
		owner := segs[0]
		if isWordish(owner) && !containsFold(reSrcSkipOwner, owner) {
			name = owner + "/" + name
		}
	}
	if name == "" {
		name = u.Host
	}
	return clipRunes(name, 60)
}

func isWordish(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func normalizeSource(s map[string]interface{}) map[string]interface{} {
	note := strings.TrimSpace(str(s, "note"))
	if note == "" {
		note = "手动填入"
	}
	out := make(map[string]interface{}, len(s)+3)
	for k, v := range s {
		out[k] = v
	}
	name := str(s, "name")
	if name == "" {
		name = srcNameOf(str(s, "url"))
	}
	out["name"] = name
	out["note"] = clipRunes(note, 20)
	if str(s, "addedAt") == "" {
		if c := str(s, "createdAt"); c != "" {
			out["addedAt"] = c
		} else {
			out["addedAt"] = nil
		}
	}
	fav, _ := s["fav"].(bool)
	out["fav"] = fav
	return out
}

func mkBuiltinSource(raw string) map[string]interface{} {
	now := nowISO()
	return map[string]interface{}{
		"id":        randHex(8),
		"name":      srcNameOf(raw),
		"url":       raw,
		"note":      srcNoteBuiltin,
		"addedAt":   now,
		"createdAt": now,
		"fav":       false,
	}
}

func isBuiltinSource(s map[string]interface{}) bool {
	if s == nil {
		return false
	}
	if str(s, "note") == srcNoteBuiltin {
		return true
	}
	key := normURL(str(s, "url"))
	for _, u := range tvboxSeedSources {
		if normURL(u) == key {
			return true
		}
	}
	return false
}

// loadSourcesView 载入抓取源，并补齐两类自动来源（内置清单只注入一次）。
func loadSourcesView() []map[string]interface{} {
	list := loadSources()
	st := loadSettings()
	have := map[string]bool{}
	for _, s := range list {
		have[normURL(str(s, "url"))] = true
	}
	changed := false
	mk := func(raw, note string) map[string]interface{} {
		now := nowISO()
		return map[string]interface{}{
			"id": randHex(8), "name": srcNameOf(raw), "url": raw, "note": note,
			"addedAt": now, "createdAt": now, "fav": false,
		}
	}

	seeded, _ := st["srcSeedsSeeded"].(bool)
	if !seeded {
		for _, u := range tvboxSeedSources {
			if have[normURL(u)] {
				continue
			}
			list = append(list, mk(u, srcNoteBuiltin))
			have[normURL(u)] = true
			changed = true
		}
		next := make(map[string]interface{}, len(st)+1)
		for k, v := range st {
			next[k] = v
		}
		next["srcSeedsSeeded"] = true
		_ = saveSettings(next)
	}

	for _, raw := range asSlice(st["tvboxCustomSources"]) {
		u, ok := raw.(string)
		if !ok || !reHasHTTP.MatchString(u) {
			continue
		}
		if have[normURL(u)] {
			continue
		}
		list = append(list, mk(u, srcNoteWeb))
		have[normURL(u)] = true
		changed = true
	}

	if changed {
		_ = saveSources(list)
	}
	out := make([]map[string]interface{}, 0, len(list))
	for _, s := range list {
		out = append(out, normalizeSource(s))
	}
	return out
}

func dropFromCustomSources(urls []string) {
	if len(urls) == 0 {
		return
	}
	st := loadSettings()
	cur := asSlice(st["tvboxCustomSources"])
	drop := map[string]bool{}
	for _, u := range urls {
		drop[normURL(u)] = true
	}
	next := make([]interface{}, 0, len(cur))
	for _, v := range cur {
		s, _ := v.(string)
		if drop[normURL(s)] {
			continue
		}
		next = append(next, v)
	}
	if len(next) != len(cur) {
		st["tvboxCustomSources"] = next
		_ = saveSettings(st)
	}
}

func renameInCustomSources(oldURL, newURL string) {
	if oldURL == "" || newURL == "" || normURL(oldURL) == normURL(newURL) {
		return
	}
	st := loadSettings()
	cur := asSlice(st["tvboxCustomSources"])
	for i, v := range cur {
		if s, _ := v.(string); normURL(s) == normURL(oldURL) {
			cur[i] = newURL
			st["tvboxCustomSources"] = cur
			_ = saveSettings(st)
			return
		}
	}
}

/* ------------------------- 校验与密码 ------------------------- */

func safeHTTPURL(raw string) (string, string) {
	u, err := url.Parse(normalizeURLInput(raw))
	if err != nil || u.Host == "" {
		return "", "网址格式不正确"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "只支持 http / https 地址"
	}
	return u.String(), ""
}

func readPassword(r *http.Request, body map[string]interface{}) string {
	if v := strings.TrimSpace(str(body, "password")); v != "" {
		return v
	}
	return strings.TrimSpace(r.Header.Get("X-Admin-Password"))
}

func verifyAdminPassword(pass string) bool {
	if pass == "" {
		return false
	}
	a := loadAuth()
	return safeEqualHex(hashPass(pass, str(a, "salt")), str(a, "hash"))
}

/* ------------------------- 处理函数 ------------------------- */

func handleSourcesList(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"items": loadSourcesView()})
}

func handleSourcesCreate(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 8<<10)
	href, bad := safeHTTPURL(str(body, "url"))
	if bad != "" {
		sendErr(w, 400, bad)
		return
	}
	dup := false
	var item map[string]interface{}
	editSources(func(list []map[string]interface{}) []map[string]interface{} {
		for _, s := range list {
			if normURL(str(s, "url")) == normURL(href) {
				dup = true
				return list
			}
		}
		now := nowISO()
		name := clipRunes(strings.TrimSpace(str(body, "name")), 40)
		if name == "" {
			name = srcNameOf(href)
		}
		note := clipRunes(strings.TrimSpace(str(body, "note")), 20)
		if note == "" {
			note = "手动填入"
		}
		item = map[string]interface{}{
			"id": randHex(8), "name": name, "url": href, "note": note,
			"addedAt": now, "createdAt": now, "fav": false,
		}
		return append([]map[string]interface{}{item}, list...)
	})
	if dup {
		sendErr(w, 409, "这个抓取源已存在")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"item": item})
}

func handleSourcesRestoreBuiltin(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	added := 0
	editSources(func(list []map[string]interface{}) []map[string]interface{} {
		have := map[string]bool{}
		for _, s := range list {
			have[normURL(str(s, "url"))] = true
		}
		for _, u := range tvboxSeedSources {
			if have[normURL(u)] {
				continue
			}
			have[normURL(u)] = true
			list = append(list, mkBuiltinSource(u))
			added++
		}
		return list
	})
	sendJSON(w, 200, map[string]interface{}{"added": added})
}

func handleSourceItem(w http.ResponseWriter, r *http.Request, id string) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	list := loadSources()
	idx := findIndexByID(list, id)
	if idx == -1 {
		sendErr(w, 404, "未找到该抓取源")
		return
	}

	switch r.Method {
	case "PUT":
		body := readBody(r, 8<<10)
		var out map[string]interface{}
		var bad string
		editSources(func(cur []map[string]interface{}) []map[string]interface{} {
			var it map[string]interface{}
			for _, x := range cur {
				if str(x, "id") == id {
					it = x
					break
				}
			}
			if it == nil {
				return cur
			}
			if v, ok := body["name"]; ok {
				s, _ := v.(string)
				n := clipRunes(strings.TrimSpace(s), 40)
				if n == "" {
					n = hostOf(str(it, "url"))
				}
				it["name"] = n
			}
			if v, ok := body["url"]; ok {
				if s, _ := v.(string); strings.TrimSpace(s) != "" {
					oldURL := str(it, "url")
					href, msg := safeHTTPURL(s)
					if msg != "" {
						bad = msg
						return cur
					}
					it["url"] = href
					renameInCustomSources(oldURL, href)
				}
			}
			if v, ok := body["note"]; ok {
				s, _ := v.(string)
				n := clipRunes(strings.TrimSpace(s), 20)
				if n == "" {
					n = "手动填入"
				}
				it["note"] = n
			}
			if v, ok := body["fav"]; ok {
				b, _ := v.(bool)
				it["fav"] = b
			}
			if v, ok := body["addedAt"]; ok {
				if s, _ := v.(string); s != "" {
					it["addedAt"] = s
				}
			}
			it["updatedAt"] = nowISO()
			out = normalizeSource(it)
			return cur
		})
		if bad != "" {
			sendErr(w, 400, bad)
			return
		}
		sendJSON(w, 200, map[string]interface{}{"item": out})
		return

	case "DELETE":
		body := readBody(r, 8<<10)
		target := list[idx]
		if isBuiltinSource(target) {
			if !verifyAdminPassword(readPassword(r, body)) {
				sendJSON(w, 401, map[string]interface{}{
					"error":      "「" + str(target, "name") + "」是内置配置源，删除需要验证管理员密码",
					"needPassword": true,
					"name":       str(target, "name"),
					"url":        str(target, "url"),
				})
				return
			}
		}
		var removedURL string
		editSources(func(cur []map[string]interface{}) []map[string]interface{} {
			i := findIndexByID(cur, id)
			if i == -1 {
				return cur
			}
			removedURL = str(cur[i], "url")
			cur = append(cur[:i], cur[i+1:]...)
			return cur
		})
		if removedURL != "" {
			dropFromCustomSources([]string{removedURL})
		}
		sendJSON(w, 200, map[string]interface{}{"ok": true})
		return
	}
	sendErr(w, 405, "方法不支持")
}

func handleSourcesBatchDelete(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 256<<10)
	rawIDs, _ := body["ids"].([]interface{})
	ids := map[string]bool{}
	for _, v := range rawIDs {
		if s, ok := v.(string); ok {
			ids[s] = true
		}
	}
	if len(ids) == 0 {
		sendErr(w, 400, "没有选中任何抓取源")
		return
	}

	list := loadSources()
	builtinNames := []interface{}{}
	for _, it := range list {
		if ids[str(it, "id")] && isBuiltinSource(it) {
			builtinNames = append(builtinNames, str(it, "name"))
		}
	}
	if len(builtinNames) > 0 && !verifyAdminPassword(readPassword(r, body)) {
		sendJSON(w, 401, map[string]interface{}{
			"error":        "选中的 " + itoa(len(builtinNames)) + " 个是内置配置源，删除需要验证管理员密码",
			"needPassword": true,
			"names":        builtinNames,
		})
		return
	}

	var removed []string
	var final []map[string]interface{}
	editSources(func(cur []map[string]interface{}) []map[string]interface{} {
		kept := make([]map[string]interface{}, 0, len(cur))
		for _, it := range cur {
			if ids[str(it, "id")] {
				removed = append(removed, str(it, "url"))
				continue
			}
			kept = append(kept, it)
		}
		final = kept
		return kept
	})
	dropFromCustomSources(removed)
	sendJSON(w, 200, map[string]interface{}{"deleted": len(removed), "total": len(final)})
}
