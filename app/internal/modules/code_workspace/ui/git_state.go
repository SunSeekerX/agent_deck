package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui/editor"
)

const (
	gitStatusCacheTTL      = 30 * time.Second
	gitNonRepoCacheTTL     = 90 * time.Second
	gitStartupDeferWindow  = 450 * time.Millisecond
	gitMaxConcurrentProbes = 2
)

type gitFolderCacheEntry struct {
	Status        gitops.RepoStatus
	ExactPath     map[string]string
	LowerPath     map[string]string
	DirExactPath  map[string]string
	DirLowerPath  map[string]string
	ChangedCount  int
	RepoRootSlash string
	FolderSlash   string
	LoadedAt      time.Time
	Loading       bool
	refreshAgain  bool
	Err           string
}

type sessionWorktreeBinding struct {
	RepoRoot       string
	WorktreePath   string
	WSLUnixPath    string
	WorktreeBranch string
	PortOffset     int
	AssignedPort   int
	IsWSL          bool
	WSLDistro      string
}

type gitReviewModalState struct {
	Open          bool
	FolderPath    string
	RepoRoot      string
	Status        gitops.RepoStatus
	LoadingStatus bool
	StatusErr     string

	SelectedRelPath string
	SelectedStaged  bool
	DiffLoading     bool
	DiffErr         string
	DiffOldText     string
	DiffNewText     string
	DiffUnified     string
	DiffHunks       []gitops.DiffHunk
	DiffHunksPath   string
	DiffHunksStaged bool
	DiffLayout      editor.DiffLayout
	DiffSoftWrap    bool
	DiffViewer      *editor.DiffState
	DiffAddLines    int
	DiffDelLines    int
	DiffStatsReady  bool
	Expanded        bool
	FileListPercent float32

	Branches       []gitops.BranchInfo
	Stashes        []gitops.StashEntry
	NewBranchOpen  bool
	NewBranchDraft string

	CachedStaged   []gitops.FileChange
	CachedUnstaged []gitops.FileChange
	CachedTotalAdd int
	CachedTotalDel int

	CommitMessage string
	Committing    bool
	GeneratingAI  bool
	ActionBusy    bool
	ActionErr     string
	ReviewRepoGen uint64
	ReviewMetaGen uint64
}

type gitWorktreeManagerState struct {
	Open       bool
	FolderPath string
	RepoRoot   string
	Worktrees  []gitops.WorktreeInfo
	Loading    bool
	Busy       bool
	ErrMsg     string

	CreateOpen       bool
	NewBranch        string
	NewBaseRef       string
	NewCopyEnv       bool
	NewPortOffsetStr string

	LastMerge    *gitops.MergeResult
	LastMergeErr string
}

// gitWorkspaceUIState holds all Git diff review, worktree manager, and folder Git status cache state.
type gitWorkspaceUIState struct {
	statusMu      sync.RWMutex
	StatusCache   map[string]*gitFolderCacheEntry
	StatusRunner  uistore.KeyedLatestRunner[string]
	statusSem     chan struct{}
	startupAt     time.Time
	deferredPaths map[string]string
	deferredTimer bool

	ignoreMu      sync.RWMutex
	IgnoreCache   map[string]*gitops.IgnoreMatcher
	ignoreLoading map[string]bool
	ignoreFailed  map[string]bool
	ignoreGen     uint64

	ReviewRunner   uistore.LatestRunner
	DiffRunner     uistore.LatestRunner
	AIMsgRunner    uistore.LatestRunner
	WorktreeRunner uistore.LatestRunner

	Review           gitReviewModalState
	Worktree         gitWorktreeManagerState
	FileHistory      gitFileHistoryModalState
	SessionWorktrees map[string]sessionWorktreeBinding

	paletteValid  bool
	paletteDark   bool
	palettePreset string
	paletteBright int
	paletteCache  uikit.Palette
}

func (m *Module) ensureGitUI() *gitWorkspaceUIState {
	if m.gitUI == nil {
		m.gitUI = &gitWorkspaceUIState{
			StatusCache:      map[string]*gitFolderCacheEntry{},
			statusSem:        make(chan struct{}, gitMaxConcurrentProbes),
			startupAt:        time.Now(),
			deferredPaths:    map[string]string{},
			SessionWorktrees: map[string]sessionWorktreeBinding{},
			Review: gitReviewModalState{
				DiffLayout:   editor.DiffSplit,
				DiffSoftWrap: true,
			},
			Worktree: gitWorktreeManagerState{
				NewCopyEnv:       m.cfg().WorktreeCopyEnv,
				NewPortOffsetStr: "10",
			},
		}
	}
	if m.gitUI.StatusCache == nil {
		m.gitUI.StatusCache = map[string]*gitFolderCacheEntry{}
	}
	if m.gitUI.IgnoreCache == nil {
		m.gitUI.IgnoreCache = map[string]*gitops.IgnoreMatcher{}
	}
	if m.gitUI.ignoreLoading == nil {
		m.gitUI.ignoreLoading = map[string]bool{}
	}
	if m.gitUI.ignoreFailed == nil {
		m.gitUI.ignoreFailed = map[string]bool{}
	}
	if m.gitUI.statusSem == nil {
		m.gitUI.statusSem = make(chan struct{}, gitMaxConcurrentProbes)
	}
	if m.gitUI.startupAt.IsZero() {
		m.gitUI.startupAt = time.Now()
	}
	if m.gitUI.deferredPaths == nil {
		m.gitUI.deferredPaths = map[string]string{}
	}
	if m.gitUI.SessionWorktrees == nil {
		m.gitUI.SessionWorktrees = map[string]sessionWorktreeBinding{}
	}
	return m.gitUI
}

func (m *Module) syncGitPalette(p uikit.Palette) {
	g := m.ensureGitUI()
	cfg := m.cfg()
	g.paletteValid = true
	g.paletteDark = p.Dark
	g.palettePreset = cfg.NormalizedThemePreset()
	g.paletteBright = cfg.EffectiveThemeBrightness()
	g.paletteCache = p
}

func (m *Module) gitPalette() uikit.Palette {
	g := m.ensureGitUI()
	cfg := m.cfg()
	preset := cfg.NormalizedThemePreset()
	bright := cfg.EffectiveThemeBrightness()
	dark := m.cachedThemeDark
	if g.paletteValid && g.paletteDark == dark && g.palettePreset == preset && g.paletteBright == bright {
		return g.paletteCache
	}
	p := uikit.PaletteForOptions(preset, dark, bright)
	g.paletteValid = true
	g.paletteDark = dark
	g.palettePreset = preset
	g.paletteBright = bright
	g.paletteCache = p
	return p
}

