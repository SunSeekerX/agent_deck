package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/telemetry"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	costledger "agent_deck/internal/modules/cost_ledger"
)

const (
	// maxSessionDetailLoadCount 限制单次后台账本计算惰性读取的本地会话详情上限，兼顾跨天/5h 精准度与流畅度。
	maxSessionDetailLoadCount = 64
	// maxSessionDetailFileBytes 限制单次惰性读取的单个会话源文件大小上限（20MB），避免超大历史文件阻塞。
	maxSessionDetailFileBytes = 20 * 1024 * 1024
	// usagePointsKVNamespace 持久化缓存已提取的轻量会话用量时间点，避免重复打开账本重解析 64 份完整详情。
	usagePointsKVNamespace = "cusage"
	// usagePointsKVKeyPrefixV2 为按稳定会话键原地覆盖的持久化用量点键前缀。
	usagePointsKVKeyPrefixV2 = "cost_pts:v2:"
	// usagePointsKVSchemaVer 标识持久化用量点信封结构体版本。
	usagePointsKVSchemaVer = 2
	// usagePointsLegacyCleanupMark 标记旧格式 @mtime:size:v1 历史垃圾键已完成一次性幂等清理。
	usagePointsLegacyCleanupMark = "_meta:legacy_v1_cleaned_v2"
	// maxInMemoryUsageCacheEntries 限制内存中缓存的会话用量点条目数上限。
	maxInMemoryUsageCacheEntries = 256
)

type costLedgerFastKey struct {
	hasSessVer    bool
	sessVer       uint64
	hasGwRev      bool
	gwRev         uint64
	budgetDaily   float64
	budgetMonthly float64
	timeZone      string
	customLen     int
	pricingVer    uint64
	dayYMD        int
	retryNonce    uint64
}

type usagePointCacheKey struct {
	key         string
	sourceMtime int64
	sourceSize  int64
}

// costLedgerUIState 承载 AI 效能账本、缓存收益、5h/7d 配额雷达、贡献日历与可编辑单价表的视图状态。
type costLedgerUIState struct {
	// 账本汇总缓存与后台异步重算控制（热路径零磁盘 I/O 与零 O(N) 扫描）
	Summary                  costledger.LedgerSummary
	HasSummary               bool
	Loading                  bool
	LastComputedAt           time.Time
	LastFingerprint          string
	lastFastKey              costLedgerFastKey
	hasFastKey               bool
	LastAttemptedFingerprint string
	LastFailedFingerprint    string
	lastFailedFastKey        costLedgerFastKey
	hasFailedFastKey         bool
	LastFailedAt             time.Time
	RetryNonce               uint64
	computeAttempts          atomic.Uint64
	PricingVersion           uint64
	ComputeRunner            uistore.LatestRunner
	SourceTab                int
	LoadError                string
	PricingRunner            uistore.LatestRunner

	// 紧凑会话用量时间点内存缓存（按 key + mtime + size 索引）
	usageCacheMu    sync.Mutex
	usageCache      map[usagePointCacheKey][]costledger.SessionUsagePoint
	legacyCleanupMu sync.Mutex
	legacyKVCleaned bool

	// 用户自定义模型单价覆盖状态（<dataDir>/config/model_pricing.json）
	CustomPricesLoaded bool
	CustomPrices       map[string]costledger.ModelPrice
	PricingExpanded    bool
	PricingSearch      string
	AddingCustomModel  bool
	EditingModel       string
	NewModelIDDraft    string
	EditInputStr       string
	EditOutputStr      string
	EditCacheReadStr   string
	EditCacheWriteStr  string
	EditReasonStr      string
	PricingErr         string
	PricingSaving      bool

	// 日/月预算红线输入草稿（双向绑定 Config.BudgetDailyUSD / Config.BudgetMonthlyUSD）
	DailyBudgetDraft   string
	MonthlyBudgetDraft string
	BudgetDraftSynced  bool
	BudgetSyncSeq      uint64
	BudgetErr          string

	// 三维消耗排行子页签：0=按 Agent, 1=按模型, 2=按项目
	BreakdownTab int

	// 年度贡献热力日历悬停日期下标（-1 表示未悬停）
	HoverDayIndex int
}

// ensureState 惰性初始化并返回费用账本视图状态。
func (m *Module) ensureState() *costLedgerUIState {
	if m.state == nil {
		m.state = &costLedgerUIState{
			HoverDayIndex: -1,
			CustomPrices:  map[string]costledger.ModelPrice{},
		}
	}
	if m.state.CustomPrices == nil {
		m.state.CustomPrices = map[string]costledger.ModelPrice{}
	}
	if !m.state.BudgetDraftSynced {
		m.syncBudgetDraftsFromConfig()
	}
	return m.state
}

func (m *Module) syncBudgetDraftsFromConfig() {
	st := m.state
	if st == nil {
		return
	}
	cfg := m.config()
	st.DailyBudgetDraft = formatBudgetDraft(cfg.BudgetDailyUSD)
	st.MonthlyBudgetDraft = formatBudgetDraft(cfg.BudgetMonthlyUSD)
	st.BudgetDraftSynced = true
	st.BudgetSyncSeq++
	st.BudgetErr = ""
}

