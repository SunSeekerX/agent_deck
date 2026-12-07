package gitops

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	envscan "agent_deck/internal/core/env"
)

const (
	maxGitIgnoreFileBytes = 512 * 1024       // 512 KiB 防超大恶意忽略文件
	maxGitIndexFileBytes  = 64 * 1024 * 1024 // 64 MiB Git index 安全上限
	maxGitIndexEntries    = 2000000
)

// IgnoreRule 表示单条已解析的 .gitignore / .git/info/exclude 匹配规则。
type IgnoreRule struct {
	BaseDir            string   // 规则所在目录相对 repoRoot 的正斜杠路径（根目录为 ""）
	Pattern            string   // 去掉前导 !、前导/尾随 / 后的标准化匹配串
	Segments           []string // 按 / 拆分的路径段（仅 anchored 规则使用，已合并连续 **）
	Negated            bool     // 前导 ! 反选放行
	DirOnly            bool     // 尾随 / 仅匹配目录
	Anchored           bool     // 含内部或前导 /，锚定相对 BaseDir 匹配
	TrailingDoubleStar bool     // 规则形如 dir/**（末尾 ** 要求至少匹配 1 段内部子项，不匹配 dir 本身）
	FoldCase           bool     // Windows 路径大小写不敏感
}

// IgnoreMatcher 持有单个 Git 仓库（或带 .gitignore 的目录）的纯 Go 内存规则集与已跟踪索引快照。
// 支持 linked worktree 的 commondir/info/exclude、根目录与多级子目录 .gitignore、以及纯 Go .git/index 跟踪文件过滤，
// Match 热路径零子进程、零磁盘 I/O、多项式 O(P×S) 匹配、并发安全。
type IgnoreMatcher struct {
	repoRoot        string
	caseInsensitive bool
	indexPath       string
	indexHashLen    int
	indexRefreshMu  sync.Mutex
	indexModTime    time.Time
	indexSize       int64
	indexLoaded     bool

	mu           sync.RWMutex
	exclude      []IgnoreRule            // <commonDir>/info/exclude
	dirRules     map[string][]IgnoreRule // relDir ("" | "a" | "a/b") -> 该层 .gitignore 规则
	loadedDirs   map[string]bool         // 已尝试读取 .gitignore 的目录集合
	trackedFiles map[string]struct{}     // .git/index 中已跟踪文件路径（相对 repoRoot，已按 FoldCase 归一化）
	trackedDirs  map[string]struct{}     // 包含至少一个已跟踪文件的祖先目录集合
}

