package main

import (
	"bufio"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	siteName      = "TVBox 配置查看"
	emailCodeTTL  = 10 * time.Minute
	emailCodeCD   = 60 * time.Second
)

func siteNameOf() string {
	if v := strings.TrimSpace(os.Getenv("SITE_NAME")); v != "" {
		return v
	}
	if n := strings.TrimSpace(str(loadSite(), "name")); n != "" {
		return n
	}
	return siteName
}

/* ------------------------- SMTP ------------------------- */

type smtpConfig struct {
	Host   string
	Port   int
	Secure bool
	User   string
	Pass   string
	From   string
	To     string
	Subject string
	Text   string
}

type smtpConn struct {
	conn net.Conn
	br   *bufio.Reader
}

var reSMTPReplyEnd = regexp.MustCompile(`^\d{3}(?: |$)`)

// readReply 读完一整条（可能多行）SMTP 响应。
func (c *smtpConn) readReply(timeout time.Duration) (int, string, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	var lines []string
	for {
		line, err := c.br.ReadString('\n')
		if err != nil && line == "" {
			return 0, "", err
		}
		l := strings.TrimRight(line, "\r\n")
		if l != "" {
			lines = append(lines, l)
		}
		// 形如 "250 xxx" 表示结束；"250-xxx" 是续行
		if len(l) >= 4 && l[3] == '-' {
			continue
		}
		if reSMTPReplyEnd.MatchString(l) {
			break
		}
		if err != nil {
			break
		}
	}
	if len(lines) == 0 {
		return 0, "", errors.New("SMTP 无响应")
	}
	last := lines[len(lines)-1]
	code := 0
	for i := 0; i < 3 && i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			break
		}
		code = code*10 + int(last[i]-'0')
	}
	return code, strings.TrimSpace(strings.Join(lines, "\n")), nil
}

func (c *smtpConn) cmd(line string, expect []int, hide bool, timeout time.Duration) (int, string, error) {
	if _, err := c.conn.Write([]byte(line + "\r\n")); err != nil {
		return 0, "", err
	}
	code, text, err := c.readReply(timeout)
	if err != nil {
		return code, text, err
	}
	for _, e := range expect {
		if code == e {
			return code, text, nil
		}
	}
	safe := text
	if hide {
		safe = "***"
	} else if len(safe) > 140 {
		safe = safe[:140]
	}
	return code, text, fmt.Errorf("SMTP %d：%s", code, strings.ReplaceAll(safe, "\n", " "))
}

var reEmailAddr = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
var reAngleAddr = regexp.MustCompile(`<([^<>]+)>`)

func smtpAddrOf(s string) string {
	t := strings.TrimSpace(s)
	addr := t
	if m := reAngleAddr.FindStringSubmatch(t); m != nil {
		addr = strings.TrimSpace(m[1])
	}
	if reEmailAddr.MatchString(addr) {
		return addr
	}
	return ""
}

func mimeSubject(s string) string {
	return "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
}

func b64Body(s string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(s))
	var b strings.Builder
	for i := 0; i < len(enc); i += 76 {
		end := i + 76
		if end > len(enc) {
			end = len(enc)
		}
		b.WriteString(enc[i:end])
		b.WriteString("\r\n")
	}
	return strings.TrimRight(b.String(), "\r\n")
}

func buildMail(from, to, subject, text string) string {
	lines := []string{
		"From: " + from,
		"To: " + to,
		"Subject: " + mimeSubject(subject),
		"Date: " + time.Now().UTC().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: base64",
		"",
		b64Body(text),
	}
	return strings.Join(lines, "\r\n")
}

func smtpEhloName() string {
	h, err := os.Hostname()
	if err != nil {
		return "localhost"
	}
	h = strings.TrimSpace(h)
	ok := len(h) > 0
	for i, c := range h {
		alpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-'
		if !alpha || ((i == 0 || i == len(h)-1) && (c == '.' || c == '-')) {
			ok = false
			break
		}
	}
	if !ok {
		return "localhost"
	}
	return h
}

