package main

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

// validHTTPURL 只校验协议，内网地址留给出站闸门在真正请求时拦。
func validHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

/* ------------------------- 前台投稿 ------------------------- */

func handleSubmit(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !hit("submit:"+ip, 1, 5, time.Hour) {
		sendErr(w, 429, "提交过于频繁，请稍后再试")
		return
	}
	body := readBody(r, 32<<10)
	name := clipRunes(strings.TrimSpace(str(body, "name")), 40)
	rawURL := clipRunes(normalizeURLInput(str(body, "url")), 500)
	contact := clipRunes(strings.TrimSpace(str(body, "contact")), 60)
	note := clipRunes(strings.TrimSpace(str(body, "note")), 200)

	if !validHTTPURL(rawURL) {
		sendErr(w, 400, "请填写正确的 http/https 链接")
		return
	}

	key := normURL(rawURL)
	for _, c := range loadConfigs() {
		if normURL(str(c, "url")) == key {
			sendErr(w, 409, "这个链接已经存在或正在审核中")
			return
		}
	}
	for _, p := range loadPending() {
		if normURL(str(p, "url")) == key {
			sendErr(w, 409, "这个链接已经存在或正在审核中")
			return
		}
	}

	if name == "" {
		name = hostOf(rawURL)
	}
	item := map[string]interface{}{
		"id":        randHex(8),
		"name":      name,
		"url":       rawURL,
		"contact":   contact,
		"note":      note,
		"ip":        ip,
		"createdAt": nowISO(),
	}
	editPending(func(list []map[string]interface{}) []map[string]interface{} {
		return append([]map[string]interface{}{item}, list...)
	})
	sendJSON(w, 200, map[string]interface{}{"ok": true, "item": item})
}

/* ------------------------- 访客留言 ------------------------- */

func handleMessageCreate(w http.ResponseWriter, r *http.Request) {
	body := readBody(r, 8<<10)
	content := strings.TrimSpace(str(body, "content"))
	contact := clipRunes(strings.TrimSpace(str(body, "contact")), 60)
	if content == "" {
		sendErr(w, 400, "请填写留言内容")
		return
	}
	if len([]rune(content)) > 100 {
		sendErr(w, 400, "留言最多 100 字")
		return
	}
	ip := clientIP(r)
	if !hit("msg:"+ip, 1, 3, time.Hour) {
		sendErr(w, 429, "留言太频繁了，同一网络每小时最多 3 条")
		return
	}
	item := map[string]interface{}{
		"id":        randHex(8),
		"content":   content,
		"contact":   contact,
		"ip":        ip,
		"createdAt": nowISO(),
		"updatedAt": nil,
	}
	editMessages(func(list []map[string]interface{}) []map[string]interface{} {
		return append([]map[string]interface{}{item}, list...)
	})
	sendJSON(w, 200, map[string]interface{}{"ok": true, "item": map[string]interface{}{
		"id": str(item, "id"), "content": content, "contact": contact, "createdAt": str(item, "createdAt"),
	}})
}

func handleMessagesList(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "无权限查看留言")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"items": loadMessages()})
}

func handleMessageItem(w http.ResponseWriter, r *http.Request, id string) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "无权限管理留言")
		return
	}
	switch r.Method {
	case "PUT":
		body := readBody(r, 8<<10)
		if v, ok := body["content"]; ok {
			s, _ := v.(string)
			if strings.TrimSpace(s) == "" {
				sendErr(w, 400, "留言内容不能为空")
				return
			}
		}
		var out map[string]interface{}
		editMessages(func(list []map[string]interface{}) []map[string]interface{} {
			i := findIndexByID(list, id)
			if i == -1 {
				return list
			}
			it := list[i]
			if v, ok := body["content"]; ok {
				s, _ := v.(string)
				it["content"] = clipRunes(strings.TrimSpace(s), 100)
			}
			if v, ok := body["contact"]; ok {
				s, _ := v.(string)
				it["contact"] = clipRunes(strings.TrimSpace(s), 60)
			}
			it["updatedAt"] = nowISO()
			out = it
			return list
		})
		if out == nil {
			sendErr(w, 404, "该留言不存在")
			return
		}
		sendJSON(w, 200, map[string]interface{}{"item": out})
		return

	case "DELETE":
		removed := false
		editMessages(func(list []map[string]interface{}) []map[string]interface{} {
			i := findIndexByID(list, id)
			if i == -1 {
				return list
			}
			removed = true
			return append(list[:i], list[i+1:]...)
		})
		if !removed {
			sendErr(w, 404, "该留言不存在")
			return
		}
		sendJSON(w, 200, map[string]interface{}{"ok": true, "total": len(loadMessages())})
		return
	}
	sendErr(w, 405, "方法不支持")
}

