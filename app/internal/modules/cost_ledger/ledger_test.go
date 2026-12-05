package costledger

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent_deck/internal/core/model"
)

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestLookupPriceExactPrefixAliasesAndFallback(t *testing.T) {
	cases := []struct {
		model         string
		wantInput     float64
		wantOutput    float64
		wantEstimated bool
	}{
		{"claude-sonnet-4-5-20250929", 3.00, 15.00, false},
		{"anthropic/claude-4.5-sonnet", 3.00, 15.00, false},
		{"us.anthropic.claude-opus-4-5-20251101:0", 5.00, 25.00, false},
		{"claude-opus-4-1", 15.00, 75.00, false},
		{"claude-3.7-sonnet", 3.00, 15.00, false},
		{"claude-3-5-haiku-20241022", 0.80, 4.00, false},
		{"gpt-5.4", 2.50, 15.00, false},
		{"gpt-5-codex", 1.25, 10.00, false},
		{"gpt-4.1-mini-2025-04-14", 0.40, 1.60, false},
		{"gpt-4o-mini", 0.15, 0.60, false},
		{"o3", 2.00, 8.00, false},
		{"o4-mini-high", 1.10, 4.40, false},
		{"gemini-3-pro-preview", 2.00, 12.00, false},
		{"gemini-2.5-flash-lite", 0.10, 0.40, false},
		{"grok-4.7", 3.00, 15.00, false},
		{"grok-3-mini-fast", 0.30, 0.50, false},
		{"deepseek-reasoner", 0.55, 2.19, false},
		{"deepseek-chat", 0.28, 0.42, false},
		{"qwen3-coder-plus", 0.40, 1.60, false},
		{"qwen-2.5-coder-32b", 0.20, 0.60, false},
		{"kimi-k2-0711-preview", 0.60, 2.50, false},
		{"glm-4.5-air", 0.60, 2.20, false},
		{"minimax-m2", 0.30, 1.20, false},
		{"MiniMax-M1-80k", 0.40, 2.20, false},
		{"totally-unknown-custom-llm-v9", fallbackDefaultPrice.InputPerM, fallbackDefaultPrice.OutputPerM, true},
		{"", fallbackDefaultPrice.InputPerM, fallbackDefaultPrice.OutputPerM, true},
	}

	for _, tc := range cases {
		got := LookupPrice(tc.model)
		if !almostEqual(got.InputPerM, tc.wantInput, 1e-6) || !almostEqual(got.OutputPerM, tc.wantOutput, 1e-6) {
			t.Errorf("LookupPrice(%q) = (in=%.4f, out=%.4f), want (%.4f, %.4f)",
				tc.model, got.InputPerM, got.OutputPerM, tc.wantInput, tc.wantOutput)
		}
		if got.Estimated != tc.wantEstimated {
			t.Errorf("LookupPrice(%q).Estimated = %v, want %v", tc.model, got.Estimated, tc.wantEstimated)
		}
	}

	// 验证自定义覆盖优先于内置表（含带日期后缀的前缀匹配）
	overrides := map[string]ModelPrice{
		"claude-sonnet-4-5": {
			Model:         "claude-sonnet-4-5",
			InputPerM:     1.20,
			OutputPerM:    6.00,
			CacheReadPerM: 0.12,
		},
	}
	ov := LookupPriceWithOverrides("claude-sonnet-4-5-20250929", overrides)
	if !ov.Custom || ov.Estimated || !almostEqual(ov.InputPerM, 1.20, 1e-6) || !almostEqual(ov.OutputPerM, 6.00, 1e-6) {
		t.Fatalf("expected custom override match, got %+v", ov)
	}
}

