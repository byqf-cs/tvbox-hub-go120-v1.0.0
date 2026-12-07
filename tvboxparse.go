package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

/* ------------------------- 容错 JSON 解析 ------------------------- */

// looseJsonParse 复刻 server.js：去 BOM、先整体 parse，再截取第一个 {/[ 到最后一个 }/]。
func looseJsonParse(text string) interface{} {
	raw := strings.TrimSpace(strings.TrimPrefix(text, "\uFEFF"))
	if raw == "" {
		return nil
	}
	var v interface{}
	if json.Unmarshal([]byte(raw), &v) == nil {
		return v
	}
	if s1 := strings.IndexByte(raw, '{'); s1 >= 0 {
		if e1 := strings.LastIndexByte(raw, '}'); e1 > s1 {
			if json.Unmarshal([]byte(raw[s1:e1+1]), &v) == nil {
				return v
			}
		}
	}
	if s2 := strings.IndexByte(raw, '['); s2 >= 0 {
		if e2 := strings.LastIndexByte(raw, ']'); e2 > s2 {
			if json.Unmarshal([]byte(raw[s2:e2+1]), &v) == nil {
				return v
			}
		}
	}
	return nil
}

/* ------------------------- 提取接口地址 ------------------------- */

var reTvboxNotApi = regexp.MustCompile(`(?i)\.(jar|zip|apk|exe|png|jpe?g|gif|svg|webp|ico)(\?|$)`)

// parseTvboxApis 从影视仓 / TVBox 配置 JSON 中递归提取接口地址。
func parseTvboxApis(text string) []map[string]interface{} {
	out := map[string]map[string]interface{}{}
	order := []string{}
	add := func(u, name string) {
		u = strings.TrimSpace(u)
		if !reHasHTTP.MatchString(u) {
			return
		}
		if reTvboxNotApi.MatchString(u) {
			return
		}
		k := strings.TrimRight(u, "/")
		if e, ok := out[k]; ok {
			if str(e, "name") == "" && name != "" {
				e["name"] = clipRunes(strings.TrimSpace(name), 60)
			}
			return
		}
		out[k] = map[string]interface{}{"name": clipRunes(strings.TrimSpace(name), 60), "url": u}
		order = append(order, k)
	}

	raw := strings.TrimSpace(text)
	var data interface{}
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		re := regexp.MustCompile(`https?://[^\s"'<>()（）【】「」，,、]+`)
		for _, m := range re.FindAllString(raw, -1) {
			add(strings.TrimRight(m, ".;,"), "")
		}
		res := make([]map[string]interface{}, 0, len(order))
		for _, k := range order {
			res = append(res, out[k])
		}
		return res
	}

	tvboxWalk(data, "", add)

	res := make([]map[string]interface{}, 0, len(order))
	for _, k := range order {
		res = append(res, out[k])
	}
	return res
}

func tvboxWalk(node interface{}, ctx string, add func(string, string)) {
	switch v := node.(type) {
	case []interface{}:
		for _, x := range v {
			tvboxWalk(x, ctx, add)
		}
		return
	case map[string]interface{}:
		name := str(v, "name")
		if name == "" {
			name = str(v, "title")
		}
		if name == "" {
			name = str(v, "key")
		}
		if name == "" {
			name = ctx
		}
		for _, f := range []string{"api", "url", "api_url", "link", "接口地址"} {
			if s, ok := v[f].(string); ok && reHasHTTP.MatchString(s) {
				add(s, name)
			}
		}
		for k, val := range v {
			if k == "ext" || k == "jar" || k == "flag" {
				continue
			}
			if arr, ok := val.([]interface{}); ok && len(arr) > 0 {
				allStr := true
				for _, x := range arr {
					if _, ok := x.(string); !ok {
						allStr = false
						break
					}
				}
				if allStr {
					if k == "flags" {
						continue
					}
					for _, x := range arr {
						if reHasHTTP.MatchString(x.(string)) {
							add(x.(string), "")
						}
					}
					continue
				}
			}
			if obj, ok := val.(map[string]interface{}); ok {
				newCtx := name
				if k == "sites" {
					newCtx = "影视仓站点"
				} else if k == "parses" {
					newCtx = "解析器"
				}
				tvboxWalk(obj, newCtx, add)
			}
		}
	}
}

