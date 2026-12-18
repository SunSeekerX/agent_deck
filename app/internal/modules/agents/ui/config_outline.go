package ui

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"gopkg.in/yaml.v3"
)

// configTOCEntry 表示配置文件源码大纲 TOC 中的单个可跳转节点。
type configTOCEntry struct {
	ID    string
	Label string
	Badge string
	Line  int // 1-based line number
	Depth int // 0=root/top-level, 1=nested section/key, 2=deeply nested
	Kind  string
}

// visualParamItem 表示从真实配置文件自动解析出的单个可视化可编辑参数项。
type visualParamItem struct {
	ID        string
	Section   string
	Key       string
	Path      []string
	Kind      string // "bool" | "int" | "float" | "string" | "enum"
	BoolVal   bool
	StrVal    string
	Options   []string
	Line      int // 1-based line number
	Sensitive bool
}

// visualParamSection 表示按配置段落聚合的可视化参数分组。
type visualParamSection struct {
	Name  string // "" represents top-level root keys
	Line  int    // 1-based line number of section header or first item
	Items []visualParamItem
}

const (
	maxConfigTOCEntries      = 180
	maxTopLevelTOMLTOCKeys   = 24
	maxNestedJSONTOCChildren = 24
)

func effectiveOutlineFormat(format formats.Format, content string) formats.Format {
	switch format {
	case formats.FormatTOML, formats.FormatJSON, formats.FormatJSONC, formats.FormatYAML, formats.FormatEnv:
		return format
	}
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return format
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") && strings.Contains(trimmed, "\":") {
		return formats.FormatJSONC
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			return formats.FormatTOML
		}
		if strings.HasPrefix(line, "export ") || (strings.Contains(line, "=") && !strings.Contains(line, ":")) {
			eqIdx := strings.IndexByte(line, '=')
			if eqIdx > 0 {
				left := strings.TrimSpace(strings.TrimPrefix(line[:eqIdx], "export "))
				if left != "" && strings.ToUpper(left) == left && !strings.ContainsAny(left, " .") {
					return formats.FormatEnv
				}
			}
			return formats.FormatTOML
		}
		if strings.Contains(line, ":") {
			return formats.FormatYAML
		}
		break
	}
	return format
}

// parseConfigOutline 解析配置文件文本并提取带精确 1-based 行号的结构化 TOC 大纲。
func parseConfigOutline(format formats.Format, content string) []configTOCEntry {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	eff := effectiveOutlineFormat(format, content)
	switch eff {
	case formats.FormatTOML:
		return parseTOMLOutline(content)
	case formats.FormatJSON, formats.FormatJSONC:
		return parseJSONOutline(content)
	case formats.FormatYAML:
		return parseYAMLOutline(content)
	case formats.FormatEnv:
		return parseEnvINIOutline(content)
	default:
		return parseEnvINIOutline(content)
	}
}

