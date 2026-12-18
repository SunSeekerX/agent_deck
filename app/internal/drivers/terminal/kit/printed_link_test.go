package termkit

import (
	"strings"
	"testing"
)

func TestPrintedURLAt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ prefix, text, suffix, target string }{
		{"地址（", "api.example.com", "），请打开", "https://api.example.com"},
		{"HOST=", "EXAMPLE.COM:8443/a?q=1&lang=en#here", ".", "https://EXAMPLE.COM:8443/a?q=1&lang=en#here"},
		{"see ", "my-pages.github.io", "!", "https://my-pages.github.io"},
		{"[site](", "www.example.co.uk/foo_(x)", ").", "https://www.example.co.uk/foo_(x)"},
		{"地址：", "localhost:5173/page?mode=dev", "。", "http://localhost:5173/page?mode=dev"},
		{"", "server.local:80", "", "http://server.local:80"},
		{"", "192.168.0.1", ",", "http://192.168.0.1"},
		{"", "127.0.0.1:443/", "", "https://127.0.0.1:443/"},
		{"(", "[::1]:8080/test", ")", "http://[::1]:8080/test"},
		{"", "https://localhost:3000/x%20y", "的说明", "https://localhost:3000/x%20y"},
		{"见", "HTTPS://Example.COM", "。", "HTTPS://Example.COM"},
		{"URL:", "https://example.com/path", "", "https://example.com/path"},
		{"", "https://example.com/文档?q=终端", "。", "https://example.com/文档?q=终端"},
		{"", "localhost/status", "", "http://localhost/status"},
		{"", "mailto:user@example.org", "", "mailto:user@example.org"},
		{"", "https://example.md", "", "https://example.md"},
		{"", "\u0430pple.com", "", "https://\u0430pple.com"},
		{"", "https://\u0430pple.com/login", "", "https://\u0430pple.com/login"},
		{"", "例子.中国", "。", "https://例子.中国"},
	} {
		text := []rune(tc.prefix + tc.text + tc.suffix)
		cols := make([]int, len(text))
		x, start, end := 0, 0, 0
		for i, r := range text {
			if i == len([]rune(tc.prefix)) {
				start = x
			}
			cols[i] = x
			x++
			if r >= 0x2e80 {
				x++
			}
			if i+1 == len([]rune(tc.prefix+tc.text)) {
				end = x
			}
		}
		for col := -1; col <= x; col++ {
			got, left, right := PrintedURLAt(text, cols, col)
			if col < start || col >= end {
				if got != "" {
					t.Errorf("%q at %d unexpectedly opens %q", string(text), col, got)
				}
			} else if got != tc.target || left != start || right != end {
				t.Errorf("%q at %d: got %q [%d,%d), want %q [%d,%d)", string(text), col, got, left, right, tc.target, start, end)
				break
			}
		}
	}
}

func TestPrintedURLIgnoresPathsAndInvalidHosts(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"README.md", "server.py:42", "file.sh", "src/app.go:12:9", "main.rs:42:7", "package.json", "module.test.js", "file.zip", "notes.txt", "main.cpp",
		"./example.com", "/dir/www.example.com", "C:\\work\\example.com", "\\\\example.com\\share", "//example.com/share", "file.go:12:3",
		"user@example.com", "user:pass@example.com", "javascript://example.com", "data:text/html,example.com",
		"2026.12.12", "v1.2.3", "127.0.0.999", "v1.0.0-beta.11", "12:34:56", "http://", "mailto:",
		"-bad.com", "bad-.com", "bad..com", "foo_bar.com", ".example.com", "example.com:0", "example.com:65536", "example.com:abc",
		"example.com:443:12", "example.com\\foo", strings.Repeat("a", 64) + ".com",
	} {
		text := []rune(raw)
		cols := make([]int, len(text))
		for i := range cols {
			cols[i] = i
		}
		for col := range cols {
			if got, _, _ := PrintedURLAt(text, cols, col); got != "" {
				t.Errorf("%q at %d became %q", raw, col, got)
				break
			}
		}
	}
}
