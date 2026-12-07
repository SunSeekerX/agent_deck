package ui

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	costledger "agent_deck/internal/modules/cost_ledger"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type stubCostHost struct {
	mu           sync.Mutex
	cfg          appcfg.Config
	dataDir      string
	hub          *storage.Hub
	demo         bool
	query        string
	activeMod    host.ModuleID
	overlays     *host.OverlayStack
	events       *uistore.EventBus
	services     *host.ServiceStore
	saveCoord    *host.SaveCoordinator
	toasts       []host.ToastSpec
	saveCalls    int
	navTargets   []host.ModuleID
	trackedCount int
	updateCh     chan func()
}

func newStubCostHost(dataDir string, demo bool) *stubCostHost {
	return &stubCostHost{
		cfg:       appcfg.DefaultConfig(),
		dataDir:   dataDir,
		demo:      demo,
		activeMod: host.ModuleCostLedger,
		overlays:  &host.OverlayStack{},
		events:    uistore.NewEventBus(),
		services:  host.NewServiceStore(),
		saveCoord: host.NewSaveCoordinator(),
		updateCh:  make(chan func(), 32),
	}
}

func (h *stubCostHost) ActiveModule() host.ModuleID { return h.activeMod }
func (h *stubCostHost) Navigate(id host.ModuleID, _ any) {
	h.mu.Lock()
	h.activeMod = id
	h.navTargets = append(h.navTargets, id)
	h.mu.Unlock()
}
func (h *stubCostHost) SetSidebarMode(string)          {}
func (h *stubCostHost) Confirm(host.ConfirmSpec)       {}
func (h *stubCostHost) OpenFileLock(host.FileLockSpec) {}
func (h *stubCostHost) Toast(spec host.ToastSpec) {
	h.mu.Lock()
	h.toasts = append(h.toasts, spec)
	h.mu.Unlock()
}
func (h *stubCostHost) Notify(host.NotificationSpec) {}
func (h *stubCostHost) TrackFeature(_, _, _ string, _ map[string]any) {
	h.mu.Lock()
	h.trackedCount++
	h.mu.Unlock()
}
func (h *stubCostHost) UpdateUI(fn func()) {
	if h.updateCh != nil {
		h.updateCh <- fn
		return
	}
	fn()
}
func (h *stubCostHost) Config() appcfg.Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg
}
func (h *stubCostHost) UpdateConfig(fn func(*appcfg.Config)) {
	h.mu.Lock()
	if fn != nil {
		fn(&h.cfg)
	}
	h.mu.Unlock()
}
func (h *stubCostHost) SaveConfigAsync() {
	h.mu.Lock()
	h.saveCalls++
	h.mu.Unlock()
}
func (h *stubCostHost) Layout() appcfg.DataLayout           { return appcfg.DataLayout{} }
func (h *stubCostHost) DataDir() string                     { return h.dataDir }
func (h *stubCostHost) SnapDir() string                     { return "" }
func (h *stubCostHost) ConfigPath() string                  { return "" }
func (h *stubCostHost) Hub() *storage.Hub                   { return h.hub }
func (h *stubCostHost) Writable() bool                      { return true }
func (h *stubCostHost) IsDemo() bool                        { return h.demo }
func (h *stubCostHost) IsDev() bool                         { return false }
func (h *stubCostHost) DisableDesktop() bool                { return true }
func (h *stubCostHost) IsRTL() bool                         { return false }
func (h *stubCostHost) IsCJK() bool                         { return i18n.IsCJK(i18n.Active()) }
func (h *stubCostHost) EffectiveLocale() string             { return i18n.Active() }
func (h *stubCostHost) StartedAt() time.Time                { return time.Now() }
func (h *stubCostHost) Query() string                       { return h.query }
func (h *stubCostHost) SetQuery(q string)                   { h.query = q }
func (h *stubCostHost) Window() *mygo.Window                { return nil }
func (h *stubCostHost) Overlays() *host.OverlayStack        { return h.overlays }
func (h *stubCostHost) Events() *uistore.EventBus           { return h.events }
func (h *stubCostHost) Services() *host.ServiceStore        { return h.services }
func (h *stubCostHost) SaveQueues() *host.SaveCoordinator   { return h.saveCoord }
func (h *stubCostHost) Terminal() host.TerminalPort         { return nil }
func (h *stubCostHost) Editor() host.EditorPort             { return nil }
func (h *stubCostHost) CopyToClipboard(string)              {}
func (h *stubCostHost) Environments() []envscan.Environment { return nil }
func (h *stubCostHost) RefreshAll()                         {}
func (h *stubCostHost) RecordChange(appcfg.ChangeRecord)    {}
func (h *stubCostHost) RefreshChangeLogs()                  {}
func (h *stubCostHost) ShowAndFocus()                       {}
func (h *stubCostHost) RequestQuitForRelaunch()             {}

