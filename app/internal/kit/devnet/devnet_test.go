//go:build !mygo_noinspector

package devnet

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCaptureFullLifecycleMaskingAndFormatting(t *testing.T) {
	Clear()
	Enable(true)
	SetRecording(true)
	t.Cleanup(func() {
		Clear()
		Enable(false)
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "sid=super_secret_cookie_value; Path=/; HttpOnly; SameSite=Lax")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true,"model":"gpt-5","max_tokens":4096,"refresh_token":"rt_live_987654321"}`))
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: WrapTransport(SourceGateway, srv.Client().Transport),
	}
	req, err := http.NewRequest(
		http.MethodPost,
		srv.URL+"/v1/chat/completions?api_key=AIzaSySecretQueryKey99&model=gpt-5",
		strings.NewReader(`{"stream":false,"api_key":"sk-body-secret-1111","max_tokens":1024}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer sk-1234567890abcdef")
	req.Header.Set("X-Api-Key", "ant-secret-key-9999")
	req.Header.Set("Cookie", "sid=abc; preference=darkmode")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	snap := Snapshot()
	if len(snap) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(snap))
	}
	e := snap[0]
	if e.Pending || !e.ReqBodyComplete {
		t.Fatalf("expected completed entry with complete request body, got pending=%v reqComplete=%v", e.Pending, e.ReqBodyComplete)
	}
	if e.Source != SourceGateway || e.StatusCode != http.StatusCreated || e.Method != http.MethodPost {
		t.Fatalf("unexpected entry metadata: %+v", e)
	}

	// #2 Cookie / Set-Cookie 严禁保留会话值
	maskedCookie := MaskHeaderValue("Cookie", "sid=abc; preference=darkmode")
	if strings.Contains(maskedCookie, "abc") || strings.Contains(maskedCookie, "darkmode") || maskedCookie != "sid=***; preference=***" {
		t.Fatalf("Cookie masking leaked value: %q", maskedCookie)
	}
	maskedSetCookie := MaskHeaderValue("Set-Cookie", "sid=super_secret_cookie_value; Path=/; HttpOnly; SameSite=Lax")
	if strings.Contains(maskedSetCookie, "super_secret_cookie_value") || !strings.Contains(maskedSetCookie, "sid=***") || !strings.Contains(maskedSetCookie, "HttpOnly") {
		t.Fatalf("Set-Cookie masking unexpected: %q", maskedSetCookie)
	}
	// 非白名单带空格值不得保留第一段
	if got := MaskHeaderValue("X-Custom-Token", "sid=abc extra_token_value"); got != "***" {
		t.Fatalf("non-auth sensitive header with spaces should fully mask, got %q", got)
	}

	// #3 验证 cURL 与 AI Markdown 默认脱敏：URL、Header、Request/Response Body 均不得泄漏凭据
	curlMasked := FormatCurl(e, false)
	for _, secret := range []string{"sk-1234567890abcdef", "ant-secret-key-9999", "AIzaSySecretQueryKey99", "sk-body-secret-1111", "sid=abc", "darkmode"} {
		if strings.Contains(curlMasked, secret) {
			t.Fatalf("masked curl leaked %q:\n%s", secret, curlMasked)
		}
	}
	if !strings.Contains(curlMasked, "Bearer sk-1***cdef") || !strings.Contains(curlMasked, "model=gpt-5") {
		t.Fatalf("masked curl missing expected safe fields:\n%s", curlMasked)
	}

	aiMD := FormatForAI(e, false)
	for _, secret := range []string{"super_secret_cookie_value", "sk-1234567890abcdef", "AIzaSySecretQueryKey99", "sk-body-secret-1111", "rt_live_987654321", "sid=abc", "darkmode"} {
		if strings.Contains(aiMD, secret) {
			t.Fatalf("AI markdown leaked %q:\n%s", secret, aiMD)
		}
	}
	if !strings.Contains(aiMD, `"model": "gpt-5"`) || !strings.Contains(aiMD, `"max_tokens": 4096`) {
		t.Fatalf("AI markdown should preserve non-sensitive JSON fields:\n%s", aiMD)
	}

	// 截断后的残缺 JSON 正文同样必须兜底脱敏
	truncBody := `{"refresh_token":"rt_truncated_secret_777","client_secret":"cs_999","max_tokens":2048,"partial":`
	sanTrunc := SanitizeBody(truncBody, "application/json", false)
	if strings.Contains(sanTrunc, "rt_truncated_secret_777") || strings.Contains(sanTrunc, "cs_999") {
		t.Fatalf("truncated JSON fallback sanitization leaked secrets: %s", sanTrunc)
	}
	if !strings.Contains(sanTrunc, `"max_tokens":2048`) {
		t.Fatalf("truncated JSON fallback unexpectedly altered max_tokens: %s", sanTrunc)
	}
}