func parseTOMLOutline(content string) []configTOCEntry {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	entries := make([]configTOCEntry, 0, 24)
	inSection := false
	topKeyCount := 0
	inTripleDouble := false
	inTripleSingle := false

	for idx, rawLine := range lines {
		lineNum := idx + 1
		if inTripleDouble {
			if strings.Contains(rawLine, `"""`) {
				inTripleDouble = false
			}
			continue
		}
		if inTripleSingle {
			if strings.Contains(rawLine, `'''`) {
				inTripleSingle = false
			}
			continue
		}
		trimmed := strings.TrimSpace(stripTOMLInlineComment(rawLine))
		if trimmed == "" {
			continue
		}

		// Track multiline string openings on assignment lines.
		if strings.Count(trimmed, `"""`)%2 == 1 {
			inTripleDouble = true
		} else if strings.Count(trimmed, `'''`)%2 == 1 {
			inTripleSingle = true
		}

		if strings.HasPrefix(trimmed, "[[") && strings.HasSuffix(trimmed, "]]") {
			name := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
			if name != "" {
				inSection = true
				entries = append(entries, configTOCEntry{
					ID:    fmt.Sprintf("toml:arr:%d:%s", lineNum, name),
					Label: name,
					Badge: "[[ ]]",
					Line:  lineNum,
					Depth: tomlSectionDepth(name),
					Kind:  "array",
				})
				if len(entries) >= maxConfigTOCEntries {
					break
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			name := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			if name != "" {
				inSection = true
				entries = append(entries, configTOCEntry{
					ID:    fmt.Sprintf("toml:sec:%d:%s", lineNum, name),
					Label: name,
					Badge: "[ ]",
					Line:  lineNum,
					Depth: tomlSectionDepth(name),
					Kind:  "section",
				})
				if len(entries) >= maxConfigTOCEntries {
					break
				}
			}
			continue
		}

		if !inSection && topKeyCount < maxTopLevelTOMLTOCKeys {
			if key, ok := parseTOMLKeyName(trimmed); ok {
				topKeyCount++
				entries = append(entries, configTOCEntry{
					ID:    fmt.Sprintf("toml:key:%d:%s", lineNum, key),
					Label: key,
					Line:  lineNum,
					Depth: 0,
					Kind:  "key",
				})
				if len(entries) >= maxConfigTOCEntries {
					break
				}
			}
		}
	}
	return entries
}

func tomlSectionDepth(table string) int {
	parts := splitTOMLHeaderSegments(table)
	if len(parts) <= 1 {
		return 0
	}
	if len(parts) == 2 {
		return 1
	}
	return 2
}

func splitTOMLHeaderSegments(table string) []string {
	var parts []string
	var cur strings.Builder
	var quote byte
	escaped := false
	for i := 0; i < len(table); i++ {
		ch := table[i]
		if quote != 0 {
			cur.WriteByte(ch)
			if quote == '"' && !escaped && ch == '\\' {
				escaped = true
				continue
			}
			if !escaped && ch == quote {
				quote = 0
			}
			escaped = false
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			cur.WriteByte(ch)
			continue
		}
		if ch == '.' {
			seg := strings.TrimSpace(cur.String())
			if seg != "" {
				parts = append(parts, seg)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if seg := strings.TrimSpace(cur.String()); seg != "" {
		parts = append(parts, seg)
	}
	return parts
}

func stripTOMLInlineComment(line string) string {
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if quote == '"' && !escaped && ch == '\\' {
				escaped = true
				continue
			}
			if !escaped && ch == quote {
				quote = 0
			}
			escaped = false
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' {
			return line[:i]
		}
	}
	return line
}

func parseTOMLKeyName(trimmed string) (string, bool) {
	eqIdx := findUnquotedEquals(trimmed)
	if eqIdx <= 0 {
		return "", false
	}
	left := strings.TrimSpace(trimmed[:eqIdx])
	if left == "" {
		return "", false
	}
	return unquoteSimpleKey(left), true
}

func findUnquotedEquals(s string) int {
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if quote == '"' && !escaped && ch == '\\' {
				escaped = true
				continue
			}
			if !escaped && ch == quote {
				quote = 0
			}
			escaped = false
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '=' {
			return i
		}
	}
	return -1
}

func unquoteSimpleKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && ((raw[0] == '"' && raw[len(raw)-1] == '"') || (raw[0] == '\'' && raw[len(raw)-1] == '\'')) {
		if u, err := strconv.Unquote(raw); err == nil {
			return u
		}
		return raw[1 : len(raw)-1]
	}
	return raw
}

func parseJSONOutline(content string) []configTOCEntry {
	type containerFrame struct {
		isObject   bool
		expectKey  bool
		parentPath string
		childCount int
	}

	entries := make([]configTOCEntry, 0, 24)
	stack := make([]containerFrame, 0, 8)
	n := len(content)
	line := 1
	i := 0

	skipWSComments := func() {
		for i < n {
			ch := content[i]
			if ch == '\n' {
				line++
				i++
				continue
			}
			if ch == ' ' || ch == '\t' || ch == '\r' {
				i++
				continue
			}
			if ch == '/' && i+1 < n && content[i+1] == '/' {
				i += 2
				for i < n && content[i] != '\n' {
					i++
				}
				continue
			}
			if ch == '/' && i+1 < n && content[i+1] == '*' {
				i += 2
				for i+1 < n && !(content[i] == '*' && content[i+1] == '/') {
					if content[i] == '\n' {
						line++
					}
					i++
				}
				if i+1 < n {
					i += 2
				} else {
					i = n
				}
				continue
			}
			break
		}
	}

	readString := func() (string, int, bool) {
		if i >= n || content[i] != '"' {
			return "", line, false
		}
		startLine := line
		start := i
		i++
		escaped := false
		for i < n {
			ch := content[i]
			if ch == '\n' {
				line++
			}
			if escaped {
				escaped = false
				i++
				continue
			}
			if ch == '\\' {
				escaped = true
				i++
				continue
			}
			if ch == '"' {
				i++
				raw := content[start:i]
				if unq, err := strconv.Unquote(raw); err == nil {
					return unq, startLine, true
				}
				return raw[1 : len(raw)-1], startLine, true
			}
			i++
		}
		return "", startLine, false
	}

	peekNextNonWS := func(pos int) byte {
		for pos < n {
			ch := content[pos]
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
				pos++
				continue
			}
			if ch == '/' && pos+1 < n && content[pos+1] == '/' {
				pos += 2
				for pos < n && content[pos] != '\n' {
					pos++
				}
				continue
			}
			if ch == '/' && pos+1 < n && content[pos+1] == '*' {
				pos += 2
				for pos+1 < n && !(content[pos] == '*' && content[pos+1] == '/') {
					pos++
				}
				if pos+1 < n {
					pos += 2
				} else {
					return 0
				}
				continue
			}
			return ch
		}
		return 0
	}

	var lastKey string
	for i < n && len(entries) < maxConfigTOCEntries {
		skipWSComments()
		if i >= n {
			break
		}
		ch := content[i]
		switch ch {
		case '{':
			parent := ""
			if len(stack) > 0 && stack[len(stack)-1].isObject && lastKey != "" {
				if stack[len(stack)-1].parentPath != "" {
					parent = stack[len(stack)-1].parentPath + "." + lastKey
				} else {
					parent = lastKey
				}
			}
			lastKey = ""
			stack = append(stack, containerFrame{isObject: true, expectKey: true, parentPath: parent})
			i++
		case '}':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			lastKey = ""
			i++
		case '[':
			lastKey = ""
			stack = append(stack, containerFrame{isObject: false})
			i++
		case ']':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			lastKey = ""
			i++
		case ',':
			if len(stack) > 0 && stack[len(stack)-1].isObject {
				stack[len(stack)-1].expectKey = true
			}
			lastKey = ""
			i++
		case ':':
			if len(stack) > 0 && stack[len(stack)-1].isObject {
				stack[len(stack)-1].expectKey = false
			}
			i++
		case '"':
			inObjKey := len(stack) > 0 && stack[len(stack)-1].isObject && stack[len(stack)-1].expectKey
			strVal, startLine, ok := readString()
			if !ok {
				break
			}
			if inObjKey {
				skipWSComments()
				if i < n && content[i] == ':' {
					depth := len(stack) - 1
					nextCh := peekNextNonWS(i + 1)
					kind := "key"
					badge := ""
					switch nextCh {
					case '{':
						kind = "object"
						badge = "{ }"
					case '[':
						kind = "array"
						badge = "[ ]"
					}
					if depth == 0 || (depth == 1 && stack[len(stack)-1].childCount < maxNestedJSONTOCChildren) {
						fullPath := strVal
						if stack[len(stack)-1].parentPath != "" {
							fullPath = stack[len(stack)-1].parentPath + "." + strVal
						}
						entries = append(entries, configTOCEntry{
							ID:    fmt.Sprintf("json:%d:%s", startLine, fullPath),
							Label: strVal,
							Badge: badge,
							Line:  startLine,
							Depth: depth,
							Kind:  kind,
						})
						stack[len(stack)-1].childCount++
					}
					lastKey = strVal
					stack[len(stack)-1].expectKey = false
				}
			}
		default:
			i++
		}
	}
	return entries
}

