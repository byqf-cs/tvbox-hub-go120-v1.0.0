package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

/* ------------------------- 导入文本解析 ------------------------- */

type importRow struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Note string `json:"note"`
}

var (
	reHTTPInline = regexp.MustCompile(`(?i)https?://`)
	reHTTPPrefix = regexp.MustCompile(`(?i)^https?://`)
	reNameURL    = regexp.MustCompile(`(?is)^(.*?)[\s,，|\t=]+(https?://\S+)$`)
	reLinePrefix = regexp.MustCompile(`^[#\-*\d.、]+`)
)

// parseImportText 复刻 server.js：先整体当 JSON 试，再逐行按「名称 分隔符 URL」解析。
func parseImportText(text string) []importRow {
	out := []importRow{}
	seen := map[string]bool{}
	push := func(name, raw string) {
		u := strings.TrimSpace(raw)
		if !reHTTPPrefix.MatchString(u) {
			return
		}
		key := strings.TrimRight(u, "/")
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, importRow{Name: strings.TrimSpace(name), URL: u, Note: ""})
	}

	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var data interface{}
		if json.Unmarshal([]byte(text), &data) == nil {
			var arr []interface{}
			switch v := data.(type) {
			case []interface{}:
				arr = v
			case map[string]interface{}:
				if s, ok := v["sites"].([]interface{}); ok {
					arr = s
				} else if s, ok := v["urls"].([]interface{}); ok {
					arr = s
				}
			}
			for _, raw := range arr {
				switch row := raw.(type) {
				case string:
					push("", row)
				case map[string]interface{}:
					u := str(row, "url")
					if u == "" {
						u = str(row, "link")
					}
					if u == "" {
						u = str(row, "api")
					}
					if u != "" {
						name := str(row, "name")
						if name == "" {
							name = str(row, "title")
						}
						push(name, u)
					}
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}

	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !reHTTPInline.MatchString(line) {
			continue
		}
		if m := reNameURL.FindStringSubmatch(line); m != nil {
			push(reLinePrefix.ReplaceAllString(m[1], ""), m[2])
		} else {
			push("", line)
		}
	}
	return out
}

/* ------------------------- 导入 / 导出 ------------------------- */

func handleImport(w http.ResponseWriter, r *http.Request) {
	body := readBody(r, 32<<20)
	parsed := parseImportText(str(body, "text"))
	if len(parsed) == 0 {
		sendErr(w, 400, "未解析出有效条目")
		return
	}
	rows := make([]map[string]interface{}, 0, len(parsed))
	for _, row := range parsed {
		rows = append(rows, map[string]interface{}{
			"name": row.Name, "url": row.URL, "note": row.Note,
		})
	}
	// 所有导入入口统一走格式过滤：不在「允许格式」里的一律不入库
	fr := filterImportItems(rows, loadSettings(), 300)
	if len(fr.Kept) == 0 {
		sendJSON(w, 200, map[string]interface{}{
			"added": 0, "skipped": len(parsed), "total": len(loadConfigs()),
			"dropped": len(fr.Dropped), "droppedItems": fr.Dropped,
			"error": "提交的条目全部不符合当前允许的导入格式",
		})
		return
	}
	var final []map[string]interface{}
	added := 0
	editConfigs(func(list []map[string]interface{}) []map[string]interface{} {
		exist := map[string]bool{}
		for _, it := range list {
			exist[strings.TrimSpace(str(it, "url"))] = true
		}
		for _, it := range fr.Kept {
			u := str(it, "url")
			if u == "" || exist[u] {
				continue
			}
			exist[u] = true
			list = append(list, newItem(str(it, "name"), u, str(it, "note")))
			added++
		}
		final = list
		return list
	})
	dropPublicListCache()
	sendJSON(w, 200, map[string]interface{}{
		"added": added, "skipped": len(parsed) - added, "total": len(final),
		"dropped": len(fr.Dropped), "droppedItems": fr.Dropped,
	})
}

func handleExport(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if !hasPerm(r, "importExport") {
		sendErr(w, 403, "该管理员账号无权导出（需系统用户分配权限）")
		return
	}
	list := loadConfigs()

	if r.URL.Query().Get("format") == "txt" {
		lines := make([]string, 0, len(list))
		for _, it := range list {
			lines = append(lines, str(it, "name")+","+str(it, "url"))
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape("tvbox-sources.txt"))
		_, _ = w.Write([]byte(strings.Join(lines, "\n")))
		return
	}

	rows := make([]map[string]interface{}, 0, len(list))
	for _, it := range list {
		rows = append(rows, map[string]interface{}{
			"name": str(it, "name"), "url": str(it, "url"), "note": str(it, "note"),
		})
	}
	b, _ := json.MarshalIndent(rows, "", "  ")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape("tvbox-sources.json"))
	_, _ = w.Write(b)
}
