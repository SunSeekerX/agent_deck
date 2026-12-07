package codews

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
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
	contentSearchPoolInitCap         = 32 * 1024
	contentSearchPoolMaxKeepCap      = 256 * 1024
)

var contentSearchBufPool = sync.Pool{
	New: func() any {
		b := bytes.NewBuffer(make([]byte, 0, contentSearchPoolInitCap))
		return b
	},
}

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
	query           string
	queryBytes      []byte
	lowerASCII      string
	lowerASCIIBytes []byte
	caseSensitive   bool
	useASCIIFold    bool
	re              *regexp.Regexp
	reLiteralPrefix []byte
	reHasLineAnchor bool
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
		var litPrefix []byte
		if lp, _ := re.LiteralPrefix(); lp != "" {
			litPrefix = []byte(lp)
		}
		return &contentLineMatcher{
			query:           q,
			caseSensitive:   opts.CaseSensitive,
			re:              re,
			reLiteralPrefix: litPrefix,
			reHasLineAnchor: strings.ContainsAny(q, "^$"),
		}, nil
	}
	if opts.CaseSensitive {
		return &contentLineMatcher{
			query:         q,
			queryBytes:    []byte(q),
			caseSensitive: true,
		}, nil
	}
	if isPureASCII(q) {
		low := strings.ToLower(q)
		return &contentLineMatcher{
			query:           q,
			lowerASCII:      low,
			lowerASCIIBytes: []byte(low),
			caseSensitive:   false,
			useASCIIFold:    true,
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

func matchASCIIFoldTailBytes(hay, lowerTail []byte) bool {
	for j := 0; j < len(lowerTail); j++ {
		b := hay[j]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != lowerTail[j] {
			return false
		}
	}
	return true
}

func matchASCIIFoldTailString(hay, lowerTail string) bool {
	for j := 0; j < len(lowerTail); j++ {
		b := hay[j]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != lowerTail[j] {
			return false
		}
	}
	return true
}

// indexASCIIFoldBytes 使用单调双 bytes.IndexByte（AVX2 SIMD）在 data[from:] 中执行大小写无关 ASCII 查找。
func indexASCIIFoldBytes(data, lowerNeedle []byte, from int) int {
	nLen := len(lowerNeedle)
	if nLen == 0 || from < 0 || from+nLen > len(data) {
		return -1
	}
	firstLo := lowerNeedle[0]
	firstHi := firstLo
	if firstLo >= 'a' && firstLo <= 'z' {
		firstHi = firstLo - ('a' - 'A')
	}
	limit := len(data) - nLen + 1
	pos := from
	if firstLo == firstHi {
		for pos < limit {
			rel := bytes.IndexByte(data[pos:limit], firstLo)
			if rel < 0 {
				return -1
			}
			idx := pos + rel
			if matchASCIIFoldTailBytes(data[idx+1:idx+nLen], lowerNeedle[1:]) {
				return idx
			}
			pos = idx + 1
		}
		return -1
	}
	nextLo, nextHi := -2, -2
	for pos < limit {
		if nextLo == -2 || (nextLo >= 0 && nextLo < pos) {
			if rel := bytes.IndexByte(data[pos:limit], firstLo); rel >= 0 {
				nextLo = pos + rel
			} else {
				nextLo = -1
			}
		}
		if nextHi == -2 || (nextHi >= 0 && nextHi < pos) {
			if rel := bytes.IndexByte(data[pos:limit], firstHi); rel >= 0 {
				nextHi = pos + rel
			} else {
				nextHi = -1
			}
		}
		var idx int
		switch {
		case nextLo < 0 && nextHi < 0:
			return -1
		case nextLo < 0:
			idx = nextHi
		case nextHi < 0:
			idx = nextLo
		case nextLo < nextHi:
			idx = nextLo
		default:
			idx = nextHi
		}
		if matchASCIIFoldTailBytes(data[idx+1:idx+nLen], lowerNeedle[1:]) {
			return idx
		}
		pos = idx + 1
	}
	return -1
}

// indexASCIIFold 在 s[from:] 中做大小写无关 ASCII 字节查找，返回相对 s 的起始字节偏移或 -1。
func indexASCIIFold(s, lowerNeedle string, from int) int {
	nLen := len(lowerNeedle)
	if nLen == 0 || from < 0 || from+nLen > len(s) {
		return -1
	}
	firstLo := lowerNeedle[0]
	firstHi := firstLo
	if firstLo >= 'a' && firstLo <= 'z' {
		firstHi = firstLo - ('a' - 'A')
	}
	limit := len(s) - nLen + 1
	pos := from
	if firstLo == firstHi {
		for pos < limit {
			rel := strings.IndexByte(s[pos:limit], firstLo)
			if rel < 0 {
				return -1
			}
			idx := pos + rel
			if matchASCIIFoldTailString(s[idx+1:idx+nLen], lowerNeedle[1:]) {
				return idx
			}
			pos = idx + 1
		}
		return -1
	}
	nextLo, nextHi := -2, -2
	for pos < limit {
		if nextLo == -2 || (nextLo >= 0 && nextLo < pos) {
			if rel := strings.IndexByte(s[pos:limit], firstLo); rel >= 0 {
				nextLo = pos + rel
			} else {
				nextLo = -1
			}
		}
		if nextHi == -2 || (nextHi >= 0 && nextHi < pos) {
			if rel := strings.IndexByte(s[pos:limit], firstHi); rel >= 0 {
				nextHi = pos + rel
			} else {
				nextHi = -1
			}
		}
		var idx int
		switch {
		case nextLo < 0 && nextHi < 0:
			return -1
		case nextLo < 0:
			idx = nextHi
		case nextHi < 0:
			idx = nextLo
		case nextLo < nextHi:
			idx = nextLo
		default:
			idx = nextHi
		}
		if matchASCIIFoldTailString(s[idx+1:idx+nLen], lowerNeedle[1:]) {
			return idx
		}
		pos = idx + 1
	}
	return -1
}

// mightMatchBytes 在切行与 string(data) 拷贝前对整块文件缓冲做 SIMD 预筛，使 ~99.5% 无命中文件零拷贝快速跳过。
func (m *contentLineMatcher) mightMatchBytes(data []byte) bool {
	if m == nil || len(data) == 0 {
		return false
	}
	if m.re != nil {
		if len(m.reLiteralPrefix) > 0 && bytes.Index(data, m.reLiteralPrefix) < 0 {
			return false
		}
		if m.reHasLineAnchor {
			return true
		}
		return m.re.Match(data)
	}
	if m.caseSensitive {
		return bytes.Index(data, m.queryBytes) >= 0
	}
	if m.useASCIIFold {
		return indexASCIIFoldBytes(data, m.lowerASCIIBytes, 0) >= 0
	}
	return true
}

// findMatchesInLineBytes 在单行原始字节切片上返回所有非重叠命中的 [startByte, endByte) 区间，避免非命中行分配 string。
func (m *contentLineMatcher) findMatchesInLineBytes(line []byte, maxPerLine int) [][2]int {
	if len(line) == 0 || m == nil {
		return nil
	}
	if m.re != nil {
		raw := m.re.FindAllIndex(line, maxPerLine)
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
	if qLen == 0 || len(line) < qLen {
		return nil
	}
	pos := 0
	for pos <= len(line)-qLen {
		var idx int
		if m.caseSensitive {
			rel := bytes.Index(line[pos:], m.queryBytes)
			if rel < 0 {
				break
			}
			idx = pos + rel
		} else {
			idx = indexASCIIFoldBytes(line, m.lowerASCIIBytes, pos)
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

func joinWSLFolderChildPath(folderRoot, relSlash string) string {
	root := strings.TrimSpace(folderRoot)
	cleanRel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relSlash), `\`, "/"), "./")
	cleanRel = strings.TrimPrefix(cleanRel, "/")
	if cleanRel == "" {
		return root
	}
	if strings.HasPrefix(root, `\\`) || (len(root) >= 2 && root[1] == ':') {
		return strings.TrimRight(strings.ReplaceAll(root, "/", `\`), `\`) + `\` + strings.ReplaceAll(cleanRel, "/", `\`)
	}
	return strings.TrimRight(root, "/") + "/" + cleanRel
}

func pathHasSkippedDirSegment(relSlash string) bool {
	if relSlash == "" {
		return false
	}
	start := 0
	for {
		idx := strings.IndexByte(relSlash[start:], '/')
		if idx < 0 {
			// Last segment is the file name, not a directory.
			return false
		}
		seg := relSlash[start : start+idx]
		if seg != "" && searchSkipDirs[strings.ToLower(seg)] {
			return true
		}
		start += idx + 1
	}
}

func parseWSLContentSearchStream(
	r io.Reader,
	folderIdx int,
	folder WorkspaceFolder,
	matcher *contentLineMatcher,
	extFilter map[string]bool,
	maxResults int,
	cancelSub context.CancelFunc,
) (hits []indexedContentHit, filesScanned int, truncated bool, sawHeader bool) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	tool := ""
	seenFiles := make(map[string]struct{}, 32)
	for sc.Scan() {
		line := sc.Text()
		if !sawHeader && strings.HasPrefix(line, "__AD_TOOL__:") {
			tool = strings.TrimSpace(strings.TrimPrefix(line, "__AD_TOOL__:"))
			sawHeader = true
			continue
		}
		if line == "" {
			continue
		}
		c1 := strings.IndexByte(line, ':')
		if c1 <= 0 {
			continue
		}
		rawPath := line[:c1]
		rest1 := line[c1+1:]
		c2 := strings.IndexByte(rest1, ':')
		if c2 <= 0 {
			continue
		}
		lineNum, err := strconv.Atoi(rest1[:c2])
		if err != nil || lineNum <= 0 {
			continue
		}
		rel := strings.TrimPrefix(strings.ReplaceAll(rawPath, `\`, "/"), "./")
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" || pathHasSkippedDirSegment(rel) {
			continue
		}
		ext := strings.ToLower(path.Ext(rel))
		if extFilter != nil {
			if !extFilter[ext] {
				continue
			}
		} else if contentSearchSkipExts[ext] {
			continue
		}
		seenFiles[rel] = struct{}{}
		absPath := joinWSLFolderChildPath(folder.Path, rel)
		rest2 := rest1[c2+1:]

		if tool == "rg" {
			c3 := strings.IndexByte(rest2, ':')
			if c3 <= 0 {
				continue
			}
			colNum, cerr := strconv.Atoi(rest2[:c3])
			if cerr != nil || colNum <= 0 {
				continue
			}
			cleanLine := strings.TrimRight(rest2[c3+1:], "\r")
			if len(hits) >= maxResults {
				truncated = true
				if cancelSub != nil {
					cancelSub()
				}
				break
			}
			hits = append(hits, indexedContentHit{
				folderIdx: folderIdx,
				hit: ContentSearchHit{
					FolderID:   folder.ID,
					FolderName: folder.Name,
					AbsPath:    absPath,
					RelPath:    rel,
					Line:       lineNum,
					Col:        colNum,
					LineText:   trimContentSearchPreview(cleanLine, colNum-1),
				},
			})
			continue
		}

		cleanLine := strings.TrimRight(rest2, "\r")
		matches := matcher.findMatchesInLine(cleanLine, 16)
		if len(matches) == 0 {
			matches = [][2]int{{0, 0}}
		}
		for _, pair := range matches {
			if len(hits) >= maxResults {
				truncated = true
				if cancelSub != nil {
					cancelSub()
				}
				break
			}
			hits = append(hits, indexedContentHit{
				folderIdx: folderIdx,
				hit: ContentSearchHit{
					FolderID:   folder.ID,
					FolderName: folder.Name,
					AbsPath:    absPath,
					RelPath:    rel,
					Line:       lineNum,
					Col:        pair[0] + 1,
					LineText:   trimContentSearchPreview(cleanLine, pair[0]),
				},
			})
		}
		if truncated {
			break
		}
	}
	return hits, len(seenFiles), truncated, sawHeader
}

func parseWSLCollectedFilesStream(
	r io.Reader,
	folder WorkspaceFolder,
	maxPerFolder int,
	cancelSub context.CancelFunc,
) ([]FileSearchHit, bool) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	out := make([]FileSearchHit, 0, min(maxPerFolder, 256))
	hitCap := false
	for sc.Scan() {
		rel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(sc.Text()), `\`, "/"), "./")
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" || pathHasSkippedDirSegment(rel) {
			continue
		}
		if len(out) >= maxPerFolder {
			hitCap = true
			if cancelSub != nil {
				cancelSub()
			}
			break
		}
		out = append(out, FileSearchHit{
			FolderID:   folder.ID,
			FolderName: folder.Name,
			RelPath:    rel,
			AbsPath:    joinWSLFolderChildPath(folder.Path, rel),
			FileName:   path.Base(rel),
		})
	}
	return out, hitCap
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

func readFileIntoPooledBuf(filePath string, maxFileBytes int64, buf *bytes.Buffer) (data []byte, tooLarge bool, err error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	buf.Reset()
	if _, err := io.Copy(buf, io.LimitReader(f, maxFileBytes+1)); err != nil {
		return nil, false, err
	}
	if int64(buf.Len()) > maxFileBytes {
		return nil, true, nil
	}
	return buf.Bytes(), false, nil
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

	var (
		mu           sync.Mutex
		hits         = make([]indexedContentHit, 0, min(maxResults, 64))
		hitCount     atomic.Int64
		filesScanned atomic.Int64
		truncated    atomic.Bool

		jobs          chan contentSearchJob
		wg            sync.WaitGroup
		workersActive bool
	)

	ensureWorkers := func() {
		if workersActive {
			return
		}
		workersActive = true
		jobs = make(chan contentSearchJob, workers*8)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				buf := contentSearchBufPool.Get().(*bytes.Buffer)
				defer func() {
					buf.Reset()
					if buf.Cap() <= contentSearchPoolMaxKeepCap {
						contentSearchBufPool.Put(buf)
					}
				}()

				for job := range jobs {
					if searchCtx.Err() != nil {
						return
					}
					if hitCount.Load() >= int64(maxResults) {
						truncated.Store(true)
						cancelSearch()
						return
					}
					data, tooLarge, rerr := readFileIntoPooledBuf(job.absPath, maxFileBytes, buf)
					if rerr != nil || tooLarge || len(data) == 0 {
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

					// Whole-buffer SIMD pre-screen skips ~99.5% of non-matching files without line splitting or string allocation.
					if !matcher.mightMatchBytes(data) {
						continue
					}

					lineNum := 1
					var localHits []indexedContentHit
					for offset := 0; offset < len(data); {
						if searchCtx.Err() != nil {
							break
						}
						nl := bytes.IndexByte(data[offset:], '\n')
						var lineBytes []byte
						var nextOffset int
						if nl < 0 {
							lineBytes = data[offset:]
							nextOffset = len(data) + 1
						} else {
							lineBytes = data[offset : offset+nl]
							nextOffset = offset + nl + 1
						}
						for len(lineBytes) > 0 && lineBytes[len(lineBytes)-1] == '\r' {
							lineBytes = lineBytes[:len(lineBytes)-1]
						}
						if matches := matcher.findMatchesInLineBytes(lineBytes, 16); len(matches) > 0 {
							cleanLine := string(lineBytes)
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
	}

	// 生产者：WSL UNC 目录优先单进程原生 rg/git grep/grep 检索，其余本地目录并发 WalkDir 扫描
	for idx, f := range folders {
		if searchCtx.Err() != nil {
			break
		}
		root := strings.TrimSpace(f.Path)
		if root == "" {
			continue
		}
		remaining := maxResults - int(hitCount.Load())
		if remaining <= 0 {
			truncated.Store(true)
			cancelSearch()
			break
		}
		if wslHits, wslFiles, wslTrunc, handled := searchFolderContentWSL(searchCtx, idx, f, opts, matcher, extFilter, remaining, maxFileBytes); handled {
			filesScanned.Add(int64(wslFiles))
			if len(wslHits) > 0 {
				mu.Lock()
				for _, lh := range wslHits {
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
			if wslTrunc {
				truncated.Store(true)
				cancelSearch()
				break
			}
			continue
		}

		ensureWorkers()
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
	if workersActive {
		close(jobs)
		wg.Wait()
	}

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
		if wslHits, ok := collectWorkspaceFilesWSL(ctx, f, maxPerFolder); ok {
			out = append(out, wslHits...)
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

func equalsFoldASCII(s, lowerTarget string) bool {
	if len(s) != len(lowerTarget) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerTarget[i] {
			return false
		}
	}
	return true
}

func hasPrefixFoldASCII(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func matchFileScoreASCII(fileName, relPath, lowerQuery string, lowerTokens []string) int {
	if equalsFoldASCII(fileName, lowerQuery) {
		return 100
	}
	if hasPrefixFoldASCII(fileName, lowerQuery) {
		return 80
	}
	if indexASCIIFold(fileName, lowerQuery, 0) >= 0 {
		return 60
	}
	if indexASCIIFold(relPath, lowerQuery, 0) >= 0 {
		return 40
	}
	if len(lowerTokens) > 1 {
		for _, tok := range lowerTokens {
			if indexASCIIFold(relPath, tok, 0) < 0 {
				return 0
			}
		}
		return 35
	}
	return 0
}

func matchFileScorePrelowered(lowName, lowRel, lowQuery string, lowTokens []string) int {
	if lowName == lowQuery {
		return 100
	}
	if strings.HasPrefix(lowName, lowQuery) {
		return 80
	}
	if strings.Contains(lowName, lowQuery) {
		return 60
	}
	if strings.Contains(lowRel, lowQuery) {
		return 40
	}
	if len(lowTokens) > 1 {
		for _, tok := range lowTokens {
			if !strings.Contains(lowRel, tok) {
				return 0
			}
		}
		return 35
	}
	return 0
}

func betterFileSearchHit(a, b FileSearchHit) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	if len(a.RelPath) != len(b.RelPath) {
		return len(a.RelPath) < len(b.RelPath)
	}
	return a.RelPath < b.RelPath
}

func siftUpWorstFileHit(heap []FileSearchHit, idx int) {
	for idx > 0 {
		parent := (idx - 1) / 2
		// Min-heap by quality: worst element stays at root (heap[0]).
		if betterFileSearchHit(heap[parent], heap[idx]) {
			heap[parent], heap[idx] = heap[idx], heap[parent]
			idx = parent
			continue
		}
		break
	}
}

func siftDownWorstFileHit(heap []FileSearchHit, idx int) {
	n := len(heap)
	for {
		left := 2*idx + 1
		if left >= n {
			return
		}
		worst := left
		if right := left + 1; right < n && betterFileSearchHit(heap[worst], heap[right]) {
			worst = right
		}
		if betterFileSearchHit(heap[idx], heap[worst]) {
			heap[idx], heap[worst] = heap[worst], heap[idx]
			idx = worst
			continue
		}
		return
	}
}

// FilterCachedWorkspaceFiles 在已缓存的工作区文件索引中做纯内存模糊打分与有界 Top-K 排序（零磁盘 I/O）。
func FilterCachedWorkspaceFiles(index []FileSearchHit, query string, maxResults int) []FileSearchHit {
	if maxResults <= 0 {
		maxResults = 45
	}
	if len(index) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var (
		qASCII  bool
		qTokens []string
		qRunes  []rune
	)
	if q != "" {
		qASCII = isPureASCII(q)
		if strings.ContainsAny(q, " \t") {
			qTokens = strings.Fields(q)
		}
		if !qASCII {
			qRunes = []rune(q)
		}
	}

	heapCap := min(len(index), maxResults)
	hits := make([]FileSearchHit, 0, heapCap)
	for i := range index {
		item := index[i]
		score := 1
		if q != "" {
			if qASCII {
				score = matchFileScoreASCII(item.FileName, item.RelPath, q, qTokens)
				if score <= 0 {
					score = fuzzySubsequenceScoreASCII(item.FileName, q)
				}
				if score <= 0 {
					score = fuzzySubsequenceScoreASCII(item.RelPath, q)
				}
			} else {
				nameLower := strings.ToLower(item.FileName)
				relLower := strings.ToLower(item.RelPath)
				score = matchFileScorePrelowered(nameLower, relLower, q, qTokens)
				if score <= 0 {
					score = fuzzySubsequenceScoreRunes(nameLower, qRunes)
				}
				if score <= 0 {
					score = fuzzySubsequenceScoreRunes(relLower, qRunes)
				}
			}
			if score <= 0 {
				continue
			}
		}
		item.Score = score
		if len(hits) < maxResults {
			hits = append(hits, item)
			siftUpWorstFileHit(hits, len(hits)-1)
		} else if betterFileSearchHit(item, hits[0]) {
			hits[0] = item
			siftDownWorstFileHit(hits, 0)
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		return betterFileSearchHit(hits[i], hits[j])
	})
	return hits
}

// fuzzySubsequenceScoreASCII 零分配纯 ASCII 子序列打分；遇到非 ASCII 目标自动回退 rune 路径。
func fuzzySubsequenceScoreASCII(target, lowerQuery string) int {
	if lowerQuery == "" || target == "" || len(lowerQuery) > len(target) {
		return 0
	}
	qi := 0
	score := 0
	prevIdx := -2
	for ti := 0; ti < len(target); ti++ {
		c := target[ti]
		if c >= 0x80 {
			return fuzzySubsequenceScore(strings.ToLower(target), lowerQuery)
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c == lowerQuery[qi] {
			score += 8
			if ti == prevIdx+1 {
				score += 6 // 连续字符加分
			}
			if ti == 0 || target[ti-1] == '_' || target[ti-1] == '-' || target[ti-1] == '/' || target[ti-1] == '.' {
				score += 5 // 词边界加分
			}
			prevIdx = ti
			qi++
			if qi == len(lowerQuery) {
				return score
			}
		}
	}
	return 0
}

// fuzzySubsequenceScore 按顺序子序列匹配目标文件名/路径（支持 "shandler" 命中 "server_handler.go"）。
func fuzzySubsequenceScore(target, query string) int {
	if query == "" || target == "" {
		return 0
	}
	return fuzzySubsequenceScoreRunes(target, []rune(query))
}

func fuzzySubsequenceScoreRunes(target string, qRunes []rune) int {
	if len(qRunes) == 0 || target == "" {
		return 0
	}
	qi := 0
	score := 0
	prevIdx := -2
	var prevRune rune
	ti := 0
	for _, r := range target {
		if r == qRunes[qi] {
			score += 8
			if ti == prevIdx+1 {
				score += 6 // 连续字符加分
			}
			if ti == 0 || prevRune == '_' || prevRune == '-' || prevRune == '/' || prevRune == '.' {
				score += 5 // 词边界加分
			}
			prevIdx = ti
			qi++
			if qi == len(qRunes) {
				return score
			}
		}
		prevRune = r
		ti++
	}
	return 0
}
