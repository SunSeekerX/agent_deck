package cmdguide

import (
	"sort"
	"strings"

	"agent_deck/internal/kit/fuzzy"
)

// CoreAgentIDs 返回官方命令手册覆盖的 8 大主力 Agent 顺序（按真实使用频次排前）
var CoreAgentIDs = []string{
	"codex",
	"claude",
	"antigravity",
	"gemini",
	"grokbuild",
	"opencode",
	"kiro",
	"cursor",
}

// AllCategories 返回命令分类筛选顺序
var AllCategories = []CommandCategory{
	CatDaily,
	CatSession,
	CatModel,
	CatWorkflow,
	CatPermission,
	CatExt,
	CatDiag,
	CatHeadless,
}

var builtinGuides []AgentGuide

func init() {
	builtinGuides = buildBuiltinGuides()
	// 按真实高频权重 Rank 降序排序每款 Agent 的命令清单，确保最高频命令永远置顶
	for i := range builtinGuides {
		cmds := builtinGuides[i].Commands
		sort.SliceStable(cmds, func(a, b int) bool {
			if cmds[a].Hot != cmds[b].Hot {
				return cmds[a].Hot
			}
			if cmds[a].Rank != cmds[b].Rank {
				return cmds[a].Rank > cmds[b].Rank
			}
			return a < b
		})
	}
}

// Catalog 返回全部内置官方 Agent 命令手册（只读快照副本）
func Catalog() []AgentGuide {
	out := make([]AgentGuide, len(builtinGuides))
	copy(out, builtinGuides)
	return out
}

// FindGuide 按 AgentID（兼容 agy/grok 等别名）查找官方命令手册
func FindGuide(agentID string) (AgentGuide, bool) {
	norm := NormalizeAgentID(agentID)
	for _, g := range builtinGuides {
		if g.ID == norm {
			return g, true
		}
	}
	return AgentGuide{}, false
}

// HasGuide 检查指定 Agent 是否有内置命令手册
func HasGuide(agentID string) bool {
	_, ok := FindGuide(agentID)
	return ok
}

// TotalCommandCount 返回内置官方命令总条数
func TotalCommandCount() int {
	n := 0
	for _, g := range builtinGuides {
		n += len(g.Commands)
	}
	return n
}

// FilterCommands 按高频精选、形态、分类与模糊搜索关键词过滤命令条目；
// 查询为空时保持真实高频降序，有查询词时按 fuzzy.Match 得分降序稳定排列。
func FilterCommands(entries []CommandEntry, hotOnly bool, kind CommandKind, cat CommandCategory, query string, resolveText func(key string) string) []CommandEntry {
	q := strings.TrimSpace(query)
	if q == "" {
		out := make([]CommandEntry, 0, len(entries))
		for _, e := range entries {
			if hotOnly && !e.Hot {
				continue
			}
			if kind != "" && e.Kind != kind {
				continue
			}
			if cat != "" && e.Category != cat {
				continue
			}
			out = append(out, e)
		}
		return out
	}

	type scoredEntry struct {
		entry CommandEntry
		score int
	}
	scored := make([]scoredEntry, 0, len(entries))
	for _, e := range entries {
		if hotOnly && !e.Hot {
			continue
		}
		if kind != "" && e.Kind != kind {
			continue
		}
		if cat != "" && e.Category != cat {
			continue
		}
		score, ok := commandFuzzyScore(e, q, resolveText)
		if !ok {
			continue
		}
		scored = append(scored, scoredEntry{entry: e, score: score})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].score > scored[j].score
	})
	out := make([]CommandEntry, len(scored))
	for i, s := range scored {
		out[i] = s.entry
	}
	return out
}

func commandFuzzyScore(e CommandEntry, q string, resolveText func(string) string) (int, bool) {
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

	consider(e.Command, 20)
	consider(e.Example, 10)
	consider(e.AgentID, 0)
	for _, kw := range e.Keywords {
		consider(kw, 5)
	}
	var desc, note string
	if resolveText != nil {
		desc = resolveText(e.DescKey)
		consider(desc, 0)
		if e.NoteKey != "" {
			note = resolveText(e.NoteKey)
			consider(note, 0)
		}
	}

	// Cross-field fallback so multi-token queries (e.g. "claude resume") can span AgentID + Command/Keywords.
	var sb strings.Builder
	sb.WriteString(e.AgentID)
	sb.WriteByte(' ')
	sb.WriteString(e.Command)
	if e.Example != "" {
		sb.WriteByte(' ')
		sb.WriteString(e.Example)
	}
	for _, kw := range e.Keywords {
		sb.WriteByte(' ')
		sb.WriteString(kw)
	}
	if desc != "" {
		sb.WriteByte(' ')
		sb.WriteString(desc)
	}
	if note != "" {
		sb.WriteByte(' ')
		sb.WriteString(note)
	}
	consider(sb.String(), -4)
	return best, matched
}

func buildBuiltinGuides() []AgentGuide {
	return []AgentGuide{
		buildCodexGuide(),
		buildClaudeGuide(),
		buildAntigravityGuide(),
		buildGeminiGuide(),
		buildGrokGuide(),
		buildOpenCodeGuide(),
		buildKiroGuide(),
		buildCursorGuide(),
	}
}

