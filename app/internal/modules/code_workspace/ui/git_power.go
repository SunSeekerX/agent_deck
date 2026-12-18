package ui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type gitFileHistoryModalState struct {
	Open            bool
	BlameTab        bool
	FilePath        string
	RepoRoot        string
	RelPath         string
	Loading         bool
	ErrMsg          string
	Commits         []gitops.CommitLogEntry
	SelectedSHA     string
	CommitDiff      *editor.DiffState
	CommitDiffBusy  bool
	CommitDiffErr   string
	BlameLines      []gitops.BlameLine
	BlameLoadedPath string
	LoadGen         uint64
}

// =============================================================================
// 1. Branches, Remote Sync (Fetch/Pull/Push), Stash, and Hunk Actions
// =============================================================================

func isGitReviewSameRepo(rm *gitReviewModalState, opRepoDir, opFolderPath string, opRepoGen uint64) bool {
	if rm == nil || rm.ReviewRepoGen != opRepoGen {
		return false
	}
	curRepo := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	if opRepoDir != "" && curRepo != "" {
		if sameGitPath(curRepo, opRepoDir) {
			return true
		}
		if rm.FolderPath != "" && sameGitPath(rm.FolderPath, opRepoDir) {
			return true
		}
		return false
	}
	if opFolderPath != "" && rm.FolderPath != "" {
		return sameGitPath(rm.FolderPath, opFolderPath)
	}
	return false
}

func (m *Module) loadGitReviewMetaAsync(repoDir string) {
	if strings.TrimSpace(repoDir) == "" || m.isDemo() || !m.shouldRunWorkspaceIOAsync() {
		return
	}
	g0 := m.ensureGitUI()
	if g0.Review.ActionBusy {
		return
	}
	g0.Review.ReviewMetaGen++
	metaGen := g0.Review.ReviewMetaGen
	opFolder := g0.Review.FolderPath
	opGen := g0.Review.ReviewRepoGen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		branches, _ := gitops.ListBranches(ctx, repoDir)
		stashes, _ := gitops.ListStashes(ctx, repoDir)
		cancel()
		m.updateUI(func() {
			g := m.ensureGitUI()
			if !isGitReviewSameRepo(&g.Review, repoDir, opFolder, opGen) ||
				g.Review.ReviewMetaGen != metaGen || g.Review.ActionBusy {
				return
			}
			g.Review.Branches = branches
			g.Review.Stashes = stashes
			m.gitRev.Bump()
		})
	}()
}

func (m *Module) checkoutGitBranchAsync(branch string, createNew bool) {
	g := m.ensureGitUI()
	rm := &g.Review
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	opFolder := rm.FolderPath
	opGen := rm.ReviewRepoGen
	name := strings.TrimSpace(branch)
	if repoDir == "" || name == "" || rm.ActionBusy {
		return
	}
	rm.ActionBusy = true
	rm.ReviewMetaGen++
	rm.ActionErr = ""
	rm.NewBranchOpen = false
	m.gitRev.Bump()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		err := gitops.CheckoutBranch(ctx, repoDir, name, createNew)
		var branches []gitops.BranchInfo
		if err == nil {
			branches, _ = gitops.ListBranches(ctx, repoDir)
		}
		cancel()
		m.updateUI(func() {
			sameRepo := isGitReviewSameRepo(rm, repoDir, opFolder, opGen)
			if sameRepo {
				rm.ActionBusy = false
			}
			if err != nil {
				if sameRepo {
					rm.ActionErr = err.Error()
					m.gitRev.Bump()
				}
				return
			}
			if sameRepo {
				if branches != nil {
					rm.Branches = branches
				}
				rm.NewBranchDraft = ""
				m.refreshGitReviewAsync(rm.FolderPath)
				m.gitRev.Bump()
			}
			m.toast(i18n.T("t_git_branch_switched_toast"), name, "success")
			m.refreshGitStatusAsyncOpts(repoDir, true, true)
			m.refreshOpenTabsGitHeadDiffBase(repoDir)
			m.trackFeature(telemetry.CategoryWorkspace, "git.branch.checkout", "workspace", nil)
		})
	}()
}