func TestCaptureMetadataOnlyAndTruncationAndRejectReplay(t *testing.T) {
	Clear()
	Enable(true)
	SetRecording(true)
	t.Cleanup(func() {
		Clear()
		Enable(false)
	})

	bigPayload := strings.Repeat("A", DefaultMaxBodyBytes+8192)
	var uploadHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/speed_upload" {
			uploadHits.Add(1)
			_, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(bigPayload))
	}))
	defer srv.Close()

	// 1. MetadataOnly（测速上传模式）绝不缓存 Body 且 #5 拒绝重放
	speedClient := &http.Client{
		Transport: WrapTransport(SourceSpeedTest, srv.Client().Transport, CaptureOptions{MetadataOnly: true}),
	}
	upReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/speed_upload", strings.NewReader("0123456789abcdef01234567"))
	r1, err := speedClient.Do(upReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(r1.Body)
	_ = r1.Body.Close()

	speedEntry := Snapshot()[0]
	if !speedEntry.MetadataOnly || speedEntry.ReqBody != "" || speedEntry.ReqBytes != 24 || speedEntry.ReqBodyComplete {
		t.Fatalf("speedtest upload MetadataOnly state unexpected: %+v", speedEntry)
	}
	if _, rerr := Replay(context.Background(), speedEntry); rerr == nil {
		t.Fatalf("expected Replay to reject MetadataOnly upload request with uncached body")
	}
	if uploadHits.Load() != 1 {
		t.Fatalf("rejected MetadataOnly replay must not send any HTTP request, hits=%d", uploadHits.Load())
	}

	// 2. 普通模式响应严格截断到 64KB 并标记 RespTruncated
	stdClient := &http.Client{
		Transport: WrapTransport(SourceHTTP, srv.Client().Transport),
	}
	r2, err := stdClient.Get(srv.URL + "/big")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(r2.Body)
	_ = r2.Body.Close()

	bigEntry := Snapshot()[0]
	if !bigEntry.RespTruncated || len(bigEntry.RespBody) != DefaultMaxBodyBytes || bigEntry.RespBytes != int64(len(bigPayload)) {
		t.Fatalf("64KB truncation failed: trunc=%v bodyLen=%d bytes=%d", bigEntry.RespTruncated, len(bigEntry.RespBody), bigEntry.RespBytes)
	}
}

// #4 响应传输中断必须记录错误并计入 IsError 与异常统计
func TestCaptureTruncatedResponseBodyRecordsError(t *testing.T) {
	Clear()
	Enable(true)
	SetRecording(true)
	t.Cleanup(func() {
		Clear()
		Enable(false)
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("response writer does not support hijack")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 100\r\n\r\nhello")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	defer srv.Close()

	cli := &http.Client{Transport: WrapTransport(SourceHTTP, srv.Client().Transport)}
	resp, err := cli.Get(srv.URL + "/cut")
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr == nil {
		t.Fatalf("expected unexpected EOF from truncated response")
	}

	snap := Snapshot()
	if len(snap) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(snap))
	}
	e := snap[0]
	if e.StatusCode != 200 || e.Error == "" || !e.IsError() || e.Pending {
		t.Fatalf("truncated response must record 200 with error and IsError=true, got %+v", e)
	}
	if st := StatsSummary(); st.Errors != 1 {
		t.Fatalf("expected Errors=1 in stats, got %+v", st)
	}
}