func normalizeGitFolderKey(folderPath string) string {
	trimmed := strings.TrimSpace(folderPath)
	if trimmed == "" {
		return ""
	}
	if envscan.IsWSLPath(trimmed) || strings.HasPrefix(trimmed, "/") {
		return strings.TrimRight(strings.ReplaceAll(trimmed, `\`, "/"), "/")
	}
	return strings.ToLower(strings.TrimRight(strings.ReplaceAll(filepath.Clean(trimmed), "/", `\`), `\`))
}

func buildGitRelPathMaps(changes []gitops.FileChange) (exact, lower, dirExact, dirLower map[string]string) {
	if len(changes) == 0 {
		return nil, nil, nil, nil
	}
	exact = make(map[string]string, len(changes))
	lower = make(map[string]string, len(changes))
	dirExact = make(map[string]string, len(changes))
	dirLower = make(map[string]string, len(changes))
	priority := func(code string) int {
		switch code {
		case "C", "UU":
			return 6
		case "M":
			return 5
		case "R":
			return 4
		case "D":
			return 3
		case "A":
			return 2
		case "U":
			return 1
		default:
			return 0
		}
	}
	for _, ch := range changes {
		rel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(ch.RelPath), `\`, "/"), "./")
		rel = strings.TrimRight(rel, "/")
		if rel == "" {
			continue
		}
		if prev, ok := exact[rel]; !ok || priority(ch.Code) > priority(prev) {
			exact[rel] = ch.Code
		}
		low := strings.ToLower(rel)
		if prev, ok := lower[low]; !ok || priority(ch.Code) > priority(prev) {
			lower[low] = ch.Code
		}
		// 沿祖先目录向上传播最高优先级状态（对齐 VS Code 目录树脏态着色）
		for idx := strings.LastIndexByte(rel, '/'); idx > 0; idx = strings.LastIndexByte(rel[:idx], '/') {
			parent := rel[:idx]
			if prev, ok := dirExact[parent]; !ok || priority(ch.Code) > priority(prev) {
				dirExact[parent] = ch.Code
			}
			lowParent := low[:idx]
			if prev, ok := dirLower[lowParent]; !ok || priority(ch.Code) > priority(prev) {
				dirLower[lowParent] = ch.Code
			}
		}
	}
	return exact, lower, dirExact, dirLower
}

func normalizeGitSlashPrefix(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '\\') >= 0 {
		s = strings.ReplaceAll(s, `\`, "/")
	}
	return strings.TrimRight(s, "/")
}

func newGitFolderCacheEntry(folderPath string, st gitops.RepoStatus, loadedAt time.Time) *gitFolderCacheEntry {
	exact, lower, dirExact, dirLower := buildGitRelPathMaps(st.Changes)
	return &gitFolderCacheEntry{
		Status:        st,
		ExactPath:     exact,
		LowerPath:     lower,
		DirExactPath:  dirExact,
		DirLowerPath:  dirLower,
		ChangedCount:  st.ChangedFileCount(),
		RepoRootSlash: normalizeGitSlashPrefix(st.RepoRoot),
		FolderSlash:   normalizeGitSlashPrefix(folderPath),
		LoadedAt:      loadedAt,
	}
}

func rebuildGitReviewDerivedLists(rm *gitReviewModalState) {
	if rm == nil {
		return
	}
	changes := rm.Status.Changes
	if len(changes) == 0 {
		rm.CachedStaged = nil
		rm.CachedUnstaged = nil
		rm.CachedTotalAdd = 0
		rm.CachedTotalDel = 0
		return
	}
	staged := make([]gitops.FileChange, 0, len(changes))
	unstaged := make([]gitops.FileChange, 0, len(changes))
	addTotal, delTotal := 0, 0
	for _, ch := range changes {
		if ch.Staged {
			staged = append(staged, ch)
		} else {
			unstaged = append(unstaged, ch)
		}
		addTotal += ch.AddedLines
		delTotal += ch.RemovedLines
	}
	rm.CachedStaged = staged
	rm.CachedUnstaged = unstaged
	rm.CachedTotalAdd = addTotal
	rm.CachedTotalDel = delTotal
}

func gitCodeColor(p uikit.Palette, code string) style.Color {
	switch code {
	case "C", "UU":
		return p.Danger
	case "M":
		return p.Warning
	case "A":
		return p.Success
	case "U":
		return p.Cyan
	case "D":
		return p.Danger
	case "R":
		return p.Purple
	default:
		return style.Transparent
	}
}

func (m *Module) seedDemoGitRepoStatus(folderPath string) gitops.RepoStatus {
	root := strings.TrimSpace(folderPath)
	if root == "" {
		root = `D:\code\ssx\agent_deck`
	}
	return gitops.RepoStatus{
		IsRepo:    true,
		RepoRoot:  root,
		TargetDir: root,
		Branch:    "main",
		Upstream:  "origin/main",
		HeadSHA:   "a94f21c",
		Ahead:     2,
		Behind:    0,
		Clean:     false,
		CheckedAt: time.Now(),
		Changes: []gitops.FileChange{
			{
				RelPath:      "app/internal/drivers/git/gitops.go",
				Code:         "A",
				Staged:       true,
				AddedLines:   124,
				RemovedLines: 0,
			},
			{
				RelPath:      "app/internal/modules/code_workspace/ui/canvas.go",
				Code:         "M",
				Staged:       false,
				AddedLines:   38,
				RemovedLines: 9,
			},
			{
				RelPath:      "docs/worktree_workflow.md",
				Code:         "U",
				Staged:       false,
				AddedLines:   0,
				RemovedLines: 0,
			},
		},
	}
}

// refreshGitStatusAsync asynchronously refreshes Git status for folderPath with TTL throttling.
func (m *Module) refreshGitStatusAsync(folderPath string, force bool) {
	m.refreshGitStatusAsyncOpts(folderPath, force, !force)
}

func (m *Module) refreshGitStatusAsyncOpts(folderPath string, force, summaryOnly bool) {
	trimmed := strings.TrimSpace(folderPath)
	if trimmed == "" || m.quitting {
		return
	}
	key := normalizeGitFolderKey(trimmed)
	if key == "" {
		return
	}
	g := m.ensureGitUI()
	g.statusMu.RLock()
	entry := g.StatusCache[key]
	alreadyLoading := entry != nil && entry.Loading
	ttl := gitStatusCacheTTL
	if entry != nil && !entry.Status.IsRepo {
		ttl = gitNonRepoCacheTTL
	}
	fresh := entry != nil && !entry.LoadedAt.IsZero() && time.Since(entry.LoadedAt) < ttl
	g.statusMu.RUnlock()
	if entry != nil && !force && (alreadyLoading || fresh) {
		return
	}

	if m.isDemo() {
		st := m.seedDemoGitRepoStatus(trimmed)
		g.statusMu.Lock()
		g.StatusCache[key] = newGitFolderCacheEntry(trimmed, st, time.Now())
		g.statusMu.Unlock()
		return
	}

	g.statusMu.Lock()
	if g.StatusCache[key] == nil {
		g.StatusCache[key] = &gitFolderCacheEntry{Loading: true}
	} else {
		cp := *g.StatusCache[key]
		cp.Loading = true
		cp.refreshAgain = false
		g.StatusCache[key] = &cp
	}
	g.statusMu.Unlock()

	sem := g.statusSem
	type statusRes struct {
		st  gitops.RepoStatus
		err error
	}
	uistore.RunKeyedLatest(
		&g.StatusRunner,
		key,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) statusRes {
			// 通过有界信号量限制并发 git.exe 子进程数量，防止多项目工作区首帧并发风暴拖垮 Windows 启动帧率
			if !force && sem != nil {
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return statusRes{err: ctx.Err()}
				}
			}
			runCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			var st gitops.RepoStatus
			var err error
			if summaryOnly {
				st, err = gitops.DetectRepoStatusSummary(runCtx, trimmed)
			} else {
				st, err = gitops.DetectRepoStatus(runCtx, trimmed)
			}
			if err == nil {
				g.refreshIgnoreIndex(st)
			}
			return statusRes{st: st, err: err}
		},
		func(res statusRes) {
			cur := m.ensureGitUI()
			var next *gitFolderCacheEntry
			if res.err != nil {
				next = &gitFolderCacheEntry{
					LoadedAt: time.Now(),
					Loading:  false,
					Err:      res.err.Error(),
				}
			} else {
				next = newGitFolderCacheEntry(trimmed, res.st, time.Now())
			}
			cur.statusMu.Lock()
			prev := cur.StatusCache[key]
			if prev != nil && prev.refreshAgain {
				// Output changed during this probe. Let the next visible row
				// schedule a fresh summary under the existing concurrency cap.
				next.LoadedAt = time.Time{}
			}
			cur.StatusCache[key] = next
			cur.statusMu.Unlock()
			if res.err == nil && res.st.IsRepo && prev != nil && prev.Status.IsRepo {
				if prev.Status.HeadSHA != res.st.HeadSHA || prev.Status.Branch != res.st.Branch {
					m.refreshOpenTabsGitHeadDiffBase(firstNonEmpty(res.st.RepoRoot, trimmed))
				}
			}
			m.bumpFromAsync(&m.gitRev)
		},
	)
}

func (m *Module) scheduleDeferredGitRefresh(folderPath string) {
	key := normalizeGitFolderKey(folderPath)
	if key == "" {
		return
	}
	g := m.ensureGitUI()
	g.statusMu.Lock()
	g.deferredPaths[key] = folderPath
	needTimer := !g.deferredTimer
	if needTimer {
		g.deferredTimer = true
	}
	g.statusMu.Unlock()
	if !needTimer {
		return
	}
	wait := gitStartupDeferWindow - time.Since(g.startupAt)
	if wait < 50*time.Millisecond {
		wait = 50 * time.Millisecond
	}
	time.AfterFunc(wait, func() {
		m.updateUI(func() {
			if m.quitting {
				return
			}
			cur := m.ensureGitUI()
			cur.statusMu.Lock()
			cur.deferredTimer = false
			batch := make([]string, 0, len(cur.deferredPaths))
			for _, p := range cur.deferredPaths {
				batch = append(batch, p)
			}
			cur.deferredPaths = map[string]string{}
			cur.statusMu.Unlock()
			for _, p := range batch {
				m.refreshGitStatusAsyncOpts(p, false, true)
			}
			m.bumpFromAsync()
		})
	})
}

func (m *Module) cachedGitStatus(folderPath string) *gitFolderCacheEntry {
	key := normalizeGitFolderKey(folderPath)
	if key == "" {
		return nil
	}
	g := m.ensureGitUI()
	g.statusMu.RLock()
	entry := g.StatusCache[key]
	g.statusMu.RUnlock()
	ttl := gitStatusCacheTTL
	if entry != nil && !entry.Status.IsRepo {
		ttl = gitNonRepoCacheTTL
	}
	needRefresh := entry == nil || (!entry.Loading && (entry.LoadedAt.IsZero() || time.Since(entry.LoadedAt) >= ttl))
	if needRefresh {
		if !m.disableDesktop() && !m.isDemo() && time.Since(g.startupAt) < gitStartupDeferWindow {
			isPriority := m.codeWS.Data.ExpandedDirs[folderPath]
			if !isPriority {
				if af := m.activeCodeFolder(); af != nil && equalPath(af.Path, folderPath) {
					isPriority = true
				}
			}
			if !isPriority {
				m.scheduleDeferredGitRefresh(folderPath)
				return entry
			}
		}
		m.refreshGitStatusAsyncOpts(folderPath, false, true)
		if entry == nil && m.isDemo() {
			g.statusMu.RLock()
			entry = g.StatusCache[key]
			g.statusMu.RUnlock()
		}
	}
	return entry
}

func stripGitSlashBase(norm, base string, isWSL bool) (string, bool) {
	if base == "" || len(norm) <= len(base) || norm[len(base)] != '/' {
		return norm, false
	}
	if norm[:len(base)] == base {
		return norm[len(base)+1:], true
	}
	if !isWSL && strings.EqualFold(norm[:len(base)], base) {
		return norm[len(base)+1:], true
	}
	return norm, false
}

func hasUpperOrNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

func (m *Module) workspaceFileGitBadgeWithEntry(entry *gitFolderCacheEntry, relPath string) (string, style.Color) {
	if entry == nil || !entry.Status.IsRepo || len(entry.ExactPath) == 0 {
		return "", style.Transparent
	}
	trimmedRel := strings.TrimSpace(relPath)
	if trimmedRel == "" {
		return "", style.Transparent
	}

	norm := trimmedRel
	if strings.IndexByte(norm, '\\') >= 0 {
		norm = strings.ReplaceAll(norm, `\`, "/")
	}
	if stripped, ok := stripGitSlashBase(norm, entry.RepoRootSlash, entry.Status.IsWSL); ok {
		norm = stripped
	} else if stripped, ok := stripGitSlashBase(norm, entry.FolderSlash, entry.Status.IsWSL); ok {
		norm = stripped
	}
	norm = strings.TrimPrefix(norm, "./")
	norm = strings.TrimPrefix(norm, "/")
	if norm == "" {
		return "", style.Transparent
	}

	code := entry.ExactPath[norm]
	if code == "" && !entry.Status.IsWSL {
		if hasUpperOrNonASCII(norm) {
			code = entry.LowerPath[strings.ToLower(norm)]
		} else {
			code = entry.LowerPath[norm]
		}
	}
	if code == "" {
		return "", style.Transparent
	}
	return code, gitCodeColor(m.gitPalette(), code)
}

// workspaceFileGitBadge returns the single-letter Git status badge ("M"/"A"/"U"/"D"/"R"/"C")
// and its theme color for a file inside folderPath, or ("", ui.Transparent) if unchanged or not cached.
func (m *Module) workspaceFileGitBadge(folderPath, relPath string) (string, style.Color) {
	trimmedFolder := strings.TrimSpace(folderPath)
	trimmedRel := strings.TrimSpace(relPath)
	if trimmedFolder == "" || trimmedRel == "" {
		return "", style.Transparent
	}
	entry := m.cachedGitStatus(trimmedFolder)
	return m.workspaceFileGitBadgeWithEntry(entry, trimmedRel)
}

// workspaceDirGitBadgeWithEntry 返回目录自身或其后代文件汇总后的最高优先级 Git 状态标记与颜色。
func (m *Module) workspaceDirGitBadgeWithEntry(entry *gitFolderCacheEntry, relPath string) (string, style.Color) {
	if entry == nil || !entry.Status.IsRepo {
		return "", style.Transparent
	}
	if code, col := m.workspaceFileGitBadgeWithEntry(entry, relPath); code != "" {
		return code, col
	}
	if len(entry.DirExactPath) == 0 {
		return "", style.Transparent
	}
	norm := strings.TrimSpace(relPath)
	if norm == "" {
		return "", style.Transparent
	}
	if strings.IndexByte(norm, '\\') >= 0 {
		norm = strings.ReplaceAll(norm, `\`, "/")
	}
	if stripped, ok := stripGitSlashBase(norm, entry.RepoRootSlash, entry.Status.IsWSL); ok {
		norm = stripped
	} else if stripped, ok := stripGitSlashBase(norm, entry.FolderSlash, entry.Status.IsWSL); ok {
		norm = stripped
	}
	norm = strings.Trim(strings.TrimPrefix(norm, "./"), "/")
	if norm == "" {
		return "", style.Transparent
	}
	code := entry.DirExactPath[norm]
	if code == "" && !entry.Status.IsWSL {
		if hasUpperOrNonASCII(norm) {
			code = entry.DirLowerPath[strings.ToLower(norm)]
		} else {
			code = entry.DirLowerPath[norm]
		}
	}
	if code == "" {
		return "", style.Transparent
	}
	return code, gitCodeColor(m.gitPalette(), code)
}

// effectiveGitRootForPath 在不触发任何磁盘系统调用的前提下解析某目录/文件所属的最近 Git 仓库根。
// 若工作区根目录是集合容器（如 D:\code\ssx）且其子项目（如 agent_deck）在 DirMetaCache 中含有 .git，
// 则精确返回子项目仓库根，确保容器内所有子项目均能获得 Git 状态与 .gitignore 着色。
func (m *Module) effectiveGitRootForPath(rootPath, entryPath string) string {
	cleanRoot := strings.TrimSpace(rootPath)
	cleanEntry := strings.TrimSpace(entryPath)
	if cleanEntry == "" {
		return cleanRoot
	}
	if len(m.codeWS.DirMetaCache) > 0 && cleanRoot != "" {
		chain := codews.DirChainBetween(cleanRoot, cleanEntry)
		for i := len(chain) - 1; i >= 0; i-- {
			d := chain[i]
			if meta, ok := m.codeWS.DirMetaCache[codews.PathKey(d)]; ok && meta.HasGit {
				return d
			}
		}
	}
	return cleanRoot
}

// invalidateGitIgnoreCache 清空全部 .gitignore 规则内存缓存（刷新目录树或保存 .gitignore 时调用）。
func (m *Module) invalidateGitIgnoreCache() {
	g := m.ensureGitUI()
	g.ignoreMu.Lock()
	g.ignoreGen++
	g.IgnoreCache = map[string]*gitops.IgnoreMatcher{}
	g.ignoreLoading = map[string]bool{}
	g.ignoreFailed = map[string]bool{}
	g.ignoreMu.Unlock()
}

// refreshIgnoreIndex 仅从后台 Git 探测调用，保证暂存、提交及外部索引变更同步到忽略着色。
func (g *gitWorkspaceUIState) refreshIgnoreIndex(st gitops.RepoStatus) {
	if !st.IsRepo || strings.TrimSpace(st.RepoRoot) == "" {
		return
	}
	key := normalizeGitFolderKey(st.RepoRoot)
	g.ignoreMu.RLock()
	matcher, gen := g.IgnoreCache[key], g.ignoreGen
	g.ignoreMu.RUnlock()
	if matcher != nil {
		matcher.RefreshTrackedPaths()
		return
	}
	matcher = gitops.NewIgnoreMatcher(st.RepoRoot, !st.IsWSL)
	if matcher == nil {
		return
	}
	g.ignoreMu.Lock()
	if g.ignoreGen == gen && g.IgnoreCache[key] == nil {
		g.IgnoreCache[key] = matcher
	}
	g.ignoreMu.Unlock()
}

// ensureGitIgnoreLoadedForDir 在后台按需加载 repoRoot 及 relDir 沿途的 .gitignore / .git/info/exclude 规则。
func (m *Module) ensureGitIgnoreLoadedForDir(repoRoot, dirPath string) {
	trimmedRoot := strings.TrimSpace(repoRoot)
	if trimmedRoot == "" || m.isDemo() || m.quitting {
		return
	}
	rootKey := normalizeGitFolderKey(trimmedRoot)
	if rootKey == "" {
		return
	}
	relDir := ""
	if dirPath != "" && !equalPath(trimmedRoot, dirPath) {
		if r, err := filepath.Rel(trimmedRoot, dirPath); err == nil && !strings.HasPrefix(r, "..") {
			relDir = filepath.ToSlash(r)
		}
	}
	loadKey := rootKey + "|" + strings.ToLower(relDir)

	g := m.ensureGitUI()
	g.ignoreMu.RLock()
	existing := g.IgnoreCache[rootKey]
	loaded := existing != nil && existing.HasLoadedDir(relDir)
	busy := g.ignoreLoading[loadKey]
	failed := g.ignoreFailed[loadKey]
	gen := g.ignoreGen
	g.ignoreMu.RUnlock()
	if loaded || busy || failed {
		return
	}

	if !m.shouldRunWorkspaceIOAsync() {
		matcher := existing
		if matcher == nil {
			matcher = gitops.NewIgnoreMatcher(trimmedRoot, !envscan.IsWSLPath(trimmedRoot))
		}
		if matcher != nil {
			if relDir != "" {
				matcher.LoadDirRules(relDir)
			}
			g.ignoreMu.Lock()
			if g.ignoreGen == gen {
				g.IgnoreCache[rootKey] = matcher
			}
			g.ignoreMu.Unlock()
		}
		return
	}

	g.ignoreMu.Lock()
	if g.ignoreLoading[loadKey] {
		g.ignoreMu.Unlock()
		return
	}
	g.ignoreLoading[loadKey] = true
	g.ignoreMu.Unlock()

	go func() {
		matcher := existing
		if matcher == nil {
			matcher = gitops.NewIgnoreMatcher(trimmedRoot, !envscan.IsWSLPath(trimmedRoot))
		}
		if matcher != nil && relDir != "" {
			matcher.LoadDirRules(relDir)
		}
		m.updateUI(func() {
			cur := m.ensureGitUI()
			cur.ignoreMu.Lock()
			delete(cur.ignoreLoading, loadKey)
			if cur.ignoreGen == gen {
				if matcher != nil {
					cur.IgnoreCache[rootKey] = matcher
					delete(cur.ignoreFailed, loadKey)
				} else {
					if cur.ignoreFailed == nil {
						cur.ignoreFailed = map[string]bool{}
					}
					cur.ignoreFailed[loadKey] = true
				}
			}
			cur.ignoreMu.Unlock()
			if matcher != nil && matcher.HasRules() {
				m.codeWS.TreeRevision++
				m.bumpFromAsync(&m.sidebarRev)
			} else {
				m.bumpFromAsync()
			}
		})
	}()
}

// isPathGitIgnoredCached 以纯内存零 I/O 方式判定 absPath 是否命中 .gitignore / .git/info/exclude；
// 若当前目录规则尚未缓存则在后台异步加载。
func (m *Module) isPathGitIgnoredCached(gitRoot, absPath string, isDir bool) bool {
	trimmedRoot := strings.TrimSpace(gitRoot)
	trimmedPath := strings.TrimSpace(absPath)
	if trimmedRoot == "" || trimmedPath == "" || equalPath(trimmedRoot, trimmedPath) {
		return false
	}
	// 若 gitRoot 本身位于更高层 Git 仓库内部，优先复用已探测到的 RepoRoot
	effectiveRoot := trimmedRoot
	if entry := m.cachedGitStatus(trimmedRoot); entry != nil && entry.Status.IsRepo && strings.TrimSpace(entry.Status.RepoRoot) != "" {
		effectiveRoot = entry.Status.RepoRoot
	}
	rel, err := filepath.Rel(effectiveRoot, trimmedPath)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return false
	}
	relSlash := filepath.ToSlash(rel)

	rootKey := normalizeGitFolderKey(effectiveRoot)
	if rootKey == "" {
		return false
	}
	parentRel := ""
	if idx := strings.LastIndexByte(relSlash, '/'); idx > 0 {
		parentRel = relSlash[:idx]
	}

	g := m.ensureGitUI()
	g.ignoreMu.RLock()
	matcher := g.IgnoreCache[rootKey]
	ready := matcher != nil && matcher.HasLoadedDir(parentRel)
	g.ignoreMu.RUnlock()

	if !ready {
		parentAbs := effectiveRoot
		if parentRel != "" {
			parentAbs = filepath.Join(effectiveRoot, filepath.FromSlash(parentRel))
		}
		m.ensureGitIgnoreLoadedForDir(effectiveRoot, parentAbs)
		g.ignoreMu.RLock()
		matcher = g.IgnoreCache[rootKey]
		g.ignoreMu.RUnlock()
	}
	if matcher == nil {
		return false
	}
	return matcher.Match(relSlash, isDir)
}

func (m *Module) resolveFallbackGitFolder(folderPath string) string {
	if s := strings.TrimSpace(folderPath); s != "" {
		return s
	}
	if af := m.activeCodeFolder(); af != nil && strings.TrimSpace(af.Path) != "" {
		return af.Path
	}
	if sess := m.activeTerminalSession(); sess != nil {
		if wt, ok := m.sessionWorktreeInfo(sess); ok && wt.WorktreePath != "" {
			return wt.WorktreePath
		}
		if ap := sess.activePane(); ap != nil {
			if dir := ap.currentDir(); dir != "" {
				return dir
			}
		}
	}
	if len(m.term.Workspaces) > 0 {
		return firstNonEmpty(m.term.Workspaces[0].WindowsDir, m.term.Workspaces[0].WSLDir)
	}
	return ""
}

// --- Git Review Modal Lifecycle ---

// OpenGitReviewModal opens the Git diff review and commit modal for folderPath.
func (m *Module) OpenGitReviewModal(folderPath string) {
	target := m.resolveFallbackGitFolder(folderPath)
	g := m.ensureGitUI()
	rm := &g.Review
	changedFolder := !sameGitPath(rm.FolderPath, target)
	rm.Open = true
	rm.FolderPath = target
	rm.StatusErr = ""
	rm.ActionErr = ""
	if changedFolder {
		rm.ReviewRepoGen++
		rm.RepoRoot = ""
		rm.Status = gitops.RepoStatus{}
		rm.SelectedRelPath = ""
		rm.SelectedStaged = false
		rm.DiffViewer = nil
		rm.DiffOldText = ""
		rm.DiffNewText = ""
		rm.DiffUnified = ""
		rm.DiffHunks = nil
		rm.DiffHunksPath = ""
		rm.DiffHunksStaged = false
		rm.DiffErr = ""
		rm.DiffAddLines = 0
		rm.DiffDelLines = 0
		rm.DiffStatsReady = false
		rm.Branches = nil
		rm.Stashes = nil
		rm.ActionBusy = false
		rebuildGitReviewDerivedLists(rm)
	}
	if rm.DiffLayout != editor.DiffSplit && rm.DiffLayout != editor.DiffUnified {
		rm.DiffLayout = editor.DiffSplit
	}
	if rm.FileListPercent < 12 || rm.FileListPercent > 55 {
		rm.FileListPercent = 25
	}
	m.refreshGitReviewAsync(target)
	m.loadGitReviewMetaAsync(target)
	m.bumpOverlayVisibility(&m.gitRev)
}

func (m *Module) refreshGitReviewAsync(folderPath string) {
	g := m.ensureGitUI()
	rm := &g.Review
	target := strings.TrimSpace(folderPath)
	if target == "" {
		rm.LoadingStatus = false
		rm.Status = gitops.RepoStatus{}
		rebuildGitReviewDerivedLists(rm)
		return
	}

	if m.isDemo() {
		st := m.seedDemoGitRepoStatus(target)
		rm.LoadingStatus = false
		rm.StatusErr = ""
		rm.Status = st
		rm.RepoRoot = st.RepoRoot
		rebuildGitReviewDerivedLists(rm)
		m.updateGitCacheFromStatus(target, st)
		m.ensureReviewSelectionAndLoadDiff()
		return
	}

	rm.LoadingStatus = true
	rm.StatusErr = ""
	type resPack struct {
		st  gitops.RepoStatus
		err error
	}
	uistore.RunLatest(
		&g.ReviewRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) resPack {
			runCtx, cancel := context.WithTimeout(ctx, gitops.DefaultCommandTimeout)
			defer cancel()
			st, err := gitops.DetectRepoStatus(runCtx, target)
			if err == nil {
				g.refreshIgnoreIndex(st)
			}
			return resPack{st: st, err: err}
		},
		func(res resPack) {
			cur := m.ensureGitUI()
			curRev := &cur.Review
			curRev.LoadingStatus = false
			if res.err != nil {
				curRev.StatusErr = res.err.Error()
				m.bumpFromAsync(&m.gitRev)
				return
			}
			curRev.StatusErr = ""
			curRev.Status = res.st
			curRev.RepoRoot = res.st.RepoRoot
			rebuildGitReviewDerivedLists(curRev)
			m.updateGitCacheFromStatus(target, res.st)
			m.ensureReviewSelectionAndLoadDiff()
			m.bumpFromAsync(&m.gitRev)
		},
	)
}

func (m *Module) updateGitCacheFromStatus(folderPath string, st gitops.RepoStatus) {
	g := m.ensureGitUI()
	now := time.Now()
	entry := newGitFolderCacheEntry(folderPath, st, now)
	g.statusMu.Lock()
	if k := normalizeGitFolderKey(folderPath); k != "" {
		g.StatusCache[k] = entry
	}
	if st.RepoRoot != "" {
		if rk := normalizeGitFolderKey(st.RepoRoot); rk != "" {
			g.StatusCache[rk] = entry
		}
	}
	g.statusMu.Unlock()
}

func (m *Module) ensureReviewSelectionAndLoadDiff() {
	g := m.ensureGitUI()
	rm := &g.Review
	if !rm.Status.IsRepo || len(rm.Status.Changes) == 0 {
		rm.SelectedRelPath = ""
		rm.SelectedStaged = false
		rm.DiffViewer = nil
		rm.DiffOldText = ""
		rm.DiffNewText = ""
		rm.DiffUnified = ""
		rm.DiffAddLines = 0
		rm.DiffDelLines = 0
		rm.DiffLoading = false
		rm.DiffErr = ""
		return
	}

	found := false
	for _, ch := range rm.Status.Changes {
		if ch.RelPath == rm.SelectedRelPath && ch.Staged == rm.SelectedStaged {
			found = true
			break
		}
	}
	if !found {
		pick := rm.Status.Changes[0]
		for _, ch := range rm.Status.Changes {
			if !ch.Staged {
				pick = ch
				break
			}
		}
		rm.SelectedRelPath = pick.RelPath
		rm.SelectedStaged = pick.Staged
	}
	m.loadGitReviewDiffAsync(rm.SelectedRelPath, rm.SelectedStaged)
}

func (m *Module) selectGitReviewFile(relPath string, staged bool) {
	g := m.ensureGitUI()
	rm := &g.Review
	rm.SelectedRelPath = relPath
	rm.SelectedStaged = staged
	rm.DiffHunks = nil
	rm.DiffHunksPath = ""
	rm.DiffHunksStaged = false
	m.loadGitReviewDiffAsync(relPath, staged)
	m.gitRev.Bump()
}

func (m *Module) loadGitReviewDiffAsync(relPath string, staged bool) {
	g := m.ensureGitUI()
	rm := &g.Review
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	rm.DiffHunks = nil
	rm.DiffHunksPath = ""
	rm.DiffHunksStaged = false
	if repoDir == "" || strings.TrimSpace(relPath) == "" {
		rm.DiffViewer = nil
		rm.DiffLoading = false
		return
	}

	if m.isDemo() {
		oldTxt, newTxt := buildDemoFileDiffTexts(relPath)
		rm.DiffLoading = false
		rm.DiffErr = ""
		rm.DiffOldText = oldTxt
		rm.DiffNewText = newTxt
		rm.DiffUnified = ""
		m.applyReviewDiffBuffers(relPath, oldTxt, newTxt)
		return
	}

	rm.DiffLoading = true
	rm.DiffErr = ""
	type diffRes struct {
		oldText string
		newText string
		unified string
		err     error
	}
	uistore.RunLatest(
		&g.DiffRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) diffRes {
			runCtx, cancel := context.WithTimeout(ctx, gitops.DefaultCommandTimeout)
			defer cancel()
			o, n, u, err := gitops.FileDiff(runCtx, repoDir, relPath, staged)
			return diffRes{oldText: o, newText: n, unified: u, err: err}
		},
		func(res diffRes) {
			cur := m.ensureGitUI()
			curRev := &cur.Review
			if curRev.SelectedRelPath != relPath || curRev.SelectedStaged != staged {
				return
			}
			curRev.DiffLoading = false
			if res.err != nil {
				curRev.DiffErr = res.err.Error()
				curRev.DiffViewer = nil
				curRev.DiffHunks = nil
				curRev.DiffHunksPath = ""
				curRev.DiffHunksStaged = false
				m.bumpFromAsync(&m.gitRev)
				return
			}
			curRev.DiffErr = ""
			curRev.DiffOldText = res.oldText
			curRev.DiffNewText = res.newText
			curRev.DiffUnified = res.unified
			_, curRev.DiffHunks = gitops.ParseUnifiedDiffHunks(res.unified)
			curRev.DiffHunksPath = relPath
			curRev.DiffHunksStaged = staged
			m.applyReviewDiffBuffers(relPath, res.oldText, res.newText)
			m.bumpFromAsync(&m.gitRev)
		},
	)
}

func (m *Module) applyReviewDiffBuffers(relPath, oldText, newText string) {
	g := m.ensureGitUI()
	rm := &g.Review
	oldBuf := editor.NewBuffer(oldText)
	newBuf := editor.NewBuffer(newText)
	lang := resolveEditorLanguage(filepath.Base(relPath), firstNonEmpty(newText, oldText))
	oldBuf.SetLanguage(lang)
	newBuf.SetLanguage(lang)
	ds := &editor.DiffState{
		Old:      oldBuf,
		New:      newBuf,
		Layout:   rm.DiffLayout,
		Editable: false,
		Wrap:     rm.DiffSoftWrap,
	}
	rm.DiffViewer = ds
	rm.DiffAddLines, rm.DiffDelLines = ds.Stats()
	rm.DiffStatsReady = !ds.Comparing()
}

func buildDemoFileDiffTexts(relPath string) (string, string) {
	oldTxt := strings.Join([]string{
		"package ui",
		"",
		"func (m *Module) launchBatchAgentTasks(projectID, agentID string, titles []string) error {",
		"\tfor _, title := range titles {",
		"\t\t_, err := m.openEmbeddedTerminal(host.TerminalLaunchRequest{Title: title, ProjectID: projectID, AgentID: agentID})",
		"\t\tif err != nil {",
		"\t\t\treturn err",
		"\t\t}",
		"\t}",
		"\treturn nil",
		"}",
	}, "\n")
	newTxt := strings.Join([]string{
		"package ui",
		"",
		"import gitops \"agent_deck/internal/drivers/git\"",
		"",
		"func (m *Module) launchBatchAgentTasks(projectID, agentID string, titles []string, useWorktree bool) error {",
		"\tfor idx, title := range titles {",
		"\t\tcmd := gitops.BuildAgentPromptCommand(agentID, title)",
		"\t\tportOffset := (idx + 1) * 10",
		"\t\t_, err := m.launchIsolatedAgentTask(projectID, agentID, title, cmd, useWorktree, portOffset)",
		"\t\tif err != nil {",
		"\t\t\treturn err",
		"\t\t}",
		"\t}",
		"\treturn nil",
		"}",
	}, "\n")
	if strings.HasSuffix(strings.ToLower(relPath), ".md") {
		return "", "# Worktree Workflow\n\n- Isolated sibling directory: `<repo>_worktrees/<branch>`\n- Automatic `.env*` copy & `PORT` offset\n"
	}
	return oldTxt, newTxt
}

func (m *Module) stageGitFilesAsync(relPaths ...string) {
	g := m.ensureGitUI()
	rm := &g.Review
	if rm.ActionBusy {
		return
	}
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	if repoDir == "" {
		return
	}
	if m.isDemo() {
		for i := range rm.Status.Changes {
			if len(relPaths) == 0 || gitContainsString(relPaths, rm.Status.Changes[i].RelPath) {
				rm.Status.Changes[i].Staged = true
				if rm.Status.Changes[i].Code == "U" {
					rm.Status.Changes[i].Code = "A"
				}
			}
		}
		rebuildGitReviewDerivedLists(rm)
		m.updateGitCacheFromStatus(rm.FolderPath, rm.Status)
		m.gitRev.Bump()
		return
	}

	rm.ActionBusy = true
	rm.ActionErr = ""
	m.gitRev.Bump()
	pathsCopy := append([]string(nil), relPaths...)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		defer cancel()
		err := gitops.StageFiles(ctx, repoDir, pathsCopy...)
		m.updateUI(func() {
			cur := m.ensureGitUI()
			cur.Review.ActionBusy = false
			if err != nil {
				cur.Review.ActionErr = err.Error()
				m.bumpFromAsync(&m.gitRev)
				m.toast(i18n.T("t_git_review_toast_stage_failed"), err.Error(), "error")
				return
			}
			m.refreshGitReviewAsync(cur.Review.FolderPath)
			m.bumpFromAsync(&m.gitRev)
		})
	}()
}

func (m *Module) unstageGitFilesAsync(relPaths ...string) {
	g := m.ensureGitUI()
	rm := &g.Review
	if rm.ActionBusy {
		return
	}
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	if repoDir == "" {
		return
	}
	if m.isDemo() {
		for i := range rm.Status.Changes {
			if len(relPaths) == 0 || gitContainsString(relPaths, rm.Status.Changes[i].RelPath) {
				rm.Status.Changes[i].Staged = false
			}
		}
		rebuildGitReviewDerivedLists(rm)
		m.updateGitCacheFromStatus(rm.FolderPath, rm.Status)
		m.gitRev.Bump()
		return
	}

	rm.ActionBusy = true
	rm.ActionErr = ""
	m.gitRev.Bump()
	pathsCopy := append([]string(nil), relPaths...)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		defer cancel()
		err := gitops.UnstageFiles(ctx, repoDir, pathsCopy...)
		m.updateUI(func() {
			cur := m.ensureGitUI()
			cur.Review.ActionBusy = false
			if err != nil {
				cur.Review.ActionErr = err.Error()
				m.bumpFromAsync(&m.gitRev)
				m.toast(i18n.T("t_git_review_toast_unstage_failed"), err.Error(), "error")
				return
			}
			m.refreshGitReviewAsync(cur.Review.FolderPath)
			m.bumpFromAsync(&m.gitRev)
		})
	}()
}

func (m *Module) confirmAndRevertGitFile(ch gitops.FileChange) {
	msgKey := "t_git_review_confirm_revert_msg"
	if ch.Code == "U" {
		msgKey = "t_git_review_confirm_revert_untracked_msg"
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_git_review_confirm_revert_title"),
		Message:      i18n.Tf(msgKey, i18n.Args{"file": ch.RelPath}),
		ConfirmLabel: i18n.T("t_git_review_confirm_revert_ok"),
		Danger:       true,
		OnConfirm: func() {
			m.revertGitFileAsync(ch.RelPath, ch.Code == "U")
		},
	})
}

func (m *Module) revertGitFileAsync(relPath string, isUntracked bool) {
	g := m.ensureGitUI()
	rm := &g.Review
	if rm.ActionBusy {
		return
	}
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	if repoDir == "" {
		return
	}
	if m.isDemo() {
		kept := make([]gitops.FileChange, 0, len(rm.Status.Changes))
		for _, ch := range rm.Status.Changes {
			if ch.RelPath == relPath && !ch.Staged {
				continue
			}
			kept = append(kept, ch)
		}
		rm.Status.Changes = kept
		rm.Status.Clean = len(kept) == 0
		rebuildGitReviewDerivedLists(rm)
		m.updateGitCacheFromStatus(rm.FolderPath, rm.Status)
		m.ensureReviewSelectionAndLoadDiff()
		m.toast(i18n.T("t_git_review_toast_revert_done"), relPath, "info")
		return
	}

	rm.ActionBusy = true
	rm.ActionErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		defer cancel()
		err := gitops.RevertFile(ctx, repoDir, relPath, isUntracked)
		m.updateUI(func() {
			cur := m.ensureGitUI()
			cur.Review.ActionBusy = false
			if err != nil {
				cur.Review.ActionErr = err.Error()
				m.bumpFromAsync(&m.gitRev)
				m.toast(i18n.T("t_git_review_toast_revert_failed"), err.Error(), "error")
				return
			}
			m.toast(i18n.T("t_git_review_toast_revert_done"), relPath, "info")
			m.refreshGitReviewAsync(cur.Review.FolderPath)
			m.bumpFromAsync(&m.gitRev)
		})
	}()
}

func (m *Module) commitGitChangesAsync() {
	g := m.ensureGitUI()
	rm := &g.Review
	if rm.Committing || rm.ActionBusy {
		return
	}
	msg := strings.TrimSpace(rm.CommitMessage)
	if msg == "" {
		rm.ActionErr = i18n.T("t_git_review_err_msg_empty")
		m.gitRev.Bump()
		return
	}
	if rm.Status.StagedCount() == 0 {
		rm.ActionErr = i18n.T("t_git_review_err_nothing_staged")
		m.gitRev.Bump()
		return
	}
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	if repoDir == "" {
		return
	}
	if m.isDemo() {
		kept := make([]gitops.FileChange, 0, len(rm.Status.Changes))
		for _, ch := range rm.Status.Changes {
			if !ch.Staged {
				kept = append(kept, ch)
			}
		}
		rm.Status.Changes = kept
		rm.Status.Clean = len(kept) == 0
		rm.Status.Ahead++
		rm.CommitMessage = ""
		rm.ActionErr = ""
		rebuildGitReviewDerivedLists(rm)
		m.updateGitCacheFromStatus(rm.FolderPath, rm.Status)
		m.ensureReviewSelectionAndLoadDiff()
		m.toast(i18n.T("t_git_review_toast_committed"), msg, "success")
		return
	}

	rm.Committing = true
	rm.ActionErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.LongCommandTimeout)
		defer cancel()
		sha, err := gitops.Commit(ctx, repoDir, msg)
		m.updateUI(func() {
			cur := m.ensureGitUI()
			cur.Review.Committing = false
			if err != nil {
				cur.Review.ActionErr = err.Error()
				m.bumpFromAsync(&m.gitRev)
				m.toast(i18n.T("t_git_review_toast_commit_failed"), err.Error(), "error")
				return
			}
			cur.Review.CommitMessage = ""
			cur.Review.ActionErr = ""
			desc := msg
			if sha != "" {
				desc = sha + " · " + msg
			}
			m.toast(i18n.T("t_git_review_toast_committed"), desc, "success")
			m.refreshGitReviewAsync(cur.Review.FolderPath)
			m.refreshOpenTabsGitHeadDiffBase(repoDir)
			if cur.Worktree.Open {
				m.refreshWorktreeListAsync(cur.Worktree.FolderPath)
			}
			m.bumpFromAsync(&m.gitRev)
		})
	}()
}

// generateAICommitMessageAsync requests a Conventional Commit summary from the local gateway
// when available, or gracefully falls back to rule-based generation from the changed file list.
func (m *Module) generateAICommitMessageAsync() {
	g := m.ensureGitUI()
	rm := &g.Review
	if rm.GeneratingAI || len(rm.Status.Changes) == 0 {
		return
	}

	changesCopy := append([]gitops.FileChange(nil), rm.Status.Changes...)
	diffSnippet := strings.TrimSpace(rm.DiffUnified)
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	selectedRel := strings.TrimSpace(rm.SelectedRelPath)
	selectedStaged := rm.SelectedStaged
	if len(diffSnippet) > 4096 {
		diffSnippet = diffSnippet[:4096]
	}

	cfg := m.cfg()
	gwRunning := !m.isDemo() && m.isGatewayRunning()
	gwAddr := m.gatewayClientAddr()
	gwKey := m.gatewayClientKey()
	aiModel := ""
	if gwRunning {
		for _, up := range cfg.Gateway.Upstreams {
			if up.Enabled && strings.TrimSpace(up.BaseURL) != "" {
				aiModel = firstNonEmpty(up.DefaultModel, gitFirstString(up.Models), "gpt-4o-mini")
				break
			}
		}
	}

	rm.GeneratingAI = true
	rm.ActionErr = ""

	type aiResult struct {
		msg    string
		usedAI bool
	}
	uistore.RunLatest(
		&g.AIMsgRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) aiResult {
			fallback := buildRuleBasedCommitMessage(changesCopy)
			if !gwRunning || aiModel == "" {
				return aiResult{msg: fallback, usedAI: false}
			}
			aiCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			snippet := diffSnippet
			if snippet == "" && repoDir != "" && selectedRel != "" {
				if _, _, u, err := gitops.FileDiff(aiCtx, repoDir, selectedRel, selectedStaged); err == nil {
					snippet = strings.TrimSpace(u)
					if len(snippet) > 4096 {
						snippet = snippet[:4096]
					}
				}
			}
			generated, err := requestGatewayCommitMessage(aiCtx, gwAddr, gwKey, aiModel, changesCopy, snippet)
			if err != nil || strings.TrimSpace(generated) == "" {
				return aiResult{msg: fallback, usedAI: false}
			}
			return aiResult{msg: generated, usedAI: true}
		},
		func(res aiResult) {
			cur := m.ensureGitUI()
			cur.Review.GeneratingAI = false
			if res.msg != "" {
				cur.Review.CommitMessage = res.msg
				if res.usedAI {
					m.toast(i18n.T("t_git_review_toast_ai_done"), res.msg, "success")
				} else {
					m.toast(i18n.T("t_git_review_toast_ai_fallback"), res.msg, "info")
				}
			}
			m.bumpFromAsync(&m.gitRev)
		},
	)
}

func requestGatewayCommitMessage(ctx context.Context, addr, apiKey, model string, changes []gitops.FileChange, diffSnippet string) (string, error) {
	var summary strings.Builder
	summary.WriteString("Changed files:\n")
	limit := len(changes)
	if limit > 30 {
		limit = 30
	}
	for i := 0; i < limit; i++ {
		ch := changes[i]
		stageTag := "unstaged"
		if ch.Staged {
			stageTag = "staged"
		}
		summary.WriteString(fmt.Sprintf("- [%s/%s] %s (+%d -%d)\n", ch.Code, stageTag, ch.RelPath, ch.AddedLines, ch.RemovedLines))
	}
	if diffSnippet != "" {
		summary.WriteString("\nSelected diff excerpt:\n")
		summary.WriteString(diffSnippet)
	}

	payload := map[string]any{
		"model":       model,
		"temperature": 0.2,
		"max_tokens":  100,
		"messages": []map[string]string{
			{
				"role":    "system",
				"content": "You generate a single concise Conventional Commit message line (<=72 chars, e.g. feat(scope): summary). Output only the commit message with no quotes or markdown.",
			},
			{
				"role":    "user",
				"content": summary.String(),
			},
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/chat/completions", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("gateway HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", err
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		return "", fmt.Errorf("empty gateway response")
	}
	return cleanGeneratedCommitLine(parsed.Choices[0].Message.Content), nil
}

func cleanGeneratedCommitLine(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	for _, ln := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "```") {
			continue
		}
		t = strings.Trim(t, "`\"'")
		if t != "" {
			return t
		}
	}
	return ""
}

// buildRuleBasedCommitMessage synthesizes a clean Conventional Commit suggestion from file changes.
func buildRuleBasedCommitMessage(changes []gitops.FileChange) string {
	if len(changes) == 0 {
		return "chore: update workspace files"
	}
	active := make([]gitops.FileChange, 0, len(changes))
	for _, ch := range changes {
		if ch.Staged {
			active = append(active, ch)
		}
	}
	if len(active) == 0 {
		active = changes
	}

	seen := map[string]bool{}
	var paths []string
	addedCnt, modCnt, delCnt := 0, 0, 0
	allDocs, allTests, allConfig := true, true, true
	scopeFreq := map[string]int{}

	for _, ch := range active {
		if seen[ch.RelPath] {
			continue
		}
		seen[ch.RelPath] = true
		paths = append(paths, ch.RelPath)
		switch ch.Code {
		case "A", "U":
			addedCnt++
		case "D":
			delCnt++
		default:
			modCnt++
		}
		low := strings.ToLower(ch.RelPath)
		ext := strings.ToLower(path.Ext(low))
		if ext != ".md" && ext != ".txt" && !strings.HasPrefix(low, "docs/") {
			allDocs = false
		}
		if !strings.Contains(low, "_test.") && !strings.Contains(low, ".test.") && !strings.Contains(low, ".spec.") {
			allTests = false
		}
		if ext != ".json" && ext != ".toml" && ext != ".yaml" && ext != ".yml" && ext != ".env" && !strings.HasSuffix(low, "go.mod") {
			allConfig = false
		}
		if sc := inferCommitScope(ch.RelPath); sc != "" {
			scopeFreq[sc]++
		}
	}

	commitType := "chore"
	switch {
	case allDocs:
		commitType = "docs"
	case allTests:
		commitType = "test"
	case allConfig:
		commitType = "chore"
	case addedCnt > 0 && modCnt == 0 && delCnt == 0:
		commitType = "feat"
	case delCnt > 0 && addedCnt == 0 && modCnt == 0:
		commitType = "refactor"
	case addedCnt > modCnt:
		commitType = "feat"
	default:
		commitType = "refactor"
	}

	bestScope := ""
	bestCnt := 0
	scopeKeys := make([]string, 0, len(scopeFreq))
	for k := range scopeFreq {
		scopeKeys = append(scopeKeys, k)
	}
	sort.Strings(scopeKeys)
	for _, k := range scopeKeys {
		if scopeFreq[k] > bestCnt {
			bestCnt = scopeFreq[k]
			bestScope = k
		}
	}

	prefix := commitType
	if bestScope != "" {
		prefix += "(" + bestScope + ")"
	}

	if len(paths) == 1 {
		base := path.Base(paths[0])
		verb := "update"
		switch active[0].Code {
		case "A", "U":
			verb = "add"
		case "D":
			verb = "remove"
		case "R":
			verb = "rename"
		}
		return fmt.Sprintf("%s: %s %s", prefix, verb, base)
	}

	var parts []string
	if addedCnt > 0 {
		parts = append(parts, fmt.Sprintf("add %d", addedCnt))
	}
	if modCnt > 0 {
		parts = append(parts, fmt.Sprintf("update %d", modCnt))
	}
	if delCnt > 0 {
		parts = append(parts, fmt.Sprintf("remove %d", delCnt))
	}
	return fmt.Sprintf("%s: %s files (%s)", prefix, strings.Join(parts, ", "), path.Base(paths[0]))
}

func inferCommitScope(relPath string) string {
	clean := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/"), "./")
	segs := strings.Split(clean, "/")
	for _, seg := range segs {
		low := strings.ToLower(seg)
		if low == "" || low == "app" || low == "src" || low == "internal" || low == "pkg" || low == "cmd" || strings.Contains(low, ".") {
			continue
		}
		return low
	}
	return ""
}

// --- Worktree Manager Modal Lifecycle ---

// OpenWorktreeManagerModal opens the Git Worktree manager dialog for folderPath.
func (m *Module) OpenWorktreeManagerModal(folderPath string) {
	target := m.resolveFallbackGitFolder(folderPath)
	g := m.ensureGitUI()
	wm := &g.Worktree
	changedFolder := !sameGitPath(wm.FolderPath, target)
	wm.Open = true
	wm.FolderPath = target
	wm.ErrMsg = ""
	if changedFolder {
		wm.RepoRoot = ""
		wm.Worktrees = nil
		wm.LastMerge = nil
		wm.LastMergeErr = ""
		wm.CreateOpen = false
	}
	if wm.NewPortOffsetStr == "" {
		wm.NewPortOffsetStr = "10"
	}
	m.refreshWorktreeListAsync(target)
	m.bumpOverlayVisibility(&m.gitRev)
}

func (m *Module) refreshWorktreeListAsync(folderPath string) {
	g := m.ensureGitUI()
	wm := &g.Worktree
	target := strings.TrimSpace(folderPath)
	if target == "" {
		wm.Loading = false
		wm.Worktrees = nil
		return
	}

	if m.isDemo() {
		root := target
		if root == "" {
			root = `D:\code\ssx\agent_deck`
		}
		wt1, _, _ := gitops.ComputeWorktreePath(root, "feat/stream_export")
		wt2, _, _ := gitops.ComputeWorktreePath(root, "fix/gateway_retry")
		wm.Loading = false
		wm.ErrMsg = ""
		wm.RepoRoot = root
		wm.Worktrees = []gitops.WorktreeInfo{
			{
				Path:         root,
				Branch:       "main",
				HeadSHA:      "a94f21c",
				IsMain:       true,
				ChangedFiles: 0,
				Clean:        true,
			},
			{
				Path:         wt1,
				Branch:       "feat/stream_export",
				HeadSHA:      "c81e04b",
				IsMain:       false,
				ChangedFiles: 4,
				AddedLines:   142,
				RemovedLines: 28,
				Clean:        false,
			},
			{
				Path:         wt2,
				Branch:       "fix/gateway_retry",
				HeadSHA:      "d42b19a",
				IsMain:       false,
				ChangedFiles: 1,
				AddedLines:   19,
				RemovedLines: 6,
				Clean:        false,
			},
		}
		return
	}

	wm.Loading = true
	wm.ErrMsg = ""
	type wtListRes struct {
		list []gitops.WorktreeInfo
		err  error
	}
	uistore.RunLatest(
		&g.WorktreeRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) wtListRes {
			runCtx, cancel := context.WithTimeout(ctx, gitops.LongCommandTimeout)
			defer cancel()
			list, err := gitops.ListWorktrees(runCtx, target)
			return wtListRes{list: list, err: err}
		},
		func(res wtListRes) {
			cur := m.ensureGitUI()
			curWT := &cur.Worktree
			curWT.Loading = false
			if res.err != nil {
				curWT.ErrMsg = res.err.Error()
				m.bumpFromAsync(&m.gitRev)
				return
			}
			curWT.ErrMsg = ""
			curWT.Worktrees = res.list
			for _, wt := range res.list {
				if wt.IsMain {
					curWT.RepoRoot = wt.Path
					break
				}
			}
			if curWT.RepoRoot == "" {
				curWT.RepoRoot = target
			}
			m.bumpFromAsync(&m.gitRev)
		},
	)
}