/* ------------------------- 待审核投稿 ------------------------- */

func handlePendingList(w http.ResponseWriter, r *http.Request) {
	if !hasPerm(r, "review") {
		sendErr(w, 403, "无权限审核投稿")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"items": loadPending()})
}

func handlePendingApprove(w http.ResponseWriter, r *http.Request, id string) {
	if !hasPerm(r, "review") {
		sendErr(w, 403, "无权限审核投稿")
		return
	}
	row := map[string]interface{}(nil)
	for _, p := range loadPending() {
		if str(p, "id") == id {
			row = p
			break
		}
	}
	if row == nil {
		sendErr(w, 404, "该投稿不存在（可能已处理）")
		return
	}

	noteParts := []string{}
	if n := strings.TrimSpace(str(row, "note")); n != "" {
		noteParts = append(noteParts, n)
	}
	if c := strings.TrimSpace(str(row, "contact")); c != "" {
		noteParts = append(noteParts, "联系方式："+c)
	}
	note := clipRunes(strings.Join(noteParts, "｜"), 200)

	var created map[string]interface{}
	dup := false
	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		for _, c := range list {
			if normURL(str(c, "url")) == normURL(str(row, "url")) {
				dup = true
				return list
			}
		}
		created = newItem(str(row, "name"), str(row, "url"), note)
		return append([]map[string]interface{}{created}, list...)
	})

	remain := 0
	editPending(func(list []map[string]interface{}) []map[string]interface{} {
		i := findIndexByID(list, id)
		if i != -1 {
			list = append(list[:i], list[i+1:]...)
		}
		remain = len(list)
		return list
	})

	if dup {
		sendErr(w, 409, "列表中已有相同链接，已从待审核移除")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"item": created, "remaining": remain})
}

func handlePendingItem(w http.ResponseWriter, r *http.Request, id string) {
	if !hasPerm(r, "review") {
		sendErr(w, 403, "无权限审核投稿")
		return
	}
	switch r.Method {
	case "PUT":
		body := readBody(r, 8<<10)
		list := loadPending()
		idx := findIndexByID(list, id)
		if idx == -1 {
			sendErr(w, 404, "该投稿不存在（可能已处理）")
			return
		}
		row := list[idx]
		name := str(row, "name")
		if v, ok := body["name"]; ok {
			s, _ := v.(string)
			name = clipRunes(strings.TrimSpace(s), 40)
		}
		rawURL := str(row, "url")
		if v, ok := body["url"]; ok {
			s, _ := v.(string)
			rawURL = clipRunes(normalizeURLInput(s), 500)
		}
		if !validHTTPURL(rawURL) {
			sendErr(w, 400, "请填写正确的 http/https 链接")
			return
		}
		key := normURL(rawURL)
		for _, c := range loadConfigs() {
			if normURL(str(c, "url")) == key {
				sendErr(w, 409, "正式列表里已有该链接")
				return
			}
		}
		for i, p := range list {
			if i != idx && normURL(str(p, "url")) == key {
				sendErr(w, 409, "其他待审核投稿里已有该链接")
				return
			}
		}

		var out map[string]interface{}
		editPending(func(cur []map[string]interface{}) []map[string]interface{} {
			i := findIndexByID(cur, id)
			if i == -1 {
				return cur
			}
			it := cur[i]
			if name == "" {
				name = hostOf(rawURL)
			}
			it["name"] = name
			it["url"] = rawURL
			if v, ok := body["contact"]; ok {
				s, _ := v.(string)
				it["contact"] = clipRunes(strings.TrimSpace(s), 60)
			}
			if v, ok := body["note"]; ok {
				s, _ := v.(string)
				it["note"] = clipRunes(strings.TrimSpace(s), 200)
			}
			it["updatedAt"] = nowISO()
			out = it
			return cur
		})
		if out == nil {
			sendErr(w, 404, "该投稿不存在（可能已处理）")
			return
		}
		sendJSON(w, 200, map[string]interface{}{"item": out})
		return

	case "DELETE":
		remain := -1
		editPending(func(cur []map[string]interface{}) []map[string]interface{} {
			i := findIndexByID(cur, id)
			if i == -1 {
				remain = -1
				return cur
			}
			cur = append(cur[:i], cur[i+1:]...)
			remain = len(cur)
			return cur
		})
		if remain == -1 {
			sendErr(w, 404, "该投稿不存在（可能已处理）")
			return
		}
		sendJSON(w, 200, map[string]interface{}{"ok": true, "remaining": remain})
		return
	}
	sendErr(w, 405, "方法不支持")
}