// #6 HTTP/2 提前返回响应头后，继续上传的请求正文必须持续回写完整，且支持完整重放
func TestCaptureHTTP2EarlyResponseHeadersTracksFullUpload(t *testing.T) {
	Clear()
	Enable(true)
	SetRecording(true)
	t.Cleanup(func() {
		Clear()
		Enable(false)
	})

	var receivedMu sync.Mutex
	var receivedBodies []string

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 6)
		if _, err := io.ReadFull(r.Body, buf); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// 收到 prefix 后立刻刷出 200 响应头，迫使客户端 RoundTrip 在正文上传完成前返回
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		rest, _ := io.ReadAll(r.Body)
		full := string(buf) + string(rest)
		receivedMu.Lock()
		receivedBodies = append(receivedBodies, full)
		receivedMu.Unlock()
		_, _ = w.Write([]byte("echo:" + full))
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	baseTr := srv.Client().Transport.(*http.Transport).Clone()
	baseTr.ForceAttemptHTTP2 = true
	baseTr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	cli := &http.Client{Transport: WrapTransport(SourceGateway, baseTr)}

	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("prefix"))
	}()

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/h2_stream", pr)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.ProtoMajor != 2 {
		t.Fatalf("expected HTTP/2, got %s", resp.Proto)
	}

	// 在 RoundTrip 返回后、suffix 写入前，请求正文尚未完整，此时重放必须被拒绝
	mid := Snapshot()[0]
	if mid.ReqBodyComplete {
		t.Fatalf("request body should not be marked complete before suffix/EOF")
	}
	if _, rerr := Replay(context.Background(), mid); rerr == nil {
		t.Fatalf("expected Replay to reject incomplete streaming request body")
	}

	// 继续写入剩余正文并关闭上传流
	_, _ = pw.Write([]byte("suffix"))
	_ = pw.Close()

	respBytes, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(respBytes) != "echo:prefixsuffix" {
		t.Fatalf("unexpected server echo: %q", string(respBytes))
	}

	final := Snapshot()[0]
	if final.ReqBody != "prefixsuffix" || final.ReqBytes != 12 || !final.ReqBodyComplete || final.ReqTruncated {
		t.Fatalf("HTTP/2 delayed request body not captured completely: %+v", final)
	}
}

// #7 重放必须保留原请求显式选择的代理路径（自定义代理 / 强制直连）
func TestReplayPreservesCustomProxyAndDirectPolicy(t *testing.T) {
	Clear()
	Enable(true)
	SetRecording(true)
	t.Cleanup(func() {
		Clear()
		Enable(false)
	})

	var directHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("target_ok"))
	}))
	defer target.Close()

	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("X-Via-Proxy", "1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied_ok"))
	}))
	defer proxySrv.Close()

	// 场景 A：原请求显式指定自定义 HTTP 代理，重放时即使无环境代理也必须走该自定义代理
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("NO_PROXY", "")
	customTr := &http.Transport{}
	customClient := &http.Client{
		Transport: WrapTransport(SourceNetCheck, customTr, CaptureOptions{
			ProxyPolicy: ProxyPolicyCustom,
			ProxyURL:    proxySrv.URL,
		}),
	}
	// 用带代理的 transport 发起原请求
	customTr.Proxy = http.ProxyURL(mustParseURL(t, proxySrv.URL))
	resp1, err := customClient.Get("http://example.invalid/proxy_check")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if proxyHits.Load() != 1 {
		t.Fatalf("expected original request through proxy, hits=%d", proxyHits.Load())
	}

	origCustom := Snapshot()[0]
	replayedID, err := Replay(context.Background(), origCustom)
	if err != nil {
		t.Fatalf("custom proxy replay failed: %v", err)
	}
	if proxyHits.Load() != 2 {
		t.Fatalf("expected replay to reuse custom proxy, proxyHits=%d", proxyHits.Load())
	}
	replayedCustom, ok := Get(replayedID)
	if !ok || replayedCustom.ProxyPolicy != ProxyPolicyCustom || replayedCustom.ProxyURL != proxySrv.URL {
		t.Fatalf("replayed entry lost proxy route metadata: %+v", replayedCustom)
	}

	// 场景 B：即使设置了 HTTP_PROXY 指向代理，原请求为 ProxyPolicyDirect，重放必须强制直连不经过代理
	t.Setenv("HTTP_PROXY", proxySrv.URL)
	t.Setenv("http_proxy", proxySrv.URL)
	directTr := &http.Transport{Proxy: nil}
	directClient := &http.Client{
		Transport: WrapTransport(SourceNetCheck, directTr, CaptureOptions{
			ProxyPolicy: ProxyPolicyDirect,
		}),
	}
	resp2, err := directClient.Get(target.URL + "/direct_check")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()

	origDirect := Snapshot()[0]
	beforeProxyHits := proxyHits.Load()
	beforeDirectHits := directHits.Load()
	if _, err := Replay(context.Background(), origDirect); err != nil {
		t.Fatalf("direct policy replay failed: %v", err)
	}
	if proxyHits.Load() != beforeProxyHits {
		t.Fatalf("direct policy replay unexpectedly went through env proxy")
	}
	if directHits.Load() != beforeDirectHits+1 {
		t.Fatalf("direct policy replay did not hit target directly")
	}
}