func parseYAMLOutline(content string) []configTOCEntry {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	entries := make([]configTOCEntry, 0, 24)
	blockIndent := -1
	nestedIndent := -1

	for idx, rawLine := range lines {
		lineNum := idx + 1
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || trimmed == "---" || trimmed == "..." {
			continue
		}
		indent := countLeadingSpaces(rawLine)
		if blockIndent >= 0 {
			if indent > blockIndent {
				continue
			}
			blockIndent = -1
		}
		if strings.HasPrefix(trimmed, "- ") {
			continue
		}
		colonIdx := strings.IndexByte(trimmed, ':')
		if colonIdx <= 0 {
			continue
		}
		if colonIdx+1 < len(trimmed) && trimmed[colonIdx+1] != ' ' && trimmed[colonIdx+1] != '\t' {
			continue
		}
		key := unquoteSimpleKey(trimmed[:colonIdx])
		valPart := strings.TrimSpace(trimmed[colonIdx+1:])
		if valPart == "|" || valPart == ">" || strings.HasPrefix(valPart, "|-") || strings.HasPrefix(valPart, ">-") {
			blockIndent = indent
		}

		if indent == 0 {
			nestedIndent = -1
			kind := "key"
			badge := ""
			if valPart == "" || strings.HasPrefix(valPart, "#") {
				kind = "section"
				badge = "{ }"
			}
			entries = append(entries, configTOCEntry{
				ID:    fmt.Sprintf("yaml:%d:%s", lineNum, key),
				Label: key,
				Badge: badge,
				Line:  lineNum,
				Depth: 0,
				Kind:  kind,
			})
		} else {
			if nestedIndent < 0 || indent < nestedIndent {
				nestedIndent = indent
			}
			if indent == nestedIndent {
				kind := "key"
				if valPart == "" || strings.HasPrefix(valPart, "#") {
					kind = "section"
				}
				entries = append(entries, configTOCEntry{
					ID:    fmt.Sprintf("yaml:%d:%d:%s", lineNum, indent, key),
					Label: key,
					Line:  lineNum,
					Depth: 1,
					Kind:  kind,
				})
			}
		}
		if len(entries) >= maxConfigTOCEntries {
			break
		}
	}
	return entries
}

