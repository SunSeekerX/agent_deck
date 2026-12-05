package codews

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	DefaultContentSearchMaxResults   = 300
	DefaultContentSearchMaxFileBytes = 2 * 1024 * 1024 // 2 MiB
	contentSearchPreviewMaxRunes     = 220
)

// ContentSearchOptions 描述工作区全文内容检索（Ctrl+Shift+F）的查询选项
type ContentSearchOptions struct {
	Query         string
	UseRegex      bool
	CaseSensitive bool
	ExtFilter     string // 逗号/分号/空格分隔的文件后缀列表，如 ".go,.ts,.vue"
	MaxResults    int    // 默认 300
	MaxFileBytes  int64  // 默认 2MB
}

// ContentSearchHit 描述工作区全文内容检索的单条命中记录（1-based 行列号）
type ContentSearchHit struct {
	FolderID   string
	FolderName string
	AbsPath    string
	RelPath    string
	Line       int // 1-based
	Col        int // 1-based (字节列偏移+1，与编辑器 Pos 对齐)
	LineText   string
}

// ContentSearchResult 描述工作区全文内容检索的汇总结果
type ContentSearchResult struct {
	Hits         []ContentSearchHit
	FilesScanned int
	Truncated    bool
	ElapsedMs    int64
}

var contentSearchSkipExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".ico": true, ".bmp": true, ".tiff": true, ".tif": true, ".psd": true,
	".pdf": true, ".zip": true, ".gz": true, ".tgz": true, ".tar": true,
	".bz2": true, ".xz": true, ".7z": true, ".rar": true, ".zst": true,
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".pdb": true,
	".lib": true, ".a": true, ".o": true, ".obj": true, ".wasm": true,
	".class": true, ".jar": true, ".war": true, ".pyc": true, ".pyo": true,
	".ttf": true, ".otf": true, ".woff": true, ".woff2": true, ".eot": true,
	".mp3": true, ".mp4": true, ".wav": true, ".flac": true, ".avi": true,
	".mov": true, ".mkv": true, ".webm": true, ".ogg": true,
	".sqlite": true, ".sqlite3": true, ".db": true, ".db-wal": true, ".db-shm": true,
	".lockb": true, ".bin": true, ".dat": true, ".iso": true, ".dmg": true,
	".syso": true, ".msi": true, ".cab": true, ".parquet": true, ".sst": true,
}

type contentLineMatcher struct {
	query         string
	lowerASCII    string
	caseSensitive bool
	useASCIIFold  bool
	re            *regexp.Regexp
}

func compileContentLineMatcher(opts ContentSearchOptions) (*contentLineMatcher, error) {
	q := opts.Query
	if opts.UseRegex {
		expr := q
		if !opts.CaseSensitive {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, err
		}
		return &contentLineMatcher{
			query:         q,
			caseSensitive: opts.CaseSensitive,
			re:            re,
		}, nil
	}
	if opts.CaseSensitive {
		return &contentLineMatcher{
			query:         q,
			caseSensitive: true,
		}, nil
	}
	if isPureASCII(q) {
		return &contentLineMatcher{
			query:         q,
			lowerASCII:    strings.ToLower(q),
			caseSensitive: false,
			useASCIIFold:  true,
		}, nil
	}
	// 非 ASCII 大小写无关字面匹配走 QuoteMeta 正则，确保原字节列偏移精确无误
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(q))
	if err != nil {
		return nil, err
	}
	return &contentLineMatcher{
		query:         q,
		caseSensitive: false,
		re:            re,
	}, nil
}

func isPureASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// indexASCIIFold 在 s[from:] 中做大小写无关 ASCII 字节查找，返回相对 s 的起始字节偏移或 -1。
func indexASCIIFold(s, lowerNeedle string, from int) int {
	nLen := len(lowerNeedle)
	if nLen == 0 || from < 0 || from+nLen > len(s) {
		return -1
	}
	first := lowerNeedle[0]
	limit := len(s) - nLen
	for i := from; i <= limit; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

// findMatchesInLine 返回当前行内所有非重叠命中的 [startByte, endByte) 区间（跳过零宽死循环）。
func (m *contentLineMatcher) findMatchesInLine(line string, maxPerLine int) [][2]int {
	if line == "" || m == nil {
		return nil
	}
	if m.re != nil {
		raw := m.re.FindAllStringIndex(line, maxPerLine)
		if len(raw) == 0 {
			return nil
		}
		out := make([][2]int, 0, len(raw))
		for _, pair := range raw {
			if len(pair) == 2 {
				out = append(out, [2]int{pair[0], pair[1]})
			}
		}
		return out
	}

	var out [][2]int
	qLen := len(m.query)
	if qLen == 0 {
		return nil
	}
	pos := 0
	for pos <= len(line)-qLen {
		var idx int
		if m.caseSensitive {
			rel := strings.Index(line[pos:], m.query)
			if rel < 0 {
				break
			}
			idx = pos + rel
		} else {
			idx = indexASCIIFold(line, m.lowerASCII, pos)
			if idx < 0 {
				break
			}
		}
		out = append(out, [2]int{idx, idx + qLen})
		if maxPerLine > 0 && len(out) >= maxPerLine {
			break
		}
		pos = idx + qLen
	}
	return out
}

func parseContentSearchExtFilter(raw string) map[string]bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '|'
	})
	if len(parts) == 0 {
		return nil
	}
	out := make(map[string]bool, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		p = strings.TrimPrefix(p, "*")
		if p == "" {
			continue
		}
		if !strings.HasPrefix(p, ".") {
			p = "." + p
		}
		out[p] = true
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func trimContentSearchPreview(line string, matchStartByte int) string {
	line = strings.TrimRight(line, "\r")
	if utf8.RuneCountInString(line) <= contentSearchPreviewMaxRunes {
		return strings.TrimSpace(line)
	}
	if matchStartByte < 0 {
		matchStartByte = 0
	}
	if matchStartByte > len(line) {
		matchStartByte = len(line)
	}
	matchRune := utf8.RuneCountInString(line[:matchStartByte])
	runes := []rune(line)
	start := matchRune - 60
	if start < 0 {
		start = 0
	}
	end := start + contentSearchPreviewMaxRunes
	if end > len(runes) {
		end = len(runes)
		start = end - contentSearchPreviewMaxRunes
		if start < 0 {
			start = 0
		}
	}
	var b strings.Builder
	if start > 0 {
		b.WriteString("...")
	}
	b.WriteString(strings.TrimSpace(string(runes[start:end])))
	if end < len(runes) {
		b.WriteString("...")
	}
	return b.String()
}

type contentSearchJob struct {
	folderIdx  int
	folderID   string
	folderName string
	absPath    string
	relPath    string
}

type indexedContentHit struct {
	folderIdx int
	hit       ContentSearchHit
}

// SearchWorkspaceContent 多协程并发扫描多根工作区文件内容，跳过常见构建/依赖目录、二进制与超大文件。
func SearchWorkspaceContent(ctx context.Context, folders []WorkspaceFolder, opts ContentSearchOptions) (ContentSearchResult, error) {
	started := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Query == "" {
		return ContentSearchResult{ElapsedMs: time.Since(started).Milliseconds()}, nil
	}
	matcher, err := compileContentLineMatcher(opts)
	if err != nil {
		return ContentSearchResult{ElapsedMs: time.Since(started).Milliseconds()}, err
	}
	maxResults := opts.MaxResults
	if maxResults <= 0 {
		maxResults = DefaultContentSearchMaxResults
	}
	maxFileBytes := opts.MaxFileBytes
	if maxFileBytes <= 0 {
		maxFileBytes = DefaultContentSearchMaxFileBytes
	}
	extFilter := parseContentSearchExtFilter(opts.ExtFilter)

	searchCtx, cancelSearch := context.WithCancel(ctx)
	defer cancelSearch()

	workers := runtime.NumCPU()
	if workers < 4 {
		workers = 4
	}
	if workers > 12 {
		workers = 12
	}

	jobs := make(chan contentSearchJob, workers*8)
	var (
		mu           sync.Mutex
		hits         = make([]indexedContentHit, 0, min(maxResults, 64))
		hitCount     atomic.Int64
		filesScanned atomic.Int64
		truncated    atomic.Bool
	)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				if searchCtx.Err() != nil {
					return
				}
				if hitCount.Load() >= int64(maxResults) {
					truncated.Store(true)
					cancelSearch()
					return
				}
				data, rerr := os.ReadFile(job.absPath)
				if rerr != nil {
					continue
				}
				if int64(len(data)) > maxFileBytes {
					continue
				}
				sampleLen := len(data)
				if sampleLen > 8192 {
					sampleLen = 8192
				}
				if bytes.IndexByte(data[:sampleLen], 0) >= 0 {
					continue
				}
				filesScanned.Add(1)

				text := string(data)
				lineNum := 1
				var localHits []indexedContentHit
				for offset := 0; offset < len(text); {
					if searchCtx.Err() != nil {
						break
					}
					nl := strings.IndexByte(text[offset:], '\n')
					var line string
					var nextOffset int
					if nl < 0 {
						line = text[offset:]
						nextOffset = len(text) + 1
					} else {
						line = text[offset : offset+nl]
						nextOffset = offset + nl + 1
					}
					cleanLine := strings.TrimRight(line, "\r")
					if matches := matcher.findMatchesInLine(cleanLine, 16); len(matches) > 0 {
						for _, pair := range matches {
							localHits = append(localHits, indexedContentHit{
								folderIdx: job.folderIdx,
								hit: ContentSearchHit{
									FolderID:   job.folderID,
									FolderName: job.folderName,
									AbsPath:    job.absPath,
									RelPath:    job.relPath,
									Line:       lineNum,
									Col:        pair[0] + 1,
									LineText:   trimContentSearchPreview(cleanLine, pair[0]),
								},
							})
						}
					}
					offset = nextOffset
					lineNum++
				}

				if len(localHits) > 0 {
					mu.Lock()
					for _, lh := range localHits {
						if len(hits) >= maxResults {
							truncated.Store(true)
							cancelSearch()
							break
						}
						hits = append(hits, lh)
						hitCount.Store(int64(len(hits)))
					}
					mu.Unlock()
				}
			}
		}()
	}

	// 生产者遍历工作区目录并投递候选文本文件任务
	for idx, f := range folders {
		if searchCtx.Err() != nil {
			break
		}
		root := strings.TrimSpace(f.Path)
		if root == "" {
			continue
		}
		folderIdx := idx
		folder := f
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
			if searchCtx.Err() != nil {
				return fs.SkipAll
			}
			if werr != nil {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if p != root && searchSkipDirs[strings.ToLower(name)] {
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(name))
			if extFilter != nil {
				if !extFilter[ext] {
					return nil
				}
			} else if contentSearchSkipExts[ext] {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxFileBytes {
				return nil
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				rel = name
			}
			job := contentSearchJob{
				folderIdx:  folderIdx,
				folderID:   folder.ID,
				folderName: folder.Name,
				absPath:    p,
				relPath:    filepath.ToSlash(rel),
			}
			select {
			case jobs <- job:
			case <-searchCtx.Done():
				return fs.SkipAll
			}
			return nil
		})
	}
	close(jobs)
	wg.Wait()

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].folderIdx != hits[j].folderIdx {
			return hits[i].folderIdx < hits[j].folderIdx
		}
		if hits[i].hit.RelPath != hits[j].hit.RelPath {
			return hits[i].hit.RelPath < hits[j].hit.RelPath
		}
		if hits[i].hit.Line != hits[j].hit.Line {
			return hits[i].hit.Line < hits[j].hit.Line
		}
		return hits[i].hit.Col < hits[j].hit.Col
	})

	outHits := make([]ContentSearchHit, len(hits))
	for i := range hits {
		outHits[i] = hits[i].hit
	}
	return ContentSearchResult{
		Hits:         outHits,
		FilesScanned: int(filesScanned.Load()),
		Truncated:    truncated.Load(),
		ElapsedMs:    time.Since(started).Milliseconds(),
	}, ctx.Err()
}

