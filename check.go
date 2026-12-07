package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

/* ------------------------- 检测（出站总闸门 + 单条探测） ------------------------- */

func checkUA() string {
	if v := strings.TrimSpace(os.Getenv("CHECK_UA")); v != "" {
		return v
	}
	return "okhttp/3.12.1"
}

func checkTimeout() time.Duration {
	if v := strings.TrimSpace(os.Getenv("CHECK_TIMEOUT")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Millisecond
		}
	}
	return 8 * time.Second
}

var (
	egressMu   sync.Mutex
	egressUsed int
	egressAt   time.Time
)

// egressTake 全站每分钟出站预算，防止访客把本站当免费探测器刷爆上游。
func egressTake(n, perMin int) bool {
	if perMin <= 0 {
		return true
	}
	egressMu.Lock()
	defer egressMu.Unlock()
	now := time.Now()
	if now.Sub(egressAt) >= time.Minute {
		egressAt = now
		egressUsed = 0
	}
	if egressUsed+n > perMin {
		return false
	}
	egressUsed += n
	return true
}

var cgnat = mustCIDR("100.64.0.0/10")

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// blockedIP 拦截：回环、内网、链路本地（含云元数据 169.254.169.254）、组播、保留段。
func blockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 0 || ip4[0] >= 240 {
			return true
		}
		if cgnat.Contains(ip4) {
			return true
		}
	}
	return false
}

// egressBlocked 是检测/抓取的唯一出口校验：协议白名单 + 域名解析后逐个 IP 校验，
// 防住「域名解析到 127.0.0.1 / 169.254.169.254」这类 SSRF 绕过。
func egressBlocked(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "地址格式不正确"
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "只支持 http/https 地址"
	}
	host := u.Hostname()
	if host == "" {
		return "地址格式不正确"
	}
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") || strings.HasSuffix(lower, ".local") {
		return "不允许访问本机/局域网地址"
	}
	if ip := net.ParseIP(host); ip != nil {
		if blockedIP(ip) {
			return "不允许访问本机/局域网地址"
		}
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return "域名解析失败"
	}
	for _, ip := range ips {
		if blockedIP(ip) {
			return "不允许访问本机/局域网地址"
		}
	}
	return ""
}

type checkResult struct {
	URL    string `json:"url"`
	OK     bool   `json:"ok"`
	Status int    `json:"status"`
	MS     int64  `json:"ms"`
	Kind   string `json:"kind"`
	Error  string `json:"error"`
}

var checkClient = &http.Client{
	Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		MaxIdleConns:        50,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 8 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse // 手动跟跳，每一跳都要过闸门
	},
}

func checkOneOnce(raw string, skipBudget bool) checkResult {
	res := checkResult{URL: raw}
	if msg := egressBlocked(raw); msg != "" {
		res.Error = msg
		return res
	}
	if !skipBudget {
		if !egressTake(1, int(numOf(loadSettings(), "egressPerMin"))) {
			res.Error = "本站检测配额暂时用尽，请稍后再试"
			return res
		}
	}

	started := time.Now()
	timeout := checkTimeout()
	cur := raw
	for hop := 0; hop <= 3; hop++ {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		req, err := http.NewRequestWithContext(ctx, "GET", cur, nil)
		if err != nil {
			cancel()
			res.Error = "地址格式不正确"
			return res
		}
		req.Header.Set("User-Agent", checkUA())
		req.Header.Set("Accept", "*/*")

		resp, err := checkClient.Do(req)
		if err != nil {
			cancel()
			if errors.Is(err, context.DeadlineExceeded) {
				res.Error = "超时 (>" + strconv.Itoa(int(timeout/time.Millisecond)) + "ms)"
			} else {
				res.Error = netErrText(err)
			}
			res.MS = time.Since(started).Milliseconds()
			return res
		}

		// 只读前 1KB 嗅探类型，不下载整个文件
		head := make([]byte, 1024)
		n, _ := io.ReadFull(resp.Body, head)
		if n > 0 && n < len(head) {
			head = head[:n]
		} else if n == 0 {
			head = nil
		}
		resp.Body.Close()
		cancel()

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			if loc != "" && hop < 3 {
				next, err := req.URL.Parse(loc)
				if err == nil {
					if msg := egressBlocked(next.String()); msg != "" {
						res.Error = msg
						res.MS = time.Since(started).Milliseconds()
						return res
					}
					cur = next.String()
					continue
				}
			}
		}

		res.Status = resp.StatusCode
		res.OK = resp.StatusCode >= 200 && resp.StatusCode < 400
		res.Kind = sniffKind(head)
		res.MS = time.Since(started).Milliseconds()
		return res
	}
	res.MS = time.Since(started).Milliseconds()
	return res
}

