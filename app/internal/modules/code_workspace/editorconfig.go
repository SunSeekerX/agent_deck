package codews

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// EditorConfigProps 描述按官方 EditorConfig 规范解析出的单文件最终生效规则。
type EditorConfigProps struct {
	Matched                bool
	IndentStyle            string // "" | "tab" | "space"
	IndentSize             int    // 0 = unset
	TabWidth               int    // 0 = unset
	EndOfLine              string // "" | "LF" | "CRLF"
	Charset                string // "" | normalized Encoding ID
	HasTrimTrailing        bool
	TrimTrailingWhitespace bool
	HasInsertFinalNewline  bool
	InsertFinalNewline     bool
	MaxLineLength          int // 0 = unset
	SourceFiles            []string
}

type ecSection struct {
	pattern string
	props   map[string]string
}

type parsedECFile struct {
	modNano  int64
	size     int64
	isRoot   bool
	sections []ecSection
}

var (
	ecCacheMu sync.RWMutex
	ecCache   = map[string]parsedECFile{}
)

// ResolveEditorConfig 遵循官方 EditorConfig 规范：自 targetFile 所在目录向上查找并合并 .editorconfig，直至遇到 root=true 或文件系统根目录。
func ResolveEditorConfig(targetFile string) EditorConfigProps {
	trimmed := strings.TrimSpace(targetFile)
	if trimmed == "" || IsRemoteSSHURI(trimmed) || strings.HasPrefix(strings.ToLower(trimmed), "untitled:") {
		return EditorConfigProps{}
	}
	clean := filepath.Clean(trimmed)
	if clean == "" || clean == "." {
		return EditorConfigProps{}
	}

	type foundEC struct {
		dir  string
		path string
		file parsedECFile
	}
	var chain []foundEC
	dir := filepath.Dir(clean)
	for depth := 0; depth < 32 && dir != ""; depth++ {
		ecPath := filepath.Join(dir, ".editorconfig")
		if parsed, ok := loadCachedEditorConfig(ecPath); ok {
			chain = append(chain, foundEC{dir: dir, path: ecPath, file: parsed})
			if parsed.isRoot {
				break
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if len(chain) == 0 {
		return EditorConfigProps{}
	}

	merged := make(map[string]string, 10)
	var sources []string
	// 从最远祖先到最近目录应用，使子目录配置覆盖父目录。
	for i := len(chain) - 1; i >= 0; i-- {
		item := chain[i]
		rel, err := filepath.Rel(item.dir, clean)
		if err != nil {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		fileMatched := false
		for _, sec := range item.file.sections {
			if matchEditorConfigGlob(sec.pattern, relSlash) {
				fileMatched = true
				for k, v := range sec.props {
					if v == "unset" {
						delete(merged, k)
					} else {
						merged[k] = v
					}
				}
			}
		}
		if fileMatched {
			sources = append(sources, item.path)
		}
	}
	if len(merged) == 0 {
		return EditorConfigProps{}
	}

	out := EditorConfigProps{Matched: true, SourceFiles: sources}
	switch merged["indent_style"] {
	case "tab", "space":
		out.IndentStyle = merged["indent_style"]
	}
	if tw, err := strconv.Atoi(merged["tab_width"]); err == nil && tw >= 1 && tw <= 16 {
		out.TabWidth = tw
	}
	if rawSize := merged["indent_size"]; rawSize == "tab" {
		if out.TabWidth > 0 {
			out.IndentSize = out.TabWidth
		}
	} else if sz, err := strconv.Atoi(rawSize); err == nil && sz >= 1 && sz <= 16 {
		out.IndentSize = sz
		if out.TabWidth == 0 {
			out.TabWidth = sz
		}
	}
	if out.IndentSize == 0 && out.IndentStyle == "tab" && out.TabWidth > 0 {
		out.IndentSize = out.TabWidth
	}
	switch merged["end_of_line"] {
	case "lf":
		out.EndOfLine = "LF"
	case "crlf":
		out.EndOfLine = "CRLF"
	}
	switch merged["charset"] {
	case "utf-8":
		out.Charset = EncodingUTF8
	case "utf-8-bom":
		out.Charset = EncodingUTF8BOM
	case "utf-16le":
		out.Charset = EncodingUTF16LE
	case "utf-16be":
		out.Charset = EncodingUTF16BE
	case "latin1":
		out.Charset = EncodingISO88591
	}
	if v, ok := merged["trim_trailing_whitespace"]; ok {
		if v == "true" || v == "false" {
			out.HasTrimTrailing = true
			out.TrimTrailingWhitespace = v == "true"
		}
	}
	if v, ok := merged["insert_final_newline"]; ok {
		if v == "true" || v == "false" {
			out.HasInsertFinalNewline = true
			out.InsertFinalNewline = v == "true"
		}
	}
	if ml, err := strconv.Atoi(merged["max_line_length"]); err == nil && ml >= 20 && ml <= 500 {
		out.MaxLineLength = ml
	}
	return out
}

func loadCachedEditorConfig(ecPath string) (parsedECFile, bool) {
	info, err := os.Stat(ecPath)
	if err != nil || info.IsDir() || info.Size() > 256*1024 {
		return parsedECFile{}, false
	}
	key := PathKey(ecPath)
	modNano := info.ModTime().UnixNano()
	size := info.Size()

	ecCacheMu.RLock()
	cached, ok := ecCache[key]
	ecCacheMu.RUnlock()
	if ok && cached.modNano == modNano && cached.size == size {
		return cached, true
	}

	raw, err := os.ReadFile(ecPath)
	if err != nil {
		return parsedECFile{}, false
	}
	parsed := parseEditorConfigContent(string(raw))
	parsed.modNano = modNano
	parsed.size = size

	ecCacheMu.Lock()
	if len(ecCache) > 512 {
		ecCache = map[string]parsedECFile{}
	}
	ecCache[key] = parsed
	ecCacheMu.Unlock()
	return parsed, true
}

func parseEditorConfigContent(content string) parsedECFile {
	var out parsedECFile
	var cur *ecSection
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			pat := strings.TrimSpace(line[1 : len(line)-1])
			if pat != "" {
				out.sections = append(out.sections, ecSection{pattern: pat, props: map[string]string{}})
				cur = &out.sections[len(out.sections)-1]
			}
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:eq]))
		v := strings.ToLower(strings.TrimSpace(line[eq+1:]))
		if cur == nil {
			if k == "root" && v == "true" {
				out.isRoot = true
			}
			continue
		}
		if k != "" && v != "" {
			cur.props[k] = v
		}
	}
	return out
}

