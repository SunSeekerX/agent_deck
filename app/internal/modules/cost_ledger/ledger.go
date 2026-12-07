package costledger

import (
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/model"
)

const calendarDaysCount = 365

// GatewayAggBucket 描述按小时/Agent/模型全量聚合的代理网关统计桶（无行数截断，支持任意时区日历与 All-Time 账本）
type GatewayAggBucket struct {
	HourBucketMs     int64
	AgentID          string
	Model            string
	Calls            int64
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
}

// SessionUsagePoint 表示从本地会话真实消息解析出的单条时间戳用量记录（用于精确归日、去重与 5h/7d 配额窗口）。
type SessionUsagePoint struct {
	ResponseID       string
	Timestamp        int64
	Model            string
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
}

// LedgerInput 描述离线费用账本、缓存收益、贡献日历与配额雷达的计算输入
type LedgerInput struct {
	GatewayReceipts    []model.GatewayLogRow
	GatewayWindows     []GatewayWindow
	Now                time.Time
	Location           *time.Location
	Sessions           []model.SessionMeta
	SessionUsagePoints map[string][]SessionUsagePoint
	GatewayLogs        []model.GatewayLogRow
	GatewayAggBuckets  []GatewayAggBucket
	CustomPrices       map[string]ModelPrice
	BudgetDailyUSD     float64
	BudgetMonthlyUSD   float64
	ActiveAgents       []string
	AccountPlans       map[string]string
}

// CalendarDay 描述过去 365 天 GitHub 风格贡献热力日历中的单日统计
type CalendarDay struct {
	Date         string
	Weekday      int // 0=Sunday .. 6=Saturday
	WeekIndex    int // 0..52
	Sessions     int
	GatewayCalls int
	InputTokens  int64
	OutputTokens int64
	CacheTokens  int64
	TotalTokens  int64
	CostUSD      float64
	Level        int // 0..4
}

// CostBreakdown 描述按 Agent / 模型 / 项目维度的费用与 Token 汇总项
type CostBreakdown struct {
	Key              string
	Label            string
	Sessions         int
	GatewayCalls     int
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	TotalTokens      int64
	CostUSD          float64
	CacheSavedUSD    float64
	SharePct         float64
	Estimated        bool
}

// QuotaWindowStatus 描述主流订阅制 AI 工具的 5 小时 / 7 天滚动窗口估算消耗与重置倒计时
type QuotaWindowStatus struct {
	UncertainTokens int64
	ID              string // claude_5h | claude_7d | codex_5h | codex_7d | kiro_7d | copilot_7d
	Provider        string // claude | codex | kiro | copilot
	PlanLabel       string
	WindowKind      string // 5h | 7d
	WindowDuration  time.Duration
	UsedTokens      int64
	EstimatedLimit  int64
	UsedUnits       float64
	UnitLimit       float64
	UnitName        string // tokens | credits | requests
	UsedCostUSD     float64
	ProgressPct     float64
	SessionsInWin   int
	RequestsInWin   int
	WindowStart     time.Time
	ResetAt         time.Time
	ResetIn         time.Duration
	Active          bool
	Status          string // idle | ok | warn | critical
}

// LedgerSummary 是 BuildLedger 产出的完整离线账本与配额视图模型
type LedgerSummary struct {
	UnlinkedSessions *LedgerSummary
	UnlinkedGateway  *LedgerSummary
	GatewayTotals    *LedgerSummary
	SessionTotals    *LedgerSummary
	UnlocatedTokens  int64
	GeneratedAt      time.Time

	TodayUSD      float64
	Last7DaysUSD  float64
	Last30DaysUSD float64
	AllTimeUSD    float64

	TotalInputTokens      int64
	TotalOutputTokens     int64
	TotalCacheReadTokens  int64
	TotalCacheWriteTokens int64
	TotalReasoningTokens  int64
	TotalTokens           int64

	TotalSessions     int
	TotalGatewayCalls int
	ActiveDays        int
	CurrentStreakDays int
	LongestStreakDays int

	CacheHitRate  float64
	CacheSavedUSD float64

	BudgetDailyUSD     float64
	BudgetMonthlyUSD   float64
	DailyBudgetPct     float64
	MonthlyBudgetPct   float64
	DailyBudgetAlert   bool
	MonthlyBudgetAlert bool
	DailyBudgetWarn    bool
	MonthlyBudgetWarn  bool

	Calendar  []CalendarDay
	ByAgent   []CostBreakdown
	ByModel   []CostBreakdown
	ByProject []CostBreakdown
	Quotas    []QuotaWindowStatus
}

type usageEvent struct {
	StartAt          time.Time
	At               time.Time
	Provider         string
	IsSession        bool
	SessionIdx       int
	CallCount        int
	MessageCount     int
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	CostUSD          float64
}