// #8 WrapTransport 必须转发 CloseIdleConnections 到底层 Transport
type idleTrackingTransport struct {
	closed atomic.Int32
}

func (tr *idleTrackingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     make(http.Header),
		Body:       http.NoBody,
		Request:    req,
	}, nil
}

func (tr *idleTrackingTransport) CloseIdleConnections() {
	tr.closed.Add(1)
}

func TestWrapTransportForwardsCloseIdleConnections(t *testing.T) {
	base := &idleTrackingTransport{}
	cli := &http.Client{Transport: WrapTransport(SourceGateway, base)}
	cli.CloseIdleConnections()
	if base.closed.Load() != 1 {
		t.Fatalf("expected underlying CloseIdleConnections to be called once, got %d", base.closed.Load())
	}
}

// #10 同 URL 并发重放必须精确返回各自的新条目 ID，互不串号
func TestConcurrentReplaySameURLReturnsDistinctIDs(t *testing.T) {
	Clear()
	Enable(true)
	SetRecording(true)
	t.Cleanup(func() {
		Clear()
		Enable(false)
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		// 故意错峰，让先发的 A 晚于 B 完成，验证绝不按时间顺序串号
		if strings.Contains(string(body), `"A"`) {
			time.Sleep(60 * time.Millisecond)
		} else {
			time.Sleep(10 * time.Millisecond)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"echo":%s}`, string(body))
	}))
	defer srv.Close()

	baseA := Entry{
		Method:          http.MethodPost,
		URL:             srv.URL + "/same_endpoint",
		ProxyPolicy:     ProxyPolicyDirect,
		ReqHeaders:      http.Header{"Content-Type": []string{"application/json"}},
		ReqBody:         `{"id":"A"}`,
		ReqBytes:        10,
		ReqHasBody:      true,
		ReqBodyComplete: true,
	}
	baseB := Entry{
		Method:          http.MethodPost,
		URL:             srv.URL + "/same_endpoint",
		ProxyPolicy:     ProxyPolicyDirect,
		ReqHeaders:      http.Header{"Content-Type": []string{"application/json"}},
		ReqBody:         `{"id":"B"}`,
		ReqBytes:        10,
		ReqHasBody:      true,
		ReqBodyComplete: true,
	}

	var (
		wg         sync.WaitGroup
		idA, idB   uint64
		errA, errB error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		idA, errA = Replay(context.Background(), baseA)
	}()
	go func() {
		defer wg.Done()
		idB, errB = Replay(context.Background(), baseB)
	}()
	wg.Wait()

	if errA != nil || errB != nil {
		t.Fatalf("concurrent replays failed: errA=%v errB=%v", errA, errB)
	}
	if idA == 0 || idB == 0 || idA == idB {
		t.Fatalf("expected distinct non-zero IDs for concurrent same-URL replays, got idA=%d idB=%d", idA, idB)
	}
	entryA, okA := Get(idA)
	entryB, okB := Get(idB)
	if !okA || !okB {
		t.Fatalf("replayed entries missing: okA=%v okB=%v", okA, okB)
	}
	if entryA.ReqBody != `{"id":"A"}` || entryB.ReqBody != `{"id":"B"}` {
		t.Fatalf("concurrent replay IDs mismatched bodies: A=%q B=%q", entryA.ReqBody, entryB.ReqBody)
	}
}

// 复核 #1：camelCase 字段（accessToken/refreshToken/apiKey）与非字符串凭据（数字/数组/嵌套对象）全量脱敏
func TestSanitizeJSONCamelCaseAndNonStringSecrets(t *testing.T) {
	body := `{"accessToken":"at_camel_111","refreshToken":"rt_camel_222","apiKey":"ak_camel_333","sessionId":"sid_camel_444","password":123456789,"access_token":["SECRET_ARR_1","SECRET_ARR_2"],"accessTokens":["SECRET_PLURAL_1"],"credentials":{"pin":987654,"token":"nested_tok_555"},"maxTokens":4096,"prompt_tokens":128,"totalTokens":4224,"ok":true}`
	got := SanitizeBody(body, "application/json", false)
	for _, secret := range []string{
		"at_camel_111", "rt_camel_222", "ak_camel_333", "sid_camel_444",
		"123456789", "SECRET_ARR_1", "SECRET_ARR_2", "SECRET_PLURAL_1",
		"987654", "nested_tok_555",
	} {
		if strings.Contains(got, secret) {
			t.Fatalf("SanitizeBody leaked secret %q:\n%s", secret, got)
		}
	}
	for _, safe := range []string{`"maxTokens":4096`, `"prompt_tokens":128`, `"totalTokens":4224`, `"ok":true`} {
		if !strings.Contains(got, safe) {
			t.Fatalf("SanitizeBody unexpectedly altered safe field %q:\n%s", safe, got)
		}
	}
}

// 复核 #2：截断在凭据内部（无闭合引号/未闭合数组/截断数字）以及「完整首行 + 残缺第二行」NDJSON 均必须脱敏
func TestSanitizeTruncatedJSONAndPartialNDJSON(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		secrets []string
		keep    []string
	}{
		{
			name:    "truncated_inside_string_value",
			input:   `{"model":"gpt-5","refresh_token":"rt_truncated_without_end_quote`,
			secrets: []string{"rt_truncated_without_end_quote"},
			keep:    []string{`"model":"gpt-5"`},
		},
		{
			name:    "truncated_inside_array_and_number",
			input:   `{"ok":true,"password":123456789,"access_token":["SECRET_PARTIAL_ARR`,
			secrets: []string{"123456789", "SECRET_PARTIAL_ARR"},
			keep:    []string{`"ok":true`},
		},
		{
			name:    "ndjson_valid_first_line_and_truncated_second_line",
			input:   "{\"ok\":true,\"model\":\"gpt-5\"}\n{\"refreshToken\":\"rt_line2_unclosed_secret",
			secrets: []string{"rt_line2_unclosed_secret"},
			keep:    []string{`"model":"gpt-5"`},
		},
		{
			name:    "ndjson_multi_line_mixed",
			input:   "{\"event\":\"start\"}\n{\"accessToken\":\"at_line2_full\",\"password\":99887766}\n{\"apiKey\":\"ak_line3_trunc",
			secrets: []string{"at_line2_full", "99887766", "ak_line3_trunc"},
			keep:    []string{`"event":"start"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeBody(tc.input, "application/json", false)
			for _, secret := range tc.secrets {
				if strings.Contains(got, secret) {
					t.Fatalf("%s leaked %q in:\n%s", tc.name, secret, got)
				}
			}
			for _, k := range tc.keep {
				if !strings.Contains(got, k) {
					t.Fatalf("%s unexpectedly dropped safe text %q in:\n%s", tc.name, k, got)
				}
			}
		})
	}
}

// 复核 #3：Location/Referer/Link/Refresh 头、单段 TOKEN@host 用户信息及 JSON 内嵌 URL 全量脱敏
func TestSanitizeURLHeadersEmbeddedURLsAndTokenUserinfo(t *testing.T) {
	if got := SanitizeURL("https://TOKEN_ONLY_SECRET@host.example.com/v1/repo", false); strings.Contains(got, "TOKEN_ONLY_SECRET") || !strings.Contains(got, "https://***@host.example.com/v1/repo") {
		t.Fatalf("SanitizeURL failed to mask username-only token userinfo: %q", got)
	}
	if got := SanitizeURL("https://alice:pass_999@host.example.com/v1", false); strings.Contains(got, "alice") || strings.Contains(got, "pass_999") {
		t.Fatalf("SanitizeURL failed to mask user:pass userinfo: %q", got)
	}

	e := Entry{
		ID:          42,
		Source:      SourceGateway,
		Method:      http.MethodPost,
		URL:         "https://URL_TOKEN_1@api.example.com/v1/oauth?accessToken=q_tok_2&ok=1",
		StatusCode:  http.StatusFound,
		StatusText:  "302 Found",
		ProxyPolicy: ProxyPolicyCustom,
		ProxyURL:    "http://proxy_user_3:proxy_pass_4@127.0.0.1:7890",
		ReqHeaders: http.Header{
			"Content-Type": []string{"application/json"},
			"Referer":      []string{"https://REF_TOKEN_5@portal.example.com/login?api_key=ref_key_6"},
		},
		RespHeaders: http.Header{
			"Location": []string{"https://app.example.com/callback?access_token=loc_at_7&state=ok#id_token=loc_id_8"},
			"Link":     []string{`<https://api.example.com/items?api_key=link_key_9&page=2>; rel="next"`},
			"Refresh":  []string{"0; url=/oauth/done?refresh_token=refresh_rt_10"},
		},
		ReqContentType:  "application/json",
		ReqBody:         `{"next_url":"https://api.example.com/next?api_key=body_url_key_11","repo":"https://GIT_TOKEN_12@github.com/org/repo.git"}`,
		RespContentType: "application/json",
		RespBody:        `{"redirect":"https://app.example.com/cb?access_token=resp_url_tok_13","callback":"/cb?api_key=rel_cb_14"}`,
	}

	curlMasked := FormatCurl(e, false)
	for _, secret := range []string{"URL_TOKEN_1", "q_tok_2", "REF_TOKEN_5", "ref_key_6", "body_url_key_11", "GIT_TOKEN_12"} {
		if strings.Contains(curlMasked, secret) {
			t.Fatalf("FormatCurl leaked %q:\n%s", secret, curlMasked)
		}
	}

	aiMD := FormatForAI(e, false)
	for _, secret := range []string{
		"URL_TOKEN_1", "q_tok_2", "proxy_user_3", "proxy_pass_4",
		"REF_TOKEN_5", "ref_key_6", "loc_at_7", "loc_id_8",
		"link_key_9", "refresh_rt_10", "body_url_key_11", "GIT_TOKEN_12",
		"resp_url_tok_13", "rel_cb_14",
	} {
		if strings.Contains(aiMD, secret) {
			t.Fatalf("FormatForAI leaked %q:\n%s", secret, aiMD)
		}
	}
	if !strings.Contains(aiMD, "state=ok") || !strings.Contains(aiMD, "page=2") {
		t.Fatalf("FormatForAI unexpectedly dropped safe query params:\n%s", aiMD)
	}
}

// 复核 #6：非 UTF-8 原始正文（如 ISO-8859-1 字节 0xE9）被转成预览文本后不得标记为 ReqBodyComplete，且必须拒绝重放
func TestCaptureNonUTF8BodyNotMarkedCompleteAndRejectsReplay(t *testing.T) {
	Clear()
	Enable(true)
	SetRecording(true)
	t.Cleanup(func() {
		Clear()
		Enable(false)
	})

	latin1Payload := []byte{'c', 'a', 'f', 0xe9} // ISO-8859-1 "café"
	var hits atomic.Int32
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: WrapTransport(SourceGateway, srv.Client().Transport, CaptureOptions{ProxyPolicy: ProxyPolicyDirect}),
	}
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/latin1", bytes.NewReader(latin1Payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "text/plain; charset=iso-8859-1")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if !bytes.Equal(gotBody, latin1Payload) {
		t.Fatalf("original request body altered on wire: got %x want %x", gotBody, latin1Payload)
	}
	snap := Snapshot()
	if len(snap) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(snap))
	}
	e := snap[0]
	if e.ReqBodyComplete {
		t.Fatalf("non-UTF-8 altered body must NOT be marked ReqBodyComplete=true (ReqBody=%q)", e.ReqBody)
	}
	if _, rerr := Replay(context.Background(), e); rerr == nil {
		t.Fatalf("expected Replay to reject non-UTF-8 altered body, but it succeeded")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected rejected Replay not to hit server again, got hits=%d", hits.Load())
	}
}