func (m *Module) runGitRemoteSyncAsync(op string) {
	g := m.ensureGitUI()
	rm := &g.Review
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	opFolder := rm.FolderPath
	opGen := rm.ReviewRepoGen
	if repoDir == "" || rm.ActionBusy {
		return
	}
	rm.ActionBusy = true
	rm.ReviewMetaGen++
	rm.ActionErr = ""
	m.gitRev.Bump()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.LongCommandTimeout)
		var out string
		var err error
		switch op {
		case "fetch":
			out, err = gitops.Fetch(ctx, repoDir)
		case "pull":
			out, err = gitops.Pull(ctx, repoDir)
		case "push":
			out, err = gitops.Push(ctx, repoDir)
		}
		cancel()
		m.updateUI(func() {
			sameRepo := isGitReviewSameRepo(rm, repoDir, opFolder, opGen)
			if sameRepo {
				rm.ActionBusy = false
			}
			if err != nil {
				if sameRepo {
					rm.ActionErr = err.Error()
					m.gitRev.Bump()
				}
				return
			}
			titleKey := "t_git_sync_fetch_ok"
			switch op {
			case "pull":
				titleKey = "t_git_sync_pull_ok"
			case "push":
				titleKey = "t_git_sync_push_ok"
			}
			m.toast(i18n.T(titleKey), out, "success")
			if sameRepo {
				m.refreshGitReviewAsync(rm.FolderPath)
				m.loadGitReviewMetaAsync(repoDir)
				m.gitRev.Bump()
			}
			m.refreshGitStatusAsyncOpts(repoDir, true, true)
			if op == "pull" {
				m.refreshOpenTabsGitHeadDiffBase(repoDir)
			}
			m.trackFeature(telemetry.CategoryWorkspace, "git.sync."+op, "workspace", nil)
		})
	}()
}

func (m *Module) runGitStashOpAsync(op, ref, message string, includeUntracked bool) {
	g := m.ensureGitUI()
	rm := &g.Review
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	opFolder := rm.FolderPath
	opGen := rm.ReviewRepoGen
	if repoDir == "" || rm.ActionBusy {
		return
	}
	rm.ActionBusy = true
	rm.ReviewMetaGen++
	rm.ActionErr = ""
	m.gitRev.Bump()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		var err error
		switch op {
		case "push":
			err = gitops.PushStash(ctx, repoDir, message, includeUntracked)
		case "apply":
			err = gitops.ApplyStash(ctx, repoDir, ref, false)
		case "pop":
			err = gitops.ApplyStash(ctx, repoDir, ref, true)
		case "drop":
			err = gitops.DropStash(ctx, repoDir, ref)
		}
		var freshStashes []gitops.StashEntry
		var listErr error
		if err == nil {
			freshStashes, listErr = gitops.ListStashes(ctx, repoDir)
		}
		cancel()
		m.updateUI(func() {
			sameRepo := isGitReviewSameRepo(rm, repoDir, opFolder, opGen)
			if sameRepo {
				rm.ActionBusy = false
			}
			if err != nil {
				if sameRepo {
					rm.ActionErr = err.Error()
					m.gitRev.Bump()
				}
				return
			}
			if sameRepo {
				if listErr == nil {
					rm.Stashes = freshStashes
				} else {
					rm.Stashes = nil
				}
				m.refreshGitReviewAsync(rm.FolderPath)
				m.gitRev.Bump()
			}
			m.toast(i18n.T("t_git_stash_done_toast"), firstNonEmpty(ref, message), "success")
			m.refreshGitStatusAsyncOpts(repoDir, true, true)
			m.refreshOpenTabsGitHeadDiffBase(repoDir)
			m.trackFeature(telemetry.CategoryWorkspace, "git.stash."+op, "workspace", nil)
		})
	}()
}