type GatewayWindow struct {
	Kind             string
	AgentID          string
	Model            string
	EarliestMs       int64
	Calls            int64
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
}

type ledgerEvent struct {
	at      time.Time
	start   time.Time
	agent   string
	model   string
	project string
	session string
	u       normalizedTokenUsage
	calls   int
}

func gatewayEvent(row model.GatewayLogRow) ledgerEvent {
	return ledgerEvent{at: normalizeUnixTime(row.Timestamp), agent: normalizeAgentID(row.AgentID), model: firstModel(row.UpstreamModel, row.RequestModel), u: normalizeUsageBreakdown(row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens, row.ReasoningTokens), calls: 1}
}

func firstModel(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func receiptMatchesSession(row model.GatewayLogRow, s model.SessionMeta) bool {
	gwEnv, _ := splitEnvAndAgent(row.AgentID)
	sessEnv, _ := splitEnvAndAgent(s.AgentID)
	if s.EnvID != "" {
		sessEnv = normEnvKey(s.EnvID)
	}
	return gwEnv == "" || sessEnv == "" || gwEnv == sessEnv
}

// BuildLedger publishes confirmed links and two separate unresolved sources. It never
// guesses request identity from the current route, model name, date, or token count.
func BuildLedger(input LedgerInput) LedgerSummary {
	now := input.Now
	if now.IsZero() {
		now = time.Now()
	}
	loc := input.Location
	if loc == nil {
		loc = now.Location()
	}
	input.Now, input.Location = now, loc
	receipts := input.GatewayReceipts
	if receipts == nil {
		receipts = input.GatewayLogs
	}
	byID := map[string]model.GatewayLogRow{}
	ambiguous := map[string]bool{}
	for _, r := range receipts {
		if r.ResponseID == "" {
			continue
		}
		if old, ok := byID[r.ResponseID]; ok && (old.ID == 0 || old.ID != r.ID) {
			ambiguous[r.ResponseID] = true
		}
		byID[r.ResponseID] = r
	}
	projects := map[string]string{}
	for _, s := range input.Sessions {
		for _, p := range input.SessionUsagePoints[s.Key] {
			if p.ResponseID == "" {
				continue
			}
			proj := cleanProjectPath(s.ProjectDir)
			if old, ok := projects[p.ResponseID]; ok && old != proj {
				projects[p.ResponseID] = ""
			} else if !ok {
				projects[p.ResponseID] = proj
			}
		}
	}
	var linked, unlinkedSessions []ledgerEvent
	linkedIDs := map[string]bool{}
	seenPoints := map[string]bool{}
	for _, s := range input.Sessions {
		points := input.SessionUsagePoints[s.Key]
		var recordedIn, recordedOut int64
		for _, p := range points {
			u := normalizeUsageBreakdown(p.InputTokens, p.OutputTokens, p.CacheReadTokens, p.CacheWriteTokens, p.ReasoningTokens)
			recordedIn += u.TotalInput
			recordedOut += u.TotalOutput
			if u.TotalTokens == 0 {
				continue
			}
			if p.ResponseID != "" && seenPoints[p.ResponseID] {
				continue
			}
			if p.ResponseID != "" {
				seenPoints[p.ResponseID] = true
			}
			if r, ok := byID[p.ResponseID]; ok && !ambiguous[p.ResponseID] && receiptMatchesSession(r, s) {
				e := gatewayEvent(r)
				e.project = projects[p.ResponseID]
				e.session = s.Key
				linked = append(linked, e)
				linkedIDs[p.ResponseID] = true
				continue
			}
			unlinkedSessions = append(unlinkedSessions, ledgerEvent{at: normalizeUnixTime(p.Timestamp), agent: normalizeAgentID(s.AgentID), model: firstModel(p.Model, s.Model), project: cleanProjectPath(s.ProjectDir), session: s.Key, u: u})
		}
		remainingIn := max(int64(0), s.TotalInputTokens-recordedIn)
		remainingOut := max(int64(0), s.TotalOutputTokens-recordedOut)
		if remainingIn > 0 || remainingOut > 0 || len(points) == 0 {
			start, end := normalizeUnixTime(s.CreatedAt), normalizeUnixTime(s.LastActiveAt, s.CreatedAt, s.SourceMtime)
			at := time.Time{}
			if !start.IsZero() && !end.IsZero() {
				sy, sm, sd := start.In(loc).Date()
				ey, em, ed := end.In(loc).Date()
				if sy == ey && sm == em && sd == ed {
					at = end
				}
			}
			unlinkedSessions = append(unlinkedSessions, ledgerEvent{at: at, start: start, agent: normalizeAgentID(s.AgentID), model: s.Model, project: cleanProjectPath(s.ProjectDir), session: s.Key, u: normalizeUsageBreakdown(remainingIn, remainingOut, 0, 0, 0)})
		}
	}
	var fullGateway, unlinkedGateway []ledgerEvent
	if input.GatewayAggBuckets != nil {
		type bucketKey struct {
			hour         int64
			agent, model string
		}
		removed := map[bucketKey]normalizedTokenUsage{}
		removedCalls := map[bucketKey]int{}
		for id := range linkedIDs {
			r := byID[id]
			e := gatewayEvent(r)
			key := bucketKey{e.at.UnixMilli() / 3600000 * 3600000, strings.ToLower(strings.TrimSpace(r.AgentID)), e.model}
			removed[key] = addNormalizedUsage(removed[key], e.u)
			removedCalls[key]++
		}
		for _, b := range input.GatewayAggBuckets {
			u := normalizeUsageBreakdown(b.InputTokens, b.OutputTokens, b.CacheReadTokens, b.CacheWriteTokens, b.ReasoningTokens)
			if u.TotalTokens == 0 && b.Calls == 0 {
				continue
			}
			e := ledgerEvent{at: normalizeUnixTime(b.HourBucketMs), agent: normalizeAgentID(b.AgentID), model: b.Model, u: u, calls: int(b.Calls)}
			fullGateway = append(fullGateway, e)
			key := bucketKey{b.HourBucketMs, strings.ToLower(strings.TrimSpace(b.AgentID)), b.Model}
			r := removed[key]
			e.u = normalizeUsageBreakdown(max(int64(0), u.TotalInput-r.TotalInput), max(int64(0), u.TotalOutput-r.TotalOutput), max(int64(0), u.CacheRead-r.CacheRead), max(int64(0), u.CacheWrite-r.CacheWrite), max(int64(0), u.Reasoning-r.Reasoning))
			e.calls = max(0, e.calls-removedCalls[key])
			if e.u.TotalTokens > 0 || e.calls > 0 {
				unlinkedGateway = append(unlinkedGateway, e)
			}
		}
	} else {
		for _, r := range input.GatewayLogs {
			e := gatewayEvent(r)
			if e.u.TotalTokens == 0 && (r.StatusCode < 200 || r.StatusCode >= 400) {
				continue
			}
			fullGateway = append(fullGateway, e)
			if !linkedIDs[r.ResponseID] {
				unlinkedGateway = append(unlinkedGateway, e)
			}
		}
	}
	resolver := NewPriceResolver(input.CustomPrices)
	out := buildLedgerEvents(input, linked, resolver)
	sess := buildLedgerEvents(input, unlinkedSessions, resolver)
	gw := buildLedgerEvents(input, unlinkedGateway, resolver)
	allGW := buildLedgerEvents(input, fullGateway, resolver)
	allSession := buildLedgerEvents(input, append(append([]ledgerEvent(nil), linked...), unlinkedSessions...), resolver)
	if input.GatewayWindows != nil {
		allGW.Quotas = buildExactGatewayQuotas(input, resolver)
		allGW.TodayUSD, allGW.Last7DaysUSD, allGW.Last30DaysUSD = 0, 0, 0
		for _, w := range input.GatewayWindows {
			cost, _ := ComputeTokenCost(resolver.Lookup(w.Model), w.InputTokens, w.OutputTokens, w.CacheReadTokens, w.CacheWriteTokens, w.ReasoningTokens)
			switch w.Kind {
			case "today":
				allGW.TodayUSD += cost
			case "week":
				allGW.Last7DaysUSD += cost
			case "month":
				allGW.Last30DaysUSD += cost
			}
		}
		applyLedgerBudgets(&allGW)
	}
	out.UnlinkedSessions = &sess
	out.UnlinkedGateway = &gw
	out.GatewayTotals = &allGW
	out.SessionTotals = &allSession
	return out
}

func buildLedgerEvents(input LedgerInput, entries []ledgerEvent, resolver *PriceResolver) LedgerSummary {
	now, loc := input.Now, input.Location
	local := now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	todayY, todayM, todayD := today.Date()
	todayYMD := todayY*10000 + int(todayM)*100 + todayD
	weekStart := today.AddDate(0, 0, -6)
	monthStart := today.AddDate(0, 0, -29)
	startCal := today.AddDate(0, 0, -364)
	out := LedgerSummary{GeneratedAt: now, Calendar: make([]CalendarDay, calendarDaysCount), BudgetDailyUSD: input.BudgetDailyUSD, BudgetMonthlyUSD: input.BudgetMonthlyUSD}
	dayIndexByYMD := make(map[int]int, calendarDaysCount)
	startWeekday := int(startCal.Weekday())
	for i := range out.Calendar {
		d := startCal.AddDate(0, 0, i)
		dy, dm, dd := d.Date()
		dayIndexByYMD[dy*10000+int(dm)*100+dd] = i
		out.Calendar[i] = CalendarDay{Date: d.Format("2006-01-02"), Weekday: int(d.Weekday()), WeekIndex: (i + startWeekday) / 7}
	}
	agents, models, projects := map[string]*CostBreakdown{}, map[string]*CostBreakdown{}, map[string]*CostBreakdown{}
	sessions := map[string]int{}
	type daySessionKey struct {
		dayIdx  int
		session string
	}
	daySessions := map[daySessionKey]bool{}
	var events []usageEvent
	if resolver == nil {
		resolver = NewPriceResolver(input.CustomPrices)
	}
	for _, e := range entries {
		p := resolver.Lookup(e.model)
		cost, saved := ComputeTokenCost(p, e.u.TotalInput, e.u.TotalOutput, e.u.CacheRead, e.u.CacheWrite, e.u.Reasoning)
		out.AllTimeUSD += cost
		out.CacheSavedUSD += saved
		out.TotalInputTokens += e.u.TotalInput
		out.TotalOutputTokens += e.u.TotalOutput
		out.TotalCacheReadTokens += e.u.CacheRead
		out.TotalCacheWriteTokens += e.u.CacheWrite
		out.TotalReasoningTokens += e.u.Reasoning
		out.TotalGatewayCalls += e.calls
		sessDelta := 0
		if e.session != "" && sessions[e.session] == 0 {
			sessions[e.session] = len(sessions) + 1
			sessDelta = 1
			out.TotalSessions++
		}
		if !e.at.IsZero() {
			at := e.at.In(loc)
			ay, am, ad := at.Date()
			ymd := ay*10000 + int(am)*100 + ad
			if ymd == todayYMD {
				out.TodayUSD += cost
			}
			if !at.Before(weekStart) && !at.After(now) {
				out.Last7DaysUSD += cost
			}
			if !at.Before(monthStart) && !at.After(now) {
				out.Last30DaysUSD += cost
			}
			if idx, ok := dayIndexByYMD[ymd]; ok {
				d := &out.Calendar[idx]
				d.CostUSD += cost
				d.InputTokens += e.u.TotalInput
				d.OutputTokens += e.u.TotalOutput
				d.CacheTokens += e.u.CacheRead + e.u.CacheWrite
				d.TotalTokens += e.u.TotalTokens
				d.GatewayCalls += e.calls
				if e.session != "" {
					dk := daySessionKey{dayIdx: idx, session: e.session}
					if !daySessions[dk] {
						d.Sessions++
						daySessions[dk] = true
					}
				}
			}
		} else {
			out.UnlocatedTokens += e.u.TotalTokens
		}
		addBreakdown(agents, e.agent, defaultAgentDisplayName(e.agent), sessDelta, e.calls, e.u, cost, saved, p.Estimated)
		mk := firstModel(e.model, "unknown")
		addBreakdown(models, mk, mk, sessDelta, e.calls, e.u, cost, saved, p.Estimated)
		if e.project != "" {
			addBreakdown(projects, e.project, projectShortLabel(e.project), sessDelta, e.calls, e.u, cost, saved, p.Estimated)
		}
		if prov := quotaProviderForAgent(e.agent); prov != "" {
			events = append(events, usageEvent{At: e.at, StartAt: e.start, Provider: prov, IsSession: e.session != "", SessionIdx: sessions[e.session], CallCount: e.calls, MessageCount: 2, InputTokens: e.u.TotalInput, OutputTokens: e.u.TotalOutput, CacheReadTokens: e.u.CacheRead, CacheWriteTokens: e.u.CacheWrite, ReasoningTokens: e.u.Reasoning, CostUSD: cost})
		}
	}
	out.TotalTokens = out.TotalInputTokens + out.TotalOutputTokens
	if out.TotalInputTokens > 0 {
		out.CacheHitRate = float64(out.TotalCacheReadTokens) / float64(out.TotalInputTokens) * 100
	}
	applyLedgerBudgets(&out)
	finalizeCalendarLevelsAndStreaks(out.Calendar, &out)
	out.ByAgent = finalizeBreakdowns(agents)
	out.ByModel = finalizeBreakdowns(models)
	out.ByProject = finalizeBreakdowns(projects)
	out.Quotas = buildQuotaWindows(now.In(loc), events, input.ActiveAgents, input.AccountPlans)
	return out
}

func applyLedgerBudgets(out *LedgerSummary) {
	if out.BudgetDailyUSD > 0 {
		out.DailyBudgetPct = out.TodayUSD / out.BudgetDailyUSD * 100
		out.DailyBudgetAlert = out.DailyBudgetPct >= 100
		out.DailyBudgetWarn = out.DailyBudgetPct >= 80 && !out.DailyBudgetAlert
	}
	if out.BudgetMonthlyUSD > 0 {
		out.MonthlyBudgetPct = out.Last30DaysUSD / out.BudgetMonthlyUSD * 100
		out.MonthlyBudgetAlert = out.MonthlyBudgetPct >= 100
		out.MonthlyBudgetWarn = out.MonthlyBudgetPct >= 80 && !out.MonthlyBudgetAlert
	}
}

func buildExactGatewayQuotas(input LedgerInput, resolver *PriceResolver) []QuotaWindowStatus {
	if resolver == nil {
		resolver = NewPriceResolver(input.CustomPrices)
	}
	var result []QuotaWindowStatus
	for _, kind := range []string{"5h", "7d"} {
		var events []usageEvent
		for _, b := range input.GatewayWindows {
			if b.Kind != kind {
				continue
			}
			cost, _ := ComputeTokenCost(resolver.Lookup(b.Model), b.InputTokens, b.OutputTokens, b.CacheReadTokens, b.CacheWriteTokens, b.ReasoningTokens)
			events = append(events, usageEvent{At: normalizeUnixTime(b.EarliestMs), Provider: quotaProviderForAgent(normalizeAgentID(b.AgentID)), CallCount: int(b.Calls), InputTokens: b.InputTokens, OutputTokens: b.OutputTokens, CacheReadTokens: b.CacheReadTokens, CacheWriteTokens: b.CacheWriteTokens, ReasoningTokens: b.ReasoningTokens, CostUSD: cost})
		}
		for _, q := range buildQuotaWindows(input.Now, events, input.ActiveAgents, input.AccountPlans) {
			if q.WindowKind == kind {
				result = append(result, q)
			}
		}
	}
	return result
}

func addBreakdown(
	m map[string]*CostBreakdown,
	key, label string,
	sessDelta, callDelta int,
	u normalizedTokenUsage,
	costUSD, savedUSD float64,
	estimated bool,
) {
	item, ok := m[key]
	if !ok {
		item = &CostBreakdown{
			Key:       key,
			Label:     label,
			Estimated: estimated,
		}
		m[key] = item
	} else if item.Label == "" && label != "" {
		item.Label = label
	}
	item.Sessions += sessDelta
	item.GatewayCalls += callDelta
	item.InputTokens += u.TotalInput
	item.OutputTokens += u.TotalOutput
	item.CacheReadTokens += u.CacheRead
	item.CacheWriteTokens += u.CacheWrite
	item.ReasoningTokens += u.Reasoning
	item.TotalTokens += u.TotalTokens
	item.CostUSD += costUSD
	item.CacheSavedUSD += savedUSD
	if estimated {
		item.Estimated = true
	}
}

func finalizeBreakdowns(m map[string]*CostBreakdown) []CostBreakdown {
	if len(m) == 0 {
		return nil
	}
	list := make([]CostBreakdown, 0, len(m))
	var totalCost float64
	var totalTok int64
	for _, v := range m {
		list = append(list, *v)
		totalCost += v.CostUSD
		totalTok += v.TotalTokens
	}
	for i := range list {
		if totalCost > 0 {
			list[i].SharePct = (list[i].CostUSD / totalCost) * 100.0
		} else if totalTok > 0 {
			list[i].SharePct = (float64(list[i].TotalTokens) / float64(totalTok)) * 100.0
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CostUSD != list[j].CostUSD {
			return list[i].CostUSD > list[j].CostUSD
		}
		if list[i].TotalTokens != list[j].TotalTokens {
			return list[i].TotalTokens > list[j].TotalTokens
		}
		if list[i].Sessions+list[i].GatewayCalls != list[j].Sessions+list[j].GatewayCalls {
			return list[i].Sessions+list[i].GatewayCalls > list[j].Sessions+list[j].GatewayCalls
		}
		return list[i].Key < list[j].Key
	})
	return list
}

func finalizeCalendarLevelsAndStreaks(cal []CalendarDay, out *LedgerSummary) {
	scores := make([]float64, len(cal))
	var maxScore float64
	useCost := false
	for i := range cal {
		if cal[i].CostUSD > 0 {
			useCost = true
			break
		}
	}
	curRun := 0
	longest := 0
	for i := range cal {
		d := &cal[i]
		active := d.Sessions > 0 || d.GatewayCalls > 0 || d.TotalTokens > 0
		if active {
			out.ActiveDays++
			curRun++
			if curRun > longest {
				longest = curRun
			}
			var sc float64
			if useCost && d.CostUSD > 0 {
				sc = d.CostUSD
			} else if d.TotalTokens > 0 {
				sc = float64(d.TotalTokens)
			} else {
				sc = float64(d.Sessions + d.GatewayCalls)
			}
			scores[i] = sc
			if sc > maxScore {
				maxScore = sc
			}
		} else {
			curRun = 0
		}
	}
	out.LongestStreakDays = longest

	// 当前连续活跃天数：若今天尚未活跃，允许从昨天衔接计算
	streak := 0
	idx := len(cal) - 1
	if idx >= 0 && cal[idx].Sessions == 0 && cal[idx].GatewayCalls == 0 && cal[idx].TotalTokens == 0 {
		idx--
	}
	for idx >= 0 {
		d := cal[idx]
		if d.Sessions > 0 || d.GatewayCalls > 0 || d.TotalTokens > 0 {
			streak++
			idx--
		} else {
			break
		}
	}
	out.CurrentStreakDays = streak

	if maxScore <= 0 {
		return
	}
	for i := range cal {
		sc := scores[i]
		if sc <= 0 {
			cal[i].Level = 0
			continue
		}
		ratio := sc / maxScore
		switch {
		case ratio <= 0.20:
			cal[i].Level = 1
		case ratio <= 0.45:
			cal[i].Level = 2
		case ratio <= 0.75:
			cal[i].Level = 3
		default:
			cal[i].Level = 4
		}
	}
}

type quotaSpec struct {
	id         string
	provider   string
	planLabel  string
	windowKind string
	windowDur  time.Duration
	tokenLimit int64
	unitLimit  float64
	unitName   string
}

func buildQuotaWindows(
	now time.Time,
	events []usageEvent,
	activeAgents []string,
	accountPlans map[string]string,
) []QuotaWindowStatus {
	activeSet := map[string]bool{}
	for _, a := range activeAgents {
		if p := quotaProviderForAgent(normalizeAgentID(a)); p != "" {
			activeSet[p] = true
		}
	}
	plans := map[string]string{}
	for k, v := range accountPlans {
		if p := quotaProviderForAgent(normalizeAgentID(k)); p != "" && strings.TrimSpace(v) != "" {
			plans[p] = strings.TrimSpace(v)
			activeSet[p] = true
		}
	}

	// 按订阅档位动态估算软配额上限
	claudePlan := plans["claude"]
	claude5hLim := int64(2_000_000)
	claude7dLim := int64(20_000_000)
	claudeLabel := "Claude Pro"
	lowerClaude := strings.ToLower(claudePlan)
	if strings.Contains(lowerClaude, "20x") || strings.Contains(lowerClaude, "max 20") {
		claude5hLim = 12_000_000
		claude7dLim = 120_000_000
		claudeLabel = "Claude Max 20x"
	} else if strings.Contains(lowerClaude, "max") || strings.Contains(lowerClaude, "5x") {
		claude5hLim = 5_000_000
		claude7dLim = 50_000_000
		claudeLabel = "Claude Max 5x"
	} else if claudePlan != "" {
		claudeLabel = "Claude " + claudePlan
	}

	codexPlan := plans["codex"]
	codex5hLim := int64(2_500_000)
	codex7dLim := int64(25_000_000)
	codexLabel := "ChatGPT Plus / Codex"
	if strings.Contains(strings.ToLower(codexPlan), "pro") {
		codex5hLim = 15_000_000
		codex7dLim = 150_000_000
		codexLabel = "ChatGPT Pro / Codex"
	} else if codexPlan != "" {
		codexLabel = "Codex · " + codexPlan
	}

	kiroLabel := "Kiro Credits"
	if p := plans["kiro"]; p != "" {
		kiroLabel = "Kiro · " + p
	}
	copilotLabel := "Copilot Premium"
	if p := plans["copilot"]; p != "" {
		copilotLabel = "Copilot · " + p
	}

	specs := []quotaSpec{
		{id: "claude_5h", provider: "claude", planLabel: claudeLabel, windowKind: "5h", windowDur: 5 * time.Hour, tokenLimit: claude5hLim, unitName: "tokens"},
		{id: "claude_7d", provider: "claude", planLabel: claudeLabel, windowKind: "7d", windowDur: 7 * 24 * time.Hour, tokenLimit: claude7dLim, unitName: "tokens"},
		{id: "codex_5h", provider: "codex", planLabel: codexLabel, windowKind: "5h", windowDur: 5 * time.Hour, tokenLimit: codex5hLim, unitName: "tokens"},
		{id: "codex_7d", provider: "codex", planLabel: codexLabel, windowKind: "7d", windowDur: 7 * 24 * time.Hour, tokenLimit: codex7dLim, unitName: "tokens"},
		{id: "kiro_7d", provider: "kiro", planLabel: kiroLabel, windowKind: "7d", windowDur: 7 * 24 * time.Hour, tokenLimit: 6_250_000, unitLimit: 125, unitName: "credits"},
		{id: "copilot_7d", provider: "copilot", planLabel: copilotLabel, windowKind: "7d", windowDur: 7 * 24 * time.Hour, tokenLimit: 1_500_000, unitLimit: 75, unitName: "requests"},
	}

	out := make([]QuotaWindowStatus, 0, len(specs))
	for _, sp := range specs {
		winStart := now.Add(-sp.windowDur)
		var (
			usedTok         int64
			weightedTok     int64
			usedCost        float64
			sessionsInWin   int
			reqsInWin       int
			turnsInWin      int
			uncertainTokens int64
			earliestExact   time.Time
		)
		seenSessions := map[int]bool{}
		for _, ev := range events {
			if ev.Provider != sp.provider {
				continue
			}
			if ev.At.IsZero() || (!ev.StartAt.IsZero() && ev.StartAt.Before(winStart) && ev.At.After(winStart)) {
				uncertainTokens += ev.InputTokens + ev.OutputTokens
				continue
			}

			if ev.At.Before(winStart) || ev.At.After(now) {
				continue
			}
			evEarliest := ev.At
			if !ev.StartAt.IsZero() && ev.StartAt.Before(ev.At) {
				evEarliest = ev.StartAt
			}
			u := normalizeUsageBreakdown(ev.InputTokens, ev.OutputTokens, ev.CacheReadTokens, ev.CacheWriteTokens, ev.ReasoningTokens)
			rawTok := u.TotalTokens
			// 滚动限额按互斥拆分口径加权（输出/推理权重更高、缓存读取权重更低，绝不重复加权）
			wTok := u.NonCachedInput + u.NonReasoningOutput*5 + u.Reasoning*5 + u.CacheWrite + u.CacheRead/10
			usedTok += rawTok
			weightedTok += wTok
			usedCost += ev.CostUSD
			if ev.IsSession {
				if ev.SessionIdx >= 0 {
					if !seenSessions[ev.SessionIdx] {
						seenSessions[ev.SessionIdx] = true
						sessionsInWin++
					}
				} else {
					sessionsInWin++
				}
				baseTurns := 1
				if ev.MessageCount > 0 {
					baseTurns = maxInt(1, ev.MessageCount/2)
				}
				turnsInWin += baseTurns
			} else {
				calls := ev.CallCount
				if calls <= 0 {
					calls = 1
				}
				reqsInWin += calls
				turnsInWin += calls
			}
			if earliestExact.IsZero() || evEarliest.Before(earliestExact) {
				earliestExact = evEarliest
			}
		}
		earliest := earliestExact

		st := QuotaWindowStatus{
			UncertainTokens: uncertainTokens,
			ID:              sp.id,
			Provider:        sp.provider,
			PlanLabel:       sp.planLabel,
			WindowKind:      sp.windowKind,
			WindowDuration:  sp.windowDur,
			UsedTokens:      usedTok,
			EstimatedLimit:  sp.tokenLimit,
			UnitLimit:       sp.unitLimit,
			UnitName:        sp.unitName,
			UsedCostUSD:     usedCost,
			SessionsInWin:   sessionsInWin,
			RequestsInWin:   reqsInWin,
			WindowStart:     winStart,
			Active:          activeSet[sp.provider] || usedTok > 0 || sessionsInWin > 0 || reqsInWin > 0,
			Status:          "idle",
		}

		switch sp.unitName {
		case "credits":
			// Kiro Credits 估算：每 50k token 约 1 credit，或每次交互保底 0.5 credit
			fromTok := float64(usedTok) / 50_000.0
			fromTurns := float64(turnsInWin) * 0.5
			st.UsedUnits = maxFloat64(fromTok, fromTurns)
			if sp.unitLimit > 0 {
				st.ProgressPct = (st.UsedUnits / sp.unitLimit) * 100.0
			}
		case "requests":
			// Copilot Premium Requests 估算：按交互轮次或每 20k token 折算
			fromTok := float64(usedTok) / 20_000.0
			fromTurns := float64(turnsInWin)
			st.UsedUnits = maxFloat64(fromTok, fromTurns)
			if sp.unitLimit > 0 {
				st.ProgressPct = (st.UsedUnits / sp.unitLimit) * 100.0
			}
		default:
			if sp.tokenLimit > 0 {
				eff := weightedTok
				if eff <= 0 && usedTok > 0 {
					eff = usedTok
				}
				st.ProgressPct = (float64(eff) / float64(sp.tokenLimit)) * 100.0
			}
		}

		if !earliest.IsZero() {
			st.ResetAt = earliest.Add(sp.windowDur)
			if rem := st.ResetAt.Sub(now); rem > 0 {
				st.ResetIn = rem
			}
		}

		switch {
		case st.ProgressPct >= 90.0:
			st.Status = "critical"
		case st.ProgressPct >= 70.0:
			st.Status = "warn"
		case usedTok > 0 || sessionsInWin > 0 || reqsInWin > 0:
			st.Status = "ok"
		default:
			st.Status = "idle"
		}

		out = append(out, st)
	}
	return out
}

func splitEnvAndAgent(raw string) (envKey, agentKey string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "direct"
	}
	if idx := strings.LastIndexByte(s, ':'); idx > 0 && idx < len(s)-1 {
		return normEnvKey(s[:idx]), normalizeAgentID(s[idx+1:])
	}
	return "", normalizeAgentID(s)
}

func normEnvKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	return strings.Trim(s, ":")
}

func addNormalizedUsage(a, b normalizedTokenUsage) normalizedTokenUsage {
	return normalizedTokenUsage{
		TotalInput:         a.TotalInput + b.TotalInput,
		NonCachedInput:     a.NonCachedInput + b.NonCachedInput,
		CacheRead:          a.CacheRead + b.CacheRead,
		CacheWrite:         a.CacheWrite + b.CacheWrite,
		TotalOutput:        a.TotalOutput + b.TotalOutput,
		NonReasoningOutput: a.NonReasoningOutput + b.NonReasoningOutput,
		Reasoning:          a.Reasoning + b.Reasoning,
		TotalTokens:        a.TotalTokens + b.TotalTokens,
	}
}

func normalizeUnixTime(candidates ...int64) time.Time {
	for _, ts := range candidates {
		if ts <= 0 {
			continue
		}
		// 毫秒时间戳（>= 1e11）直接按 UnixMilli 解析，否则按秒解析
		if ts >= 100_000_000_000 {
			return time.UnixMilli(ts)
		}
		return time.Unix(ts, 0)
	}
	return time.Time{}
}

func normalizeAgentID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "direct"
	}
	if idx := strings.LastIndexByte(s, ':'); idx >= 0 && idx < len(s)-1 {
		s = s[idx+1:]
	}
	switch s {
	case "grok":
		return "grokbuild"
	case "claude-code", "claude_code":
		return "claude"
	case "github-copilot", "github_copilot":
		return "copilot"
	default:
		return s
	}
}

