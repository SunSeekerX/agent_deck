package storage

import (
	"fmt"
	"testing"
	"time"
)

func TestAnalyticsGatewayLogEventIDIdempotency(t *testing.T) {
	t.Parallel()
	adb, err := OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer func() { _ = adb.Close() }()

	now := time.Now().UTC().Truncate(time.Hour)
	ts1 := now.Add(1 * time.Minute).UnixMilli()
	ts2 := now.Add(2 * time.Minute).UnixMilli()
	ts3 := now.Add(3 * time.Minute).UnixMilli()

	// 1. 同一批次重复写入 + 批内重复 EventID：仅计入一次，小时表、明细表与延迟环均不得重复累加。
	batch1 := []GatewayLogRecord{
		{
			EventID:          "evt-001",
			ResponseID:       "resp-001",
			Timestamp:        ts1,
			AgentID:          "claude",
			RouteMode:        "routing",
			UpstreamModel:    "claude-sonnet-4-6",
			StatusCode:       200,
			LatencyMs:        120,
			InputTokens:      11,
			OutputTokens:     7,
			CacheReadTokens:  3,
			CacheWriteTokens: 2,
			ReasoningTokens:  1,
		},
		// 批内重复 EventID 应被自动去重忽略。
		{
			EventID:       "evt-001",
			ResponseID:    "resp-001-dup",
			Timestamp:     ts1,
			AgentID:       "claude",
			UpstreamModel: "claude-sonnet-4-6",
			StatusCode:    200,
			LatencyMs:     999,
			InputTokens:   999,
		},
		{
			EventID:       "evt-002",
			ResponseID:    "resp-002",
			Timestamp:     ts2,
			AgentID:       "codex",
			RouteMode:     "routing",
			UpstreamModel: "gpt-5.4",
			StatusCode:    200,
			LatencyMs:     240,
			InputTokens:   20,
			OutputTokens:  10,
		},
	}

	if err := adb.AppendGatewayLogsBatch(batch1); err != nil {
		t.Fatalf("first AppendGatewayLogsBatch failed: %v", err)
	}
	// 全量重放同一批次，应完全幂等无副作用。
	if err := adb.AppendGatewayLogsBatch(batch1); err != nil {
		t.Fatalf("replayed AppendGatewayLogsBatch failed: %v", err)
	}

	// 部分重叠批次（evt-002 已存在 + evt-003 新增 + 1 条无 EventID 透传记录）。
	batch2 := []GatewayLogRecord{
		batch1[2],
		{
			EventID:       "evt-003",
			ResponseID:    "resp-003",
			Timestamp:     ts3,
			AgentID:       "claude",
			UpstreamModel: "claude-sonnet-4-6",
			StatusCode:    500,
			LatencyMs:     300,
			InputTokens:   5,
			ErrorMsg:      "upstream error",
		},
		{
			ResponseID:    "resp-no-event-id",
			Timestamp:     ts3 + 1000,
			AgentID:       "gemini",
			UpstreamModel: "gemini-2.5-pro",
			StatusCode:    200,
			LatencyMs:     180,
			InputTokens:   100,
		},
	}
	if err := adb.AppendGatewayLogsBatch(batch2); err != nil {
		t.Fatalf("partial overlap AppendGatewayLogsBatch failed: %v", err)
	}

	// 单条写入接口 AppendGatewayLog 也必须遵守 EventID 幂等去重。
	if err := adb.AppendGatewayLog(batch1[0]); err != nil {
		t.Fatalf("replayed AppendGatewayLog failed: %v", err)
	}
	if err := adb.AppendGatewayLog(GatewayLogRecord{
		EventID:       "evt-004",
		ResponseID:    "resp-004",
		Timestamp:     ts3 + 2000,
		AgentID:       "codex",
		UpstreamModel: "gpt-5.4",
		StatusCode:    200,
		LatencyMs:     200,
		InputTokens:   30,
	}); err != nil {
		t.Fatalf("new AppendGatewayLog failed: %v", err)
	}
	if err := adb.AppendGatewayLog(GatewayLogRecord{
		EventID:       "evt-004",
		ResponseID:    "resp-004",
		Timestamp:     ts3 + 2000,
		AgentID:       "codex",
		UpstreamModel: "gpt-5.4",
		StatusCode:    200,
		LatencyMs:     200,
		InputTokens:   30,
	}); err != nil {
		t.Fatalf("duplicate AppendGatewayLog failed: %v", err)
	}

	// 核验总计：evt-001(11) + evt-002(20) + evt-003(5) + no-id(100) + evt-004(30) = 5 条请求，166 input tokens。
	stats, err := adb.GatewayStats()
	if err != nil {
		t.Fatalf("GatewayStats failed: %v", err)
	}
	if stats.TotalRequests != 5 || stats.SuccessRequests != 4 || stats.FailedRequests != 1 {
		t.Fatalf("unexpected stats counts: %+v", stats)
	}
	if stats.TotalInputTokens != 166 || stats.TotalOutputTokens != 17 || stats.TotalCacheReadTokens != 3 {
		t.Fatalf("unexpected stats tokens: %+v", stats)
	}

	logs, err := adb.ListGatewayLogs(50)
	if err != nil {
		t.Fatalf("ListGatewayLogs failed: %v", err)
	}
	if len(logs) != 5 {
		t.Fatalf("gateway_request_logs rows = %d, want 5", len(logs))
	}

	byAgent, err := adb.GatewayBreakdownByAgent(10)
	if err != nil {
		t.Fatalf("GatewayBreakdownByAgent failed: %v", err)
	}
	agentReqs := make(map[string]int64, len(byAgent))
	for _, b := range byAgent {
		agentReqs[b.Key] = b.Requests
	}
	if agentReqs["claude"] != 2 || agentReqs["codex"] != 2 || agentReqs["gemini"] != 1 {
		t.Fatalf("unexpected breakdown by agent: %+v", agentReqs)
	}

	// 核验 gateway_recent_latencies 未因重复重放而额外写入。
	var latCount int
	if err := adb.db.QueryRow(`SELECT COUNT(*) FROM gateway_recent_latencies`).Scan(&latCount); err != nil {
		t.Fatalf("query gateway_recent_latencies count failed: %v", err)
	}
	if latCount != 5 {
		t.Fatalf("gateway_recent_latencies count = %d, want 5", latCount)
	}
}

