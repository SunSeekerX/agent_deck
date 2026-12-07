package gateway

import (
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
)

func TestGatewayStoreNilSafeAndAnalyticsRoundTrip(t *testing.T) {
	t.Parallel()
	// Nil store must remain safe across all operations.
	var nilStore *Store
	if OpenStore(nil) != nil {
		t.Fatal("expected OpenStore(nil) to return nil")
	}
	if err := nilStore.AppendLog(model.GatewayLogRow{}); err != nil {
		t.Fatalf("nilStore.AppendLog error: %v", err)
	}
	if logs, err := nilStore.RecentLogs(10); err != nil || len(logs) != 0 {
		t.Fatalf("nilStore.RecentLogs = (%v, %v)", logs, err)
	}
	if st, err := nilStore.StatsCached(time.Second); err != nil || st.TotalRequests != 0 {
		t.Fatalf("nilStore.StatsCached = (%+v, %v)", st, err)
	}

	hub, err := storage.OpenHub(appcfg.DataLayout{Root: ":memory:", Mode: appcfg.DataModeCustom}, storage.HubOptions{
		AppVersion: "v1",
		HotCacheMB: 16,
		InMemory:   true,
	})
	if err != nil {
		t.Fatalf("OpenHub in-memory failed: %v", err)
	}
	defer hub.Close()

	st := OpenStore(hub)
	now := time.Now().UnixMilli()
	entries := []model.GatewayLogRow{
		{
			Timestamp:        now - 2000,
			AgentID:          "claude",
			RouteMode:        "routing",
			SourceProtocol:   "anthropic_messages",
			TargetProtocol:   "anthropic_messages",
			UpstreamName:     "Anthropic",
			RequestModel:     "claude-sonnet-4-5",
			UpstreamModel:    "claude-sonnet-4-5",
			StatusCode:       200,
			LatencyMs:        120,
			InputTokens:      1000,
			OutputTokens:     400,
			CacheReadTokens:  300,
			CacheWriteTokens: 100,
			ReasoningTokens:  50,
		},
		{
			Timestamp:      now - 1000,
			AgentID:        "codex",
			RouteMode:      "aggregation",
			SourceProtocol: "openai_responses",
			TargetProtocol: "openai_responses",
			UpstreamName:   "OpenAI",
			RequestModel:   "gpt-5.4",
			UpstreamModel:  "gpt-5.4",
			StatusCode:     502,
			LatencyMs:      350,
			ErrorMsg:       "upstream bad gateway",
		},
	}
	for _, row := range entries {
		if err := st.AppendLog(row); err != nil {
			t.Fatalf("AppendLog failed: %v", err)
		}
	}

	recent, err := st.RecentLogs(10)
	if err != nil || len(recent) != 2 {
		t.Fatalf("RecentLogs = (%d, %v), want 2", len(recent), err)
	}
	if recent[0].AgentID != "codex" || recent[1].AgentID != "claude" {
		t.Fatalf("unexpected RecentLogs order: %+v", recent)
	}

	stats, err := st.StatsCached(time.Second)
	if err != nil {
		t.Fatalf("StatsCached failed: %v", err)
	}
	if stats.TotalRequests != 2 || stats.SuccessRequests != 1 || stats.FailedRequests != 1 ||
		stats.TotalInputTokens != 1000 || stats.TotalOutputTokens != 400 || stats.TotalCacheReadTokens != 300 {
		t.Fatalf("unexpected gateway stats: %+v", stats)
	}

	byAgent, err := st.BreakdownByAgent(10)
	if err != nil || len(byAgent) != 2 {
		t.Fatalf("BreakdownByAgent = (%+v, %v)", byAgent, err)
	}
	byModel, err := st.BreakdownByModel(10)
	if err != nil || len(byModel) != 2 {
		t.Fatalf("BreakdownByModel = (%+v, %v)", byModel, err)
	}
	buckets, err := st.HourlyBuckets(24)
	if err != nil || len(buckets) == 0 {
		t.Fatalf("HourlyBuckets = (%+v, %v)", buckets, err)
	}

	// Nil-safe and empty-slice safe AppendLogsBatch, plus batch round-trip.
	if err := nilStore.AppendLogsBatch(entries); err != nil {
		t.Fatalf("nilStore.AppendLogsBatch error: %v", err)
	}
	if err := st.AppendLogsBatch(nil); err != nil {
		t.Fatalf("st.AppendLogsBatch(nil) error: %v", err)
	}
	batch := []model.GatewayLogRow{
		{
			Timestamp:      now + 1000,
			AgentID:        "claude",
			RouteMode:      "routing",
			SourceProtocol: "anthropic_messages",
			TargetProtocol: "anthropic_messages",
			UpstreamName:   "Anthropic",
			RequestModel:   "claude-sonnet-4-5",
			UpstreamModel:  "claude-sonnet-4-5",
			StatusCode:     200,
			LatencyMs:      90,
			InputTokens:    500,
			OutputTokens:   200,
		},
		{
			Timestamp:      now + 2000,
			AgentID:        "codex",
			RouteMode:      "routing",
			SourceProtocol: "openai_responses",
			TargetProtocol: "openai_responses",
			UpstreamName:   "OpenAI",
			RequestModel:   "gpt-5.4",
			UpstreamModel:  "gpt-5.4",
			StatusCode:     200,
			LatencyMs:      110,
			InputTokens:    300,
			OutputTokens:   100,
		},
	}
	if err := st.AppendLogsBatch(batch); err != nil {
		t.Fatalf("AppendLogsBatch failed: %v", err)
	}
	afterBatch, err := st.RecentLogs(10)
	if err != nil || len(afterBatch) != 4 {
		t.Fatalf("RecentLogs after AppendLogsBatch = (%d, %v), want 4", len(afterBatch), err)
	}
	statsAfter, err := st.Stats()
	if err != nil || statsAfter.TotalRequests != 4 || statsAfter.SuccessRequests != 3 || statsAfter.TotalInputTokens != 1800 {
		t.Fatalf("unexpected stats after AppendLogsBatch: %+v err=%v", statsAfter, err)
	}
}
