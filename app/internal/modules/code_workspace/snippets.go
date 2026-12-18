package codews

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/fuzzy"
)

// CodeSnippet 描述单条可执行代码片段模板（兼容 VS Code .code-snippets 格式与 MyGo editor.ParseSnippet）。
type CodeSnippet struct {
	Prefix      string
	Name        string
	Description string
	Body        string   // 带 $1 / ${1:default} / $0 占位符
	Scopes      []string // 语言标识，空表示全局生效
	Source      string   // "builtin" | 文件名
}

type cachedSnippetFile struct {
	modNano  int64
	size     int64
	snippets []CodeSnippet
}

type cachedSnippetDir struct {
	scannedAt time.Time
	snippets  []CodeSnippet
}

const snippetDirCacheTTL = 5 * time.Second

var (
	snippetCacheMu    sync.RWMutex
	snippetCache      = map[string]cachedSnippetFile{}
	snippetDirCacheMu sync.RWMutex
	snippetDirCache   = map[string]cachedSnippetDir{}
)

// LanguageIDForFilename 将文件名映射为统一 Snippet / LSP 语言标识。
func LanguageIDForFilename(filename string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	base := strings.ToLower(filepath.Base(strings.TrimSpace(filename)))
	switch ext {
	case ".go":
		return "go"
	case ".ts", ".mts", ".cts":
		return "typescript"
	case ".tsx":
		return "typescriptreact"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".jsx":
		return "javascriptreact"
	case ".py", ".pyi":
		return "python"
	case ".rs":
		return "rust"
	case ".c", ".h":
		return "c"
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh":
		return "cpp"
	case ".html", ".htm":
		return "html"
	case ".css":
		return "css"
	case ".scss":
		return "scss"
	case ".less":
		return "less"
	case ".vue":
		return "vue"
	case ".json":
		return "json"
	case ".jsonc":
		return "jsonc"
	case ".yaml", ".yml":
		return "yaml"
	case ".toml":
		return "toml"
	case ".md", ".markdown", ".mdx":
		return "markdown"
	case ".sh", ".bash", ".zsh":
		return "shellscript"
	case ".ps1", ".psm1":
		return "powershell"
	case ".sql":
		return "sql"
	case ".lua":
		return "lua"
	}
	if base == "dockerfile" || strings.HasPrefix(base, "dockerfile.") {
		return "dockerfile"
	}
	return ""
}

