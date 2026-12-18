package ui

import (
	"path"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// renderWorkspaceFolderGitBadge renders a compact Git branch and dirty-count badge
// inside a workspace root folder row. Clicking opens Git Diff Review; right-click opens Git actions.
func (m *Module) renderWorkspaceFolderGitBadge(p uikit.Palette, folderPath string) {
	m.syncGitPalette(p)
	trimmed := strings.TrimSpace(folderPath)
	if trimmed == "" {
		return
	}
	entry := m.cachedGitStatus(trimmed)
	if entry == nil || !entry.Status.IsRepo {
		return
	}
	st := entry.Status
	branch := firstNonEmpty(st.Branch, "HEAD")
	changedCnt := entry.ChangedCount

	bg := p.SuccessSoft
	fg := p.Success
	dotCol := p.Success
	tip := i18n.Tf("t_git_badge_clean_tip", i18n.Args{"branch": branch})
	if !st.Clean && changedCnt > 0 {
		bg = p.WarningSoft
		fg = p.Warning
		dotCol = p.Warning
		tip = i18n.Tf("t_git_badge_dirty_tip", i18n.Args{"branch": branch, "count": changedCnt})
	}

	badgeBtn := ui.ButtonBase().Key("git-fbadge-"+normalizeGitFolderKey(trimmed)).
		Style(
			s.Height(19), s.Padding(0, 6), s.MaxWidth(132), s.Radius(99),
			s.Background(bg), s.BorderWidth(1), s.BorderColor(s.Transparent),
			s.Hover(s.BorderColor(fg.Alpha(0.5))),
			s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Label(tip)
	badgeBtn.Children(func() {

		ui.Box().Style(uikit.SizeAttr(5, 5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))

		ui.Text(branch).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(fg), s.SingleLine(true), s.Shrink(1)).Direction(ui.LeftToRight)

		if changedCnt > 0 {

			ui.Textf("*%d", changedCnt).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(fg), s.NoShrink(true), s.SingleLine(true)).Direction(ui.LeftToRight)
		}
	})
	badgeBtn.OnClick(uikit.Action(func() {
		m.OpenGitReviewModal(trimmed)
	}))
	badgeBtn.ContextMenu(func(menu *ui.Menu) {
		menu.Item(i18n.T("t_git_menu_review")).Icon(uikit.MenuIconForTool("git")).OnClick(uikit.Action(func() {
			m.OpenGitReviewModal(trimmed)
		}))
		menu.Item(i18n.T("t_git_menu_worktrees")).Icon(uikit.MenuIconForSVG(uikit.IconGitBranch)).OnClick(uikit.Action(func() {
			m.OpenWorktreeManagerModal(trimmed)
		}))
		menu.Separator()
		menu.Item(i18n.T("t_git_menu_refresh")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(uikit.Action(func() {
			m.refreshGitStatusAsync(trimmed, true)
		}))
	})
}

// renderTerminalSessionWorktreeStrip renders the bound Worktree branch badge and quick
// Review / Merge action buttons for a terminal session bound to an isolated Git worktree.
func (m *Module) renderTerminalSessionWorktreeStrip(p uikit.Palette, sess *embeddedTermSession) {
	wt, ok := m.sessionWorktreeInfo(sess)
	if !ok {
		return
	}
	ui.Row().Key("twt-strip-"+sess.ID).Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {

		ui.Row().Style(s.Padding(1, 6), s.Radius(99), s.Background(p.PurpleSoft), s.BorderWidth(1), s.BorderColor(p.Purple.Alpha(0.32)), s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {

			ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(9.5, 9.5), s.TextColor(p.Purple), s.NoShrink(true))

			ui.Text(wt.WorktreeBranch).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Purple), s.MaxWidth(110), s.SingleLine(true)).Direction(ui.LeftToRight)

			if wt.AssignedPort > 0 {

				ui.Textf(":%d", wt.AssignedPort).Style(s.FontSize(p.FS(9)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.Cyan), s.NoShrink(true), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})
		m.renderCompactGitActionBtn(p, "twt-rev-"+sess.ID, uikit.IconDiff, i18n.T("t_termcmd_wt_btn_review"), p.Accent, func() {
			m.OpenGitReviewModal(wt.WorktreePath)
		})
		m.renderCompactGitActionBtn(p, "twt-mrg-"+sess.ID, uikit.IconSwitch, i18n.T("t_termcmd_wt_btn_merge"), p.Success, func() {
			m.OpenWorktreeManagerModal(firstNonEmpty(wt.RepoRoot, wt.WorktreePath))
		})
	})
}