func formatBudgetDraft(v float64) string {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatPriceInput(v float64) string {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatUSD(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return "$0.00"
	}
	if v < 0.01 {
		return fmt.Sprintf("$%.4f", v)
	}
	if v < 100 {
		return fmt.Sprintf("$%.2f", v)
	}
	return fmt.Sprintf("$%.1f", v)
}

func formatQuotaResetDuration(d time.Duration) string {
	if d <= 0 {
		return "0m"
	}
	if d < time.Minute {
		return "<1m"
	}
	totalMins := int(d.Minutes())
	days := totalMins / (60 * 24)
	hrs := (totalMins % (60 * 24)) / 60
	mins := totalMins % 60
	if days > 0 {
		if hrs > 0 {
			return fmt.Sprintf("%dd %dh", days, hrs)
		}
		return fmt.Sprintf("%dd", days)
	}
	if hrs > 0 {
		if mins > 0 {
			return fmt.Sprintf("%dh %dm", hrs, mins)
		}
		return fmt.Sprintf("%dh", hrs)
	}
	return fmt.Sprintf("%dm", mins)
}

func (m *Module) runtimeSessions() []model.SessionMeta {
	if svc, ok := host.UseService[host.SessionRuntimePort](m.host); ok && svc != nil {
		return svc.AllSessions()
	}
	return nil
}

func (m *Module) runtimeSessionReader() model.SessionReader {
	if svc, ok := host.UseService[host.SessionRuntimePort](m.host); ok && svc != nil {
		return svc.Reader()
	}
	return nil
}

func (m *Module) runtimeGatewayLogsAndStats() ([]model.GatewayLogRow, model.GatewayStatsSummary) {
	if svc, ok := host.UseService[host.GatewayRuntimePort](m.host); ok && svc != nil {
		return svc.RecentLogs(), svc.Stats()
	}
	return nil, model.GatewayStatsSummary{}
}

func (m *Module) buildFastLedgerKey(st *costLedgerUIState, cfg appcfg.Config) costLedgerFastKey {
	y, mo, d := time.Now().In(cfg.EffectiveLocation()).Date()
	fk := costLedgerFastKey{
		budgetDaily:   cfg.BudgetDailyUSD,
		budgetMonthly: cfg.BudgetMonthlyUSD,
		timeZone:      cfg.NormalizedTimeZone(),
		customLen:     len(st.CustomPrices),
		pricingVer:    st.PricingVersion,
		dayYMD:        y*10000 + int(mo)*100 + d,
		retryNonce:    st.RetryNonce,
	}
	if svc, ok := host.UseService[host.SessionRuntimePort](m.host); ok && svc != nil {
		if vp, ok := svc.(host.SessionVersionProvider); ok {
			fk.hasSessVer = true
			fk.sessVer = vp.SessionsVersion()
		}
	} else {
		fk.hasSessVer = true
	}
	if svc, ok := host.UseService[host.GatewayRuntimePort](m.host); ok && svc != nil {
		if rp, ok := svc.(host.GatewayRevisionProvider); ok {
			fk.hasGwRev = true
			fk.gwRev = rp.GatewayStatsRevision()
		}
	} else {
		fk.hasGwRev = true
	}
	return fk
}

// costLedgerFingerprint 以 O(1) 轻量摘要判定账本是否需要触发异步重算：
// 优先消费 SessionVersionProvider / GatewayRevisionProvider 零拷贝版本号，避免每帧深拷贝全量会话与网关流水。
func (m *Module) costLedgerFingerprint(st *costLedgerUIState) string {
	cfg := m.config()
	fk := m.buildFastLedgerKey(st, cfg)

	var sessPart string
	if fk.hasSessVer {
		sessPart = "v" + strconv.FormatUint(fk.sessVer, 10)
	} else {
		allSessions := m.runtimeSessions()
		sessN := len(allSessions)
		var firstSessKey, lastSessKey string
		var firstSessAt, lastSessAt int64
		if sessN > 0 {
			firstSessKey = allSessions[0].Key
			firstSessAt = allSessions[0].LastActiveAt
			lastSessKey = allSessions[sessN-1].Key
			lastSessAt = allSessions[sessN-1].LastActiveAt
		}
		sessPart = fmt.Sprintf("%d|%s|%d|%s|%d", sessN, firstSessKey, firstSessAt, lastSessKey, lastSessAt)
	}

	var gwPart string
	if fk.hasGwRev {
		gwPart = "v" + strconv.FormatUint(fk.gwRev, 10)
	} else {
		gwLogs, gwStats := m.runtimeGatewayLogsAndStats()
		gwN := len(gwLogs)
		var firstGwID, firstGwAt int64
		if gwN > 0 {
			firstGwID = gwLogs[0].ID
			firstGwAt = gwLogs[0].Timestamp
		}
		gwPart = fmt.Sprintf("%d|%d|%d|%d", gwN, firstGwID, firstGwAt, gwStats.TotalRequests)
	}

	return fmt.Sprintf(
		"%s||%s||%.4f|%.4f|%s|%d|%d|%d|%d",
		sessPart, gwPart,
		cfg.BudgetDailyUSD, cfg.BudgetMonthlyUSD,
		cfg.NormalizedTimeZone(), len(st.CustomPrices), st.PricingVersion, fk.dayYMD, st.RetryNonce,
	)
}

func (m *Module) collectActiveAgentsAndPlans() ([]string, map[string]string) {
	seen := map[string]bool{}
	var active []string
	plans := map[string]string{}
	add := func(id, plan string) {
		norm := strings.ToLower(strings.TrimSpace(id))
		if norm == "" {
			return
		}
		if !seen[norm] {
			seen[norm] = true
			active = append(active, norm)
		}
		if p := strings.TrimSpace(plan); p != "" && plans[norm] == "" {
			plans[norm] = p
		}
	}
	if agentSvc, ok := host.UseService[registry.AgentRuntimePort](m.host); ok && agentSvc != nil {
		for _, ag := range agentSvc.Agents() {
			if !ag.Installed {
				continue
			}
			plan := ""
			if ag.OAuth != nil {
				plan = ag.OAuth.Plan
			}
			add(ag.Spec.ID, plan)
		}
		for _, acc := range agentSvc.SavedAccounts() {
			add(acc.AgentID, acc.Plan)
		}
	}
	return active, plans
}

func cloneCustomPricingMap(src map[string]costledger.ModelPrice) map[string]costledger.ModelPrice {
	if len(src) == 0 {
		return map[string]costledger.ModelPrice{}
	}
	out := make(map[string]costledger.ModelPrice, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

type costComputeResult struct {
	err          error
	summary      costledger.LedgerSummary
	fingerprint  string
	fastKey      costLedgerFastKey
	loadedCustom bool
	customPrices map[string]costledger.ModelPrice
}

// RetryLoad 显式递增重试序号、清除失败指纹并重新触发账本查询。
func (m *Module) RetryLoad() {
	st := m.ensureState()
	st.RetryNonce++
	st.LoadError = ""
	st.LastFailedFingerprint = ""
	st.hasFailedFastKey = false
	m.EnsureFresh(true)
	m.summaryRev.Bump()
}

// isCurrentInputFailed 判断当前输入版本是否已经失败，供视图层决定展示错误卡片而绝不自动循环重查。
func (m *Module) isCurrentInputFailed(st *costLedgerUIState) bool {
	if st == nil || st.LoadError == "" || st.LastFailedFingerprint == "" {
		return false
	}
	cfg := m.config()
	fastKey := m.buildFastLedgerKey(st, cfg)
	if st.hasFailedFastKey && fastKey.hasSessVer && fastKey.hasGwRev && st.lastFailedFastKey == fastKey {
		return true
	}
	return m.costLedgerFingerprint(st) == st.LastFailedFingerprint
}

// ensureCostLedgerFresh 按需触发账本重算：缓存有效或当前输入版本已失败时 O(1) 零分配直接返回，
// 仅在输入版本变更、显式刷新或点击重试时通过 LatestRunner 在后台协程计算并安全回写。
func (m *Module) ensureCostLedgerFresh(force bool) {
	st := m.ensureState()
	if force {
		st.LastFailedFingerprint = ""
		st.hasFailedFastKey = false
	}
	cfg := m.config()
	fastKey := m.buildFastLedgerKey(st, cfg)

	// 版本提供者就绪且指纹未被外部事件清空时，零拷贝零分配 O(1) 命中成功或失败态热路径
	if !m.isDemo() && !force && fastKey.hasSessVer && fastKey.hasGwRev {
		if st.HasSummary && st.LastFingerprint != "" && st.hasFastKey && st.lastFastKey == fastKey {
			return
		}
		if st.LoadError != "" && st.LastFailedFingerprint != "" && st.hasFailedFastKey && st.lastFailedFastKey == fastKey {
			return
		}
	}

	fp := m.costLedgerFingerprint(st)

	if m.isDemo() {
		if !force && st.HasSummary && st.LastFingerprint == fp {
			return
		}
		loc := cfg.EffectiveLocation()
		activeAgents, plans := m.collectActiveAgentsAndPlans()
		demoSess, demoLogs := m.buildDemoCostLedgerData(time.Now().In(loc))
		st.Summary = costledger.BuildLedger(costledger.LedgerInput{
			Now:              time.Now(),
			Location:         loc,
			Sessions:         demoSess,
			GatewayLogs:      demoLogs,
			CustomPrices:     cloneCustomPricingMap(st.CustomPrices),
			BudgetDailyUSD:   cfg.BudgetDailyUSD,
			BudgetMonthlyUSD: cfg.BudgetMonthlyUSD,
			ActiveAgents:     activeAgents,
			AccountPlans:     plans,
		})
		st.HasSummary = true
		st.CustomPricesLoaded = true
		st.Loading = false
		st.LoadError = ""
		st.LastFailedFingerprint = ""
		st.hasFailedFastKey = false
		st.LastAttemptedFingerprint = fp
		st.LastFingerprint = fp
		st.lastFastKey = fastKey
		st.hasFastKey = true
		st.LastComputedAt = time.Now()
		return
	}

	if !force && st.HasSummary && st.LastFingerprint == fp {
		st.lastFastKey = fastKey
		st.hasFastKey = true
		return
	}
	if !force && st.LoadError != "" && st.LastFailedFingerprint == fp {
		st.lastFailedFastKey = fastKey
		st.hasFailedFastKey = fastKey.hasSessVer && fastKey.hasGwRev
		return
	}
	if st.Loading && !force {
		return
	}

	// 捕获只读快照进入后台协程，避免与 UI 线程并发读写切片
	allSessions := m.runtimeSessions()
	sessReader := m.runtimeSessionReader()
	gwLogs, _ := m.runtimeGatewayLogsAndStats()
	sessSnap := append([]model.SessionMeta(nil), allSessions...)
	memLogsSnap := append([]model.GatewayLogRow(nil), gwLogs...)
	activeAgents, plans := m.collectActiveAgentsAndPlans()
	customSnap := cloneCustomPricingMap(st.CustomPrices)
	needLoadCustom := !st.CustomPricesLoaded
	dataDir := m.dataDir()
	var (
		analytics *storage.AnalyticsDB
		kvStore   *storage.KVStore
	)
	if m.host != nil && m.host.Hub() != nil {
		analytics = m.host.Hub().Analytics
		kvStore = m.host.Hub().KV
	}
	dailyBudget := cfg.BudgetDailyUSD
	monthlyBudget := cfg.BudgetMonthlyUSD
	loc := cfg.EffectiveLocation()

	st.Loading = true
	st.LastAttemptedFingerprint = fp
	st.computeAttempts.Add(1)
	uistore.RunLatest(
		&st.ComputeRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) costComputeResult {
			prices := customSnap
			loadedCustom := false
			if needLoadCustom && strings.TrimSpace(dataDir) != "" {
				if loaded, err := costledger.LoadCustomPricing(dataDir); err == nil {
					prices = loaded
					loadedCustom = true
				}
			}

			now := time.Now().In(loc)
			usagePoints := collectSessionUsagePointsCached(ctx, sessReader, kvStore, st, sessSnap)
			var aggBuckets []costledger.GatewayAggBucket
			var windows []costledger.GatewayWindow
			var receipts []model.GatewayLogRow
			if analytics != nil {
				receipts = []model.GatewayLogRow{}
				var ids []string
				for _, points := range usagePoints {
					for _, point := range points {
						if point.ResponseID != "" {
							ids = append(ids, point.ResponseID)
						}
					}
				}
				snapshot, err := analytics.ReadGatewayLedger(ctx, ids, now)
				if err != nil {
					return costComputeResult{
						err:         err,
						fingerprint: fp,
						fastKey:     fastKey,
					}
				}
				aggBuckets = convertGatewayCostBuckets(snapshot.Hours)
				if aggBuckets == nil {
					aggBuckets = []costledger.GatewayAggBucket{}
				}
				windows = []costledger.GatewayWindow{}
				for _, w := range snapshot.Windows {
					windows = append(windows, costledger.GatewayWindow{Kind: w.Kind, AgentID: w.AgentID, Model: w.Model, EarliestMs: w.EarliestMs, Calls: w.Calls, InputTokens: w.InputTokens, OutputTokens: w.OutputTokens, CacheReadTokens: w.CacheReadTokens, CacheWriteTokens: w.CacheWriteTokens, ReasoningTokens: w.ReasoningTokens})
				}
				for _, r := range snapshot.Receipts {
					receipts = append(receipts, model.GatewayLogRow{ID: r.ID, ResponseID: r.ResponseID, Timestamp: r.Timestamp, AgentID: r.AgentID, RequestModel: r.RequestModel, UpstreamModel: r.UpstreamModel, StatusCode: r.StatusCode, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CacheReadTokens: r.CacheReadTokens, CacheWriteTokens: r.CacheWriteTokens, ReasoningTokens: r.ReasoningTokens})
				}
			}

			sum := costledger.BuildLedger(costledger.LedgerInput{
				Now:                now,
				Location:           loc,
				Sessions:           sessSnap,
				SessionUsagePoints: usagePoints,
				GatewayLogs:        memLogsSnap,
				GatewayReceipts:    receipts,
				GatewayWindows:     windows,
				GatewayAggBuckets:  aggBuckets,
				CustomPrices:       prices,
				BudgetDailyUSD:     dailyBudget,
				BudgetMonthlyUSD:   monthlyBudget,
				ActiveAgents:       activeAgents,
				AccountPlans:       plans,
			})
			return costComputeResult{
				summary:      sum,
				fingerprint:  fp,
				fastKey:      fastKey,
				loadedCustom: loadedCustom,
				customPrices: prices,
			}
		},
		func(res costComputeResult) {
			cur := m.ensureState()
			cur.Loading = false
			if res.err != nil {
				cur.LoadError = i18n.FormatError(res.err)
				cur.LastFailedFingerprint = res.fingerprint
				cur.lastFailedFastKey = res.fastKey
				cur.hasFailedFastKey = res.fastKey.hasSessVer && res.fastKey.hasGwRev
				cur.LastFailedAt = time.Now()
				return
			}
			cur.LoadError = ""
			cur.LastFailedFingerprint = ""
			cur.hasFailedFastKey = false
			cur.LastFailedAt = time.Time{}
			if res.loadedCustom && !cur.CustomPricesLoaded {
				cur.CustomPrices = res.customPrices
				cur.CustomPricesLoaded = true
			}
			cur.Summary = res.summary
			cur.HasSummary = true
			cur.LastFingerprint = m.costLedgerFingerprint(cur)
			cur.lastFastKey = m.buildFastLedgerKey(cur, m.config())
			cur.hasFastKey = true
			cur.LastComputedAt = time.Now()
		},
	)
}

func convertGatewayCostBuckets(dbBuckets []storage.GatewayCostBucket) []costledger.GatewayAggBucket {
	out := make([]costledger.GatewayAggBucket, 0, len(dbBuckets))
	for _, b := range dbBuckets {
		out = append(out, costledger.GatewayAggBucket{
			HourBucketMs:     b.HourBucketMs,
			AgentID:          b.AgentID,
			Model:            b.Model,
			Calls:            b.Calls,
			InputTokens:      b.InputTokens,
			OutputTokens:     b.OutputTokens,
			CacheReadTokens:  b.CacheReadTokens,
			CacheWriteTokens: b.CacheWriteTokens,
			ReasoningTokens:  b.ReasoningTokens,
		})
	}
	return out
}

func normalizeSessionUnixTime(candidates ...int64) time.Time {
	for _, ts := range candidates {
		if ts <= 0 {
			continue
		}
		if ts >= 100_000_000_000 {
			return time.UnixMilli(ts)
		}
		return time.Unix(ts, 0)
	}
	return time.Time{}
}

// collectSessionUsagePoints 在后台协程中并行读取最近会话的逐条消息用量时间轴（受 64 会话与 20MB 单文件上限保护）。
func collectSessionUsagePoints(
	ctx context.Context,
	reader model.SessionReader,
	sessions []model.SessionMeta,
) map[string][]costledger.SessionUsagePoint {
	return collectSessionUsagePointsCached(ctx, reader, nil, nil, sessions)
}

type persistedUsagePointsEnvelope struct {
	SchemaVer   int                            `json:"schemaVer"`
	SourceMtime int64                          `json:"sourceMtime"`
	SourceSize  int64                          `json:"sourceSize"`
	Points      []costledger.SessionUsagePoint `json:"points"`
}

func usagePointKVKey(sessionKey string) string {
	return usagePointsKVKeyPrefixV2 + sessionKey
}

// ensureLegacyUsagePointsKVCleaned 一次性幂等清理旧格式（@mtime:size:v1）历史键，防止 Pebble KV 持续累积历史垃圾。
func ensureLegacyUsagePointsKVCleaned(kv *storage.KVStore, st *costLedgerUIState) {
	if kv == nil {
		return
	}
	if st != nil {
		st.legacyCleanupMu.Lock()
		if st.legacyKVCleaned {
			st.legacyCleanupMu.Unlock()
			return
		}
		defer st.legacyCleanupMu.Unlock()
	}
	if _, found, err := kv.Get(usagePointsKVNamespace, usagePointsLegacyCleanupMark); err == nil && found {
		if st != nil {
			st.legacyKVCleaned = true
		}
		return
	}
	// cusage 命名空间由费用账本会话用量点二级缓存独占，DeleteNamespace 走 Pebble O(1) 范围删除，瞬间清空全部旧格式遗留键。
	if err := kv.DeleteNamespace(usagePointsKVNamespace); err != nil {
		return
	}
	if err := kv.Put(usagePointsKVNamespace, usagePointsLegacyCleanupMark, []byte("1")); err == nil && st != nil {
		st.legacyKVCleaned = true
	}
}

func extractUsagePointsFromDetail(detail *model.SessionDetail) []costledger.SessionUsagePoint {
	if detail == nil {
		return nil
	}
	if len(detail.UsageRecords) > 0 {
		pts := make([]costledger.SessionUsagePoint, 0, len(detail.UsageRecords))
		for _, u := range detail.UsageRecords {
			pts = append(pts, costledger.SessionUsagePoint{
				ResponseID:       u.ResponseID,
				Timestamp:        u.Timestamp,
				Model:            u.Model,
				InputTokens:      u.InputTokens,
				OutputTokens:     u.OutputTokens,
				CacheReadTokens:  u.CacheReadTokens,
				CacheWriteTokens: u.CacheWriteTokens,
				ReasoningTokens:  u.ReasoningTokens,
			})
		}
		return pts
	}
	pts := make([]costledger.SessionUsagePoint, 0, len(detail.Messages))
	for _, msg := range detail.Messages {
		if msg.Meta == nil || msg.Timestamp <= 0 {
			continue
		}
		mm := msg.Meta
		if mm.InputTokens <= 0 && mm.OutputTokens <= 0 &&
			mm.CacheReadTokens <= 0 && mm.CacheWriteTokens <= 0 &&
			mm.ReasoningTokens <= 0 {
			continue
		}
		pts = append(pts, costledger.SessionUsagePoint{
			Timestamp:        msg.Timestamp,
			Model:            strings.TrimSpace(mm.Model),
			InputTokens:      mm.InputTokens,
			OutputTokens:     mm.OutputTokens,
			CacheReadTokens:  mm.CacheReadTokens,
			CacheWriteTokens: mm.CacheWriteTokens,
			ReasoningTokens:  mm.ReasoningTokens,
		})
	}
	return pts
}

func collectSessionUsagePointsCached(
	ctx context.Context,
	reader model.SessionReader,
	kv *storage.KVStore,
	st *costLedgerUIState,
	sessions []model.SessionMeta,
) map[string][]costledger.SessionUsagePoint {
	if reader == nil || len(sessions) == 0 || ctx.Err() != nil {
		return nil
	}

	type candidate struct {
		meta  model.SessionMeta
		endAt time.Time
	}
	candidates := make([]candidate, 0, 16)
	for _, s := range sessions {
		if s.Key == "" {
			continue
		}
		if s.SourceSize > maxSessionDetailFileBytes {
			continue
		}
		endTime := normalizeSessionUnixTime(s.LastActiveAt, s.CreatedAt, s.SourceMtime)
		candidates = append(candidates, candidate{meta: s, endAt: endTime})
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].endAt.After(candidates[j].endAt)
	})
	if len(candidates) > maxSessionDetailLoadCount {
		candidates = candidates[:maxSessionDetailLoadCount]
	}

	out := make(map[string][]costledger.SessionUsagePoint, len(candidates))
	var misses []candidate

	if st != nil {
		st.usageCacheMu.Lock()
		for _, c := range candidates {
			if c.meta.SourceMtime > 0 || c.meta.SourceSize > 0 {
				ck := usagePointCacheKey{
					key:         c.meta.Key,
					sourceMtime: c.meta.SourceMtime,
					sourceSize:  c.meta.SourceSize,
				}
				if cached, ok := st.usageCache[ck]; ok {
					if len(cached) > 0 {
						out[c.meta.Key] = cached
					}
					continue
				}
			}
			misses = append(misses, c)
		}
		st.usageCacheMu.Unlock()
	} else {
		misses = candidates
	}

	if len(misses) > 0 {
		if kv != nil {
			ensureLegacyUsagePointsKVCleaned(kv, st)
		}
		type missRes struct {
			meta      model.SessionMeta
			pts       []costledger.SessionUsagePoint
			ok        bool
			cacheable bool
		}
		results := make([]missRes, len(misses))
		workers := 8
		if len(misses) < workers {
			workers = len(misses)
		}
		jobs := make(chan int, len(misses))
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					if ctx.Err() != nil {
						return
					}
					meta := misses[idx].meta
					cacheable := meta.SourceMtime > 0 || meta.SourceSize > 0
					if cacheable && kv != nil {
						if raw, found, err := kv.GetCompressed(usagePointsKVNamespace, usagePointKVKey(meta.Key)); err == nil && found {
							var env persistedUsagePointsEnvelope
							if json.Unmarshal(raw, &env) == nil &&
								env.SchemaVer == usagePointsKVSchemaVer &&
								env.SourceMtime == meta.SourceMtime &&
								env.SourceSize == meta.SourceSize {
								results[idx] = missRes{meta: meta, pts: env.Points, ok: true, cacheable: true}
								continue
							}
						}
					}
					detail, err := reader.LoadDetail(meta)
					if err != nil || detail == nil {
						continue
					}
					pts := extractUsagePointsFromDetail(detail)
					if cacheable && kv != nil {
						env := persistedUsagePointsEnvelope{
							SchemaVer:   usagePointsKVSchemaVer,
							SourceMtime: meta.SourceMtime,
							SourceSize:  meta.SourceSize,
							Points:      pts,
						}
						if raw, merr := json.Marshal(env); merr == nil {
							_ = kv.DeletePrefix(usagePointsKVNamespace, meta.Key+"@")
							_ = kv.PutCompressed(usagePointsKVNamespace, usagePointKVKey(meta.Key), raw)
						}
					}
					results[idx] = missRes{meta: meta, pts: pts, ok: true, cacheable: cacheable}
				}
			}()
		}
		for i := range misses {
			jobs <- i
		}
		close(jobs)
		wg.Wait()

		if st != nil {
			st.usageCacheMu.Lock()
			if st.usageCache == nil {
				st.usageCache = make(map[usagePointCacheKey][]costledger.SessionUsagePoint, len(results))
			}
			for _, res := range results {
				if !res.ok {
					continue
				}
				if len(res.pts) > 0 {
					out[res.meta.Key] = res.pts
				}
				if res.cacheable {
					ck := usagePointCacheKey{
						key:         res.meta.Key,
						sourceMtime: res.meta.SourceMtime,
						sourceSize:  res.meta.SourceSize,
					}
					// Clear older version entries for the same session key.
					for existingKey := range st.usageCache {
						if existingKey.key == res.meta.Key && existingKey != ck {
							delete(st.usageCache, existingKey)
						}
					}
					if len(st.usageCache) >= maxInMemoryUsageCacheEntries {
						for k := range st.usageCache {
							delete(st.usageCache, k)
							if len(st.usageCache) < maxInMemoryUsageCacheEntries {
								break
							}
						}
					}
					st.usageCache[ck] = res.pts
				}
			}
			st.usageCacheMu.Unlock()
		} else {
			for _, res := range results {
				if res.ok && len(res.pts) > 0 {
					out[res.meta.Key] = res.pts
				}
			}
		}
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