var builtinSnippetsByLang = map[string][]CodeSnippet{
	"go": {
		{Prefix: "iferr", Name: "if err != nil", Description: "Error check return", Body: "if err != nil {\n\treturn ${1:err}\n}$0", Source: "builtin"},
		{Prefix: "func", Name: "function", Description: "Function declaration", Body: "func ${1:name}(${2:args}) ${3:error} {\n\t$0\n}", Source: "builtin"},
		{Prefix: "meth", Name: "method", Description: "Receiver method", Body: "func (${1:r} *${2:Type}) ${3:Name}(${4:args}) ${5:error} {\n\t$0\n}", Source: "builtin"},
		{Prefix: "forr", Name: "for range", Description: "For range loop", Body: "for ${1:i}, ${2:v} := range ${3:items} {\n\t$0\n}", Source: "builtin"},
		{Prefix: "fori", Name: "for index", Description: "Classic indexed loop", Body: "for ${1:i} := 0; ${1:i} < ${2:n}; ${1:i}++ {\n\t$0\n}", Source: "builtin"},
		{Prefix: "struct", Name: "type struct", Description: "Struct type definition", Body: "type ${1:Name} struct {\n\t${2:Field} ${3:string}\n}$0", Source: "builtin"},
		{Prefix: "iface", Name: "type interface", Description: "Interface definition", Body: "type ${1:Name} interface {\n\t${2:Method}() ${3:error}\n}$0", Source: "builtin"},
		{Prefix: "test", Name: "TestFunc", Description: "Unit test function", Body: "func Test${1:Feature}(t *testing.T) {\n\t$0\n}", Source: "builtin"},
		{Prefix: "bench", Name: "BenchmarkFunc", Description: "Benchmark function", Body: "func Benchmark${1:Feature}(b *testing.B) {\n\tfor b.Loop() {\n\t\t$0\n\t}\n}", Source: "builtin"},
		{Prefix: "defer", Name: "defer func", Description: "Deferred anonymous closure", Body: "defer func() {\n\t$0\n}()", Source: "builtin"},
		{Prefix: "gof", Name: "go func", Description: "Launch goroutine", Body: "go func() {\n\t$0\n}()", Source: "builtin"},
		{Prefix: "sw", Name: "switch", Description: "Switch statement", Body: "switch ${1:expr} {\ncase ${2:val}:\n\t$0\ndefault:\n\t\n}", Source: "builtin"},
	},
	"typescript": {
		{Prefix: "fn", Name: "function", Description: "Function declaration", Body: "function ${1:name}(${2:params}): ${3:void} {\n  $0\n}", Source: "builtin"},
		{Prefix: "afn", Name: "async arrow", Description: "Async arrow function", Body: "const ${1:name} = async (${2:params}): Promise<${3:void}> => {\n  $0\n};", Source: "builtin"},
		{Prefix: "imp", Name: "import", Description: "ES module import", Body: "import { ${2:name} } from '${1:module}';$0", Source: "builtin"},
		{Prefix: "clg", Name: "console.log", Description: "Log to console", Body: "console.log(${1:value});$0", Source: "builtin"},
		{Prefix: "iface", Name: "interface", Description: "TypeScript interface", Body: "export interface ${1:Name} {\n  ${2:key}: ${3:string};\n}$0", Source: "builtin"},
		{Prefix: "try", Name: "try/catch", Description: "Try-catch block", Body: "try {\n  $1\n} catch (${2:err}) {\n  $0\n}", Source: "builtin"},
		{Prefix: "useState", Name: "React useState", Description: "React state hook", Body: "const [${1:state}, set${2:State}] = useState<${3:string}>(${4:''});$0", Source: "builtin"},
		{Prefix: "useEffect", Name: "React useEffect", Description: "React effect hook", Body: "useEffect(() => {\n  $0\n}, [${1:deps}]);", Source: "builtin"},
	},
	"javascript": {
		{Prefix: "fn", Name: "function", Description: "Function declaration", Body: "function ${1:name}(${2:params}) {\n  $0\n}", Source: "builtin"},
		{Prefix: "afn", Name: "async arrow", Description: "Async arrow function", Body: "const ${1:name} = async (${2:params}) => {\n  $0\n};", Source: "builtin"},
		{Prefix: "imp", Name: "import", Description: "ES module import", Body: "import { ${2:name} } from '${1:module}';$0", Source: "builtin"},
		{Prefix: "clg", Name: "console.log", Description: "Log to console", Body: "console.log(${1:value});$0", Source: "builtin"},
		{Prefix: "try", Name: "try/catch", Description: "Try-catch block", Body: "try {\n  $1\n} catch (${2:err}) {\n  $0\n}", Source: "builtin"},
	},
	"python": {
		{Prefix: "def", Name: "def function", Description: "Python function", Body: "def ${1:name}(${2:args}) -> ${3:None}:\n    $0", Source: "builtin"},
		{Prefix: "adef", Name: "async def", Description: "Async Python function", Body: "async def ${1:name}(${2:args}) -> ${3:None}:\n    $0", Source: "builtin"},
		{Prefix: "cls", Name: "class", Description: "Python class", Body: "class ${1:Name}:\n    def __init__(self${2:, args}) -> None:\n        $0", Source: "builtin"},
		{Prefix: "ifmain", Name: "if __name__", Description: "Main entrypoint guard", Body: "if __name__ == \"__main__\":\n    ${1:main()}$0", Source: "builtin"},
		{Prefix: "with", Name: "with open", Description: "Context manager", Body: "with open(${1:path}, \"${2:r}\", encoding=\"utf-8\") as ${3:f}:\n    $0", Source: "builtin"},
		{Prefix: "try", Name: "try/except", Description: "Try-except block", Body: "try:\n    $1\nexcept ${2:Exception} as ${3:err}:\n    $0", Source: "builtin"},
	},
	"rust": {
		{Prefix: "fn", Name: "fn", Description: "Rust function", Body: "fn ${1:name}(${2:args}) -> ${3:()} {\n    $0\n}", Source: "builtin"},
		{Prefix: "struct", Name: "struct", Description: "Rust struct", Body: "#[derive(Debug, Clone)]\npub struct ${1:Name} {\n    pub ${2:field}: ${3:String},\n}$0", Source: "builtin"},
		{Prefix: "impl", Name: "impl", Description: "Impl block", Body: "impl ${1:Type} {\n    $0\n}", Source: "builtin"},
		{Prefix: "match", Name: "match", Description: "Match expression", Body: "match ${1:expr} {\n    ${2:pattern} => $0,\n    _ => todo!(),\n}", Source: "builtin"},
		{Prefix: "test", Name: "#[test]", Description: "Rust unit test", Body: "#[test]\nfn ${1:test_name}() {\n    $0\n}", Source: "builtin"},
	},
	"markdown": {
		{Prefix: "code", Name: "code block", Description: "Fenced code block", Body: "```${1:go}\n$0\n```", Source: "builtin"},
		{Prefix: "table", Name: "markdown table", Description: "2-column Markdown table", Body: "| ${1:Column A} | ${2:Column B} |\n| --- | --- |\n| ${3:Value 1} | ${4:Value 2} |$0", Source: "builtin"},
		{Prefix: "link", Name: "link", Description: "Markdown hyperlink", Body: "[${1:label}](${2:https://})$0", Source: "builtin"},
	},
}