func (m *Module) renderCompactGitActionBtn(p uikit.Palette, key string, icon *ui.SVG, label string, fg s.Color, onClick func()) ui.Element {
	btn := ui.ButtonBase().Key("cgab-"+key).Style(
		s.Height(20), s.Padding(0, 6), s.Radius(5),
		s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
		s.Hover(s.Background(fg.Alpha(0.16)), s.BorderColor(fg.Alpha(0.45))),
		s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Label(label)
	btn.Children(func() {

		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(9.5, 9.5), s.TextColor(fg), s.NoShrink(true))
		}

		ui.Text(label).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

func (m *Module) renderGitReviewModal(p uikit.Palette) {
	c := ui.Current()
	m.syncGitPalette(p)

	ui.Show(func() bool {
		m.gitRev.Track()
		_ = m.modalRev.Get()
		return m.gitUI != nil && m.gitUI.Review.Open
	}, func() {
		ui.Overlay(func() {
			rm := &m.gitUI.Review
			if rm.FileListPercent < 12 || rm.FileListPercent > 55 {
				rm.FileListPercent = 25
			}
			modalDims := func() (float32, float32) {
				m.gitRev.Track()
				winSz := c.Size().Get()
				winW, winH := winSz.Width, winSz.Height
				safeTop := uikit.OverlaySafeTop(c)
				availW := max(float32(360), winW-20)
				availH := max(float32(320), winH-safeTop-uikit.DialogMaskHintReserve-18)
				modalW := float32(1380)
				modalH := float32(860)
				if rm.Expanded {
					if winW > 0 {
						modalW = availW
					}
					if winH > 0 {
						modalH = availH
					}
				} else {
					if winW > 0 {
						modalW = min(max(float32(560), winW*0.92), float32(1680))
						if availW-8 < modalW {
							modalW = max(float32(420), availW-8)
						}
					}
					if winH > 0 {
						modalH = min(max(float32(420), availH*0.92), float32(1040))
						if availH-12 < modalH {
							modalH = max(float32(340), availH-12)
						}
					}
				}
				if winW > 0 && modalW > availW {
					modalW = availW
				}
				if winH > 0 && modalH > availH {
					modalH = availH
				}
				return modalW, modalH
			}

			mask := uikit.NewDialogMaskLock("git-review", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.gitRev.Track()
					return rm.Committing || rm.ActionBusy
				},
				OnClose: uikit.Action(func() {
					rm.Open = false
					m.bumpOverlayVisibility(&m.gitRev)
				}),
			})
			back := ui.Box().Key("git-review-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(44), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 44)

			ui.Box().Key("git-review-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Padding(8, 10, 10, 10), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(45), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("git-review-panel").Selectable().Style(
					s.Width(func() float32 { w, _ := modalDims(); return w }),
					s.MaxWidth(s.Percent(100)),
					s.Height(func() float32 { _, h := modalDims(); return h }),
					s.MaxHeight(s.Percent(100)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_git_review_dialog_label"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. Header bar
					type gitReviewHdrKey struct {
						repoLabel  string
						isRepo     bool
						branch     string
						ahead      int
						behind     int
						addTotal   int
						delTotal   int
						busy       bool
						expanded   bool
						branchCnt  int
						stashCnt   int
						locale     string
					}
					ui.DynamicOn(func() gitReviewHdrKey {
						m.gitRev.Track()
						if len(rm.CachedStaged)+len(rm.CachedUnstaged) != len(rm.Status.Changes) {
							rebuildGitReviewDerivedLists(rm)
						}
						return gitReviewHdrKey{
							repoLabel: filepath.Base(firstNonEmpty(rm.RepoRoot, rm.FolderPath)),
							isRepo:    rm.Status.IsRepo,
							branch:    rm.Status.Branch,
							ahead:     rm.Status.Ahead,
							behind:    rm.Status.Behind,
							addTotal:  rm.CachedTotalAdd,
							delTotal:  rm.CachedTotalDel,
							busy:      rm.LoadingStatus || rm.ActionBusy,
							expanded:  rm.Expanded,
							branchCnt: len(rm.Branches),
							stashCnt:  len(rm.Stashes),
							locale:    i18n.Active(),
						}
					}, func(hk gitReviewHdrKey) {
						ui.Row().Unselectable().Style(s.Height(48), s.NoShrink(true), s.Padding(0, 16), s.Gap(8), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {

							ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))

							ui.Text(i18n.T("t_git_review_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))

							if hk.repoLabel != "" && hk.repoLabel != "." {
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, hk.repoLabel)
							}

							if hk.isRepo && hk.branch != "" {
								m.renderGitReviewBranchAndSyncControls(p, rm, hk.branch, hk.ahead, hk.behind)
							}

							if hk.addTotal > 0 || hk.delTotal > 0 {
								ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {

									ui.Textf("+%d", hk.addTotal).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Success))

									ui.Textf("-%d", hk.delTotal).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Danger))
								})
							}

							ui.Spacer()

							if hk.busy {
								uikit.RenderLoadingDots("git-rev-load", p.Accent, 3)
							}
							uikit.RenderPillButton(p, "git-rev-open-wt", uikit.IconLayers, i18n.T("t_git_review_btn_worktrees"), false, func() {
								target := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
								rm.Open = false
								m.OpenWorktreeManagerModal(target)
							})

							uikit.RenderPillButton(p, "git-rev-refresh", uikit.IconRefresh, i18n.T("t_git_review_btn_refresh"), false, func() {
								m.refreshGitReviewAsync(rm.FolderPath)
							})

							expLbl := i18n.T("t_codews_dock_maximize_bottom")
							expIcon := uikit.IconMaximize
							if hk.expanded {
								expLbl = i18n.T("t_codews_dock_restore_bottom")
								expIcon = uikit.IconBottomPanel
							}
							uikit.RenderPillButton(p, "git-rev-expand", expIcon, expLbl, hk.expanded, func() {
								rm.Expanded = !rm.Expanded
								m.gitRev.Bump()
							})

							uikit.RenderIconButton(p, "git-rev-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								if !rm.Committing {
									rm.Open = false
									m.bumpOverlayVisibility(&m.gitRev)
								}
							})

						})
					})

					m.renderGitReviewNewBranchBar(p, rm)

					// 2. Main Split Content
					type gitReviewBodyMode struct {
						statusErr string
						notRepo   bool
						locale    string
					}
					ui.DynamicOn(func() gitReviewBodyMode {
						m.gitRev.Track()
						return gitReviewBodyMode{
							statusErr: rm.StatusErr,
							notRepo:   !rm.LoadingStatus && !rm.Status.IsRepo,
							locale:    i18n.Active(),
						}
					}, func(mode gitReviewBodyMode) {
						if mode.statusErr != "" {
							ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(func() {

								ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(26, 26), s.TextColor(p.Danger))

								ui.Text(mode.statusErr).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.Danger))
							})
						} else if mode.notRepo {
							ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(func() {

								ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(26, 26), s.TextColor(p.TextMuted))

								ui.Text(i18n.T("t_git_review_not_repo")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
							})
						} else {
							ui.SplitPercent(
								uikit.BindFloat32(&rm.FileListPercent),
								func() { m.renderGitReviewFileList(p, rm) },
								func() { m.renderGitReviewDiffPane(p, rm) },
							).Limits(ui.SplitLimits{FirstMin: 240, SecondMin: 360}).Reset(25).Key("git-review-split").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
						}
					})

					// 3. Footer Commit Bar
					ui.Show(func() bool {
						m.gitRev.Track()
						return rm.Status.IsRepo
					}, func() {
						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						m.renderGitReviewCommitFooter(p, rm)
					})
				})
			})
		})
	})
}