func buildClaudeGuide() AgentGuide {
	return AgentGuide{
		ID:              "claude",
		Name:            "Claude Code",
		ShortName:       "Claude",
		CLI:             "claude",
		BrandIconID:     "claude",
		DocsURL:         "https://docs.anthropic.com/en/docs/claude-code/cli-reference",
		VerifiedVersion: "2.1.293+",
		SummaryKey:      "t_cmdguide_agent_claude_summary",
		Commands: []CommandEntry{
			// 高频必用（按真实开发者调用频率降序）
			{ID: "cc_goal", AgentID: "claude", Command: "/goal", Example: "/goal {{objective}}", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 100, Hot: true, DescKey: "t_cmdguide_cc_goal", SupportsArgs: true, Keywords: []string{"goal", "autonomous", "long", "目标", "长任务"}},
			{ID: "cc_effort", AgentID: "claude", Command: "/effort", Example: "/effort high", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 98, Hot: true, DescKey: "t_cmdguide_cc_effort", SupportsArgs: true, Keywords: []string{"effort", "thinking", "reasoning", "推理", "强度"}},
			{ID: "cc_resume", AgentID: "claude", Command: "/resume", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 96, Hot: true, DescKey: "t_cmdguide_cc_resume", SupportsArgs: true, Keywords: []string{"resume", "history", "continue", "恢复", "历史"}},
			{ID: "cc_model", AgentID: "claude", Command: "/model", Example: "/model opus[1m]", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 95, Hot: true, DescKey: "t_cmdguide_cc_model", SupportsArgs: true, Keywords: []string{"model", "opus", "sonnet", "haiku", "模型"}},
			{ID: "cc_export", AgentID: "claude", Command: "/export", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 93, Hot: true, DescKey: "t_cmdguide_cc_export", SupportsArgs: true, Keywords: []string{"export", "markdown", "transcript", "导出"}},
			{ID: "cc_compact", AgentID: "claude", Command: "/compact", Example: "/compact focus on auth changes", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 92, Hot: true, DescKey: "t_cmdguide_cc_compact", SupportsArgs: true, Keywords: []string{"compact", "compress", "context", "压缩", "上下文"}},
			{ID: "cc_clear", AgentID: "claude", Command: "/clear", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 90, Hot: true, DescKey: "t_cmdguide_cc_clear", Keywords: []string{"clear", "reset", "new", "清空"}},
			{ID: "cc_plan", AgentID: "claude", Command: "/plan", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 89, Hot: true, DescKey: "t_cmdguide_cc_plan", SupportsArgs: true, Keywords: []string{"plan", "design", "方案", "规划"}},
			{ID: "cc_cli_continue", AgentID: "claude", Command: "claude -c", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 88, Hot: true, DescKey: "t_cmdguide_cc_cli_continue", Keywords: []string{"continue", "last", "续接"}},
			{ID: "cc_cli_resume", AgentID: "claude", Command: "claude -r {{session}}", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 87, Hot: true, DescKey: "t_cmdguide_cc_cli_resume", SupportsArgs: true, Keywords: []string{"resume", "session", "恢复"}},
			{ID: "cc_cli_model", AgentID: "claude", Command: "claude --model {{model}} --effort {{effort}}", Example: "claude --model opus[1m] --effort high", Kind: KindCLI, Category: CatModel, Risk: RiskSafe, Rank: 86, Hot: true, DescKey: "t_cmdguide_cc_cli_model", SupportsArgs: true, Keywords: []string{"model", "effort", "launch", "模型"}},
			{ID: "cc_rewind", AgentID: "claude", Command: "/rewind", Kind: KindSlash, Category: CatSession, Risk: RiskConfig, Rank: 84, Hot: true, DescKey: "t_cmdguide_cc_rewind", Keywords: []string{"rewind", "undo", "checkpoint", "回退", "撤销"}},
			{ID: "cc_context", AgentID: "claude", Command: "/context", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 83, Hot: true, DescKey: "t_cmdguide_cc_context", Keywords: []string{"context", "tokens", "usage", "上下文", "占比"}},
			{ID: "cc_cost", AgentID: "claude", Command: "/cost", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 82, Hot: true, DescKey: "t_cmdguide_cc_cost", Keywords: []string{"cost", "billing", "token", "费用"}},
			{ID: "cc_review", AgentID: "claude", Command: "/review", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 81, Hot: true, DescKey: "t_cmdguide_cc_review", Keywords: []string{"review", "pr", "audit", "审查"}},
			{ID: "cc_permissions", AgentID: "claude", Command: "/permissions", Kind: KindSlash, Category: CatPermission, Risk: RiskConfig, Rank: 80, Hot: true, DescKey: "t_cmdguide_cc_permissions", Keywords: []string{"permissions", "allow", "deny", "权限"}},
			{ID: "cc_mcp", AgentID: "claude", Command: "/mcp", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 79, Hot: true, DescKey: "t_cmdguide_cc_mcp", Keywords: []string{"mcp", "server", "tools"}},
			{ID: "cc_cli_update", AgentID: "claude", Command: "claude update", Kind: KindCLI, Category: CatDiag, Risk: RiskConfig, Rank: 78, Hot: true, DescKey: "t_cmdguide_cc_cli_update", Keywords: []string{"update", "upgrade", "更新"}},
			{ID: "cc_prefix_at", AgentID: "claude", Command: "@{{path}}", Example: "@app/main.go", Kind: KindPrefix, Category: CatDaily, Risk: RiskSafe, Rank: 77, Hot: true, DescKey: "t_cmdguide_cc_prefix_at", SupportsArgs: true, Keywords: []string{"at", "mention", "file", "引用文件"}},
			{ID: "cc_prefix_bang", AgentID: "claude", Command: "!{{command}}", Example: "!git status", Kind: KindPrefix, Category: CatDaily, Risk: RiskSafe, Rank: 76, Hot: true, DescKey: "t_cmdguide_cc_prefix_bang", SupportsArgs: true, Keywords: []string{"bang", "bash", "shell", "终端"}},
			// 进阶与扩展命令
			{ID: "cc_btw", AgentID: "claude", Command: "/btw", Example: "/btw {{question}}", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 72, DescKey: "t_cmdguide_cc_btw", SupportsArgs: true, Keywords: []string{"btw", "side", "aside", "旁路", "顺便"}},
			{ID: "cc_worktree", AgentID: "claude", Command: "/worktree", Kind: KindSlash, Category: CatWorkflow, Risk: RiskConfig, Rank: 71, DescKey: "t_cmdguide_cc_worktree", SupportsArgs: true, Keywords: []string{"worktree", "git", "branch", "并行"}},
			{ID: "cc_simplify", AgentID: "claude", Command: "/simplify", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 70, DescKey: "t_cmdguide_cc_simplify", Keywords: []string{"simplify", "refactor", "精简", "重构"}},
			{ID: "cc_fast", AgentID: "claude", Command: "/fast", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 69, DescKey: "t_cmdguide_cc_fast", Keywords: []string{"fast", "speed", "加速"}},
			{ID: "cc_loop", AgentID: "claude", Command: "/loop", Example: "/loop 10m check build status", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 68, DescKey: "t_cmdguide_cc_loop", SupportsArgs: true, Keywords: []string{"loop", "schedule", "cron", "定时", "循环"}},
			{ID: "cc_skills", AgentID: "claude", Command: "/skills", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 66, DescKey: "t_cmdguide_cc_skills", Keywords: []string{"skills", "技能"}},
			{ID: "cc_hooks", AgentID: "claude", Command: "/hooks", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 65, DescKey: "t_cmdguide_cc_hooks", Keywords: []string{"hooks", "lifecycle", "钩子"}},
			{ID: "cc_plugin", AgentID: "claude", Command: "/plugin", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 64, DescKey: "t_cmdguide_cc_plugin", Keywords: []string{"plugin", "marketplace", "插件"}},
			{ID: "cc_agents", AgentID: "claude", Command: "/agents", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 63, DescKey: "t_cmdguide_cc_agents", Keywords: []string{"agents", "subagent", "子代理"}},
			{ID: "cc_memory", AgentID: "claude", Command: "/memory", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 62, DescKey: "t_cmdguide_cc_memory", Keywords: []string{"memory", "claude.md", "记忆"}},
			{ID: "cc_init", AgentID: "claude", Command: "/init", Kind: KindSlash, Category: CatWorkflow, Risk: RiskConfig, Rank: 61, DescKey: "t_cmdguide_cc_init", Keywords: []string{"init", "claude.md", "初始化"}},
			{ID: "cc_status", AgentID: "claude", Command: "/status", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 60, DescKey: "t_cmdguide_cc_status", Keywords: []string{"status", "account", "状态"}},
			{ID: "cc_statusline", AgentID: "claude", Command: "/statusline", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 58, DescKey: "t_cmdguide_cc_statusline", Keywords: []string{"statusline", "bar", "状态栏"}},
			{ID: "cc_doctor", AgentID: "claude", Command: "/doctor", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 57, DescKey: "t_cmdguide_cc_doctor", Keywords: []string{"doctor", "health", "diagnose", "诊断"}},
			{ID: "cc_cli_fork", AgentID: "claude", Command: "claude -r {{session}} --fork-session", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 56, DescKey: "t_cmdguide_cc_cli_fork", SupportsArgs: true, Keywords: []string{"fork", "branch", "分叉"}},
			{ID: "cc_cli_print", AgentID: "claude", Command: `claude -p "{{prompt}}" --output-format json`, Kind: KindCLI, Category: CatHeadless, Risk: RiskSafe, Rank: 55, DescKey: "t_cmdguide_cc_cli_print", SupportsArgs: true, Keywords: []string{"print", "pipe", "headless", "json", "管道", "无头"}},
			{ID: "cc_cli_mcp", AgentID: "claude", Command: "claude mcp list", Kind: KindCLI, Category: CatExt, Risk: RiskSafe, Rank: 54, DescKey: "t_cmdguide_cc_cli_mcp", Keywords: []string{"mcp", "list", "add"}},
			{ID: "cc_cli_bg", AgentID: "claude", Command: "claude --bg", Kind: KindCLI, Category: CatHeadless, Risk: RiskSafe, Rank: 52, DescKey: "t_cmdguide_cc_cli_bg", Keywords: []string{"bg", "background", "attach", "后台"}},
			{ID: "cc_cli_yolo", AgentID: "claude", Command: "claude --dangerously-skip-permissions", Kind: KindCLI, Category: CatPermission, Risk: RiskDanger, Rank: 50, DescKey: "t_cmdguide_cc_cli_yolo", Keywords: []string{"dangerously", "yolo", "skip", "权限", "跳过"}},
		},
		Shortcuts: []ShortcutEntry{
			{AgentID: "claude", Keys: "Shift + Tab", DescKey: "t_cmdguide_sc_cc_shift_tab"},
			{AgentID: "claude", Keys: "Esc + Esc", DescKey: "t_cmdguide_sc_cc_esc_esc"},
			{AgentID: "claude", Keys: "Ctrl + O", DescKey: "t_cmdguide_sc_cc_ctrl_o"},
			{AgentID: "claude", Keys: "Ctrl + B", DescKey: "t_cmdguide_sc_cc_ctrl_b"},
			{AgentID: "claude", Keys: "Alt + P", DescKey: "t_cmdguide_sc_cc_alt_p"},
			{AgentID: "claude", Keys: "Alt + T", DescKey: "t_cmdguide_sc_cc_alt_t"},
			{AgentID: "claude", Keys: "Ctrl + L", DescKey: "t_cmdguide_sc_ctrl_l"},
			{AgentID: "claude", Keys: "Ctrl + C", DescKey: "t_cmdguide_sc_ctrl_c"},
		},
	}
}