func (m *Module) createWorktreeFromModalAsync(openTerminal bool) {
	g := m.ensureGitUI()
	wm := &g.Worktree
	if wm.Busy {
		return
	}
	branch := gitops.SanitizeBranchName(wm.NewBranch)
	if branch == "" {
		wm.ErrMsg = i18n.T("t_git_wt_err_branch_required")
		return
	}
	repoDir := firstNonEmpty(wm.RepoRoot, wm.FolderPath)
	if repoDir == "" {
		return
	}
	portOffset, _ := strconv.Atoi(strings.TrimSpace(wm.NewPortOffsetStr))
	if portOffset < 0 {
		portOffset = 0
	}
	copyEnv := wm.NewCopyEnv
	baseRef := strings.TrimSpace(wm.NewBaseRef)

	if m.isDemo() {
		wtPath, wtUnix, _ := gitops.ComputeWorktreePath(repoDir, branch)
		created := gitops.WorktreeInfo{
			Path:        wtPath,
			WSLUnixPath: wtUnix,
			Branch:      branch,
			HeadSHA:     "e19f02a",
			Clean:       true,
		}
		wm.Worktrees = append(wm.Worktrees, created)
		wm.NewBranch = ""
		wm.NewBaseRef = ""
		wm.CreateOpen = false
		wm.ErrMsg = ""
		m.toast(i18n.T("t_git_wt_toast_created"), branch, "success")
		if openTerminal {
			m.openWorktreeInTerminal(created, portOffset, nil)
		}
		return
	}

	wm.Busy = true
	wm.ErrMsg = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.LongCommandTimeout)
		defer cancel()
		res, err := gitops.CreateWorktree(ctx, gitops.CreateWorktreeOptions{
			RepoDir:    repoDir,
			Branch:     branch,
			BaseRef:    baseRef,
			CopyEnv:    copyEnv,
			PortOffset: portOffset,
		})
		m.updateUI(func() {
			cur := m.ensureGitUI()
			curWT := &cur.Worktree
			curWT.Busy = false
			if err != nil {
				curWT.ErrMsg = err.Error()
				m.bumpFromAsync(&m.gitRev)
				m.toast(i18n.T("t_git_wt_toast_create_failed"), err.Error(), "error")
				return
			}
			curWT.NewBranch = ""
			curWT.NewBaseRef = ""
			curWT.CreateOpen = false
			curWT.ErrMsg = ""
			m.toast(i18n.T("t_git_wt_toast_created"), res.Branch+" · "+res.WorktreePath, "success")
			m.refreshWorktreeListAsync(curWT.FolderPath)
			if openTerminal {
				m.openWorktreeInTerminal(gitops.WorktreeInfo{
					Path:        res.WorktreePath,
					WSLUnixPath: res.WSLUnixPath,
					Branch:      res.Branch,
				}, portOffset, res.ExtraEnv)
			}
			m.bumpFromAsync(&m.gitRev)
		})
	}()
}