func (m *Module) runGitHunkOpAsync(op, expectedRelPath string, expectedStaged bool, hunk gitops.DiffHunk) {
	g := m.ensureGitUI()
	rm := &g.Review
	repoDir := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
	opFolder := rm.FolderPath
	opGen := rm.ReviewRepoGen
	if repoDir == "" || strings.TrimSpace(hunk.Patch) == "" || rm.ActionBusy || rm.DiffLoading {
		return
	}
	if expectedRelPath != "" && (rm.SelectedRelPath != expectedRelPath || rm.SelectedStaged != expectedStaged ||
		rm.DiffHunksPath != expectedRelPath || rm.DiffHunksStaged != expectedStaged) {
		return
	}
	rm.ActionBusy = true
	rm.ReviewMetaGen++
	rm.ActionErr = ""
	m.gitRev.Bump()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		var err error
		switch op {
		case "stage":
			err = gitops.StageHunk(ctx, repoDir, hunk.Patch)
		case "unstage":
			err = gitops.UnstageHunk(ctx, repoDir, hunk.Patch)
		case "revert":
			err = gitops.RevertHunk(ctx, repoDir, hunk.Patch)
		}
		cancel()
		m.updateUI(func() {
			sameRepo := isGitReviewSameRepo(rm, repoDir, opFolder, opGen)
			if sameRepo {
				rm.ActionBusy = false
			}
			if err != nil {
				if sameRepo {
					rm.ActionErr = err.Error()
					m.gitRev.Bump()
				}
				return
			}
			if sameRepo {
				m.refreshGitReviewAsync(rm.FolderPath)
				m.gitRev.Bump()
			}
			m.refreshGitStatusAsyncOpts(repoDir, true, true)
			m.refreshOpenTabsGitHeadDiffBase(repoDir)
			m.trackFeature(telemetry.CategoryWorkspace, "git.hunk."+op, "workspace", nil)
		})
	}()
}

// renderGitReviewBranchAndSyncControls renders clickable branch switcher, Pull/Push/Fetch, and Stash controls.
func (m *Module) renderGitReviewBranchAndSyncControls(p uikit.Palette, rm *gitReviewModalState, branch string, ahead, behind int) {
	branchText := branch
	if ahead > 0 {
		branchText += fmt.Sprintf(" +%d", ahead)
	}
	if behind > 0 {
		branchText += fmt.Sprintf(" -%d", behind)
	}

	brBtn := ui.ButtonBase().Key("git-rev-branch-btn").Style(
		s.Height(24), s.Padding(0, 8), s.Radius(99),
		s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder),
		s.Hover(s.Background(p.Accent.Alpha(0.22))),
		s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Label(branchText)
	brBtn.Children(func() {
		ui.Icon(uikit.IconGitBranch).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
		ui.Text(branchText).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Accent), s.SingleLine(true)).Direction(ui.LeftToRight)
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(9.5, 9.5), s.TextColor(p.Accent), s.NoShrink(true))
	})
	brBtn.Menu(func(menu *ui.Menu) {
		menu.MaxWidth(280)
		menu.Item(i18n.T("t_git_branch_new_btn")).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
			rm.NewBranchOpen = !rm.NewBranchOpen
			m.gitRev.Bump()
		}))
		if len(rm.Branches) > 0 {
			menu.Separator()
			for _, br := range rm.Branches {
				bCopy := br
				it := menu.Item(bCopy.Name).Icon(uikit.MenuIconForSVG(uikit.IconGitBranch)).Checked(bCopy.Current).OnClick(uikit.Action(func() {
					if !bCopy.Current {
						m.checkoutGitBranchAsync(bCopy.Name, false)
					}
				}))
				if bCopy.HeadSHA != "" {
					it.Trailing(bCopy.HeadSHA)
				}
			}
		}
	})

	uikit.RenderPillButton(p, "git-rev-fetch", uikit.IconRefresh, i18n.T("t_git_btn_fetch"), false, func() {
		m.runGitRemoteSyncAsync("fetch")
	})
	uikit.RenderPillButton(p, "git-rev-pull", uikit.IconDownload, i18n.T("t_git_btn_pull"), false, func() {
		m.runGitRemoteSyncAsync("pull")
	})
	uikit.RenderPillButton(p, "git-rev-push", uikit.IconUpload, i18n.T("t_git_btn_push"), false, func() {
		m.runGitRemoteSyncAsync("push")
	})

	stashLbl := i18n.T("t_git_btn_stash")
	if len(rm.Stashes) > 0 {
		stashLbl = fmt.Sprintf("%s (%d)", stashLbl, len(rm.Stashes))
	}
	stBtn := ui.ButtonBase().Key("git-rev-stash-btn").Style(
		s.Height(24), s.Padding(0, 8), s.Radius(6),
		s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
		s.Hover(s.Background(p.CardHover)), s.Align(s.Center), s.Gap(4),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Label(stashLbl)
	stBtn.Children(func() {
		ui.Icon(uikit.IconArchive).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextSecondary), s.NoShrink(true))
		ui.Text(stashLbl).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.SingleLine(true))
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(9.5, 9.5), s.TextColor(p.TextMuted), s.NoShrink(true))
	})
	stBtn.Menu(func(menu *ui.Menu) {
		menu.MaxWidth(340)
		busy := rm.ActionBusy
		menu.Item(i18n.T("t_git_stash_push")).Icon(uikit.MenuIconForSVG(uikit.IconArchive)).Disabled(busy).OnClick(uikit.Action(func() {
			m.runGitStashOpAsync("push", "", "", false)
		}))
		menu.Item(i18n.T("t_git_stash_push_untracked")).Icon(uikit.MenuIconForSVG(uikit.IconArchive)).Disabled(busy).OnClick(uikit.Action(func() {
			m.runGitStashOpAsync("push", "", "", true)
		}))
		if len(rm.Stashes) > 0 {
			menu.Separator()
			for _, st := range rm.Stashes {
				sCopy := st
				lbl := sCopy.Ref
				if sCopy.Message != "" {
					lbl += " · " + sCopy.Message
				}
				menu.Submenu(lbl, func(sub *ui.Menu) {
					sub.Item(i18n.T("t_git_stash_pop")).Icon(uikit.MenuIconForSVG(uikit.IconUpload)).Disabled(busy).OnClick(uikit.Action(func() {
						m.runGitStashOpAsync("pop", sCopy.Ref, "", false)
					}))
					sub.Item(i18n.T("t_git_stash_apply")).Icon(uikit.MenuIconForSVG(uikit.IconCheck)).Disabled(busy).OnClick(uikit.Action(func() {
						m.runGitStashOpAsync("apply", sCopy.Ref, "", false)
					}))
					sub.Separator()
					sub.Item(i18n.T("t_git_stash_drop")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().Disabled(busy).OnClick(uikit.Action(func() {
						m.runGitStashOpAsync("drop", sCopy.Ref, "", false)
					}))
				})
			}
		}
	})
}