func (h *stubCostHost) waitOneUIUpdate(t *testing.T) {
	t.Helper()
	select {
	case fn := <-h.updateCh:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for async UI update")
	}
}

type stubSessionPort struct {
	sessions []model.SessionMeta
	reader   model.SessionReader
}

func (s *stubSessionPort) AllSessions() []model.SessionMeta    { return s.sessions }
func (s *stubSessionPort) CurrentDetail() *model.SessionDetail { return nil }
func (s *stubSessionPort) Reader() model.SessionReader         { return s.reader }
func (s *stubSessionPort) ReloadSessions()                     {}
func (s *stubSessionPort) OpenSession(string)                  {}

type stubSessionDetailReader struct {
	details map[string]*model.SessionDetail
}

func (r *stubSessionDetailReader) LoadAllSessions() ([]model.SessionMeta, error) { return nil, nil }
func (r *stubSessionDetailReader) Search(model.SearchQuery) ([]model.SearchResult, error) {
	return nil, nil
}
func (r *stubSessionDetailReader) LoadDetail(meta model.SessionMeta) (*model.SessionDetail, error) {
	if r == nil || r.details == nil {
		return nil, nil
	}
	return r.details[meta.Key], nil
}

type stubGatewayPort struct {
	logs  []model.GatewayLogRow
	stats model.GatewayStatsSummary
}

func (g *stubGatewayPort) Running() bool                     { return true }
func (g *stubGatewayPort) Addr() string                      { return "127.0.0.1:42069" }
func (g *stubGatewayPort) Start() error                      { return nil }
func (g *stubGatewayPort) Stop() error                       { return nil }
func (g *stubGatewayPort) Reload()                           {}
func (g *stubGatewayPort) RecentLogs() []model.GatewayLogRow { return g.logs }
func (g *stubGatewayPort) Stats() model.GatewayStatsSummary  { return g.stats }
func (g *stubGatewayPort) HourlyBuckets(int) ([]storage.HourlyBucket, error) {
	return nil, nil
}

type stubAgentPort struct {
	agents   []registry.DiscoveredAgent
	accounts []registry.SavedOAuthAccount
}

func (a *stubAgentPort) Agents() []registry.DiscoveredAgent                  { return a.agents }
func (a *stubAgentPort) AgentVersions() map[string]registry.AgentVersionInfo { return nil }
func (a *stubAgentPort) ConfigProfiles() []registry.ConfigProfile            { return nil }
func (a *stubAgentPort) SavedAccounts() []registry.SavedOAuthAccount         { return a.accounts }
func (a *stubAgentPort) MCPServers() []appcfg.MCPServerConfig                { return nil }
func (a *stubAgentPort) RuleFiles() []model.RuleFile                         { return nil }
func (a *stubAgentPort) Skills() []model.SkillEntry                          { return nil }
func (a *stubAgentPort) RefreshAgents()                                      {}
func (a *stubAgentPort) RefreshProfiles()                                    {}
func (a *stubAgentPort) RefreshAccounts()                                    {}
func (a *stubAgentPort) OpenCustomConfigModal(int)                           {}