func sniffKind(head []byte) string {
	t := strings.TrimSpace(string(head))
	switch {
	case t == "":
		return "empty"
	case strings.HasPrefix(t, "{") || strings.HasPrefix(t, "["):
		return "json"
	case strings.HasPrefix(t, "#EXTM3U") || strings.Contains(t, "#EXTINF"):
		return "m3u"
	case strings.HasPrefix(t, "<"):
		return "html"
	case strings.Contains(t, "http"):
		return "text"
	}
	return "text"
}

func netErrText(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no such host"):
		return "域名解析失败"
	case strings.Contains(msg, "certificate"):
		return "HTTPS 证书校验失败（装了代理/抓包工具时可在设置里开启「忽略证书校验」）"
	case strings.Contains(msg, "connection refused"):
		return "连接被拒绝"
	case strings.Contains(msg, "i/o timeout"):
		return "连接超时"
	case strings.Contains(msg, "TLS handshake"):
		return "TLS 握手失败"
	}
	return msg
}

/* ------------------------- 检测结果落盘 ------------------------- */

var checksMu sync.Mutex

func recordCheck(raw string, r checkResult) {
	checksMu.Lock()
	defer checksMu.Unlock()
	m := loadChecks()
	key := normURL(raw)
	prev := m[key]
	badStreak := 1
	firstBadAt := interface{}(nowISO())
	if r.OK {
		badStreak = 0
		firstBadAt = nil
	} else if prev != nil {
		if okv, _ := prev["ok"].(bool); !okv {
			if n, ok := prev["badStreak"].(float64); ok {
				badStreak = int(n) + 1
			}
			if v, ok := prev["firstBadAt"]; ok && v != nil {
				firstBadAt = v
			}
		}
	}
	m[key] = map[string]interface{}{
		"ok": r.OK, "status": r.Status, "ms": r.MS, "kind": r.Kind,
		"error": r.Error, "at": nowISO(), "badStreak": badStreak, "firstBadAt": firstBadAt,
	}
	_ = saveChecks(m)
	touchCheckedAt()
}

func touchCheckedAt() {
	st := loadSettings()
	st["dataCheckedAt"] = nowISO()
	_ = saveSettings(st)
}

func knownURLSet() map[string]bool {
	set := map[string]bool{}
	for _, c := range loadConfigs() {
		set[normURL(str(c, "url"))] = true
	}
	for _, s := range loadSources() {
		set[normURL(str(s, "url"))] = true
	}
	for _, p := range loadPending() {
		set[normURL(str(p, "url"))] = true
	}
	return set
}

/* ------------------------- 单条 / 批量检测 ------------------------- */

func handleCheck(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !hit("check:"+ip, 1, 120, time.Minute) {
		sendErr(w, 429, "检测过于频繁，请稍后再试")
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		sendErr(w, 400, "缺少 url 参数")
		return
	}
	st := loadSettings()
	onlyKnown, _ := st["checkOnlyKnown"].(bool)
	guestStrict := true
	if v, ok := st["guestCheckKnownOnly"].(bool); ok && !v {
		guestStrict = false
	}
	guestStrict = guestStrict && !isAuthed(r)
	if onlyKnown || guestStrict {
		if !knownURLSet()[normURL(raw)] {
			sendErr(w, 403, "只能检测列表里已有的地址")
			return
		}
	}
	res := checkOneOnce(raw, false)
	recordCheck(raw, res)
	sendJSON(w, 200, res)
}

