package codews

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

// DiagnosticSeverity 对齐 VS Code / LSP 的诊断严重级别。
type DiagnosticSeverity uint8

const (
	DiagnosticError DiagnosticSeverity = iota
	DiagnosticWarning
	DiagnosticInfo
	DiagnosticHint
)

// DiagnosticItem 表示源码中的单条静态诊断结果（零 UI 依赖，可直接映射到 editor.Diagnostic 与问题面板）。
type DiagnosticItem struct {
	Start    int // UTF-8 字节起始偏移
	End      int // UTF-8 字节结束偏移
	Line     int // 1-based 行号
	Col      int // 1-based 列号
	Severity DiagnosticSeverity
	Message  string
	Source   string
}

const (
	maxDiagnosticBytes = 2 * 1024 * 1024 // 2 MiB 上限，保障毫秒级返回
	maxDiagnosticItems = 80
	maxTodoHints       = 30
)

var (
	reYAMLLineErr = regexp.MustCompile(`line\s+(\d+):`)
	reTOMLLineErr = regexp.MustCompile(`line\s+(\d+)`)
	reTodoMarker  = regexp.MustCompile(`\b(TODO|FIXME|HACK|BUG)\b(?:\s*[:(]\s*([^\r\n]{1,80}))?`)
)

func computeLineStarts(content string) []int {
	starts := make([]int, 1, 64)
	starts[0] = 0
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func offsetToLineCol(starts []int, off int) (line, col int) {
	if len(starts) == 0 {
		return 1, 1
	}
	if off < 0 {
		off = 0
	}
	lo, hi := 0, len(starts)-1
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		if starts[mid] <= off {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo + 1, off - starts[lo] + 1
}

func lineColToSpan(content string, starts []int, line, col int) (start, end int) {
	if len(content) == 0 || len(starts) == 0 {
		return 0, 0
	}
	if line < 1 {
		line = 1
	}
	if line > len(starts) {
		line = len(starts)
	}
	lineStart := starts[line-1]
	lineEnd := len(content)
	if line < len(starts) {
		lineEnd = starts[line] - 1
	}
	if lineEnd > lineStart && content[lineEnd-1] == '\r' {
		lineEnd--
	}
	if col < 1 {
		col = 1
	}
	start = lineStart + col - 1
	if start > lineEnd {
		start = lineEnd
	}
	if start > len(content) {
		start = len(content)
	}
	end = min(lineEnd, start+1)
	if end <= start && lineEnd > lineStart {
		// 高亮当前行首个非空白起至行尾的简短片段
		trimmed := lineStart
		for trimmed < lineEnd && (content[trimmed] == ' ' || content[trimmed] == '\t') {
			trimmed++
		}
		start = trimmed
		end = min(lineEnd, start+12)
	}
	if end < start {
		end = start
	}
	return start, end
}

func isJSONCFilename(base string) bool {
	if strings.HasSuffix(base, ".jsonc") || strings.HasSuffix(base, ".code-workspace") || strings.HasSuffix(base, ".deck_ws.json") {
		return true
	}
	if strings.HasPrefix(base, "tsconfig") && strings.HasSuffix(base, ".json") {
		return true
	}
	if strings.HasPrefix(base, "jsconfig") && strings.HasSuffix(base, ".json") {
		return true
	}
	switch base {
	case "settings.json", "launch.json", "tasks.json", "keybindings.json", "extensions.json", "devcontainer.json", "c_cpp_properties.json":
		return true
	}
	return false
}

// AnalyzeDocumentDiagnostics 纯 Go 零子进程实时静态语法校验与代码标记扫描。
func AnalyzeDocumentDiagnostics(filename, content string) []DiagnosticItem {
	if content == "" || len(content) > maxDiagnosticBytes {
		return nil
	}
	starts := computeLineStarts(content)
	ext := strings.ToLower(filepath.Ext(filename))
	base := strings.ToLower(filepath.Base(filename))

	var out []DiagnosticItem
	switch {
	case ext == ".go":
		out = append(out, analyzeGoSyntax(filename, content, starts)...)
	case isJSONCFilename(base):
		out = append(out, analyzeJSONSyntax(content, starts, true)...)
	case ext == ".json":
		out = append(out, analyzeJSONSyntax(content, starts, false)...)
	case ext == ".toml":
		out = append(out, analyzeTOMLSyntax(content, starts)...)
	case ext == ".yaml" || ext == ".yml":
		out = append(out, analyzeYAMLSyntax(content, starts)...)
	case ext == ".xml" || ext == ".svg" || ext == ".slnx" || ext == ".csproj":
		out = append(out, analyzeXMLSyntax(content, starts)...)
	case supportsBracketBalanceCheck(ext, base):
		out = append(out, analyzeBracketBalance(content, starts, ext)...)
	}

	// 仅在普通源码/配置中扫描 TODO / FIXME / BUG / HACK 作为 Hint 提示（不干扰错误/警告计数）
	if ext != ".json" && len(out) < maxDiagnosticItems {
		todos := scanTodoHints(content, starts, min(maxTodoHints, maxDiagnosticItems-len(out)))
		out = append(out, todos...)
	}
	if len(out) > maxDiagnosticItems {
		out = out[:maxDiagnosticItems]
	}
	return out
}

func analyzeGoSyntax(filename, content string, starts []int) []DiagnosticItem {
	fset := token.NewFileSet()
	_, err := parser.ParseFile(fset, filename, content, parser.AllErrors)
	if err == nil {
		return nil
	}
	var elist scanner.ErrorList
	if !errors.As(err, &elist) {
		s, e := lineColToSpan(content, starts, 1, 1)
		return []DiagnosticItem{{Start: s, End: e, Line: 1, Col: 1, Severity: DiagnosticError, Message: err.Error(), Source: "go/parser"}}
	}
	out := make([]DiagnosticItem, 0, min(len(elist), 24))
	for _, se := range elist {
		if se == nil {
			continue
		}
		line := max(1, se.Pos.Line)
		col := max(1, se.Pos.Column)
		s, e := lineColToSpan(content, starts, line, col)
		out = append(out, DiagnosticItem{
			Start:    s,
			End:      e,
			Line:     line,
			Col:      col,
			Severity: DiagnosticError,
			Message:  se.Msg,
			Source:   "go/parser",
		})
		if len(out) >= 24 {
			break
		}
	}
	return out
}

// maskJSONCCommentsKeepOffsets 将 JSONC 注释与尾逗号原地替换为空格，确保 *json.SyntaxError.Offset 1:1 对齐原文偏移。
func maskJSONCCommentsKeepOffsets(src string) []byte {
	buf := []byte(src)
	inStr := false
	esc := false
	inLine := false
	inBlock := false

	for i := 0; i < len(buf); i++ {
		ch := buf[i]
		if inLine {
			if ch == '\n' || ch == '\r' {
				inLine = false
			} else {
				buf[i] = ' '
			}
			continue
		}
		if inBlock {
			if ch == '*' && i+1 < len(buf) && buf[i+1] == '/' {
				buf[i] = ' '
				buf[i+1] = ' '
				i++
				inBlock = false
			} else if ch != '\n' && ch != '\r' {
				buf[i] = ' '
			}
			continue
		}
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			continue
		}
		if ch == '/' && i+1 < len(buf) {
			if buf[i+1] == '/' {
				buf[i] = ' '
				buf[i+1] = ' '
				i++
				inLine = true
				continue
			}
			if buf[i+1] == '*' {
				buf[i] = ' '
				buf[i+1] = ' '
				i++
				inBlock = true
				continue
			}
		}
	}

	// 掩蔽对象/数组尾逗号（保持字节长度不变）
	inStr = false
	esc = false
	for i := 0; i < len(buf); i++ {
		ch := buf[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		if ch == '"' {
			inStr = true
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < len(buf) && (buf[j] == ' ' || buf[j] == '\t' || buf[j] == '\r' || buf[j] == '\n') {
				j++
			}
			if j < len(buf) && (buf[j] == '}' || buf[j] == ']') {
				buf[i] = ' '
			}
		}
	}
	return buf
}

func analyzeJSONSyntax(content string, starts []int, allowJSONC bool) []DiagnosticItem {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	raw := []byte(content)
	srcLabel := "json"
	if allowJSONC {
		raw = maskJSONCCommentsKeepOffsets(content)
		srcLabel = "jsonc"
	}
	var v any
	err := json.Unmarshal(raw, &v)
	if err == nil {
		return nil
	}
	var synErr *json.SyntaxError
	if errors.As(err, &synErr) {
		off := int(synErr.Offset) - 1
		if off < 0 {
			off = 0
		}
		if off > len(content) {
			off = len(content)
		}
		line, col := offsetToLineCol(starts, off)
		s, e := lineColToSpan(content, starts, line, col)
		return []DiagnosticItem{{
			Start:    s,
			End:      e,
			Line:     line,
			Col:      col,
			Severity: DiagnosticError,
			Message:  synErr.Error(),
			Source:   srcLabel,
		}}
	}
	s, e := lineColToSpan(content, starts, 1, 1)
	return []DiagnosticItem{{Start: s, End: e, Line: 1, Col: 1, Severity: DiagnosticError, Message: err.Error(), Source: srcLabel}}
}

func analyzeTOMLSyntax(content string, starts []int) []DiagnosticItem {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	var v map[string]any
	_, err := toml.Decode(content, &v)
	if err == nil {
		return nil
	}
	line, col := 1, 1
	var pe toml.ParseError
	if errors.As(err, &pe) && pe.Position.Line > 0 {
		line = pe.Position.Line
		if pe.Position.Col > 0 {
			col = pe.Position.Col
		}
	} else if m := reTOMLLineErr.FindStringSubmatch(err.Error()); len(m) == 2 {
		if l, convErr := strconv.Atoi(m[1]); convErr == nil && l > 0 {
			line = l
		}
	}
	s, e := lineColToSpan(content, starts, line, col)
	return []DiagnosticItem{{
		Start:    s,
		End:      e,
		Line:     line,
		Col:      col,
		Severity: DiagnosticError,
		Message:  err.Error(),
		Source:   "toml",
	}}
}

func analyzeYAMLSyntax(content string, starts []int) []DiagnosticItem {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	var node yaml.Node
	err := yaml.Unmarshal([]byte(content), &node)
	if err == nil {
		return nil
	}
	line := 1
	if m := reYAMLLineErr.FindStringSubmatch(err.Error()); len(m) == 2 {
		if l, convErr := strconv.Atoi(m[1]); convErr == nil && l > 0 {
			line = l
		}
	}
	s, e := lineColToSpan(content, starts, line, 1)
	return []DiagnosticItem{{
		Start:    s,
		End:      e,
		Line:     line,
		Col:      1,
		Severity: DiagnosticError,
		Message:  err.Error(),
		Source:   "yaml",
	}}
}

func analyzeXMLSyntax(content string, starts []int) []DiagnosticItem {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	dec := xml.NewDecoder(strings.NewReader(content))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			line := 1
			var synErr *xml.SyntaxError
			if errors.As(err, &synErr) && synErr.Line > 0 {
				line = synErr.Line
			}
			s, e := lineColToSpan(content, starts, line, 1)
			return []DiagnosticItem{{
				Start:    s,
				End:      e,
				Line:     line,
				Col:      1,
				Severity: DiagnosticError,
				Message:  err.Error(),
				Source:   "xml",
			}}
		}
	}
}

