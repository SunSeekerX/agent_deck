package codews

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// SymbolKind categorizes an extracted document symbol for Outline and Sticky Scroll.
type SymbolKind string

const (
	SymbolFunction  SymbolKind = "func"
	SymbolMethod    SymbolKind = "method"
	SymbolType      SymbolKind = "type"
	SymbolStruct    SymbolKind = "struct"
	SymbolInterface SymbolKind = "interface"
	SymbolClass     SymbolKind = "class"
	SymbolConst     SymbolKind = "const"
	SymbolHeading   SymbolKind = "heading"
	SymbolSection   SymbolKind = "section"
	SymbolKey       SymbolKind = "key"
)

// DocumentSymbol represents a single navigable symbol or scope block in a source file.
// Line and EndLine are 1-based inclusive.
type DocumentSymbol struct {
	Name    string
	Detail  string
	Kind    SymbolKind
	Line    int
	EndLine int
	Depth   int
}

// QuickOpenMode indicates how a Ctrl+P input query should be interpreted.
type QuickOpenMode string

const (
	QuickOpenModeFile            QuickOpenMode = "file"
	QuickOpenModeCommand         QuickOpenMode = "command"
	QuickOpenModeSymbol          QuickOpenMode = "symbol"
	QuickOpenModeWorkspaceSymbol QuickOpenMode = "workspace_symbol"
	QuickOpenModeLine            QuickOpenMode = "line"
)

// QuickOpenParsed captures parsed VS Code-style Ctrl+P syntax:
//   - ">cmd"          -> command palette
//   - "@sym"          -> document symbols (Ctrl+Shift+O)
//   - ":42" / ":42:8" -> go to line/col in active file
//   - "foo.go:42:8"   -> open file and jump to line/col
type QuickOpenParsed struct {
	Mode       QuickOpenMode
	Query      string
	Line       int // 1-based, 0 when unset
	Col        int // 1-based, 0 when unset
	HasLineCol bool
}

// ParseQuickOpenQuery parses VS Code-compatible Ctrl+P prefix and :line:col suffixes.
func ParseQuickOpenQuery(raw string) QuickOpenParsed {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return QuickOpenParsed{Mode: QuickOpenModeFile}
	}
	switch trimmed[0] {
	case '>':
		return QuickOpenParsed{
			Mode:  QuickOpenModeCommand,
			Query: strings.TrimSpace(trimmed[1:]),
		}
	case '@':
		q := strings.TrimSpace(trimmed[1:])
		q = strings.TrimPrefix(q, ":")
		return QuickOpenParsed{
			Mode:  QuickOpenModeSymbol,
			Query: strings.TrimSpace(q),
		}
	case '#':
		return QuickOpenParsed{
			Mode:  QuickOpenModeWorkspaceSymbol,
			Query: strings.TrimSpace(trimmed[1:]),
		}
	case ':':
		line, col, ok := parseLineColSpec(strings.TrimSpace(trimmed[1:]))
		return QuickOpenParsed{
			Mode:       QuickOpenModeLine,
			Query:      strings.TrimSpace(trimmed[1:]),
			Line:       line,
			Col:        col,
			HasLineCol: ok,
		}
	}

	// Check trailing :line or :line:col on file query (avoid splitting Windows drive letters like C:\foo).
	filePart := trimmed
	line, col := 0, 0
	hasLC := false
	if idx := findTrailingLineColColon(trimmed); idx > 0 {
		if l, c, ok := parseLineColSpec(trimmed[idx+1:]); ok {
			filePart = strings.TrimSpace(trimmed[:idx])
			line, col, hasLC = l, c, true
		}
	}
	return QuickOpenParsed{
		Mode:       QuickOpenModeFile,
		Query:      filePart,
		Line:       line,
		Col:        col,
		HasLineCol: hasLC,
	}
}