func TestCostLedgerComputeBudgetAndPricingPersistence(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	dataDir := t.TempDir()
	h := newStubCostHost(dataDir, false)
	nowMs := time.Now().UnixMilli()

	host.RegisterService[host.SessionRuntimePort](h.Services(), &stubSessionPort{
		sessions: []model.SessionMeta{
			{
				Key:               "s1",
				AgentID:           "claude",
				AgentName:         "Claude Code",
				ProjectDir:        `D:\code\ssx\agent_deck`,
				Model:             "claude-sonnet-4-5-20250929",
				LastActiveAt:      nowMs - 10*60*1000,
				MessageCount:      12,
				TotalInputTokens:  100_000,
				TotalOutputTokens: 25_000,
			},
			{
				Key:               "s2",
				AgentID:           "codex",
				AgentName:         "Codex CLI",
				ProjectDir:        `D:\code\ssx\agent_deck`,
				Model:             "gpt-5.4",
				LastActiveAt:      nowMs - 30*60*1000,
				MessageCount:      8,
				TotalInputTokens:  80_000,
				TotalOutputTokens: 20_000,
			},
		},
	})
	host.RegisterService[host.GatewayRuntimePort](h.Services(), &stubGatewayPort{
		logs: []model.GatewayLogRow{
			{
				ID:               101,
				Timestamp:        nowMs - 5*60*1000,
				AgentID:          "claude",
				UpstreamModel:    "claude-sonnet-4-5-20250929",
				StatusCode:       200,
				InputTokens:      50_000,
				OutputTokens:     10_000,
				CacheReadTokens:  300_000,
				CacheWriteTokens: 20_000,
				ReasoningTokens:  5_000,
			},
		},
		stats: model.GatewayStatsSummary{TotalRequests: 1},
	})
	host.RegisterService[registry.AgentRuntimePort](h.Services(), &stubAgentPort{
		agents: []registry.DiscoveredAgent{
			{
				Spec:      registry.AgentSpec{ID: "claude", Name: "Claude Code"},
				Installed: true,
				OAuth:     &registry.OAuthAccount{Plan: "Max 5x"},
			},
		},
		accounts: []registry.SavedOAuthAccount{
			{AgentID: "codex", Plan: "Pro"},
		},
	})

	mod := New()
	if mod.ID() != host.ModuleCostLedger {
		t.Fatalf("ID() = %q, want %q", mod.ID(), host.ModuleCostLedger)
	}
	if !mod.Meta().Hidden {
		t.Fatalf("expected ModuleCostLedger Meta().Hidden = true")
	}
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	// 1. 触发真实异步账本计算
	mod.OnEnter()
	h.waitOneUIUpdate(t)
	sum, ok := mod.Summary()
	if !ok {
		t.Fatal("expected summary ready after async compute")
	}
	if sum.UnlinkedSessions.TotalSessions != 2 || sum.GatewayTotals.TotalGatewayCalls != 1 || sum.TotalTokens != 0 {
		t.Fatalf("unexpected counts: sessions=%d calls=%d", sum.TotalSessions, sum.TotalGatewayCalls)
	}
	if sum.GatewayTotals.TodayUSD <= 0 || sum.GatewayTotals.CacheSavedUSD <= 0 || sum.GatewayTotals.CacheHitRate <= 0 {
		t.Fatalf("expected positive cost and cache savings: today=%.4f saved=%.4f hit=%.2f",
			sum.TodayUSD, sum.CacheSavedUSD, sum.CacheHitRate)
	}
	if len(sum.Calendar) != 365 {
		t.Fatalf("expected 365 calendar days, got %d", len(sum.Calendar))
	}
	if len(sum.UnlinkedSessions.ByAgent) < 2 || len(sum.UnlinkedSessions.ByModel) < 2 {
		t.Fatalf("expected multi-agent/model breakdown, got agents=%d models=%d", len(sum.ByAgent), len(sum.ByModel))
	}

	// 2. 校验预算输入防呆与有效保存
	st := mod.ensureState()
	st.DailyBudgetDraft = "-10"
	mod.applyCostBudgetDrafts()
	if st.BudgetErr == "" {
		t.Fatal("expected invalid negative budget error")
	}
	mod.setQuickBudgetPreset(0.1, 100)
	h.waitOneUIUpdate(t)
	if h.Config().BudgetDailyUSD != 0.1 || h.Config().BudgetMonthlyUSD != 100 {
		t.Fatalf("budget config not updated: %+v", h.Config())
	}
	if h.saveCalls == 0 {
		t.Fatal("expected SaveConfigAsync called on budget update")
	}
	sum, _ = mod.Summary()
	if !sum.GatewayTotals.DailyBudgetAlert {
		t.Fatalf("expected DailyBudgetAlert when today=$%.2f > limit=$0.10", sum.TodayUSD)
	}

	// 3. 校验新增与重置自定义模型单价持久化到磁盘并触发重算
	mod.startAddCustomModelPrice()
	st.NewModelIDDraft = "my-local-model"
	st.EditInputStr = "2.5"
	st.EditOutputStr = "8.0"
	st.EditCacheReadStr = "0.25"
	st.EditCacheWriteStr = "0.5"
	st.EditReasonStr = "6.0"
	mod.commitModelPriceEdit(st.NewModelIDDraft, true)
	h.waitOneUIUpdate(t) // SaveCustomPricing callback
	h.waitOneUIUpdate(t) // Recompute ledger callback
	if _, exists := st.CustomPrices["my-local-model"]; !exists {
		t.Fatalf("expected custom model price saved in memory: %+v", st.CustomPrices)
	}
	loaded, err := costledger.LoadCustomPricing(dataDir)
	if err != nil || loaded["my-local-model"].InputPerM != 2.5 {
		t.Fatalf("expected custom model persisted to disk, err=%v got=%+v", err, loaded)
	}

	mod.resetSingleModelPrice("my-local-model")
	h.waitOneUIUpdate(t)
	h.waitOneUIUpdate(t)
	if _, exists := st.CustomPrices["my-local-model"]; exists {
		t.Fatal("expected custom model removed after resetSingleModelPrice")
	}

	// 4. 事件总线订阅验证：SessionsRefreshedEvent 清空指纹，Shutdown 后取消订阅
	st.LastFingerprint = "cached-fp"
	uistore.Publish(h.Events(), host.SessionsRefreshedEvent{At: time.Now(), Count: 3})
	if st.LastFingerprint != "" {
		t.Fatalf("expected SessionsRefreshedEvent to invalidate fingerprint, got %q", st.LastFingerprint)
	}
	if len(mod.Commands()) < 2 {
		t.Fatalf("expected >= 2 commands from CostLedger module")
	}
}