func (m *Module) openWorktreeInTerminal(wt gitops.WorktreeInfo, portOffset int, extraEnv map[string]string) {
	if len(m.term.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	repoRoot := firstNonEmpty(m.ensureGitUI().Worktree.RepoRoot, m.ensureGitUI().Worktree.FolderPath, wt.Path)
	isWSL := wt.WSLUnixPath != "" || envscan.IsWSLPath(wt.Path)
	distro := ""
	workDir := wt.Path
	if d, u, ok := envscan.ToWSLUnixPath(wt.Path); ok {
		isWSL = true
		distro = d
		workDir = u
	} else if wt.WSLUnixPath != "" {
		isWSL = true
		workDir = wt.WSLUnixPath
	}

	var prof termkit.Profile
	if isWSL {
		for _, p := range m.term.Profiles {
			if p.Kind == "wsl" && (distro == "" || strings.EqualFold(p.Distro, distro)) {
				prof = p
				break
			}
		}
	}
	if prof.ID == "" {
		prof = m.defaultTerminalProfile()
	}
	env := m.findEnvForProfile(prof, distro)
	if prof.Kind == "wsl" && !strings.HasPrefix(workDir, "/") {
		if conv, ok := termkit.WindowsToWSLPath(workDir); ok {
			workDir = conv
			isWSL = true
		}
	}

	projID := m.matchProjectIDByDir(repoRoot)
	title := firstNonEmpty(wt.Branch, filepath.Base(wt.Path))
	sess, err := m.openEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:             "WT · " + title,
		WorkDir:           workDir,
		Env:               env,
		ExtraEnv:          extraEnv,
		ProfileID:         prof.ID,
		ProjectID:         projID,
		StayInCurrentView: true,
	})
	if err != nil {
		m.toast(i18n.T("t_git_wt_toast_term_failed"), i18n.FormatError(err), "error")
		return
	}
	assignedPort := 0
	if pStr := extraEnv["PORT"]; pStr != "" {
		assignedPort, _ = strconv.Atoi(pStr)
	}
	m.bindSessionWorktree(sess.ID, repoRoot, wt.Path, wt.WSLUnixPath, wt.Branch, portOffset, assignedPort, isWSL, distro)
	m.codeWS.ActiveTermID = sess.ID
	m.ensureGitUI().Worktree.Open = false
	m.bumpOverlayVisibility(&m.gitRev, &m.termRev, &m.dockRev, &m.canvasRev)
}