// buildDemoCostLedgerData 在演示模式下补充代表性历史日历、缓存命中与 5h/7d 配额样例。
func (m *Module) buildDemoCostLedgerData(now time.Time) ([]model.SessionMeta, []model.GatewayLogRow) {
	sess := append([]model.SessionMeta(nil), m.runtimeSessions()...)
	gwLogs, _ := m.runtimeGatewayLogsAndStats()
	logs := append([]model.GatewayLogRow(nil), gwLogs...)

	demoNowMs := now.UnixMilli()
	logs = append(logs,
		model.GatewayLogRow{
			ID: 9001, Timestamp: demoNowMs - 40*60*1000, AgentID: "claude",
			UpstreamModel: "claude-sonnet-4-5-20250929", StatusCode: 200, LatencyMs: 710,
			InputTokens: 64_000, OutputTokens: 18_500, CacheReadTokens: 420_000, CacheWriteTokens: 48_000, ReasoningTokens: 12_000,
		},
		model.GatewayLogRow{
			ID: 9002, Timestamp: demoNowMs - 115*60*1000, AgentID: "codex",
			UpstreamModel: "gpt-5.4", StatusCode: 200, LatencyMs: 840,
			InputTokens: 82_000, OutputTokens: 24_000, CacheReadTokens: 310_000, ReasoningTokens: 28_000,
		},
		model.GatewayLogRow{
			ID: 9003, Timestamp: demoNowMs - 190*60*1000, AgentID: "claude",
			UpstreamModel: "claude-opus-4-5", StatusCode: 200, LatencyMs: 1120,
			InputTokens: 52_000, OutputTokens: 14_200, CacheReadTokens: 260_000, CacheWriteTokens: 32_000, ReasoningTokens: 19_000,
		},
	)

	agents := []struct {
		id    string
		name  string
		model string
		proj  string
	}{
		{"claude", "Claude Code", "claude-sonnet-4-5-20250929", `D:\code\ssx\agent_deck`},
		{"codex", "Codex CLI", "gpt-5.4", `D:\code\ssx\agent_deck`},
		{"gemini", "Gemini CLI", "gemini-2.5-pro", `D:\code\ssx\llysc`},
		{"kiro", "Kiro", "claude-sonnet-4-5", `D:\code\ssx\agent_deck`},
		{"copilot", "GitHub Copilot", "gpt-4.1", `D:\code\ssx\web_console`},
		{"grokbuild", "Grok Build", "grok-4.7", `D:\code\ssx\llysc`},
	}
	for dayBack := 1; dayBack <= 168; dayBack++ {
		h := (dayBack*37 + 13) % 11
		if h == 0 || h == 4 || h == 8 {
			continue
		}
		ag := agents[(dayBack*5)%len(agents)]
		scale := int64(1 + (dayBack*7)%5)
		ts := now.AddDate(0, 0, -dayBack).UnixMilli()
		sess = append(sess, model.SessionMeta{
			Key:               fmt.Sprintf("demo-cal-%d", dayBack),
			AgentID:           ag.id,
			AgentName:         ag.name,
			ProjectDir:        ag.proj,
			Model:             ag.model,
			LastActiveAt:      ts,
			MessageCount:      int(4 + scale*2),
			TotalInputTokens:  scale * 42_000,
			TotalOutputTokens: scale * 8_500,
		})
	}
	return sess, logs
}

