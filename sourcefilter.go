package main

/* =========================================================================
   配置源格式判定：所有导入入口共用一套规则
   - 自动导入（抓取源抓页 / 解析配置）
   - 粘贴导入 / 文件导入 / 批量导入
   - 网页抓取预览（只标记，不拦截）
   - 后台「格式体检」批量清理
   ========================================================================= */

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

/* ------------------------- 内置格式清单 ------------------------- */

// builtinImportExts 首次安装 / 老数据未设置时的默认白名单。
// m3u、m3u8 就是通常说的「节目列表」。
var builtinImportExts = []interface{}{"json", "txt", "m3u", "m3u8"}

// rejectExtReasons 明确不是配置源的扩展名 → 一眼能看懂的原因。
// 注意：这里刻意不收 php / asp / aspx，因为苹果CMS一类的接口
// 常常就是 /api.php/provide/vod/ 这种地址，必须交给嗅探判断。
var rejectExtReasons = map[string]string{
	// 网页 / 脚本 / 样式
	"html": "网页", "htm": "网页", "shtml": "网页", "xhtml": "网页",
	"css": "样式文件", "js": "脚本文件", "mjs": "脚本文件", "map": "脚本映射",
	// 图片 / 图标
	"png": "图片", "jpg": "图片", "jpeg": "图片", "gif": "图片", "webp": "图片",
	"bmp": "图片", "svg": "图片", "ico": "图标", "avif": "图片", "heic": "图片",
	"tif": "图片", "tiff": "图片",
	// 字体
	"woff": "字体文件", "woff2": "字体文件", "ttf": "字体文件", "otf": "字体文件", "eot": "字体文件",
	// 压缩包 / 安装包 / 程序
	"zip": "压缩包", "rar": "压缩包", "7z": "压缩包", "tar": "压缩包", "gz": "压缩包",
	"bz2": "压缩包", "xz": "压缩包", "apk": "安卓安装包", "jar": "Java 包",
	"exe": "可执行文件", "msi": "安装包", "dmg": "磁盘镜像", "iso": "光盘镜像",
	"ipa": "安装包", "deb": "安装包", "rpm": "安装包", "bin": "二进制文件",
	// 音视频 / 字幕（m3u8 分片 .ts 也算视频）
	"mp4": "视频", "mkv": "视频", "avi": "视频", "mov": "视频", "flv": "视频",
	"webm": "视频", "wmv": "视频", "ts": "视频分片", "mp3": "音频", "wav": "音频",
	"flac": "音频", "aac": "音频", "ogg": "音频", "m4a": "音频",
	"srt": "字幕", "ass": "字幕", "vtt": "字幕",
	// 文档
	"pdf": "文档", "doc": "文档", "docx": "文档", "xls": "表格", "xlsx": "表格",
	"ppt": "演示文档", "pptx": "演示文档", "epub": "电子书", "mobi": "电子书",
}

// ghReservedFirst github.com 下这些首段路径都是功能页，不可能是仓库里的文件
var ghReservedFirst = map[string]bool{
	"features": true, "about": true, "pricing": true, "search": true, "topics": true,
	"collections": true, "sponsors": true, "settings": true, "marketplace": true,
	"explore": true, "trending": true, "notifications": true, "login": true, "join": true,
	"organizations": true, "users": true, "site": true, "security": true, "enterprise": true,
	"customer-stories": true, "readme": true, "apps": true, "codespaces": true,
	"copilot": true, "team": true, "account": true,
}

// 内容站：整站都不可能是 TVBox 配置源
var reContentSite = regexp.MustCompile(`(?i)(^|\.)(zhihu\.com|zhuanlan\.zhihu\.com|csdn\.net|jianshu\.com|bilibili\.com|weibo\.com|douyin\.com|toutiao\.com|juejin\.cn|cnblogs\.com|segmentfault\.com|v2ex\.com|tieba\.baidu\.com|mp\.weixin\.qq\.com)$`)

/* ------------------------- 设置读取 ------------------------- */

// importExtRule 读取「允许导入的格式」白名单。
// disabled=true 表示白名单被显式清空 → 不做格式过滤（兼容老行为）。
func importExtRule(st map[string]interface{}) (allow map[string]bool, disabled bool) {
	raw, exists := st["importAllowedExts"]
	if !exists || raw == nil {
		raw = builtinImportExts
	}
	arr := asSlice(raw)
	allow = map[string]bool{}
	for _, v := range arr {
		s, _ := v.(string)
		s = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), ".")))
		if s != "" {
			allow[s] = true
		}
	}
	if len(allow) == 0 {
		return allow, true
	}
	return allow, false
}

