package cmdguide

import (
	"sort"
	"strings"

	"agent_deck/internal/kit/fuzzy"
)

var builtinMatrix []MatrixRow

func init() {
	builtinMatrix = buildBuiltinMatrix()
	sort.SliceStable(builtinMatrix, func(i, j int) bool {
		if builtinMatrix[i].Hot != builtinMatrix[j].Hot {
			return builtinMatrix[i].Hot
		}
		if builtinMatrix[i].Rank != builtinMatrix[j].Rank {
			return builtinMatrix[i].Rank > builtinMatrix[j].Rank
		}
		return i < j
	})
}

// Matrix 返回按真实日常使用频次排序的跨 Agent 同义命令对照矩阵（Rosetta Stone）
func Matrix() []MatrixRow {
	out := make([]MatrixRow, len(builtinMatrix))
	copy(out, builtinMatrix)
	return out
}

// FilterMatrix 按高频精选、分类与模糊搜索关键词过滤跨 Agent 对照行；
// 查询为空时保持原高频排序，有查询词时按 fuzzy.Match 得分降序稳定排列。
func FilterMatrix(rows []MatrixRow, hotOnly bool, cat CommandCategory, query string, resolveText func(string) string) []MatrixRow {
	q := strings.TrimSpace(query)
	if q == "" {
		out := make([]MatrixRow, 0, len(rows))
		for _, r := range rows {
			if hotOnly && !r.Hot {
				continue
			}
			if cat != "" && r.Category != cat {
				continue
			}
			out = append(out, r)
		}
		return out
	}

	type scoredRow struct {
		row   MatrixRow
		score int
	}
	scored := make([]scoredRow, 0, len(rows))
	for _, r := range rows {
		if hotOnly && !r.Hot {
			continue
		}
		if cat != "" && r.Category != cat {
			continue
		}
		score, ok := matrixRowFuzzyScore(r, q, resolveText)
		if !ok {
			continue
		}
		scored = append(scored, scoredRow{row: r, score: score})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].score > scored[j].score
	})
	out := make([]MatrixRow, len(scored))
	for i, s := range scored {
		out[i] = s.row
	}
	return out
}

func matrixRowFuzzyScore(r MatrixRow, q string, resolveText func(string) string) (int, bool) {
	matched := false
	best := 0
	consider := func(text string, bonus int) {
		if strings.TrimSpace(text) == "" {
			return
		}
		if res, ok := fuzzy.Match(q, text); ok {
			sc := res.Score + bonus
			if !matched || sc > best {
				best = sc
				matched = true
			}
		}
	}

	var sb strings.Builder
	if resolveText != nil {
		intent := resolveText(r.IntentKey)
		desc := resolveText(r.DescKey)
		consider(intent, 15)
		consider(desc, 0)
		sb.WriteString(intent)
		sb.WriteByte(' ')
		sb.WriteString(desc)
	}
	for _, kw := range r.Keywords {
		consider(kw, 10)
		sb.WriteByte(' ')
		sb.WriteString(kw)
	}
	seen := make(map[string]bool, len(CoreAgentIDs))
	for _, agID := range CoreAgentIDs {
		seen[agID] = true
		cell, ok := r.Cells[agID]
		if !ok {
			continue
		}
		consider(cell.Command, 20)
		consider(agID, 0)
		if cell.Command != "" {
			sb.WriteByte(' ')
			sb.WriteString(agID)
			sb.WriteByte(' ')
			sb.WriteString(cell.Command)
		}
	}
	for agID, cell := range r.Cells {
		if seen[agID] {
			continue
		}
		consider(cell.Command, 20)
		consider(agID, 0)
		if cell.Command != "" {
			sb.WriteByte(' ')
			sb.WriteString(agID)
			sb.WriteByte(' ')
			sb.WriteString(cell.Command)
		}
	}
	consider(sb.String(), -4)
	return best, matched
}

