package main

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

/* ------------------------- GitHub 镜像 ------------------------- */

var builtinMirrors = []map[string]interface{}{
	{"id": "ghfast", "label": "ghfast.top", "tpl": "https://ghfast.top/{url}", "builtin": true, "enabled": true},
	{"id": "gh-proxy", "label": "gh-proxy.com", "tpl": "https://gh-proxy.com/{url}", "builtin": true, "enabled": true},
	{"id": "jsdelivr", "label": "jsDelivr", "tpl": "jsdelivr", "builtin": true, "enabled": true},
	{"id": "ghproxy-net", "label": "ghproxy.net", "tpl": "https://ghproxy.net/{url}", "builtin": true, "enabled": true},
}

func lookupBuiltinMirror(id string) map[string]interface{} {
	for _, m := range builtinMirrors {
		if str(m, "id") == id {
			return m
		}
	}
	return nil
}

// normalizeGhMirrors 复刻 server.js：null → 内置默认；数组 → 完全按用户保存的来。
func normalizeGhMirrors(input interface{}) []map[string]interface{} {
	arr, ok := input.([]interface{})
	if !ok {
		out := make([]map[string]interface{}, 0, len(builtinMirrors))
		for _, m := range builtinMirrors {
			c := make(map[string]interface{}, len(m))
			for k, v := range m {
				c[k] = v
			}
			out = append(out, c)
		}
		return out
	}
	out := make([]map[string]interface{}, 0, len(arr))
	for _, raw := range arr {
		it, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		id := clipRunes(strings.TrimSpace(str(it, "id")), 40)
		if id == "" {
			continue
		}
		def := lookupBuiltinMirror(id)
		tpl := clipRunes(strings.TrimSpace(str(it, "tpl")), 300)
		isJsDefault := id == "jsdelivr" && (tpl == "" || tpl == "jsdelivr")
		if !isJsDefault && !reHasHTTP.MatchString(tpl) {
			continue
		}
		label := clipRunes(strings.TrimSpace(str(it, "label")), 40)
		if label == "" {
			if def != nil {
				label = str(def, "label")
			} else {
				label = id
			}
		}
		builtin := def != nil
		if v, ok := it["builtin"].(bool); ok {
			builtin = v
		}
		enabled := true
		if v, ok := it["enabled"].(bool); ok {
			enabled = v
		}
		auto, _ := it["auto"].(bool)
		finalTpl := tpl
		if isJsDefault {
			finalTpl = "jsdelivr"
		}
		out = append(out, map[string]interface{}{
			"id": id, "label": label, "tpl": finalTpl,
			"builtin": builtin, "auto": auto, "enabled": enabled,
		})
		if len(out) >= 30 {
			break
		}
	}
	return out
}

func ghMirrorsOf(st map[string]interface{}) []map[string]interface{} {
	return normalizeGhMirrors(st["githubMirrors"])
}

func applyMirrorTpl(tpl, raw string) string {
	t := strings.TrimSpace(tpl)
	if t == "" {
		return ""
	}
	if strings.Contains(t, "{url}") {
		return strings.ReplaceAll(t, "{url}", raw)
	}
	return strings.TrimRight(t, "/") + "/" + raw
}

func isGithubURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	switch h {
	case "github.com", "www.github.com", "raw.githubusercontent.com", "gist.github.com", "gist.githubusercontent.com":
		return true
	}
	return false
}

var reGithubBlob = regexp.MustCompile(`^/([^/]+)/([^/]+)/(?:blob|raw)/(.+)$`)
var reRawPath = regexp.MustCompile(`^/([^/]+)/([^/]+)/(.+)$`)

func toGithubRaw(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.Hostname() != "github.com" && u.Hostname() != "www.github.com" {
		return raw
	}
	m := reGithubBlob.FindStringSubmatch(u.Path)
	if m == nil {
		return raw
	}
	out := "https://raw.githubusercontent.com/" + m[1] + "/" + m[2] + "/" + m[3]
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}

func jsdelivrOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() != "raw.githubusercontent.com" {
		return ""
	}
	m := reRawPath.FindStringSubmatch(u.Path)
	if m == nil {
		return ""
	}
	return "https://cdn.jsdelivr.net/gh/" + m[1] + "/" + m[2] + "@" + m[3]
}

type ghCandidate struct {
	Label string
	URL   string
}

func githubCandidates(raw string, list []map[string]interface{}) []ghCandidate {
	base := toGithubRaw(raw)
	label := "直连"
	if base != raw {
		label = "直连（转 raw）"
	}
	out := []ghCandidate{{label, base}}
	for _, m := range list {
		if b, ok := m["enabled"].(bool); ok && !b {
			continue
		}
		var x string
		if str(m, "id") == "jsdelivr" && str(m, "tpl") == "jsdelivr" {
			x = jsdelivrOf(base)
		} else {
			x = applyMirrorTpl(str(m, "tpl"), base)
		}
		if x != "" && x != base {
			out = append(out, ghCandidate{str(m, "label"), x})
		}
	}
	return out
}

/* ------------------------- 网页抓取 ------------------------- */

const fetchUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

var reGHDataExt = regexp.MustCompile(`(?i)\.(json|txt|m3u|m3u8|yaml|yml|js|conf|ini)(\?|$)`)

type pageResult struct {
	Text      string
	IsHTML    bool
	Title     string
	Error     string
	Mirror    string
	MirrorURL string
	Tried     []map[string]interface{}
}

var fetchClient = &http.Client{
	Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        40,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 8 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse // 每一跳手动过闸门
	},
}

// fetchPage 抓网页；GitHub 地址直连失败自动逐个换镜像。
func fetchPage(raw string, mirrorOn bool, budget time.Duration) pageResult {
	if msg := egressBlocked(raw); msg != "" {
		return pageResult{Error: msg}
	}
	if !mirrorOn || !isGithubURL(raw) {
		return fetchPageOnce(raw, 15*time.Second)
	}
	cands := githubCandidates(raw, ghMirrorsOf(loadSettings()))
	tried := []map[string]interface{}{}
	if budget <= 0 {
		budget = 30 * time.Second
	}
	deadline := time.Now().Add(budget)
	for i, c := range cands {
		if time.Now().After(deadline) {
			tried = append(tried, map[string]interface{}{"label": c.Label, "ok": false, "error": "跳过（超出耗时预算）"})
			continue
		}
		to := 7 * time.Second
		if i == 0 {
			to = 8 * time.Second
		}
		r := fetchPageOnce(c.URL, to)
		entry := map[string]interface{}{"label": c.Label, "url": c.URL, "ok": r.Error == "", "error": r.Error}
		tried = append(tried, entry)
		if r.Error == "" {
			r.Mirror = c.Label
			r.MirrorURL = c.URL
			r.Tried = tried
			return r
		}
	}
	return pageResult{Error: "直连和所有镜像都没抓到", Tried: tried}
}