func handleCheckBatch(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	body := readBody(r, 512<<10)
	rawList, _ := body["urls"].([]interface{})
	urls := make([]string, 0, len(rawList))
	for _, v := range rawList {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			urls = append(urls, s)
		}
		if len(urls) >= 200 {
			break
		}
	}
	st := loadSettings()
	onlyKnown, _ := st["checkOnlyKnown"].(bool)
	guestStrict := true
	if v, ok := st["guestCheckKnownOnly"].(bool); ok && !v {
		guestStrict = false
	}
	guestStrict = guestStrict && !isAuthed(r)
	if onlyKnown || guestStrict {
		known := knownURLSet()
		for _, u := range urls {
			if !known[normURL(u)] {
				sendErr(w, 403, "只能检测列表里已有的地址")
				return
			}
		}
	}
	if !hit("check:"+ip, maxInt(1, len(urls)), 120, time.Minute) {
		sendErr(w, 429, "检测过于频繁，请稍后再试")
		return
	}

	results := make([]checkResult, len(urls))
	idx := 0
	var wg sync.WaitGroup
	for i := 0; i < 6 && i < len(urls); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				checksMu.Lock()
				n := idx
				idx++
				checksMu.Unlock()
				if n >= len(urls) {
					return
				}
				results[n] = checkOneOnce(urls[n], false)
			}
		}()
	}
	wg.Wait()
	for i, u := range urls {
		recordCheck(u, results[i])
	}
	sendJSON(w, 200, map[string]interface{}{"results": results})
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// handleChecks 按「配置 id」回显状态（前端拿 id 查），未命中的不返回。
func handleChecks(w http.ResponseWriter, r *http.Request) {
	m := loadChecks()
	out := map[string]interface{}{}
	for _, c := range loadConfigs() {
		if it, ok := m[normURL(str(c, "url"))]; ok {
			out[str(c, "id")] = it
		}
	}
	sendJSON(w, 200, out)
}

func handleChecksDelete(w http.ResponseWriter, r *http.Request) {
	if !isAuthed(r) {
		sendErr(w, 401, "需要后台登录")
		return
	}
	checksMu.Lock()
	_ = saveChecks(map[string]map[string]interface{}{})
	checksMu.Unlock()
	st := loadSettings()
	st["dataCheckedAt"] = nil
	_ = saveSettings(st)
	sendJSON(w, 200, map[string]interface{}{"ok": true})
}

/* ------------------------- 检测全部：服务端任务队列 ------------------------- */

type checkItem struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

type checkJob struct {
	ID         string
	State      string
	Items      []checkItem
	Total      int
	Done       int
	OK         int
	Bad        int
	Results    map[string]interface{}
	Current    string
	Err        string
	By         string
	Truncated  bool
	Limit      int
	CancelFlag bool
	StartedAt  int64
	FinishedAt int64
}

var (
	jobsMu   sync.Mutex
	jobs     = map[string]*checkJob{}
	jobQueue = make(chan *checkJob, 32)
	jobOnce  sync.Once
)

func startJobPump() {
	jobOnce.Do(func() {
		go func() {
			for job := range jobQueue {
				runCheckJob(job)
			}
		}()
	})
}

func jobSnapshot(j *checkJob) map[string]interface{} {
	jobsMu.Lock()
	defer jobsMu.Unlock()
	ids := make([]string, 0, len(j.Items))
	for _, it := range j.Items {
		ids = append(ids, it.ID)
	}
	results := map[string]interface{}{}
	if j.Done > 0 {
		for k, v := range j.Results {
			results[k] = v
		}
	}
	var finished interface{}
	if j.FinishedAt > 0 {
		finished = isoFromMillis(j.FinishedAt)
	}
	return map[string]interface{}{
		"id": j.ID, "state": j.State, "total": j.Total, "done": j.Done,
		"ok": j.OK, "bad": j.Bad, "current": j.Current, "error": j.Err,
		"by": j.By, "truncated": j.Truncated, "limit": j.Limit,
		"itemIds": ids, "startedAt": isoFromMillis(j.StartedAt),
		"finishedAt": finished, "results": results,
	}
}

func runCheckJob(j *checkJob) {
	jobsMu.Lock()
	j.State = "running"
	jobsMu.Unlock()

	idx := 0
	var wg sync.WaitGroup
	for i := 0; i < 6 && i < len(j.Items); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				jobsMu.Lock()
				n := idx
				idx++
				cancelled := j.CancelFlag
				jobsMu.Unlock()
				if n >= len(j.Items) || cancelled {
					return
				}
				it := j.Items[n]
				jobsMu.Lock()
				j.Current = it.URL
				jobsMu.Unlock()

				res := checkOneOnce(it.URL, true)
				recordCheck(it.URL, res)

				jobsMu.Lock()
				j.Done++
				if res.OK {
					j.OK++
				} else {
					j.Bad++
				}
				j.Results[it.ID] = res
				jobsMu.Unlock()
			}
		}()
	}
	wg.Wait()

	jobsMu.Lock()
	j.Current = ""
	j.FinishedAt = time.Now().UnixMilli()
	if j.CancelFlag {
		j.State = "cancelled"
	} else {
		j.State = "done"
	}
	jobsMu.Unlock()
}