// parseTvboxItems 解析「接口清单」型 JSON（{items:[{name,url,ok,ms}]} 或数组）。
func parseTvboxItems(text string) []map[string]interface{} {
	var d interface{}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(text), "\uFEFF")), &d); err != nil {
		return []map[string]interface{}{}
	}
	var arr []interface{}
	switch v := d.(type) {
	case []interface{}:
		arr = v
	case map[string]interface{}:
		for _, k := range []string{"items", "list"} {
			if a, ok := v[k].([]interface{}); ok {
				arr = a
				break
			}
		}
	}
	out := []map[string]interface{}{}
	for _, it := range arr {
		m, ok := it.(map[string]interface{})
		if !ok {
			continue
		}
		var rawURL string
		for _, k := range []string{"url", "api", "link"} {
			if s, ok := m[k].(string); ok && s != "" {
				rawURL = s
				break
			}
		}
		if !reHasHTTP.MatchString(rawURL) {
			continue
		}
		name := str(m, "name")
		if name == "" {
			name = str(m, "title")
		}
		okFlag := true
		if b, exists := m["ok"].(bool); exists {
			okFlag = b
		}
		out = append(out, map[string]interface{}{
			"name": clipRunes(name, 60),
			"url":  strings.TrimSpace(rawURL),
			"ok":   okFlag,
			"ms":   numOf(m, "ms"),
			"desc": clipRunes(str(m, "desc"), 80),
		})
	}
	return out
}

// looksLikeTvboxSource 判断一个链接是否「像」影视仓配置源（直接 json 直链）。
func looksLikeTvboxSource(u string) bool {
	if !reHasHTTP.MatchString(u) {
		return false
	}
	if regexp.MustCompile(`(?i)github\.com/[^/]+/[^/]+/?$`).MatchString(u) {
		return false
	}
	if regexp.MustCompile(`(?i)github\.com/[^/]+/[^/]+/(issues|pulls|actions|wiki)\b`).MatchString(u) {
		return false
	}
	if regexp.MustCompile(`(?i)(gitee|gitlab)\.com/[^/]+/[^/]+/?$`).MatchString(u) {
		return false
	}
	if regexp.MustCompile(`(?i)github\.com/(features|about|pricing|search|topics|collections)\b`).MatchString(u) {
		return false
	}
	if regexp.MustCompile(`(?i)zhihu\.com|csdn\.net|jianshu\.com|bilibili\.com|weibo\.com|douyin\.com|zhuanlan\.zhihu`).MatchString(u) {
		return false
	}
	if reTvboxNotApi.MatchString(u) {
		return false
	}
	return regexp.MustCompile(`(?i)\.json(\?|$)`).MatchString(u)
}

/* ------------------------- 实测接口 ------------------------- */

