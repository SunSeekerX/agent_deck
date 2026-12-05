package formats

import (
	"encoding/json"
	"fmt"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// StripJSONCComments 剥离 JSONC 中的单行 //、块注释 /* */ 与对象/数组尾逗号，返回标准 JSON
func StripJSONCComments(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	inString := false
	escaped := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inLineComment {
			if ch == '\n' || ch == '\r' {
				inLineComment = false
				out.WriteByte(ch)
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < len(src) && src[i+1] == '/' {
				inBlockComment = false
				i++
			} else if ch == '\n' {
				out.WriteByte('\n')
			}
			continue
		}
		if inString {
			out.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			out.WriteByte(ch)
			continue
		}
		if ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				inLineComment = true
				i++
				continue
			}
			if src[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		out.WriteByte(ch)
	}
	return stripTrailingCommas(out.String())
}

func stripTrailingCommas(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	inString := false
	escaped := false

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inString {
			out.WriteByte(ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			out.WriteByte(ch)
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		out.WriteByte(ch)
	}
	return out.String()
}

// ParseJSONObject 解析 JSON 或 JSONC 为通用 map
func ParseJSONObject(src string) (map[string]any, error) {
	trimmed := strings.TrimSpace(src)
	if trimmed == "" {
		return map[string]any{}, nil
	}
	cleaned := StripJSONCComments(src)
	var m map[string]any
	if err := json.Unmarshal([]byte(cleaned), &m); err != nil {
		return nil, i18n.NewError("t_err_formats_json_parse_obj", "Failed to parse JSON/JSONC object", nil, err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// HasJSONCComments 判断源码是否包含单行或块注释
func HasJSONCComments(src string) bool {
	inString := false
	escaped := false
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			continue
		}
		if ch == '/' && i+1 < len(src) && (src[i+1] == '/' || src[i+1] == '*') {
			return true
		}
	}
	return false
}

// PatchJSONPath 在 JSON/JSONC 文档中定点设置嵌套键路径；
// 当原文件存在 JSONC 注释时采用局部区间替换保留原始注释，纯 JSON 时走无损序列化。
func PatchJSONPath(src string, path []string, value any) (string, error) {
	if len(path) == 0 {
		return "", i18n.NewError("t_err_formats_json_patch_empty", "JSON patch path cannot be empty", nil, nil)
	}
	if strings.TrimSpace(src) == "" {
		src = "{}\n"
	}
	if HasJSONCComments(src) {
		if patched, ok := patchJSONCInPlace(src, path, value); ok {
			if err := Validate(FormatJSONC, patched); err == nil {
				return patched, nil
			}
		}
	}
	obj, err := ParseJSONObject(src)
	if err != nil {
		return "", err
	}
	setNestedMap(obj, path, value)
	b, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}

// ValidateJSONCObject 校验完整的 JSONC 对象，拒绝空内容、null 与未闭合注释。
func ValidateJSONCObject(src string) error {
	src = strings.TrimPrefix(src, "\uFEFF")
	cleaned := []byte(src)
	inString, escaped, inLine, inBlock := false, false, false, false
	for i := 0; i < len(src); i++ {
		ch := src[i]
		switch {
		case inLine:
			if ch == '\n' || ch == '\r' {
				inLine = false
			} else {
				cleaned[i] = ' '
			}
		case inBlock:
			if ch != '\n' && ch != '\r' {
				cleaned[i] = ' '
			}
			if ch == '*' && i+1 < len(src) && src[i+1] == '/' {
				inBlock = false
				cleaned[i+1] = ' '
				i++
			}
		case inString:
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
		case ch == '"':
			inString = true
		case ch == '/' && i+1 < len(src):
			if src[i+1] == '/' {
				inLine = true
				cleaned[i], cleaned[i+1] = ' ', ' '
				i++
			} else if src[i+1] == '*' {
				inBlock = true
				cleaned[i], cleaned[i+1] = ' ', ' '
				i++
			}
		}
	}
	if inBlock {
		return fmt.Errorf("unterminated JSONC block comment")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stripTrailingCommas(string(cleaned))), &obj); err != nil {
		return err
	}
	if obj == nil {
		return fmt.Errorf("JSONC document must be an object")
	}
	return nil
}

// DeleteJSONPath 仅删除目标属性及必要逗号，保留其他属性的原始字节与注释。
func DeleteJSONPath(src string, path []string) (string, error) {
	if len(path) == 0 || strings.TrimSpace(src) == "" {
		return src, nil
	}
	if err := ValidateJSONCObject(src); err != nil {
		return "", err
	}
	cur := src
	for {
		start := 0
		if strings.HasPrefix(cur, "\uFEFF") {
			start = len("\uFEFF")
		}
		updated, changed := deleteJSONCObjectPath(cur, start, path)
		if !changed {
			return cur, nil
		}
		if err := ValidateJSONCObject(updated); err != nil {
			return "", err
		}
		cur = updated
	}
}

func deleteJSONCObjectPath(src string, start int, path []string) (string, bool) {
	i := skipWSAndComments(src, start)
	if i >= len(src) || src[i] != '{' {
		return src, false
	}
	i++
	previousComma := -1
	for {
		i = skipWSAndComments(src, i)
		if i >= len(src) || src[i] == '}' {
			return src, false
		}
		keyStart := i
		keyEnd, key, ok := readJSONString(src, i)
		if !ok {
			return src, false
		}
		i = skipWSAndComments(src, keyEnd)
		if i >= len(src) || src[i] != ':' {
			return src, false
		}
		valueStart := skipWSAndComments(src, i+1)
		valueEnd, ok := skipJSONValue(src, valueStart)
		if !ok {
			return src, false
		}
		next := skipWSAndComments(src, valueEnd)
		nextComma := -1
		if next < len(src) && src[next] == ',' {
			nextComma = next
		}
		if key == path[0] {
			if len(path) > 1 {
				if updated, changed := deleteJSONCObjectPath(src, valueStart, path[1:]); changed {
					return updated, true
				}
			} else if nextComma >= 0 {
				return src[:keyStart] + src[valueEnd:nextComma] + src[nextComma+1:], true
			} else if previousComma >= 0 {
				return src[:previousComma] + src[previousComma+1:keyStart] + src[valueEnd:], true
			} else {
				return src[:keyStart] + src[valueEnd:], true
			}
		}
		if nextComma < 0 {
			return src, false
		}
		previousComma = nextComma
		i = nextComma + 1
	}
}

func setNestedMap(root map[string]any, path []string, value any) {
	cur := root
	for i := 0; i < len(path)-1; i++ {
		next, ok := cur[path[i]].(map[string]any)
		if !ok || next == nil {
			next = map[string]any{}
			cur[path[i]] = next
		}
		cur = next
	}
	cur[path[len(path)-1]] = value
}

func deleteNestedMap(root map[string]any, path []string) {
	cur := root
	for i := 0; i < len(path)-1; i++ {
		next, ok := cur[path[i]].(map[string]any)
		if !ok || next == nil {
			return
		}
		cur = next
	}
	delete(cur, path[len(path)-1])
}

// patchJSONCInPlace 仅在单层或定位明确的对象键上原位替换值，尽量保全 JSONC 注释
func patchJSONCInPlace(src string, path []string, value any) (string, bool) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", false
	}
	if len(path) != 1 {
		return "", false
	}
	targetKey := path[0]
	valStart, valEnd, found := findTopLevelJSONValueSpan(src, targetKey)
	if !found {
		return "", false
	}
	return src[:valStart] + string(encoded) + src[valEnd:], true
}