// applyCostBudgetDrafts 校验并持久化日/月预算红线到应用配置，随后立即重算账本。
func (m *Module) applyCostBudgetDrafts() {
	st := m.ensureState()
	parseBudget := func(raw string) (float64, bool) {
		s := strings.TrimSpace(raw)
		if s == "" {
			return 0, true
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return v, true
	}

	daily, okD := parseBudget(st.DailyBudgetDraft)
	monthly, okM := parseBudget(st.MonthlyBudgetDraft)
	if !okD || !okM {
		st.BudgetErr = i18n.T("t_cost_budget_err_invalid")
		m.summaryRev.Bump()
		return
	}
	st.BudgetErr = ""
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			cfg.BudgetDailyUSD = daily
			cfg.BudgetMonthlyUSD = monthly
		})
	}
	st.DailyBudgetDraft = formatBudgetDraft(daily)
	st.MonthlyBudgetDraft = formatBudgetDraft(monthly)
	st.BudgetDraftSynced = true
	st.BudgetSyncSeq++
	m.summaryRev.Bump()

	if m.host != nil {
		if !m.isDemo() {
			m.host.SaveConfigAsync()
		}
		m.host.TrackFeature(string(telemetry.CategorySwitch), "cost.budget.update", string(host.ModuleHeatmap), nil)
	}
	m.ensureCostLedgerFresh(true)

	dailyLbl := i18n.T("t_cost_budget_off_label")
	if daily > 0 {
		dailyLbl = formatUSD(daily)
	}
	monthlyLbl := i18n.T("t_cost_budget_off_label")
	if monthly > 0 {
		monthlyLbl = formatUSD(monthly)
	}
	m.toast(
		i18n.T("t_cost_budget_toast_saved"),
		i18n.Tf("t_cost_budget_toast_desc", i18n.Args{"daily": dailyLbl, "monthly": monthlyLbl}),
		"success",
	)
}