const gitReviewFileRowHeight = float32(62)

func (m *Module) renderGitReviewFileList(p uikit.Palette, rm *gitReviewModalState) {
	ensureDerived := func() {
		if len(rm.CachedStaged)+len(rm.CachedUnstaged) != len(rm.Status.Changes) {
			rebuildGitReviewDerivedLists(rm)
		}
	}

	ui.Column().Unselectable().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.Background(p.Rail)).Children(func() {
		ui.Show(func() bool {
			m.gitRev.Track()
			ensureDerived()
			return !rm.LoadingStatus && len(rm.CachedStaged) == 0 && len(rm.CachedUnstaged) == 0
		}, func() {
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(20), s.Gap(8)).Children(func() {

				ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(24, 24), s.TextColor(p.Success))

				ui.Text(func() string {
					m.gitRev.Track()
					return i18n.T("t_git_review_clean_title")
				}).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))

				ui.Text(func() string {
					m.gitRev.Track()
					return i18n.T("t_git_review_clean_desc")
				}).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
			})
		}, func() {
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(8, 8), s.Gap(8)).Children(func() {
				// Staged section — ui.List mounted stably so selecting files never resets scrollY.
				ui.Column().Key("grf-staged-sec").Style(
					s.Width(s.Fill), s.Gap(4), s.MinHeight(0),
					s.Grow(func() float32 {
						m.gitRev.Track()
						ensureDerived()
						if len(rm.CachedStaged) == 0 || (len(rm.CachedStaged) <= 3 && len(rm.CachedUnstaged) > 3) {
							return 0
						}
						return 1
					}),
					s.Shrink(func() float32 {
						m.gitRev.Track()
						ensureDerived()
						if len(rm.CachedStaged) == 0 || (len(rm.CachedStaged) <= 3 && len(rm.CachedUnstaged) > 3) {
							return 0
						}
						return 1
					}),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {

						ui.Text(func() string {
							m.gitRev.Track()
							ensureDerived()
							return i18n.Tf("t_git_review_staged_header", i18n.Args{"count": len(rm.CachedStaged)})
						}).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Success), s.Grow(1), s.SingleLine(true))
						ui.Show(func() bool {
							m.gitRev.Track()
							ensureDerived()
							return len(rm.CachedStaged) > 0
						}, func() {
							m.renderCompactGitActionBtn(p, "unstage-all", nil, i18n.T("t_git_review_btn_unstage_all"), p.TextSecondary, func() {
								m.unstageGitFilesAsync()
							})
						})
					})

					ui.Show(func() bool {
						m.gitRev.Track()
						ensureDerived()
						return len(rm.CachedStaged) > 0
					}, func() {
						ui.List(func() []gitops.FileChange {
							m.gitRev.Track()
							ensureDerived()
							return rm.CachedStaged
						}, func(ch gitops.FileChange) string {
							return "s:" + ch.RelPath
						}, func(ch gitops.FileChange, _ ui.ListRow) {
							m.renderGitReviewFileRow(p, rm, ch)
						}).RowHeight(gitReviewFileRowHeight).Key("grf-staged-list").Style(
							s.Width(s.Fill), s.Gap(4), s.MinHeight(0),
							s.Grow(func() float32 {
								m.gitRev.Track()
								ensureDerived()
								if len(rm.CachedStaged) <= 3 && len(rm.CachedUnstaged) > 3 {
									return 0
								}
								return 1
							}),
							s.Height(func() s.Length {
								m.gitRev.Track()
								ensureDerived()
								if len(rm.CachedStaged) <= 3 && len(rm.CachedUnstaged) > 3 {
									return s.Px(float32(len(rm.CachedStaged))*gitReviewFileRowHeight + float32(max(0, len(rm.CachedStaged)-1))*4 + 2)
								}
								return s.Auto
							}),
						)
					})
				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.NoShrink(true))

				// Unstaged section — ui.List mounted stably so selecting files never resets scrollY.
				ui.Column().Key("grf-unstaged-sec").Style(
					s.Width(s.Fill), s.Gap(4), s.MinHeight(0),
					s.Grow(func() float32 {
						m.gitRev.Track()
						ensureDerived()
						if len(rm.CachedUnstaged) == 0 || (len(rm.CachedUnstaged) <= 3 && len(rm.CachedStaged) > 3) {
							return 0
						}
						return 1
					}),
					s.Shrink(func() float32 {
						m.gitRev.Track()
						ensureDerived()
						if len(rm.CachedUnstaged) == 0 || (len(rm.CachedUnstaged) <= 3 && len(rm.CachedStaged) > 3) {
							return 0
						}
						return 1
					}),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {

						ui.Text(func() string {
							m.gitRev.Track()
							ensureDerived()
							return i18n.Tf("t_git_review_unstaged_header", i18n.Args{"count": len(rm.CachedUnstaged)})
						}).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Warning), s.Grow(1), s.SingleLine(true))
						ui.Show(func() bool {
							m.gitRev.Track()
							ensureDerived()
							return len(rm.CachedUnstaged) > 0
						}, func() {
							m.renderCompactGitActionBtn(p, "stage-all", nil, i18n.T("t_git_review_btn_stage_all"), p.Accent, func() {
								m.stageGitFilesAsync()
							})
						})
					})

					ui.Show(func() bool {
						m.gitRev.Track()
						ensureDerived()
						return len(rm.CachedUnstaged) > 0
					}, func() {
						ui.List(func() []gitops.FileChange {
							m.gitRev.Track()
							ensureDerived()
							return rm.CachedUnstaged
						}, func(ch gitops.FileChange) string {
							return "u:" + ch.RelPath
						}, func(ch gitops.FileChange, _ ui.ListRow) {
							m.renderGitReviewFileRow(p, rm, ch)
						}).RowHeight(gitReviewFileRowHeight).Key("grf-unstaged-list").Style(
							s.Width(s.Fill), s.Gap(4), s.MinHeight(0),
							s.Grow(func() float32 {
								m.gitRev.Track()
								ensureDerived()
								if len(rm.CachedUnstaged) <= 3 && len(rm.CachedStaged) > 3 {
									return 0
								}
								return 1
							}),
							s.Height(func() s.Length {
								m.gitRev.Track()
								ensureDerived()
								if len(rm.CachedUnstaged) <= 3 && len(rm.CachedStaged) > 3 {
									return s.Px(float32(len(rm.CachedUnstaged))*gitReviewFileRowHeight + float32(max(0, len(rm.CachedUnstaged)-1))*4 + 2)
								}
								return s.Auto
							}),
						)
					})
				})
			})
		})
	})
}