func TestComputeTokenCostAndCacheSavings(t *testing.T) {
	p := LookupPrice("claude-sonnet-4-5")
	// 统一包含口径（Anthropic）：总输入 3.4M = 非缓存 1M ($3.00) + CacheRead 2M ($0.60) + CacheWrite 0.4M ($1.50)
	// 总输出 0.5M = 可见输出 0.3M ($4.50) + 推理 0.2M ($3.00) -> 合计 $12.60（不重复计费）
	// Cache saved = 2M * ($3.00 - $0.30) = $5.40
	cost, saved := ComputeTokenCost(p, 3_400_000, 500_000, 2_000_000, 400_000, 200_000)
	if !almostEqual(cost, 12.60, 1e-6) {
		t.Fatalf("anthropic inclusive cost = %.6f, want 12.60", cost)
	}
	if !almostEqual(saved, 5.40, 1e-6) {
		t.Fatalf("cacheSaved = %.6f, want 5.40", saved)
	}

	// OpenAI 包含口径：Input=1M（含 CacheRead=800k，非缓存仅 200k），Output=500k（含 Reasoning=300k）
	// gpt-5.4: In=$2.50, Out=$15.00, CacheRead=$0.25, Reason=$15.00
	// Cost = 0.2M*$2.50 ($0.50) + 0.8M*$0.25 ($0.20) + 0.2M*$15 ($3.00) + 0.3M*$15 ($4.50) = $8.20
	gpt := LookupPrice("gpt-5.4")
	oaiCost, oaiSaved := ComputeTokenCost(gpt, 1_000_000, 500_000, 800_000, 0, 300_000)
	if !almostEqual(oaiCost, 8.20, 1e-6) {
		t.Fatalf("openai inclusive cost = %.6f, want 8.20 (must not double-count cache/reasoning)", oaiCost)
	}
	if !almostEqual(oaiSaved, 1.80, 1e-6) {
		t.Fatalf("openai cacheSaved = %.6f, want 1.80", oaiSaved)
	}

	// 单独配置更高 ReasoningPerM 时，非推理输出与推理输出互斥拆分计价
	customReason := ModelPrice{
		Model:         "custom-reasoner",
		InputPerM:     2.00,
		OutputPerM:    10.00,
		CacheReadPerM: 0.20,
		ReasoningPerM: 20.00,
	}
	// 0.5M*$2 ($1) + 0.5M*$0.20 ($0.10) + 0.2M*$10 ($2) + 0.3M*$20 ($6) = $9.10
	rCost, _ := ComputeTokenCost(customReason, 1_000_000, 500_000, 500_000, 0, 300_000)
	if !almostEqual(rCost, 9.10, 1e-6) {
		t.Fatalf("custom reasoning rate cost = %.6f, want 9.10", rCost)
	}

	// 兼容旧来源：仅上报 CacheRead=800k 而 InputTokens=0 -> totalInput=800k, nonCached=0 -> 0.8M*$0.25 = $0.20
	legacyCost, legacySaved := ComputeTokenCost(gpt, 0, 0, 800_000, 0, 0)
	if !almostEqual(legacyCost, 0.20, 1e-6) || !almostEqual(legacySaved, 1.80, 1e-6) {
		t.Fatalf("legacy partial cache-only cost = %.6f saved = %.6f, want 0.20 / 1.80", legacyCost, legacySaved)
	}

	// 负值输入必须夹紧为 0
	zCost, zSaved := ComputeTokenCost(p, -100, -50, -200, -10, -5)
	if zCost != 0 || zSaved != 0 {
		t.Fatalf("expected zero cost/saved for negative tokens, got cost=%f saved=%f", zCost, zSaved)
	}
}