// importVerifyModeOf 取校验模式：
//   deep  = 全部拉取验证（最严，最慢）
//   off   = 只按扩展名，未知类型一律丢弃（快）
//   smart = 扩展名命中直接通过，明显垃圾直接丢弃，其余拉取判断（默认）
func importVerifyModeOf(st map[string]interface{}) string {
	m := strings.ToLower(strings.TrimSpace(str(st, "importVerifyMode")))
	switch m {
	case "deep", "off", "smart":
		return m
	}
	return "smart"
}

/* ------------------------- 单条判定 ------------------------- */

type importVerdict struct {
	OK     bool   // 直接通过
	Kind   string // json / txt / m3u / page / invalid / reject / unknown
	Reason string
	Need   bool // 需要拉取内容才能判断
}

func extAllowed(ext string, allow map[string]bool) bool {
	if allow[ext] {
		return true
	}
	// m3u 与 m3u8 视为同一类（节目列表）
	if ext == "m3u8" && allow["m3u"] {
		return true
	}
	if ext == "m3u" && allow["m3u8"] {
		return true
	}
	return false
}

func kindAllowed(kind string, allow map[string]bool) bool {
	switch kind {
	case "json":
		return allow["json"]
	case "txt":
		return allow["txt"]
	case "m3u", "m3u8":
		return allow["m3u"] || allow["m3u8"]
	}
	return false
}

// urlExt 取路径最后一段的扩展名（小写、不含点）。
// 形如 /api.php/provide/vod/ 这种以斜杠结尾的地址返回空串，交给嗅探。
func urlExt(u *url.URL) string {
	p := u.Path
	if i := strings.LastIndex(p, "/"); i >= 0 {
		p = p[i+1:]
	}
	i := strings.LastIndex(p, ".")
	if i <= 0 || i >= len(p)-1 {
		return ""
	}
	e := strings.ToLower(p[i+1:])
	if len(e) > 6 {
		return ""
	}
	for _, c := range e {
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') {
			return ""
		}
	}
	return e
}

// looksLikeWebPage 识别「一看就是网页、不是配置文件」的地址。
func looksLikeWebPage(u *url.URL) (string, bool) {
	host := strings.ToLower(u.Hostname())
	if reContentSite.MatchString(host) {
		return "论坛 / 文章页面，不是配置源", true
	}
	segs := []string{}
	for _, s := range strings.Split(strings.ToLower(u.Path), "/") {
		if s != "" {
			segs = append(segs, s)
		}
	}
	switch host {
	case "github.com", "www.github.com":
		if len(segs) == 0 {
			return "GitHub 首页，不是文件直链", true
		}
		if ghReservedFirst[segs[0]] {
			return "GitHub 功能页（" + segs[0] + "），不是配置文件", true
		}
		if len(segs) <= 2 {
			return "GitHub 仓库主页，需要用文件直链（raw / blob）", true
		}
		if segs[2] != "raw" && segs[2] != "blob" {
			return "GitHub 页面（tree / issues 等），不是文件直链", true
		}
	case "gist.github.com":
		if len(segs) <= 2 {
			return "Gist 页面，不是文件直链", true
		}
	case "gitee.com", "gitlab.com":
		if len(segs) <= 2 {
			return "代码仓库主页，需要用文件直链", true
		}
	}
	if strings.HasSuffix(strings.ToLower(u.Path), "/issues") ||
		strings.Contains(strings.ToLower(u.Path), "/issues/") ||
		strings.Contains(strings.ToLower(u.Path), "/pulls/") ||
		strings.Contains(strings.ToLower(u.Path), "/actions") {
		return "代码托管平台的功能页，不是配置文件", true
	}
	return "", false
}

// judgeSourceURL 只看地址本身（不联网）给出初判。
func judgeSourceURL(raw string, allow map[string]bool) importVerdict {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return importVerdict{Kind: "invalid", Reason: "不是有效的 http / https 网址"}
	}
	if msg, yes := looksLikeWebPage(u); yes {
		return importVerdict{Kind: "page", Reason: msg}
	}
	ext := urlExt(u)
	if ext != "" {
		if extAllowed(ext, allow) {
			return importVerdict{OK: true, Kind: ext}
		}
		if why, bad := rejectExtReasons[ext]; bad {
			return importVerdict{Kind: "reject", Reason: why + "（." + ext + "）"}
		}
	}
	return importVerdict{Kind: "unknown", Need: true, Reason: "扩展名不在允许列表"}
}

/* ------------------------- 内容嗅探 ------------------------- */

