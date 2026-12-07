package cmdguide

import (
	"sort"
	"strings"

	"agent_deck/internal/kit/fuzzy"
)

var builtinPlaybooks []Playbook

func init() {
	builtinPlaybooks = buildBuiltinPlaybooks()
}

// Playbooks 返回内置的 6 套场景实战教程（只读副本）
func Playbooks() []Playbook {
	out := make([]Playbook, len(builtinPlaybooks))
	copy(out, builtinPlaybooks)
	return out
}

// FindPlaybook 按 ID 查找实战教程
func FindPlaybook(id string) (Playbook, bool) {
	for _, p := range builtinPlaybooks {
		if p.ID == id {
			return p, true
		}
	}
	return Playbook{}, false
}

// FilterPlaybooks filters playbooks using fuzzy matching and orders hits by descending score.
func FilterPlaybooks(items []Playbook, query string, resolveText func(string) string) []Playbook {
	q := strings.TrimSpace(query)
	if q == "" {
		out := make([]Playbook, len(items))
		copy(out, items)
		return out
	}

	type scoredPlaybook struct {
		pb    Playbook
		score int
	}
	scored := make([]scoredPlaybook, 0, len(items))
	for _, pb := range items {
		score, ok := playbookFuzzyScore(pb, q, resolveText)
		if !ok {
			continue
		}
		scored = append(scored, scoredPlaybook{pb: pb, score: score})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].score > scored[j].score
	})
	out := make([]Playbook, len(scored))
	for i, s := range scored {
		out[i] = s.pb
	}
	return out
}

func playbookFuzzyScore(pb Playbook, q string, resolveText func(string) string) (int, bool) {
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
		title := resolveText(pb.TitleKey)
		summary := resolveText(pb.SummaryKey)
		consider(title, 15)
		consider(summary, 5)
		sb.WriteString(title)
		sb.WriteByte(' ')
		sb.WriteString(summary)
	}
	for _, ag := range pb.TargetAgents {
		consider(ag, 0)
		sb.WriteByte(' ')
		sb.WriteString(ag)
	}
	for _, st := range pb.Steps {
		consider(st.Command, 20)
		if st.Command != "" {
			sb.WriteByte(' ')
			sb.WriteString(st.Command)
		}
		if resolveText != nil {
			stTitle := resolveText(st.TitleKey)
			stDesc := resolveText(st.DescKey)
			consider(stTitle, 5)
			consider(stDesc, 0)
			sb.WriteByte(' ')
			sb.WriteString(stTitle)
			sb.WriteByte(' ')
			sb.WriteString(stDesc)
		}
	}
	consider(sb.String(), -4)
	return best, matched
}