func parseEnvINIOutline(content string) []configTOCEntry {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	entries := make([]configTOCEntry, 0, 24)
	inINISection := false

	for idx, rawLine := range lines {
		lineNum := idx + 1
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			sec := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			if sec != "" {
				inINISection = true
				entries = append(entries, configTOCEntry{
					ID:    fmt.Sprintf("ini:%d:%s", lineNum, sec),
					Label: sec,
					Badge: "[ ]",
					Line:  lineNum,
					Depth: 0,
					Kind:  "section",
				})
			}
			continue
		}
		work := trimmed
		if strings.HasPrefix(work, "export ") {
			work = strings.TrimSpace(strings.TrimPrefix(work, "export "))
		}
		eqIdx := strings.IndexByte(work, '=')
		if eqIdx <= 0 {
			continue
		}
		key := strings.TrimSpace(work[:eqIdx])
		if key == "" {
			continue
		}
		depth := 0
		if inINISection {
			depth = 1
		}
		entries = append(entries, configTOCEntry{
			ID:    fmt.Sprintf("env:%d:%s", lineNum, key),
			Label: key,
			Line:  lineNum,
			Depth: depth,
			Kind:  "key",
		})
		if len(entries) >= maxConfigTOCEntries {
			break
		}
	}
	return entries
}

func countLeadingSpaces(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			n++
		} else if s[i] == '\t' {
			n += 2
		} else {
			break
		}
	}
	return n
}

// --- 参数可视化解析与保真回写引擎 ---

// parseVisualParams 从当前配置文件文本自动提取顶层与关键段落的标量参数，按文件出现顺序分组。
func parseVisualParams(format formats.Format, content string) []visualParamSection {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	eff := effectiveOutlineFormat(format, content)
	switch eff {
	case formats.FormatTOML:
		return parseTOMLVisualParams(content)
	case formats.FormatJSON, formats.FormatJSONC:
		return parseJSONVisualParams(content)
	case formats.FormatYAML:
		return parseYAMLVisualParams(content)
	case formats.FormatEnv:
		return parseEnvVisualParams(content)
	default:
		return parseEnvVisualParams(content)
	}
}