func buildCodexGuide() AgentGuide {
	return AgentGuide{
		ID:              "codex",
		Name:            "Codex CLI",
		ShortName:       "Codex",
		CLI:             "codex",
		BrandIconID:     "codex",
		DocsURL:         "https://developers.openai.com/codex/cli",
		VerifiedVersion: "0.144+",
		SummaryKey:      "t_cmdguide_agent_codex_summary",
		Commands: []CommandEntry{
			// 高频必用（按真实开发者调用频率降序）
			{ID: "cx_goal", AgentID: "codex", Command: "/goal", Example: "/goal {{objective}}", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 100, Hot: true, DescKey: "t_cmdguide_cx_goal", SupportsArgs: true, Keywords: []string{"goal", "autonomous", "目标", "长任务"}},
			{ID: "cx_model", AgentID: "codex", Command: "/model", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 98, Hot: true, DescKey: "t_cmdguide_cx_model", SupportsArgs: true, Keywords: []string{"model", "effort", "reasoning", "模型", "推理"}},
			{ID: "cx_cli_resume", AgentID: "codex", Command: "codex resume --last", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 96, Hot: true, DescKey: "t_cmdguide_cx_cli_resume", Keywords: []string{"resume", "last", "续接"}},
			{ID: "cx_resume", AgentID: "codex", Command: "/resume", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 95, Hot: true, DescKey: "t_cmdguide_cx_resume", SupportsArgs: true, Keywords: []string{"resume", "history", "恢复"}},
			{ID: "cx_review", AgentID: "codex", Command: "/review", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 94, Hot: true, DescKey: "t_cmdguide_cx_review", SupportsArgs: true, Keywords: []string{"review", "audit", "diff", "审查"}},
			{ID: "cx_diff", AgentID: "codex", Command: "/diff", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 92, Hot: true, DescKey: "t_cmdguide_cx_diff", Keywords: []string{"diff", "git", "changes", "差异"}},
			{ID: "cx_plan", AgentID: "codex", Command: "/plan", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 90, Hot: true, DescKey: "t_cmdguide_cx_plan", SupportsArgs: true, Keywords: []string{"plan", "方案", "规划"}},
			{ID: "cx_compact", AgentID: "codex", Command: "/compact", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 89, Hot: true, DescKey: "t_cmdguide_cx_compact", Keywords: []string{"compact", "compress", "压缩"}},
			{ID: "cx_new", AgentID: "codex", Command: "/new", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 88, Hot: true, DescKey: "t_cmdguide_cx_new", SupportsArgs: true, Keywords: []string{"new", "clear", "新会话"}},
			{ID: "cx_cli_model", AgentID: "codex", Command: "codex -m {{model}} -c model_reasoning_effort={{effort}}", Example: "codex -m gpt-6-astra -c model_reasoning_effort=xhigh", Kind: KindCLI, Category: CatModel, Risk: RiskSafe, Rank: 87, Hot: true, DescKey: "t_cmdguide_cx_cli_model", SupportsArgs: true, Keywords: []string{"model", "config", "effort", "模型"}},
			{ID: "cx_import", AgentID: "codex", Command: "/import", Kind: KindSlash, Category: CatSession, Risk: RiskConfig, Rank: 86, Hot: true, DescKey: "t_cmdguide_cx_import", Keywords: []string{"import", "claude", "migrate", "导入"}},
			{ID: "cx_fork", AgentID: "codex", Command: "/fork", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 85, Hot: true, DescKey: "t_cmdguide_cx_fork", SupportsArgs: true, Keywords: []string{"fork", "branch", "分叉"}},
			{ID: "cx_worktree", AgentID: "codex", Command: "/worktree", Kind: KindSlash, Category: CatWorkflow, Risk: RiskConfig, Rank: 84, Hot: true, DescKey: "t_cmdguide_cx_worktree", Keywords: []string{"worktree", "git", "parallel", "并行"}},
			{ID: "cx_side", AgentID: "codex", Command: "/side", Example: "/side {{question}}", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 83, Hot: true, DescKey: "t_cmdguide_cx_side", SupportsArgs: true, Keywords: []string{"side", "btw", "aside", "旁路"}},
			{ID: "cx_permissions", AgentID: "codex", Command: "/permissions", Kind: KindSlash, Category: CatPermission, Risk: RiskConfig, Rank: 81, Hot: true, DescKey: "t_cmdguide_cx_permissions", SupportsArgs: true, Keywords: []string{"permissions", "sandbox", "approval", "权限", "沙箱"}},
			{ID: "cx_status", AgentID: "codex", Command: "/status", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 80, Hot: true, DescKey: "t_cmdguide_cx_status", Keywords: []string{"status", "tokens", "config", "状态"}},
			{ID: "cx_cli_update", AgentID: "codex", Command: "codex update", Kind: KindCLI, Category: CatDiag, Risk: RiskConfig, Rank: 79, Hot: true, DescKey: "t_cmdguide_cx_cli_update", Keywords: []string{"update", "upgrade", "更新"}},
			{ID: "cx_prefix_at", AgentID: "codex", Command: "@{{path}}", Kind: KindPrefix, Category: CatDaily, Risk: RiskSafe, Rank: 78, Hot: true, DescKey: "t_cmdguide_cc_prefix_at", SupportsArgs: true, Keywords: []string{"mention", "file", "引用"}},
			// 进阶与扩展命令
			{ID: "cx_presets", AgentID: "codex", Command: "/presets", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 74, DescKey: "t_cmdguide_cx_presets", Keywords: []string{"presets", "prompt", "template", "预设", "模板"}},
			{ID: "cx_copy", AgentID: "codex", Command: "/copy", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 73, DescKey: "t_cmdguide_cx_copy", Keywords: []string{"copy", "clipboard", "复制"}},
			{ID: "cx_export", AgentID: "codex", Command: "/export", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 72, DescKey: "t_cmdguide_cx_export", SupportsArgs: true, Keywords: []string{"export", "markdown", "导出"}},
			{ID: "cx_recap", AgentID: "codex", Command: "/recap", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 71, DescKey: "t_cmdguide_cx_recap", Keywords: []string{"recap", "summary", "总结"}},
			{ID: "cx_agents", AgentID: "codex", Command: "/agents", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 70, DescKey: "t_cmdguide_cx_agents", Keywords: []string{"agents", "subagents", "command center", "子代理"}},
			{ID: "cx_mcp", AgentID: "codex", Command: "/mcp", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 69, DescKey: "t_cmdguide_cx_mcp", SupportsArgs: true, Keywords: []string{"mcp", "tools", "login"}},
			{ID: "cx_skills", AgentID: "codex", Command: "/skills", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 68, DescKey: "t_cmdguide_cx_skills", Keywords: []string{"skills", "技能"}},
			{ID: "cx_hooks", AgentID: "codex", Command: "/hooks", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 67, DescKey: "t_cmdguide_cx_hooks", Keywords: []string{"hooks", "lifecycle", "钩子"}},
			{ID: "cx_memories", AgentID: "codex", Command: "/memories", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 66, DescKey: "t_cmdguide_cx_memories", Keywords: []string{"memories", "memory", "记忆"}},
			{ID: "cx_ps", AgentID: "codex", Command: "/ps", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 65, DescKey: "t_cmdguide_cx_ps", Keywords: []string{"ps", "background", "terminals", "后台终端"}},
			{ID: "cx_stop", AgentID: "codex", Command: "/stop", Kind: KindSlash, Category: CatDiag, Risk: RiskConfig, Rank: 64, DescKey: "t_cmdguide_cx_stop", Keywords: []string{"stop", "clean", "background", "停止后台"}},
			{ID: "cx_usage", AgentID: "codex", Command: "/usage", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 63, DescKey: "t_cmdguide_cx_usage", SupportsArgs: true, Keywords: []string{"usage", "quota", "用量"}},
			{ID: "cx_debug_config", AgentID: "codex", Command: "/debug-config", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 62, DescKey: "t_cmdguide_cx_debug_config", Keywords: []string{"debug", "config", "layers", "配置层"}},
			{ID: "cx_init", AgentID: "codex", Command: "/init", Kind: KindSlash, Category: CatWorkflow, Risk: RiskConfig, Rank: 61, DescKey: "t_cmdguide_cx_init", Keywords: []string{"init", "agents.md", "初始化"}},
			{ID: "cx_cli_exec", AgentID: "codex", Command: `codex exec "{{prompt}}"`, Kind: KindCLI, Category: CatHeadless, Risk: RiskSafe, Rank: 60, DescKey: "t_cmdguide_cx_cli_exec", SupportsArgs: true, Keywords: []string{"exec", "non-interactive", "headless", "无头"}},
			{ID: "cx_cli_review", AgentID: "codex", Command: "codex review", Kind: KindCLI, Category: CatWorkflow, Risk: RiskSafe, Rank: 59, DescKey: "t_cmdguide_cx_cli_review", Keywords: []string{"review", "git", "审查"}},
			{ID: "cx_cli_fork", AgentID: "codex", Command: "codex fork --last", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 58, DescKey: "t_cmdguide_cx_cli_fork", Keywords: []string{"fork", "last", "分叉"}},
			{ID: "cx_cli_doctor", AgentID: "codex", Command: "codex doctor", Kind: KindCLI, Category: CatDiag, Risk: RiskSafe, Rank: 56, DescKey: "t_cmdguide_cx_cli_doctor", Keywords: []string{"doctor", "health", "诊断"}},
			{ID: "cx_cli_daemon", AgentID: "codex", Command: "codex app-server daemon restart", Kind: KindCLI, Category: CatDiag, Risk: RiskConfig, Rank: 55, DescKey: "t_cmdguide_cx_cli_daemon", Keywords: []string{"daemon", "app-server", "restart", "重启服务"}},
			{ID: "cx_cli_yolo", AgentID: "codex", Command: "codex --sandbox danger-full-access", Kind: KindCLI, Category: CatPermission, Risk: RiskDanger, Rank: 50, DescKey: "t_cmdguide_cx_cli_yolo", Keywords: []string{"sandbox", "yolo", "danger", "沙箱"}},
		},
		Shortcuts: []ShortcutEntry{
			{AgentID: "codex", Keys: "Esc + Esc", DescKey: "t_cmdguide_sc_cx_esc_esc"},
			{AgentID: "codex", Keys: "Ctrl + G", DescKey: "t_cmdguide_sc_cx_ctrl_g"},
			{AgentID: "codex", Keys: "Ctrl + J", DescKey: "t_cmdguide_sc_cx_ctrl_j"},
			{AgentID: "codex", Keys: "Tab", DescKey: "t_cmdguide_sc_tab_complete"},
			{AgentID: "codex", Keys: "Ctrl + C", DescKey: "t_cmdguide_sc_ctrl_c"},
		},
	}
}