func (m *Module) mergeWorktreeBranchAsync(wt gitops.WorktreeInfo) {
	g := m.ensureGitUI()
	wm := &g.Worktree
	if wm.Busy || wt.IsMain || strings.TrimSpace(wt.Branch) == "" {
		return
	}
	repoDir := firstNonEmpty(wm.RepoRoot, wm.FolderPath)
	if repoDir == "" {
		return
	}
	if m.isDemo() {
		mr := gitops.MergeResult{
			Merged:       true,
			TargetBranch: "main",
			SourceBranch: wt.Branch,
			Summary:      "Merge made by the 'ort' strategy.",
		}
		wm.LastMerge = &mr
		wm.LastMergeErr = ""
		m.toast(i18n.T("t_git_wt_toast_merged"), wt.Branch+" -> main", "success")
		return
	}

	wm.Busy = true
	wm.LastMerge = nil
	wm.LastMergeErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.LongCommandTimeout)
		defer cancel()
		mr, err := gitops.MergeWorktreeBranch(ctx, repoDir, wt.Branch)
		m.updateUI(func() {
			cur := m.ensureGitUI()
			curWT := &cur.Worktree
			curWT.Busy = false
			mrCopy := mr
			curWT.LastMerge = &mrCopy
			if err != nil {
				curWT.LastMergeErr = err.Error()
				m.bumpFromAsync(&m.gitRev)
				m.toast(i18n.T("t_git_wt_toast_merge_failed"), err.Error(), "error")
				m.refreshGitStatusAsync(repoDir, true)
				return
			}
			curWT.LastMergeErr = ""
			m.toast(i18n.T("t_git_wt_toast_merged"), mr.SourceBranch+" -> "+mr.TargetBranch, "success")
			m.refreshWorktreeListAsync(curWT.FolderPath)
			m.refreshGitStatusAsync(repoDir, true)
			m.bumpFromAsync(&m.gitRev)
		})
	}()
}