func isSensitiveParamKey(key string) bool {
	low := strings.ToLower(strings.TrimSpace(key))
	for _, needle := range []string{"api_key", "apikey", "token", "secret", "password", "passwd", "bearer", "auth_token"} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func knownParamOptions(section, key string) []string {
	lowKey := strings.ToLower(strings.TrimSpace(key))
	lowSec := strings.ToLower(strings.TrimSpace(section))
	switch lowKey {
	case "approval_policy":
		return []string{"untrusted", "on-failure", "on-request", "never"}
	case "sandbox_mode":
		return []string{"read-only", "workspace-write", "danger-full-access"}
	case "model_reasoning_effort", "reasoning_effort":
		return []string{"minimal", "low", "medium", "high", "xhigh"}
	case "model_reasoning_summary":
		return []string{"auto", "concise", "detailed", "none"}
	case "model_verbosity":
		return []string{"low", "medium", "high"}
	case "wire_api":
		return []string{"responses"}
	case "api_backend":
		return []string{"responses", "chat_completions", "messages"}
	case "preferred_auth_method":
		return []string{"chatgpt", "apikey"}
	case "web_search":
		return []string{"disabled", "cached", "live"}
	case "personality":
		return []string{"pragmatic", "friendly", "none"}
	case "file_opener":
		return []string{"vscode", "vscode-insiders", "cursor", "windsurf", "none"}
	case "persistence":
		if lowSec == "" || strings.Contains(lowSec, "history") {
			return []string{"save-all", "none"}
		}
	case "autoupdateschannel":
		return []string{"latest", "stable"}
	case "defaultmode":
		if strings.Contains(lowSec, "permission") {
			return []string{"default", "acceptEdits", "plan", "bypassPermissions", "dontAsk"}
		}
	case "selectedauthtype":
		return []string{"oauth-personal", "gemini-api-key", "vertex-ai", "cloud-shell"}
	case "trust_level":
		return []string{"trusted", "untrusted"}
	case "theme":
		return []string{"dark", "light", "system"}
	}
	return nil
}

func buildScalarVisualParam(idPrefix, section, key string, path []string, val any, line int) (visualParamItem, bool) {
	item := visualParamItem{
		ID:        idPrefix + ":" + section + ":" + key,
		Section:   section,
		Key:       key,
		Path:      append([]string(nil), path...),
		Line:      line,
		Sensitive: isSensitiveParamKey(key),
	}
	switch v := val.(type) {
	case bool:
		item.Kind = "bool"
		item.BoolVal = v
		item.StrVal = strconv.FormatBool(v)
		return item, true
	case int:
		item.Kind = "int"
		item.StrVal = strconv.Itoa(v)
		return item, true
	case int64:
		item.Kind = "int"
		item.StrVal = strconv.FormatInt(v, 10)
		return item, true
	case float64:
		item.Kind = "float"
		item.StrVal = strconv.FormatFloat(v, 'f', -1, 64)
		return item, true
	case string:
		item.Kind = "string"
		item.StrVal = v
		if opts := knownParamOptions(section, key); len(opts) > 0 {
			item.Kind = "enum"
			copied := append([]string(nil), opts...)
			if strings.TrimSpace(v) != "" {
				found := false
				for _, o := range copied {
					if strings.EqualFold(o, v) {
						found = true
						break
					}
				}
				if !found {
					copied = append(copied, v)
				}
			}
			item.Options = copied
		}
		return item, true
	default:
		return visualParamItem{}, false
	}
}

func parseTOMLVisualParams(content string) []visualParamSection {
	root, err := formats.ParseTOML(content)
	if err != nil || len(root) == 0 {
		return nil
	}
	// Scan line numbers & original section/key order so the visual form matches the user's file.
	secOrder, secLines, keyOrderBySec, keyLinesBySec := scanTOMLLayoutOrder(content)

	sectionsByName := map[string]*visualParamSection{}
	ensureSection := func(name string) *visualParamSection {
		if sec, ok := sectionsByName[name]; ok {
			return sec
		}
		sec := &visualParamSection{
			Name: name,
			Line: secLines[name],
		}
		sectionsByName[name] = sec
		return sec
	}

	var collectMap func(secPath []string, m map[string]any, depth int)
	collectMap = func(secPath []string, m map[string]any, depth int) {
		if depth > 3 {
			return
		}
		secName := formats.FormatTOMLTablePath(secPath)
		keys := orderedKeys(m, keyOrderBySec[secName])
		lineMap := keyLinesBySec[secName]
		for _, k := range keys {
			v := m[k]
			switch sub := v.(type) {
			case map[string]any:
				nextPath := make([]string, len(secPath)+1)
				copy(nextPath, secPath)
				nextPath[len(secPath)] = k
				collectMap(nextPath, sub, depth+1)
			default:
				path := make([]string, len(secPath)+1)
				copy(path, secPath)
				path[len(secPath)] = k
				lineNum := lineMap[k]
				if lineNum == 0 {
					lineNum = secLines[secName]
				}
				if item, ok := buildScalarVisualParam("toml", secName, k, path, v, lineNum); ok {
					sec := ensureSection(secName)
					if sec.Line == 0 {
						sec.Line = lineNum
					}
					sec.Items = append(sec.Items, item)
				}
			}
		}
	}
	collectMap(nil, root, 0)

	seen := map[string]bool{}
	out := make([]visualParamSection, 0, len(sectionsByName))
	if rootSec, ok := sectionsByName[""]; ok && len(rootSec.Items) > 0 {
		out = append(out, *rootSec)
		seen[""] = true
	}
	for _, name := range secOrder {
		if seen[name] {
			continue
		}
		if sec, ok := sectionsByName[name]; ok && len(sec.Items) > 0 {
			out = append(out, *sec)
			seen[name] = true
		}
	}
	var extraNames []string
	for name, sec := range sectionsByName {
		if !seen[name] && len(sec.Items) > 0 {
			extraNames = append(extraNames, name)
		}
	}
	sort.Strings(extraNames)
	for _, name := range extraNames {
		out = append(out, *sectionsByName[name])
	}
	return out
}

func splitTOMLPathClean(sec string) []string {
	if strings.TrimSpace(sec) == "" {
		return nil
	}
	segs := splitTOMLHeaderSegments(sec)
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		out = append(out, unquoteSimpleKey(s))
	}
	return out
}