func aliasLangForSnippets(lang string) string {
	switch lang {
	case "typescriptreact":
		return "typescript"
	case "javascriptreact":
		return "javascript"
	default:
		return lang
	}
}

// ParseVSCodeSnippetsJSON 解析标准 VS Code .code-snippets JSON/JSONC 文件。
func ParseVSCodeSnippetsJSON(raw []byte, sourceName string) ([]CodeSnippet, error) {
	masked := maskJSONCCommentsKeepOffsets(string(raw))
	var parsed map[string]struct {
		Prefix      any    `json:"prefix"`
		Body        any    `json:"body"`
		Description string `json:"description"`
		Scope       string `json:"scope"`
	}
	if err := json.Unmarshal([]byte(masked), &parsed); err != nil {
		return nil, err
	}
	var out []CodeSnippet
	for name, entry := range parsed {
		var prefixes []string
		switch p := entry.Prefix.(type) {
		case string:
			if strings.TrimSpace(p) != "" {
				prefixes = append(prefixes, strings.TrimSpace(p))
			}
		case []any:
			for _, it := range p {
				if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
					prefixes = append(prefixes, strings.TrimSpace(s))
				}
			}
		}
		var body string
		switch b := entry.Body.(type) {
		case string:
			body = b
		case []any:
			lines := make([]string, 0, len(b))
			for _, it := range b {
				if s, ok := it.(string); ok {
					lines = append(lines, s)
				}
			}
			body = strings.Join(lines, "\n")
		}
		if len(prefixes) == 0 || body == "" {
			continue
		}
		var scopes []string
		for _, sc := range strings.Split(entry.Scope, ",") {
			if t := strings.ToLower(strings.TrimSpace(sc)); t != "" {
				scopes = append(scopes, t)
			}
		}
		for _, pref := range prefixes {
			out = append(out, CodeSnippet{
				Prefix:      pref,
				Name:        name,
				Description: entry.Description,
				Body:        body,
				Scopes:      scopes,
				Source:      sourceName,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Prefix < out[j].Prefix })
	return out, nil
}

// WarmSnippetDirsCache refreshes snippet caches for extraDirs off the UI thread.
func WarmSnippetDirsCache(extraDirs []string) {
	for _, dir := range extraDirs {
		if strings.TrimSpace(dir) != "" {
			_ = refreshSnippetDirCache(dir)
		}
	}
}

// CollectMatchingSnippetsCached returns matching snippets using only cached directory snapshots (zero sync os.ReadDir/Stat).
// If a directory has not been scanned yet and asyncWarm is true, it schedules an asynchronous scan for subsequent completions.
func CollectMatchingSnippetsCached(filename, prefix string, extraDirs []string, limit int, allowSyncDisk bool) []CodeSnippet {
	if allowSyncDisk {
		return CollectMatchingSnippets(filename, prefix, extraDirs, limit)
	}
	if limit <= 0 {
		limit = 20
	}
	lang := LanguageIDForFilename(filename)
	pref := strings.ToLower(strings.TrimSpace(prefix))
	var pool []CodeSnippet
	if lang != "" {
		pool = append(pool, builtinSnippetsByLang[lang]...)
		if alias := aliasLangForSnippets(lang); alias != "" {
			pool = append(pool, builtinSnippetsByLang[alias]...)
		}
	}
	var staleDirs []string
	now := time.Now()
	for _, dir := range extraDirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		dk := PathKey(dir)
		snippetDirCacheMu.RLock()
		ent, ok := snippetDirCache[dk]
		snippetDirCacheMu.RUnlock()
		if ok {
			for _, s := range ent.snippets {
				if snippetMatchesLang(s, lang) {
					pool = append(pool, s)
				}
			}
			if now.Sub(ent.scannedAt) >= snippetDirCacheTTL {
				staleDirs = append(staleDirs, dir)
			}
		} else {
			staleDirs = append(staleDirs, dir)
		}
	}
	if len(staleDirs) > 0 {
		go WarmSnippetDirsCache(staleDirs)
	}
	return rankMatchingSnippets(pool, pref, limit)
}

