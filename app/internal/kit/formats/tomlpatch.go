package formats

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"agent_deck/internal/kit/i18n"
	"github.com/BurntSushi/toml"
)

// ParseTOML 解析 TOML 文本为嵌套 map
func ParseTOML(src string) (map[string]any, error) {
	if strings.TrimSpace(src) == "" {
		return map[string]any{}, nil
	}
	var m map[string]any
	if _, err := toml.Decode(src, &m); err != nil {
		return nil, i18n.NewError("t_err_formats_toml_parse", "Failed to parse TOML", nil, err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// PatchTOMLKey 保留原始 TOML 注释、空行与无关节结构，定点更新或插入指定表中的单个键。
// table 为空字符串表示顶层键；支持带引号的表路径如 model_providers.custom 或 model."grok-4.7"。
func PatchTOMLKey(src, table, key string, value any) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", i18n.NewError("t_err_formats_toml_key_empty", "TOML key name cannot be empty", nil, nil)
	}
	encodedVal, err := encodeTOMLValue(value)
	if err != nil {
		return "", err
	}
	lineEnding := "\n"
	if strings.Contains(src, "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}

	targetTable := normalizeTOMLTableName(table)
	formattedLine := formatTOMLKey(key) + " = " + encodedVal

	sectionStart, sectionEnd, foundSection := findTOMLSectionBounds(lines, targetTable)
	if foundSection {
		for i := sectionStart; i < sectionEnd; i++ {
			k, inlineComment, ok := parseTOMLAssignmentLine(lines[i])
			if ok && normalizeTOMLKey(k) == normalizeTOMLKey(key) {
				if inlineComment != "" {
					lines[i] = formattedLine + " " + inlineComment
				} else {
					lines[i] = formattedLine
				}
				return finalizeTOML(lines, lineEnding)
			}
		}
		// 节内不存在该键：插在节尾最后一个非空行之后
		insertAt := sectionEnd
		for insertAt > sectionStart && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		lines = insertLineAt(lines, insertAt, formattedLine)
		return finalizeTOML(lines, lineEnding)
	}

	// 目标节不存在：顶层插在第一个 [section] 之前，命名节追加在文末
	if targetTable == "" {
		insertAt := firstTOMLHeaderIndex(lines)
		for insertAt > 0 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		lines = insertLineAt(lines, insertAt, formattedLine)
		return finalizeTOML(lines, lineEnding)
	}

	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, "["+table+"]", formattedLine)
	return finalizeTOML(lines, lineEnding)
}

// DeleteTOMLKey 在保留注释与无关节结构的前提下删除指定表中的键
func DeleteTOMLKey(src, table, key string) (string, error) {
	if strings.TrimSpace(src) == "" {
		return src, nil
	}
	lineEnding := "\n"
	if strings.Contains(src, "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	targetTable := normalizeTOMLTableName(table)
	sectionStart, sectionEnd, foundSection := findTOMLSectionBounds(lines, targetTable)
	if !foundSection {
		return src, nil
	}
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if i >= sectionStart && i < sectionEnd {
			if k, _, ok := parseTOMLAssignmentLine(line); ok && normalizeTOMLKey(k) == normalizeTOMLKey(key) {
				continue
			}
		}
		out = append(out, line)
	}
	return finalizeTOML(out, lineEnding)
}

// UpsertTOMLTable 在保留其余注释与节的前提下，批量更新一个 TOML 表下的键值对
func UpsertTOMLTable(src, table string, kv map[string]any) (string, error) {
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	cur := src
	var err error
	for _, k := range keys {
		cur, err = PatchTOMLKey(cur, table, k, kv[k])
		if err != nil {
			return "", err
		}
	}
	return cur, nil
}

// DeleteTOMLTable 删除整个 [table] 节（保留其他节与注释）
func DeleteTOMLTable(src, table string) (string, error) {
	if strings.TrimSpace(src) == "" || strings.TrimSpace(table) == "" {
		return src, nil
	}
	lineEnding := "\n"
	if strings.Contains(src, "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	target := normalizeTOMLTableName(table)

	headerIdx := -1
	endIdx := len(lines)
	for i, line := range lines {
		if headerIdx >= 0 && isTOMLSectionBoundary(line) {
			endIdx = i
			break
		}
		if name, ok := parseTOMLHeader(line); ok {
			if normalizeTOMLTableName(name) == target {
				headerIdx = i
			}
		}
	}
	if headerIdx < 0 {
		return src, nil
	}
	out := append([]string{}, lines[:headerIdx]...)
	out = append(out, lines[endIdx:]...)
	return finalizeTOML(out, lineEnding)
}

func finalizeTOML(lines []string, lineEnding string) (string, error) {
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	result := strings.Join(lines, lineEnding)
	if result != "" {
		result += lineEnding
	}
	if err := Validate(FormatTOML, result); err != nil {
		return "", err
	}
	return result, nil
}

func findTOMLSectionBounds(lines []string, targetTable string) (int, int, bool) {
	if targetTable == "" {
		end := firstTOMLHeaderIndex(lines)
		return 0, end, true
	}
	start := -1
	for i, line := range lines {
		if start >= 0 && isTOMLSectionBoundary(line) {
			return start, i, true
		}
		name, ok := parseTOMLHeader(line)
		if !ok {
			continue
		}
		if normalizeTOMLTableName(name) == targetTable {
			start = i + 1
		}
	}
	if start >= 0 {
		return start, len(lines), true
	}
	return 0, 0, false
}

func firstTOMLHeaderIndex(lines []string) int {
	for i, line := range lines {
		if isTOMLSectionBoundary(line) {
			return i
		}
	}
	return len(lines)
}

// isTOMLSectionBoundary 判定该行是否为 [table] 或 [[array_of_tables]] 节头，
// 防止顶层键或普通表键被错误追加进后续 [[...]] 数组表中。
func isTOMLSectionBoundary(line string) bool {
	trimmed := strings.TrimSpace(stripTOMLComment(line))
	if len(trimmed) < 3 || trimmed[0] != '[' || trimmed[len(trimmed)-1] != ']' {
		return false
	}
	if strings.HasPrefix(trimmed, "[[") {
		return len(trimmed) >= 5 && strings.HasSuffix(trimmed, "]]") && strings.TrimSpace(trimmed[2:len(trimmed)-2]) != ""
	}
	return strings.TrimSpace(trimmed[1:len(trimmed)-1]) != ""
}

func parseTOMLHeader(line string) (string, bool) {
	trimmed := strings.TrimSpace(stripTOMLComment(line))
	if len(trimmed) < 3 || trimmed[0] != '[' || trimmed[len(trimmed)-1] != ']' {
		return "", false
	}
	// [[array_of_tables]] 作为节边界处理，但不匹配为普通 [table] 节
	if strings.HasPrefix(trimmed, "[[") {
		return "", false
	}
	return strings.TrimSpace(trimmed[1 : len(trimmed)-1]), true
}

func parseTOMLAssignmentLine(line string) (key, inlineComment string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "[") {
		return "", "", false
	}
	eq := findUnquotedByte(line, '=')
	if eq <= 0 {
		return "", "", false
	}
	key = strings.TrimSpace(line[:eq])
	if key == "" {
		return "", "", false
	}
	rest := line[eq+1:]
	if hash := findUnquotedByte(rest, '#'); hash >= 0 {
		inlineComment = strings.TrimSpace(rest[hash:])
	}
	return key, inlineComment, true
}

func stripTOMLComment(line string) string {
	if idx := findUnquotedByte(line, '#'); idx >= 0 {
		return line[:idx]
	}
	return line
}

func findUnquotedByte(s string, target byte) int {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inDouble {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if ch == '"' {
			inDouble = true
			continue
		}
		if ch == '\'' {
			inSingle = true
			continue
		}
		if ch == target {
			return i
		}
	}
	return -1
}

func normalizeTOMLTableName(name string) string {
	parts := splitTOMLPath(strings.TrimSpace(name))
	for i, p := range parts {
		parts[i] = normalizeTOMLKey(p)
	}
	return strings.Join(parts, ".")
}

func splitTOMLPath(path string) []string {
	if path == "" {
		return nil
	}
	var out []string
	var cur strings.Builder
	inQuote := byte(0)
	for i := 0; i < len(path); i++ {
		ch := path[i]
		if inQuote != 0 {
			cur.WriteByte(ch)
			if ch == inQuote {
				inQuote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			inQuote = ch
			cur.WriteByte(ch)
			continue
		}
		if ch == '.' {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		out = append(out, strings.TrimSpace(cur.String()))
	}
	return out
}

func normalizeTOMLKey(k string) string {
	k = strings.TrimSpace(k)
	if len(k) >= 2 && ((k[0] == '"' && k[len(k)-1] == '"') || (k[0] == '\'' && k[len(k)-1] == '\'')) {
		if unq, err := strconv.Unquote(k); err == nil {
			return unq
		}
		return k[1 : len(k)-1]
	}
	return k
}

func formatTOMLKey(k string) string {
	k = normalizeTOMLKey(k)
	if isBareTOMLKey(k) {
		return k
	}
	return strconv.Quote(k)
}

func isBareTOMLKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		ch := k[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-') {
			return false
		}
	}
	return true
}

func encodeTOMLValue(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x), nil
	case bool:
		if x {
			return "true", nil
		}
		return "false", nil
	case int:
		return strconv.Itoa(x), nil
	case int32:
		return strconv.FormatInt(int64(x), 10), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case uint:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint64:
		return strconv.FormatUint(x, 10), nil
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32), nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case []string:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = strconv.Quote(item)
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case []bool:
		parts := make([]string, len(x))
		for i, item := range x {
			if item {
				parts[i] = "true"
			} else {
				parts[i] = "false"
			}
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case []int:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = strconv.Itoa(item)
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case []int64:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = strconv.FormatInt(item, 10)
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case []float64:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = strconv.FormatFloat(item, 'f', -1, 64)
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			encoded, err := encodeTOMLValue(item)
			if err != nil {
				return "", err
			}
			parts[i] = encoded
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case map[string]string:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pairs := make([]string, 0, len(keys))
		for _, k := range keys {
			pairs = append(pairs, formatTOMLKey(k)+" = "+strconv.Quote(x[k]))
		}
		return "{ " + strings.Join(pairs, ", ") + " }", nil
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pairs := make([]string, 0, len(keys))
		for _, k := range keys {
			encoded, err := encodeTOMLValue(x[k])
			if err != nil {
				return "", err
			}
			pairs = append(pairs, formatTOMLKey(k)+" = "+encoded)
		}
		return "{ " + strings.Join(pairs, ", ") + " }", nil
	default:
		return "", i18n.NewError("t_err_formats_toml_unsupported_type", "Unsupported TOML value type: {type}", i18n.Args{"type": fmt.Sprintf("%T", v)}, nil)
	}
}

func insertLineAt(lines []string, idx int, line string) []string {
	if idx < 0 {
		idx = 0
	}
	if idx > len(lines) {
		idx = len(lines)
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:idx]...)
	out = append(out, line)
	out = append(out, lines[idx:]...)
	return out
}