var probeClient = &http.Client{
	Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        20,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 8 * time.Second,
	},
	Timeout: 12 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 4 {
			return errStr("重定向次数过多")
		}
		return nil
	},
}

type probeEntry struct {
	kind string
	note string
	at   time.Time
}

var (
	probeMu    sync.Mutex
	probeCache = map[string]probeEntry{}
)

const probeCacheMax = 4000

func probeCacheGet(raw string) (probeEntry, bool) {
	probeMu.Lock()
	defer probeMu.Unlock()
	e, ok := probeCache[raw]
	if !ok || time.Since(e.at) > 6*time.Hour {
		return probeEntry{}, false
	}
	return e, true
}

func probeCachePut(raw string, e probeEntry) {
	probeMu.Lock()
	defer probeMu.Unlock()
	if len(probeCache) >= probeCacheMax {
		probeCache = map[string]probeEntry{}
	}
	probeCache[raw] = e
}

// isMostlyText 判断前若干字节是不是可读文本（用来区分二进制包和配置文本）。
func isMostlyText(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	ctrl := 0
	total := 0
	for _, c := range b {
		total++
		if c == 0 {
			return false
		}
		if c < 0x09 || (c > 0x0d && c < 0x20) {
			ctrl++
		}
	}
	return total > 0 && ctrl*100/total < 5
}

// classifyByContent 根据 Content-Type + 内容首部判断真实类型。
func classifyByContent(ct string, buf []byte) (string, string) {
	lowerCT := strings.ToLower(ct)
	text := strings.TrimPrefix(decodeBody(buf, ct), "\ufeff")
	t := strings.TrimSpace(text)
	lt := strings.ToLower(t)

	if strings.HasPrefix(lt, "#extm3u") {
		return "m3u", "内容是 M3U 节目列表"
	}
	if strings.Contains(lowerCT, "mpegurl") || strings.Contains(lowerCT, "m3u") {
		return "m3u", "Content-Type 为 m3u"
	}
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		if strings.Contains(lowerCT, "html") {
			// 少数错误页会以 { 开头，但 Content-Type 是 html，按网页处理
			if strings.Contains(lt, "<html") || strings.Contains(lt, "<!doctype") {
				return "html", "返回的是网页"
			}
		}
		return "json", "内容是 JSON"
	}
	if strings.Contains(lowerCT, "json") {
		return "json", "Content-Type 为 JSON"
	}
	if strings.Contains(lowerCT, "image/") {
		return "image", "返回的是图片"
	}
	if strings.Contains(lowerCT, "text/css") {
		return "css", "返回的是样式文件"
	}
	if strings.Contains(lowerCT, "javascript") {
		return "js", "返回的是脚本文件"
	}
	if strings.Contains(lowerCT, "html") || strings.Contains(lowerCT, "xhtml") {
		return "html", "返回的是网页"
	}
	if strings.Contains(lowerCT, "zip") || strings.Contains(lowerCT, "compressed") ||
		strings.Contains(lowerCT, "octet-stream") || strings.Contains(lowerCT, "pdf") {
		if isMostlyText(buf) {
			return "txt", "内容是纯文本"
		}
		return "binary", "返回的是二进制文件"
	}
	if !isMostlyText(buf) {
		return "binary", "返回的是二进制内容"
	}
	if strings.Contains(lowerCT, "plain") || lowerCT == "" || strings.Contains(lowerCT, "text/") {
		return "txt", "内容是纯文本"
	}
	return "txt", "内容是纯文本"
}

