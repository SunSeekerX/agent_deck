package cmdguide

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	shellcmd "agent_deck/internal/drivers/terminal/command"
	"agent_deck/internal/kit/fuzzy"
)

const snippetsFileName = "command_snippets.json"

var placeholderVarRe = regexp.MustCompile(`\{\{([a-zA-Z0-9_]+)\}\}`)

type snippetsFilePayload struct {
	Version  int       `json:"version"`
	Snippets []Snippet `json:"snippets"`
}

// SnippetsFilePath 返回个人命令/提示词模板的持久化路径（位于 config/ 目录下并随全量备份保存）
func SnippetsFilePath(cfgPath, dataDir string) string {
	if strings.TrimSpace(cfgPath) != "" {
		return filepath.Join(filepath.Dir(cfgPath), snippetsFileName)
	}
	if strings.TrimSpace(dataDir) != "" {
		return filepath.Join(dataDir, "config", snippetsFileName)
	}
	return snippetsFileName
}

const snippetTimeFormat = "2006-01-02T15:04:05.000000000Z"

// FormatSnippetTimestamp 返回支持严格字典序比较的 RFC3339 纳秒 UTC 时间戳。
func FormatSnippetTimestamp(t time.Time) string {
	return t.UTC().Format(snippetTimeFormat)
}

// DefaultSnippets 返回首次初始化时的精选实用模板（含高频工作流与可定制占位符，用户可自由编辑删除）
func DefaultSnippets() []Snippet {
	now := FormatSnippetTimestamp(time.Now())
	return NormalizeSnippets([]Snippet{
		{
			ID:        "preset_goal_best_practice",
			Title:     "Goal · Best Practice + Selector",
			Content:   "/goal {{objective}}",
			AgentID:   "antigravity",
			Kind:      KindPrompt,
			Group:     "agent",
			Pinned:    true,
			Builtin:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "preset_codex_resume_last",
			Title:     "Codex · Resume Last Session",
			Content:   "codex resume --last",
			AgentID:   "codex",
			Kind:      KindCLI,
			Group:     "agent",
			Pinned:    true,
			Builtin:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "preset_claude_continue",
			Title:     "Claude · Continue Last Session",
			Content:   "claude -c",
			AgentID:   "claude",
			Kind:      KindCLI,
			Group:     "agent",
			Pinned:    true,
			Builtin:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "preset_agy_continue",
			Title:     "Antigravity · Continue Last Session",
			Content:   "agy -c",
			AgentID:   "antigravity",
			Kind:      KindCLI,
			Group:     "agent",
			Pinned:    false,
			Builtin:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "preset_git_quick_push",
			Title:     "Git · Add / Commit / Push",
			Content:   `git add -A && git commit -m "{{message}}" && git push`,
			AgentID:   "",
			Kind:      KindShell,
			Group:     "git",
			Pinned:    true,
			Builtin:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "preset_ncu_global",
			Title:     "Node · Check Global Updates (ncu -g)",
			Content:   "ncu -g",
			AgentID:   "",
			Kind:      KindShell,
			Group:     "dev",
			Pinned:    false,
			Builtin:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:        "preset_wsl_shutdown",
			Title:     "WSL · Restart Subsystem (wsl --shutdown)",
			Content:   "wsl --shutdown",
			AgentID:   "",
			Kind:      KindShell,
			Group:     "system",
			Pinned:    false,
			Builtin:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
	})
}

// LoadSnippets 从磁盘加载个人常用命令模板；文件不存在时返回默认精选模板（不自动写盘）。
// 若文件存在但读取或解析失败，返回 nil 与原始错误，避免调用方误将默认模板写回覆盖用户数据。
func LoadSnippets(path string) ([]Snippet, error) {
	if strings.TrimSpace(path) == "" {
		return DefaultSnippets(), nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultSnippets(), nil
		}
		return nil, err
	}
	var payload snippetsFilePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return NormalizeSnippets(payload.Snippets), nil
}

// SaveSnippets 将模板列表通过临时文件原子写回磁盘，保留 .bak 备份
func SaveSnippets(path string, items []Snippet) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("empty snippets path")
	}
	clean := NormalizeSnippets(items)
	payload := snippetsFilePayload{
		Version:  1,
		Snippets: clean,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if existing, rerr := os.ReadFile(path); rerr == nil && len(existing) > 0 {
		_ = appcfg.AtomicWriteFile(path+".bak", existing, 0o600)
	}
	return appcfg.AtomicWriteFile(path, data, 0o600)
}