func scanTOMLLayoutOrder(content string) (secOrder []string, secLines map[string]int, keyOrder map[string][]string, keyLines map[string]map[string]int) {
	secLines = map[string]int{}
	keyOrder = map[string][]string{}
	keyLines = map[string]map[string]int{}

	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	curSec := ""
	inTripleDouble := false
	inTripleSingle := false

	for idx, rawLine := range lines {
		lineNum := idx + 1
		if inTripleDouble {
			if strings.Contains(rawLine, `"""`) {
				inTripleDouble = false
			}
			continue
		}
		if inTripleSingle {
			if strings.Contains(rawLine, `'''`) {
				inTripleSingle = false
			}
			continue
		}
		trimmed := strings.TrimSpace(stripTOMLInlineComment(rawLine))
		if trimmed == "" {
			continue
		}
		if strings.Count(trimmed, `"""`)%2 == 1 {
			inTripleDouble = true
		} else if strings.Count(trimmed, `'''`)%2 == 1 {
			inTripleSingle = true
		}
		if strings.HasPrefix(trimmed, "[[") && strings.HasSuffix(trimmed, "]]") {
			curSec = ""
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			rawName := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			cleanName := formats.FormatTOMLTablePath(splitTOMLPathClean(rawName))
			curSec = cleanName
			if _, exists := secLines[cleanName]; !exists {
				secOrder = append(secOrder, cleanName)
				secLines[cleanName] = lineNum
			}
			continue
		}
		if k, ok := parseTOMLKeyName(trimmed); ok {
			if keyLines[curSec] == nil {
				keyLines[curSec] = map[string]int{}
			}
			if _, exists := keyLines[curSec][k]; !exists {
				keyOrder[curSec] = append(keyOrder[curSec], k)
				keyLines[curSec][k] = lineNum
			}
		}
	}
	return secOrder, secLines, keyOrder, keyLines
}

func parseJSONVisualParams(content string) []visualParamSection {
	root, err := formats.ParseJSONObject(content)
	if err != nil || len(root) == 0 {
		return nil
	}
	outline := parseJSONOutline(content)
	lineByPath := make(map[string]int, len(outline))
	orderByParent := map[string][]string{}
	topSecOrder := make([]string, 0, len(outline))

	// Reconstruct parent/child order from JSON outline IDs ("json:<line>:<path>").
	for _, entry := range outline {
		parts := strings.SplitN(entry.ID, ":", 3)
		if len(parts) != 3 {
			continue
		}
		fullPath := parts[2]
		lineByPath[fullPath] = entry.Line
		if dot := strings.LastIndexByte(fullPath, '.'); dot >= 0 {
			parent := fullPath[:dot]
			key := fullPath[dot+1:]
			orderByParent[parent] = append(orderByParent[parent], key)
		} else {
			orderByParent[""] = append(orderByParent[""], fullPath)
			if entry.Kind == "object" {
				topSecOrder = append(topSecOrder, fullPath)
			}
		}
	}

	sectionsByName := map[string]*visualParamSection{}
	ensureSection := func(name string) *visualParamSection {
		if sec, ok := sectionsByName[name]; ok {
			return sec
		}
		sec := &visualParamSection{Name: name, Line: lineByPath[name]}
		sectionsByName[name] = sec
		return sec
	}

	var collectObj func(secName string, pathPrefix []string, obj map[string]any, depth int)
	collectObj = func(secName string, pathPrefix []string, obj map[string]any, depth int) {
		if depth > 2 {
			return
		}
		keys := orderedKeys(obj, orderByParent[secName])
		for _, k := range keys {
			v := obj[k]
			nextPath := append(append([]string(nil), pathPrefix...), k)
			fullKey := k
			if secName != "" {
				fullKey = secName + "." + k
			}
			if sub, ok := v.(map[string]any); ok {
				collectObj(fullKey, nextPath, sub, depth+1)
				continue
			}
			lineNum := lineByPath[fullKey]
			if lineNum == 0 {
				lineNum = lineByPath[secName]
			}
			if item, ok := buildScalarVisualParam("json", secName, k, nextPath, v, lineNum); ok {
				sec := ensureSection(secName)
				if sec.Line == 0 {
					sec.Line = lineNum
				}
				sec.Items = append(sec.Items, item)
			}
		}
	}
	collectObj("", nil, root, 0)

	seen := map[string]bool{}
	out := make([]visualParamSection, 0, len(sectionsByName))
	if rootSec, ok := sectionsByName[""]; ok && len(rootSec.Items) > 0 {
		out = append(out, *rootSec)
		seen[""] = true
	}
	for _, name := range topSecOrder {
		if seen[name] {
			continue
		}
		if sec, ok := sectionsByName[name]; ok && len(sec.Items) > 0 {
			out = append(out, *sec)
			seen[name] = true
		}
	}
	var extras []string
	for name, sec := range sectionsByName {
		if !seen[name] && len(sec.Items) > 0 {
			extras = append(extras, name)
		}
	}
	sort.Strings(extras)
	for _, name := range extras {
		out = append(out, *sectionsByName[name])
	}
	return out
}