func TestCustomPricingSaveAndLoadAtomic(t *testing.T) {
	dir := t.TempDir()

	// 首次文件不存在返回空映射且无错
	loaded, err := LoadCustomPricing(dir)
	if err != nil {
		t.Fatalf("LoadCustomPricing missing file error: %v", err)
	}
	if len(loaded) != 0 {
		t.Fatalf("expected empty map for missing file, got %d", len(loaded))
	}

	first := map[string]ModelPrice{
		"gpt-5.4": {
			Model:          "gpt-5.4",
			InputPerM:      1.80,
			OutputPerM:     9.00,
			CacheReadPerM:  0.18,
			CacheWritePerM: 0,
			ReasoningPerM:  9.00,
		},
		"my-private-coder": {
			Model:         "my-private-coder",
			DisplayName:   "Private Coder",
			Provider:      "Internal",
			InputPerM:     0.50,
			OutputPerM:    1.50,
			CacheReadPerM: 0.05,
			ReasoningPerM: 1.50,
		},
	}
	if err := SaveCustomPricing(dir, first); err != nil {
		t.Fatalf("SaveCustomPricing first failed: %v", err)
	}

	// 二次修改触发 .bak 原子留存
	second := map[string]ModelPrice{
		"gpt-5.4": {
			Model:         "gpt-5.4",
			InputPerM:     1.50,
			OutputPerM:    8.00,
			CacheReadPerM: 0.15,
			ReasoningPerM: 8.00,
		},
		"my-private-coder": first["my-private-coder"],
	}
	if err := SaveCustomPricing(dir, second); err != nil {
		t.Fatalf("SaveCustomPricing second failed: %v", err)
	}

	cfgPath := CustomPricingPath(dir)
	if cfgPath != filepath.Join(dir, "config", "model_pricing.json") {
		t.Fatalf("unexpected pricing path: %q", cfgPath)
	}
	if _, err := os.Stat(cfgPath + ".bak"); err != nil {
		t.Fatalf("expected .bak backup file created on second save: %v", err)
	}

	got, err := LoadCustomPricing(dir)
	if err != nil {
		t.Fatalf("LoadCustomPricing failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 custom entries, got %d", len(got))
	}
	if !got["gpt-5.4"].Custom || !almostEqual(got["gpt-5.4"].InputPerM, 1.50, 1e-6) {
		t.Fatalf("unexpected loaded gpt-5.4 price: %+v", got["gpt-5.4"])
	}

	merged := MergedPricing(got)
	foundCustom := false
	for _, m := range merged {
		if m.Model == "my-private-coder" && m.Custom {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatal("expected MergedPricing to include custom model my-private-coder")
	}
}

func TestLedgerKeepsUnidentifiedSourcesSeparateAndBudgetsAllGateway(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 37, 0, 0, time.UTC)
	r := model.GatewayLogRow{ID: 1, Timestamp: now.Add(-time.Minute).UnixMilli(), AgentID: "claude", UpstreamModel: "claude-sonnet-4-5", StatusCode: 200, InputTokens: 1_000_000}
	s := model.SessionMeta{Key: "local", AgentID: "claude", Model: r.UpstreamModel, CreatedAt: r.Timestamp, LastActiveAt: r.Timestamp, TotalInputTokens: 10_000_000}
	sum := BuildLedger(LedgerInput{Now: now, Sessions: []model.SessionMeta{s}, GatewayLogs: []model.GatewayLogRow{r}, BudgetDailyUSD: 4, BudgetMonthlyUSD: 4})
	if sum.AllTimeUSD != 0 || sum.TotalTokens != 0 {
		t.Fatalf("unidentified sources were combined: %+v", sum)
	}
	if sum.UnlinkedSessions.AllTimeUSD != 30 || sum.UnlinkedGateway.AllTimeUSD != 3 {
		t.Fatalf("source totals: sessions=%v gateway=%v", sum.UnlinkedSessions.AllTimeUSD, sum.UnlinkedGateway.AllTimeUSD)
	}
	if sum.GatewayTotals.DailyBudgetAlert || sum.GatewayTotals.MonthlyBudgetAlert {
		t.Fatal("local estimates influenced gateway budget")
	}
	if len(sum.UnlinkedSessions.Calendar) != 365 || sum.UnlinkedSessions.ActiveDays != 1 {
		t.Fatal("session calendar lost")
	}
}