// matchEditorConfigGlob 按官方 EditorConfig 规范匹配 section glob 模式与相对路径（正斜杠）。
func matchEditorConfigGlob(pattern, relSlash string) bool {
	pat := strings.TrimSpace(pattern)
	if pat == "" {
		return false
	}
	expanded := expandECBraces(pat)
	for _, p := range expanded {
		candidate := relSlash
		if !strings.Contains(p, "/") {
			// 无斜杠的模式匹配任意层级的文件名
			candidate = filepath.Base(relSlash)
		} else {
			p = strings.TrimPrefix(p, "/")
			if strings.HasPrefix(p, "**/") {
				if ecGlobMatch(p[3:], relSlash) {
					return true
				}
			}
		}
		if ecGlobMatch(p, candidate) {
			return true
		}
	}
	return false
}

func expandECBraces(pat string) []string {
	// 查找最内层未转义 { ... }
	openIdx := -1
	for i := 0; i < len(pat); i++ {
		if pat[i] == '\\' && i+1 < len(pat) {
			i++
			continue
		}
		if pat[i] == '{' {
			openIdx = i
		} else if pat[i] == '}' && openIdx >= 0 {
			inner := pat[openIdx+1 : i]
			prefix := pat[:openIdx]
			suffix := pat[i+1:]
			var alts []string
			if parts := strings.Split(inner, ","); len(parts) > 1 {
				alts = parts
			} else if dots := strings.Split(inner, ".."); len(dots) == 2 {
				lo, e1 := strconv.Atoi(dots[0])
				hi, e2 := strconv.Atoi(dots[1])
				if e1 == nil && e2 == nil && hi-lo >= 0 && hi-lo <= 64 {
					for n := lo; n <= hi; n++ {
						alts = append(alts, strconv.Itoa(n))
					}
				}
			}
			if len(alts) == 0 {
				return []string{pat}
			}
			var out []string
			for _, a := range alts {
				for _, sub := range expandECBraces(prefix + a + suffix) {
					out = append(out, sub)
					if len(out) >= 128 {
						return out
					}
				}
			}
			return out
		}
	}
	return []string{pat}
}

func ecGlobMatch(pat, s string) bool {
	return ecGlobMatchRunes([]rune(pat), []rune(s), 0, 0)
}

func ecGlobMatchRunes(pat, s []rune, pi, si int) bool {
	for pi < len(pat) {
		switch pat[pi] {
		case '\\':
			if pi+1 >= len(pat) || si >= len(s) || pat[pi+1] != s[si] {
				return false
			}
			pi += 2
			si++
		case '*':
			if pi+1 < len(pat) && pat[pi+1] == '*' {
				// '**' 匹配包含 '/' 在内的任意 Unicode 字符序列
				for pi < len(pat) && pat[pi] == '*' {
					pi++
				}
				if pi == len(pat) {
					return true
				}
				for k := si; k <= len(s); k++ {
					if ecGlobMatchRunes(pat, s, pi, k) {
						return true
					}
				}
				return false
			}
			// 单 '*' 不跨越 '/'
			pi++
			for k := si; k <= len(s); k++ {
				if k > si && s[k-1] == '/' {
					break
				}
				if ecGlobMatchRunes(pat, s, pi, k) {
					return true
				}
			}
			return false
		case '?':
			if si >= len(s) || s[si] == '/' {
				return false
			}
			pi++
			si++
		case '[':
			if si >= len(s) || s[si] == '/' {
				return false
			}
			end := -1
			for j := pi + 1; j < len(pat); j++ {
				if pat[j] == ']' {
					end = j - (pi + 1)
					break
				}
			}
			if end < 0 {
				if pat[pi] != s[si] {
					return false
				}
				pi++
				si++
				continue
			}
			cls := pat[pi+1 : pi+1+end]
			neg := false
			if len(cls) > 0 && (cls[0] == '!' || cls[0] == '^') {
				neg = true
				cls = cls[1:]
			}
			matched := false
			ch := s[si]
			for ci := 0; ci < len(cls); ci++ {
				if ci+2 < len(cls) && cls[ci+1] == '-' {
					if ch >= cls[ci] && ch <= cls[ci+2] {
						matched = true
						break
					}
					ci += 2
				} else if ch == cls[ci] {
					matched = true
					break
				}
			}
			if neg {
				matched = !matched
			}
			if !matched {
				return false
			}
			pi += end + 2
			si++
		default:
			if si >= len(s) || pat[pi] != s[si] {
				return false
			}
			pi++
			si++
		}
	}
	return si == len(s)
}