func (m *Module) renderGitReviewNewBranchBar(p uikit.Palette, rm *gitReviewModalState) {
	ui.Show(func() bool {
		m.gitRev.Track()
		return rm.NewBranchOpen
	}, func() {
		ui.Row().Key("git-new-branch-bar").Style(
			s.NoShrink(true), s.Padding(6, 16), s.Gap(8), s.Align(s.Center),
			s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Text(i18n.T("t_git_branch_new_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.NoShrink(true))
			box := ui.Row().Style(s.Width(240), s.Height(28), s.Padding(0, 8), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center))
			box.Children(func() {
				bSig := uikit.BindString(&rm.NewBranchDraft)
				inp := ui.TextInputBase(bSig).
					Placeholder(i18n.T("t_git_branch_new_placeholder")).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEnter {
							rm.NewBranchDraft = k.Text()
							uikit.Action(func() { m.checkoutGitBranchAsync(rm.NewBranchDraft, true) })()
							return true
						}
						if k.Key == ui.KeyEscape {
							uikit.Action(func() {
								rm.NewBranchOpen = false
								m.gitRev.Bump()
							})()
							return true
						}
						return false
					})
				inp.Key("git-new-br-inp").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.TextColor(p.Text)).Label(i18n.T("t_git_branch_new_label"))
				uikit.AutoFocusAndSelectAll(inp)
			})
			uikit.RenderPrimaryAction(p, "git-new-br-go", uikit.IconCheck, i18n.T("t_common_create"), func() {
				m.checkoutGitBranchAsync(rm.NewBranchDraft, true)
			})
			uikit.RenderPillButton(p, "git-new-br-cancel", uikit.IconClose, i18n.T("t_common_cancel"), false, func() {
				rm.NewBranchOpen = false
				m.gitRev.Bump()
			})
		})
	})
}

