//go:build !mygo_noinspector

package devnet

import (
	"strings"
	"testing"
)

func TestSanitizeSSEMultilineEvents(t *testing.T) {
	for _, ending := range []string{"\n", "\r\n", "\r"} {
		t.Run(strings.ReplaceAll(strings.ReplaceAll(ending, "\r", "CR"), "\n", "LF"), func(t *testing.T) {
			input := strings.Join([]string{
				"\ufeff: keepalive", "id: 7", "event: auth", `data: {"access_token":`,
				"retry: 3000", `data: "SSE_SECRET",`, `data: "model":"demo"}`, "",
				"id: 8", `data: {"ok":true}`, "", "",
			}, ending)
			want := strings.Join([]string{
				"\ufeff: keepalive", "id: 7", "event: auth", `data: {"access_token":"***","model":"demo"}`,
				"retry: 3000", "", "id: 8", `data: {"ok":true}`, "", "",
			}, ending)
			if got := SanitizeBody(input, "text/event-stream; charset=utf-8", false); got != want {
				t.Fatalf("event framing or masking mismatch:\ngot =%q\nwant=%q", got, want)
			}
			if got := SanitizeBody(input, "text/event-stream", true); got != input {
				t.Fatalf("reveal mode changed the original stream")
			}
			e := Entry{URL: "https://example.invalid/events", Method: "POST", ReqBody: input, ReqContentType: "text/event-stream", RespBody: input, RespContentType: "text/event-stream"}
			for _, output := range []string{FormatForAI(e, false), FormatCurl(e, false)} {
				if strings.Contains(output, "SSE_SECRET") || !strings.Contains(output, "id: 8") {
					t.Fatalf("export leaked a credential or lost the next event: %s", output)
				}
			}
		})
	}
}

func TestSanitizeSSEPartialAndUnchangedEvents(t *testing.T) {
	for _, input := range []string{
		"data: {\"password\":\ndata: 123456789\ndata: }\n\n",
		"data\ndata: {\"access_token\":\ndata: [\"SSE_SECRET\"]}\n\n",
		"\ufeffdata: {\"refresh_token\":\ndata: \"SSE_SECRET",
		"data: {\"credentials\":\rdata: {\"value\":\"SSE_SECRET\"}}",
	} {
		got := SanitizeBody(input, "text/event-stream", false)
		if strings.Contains(got, "SSE_SECRET") || strings.Contains(got, "123456789") || !strings.Contains(got, "***") {
			t.Fatalf("multiline or partial event leaked credentials: %q", got)
		}
		if !strings.HasSuffix(input, "\n\n") && strings.HasSuffix(got, "\n\n") {
			t.Fatalf("partial event gained a dispatch boundary: %q", got)
		}
	}
	for _, input := range []string{
		"data: {\n: note\ndata: \"model\":\"demo\"\ndata: }\n\n",
		"data: [DONE]\n\n",
		"data: data: literal text\ndata\n\n",
		"id: 10\rretry: 2000\r: ping\r\r",
	} {
		if got := SanitizeBody(input, "text/event-stream", false); got != input {
			t.Fatalf("safe event changed:\ngot =%q\nwant=%q", got, input)
		}
	}
}