// NormalizeSnippets 规范化模板字段并按置顶、使用频次与更新时间降序排列，供界面状态与落盘共用。
func NormalizeSnippets(items []Snippet) []Snippet {
	out := make([]Snippet, 0, len(items))
	seen := make(map[string]bool, len(items))
	for i, it := range items {
		it.Title = strings.TrimSpace(it.Title)
		it.Content = strings.TrimSpace(it.Content)
		if it.Title == "" || it.Content == "" {
			continue
		}
		if it.ID == "" {
			it.ID = fmt.Sprintf("snip_%d_%d", time.Now().UnixNano(), i)
		}
		if seen[it.ID] {
			continue
		}
		seen[it.ID] = true
		if it.AgentID != "" {
			it.AgentID = NormalizeAgentID(it.AgentID)
		}
		if it.Kind == "" {
			it.Kind = InferCommandKind(it.Content)
		}
		if it.Group == "" {
			it.Group = "custom"
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Pinned != out[j].Pinned {
			return out[i].Pinned
		}
		if out[i].UsageCount != out[j].UsageCount {
			return out[i].UsageCount > out[j].UsageCount
		}
		ti, okI := parseSnippetTimestamp(out[i].UpdatedAt)
		tj, okJ := parseSnippetTimestamp(out[j].UpdatedAt)
		if okI && okJ && !ti.Equal(tj) {
			return ti.After(tj)
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out
}

func parseSnippetTimestamp(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// InferCommandKind 根据命令文本推断命令形态（斜杠 / CLI / 前缀 / 提示词 / Shell）。
func InferCommandKind(s string) CommandKind {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "/") {
		if strings.Contains(trimmed, " ") && len(trimmed) > 36 {
			return KindPrompt
		}
		return KindSlash
	}
	if strings.HasPrefix(trimmed, "@") || strings.HasPrefix(trimmed, "!") {
		return KindPrefix
	}
	if strings.Contains(trimmed, "\n") {
		return KindPrompt
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return KindShell
	}
	first := strings.ToLower(fields[0])
	switch first {
	case "claude", "codex", "agy", "antigravity", "gemini", "grok", "opencode", "kiro", "kiro-cli", "agent", "cursor-agent":
		return KindCLI
	}
	return KindShell
}

// ExtractPlaceholders 提取模板中的 {{var}} 占位符列表（保持首次出现顺序并去重）
func ExtractPlaceholders(template string) []string {
	matches := placeholderVarRe.FindAllStringSubmatch(template, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 || seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		out = append(out, m[1])
	}
	return out
}

// FillPlaceholders returns readable parameter text; shell execution uses the bound command driver.
func FillPlaceholders(template string, values map[string]string) string {
	return shellcmd.Preview(template, values)
}

// FilterSnippets filters user snippets by optional group and ranks fuzzy matches by descending score.
func FilterSnippets(items []Snippet, groupFilter, query string) []Snippet {
	grpFilter := strings.TrimSpace(groupFilter)
	q := strings.TrimSpace(query)
	if q == "" {
		out := make([]Snippet, 0, len(items))
		for _, s := range items {
			g := strings.TrimSpace(s.Group)
			if g == "" {
				g = "custom"
			}
			if grpFilter != "" && grpFilter != "all" && g != grpFilter {
				continue
			}
			out = append(out, s)
		}
		return out
	}

	type scoredSnippet struct {
		item  Snippet
		score int
	}
	scored := make([]scoredSnippet, 0, len(items))
	for _, s := range items {
		g := strings.TrimSpace(s.Group)
		if g == "" {
			g = "custom"
		}
		if grpFilter != "" && grpFilter != "all" && g != grpFilter {
			continue
		}
		score, ok := snippetFuzzyScore(s, g, q)
		if !ok {
			continue
		}
		scored = append(scored, scoredSnippet{item: s, score: score})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].score > scored[j].score
	})
	out := make([]Snippet, len(scored))
	for i, s := range scored {
		out[i] = s.item
	}
	return out
}

func snippetFuzzyScore(s Snippet, group, q string) (int, bool) {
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
	consider(s.Content, 20)
	consider(s.Title, 15)
	consider(s.AgentID, 5)
	consider(group, 5)
	consider(s.Title+" "+s.Content+" "+s.AgentID+" "+group, -4)
	return best, matched
}