func (m *Module) confirmAndRemoveWorktree(wt gitops.WorktreeInfo, deleteBranch bool) {
	if wt.IsMain {
		return
	}
	var msg string
	if !wt.Clean && wt.ChangedFiles > 0 {
		msg = i18n.Tf("t_git_wt_confirm_remove_dirty_msg", i18n.Args{
			"branch": wt.Branch,
			"count":  wt.ChangedFiles,
			"path":   m.maskPath(wt.Path),
		})
	} else {
		msg = i18n.Tf("t_git_wt_confirm_remove_msg", i18n.Args{
			"branch": wt.Branch,
			"path":   m.maskPath(wt.Path),
		})
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_git_wt_confirm_remove_title"),
		Message:      msg,
		ConfirmLabel: i18n.T("t_git_wt_confirm_remove_ok"),
		Danger:       true,
		OnConfirm: func() {
			m.removeWorktreeAsync(wt, deleteBranch)
		},
	})
}

func (m *Module) removeWorktreeAsync(wt gitops.WorktreeInfo, deleteBranch bool) {
	g := m.ensureGitUI()
	wm := &g.Worktree
	if wm.Busy {
		return
	}
	repoDir := firstNonEmpty(wm.RepoRoot, wm.FolderPath)
	if repoDir == "" {
		return
	}
	if m.isDemo() {
		kept := make([]gitops.WorktreeInfo, 0, len(wm.Worktrees))
		for _, item := range wm.Worktrees {
			if !sameGitPath(item.Path, wt.Path) {
				kept = append(kept, item)
			}
		}
		wm.Worktrees = kept
		m.toast(i18n.T("t_git_wt_toast_removed"), wt.Branch, "info")
		return
	}

	wm.Busy = true
	wm.ErrMsg = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.LongCommandTimeout)
		defer cancel()
		err := gitops.RemoveWorktree(ctx, repoDir, wt.Path, deleteBranch)
		m.updateUI(func() {
			cur := m.ensureGitUI()
			curWT := &cur.Worktree
			curWT.Busy = false
			if err != nil {
				curWT.ErrMsg = err.Error()
				m.bumpFromAsync(&m.gitRev)
				m.toast(i18n.T("t_git_wt_toast_remove_failed"), err.Error(), "error")
				return
			}
			for sessID, b := range cur.SessionWorktrees {
				if sameGitPath(b.WorktreePath, wt.Path) {
					delete(cur.SessionWorktrees, sessID)
				}
			}
			m.toast(i18n.T("t_git_wt_toast_removed"), wt.Branch, "success")
			m.refreshWorktreeListAsync(curWT.FolderPath)
			m.bumpFromAsync(&m.gitRev)
		})
	}()
}