func (m *Module) renderGitReviewHunkToolbarMenu(p uikit.Palette, rm *gitReviewModalState) {
	if rm.DiffLoading || len(rm.DiffHunks) == 0 ||
		rm.DiffHunksPath != rm.SelectedRelPath || rm.DiffHunksStaged != rm.SelectedStaged {
		return
	}
	lbl := i18n.Tf("t_git_hunks_btn", i18n.Args{"count": len(rm.DiffHunks)})
	btn := ui.ButtonBase().Key("git-hunks-menu").Style(
		s.Height(22), s.Padding(0, 7), s.Radius(6),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
		s.Hover(s.Background(p.CardHover)), s.Align(s.Center), s.Gap(4),
		s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Label(lbl)
	btn.Children(func() {
		ui.Text(lbl).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.SingleLine(true))
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(9, 9), s.TextColor(p.TextMuted), s.NoShrink(true))
	})
	hunkPath := rm.DiffHunksPath
	staged := rm.DiffHunksStaged
	hunks := rm.DiffHunks
	btn.Menu(func(menu *ui.Menu) {
		menu.MaxWidth(340)
		for _, hk := range hunks {
			hCopy := hk
			title := fmt.Sprintf("#%d  L%d (+%d/-%d)", hCopy.Index+1, hCopy.NewStart, hCopy.Added, hCopy.Removed)
			if hCopy.Summary != "" {
				title += " · " + hCopy.Summary
			}
			menu.Submenu(title, func(sub *ui.Menu) {
				if staged {
					sub.Item(i18n.T("t_git_hunk_unstage")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).OnClick(uikit.Action(func() {
						m.runGitHunkOpAsync("unstage", hunkPath, staged, hCopy)
					}))
				} else {
					sub.Item(i18n.T("t_git_hunk_stage")).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
						m.runGitHunkOpAsync("stage", hunkPath, staged, hCopy)
					}))
					sub.Item(i18n.T("t_git_hunk_revert")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
						m.runGitHunkOpAsync("revert", hunkPath, staged, hCopy)
					}))
				}
			})
		}
	})
}

// =============================================================================
// 2. Single-File Git History (Timeline) & Line-by-Line Git Blame Modal
// =============================================================================

// OpenFileGitHistoryModal opens the Timeline / Blame modal for filePath.
func (m *Module) OpenFileGitHistoryModal(filePath string, blameTab bool) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" {
		return
	}
	var rootPath string
	for _, f := range m.codeWS.Data.Folders {
		if isPathWithinRoot(clean, f.Path) {
			rootPath = f.Path
			break
		}
	}
	if rootPath == "" {
		rootPath = filepath.Dir(clean)
	}
	gitRoot := m.effectiveGitRootForPath(rootPath, clean)
	if gitRoot == "" {
		gitRoot = rootPath
	}
	rel, err := filepath.Rel(gitRoot, clean)
	if err != nil || strings.HasPrefix(rel, "..") {
		m.toast(i18n.T("t_git_history_title"), i18n.T("t_git_review_not_repo"), "warning")
		return
	}

	g := m.ensureGitUI()
	hm := &g.FileHistory
	hm.Open = true
	hm.BlameTab = blameTab
	hm.FilePath = clean
	hm.RepoRoot = gitRoot
	hm.RelPath = filepath.ToSlash(rel)
	hm.ErrMsg = ""
	hm.Commits = nil
	hm.SelectedSHA = ""
	hm.CommitDiff = nil
	hm.CommitDiffErr = ""
	hm.BlameLines = nil
	hm.BlameLoadedPath = ""
	hm.Loading = true
	hm.LoadGen++
	gen := hm.LoadGen

	m.bumpOverlayVisibility(&m.gitRev)
	m.trackFeature(telemetry.CategoryWorkspace, "git.file_history.open", "workspace", nil)

	if !m.shouldRunWorkspaceIOAsync() {
		hm.Loading = false
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		commits, cerr := gitops.FileHistory(ctx, gitRoot, hm.RelPath, 60)
		var blame []gitops.BlameLine
		var berr error
		if blameTab {
			blame, berr = gitops.FileBlame(ctx, gitRoot, hm.RelPath)
		}
		cancel()
		m.updateUI(func() {
			if hm.LoadGen != gen {
				return
			}
			hm.Loading = false
			if cerr != nil && len(commits) == 0 {
				hm.ErrMsg = cerr.Error()
			}
			hm.Commits = commits
			if blameTab {
				if berr != nil && hm.ErrMsg == "" {
					hm.ErrMsg = berr.Error()
				}
				hm.BlameLines = blame
				hm.BlameLoadedPath = clean
			}
			if len(commits) > 0 && !blameTab {
				m.loadFileHistoryCommitDiffAsync(commits[0].SHA)
			}
			m.gitRev.Bump()
		})
	}()
}