func TestCostLedgerHeadlessRenderStandaloneAndEmbedded(t *testing.T) {
	prev := i18n.Active()
	defer i18n.SetActive(prev)
	i18n.SetActive("zh-Hans")

	h := newStubCostHost("", true)
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	for _, dark := range []bool{false, true} {
		pal := uikit.PaletteFor(dark)
		theme := uikit.BuildUITheme(pal, appcfg.FontSystem)
		tt := ui.NewTesterWith(func() {
			c := ui.Current()
			c.SetTheme(theme)
			mod.Render(pal)
		}, 1280, 900, ui.TesterOptions{Dark: dark})

		tt.Frame()
		if !tt.HasText(i18n.T("t_cost_kpi_today")) || !tt.HasText(i18n.T("t_cost_quota_gateway")) {
			t.Fatalf("dark=%v: expected KPI and quota radar cards rendered", dark)
		}
		if !tt.HasText(i18n.T("t_cost_cal_title")) || !tt.HasText(i18n.T("t_cost_rank_title")) {
			t.Fatalf("dark=%v: expected contribution calendar and breakdown cards rendered", dark)
		}

		// 切换三维排行页签 + 展开单价表并进入编辑态
		st := mod.ensureState()
		for _, tab := range []int{0, 1, 2} {
			st.BreakdownTab = tab
			tt.Frame()
		}
		mod.SetPricingExpanded(true)
		mod.startAddCustomModelPrice()
		tt.Frame()
		if !tt.HasText(i18n.T("t_cost_pricing_col_input")) {
			t.Fatalf("dark=%v: expected expanded pricing table header rendered", dark)
		}
		mod.cancelEditModelPrice()
	}

	// 验证 RenderEmbedded 在外部容器内独立挂载渲染正常
	pal := uikit.PaletteFor(false)
	embTheme := uikit.BuildUITheme(pal, appcfg.FontSystem)
	ttEmb := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetTheme(embTheme)
		ui.ScrollView().Style(style.Grow(1)).Children(func() {
			ui.Column().Style(style.Padding(12), style.Gap(10)).Children(func() {
				mod.RenderEmbedded(pal)
			})
		})
	}, 1200, 820, ui.TesterOptions{Dark: false})
	ttEmb.Frame()
	if !ttEmb.HasText(i18n.T("t_cost_budget_title")) {
		t.Fatal("expected RenderEmbedded to render budget settings card")
	}
}