func TestLedgerLinksNativeReceiptsAndAttributesActualProjectCosts(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 37, 0, 0, time.UTC)
	at := now.AddDate(0, 0, -40).Add(-time.Minute)
	rows := []model.GatewayLogRow{
		{ID: 1, ResponseID: "msg_input", Timestamp: at.UnixMilli(), AgentID: "windows:claude", RequestModel: "private-alias", UpstreamModel: "claude-sonnet-4-5", StatusCode: 200, InputTokens: 1_000_000},
		{ID: 2, ResponseID: "msg_output", Timestamp: at.UnixMilli(), AgentID: "windows:claude", RequestModel: "private-alias", UpstreamModel: "claude-sonnet-4-5", StatusCode: 200, OutputTokens: 1_000_000},
		{ID: 3, ResponseID: "msg_unlinked", Timestamp: at.UnixMilli(), AgentID: "windows:claude", UpstreamModel: "claude-sonnet-4-5", StatusCode: 200, InputTokens: 1_000_000},
	}
	sessions := []model.SessionMeta{{Key: "a", AgentID: "claude", EnvID: "windows", ProjectDir: "/projects/input", TotalInputTokens: 1_000_000}, {Key: "b", AgentID: "claude", EnvID: "windows", ProjectDir: "/projects/output", TotalOutputTokens: 1_000_000}}
	points := map[string][]SessionUsagePoint{"a": {{ResponseID: "msg_input", Timestamp: at.UnixMilli(), Model: "old-client-alias", InputTokens: 1_000_000}}, "b": {{ResponseID: "msg_output", Timestamp: at.UnixMilli(), Model: "other-alias", OutputTokens: 1_000_000}}}
	sum := BuildLedger(LedgerInput{Now: now, Sessions: sessions, SessionUsagePoints: points, GatewayReceipts: rows, GatewayAggBuckets: []GatewayAggBucket{{HourBucketMs: at.Truncate(time.Hour).UnixMilli(), AgentID: "windows:claude", Model: "claude-sonnet-4-5", Calls: 3, InputTokens: 2_000_000, OutputTokens: 1_000_000}}})
	if sum.AllTimeUSD != 18 || sum.GatewayTotals.AllTimeUSD != 21 || sum.UnlinkedGateway.AllTimeUSD != 3 || sum.UnlinkedSessions.AllTimeUSD != 0 {
		t.Fatalf("linked=%v gateway=%v unresolved gateway=%v sessions=%v", sum.AllTimeUSD, sum.GatewayTotals.AllTimeUSD, sum.UnlinkedGateway.AllTimeUSD, sum.UnlinkedSessions.AllTimeUSD)
	}
	want := map[string]float64{"/projects/input": 3, "/projects/output": 15}
	for _, p := range sum.ByProject {
		if p.CostUSD != want[p.Key] {
			t.Fatalf("project cost allocated by token ratio: %+v", p)
		}
		delete(want, p.Key)
	}
	if len(want) != 0 || sum.TotalGatewayCalls != 2 || sum.UnlinkedGateway.TotalGatewayCalls != 1 {
		t.Fatal("missing project or request counts")
	}
	if sum.TodayUSD != 0 || sum.Last30DaysUSD != 0 {
		t.Fatal("old receipt moved into current billing period")
	}
}

func TestLedgerAmbiguousReceiptsAndEnvironmentIsolation(t *testing.T) {
	now := time.Now()
	r := model.GatewayLogRow{ID: 1, ResponseID: "msg_x", Timestamp: now.UnixMilli(), AgentID: "windows:claude", UpstreamModel: "claude-sonnet-4-5", StatusCode: 200, InputTokens: 100}
	s := model.SessionMeta{Key: "s", AgentID: "claude", EnvID: "windows", TotalInputTokens: 100}
	point := map[string][]SessionUsagePoint{"s": {{ResponseID: r.ResponseID, Timestamp: r.Timestamp, InputTokens: 100}}}
	for _, tc := range []string{"conflicting receipts", "different environment"} {
		t.Run(tc, func(t *testing.T) {
			rows := []model.GatewayLogRow{r}
			local := s
			if tc == "conflicting receipts" {
				other := r
				other.ID = 2
				rows = append(rows, other)
			} else {
				local.EnvID = "wsl:Ubuntu"
			}
			sum := BuildLedger(LedgerInput{Now: now, Sessions: []model.SessionMeta{local}, SessionUsagePoints: point, GatewayLogs: rows})
			if sum.TotalTokens != 0 || sum.UnlinkedSessions.TotalTokens != 100 || sum.UnlinkedGateway.TotalTokens != int64(len(rows))*100 {
				t.Fatal("ambiguous request silently merged")
			}
		})
	}
}

func TestLedgerRepeatedTranscriptReceiptCountsOnceWithoutGuessingProject(t *testing.T) {
	now := time.Now()
	r := model.GatewayLogRow{ID: 1, ResponseID: "msg_shared", Timestamp: now.UnixMilli(), AgentID: "claude", StatusCode: 200, InputTokens: 1000}
	sum := BuildLedger(LedgerInput{Now: now, GatewayLogs: []model.GatewayLogRow{r}, Sessions: []model.SessionMeta{{Key: "a", AgentID: "claude", ProjectDir: "/a", TotalInputTokens: 1000}, {Key: "b", AgentID: "claude", ProjectDir: "/b", TotalInputTokens: 1000}}, SessionUsagePoints: map[string][]SessionUsagePoint{"a": {{ResponseID: r.ResponseID, InputTokens: 1000}}, "b": {{ResponseID: r.ResponseID, InputTokens: 1000}}}})
	if sum.TotalTokens != 1000 || sum.UnlinkedSessions.TotalTokens != 0 || sum.UnlinkedGateway.TotalTokens != 0 || len(sum.ByProject) != 0 {
		t.Fatal("copied transcript duplicated or arbitrarily attributed receipt")
	}
}