func TestAnalyticsGatewayLogDedupArchiveRetention(t *testing.T) {
	t.Parallel()
	adb, err := OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer func() { _ = adb.Close() }()

	now := time.Now().UTC()
	oldTs := now.Add(-45 * 24 * time.Hour).UnixMilli()
	recentTs := now.Add(-1 * time.Hour).UnixMilli()

	// 写入超过 500 条旧/新记录同时覆盖分块 SELECT/INSERT 路径。
	batch := make([]GatewayLogRecord, 0, 520)
	for i := 0; i < 510; i++ {
		batch = append(batch, GatewayLogRecord{
			EventID:       fmt.Sprintf("evt-old-%04d", i),
			ResponseID:    fmt.Sprintf("resp-old-%04d", i),
			Timestamp:     oldTs + int64(i*1000),
			AgentID:       "claude",
			UpstreamModel: "claude-sonnet-4-6",
			StatusCode:    200,
			LatencyMs:     100,
			InputTokens:   10,
		})
	}
	for i := 0; i < 10; i++ {
		batch = append(batch, GatewayLogRecord{
			EventID:       fmt.Sprintf("evt-new-%04d", i),
			ResponseID:    fmt.Sprintf("resp-new-%04d", i),
			Timestamp:     recentTs + int64(i*1000),
			AgentID:       "claude",
			UpstreamModel: "claude-sonnet-4-6",
			StatusCode:    200,
			LatencyMs:     100,
			InputTokens:   10,
		})
	}

	if err := adb.AppendGatewayLogsBatch(batch); err != nil {
		t.Fatalf("AppendGatewayLogsBatch(520) failed: %v", err)
	}
	// 全量重放 520 条（跨 500 分块边界）仍应严格去重。
	if err := adb.AppendGatewayLogsBatch(batch); err != nil {
		t.Fatalf("replayed AppendGatewayLogsBatch(520) failed: %v", err)
	}
	st, err := adb.GatewayStats()
	if err != nil {
		t.Fatalf("GatewayStats failed: %v", err)
	}
	if st.TotalRequests != 520 {
		t.Fatalf("TotalRequests = %d, want 520", st.TotalRequests)
	}

	// 归档 30 天前数据：旧的 510 条去重键应随归档清理，近 1 小时的 10 条去重键继续保留。
	res, err := adb.ArchiveColdDataToParquet(30)
	if err != nil {
		t.Fatalf("ArchiveColdDataToParquet(30) failed: %v", err)
	}
	if res.GatewayRowsArchived != 510 {
		t.Fatalf("GatewayRowsArchived = %d, want 510", res.GatewayRowsArchived)
	}
	if err := adb.AppendGatewayLogsBatch(batch); err != nil {
		t.Fatal(err)
	}
	if stats, err := adb.GatewayStats(); err != nil || stats.TotalRequests != st.TotalRequests || stats.TotalInputTokens != st.TotalInputTokens {
		t.Fatalf("replay after archive changed accounting: %+v err=%v", stats, err)
	}
	var dedupCount int
	if err := adb.db.QueryRow(`SELECT COUNT(*) FROM gateway_log_dedup`).Scan(&dedupCount); err != nil {
		t.Fatalf("query gateway_log_dedup count failed: %v", err)
	}
	if dedupCount != 10 {
		t.Fatalf("gateway_log_dedup count after 30d archive = %d, want 10", dedupCount)
	}

	// 即便执行 olderThanDays=0 立即归档，近 24h 安全保护窗内的去重键也不应被提前清除。
	if _, err := adb.ArchiveColdDataToParquet(0); err != nil {
		t.Fatalf("ArchiveColdDataToParquet(0) failed: %v", err)
	}
	if err := adb.db.QueryRow(`SELECT COUNT(*) FROM gateway_log_dedup`).Scan(&dedupCount); err != nil {
		t.Fatalf("query gateway_log_dedup count after 0d archive failed: %v", err)
	}
	if dedupCount != 10 {
		t.Fatalf("gateway_log_dedup count after 0d archive = %d, want 10 (24h replay guard)", dedupCount)
	}
	// 重放近期 10 条仍完全幂等不重复记账。
	if err := adb.AppendGatewayLogsBatch(batch[510:]); err != nil {
		t.Fatalf("replay recent batch after 0d archive failed: %v", err)
	}
	st2, err := adb.GatewayStats()
	if err != nil {
		t.Fatalf("GatewayStats after archive replay failed: %v", err)
	}
	if st2.TotalRequests != 520 {
		t.Fatalf("TotalRequests after archive replay = %d, want 520", st2.TotalRequests)
	}
}