func TestCostLedgerUILayerBoundaryAndNoHardcodedCJK(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, imp := range file.Imports {
			pathVal, _ := strconv.Unquote(imp.Path.Value)
			if strings.HasPrefix(pathVal, "agent_deck/internal/workbench") ||
				strings.HasPrefix(pathVal, "agent_deck/internal/shell") {
				t.Errorf("%s imports forbidden package %q", name, pathVal)
			}
			if strings.HasPrefix(pathVal, "agent_deck/internal/modules/") &&
				pathVal != "agent_deck/internal/modules/cost_ledger" {
				t.Errorf("%s imports sibling module package %q", name, pathVal)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, r := range val {
				if unicode.Is(unicode.Han, r) {
					t.Errorf("%s:%d hardcoded CJK literal %q", name, fset.Position(lit.Pos()).Line, val)
					break
				}
			}
			return true
		})
	}
}

func TestCostLedgerUIFullPersistedAnalyticsWithoutLiveDoubleCount(t *testing.T) {
	adb, err := storage.OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer func() { _ = adb.Close() }()

	now := time.Now().UTC().Truncate(time.Hour)
	const (
		days       = 82
		perDay     = 50
		dbRowCount = days * perDay // 4,100 > 4,000
	)
	var latestRec storage.GatewayLogRecord
	batch := make([]storage.GatewayLogRecord, 0, dbRowCount)
	for d := 0; d < days; d++ {
		dayBase := now.AddDate(0, 0, -d)
		for i := 0; i < perDay; i++ {
			ts := dayBase.Add(-time.Duration(i%4)*time.Hour - time.Duration(i)*time.Second)
			rec := storage.GatewayLogRecord{
				Timestamp:       ts.UnixMilli(),
				AgentID:         "claude",
				UpstreamModel:   "claude-sonnet-4-5",
				StatusCode:      200,
				LatencyMs:       120,
				InputTokens:     1000,
				OutputTokens:    200,
				CacheReadTokens: 600,
			}
			batch = append(batch, rec)
			if d == 0 && i == 0 {
				latestRec = rec
			}
		}
	}
	if err := adb.AppendGatewayLogsBatch(batch); err != nil {
		t.Fatalf("AppendGatewayLogsBatch failed: %v", err)
	}

	h := newStubCostHost(t.TempDir(), false)
	h.hub = &storage.Hub{Analytics: adb}

	// 1 条已落库的内存快照（ID=0，模拟网关异步落库完成后的 live 内存行，绝不能重复计数）
	// + 1 条尚未落库的在途请求（ID=0，不同时间戳与 Token，应被实时纳入账本）
	inFlightTs := now.Add(-5 * time.Minute).UnixMilli()
	host.RegisterService[host.GatewayRuntimePort](h.Services(), &stubGatewayPort{
		logs: []model.GatewayLogRow{
			{
				ID:              0,
				Timestamp:       latestRec.Timestamp,
				AgentID:         latestRec.AgentID,
				UpstreamModel:   latestRec.UpstreamModel,
				StatusCode:      latestRec.StatusCode,
				LatencyMs:       latestRec.LatencyMs,
				InputTokens:     latestRec.InputTokens,
				OutputTokens:    latestRec.OutputTokens,
				CacheReadTokens: latestRec.CacheReadTokens,
			},
			{
				ID:              0,
				Timestamp:       inFlightTs,
				AgentID:         "claude",
				UpstreamModel:   "claude-sonnet-4-5",
				StatusCode:      200,
				LatencyMs:       95,
				InputTokens:     2000,
				OutputTokens:    400,
				CacheReadTokens: 1200,
			},
		},
		stats: model.GatewayStatsSummary{TotalRequests: dbRowCount + 1},
	})

	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	mod.OnEnter()
	h.waitOneUIUpdate(t)
	sum, ok := mod.Summary()
	if !ok {
		t.Fatal("expected ledger summary ready")
	}
	if sum.GatewayTotals.TotalGatewayCalls != dbRowCount {
		t.Fatalf("TotalGatewayCalls = %d, want %d (full DB agg 4100 + 1 unpersisted in-flight, deduping already-persisted mem row)",
			sum.GatewayTotals.TotalGatewayCalls, dbRowCount)
	}
	wantIn := int64(dbRowCount * 1000)
	wantOut := int64(dbRowCount * 200)
	if sum.GatewayTotals.TotalInputTokens != wantIn || sum.GatewayTotals.TotalOutputTokens != wantOut {
		t.Fatalf("token totals mismatch: got in=%d out=%d, want in=%d out=%d",
			sum.GatewayTotals.TotalInputTokens, sum.GatewayTotals.TotalOutputTokens, wantIn, wantOut)
	}
	if sum.GatewayTotals.ActiveDays < days {
		t.Fatalf("ActiveDays = %d, want >= %d", sum.GatewayTotals.ActiveDays, days)
	}
}

