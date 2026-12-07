package storage

import (
	"testing"
	"time"
)

func TestAnalyticsGatewayCostHourlyAggNo4000RowTruncation(t *testing.T) {
	t.Parallel()
	adb, err := OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer func() { _ = adb.Close() }()

	now := time.Now().UTC().Truncate(time.Hour)
	const (
		totalDays  = 90
		perDay     = 50
		totalValid = totalDays * perDay // 4,500 > 4,000
	)

	var (
		wantIn           int64
		wantOut          int64
		wantCacheRead    int64
		wantCacheWrite   int64
		wantReason       int64
		recentValidCount int
		recentRawCount   int
	)
	sevenDaysAgo := now.Add(-7 * 24 * time.Hour)
	sevenDaysAgoMs := sevenDaysAgo.UnixMilli()

	batch := make([]GatewayLogRecord, 0, totalValid)
	for d := 0; d < totalDays; d++ {
		dayBase := now.AddDate(0, 0, -d)
		for i := 0; i < perDay; i++ {
			ts := dayBase.Add(-time.Duration(i%6)*time.Hour - time.Duration(i)*time.Second)
			agent := "claude"
			model := "claude-sonnet-4-5"
			if i%2 == 1 {
				agent = "codex"
				model = "gpt-5.4"
			}
			inTok := int64(1000 + (i%5)*100)
			outTok := int64(250 + (i%4)*50)
			cacheRead := int64(600)
			cacheWrite := int64(100)
			reasonTok := int64(80)

			rec := GatewayLogRecord{
				Timestamp:        ts.UnixMilli(),
				AgentID:          agent,
				RouteMode:        "routing",
				SourceProtocol:   "anthropic_messages",
				TargetProtocol:   "anthropic_messages",
				UpstreamName:     "Primary",
				RequestModel:     model,
				UpstreamModel:    model,
				StatusCode:       200,
				LatencyMs:        150,
				InputTokens:      inTok,
				OutputTokens:     outTok,
				CacheReadTokens:  cacheRead,
				CacheWriteTokens: cacheWrite,
				ReasoningTokens:  reasonTok,
			}
			batch = append(batch, rec)
			wantIn += inTok
			wantOut += outTok
			wantCacheRead += cacheRead
			wantCacheWrite += cacheWrite
			wantReason += reasonTok
			if rec.Timestamp >= sevenDaysAgoMs {
				recentValidCount++
				recentRawCount++
			}
		}
	}
	if err := adb.AppendGatewayLogsBatch(batch); err != nil {
		t.Fatalf("AppendGatewayLogsBatch(%d) failed: %v", len(batch), err)
	}

	// 插入 15 条独立小时桶的 0-token 429 限流错误 + 5 条混入今日活跃小时桶的 0-token 429 错误，验证均不被计为有效计费调用
	for i := 0; i < 15; i++ {
		ts := now.AddDate(0, 0, -(totalDays + 1)).Add(time.Duration(i) * time.Minute)
		if err := adb.AppendGatewayLog(GatewayLogRecord{
			Timestamp:     ts.UnixMilli(),
			AgentID:       "claude",
			UpstreamModel: "claude-sonnet-4-5",
			StatusCode:    429,
			ErrorMsg:      "rate limit",
		}); err != nil {
			t.Fatalf("AppendGatewayLog(429) failed: %v", err)
		}
	}
	for i := 0; i < 5; i++ {
		ts := now.Add(-time.Duration(i+1) * time.Second)
		if err := adb.AppendGatewayLog(GatewayLogRecord{
			Timestamp:     ts.UnixMilli(),
			AgentID:       "claude",
			UpstreamModel: "claude-sonnet-4-5",
			StatusCode:    429,
			ErrorMsg:      "rate limit",
		}); err != nil {
			t.Fatalf("AppendGatewayLog(mixed-429) failed: %v", err)
		}
		if ts.UnixMilli() >= sevenDaysAgoMs {
			recentRawCount++
		}
	}

	// 1. 全量 SQL 聚合必须返回全部 4,500 条总请求与精确 Token 和（零 4,000 行截断）
	buckets, err := adb.GatewayCostHourlyAgg(0)
	if err != nil {
		t.Fatalf("GatewayCostHourlyAgg(0) failed: %v", err)
	}
	var (
		gotCalls      int64
		gotIn         int64
		gotOut        int64
		gotCacheRead  int64
		gotCacheWrite int64
		gotReason     int64
	)
	for _, b := range buckets {
		gotCalls += b.Calls
		gotIn += b.InputTokens
		gotOut += b.OutputTokens
		gotCacheRead += b.CacheReadTokens
		gotCacheWrite += b.CacheWriteTokens
		gotReason += b.ReasoningTokens
	}
	if gotCalls != totalValid {
		t.Fatalf("GatewayCostHourlyAgg(0) total calls = %d, want %d", gotCalls, totalValid)
	}
	if gotIn != wantIn || gotOut != wantOut || gotCacheRead != wantCacheRead || gotCacheWrite != wantCacheWrite || gotReason != wantReason {
		t.Fatalf(
			"GatewayCostHourlyAgg(0) token mismatch: got=(in=%d out=%d cr=%d cw=%d rs=%d), want=(in=%d out=%d cr=%d cw=%d rs=%d)",
			gotIn, gotOut, gotCacheRead, gotCacheWrite, gotReason,
			wantIn, wantOut, wantCacheRead, wantCacheWrite, wantReason,
		)
	}

	// 2. ListGatewayLogsSince 精确返回近 7 天流水且按时间倒序
	recentRows, err := adb.ListGatewayLogsSince(sevenDaysAgoMs, 50000)
	if err != nil {
		t.Fatalf("ListGatewayLogsSince failed: %v", err)
	}
	if len(recentRows) != recentRawCount {
		t.Fatalf("ListGatewayLogsSince count = %d, want %d", len(recentRows), recentRawCount)
	}
	for i := 1; i < len(recentRows); i++ {
		if recentRows[i].Timestamp > recentRows[i-1].Timestamp {
			t.Fatalf("ListGatewayLogsSince not sorted descending at index %d: %d > %d", i, recentRows[i].Timestamp, recentRows[i-1].Timestamp)
		}
	}

	// 3. 按 sinceMs 过滤的小时聚合仅返回指定时间之后的桶
	recentBuckets, err := adb.GatewayCostHourlyAgg(sevenDaysAgoMs)
	if err != nil {
		t.Fatalf("GatewayCostHourlyAgg(since7d) failed: %v", err)
	}
	var recentAggCalls int64
	for _, b := range recentBuckets {
		recentAggCalls += b.Calls
	}
	if recentAggCalls < int64(recentValidCount) || recentAggCalls >= totalValid {
		t.Fatalf("unexpected since7d agg calls = %d (recentValidCount=%d, totalValid=%d)", recentAggCalls, recentValidCount, totalValid)
	}

	// 4. 冷数据 Parquet 归档清理 gateway_request_logs 热表后，全量小时聚合依然完整保留全部 4,500 条历史
	archRes, err := adb.ArchiveColdDataToParquet(30)
	if err != nil {
		t.Fatalf("ArchiveColdDataToParquet(30) failed: %v", err)
	}
	if archRes.GatewayRowsArchived == 0 {
		t.Fatalf("expected cold gateway rows archived to Parquet, got 0")
	}
	afterArchive, err := adb.GatewayCostHourlyAgg(0)
	if err != nil {
		t.Fatalf("GatewayCostHourlyAgg(0) after archive failed: %v", err)
	}
	var afterCalls, afterIn int64
	for _, b := range afterArchive {
		afterCalls += b.Calls
		afterIn += b.InputTokens
	}
	if afterCalls != totalValid || afterIn != wantIn {
		t.Fatalf("GatewayCostHourlyAgg(0) lost history after archive: calls=%d (want %d), in=%d (want %d)", afterCalls, totalValid, afterIn, wantIn)
	}
}

