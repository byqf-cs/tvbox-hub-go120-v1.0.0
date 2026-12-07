package main

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

var banDisabled = strings.TrimSpace(getenvOr("BAN_DISABLE", "")) == "1"

var (
	banHitsMu sync.Mutex
	banHits   = map[string]int{}
)

func normIPStr(s string) string {
	h := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if strings.HasPrefix(h, "::ffff:") && strings.Contains(h, ".") {
		h = h[7:]
	}
	return h
}

func v4ToInt(s string) (uint32, bool) {
	ip := net.ParseIP(normIPStr(s))
	if ip == nil {
		return 0, false
	}
	v4 := ip.To4()
	if v4 == nil {
		return 0, false
	}
	return uint32(v4[0])<<24 | uint32(v4[1])<<16 | uint32(v4[2])<<8 | uint32(v4[3]), true
}

func validBanTarget(raw string) bool {
	s := normIPStr(raw)
	if s == "" || len(s) > 64 {
		return false
	}
	if strings.Contains(s, "/") {
		parts := strings.SplitN(s, "/", 2)
		if _, ok := v4ToInt(parts[0]); !ok {
			return false
		}
		bits := 0
		for _, c := range parts[1] {
			if c < '0' || c > '9' {
				return false
			}
			bits = bits*10 + int(c-'0')
		}
		return bits >= 0 && bits <= 32
	}
	if strings.Contains(s, "*") {
		seg := strings.Split(s, ".")
		if len(seg) != 4 {
			return false
		}
		for _, p := range seg {
			if p == "*" {
				continue
			}
			if len(p) < 1 || len(p) > 3 {
				return false
			}
			n := 0
			for _, c := range p {
				if c < '0' || c > '9' {
					return false
				}
				n = n*10 + int(c-'0')
			}
			if n > 255 {
				return false
			}
		}
		return true
	}
	if _, ok := v4ToInt(s); ok {
		return true
	}
	if strings.Contains(s, ":") {
		parts := strings.Split(s, ":")
		if len(parts) < 3 {
			return false
		}
		for _, c := range s {
			ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || c == ':' || c == '.'
			if !ok {
				return false
			}
		}
		return true
	}
	return false
}

func isLoopbackIP(ip string) bool {
	h := normIPStr(ip)
	return h == "127.0.0.1" || h == "::1" || h == "localhost"
}

func banActive(b map[string]interface{}) bool {
	if b == nil || str(b, "ip") == "" {
		return false
	}
	until := str(b, "until")
	if until == "" {
		return true
	}
	t, ok := parseJSDate(until)
	if !ok {
		return true // 时间写坏了当作永久，宁可多拦
	}
	return t > time.Now().UnixMilli()
}

// banMatches 单条规则是否命中某个 IP。
func banMatches(target, ip string) bool {
	t := normIPStr(target)
	u := normIPStr(ip)
	if t == "" || u == "" {
		return false
	}
	if strings.Contains(t, "/") {
		parts := strings.SplitN(t, "/", 2)
		base, ok1 := v4ToInt(parts[0])
		val, ok2 := v4ToInt(u)
		if !ok1 || !ok2 {
			return false
		}
		bits := 0
		for _, c := range parts[1] {
			bits = bits*10 + int(c-'0')
		}
		var mask uint32
		if bits > 0 {
			mask = ^uint32(0) << (32 - bits)
		}
		return val&mask == base&mask
	}
	if strings.Contains(t, "*") {
		ts := strings.Split(t, ".")
		us := strings.Split(u, ".")
		if len(ts) != 4 || len(us) != 4 {
			return false
		}
		for i := 0; i < 4; i++ {
			if ts[i] == "*" {
				continue
			}
			if ts[i] != us[i] {
				return false
			}
		}
		return true
	}
	return t == u
}

func banFor(ip string) map[string]interface{} {
	if banDisabled {
		return nil
	}
	for _, b := range loadBans() {
		if !banActive(b) {
			continue
		}
		if banMatches(str(b, "ip"), ip) {
			return b
		}
	}
	return nil
}

// banBlockFor 请求入口判定；本机回环与已登录的系统用户永远放行。
func banBlockFor(r *http.Request, ip string) map[string]interface{} {
	if banDisabled || isLoopbackIP(ip) {
		return nil
	}
	hitRec := banFor(ip)
	if hitRec == nil {
		return nil
	}
	if p := principalOf(r); p != nil && str(p, "sub") == "system" {
		return nil
	}
	banHitsMu.Lock()
	banHits[str(hitRec, "ip")]++
	banHitsMu.Unlock()
	return hitRec
}

func banHitCount(ip string) int {
	banHitsMu.Lock()
	defer banHitsMu.Unlock()
	return banHits[ip]
}

func saveBans(list []map[string]interface{}) error {
	return writeJSONFile(bansF, list, 0o644)
}

/* ------------------------- 处理函数 ------------------------- */

func handleBansList(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	items := []map[string]interface{}{}
	for _, b := range loadBans() {
		it := map[string]interface{}{}
		for k, v := range b {
			it[k] = v
		}
		it["active"] = banActive(b)
		it["hits"] = banHitCount(str(b, "ip"))
		items = append(items, it)
	}
	// 生效的排前面，同组按时间倒序
	for i := 0; i < len(items); i++ {
		for j := i + 1; j < len(items); j++ {
			ai, _ := items[i]["active"].(bool)
			aj, _ := items[j]["active"].(bool)
			swap := false
			if ai != aj {
				swap = aj
			} else if str(items[i], "at") < str(items[j], "at") {
				swap = true
			}
			if swap {
				items[i], items[j] = items[j], items[i]
			}
		}
	}
	sendJSON(w, 200, map[string]interface{}{
		"items": items, "disabled": banDisabled,
		"loopbackHint": "本机 127.0.0.1 与已登录的系统用户永远不被拦",
	})
}