func loadSnippetsFromDir(dir string) []CodeSnippet {
	dk := PathKey(dir)
	snippetDirCacheMu.RLock()
	ent, ok := snippetDirCache[dk]
	snippetDirCacheMu.RUnlock()
	if ok && time.Since(ent.scannedAt) < snippetDirCacheTTL {
		return ent.snippets
	}
	return refreshSnippetDirCache(dir)
}

func refreshSnippetDirCache(dir string) []CodeSnippet {
	dk := PathKey(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		snippetDirCacheMu.Lock()
		snippetDirCache[dk] = cachedSnippetDir{scannedAt: time.Now()}
		snippetDirCacheMu.Unlock()
		return nil
	}
	var out []CodeSnippet
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		low := strings.ToLower(name)
		if !strings.HasSuffix(low, ".code-snippets") && !strings.HasSuffix(low, ".json") {
			continue
		}
		full := filepath.Join(dir, name)
		info, serr := ent.Info()
		if serr != nil || info.Size() > 512*1024 {
			continue
		}
		key := PathKey(full)
		modNano := info.ModTime().UnixNano()
		size := info.Size()

		snippetCacheMu.RLock()
		cached, ok := snippetCache[key]
		snippetCacheMu.RUnlock()
		if ok && cached.modNano == modNano && cached.size == size {
			out = append(out, cached.snippets...)
			continue
		}
		raw, rerr := os.ReadFile(full)
		if rerr != nil {
			continue
		}
		parsed, perr := ParseVSCodeSnippetsJSON(raw, name)
		if perr != nil {
			continue
		}
		// 若文件名形如 go.json 则自动限定作用域为 go
		if strings.HasSuffix(low, ".json") && !strings.HasSuffix(low, ".code-snippets") {
			stem := strings.TrimSuffix(low, ".json")
			for i := range parsed {
				if len(parsed[i].Scopes) == 0 && stem != "global" {
					parsed[i].Scopes = []string{stem}
				}
			}
		}
		snippetCacheMu.Lock()
		snippetCache[key] = cachedSnippetFile{modNano: modNano, size: size, snippets: parsed}
		snippetCacheMu.Unlock()
		out = append(out, parsed...)
	}
	snippetDirCacheMu.Lock()
	snippetDirCache[dk] = cachedSnippetDir{scannedAt: time.Now(), snippets: out}
	snippetDirCacheMu.Unlock()
	return out
}

func snippetMatchesLang(sn CodeSnippet, lang string) bool {
	if len(sn.Scopes) == 0 {
		return true
	}
	alias := aliasLangForSnippets(lang)
	for _, sc := range sn.Scopes {
		if sc == lang || (alias != "" && sc == alias) {
			return true
		}
	}
	return false
}

// CollectMatchingSnippets 汇总内置与用户/项目目录 .code-snippets 中匹配当前语言和前缀的片段。
func CollectMatchingSnippets(filename, prefix string, extraDirs []string, maxItems int) []CodeSnippet {
	if maxItems <= 0 {
		maxItems = 20
	}
	lang := LanguageIDForFilename(filename)
	alias := aliasLangForSnippets(lang)
	pref := strings.TrimSpace(prefix)

	pool := make([]CodeSnippet, 0, 24)
	if list := builtinSnippetsByLang[lang]; len(list) > 0 {
		pool = append(pool, list...)
	} else if alias != "" && alias != lang {
		pool = append(pool, builtinSnippetsByLang[alias]...)
	}
	for _, d := range extraDirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		for _, sn := range loadSnippetsFromDir(d) {
			if snippetMatchesLang(sn, lang) {
				pool = append(pool, sn)
			}
		}
	}
	return rankMatchingSnippets(pool, pref, maxItems)
}

func rankMatchingSnippets(pool []CodeSnippet, pref string, maxItems int) []CodeSnippet {
	type scored struct {
		sn    CodeSnippet
		score int
	}
	seen := make(map[string]bool, len(pool))
	matches := make([]scored, 0, len(pool))
	for _, sn := range pool {
		if seen[sn.Prefix+"|"+sn.Name] {
			continue
		}
		sc := 10
		if pref != "" {
			res, ok := fuzzy.Match(pref, sn.Prefix)
			if !ok {
				continue
			}
			sc = res.Score
			if strings.EqualFold(sn.Prefix, pref) {
				sc += 120
			} else if strings.HasPrefix(strings.ToLower(sn.Prefix), strings.ToLower(pref)) {
				sc += 50
			}
		}
		seen[sn.Prefix+"|"+sn.Name] = true
		matches = append(matches, scored{sn: sn, score: sc})
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].sn.Prefix < matches[j].sn.Prefix
	})
	out := make([]CodeSnippet, 0, min(len(matches), maxItems))
	for i := 0; i < len(matches) && i < maxItems; i++ {
		out = append(out, matches[i].sn)
	}
	return out
}