func TestAnalyticsGatewayEarliestTimestampsSince(t *testing.T) {
	t.Parallel()
	adb, err := OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer func() { _ = adb.Close() }()

	now := time.Date(2026, 12, 4, 15, 30, 0, 0, time.UTC)
	since7d := now.Add(-7 * 24 * time.Hour)
	since7dMs := since7d.UnixMilli()

	wantClaudeEarliest := now.Add(-6*24*time.Hour - 2*time.Hour - 17*time.Minute - 42*time.Second).UnixMilli()
	wantCodexEarliest := now.Add(-5*24*time.Hour - 45*time.Minute).UnixMilli()
	wantGeminiZeroTokOK := now.Add(-3*24*time.Hour - 10*time.Minute).UnixMilli()

	rows := []GatewayLogRecord{
		// 早于 7d 窗口的有效请求，必须被 sinceMs 排除
		{
			Timestamp:     now.Add(-8 * 24 * time.Hour).UnixMilli(),
			AgentID:       "windows:claude",
			UpstreamModel: "claude-sonnet-4-5",
			StatusCode:    200,
			InputTokens:   5000,
			OutputTokens:  1000,
		},
		// 窗口内最早但属于 429 0-token 限流错误与 status=0 0-token 错误，必须过滤排除
		{
			Timestamp:     now.Add(-6*24*time.Hour - 23*time.Hour).UnixMilli(),
			AgentID:       "windows:claude",
			UpstreamModel: "claude-sonnet-4-5",
			StatusCode:    429,
			ErrorMsg:      "rate limit",
		},
		{
			Timestamp:     now.Add(-6*24*time.Hour - 22*time.Hour).UnixMilli(),
			AgentID:       "windows:claude",
			UpstreamModel: "claude-sonnet-4-5",
			StatusCode:    0,
			ErrorMsg:      "context canceled",
		},
		// windows:claude 窗口内真实最早有效请求
		{
			Timestamp:     wantClaudeEarliest,
			AgentID:       "windows:claude",
			UpstreamModel: "claude-sonnet-4-5",
			StatusCode:    200,
			InputTokens:   1200,
			OutputTokens:  300,
		},
		// windows:claude 较晚请求
		{
			Timestamp:     now.Add(-15 * time.Minute).UnixMilli(),
			AgentID:       "windows:claude",
			UpstreamModel: "claude-sonnet-4-5",
			StatusCode:    200,
			InputTokens:   800,
			OutputTokens:  200,
		},
		// codex: 先有一条 500 0-token，再有一条带缓存 token 的最早有效请求
		{
			Timestamp:     now.Add(-6 * 24 * time.Hour).UnixMilli(),
			AgentID:       "wsl:Ubuntu:codex",
			UpstreamModel: "gpt-5.4",
			StatusCode:    500,
			ErrorMsg:      "upstream error",
		},
		{
			Timestamp:       wantCodexEarliest,
			AgentID:         "wsl:Ubuntu:codex",
			UpstreamModel:   "gpt-5.4",
			StatusCode:      200,
			CacheReadTokens: 400,
		},
		{
			Timestamp:     now.Add(-1 * time.Hour).UnixMilli(),
			AgentID:       "wsl:Ubuntu:codex",
			UpstreamModel: "gpt-5.4",
			StatusCode:    200,
			InputTokens:   600,
		},
		// gemini: 有效 200 请求（0 token 也计入有效调用）
		{
			Timestamp:     wantGeminiZeroTokOK,
			AgentID:       "gemini",
			UpstreamModel: "gemini-2.5-pro",
			StatusCode:    200,
		},
		// kiro: 仅有 429 0-token，绝不应出现在返回结果中
		{
			Timestamp:     now.Add(-2 * time.Hour).UnixMilli(),
			AgentID:       "kiro",
			UpstreamModel: "claude-sonnet-4-5",
			StatusCode:    429,
			ErrorMsg:      "too many requests",
		},
	}
	if err := adb.AppendGatewayLogsBatch(rows); err != nil {
		t.Fatalf("AppendGatewayLogsBatch failed: %v", err)
	}

	got, err := adb.GatewayEarliestTimestampsSince(since7dMs)
	if err != nil {
		t.Fatalf("GatewayEarliestTimestampsSince failed: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 agents with billable rows since 7d, got %d: %+v", len(got), got)
	}
	if got["windows:claude"] != wantClaudeEarliest {
		t.Fatalf("windows:claude earliest = %d, want %d", got["windows:claude"], wantClaudeEarliest)
	}
	if got["wsl:Ubuntu:codex"] != wantCodexEarliest {
		t.Fatalf("wsl:Ubuntu:codex earliest = %d, want %d", got["wsl:Ubuntu:codex"], wantCodexEarliest)
	}
	if got["gemini"] != wantGeminiZeroTokOK {
		t.Fatalf("gemini earliest = %d, want %d", got["gemini"], wantGeminiZeroTokOK)
	}
	if _, exists := got["kiro"]; exists {
		t.Fatalf("kiro with only 429 zero-token rows must be excluded, got %+v", got)
	}
}