func fetchPageOnce(raw string, timeout time.Duration) pageResult {
	if msg := egressBlocked(raw); msg != "" {
		return pageResult{Error: msg}
	}
	if timeout < 2*time.Second {
		timeout = 2 * time.Second
	}
	cur := raw
	for hop := 0; hop <= 3; hop++ {
		ctx, cancel := contextWithTimeout(timeout)
		req, err := http.NewRequestWithContext(ctx, "GET", cur, nil)
		if err != nil {
			cancel()
			return pageResult{Error: "地址格式不正确"}
		}
		req.Header.Set("User-Agent", fetchUA)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

		resp, err := fetchClient.Do(req)
		if err != nil {
			cancel()
			if isDeadline(err) {
				return pageResult{Error: "抓取超时（" + itoa(int(timeout/time.Second)) + " 秒）"}
			}
			return pageResult{Error: netErrText(err)}
		}

		if resp.StatusCode >= 300 && resp.StatusCode < 400 && hop < 3 {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			cancel()
			if loc == "" {
				return pageResult{Error: "目标网页返回 " + itoa(resp.StatusCode)}
			}
			next, err := req.URL.Parse(loc)
			if err != nil {
				return pageResult{Error: "目标网页返回 " + itoa(resp.StatusCode)}
			}
			if msg := egressBlocked(next.String()); msg != "" {
				return pageResult{Error: msg}
			}
			cur = next.String()
			continue
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 400 {
			resp.Body.Close()
			cancel()
			return pageResult{Error: "目标网页返回 " + itoa(resp.StatusCode)}
		}

		ct := resp.Header.Get("Content-Type")
		buf, _ := io.ReadAll(io.LimitReader(resp.Body, 3<<20))
		resp.Body.Close()
		cancel()

		text := decodeBody(buf, ct)
		isHTML := strings.Contains(strings.ToLower(ct), "html") || strings.Contains(strings.ToLower(ct), "xml") ||
			reHTMLStart.MatchString(text)

		pathname := ""
		if u, err := url.Parse(cur); err == nil {
			pathname = u.Path
		}
		if isHTML && reGHDataExt.MatchString(pathname) {
			return pageResult{Error: "返回的是网页而不是数据（多半是镜像错误页）"}
		}

		title := ""
		if m := reTitle.FindStringSubmatch(text); m != nil {
			title = clipRunes(stripTags(m[1]), 120)
		}
		return pageResult{Text: text, IsHTML: isHTML, Title: title}
	}
	return pageResult{Error: "重定向次数过多"}
}

var (
	reHTMLStart = regexp.MustCompile(`(?i)^\s*<(?:!doctype|html|head|body)`)
	reTitle     = regexp.MustCompile(`(?is)<title[^>]*>([\s\S]*?)</title>`)
	reCharset   = regexp.MustCompile(`(?i)charset=["']?([\w-]+)`)
	reMetaChar  = regexp.MustCompile(`(?i)<meta[^>]+charset\s*=\s*["']?([\w-]+)`)
)

func decodeBody(buf []byte, contentType string) string {
	charset := ""
	if m := reCharset.FindStringSubmatch(contentType); m != nil {
		charset = m[1]
	}
	if charset == "" {
		preview := string(buf)
		if len(preview) > 4096 {
			preview = preview[:4096]
		}
		if m := reMetaChar.FindStringSubmatch(preview); m != nil {
			charset = m[1]
		}
	}
	cs := strings.ToLower(strings.TrimSpace(charset))
	if cs == "" || cs == "utf-8" || cs == "utf8" {
		return string(buf)
	}
	if cs == "gb2312" || cs == "gbk" || cs == "gb18030" {
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewDecoder(), buf)
		if err == nil {
			return string(out)
		}
		return string(buf)
	}
	if cs == "big5" {
		out, _, err := transform.Bytes(traditionalchinese.Big5.NewDecoder(), buf)
		if err == nil {
			return string(out)
		}
		return string(buf)
	}
	return string(buf)
}

var (
	reTag       = regexp.MustCompile(`<[^>]*>`)
	reSpaces    = regexp.MustCompile(`\s+`)
	reEntityNum = regexp.MustCompile(`&#(\d+);`)
)

func decodeEntities(s string) string {
	r := strings.NewReplacer(
		"&nbsp;", " ", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&apos;", "'",
	)
	s = r.Replace(s)
	// &amp; 最后解，避免二次解码
	s = strings.ReplaceAll(s, "&amp;", "&")
	return reEntityNum.ReplaceAllStringFunc(s, func(m string) string {
		sub := reEntityNum.FindStringSubmatch(m)
		if sub == nil {
			return m
		}
		n := 0
		for _, c := range sub[1] {
			if c < '0' || c > '9' {
				return m
			}
			n = n*10 + int(c-'0')
		}
		if n <= 0 || n > 0x10FFFF {
			return m
		}
		return string(rune(n))
	})
}

func stripTags(s string) string {
	return strings.TrimSpace(reSpaces.ReplaceAllString(decodeEntities(reTag.ReplaceAllString(s, " ")), " "))
}