func supportsBracketBalanceCheck(ext, base string) bool {
	if base == "jenkinsfile" || strings.HasPrefix(base, "jenkinsfile.") {
		return true
	}
	switch ext {
	case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs", ".rs", ".java", ".c", ".cc", ".cpp", ".h", ".hpp", ".cs", ".css", ".scss", ".less", ".groovy", ".gradle", ".kt", ".swift", ".dart", ".php", ".py":
		return true
	}
	return false
}

func analyzeBracketBalance(content string, starts []int, ext string) []DiagnosticItem {
	type openTok struct {
		ch  byte
		off int
	}
	isHashComment := ext == ".py"
	stack := make([]openTok, 0, 32)
	var out []DiagnosticItem
	inSingle, inDouble, inBacktick := false, false, false
	inLineCmt, inBlockCmt := false, false
	esc := false

	matchClose := func(open byte) byte {
		switch open {
		case '(':
			return ')'
		case '{':
			return '}'
		case '[':
			return ']'
		}
		return 0
	}

	for i := 0; i < len(content); i++ {
		ch := content[i]
		if inLineCmt {
			if ch == '\n' {
				inLineCmt = false
			}
			continue
		}
		if inBlockCmt {
			if ch == '*' && i+1 < len(content) && content[i+1] == '/' {
				i++
				inBlockCmt = false
			}
			continue
		}
		if inSingle {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '\'' || ch == '\n' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' || ch == '\n' {
				inDouble = false
			}
			continue
		}
		if inBacktick {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '`' {
				inBacktick = false
			}
			continue
		}
		if isHashComment && ch == '#' {
			inLineCmt = true
			continue
		}
		if !isHashComment && ch == '/' && i+1 < len(content) {
			if content[i+1] == '/' {
				inLineCmt = true
				i++
				continue
			}
			if content[i+1] == '*' {
				inBlockCmt = true
				i++
				continue
			}
		}
		switch ch {
		case '\'':
			// 忽略 Rust 生命周期如 'a 或 'static
			if ext == ".rs" && i+1 < len(content) && ((content[i+1] >= 'a' && content[i+1] <= 'z') || content[i+1] == '_') {
				if i+2 >= len(content) || content[i+2] != '\'' {
					continue
				}
			}
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			if ext == ".js" || ext == ".jsx" || ext == ".ts" || ext == ".tsx" || ext == ".mjs" || ext == ".cjs" {
				inBacktick = true
			}
		case '(', '{', '[':
			stack = append(stack, openTok{ch: ch, off: i})
		case ')', '}', ']':
			if len(stack) == 0 {
				line, col := offsetToLineCol(starts, i)
				out = append(out, DiagnosticItem{
					Start:    i,
					End:      min(len(content), i+1),
					Line:     line,
					Col:      col,
					Severity: DiagnosticError,
					Message:  fmt.Sprintf("Unexpected closing '%c'", ch),
					Source:   "syntax",
				})
				if len(out) >= 12 {
					return out
				}
				continue
			}
			top := stack[len(stack)-1]
			if matchClose(top.ch) == ch {
				stack = stack[:len(stack)-1]
			} else {
				line, col := offsetToLineCol(starts, i)
				out = append(out, DiagnosticItem{
					Start:    i,
					End:      min(len(content), i+1),
					Line:     line,
					Col:      col,
					Severity: DiagnosticError,
					Message:  fmt.Sprintf("Mismatched '%c' (expected '%c')", ch, matchClose(top.ch)),
					Source:   "syntax",
				})
				stack = stack[:len(stack)-1]
				if len(out) >= 12 {
					return out
				}
			}
		}
	}
	for i := len(stack) - 1; i >= 0 && len(out) < 12; i-- {
		tok := stack[i]
		line, col := offsetToLineCol(starts, tok.off)
		out = append(out, DiagnosticItem{
			Start:    tok.off,
			End:      min(len(content), tok.off+1),
			Line:     line,
			Col:      col,
			Severity: DiagnosticError,
			Message:  fmt.Sprintf("Unclosed '%c'", tok.ch),
			Source:   "syntax",
		})
	}
	return out
}