func (m *Module) renderGitReviewFileRow(p uikit.Palette, rm *gitReviewModalState, ch gitops.FileChange) {
	relPath := ch.RelPath
	staged := ch.Staged
	type gitFileRowKey struct {
		sel     bool
		code    string
		added   int
		removed int
		locale  string
	}
	lookupLatest := func() gitops.FileChange {
		list := rm.CachedUnstaged
		if staged {
			list = rm.CachedStaged
		}
		for _, it := range list {
			if it.RelPath == relPath {
				return it
			}
		}
		return ch
	}
	ui.DynamicOn(func() gitFileRowKey {
		m.gitRev.Track()
		cur := lookupLatest()
		return gitFileRowKey{
			sel:     rm.SelectedRelPath == relPath && rm.SelectedStaged == staged,
			code:    cur.Code,
			added:   cur.AddedLines,
			removed: cur.RemovedLines,
			locale:  i18n.Active(),
		}
	}, func(rk gitFileRowKey) {
		cur := lookupLatest()
		codeCol := gitCodeColor(p, rk.code)
		if codeCol == s.Transparent {
			codeCol = p.TextSecondary
		}
		stageTag := "u"
		if staged {
			stageTag = "s"
		}
		rowKey := "grf-" + stageTag + "-" + relPath

		rowBg := p.Card
		rowBorder := p.Border.Alpha(0.6)
		hoverStyle := s.Hover(s.Background(p.CardHover), s.BorderColor(p.Border))
		if rk.sel {
			rowBg = p.CardSelected
			rowBorder = p.AccentBorder
			hoverStyle = s.Of()
		}

		row := ui.ButtonBase().Key(rowKey).Style(
			s.Width(s.Fill), s.Height(gitReviewFileRowHeight), s.Padding(6, 8), s.Radius(7),
			s.Background(rowBg), s.BorderWidth(1), s.BorderColor(rowBorder), hoverStyle,
			s.Justify(s.Start), s.Align(s.Stretch), s.Cursor(s.CursorPointer),
		).Label(relPath)

		row.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.SpaceBetween), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {

					ui.Box().Style(uikit.SizeAttr(18, 18), s.Radius(4), s.Background(codeCol.Alpha(0.15)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {

						ui.Text(rk.code).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(codeCol))
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {

						ui.Text(path.Base(relPath)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
						if dir := path.Dir(relPath); dir != "" && dir != "." {

							ui.Text(dir).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
						}
					})
					if rk.added > 0 || rk.removed > 0 {
						ui.Row().Style(s.Gap(3), s.Align(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
							if rk.added > 0 {

								ui.Textf("+%d", rk.added).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.Success))
							}
							if rk.removed > 0 {

								ui.Textf("-%d", rk.removed).Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.Danger))
							}
						})
					}
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
					ui.Spacer()
					if staged {
						m.renderCompactGitActionBtn(p, "uns-"+rowKey, nil, i18n.T("t_git_review_btn_unstage"), p.TextSecondary, func() {
							m.unstageGitFilesAsync(relPath)
						})
					} else {
						m.renderCompactGitActionBtn(p, "stg-"+rowKey, nil, i18n.T("t_git_review_btn_stage"), p.Accent, func() {
							m.stageGitFilesAsync(relPath)
						})
						m.renderCompactGitActionBtn(p, "rev-"+rowKey, nil, i18n.T("t_git_review_btn_revert"), p.Danger, func() {
							m.confirmAndRevertGitFile(cur)
						})
					}
				})
			})
		})
		row.OnClick(uikit.Action(func() {
			m.selectGitReviewFile(relPath, staged)
		}))
	})
}

