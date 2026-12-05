package formats

import (
	"sort"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// ValidateEnv 检查 .env 文本的非注释行是否符合 KEY=VALUE 规范
func ValidateEnv(src string) error {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	for idx, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		entry := strings.TrimPrefix(trimmed, "export ")
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			return i18n.NewError("t_err_formats_env_missing_eq", ".env line {line} is missing '=': {text}", i18n.Args{"line": idx + 1, "text": trimmed}, nil)
		}
		key := strings.TrimSpace(k)
		if !isValidEnvKey(key) {
			return i18n.NewError("t_err_formats_env_invalid_key", ".env line {line} has invalid variable name: {key}", i18n.Args{"line": idx + 1, "key": key}, nil)
		}
	}
	return nil
}

// ParseEnv 解析 .env 文件内容，兼容 export 前缀、引号包裹与行尾注释（与 Gemini CLI dotenv 口径对齐）
func ParseEnv(src string) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		entry := strings.TrimPrefix(trimmed, "export ")
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		if !isValidEnvKey(key) {
			continue
		}
		out[key] = unquoteEnvValue(v)
	}
	return out
}

// PatchEnv 保留原有注释、空行和 export 前缀风格，定点更新/新增/删除 .env 键值对
func PatchEnv(src string, updates map[string]string, deletes []string) string {
	lineEnding := "\n"
	if strings.Contains(src, "\r\n") {
		lineEnding = "\r\n"
	}
	delSet := map[string]bool{}
	for _, k := range deletes {
		delSet[strings.TrimSpace(k)] = true
	}
	remaining := map[string]string{}
	for k, v := range updates {
		key := strings.TrimSpace(k)
		if key != "" && !delSet[key] {
			remaining[key] = v
		}
	}

	normalized := strings.ReplaceAll(src, "\r\n", "\n")
	var lines []string
	if normalized != "" {
		lines = strings.Split(normalized, "\n")
		for len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
	}

	out := make([]string, 0, len(lines)+len(remaining))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			out = append(out, line)
			continue
		}
		hasExport := strings.HasPrefix(trimmed, "export ")
		entry := strings.TrimPrefix(trimmed, "export ")
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			out = append(out, line)
			continue
		}
		key := strings.TrimSpace(k)
		if delSet[key] {
			continue
		}
		if newVal, found := remaining[key]; found {
			prefix := ""
			if hasExport {
				prefix = "export "
			}
			out = append(out, prefix+key+"="+formatEnvValue(newVal))
			delete(remaining, key)
			continue
		}
		out = append(out, line)
	}

	if len(remaining) > 0 {
		keys := make([]string, 0, len(remaining))
		for k := range remaining {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, k+"="+formatEnvValue(remaining[k]))
		}
	}

	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, lineEnding) + lineEnding
}

func isValidEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		ch := key[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_') {
			return false
		}
	}
	return true
}

func unquoteEnvValue(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if v[0] == '"' || v[0] == '\'' || v[0] == '`' {
		q := v[0]
		if idx := strings.IndexByte(v[1:], q); idx >= 0 {
			inner := v[1 : 1+idx]
			if q == '"' {
				inner = strings.ReplaceAll(inner, `\n`, "\n")
				inner = strings.ReplaceAll(inner, `\r`, "\r")
				inner = strings.ReplaceAll(inner, `\"`, `"`)
			}
			return inner
		}
		return v
	}
	if hash := strings.IndexByte(v, '#'); hash >= 0 {
		return strings.TrimSpace(v[:hash])
	}
	return v
}

func formatEnvValue(val string) string {
	if val == "" {
		return ""
	}
	needsQuote := strings.ContainsAny(val, " \t#\"'\r\n")
	if !needsQuote {
		return val
	}
	escaped := strings.ReplaceAll(val, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	return `"` + escaped + `"`
}