func buildBuiltinPlaybooks() []Playbook {
	return []Playbook{
		{
			ID:            "quickstart_cli",
			Level:         "beginner",
			TitleKey:      "t_cmdguide_pb_quick_title",
			SummaryKey:    "t_cmdguide_pb_quick_summary",
			TargetAgents:  []string{"claude", "codex", "antigravity", "gemini"},
			LinkModuleID:  "agents",
			LinkActionKey: "t_cmdguide_pb_link_agents",
			Steps: []PlaybookStep{
				{ID: "q1", TitleKey: "t_cmdguide_pb_quick_s1_t", DescKey: "t_cmdguide_pb_quick_s1_d", Command: "claude --version && codex --version && agy --help", Kind: KindCLI, TipKey: "t_cmdguide_pb_quick_s1_tip"},
				{ID: "q2", TitleKey: "t_cmdguide_pb_quick_s2_t", DescKey: "t_cmdguide_pb_quick_s2_d", Command: "/status", AgentID: "claude", Kind: KindSlash},
				{ID: "q3", TitleKey: "t_cmdguide_pb_quick_s3_t", DescKey: "t_cmdguide_pb_quick_s3_d", Command: "/init", AgentID: "codex", Kind: KindSlash, TipKey: "t_cmdguide_pb_quick_s3_tip"},
				{ID: "q4", TitleKey: "t_cmdguide_pb_quick_s4_t", DescKey: "t_cmdguide_pb_quick_s4_d", Command: "codex resume --last", AgentID: "codex", Kind: KindCLI},
			},
		},
		{
			ID:            "long_task_flow",
			Level:         "workflow",
			TitleKey:      "t_cmdguide_pb_long_title",
			SummaryKey:    "t_cmdguide_pb_long_summary",
			TargetAgents:  []string{"claude", "codex", "antigravity", "grokbuild"},
			LinkModuleID:  "sessions",
			LinkActionKey: "t_cmdguide_pb_link_sessions",
			Steps: []PlaybookStep{
				{ID: "l1", TitleKey: "t_cmdguide_pb_long_s1_t", DescKey: "t_cmdguide_pb_long_s1_d", Command: "/plan", AgentID: "claude", Kind: KindSlash, TipKey: "t_cmdguide_pb_long_s1_tip"},
				{ID: "l2", TitleKey: "t_cmdguide_pb_long_s2_t", DescKey: "t_cmdguide_pb_long_s2_d", Command: "/goal {{objective}}", AgentID: "codex", Kind: KindSlash},
				{ID: "l3", TitleKey: "t_cmdguide_pb_long_s3_t", DescKey: "t_cmdguide_pb_long_s3_d", Command: "/compact", AgentID: "claude", Kind: KindSlash, TipKey: "t_cmdguide_pb_long_s3_tip"},
				{ID: "l4", TitleKey: "t_cmdguide_pb_long_s4_t", DescKey: "t_cmdguide_pb_long_s4_d", Command: "/fork", AgentID: "codex", Kind: KindSlash},
			},
		},
		{
			ID:            "multi_agent_collab",
			Level:         "advanced",
			TitleKey:      "t_cmdguide_pb_collab_title",
			SummaryKey:    "t_cmdguide_pb_collab_summary",
			TargetAgents:  []string{"antigravity", "codex", "claude"},
			LinkModuleID:  "terminal",
			LinkActionKey: "t_cmdguide_pb_link_terminal",
			Steps: []PlaybookStep{
				{ID: "c1", TitleKey: "t_cmdguide_pb_collab_s1_t", DescKey: "t_cmdguide_pb_collab_s1_d", Command: "/grill-me", AgentID: "antigravity", Kind: KindSlash, TipKey: "t_cmdguide_pb_collab_s1_tip"},
				{ID: "c2", TitleKey: "t_cmdguide_pb_collab_s2_t", DescKey: "t_cmdguide_pb_collab_s2_d", Command: "/worktree", AgentID: "codex", Kind: KindSlash},
				{ID: "c3", TitleKey: "t_cmdguide_pb_collab_s3_t", DescKey: "t_cmdguide_pb_collab_s3_d", Command: "/review", AgentID: "codex", Kind: KindSlash, TipKey: "t_cmdguide_pb_collab_s3_tip"},
				{ID: "c4", TitleKey: "t_cmdguide_pb_collab_s4_t", DescKey: "t_cmdguide_pb_collab_s4_d", Command: "/import", AgentID: "codex", Kind: KindSlash},
			},
		},
		{
			ID:            "permissions_sandbox",
			Level:         "workflow",
			TitleKey:      "t_cmdguide_pb_perm_title",
			SummaryKey:    "t_cmdguide_pb_perm_summary",
			TargetAgents:  []string{"claude", "codex", "antigravity", "grokbuild"},
			LinkModuleID:  "agents",
			LinkActionKey: "t_cmdguide_pb_link_agents",
			Steps: []PlaybookStep{
				{ID: "p1", TitleKey: "t_cmdguide_pb_perm_s1_t", DescKey: "t_cmdguide_pb_perm_s1_d", Command: "/permissions", AgentID: "claude", Kind: KindSlash},
				{ID: "p2", TitleKey: "t_cmdguide_pb_perm_s2_t", DescKey: "t_cmdguide_pb_perm_s2_d", Command: "agy --mode accept-edits", AgentID: "antigravity", Kind: KindCLI, TipKey: "t_cmdguide_pb_perm_s2_tip"},
				{ID: "p3", TitleKey: "t_cmdguide_pb_perm_s3_t", DescKey: "t_cmdguide_pb_perm_s3_d", Command: "/rewind", AgentID: "claude", Kind: KindSlash},
				{ID: "p4", TitleKey: "t_cmdguide_pb_perm_s4_t", DescKey: "t_cmdguide_pb_perm_s4_d", Command: "/diff", AgentID: "codex", Kind: KindSlash},
			},
		},
		{
			ID:            "ext_mcp_skills",
			Level:         "workflow",
			TitleKey:      "t_cmdguide_pb_ext_title",
			SummaryKey:    "t_cmdguide_pb_ext_summary",
			TargetAgents:  []string{"claude", "codex", "antigravity", "gemini"},
			LinkModuleID:  "rules",
			LinkActionKey: "t_cmdguide_pb_link_rules",
			Steps: []PlaybookStep{
				{ID: "e1", TitleKey: "t_cmdguide_pb_ext_s1_t", DescKey: "t_cmdguide_pb_ext_s1_d", Command: "/mcp", AgentID: "claude", Kind: KindSlash},
				{ID: "e2", TitleKey: "t_cmdguide_pb_ext_s2_t", DescKey: "t_cmdguide_pb_ext_s2_d", Command: "/skills", AgentID: "codex", Kind: KindSlash},
				{ID: "e3", TitleKey: "t_cmdguide_pb_ext_s3_t", DescKey: "t_cmdguide_pb_ext_s3_d", Command: "/hooks", AgentID: "claude", Kind: KindSlash, TipKey: "t_cmdguide_pb_ext_s3_tip"},
				{ID: "e4", TitleKey: "t_cmdguide_pb_ext_s4_t", DescKey: "t_cmdguide_pb_ext_s4_d", Command: "/learn", AgentID: "antigravity", Kind: KindSlash},
			},
		},
		{
			ID:            "headless_troubleshoot",
			Level:         "advanced",
			TitleKey:      "t_cmdguide_pb_diag_title",
			SummaryKey:    "t_cmdguide_pb_diag_summary",
			TargetAgents:  []string{"claude", "codex", "antigravity", "grokbuild"},
			LinkModuleID:  "env",
			LinkActionKey: "t_cmdguide_pb_link_env",
			Steps: []PlaybookStep{
				{ID: "d1", TitleKey: "t_cmdguide_pb_diag_s1_t", DescKey: "t_cmdguide_pb_diag_s1_d", Command: `claude -p "{{prompt}}" --output-format json`, AgentID: "claude", Kind: KindCLI},
				{ID: "d2", TitleKey: "t_cmdguide_pb_diag_s2_t", DescKey: "t_cmdguide_pb_diag_s2_d", Command: `codex exec "{{prompt}}"`, AgentID: "codex", Kind: KindCLI},
				{ID: "d3", TitleKey: "t_cmdguide_pb_diag_s3_t", DescKey: "t_cmdguide_pb_diag_s3_d", Command: "codex doctor", AgentID: "codex", Kind: KindCLI, TipKey: "t_cmdguide_pb_diag_s3_tip"},
				{ID: "d4", TitleKey: "t_cmdguide_pb_diag_s4_t", DescKey: "t_cmdguide_pb_diag_s4_d", Command: "codex app-server daemon restart", AgentID: "codex", Kind: KindCLI},
			},
		},
	}
}