func (m *Module) ensureFileHistoryBlameLoaded() {
	g := m.ensureGitUI()
	hm := &g.FileHistory
	if hm.BlameLoadedPath == hm.FilePath && len(hm.BlameLines) > 0 {
		return
	}
	if hm.RepoRoot == "" || hm.RelPath == "" || !m.shouldRunWorkspaceIOAsync() {
		return
	}
	gen := hm.LoadGen
	repoRoot, relPath, fp := hm.RepoRoot, hm.RelPath, hm.FilePath
	hm.Loading = true
	m.gitRev.Bump()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		lines, err := gitops.FileBlame(ctx, repoRoot, relPath)
		cancel()
		m.updateUI(func() {
			if hm.LoadGen != gen {
				return
			}
			hm.Loading = false
			if err != nil {
				hm.ErrMsg = err.Error()
			} else {
				hm.BlameLines = lines
				hm.BlameLoadedPath = fp
			}
			m.gitRev.Bump()
		})
	}()
}

func (m *Module) loadFileHistoryCommitDiffAsync(sha string) {
	g := m.ensureGitUI()
	hm := &g.FileHistory
	if sha == "" || hm.RepoRoot == "" || hm.RelPath == "" {
		return
	}
	hm.SelectedSHA = sha
	hm.CommitDiffBusy = true
	hm.CommitDiffErr = ""
	hm.CommitDiff = nil
	gen := hm.LoadGen
	repoRoot, relPath := hm.RepoRoot, hm.RelPath
	for _, cm := range hm.Commits {
		if cm.SHA == sha && cm.FilePath != "" {
			relPath = cm.FilePath
			break
		}
	}
	m.gitRev.Bump()

	if !m.shouldRunWorkspaceIOAsync() {
		hm.CommitDiffBusy = false
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitops.DefaultCommandTimeout)
		oldTxt, newTxt, err := gitops.CommitFileDiff(ctx, repoRoot, sha, relPath)
		cancel()
		m.updateUI(func() {
			if hm.LoadGen != gen || hm.SelectedSHA != sha {
				return
			}
			hm.CommitDiffBusy = false
			if err != nil {
				hm.CommitDiffErr = err.Error()
				m.gitRev.Bump()
				return
			}
			oldBuf := editor.NewBuffer(oldTxt)
			newBuf := editor.NewBuffer(newTxt)
			if lang := resolveEditorLanguage(filepath.Base(relPath), newTxt); lang != nil {
				oldBuf.SetLanguage(lang)
				newBuf.SetLanguage(lang)
			}
			hm.CommitDiff = &editor.DiffState{
				Old:    oldBuf,
				New:    newBuf,
				Layout: m.defaultDiffLayout(),
				Wrap:   m.defaultDiffSoftWrap(),
			}
			m.gitRev.Bump()
		})
	}()
}

