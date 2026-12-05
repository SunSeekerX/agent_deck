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
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const gitStatusCacheTTL = 12 * time.Second

type gitFolderCacheEntry struct {
	Status    gitops.RepoStatus
	ExactPath map[string]string
	LowerPath map[string]string
	LoadedAt  time.Time
	Loading   bool
	Err       string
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
	DiffLayout      editor.DiffLayout
	DiffSoftWrap    bool
	DiffViewer      *editor.DiffState
	DiffAddLines    int
	DiffDelLines    int

	CommitMessage string
	Committing    bool
	GeneratingAI  bool
	ActionBusy    bool
	ActionErr     string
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
	statusMu       sync.RWMutex
	StatusCache    map[string]*gitFolderCacheEntry
	StatusRunner   uistore.KeyedLatestRunner[string]
	ReviewRunner   uistore.LatestRunner
	DiffRunner     uistore.LatestRunner
	AIMsgRunner    uistore.LatestRunner
	WorktreeRunner uistore.LatestRunner

	Review           gitReviewModalState
	Worktree         gitWorktreeManagerState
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

func buildGitRelPathMaps(changes []gitops.FileChange) (exact map[string]string, lower map[string]string) {
	if len(changes) == 0 {
		return nil, nil
	}
	exact = make(map[string]string, len(changes))
	lower = make(map[string]string, len(changes))
	priority := func(code string) int {
		switch code {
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
	}
	return exact, lower
}

func gitCodeColor(p uikit.Palette, code string) ui.Color {
	switch code {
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
		return ui.Transparent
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
	fresh := entry != nil && !entry.LoadedAt.IsZero() && time.Since(entry.LoadedAt) < gitStatusCacheTTL
	g.statusMu.RUnlock()
	if entry != nil && !force && (alreadyLoading || fresh) {
		return
	}

	if m.isDemo() {
		st := m.seedDemoGitRepoStatus(trimmed)
		exact, lower := buildGitRelPathMaps(st.Changes)
		g.statusMu.Lock()
		g.StatusCache[key] = &gitFolderCacheEntry{
			Status:    st,
			ExactPath: exact,
			LowerPath: lower,
			LoadedAt:  time.Now(),
		}
		g.statusMu.Unlock()
		return
	}

	g.statusMu.Lock()
	if g.StatusCache[key] == nil {
		g.StatusCache[key] = &gitFolderCacheEntry{Loading: true}
	} else {
		cp := *g.StatusCache[key]
		cp.Loading = true
		g.StatusCache[key] = &cp
	}
	g.statusMu.Unlock()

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
			runCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			st, err := gitops.DetectRepoStatus(runCtx, trimmed)
			return statusRes{st: st, err: err}
		},
		func(res statusRes) {
			cur := m.ensureGitUI()
			next := &gitFolderCacheEntry{
				LoadedAt: time.Now(),
				Loading:  false,
			}
			if res.err != nil {
				next.Err = res.err.Error()
			} else {
				next.Status = res.st
				next.ExactPath, next.LowerPath = buildGitRelPathMaps(res.st.Changes)
			}
			cur.statusMu.Lock()
			cur.StatusCache[key] = next
			cur.statusMu.Unlock()
		},
	)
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
	if entry == nil {
		m.refreshGitStatusAsync(folderPath, false)
		return nil
	}
	if !entry.Loading && (entry.LoadedAt.IsZero() || time.Since(entry.LoadedAt) >= gitStatusCacheTTL) {
		m.refreshGitStatusAsync(folderPath, false)
	}
	return entry
}

// workspaceFileGitBadge returns the single-letter Git status badge ("M"/"A"/"U"/"D"/"R")
// and its theme color for a file inside folderPath, or ("", ui.Transparent) if unchanged or not cached.
func (m *Module) workspaceFileGitBadge(folderPath, relPath string) (string, ui.Color) {
	trimmedFolder := strings.TrimSpace(folderPath)
	trimmedRel := strings.TrimSpace(relPath)
	if trimmedFolder == "" || trimmedRel == "" {
		return "", ui.Transparent
	}
	entry := m.cachedGitStatus(trimmedFolder)
	if entry == nil || !entry.Status.IsRepo || len(entry.ExactPath) == 0 {
		return "", ui.Transparent
	}

	norm := strings.ReplaceAll(trimmedRel, `\`, "/")
	for _, base := range []string{entry.Status.RepoRoot, trimmedFolder} {
		bNorm := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(base), `\`, "/"), "/")
		if bNorm == "" {
			continue
		}
		if strings.HasPrefix(norm, bNorm+"/") {
			norm = strings.TrimPrefix(norm, bNorm+"/")
			break
		}
		if !entry.Status.IsWSL && len(norm) > len(bNorm)+1 && strings.EqualFold(norm[:len(bNorm)+1], bNorm+"/") {
			norm = norm[len(bNorm)+1:]
			break
		}
	}
	norm = strings.TrimPrefix(norm, "./")
	norm = strings.TrimPrefix(norm, "/")
	if norm == "" {
		return "", ui.Transparent
	}

	code := entry.ExactPath[norm]
	if code == "" && !entry.Status.IsWSL {
		code = entry.LowerPath[strings.ToLower(norm)]
	}
	if code == "" {
		return "", ui.Transparent
	}
	return code, gitCodeColor(m.gitPalette(), code)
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
		rm.RepoRoot = ""
		rm.Status = gitops.RepoStatus{}
		rm.SelectedRelPath = ""
		rm.SelectedStaged = false
		rm.DiffViewer = nil
		rm.DiffOldText = ""
		rm.DiffNewText = ""
		rm.DiffUnified = ""
		rm.DiffErr = ""
		rm.DiffAddLines = 0
		rm.DiffDelLines = 0
	}
	if rm.DiffLayout != editor.DiffSplit && rm.DiffLayout != editor.DiffUnified {
		rm.DiffLayout = editor.DiffSplit
	}
	m.refreshGitReviewAsync(target)
}

func (m *Module) refreshGitReviewAsync(folderPath string) {
	g := m.ensureGitUI()
	rm := &g.Review
	target := strings.TrimSpace(folderPath)
	if target == "" {
		rm.LoadingStatus = false
		rm.Status = gitops.RepoStatus{}
		return
	}

	if m.isDemo() {
		st := m.seedDemoGitRepoStatus(target)
		rm.LoadingStatus = false
		rm.StatusErr = ""
		rm.Status = st
		rm.RepoRoot = st.RepoRoot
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
			return resPack{st: st, err: err}
		},
		func(res resPack) {
			cur := m.ensureGitUI()
			curRev := &cur.Review
			curRev.LoadingStatus = false
			if res.err != nil {
				curRev.StatusErr = res.err.Error()
				return
			}
			curRev.StatusErr = ""
			curRev.Status = res.st
			curRev.RepoRoot = res.st.RepoRoot
			m.updateGitCacheFromStatus(target, res.st)
			m.ensureReviewSelectionAndLoadDiff()
		},
	)
}

func (m *Module) updateGitCacheFromStatus(folderPath string, st gitops.RepoStatus) {
	g := m.ensureGitUI()
	exact, lower := buildGitRelPathMaps(st.Changes)
	entry := &gitFolderCacheEntry{
		Status:    st,
		ExactPath: exact,
		LowerPath: lower,
		LoadedAt:  time.Now(),
	}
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
	m.loadGitReviewDiffAsync(relPath, staged)
}

func (m *Module) loadGitReviewDiffAsync(relPath string, staged bool) {
	g := m.ensureGitUI()
	rm := &g.Review
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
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
			curRev.DiffLoading = false
			if res.err != nil {
				curRev.DiffErr = res.err.Error()
				curRev.DiffViewer = nil
				return
			}
			curRev.DiffErr = ""
			curRev.DiffOldText = res.oldText
			curRev.DiffNewText = res.newText
			curRev.DiffUnified = res.unified
			m.applyReviewDiffBuffers(relPath, res.oldText, res.newText)
		},
	)
}

func (m *Module) applyReviewDiffBuffers(relPath, oldText, newText string) {
	g := m.ensureGitUI()
	rm := &g.Review
	oldBuf := editor.NewBuffer(oldText)
	newBuf := editor.NewBuffer(newText)
	lang := editor.LanguageForText(filepath.Base(relPath), firstNonEmpty(newText, oldText))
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
		m.updateGitCacheFromStatus(rm.FolderPath, rm.Status)
		return
	}

	rm.ActionBusy = true
	rm.ActionErr = ""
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
				m.toast(i18n.T("t_git_review_toast_stage_failed"), err.Error(), "error")
				return
			}
			m.refreshGitReviewAsync(cur.Review.FolderPath)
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
		m.updateGitCacheFromStatus(rm.FolderPath, rm.Status)
		return
	}

	rm.ActionBusy = true
	rm.ActionErr = ""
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
				m.toast(i18n.T("t_git_review_toast_unstage_failed"), err.Error(), "error")
				return
			}
			m.refreshGitReviewAsync(cur.Review.FolderPath)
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
				m.toast(i18n.T("t_git_review_toast_revert_failed"), err.Error(), "error")
				return
			}
			m.toast(i18n.T("t_git_review_toast_revert_done"), relPath, "info")
			m.refreshGitReviewAsync(cur.Review.FolderPath)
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
		return
	}
	if rm.Status.StagedCount() == 0 {
		rm.ActionErr = i18n.T("t_git_review_err_nothing_staged")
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
			if cur.Worktree.Open {
				m.refreshWorktreeListAsync(cur.Worktree.FolderPath)
			}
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
			generated, err := requestGatewayCommitMessage(aiCtx, gwAddr, gwKey, aiModel, changesCopy, diffSnippet)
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
				m.toast(i18n.T("t_git_wt_toast_merge_failed"), err.Error(), "error")
				m.refreshGitStatusAsync(repoDir, true)
				return
			}
			curWT.LastMergeErr = ""
			m.toast(i18n.T("t_git_wt_toast_merged"), mr.SourceBranch+" -> "+mr.TargetBranch, "success")
			m.refreshWorktreeListAsync(curWT.FolderPath)
			m.refreshGitStatusAsync(repoDir, true)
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
			"path":   wt.Path,
		})
	} else {
		msg = i18n.Tf("t_git_wt_confirm_remove_msg", i18n.Args{
			"branch": wt.Branch,
			"path":   wt.Path,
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
	return m.gitUI != nil && (m.gitUI.Review.Open || m.gitUI.Worktree.Open)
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