// NewIgnoreMatcher 为指定仓库根目录（或普通项目根目录）加载 info/exclude、根目录 .gitignore 与 .git/index 跟踪表。
// 建议在后台 goroutine 中调用；构造完成后 Match 均为纯内存只读操作。
func NewIgnoreMatcher(repoRoot string, caseInsensitive bool) *IgnoreMatcher {
	cleanRoot := filepath.Clean(strings.TrimSpace(repoRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return nil
	}
	m := &IgnoreMatcher{
		repoRoot:        cleanRoot,
		caseInsensitive: caseInsensitive,
		dirRules:        make(map[string][]IgnoreRule, 4),
		loadedDirs:      make(map[string]bool, 8),
	}
	gitDir, commonDir := resolveGitAdminAndCommonDirs(cleanRoot)
	if commonDir != "" {
		if raw, err := readFileCapped(filepath.Join(commonDir, "info", "exclude"), maxGitIgnoreFileBytes); err == nil && len(raw) > 0 {
			m.exclude = append(m.exclude, ParseIgnoreRules("", raw, caseInsensitive)...)
		}
	}
	if gitDir != "" {
		m.indexPath = filepath.Join(gitDir, "index")
		m.indexHashLen = detectGitIndexHashLen(commonDir)
		m.RefreshTrackedPaths()
	}
	m.LoadDirRules("")
	return m
}

// NewIgnoreMatcherFromRules 使用内存规则构造测试或离线匹配器（零磁盘 I/O）。
func NewIgnoreMatcherFromRules(caseInsensitive bool, rulesByDir map[string][]byte) *IgnoreMatcher {
	m := &IgnoreMatcher{
		caseInsensitive: caseInsensitive,
		dirRules:        make(map[string][]IgnoreRule, len(rulesByDir)),
		loadedDirs:      make(map[string]bool, len(rulesByDir)),
	}
	for dir, raw := range rulesByDir {
		normDir := normalizeIgnoreRelPath(dir)
		m.loadedDirs[normDir] = true
		if len(raw) > 0 {
			m.dirRules[normDir] = ParseIgnoreRules(normDir, raw, caseInsensitive)
		}
	}
	return m
}

// resolveGitAdminAndCommonDirs 解析仓库的私有管理目录（gitDir）与共享公共目录（commonDir）。
// 普通仓库二者相同；linked worktree 通过 <gitDir>/commondir 解析回主仓库共享 .git 目录，
// 从而正确读取共享 info/exclude 与 config，同时索引文件仍读自 worktree 私有 <gitDir>/index。
func resolveGitAdminAndCommonDirs(repoRoot string) (gitDir, commonDir string) {
	dotGit := filepath.Join(repoRoot, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", ""
	}
	if info.IsDir() {
		return dotGit, dotGit
	}
	raw, err := readFileCapped(dotGit, 4096)
	if err != nil {
		return "", ""
	}
	line := strings.TrimSpace(firstNonEmptyLine(string(raw)))
	if !strings.HasPrefix(strings.ToLower(line), "gitdir:") {
		return "", ""
	}
	target := strings.TrimSpace(line[len("gitdir:"):])
	if target == "" {
		return "", ""
	}
	target = resolveGitMetadataPath(repoRoot, target)
	if st, serr := os.Stat(target); serr != nil || !st.IsDir() {
		return "", ""
	}
	gitDir = target
	commonDir = target

	// 解析 linked worktree 的 commondir 指针
	if rawCommon, cerr := readFileCapped(filepath.Join(gitDir, "commondir"), 4096); cerr == nil {
		relCommon := strings.TrimSpace(firstNonEmptyLine(string(rawCommon)))
		if relCommon != "" {
			resolved := resolveGitMetadataPath(gitDir, relCommon)
			if st, serr := os.Stat(resolved); serr == nil && st.IsDir() {
				commonDir = resolved
			}
		}
	}
	return gitDir, commonDir
}

func resolveGitMetadataPath(baseDir, target string) string {
	if runtime.GOOS == "windows" && strings.HasPrefix(target, "/") && !strings.HasPrefix(target, "//") {
		if distro, _, ok := envscan.ToWSLUnixPath(baseDir); ok {
			return wslUnixToUNCPath(distro, target)
		}
		if win, ok := wslMountToWindowsPath(target); ok {
			return win
		}
	}
	if filepath.IsAbs(target) || isWindowsDrivePath(target) {
		return filepath.Clean(filepath.FromSlash(target))
	}
	return filepath.Clean(filepath.Join(baseDir, filepath.FromSlash(target)))
}

// RefreshTrackedPaths 在后台 Git 状态刷新时更新索引快照，未变化时只读取文件元数据。
func (m *IgnoreMatcher) RefreshTrackedPaths() {
	if m == nil || m.repoRoot == "" {
		return
	}
	m.indexRefreshMu.Lock()
	defer m.indexRefreshMu.Unlock()
	if m.indexPath == "" {
		gitDir, commonDir := resolveGitAdminAndCommonDirs(m.repoRoot)
		if gitDir == "" {
			return
		}
		m.indexPath = filepath.Join(gitDir, "index")
		m.indexHashLen = detectGitIndexHashLen(commonDir)
	}
	info, err := os.Stat(m.indexPath)
	if err != nil && !os.IsNotExist(err) {
		return
	}
	var modTime time.Time
	var size int64
	if err == nil {
		modTime, size = info.ModTime(), info.Size()
	}
	if m.indexLoaded && m.indexModTime.Equal(modTime) && m.indexSize == size {
		return
	}
	files, dirs := loadGitIndexTrackedPaths(m.indexPath, m.indexHashLen, m.caseInsensitive)
	m.mu.Lock()
	m.trackedFiles, m.trackedDirs = files, dirs
	m.mu.Unlock()
	m.indexLoaded, m.indexModTime, m.indexSize = true, modTime, size
}

func detectGitIndexHashLen(commonDir string) int {
	if commonDir == "" {
		return 20
	}
	raw, err := readFileCapped(filepath.Join(commonDir, "config"), 64*1024)
	if err != nil || len(raw) == 0 {
		return 20
	}
	low := strings.ToLower(string(raw))
	if strings.Contains(low, "objectformat") && strings.Contains(low, "sha256") {
		return 32
	}
	return 20
}

// LoadDirRules 按需从磁盘读取 relDir 及沿途未加载祖先目录的 .gitignore（幂等缓存，建议后台调用）。
func (m *IgnoreMatcher) LoadDirRules(relDir string) {
	if m == nil || m.repoRoot == "" {
		return
	}
	norm := normalizeIgnoreRelPath(relDir)
	if norm != "" {
		parts := strings.Split(norm, "/")
		prefix := ""
		for i := 0; i < len(parts); i++ {
			if i == 0 {
				prefix = parts[0]
			} else {
				prefix += "/" + parts[i]
			}
			m.loadSingleDir(prefix)
		}
		return
	}
	m.loadSingleDir("")
}

func (m *IgnoreMatcher) loadSingleDir(normDir string) {
	m.mu.RLock()
	done := m.loadedDirs[normDir]
	m.mu.RUnlock()
	if done {
		return
	}
	dirFS := m.repoRoot
	if normDir != "" {
		dirFS = filepath.Join(m.repoRoot, filepath.FromSlash(normDir))
	}
	var rules []IgnoreRule
	if raw, err := readFileCapped(filepath.Join(dirFS, ".gitignore"), maxGitIgnoreFileBytes); err == nil && len(raw) > 0 {
		rules = ParseIgnoreRules(normDir, raw, m.caseInsensitive)
	}
	m.mu.Lock()
	m.loadedDirs[normDir] = true
	if len(rules) > 0 {
		m.dirRules[normDir] = rules
	}
	m.mu.Unlock()
}

// HasLoadedDir 报告某相对目录是否已尝试加载过 .gitignore。
func (m *IgnoreMatcher) HasLoadedDir(relDir string) bool {
	if m == nil {
		return false
	}
	norm := normalizeIgnoreRelPath(relDir)
	m.mu.RLock()
	ok := m.loadedDirs[norm]
	m.mu.RUnlock()
	return ok
}

// HasRules 报告当前是否至少加载了一条非空忽略规则。
func (m *IgnoreMatcher) HasRules() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.exclude) > 0 {
		return true
	}
	for _, list := range m.dirRules {
		if len(list) > 0 {
			return true
		}
	}
	return false
}