func quotaProviderForAgent(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude", "claude_desktop", "claude-code", "claude_code":
		return "claude"
	case "codex", "codex_desktop", "openai":
		return "codex"
	case "kiro", "kiro_cli", "kiro-cli":
		return "kiro"
	case "copilot", "github_copilot", "github-copilot":
		return "copilot"
	default:
		return ""
	}
}

func defaultAgentDisplayName(agentID string) string {
	switch agentID {
	case "claude":
		return "Claude Code"
	case "claude_desktop":
		return "Claude Desktop"
	case "codex":
		return "Codex CLI"
	case "gemini":
		return "Gemini CLI"
	case "grokbuild":
		return "Grok Build"
	case "opencode":
		return "OpenCode"
	case "kiro":
		return "Kiro"
	case "cursor":
		return "Cursor"
	case "antigravity":
		return "Antigravity"
	case "copilot":
		return "GitHub Copilot"
	case "direct":
		return "Direct"
	default:
		return agentID
	}
}

func cleanProjectPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimRight(s, `/\`)
	if s == "" {
		return strings.TrimSpace(raw)
	}
	return s
}

func normalizeProjectKey(clean string) string {
	// Linux/WSL 路径保留大小写敏感语义，Windows 盘符/UNC 路径做大小写折叠去重
	if strings.HasPrefix(clean, "/") {
		return clean
	}
	return strings.ToLower(strings.ReplaceAll(clean, `/`, `\`))
}

func projectShortLabel(dir string) string {
	clean := cleanProjectPath(dir)
	if clean == "" {
		return ""
	}
	// 同时兼容 Windows 反斜杠与 POSIX 斜杠路径
	slash := strings.ReplaceAll(clean, `\`, "/")
	base := filepath.Base(slash)
	if base == "" || base == "." || base == "/" {
		return clean
	}
	return base
}

func calendarDayDiff(startDay, endDay time.Time) int {
	sUTC := time.Date(startDay.Year(), startDay.Month(), startDay.Day(), 0, 0, 0, 0, time.UTC)
	eUTC := time.Date(endDay.Year(), endDay.Month(), endDay.Day(), 0, 0, 0, 0, time.UTC)
	diff := int(eUTC.Sub(sUTC) / (24 * time.Hour))
	if diff < 0 {
		return 0
	}
	return diff
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func clampNonNegInt64(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func maxFloat64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
