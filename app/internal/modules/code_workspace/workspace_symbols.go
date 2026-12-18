package codews

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"agent_deck/internal/kit/fuzzy"
)

// WorkspaceSymbolHit 表示工作区全局符号搜索（Ctrl+T / Ctrl+P #）的单条命中结果。
type WorkspaceSymbolHit struct {
	FolderID   string
	FolderName string
	AbsPath    string
	RelPath    string
	FileName   string
	Symbol     DocumentSymbol
	Score      int
}

// DefinitionCandidate 表示「跳转定义 (F12 / Ctrl+Click)」的单个候选位置。
type DefinitionCandidate struct {
	AbsPath     string
	RelPath     string
	FileName    string
	Line        int // 1-based
	Col         int // 1-based
	Kind        SymbolKind
	Name        string
	Detail      string
	PreviewLine string
	SameFile    bool
}

// CompletionCandidate 表示代码补全（Ctrl+Space / 键入提示）的单个候选项。
type CompletionCandidate struct {
	Label         string
	Detail        string
	Documentation string
	Kind          string // keyword | func | method | type | const | text
	Score         int
}

// HoverInfo 表示鼠标悬停或 Ctrl+K Ctrl+I 的符号摘要信息。
type HoverInfo struct {
	Start    int
	End      int
	Word     string
	Title    string
	Detail   string
	Location string
	Preview  string
}

type cachedFileSymbols struct {
	modNano int64
	size    int64
	symbols []DocumentSymbol
}

var (
	wsSymCacheMu sync.RWMutex
	wsSymCache   = map[string]cachedFileSymbols{}
)

const (
	maxCachedSymbolFiles     = 1200
	maxSymbolScanFileBytes   = 512 * 1024 // 512 KiB
	maxWorkspaceSymbolFiles  = 900
	maxCompletionScanBytes   = 256 * 1024
)

func getCachedFileSymbols(absPath string) ([]DocumentSymbol, bool) {
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxSymbolScanFileBytes {
		return nil, false
	}
	key := PathKey(absPath)
	modNano := info.ModTime().UnixNano()
	size := info.Size()

	wsSymCacheMu.RLock()
	entry, ok := wsSymCache[key]
	wsSymCacheMu.RUnlock()
	if ok && entry.modNano == modNano && entry.size == size {
		return entry.symbols, true
	}

	res, rerr := ReadEditableTextFileWithEncoding(absPath, maxSymbolScanFileBytes, "")
	if rerr != nil || res.IsBinary || res.TooLarge {
		return nil, false
	}
	syms := ExtractDocumentSymbols(filepath.Base(absPath), res.Content)

	wsSymCacheMu.Lock()
	if len(wsSymCache) >= maxCachedSymbolFiles {
		// 简单清空一半缓存避免无限增长
		n := 0
		for k := range wsSymCache {
			delete(wsSymCache, k)
			n++
			if n >= maxCachedSymbolFiles/2 {
				break
			}
		}
	}
	wsSymCache[key] = cachedFileSymbols{modNano: modNano, size: size, symbols: syms}
	wsSymCacheMu.Unlock()
	return syms, true
}

func isSymbolSearchableFile(fileName string) bool {
	ext := strings.ToLower(filepath.Ext(fileName))
	if contentSearchSkipExts[ext] {
		return false
	}
	switch ext {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".py", ".rs",
		".c", ".cc", ".cpp", ".h", ".hpp", ".java", ".cs", ".kt", ".swift", ".rb",
		".php", ".sh", ".bash", ".zsh", ".ps1", ".groovy", ".gradle", ".md", ".markdown",
		".json", ".jsonc", ".yaml", ".yml", ".toml", ".css", ".scss", ".less":
		return true
	}
	base := strings.ToLower(fileName)
	return base == "jenkinsfile" || base == "makefile" || base == "dockerfile"
}

