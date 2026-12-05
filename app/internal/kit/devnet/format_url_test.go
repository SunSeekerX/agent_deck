//go:build !mygo_noinspector

package devnet

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSanitizeURLsWithIPv6AndPathDelimiters(t *testing.T) {
	for _, raw := range []string{
		"http://[::1]:8080/callback?access_token=URL_SECRET&state=ok",
		"https://[2001:db8::1]/a(b)/callback?api_key=URL_SECRET&state=ok",
		"https://example.invalid/a(b(c))/callback?api_key=URL_SECRET&state=ok",
		"https://example.invalid/owner's/callback?api_key=URL_SECRET&state=ok",
	} {
		t.Run(raw, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"redirect": raw})
			if err != nil {
				t.Fatal(err)
			}
			e := Entry{
				Method: "POST", URL: raw,
				ReqHeaders:  http.Header{"Referer": []string{raw}},
				RespHeaders: http.Header{"Location": []string{raw}},
				ReqBody:     string(body), ReqContentType: "application/json",
				RespBody: string(body), RespContentType: "application/json",
			}
			outputs := []string{
				MaskHeaderValue("Location", raw),
				MaskHeaderValue("Referer", raw),
				MaskHeaderValue("X-Debug-URL", raw),
				SanitizeBody(string(body), "application/json", false),
				FormatForAI(e, false), FormatCurl(e, false),
			}
			for _, output := range outputs {
				if strings.Contains(output, "URL_SECRET") || !strings.Contains(output, "state=ok") {
					t.Fatalf("credential leaked or safe query lost: %s", output)
				}
			}
			if got := SanitizeBody(string(body), "application/json", true); got != string(body) {
				t.Fatalf("reveal mode changed original body: %q", got)
			}
		})
	}
}

func TestSanitizeEmbeddedURLsPreservesProseDelimiters(t *testing.T) {
	cases := []struct{ input, want string }{
		{"See (https://example.invalid/a(b)?token=SECRET).", "See (https://example.invalid/a(b)?token=***)."},
		{"See [http://[::1]:8080/cb?token=SECRET]; done.", "See [http://[::1]:8080/cb?token=***]; done."},
		{"See https://example.invalid/a(b) and http://[::1].", "See https://example.invalid/a(b) and http://[::1]."},
	}
	for _, tc := range cases {
		if got := SanitizeBody(tc.input, "text/plain", false); got != tc.want {
			t.Fatalf("input=%q\ngot =%q\nwant=%q", tc.input, got, tc.want)
		}
	}
}
