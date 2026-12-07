package main

import "testing"

// 基准值由 Node 生成：
//   crypto.scryptSync('admin123','abc123',64).toString('hex')
//   crypto.scryptSync('admin','0123456789abcdef0123456789abcdef',64).toString('hex')
// 只有逐字节一致，才能直接复用已有 data/auth.json 里的 hash。
func TestScryptMatchesNode(t *testing.T) {
	cases := []struct{ pass, salt, want string }{
		{"admin123", "abc123",
			"203d243c51eb373ca63bb97cf7e081ef253834e2b2c32bcaf16259226fa566494fe3a878eba5cd1c6ac892f96b9f348e2cbbcc97229053dd0e106653417f8a3f"},
		{"admin", "0123456789abcdef0123456789abcdef",
			"2f4eaa41a63aa8164348b9413cc0bfbc49f126730cf71f549b2025f893eb560b29d5a11e98b8493c9bd173e336206c3bf995d3a9c4043a664830d23b83f2be81"},
	}
	for _, c := range cases {
		if got := hashPass(c.pass, c.salt); got != c.want {
			t.Fatalf("hashPass(%q,%q)\n got=%s\nwant=%s", c.pass, c.salt, got, c.want)
		}
	}
}

func TestNormalizeURLInput(t *testing.T) {
	cases := map[string]string{
		"example.com/a.json":  "http://example.com/a.json",
		"http:/example.com/a": "http://example.com/a",
		"https://a.com/x":     "https://a.com/x",
		"  https://a.com/y  ": "https://a.com/y",
		"":                    "",
	}
	for in, want := range cases {
		if got := normalizeURLInput(in); got != want {
			t.Fatalf("normalizeURLInput(%q)=%q want %q", in, got, want)
		}
	}
}