// CollectWorkspaceSymbols 在已缓存工作区文件集中并发检索跨文件符号（Ctrl+T / Ctrl+P #）。
func CollectWorkspaceSymbols(ctx context.Context, files []FileSearchHit, query string, maxResults int) []WorkspaceSymbolHit {
	if maxResults <= 0 {
		maxResults = 80
	}
	q := strings.TrimSpace(query)
	candidates := make([]FileSearchHit, 0, min(len(files), maxWorkspaceSymbolFiles))
	for _, f := range files {
		if !isSymbolSearchableFile(f.FileName) {
			continue
		}
		candidates = append(candidates, f)
		if len(candidates) >= maxWorkspaceSymbolFiles {
			break
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	workers := min(max(2, runtime.NumCPU()), 6)
	jobs := make(chan FileSearchHit, len(candidates))
	for _, f := range candidates {
		jobs <- f
	}
	close(jobs)

	var (
		mu   sync.Mutex
		hits []WorkspaceSymbolHit
		wg   sync.WaitGroup
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]WorkspaceSymbolHit, 0, 16)
			for f := range jobs {
				if ctx != nil && ctx.Err() != nil {
					return
				}
				syms, ok := getCachedFileSymbols(f.AbsPath)
				if !ok || len(syms) == 0 {
					continue
				}
				for _, sym := range syms {
					score := 10
					if q != "" {
						res, matched := fuzzy.Match(q, sym.Name)
						if !matched {
							continue
						}
						score = res.Score
						if strings.EqualFold(sym.Name, q) {
							score += 120
						} else if strings.HasPrefix(strings.ToLower(sym.Name), strings.ToLower(q)) {
							score += 40
						}
					}
					local = append(local, WorkspaceSymbolHit{
						FolderID:   f.FolderID,
						FolderName: f.FolderName,
						AbsPath:    f.AbsPath,
						RelPath:    f.RelPath,
						FileName:   f.FileName,
						Symbol:     sym,
						Score:      score,
					})
				}
			}
			if len(local) > 0 {
				mu.Lock()
				hits = append(hits, local...)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if len(hits[i].Symbol.Name) != len(hits[j].Symbol.Name) {
			return len(hits[i].Symbol.Name) < len(hits[j].Symbol.Name)
		}
		if hits[i].RelPath != hits[j].RelPath {
			return hits[i].RelPath < hits[j].RelPath
		}
		return hits[i].Symbol.Line < hits[j].Symbol.Line
	})
	if len(hits) > maxResults {
		hits = hits[:maxResults]
	}
	return hits
}