func parseYAMLVisualParams(content string) []visualParamSection {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return nil
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	rootMap := doc.Content[0]
	var out []visualParamSection
	rootSec := visualParamSection{Name: ""}

	var walkMap func(secName string, pathPrefix []string, m *yaml.Node, depth int)
	walkMap = func(secName string, pathPrefix []string, m *yaml.Node, depth int) {
		if depth > 2 || m == nil || m.Kind != yaml.MappingNode {
			return
		}
		var sec visualParamSection
		sec.Name = secName
		sec.Line = m.Line
		for i := 0; i+1 < len(m.Content); i += 2 {
			kNode := m.Content[i]
			vNode := m.Content[i+1]
			key := kNode.Value
			nextPath := append(append([]string(nil), pathPrefix...), key)
			if vNode.Kind == yaml.MappingNode {
				nextSec := key
				if secName != "" {
					nextSec = secName + "." + key
				}
				walkMap(nextSec, nextPath, vNode, depth+1)
				continue
			}
			if vNode.Kind != yaml.ScalarNode {
				continue
			}
			var decoded any
			switch vNode.Tag {
			case "!!bool":
				b, err := strconv.ParseBool(strings.ToLower(vNode.Value))
				if err == nil {
					decoded = b
				} else {
					decoded = vNode.Value
				}
			case "!!int":
				if iv, err := strconv.ParseInt(vNode.Value, 10, 64); err == nil {
					decoded = iv
				} else {
					decoded = vNode.Value
				}
			case "!!float":
				if fv, err := strconv.ParseFloat(vNode.Value, 64); err == nil {
					decoded = fv
				} else {
					decoded = vNode.Value
				}
			case "!!null":
				decoded = ""
			default:
				decoded = vNode.Value
			}
			if item, ok := buildScalarVisualParam("yaml", secName, key, nextPath, decoded, kNode.Line); ok {
				if secName == "" {
					if rootSec.Line == 0 {
						rootSec.Line = kNode.Line
					}
					rootSec.Items = append(rootSec.Items, item)
				} else {
					if sec.Line == 0 {
						sec.Line = kNode.Line
					}
					sec.Items = append(sec.Items, item)
				}
			}
		}
		if secName != "" && len(sec.Items) > 0 {
			out = append(out, sec)
		}
	}
	walkMap("", nil, rootMap, 0)
	if len(rootSec.Items) > 0 {
		out = append([]visualParamSection{rootSec}, out...)
	}
	return out
}