func (m *Module) renderFileGitHistoryModal(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.gitRev.Track()
		_ = m.modalRev.Get()
		return m.gitUI != nil && m.gitUI.FileHistory.Open
	}, func() {
		ui.Overlay(func() {
			hm := &m.gitUI.FileHistory
			back := ui.Box().Key("git-fh-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(45), uikit.BackdropMotion)
			back.OnClick(uikit.Action(func() {
				hm.Open = false
				m.bumpOverlayVisibility(&m.gitRev)
			}))

			winSz := c.Size().Peek()
			modalW := float32(1180)
			modalH := float32(760)
			if winSz.Width > 0 {
				modalW = min(max(float32(560), winSz.Width*0.90), float32(1520))
			}
			if winSz.Height > 0 {
				safeTop := uikit.OverlaySafeTop(c)
				modalH = min(max(float32(420), (winSz.Height-safeTop-20)*0.90), float32(940))
			}

			ui.Box().Key("git-fh-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(0), s.Padding(8, 12, 12, 12), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(46), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("git-fh-panel").Selectable().Style(
					s.Width(modalW), s.MaxWidth(s.Percent(100)),
					s.Height(modalH), s.MaxHeight(s.Percent(100)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_git_history_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.DynamicOn(func() struct {
						blame   bool
						rel     string
						loading bool
						locale  string
					} {
						m.gitRev.Track()
						return struct {
							blame   bool
							rel     string
							loading bool
							locale  string
						}{
							blame:   hm.BlameTab,
							rel:     hm.RelPath,
							loading: hm.Loading,
							locale:  i18n.Active(),
						}
					}, func(hk struct {
						blame   bool
						rel     string
						loading bool
						locale  string
					}) {
						ui.Row().Unselectable().Style(s.Height(48), s.NoShrink(true), s.Padding(0, 16), s.Gap(10), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
							ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(hk.rel).Style(s.FontSize(p.FS(13)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)
							tabIdx := 0
							if hk.blame {
								tabIdx = 1
							}
							uikit.RenderSegmented(p, uikit.BindInt(&tabIdx, func(v int) {
								hm.BlameTab = v == 1
								if hm.BlameTab {
									m.ensureFileHistoryBlameLoaded()
								} else if hm.SelectedSHA == "" && len(hm.Commits) > 0 {
									m.loadFileHistoryCommitDiffAsync(hm.Commits[0].SHA)
								}
								m.gitRev.Bump()
							}), i18n.T("t_git_timeline_tab"), i18n.T("t_git_blame_tab")).Key("git-fh-seg")
							uikit.RenderIconButton(p, "git-fh-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								hm.Open = false
								m.bumpOverlayVisibility(&m.gitRev)
							})
						})
					})

					ui.DynamicOn(func() struct {
						blame   bool
						loading bool
						errMsg  string
						cnt     int
						bCnt    int
						selSHA  string
						diffPtr *editor.DiffState
						dBusy   bool
						dErr    string
						locale  string
					} {
						m.gitRev.Track()
						return struct {
							blame   bool
							loading bool
							errMsg  string
							cnt     int
							bCnt    int
							selSHA  string
							diffPtr *editor.DiffState
							dBusy   bool
							dErr    string
							locale  string
						}{
							blame:   hm.BlameTab,
							loading: hm.Loading,
							errMsg:  hm.ErrMsg,
							cnt:     len(hm.Commits),
							bCnt:    len(hm.BlameLines),
							selSHA:  hm.SelectedSHA,
							diffPtr: hm.CommitDiff,
							dBusy:   hm.CommitDiffBusy,
							dErr:    hm.CommitDiffErr,
							locale:  i18n.Active(),
						}
					}, func(bk struct {
						blame   bool
						loading bool
						errMsg  string
						cnt     int
						bCnt    int
						selSHA  string
						diffPtr *editor.DiffState
						dBusy   bool
						dErr    string
						locale  string
					}) {
						if bk.loading {
							ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
								uikit.RenderLoadingDots("git-fh-load", p.Accent, 4)
								ui.Text(i18n.T("t_common_loading")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
							})
							return
						}
						if bk.errMsg != "" {
							ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(20), s.Gap(6)).Children(func() {
								ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(22, 22), s.TextColor(p.Danger))
								ui.Text(bk.errMsg).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
							})
							return
						}

						if bk.blame {
							if bk.bCnt == 0 {
								ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(20)).Children(func() {
									ui.Text(i18n.T("t_git_history_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
								})
								return
							}
							ui.List(func() []gitops.BlameLine {
								return hm.BlameLines
							}, func(bl gitops.BlameLine) string {
								return fmt.Sprintf("bl-%d-%s", bl.Line, bl.ShortSHA)
							}, func(bl gitops.BlameLine, _ ui.ListRow) {
								bCopy := bl
								row := ui.ButtonBase().Key(fmt.Sprintf("blrow-%d", bCopy.Line)).Style(
									s.Width(s.Fill), s.Height(22), s.Padding(0, 10), s.Gap(8),
									s.Align(s.Center), s.Justify(s.Start), s.Cursor(s.CursorPointer),
									s.Hover(s.Background(p.CardHover)),
								).Label(bCopy.Summary)
								row.Children(func() {
									ui.Textf("%4d", bCopy.Line).Style(s.Width(36), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true)).Direction(ui.LeftToRight)
									ui.Text(bCopy.ShortSHA).Style(s.Width(58), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Accent), s.NoShrink(true)).Direction(ui.LeftToRight)
									ui.Text(bCopy.Author).Style(s.Width(96), s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true), s.NoShrink(true))
									ui.Text(bCopy.Date).Style(s.Width(76), s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true)).Direction(ui.LeftToRight)
									ui.Text(bCopy.Content).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)
								})
								row.OnClick(uikit.Action(func() {
									if bCopy.CommitSHA != "" && !strings.HasPrefix(bCopy.CommitSHA, "0000000") {
										hm.BlameTab = false
										m.loadFileHistoryCommitDiffAsync(bCopy.CommitSHA)
									}
								}))
							}).RowHeight(22).Key("git-fh-blame-list").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(p.Canvas))
							return
						}

						// Timeline split: left commit list, right commit diff
						if bk.cnt == 0 {
							ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(20)).Children(func() {
								ui.Text(i18n.T("t_git_history_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
							})
							return
						}
						splitPct := float32(30)
						ui.SplitPercent(
							uikit.BindFloat32(&splitPct),
							func() {
								ui.List(func() []gitops.CommitLogEntry {
									return hm.Commits
								}, func(ce gitops.CommitLogEntry) string {
									return ce.SHA
								}, func(ce gitops.CommitLogEntry, _ ui.ListRow) {
									cCopy := ce
									sel := cCopy.SHA == bk.selSHA
									bg := p.Card
									bd := p.Border.Alpha(0.55)
									if sel {
										bg = p.CardSelected
										bd = p.AccentBorder
									}
									row := ui.ButtonBase().Key("fh-c-"+cCopy.SHA).Style(
										s.Width(s.Fill), s.Height(56), s.Padding(6, 10), s.Radius(7),
										s.Background(bg), s.BorderWidth(1), s.BorderColor(bd),
										s.Hover(s.Background(p.CardHover)), s.Cursor(s.CursorPointer),
									).Label(cCopy.Subject)
									row.Children(func() {
										ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
											ui.Text(cCopy.Subject).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
											ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
												ui.Text(cCopy.ShortSHA).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.Accent), s.NoShrink(true)).Direction(ui.LeftToRight)
												ui.Text(cCopy.Author).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
												ui.Text(cCopy.RelativeDate).Style(s.FontSize(p.FS(9.5)), s.TextColor(p.TextMuted), s.NoShrink(true), s.SingleLine(true))
											})
										})
									})
									row.OnClick(uikit.Action(func() {
										m.loadFileHistoryCommitDiffAsync(cCopy.SHA)
									}))
								}).RowHeight(60).Key("git-fh-commits").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(8, 8), s.Gap(4), s.Background(p.Rail))
							},
							func() {
								ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
									if bk.dBusy {
										ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
											uikit.RenderLoadingDots("git-fh-dload", p.Accent, 4)
										})
										return
									}
									if bk.dErr != "" {
										ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(20)).Children(func() {
											ui.Text(bk.dErr).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
										})
										return
									}
									if bk.diffPtr != nil {
										ui.Row().Unselectable().Style(
											s.Width(s.Fill), s.NoShrink(true), s.Padding(5, 10), s.Gap(6),
											s.Align(s.Center), s.Background(p.SurfaceSub.Alpha(0.5)),
											s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
										).Children(func() {
											ui.Spacer()
											uikit.RenderDiffHunkNav(bk.diffPtr, p, "git-fh")
										})
										uikit.RenderDiffWithMinimap(bk.diffPtr, p, uikit.DiffMinimapOptions{
											Key:        "git-fh-diff-" + bk.selSHA,
											FontOffset: -0.5,
										})
									}
								})
							},
						).Limits(ui.SplitLimits{FirstMin: 240, SecondMin: 360}).Reset(30).Key("git-fh-split").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
					})
				})
			})
		})
	})
}
