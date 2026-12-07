package anthropic

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"agent_deck/internal/drivers/protocols/ir"
)

var benchAnthropicReqSink *ir.CanonicalRequest

func buildBenchAnthropicMessagesPayload(b *testing.B) []byte {
	b.Helper()
	toolDefs := make([]any, 0, 6)
	toolNames := []string{"read_file", "edit_file", "run_command", "grep_search", "list_dir", "web_search"}
	for idx, name := range toolNames {
		toolDefs = append(toolDefs, map[string]any{
			"name":        name,
			"description": fmt.Sprintf("Execute %s operation #%d against the local workspace with structured arguments.", name, idx),
			"input_schema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string", "description": "Target file or directory path"},
					"query":   map[string]any{"type": "string", "description": "Optional search or filter expression"},
					"limit":   map[string]any{"type": "integer", "description": "Maximum number of lines or results"},
					"dry_run": map[string]any{"type": "boolean", "description": "Preview without writing"},
				},
				"required": []string{"path"},
			},
			"cache_control": map[string]any{"type": "ephemeral"},
		})
	}

	msgs := make([]any, 0, 12)
	for turn := 0; turn < 6; turn++ {
		tcID := fmt.Sprintf("toolu_01BenchTurn%02dAbCd", turn)
		msgs = append(msgs,
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{
						"type":      "thinking",
						"thinking":  strings.Repeat("Inspecting protocol decode hot path to avoid redundant JSON passes. ", 6),
						"signature": "sig_bench_thinking_token_0123456789abcdef",
					},
					map[string]any{
						"type": "text",
						"text": fmt.Sprintf("Turn %d: inspecting codec and gateway files to verify single-pass decode performance.", turn),
					},
					map[string]any{
						"type":  "tool_use",
						"id":    tcID,
						"name":  toolNames[turn%len(toolNames)],
						"input": map[string]any{"path": fmt.Sprintf("app/internal/drivers/protocols/anthropic/codec_%02d.go", turn), "limit": 200},
					},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":        "tool_result",
						"tool_use_id": tcID,
						"content":     strings.Repeat("func (c *Codec) DecodeRequest(body []byte, model string, isStream bool) (*ir.CanonicalRequest, error)\n", 12),
					},
				},
			},
		)
	}

	doc := map[string]any{
		"model":          "claude-sonnet-4-6",
		"max_tokens":     4096,
		"stream":         true,
		"temperature":    0.2,
		"top_p":          0.95,
		"top_k":          40,
		"stop_sequences": []string{"</done>", "\nHuman:"},
		"metadata":       map[string]any{"user_id": "bench_user_42"},
		"service_tier":   "auto",
		"thinking":       map[string]any{"type": "enabled", "budget_tokens": 4096},
		"output_config":  map[string]any{"effort": "high"},
		"system": []any{
			map[string]any{
				"type":          "text",
				"text":          strings.Repeat("Follow strict four-layer modular architecture and zero-allocation hot-path engineering guidelines. ", 16),
				"cache_control": map[string]any{"type": "ephemeral"},
			},
			map[string]any{
				"type": "text",
				"text": "Respond concisely with verified code symbols only.",
			},
		},
		"tools":       toolDefs,
		"tool_choice": map[string]any{"type": "auto"},
		"messages":    msgs,
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		b.Fatalf("marshal anthropic request: %v", err)
	}
	return raw
}

func BenchmarkAnthropicDecodeRequest(b *testing.B) {
	body := buildBenchAnthropicMessagesPayload(b)
	codec := New()

	req, err := codec.DecodeRequest(body, "", true)
	if err != nil {
		b.Fatalf("DecodeRequest warmup failed: %v", err)
	}
	if len(req.Messages) != 12 || len(req.Tools) != 6 || req.Reasoning == nil {
		b.Fatalf("unexpected decoded request shape: msgs=%d tools=%d reasoning=%v", len(req.Messages), len(req.Tools), req.Reasoning)
	}

	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	var out *ir.CanonicalRequest
	for i := 0; i < b.N; i++ {
		out, err = codec.DecodeRequest(body, "", true)
		if err != nil {
			b.Fatalf("DecodeRequest failed: %v", err)
		}
	}
	benchAnthropicReqSink = out
}