var tvboxApiClient = &http.Client{
	Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        30,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 8 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// testTvboxApi 实测一个 TVbox / 影视仓接口是否可用。
func testTvboxApi(raw string, timeout time.Duration) map[string]interface{} {
	t0 := time.Now()
	if msg := egressBlocked(raw); msg != "" {
		return map[string]interface{}{"ok": false, "ms": int64(0), "error": msg, "type": ""}
	}
	if timeout <= 0 {
		timeout = 9 * time.Second
	}
	cur := raw
	var status int
	var text string
	for hop := 0; hop <= 3; hop++ {
		ctx, cancel := contextWithTimeout(timeout)
		req, err := http.NewRequestWithContext(ctx, "GET", cur, nil)
		if err != nil {
			cancel()
			return map[string]interface{}{"ok": false, "ms": time.Since(t0).Milliseconds(), "error": "地址格式不正确", "type": ""}
		}
		req.Header.Set("User-Agent", fetchUA)
		req.Header.Set("Accept", "application/json,text/plain,*/*")

		resp, err := tvboxApiClient.Do(req)
		if err != nil {
			cancel()
			if isDeadline(err) {
				return map[string]interface{}{"ok": false, "ms": time.Since(t0).Milliseconds(), "error": "超时", "type": ""}
			}
			return map[string]interface{}{"ok": false, "ms": time.Since(t0).Milliseconds(), "error": netErrText(err), "type": ""}
		}

		if resp.StatusCode >= 300 && resp.StatusCode < 400 && hop < 3 {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			cancel()
			if loc == "" {
				return map[string]interface{}{"ok": false, "ms": time.Since(t0).Milliseconds(), "error": "返回 " + itoa(resp.StatusCode), "type": ""}
			}
			next, err := req.URL.Parse(loc)
			if err != nil {
				return map[string]interface{}{"ok": false, "ms": time.Since(t0).Milliseconds(), "error": "返回 " + itoa(resp.StatusCode), "type": ""}
			}
			if msg := egressBlocked(next.String()); msg != "" {
				return map[string]interface{}{"ok": false, "ms": time.Since(t0).Milliseconds(), "error": msg, "type": ""}
			}
			cur = next.String()
			continue
		}

		status = resp.StatusCode
		buf, _ := io.ReadAll(io.LimitReader(resp.Body, 300000))
		resp.Body.Close()
		cancel()
		text = string(buf)
		break
	}

	ms := time.Since(t0).Milliseconds()
	if status < 200 || status >= 400 {
		return map[string]interface{}{"ok": false, "ms": ms, "error": "返回 " + itoa(status), "type": ""}
	}
	trimmed := strings.TrimPrefix(strings.TrimSpace(text), "\uFEFF")
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		data := looseJsonParse(trimmed)
		if data == nil {
			return map[string]interface{}{"ok": false, "ms": ms, "error": "返回的不是合法 JSON", "type": ""}
		}
		typ := "JSON 配置"
		switch v := data.(type) {
		case []interface{}:
			if len(v) > 0 {
				if _, ok := v[0].(map[string]interface{}); ok {
					typ = "多仓 / 接口列表"
				} else {
					typ = "JSON 数组"
				}
			} else {
				typ = "JSON 数组"
			}
		case map[string]interface{}:
			if _, ok := v["sites"].([]interface{}); ok {
				typ = "影视仓配置"
			} else if _, ok := v["lives"].([]interface{}); ok {
				typ = "影视仓配置（含直播）"
			} else if _, ok := v["parses"].([]interface{}); ok {
				typ = "解析接口"
			}
		}
		return map[string]interface{}{"ok": true, "ms": ms, "error": "", "type": typ, "size": len(text)}
	}
	pathname := ""
	if u, err := url.Parse(raw); err == nil {
		pathname = u.Path
	}
	if regexp.MustCompile(`(?i)\.(m3u8?|txt|json)(\?|$)`).MatchString(pathname) {
		return map[string]interface{}{"ok": true, "ms": ms, "error": "", "type": "直播 / 文本源", "size": len(text)}
	}
	return map[string]interface{}{"ok": false, "ms": ms, "error": "返回内容不是 JSON 配置", "type": ""}
}

/* ------------------------- 安全地址校验 ------------------------- */

// safeHttpUrl 校验 http(s) 地址格式。
func safeHttpUrl(raw string) (map[string]interface{}, bool) {
	u, err := url.Parse(normalizeURLInput(raw))
	if err != nil {
		return map[string]interface{}{"ok": false, "error": "网址格式不正确"}, false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return map[string]interface{}{"ok": false, "error": "只支持 http / https 地址"}, false
	}
	return map[string]interface{}{"ok": true, "href": u.String()}, true
}
