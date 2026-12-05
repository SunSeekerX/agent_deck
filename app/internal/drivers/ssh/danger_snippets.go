package sshcore

import (
	"regexp"
	"strings"
)

// SnippetParam 描述参数化快捷命令中的单个占位符变量（支持 {{name}} 与 {{name:default}}）
type SnippetParam struct {
	Name         string
	DefaultValue string
}

var snippetParamRe = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.-]+)(?::([^}]*))?\s*\}\}`)

// ParseSnippetParams 按出现顺序提取不重复的参数化占位符列表
func ParseSnippetParams(tmpl string) []SnippetParam {
	matches := snippetParamRe.FindAllStringSubmatch(tmpl, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]SnippetParam, 0, len(matches))
	for _, m := range matches {
		name := strings.TrimSpace(m[1])
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, SnippetParam{
			Name:         name,
			DefaultValue: strings.TrimSpace(m[2]),
		})
	}
	return out
}

// RenderSnippetTemplate 将用户填写的变量值渲染进参数化命令模板
func RenderSnippetTemplate(tmpl string, values map[string]string) string {
	return snippetParamRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		sub := snippetParamRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		name := strings.TrimSpace(sub[1])
		if v, ok := values[name]; ok {
			return v
		}
		return strings.TrimSpace(sub[2])
	})
}

// DangerRuleMatch 描述高危运维命令检测命中结果
type DangerRuleMatch struct {
	RuleID  string
	Pattern string
}

var dangerRules = []struct {
	id string
	re *regexp.Regexp
}{
	{"rm_root_or_glob", regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?rm\s+-[a-z]*[rf][a-z]*\s+(/($|\s|\*)|/\*|\.\./|\~/?($|\s)|\*($|\s))`)},
	{"mkfs_format", regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?(mkfs(\.[a-z0-9]+)?|wipefs|fdisk|parted)\b`)},
	{"dd_raw_disk", regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?dd\b.*\bof=/dev/`)},
	{"fork_bomb", regexp.MustCompile(`:\(\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`)},
	{"power_state", regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?(shutdown|reboot|poweroff|halt|init\s+[06])\b`)},
	{"sql_destructive", regexp.MustCompile(`(?i)\b(drop\s+(database|table|schema)|truncate\s+table)\b`)},
	{"k8s_delete_broad", regexp.MustCompile(`(?i)\bkubectl\s+delete\s+(ns|namespace|all\b|--all\b)`)},
	{"chmod_root_777", regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?chmod\s+(-[a-z]*R[a-z]*\s+)?0?777\s+/($|\s)`)},
	{"iptables_flush", regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?iptables\s+(-[a-zA-Z]+\s+)*-F\b`)},
	{"docker_prune_all", regexp.MustCompile(`(?i)\bdocker\s+(system\s+prune\s+.*-a|rm\s+-f\s+\$\(docker\s+ps)`)},
	{"raw_dev_redirect", regexp.MustCompile(`>\s*/dev/(sd[a-z]|nvme[0-9]|vd[a-z]|hd[a-z])`)},
}

// DetectDangerousCommand 检测命令行或多行脚本是否命中高危破坏性操作规则（用于生产护栏与 MultiExec 广播拦截）
func DetectDangerousCommand(cmd string) (DangerRuleMatch, bool) {
	normalized := strings.ReplaceAll(cmd, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normalized = foldShellContinuations(normalized)

	var activeLines []string
	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, r := range dangerRules {
			if loc := r.re.FindString(line); loc != "" {
				return DangerRuleMatch{
					RuleID:  r.id,
					Pattern: strings.TrimSpace(loc),
				}, true
			}
		}
		activeLines = append(activeLines, line)
	}
	if len(activeLines) == 0 {
		return DangerRuleMatch{}, false
	}
	// 对去掉注释行后的合并语句再检一遍，覆盖跨行 SQL（如 DROP\nTABLE）或跨行命令
	if len(activeLines) > 1 {
		joined := strings.Join(activeLines, " ; ")
		for _, r := range dangerRules {
			if loc := r.re.FindString(joined); loc != "" {
				return DangerRuleMatch{
					RuleID:  r.id,
					Pattern: strings.TrimSpace(loc),
				}, true
			}
		}
		joinedSpace := strings.Join(activeLines, " ")
		for _, r := range dangerRules {
			if loc := r.re.FindString(joinedSpace); loc != "" {
				return DangerRuleMatch{
					RuleID:  r.id,
					Pattern: strings.TrimSpace(loc),
				}, true
			}
		}
	}
	return DangerRuleMatch{}, false
}

func foldShellContinuations(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	var quote byte
	comment, wordStart := false, true
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if comment {
			out.WriteByte(ch)
			if ch == '\n' {
				comment, wordStart = false, true
			}
			continue
		}
		if quote == '\'' {
			out.WriteByte(ch)
			if ch == '\'' {
				quote = 0
			}
			continue
		}
		if ch == '\\' && i+1 < len(text) {
			next := text[i+1]
			if next == '\n' {
				i++
				continue
			}
			if quote == 0 || strings.ContainsRune("$`\"\\", rune(next)) {
				out.WriteString(text[i : i+2])
				i++
				wordStart = false
				continue
			}
		}
		if quote == '"' {
			out.WriteByte(ch)
			if ch == '"' {
				quote = 0
			}
			continue
		}
		if ch == '#' && wordStart {
			comment = true
		} else if ch == '\'' || ch == '"' {
			quote = ch
		}
		out.WriteByte(ch)
		wordStart = strings.ContainsRune(" \t\n;&|()", rune(ch))
	}
	return out.String()
}