// IsTracked 报告相对路径是否已在 .git/index 中被 Git 跟踪（目录则指包含至少一个已跟踪文件）。
func (m *IgnoreMatcher) IsTracked(relPath string, isDir bool) bool {
	if m == nil {
		return false
	}
	norm := normalizeIgnoreRelPath(relPath)
	if norm == "" {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.isTrackedLocked(norm, isDir)
}

func (m *IgnoreMatcher) isTrackedLocked(norm string, isDir bool) bool {
	if len(m.trackedFiles) == 0 {
		return false
	}
	key := norm
	if m.caseInsensitive {
		key = strings.ToLower(norm)
	}
	if isDir {
		_, ok := m.trackedDirs[key]
		return ok
	}
	_, ok := m.trackedFiles[key]
	return ok
}

// Match 判断相对仓库根目录的路径 relPath（文件或目录）是否被 Git 忽略。
// 遵循 gitignore(5) 语义：
//  1. .git 管理目录始终忽略；
//  2. 已在 .git/index 中跟踪的文件（及含已跟踪文件的目录）永不被忽略；
//  3. 忽略的祖先目录仍约束其中的未跟踪后代；零磁盘 I/O。
func (m *IgnoreMatcher) Match(relPath string, isDir bool) bool {
	if m == nil {
		return false
	}
	norm := normalizeIgnoreRelPath(relPath)
	if norm == "" {
		return false
	}
	if isGitAdminRelPath(norm, m.caseInsensitive) {
		return true
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	// Git 不会忽略已在 index 中跟踪的文件（或包含已跟踪文件的目录）
	if m.isTrackedLocked(norm, isDir) {
		return false
	}

	// 已跟踪目标已提前放行，祖先目录规则继续约束其他未跟踪文件。
	for i := 0; i < len(norm); i++ {
		if norm[i] == '/' {
			anc := norm[:i]
			if m.matchSingleLocked(anc, true) {
				return true
			}
		}
	}
	return m.matchSingleLocked(norm, isDir)
}

func (m *IgnoreMatcher) matchSingleLocked(norm string, isDir bool) bool {
	ignored := false
	// 1. info/exclude
	for i := range m.exclude {
		if m.exclude[i].matchPath(norm, isDir) {
			ignored = !m.exclude[i].Negated
		}
	}
	// 2. 根目录 .gitignore
	if rootRules := m.dirRules[""]; len(rootRules) > 0 {
		for i := range rootRules {
			if rootRules[i].matchPath(norm, isDir) {
				ignored = !rootRules[i].Negated
			}
		}
	}
	// 3. 沿途各级子目录 .gitignore（浅层到深层，深层覆盖浅层）
	for i := 0; i < len(norm); i++ {
		if norm[i] == '/' {
			parent := norm[:i]
			if subRules := m.dirRules[parent]; len(subRules) > 0 {
				subRel := norm[i+1:]
				for j := range subRules {
					if subRules[j].matchPath(subRel, isDir) {
						ignored = !subRules[j].Negated
					}
				}
			}
		}
	}
	return ignored
}

// ParseIgnoreRules 解析单份 .gitignore / exclude 文本为结构化规则列表。
func ParseIgnoreRules(baseDir string, data []byte, caseInsensitive bool) []IgnoreRule {
	if len(data) == 0 {
		return nil
	}
	text := string(data)
	text = strings.TrimPrefix(text, "\uFEFF")
	normBase := normalizeIgnoreRelPath(baseDir)

	var rules []IgnoreRule
	start := 0
	for start <= len(text) {
		end := strings.IndexByte(text[start:], '\n')
		var line string
		if end < 0 {
			line = text[start:]
			start = len(text) + 1
		} else {
			line = text[start : start+end]
			start += end + 1
		}
		line = strings.TrimSuffix(line, "\r")
		line = trimUnescapedTrailingSpaces(line)
		if line == "" || line[0] == '#' {
			continue
		}

		negated := false
		if line[0] == '!' {
			negated = true
			line = line[1:]
			if line == "" {
				continue
			}
		}
		if len(line) >= 2 && line[0] == '\\' && (line[1] == '#' || line[1] == '!') {
			line = line[1:]
		}
		if line == "" {
			continue
		}

		dirOnly := false
		if strings.HasSuffix(line, "/") {
			dirOnly = true
			line = strings.TrimRight(line, "/")
			if line == "" {
				continue
			}
		}

		anchored := strings.IndexByte(line, '/') >= 0
		if strings.HasPrefix(line, "/") {
			line = strings.TrimLeft(line, "/")
			if line == "" {
				continue
			}
		}
		for strings.Contains(line, "//") {
			line = strings.ReplaceAll(line, "//", "/")
		}
		pattern := unescapeIgnorePattern(line)
		if caseInsensitive {
			pattern = strings.ToLower(pattern)
		}
		var segs []string
		trailingDS := false
		if anchored {
			rawSegs := strings.Split(pattern, "/")
			segs = make([]string, 0, len(rawSegs))
			for _, seg := range rawSegs {
				if seg == "**" && len(segs) > 0 && segs[len(segs)-1] == "**" {
					continue
				}
				segs = append(segs, seg)
			}
			// 末尾 /** （前有至少 1 段，如 dist/**）按 gitignore(5) 仅匹配目录内部子项，不匹配 dist 本身
			if len(segs) > 1 && segs[len(segs)-1] == "**" {
				trailingDS = true
			}
		}
		rules = append(rules, IgnoreRule{
			BaseDir:            normBase,
			Pattern:            pattern,
			Segments:           segs,
			Negated:            negated,
			DirOnly:            dirOnly,
			Anchored:           anchored,
			TrailingDoubleStar: trailingDS,
			FoldCase:           caseInsensitive,
		})
	}
	return rules
}

func (r *IgnoreRule) matchPath(rel string, isDir bool) bool {
	if r.DirOnly && !isDir {
		return false
	}
	target := rel
	if r.FoldCase {
		target = strings.ToLower(rel)
	}
	if !r.Anchored {
		base := target
		if idx := strings.LastIndexByte(target, '/'); idx >= 0 {
			base = target[idx+1:]
		}
		if r.Pattern == "**" {
			return true
		}
		return matchGlobSegment(r.Pattern, base)
	}
	pathSegs := strings.Split(target, "/")
	return matchGlobPathSegmentsDP(r.Segments, pathSegs, r.TrailingDoubleStar)
}

// matchGlobPathSegmentsDP 使用 O(P×S) 滚动动态规划匹配路径段数组，彻底杜绝多 ** 规则的指数级回溯。
// 当 trailingDoubleStar 为 true（规则形如 dir/**）时，末尾 ** 要求至少消费 1 个路径段（不匹配 dir 自身）。
func matchGlobPathSegmentsDP(pat, path []string, trailingDoubleStar bool) bool {
	P := len(pat)
	S := len(path)
	if P == 0 {
		return S == 0
	}

	var prevStack, currStack [64]bool
	var prev, curr []bool
	if S+1 <= len(prevStack) {
		prev = prevStack[:S+1]
		curr = currStack[:S+1]
	} else {
		prev = make([]bool, S+1)
		curr = make([]bool, S+1)
	}
	prev[0] = true

	for pi := 0; pi < P; pi++ {
		clear(curr)
		seg := pat[pi]
		if seg == "**" {
			if trailingDoubleStar && pi == P-1 {
				// 末尾 /** 必须至少匹配 1 个后代路径段（严格对齐 gitignore(5)）
				seen := false
				for si := 0; si <= S; si++ {
					curr[si] = seen
					if prev[si] {
						seen = true
					}
				}
			} else {
				// 前导 **/ 或中间 /**/ 可匹配 0 个或多个路径段
				seen := false
				for si := 0; si <= S; si++ {
					if prev[si] {
						seen = true
					}
					curr[si] = seen
				}
			}
		} else {
			anyReachable := false
			for si := 0; si < S; si++ {
				if prev[si] && matchGlobSegment(seg, path[si]) {
					curr[si+1] = true
					anyReachable = true
				}
			}
			if !anyReachable {
				return false
			}
		}
		prev, curr = curr, prev
	}
	return prev[S]
}

// matchGlobSegment 在单路径段内执行 O(N×M) 零分配通配符匹配（支持 *、?、[abc] / [!a-z] / \x）。
func matchGlobSegment(pattern, s string) bool {
	pi, si := 0, 0
	starP, starS := -1, 0
	for si < len(s) {
		if pi < len(pattern) {
			switch pattern[pi] {
			case '*':
				starP = pi
				starS = si
				pi++
				continue
			case '?':
				pi++
				si++
				continue
			case '[':
				if nextP, ok := matchCharClass(pattern, pi, s[si]); ok {
					pi = nextP
					si++
					continue
				}
			case '\\':
				if pi+1 < len(pattern) && pattern[pi+1] == s[si] {
					pi += 2
					si++
					continue
				}
			default:
				if pattern[pi] == s[si] {
					pi++
					si++
					continue
				}
			}
		}
		if starP >= 0 {
			pi = starP + 1
			starS++
			si = starS
			continue
		}
		return false
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

func matchCharClass(pattern string, start int, ch byte) (int, bool) {
	i := start + 1
	if i >= len(pattern) {
		return 0, false
	}
	neg := false
	if pattern[i] == '!' || pattern[i] == '^' {
		neg = true
		i++
	}
	matched := false
	first := true
	for i < len(pattern) {
		if pattern[i] == ']' && !first {
			if neg {
				return i + 1, !matched
			}
			return i + 1, matched
		}
		first = false
		lo := pattern[i]
		if lo == '\\' && i+1 < len(pattern) {
			i++
			lo = pattern[i]
		}
		if i+2 < len(pattern) && pattern[i+1] == '-' && pattern[i+2] != ']' {
			hi := pattern[i+2]
			if ch >= lo && ch <= hi {
				matched = true
			}
			i += 3
			continue
		}
		if ch == lo {
			matched = true
		}
		i++
	}
	return 0, false
}

func trimUnescapedTrailingSpaces(s string) string {
	end := len(s)
	for end > 0 && s[end-1] == ' ' {
		bs := 0
		for j := end - 2; j >= 0 && s[j] == '\\'; j-- {
			bs++
		}
		if bs%2 == 1 {
			break
		}
		end--
	}
	return s[:end]
}

// unescapeIgnorePattern 仅对被转义的普通空格等解转义，保留通配符转义 \* \? \[ 供 matchGlobSegment 处理。
func unescapeIgnorePattern(s string) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			next := s[i+1]
			if next == '*' || next == '?' || next == '[' || next == '\\' {
				b.WriteByte('\\')
				b.WriteByte(next)
			} else {
				b.WriteByte(next)
			}
			i++
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func normalizeIgnoreRelPath(p string) string {
	s := p
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '\\') >= 0 {
		s = strings.ReplaceAll(s, `\`, "/")
	}
	for strings.HasPrefix(s, "./") {
		s = s[2:]
	}
	s = strings.Trim(s, "/")
	if s == "." {
		return ""
	}
	return s
}

func isGitAdminRelPath(norm string, foldCase bool) bool {
	if norm == "" {
		return false
	}
	first := norm
	if idx := strings.IndexByte(norm, '/'); idx >= 0 {
		first = norm[:idx]
	}
	if foldCase {
		if strings.EqualFold(first, ".git") {
			return true
		}
		if idx := strings.LastIndexByte(norm, '/'); idx >= 0 && strings.EqualFold(norm[idx+1:], ".git") {
			return true
		}
		return false
	}
	if first == ".git" {
		return true
	}
	if idx := strings.LastIndexByte(norm, '/'); idx >= 0 && norm[idx+1:] == ".git" {
		return true
	}
	return false
}