func isIdentRune(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// ExtractWordAtOffset 提取给定 UTF-8 字节偏移处的完整标识符及其起止字节偏移。
func ExtractWordAtOffset(content string, offset int) (word string, start, end int) {
	if len(content) == 0 {
		return "", 0, 0
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(content) {
		offset = len(content)
	}
	// 若光标紧贴单词末尾，允许向左回退一格拾取该单词
	probe := offset
	if probe == len(content) && probe > 0 {
		_, sz := utf8.DecodeLastRuneInString(content[:probe])
		probe -= sz
	} else if probe > 0 {
		r, _ := utf8.DecodeRuneInString(content[probe:])
		if !isIdentRune(r) {
			prevR, sz := utf8.DecodeLastRuneInString(content[:probe])
			if isIdentRune(prevR) {
				probe -= sz
			}
		}
	}
	r, sz := utf8.DecodeRuneInString(content[probe:])
	if sz == 0 || !isIdentRune(r) {
		return "", offset, offset
	}
	start = probe
	for start > 0 {
		pr, psz := utf8.DecodeLastRuneInString(content[:start])
		if psz == 0 || !isIdentRune(pr) {
			break
		}
		start -= psz
	}
	end = probe + sz
	for end < len(content) {
		nr, nsz := utf8.DecodeRuneInString(content[end:])
		if nsz == 0 || !isIdentRune(nr) {
			break
		}
		end += nsz
	}
	return content[start:end], start, end
}

func lineTextAt1Based(content string, line1 int) string {
	if line1 <= 0 || content == "" {
		return ""
	}
	cur := 1
	start := 0
	for i := 0; i < len(content); i++ {
		if cur == line1 {
			end := strings.IndexByte(content[start:], '\n')
			if end < 0 {
				return strings.TrimSpace(strings.TrimRight(content[start:], "\r"))
			}
			return strings.TrimSpace(strings.TrimRight(content[start:start+end], "\r"))
		}
		if content[i] == '\n' {
			cur++
			start = i + 1
		}
	}
	if cur == line1 && start < len(content) {
		return strings.TrimSpace(strings.TrimRight(content[start:], "\r"))
	}
	return ""
}

// ResolveDefinitionCandidates 为指定标识符解析纯 Go 跳转定义候选（当前文件 -> 同目录 -> 全工作区）。
func ResolveDefinitionCandidates(ctx context.Context, currentPath, currentContent, word string, workspaceFiles []FileSearchHit, maxResults int) []DefinitionCandidate {
	w := strings.TrimSpace(word)
	if w == "" {
		return nil
	}
	if maxResults <= 0 {
		maxResults = 24
	}
	curClean := filepath.Clean(strings.TrimSpace(currentPath))
	curDir := filepath.Dir(curClean)
	curExt := strings.ToLower(filepath.Ext(curClean))
	curKey := PathKey(curClean)

	type scoredCand struct {
		cand  DefinitionCandidate
		score int
	}
	var results []scoredCand
	seen := map[string]bool{}
	addCand := func(c DefinitionCandidate, score int) {
		k := PathKey(c.AbsPath) + ":" + string(rune(c.Line)) + ":" + c.Name
		if seen[k] {
			return
		}
		seen[k] = true
		results = append(results, scoredCand{cand: c, score: score})
	}

	// 1. 当前文件符号优先
	if currentContent != "" {
		curName := filepath.Base(curClean)
		for _, sym := range ExtractDocumentSymbols(curName, currentContent) {
			if sym.Name == w || strings.HasSuffix(sym.Name, "."+w) {
				sc := 1000
				if sym.Name != w {
					sc = 880
				}
				addCand(DefinitionCandidate{
					AbsPath:     curClean,
					RelPath:     curName,
					FileName:    curName,
					Line:        sym.Line,
					Col:         1,
					Kind:        sym.Kind,
					Name:        sym.Name,
					Detail:      sym.Detail,
					PreviewLine: lineTextAt1Based(currentContent, sym.Line),
					SameFile:    true,
				}, sc)
			}
		}
	}

	// 2. 工作区文件符号（同目录 / 同后缀优先加权）
	if len(workspaceFiles) > 0 {
		candidates := make([]FileSearchHit, 0, min(len(workspaceFiles), maxWorkspaceSymbolFiles))
		for _, f := range workspaceFiles {
			if PathKey(f.AbsPath) == curKey || !isSymbolSearchableFile(f.FileName) {
				continue
			}
			candidates = append(candidates, f)
			if len(candidates) >= maxWorkspaceSymbolFiles {
				break
			}
		}
		// 同目录文件优先排前
		sort.SliceStable(candidates, func(i, j int) bool {
			iSameDir := PathKey(filepath.Dir(candidates[i].AbsPath)) == PathKey(curDir)
			jSameDir := PathKey(filepath.Dir(candidates[j].AbsPath)) == PathKey(curDir)
			if iSameDir != jSameDir {
				return iSameDir
			}
			iSameExt := strings.EqualFold(filepath.Ext(candidates[i].FileName), curExt)
			jSameExt := strings.EqualFold(filepath.Ext(candidates[j].FileName), curExt)
			return iSameExt && !jSameExt
		})

		workers := min(max(2, runtime.NumCPU()), 6)
		jobs := make(chan FileSearchHit, len(candidates))
		for _, f := range candidates {
			jobs <- f
		}
		close(jobs)

		var (
			mu sync.Mutex
			wg sync.WaitGroup
		)
		for wi := 0; wi < workers; wi++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for f := range jobs {
					if ctx != nil && ctx.Err() != nil {
						return
					}
					syms, ok := getCachedFileSymbols(f.AbsPath)
					if !ok {
						continue
					}
					for _, sym := range syms {
						if sym.Name != w && !strings.HasSuffix(sym.Name, "."+w) {
							continue
						}
						sc := 500
						if sym.Name == w {
							sc += 120
						}
						if PathKey(filepath.Dir(f.AbsPath)) == PathKey(curDir) {
							sc += 220
						}
						if curExt != "" && strings.EqualFold(filepath.Ext(f.FileName), curExt) {
							sc += 100
						}
						mu.Lock()
						addCand(DefinitionCandidate{
							AbsPath:  f.AbsPath,
							RelPath:  f.RelPath,
							FileName: f.FileName,
							Line:     sym.Line,
							Col:      1,
							Kind:     sym.Kind,
							Name:     sym.Name,
							Detail:   sym.Detail,
						}, sc)
						mu.Unlock()
					}
				}
			}()
		}
		wg.Wait()
	}

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].score != results[j].score {
			return results[i].score > results[j].score
		}
		if results[i].cand.RelPath != results[j].cand.RelPath {
			return results[i].cand.RelPath < results[j].cand.RelPath
		}
		return results[i].cand.Line < results[j].cand.Line
	})

	out := make([]DefinitionCandidate, 0, min(len(results), maxResults))
	for i := 0; i < len(results) && i < maxResults; i++ {
		out = append(out, results[i].cand)
	}
	return out
}