func (m *Module) renderGitReviewDiffPane(p uikit.Palette, rm *gitReviewModalState) {
	ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
		// Diff toolbar
		type gitDiffToolbarKey struct {
			relPath string
			viewer  *editor.DiffState
			hasDiff bool
			add     int
			del     int
			hunks   int
			staged  bool
			layout  editor.DiffLayout
			wrap    bool
			locale  string
		}
		ui.DynamicOn(func() gitDiffToolbarKey {
			m.gitRev.Track()
			var add, del int
			if rm.DiffViewer != nil {
				if !rm.DiffStatsReady && !rm.DiffViewer.Comparing() {
					rm.DiffAddLines, rm.DiffDelLines = rm.DiffViewer.Stats()
					rm.DiffStatsReady = true
				}
				add, del = rm.DiffAddLines, rm.DiffDelLines
			}
			return gitDiffToolbarKey{
				relPath: rm.SelectedRelPath,
				viewer:  rm.DiffViewer,
				hasDiff: rm.DiffViewer != nil,
				add:     add,
				del:     del,
				hunks:   len(rm.DiffHunks),
				staged:  rm.SelectedStaged,
				layout:  rm.DiffLayout,
				wrap:    rm.DiffSoftWrap,
				locale:  i18n.Active(),
			}
		}, func(tk gitDiffToolbarKey) {
			ui.Row().Unselectable().Style(s.MinHeight(36), s.NoShrink(true), s.Padding(5, 12), s.Gap(6), s.Wrap(true), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {

				if tk.relPath != "" {

					ui.Text(tk.relPath).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)
				} else {

					ui.Text(i18n.T("t_git_review_select_file_hint")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
				}

				if tk.hasDiff {
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {

						ui.Textf("+%d", tk.add).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Success))

						ui.Textf("-%d", tk.del).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Danger))
					})
				}
				if tk.hunks > 0 {
					m.renderGitReviewHunkToolbarMenu(p, rm)
				}
				if tk.relPath != "" {
					absTarget := filepath.Join(firstNonEmpty(rm.RepoRoot, rm.FolderPath), filepath.FromSlash(tk.relPath))
					m.renderCompactGitActionBtn(p, "gdiff-hist", uikit.IconHistory, i18n.T("t_git_timeline_tab"), p.TextSecondary, func() {
						m.OpenFileGitHistoryModal(absTarget, false)
					})
					m.renderCompactGitActionBtn(p, "gdiff-blame", uikit.IconUser, i18n.T("t_git_blame_tab"), p.TextSecondary, func() {
						m.OpenFileGitHistoryModal(absTarget, true)
					})
				}
				if tk.viewer != nil {
					uikit.RenderDiffHunkNav(tk.viewer, p, "gdiff")
				}
				uikit.RenderToggleChip(p, "gdiff-split", i18n.T("t_git_review_layout_split"), tk.layout == editor.DiffSplit, func() {
					rm.DiffLayout = editor.DiffSplit
					if rm.DiffViewer != nil {
						rm.DiffViewer.Layout = editor.DiffSplit
					}
					m.gitRev.Bump()
				})

				uikit.RenderToggleChip(p, "gdiff-unified", i18n.T("t_git_review_layout_unified"), tk.layout == editor.DiffUnified, func() {
					rm.DiffLayout = editor.DiffUnified
					if rm.DiffViewer != nil {
						rm.DiffViewer.Layout = editor.DiffUnified
					}
					m.gitRev.Bump()
				})

				uikit.RenderToggleChip(p, "gdiff-wrap", i18n.T("t_git_review_soft_wrap"), tk.wrap, func() {
					rm.DiffSoftWrap = !rm.DiffSoftWrap
					if rm.DiffViewer != nil {
						rm.DiffViewer.Wrap = rm.DiffSoftWrap
					}
					m.gitRev.Bump()
				})

			})
		})

		type diffViewKey struct {
			loading bool
			errMsg  string
			viewer  *editor.DiffState
			relPath string
			layout  editor.DiffLayout
			wrap    bool
			empty   bool
			locale  string
		}
		ui.DynamicOn(func() diffViewKey {
			m.gitRev.Track()
			empty := rm.DiffViewer != nil && len(rm.DiffViewer.Hunks()) == 0 && !rm.DiffViewer.Comparing()
			return diffViewKey{
				loading: rm.DiffLoading,
				errMsg:  rm.DiffErr,
				viewer:  rm.DiffViewer,
				relPath: rm.SelectedRelPath,
				layout:  rm.DiffLayout,
				wrap:    rm.DiffSoftWrap,
				empty:   empty,
				locale:  i18n.Active(),
			}
		}, func(k diffViewKey) {
			if k.loading {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
					uikit.RenderLoadingDots("gdiff-loading", p.Accent, 4)

					ui.Text(i18n.T("t_git_review_diff_loading")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
				})
				return
			}

			if k.errMsg != "" {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(20), s.Gap(6)).Children(func() {

					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(22, 22), s.TextColor(p.Danger))

					ui.Text(k.errMsg).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
				})
				return
			}

			if k.viewer == nil {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(20), s.Gap(6)).Children(func() {

					ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))

					ui.Text(i18n.T("t_git_review_select_file_hint")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
				})
				return
			}

			k.viewer.Layout = k.layout
			k.viewer.Wrap = k.wrap

			if k.empty {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(20), s.Gap(6)).Children(func() {

					ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))

					ui.Text(i18n.T("t_git_review_diff_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
				})
				return
			}

			uikit.RenderDiffWithMinimap(k.viewer, p, uikit.DiffMinimapOptions{
				Key:        "git-diff-view-" + k.relPath,
				FontOffset: -0.5,
			})
		})
	})
}