func normalizeLink(raw, base string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ""
	}
	u, err := b.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	u.Fragment = ""
	s := u.String()
	if len(s) > 500 {
		return ""
	}
	return s
}

/* ------------------------- HTML 链接提取 ------------------------- */

var (
	reTableRow = regexp.MustCompile(`(?is)<tr\b[^>]*>([\s\S]*?)</tr>`)
	reCell     = regexp.MustCompile(`(?is)<t[dh]\b[^>]*>([\s\S]*?)</t[dh]>`)
	reHref     = regexp.MustCompile(`(?i)href\s*=\s*["']([^"']+)["']`)
	reBareCell = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)
	reAnchor   = regexp.MustCompile(`(?is)<a\b[^>]*href\s*=\s*["']([^"']+)["'][^>]*>([\s\S]*?)</a>`)
	reBareLink = regexp.MustCompile(`https?://[^\s"'<>()（）【】「」，,、]+`)
	reJunkCell = regexp.MustCompile(`^(—|-|–|检测|复制|在线|失效|状态|操作|查看)$`)
	reNumCell  = regexp.MustCompile(`^[\d#.\s、]+$`)
)

// extractLinksFromHTML 复刻 server.js：表格行 → 锚文本 → 裸链接。
func extractLinksFromHTML(html, pageURL string) []map[string]interface{} {
	src := regexp.MustCompile(`(?i)&amp;`).ReplaceAllString(html, "&")
	order := []string{}
	names := map[string]string{}
	put := func(u, name string) {
		if u == "" {
			return
		}
		n := clipRunes(stripTags(name), 60)
		if old, ok := names[u]; !ok || (old == "" && n != "") {
			if !ok {
				order = append(order, u)
			}
			names[u] = n
		}
	}

	for _, row := range reTableRow.FindAllStringSubmatch(src, -1) {
		cells := reCell.FindAllStringSubmatch(row[1], -1)
		if len(cells) < 2 {
			continue
		}
		for ci, cell := range cells {
			c := cell[1]
			cand := ""
			if m := reHref.FindStringSubmatch(c); m != nil {
				cand = m[1]
			} else if m := reBareCell.FindString(c); m != "" {
				cand = m
			}
			if cand == "" {
				continue
			}
			u := normalizeLink(cand, pageURL)
			if u == "" {
				continue
			}
			name := ""
			for k := ci - 1; k >= 0; k-- {
				t := stripTags(cells[k][1])
				if isJunkCell(t) {
					continue
				}
				name = t
				break
			}
			put(u, name)
		}
	}

	for _, m := range reAnchor.FindAllStringSubmatch(src, -1) {
		if u := normalizeLink(m[1], pageURL); u != "" {
			put(u, m[2])
		}
	}

	for _, raw := range reBareLink.FindAllString(src, -1) {
		raw = strings.TrimRight(raw, ".;,")
		if u := normalizeLink(raw, pageURL); u != "" {
			put(u, "")
		}
	}

	self := normalizeLink(pageURL, pageURL)
	seen := map[string]bool{}
	out := []map[string]interface{}{}
	for _, u := range order {
		if u == self {
			continue
		}
		k := strings.TrimRight(u, "/")
		if seen[k] {
			continue
		}
		seen[k] = true
		name := names[u]
		if name == "" {
			name = hostOf(u)
		}
		out = append(out, map[string]interface{}{"name": name, "url": u})
	}
	return out
}

func isJunkCell(t string) bool {
	if t == "" || reHasHTTP.MatchString(t) || reNumCell.MatchString(t) {
		return true
	}
	return reJunkCell.MatchString(t)
}

/* ------------------------- 处理函数 ------------------------- */