func TestLedgerMessageTimelineDoesNotInventDaysOrProrateUnknownUsage(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 37, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -4)
	fresh := now.Add(-time.Minute)
	s := model.SessionMeta{Key: "s", AgentID: "claude", Model: "claude-sonnet-4-5", CreatedAt: old.UnixMilli(), LastActiveAt: fresh.UnixMilli(), TotalInputTokens: 1000}
	sum := BuildLedger(LedgerInput{Now: now, Sessions: []model.SessionMeta{s}, SessionUsagePoints: map[string][]SessionUsagePoint{"s": {{Timestamp: old.UnixMilli(), InputTokens: 800}, {Timestamp: fresh.UnixMilli(), InputTokens: 200}}}})
	u := sum.UnlinkedSessions
	if u.ActiveDays != 2 || u.TotalTokens != 1000 || u.UnlocatedTokens != 0 {
		t.Fatalf("timeline: %+v", u)
	}
	for _, q := range u.Quotas {
		if q.ID == "claude_5h" && (q.UsedTokens != 200 || q.SessionsInWin != 1) {
			t.Fatalf("exact five hour usage: %+v", q)
		}
	}
	unknown := BuildLedger(LedgerInput{Now: now, Sessions: []model.SessionMeta{s}}).UnlinkedSessions
	if unknown.UnlocatedTokens != 1000 || unknown.ActiveDays != 0 || unknown.TodayUSD != 0 {
		t.Fatal("multi-day unknown usage was assigned invented dates")
	}
	s.CreatedAt = now.Add(-10 * time.Hour).UnixMilli()
	unknown = BuildLedger(LedgerInput{Now: now, Sessions: []model.SessionMeta{s}}).UnlinkedSessions
	for _, q := range unknown.Quotas {
		if q.ID == "claude_5h" && (q.UsedTokens != 0 || q.UncertainTokens != 1000) {
			t.Fatalf("unknown interval was prorated: %+v", q)
		}
	}
}

func TestLedgerInclusiveCacheAndExactGatewayWindows(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 37, 0, 0, time.UTC)
	earliest := now.Add(-5 * time.Hour).Add(time.Millisecond)
	w := GatewayWindow{Kind: "5h", AgentID: "claude", Model: "claude-sonnet-4-5", EarliestMs: earliest.UnixMilli(), Calls: 50_001, InputTokens: 1000, CacheReadTokens: 900, OutputTokens: 200, ReasoningTokens: 100}
	sum := BuildLedger(LedgerInput{Now: now, GatewayWindows: []GatewayWindow{w}, GatewayAggBuckets: []GatewayAggBucket{{HourBucketMs: earliest.Truncate(time.Hour).UnixMilli(), AgentID: "claude", Model: w.Model, Calls: 50_001, InputTokens: 1000, CacheReadTokens: 900, OutputTokens: 200, ReasoningTokens: 100}}})
	gw := sum.GatewayTotals
	if gw.TotalTokens != 1200 || gw.CacheHitRate != 90 {
		t.Fatalf("inclusive totals: %d hit=%v", gw.TotalTokens, gw.CacheHitRate)
	}
	for _, q := range gw.Quotas {
		if q.ID == "claude_5h" {
			if q.UsedTokens != 1200 || q.RequestsInWin != 50_001 || !q.ResetAt.Equal(earliest.Add(5*time.Hour)) {
				t.Fatalf("window truncated/prorated: %+v", q)
			}
		}
	}
}

func TestLedgerAllHistoryGatewayBucketsRemainComplete(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	b := make([]GatewayAggBucket, 4500)
	for i := range b {
		b[i] = GatewayAggBucket{HourBucketMs: now.Add(-time.Duration(i) * time.Hour).UnixMilli(), AgentID: "claude", Model: "claude-sonnet-4-5", Calls: 1, InputTokens: 1000}
	}
	sum := BuildLedger(LedgerInput{Now: now, GatewayAggBuckets: b})
	if sum.GatewayTotals.TotalGatewayCalls != 4500 || sum.UnlinkedGateway.TotalInputTokens != 4_500_000 || sum.TotalTokens != 0 {
		t.Fatal("historical gateway usage truncated or silently combined")
	}
}