func (m *Module) setQuickBudgetPreset(daily, monthly float64) {
	st := m.ensureState()
	st.DailyBudgetDraft = formatBudgetDraft(daily)
	st.MonthlyBudgetDraft = formatBudgetDraft(monthly)
	m.applyCostBudgetDrafts()
}

func (m *Module) startEditModelPrice(mp costledger.ModelPrice) {
	st := m.ensureState()
	st.AddingCustomModel = false
	st.EditingModel = mp.Model
	st.EditInputStr = formatPriceInput(mp.InputPerM)
	st.EditOutputStr = formatPriceInput(mp.OutputPerM)
	st.EditCacheReadStr = formatPriceInput(mp.CacheReadPerM)
	st.EditCacheWriteStr = formatPriceInput(mp.CacheWritePerM)
	st.EditReasonStr = formatPriceInput(mp.ReasoningPerM)
	st.PricingErr = ""
	m.pricingRev.Bump()
}

func (m *Module) startAddCustomModelPrice() {
	st := m.ensureState()
	st.EditingModel = ""
	st.AddingCustomModel = true
	st.NewModelIDDraft = ""
	st.EditInputStr = "1.0"
	st.EditOutputStr = "4.0"
	st.EditCacheReadStr = "0.1"
	st.EditCacheWriteStr = "0"
	st.EditReasonStr = "4.0"
	st.PricingErr = ""
	m.pricingRev.Bump()
}

