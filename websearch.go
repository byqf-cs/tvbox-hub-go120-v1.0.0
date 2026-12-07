package main

import (
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

/* ------------------------- 搜索结果解析 ------------------------- */

func htmlToText(s string) string {
	return stripTags(s)
}

func unwrapDdgUrl(u string) string {
	s := decodeEntities(u)
	m := reDdgUddg.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	if dec, err := url.QueryUnescape(m[1]); err == nil {
		return dec
	}
	return s
}

var reDdgUddg = regexp.MustCompile(`[?&]uddg=([^&]+)`)

var (
	reDdgBlock  = regexp.MustCompile(`(?is)class="result__a"[^>]*href="([^"]+)"[^>]*>([\s\S]*?)</a>`)
	reDdgSnip   = regexp.MustCompile(`(?is)class="result__snippet"[^>]*>([\s\S]*?)</a>`)
	reBingBlock = regexp.MustCompile(`(?is)<h2>\s*<a[^>]*href="([^"]+)"[^>]*>([\s\S]*?)</a>`)
	reBingSnip  = regexp.MustCompile(`(?is)<p[^>]*>([\s\S]*?)</p>`)
)

func parseDdgHtml(html string) []map[string]interface{} {
	out := []map[string]interface{}{}
	blocks := strings.Split(html, `<div class="result results_links`)
	for i := 1; i < len(blocks); i++ {
		b := blocks[i]
		am := reDdgBlock.FindStringSubmatch(b)
		if am == nil {
			continue
		}
		u := unwrapDdgUrl(am[1])
		if !reHasHTTP.MatchString(u) {
			continue
		}
		title := clipRunes(htmlToText(am[2]), 200)
		snippet := ""
		if sm := reDdgSnip.FindStringSubmatch(b); sm != nil {
			snippet = clipRunes(htmlToText(sm[1]), 400)
		}
		out = append(out, map[string]interface{}{"title": title, "url": u, "snippet": snippet})
	}
	return out
}

func parseBingHtml(html string) []map[string]interface{} {
	out := []map[string]interface{}{}
	blocks := strings.Split(html, `<li class="b_algo"`)
	for i := 1; i < len(blocks); i++ {
		b := blocks[i]
		am := reBingBlock.FindStringSubmatch(b)
		if am == nil {
			continue
		}
		u := decodeEntities(am[1])
		if !reHasHTTP.MatchString(u) {
			continue
		}
		title := clipRunes(htmlToText(am[2]), 200)
		snippet := ""
		if sm := reBingSnip.FindStringSubmatch(b); sm != nil {
			snippet = clipRunes(htmlToText(sm[1]), 400)
		}
		out = append(out, map[string]interface{}{"title": title, "url": u, "snippet": snippet})
	}
	return out
}

/* ------------------------- 引擎健康 ------------------------- */

type engineHealth struct {
	fail  int
	until int64
}

var (
	searchHealthMu sync.Mutex
	searchHealth   = map[string]*engineHealth{
		"ddg":  {},
		"bing": {},
	}
)

func searchByEngine(engine, query string, limit int) ([]map[string]interface{}, error) {
	q := url.QueryEscape(query)
	if engine == "bing" {
		u := "https://www.bing.com/search?q=" + q + "&count=" + itoa(min(30, limit*2)) + "&setlang=zh-hans"
		page := fetchPageOnce(u, 15*time.Second)
		if page.Error != "" {
			return nil, errStr(page.Error)
		}
		return parseBingHtml(page.Text), nil
	}
	u := "https://html.duckduckgo.com/html/?q=" + q + "&kl=cn-zh"
	page := fetchPageOnce(u, 15*time.Second)
	if page.Error != "" {
		return nil, errStr(page.Error)
	}
	return parseDdgHtml(page.Text), nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// webSearch 联网搜索：多引擎轮转，任一引擎成功即返回，结果去重。
func webSearch(query string, limit int, engines []string) map[string]interface{} {
	q := clipRunes(strings.TrimSpace(query), 200)
	if q == "" {
		return map[string]interface{}{"ok": false, "error": "请输入搜索关键词", "results": []interface{}{}}
	}
	if limit < 1 {
		limit = 10
	}
	if limit > 30 {
		limit = 30
	}
	if len(engines) == 0 {
		engines = []string{"ddg", "bing"}
	}
	filtered := []string{}
	for _, e := range engines {
		if e == "ddg" || e == "bing" {
			filtered = append(filtered, e)
		}
	}
	engines = filtered

	tries := []interface{}{}
	seen := map[string]bool{}
	results := []map[string]interface{}{}
	for _, engine := range engines {
		searchHealthMu.Lock()
		h := searchHealth[engine]
		if h == nil {
			h = &engineHealth{}
			searchHealth[engine] = h
		}
		until := h.until
		searchHealthMu.Unlock()

		if until > time.Now().UnixMilli() {
			tries = append(tries, map[string]interface{}{"engine": engine, "ok": false, "error": "该引擎暂时被跳过（连续失败）"})
			continue
		}

		list, err := searchByEngine(engine, q, limit)
		if err != nil {
			searchHealthMu.Lock()
			h := searchHealth[engine]
			if h == nil {
				h = &engineHealth{}
				searchHealth[engine] = h
			}
			h.fail++
			if h.fail >= 3 {
				h.until = time.Now().Add(10 * time.Minute).UnixMilli()
			}
			searchHealthMu.Unlock()
			tries = append(tries, map[string]interface{}{"engine": engine, "ok": false, "error": err.Error()})
			continue
		}
		searchHealthMu.Lock()
		if h := searchHealth[engine]; h != nil {
			h.fail = 0
			h.until = 0
		}
		searchHealthMu.Unlock()
		tries = append(tries, map[string]interface{}{"engine": engine, "ok": true, "count": len(list)})
		for _, it := range list {
			key := strings.TrimRight(str(it, "url"), "/")
			if seen[key] {
				continue
			}
			seen[key] = true
			it["engine"] = engine
			results = append(results, it)
			if len(results) >= limit {
				break
			}
		}
		if len(results) >= limit {
			break
		}
	}
	if len(results) == 0 {
		return map[string]interface{}{"ok": false, "error": "没有搜索到结果，可能是网络受限或引擎都不可用", "results": []interface{}{}, "tries": tries}
	}
	return map[string]interface{}{"ok": true, "results": results, "tries": tries}
}

/* ------------------------- 镜像模板提取 ------------------------- */

var ghDiscoverBlock = []string{
	"github.com", "githubusercontent.com", "gitee.com", "gitlab.com", "bitbucket.org",
	"cdn.jsdelivr.net", "jsdelivr.net", "cloudflareinsights.com",
	"csdn.net", "nodeloc.com", "zhihu.com", "juejin.cn", "bilibili.com", "51cto.com",
	"cnblogs.com", "wordpress.com", "blogspot.com", "google.com", "baidu.com", "bing.com",
	"cloudflare.com", "twitter.com", "x.com", "youtube.com", "facebook.com", "microsoft.com",
	"apple.com", "adobe.com", "mozilla.org", "w3.org", "example.com", "amazonaws.com",
}

func hostBlockedByDiscover(host string) bool {
	for _, b := range ghDiscoverBlock {
		if host == b || strings.HasSuffix(host, "."+b) {
			return true
		}
	}
	return false
}

var (
	reJunkMirrorPath = regexp.MustCompile(`(?i)\.(ico|js|css|png|jpe?g|gif|svg|webp|woff2?|ttf|eot|mp4|zip|txt)(\?|$)`)
	reJunkMirrorSeg  = regexp.MustCompile(`(?i)(^|/)(favicon|static|assets|images|img|js|css|beacon|scripts?|public)(/|$)`)
	reDiscoverKey    = regexp.MustCompile(`(?i)(gh|proxy|mirror|git|kk|cdn|fast|jsdelivr|dl|download)`)
)

func isJunkMirrorPath(path string) bool {
	if path == "" {
		return false
	}
	if reJunkMirrorPath.MatchString(path) {
		return true
	}
	if reJunkMirrorSeg.MatchString(path) {
		return true
	}
	return false
}

var (
	reMirrorPrefix = regexp.MustCompile(`(https?://[^\s"'<>()\[\]]+?)/https?://(?:raw\.githubusercontent\.com|github\.com)/`)
	reMirrorDomain = regexp.MustCompile(`https?://([a-z0-9][a-z0-9-]*(?:\.[a-z0-9-]+)+)((?:/[a-z0-9._~%-]+)*)`)
)

// extractMirrorTemplates 从网页/文本里提取候选代理模板。
func extractMirrorTemplates(text string) []map[string]interface{} {
	order := []string{}
	m := map[string]string{}
	add := func(tpl, label string) {
		tpl = strings.TrimRight(tpl, ".,;:'\"，。；、")
		if !reHasHTTP.MatchString(tpl) {
			return
		}
		var path string
		if u, err := url.Parse(strings.ReplaceAll(tpl, "/{url}", "")); err == nil {
			path = u.Path
		}
		if isJunkMirrorPath(path) {
			return
		}
		if _, ok := m[tpl]; !ok {
			if label == "" {
				label = hostOf(tpl)
			}
			m[tpl] = label
			order = append(order, tpl)
		}
	}

	// 1) 前缀式
	for _, mm := range reMirrorPrefix.FindAllStringSubmatch(text, -1) {
		host := hostOf(mm[1])
		if hostBlockedByDiscover(host) {
			continue
		}
		add(mm[1]+"/{url}", host)
	}
	// 2) 域名式
	for _, mm := range reMirrorDomain.FindAllStringSubmatch(text, -1) {
		host := strings.ToLower(mm[1])
		if hostBlockedByDiscover(host) {
			continue
		}
		path := strings.TrimRight(mm[2], "/")
		if strings.Contains(path, "://") {
			continue
		}
		if regexp.MustCompile(`(?i)(^|/)(https?)$`).MatchString(path) {
			continue
		}
		if !reDiscoverKey.MatchString(host) && !reDiscoverKey.MatchString(path) {
			continue
		}
		add("https://"+host+path+"/{url}", host)
	}
	out := make([]map[string]interface{}, 0, len(order))
	for _, tpl := range order {
		out = append(out, map[string]interface{}{"tpl": tpl, "label": m[tpl]})
	}
	return out
}