// probeSourceKind 拉取网址前 16KB 判断真实类型。带进程内缓存，避免重复请求。
func probeSourceKind(raw string) (string, string) {
	if e, ok := probeCacheGet(raw); ok {
		return e.kind, e.note
	}
	res := func(kind, note string) (string, string) {
		probeCachePut(raw, probeEntry{kind: kind, note: note, at: time.Now()})
		return kind, note
	}
	if msg := egressBlocked(raw); msg != "" {
		return res("error", msg)
	}
	req, err := http.NewRequest("GET", raw, nil)
	if err != nil {
		return res("error", "地址格式不正确")
	}
	req.Header.Set("User-Agent", fetchUA)
	req.Header.Set("Accept", "application/json,text/plain,application/x-mpegurl,*/*;q=0.8")
	req.Header.Set("Range", "bytes=0-16383")
	resp, err := probeClient.Do(req)
	if err != nil {
		if isDeadline(err) {
			return res("error", "拉取超时")
		}
		return res("error", netErrText(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return res("error", "返回 HTTP "+itoa(resp.StatusCode))
	}
	buf, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	kind, note := classifyByContent(resp.Header.Get("Content-Type"), buf)
	return res(kind, note)
}

/* ------------------------- 批量过滤 ------------------------- */

// filterResult 记录过滤结果，便于接口回传统计。
type filterResult struct {
	Kept    []map[string]interface{}
	Dropped []map[string]interface{}
	// Dropped 里每项多了 dropReason 字段；Kept 里每项多了 kind 字段。
}

// filterImportItems 对候选列表执行格式过滤。
// budget 控制本轮最多嗅探多少个地址（0 表示不限制），避免一轮导入把服务器拖死。
func filterImportItems(items []map[string]interface{}, st map[string]interface{}, budget int) filterResult {
	allow, disabled := importExtRule(st)
	out := filterResult{Kept: []map[string]interface{}{}, Dropped: []map[string]interface{}{}}
	if len(items) == 0 {
		return out
	}
	// 白名单被显式清空 → 不做格式过滤
	if disabled {
		out.Kept = append(out.Kept, items...)
		return out
	}
	mode := importVerifyModeOf(st)

	type cand struct {
		it     map[string]interface{}
		ok     bool
		kind   string
		reason string
		need   bool
	}
	cands := make([]cand, len(items))
	needCount := 0
	for i, it := range items {
		u := str(it, "url")
		v := judgeSourceURL(u, allow)
		c := cand{it: it, ok: v.OK, kind: v.Kind, reason: v.Reason}
		switch {
		case v.OK && mode == "deep":
			// 最严模式：扩展名命中也拉一次，确认内容确实是该格式
			c.need = true
		case v.OK:
			if c.kind == "" {
				c.kind = "ok"
			}
		case v.Need:
			if mode == "off" {
				c.ok = false
				c.reason = "无法确认格式（未开启拉取校验）"
			} else {
				c.need = true
			}
		default:
			c.ok = false
		}
		if c.need {
			needCount++
		}
		cands[i] = c
	}

	if needCount > 0 {
		limit := needCount
		if budget > 0 && limit > budget {
			limit = budget
		}
		sem := make(chan struct{}, 6)
		var wg sync.WaitGroup
		started := 0
		var mu sync.Mutex
		for i := range cands {
			if !cands[i].need {
				continue
			}
			mu.Lock()
			if started >= limit {
				mu.Unlock()
				cands[i].ok = false
				cands[i].reason = "本轮需要校验的地址过多，已跳过"
				continue
			}
			started++
			mu.Unlock()
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				kind, note := probeSourceKind(str(cands[i].it, "url"))
				if kindAllowed(kind, allow) {
					cands[i].ok = true
					cands[i].kind = kind
					cands[i].reason = note
					return
				}
				cands[i].ok = false
				cands[i].kind = kind
				if kind == "error" {
					cands[i].reason = "拉取失败：" + note
				} else if kind == "html" || kind == "page" {
					cands[i].reason = note
				} else {
					cands[i].reason = "实际类型为 " + kindLabel(kind) + "，不在允许列表"
				}
			}(i)
		}
		wg.Wait()
	}

	for _, c := range cands {
		if c.ok {
			cp := make(map[string]interface{}, len(c.it)+1)
			for k, v := range c.it {
				cp[k] = v
			}
			cp["kind"] = c.kind
			out.Kept = append(out.Kept, cp)
			continue
		}
		cp := make(map[string]interface{}, len(c.it)+2)
		for k, v := range c.it {
			cp[k] = v
		}
		reason := c.reason
		if reason == "" {
			reason = "格式不符合要求"
		}
		cp["dropReason"] = reason
		cp["kind"] = c.kind
		out.Dropped = append(out.Dropped, cp)
	}
	return out
}

// markFormatHints 给「网页抓取预览」的条目打上格式提示（只标记、不拦截，
// 真正入库时再统一按规则过滤）。
func markFormatHints(items []map[string]interface{}, st map[string]interface{}) {
	allow, disabled := importExtRule(st)
	if disabled {
		return
	}
	for _, it := range items {
		v := judgeSourceURL(str(it, "url"), allow)
		switch {
		case v.OK:
			it["fmt"] = v.Kind
		case v.Need:
			it["fmt"] = "unknown"
			it["fmtReason"] = "扩展名不在允许列表，导入时会自动实测确认"
		default:
			it["fmt"] = "bad"
			it["fmtReason"] = v.Reason
		}
	}
}

func kindLabel(kind string) string {
	switch kind {
	case "json":
		return "JSON"
	case "txt":
		return "纯文本"
	case "m3u", "m3u8":
		return "M3U 节目列表"
	case "html":
		return "网页"
	case "image":
		return "图片"
	case "css":
		return "样式文件"
	case "js":
		return "脚本文件"
	case "binary":
		return "二进制文件"
	case "page":
		return "网页"
	case "invalid":
		return "无效地址"
	}
	return kind
}

/* ------------------------- 后台「格式体检」 ------------------------- */

type auditItem struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Level  string `json:"level"` // bad = 确定违规；suspect = 需要实测确认
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
}