// smtpSend 与 server.js 对齐：465 隐式 SSL，587/25 走 STARTTLS，AUTH LOGIN（不行再 PLAIN）。
func smtpSend(cfg smtpConfig) error {
	if cfg.Host == "" {
		return errors.New("未配置 SMTP 服务器")
	}
	if cfg.From == "" {
		return errors.New("未配置发件人邮箱")
	}
	if cfg.To == "" {
		return errors.New("收件人邮箱为空")
	}
	port := cfg.Port
	if port == 0 {
		if cfg.Secure {
			port = 465
		} else {
			port = 25
		}
	}
	envFrom := smtpAddrOf(cfg.From)
	if envFrom == "" {
		envFrom = smtpAddrOf(cfg.User)
	}
	if envFrom == "" {
		return errors.New("发件人邮箱无效：" + clipRunes(cfg.From, 60))
	}
	envTo := smtpAddrOf(cfg.To)
	if envTo == "" {
		return errors.New("收件人邮箱无效：" + clipRunes(cfg.To, 60))
	}

	headerFrom := envFrom
	rawFrom := strings.TrimSpace(cfg.From)
	makeHeader := func(name string) string {
		if hasNonASCII(name) {
			return mimeSubject(name) + " <" + envFrom + ">"
		}
		return name + " <" + envFrom + ">"
	}
	if rawFrom != "" && smtpAddrOf(rawFrom) == "" {
		headerFrom = makeHeader(rawFrom)
	} else if m := reAngleAddr.FindStringSubmatch(rawFrom); m != nil {
		if name := strings.TrimSpace(strings.ReplaceAll(rawFrom, m[0], "")); name != "" && name != envFrom {
			headerFrom = makeHeader(name)
		}
	}

	addr := net.JoinHostPort(cfg.Host, itoa(port))
	var conn net.Conn
	var err error
	if cfg.Secure {
		d := &net.Dialer{Timeout: 15 * time.Second}
		conn, err = tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: cfg.Host, InsecureSkipVerify: true})
	} else {
		conn, err = net.DialTimeout("tcp", addr, 15*time.Second)
	}
	if err != nil {
		return errors.New("连接失败：" + err.Error())
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))

	c := &smtpConn{conn: conn, br: bufio.NewReader(conn)}
	code, text, err := c.readReply(20 * time.Second)
	if err != nil {
		return err
	}
	if code != 220 {
		return fmt.Errorf("服务端拒绝连接：%s", clipRunes(strings.ReplaceAll(text, "\n", " "), 100))
	}
	if _, _, err := c.cmd("EHLO "+smtpEhloName(), []int{250}, false, 20*time.Second); err != nil {
		return err
	}
	if !cfg.Secure {
		if _, _, err := c.cmd("STARTTLS", []int{220}, false, 20*time.Second); err != nil {
			return err
		}
		tc := tls.Client(conn, &tls.Config{ServerName: cfg.Host, InsecureSkipVerify: true})
		if err := tc.Handshake(); err != nil {
			return errors.New("TLS 握手失败：" + err.Error())
		}
		c = &smtpConn{conn: tc, br: bufio.NewReader(tc)}
	}
	ehloText := ""
	if _, t, err := c.cmd("EHLO "+smtpEhloName(), []int{250}, false, 20*time.Second); err == nil {
		ehloText = strings.ToUpper(t)
	}
	if cfg.User != "" && cfg.Pass != "" {
		if strings.Contains(ehloText, "AUTH") && strings.Contains(ehloText, "LOGIN") {
			if _, _, err := c.cmd("AUTH LOGIN", []int{334}, false, 20*time.Second); err != nil {
				return err
			}
			if _, _, err := c.cmd(base64.StdEncoding.EncodeToString([]byte(cfg.User)), []int{334}, false, 20*time.Second); err != nil {
				return err
			}
			if _, _, err := c.cmd(base64.StdEncoding.EncodeToString([]byte(cfg.Pass)), []int{235}, true, 20*time.Second); err != nil {
				return err
			}
		} else {
			token := base64.StdEncoding.EncodeToString([]byte("\x00" + cfg.User + "\x00" + cfg.Pass))
			if _, _, err := c.cmd("AUTH PLAIN "+token, []int{235}, true, 20*time.Second); err != nil {
				return err
			}
		}
	}
	if _, _, err := c.cmd("MAIL FROM:<"+envFrom+">", []int{250}, false, 20*time.Second); err != nil {
		return err
	}
	if _, _, err := c.cmd("RCPT TO:<"+envTo+">", []int{250, 251}, false, 20*time.Second); err != nil {
		return err
	}
	if _, _, err := c.cmd("DATA", []int{354}, false, 20*time.Second); err != nil {
		return err
	}
	if _, err := c.conn.Write([]byte(buildMail(headerFrom, envTo, cfg.Subject, cfg.Text) + "\r\n.\r\n")); err != nil {
		return err
	}
	code, text, err = c.readReply(30 * time.Second)
	if err != nil {
		return err
	}
	if code != 250 {
		return fmt.Errorf("投递被拒绝：%s", clipRunes(strings.ReplaceAll(text, "\n", " "), 120))
	}
	_, _, _ = c.cmd("QUIT", []int{221}, false, 5*time.Second)
	return nil
}