func buildAntigravityGuide() AgentGuide {
	return AgentGuide{
		ID:              "antigravity",
		Name:            "Antigravity (agy)",
		ShortName:       "Antigravity",
		CLI:             "agy",
		BrandIconID:     "antigravity",
		DocsURL:         "https://antigravity.google/docs/cli/reference",
		VerifiedVersion: "1.5.21+",
		SummaryKey:      "t_cmdguide_agent_agy_summary",
		Commands: []CommandEntry{
			// 高频必用
			{ID: "agy_goal", AgentID: "antigravity", Command: "/goal", Example: "/goal {{objective}}", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 100, Hot: true, DescKey: "t_cmdguide_agy_goal", SupportsArgs: true, Keywords: []string{"goal", "overnight", "autonomous", "目标", "长任务"}},
			{ID: "agy_resume", AgentID: "antigravity", Command: "/resume", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 96, Hot: true, DescKey: "t_cmdguide_agy_resume", Keywords: []string{"resume", "conversation", "恢复"}},
			{ID: "agy_model", AgentID: "antigravity", Command: "/model", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 95, Hot: true, DescKey: "t_cmdguide_agy_model", SupportsArgs: true, Keywords: []string{"model", "neon", "carbon", "模型"}},
			{ID: "agy_effort", AgentID: "antigravity", Command: "/effort", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 94, Hot: true, DescKey: "t_cmdguide_agy_effort", SupportsArgs: true, Keywords: []string{"effort", "xhigh", "high", "推理"}},
			{ID: "agy_grill", AgentID: "antigravity", Command: "/grill-me", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 92, Hot: true, DescKey: "t_cmdguide_agy_grill", Keywords: []string{"grill", "interview", "choices", "决策", "访谈"}},
			{ID: "agy_plan", AgentID: "antigravity", Command: "/plan", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 91, Hot: true, DescKey: "t_cmdguide_agy_plan", SupportsArgs: true, Keywords: []string{"plan", "design", "方案", "规划"}},
			{ID: "agy_compact", AgentID: "antigravity", Command: "/compact", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 90, Hot: true, DescKey: "t_cmdguide_agy_compact", Keywords: []string{"compact", "context", "压缩"}},
			{ID: "agy_swarm", AgentID: "antigravity", Command: "/swarm", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 88, Hot: true, DescKey: "t_cmdguide_agy_swarm", SupportsArgs: true, Keywords: []string{"swarm", "multi-agent", "team", "蜂群", "多智能体"}},
			{ID: "agy_cli_continue", AgentID: "antigravity", Command: "agy -c", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 87, Hot: true, DescKey: "t_cmdguide_agy_cli_continue", Keywords: []string{"continue", "last", "续接"}},
			{ID: "agy_cli_resume", AgentID: "antigravity", Command: "agy -r {{conversation_id}}", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 86, Hot: true, DescKey: "t_cmdguide_agy_cli_resume", SupportsArgs: true, Keywords: []string{"conversation", "resume", "恢复"}},
			{ID: "agy_statusline", AgentID: "antigravity", Command: "/statusline", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 84, Hot: true, DescKey: "t_cmdguide_agy_statusline", Keywords: []string{"statusline", "powerline", "状态栏"}},
			{ID: "agy_permissions", AgentID: "antigravity", Command: "/permissions", Kind: KindSlash, Category: CatPermission, Risk: RiskConfig, Rank: 83, Hot: true, DescKey: "t_cmdguide_agy_permissions", Keywords: []string{"permissions", "allow", "权限"}},
			{ID: "agy_cli_update", AgentID: "antigravity", Command: "agy update", Kind: KindCLI, Category: CatDiag, Risk: RiskConfig, Rank: 80, Hot: true, DescKey: "t_cmdguide_agy_cli_update", Keywords: []string{"update", "upgrade", "更新"}},
			// 进阶与扩展命令
			{ID: "agy_boost", AgentID: "antigravity", Command: "/boost", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 74, DescKey: "t_cmdguide_agy_boost", SupportsArgs: true, Keywords: []string{"boost", "deep", "verify", "深度"}},
			{ID: "agy_teamwork", AgentID: "antigravity", Command: "/teamwork", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 73, DescKey: "t_cmdguide_agy_teamwork", SupportsArgs: true, Keywords: []string{"teamwork", "agents", "协作"}},
			{ID: "agy_schedule", AgentID: "antigravity", Command: "/schedule", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 72, DescKey: "t_cmdguide_agy_schedule", SupportsArgs: true, Keywords: []string{"schedule", "cron", "timer", "定时"}},
			{ID: "agy_browser", AgentID: "antigravity", Command: "/browser", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 71, DescKey: "t_cmdguide_agy_browser", SupportsArgs: true, Keywords: []string{"browser", "web", "浏览器"}},
			{ID: "agy_learn", AgentID: "antigravity", Command: "/learn", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 70, DescKey: "t_cmdguide_agy_learn", Keywords: []string{"learn", "memory", "rule", "记忆", "沉淀"}},
			{ID: "agy_settings", AgentID: "antigravity", Command: "/settings", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 69, DescKey: "t_cmdguide_agy_settings", Keywords: []string{"settings", "config", "设置"}},
			{ID: "agy_artifact", AgentID: "antigravity", Command: "/artifact", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 68, DescKey: "t_cmdguide_agy_artifact", Keywords: []string{"artifact", "doc", "文档"}},
			{ID: "agy_cli_mode", AgentID: "antigravity", Command: "agy --mode {{mode}} --effort {{effort}}", Example: "agy --mode plan --effort xhigh", Kind: KindCLI, Category: CatModel, Risk: RiskSafe, Rank: 65, DescKey: "t_cmdguide_agy_cli_mode", SupportsArgs: true, Keywords: []string{"mode", "plan", "auto", "effort", "模式"}},
			{ID: "agy_cli_print", AgentID: "antigravity", Command: `agy -p "{{prompt}}" --output-format json`, Kind: KindCLI, Category: CatHeadless, Risk: RiskSafe, Rank: 62, DescKey: "t_cmdguide_agy_cli_print", SupportsArgs: true, Keywords: []string{"print", "headless", "json", "无头"}},
			{ID: "agy_cli_convs", AgentID: "antigravity", Command: "agy conversations list", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 60, DescKey: "t_cmdguide_agy_cli_convs", Keywords: []string{"conversations", "list", "compact", "会话"}},
			{ID: "agy_cli_usage", AgentID: "antigravity", Command: "agy usage", Kind: KindCLI, Category: CatDiag, Risk: RiskSafe, Rank: 58, DescKey: "t_cmdguide_agy_cli_usage", Keywords: []string{"usage", "quota", "额度"}},
			{ID: "agy_cli_yolo", AgentID: "antigravity", Command: "agy --dangerously-skip-permissions", Kind: KindCLI, Category: CatPermission, Risk: RiskDanger, Rank: 50, DescKey: "t_cmdguide_agy_cli_yolo", Keywords: []string{"dangerously", "skip", "yolo", "权限"}},
		},
		Shortcuts: []ShortcutEntry{
			{AgentID: "antigravity", Keys: "Ctrl + D Ctrl + D", DescKey: "t_cmdguide_sc_agy_exit"},
			{AgentID: "antigravity", Keys: "Shift + Tab", DescKey: "t_cmdguide_sc_cc_shift_tab"},
			{AgentID: "antigravity", Keys: "Tab", DescKey: "t_cmdguide_sc_tab_complete"},
			{AgentID: "antigravity", Keys: "Ctrl + C", DescKey: "t_cmdguide_sc_ctrl_c"},
		},
	}
}