// BuildHoverInfo 基于光标处单词与候选定义构建简洁悬停卡片内容。
func BuildHoverInfo(currentPath, currentContent string, offset int, defs []DefinitionCandidate) (HoverInfo, bool) {
	word, start, end := ExtractWordAtOffset(currentContent, offset)
	if word == "" || len(defs) == 0 {
		return HoverInfo{}, false
	}
	top := defs[0]
	preview := top.PreviewLine
	if preview == "" && !top.SameFile {
		if res, err := ReadEditableTextFileWithEncoding(top.AbsPath, maxSymbolScanFileBytes, ""); err == nil && !res.IsBinary && !res.TooLarge {
			preview = lineTextAt1Based(res.Content, top.Line)
		}
	}
	loc := top.RelPath
	if loc == "" {
		loc = top.FileName
	}
	return HoverInfo{
		Start:    start,
		End:      end,
		Word:     word,
		Title:    string(top.Kind) + " " + top.Name,
		Detail:   top.Detail,
		Location: loc,
		Preview:  preview,
	}, true
}

var langKeywordsByExt = map[string][]string{
	".go": {
		"break", "case", "chan", "const", "continue", "default", "defer", "else", "error",
		"fallthrough", "false", "for", "func", "go", "if", "import", "interface", "make",
		"map", "new", "nil", "package", "range", "return", "select", "string", "struct",
		"switch", "true", "type", "var", "append", "len", "cap", "delete", "context", "fmt",
	},
	".ts": {
		"async", "await", "boolean", "break", "case", "catch", "class", "const", "continue",
		"default", "else", "enum", "export", "extends", "false", "finally", "for", "from",
		"function", "if", "implements", "import", "interface", "let", "new", "null", "number",
		"private", "protected", "public", "readonly", "return", "static", "string", "switch",
		"this", "throw", "true", "try", "type", "typeof", "undefined", "void", "while",
	},
	".js": {
		"async", "await", "break", "case", "catch", "class", "const", "continue", "default",
		"else", "export", "extends", "false", "finally", "for", "from", "function", "if",
		"import", "let", "new", "null", "return", "static", "switch", "this", "throw",
		"true", "try", "typeof", "undefined", "var", "while",
	},
	".py": {
		"False", "None", "True", "and", "as", "assert", "async", "await", "break", "class",
		"continue", "def", "del", "elif", "else", "except", "finally", "for", "from", "global",
		"if", "import", "in", "is", "lambda", "not", "or", "pass", "raise", "return", "self",
		"try", "while", "with", "yield",
	},
	".rs": {
		"as", "async", "await", "break", "const", "continue", "crate", "else", "enum", "extern",
		"false", "fn", "for", "if", "impl", "in", "let", "loop", "match", "mod", "move", "mut",
		"pub", "ref", "return", "self", "Self", "static", "struct", "super", "trait", "true",
		"type", "unsafe", "use", "where", "while", "Option", "Result", "String", "Vec",
	},
}