// CollectWorkspaceFiles 遍历工作区文件列表构建内存索引（供 Ctrl+P QuickOpen 缓存复用来避免每次击键重扫磁盘）。
func CollectWorkspaceFiles(ctx context.Context, folders []WorkspaceFolder, maxPerFolder int) []FileSearchHit {
	if ctx == nil {
		ctx = context.Background()
	}
	if maxPerFolder <= 0 {
		maxPerFolder = 1500
	}
	out := make([]FileSearchHit, 0, 256)
	for _, f := range folders {
		if ctx.Err() != nil {
			break
		}
		root := strings.TrimSpace(f.Path)
		if root == "" {
			continue
		}
		visited := 0
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return fs.SkipAll
			}
			if err != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if p != root && searchSkipDirs[strings.ToLower(name)] {
					return filepath.SkipDir
				}
				return nil
			}
			visited++
			if visited > maxPerFolder {
				return fs.SkipAll
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				rel = name
			}
			out = append(out, FileSearchHit{
				FolderID:   f.ID,
				FolderName: f.Name,
				RelPath:    filepath.ToSlash(rel),
				AbsPath:    p,
				FileName:   name,
			})
			return nil
		})
	}
	return out
}

// FilterCachedWorkspaceFiles 在已缓存的工作区文件索引中做纯内存模糊打分与排序（零磁盘 I/O）。
func FilterCachedWorkspaceFiles(index []FileSearchHit, query string, maxResults int) []FileSearchHit {
	if maxResults <= 0 {
		maxResults = 45
	}
	q := strings.ToLower(strings.TrimSpace(query))
	hits := make([]FileSearchHit, 0, min(len(index), maxResults*2))
	for _, item := range index {
		score := 1
		if q != "" {
			nameLower := strings.ToLower(item.FileName)
			relLower := strings.ToLower(item.RelPath)
			score = matchFileScore(nameLower, relLower, q)
			if score <= 0 {
				score = fuzzySubsequenceScore(nameLower, q)
			}
			if score <= 0 {
				score = fuzzySubsequenceScore(relLower, q)
			}
			if score <= 0 {
				continue
			}
		}
		cp := item
		cp.Score = score
		hits = append(hits, cp)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if len(hits[i].RelPath) != len(hits[j].RelPath) {
			return len(hits[i].RelPath) < len(hits[j].RelPath)
		}
		return hits[i].RelPath < hits[j].RelPath
	})
	if len(hits) > maxResults {
		hits = hits[:maxResults]
	}
	return hits
}

// fuzzySubsequenceScore 按顺序子序列匹配目标文件名/路径（支持 "shandler" 命中 "server_handler.go"）。
func fuzzySubsequenceScore(target, query string) int {
	if query == "" || target == "" {
		return 0
	}
	qRunes := []rune(query)
	tRunes := []rune(target)
	qi := 0
	score := 0
	prevIdx := -2
	for ti, r := range tRunes {
		if r == qRunes[qi] {
			score += 8
			if ti == prevIdx+1 {
				score += 6 // 连续字符加分
			}
			if ti == 0 || tRunes[ti-1] == '_' || tRunes[ti-1] == '-' || tRunes[ti-1] == '/' || tRunes[ti-1] == '.' {
				score += 5 // 词边界加分
			}
			prevIdx = ti
			qi++
			if qi == len(qRunes) {
				return score
			}
		}
	}
	return 0
}