func buildGeminiGuide() AgentGuide {
	return AgentGuide{
		ID:              "gemini",
		Name:            "Gemini CLI",
		ShortName:       "Gemini",
		CLI:             "gemini",
		BrandIconID:     "gemini",
		DocsURL:         "https://github.com/google-gemini/gemini-cli/blob/main/docs/reference/commands.md",
		VerifiedVersion: "official",
		SummaryKey:      "t_cmdguide_agent_gemini_summary",
		Commands: []CommandEntry{
			{ID: "gm_model", AgentID: "gemini", Command: "/model", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 96, Hot: true, DescKey: "t_cmdguide_gm_model", Keywords: []string{"model", "模型"}},
			{ID: "gm_compress", AgentID: "gemini", Command: "/compress", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 94, Hot: true, DescKey: "t_cmdguide_gm_compress", Keywords: []string{"compress", "compact", "context", "压缩"}},
			{ID: "gm_resume", AgentID: "gemini", Command: "/resume", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 92, Hot: true, DescKey: "t_cmdguide_gm_resume", SupportsArgs: true, Keywords: []string{"resume", "chat", "checkpoint", "恢复"}},
			{ID: "gm_clear", AgentID: "gemini", Command: "/clear", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 90, Hot: true, DescKey: "t_cmdguide_gm_clear", Keywords: []string{"clear", "reset", "清空"}},
			{ID: "gm_plan", AgentID: "gemini", Command: "/plan", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 88, Hot: true, DescKey: "t_cmdguide_gm_plan", Keywords: []string{"plan", "规划"}},
			{ID: "gm_rewind", AgentID: "gemini", Command: "/rewind", Kind: KindSlash, Category: CatSession, Risk: RiskConfig, Rank: 85, Hot: true, DescKey: "t_cmdguide_gm_rewind", Keywords: []string{"rewind", "restore", "回退"}},
			{ID: "gm_permissions", AgentID: "gemini", Command: "/permissions", Kind: KindSlash, Category: CatPermission, Risk: RiskConfig, Rank: 83, Hot: true, DescKey: "t_cmdguide_gm_permissions", Keywords: []string{"permissions", "policies", "权限"}},
			{ID: "gm_mcp", AgentID: "gemini", Command: "/mcp", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 82, Hot: true, DescKey: "t_cmdguide_gm_mcp", Keywords: []string{"mcp", "tools"}},
			{ID: "gm_prefix_at", AgentID: "gemini", Command: "@{{path}}", Kind: KindPrefix, Category: CatDaily, Risk: RiskSafe, Rank: 80, Hot: true, DescKey: "t_cmdguide_cc_prefix_at", SupportsArgs: true, Keywords: []string{"at", "file", "引用"}},
			{ID: "gm_prefix_bang", AgentID: "gemini", Command: "!{{command}}", Kind: KindPrefix, Category: CatDaily, Risk: RiskSafe, Rank: 79, Hot: true, DescKey: "t_cmdguide_cc_prefix_bang", SupportsArgs: true, Keywords: []string{"shell", "bash", "终端"}},
			{ID: "gm_chat_save", AgentID: "gemini", Command: "/chat save {{tag}}", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 72, DescKey: "t_cmdguide_gm_chat_save", SupportsArgs: true, Keywords: []string{"chat", "save", "checkpoint", "快照"}},
			{ID: "gm_chat_share", AgentID: "gemini", Command: "/chat share {{file}}", Example: "/chat share session.md", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 70, DescKey: "t_cmdguide_gm_chat_share", SupportsArgs: true, Keywords: []string{"share", "export", "markdown", "导出"}},
			{ID: "gm_dir_add", AgentID: "gemini", Command: "/directory add {{path}}", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 68, DescKey: "t_cmdguide_gm_dir_add", SupportsArgs: true, Keywords: []string{"directory", "dir", "workspace", "目录"}},
			{ID: "gm_agents", AgentID: "gemini", Command: "/agents list", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 66, DescKey: "t_cmdguide_gm_agents", Keywords: []string{"agents", "subagent", "子代理"}},
			{ID: "gm_skills", AgentID: "gemini", Command: "/skills", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 65, DescKey: "t_cmdguide_gm_skills", Keywords: []string{"skills", "技能"}},
			{ID: "gm_hooks", AgentID: "gemini", Command: "/hooks list", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 64, DescKey: "t_cmdguide_gm_hooks", Keywords: []string{"hooks", "钩子"}},
			{ID: "gm_commands", AgentID: "gemini", Command: "/commands reload", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 63, DescKey: "t_cmdguide_gm_commands", Keywords: []string{"commands", "toml", "reload", "自定义命令"}},
			{ID: "gm_shells", AgentID: "gemini", Command: "/shells", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 62, DescKey: "t_cmdguide_gm_shells", Keywords: []string{"shells", "bashes", "后台终端"}},
			{ID: "gm_stats", AgentID: "gemini", Command: "/stats", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 61, DescKey: "t_cmdguide_gm_stats", Keywords: []string{"stats", "tokens", "统计"}},
			{ID: "gm_copy", AgentID: "gemini", Command: "/copy", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 60, DescKey: "t_cmdguide_gm_copy", Keywords: []string{"copy", "clipboard", "复制"}},
			{ID: "gm_cli_print", AgentID: "gemini", Command: `gemini -p "{{prompt}}"`, Kind: KindCLI, Category: CatHeadless, Risk: RiskSafe, Rank: 58, DescKey: "t_cmdguide_gm_cli_print", SupportsArgs: true, Keywords: []string{"print", "headless", "管道"}},
		},
		Shortcuts: []ShortcutEntry{
			{AgentID: "gemini", Keys: "Ctrl + L", DescKey: "t_cmdguide_sc_gm_ctrl_l"},
			{AgentID: "gemini", Keys: "Tab", DescKey: "t_cmdguide_sc_tab_complete"},
			{AgentID: "gemini", Keys: "Ctrl + C", DescKey: "t_cmdguide_sc_ctrl_c"},
		},
	}
}