func parseEnvVisualParams(content string) []visualParamSection {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	sec := visualParamSection{Name: ""}
	for idx, rawLine := range lines {
		lineNum := idx + 1
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		work := trimmed
		if strings.HasPrefix(work, "export ") {
			work = strings.TrimSpace(strings.TrimPrefix(work, "export "))
		}
		eqIdx := strings.IndexByte(work, '=')
		if eqIdx <= 0 {
			continue
		}
		key := strings.TrimSpace(work[:eqIdx])
		val := strings.TrimSpace(work[eqIdx+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if sec.Line == 0 {
			sec.Line = lineNum
		}
		var typed any = val
		lowVal := strings.ToLower(val)
		if lowVal == "true" {
			typed = true
		} else if lowVal == "false" {
			typed = false
		}
		if item, ok := buildScalarVisualParam("env", "", key, []string{key}, typed, lineNum); ok {
			sec.Items = append(sec.Items, item)
		}
	}
	if len(sec.Items) == 0 {
		return nil
	}
	return []visualParamSection{sec}
}

func orderedKeys(m map[string]any, preferred []string) []string {
	seen := make(map[string]bool, len(m))
	out := make([]string, 0, len(m))
	for _, k := range preferred {
		if _, ok := m[k]; ok && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	var rest []string
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

// patchVisualParamValue 将参数可视化表单的编辑结果保真回写到原始配置文本（保留注释与排版）。
func patchVisualParamValue(format formats.Format, content string, item visualParamItem, rawVal any) (string, error) {
	eff := effectiveOutlineFormat(format, content)
	typedVal, err := coerceVisualParamValue(item.Key, item.Kind, rawVal)
	if err != nil {
		return "", err
	}

	switch eff {
	case formats.FormatTOML:
		table := item.Section
		key := item.Key
		if len(item.Path) > 0 {
			table = formats.FormatTOMLTablePath(item.Path[:len(item.Path)-1])
			key = item.Path[len(item.Path)-1]
		}
		return formats.PatchTOMLKey(content, table, key, typedVal)
	case formats.FormatJSON, formats.FormatJSONC:
		path := item.Path
		if len(path) == 0 {
			path = []string{item.Key}
		}
		return formats.PatchJSONPath(content, path, typedVal)
	case formats.FormatEnv:
		strVal := fmt.Sprintf("%v", typedVal)
		return formats.PatchEnv(content, map[string]string{item.Key: strVal}, nil), nil
	case formats.FormatYAML:
		return patchYAMLNodePath(content, item.Path, typedVal)
	default:
		strVal := fmt.Sprintf("%v", typedVal)
		return formats.PatchEnv(content, map[string]string{item.Key: strVal}, nil), nil
	}
}

func coerceVisualParamValue(key, kind string, rawVal any) (any, error) {
	switch v := rawVal.(type) {
	case bool:
		return v, nil
	case int:
		return int64(v), nil
	case int64:
		return v, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, i18n.NewError("t_agents_param_err_invalid_float", "Parameter {key} requires a valid numeric value (got {value})", i18n.Args{"key": key, "value": fmt.Sprintf("%v", v)}, nil)
		}
		return v, nil
	case string:
		trimmed := strings.TrimSpace(v)
		switch kind {
		case "bool":
			b, err := strconv.ParseBool(strings.ToLower(trimmed))
			if err != nil {
				return nil, i18n.NewError("t_agents_param_err_invalid_bool", "Parameter {key} requires true or false (got {value})", i18n.Args{"key": key, "value": v}, err)
			}
			return b, nil
		case "int":
			iv, err := strconv.ParseInt(trimmed, 10, 64)
			if err != nil {
				return nil, i18n.NewError("t_agents_param_err_invalid_int", "Parameter {key} requires an integer value (got {value})", i18n.Args{"key": key, "value": v}, err)
			}
			return iv, nil
		case "float":
			fv, err := strconv.ParseFloat(trimmed, 64)
			if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
				return nil, i18n.NewError("t_agents_param_err_invalid_float", "Parameter {key} requires a valid numeric value (got {value})", i18n.Args{"key": key, "value": v}, err)
			}
			return fv, nil
		default:
			return v, nil
		}
	default:
		return fmt.Sprintf("%v", rawVal), nil
	}
}

func patchYAMLNodePath(content string, path []string, value any) (string, error) {
	if len(path) == 0 {
		return content, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return "", err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return content, nil
	}
	cur := doc.Content[0]
	for idx, seg := range path {
		found := -1
		for i := 0; i+1 < len(cur.Content); i += 2 {
			if cur.Content[i].Value == seg {
				found = i + 1
				break
			}
		}
		if idx == len(path)-1 {
			valNode := scalarYAMLNode(value)
			if found >= 0 {
				valNode.HeadComment = cur.Content[found].HeadComment
				valNode.LineComment = cur.Content[found].LineComment
				valNode.FootComment = cur.Content[found].FootComment
				cur.Content[found] = valNode
			} else {
				cur.Content = append(cur.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: seg}, valNode)
			}
			break
		}
		if found < 0 || cur.Content[found].Kind != yaml.MappingNode {
			nextMap := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			if found >= 0 {
				cur.Content[found] = nextMap
			} else {
				cur.Content = append(cur.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: seg}, nextMap)
			}
			cur = nextMap
		} else {
			cur = cur.Content[found]
		}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return "", err
	}
	_ = enc.Close()
	return buf.String(), nil
}

func scalarYAMLNode(val any) *yaml.Node {
	switch v := val.(type) {
	case bool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(v)}
	case int:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(v)}
	case int64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.FormatInt(v, 10)}
	case float64:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!float", Value: strconv.FormatFloat(v, 'f', -1, 64)}
	default:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: fmt.Sprintf("%v", v)}
	}
}