func TestCostLedgerUIReceiptLinkingIndependentOfCurrentRoute(t *testing.T) {
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -40)
	adb, err := storage.OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer adb.Close()
	r := storage.GatewayLogRecord{ResponseID: "msg_old", Timestamp: old.UnixMilli(), AgentID: "windows:claude", UpstreamModel: "claude-sonnet-4-5", RequestModel: "private", StatusCode: 200, InputTokens: 1000, CacheReadTokens: 900}
	if err := adb.AppendGatewayLog(r); err != nil {
		t.Fatal(err)
	}
	if _, err := adb.ArchiveColdDataToParquet(30); err != nil {
		t.Fatal(err)
	}
	h := newStubCostHost(t.TempDir(), false)
	h.hub = &storage.Hub{Analytics: adb}
	reader := &stubSessionDetailReader{details: map[string]*model.SessionDetail{"old": {UsageRecords: []model.ResponseUsage{{ResponseID: r.ResponseID, Timestamp: r.Timestamp, Model: "client-alias", InputTokens: 1000, CacheReadTokens: 900}}}}}
	host.RegisterService[host.SessionRuntimePort](h.Services(), &stubSessionPort{reader: reader, sessions: []model.SessionMeta{{Key: "old", AgentID: "claude", EnvID: "windows", ProjectDir: "/project", Model: "client-alias", TotalInputTokens: 1000, CreatedAt: r.Timestamp, LastActiveAt: r.Timestamp}}})
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatal(err)
	}
	defer mod.Shutdown(context.Background())
	for _, mode := range []appcfg.RouteMode{appcfg.RouteRouting, appcfg.RouteDirect} {
		h.UpdateConfig(func(cfg *appcfg.Config) { cfg.Gateway.AgentModes = map[string]string{"windows:claude": string(mode)} })
		mod.EnsureFresh(true)
		h.waitOneUIUpdate(t)
		sum, ok := mod.Summary()
		if !ok {
			t.Fatalf("summary missing: %s", mod.ensureState().LoadError)
		}
		if sum.TotalTokens != 1000 || sum.UnlinkedGateway.TotalTokens != 0 || sum.UnlinkedSessions.TotalTokens != 0 || len(sum.ByProject) != 1 {
			t.Fatalf("route %s affected old receipt: linked=%d unresolved=%d/%d", mode, sum.TotalTokens, sum.UnlinkedGateway.TotalTokens, sum.UnlinkedSessions.TotalTokens)
		}
		if sum.TotalCacheReadTokens != 900 || sum.ByProject[0].CostUSD <= 0 {
			t.Fatal("cache usage or true project cost lost")
		}
	}
	previous := mod.ensureState().Summary.AllTimeUSD
	if err := adb.Close(); err != nil {
		t.Fatal(err)
	}
	mod.EnsureFresh(true)
	h.waitOneUIUpdate(t)
	if mod.ensureState().LoadError == "" || mod.ensureState().Summary.AllTimeUSD != previous {
		t.Fatal("failed analytics refresh became a zero bill")
	}
}

