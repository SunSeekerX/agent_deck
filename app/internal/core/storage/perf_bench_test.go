package storage

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

var benchEmbedSink []float32

func BenchmarkEmbedText128(b *testing.B) {
	const snippet = "AgentDeck gateway routing protocol translation benchmark: " +
		"Anthropic Messages to OpenAI Responses streaming SSE usage aggregation, " +
		"SQLite FTS5 hybrid BM25 semantic vector indexing, DuckDB columnar analytics batching. " +
		"性能压测样例：验证混合中英文分词、FNV-1a 零分配哈希与 128 维归一化特征向量生成吞吐量，" +
		"涵盖终端模拟快照、配置快照原子替换与跨平台 WSL 路径解析场景。" +
		"Target latency budget under 10 microseconds per document with minimal heap pressure."
	vec := EmbedText128(snippet)
	if len(vec) != embeddingDim {
		b.Fatalf("expected %d-dim embedding, got %d", embeddingDim, len(vec))
	}
	b.SetBytes(int64(len(snippet)))
	b.ReportAllocs()
	b.ResetTimer()
	var out []float32
	for i := 0; i < b.N; i++ {
		out = EmbedText128(snippet)
	}
	benchEmbedSink = out
}

func BenchmarkAppendGatewayLogsBatch100(b *testing.B) {
	dbPath := filepath.Join(b.TempDir(), "bench_analytics.duckdb")
	adb, err := OpenAnalyticsDB(dbPath, "")
	if err != nil {
		b.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer func() { _ = adb.Close() }()

	agents := []string{"claude", "codex", "gemini", "opencode"}
	models := []string{"claude-sonnet-4-6", "gpt-5.4", "gemini-2.5-pro", "deepseek-r1"}
	baseMs := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC).UnixMilli()

	batch := make([]GatewayLogRecord, 100)
	for i := range batch {
		ag := agents[i%len(agents)]
		md := models[i%len(models)]
		batch[i] = GatewayLogRecord{
			ResponseID:       fmt.Sprintf("resp_bench_%03d", i),
			Timestamp:        baseMs + int64(i*1500),
			AgentID:          ag,
			RouteMode:        "direct",
			SourceProtocol:   "anthropic_messages",
			TargetProtocol:   "anthropic_messages",
			UpstreamName:     "primary-" + ag,
			RequestModel:     md,
			UpstreamModel:    md,
			StatusCode:       200,
			LatencyMs:        int64(180 + (i*37)%900),
			InputTokens:      int64(1200 + i*19),
			OutputTokens:     int64(280 + i*7),
			CacheReadTokens:  int64(640 + i*11),
			CacheWriteTokens: int64(120),
			ReasoningTokens:  int64(64),
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := adb.AppendGatewayLogsBatch(batch); err != nil {
			b.Fatalf("AppendGatewayLogsBatch failed: %v", err)
		}
	}
}
