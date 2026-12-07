package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
)

var (
	benchGatewayBytesSink []byte
	benchGatewayUsageSink Usage
)

type benchDiscardSSEWriter struct {
	hdr http.Header
}

func (w *benchDiscardSSEWriter) Header() http.Header         { return w.hdr }
func (w *benchDiscardSSEWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *benchDiscardSSEWriter) WriteHeader(int)             {}
func (w *benchDiscardSSEWriter) Flush()                      {}

type benchNopCloser struct {
	*bytes.Reader
}

func (benchNopCloser) Close() error { return nil }

func buildCleanAnthropicToolRequest(b *testing.B) []byte {
	b.Helper()
	msgs := make([]any, 0, 16)
	for i := 0; i < 8; i++ {
		tcID := fmt.Sprintf("toolu_01AbCdEfGhIjKlMnOp%02d", i)
		msgs = append(msgs,
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "text", "text": fmt.Sprintf("Checking repository file #%d before applying patch.", i)},
					map[string]any{
						"type":  "tool_use",
						"id":    tcID,
						"name":  "read_file",
						"input": map[string]any{"path": fmt.Sprintf("app/internal/modules/gateway/file_%02d.go", i), "start_line": 1, "end_line": 120},
					},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":        "tool_result",
						"tool_use_id": tcID,
						"content":     strings.Repeat("func handleRequest(ctx context.Context) error { return nil }\n", 8),
					},
				},
			},
		)
	}
	doc := map[string]any{
		"model":      "claude-sonnet-4-6",
		"max_tokens": 4096,
		"stream":     true,
		"system":     "You are a concise, precise systems engineer.",
		"messages":   msgs,
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		b.Fatalf("marshal anthropic tool request: %v", err)
	}
	return raw
}

func buildCleanOpenAIChatToolRequest(b *testing.B) []byte {
	b.Helper()
	msgs := make([]any, 0, 17)
	msgs = append(msgs, map[string]any{"role": "system", "content": "You are a concise, precise systems engineer."})
	for i := 0; i < 8; i++ {
		tcID := fmt.Sprintf("call_AbCdEfGhIjKlMnOp%02d", i)
		msgs = append(msgs,
			map[string]any{
				"role":    "assistant",
				"content": nil,
				"tool_calls": []any{
					map[string]any{
						"id":   tcID,
						"type": "function",
						"function": map[string]any{
							"name":      "read_file",
							"arguments": fmt.Sprintf(`{"path":"app/internal/modules/gateway/file_%02d.go","limit":120}`, i),
						},
					},
				},
			},
			map[string]any{
				"role":         "tool",
				"tool_call_id": tcID,
				"content":      strings.Repeat("func handleRequest(ctx context.Context) error { return nil }\n", 8),
			},
		)
	}
	doc := map[string]any{
		"model":    "gpt-5.4",
		"stream":   true,
		"messages": msgs,
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		b.Fatalf("marshal openai chat tool request: %v", err)
	}
	return raw
}

func BenchmarkNormalizeToolCallIDsClean(b *testing.B) {
	anthBody := buildCleanAnthropicToolRequest(b)
	chatBody := buildCleanOpenAIChatToolRequest(b)
	ids := &toolCallIDs{}

	// Verify zero-copy fast path (exact backing array returned untouched).
	if out, err := rewriteToolCallBodyShorten(anthBody, appcfg.ProtocolAnthropicMessages, ids.shorten); err != nil || len(out) != len(anthBody) || &out[0] != &anthBody[0] {
		b.Fatalf("anthropic clean fast path failed: err=%v sameSlice=%v", err, len(out) == len(anthBody) && &out[0] == &anthBody[0])
	}
	if out, err := rewriteToolCallBodyShorten(chatBody, appcfg.ProtocolOpenAIChat, ids.shorten); err != nil || len(out) != len(chatBody) || &out[0] != &chatBody[0] {
		b.Fatalf("openai chat clean fast path failed: err=%v sameSlice=%v", err, len(out) == len(chatBody) && &out[0] == &chatBody[0])
	}

	b.Run("Anthropic", func(b *testing.B) {
		b.SetBytes(int64(len(anthBody)))
		b.ReportAllocs()
		b.ResetTimer()
		var out []byte
		var err error
		for i := 0; i < b.N; i++ {
			out, err = rewriteToolCallBodyShorten(anthBody, appcfg.ProtocolAnthropicMessages, ids.shorten)
			if err != nil {
				b.Fatalf("rewriteToolCallBodyShorten failed: %v", err)
			}
		}
		benchGatewayBytesSink = out
	})

	b.Run("OpenAIChat", func(b *testing.B) {
		b.SetBytes(int64(len(chatBody)))
		b.ReportAllocs()
		b.ResetTimer()
		var out []byte
		var err error
		for i := 0; i < b.N; i++ {
			out, err = rewriteToolCallBodyShorten(chatBody, appcfg.ProtocolOpenAIChat, ids.shorten)
			if err != nil {
				b.Fatalf("rewriteToolCallBodyShorten failed: %v", err)
			}
		}
		benchGatewayBytesSink = out
	})
}

func BenchmarkPassthroughSSEClean(b *testing.B) {
	var sb strings.Builder
	sb.WriteString("event: message_start\n")
	sb.WriteString(`data: {"type":"message_start","message":{"id":"msg_bench_01","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":1280,"cache_read_input_tokens":640,"output_tokens":0}}}` + "\n\n")
	sb.WriteString("event: content_block_start\n")
	sb.WriteString(`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n")
	for i := 0; i < 15; i++ {
		sb.WriteString("event: content_block_delta\n")
		fmt.Fprintf(&sb, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Streaming chunk %02d: gateway passthrough maintains zero-copy SSE framing."}}`+"\n\n", i)
	}
	sb.WriteString("event: content_block_stop\n")
	sb.WriteString(`data: {"type":"content_block_stop","index":0}` + "\n\n")
	sb.WriteString("event: message_delta\n")
	sb.WriteString(`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":245}}` + "\n\n")
	sb.WriteString("event: message_stop\n")
	sb.WriteString(`data: {"type":"message_stop"}` + "\n\n")
	sseBytes := []byte(sb.String())

	rw := &benchDiscardSSEWriter{hdr: make(http.Header, 8)}
	reader := bytes.NewReader(sseBytes)
	body := benchNopCloser{Reader: reader}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       body,
	}

	usage, err := passthroughSSE(resp, rw, appcfg.ProtocolAnthropicMessages)
	if err != nil {
		b.Fatalf("passthroughSSE warmup failed: %v", err)
	}
	if usage.InputTokens != 1920 || usage.CacheReadTokens != 640 || usage.OutputTokens != 245 {
		b.Fatalf("unexpected passthroughSSE usage: %+v", usage)
	}

	b.SetBytes(int64(len(sseBytes)))
	b.ReportAllocs()
	b.ResetTimer()
	var u Usage
	for i := 0; i < b.N; i++ {
		clear(rw.hdr)
		reader.Reset(sseBytes)
		resp.Body = body
		u, err = passthroughSSE(resp, rw, appcfg.ProtocolAnthropicMessages)
		if err != nil {
			b.Fatalf("passthroughSSE failed: %v", err)
		}
	}
	benchGatewayUsageSink = u
}