func handleCheckAll(w http.ResponseWriter, r *http.Request) {
	startJobPump()
	body := readBody(r, 256<<10)
	st := loadSettings()
	principal := principalOf(r)
	privileged := principal != nil

	list := loadConfigs()
	byID := map[string]map[string]interface{}{}
	for _, c := range list {
		byID[str(c, "id")] = c
	}
	var items []checkItem
	if rawIDs, ok := body["ids"].([]interface{}); ok && len(rawIDs) > 0 {
		for _, v := range rawIDs {
			id, _ := v.(string)
			if c, ok := byID[id]; ok && c != nil {
				items = append(items, checkItem{ID: id, URL: str(c, "url")})
			}
		}
	} else {
		for _, c := range list {
			items = append(items, checkItem{ID: str(c, "id"), URL: str(c, "url")})
		}
	}
	if len(items) == 0 {
		sendErr(w, 400, "没有可检测的条目")
		return
	}

	if !privileged {
		if ok, retry := checkAllQuota(clientIP(r), st); !ok {
			sendJSON(w, 429, map[string]interface{}{
				"error": "全部检测过于频繁，请 " + strconv.Itoa(retry) + " 秒后再试",
				"retryAfterSec": retry, "left": 0,
				"times": int(numOf(st, "checkAllTimes")), "windowMin": int(numOf(st, "checkAllWindowMin")),
			})
			return
		}
	}

	truncated := false
	limit := 0
	if !privileged {
		limit = int(numOf(st, "checkAllMaxItems"))
	}
	if limit > 0 && len(items) > limit {
		truncated = true
		if b, _ := st["checkAllStaleFirst"].(bool); b {
			cm := loadChecks()
			sortByStale(items, cm)
		}
		items = items[:limit]
	}

	job := &checkJob{
		ID: randHex(8), State: "queued", Items: items, Total: len(items),
		Results: map[string]interface{}{}, By: pickStr2(privileged, "admin", "guest"),
		Truncated: truncated, Limit: limit, StartedAt: time.Now().UnixMilli(),
	}
	jobsMu.Lock()
	jobs[job.ID] = job
	jobsMu.Unlock()
	jobQueue <- job

	sendJSON(w, 200, jobSnapshot(job))
}

func pickStr2(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

func sortByStale(items []checkItem, cm map[string]map[string]interface{}) {
	at := func(u string) int64 {
		if c, ok := cm[normURL(u)]; ok {
			if t, ok := parseJSDate(str(c, "at")); ok {
				return t
			}
		}
		return 0
	}
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && at(items[j].URL) < at(items[j-1].URL); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

func handleCheckAllGet(w http.ResponseWriter, r *http.Request, id string) {
	jobsMu.Lock()
	j, ok := jobs[id]
	jobsMu.Unlock()
	if !ok {
		sendErr(w, 404, "任务不存在或已过期")
		return
	}
	sendJSON(w, 200, jobSnapshot(j))
}

func handleCheckAllCancel(w http.ResponseWriter, r *http.Request, id string) {
	jobsMu.Lock()
	j, ok := jobs[id]
	if ok {
		j.CancelFlag = true
	}
	jobsMu.Unlock()
	if !ok {
		sendErr(w, 404, "任务不存在或已过期")
		return
	}
	sendJSON(w, 200, map[string]interface{}{"ok": true})
}

/* ------------------------- 「检测全部」游客配额 ------------------------- */

var (
	quotaMu    sync.Mutex
	quotaStore = map[string][]time.Time{}
)

func checkAllQuota(ip string, st map[string]interface{}) (bool, int) {
	times := int(numOf(st, "checkAllTimes"))
	windowMin := int(numOf(st, "checkAllWindowMin"))
	if times <= 0 || windowMin <= 0 {
		return true, 0
	}
	window := time.Duration(windowMin) * time.Minute
	quotaMu.Lock()
	defer quotaMu.Unlock()
	now := time.Now()
	cut := now.Add(-window)
	kept := quotaStore[ip][:0]
	for _, t := range quotaStore[ip] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= times {
		retry := int(kept[0].Add(window).Sub(now).Seconds()) + 1
		quotaStore[ip] = kept
		return false, retry
	}
	quotaStore[ip] = append(kept, now)
	return true, 0
}
