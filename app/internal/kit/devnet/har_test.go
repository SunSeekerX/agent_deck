//go:build !mygo_noinspector

package devnet

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExportHAR_RedactedAndIncludeSensitive(t *testing.T) {
	entries := []Entry{
		{
			ID:              1,
			Seq:             1,
			Source:          SourceGateway,
			Method:          http.MethodPost,
			URL:             "https://api.example.com/v1/messages?api_key=sk-query-secret-1234&model=claude",
			Protocol:        "HTTP/2.0",
			RemoteAddr:      "104.18.1.2:443",
			StatusCode:      200,
			StatusText:      "200 OK",
			StartedAt:       time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
			ReqContentType:  "application/json",
			RespContentType: "application/json",
			ReqBytes:        64,
			RespBytes:       48,
			ReqBody:         `{"model":"claude","api_key":"sk-body-secret-9999"}`,
			RespBody:        `{"ok":true,"access_token":"tok-resp-secret-8888"}`,
			ReqHeaders: http.Header{
				"Authorization": []string{"Bearer sk-header-secret-7777"},
				"Content-Type":  []string{"application/json"},
			},
			RespHeaders: http.Header{
				"Content-Type": []string{"application/json"},
				"Set-Cookie":   []string{"sid=cookie-secret-5555; HttpOnly; Path=/"},
			},
			Timing: Timing{
				DNSMs:      5,
				TCPMs:      10,
				TLSMs:      15,
				TTFBMs:     80,
				DownloadMs: 20,
				TotalMs:    100,
			},
		},
	}

	// 1. 默认脱敏导出（includeSensitive=false）
	redactedBytes, err := ExportHAR(entries, false)
	if err != nil {
		t.Fatalf("ExportHAR(includeSensitive=false) failed: %v", err)
	}
	redactedStr := string(redactedBytes)
	for _, secret := range []string{"sk-query-secret-1234", "sk-body-secret-9999", "tok-resp-secret-8888", "sk-header-secret-7777", "cookie-secret-5555"} {
		if strings.Contains(redactedStr, secret) {
			t.Fatalf("redacted HAR leaked sensitive value %q:\n%s", secret, redactedStr)
		}
	}

	var parsed struct {
		Log struct {
			Version string `json:"version"`
			Creator struct {
				Name string `json:"name"`
			} `json:"creator"`
			Entries []struct {
				Time    float64 `json:"time"`
				Request struct {
					Method   string `json:"method"`
					URL      string `json:"url"`
					PostData *struct {
						Text string `json:"text"`
					} `json:"postData"`
				} `json:"request"`
				Response struct {
					Status  int `json:"status"`
					Content struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"response"`
				Timings struct {
					DNS     float64 `json:"dns"`
					Connect float64 `json:"connect"`
					SSL     float64 `json:"ssl"`
					Wait    float64 `json:"wait"`
					Receive float64 `json:"receive"`
				} `json:"timings"`
			} `json:"entries"`
		} `json:"log"`
	}
	if err := json.Unmarshal(redactedBytes, &parsed); err != nil {
		t.Fatalf("ExportHAR produced invalid JSON: %v", err)
	}
	if parsed.Log.Version != "1.2" || parsed.Log.Creator.Name != "AgentDeck" {
		t.Fatalf("unexpected HAR header: version=%q creator=%q", parsed.Log.Version, parsed.Log.Creator.Name)
	}
	if len(parsed.Log.Entries) != 1 {
		t.Fatalf("expected 1 HAR entry, got %d", len(parsed.Log.Entries))
	}
	ent := parsed.Log.Entries[0]
	if ent.Request.Method != http.MethodPost || ent.Response.Status != 200 || ent.Time != 100 {
		t.Fatalf("unexpected HAR entry fields: %+v", ent)
	}
	if ent.Timings.DNS != 5 || ent.Timings.Connect != 10 || ent.Timings.SSL != 15 || ent.Timings.Wait != 50 || ent.Timings.Receive != 20 {
		t.Fatalf("unexpected HAR timings: %+v", ent.Timings)
	}

	// 2. 明文导出（includeSensitive=true）
	plainBytes, err := ExportHAR(entries, true)
	if err != nil {
		t.Fatalf("ExportHAR(includeSensitive=true) failed: %v", err)
	}
	plainStr := string(plainBytes)
	for _, secret := range []string{"sk-query-secret-1234", "sk-body-secret-9999", "sk-header-secret-7777"} {
		if !strings.Contains(plainStr, secret) {
			t.Fatalf("expected plain HAR to keep %q", secret)
		}
	}
}

func TestReplayModifiedCapturesEditedRequest(t *testing.T) {
	prevEnabled := IsEnabled()
	prevRecording := IsRecording()
	Enable(true)
	SetRecording(true)
	Clear()
	defer func() {
		Clear()
		Enable(prevEnabled)
		SetRecording(prevRecording)
	}()

	var (
		gotMethod string
		gotPath   string
		gotHeader string
		gotBody   string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotHeader = r.Header.Get("X-Custom-Replay")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"replayed":true}`))
	}))
	defer srv.Close()

	orig := Entry{
		ID:          10,
		Method:      http.MethodGet,
		URL:         srv.URL + "/original",
		ProxyPolicy: ProxyPolicyDirect,
	}
	hdr := ParseHeadersText("Content-Type: application/json\nX-Custom-Replay: edited-token\n")
	newID, err := ReplayModified(context.Background(), orig, ModifiedReplayRequest{
		Method:  http.MethodPut,
		URL:     srv.URL + "/edited",
		Headers: hdr,
		Body:    `{"hello":"edited"}`,
		HasBody: true,
	})
	if err != nil {
		t.Fatalf("ReplayModified failed: %v", err)
	}
	if newID == 0 {
		t.Fatal("expected non-zero captured entry ID from ReplayModified")
	}
	if gotMethod != http.MethodPut || gotPath != "/edited" || gotHeader != "edited-token" || gotBody != `{"hello":"edited"}` {
		t.Fatalf("server received unexpected modified request: method=%q path=%q header=%q body=%q", gotMethod, gotPath, gotHeader, gotBody)
	}

	captured, ok := Get(newID)
	if !ok {
		t.Fatalf("expected ReplayModified entry %d to be present in devnet store", newID)
	}
	if captured.Source != SourceReplay || captured.StatusCode != http.StatusCreated || !strings.Contains(captured.RespBody, `"replayed":true`) {
		t.Fatalf("unexpected captured replay entry: %+v", captured)
	}
}

func TestFormatAndParseHeadersText(t *testing.T) {
	in := http.Header{
		"Content-Type":  []string{"application/json"},
		"X-Trace":       []string{"a", "b"},
		"Host":          []string{"ignored.local"},
		"Content-Length": []string{"12"},
	}
	txt := FormatHeadersText(in, true)
	if strings.Contains(txt, "Host:") || strings.Contains(txt, "Content-Length:") {
		t.Fatalf("hop-by-hop headers should be omitted: %q", txt)
	}
	parsed := ParseHeadersText(txt)
	if parsed.Get("Content-Type") != "application/json" || len(parsed["X-Trace"]) != 2 {
		t.Fatalf("ParseHeadersText mismatch: %+v", parsed)
	}
}