func buildGrokGuide() AgentGuide {
	return AgentGuide{
		ID:              "grokbuild",
		Name:            "Grok Build",
		ShortName:       "Grok",
		CLI:             "grok",
		BrandIconID:     "grokbuild",
		DocsURL:         "https://docs.x.ai/docs/grok-cli",
		VerifiedVersion: "official",
		SummaryKey:      "t_cmdguide_agent_grok_summary",
		Commands: []CommandEntry{
			{ID: "gk_goal", AgentID: "grokbuild", Command: "/goal", Example: "/goal {{objective}}", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 98, Hot: true, DescKey: "t_cmdguide_gk_goal", SupportsArgs: true, Keywords: []string{"goal", "status", "pause", "resume", "目标"}},
			{ID: "gk_compact", AgentID: "grokbuild", Command: "/compact", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 94, Hot: true, DescKey: "t_cmdguide_gk_compact", Keywords: []string{"compact", "compress", "压缩"}},
			{ID: "gk_loop", AgentID: "grokbuild", Command: "/loop", Example: "/loop 30m check deploy status", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 90, Hot: true, DescKey: "t_cmdguide_gk_loop", SupportsArgs: true, Keywords: []string{"loop", "schedule", "cron", "循环"}},
			{ID: "gk_research", AgentID: "grokbuild", Command: "/deep-research {{query}}", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 88, Hot: true, DescKey: "t_cmdguide_gk_research", SupportsArgs: true, Keywords: []string{"deep-research", "parallel", "调研"}},
			{ID: "gk_cli_sessions", AgentID: "grokbuild", Command: "grok sessions", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 86, Hot: true, DescKey: "t_cmdguide_gk_cli_sessions", Keywords: []string{"sessions", "restore", "search", "会话"}},
			{ID: "gk_context", AgentID: "grokbuild", Command: "/context", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 84, Hot: true, DescKey: "t_cmdguide_gk_context", Keywords: []string{"context", "stats", "上下文"}},
			{ID: "gk_cli_update", AgentID: "grokbuild", Command: "grok update", Kind: KindCLI, Category: CatDiag, Risk: RiskConfig, Rank: 82, Hot: true, DescKey: "t_cmdguide_gk_cli_update", Keywords: []string{"update", "upgrade", "更新"}},
			{ID: "gk_workflow", AgentID: "grokbuild", Command: "/workflow", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 74, DescKey: "t_cmdguide_gk_workflow", SupportsArgs: true, Keywords: []string{"workflow", "run", "工作流"}},
			{ID: "gk_sess_info", AgentID: "grokbuild", Command: "/session-info", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 72, DescKey: "t_cmdguide_gk_sess_info", Keywords: []string{"session", "info", "model", "会话信息"}},
			{ID: "gk_memory", AgentID: "grokbuild", Command: "/memory", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 70, DescKey: "t_cmdguide_gk_memory", Keywords: []string{"memory", "mem", "flush", "dream", "记忆"}},
			{ID: "gk_hooks", AgentID: "grokbuild", Command: "/hooks", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 68, DescKey: "t_cmdguide_gk_hooks", Keywords: []string{"hooks", "trust", "钩子"}},
			{ID: "gk_plugins", AgentID: "grokbuild", Command: "/plugins", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 66, DescKey: "t_cmdguide_gk_plugins", SupportsArgs: true, Keywords: []string{"plugins", "reload", "插件"}},
			{ID: "gk_cli_agent", AgentID: "grokbuild", Command: `grok -p "{{prompt}}"`, Example: `grok -p "{{prompt}}"`, Kind: KindCLI, Category: CatHeadless, Risk: RiskSafe, Rank: 64, DescKey: "t_cmdguide_gk_cli_agent", SupportsArgs: true, Keywords: []string{"single", "print", "-p", "headless", "non-interactive", "无头"}},
			{ID: "gk_cli_worktree", AgentID: "grokbuild", Command: "grok worktree", Kind: KindCLI, Category: CatWorkflow, Risk: RiskConfig, Rank: 62, DescKey: "t_cmdguide_gk_cli_worktree", Keywords: []string{"worktree", "git", "并行"}},
			{ID: "gk_cli_export", AgentID: "grokbuild", Command: "grok export {{session_id}}", Example: "grok export {{session_id}} session.md", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 60, DescKey: "t_cmdguide_gk_cli_export", SupportsArgs: true, Keywords: []string{"export", "markdown", "session", "导出"}},
			{ID: "gk_cli_doctor", AgentID: "grokbuild", Command: "grok doctor", Kind: KindCLI, Category: CatDiag, Risk: RiskSafe, Rank: 58, DescKey: "t_cmdguide_gk_cli_doctor", Keywords: []string{"doctor", "check", "诊断"}},
			{ID: "gk_cli_du", AgentID: "grokbuild", Command: "grok du", Kind: KindCLI, Category: CatDiag, Risk: RiskSafe, Rank: 56, DescKey: "t_cmdguide_gk_cli_du", Keywords: []string{"du", "disk", "空间"}},
			{ID: "gk_yolo", AgentID: "grokbuild", Command: "/always-approve on", Kind: KindSlash, Category: CatPermission, Risk: RiskDanger, Rank: 50, DescKey: "t_cmdguide_gk_yolo", SupportsArgs: true, Keywords: []string{"yolo", "always-approve", "permission", "跳过确认"}},
		},
		Shortcuts: []ShortcutEntry{
			{AgentID: "grokbuild", Keys: "Ctrl + P", DescKey: "t_cmdguide_sc_gk_ctrl_p"},
			{AgentID: "grokbuild", Keys: "Tab", DescKey: "t_cmdguide_sc_tab_complete"},
			{AgentID: "grokbuild", Keys: "Ctrl + C", DescKey: "t_cmdguide_sc_ctrl_c"},
		},
	}
}