func hasNonASCII(s string) bool {
	for _, c := range s {
		if c < 0x20 || c > 0x7e {
			return true
		}
	}
	return false
}

/* ------------------------- 邮箱验证码 ------------------------- */

type emailCode struct {
	Code   string
	Exp    time.Time
	SentAt time.Time
	Tries  int
}

var (
	emailCodesMu sync.Mutex
	emailCodes   = map[string]*emailCode{}
)

func emailCodeKey(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func randCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "123456"
	}
	return itoa(int(n.Int64()) + 100000)
}

func issueEmailCode(email string) (map[string]interface{}, error) {
	key := emailCodeKey(email)
	now := time.Now()
	emailCodesMu.Lock()
	prev := emailCodes[key]
	if prev != nil && now.Sub(prev.SentAt) < emailCodeCD {
		wait := int((emailCodeCD - now.Sub(prev.SentAt) + time.Second - 1) / time.Second)
		emailCodesMu.Unlock()
		return map[string]interface{}{"error": "请 " + itoa(wait) + " 秒后再获取验证码", "wait": wait}, nil
	}
	code := randCode()
	emailCodesMu.Unlock()

	s := loadSettings()
	err := smtpSend(smtpConfig{
		Host: str(s, "smtpHost"), Port: int(numOf(s, "smtpPort")),
		Secure: s["smtpSecure"] != false,
		User:   str(s, "smtpUser"), Pass: str(s, "smtpPass"),
		From: pickStr(str(s, "smtpFrom") != "", str(s, "smtpFrom"), str(s, "smtpUser")),
		To:   email,
		Subject: siteNameOf() + " 注册验证码",
		Text: "你的注册验证码是：" + code + "\n\n10 分钟内有效，请勿转发给他人。\n如果不是你本人操作，忽略此邮件即可。\n\n—— " + siteNameOf(),
	})
	if err != nil {
		return nil, err
	}

	emailCodesMu.Lock()
	emailCodes[key] = &emailCode{Code: code, Exp: now.Add(emailCodeTTL), SentAt: now}
	emailCodesMu.Unlock()
	return map[string]interface{}{"ok": true}, nil
}

func checkEmailCode(email, code string) (bool, string) {
	key := emailCodeKey(email)
	emailCodesMu.Lock()
	defer emailCodesMu.Unlock()
	rec := emailCodes[key]
	if rec == nil {
		return false, "验证码不存在或已过期，请重新获取"
	}
	if time.Now().After(rec.Exp) {
		delete(emailCodes, key)
		return false, "验证码已过期，请重新获取"
	}
	if rec.Tries >= 5 {
		delete(emailCodes, key)
		return false, "尝试次数过多，请重新获取验证码"
	}
	if strings.TrimSpace(code) != rec.Code {
		rec.Tries++
		return false, "验证码不正确"
	}
	delete(emailCodes, key)
	return true, ""
}

func sendWelcomeMail(username, password, email string) (bool, string) {
	if email == "" {
		return false, "没有填写邮箱，无法发送"
	}
	s := loadSettings()
	if s["welcomeMail"] == false {
		return false, "已关闭注册欢迎邮件"
	}
	if str(s, "smtpHost") == "" {
		return false, "未配置 SMTP 服务器"
	}
	from := pickStr(str(s, "smtpFrom") != "", str(s, "smtpFrom"), str(s, "smtpUser"))
	if from == "" {
		return false, "未配置发件邮箱"
	}
	name := siteNameOf()
	err := smtpSend(smtpConfig{
		Host: str(s, "smtpHost"), Port: int(numOf(s, "smtpPort")),
		Secure: s["smtpSecure"] != false,
		User:   str(s, "smtpUser"), Pass: str(s, "smtpPass"),
		From: from, To: email,
		Subject: name + " 注册成功——你的账号信息",
		Text: "你好 " + username + "，欢迎注册 " + name + "！\n\n" +
			"你的账号信息如下：\n用户名：" + username + "\n登录密码：" + password + "\n注册邮箱：" + email + "\n" +
			"注册时间：" + time.Now().Format("2006/1/2 15:04:05") + "\n\n" +
			"登录方式：打开站点首页，点击右上角「登录」即可使用。\n" +
			"安全提醒：邮件里包含你的登录密码，请勿转发或泄露；登录后建议尽快修改密码。\n\n—— " + name,
	})
	if err != nil {
		return false, err.Error()
	}
	return true, ""
}
