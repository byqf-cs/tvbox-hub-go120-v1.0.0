package main

import "testing"

func TestJudgeSourceURL(t *testing.T) {
	allow := map[string]bool{"json": true, "txt": true, "m3u": true, "m3u8": true}
	cases := []struct {
		url  string
		ok   bool
		need bool
	}{
		{"https://raw.githubusercontent.com/TVboxorg/TVbox/main/dist/list.json", true, false},
		{"http://example.com/tv.txt", true, false},
		{"http://example.com/live.m3u", true, false},
		{"http://example.com/live.m3u8?token=1", true, false},
		{"http://example.com/api.php/provide/vod/", false, true},
		{"http://example.com/api.php/provide/vod/at/json/", false, true},
		{"https://github.com/features/copilot", false, false},
		{"https://github.com/TVboxorg/TVbox", false, false},
		{"https://github.com/TVboxorg/TVbox/blob/main/dist/list.json", true, false},
		{"https://example.com/style.css", false, false},
		{"https://example.com/a.png", false, false},
		{"https://example.com/pkg.zip", false, false},
		{"https://example.com/app.apk", false, false},
		{"https://zhuanlan.zhihu.com/p/123", false, false},
		{"not-a-url", false, false},
	}
	for _, c := range cases {
		v := judgeSourceURL(c.url, allow)
		if v.OK != c.ok || v.Need != c.need {
			t.Errorf("%s => ok=%v need=%v (want ok=%v need=%v) kind=%s reason=%s",
				c.url, v.OK, v.Need, c.ok, c.need, v.Kind, v.Reason)
		}
	}
}

func TestExtRuleEmptyMeansDisabled(t *testing.T) {
	s := map[string]interface{}{"importAllowedExts": []interface{}{}}
	_, disabled := importExtRule(s)
	if !disabled {
		t.Fatal("空白名单应当视为不启用格式过滤")
	}
	s2 := map[string]interface{}{}
	allow, disabled := importExtRule(s2)
	if disabled || !allow["json"] || !allow["m3u8"] {
		t.Fatal("未设置时应使用内置默认白名单")
	}
}

func TestClassifyByContent(t *testing.T) {
	if k, _ := classifyByContent("application/json", []byte(`{"sites":[]}`)); k != "json" {
		t.Errorf("json 识别失败：%s", k)
	}
	if k, _ := classifyByContent("audio/x-mpegurl", []byte("#EXTM3U\n#EXTINF:-1,频道")); k != "m3u" {
		t.Errorf("m3u 识别失败：%s", k)
	}
	if k, _ := classifyByContent("text/html; charset=utf-8", []byte("<!DOCTYPE html><html>")); k != "html" {
		t.Errorf("html 识别失败：%s", k)
	}
	if k, _ := classifyByContent("image/png", []byte{0x89, 0x50, 0x4e, 0x47}); k != "image" {
		t.Errorf("image 识别失败：%s", k)
	}
	if k, _ := classifyByContent("text/plain", []byte("频道1,#genre#\nCCTV1,http://a/b")); k != "txt" {
		t.Errorf("txt 识别失败：%s", k)
	}
}