func buildOpenCodeGuide() AgentGuide {
	return AgentGuide{
		ID:              "opencode",
		Name:            "OpenCode",
		ShortName:       "OpenCode",
		CLI:             "opencode",
		BrandIconID:     "opencode",
		DocsURL:         "https://opencode.ai/docs/cli/",
		VerifiedVersion: "official",
		SummaryKey:      "t_cmdguide_agent_opencode_summary",
		Commands: []CommandEntry{
			{ID: "oc_models", AgentID: "opencode", Command: "/models", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 96, Hot: true, DescKey: "t_cmdguide_oc_models", Keywords: []string{"models", "model", "模型"}},
			{ID: "oc_variants", AgentID: "opencode", Command: "/variants", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 94, Hot: true, DescKey: "t_cmdguide_oc_variants", Keywords: []string{"variants", "thinking", "effort", "推理"}},
			{ID: "oc_compact", AgentID: "opencode", Command: "/compact", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 92, Hot: true, DescKey: "t_cmdguide_oc_compact", Keywords: []string{"compact", "compress", "context", "压缩", "上下文"}},
			{ID: "oc_open", AgentID: "opencode", Command: "/open", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 90, Hot: true, DescKey: "t_cmdguide_oc_open", Keywords: []string{"open", "session", "project", "会话"}},
			{ID: "oc_clear", AgentID: "opencode", Command: "/clear", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 88, Hot: true, DescKey: "t_cmdguide_oc_clear", Keywords: []string{"clear", "reset", "清空"}},
			{ID: "oc_agents", AgentID: "opencode", Command: "/agents", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 86, Hot: true, DescKey: "t_cmdguide_oc_agents", Keywords: []string{"agents", "switch", "切换"}},
			{ID: "oc_diff", AgentID: "opencode", Command: "/diff", Kind: KindSlash, Category: CatWorkflow, Risk: RiskSafe, Rank: 85, Hot: true, DescKey: "t_cmdguide_oc_diff", Keywords: []string{"diff", "review", "changes", "差异", "审查"}},
			{ID: "oc_mcps", AgentID: "opencode", Command: "/mcps", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 84, Hot: true, DescKey: "t_cmdguide_oc_mcps", Keywords: []string{"mcp", "mcps"}},
			{ID: "oc_cli_upgrade", AgentID: "opencode", Command: "opencode upgrade", Kind: KindCLI, Category: CatDiag, Risk: RiskConfig, Rank: 80, Hot: true, DescKey: "t_cmdguide_oc_cli_upgrade", Keywords: []string{"upgrade", "update", "更新"}},
			{ID: "oc_speed", AgentID: "opencode", Command: "/speed", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 74, DescKey: "t_cmdguide_oc_speed", Keywords: []string{"speed", "fast", "加速"}},
			{ID: "oc_connect", AgentID: "opencode", Command: "/connect", Kind: KindSlash, Category: CatExt, Risk: RiskConfig, Rank: 72, DescKey: "t_cmdguide_oc_connect", Keywords: []string{"connect", "login", "auth", "登录"}},
			{ID: "oc_status", AgentID: "opencode", Command: "/status", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 70, DescKey: "t_cmdguide_oc_status", Keywords: []string{"status", "usage", "状态"}},
			{ID: "oc_cli_run", AgentID: "opencode", Command: `opencode run "{{prompt}}"`, Kind: KindCLI, Category: CatHeadless, Risk: RiskSafe, Rank: 66, DescKey: "t_cmdguide_oc_cli_run", SupportsArgs: true, Keywords: []string{"run", "headless", "无头"}},
			{ID: "oc_cli_serve", AgentID: "opencode", Command: "opencode serve", Kind: KindCLI, Category: CatHeadless, Risk: RiskSafe, Rank: 64, DescKey: "t_cmdguide_oc_cli_serve", Keywords: []string{"serve", "server", "服务"}},
			{ID: "oc_cli_debug", AgentID: "opencode", Command: "opencode debug config", Kind: KindCLI, Category: CatDiag, Risk: RiskSafe, Rank: 62, DescKey: "t_cmdguide_oc_cli_debug", Keywords: []string{"debug", "config", "诊断"}},
		},
		Shortcuts: []ShortcutEntry{
			{AgentID: "opencode", Keys: "Ctrl + P", DescKey: "t_cmdguide_sc_gk_ctrl_p"},
			{AgentID: "opencode", Keys: "Tab", DescKey: "t_cmdguide_sc_tab_complete"},
			{AgentID: "opencode", Keys: "Ctrl + C", DescKey: "t_cmdguide_sc_ctrl_c"},
		},
	}
}