func scanTodoHints(content string, starts []int, limit int) []DiagnosticItem {
	if limit <= 0 {
		return nil
	}
	// 快速字节门控：若不含任何关键首字母直接 O(N) 跳过
	if !strings.Contains(content, "TODO") && !strings.Contains(content, "FIXME") && !strings.Contains(content, "HACK") && !strings.Contains(content, "BUG") {
		return nil
	}
	locs := reTodoMarker.FindAllStringSubmatchIndex(content, limit*2)
	if len(locs) == 0 {
		return nil
	}
	out := make([]DiagnosticItem, 0, min(len(locs), limit))
	for _, loc := range locs {
		if len(out) >= limit {
			break
		}
		start, end := loc[0], loc[1]
		line, col := offsetToLineCol(starts, start)
		lineStart := starts[line-1]
		prefix := content[lineStart:start]
		// 仅识别注释行中的 TODO/FIXME/HACK/BUG，避免误报普通标识符或字符串常量
		trimmed := strings.TrimSpace(prefix)
		if !strings.Contains(prefix, "//") && !strings.Contains(prefix, "#") && !strings.Contains(prefix, "/*") && !strings.HasPrefix(trimmed, "*") && !strings.Contains(prefix, "<!--") && !strings.Contains(prefix, "--") {
			continue
		}
		msg := strings.TrimSpace(content[start:end])
		out = append(out, DiagnosticItem{
			Start:    start,
			End:      end,
			Line:     line,
			Col:      col,
			Severity: DiagnosticHint,
			Message:  msg,
			Source:   "note",
		})
	}
	return out
}