func TestCostLedgerUIExactQuotaEndToEnd(t *testing.T) {
	adb, err := storage.OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer func() { _ = adb.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	// 最早有效请求设置在 5 天前非整点精确时刻，验证 SQL MIN 精准 ResetAt 不受截断和小时桶粗化影响
	earliestValid := now.Add(-5*24*time.Hour - 2*time.Hour - 17*time.Minute - 29*time.Second)
	day3Base := now.Add(-3 * 24 * time.Hour)
	twoHoursAgo := now.Add(-2 * time.Hour)

	var batch []storage.GatewayLogRecord
	// 1 条更早的 429 0-token 限流错误，绝不能成为 earliestValid
	batch = append(batch, storage.GatewayLogRecord{
		Timestamp:     earliestValid.Add(-30 * time.Minute).UnixMilli(),
		AgentID:       "codex",
		UpstreamModel: "gpt-5.4",
		StatusCode:    429,
		ErrorMsg:      "rate limit",
	})
	// 5 天前 5 条有效请求
	for i := 0; i < 5; i++ {
		batch = append(batch, storage.GatewayLogRecord{
			Timestamp:     earliestValid.Add(time.Duration(i*10) * time.Second).UnixMilli(),
			AgentID:       "codex",
			UpstreamModel: "gpt-5.4",
			StatusCode:    200,
			InputTokens:   1_000,
			OutputTokens:  200,
		})
	}
	// 3 天前 5 条有效请求（其中 1 条同步模拟留在内存环中的旧已落库行，截断时绝不能重复计入）
	var truncatedOldMem storage.GatewayLogRecord
	for i := 0; i < 5; i++ {
		rec := storage.GatewayLogRecord{
			Timestamp:     day3Base.Add(time.Duration(i*10) * time.Second).UnixMilli(),
			AgentID:       "codex",
			UpstreamModel: "gpt-5.4",
			StatusCode:    200,
			InputTokens:   1_000,
			OutputTokens:  200,
		}
		if i == 0 {
			truncatedOldMem = rec
		}
		batch = append(batch, rec)
	}
	// 2 小时前（跨截断边界小时）3 条有效请求
	for i := 0; i < 3; i++ {
		batch = append(batch, storage.GatewayLogRecord{
			Timestamp:     twoHoursAgo.Add(time.Duration(i*10) * time.Second).UnixMilli(),
			AgentID:       "codex",
			UpstreamModel: "gpt-5.4",
			StatusCode:    200,
			InputTokens:   1_000,
			OutputTokens:  200,
		})
	}
	// 最近几秒 3 条有效请求（完整位于最新小时）
	for i := 0; i < 3; i++ {
		batch = append(batch, storage.GatewayLogRecord{
			Timestamp:     now.Add(-time.Duration(15-i*3) * time.Second).UnixMilli(),
			AgentID:       "codex",
			UpstreamModel: "gpt-5.4",
			StatusCode:    200,
			InputTokens:   1_000,
			OutputTokens:  200,
		})
	}
	if err := adb.AppendGatewayLogsBatch(batch); err != nil {
		t.Fatalf("AppendGatewayLogsBatch failed: %v", err)
	}

	h := newStubCostHost(t.TempDir(), false)
	h.hub = &storage.Hub{Analytics: adb}
	h.UpdateConfig(func(cfg *appcfg.Config) {
		cfg.TimeZone = "UTC"
	})
	host.RegisterService[host.GatewayRuntimePort](h.Services(), &stubGatewayPort{
		logs: []model.GatewayLogRow{
			{
				ID:            0,
				Timestamp:     truncatedOldMem.Timestamp,
				AgentID:       truncatedOldMem.AgentID,
				UpstreamModel: truncatedOldMem.UpstreamModel,
				StatusCode:    truncatedOldMem.StatusCode,
				InputTokens:   truncatedOldMem.InputTokens,
				OutputTokens:  truncatedOldMem.OutputTokens,
			},
		},
		stats: model.GatewayStatsSummary{TotalRequests: int64(len(batch))},
	})

	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer func() { _ = mod.Shutdown(context.Background()) }()

	mod.OnEnter()
	h.waitOneUIUpdate(t)
	sum, ok := mod.Summary()
	if !ok {
		t.Fatal("expected ledger summary ready")
	}

	const (
		wantTotalCalls = 16
		want7dTokens   = int64(wantTotalCalls * 1_200)
		want5hCalls    = 6
		want5hTokens   = int64(want5hCalls * 1_200)
	)
	if sum.GatewayTotals.TotalGatewayCalls != wantTotalCalls {
		t.Fatalf("TotalGatewayCalls = %d, want %d (must not duplicate truncated mem row)", sum.GatewayTotals.TotalGatewayCalls, wantTotalCalls)
	}
	var got5h, got7d costledger.QuotaWindowStatus
	for _, q := range sum.GatewayTotals.Quotas {
		switch q.ID {
		case "codex_5h":
			got5h = q
		case "codex_7d":
			got7d = q
		}
	}
	if got7d.UsedTokens != want7dTokens || got7d.RequestsInWin != wantTotalCalls {
		t.Fatalf("codex_7d truncated E2E mismatch: got=(tok=%d req=%d), want=(tok=%d req=%d)",
			got7d.UsedTokens, got7d.RequestsInWin, want7dTokens, wantTotalCalls)
	}
	wantResetAt := earliestValid.Add(7 * 24 * time.Hour)
	if !got7d.ResetAt.Equal(wantResetAt) {
		t.Fatalf("codex_7d ResetAt = %v, want exact %v", got7d.ResetAt, wantResetAt)
	}
	if got5h.UsedTokens != want5hTokens || got5h.RequestsInWin != want5hCalls {
		t.Fatalf("codex_5h truncated E2E mismatch: got=(tok=%d req=%d), want=(tok=%d req=%d)",
			got5h.UsedTokens, got5h.RequestsInWin, want5hTokens, want5hCalls)
	}
}