// --- Session <-> Worktree Metadata Binding ---

func (m *Module) bindSessionWorktree(sessID, repoRoot, wtPath, wslUnixPath, branch string, portOffset, assignedPort int, isWSL bool, distro string) {
	if strings.TrimSpace(sessID) == "" || strings.TrimSpace(wtPath) == "" {
		return
	}
	g := m.ensureGitUI()
	g.SessionWorktrees[sessID] = sessionWorktreeBinding{
		RepoRoot:       repoRoot,
		WorktreePath:   wtPath,
		WSLUnixPath:    wslUnixPath,
		WorktreeBranch: branch,
		PortOffset:     portOffset,
		AssignedPort:   assignedPort,
		IsWSL:          isWSL,
		WSLDistro:      distro,
	}
}

func (m *Module) sessionWorktreeInfo(sess *embeddedTermSession) (sessionWorktreeBinding, bool) {
	if sess == nil || m.gitUI == nil {
		return sessionWorktreeBinding{}, false
	}
	b, ok := m.gitUI.SessionWorktrees[sess.ID]
	if !ok || b.WorktreePath == "" {
		return sessionWorktreeBinding{}, false
	}
	return b, true
}

func (m *Module) activeTerminalCountForWorktree(wt gitops.WorktreeInfo) int {
	n := 0
	for _, s := range m.term.Sessions {
		if s == nil || !s.hasRunningPane() {
			continue
		}
		if b, ok := m.sessionWorktreeInfo(s); ok {
			if sameGitPath(b.WorktreePath, wt.Path) || (wt.WSLUnixPath != "" && b.WSLUnixPath == wt.WSLUnixPath) {
				n++
				continue
			}
		}
		if ap := s.activePane(); ap != nil {
			dir := ap.currentDir()
			if dir != "" && (sameGitPath(dir, wt.Path) || (wt.WSLUnixPath != "" && strings.TrimRight(dir, "/") == strings.TrimRight(wt.WSLUnixPath, "/"))) {
				n++
			}
		}
	}
	return n
}

func (m *Module) hasGitWorkspaceModalOpen() bool {
	return m.gitUI != nil && (m.gitUI.Review.Open || m.gitUI.Worktree.Open || m.gitUI.FileHistory.Open)
}

func sameGitPath(a, b string) bool {
	ka := normalizeGitFolderKey(a)
	kb := normalizeGitFolderKey(b)
	return ka != "" && ka == kb
}

func gitContainsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func gitFirstString(list []string) string {
	for _, s := range list {
		if t := strings.TrimSpace(s); t != "" {
			return t
		}
	}
	return ""
}