func (m *Module) renderGitReviewCommitFooter(p uikit.Palette, rm *gitReviewModalState) {
	ui.Column().Style(s.NoShrink(true), s.Padding(10, 16), s.Gap(8), s.Background(p.Card)).Children(func() {

		ui.Show(func() bool {
			m.gitRev.Track()
			return rm.ActionErr != ""
		}, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(5, 8), s.Radius(6), s.Background(p.DangerSoft), s.Gap(6), s.Align(s.Center)).Children(func() {

				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Danger), s.NoShrink(true))

				ui.Text(func() string {
					m.gitRev.Track()
					return rm.ActionErr
				}).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger), s.Grow(1))
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {

			inpBox := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(34), s.Padding(0, 10), s.Radius(8), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center))
			inpBox.Children(func() {
				msgSig := uikit.BindString(&rm.CommitMessage)
				// Sync AI-generated or cleared CommitMessage back into the input signal when gitRev bumps.
				ui.Watch(func() string {
					m.gitRev.Track()
					return rm.CommitMessage
				}, func(_, next string) {
					if msgSig.Peek() != next {
						msgSig.Set(next)
					}
				})
				inp := ui.TextInputBase(msgSig).
					Placeholder(i18n.T("t_git_review_commit_placeholder")).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEnter && (k.Mods == ui.Ctrl || k.Mods == ui.Cmd) {
							uikit.Action(func() {
								m.commitGitChangesAsync()
							})()
							return true
						}
						return false
					})
				inp.Key("git-commit-msg").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.TextColor(p.Text)).
					Label(i18n.T("t_git_review_commit_a11y"))
			})

			type gitCommitBtnsKey struct {
				stagedCnt  int
				hasChanges bool
				genAI      bool
				committing bool
				locale     string
			}
			ui.DynamicOn(func() gitCommitBtnsKey {
				m.gitRev.Track()
				return gitCommitBtnsKey{
					stagedCnt:  rm.Status.StagedCount(),
					hasChanges: len(rm.Status.Changes) > 0,
					genAI:      rm.GeneratingAI,
					committing: rm.Committing,
					locale:     i18n.Active(),
				}
			}, func(bk gitCommitBtnsKey) {
				aiLbl := i18n.T("t_git_review_btn_ai_msg")
				if bk.genAI {
					aiLbl = i18n.T("t_git_review_btn_ai_generating")
				}
				uikit.RenderPillButton(p, "git-ai-msg", uikit.IconSparkle, aiLbl, bk.genAI, func() {
					if !rm.GeneratingAI {
						m.generateAICommitMessageAsync()
					}
				})

				if bk.stagedCnt == 0 && bk.hasChanges {
					uikit.RenderPillButton(p, "git-foot-stage-all", uikit.IconPlus, i18n.T("t_git_review_btn_stage_all"), false, func() {
						m.stageGitFilesAsync()
					})

				}

				commitLbl := i18n.T("t_git_review_btn_commit")
				if bk.stagedCnt > 0 {
					commitLbl = i18n.Tf("t_git_review_btn_commit_count", i18n.Args{"count": bk.stagedCnt})
				}
				uikit.RenderPrimaryAction(p, "git-commit-submit", uikit.IconCheck, commitLbl, func() {
					if !rm.Committing {
						m.commitGitChangesAsync()
					}
				})
			})

		})
	})
}