func findTrailingLineColColon(s string) int {
	// Support "path/file.go:123:45" or "path/file.go:123".
	last := strings.LastIndexByte(s, ':')
	if last <= 0 {
		return -1
	}
	if _, err := strconv.Atoi(s[last+1:]); err != nil {
		return -1
	}
	prev := strings.LastIndexByte(s[:last], ':')
	if prev > 0 && !(prev == 1 && isASCIILetter(s[0])) {
		if _, err := strconv.Atoi(s[prev+1 : last]); err == nil {
			return prev
		}
	}
	if last == 1 && isASCIILetter(s[0]) {
		return -1
	}
	return last
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func parseLineColSpec(spec string) (line, col int, ok bool) {
	if spec == "" {
		return 0, 0, false
	}
	parts := strings.Split(spec, ":")
	if len(parts) == 0 || len(parts) > 2 {
		return 0, 0, false
	}
	l, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || l <= 0 {
		return 0, 0, false
	}
	c := 1
	if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
		cv, cerr := strconv.Atoi(strings.TrimSpace(parts[1]))
		if cerr != nil || cv <= 0 {
			return 0, 0, false
		}
		c = cv
	}
	return l, c, true
}

var (
	reGoFunc      = regexp.MustCompile(`^func\s+(?:\(([^)]*)\)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	reGoType      = regexp.MustCompile(`^type\s+([A-Za-z_][A-Za-z0-9_]*)(?:\[[^\]]*\])?\s+(struct|interface|\S+)`)
	reTSFunc      = regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*[(<]`)
	reTSClass     = regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:abstract\s+)?(class|interface|enum)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSType      = regexp.MustCompile(`^(?:export\s+)?type\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*=`)
	reTSArrow     = regexp.MustCompile(`^(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*=>`)
	reTSMethod    = regexp.MustCompile(`^(?:public\s+|private\s+|protected\s+|static\s+|readonly\s+|override\s+|async\s+|get\s+|set\s+)*([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]*>)?\s*\([^;]*\)\s*(?::[^{;]+)?\{`)
	rePyDef       = regexp.MustCompile(`^(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	rePyClass     = regexp.MustCompile(`^class\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustFn      = regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?(?:const\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRustType    = regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?(struct|enum|trait|mod|impl)\s+(?:<[^>]*>\s*)?([A-Za-z_][A-Za-z0-9_:]*)`)
	reCFunc       = regexp.MustCompile(`^(?:(?:public|private|protected|static|final|abstract|virtual|inline|extern|override|async|synchronized)\s+)*[A-Za-z_][A-Za-z0-9_:<>\[\]*&\s]*\s+([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)\s*(?:const\s*)?(?:throws\s+[^{]+)?\{`)
	reCClass      = regexp.MustCompile(`^(?:(?:public|private|protected|static|final|abstract|sealed|partial|export)\s+)*(class|interface|struct|enum|record|namespace)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reShellFunc   = regexp.MustCompile(`^(?:function\s+)?([A-Za-z_][A-Za-z0-9_-]*)\s*\(\s*\)\s*\{?`)
	reJSONKey     = regexp.MustCompile(`^"([^"]+)"\s*:\s*(\{|\[)`)
	reYAMLKey     = regexp.MustCompile(`^([A-Za-z0-9_.-]+)\s*:\s*(?:#.*)?$`)
	reTOMLSection = regexp.MustCompile(`^\[+([^\]]+)\]+`)
	reMDHeading   = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*$`)
	reCSSBlock    = regexp.MustCompile(`^(@media[^{]+|@keyframes[^{]+|[.#A-Za-z][^{;]{0,72})\{\s*$`)
)

var nonMethodKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true,
	"else": true, "return": true, "case": true, "do": true, "try": true,
}

// ExtractDocumentSymbols extracts lightweight structural symbols (functions, types, classes,
// headings, sections) with approximate end lines for Outline (Ctrl+Shift+O) and Sticky Scroll.
func ExtractDocumentSymbols(filename, content string) []DocumentSymbol {
	if content == "" {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(filename))
	base := strings.ToLower(filepath.Base(filename))
	lines := strings.Split(content, "\n")
	if len(lines) > 25000 {
		lines = lines[:25000]
	}

	switch {
	case ext == ".md" || ext == ".markdown" || ext == ".mdx":
		return extractMarkdownSymbols(lines)
	case ext == ".py":
		return extractIndentSymbols(lines, true)
	case ext == ".yaml" || ext == ".yml":
		return extractYAMLSymbols(lines)
	case ext == ".toml" || ext == ".ini" || ext == ".cfg" || base == "gitconfig":
		return extractSectionSymbols(lines)
	case ext == ".json" || ext == ".jsonc":
		return extractJSONSymbols(lines)
	default:
		return extractBraceSymbols(lines, ext, base)
	}
}

func leadingIndentWidth(line string) int {
	w := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			w++
		case '\t':
			w += 4
		default:
			return w
		}
	}
	return w
}

func extractMarkdownSymbols(lines []string) []DocumentSymbol {
	var out []DocumentSymbol
	inFence := false
	for i, raw := range lines {
		trimmed := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := reMDHeading.FindStringSubmatch(trimmed); m != nil {
			lvl := len(m[1])
			title := strings.TrimSpace(m[2])
			if title == "" {
				continue
			}
			out = append(out, DocumentSymbol{
				Name:    title,
				Detail:  m[1],
				Kind:    SymbolHeading,
				Line:    i + 1,
				EndLine: len(lines),
				Depth:   lvl - 1,
			})
		}
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j].Depth <= out[i].Depth {
				out[i].EndLine = out[j].Line - 1
				break
			}
		}
	}
	return out
}

func extractIndentSymbols(lines []string, python bool) []DocumentSymbol {
	type pending struct {
		idx    int
		indent int
	}
	var out []DocumentSymbol
	var stack []pending
	for i, raw := range lines {
		clean := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(clean)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		ind := leadingIndentWidth(clean)
		for len(stack) > 0 && ind <= stack[len(stack)-1].indent {
			top := stack[len(stack)-1]
			out[top.idx].EndLine = i
			stack = stack[:len(stack)-1]
		}
		if !python {
			continue
		}
		var sym DocumentSymbol
		matched := false
		if m := rePyClass.FindStringSubmatch(trimmed); m != nil {
			sym = DocumentSymbol{Name: m[1], Kind: SymbolClass, Line: i + 1, EndLine: len(lines), Depth: len(stack)}
			matched = true
		} else if m := rePyDef.FindStringSubmatch(trimmed); m != nil {
			kind := SymbolFunction
			if len(stack) > 0 && out[stack[len(stack)-1].idx].Kind == SymbolClass {
				kind = SymbolMethod
			}
			sym = DocumentSymbol{Name: m[1], Kind: kind, Line: i + 1, EndLine: len(lines), Depth: len(stack)}
			matched = true
		}
		if matched {
			out = append(out, sym)
			stack = append(stack, pending{idx: len(out) - 1, indent: ind})
		}
	}
	return out
}

func extractYAMLSymbols(lines []string) []DocumentSymbol {
	type pending struct {
		idx    int
		indent int
	}
	var out []DocumentSymbol
	var stack []pending
	for i, raw := range lines {
		clean := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(clean)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "-") {
			continue
		}
		ind := leadingIndentWidth(clean)
		for len(stack) > 0 && ind <= stack[len(stack)-1].indent {
			top := stack[len(stack)-1]
			out[top.idx].EndLine = i
			stack = stack[:len(stack)-1]
		}
		if ind > 8 {
			continue
		}
		if m := reYAMLKey.FindStringSubmatch(trimmed); m != nil {
			out = append(out, DocumentSymbol{
				Name:    m[1],
				Kind:    SymbolKey,
				Line:    i + 1,
				EndLine: len(lines),
				Depth:   len(stack),
			})
			stack = append(stack, pending{idx: len(out) - 1, indent: ind})
		}
	}
	return out
}

func extractSectionSymbols(lines []string) []DocumentSymbol {
	var out []DocumentSymbol
	for i, raw := range lines {
		trimmed := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if m := reTOMLSection.FindStringSubmatch(trimmed); m != nil {
			name := strings.TrimSpace(m[1])
			if name == "" {
				continue
			}
			out = append(out, DocumentSymbol{
				Name:    name,
				Kind:    SymbolSection,
				Line:    i + 1,
				EndLine: len(lines),
				Depth:   strings.Count(name, "."),
			})
		}
	}
	for i := range out {
		if i+1 < len(out) {
			out[i].EndLine = out[i+1].Line - 1
		}
	}
	return out
}

func extractJSONSymbols(lines []string) []DocumentSymbol {
	type pending struct {
		idx        int
		braceDepth int
	}
	var out []DocumentSymbol
	var stack []pending
	depth := 0
	for i, raw := range lines {
		clean := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(clean)
		startDepth := depth
		if depth >= 1 && depth <= 3 {
			if m := reJSONKey.FindStringSubmatch(trimmed); m != nil {
				out = append(out, DocumentSymbol{
					Name:    m[1],
					Kind:    SymbolKey,
					Line:    i + 1,
					EndLine: len(lines),
					Depth:   depth - 1,
				})
				stack = append(stack, pending{idx: len(out) - 1, braceDepth: depth})
			}
		}
		depth += countBracesIgnoringStrings(trimmed)
		if depth < 0 {
			depth = 0
		}
		for len(stack) > 0 && depth <= stack[len(stack)-1].braceDepth && depth < startDepth {
			top := stack[len(stack)-1]
			out[top.idx].EndLine = i + 1
			stack = stack[:len(stack)-1]
		}
	}
	return out
}

func extractBraceSymbols(lines []string, ext, base string) []DocumentSymbol {
	isGo := ext == ".go"
	isTS := ext == ".ts" || ext == ".tsx" || ext == ".js" || ext == ".jsx" || ext == ".mjs" || ext == ".cjs" || ext == ".vue" || ext == ".svelte"
	isRust := ext == ".rs"
	isCSS := ext == ".css" || ext == ".scss" || ext == ".less"
	isShell := ext == ".sh" || ext == ".bash" || ext == ".zsh" || ext == ".ps1" || base == "makefile"

	type pending struct {
		idx         int
		targetDepth int
	}
	var out []DocumentSymbol
	var stack []pending
	depth := 0
	inBlockComment := false

	for i, raw := range lines {
		clean := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(clean)
		if inBlockComment {
			if end := strings.Index(trimmed, "*/"); end >= 0 {
				inBlockComment = false
				trimmed = strings.TrimSpace(trimmed[end+2:])
			} else {
				continue
			}
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") && !isShell {
			continue
		}
		if strings.HasPrefix(trimmed, "/*") {
			if end := strings.Index(trimmed[2:], "*/"); end >= 0 {
				trimmed = strings.TrimSpace(trimmed[end+4:])
			} else {
				inBlockComment = true
				continue
			}
		}

		lineDepth := depth
		delta := countBracesIgnoringStrings(trimmed)
		nextDepth := max(0, depth+delta)

		var sym DocumentSymbol
		matched := false
		switch {
		case isGo:
			if m := reGoFunc.FindStringSubmatch(trimmed); m != nil {
				kind := SymbolFunction
				detail := strings.TrimSpace(m[1])
				if detail != "" {
					kind = SymbolMethod
					detail = "(" + detail + ")"
				}
				sym = DocumentSymbol{Name: m[2], Detail: detail, Kind: kind, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			} else if m := reGoType.FindStringSubmatch(trimmed); m != nil {
				kind := SymbolType
				switch m[2] {
				case "struct":
					kind = SymbolStruct
				case "interface":
					kind = SymbolInterface
				}
				sym = DocumentSymbol{Name: m[1], Detail: m[2], Kind: kind, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			}
		case isTS:
			if m := reTSClass.FindStringSubmatch(trimmed); m != nil {
				kind := SymbolClass
				if m[1] == "interface" {
					kind = SymbolInterface
				} else if m[1] == "enum" {
					kind = SymbolType
				}
				sym = DocumentSymbol{Name: m[2], Detail: m[1], Kind: kind, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			} else if m := reTSFunc.FindStringSubmatch(trimmed); m != nil {
				sym = DocumentSymbol{Name: m[1], Kind: SymbolFunction, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			} else if m := reTSType.FindStringSubmatch(trimmed); m != nil {
				sym = DocumentSymbol{Name: m[1], Detail: "type", Kind: SymbolType, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			} else if m := reTSArrow.FindStringSubmatch(trimmed); m != nil {
				sym = DocumentSymbol{Name: m[1], Kind: SymbolFunction, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			} else if lineDepth >= 1 && lineDepth <= 2 {
				if m := reTSMethod.FindStringSubmatch(trimmed); m != nil && !nonMethodKeywords[m[1]] {
					sym = DocumentSymbol{Name: m[1], Kind: SymbolMethod, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
					matched = true
				}
			}
		case isRust:
			if m := reRustFn.FindStringSubmatch(trimmed); m != nil {
				kind := SymbolFunction
				if len(stack) > 0 {
					kind = SymbolMethod
				}
				sym = DocumentSymbol{Name: m[1], Kind: kind, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			} else if m := reRustType.FindStringSubmatch(trimmed); m != nil {
				kind := SymbolType
				switch m[1] {
				case "struct":
					kind = SymbolStruct
				case "trait":
					kind = SymbolInterface
				case "impl":
					kind = SymbolClass
				}
				sym = DocumentSymbol{Name: m[2], Detail: m[1], Kind: kind, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			}
		case isCSS:
			if lineDepth <= 1 {
				if m := reCSSBlock.FindStringSubmatch(trimmed); m != nil {
					sym = DocumentSymbol{Name: strings.TrimSpace(m[1]), Kind: SymbolSection, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
					matched = true
				}
			}
		case isShell:
			if m := reShellFunc.FindStringSubmatch(trimmed); m != nil && !nonMethodKeywords[m[1]] {
				sym = DocumentSymbol{Name: m[1], Kind: SymbolFunction, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			}
		default:
			if m := reCClass.FindStringSubmatch(trimmed); m != nil {
				kind := SymbolClass
				switch m[1] {
				case "struct":
					kind = SymbolStruct
				case "interface":
					kind = SymbolInterface
				}
				sym = DocumentSymbol{Name: m[2], Detail: m[1], Kind: kind, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
				matched = true
			} else if lineDepth <= 2 {
				if m := reCFunc.FindStringSubmatch(trimmed); m != nil && !nonMethodKeywords[m[1]] {
					kind := SymbolFunction
					if len(stack) > 0 {
						kind = SymbolMethod
					}
					sym = DocumentSymbol{Name: m[1], Kind: kind, Line: i + 1, EndLine: i + 1, Depth: len(stack)}
					matched = true
				}
			}
		}

		if matched {
			if nextDepth > lineDepth {
				sym.EndLine = len(lines)
				out = append(out, sym)
				stack = append(stack, pending{idx: len(out) - 1, targetDepth: lineDepth})
			} else {
				out = append(out, sym)
			}
		}

		for len(stack) > 0 && nextDepth <= stack[len(stack)-1].targetDepth && delta < 0 {
			top := stack[len(stack)-1]
			out[top.idx].EndLine = i + 1
			stack = stack[:len(stack)-1]
		}
		depth = nextDepth
	}
	return out
}

func countBracesIgnoringStrings(line string) int {
	delta := 0
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && quote != '`' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(line) && line[i+1] == '/' {
			break
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '{', '[':
			delta++
		case '}', ']':
			delta--
		}
	}
	return delta
}

// FilterDocumentSymbols filters extracted symbols using case-insensitive fuzzy/substring matching.
func FilterDocumentSymbols(symbols []DocumentSymbol, query string, maxResults int) []DocumentSymbol {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		if maxResults > 0 && len(symbols) > maxResults {
			return symbols[:maxResults]
		}
		return symbols
	}
	out := make([]DocumentSymbol, 0, min(len(symbols), max(16, maxResults)))
	for _, sym := range symbols {
		lowName := strings.ToLower(sym.Name)
		lowDetail := strings.ToLower(sym.Detail)
		if strings.Contains(lowName, q) || (lowDetail != "" && strings.Contains(lowDetail, q)) || fuzzySubsequenceScore(lowName, q) > 0 {
			out = append(out, sym)
			if maxResults > 0 && len(out) >= maxResults {
				break
			}
		}
	}
	return out
}

// ComputeStickyScrollContext returns the nested ancestor symbols enclosing topVisibleLine (1-based).
// Symbols starting at or after topVisibleLine are excluded because they are already visible.
func ComputeStickyScrollContext(symbols []DocumentSymbol, topVisibleLine int, maxLines int) []DocumentSymbol {
	if len(symbols) == 0 || topVisibleLine <= 1 || maxLines <= 0 {
		return nil
	}
	var chain []DocumentSymbol
	for _, sym := range symbols {
		if sym.Line >= topVisibleLine {
			break
		}
		if sym.EndLine < topVisibleLine || sym.EndLine <= sym.Line+1 {
			continue
		}
		for len(chain) > 0 && chain[len(chain)-1].Depth >= sym.Depth {
			chain = chain[:len(chain)-1]
		}
		chain = append(chain, sym)
	}
	if len(chain) > maxLines {
		chain = chain[len(chain)-maxLines:]
	}
	return chain
}