// 复核 #7：重放时若响应体传输中途断开，Replay() 必须返回非空读取错误而非静默成功
func TestReplayReturnsTruncatedResponseReadError(t *testing.T) {
	Clear()
	Enable(true)
	SetRecording(true)
	t.Cleanup(func() {
		Clear()
		Enable(false)
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("short"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}))
	defer srv.Close()

	orig := Entry{
		Method:      http.MethodGet,
		URL:         srv.URL + "/broken-stream",
		ProxyPolicy: ProxyPolicyDirect,
	}
	newID, err := Replay(context.Background(), orig)
	if err == nil {
		t.Fatalf("expected Replay to propagate truncated response body read error, got nil (newID=%d)", newID)
	}
	if newID == 0 {
		t.Fatalf("expected captured entry ID even when response body breaks mid-stream")
	}
	rec, ok := Get(newID)
	if !ok {
		t.Fatalf("replayed entry %d missing from store", newID)
	}
	if rec.Error == "" || !rec.IsError() {
		t.Fatalf("expected replayed broken entry recorded as error, got status=%d err=%q isErr=%v", rec.StatusCode, rec.Error, rec.IsError())
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestAtomicStatsEvictionVersionAndPanelCache(t *testing.T) {
	// 1. Standalone small store eviction and atomic counter consistency
	s := newStore(5)
	id1 := s.add(Entry{Source: SourceGateway, Method: http.MethodGet, URL: "https://a.example/1", Pending: true})
	id2 := s.add(Entry{Source: SourceGateway, Method: http.MethodPost, URL: "https://a.example/2", Pending: true})
	st := s.stats()
	if st.Total != 2 || st.Pending != 2 || st.Errors != 0 {
		t.Fatalf("unexpected initial stats: %+v", st)
	}
	s.update(id1, func(e *Entry) {
		e.Pending = false
		e.StatusCode = 500
	})
	s.update(id2, func(e *Entry) {
		e.Pending = false
		e.StatusCode = 200
	})
	st = s.stats()
	if st.Total != 2 || st.Pending != 0 || st.Errors != 1 {
		t.Fatalf("unexpected post-update stats: %+v", st)
	}
	// Fill past maxEntries=5 to trigger eviction of id1 (which was an error)
	for i := 0; i < 4; i++ {
		s.add(Entry{Source: SourceHTTP, Method: http.MethodGet, URL: fmt.Sprintf("https://a.example/%d", i+3), StatusCode: 200})
	}
	st = s.stats()
	if st.Total != 5 || st.Pending != 0 || st.Errors != 0 {
		t.Fatalf("expected evicted error decremented from atomic counters, got %+v", st)
	}
	s.clear()
	st = s.stats()
	if st.Total != 0 || st.Pending != 0 || st.Errors != 0 {
		t.Fatalf("expected zeroed counters after clear, got %+v", st)
	}

	// 2. Global Version() + PanelCache caching and invalidation
	Clear()
	t.Cleanup(Clear)
	v0 := Version()
	addedID := defaultStore.add(Entry{
		Source:          SourceGateway,
		Method:          http.MethodPost,
		URL:             "https://api.example.com/v1/test?api_key=secret12345",
		StatusCode:      200,
		RespContentType: "application/json",
		RespBody:        `{"ok":true,"token":"tok_secret_999"}`,
		Timing:          Timing{TotalMs: 42.5},
	})
	v1 := Version()
	if v1 <= v0 {
		t.Fatalf("expected Version() to advance on add: v0=%d v1=%d", v0, v1)
	}

	var cache PanelCache
	view1 := cache.Sync("", false, false, 0)
	if view1.Total != 1 || len(view1.Rows) != 1 || view1.Selected == nil || view1.SelectedID != addedID {
		t.Fatalf("unexpected PanelView: %+v", view1)
	}
	if strings.Contains(view1.Rows[0].DisplayURL, "secret12345") {
		t.Fatalf("PanelCache DisplayURL leaked secret: %q", view1.Rows[0].DisplayURL)
	}
	// Repeat Sync with identical parameters should reuse cached rows slice.
	view2 := cache.Sync("", false, false, addedID)
	if len(view2.Rows) != 1 || &view2.Rows[0] != &view1.Rows[0] {
		t.Fatalf("expected unchanged Sync to reuse cached PanelRow slice")
	}
	// Reveal toggle invalidates list cache and exposes secret URL.
	viewReveal := cache.Sync("", false, true, addedID)
	if !strings.Contains(viewReveal.Rows[0].DisplayURL, "secret12345") {
		t.Fatalf("expected revealed DisplayURL to contain original query, got %q", viewReveal.Rows[0].DisplayURL)
	}
	// DetailText caches masked/revealed output and refreshes on version bump.
	dMasked := cache.DetailText(*view1.Selected, 2, false, "<empty>")
	if strings.Contains(dMasked, "tok_secret_999") {
		t.Fatalf("masked DetailText leaked secret: %s", dMasked)
	}
	dRevealed := cache.DetailText(*view1.Selected, 2, true, "<empty>")
	if !strings.Contains(dRevealed, "tok_secret_999") {
		t.Fatalf("revealed DetailText missing expected token: %s", dRevealed)
	}
	cache.Reset()
}