func (m *Module) renderWorktreeManagerModal(p uikit.Palette) {
	c := ui.Current()
	m.syncGitPalette(p)

	ui.Show(func() bool {
		m.gitRev.Track()
		_ = m.modalRev.Get()
		return m.gitUI != nil && m.gitUI.Worktree.Open
	}, func() {
		ui.Overlay(func() {
			wm := &m.gitUI.Worktree
			winSz := c.Size().Peek()
			winW, winH := winSz.Width, winSz.Height
			modalW := float32(980)
			if winW > 0 {
				modalW = min(max(float32(520), winW*0.78), float32(1140))
				if winW-32 < modalW {
					modalW = max(float32(480), winW-32)
				}
			}
			modalH := float32(740)
			if winH > 0 {
				modalH = min(max(float32(420), winH*0.80), float32(840))
				if winH-40 < modalH {
					modalH = max(float32(380), winH-40)
				}
			}

			mask := uikit.NewDialogMaskLock("git-wt", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.gitRev.Track()
					return wm.Busy
				},
				OnClose: uikit.Action(func() {
					wm.Open = false
					m.bumpOverlayVisibility(&m.gitRev)
				}),
			})
			back := ui.Box().Key("git-wt-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(45), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 45)

			ui.Box().Key("git-wt-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Padding(10, 14, 14, 14), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(46), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("git-wt-panel").Selectable().Style(s.Width(modalW), s.MaxWidth(s.Percent(100)), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, modalH, 24)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_git_wt_dialog_label"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. Header
					type gitWTHdrKey struct {
						repoName string
						busy     bool
						locale   string
					}
					ui.DynamicOn(func() gitWTHdrKey {
						m.gitRev.Track()
						return gitWTHdrKey{
							repoName: filepath.Base(firstNonEmpty(wm.RepoRoot, wm.FolderPath)),
							busy:     wm.Loading || wm.Busy,
							locale:   i18n.Active(),
						}
					}, func(hk gitWTHdrKey) {
						ui.Row().Unselectable().Style(s.Height(48), s.NoShrink(true), s.Padding(0, 16), s.Gap(8), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {

							ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))

							ui.Text(i18n.T("t_git_wt_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
							if hk.repoName != "" && hk.repoName != "." {
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, hk.repoName)
							}
							ui.Spacer()
							if hk.busy {
								uikit.RenderLoadingDots("git-wt-load", p.Accent, 3)
							}
							uikit.RenderPrimaryAction(p, "git-wt-new-toggle", uikit.IconPlus, i18n.T("t_git_wt_btn_new"), func() {
								wm.CreateOpen = !wm.CreateOpen
								wm.ErrMsg = ""
								m.gitRev.Bump()
							})

							uikit.RenderPillButton(p, "git-wt-open-rev", uikit.IconDiff, i18n.T("t_git_wt_btn_review"), false, func() {
								target := firstNonEmpty(wm.RepoRoot, wm.FolderPath)
								wm.Open = false
								m.OpenGitReviewModal(target)
							})

							uikit.RenderPillButton(p, "git-wt-refresh", uikit.IconRefresh, i18n.T("t_git_wt_btn_refresh"), false, func() {
								m.refreshWorktreeListAsync(wm.FolderPath)
							})

							uikit.RenderIconButton(p, "git-wt-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								if !wm.Busy {
									wm.Open = false
									m.bumpOverlayVisibility(&m.gitRev)
								}
							})

						})
					})

					// 2. Body (ScrollView mounted outside DynamicOn to preserve scrollY)
					ui.ScrollView().Style(s.Grow(1), s.MinHeight(240), s.Width(s.Fill)).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16), s.Gap(12)).Children(func() {
							ui.Show(func() bool {
								m.gitRev.Track()
								return wm.CreateOpen
							}, func() {
								m.renderWorktreeCreateForm(p, wm)
							})

							type gitWTBodyKey struct {
								errMsg        string
								hasMerge      bool
								mergeOK       bool
								mergeSrc      string
								mergeTgt      string
								mergeErr      string
								conflictCount int
								loading       bool
								wtCount       int
								wtHash        uint64
								locale        string
							}
							ui.DynamicOn(func() gitWTBodyKey {
								m.gitRev.Track()
								_ = m.termRev.Get()
								k := gitWTBodyKey{
									errMsg:   wm.ErrMsg,
									mergeErr: wm.LastMergeErr,
									loading:  wm.Loading,
									wtCount:  len(wm.Worktrees),
									locale:   i18n.Active(),
								}
								if wm.LastMerge != nil {
									k.hasMerge = true
									k.mergeOK = wm.LastMerge.Merged
									k.mergeSrc = wm.LastMerge.SourceBranch
									k.mergeTgt = wm.LastMerge.TargetBranch
									k.conflictCount = len(wm.LastMerge.ConflictFiles)
								}
								var h uint64 = 14695981039346656037
								mixStr := func(v string) {
									for i := 0; i < len(v); i++ {
										h ^= uint64(v[i])
										h *= 1099511628211
									}
									h ^= 0xff
									h *= 1099511628211
								}
								mixInt := func(v int) {
									h ^= uint64(v)
									h *= 1099511628211
								}
								if m.privacyMask() {
									mixInt(1)
								} else {
									mixInt(0)
								}
								for i := range wm.Worktrees {
									wt := wm.Worktrees[i]
									mixStr(wt.Path)
									mixStr(wt.Branch)
									mixStr(wt.HeadSHA)
									if wt.IsMain {
										mixInt(1)
									} else {
										mixInt(0)
									}
									if wt.Clean {
										mixInt(1)
									} else {
										mixInt(0)
									}
									mixInt(wt.ChangedFiles)
									mixInt(wt.AddedLines)
									mixInt(wt.RemovedLines)
									mixInt(m.activeTerminalCountForWorktree(wt))
								}
								k.wtHash = h
								return k
							}, func(bk gitWTBodyKey) {
								if bk.errMsg != "" {

									ui.Row().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(p.DangerSoft), s.Gap(7), s.Align(s.Center)).Children(func() {

										ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))

										ui.Text(bk.errMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
									})
								}
								if bk.hasMerge {
									m.renderWorktreeMergeBanner(p, wm)
								}

								if bk.wtCount == 0 && !bk.loading {
									ui.Column().Style(s.Width(s.Fill), s.Padding(28, 16), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {

										ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(26, 26), s.TextColor(p.TextMuted))

										ui.Text(i18n.T("t_git_wt_empty_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))

										ui.Text(i18n.T("t_git_wt_empty_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
									})
								} else {
									for i := range wm.Worktrees {
										m.renderWorktreeCard(p, wm, wm.Worktrees[i])
									}
								}
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderWorktreeCreateForm(p uikit.Palette, wm *gitWorktreeManagerState) {
	branchRev := ui.NewSignal[uint64](0)
	ui.Column().Key("git-wt-create-form").Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(10), s.Radius(10), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.AccentBorder)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(2), s.MinWidth(0), s.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_git_wt_create_branch_label"), "")
				ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
					inp := uikit.RenderStyledInput(p, "git-wt-new-branch", &wm.NewBranch, i18n.T("t_git_wt_create_branch_placeholder"), i18n.T("t_git_wt_create_branch_a11y"), false)
					inp.OnChange(func() { branchRev.Set(branchRev.Peek() + 1) })
				})
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
				uikit.RenderFieldLabel(p, i18n.T("t_git_wt_create_base_label"), "")
				ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
					uikit.RenderStyledInput(p, "git-wt-new-base", &wm.NewBaseRef, i18n.T("t_git_wt_create_base_placeholder"), i18n.T("t_git_wt_create_base_a11y"), false)
				})
			})
		})

		ui.DynamicOn(branchRev.Get, func(uint64) {
			previewBranch := firstNonEmpty(gitops.SanitizeBranchName(wm.NewBranch), "feat_branch")

			if wtPreview, _, err := gitops.ComputeWorktreePath(firstNonEmpty(wm.RepoRoot, wm.FolderPath), previewBranch); err == nil && wtPreview != "" {

				ui.Text(i18n.Tf("t_git_wt_create_path_preview", i18n.Args{"path": wtPreview})).
					Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(14), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Switch(uikit.BindBool(&wm.NewCopyEnv), i18n.T("t_git_wt_create_copy_env")).Key("git-wt-copy-env").Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(400))), s.TextColor(p.Text))
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {

				ui.Text(i18n.T("t_git_wt_create_port_offset")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))

				ui.Row().Style(s.Width(64), s.Height(26), s.Padding(0, 7), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight).Children(func() {
					ui.TextInputBase(uikit.BindString(&wm.NewPortOffsetStr)).
						Placeholder("10").Key("git-wt-port-off").Style(s.Grow(1), s.MinWidth(0), s.Font(p.Mono()), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).Label(i18n.T("t_git_wt_create_port_a11y"))
				})
			})
			ui.Spacer()
			uikit.RenderPillButton(p, "git-wt-do-create", uikit.IconCheck, i18n.T("t_git_wt_btn_create"), false, func() {
				if !wm.Busy {
					m.createWorktreeFromModalAsync(false)
				}
			})

			uikit.RenderPrimaryAction(p, "git-wt-do-create-term", uikit.IconTerminal, i18n.T("t_git_wt_btn_create_and_term"), func() {
				if !wm.Busy {
					m.createWorktreeFromModalAsync(true)
				}
			})

		})
	})
}