func handleFetchPage(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if !hit("fetch:"+clientIP(r), 1, 20, time.Minute) {
		sendErr(w, 429, "抓取过于频繁，请稍后再试")
		return
	}
	body := readBody(r, 8<<10)
	raw := strings.TrimSpace(str(body, "url"))
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		sendErr(w, 400, "请填写正确的 http/https 网址")
		return
	}
	target := u.String()

	st := loadSettings()
	page := fetchPage(target, st["githubMirror"] != false, 15*time.Second)
	if page.Error != "" {
		sendJSON(w, 502, map[string]interface{}{"error": page.Error, "tried": emptyIfNil(page.Tried)})
		return
	}

	items := []map[string]interface{}{}
	if page.IsHTML {
		items = extractLinksFromHTML(page.Text, target)
	} else {
		for _, row := range parseImportText(page.Text) {
			items = append(items, map[string]interface{}{"name": row.Name, "url": row.URL})
		}
	}
	markFormatHints(items, st)
	title := page.Title
	if title == "" {
		title = u.Host
	}
	sendJSON(w, 200, map[string]interface{}{
		"title": title, "count": len(items), "items": items,
		"mirror": page.Mirror, "mirrorUrl": page.MirrorURL, "tried": emptyIfNil(page.Tried),
	})
}

func handleFetchMany(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	if !hit("fetch:"+clientIP(r), 2, 30, time.Minute) {
		sendErr(w, 429, "抓取过于频繁，请稍后再试")
		return
	}
	body := readBody(r, 64<<10)
	rawList, _ := body["urls"].([]interface{})
	valid := []string{}
	for i, v := range rawList {
		if i >= 20 {
			break
		}
		s, _ := v.(string)
		if u, err := url.Parse(strings.TrimSpace(s)); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			valid = append(valid, u.String())
		}
	}
	if len(valid) == 0 {
		sendErr(w, 400, "没有可用的抓取地址")
		return
	}

	mirrorOn := loadSettings()["githubMirror"] != false
	type batchOut struct {
		items   []map[string]interface{}
		reports []map[string]interface{}
	}
	outs := make([]batchOut, len(valid))
	sem := make(chan struct{}, 3)
	done := make(chan struct{}, len(valid))
	for i, u := range valid {
		go func(i int, raw string) {
			sem <- struct{}{}
			defer func() { <-sem; done <- struct{}{} }()
			page := fetchPage(raw, mirrorOn, 20*time.Second)
			if page.Error != "" {
				outs[i] = batchOut{reports: []map[string]interface{}{
					{"url": raw, "title": "", "count": 0, "error": page.Error, "mirror": ""},
				}}
				return
			}
			var items []map[string]interface{}
			if page.IsHTML {
				items = extractLinksFromHTML(page.Text, raw)
			} else {
				for _, row := range parseImportText(page.Text) {
					items = append(items, map[string]interface{}{"name": row.Name, "url": row.URL})
				}
			}
			markFormatHints(items, loadSettings())
			title := page.Title
			if title == "" {
				title = hostOf(raw)
			}
			from := hostOf(raw)
			for _, it := range items {
				it["from"] = from
			}
			outs[i] = batchOut{
				items: items,
				reports: []map[string]interface{}{
					{"url": raw, "title": title, "count": len(items), "error": "", "mirror": page.Mirror},
				},
			}
		}(i, u)
	}
	for range valid {
		<-done
	}

	seen := map[string]map[string]interface{}{}
	order := []string{}
	reports := []map[string]interface{}{}
	for _, o := range outs {
		for _, it := range o.items {
			k := normURL(str(it, "url"))
			if old, ok := seen[k]; ok {
				if str(old, "name") == "" && str(it, "name") != "" {
					old["name"] = str(it, "name")
				}
				continue
			}
			seen[k] = it
			order = append(order, k)
		}
		reports = append(reports, o.reports...)
	}
	items := make([]map[string]interface{}, 0, len(order))
	for _, k := range order {
		items = append(items, seen[k])
	}
	sendJSON(w, 200, map[string]interface{}{"count": len(items), "items": items, "reports": reports})
}

func emptyIfNil(v []map[string]interface{}) []map[string]interface{} {
	if v == nil {
		return []map[string]interface{}{}
	}
	return v
}