func (m *Module) cancelEditModelPrice() {
	st := m.ensureState()
	st.EditingModel = ""
	st.AddingCustomModel = false
	st.PricingErr = ""
	m.pricingRev.Bump()
}

func parseNonNegPriceField(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, true
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

func (m *Module) commitModelPriceEdit(modelID string, isNew bool) {
	st := m.ensureState()
	id := costledger.NormalizeModelID(modelID)
	if id == "" {
		st.PricingErr = i18n.T("t_cost_pricing_err_model_empty")
		m.pricingRev.Bump()
		return
	}
	inP, ok1 := parseNonNegPriceField(st.EditInputStr)
	outP, ok2 := parseNonNegPriceField(st.EditOutputStr)
	crP, ok3 := parseNonNegPriceField(st.EditCacheReadStr)
	cwP, ok4 := parseNonNegPriceField(st.EditCacheWriteStr)
	rsP, ok5 := parseNonNegPriceField(st.EditReasonStr)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		st.PricingErr = i18n.T("t_cost_pricing_err_invalid_num")
		m.pricingRev.Bump()
		return
	}
	st.PricingErr = ""

	next := cloneCustomPricingMap(st.CustomPrices)
	existing := costledger.LookupPriceWithOverrides(id, st.CustomPrices)
	displayName := existing.DisplayName
	provider := existing.Provider
	if isNew || existing.Estimated {
		displayName = id
		provider = "Custom"
	}
	next[id] = costledger.ModelPrice{
		Model:          id,
		DisplayName:    displayName,
		Provider:       provider,
		InputPerM:      inP,
		OutputPerM:     outP,
		CacheReadPerM:  crP,
		CacheWritePerM: cwP,
		ReasoningPerM:  rsP,
		Custom:         true,
	}
	m.persistCustomPricingMap(next, i18n.T("t_cost_pricing_toast_saved"), id)
}