func buildKiroGuide() AgentGuide {
	return AgentGuide{
		ID:              "kiro",
		Name:            "Kiro CLI",
		ShortName:       "Kiro",
		CLI:             "kiro-cli",
		BrandIconID:     "kiro",
		DocsURL:         "https://kiro.dev/docs/cli/",
		VerifiedVersion: "3.8+",
		SummaryKey:      "t_cmdguide_agent_kiro_summary",
		Commands: []CommandEntry{
			{ID: "kr_model", AgentID: "kiro", Command: "/model", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 96, Hot: true, DescKey: "t_cmdguide_kr_model", Keywords: []string{"model", "模型"}},
			{ID: "kr_compact", AgentID: "kiro", Command: "/compact", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 92, Hot: true, DescKey: "t_cmdguide_kr_compact", Keywords: []string{"compact", "context", "压缩"}},
			{ID: "kr_clear", AgentID: "kiro", Command: "/clear", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 90, Hot: true, DescKey: "t_cmdguide_kr_clear", Keywords: []string{"clear", "清空"}},
			{ID: "kr_cli_resume", AgentID: "kiro", Command: "kiro-cli chat --resume", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 88, Hot: true, DescKey: "t_cmdguide_kr_cli_resume", Keywords: []string{"resume", "chat", "恢复"}},
			{ID: "kr_tools", AgentID: "kiro", Command: "/tools", Kind: KindSlash, Category: CatPermission, Risk: RiskConfig, Rank: 86, Hot: true, DescKey: "t_cmdguide_kr_tools", Keywords: []string{"tools", "trust", "permissions", "权限"}},
			{ID: "kr_mcp", AgentID: "kiro", Command: "/mcp", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 84, Hot: true, DescKey: "t_cmdguide_kr_mcp", Keywords: []string{"mcp"}},
			{ID: "kr_cli_update", AgentID: "kiro", Command: "kiro-cli update", Kind: KindCLI, Category: CatDiag, Risk: RiskConfig, Rank: 80, Hot: true, DescKey: "t_cmdguide_kr_cli_update", Keywords: []string{"update", "更新"}},
			{ID: "kr_save", AgentID: "kiro", Command: "/save", Kind: KindSlash, Category: CatSession, Risk: RiskSafe, Rank: 74, DescKey: "t_cmdguide_kr_save", SupportsArgs: true, Keywords: []string{"save", "export", "保存"}},
			{ID: "kr_context", AgentID: "kiro", Command: "/context", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 72, DescKey: "t_cmdguide_kr_context", Keywords: []string{"context", "files", "上下文"}},
			{ID: "kr_hooks", AgentID: "kiro", Command: "/hooks", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 70, DescKey: "t_cmdguide_kr_hooks", Keywords: []string{"hooks", "钩子"}},
			{ID: "kr_prompts", AgentID: "kiro", Command: "/prompts", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 68, DescKey: "t_cmdguide_kr_prompts", Keywords: []string{"prompts", "提示词"}},
			{ID: "kr_usage", AgentID: "kiro", Command: "/usage", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 66, DescKey: "t_cmdguide_kr_usage", Keywords: []string{"usage", "tokens", "用量"}},
			{ID: "kr_cli_login", AgentID: "kiro", Command: "kiro-cli login", Kind: KindCLI, Category: CatDiag, Risk: RiskConfig, Rank: 64, DescKey: "t_cmdguide_kr_cli_login", Keywords: []string{"login", "auth", "登录"}},
			{ID: "kr_logdump", AgentID: "kiro", Command: "/logdump", Kind: KindSlash, Category: CatDiag, Risk: RiskSafe, Rank: 60, DescKey: "t_cmdguide_kr_logdump", Keywords: []string{"logdump", "debug", "日志"}},
		},
		Shortcuts: []ShortcutEntry{
			{AgentID: "kiro", Keys: "Ctrl + T", DescKey: "t_cmdguide_sc_kr_ctrl_t"},
			{AgentID: "kiro", Keys: "Ctrl + C", DescKey: "t_cmdguide_sc_ctrl_c"},
		},
	}
}

func buildCursorGuide() AgentGuide {
	return AgentGuide{
		ID:              "cursor",
		Name:            "Cursor CLI",
		ShortName:       "Cursor",
		CLI:             "agent",
		BrandIconID:     "cursor",
		DocsURL:         "https://docs.cursor.com/en/cli/overview",
		VerifiedVersion: "2026.10+",
		SummaryKey:      "t_cmdguide_agent_cursor_summary",
		Commands: []CommandEntry{
			{ID: "cu_cli_start", AgentID: "cursor", Command: "agent", Kind: KindCLI, Category: CatDaily, Risk: RiskSafe, Rank: 96, Hot: true, DescKey: "t_cmdguide_cu_cli_start", Keywords: []string{"start", "agent", "cursor", "启动"}},
			{ID: "cu_cli_resume", AgentID: "cursor", Command: "agent resume", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 94, Hot: true, DescKey: "t_cmdguide_cu_cli_resume", Keywords: []string{"resume", "恢复"}},
			{ID: "cu_model", AgentID: "cursor", Command: "/model", Kind: KindSlash, Category: CatModel, Risk: RiskSafe, Rank: 92, Hot: true, DescKey: "t_cmdguide_cu_model", Keywords: []string{"model", "模型"}},
			{ID: "cu_compress", AgentID: "cursor", Command: "/compress", Kind: KindSlash, Category: CatDaily, Risk: RiskSafe, Rank: 90, Hot: true, DescKey: "t_cmdguide_cu_compress", Keywords: []string{"compress", "compact", "压缩"}},
			{ID: "cu_cli_model", AgentID: "cursor", Command: "agent --model {{model}}", Kind: KindCLI, Category: CatModel, Risk: RiskSafe, Rank: 85, Hot: true, DescKey: "t_cmdguide_cu_cli_model", SupportsArgs: true, Keywords: []string{"model", "模型"}},
			{ID: "cu_cli_update", AgentID: "cursor", Command: "agent update", Kind: KindCLI, Category: CatDiag, Risk: RiskConfig, Rank: 82, Hot: true, DescKey: "t_cmdguide_cu_cli_update", Keywords: []string{"update", "upgrade", "更新"}},
			{ID: "cu_cli_ls", AgentID: "cursor", Command: "agent ls", Kind: KindCLI, Category: CatSession, Risk: RiskSafe, Rank: 78, DescKey: "t_cmdguide_cu_cli_ls", Keywords: []string{"ls", "sessions", "列表"}},
			{ID: "cu_cli_print", AgentID: "cursor", Command: `agent -p "{{prompt}}"`, Kind: KindCLI, Category: CatHeadless, Risk: RiskSafe, Rank: 74, DescKey: "t_cmdguide_cu_cli_print", SupportsArgs: true, Keywords: []string{"print", "headless", "无头"}},
			{ID: "cu_mcp", AgentID: "cursor", Command: "/mcp", Kind: KindSlash, Category: CatExt, Risk: RiskSafe, Rank: 70, DescKey: "t_cmdguide_cu_mcp", Keywords: []string{"mcp"}},
			{ID: "cu_cli_force", AgentID: "cursor", Command: "agent --force", Kind: KindCLI, Category: CatPermission, Risk: RiskDanger, Rank: 50, DescKey: "t_cmdguide_cu_cli_force", Keywords: []string{"force", "yolo", "跳过确认"}},
		},
		Shortcuts: []ShortcutEntry{
			{AgentID: "cursor", Keys: "Tab", DescKey: "t_cmdguide_sc_tab_complete"},
			{AgentID: "cursor", Keys: "Ctrl + C", DescKey: "t_cmdguide_sc_ctrl_c"},
		},
	}
}