func completionKindFromSymbol(k SymbolKind) string {
	switch k {
	case SymbolFunction:
		return "func"
	case SymbolMethod:
		return "method"
	case SymbolStruct, SymbolClass, SymbolInterface, SymbolType:
		return "type"
	case SymbolConst:
		return "const"
	default:
		return "text"
	}
}

// CollectEditorCompletions 聚合当前文档符号、语言关键字与同文件高频标识符，供编辑器原生自动补全浮层即时消费。
func CollectEditorCompletions(filename, content string, offset int, prefix string, openSymbols []DocumentSymbol, maxItems int) []CompletionCandidate {
	if maxItems <= 0 {
		maxItems = 60
	}
	pref := strings.TrimSpace(prefix)
	prefLow := strings.ToLower(pref)
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == ".tsx" {
		ext = ".ts"
	} else if ext == ".jsx" || ext == ".mjs" || ext == ".cjs" {
		ext = ".js"
	}

	seen := make(map[string]int, 128)
	out := make([]CompletionCandidate, 0, 64)
	add := func(label, detail, kind string, baseScore int) {
		if len(label) < 2 || label == pref {
			return
		}
		if prefLow != "" {
			if _, ok := fuzzy.Match(pref, label); !ok {
				return
			}
		}
		score := baseScore
		if prefLow != "" {
			if res, ok := fuzzy.Match(pref, label); ok {
				score += res.Score
			}
			if strings.HasPrefix(strings.ToLower(label), prefLow) {
				score += 45
			}
		}
		if idx, exists := seen[label]; exists {
			if score > out[idx].Score {
				out[idx].Score = score
				if out[idx].Detail == "" && detail != "" {
					out[idx].Detail = detail
				}
				if out[idx].Kind == "text" && kind != "text" {
					out[idx].Kind = kind
				}
			}
			return
		}
		seen[label] = len(out)
		out = append(out, CompletionCandidate{
			Label:  label,
			Detail: detail,
			Kind:   kind,
			Score:  score,
		})
	}

	// 1. 当前文档符号（最高优先级）
	for _, sym := range openSymbols {
		add(sym.Name, sym.Detail, completionKindFromSymbol(sym.Kind), 120)
	}

	// 2. 当前语言关键字
	for _, kw := range langKeywordsByExt[ext] {
		add(kw, "", "keyword", 90)
	}

	// 3. 当前缓冲内所有标识符（跳过当前正在输入的单词位置，限制扫描范围保障 <1ms）
	scanStr := content
	if len(scanStr) > maxCompletionScanBytes {
		half := maxCompletionScanBytes / 2
		s0 := max(0, offset-half)
		s1 := min(len(content), s0+maxCompletionScanBytes)
		scanStr = content[s0:s1]
	}
	wordStart := -1
	for i := 0; i <= len(scanStr); i++ {
		var isWord bool
		if i < len(scanStr) {
			b := scanStr[i]
			if b < 0x80 {
				isWord = (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '$'
			}
		}
		if isWord {
			if wordStart < 0 {
				wordStart = i
			}
		} else if wordStart >= 0 {
			w := scanStr[wordStart:i]
			wordStart = -1
			if len(w) >= 2 && len(w) <= 64 && !(w[0] >= '0' && w[0] <= '9') {
				add(w, "", "text", 60)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if len(out[i].Label) != len(out[j].Label) {
			return len(out[i].Label) < len(out[j].Label)
		}
		return out[i].Label < out[j].Label
	})
	if len(out) > maxItems {
		out = out[:maxItems]
	}
	return out
}

// FilterQuickOpenWithRecent 融合最近打开文件（MRU 置顶）与工作区缓存索引，实现 VS Code 级 Ctrl+P 排序。
func FilterQuickOpenWithRecent(index []FileSearchHit, recentPaths []string, folders []WorkspaceFolder, query string, maxResults int) []FileSearchHit {
	if maxResults <= 0 {
		maxResults = 45
	}
	q := strings.TrimSpace(query)
	recentRank := make(map[string]int, len(recentPaths))
	for i, rp := range recentPaths {
		k := PathKey(rp)
		if k != "" {
			if _, ok := recentRank[k]; !ok {
				recentRank[k] = i
			}
		}
	}

	// 将不在工作区索引中的外部最近文件也合并进候选池（如拖入打开的独立文件）
	inIndex := make(map[string]bool, len(index))
	for _, it := range index {
		inIndex[PathKey(it.AbsPath)] = true
	}
	combined := make([]FileSearchHit, 0, len(index)+len(recentPaths))
	for _, rp := range recentPaths {
		if hid, remPath, ok := ParseRemoteSSHURI(rp); ok {
			cleanURI := BuildRemoteSSHURI(hid, remPath)
			k := PathKey(cleanURI)
			if inIndex[k] {
				continue
			}
			base := RemoteSSHBaseName(cleanURI)
			folderID, folderName, relPath := "", hid, remPath
			for _, f := range folders {
				if IsRemotePathWithinRoot(cleanURI, f.Path) {
					folderID = f.ID
					folderName = f.Name
					if _, rootRem, okR := ParseRemoteSSHURI(f.Path); okR {
						rel := strings.TrimPrefix(strings.TrimPrefix(remPath, rootRem), "/")
						if rel != "" {
							relPath = rel
						}
					}
					break
				}
			}
			inIndex[k] = true
			combined = append(combined, FileSearchHit{
				FolderID:   folderID,
				FolderName: folderName,
				RelPath:    relPath,
				AbsPath:    cleanURI,
				FileName:   base,
			})
			continue
		}
		clean := filepath.Clean(strings.TrimSpace(rp))
		if clean == "" || clean == "." {
			continue
		}
		k := PathKey(clean)
		if inIndex[k] {
			continue
		}
		folderID, folderName, relPath := "", filepath.Base(filepath.Dir(clean)), filepath.Base(clean)
		for _, f := range folders {
			if IsRemoteSSHURI(f.Path) {
				continue
			}
			if rel, err := filepath.Rel(f.Path, clean); err == nil && !strings.HasPrefix(rel, "..") {
				folderID = f.ID
				folderName = f.Name
				relPath = filepath.ToSlash(rel)
				break
			}
		}
		inIndex[k] = true
		combined = append(combined, FileSearchHit{
			FolderID:   folderID,
			FolderName: folderName,
			RelPath:    relPath,
			AbsPath:    clean,
			FileName:   filepath.Base(clean),
		})
	}
	combined = append(combined, index...)

	if q == "" {
		// 空查询：严格将 MRU 最近打开文件置顶，再补全其余工作区文件
		out := make([]FileSearchHit, 0, min(len(combined), maxResults))
		byKey := make(map[string]FileSearchHit, len(combined))
		for _, it := range combined {
			byKey[PathKey(it.AbsPath)] = it
		}
		added := make(map[string]bool, maxResults)
		for _, rp := range recentPaths {
			k := PathKey(rp)
			if it, ok := byKey[k]; ok && !added[k] {
				it.Score = 1000 - len(out)
				out = append(out, it)
				added[k] = true
				if len(out) >= maxResults {
					return out
				}
			}
		}
		for _, it := range combined {
			k := PathKey(it.AbsPath)
			if added[k] {
				continue
			}
			it.Score = 10
			out = append(out, it)
			added[k] = true
			if len(out) >= maxResults {
				break
			}
		}
		return out
	}

	hits := FilterCachedWorkspaceFiles(combined, q, maxResults*2)
	for i := range hits {
		if rk, ok := recentRank[PathKey(hits[i].AbsPath)]; ok {
			hits[i].Score += max(5, 40-rk*2)
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		return betterFileSearchHit(hits[i], hits[j])
	})
	if len(hits) > maxResults {
		hits = hits[:maxResults]
	}
	return hits
}