func buildBuiltinMatrix() []MatrixRow {
	return []MatrixRow{
		{
			ID: "autonomous_goal", Category: CatWorkflow, Rank: 100, Hot: true,
			IntentKey: "t_cmdguide_mx_goal_title", DescKey: "t_cmdguide_mx_goal_desc",
			Keywords: []string{"goal", "loop", "schedule", "autonomous", "目标", "长任务", "定时"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/goal / /loop"},
				"codex":       {Command: "/goal"},
				"antigravity": {Command: "/goal / /schedule"},
				"gemini":      {Command: ""},
				"grokbuild":   {Command: "/goal / /loop"},
				"opencode":    {Command: ""},
				"kiro":        {Command: ""},
				"cursor":      {Command: ""},
			},
		},
		{
			ID: "resume_last", Category: CatSession, Rank: 98, Hot: true,
			IntentKey: "t_cmdguide_mx_resume_title", DescKey: "t_cmdguide_mx_resume_desc",
			Keywords: []string{"resume", "continue", "last", "恢复", "续接", "历史"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "claude -c / /resume"},
				"codex":       {Command: "codex resume --last / /resume"},
				"antigravity": {Command: "agy -c / /resume"},
				"gemini":      {Command: "/resume"},
				"grokbuild":   {Command: "grok -c / /resume / grok sessions"},
				"opencode":    {Command: "opencode -c / /sessions"},
				"kiro":        {Command: "kiro-cli chat --resume"},
				"cursor":      {Command: "agent resume"},
			},
		},
		{
			ID: "switch_model", Category: CatModel, Rank: 96, Hot: true,
			IntentKey: "t_cmdguide_mx_model_title", DescKey: "t_cmdguide_mx_model_desc",
			Keywords: []string{"model", "switch", "模型", "切换"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/model / --model"},
				"codex":       {Command: "/model / -m"},
				"antigravity": {Command: "/model / --model"},
				"gemini":      {Command: "/model"},
				"grokbuild":   {Command: "/model / grok models"},
				"opencode":    {Command: "/models"},
				"kiro":        {Command: "/model"},
				"cursor":      {Command: "/model / --model"},
			},
		},
		{
			ID: "reasoning_effort", Category: CatModel, Rank: 95, Hot: true,
			IntentKey: "t_cmdguide_mx_effort_title", DescKey: "t_cmdguide_mx_effort_desc",
			Keywords: []string{"effort", "thinking", "reasoning", "推理", "强度"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/effort / --effort"},
				"codex":       {Command: "/model / -c model_reasoning_effort=..."},
				"antigravity": {Command: "/effort / --effort"},
				"gemini":      {Command: "/settings"},
				"grokbuild":   {Command: "/effort / --effort"},
				"opencode":    {Command: "/variants"},
				"kiro":        {Command: ""},
				"cursor":      {Command: ""},
			},
		},
		{
			ID: "compact_context", Category: CatDaily, Rank: 93, Hot: true,
			IntentKey: "t_cmdguide_mx_compact_title", DescKey: "t_cmdguide_mx_compact_desc",
			Keywords: []string{"compact", "compress", "context", "压缩", "上下文"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/compact"},
				"codex":       {Command: "/compact / /recap"},
				"antigravity": {Command: "/compact"},
				"gemini":      {Command: "/compress"},
				"grokbuild":   {Command: "/compact"},
				"opencode":    {Command: "/compact"},
				"kiro":        {Command: "/compact"},
				"cursor":      {Command: "/compress"},
			},
		},
		{
			ID: "clear_session", Category: CatDaily, Rank: 91, Hot: true,
			IntentKey: "t_cmdguide_mx_clear_title", DescKey: "t_cmdguide_mx_clear_desc",
			Keywords: []string{"clear", "new", "reset", "清空", "新对话"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/clear"},
				"codex":       {Command: "/new / /clear"},
				"antigravity": {Command: "agy"},
				"gemini":      {Command: "/clear"},
				"grokbuild":   {Command: "/new"},
				"opencode":    {Command: "/new / /clear"},
				"kiro":        {Command: "/clear"},
				"cursor":      {Command: "agent"},
			},
		},
		{
			ID: "plan_interview", Category: CatWorkflow, Rank: 89, Hot: true,
			IntentKey: "t_cmdguide_mx_plan_title", DescKey: "t_cmdguide_mx_plan_desc",
			Keywords: []string{"plan", "grill", "design", "方案", "规划", "访谈"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/plan / --permission-mode plan"},
				"codex":       {Command: "/plan"},
				"antigravity": {Command: "/plan / /grill-me"},
				"gemini":      {Command: "/plan"},
				"grokbuild":   {Command: "/plan / /workflow"},
				"opencode":    {Command: "/agents"},
				"kiro":        {Command: ""},
				"cursor":      {Command: ""},
			},
		},
		{
			ID: "review_diff", Category: CatWorkflow, Rank: 88, Hot: true,
			IntentKey: "t_cmdguide_mx_review_title", DescKey: "t_cmdguide_mx_review_desc",
			Keywords: []string{"review", "diff", "audit", "审查", "代码评审"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/review / /simplify"},
				"codex":       {Command: "/review / /diff"},
				"antigravity": {Command: ""},
				"gemini":      {Command: ""},
				"grokbuild":   {Command: ""},
				"opencode":    {Command: "/diff"},
				"kiro":        {Command: ""},
				"cursor":      {Command: ""},
			},
		},
		{
			ID: "export_rewind", Category: CatSession, Rank: 84,
			IntentKey: "t_cmdguide_mx_export_title", DescKey: "t_cmdguide_mx_export_desc",
			Keywords: []string{"export", "rewind", "copy", "undo", "导出", "回退"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/export / /rewind"},
				"codex":       {Command: "/export / /copy / /import"},
				"antigravity": {Command: "/artifact"},
				"gemini":      {Command: "/chat share / /rewind"},
				"grokbuild":   {Command: "/export / /rewind"},
				"opencode":    {Command: "/export / /undo"},
				"kiro":        {Command: "/save"},
				"cursor":      {Command: ""},
			},
		},
		{
			ID: "fork_worktree", Category: CatSession, Rank: 82,
			IntentKey: "t_cmdguide_mx_fork_title", DescKey: "t_cmdguide_mx_fork_desc",
			Keywords: []string{"fork", "worktree", "parallel", "branch", "分叉", "并行"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/worktree / --fork-session"},
				"codex":       {Command: "/fork / /worktree"},
				"antigravity": {Command: "/swarm"},
				"gemini":      {Command: "/chat save <tag>"},
				"grokbuild":   {Command: "/fork / grok worktree"},
				"opencode":    {Command: "/fork / /worktrees"},
				"kiro":        {Command: ""},
				"cursor":      {Command: ""},
			},
		},
		{
			ID: "permissions_yolo", Category: CatPermission, Rank: 80,
			IntentKey: "t_cmdguide_mx_yolo_title", DescKey: "t_cmdguide_mx_yolo_desc",
			Keywords: []string{"yolo", "permissions", "sandbox", "force", "权限", "跳过确认", "沙箱"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "--dangerously-skip-permissions", Risk: RiskDanger},
				"codex":       {Command: "--sandbox danger-full-access", Risk: RiskDanger},
				"antigravity": {Command: "--dangerously-skip-permissions", Risk: RiskDanger},
				"gemini":      {Command: "/permissions", Risk: RiskConfig},
				"grokbuild":   {Command: "/always-approve on", Risk: RiskDanger},
				"opencode":    {Command: "opencode --auto / /settings", Risk: RiskConfig},
				"kiro":        {Command: "/tools", Risk: RiskConfig},
				"cursor":      {Command: "agent --force", Risk: RiskDanger},
			},
		},
		{
			ID: "mcp_extensions", Category: CatExt, Rank: 78,
			IntentKey: "t_cmdguide_mx_mcp_title", DescKey: "t_cmdguide_mx_mcp_desc",
			Keywords: []string{"mcp", "skills", "hooks", "plugin", "扩展", "技能"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/mcp / /skills / /hooks"},
				"codex":       {Command: "/mcp / /skills / /hooks"},
				"antigravity": {Command: "agy mcp / agy plugin"},
				"gemini":      {Command: "/mcp / /skills / /hooks"},
				"grokbuild":   {Command: "/mcps / /plugins / /hooks"},
				"opencode":    {Command: "/mcps / /skills / /plugins"},
				"kiro":        {Command: "/mcp / /hooks"},
				"cursor":      {Command: "/mcp"},
			},
		},
		{
			ID: "side_question", Category: CatDaily, Rank: 75,
			IntentKey: "t_cmdguide_mx_side_title", DescKey: "t_cmdguide_mx_side_desc",
			Keywords: []string{"btw", "side", "aside", "旁路", "顺便问"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/btw {{question}}"},
				"codex":       {Command: "/side / /btw"},
				"antigravity": {Command: ""},
				"gemini":      {Command: ""},
				"grokbuild":   {Command: "/btw"},
				"opencode":    {Command: "/btw"},
				"kiro":        {Command: ""},
				"cursor":      {Command: ""},
			},
		},
		{
			ID: "status_usage", Category: CatDiag, Rank: 72,
			IntentKey: "t_cmdguide_mx_usage_title", DescKey: "t_cmdguide_mx_usage_desc",
			Keywords: []string{"status", "cost", "usage", "stats", "doctor", "用量", "费用", "诊断"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "/cost / /context / /doctor"},
				"codex":       {Command: "/status / /usage / codex doctor"},
				"antigravity": {Command: "agy usage / /statusline"},
				"gemini":      {Command: "/stats"},
				"grokbuild":   {Command: "/usage / /context / grok doctor"},
				"opencode":    {Command: "/status / /usage / /stats"},
				"kiro":        {Command: "/usage / /logdump"},
				"cursor":      {Command: "agent status"},
			},
		},
		{
			ID: "headless_pipe", Category: CatHeadless, Rank: 70,
			IntentKey: "t_cmdguide_mx_headless_title", DescKey: "t_cmdguide_mx_headless_desc",
			Keywords: []string{"pipe", "headless", "exec", "print", "ci", "管道", "无头"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: `claude -p "{{prompt}}"`},
				"codex":       {Command: `codex exec "{{prompt}}"`},
				"antigravity": {Command: `agy -p "{{prompt}}"`},
				"gemini":      {Command: `gemini -p "{{prompt}}"`},
				"grokbuild":   {Command: `grok -p "{{prompt}}"`},
				"opencode":    {Command: `opencode run "{{prompt}}"`},
				"kiro":        {Command: `kiro-cli chat`},
				"cursor":      {Command: `agent -p "{{prompt}}"`},
			},
		},
		{
			ID: "official_update", Category: CatDiag, Rank: 68,
			IntentKey: "t_cmdguide_mx_update_title", DescKey: "t_cmdguide_mx_update_desc",
			Keywords: []string{"update", "upgrade", "version", "更新", "升级"},
			Cells: map[string]MatrixCell{
				"claude":      {Command: "claude update"},
				"codex":       {Command: "codex update"},
				"antigravity": {Command: "agy update"},
				"gemini":      {Command: "/upgrade"},
				"grokbuild":   {Command: "grok update"},
				"opencode":    {Command: "opencode upgrade / /update"},
				"kiro":        {Command: "kiro-cli update"},
				"cursor":      {Command: "agent update"},
			},
		},
	}
}