// auditProbeConcurrency 实测并发数。原来是串行，几百条会等到请求超时。
const auditProbeConcurrency = 12

// auditConfigs 扫描接口列表，找出不符合当前格式规则（或明显不是配置源）的条目。
// probe=true 时会把「无法判断类型」的条目也实际拉一次。
// 判定顺序：先全部做本地后缀判断（毫秒级），再对需要联网的条目并发实测。
func auditConfigs(list []map[string]interface{}, st map[string]interface{}, probe bool) (bad, suspect []auditItem, okCount int) {
	allow, disabled := importExtRule(st)
	bad = []auditItem{}
	suspect = []auditItem{}
	if disabled {
		return bad, suspect, len(list)
	}
	mode := importVerifyModeOf(st)
	doProbe := probe || mode == "deep"

	// 第一遍：纯本地判断，需要联网的攒到 wait 里
	var wait []auditItem
	for _, it := range list {
		u := str(it, "url")
		v := judgeSourceURL(u, allow)
		base := auditItem{ID: str(it, "id"), Name: str(it, "name"), URL: u, Kind: v.Kind}
		if v.OK {
			okCount++
			continue
		}
		if v.Need {
			if doProbe {
				wait = append(wait, base)
			} else {
				base.Level = "suspect"
				base.Reason = "扩展名不在允许列表，需要实测才能确认"
				suspect = append(suspect, base)
			}
			continue
		}
		base.Level = "bad"
		base.Reason = v.Reason
		bad = append(bad, base)
	}
	if len(wait) == 0 {
		return bad, suspect, okCount
	}

	// 第二遍：并发实测
	kinds := make([]string, len(wait))
	notes := make([]string, len(wait))
	sem := make(chan struct{}, auditProbeConcurrency)
	var wg sync.WaitGroup
	for i := range wait {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			kinds[i], notes[i] = probeSourceKind(wait[i].URL)
		}(i)
	}
	wg.Wait()

	for i := range wait {
		base, kind, note := wait[i], kinds[i], notes[i]
		base.Kind = kind
		if kindAllowed(kind, allow) {
			okCount++
			continue
		}
		if kind == "error" {
			// 拉不到不代表一定是脏数据（可能是临时抽风），列为待确认
			base.Level = "suspect"
			base.Reason = "拉取失败：" + note
			suspect = append(suspect, base)
			continue
		}
		base.Level = "bad"
		if kind == "html" {
			base.Reason = "实际返回网页，不是配置源"
		} else {
			base.Reason = "实际类型为 " + kindLabel(kind) + "，不在允许列表"
		}
		bad = append(bad, base)
	}
	return bad, suspect, okCount
}


/* ------------------------- 接口：格式体检 ------------------------- */

// handleConfigsAudit 格式体检。
// 支持 offset / limit 分片：条目多的时候前端分批请求，单片耗时有上限，
// 避免整个请求跑太久被反向代理或浏览器掐断（前端表现为 Failed to fetch）。
func handleConfigsAudit(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	body := readBody(r, 8<<10)
	probe := boolOf(body, "probe")
	all := loadConfigs()
	total := len(all)
	offset := int(numOf(body, "offset"))
	limit := int(numOf(body, "limit"))
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := total
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	bad, suspect, okCount := auditConfigs(all[offset:end], loadSettings(), probe)
	sendJSON(w, 200, map[string]interface{}{
		"total":   total,
		"ok":      okCount,
		"bad":     bad,
		"suspect": suspect,
		"probe":   probe,
		"offset":  offset,
		"next":    end,
		"hasMore": end < total,
	})
}

func handleConfigsAuditClean(w http.ResponseWriter, r *http.Request) {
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
		if s, ok := v.(string); ok && s != "" {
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
		kept := make([]map[string]interface{}, 0, len(list))
		for _, it := range list {
			if !ids[str(it, "id")] {
				kept = append(kept, it)
				continue
			}
			if prot[str(it, "id")] {
				skipped++
				kept = append(kept, it)
				continue
			}
			deleted++
		}
		final = kept
		return kept
	})
	dropPublicListCache()
	sendJSON(w, 200, map[string]interface{}{"deleted": deleted, "skipped": skipped, "total": len(final)})
}