func (m *Module) resetSingleModelPrice(modelID string) {
	st := m.ensureState()
	id := costledger.NormalizeModelID(modelID)
	if id == "" {
		return
	}
	next := cloneCustomPricingMap(st.CustomPrices)
	delete(next, id)
	m.persistCustomPricingMap(next, i18n.T("t_cost_pricing_toast_reset"), id)
}

func (m *Module) resetAllModelPrices() {
	m.persistCustomPricingMap(map[string]costledger.ModelPrice{}, i18n.T("t_cost_pricing_toast_reset"), "")
}

func (m *Module) persistCustomPricingMap(next map[string]costledger.ModelPrice, okTitle, okDesc string) {
	st := m.ensureState()
	dataDir := m.dataDir()
	if m.isDemo() || strings.TrimSpace(dataDir) == "" {
		st.CustomPrices = next
		st.CustomPricesLoaded = true
		st.PricingVersion++
		st.EditingModel = ""
		st.AddingCustomModel = false
		st.PricingErr = ""
		m.ensureCostLedgerFresh(true)
		m.pricingRev.Bump()
		m.summaryRev.Bump()
		m.toast(okTitle, okDesc, "success")
		return
	}

	snapshot := cloneCustomPricingMap(next)
	st.PricingSaving = true
	m.pricingRev.Bump()
	uistore.RunLatest(
		&st.PricingRunner,
		context.Background(),
		m.updateUI,
		func(_ context.Context) error {
			return costledger.SaveCustomPricing(dataDir, snapshot)
		},
		func(err error) {
			cur := m.ensureState()
			cur.PricingSaving = false
			if err != nil {
				cur.PricingErr = err.Error()
				m.toast(i18n.T("t_cost_pricing_toast_fail"), err.Error(), "error")
				return
			}
			cur.CustomPrices = snapshot
			cur.CustomPricesLoaded = true
			cur.PricingVersion++
			cur.EditingModel = ""
			cur.AddingCustomModel = false
			cur.PricingErr = ""
			m.ensureCostLedgerFresh(true)
			m.toast(okTitle, okDesc, "success")
		},
	)
}