func handleBansAdd(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	body := readBody(r, 8<<10)
	target := normIPStr(str(body, "ip"))
	if !validBanTarget(target) {
		sendErr(w, 400, "地址格式不对：可填单个 IP（1.2.3.4）、网段（1.2.3.0/24）或通配（192.168.*.*）")
		return
	}
	if isLoopbackIP(target) {
		sendErr(w, 400, "本机回环地址不能封（封了就再也打不开后台了）")
		return
	}
	if target == "0.0.0.0/0" || target == "*" || target == "*.*.*.*" {
		sendErr(w, 400, "这是「封掉全世界」，包括你自己，已拒绝")
		return
	}
	minutes := int(numOf(body, "minutes"))
	if minutes < 0 {
		minutes = 0
	}
	if minutes > 525600 {
		minutes = 525600
	}
	var until interface{}
	if minutes > 0 {
		until = time.Now().Add(time.Duration(minutes) * time.Minute).UTC().Format("2006-01-02T15:04:05.000Z")
	} else {
		until = nil
	}
	note := clipRunes(str(body, "note"), 200)
	by := "system"
	if p := principalOf(r); p != nil && str(p, "username") != "" {
		by = str(p, "username")
	}
	editList(bansF, func(list []map[string]interface{}) []map[string]interface{} {
		for _, b := range list {
			if str(b, "ip") == target {
				if note != "" {
					b["note"] = note
				}
				b["until"] = until
				b["at"] = nowISO()
				b["by"] = by
				return list
			}
		}
		return append(list, map[string]interface{}{
			"ip": target, "note": note, "at": nowISO(), "until": until, "by": by,
		})
	}, false)
	sendJSON(w, 200, map[string]interface{}{"ok": true, "ip": target, "until": until})
}

func handleBansRemove(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	body := readBody(r, 8<<10)
	target := normIPStr(str(body, "ip"))
	removed := false
	editList(bansF, func(list []map[string]interface{}) []map[string]interface{} {
		kept := make([]map[string]interface{}, 0, len(list))
		for _, b := range list {
			if str(b, "ip") == target {
				removed = true
				continue
			}
			kept = append(kept, b)
		}
		return kept
	}, false)
	if !removed {
		sendErr(w, 404, "这条封禁记录不存在（可能已被解除）")
		return
	}
	banHitsMu.Lock()
	delete(banHits, target)
	banHitsMu.Unlock()
	sendJSON(w, 200, map[string]interface{}{"ok": true, "removed": target})
}

func handleBansClear(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	_ = saveBans([]map[string]interface{}{})
	banHitsMu.Lock()
	banHits = map[string]int{}
	banHitsMu.Unlock()
	sendJSON(w, 200, map[string]interface{}{"ok": true})
}

/* ------------------------- 滥用日志 ------------------------- */

var abuseMu sync.Mutex

func logAbuse(ip, kind, detail string) {
	st := loadSettings()
	keep := int(numOf(st, "abuseLogKeep"))
	if keep <= 0 {
		return
	}
	abuseMu.Lock()
	defer abuseMu.Unlock()
	list := loadList(abuseF)
	list = append(list, map[string]interface{}{
		"at": nowISO(), "ip": clipRunes(ip, 64), "kind": kind, "detail": clipRunes(detail, 300),
	})
	if len(list) > keep {
		list = list[len(list)-keep:]
	}
	_ = saveList(abuseF, list)
}

func handleAbuse(w http.ResponseWriter, r *http.Request) {
	if !isSystemAdmin(r) {
		sendErr(w, 403, "需要系统用户权限")
		return
	}
	list := loadList(abuseF)
	limit := 100
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		n := 0
		for _, c := range v {
			if c < '0' || c > '9' {
				n = 0
				break
			}
			n = n*10 + int(c-'0')
		}
		if n >= 1 && n <= 1000 {
			limit = n
		}
	}
	items := []map[string]interface{}{}
	start := len(list) - limit
	if start < 0 {
		start = 0
	}
	for i := len(list) - 1; i >= start; i-- {
		items = append(items, list[i])
	}

	type ipAgg struct {
		IP     string
		Count  int
		LastAt string
		Kinds  map[string]int
	}
	byIP := map[string]*ipAgg{}
	order := []string{}
	for _, it := range list {
		k := str(it, "ip")
		rec := byIP[k]
		if rec == nil {
			rec = &ipAgg{IP: k, Kinds: map[string]int{}}
			byIP[k] = rec
			order = append(order, k)
		}
		rec.Count++
		rec.LastAt = str(it, "at")
		rec.Kinds[str(it, "kind")]++
	}
	aggs := make([]*ipAgg, 0, len(order))
	for _, k := range order {
		aggs = append(aggs, byIP[k])
	}
	for i := 0; i < len(aggs); i++ {
		for j := i + 1; j < len(aggs); j++ {
			if aggs[j].Count > aggs[i].Count {
				aggs[i], aggs[j] = aggs[j], aggs[i]
			}
		}
	}
	if len(aggs) > 20 {
		aggs = aggs[:20]
	}
	top := make([]map[string]interface{}, 0, len(aggs))
	for _, a := range aggs {
		kinds := map[string]interface{}{}
		for k, v := range a.Kinds {
			kinds[k] = v
		}
		top = append(top, map[string]interface{}{
			"ip": a.IP, "count": a.Count, "lastAt": a.LastAt, "kinds": kinds,
		})
	}
	sendJSON(w, 200, map[string]interface{}{"total": len(list), "items": items, "top": top})
}
