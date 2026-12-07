package registry

import "testing"

func TestValidateExternalURLAllowsAmpersandQueryParams(t *testing.T) {
	t.Parallel()
	// 回归 #23：合法的含 & 多查询参数 HTTPS/HTTP 链接必须允许打开
	validURLs := []string{
		"https://grafana.prod.internal:3000/d/gpu?orgId=1&from=now-6h&to=now#panel-2",
		"http://127.0.0.1:8000/v1/logs?tail=200&follow=true",
		"ms-windows-store://pdp/?productid=9N0DX20HK701&mode=mini",
	}
	for _, u := range validURLs {
		got, err := validateExternalURL(u)
		if err != nil || got != u {
			t.Fatalf("expected valid external URL %q accepted (#23), got %q err=%v", u, got, err)
		}
	}

	invalidURLs := []string{
		"javascript:alert(1)",
		"file:///C:/Windows/System32/calc.exe",
		"https://example.com/a\r\nb",
		`https://example.com/"quoted"`,
	}
	for _, u := range invalidURLs {
		if _, err := validateExternalURL(u); err == nil {
			t.Fatalf("expected unsafe URL %q to be rejected", u)
		}
	}
}