func findTopLevelJSONValueSpan(src, key string) (int, int, bool) {
	i := skipWSAndComments(src, 0)
	if i >= len(src) || src[i] != '{' {
		return 0, 0, false
	}
	i++
	for {
		i = skipWSAndComments(src, i)
		if i >= len(src) || src[i] == '}' {
			return 0, 0, false
		}
		if src[i] == ',' {
			i++
			continue
		}
		if src[i] != '"' {
			return 0, 0, false
		}
		kEnd, decodedKey, ok := readJSONString(src, i)
		if !ok {
			return 0, 0, false
		}
		i = skipWSAndComments(src, kEnd)
		if i >= len(src) || src[i] != ':' {
			return 0, 0, false
		}
		valStart := skipWSAndComments(src, i+1)
		valEnd, ok := skipJSONValue(src, valStart)
		if !ok {
			return 0, 0, false
		}
		if decodedKey == key {
			return valStart, valEnd, true
		}
		i = valEnd
	}
}

func skipWSAndComments(s string, i int) int {
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '/':
			if i+1 < len(s) && s[i+1] == '/' {
				i += 2
				for i < len(s) && s[i] != '\n' && s[i] != '\r' {
					i++
				}
			} else if i+1 < len(s) && s[i+1] == '*' {
				i += 2
				for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
					i++
				}
				if i+1 < len(s) {
					i += 2
				}
			} else {
				return i
			}
		default:
			return i
		}
	}
	return i
}

func readJSONString(s string, start int) (int, string, bool) {
	if start >= len(s) || s[start] != '"' {
		return 0, "", false
	}
	escaped := false
	for i := start + 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			var decoded string
			if err := json.Unmarshal([]byte(s[start:i+1]), &decoded); err != nil {
				return 0, "", false
			}
			return i + 1, decoded, true
		}
	}
	return 0, "", false
}

func skipJSONValue(s string, start int) (int, bool) {
	i := skipWSAndComments(s, start)
	if i >= len(s) {
		return 0, false
	}
	switch s[i] {
	case '"':
		end, _, ok := readJSONString(s, i)
		return end, ok
	case '{', '[':
		openCh := s[i]
		closeCh := byte('}')
		if openCh == '[' {
			closeCh = ']'
		}
		depth := 0
		for i < len(s) {
			i = skipWSAndComments(s, i)
			if i >= len(s) {
				return 0, false
			}
			if s[i] == '"' {
				end, _, ok := readJSONString(s, i)
				if !ok {
					return 0, false
				}
				i = end
				continue
			}
			if s[i] == openCh {
				depth++
			} else if s[i] == closeCh {
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
			i++
		}
		return 0, false
	default:
		for i < len(s) && s[i] != ',' && s[i] != '}' && s[i] != ']' && s[i] != '\r' && s[i] != '\n' && s[i] != '/' {
			i++
		}
		end := i
		for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
			end--
		}
		return end, end > start
	}
}