func (m *Module) renderWorktreeMergeBanner(p uikit.Palette, wm *gitWorktreeManagerState) {
	mr := wm.LastMerge
	if mr == nil {
		return
	}

	if mr.Merged && wm.LastMergeErr == "" {

		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(8), s.Background(p.SuccessSoft), s.BorderWidth(1), s.BorderColor(p.Success.Alpha(0.35)), s.Gap(8), s.Align(s.Center)).Children(func() {

			ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Success), s.NoShrink(true))

			ui.Text(i18n.Tf("t_git_wt_merge_ok_banner", i18n.Args{
				"source": mr.SourceBranch,
				"target": mr.TargetBranch,
			})).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Success), s.Grow(1))
		})
		return
	}
	bannerText := wm.LastMergeErr
	if len(mr.ConflictFiles) > 0 {
		bannerText = i18n.Tf("t_git_wt_merge_conflict_banner", i18n.Args{
			"source": mr.SourceBranch,
			"target": mr.TargetBranch,
			"files":  strings.Join(mr.ConflictFiles, ", "),
		})
	}

	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Radius(8), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35)), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {

		ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))

		ui.Text(bannerText).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
		uikit.RenderPillButton(p, "git-wt-conf-rev", uikit.IconDiff, i18n.T("t_git_wt_btn_review"), false, func() {
			target := firstNonEmpty(wm.RepoRoot, wm.FolderPath)
			wm.Open = false
			m.OpenGitReviewModal(target)
		})

	})
}

func (m *Module) renderWorktreeCard(p uikit.Palette, wm *gitWorktreeManagerState, wt gitops.WorktreeInfo) {
	activeTerms := m.activeTerminalCountForWorktree(wt)
	cardBorder := p.Border
	if wt.IsMain {
		cardBorder = p.AccentBorder
	} else if activeTerms > 0 {
		cardBorder = p.Success.Alpha(0.45)
	}

	ui.Column().Key("git-wt-card-"+wt.Path).Style(s.Width(s.Fill), s.Padding(11, 13), s.Gap(8), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(cardBorder)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))

			ui.Text(firstNonEmpty(wt.Branch, "(detached)")).Style(s.FontSize(p.FS(13)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
			if wt.IsMain {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_git_wt_badge_main"))
			}
			if wt.HeadSHA != "" {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, wt.HeadSHA)
			}
			if activeTerms > 0 {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_git_wt_badge_terms", i18n.Args{"count": activeTerms}))
			}
			ui.Spacer()

			if wt.Clean {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_git_wt_badge_clean"))
			} else {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_git_wt_badge_dirty", i18n.Args{"count": wt.ChangedFiles}))
				if wt.AddedLines > 0 || wt.RemovedLines > 0 {
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {

						ui.Textf("+%d", wt.AddedLines).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Success))

						ui.Textf("-%d", wt.RemovedLines).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Danger))
					})
				}
			}
		})

		ui.Text(m.maskPath(wt.Path)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)

		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
			uikit.RenderPillButton(p, "wt-rev-"+wt.Path, uikit.IconDiff, i18n.T("t_git_wt_btn_review"), false, func() {
				wm.Open = false
				m.OpenGitReviewModal(wt.Path)
			})

			uikit.RenderPillButton(p, "wt-term-"+wt.Path, uikit.IconTerminal, i18n.T("t_git_wt_btn_open_term"), false, func() {
				m.openWorktreeInTerminal(wt, 0, nil)
			})

			if !wt.IsMain {
				uikit.RenderPrimaryAction(p, "wt-merge-"+wt.Path, uikit.IconSwitch, i18n.T("t_git_wt_btn_merge"), func() {
					if !wm.Busy {
						m.mergeWorktreeBranchAsync(wt)
					}
				})

				ui.Spacer()
				uikit.RenderDangerAction(p, "wt-rm-"+wt.Path, uikit.IconTrash, i18n.T("t_git_wt_btn_remove"), func() {
					if !wm.Busy {
						m.confirmAndRemoveWorktree(wt, true)
					}
				})

			}
		})
	})
}
