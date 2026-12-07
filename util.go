package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

/* ------------------------- 小工具 ------------------------- */

func hexEncode(b []byte) string { return hex.EncodeToString(b) }

func unmarshal(b []byte, v interface{}) error { return json.Unmarshal(b, v) }

func getenvOr(k, def string) string {
	if v, ok := os.LookupEnv(k); ok {
		return v
	}
	return def
}

func mustCompile(s string) *regexp.Regexp { return regexp.MustCompile(s) }

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

// nowISO 与 JS 的 new Date().toISOString() 同格式（毫秒 + Z）
func nowISO() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

func isoFromMillis(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

func parseInt64(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func errStr(s string) error { return errors.New(s) }

const b64url = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

func b64urlEncode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
func b64urlDecode(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

func sendJSON(w http.ResponseWriter, status int, v interface{}, headers ...string) {
	body, err := json.Marshal(v)
	if err != nil {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error":"服务端序列化失败"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	for i := 0; i+1 < len(headers); i += 2 {
		w.Header().Add(headers[i], headers[i+1])
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func sendErr(w http.ResponseWriter, status int, msg string) {
	sendJSON(w, status, map[string]interface{}{"error": msg})
}

func readBody(r *http.Request, limit int64) map[string]interface{} {
	body, err := io.ReadAll(io.LimitReader(r.Body, limit))
	if err != nil || len(body) == 0 {
		return map[string]interface{}{}
	}
	var m map[string]interface{}
	if json.Unmarshal(body, &m) != nil {
		return map[string]interface{}{}
	}
	if m == nil {
		return map[string]interface{}{}
	}
	return m
}

func str(m map[string]interface{}, k string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

func boolOf(m map[string]interface{}, k string) bool {
	if m == nil {
		return false
	}
	b, _ := m[k].(bool)
	return b
}

func numOf(m map[string]interface{}, k string) float64 {
	if m == nil {
		return 0
	}
	switch v := m[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}

func isLocalHost(h string) bool {
	h = strings.TrimSpace(h)
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

/* ------------------------- 客户端 IP ------------------------- */

// clientIP 复刻 server.js 的 clientIpOf：只有开了 trustProxy 才看 XFF，
// 且按 proxyHops 从右往左数，避免客户端伪造。
func clientIP(r *http.Request) string {
	sock := r.RemoteAddr
	if host, _, err := net.SplitHostPort(sock); err == nil {
		sock = host
	}
	st := currentSettings()
	trust, _ := st["trustProxy"].(bool)
	if !trust {
		return normIP(sock)
	}
	hops := 1
	if f, ok := st["proxyHops"].(float64); ok && f >= 1 {
		hops = int(f)
	}
	raw := r.Header.Get("X-Forwarded-For")
	if raw == "" {
		return normIP(sock)
	}
	parts := strings.Split(raw, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	// 从右往左数第 hops 跳
	idx := len(parts) - hops
	if idx < 0 || idx >= len(parts) {
		return normIP(sock)
	}
	return normIP(parts[idx])
}

func normIP(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "::ffff:") {
		s = s[7:]
	}
	if s == "" {
		return "unknown"
	}
	return s
}

/* ------------------------- 简易滑动窗口限流 ------------------------- */

var (
	hitMu    sync.Mutex
	hitStore = map[string][]time.Time{}
)

// hit 返回 true 表示允许本次操作。
func hit(key string, perTimes int, times int, window time.Duration) bool {
	hitMu.Lock()
	defer hitMu.Unlock()
	now := time.Now()
	cut := now.Add(-window)
	arr := hitStore[key]
	kept := arr[:0]
	for _, t := range arr {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= times {
		hitStore[key] = kept
		return false
	}
	hitStore[key] = append(kept, now)
	_ = perTimes
	return true
}

/* ------------------------- 路径 ------------------------- */

func contextWithTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

func isDeadline(err error) bool {
	return errors.Is(err, context.DeadlineExceeded)
}

func exeDir() string {
	p, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(p)
}
