package gateway

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
)

func TestPassthroughSSEBoundedBufferOversizedLineAndRecovery(t *testing.T) {
	t.Parallel()

	// 构造含 2 MiB 超长无换行 SSE 单行 + 后续正常 Anthropic usage SSE 事件的流。
	oversizedPayload := strings.Repeat("X", 2*1024*1024)
	sseStream := "event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"" + oversizedPayload + "\"}}\n\n" +
		"event: message_start\n" +
		"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_after_big\",\"usage\":{\"input_tokens\":320,\"cache_read_input_tokens\":180,\"output_tokens\":0}}}\n\n" +
		"event: message_delta\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":77}}\n\n" +
		"event: message_stop\n" +
		"data: {\"type\":\"message_stop\"}\n\n"

	fakeResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseStream)),
	}
	rec := httptest.NewRecorder()

	usage, stats, err := passthroughSSEWithStats(fakeResp, rec, appcfg.ProtocolAnthropicMessages)
	if err != nil {
		t.Fatalf("passthroughSSEWithStats failed: %v", err)
	}

	// 1. 下游客户端必须原样收到 100% 原始字节流。
	if rec.Body.Len() != len(sseStream) || rec.Body.String() != sseStream {
		t.Fatalf("downstream SSE bytes altered: got %d bytes, want %d bytes", rec.Body.Len(), len(sseStream))
	}

	// 2. 用量解析缓冲必须严格受 sseUsageLineCap 硬上限约束，绝不随 2 MiB 行无界膨胀。
	if stats.MaxBufferCap > sseUsageLineCap {
		t.Fatalf("SSE usage buffer exceeded hard cap: maxCap=%d, limit=%d", stats.MaxBufferCap, sseUsageLineCap)
	}

	// 3. 超长行必须明确记录 Truncated/Incomplete 观测状态。
	if !stats.Truncated || !stats.Incomplete || stats.TruncatedLines != 1 || !usage.UsageTruncated {
		t.Fatalf("expected truncated observability flags set, got stats=%+v usage=%+v", stats, usage)
	}

	// 4. 跳过超长行遇到换行后必须立刻恢复，完整解析后续正常 usage SSE 行。
	if usage.InputTokens != 500 || usage.CacheReadTokens != 180 || usage.OutputTokens != 77 {
		t.Fatalf("subsequent normal usage lines not parsed cleanly: got %+v, want input=500 cacheRead=180 output=77", usage)
	}
}

func TestPassthroughSSEMediumLineWithinCapNotTruncated(t *testing.T) {
	t.Parallel()

	// 120 KiB 行大于 64 KiB reader 缓冲但小于 256 KiB 硬上限，应完整解析且解析后释放超 64 KiB 容量。
	mediumText := strings.Repeat("M", 120*1024)
	sseStream := "event: message_start\n" +
		"data: {\"type\":\"message_start\",\"message\":{\"padding\":\"" + mediumText + "\",\"usage\":{\"input_tokens\":40,\"output_tokens\":0}}}\n\n" +
		"event: message_delta\n" +
		"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":12}}\n\n"

	fakeResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseStream)),
	}
	rec := httptest.NewRecorder()

	usage, stats, err := passthroughSSEWithStats(fakeResp, rec, appcfg.ProtocolAnthropicMessages)
	if err != nil {
		t.Fatalf("passthroughSSEWithStats failed: %v", err)
	}
	if rec.Body.String() != sseStream {
		t.Fatalf("medium SSE bytes altered: got %d, want %d", rec.Body.Len(), len(sseStream))
	}
	if stats.Truncated || stats.Incomplete || usage.UsageTruncated {
		t.Fatalf("unexpected truncation for 120KiB line within cap: stats=%+v usage=%+v", stats, usage)
	}
	if stats.MaxBufferCap > sseUsageLineCap {
		t.Fatalf("buffer cap exceeded hard limit: %d > %d", stats.MaxBufferCap, sseUsageLineCap)
	}
	if usage.InputTokens != 40 || usage.OutputTokens != 12 {
		t.Fatalf("unexpected usage for medium SSE line: %+v", usage)
	}
}

func TestGatewayServerTracksTruncatedSSEUsageStats(t *testing.T) {
	t.Parallel()

	oversized := strings.Repeat("Z", 1024*1024)
	sseBody := "event: content_block_delta\n" +
		"data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"" + oversized + "\"}}\n\n" +
		"event: message_start\n" +
		"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n" +
		"event: message_delta\n" +
		"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":5}}\n\n"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, sseBody)
	}))
	t.Cleanup(upstream.Close)

	srv := NewServer()
	cfg := appcfg.GatewayConfig{
		ListenAddr: "127.0.0.1:0",
		Enabled:    true,
		Upstreams: []appcfg.GatewayUpstream{
			{
				ID:           "up-anth-sse",
				Name:         "Anthropic SSE",
				Protocol:     appcfg.ProtocolAnthropicMessages,
				BaseURL:      upstream.URL,
				APIKey:       "sk-ant-test",
				DefaultModel: "claude-sonnet-4-6",
				Priority:     1,
				Weight:       1,
				Enabled:      true,
			},
		},
	}
	if err := srv.Start(cfg); err != nil {
		t.Fatalf("srv.Start failed: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Stop(context.Background())
	})

	reqBody := []byte(`{"model":"claude-sonnet-4-6","stream":true,"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
	resp, err := http.Post("http://"+srv.Addr()+"/proxy/claude/v1/messages", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	gotBody, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read response failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if string(gotBody) != sseBody {
		t.Fatalf("client body mismatch: got %d bytes, want %d bytes", len(gotBody), len(sseBody))
	}

	st := srv.Stats()
	if st.SSEUsageTruncatedStreams != 1 {
		t.Fatalf("Stats.SSEUsageTruncatedStreams = %d, want 1", st.SSEUsageTruncatedStreams)
	}
	if st.TotalInputTokens != 10 || st.TotalOutputTokens != 5 {
		t.Fatalf("expected subsequent usage parsed via server: in=%d out=%d", st.TotalInputTokens, st.TotalOutputTokens)
	}
	logs := srv.RecentLogs(5)
	if len(logs) != 1 || !logs[0].UsageTruncated {
		t.Fatalf("expected RequestLog.UsageTruncated=true, got %+v", logs)
	}
}
