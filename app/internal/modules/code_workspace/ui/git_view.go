package ui

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// renderWorkspaceFolderGitBadge renders a compact Git branch and dirty-count badge
// inside a workspace root folder row. Clicking opens Git Diff Review; right-click opens Git actions.
func (m *Module) renderWorkspaceFolderGitBadge(c *ui.Context, p uikit.Palette, folderPath string) {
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
	changedCnt := st.ChangedFileCount()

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

	badgeBtn := ui.ButtonBase(c.Key("git-fbadge-"+normalizeGitFolderKey(trimmed))).
		Height(19).Padding(0, 6).MaxWidth(108).Radius(99).
		Background(bg).AlignItems(ui.Center).Gap(4).
		Cursor(ui.CursorPointer).Label(tip).Shrink(0)
	if badgeBtn.Hovered() {
		badgeBtn.Border(1, fg.Alpha(0.5))
	}
	badgeBtn.Children(func() {
		ui.Box(c).Size(5, 5).Radius(99).Background(dotCol).Shrink(0)
		ui.Text(c, branch).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
			TextColor(fg).Direction(ui.LeftToRight).SingleLine().Shrink(1)
		if changedCnt > 0 {
			ui.Textf(c, "*%d", changedCnt).FontSize(p.FS(9.5)).FontWeight(p.FW(700)).
				FontFeatures("tnum").TextColor(fg).Direction(ui.LeftToRight).Shrink(0).SingleLine()
		}
	})
	if badgeBtn.Clicked() {
		m.OpenGitReviewModal(trimmed)
	}
	badgeBtn.ContextMenu(func(menu *ui.Menu) {
		if menu.Item(i18n.T("t_git_menu_review")).Chosen() {
			m.OpenGitReviewModal(trimmed)
		}
		if menu.Item(i18n.T("t_git_menu_worktrees")).Chosen() {
			m.OpenWorktreeManagerModal(trimmed)
		}
		menu.Separator()
		if menu.Item(i18n.T("t_git_menu_refresh")).Chosen() {
			m.refreshGitStatusAsync(trimmed, true)
		}
	})
}

// renderTerminalSessionWorktreeStrip renders the bound Worktree branch badge and quick
// Review / Merge action buttons for a terminal session bound to an isolated Git worktree.
func (m *Module) renderTerminalSessionWorktreeStrip(c *ui.Context, p uikit.Palette, sess *embeddedTermSession) {
	wt, ok := m.sessionWorktreeInfo(sess)
	if !ok {
		return
	}
	ui.Row(c.Key("twt-strip-"+sess.ID)).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Row(c).Padding(1, 6).Radius(99).Background(p.PurpleSoft).Border(1, p.Purple.Alpha(0.32)).
			Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, uikit.IconLayers).Size(9.5, 9.5).TextColor(p.Purple).Shrink(0)
			ui.Text(c, wt.WorktreeBranch).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
				TextColor(p.Purple).Direction(ui.LeftToRight).MaxWidth(110).SingleLine()
			if wt.AssignedPort > 0 {
				ui.Textf(c, ":%d", wt.AssignedPort).FontSize(p.FS(9)).Font(p.Mono()).
					FontFeatures("tnum").TextColor(p.Cyan).Direction(ui.LeftToRight).Shrink(0).SingleLine()
			}
		})
		if m.renderCompactGitActionBtn(c, p, "twt-rev-"+sess.ID, uikit.IconDiff, i18n.T("t_termcmd_wt_btn_review"), p.Accent) {
			m.OpenGitReviewModal(wt.WorktreePath)
		}
		if m.renderCompactGitActionBtn(c, p, "twt-mrg-"+sess.ID, uikit.IconSwitch, i18n.T("t_termcmd_wt_btn_merge"), p.Success) {
			m.OpenWorktreeManagerModal(firstNonEmpty(wt.RepoRoot, wt.WorktreePath))
		}
	})
}

func (m *Module) renderCompactGitActionBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, label string, fg ui.Color) bool {
	btn := ui.ButtonBase(c.Key("cgab-"+key)).Height(20).Padding(0, 6).Radius(5).
		AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if btn.Hovered() {
		btn.Background(fg.Alpha(0.16)).Border(1, fg.Alpha(0.45))
	} else {
		btn.Background(p.SurfaceSub).Border(1, p.Border)
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(9.5, 9.5).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(p.FS(10)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func (m *Module) renderGitReviewModal(c *ui.Context, p uikit.Palette) {
	m.syncGitPalette(p)
	if m.gitUI == nil || !m.gitUI.Review.Open {
		return
	}
	rm := &m.gitUI.Review
	winW, winH := c.Size()
	modalW := float32(1060)
	if winW > 0 && winW-36 < modalW {
		modalW = max(float32(520), winW-36)
	}
	modalH := float32(720)
	if winH > 0 && winH-48 < modalH {
		modalH = max(float32(420), winH-48)
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("git-review-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(44).Children(func() {
			back := ui.Box(c.Key("git-review-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !rm.Committing {
				rm.Open = false
			}

			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().PassThrough().ZIndex(2).Children(func() {
				panel := ui.Column(c.Key("git-review-panel")).Width(modalW).Height(modalH).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_git_review_dialog_label")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. Header bar
					ui.Row(c).Unselectable().Height(48).Shrink(0).Padding(0, 16).Gap(8).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconDiff).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_git_review_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()

						repoLabel := filepath.Base(firstNonEmpty(rm.RepoRoot, rm.FolderPath))
						if repoLabel != "" && repoLabel != "." {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, repoLabel)
						}
						if rm.Status.IsRepo && rm.Status.Branch != "" {
							branchText := rm.Status.Branch
							if rm.Status.Ahead > 0 {
								branchText += fmt.Sprintf(" +%d", rm.Status.Ahead)
							}
							if rm.Status.Behind > 0 {
								branchText += fmt.Sprintf(" -%d", rm.Status.Behind)
							}
							ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, branchText)
							})
						}
						addTotal, delTotal := rm.Status.TotalDiffLines()
						if addTotal > 0 || delTotal > 0 {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Direction(ui.LeftToRight).Shrink(0).Children(func() {
								ui.Textf(c, "+%d", addTotal).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Success)
								ui.Textf(c, "-%d", delTotal).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Danger)
							})
						}

						ui.Spacer(c)

						if rm.LoadingStatus || rm.ActionBusy {
							uikit.RenderLoadingDots(c, "git-rev-load", p.Accent, 3)
						}
						if uikit.RenderPillButton(c, p, "git-rev-open-wt", uikit.IconLayers, i18n.T("t_git_review_btn_worktrees"), false) {
							target := firstNonEmpty(rm.RepoRoot, rm.FolderPath)
							rm.Open = false
							m.OpenWorktreeManagerModal(target)
						}
						if uikit.RenderPillButton(c, p, "git-rev-refresh", uikit.IconRefresh, i18n.T("t_git_review_btn_refresh"), false) {
							m.refreshGitReviewAsync(rm.FolderPath)
						}
						if uikit.RenderIconButton(c, p, "git-rev-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !rm.Committing {
							rm.Open = false
						}
					})

					// 2. Main Split Content
					if rm.StatusErr != "" {
						ui.Column(c).Grow(1).Center().Padding(24).Gap(8).Children(func() {
							ui.Icon(c, uikit.IconAlert).Size(26, 26).TextColor(p.Danger)
							ui.Text(c, rm.StatusErr).FontSize(p.FS(12.5)).TextColor(p.Danger)
						})
					} else if !rm.LoadingStatus && !rm.Status.IsRepo {
						ui.Column(c).Grow(1).Center().Padding(24).Gap(8).Children(func() {
							ui.Icon(c, uikit.IconFolder).Size(26, 26).TextColor(p.TextMuted)
							ui.Text(c, i18n.T("t_git_review_not_repo")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
						})
					} else {
						ui.Row(c).Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Children(func() {
							m.renderGitReviewFileList(c, p, rm)
							ui.Box(c).Width(1).FillHeight().Background(p.Divider)
							m.renderGitReviewDiffPane(c, p, rm)
						})
					}

					// 3. Footer Commit Bar
					if rm.Status.IsRepo {
						ui.Box(c).Height(1).FillWidth().Background(p.Divider)
						m.renderGitReviewCommitFooter(c, p, rm)
					}
				})
			})
		})
	})
}

func (m *Module) renderGitReviewFileList(c *ui.Context, p uikit.Palette, rm *gitReviewModalState) {
	staged := make([]gitops.FileChange, 0, len(rm.Status.Changes))
	unstaged := make([]gitops.FileChange, 0, len(rm.Status.Changes))
	for _, ch := range rm.Status.Changes {
		if ch.Staged {
			staged = append(staged, ch)
		} else {
			unstaged = append(unstaged, ch)
		}
	}

	ui.Column(c).Unselectable().Width(312).Shrink(0).FillHeight().Background(p.Rail).Children(func() {
		if !rm.LoadingStatus && len(staged) == 0 && len(unstaged) == 0 {
			ui.Column(c).Grow(1).Center().Padding(20).Gap(8).Children(func() {
				ui.Icon(c, uikit.IconCheck).Size(24, 24).TextColor(p.Success)
				ui.Text(c, i18n.T("t_git_review_clean_title")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_git_review_clean_desc")).FontSize(p.FS(11)).TextColor(p.TextMuted)
			})
			return
		}

		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(8, 8).Gap(10).Children(func() {
				// Staged section
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Row(c).FillWidth().Padding(2, 4).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.Tf("t_git_review_staged_header", i18n.Args{"count": len(staged)})).
							FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Success).Grow(1).SingleLine()
						if len(staged) > 0 {
							if m.renderCompactGitActionBtn(c, p, "unstage-all", nil, i18n.T("t_git_review_btn_unstage_all"), p.TextSecondary) {
								m.unstageGitFilesAsync()
							}
						}
					})
					for _, ch := range staged {
						m.renderGitReviewFileRow(c, p, rm, ch)
					}
				})

				ui.Box(c).Height(1).FillWidth().Background(p.Divider)

				// Unstaged section
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					ui.Row(c).FillWidth().Padding(2, 4).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.Tf("t_git_review_unstaged_header", i18n.Args{"count": len(unstaged)})).
							FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Warning).Grow(1).SingleLine()
						if len(unstaged) > 0 {
							if m.renderCompactGitActionBtn(c, p, "stage-all", nil, i18n.T("t_git_review_btn_stage_all"), p.Accent) {
								m.stageGitFilesAsync()
							}
						}
					})
					for _, ch := range unstaged {
						m.renderGitReviewFileRow(c, p, rm, ch)
					}
				})
			})
		})
	})
}

func (m *Module) renderGitReviewFileRow(c *ui.Context, p uikit.Palette, rm *gitReviewModalState, ch gitops.FileChange) {
	sel := rm.SelectedRelPath == ch.RelPath && rm.SelectedStaged == ch.Staged
	codeCol := gitCodeColor(p, ch.Code)
	if codeCol == ui.Transparent {
		codeCol = p.TextSecondary
	}
	stageTag := "u"
	if ch.Staged {
		stageTag = "s"
	}
	rowKey := "grf-" + stageTag + "-" + ch.RelPath

	row := ui.ButtonBase(c.Key(rowKey)).FillWidth().Padding(6, 8).Radius(7).
		Justify(ui.Start).AlignItems(ui.Stretch).Cursor(ui.CursorPointer).Label(ch.RelPath)
	if sel {
		row.Background(p.CardSelected).Border(1, p.AccentBorder)
	} else if row.Hovered() {
		row.Background(p.CardHover).Border(1, p.Border)
	} else {
		row.Background(p.Card).Border(1, p.Border.Alpha(0.6))
	}

	actionClicked := false
	row.Children(func() {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(18, 18).Radius(4).Background(codeCol.Alpha(0.15)).Center().Shrink(0).Children(func() {
					ui.Text(c, ch.Code).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoFW(700)).TextColor(codeCol)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, path.Base(ch.RelPath)).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).
						TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
					if dir := path.Dir(ch.RelPath); dir != "" && dir != "." {
						ui.Text(c, dir).FontSize(p.FS(9.5)).Font(p.Mono()).TextColor(p.TextMuted).
							Direction(ui.LeftToRight).SingleLine()
					}
				})
				if ch.AddedLines > 0 || ch.RemovedLines > 0 {
					ui.Row(c).Gap(3).AlignItems(ui.Center).Direction(ui.LeftToRight).Shrink(0).Children(func() {
						if ch.AddedLines > 0 {
							ui.Textf(c, "+%d", ch.AddedLines).FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.Success)
						}
						if ch.RemovedLines > 0 {
							ui.Textf(c, "-%d", ch.RemovedLines).FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.Danger)
						}
					})
				}
			})

			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Spacer(c)
				if ch.Staged {
					if m.renderCompactGitActionBtn(c, p, "uns-"+rowKey, nil, i18n.T("t_git_review_btn_unstage"), p.TextSecondary) {
						actionClicked = true
						m.unstageGitFilesAsync(ch.RelPath)
					}
				} else {
					if m.renderCompactGitActionBtn(c, p, "stg-"+rowKey, nil, i18n.T("t_git_review_btn_stage"), p.Accent) {
						actionClicked = true
						m.stageGitFilesAsync(ch.RelPath)
					}
					if m.renderCompactGitActionBtn(c, p, "rev-"+rowKey, nil, i18n.T("t_git_review_btn_revert"), p.Danger) {
						actionClicked = true
						m.confirmAndRevertGitFile(ch)
					}
				}
			})
		})
	})
	if row.Clicked() && !actionClicked {
		m.selectGitReviewFile(ch.RelPath, ch.Staged)
	}
}

func (m *Module) renderGitReviewDiffPane(c *ui.Context, p uikit.Palette, rm *gitReviewModalState) {
	ui.Column(c).Grow(1).MinWidth(0).FillHeight().Background(p.Canvas).Children(func() {
		// Diff toolbar
		ui.Row(c).Unselectable().Height(36).Shrink(0).Padding(0, 12).Gap(8).
			Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			if rm.SelectedRelPath != "" {
				ui.Text(c, rm.SelectedRelPath).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
					TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).MinWidth(0).SingleLine()
			} else {
				ui.Text(c, i18n.T("t_git_review_select_file_hint")).FontSize(p.FS(11.5)).TextColor(p.TextMuted).Grow(1).SingleLine()
			}
			if rm.DiffViewer != nil {
				add, del := rm.DiffViewer.Stats()
				ui.Row(c).Gap(4).AlignItems(ui.Center).Direction(ui.LeftToRight).Shrink(0).Children(func() {
					ui.Textf(c, "+%d", add).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Success)
					ui.Textf(c, "-%d", del).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Danger)
				})
			}
			if uikit.RenderToggleChip(c, p, "gdiff-split", i18n.T("t_git_review_layout_split"), rm.DiffLayout == editor.DiffSplit) {
				rm.DiffLayout = editor.DiffSplit
				if rm.DiffViewer != nil {
					rm.DiffViewer.Layout = editor.DiffSplit
				}
			}
			if uikit.RenderToggleChip(c, p, "gdiff-unified", i18n.T("t_git_review_layout_unified"), rm.DiffLayout == editor.DiffUnified) {
				rm.DiffLayout = editor.DiffUnified
				if rm.DiffViewer != nil {
					rm.DiffViewer.Layout = editor.DiffUnified
				}
			}
			if uikit.RenderToggleChip(c, p, "gdiff-wrap", i18n.T("t_git_review_soft_wrap"), rm.DiffSoftWrap) {
				rm.DiffSoftWrap = !rm.DiffSoftWrap
				if rm.DiffViewer != nil {
					rm.DiffViewer.Wrap = rm.DiffSoftWrap
				}
			}
		})

		if rm.DiffLoading {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				uikit.RenderLoadingDots(c, "gdiff-loading", p.Accent, 4)
				ui.Text(c, i18n.T("t_git_review_diff_loading")).FontSize(p.FS(12)).TextColor(p.TextMuted)
			})
			return
		}
		if rm.DiffErr != "" {
			ui.Column(c).Grow(1).Center().Padding(20).Gap(6).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(22, 22).TextColor(p.Danger)
				ui.Text(c, rm.DiffErr).FontSize(p.FS(12)).TextColor(p.Danger)
			})
			return
		}
		if rm.DiffViewer == nil {
			ui.Column(c).Grow(1).Center().Padding(20).Gap(6).Children(func() {
				ui.Icon(c, uikit.IconDiff).Size(24, 24).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_git_review_select_file_hint")).FontSize(p.FS(12)).TextColor(p.TextMuted)
			})
			return
		}

		rm.DiffViewer.Layout = rm.DiffLayout
		rm.DiffViewer.Wrap = rm.DiffSoftWrap
		if len(rm.DiffViewer.Hunks()) == 0 && !rm.DiffViewer.Comparing() {
			ui.Column(c).Grow(1).Center().Padding(20).Gap(6).Children(func() {
				ui.Icon(c, uikit.IconDiff).Size(24, 24).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_git_review_diff_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
			})
			return
		}

		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Direction(ui.LeftToRight).Children(func() {
			editor.DiffView(c.Key("git-diff-view-"+rm.SelectedRelPath), rm.DiffViewer).Grow(1).FillWidth()
		})
	})
}

func (m *Module) renderGitReviewCommitFooter(c *ui.Context, p uikit.Palette, rm *gitReviewModalState) {
	stagedCnt := rm.Status.StagedCount()
	ui.Column(c).Shrink(0).Padding(10, 16).Gap(8).Background(p.Card).Children(func() {
		if rm.ActionErr != "" {
			ui.Row(c).FillWidth().Padding(5, 8).Radius(6).Background(p.DangerSoft).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(12.5, 12.5).TextColor(p.Danger).Shrink(0)
				ui.Text(c, rm.ActionErr).FontSize(p.FS(11)).TextColor(p.Danger).Grow(1)
			})
		}

		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			inpBox := ui.Row(c).Grow(1).MinWidth(0).Height(34).Padding(0, 10).Radius(8).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center)
			inpBox.Children(func() {
				inp := ui.TextInputBase(c.Key("git-commit-msg"), &rm.CommitMessage).
					Grow(1).MinWidth(0).FontSize(p.FS(12)).TextColor(p.Text).
					Placeholder(i18n.T("t_git_review_commit_placeholder")).Label(i18n.T("t_git_review_commit_a11y"))
				if inp.Shortcut(ui.Ctrl, ui.KeyEnter) {
					m.commitGitChangesAsync()
				}
			})

			aiLbl := i18n.T("t_git_review_btn_ai_msg")
			if rm.GeneratingAI {
				aiLbl = i18n.T("t_git_review_btn_ai_generating")
			}
			if uikit.RenderPillButton(c, p, "git-ai-msg", uikit.IconSparkle, aiLbl, rm.GeneratingAI) && !rm.GeneratingAI {
				m.generateAICommitMessageAsync()
			}

			if stagedCnt == 0 && len(rm.Status.Changes) > 0 {
				if uikit.RenderPillButton(c, p, "git-foot-stage-all", uikit.IconPlus, i18n.T("t_git_review_btn_stage_all"), false) {
					m.stageGitFilesAsync()
				}
			}

			commitLbl := i18n.T("t_git_review_btn_commit")
			if stagedCnt > 0 {
				commitLbl = i18n.Tf("t_git_review_btn_commit_count", i18n.Args{"count": stagedCnt})
			}
			if uikit.RenderPrimaryAction(c, p, "git-commit-submit", uikit.IconCheck, commitLbl) && !rm.Committing {
				m.commitGitChangesAsync()
			}
		})
	})
}

func (m *Module) renderWorktreeManagerModal(c *ui.Context, p uikit.Palette) {
	m.syncGitPalette(p)
	if m.gitUI == nil || !m.gitUI.Worktree.Open {
		return
	}
	wm := &m.gitUI.Worktree
	winW, winH := c.Size()
	modalW := float32(840)
	if winW > 0 && winW-36 < modalW {
		modalW = max(float32(480), winW-36)
	}
	modalH := float32(640)
	if winH > 0 && winH-48 < modalH {
		modalH = max(float32(380), winH-48)
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("git-wt-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(45).Children(func() {
			back := ui.Box(c.Key("git-wt-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !wm.Busy {
				wm.Open = false
			}

			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().PassThrough().ZIndex(2).Children(func() {
				panel := ui.Column(c.Key("git-wt-panel")).Width(modalW).MaxHeight(modalH).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_git_wt_dialog_label")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					// 1. Header
					ui.Row(c).Unselectable().Height(48).Shrink(0).Padding(0, 16).Gap(8).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconLayers).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_git_wt_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
						if repoName := filepath.Base(firstNonEmpty(wm.RepoRoot, wm.FolderPath)); repoName != "" && repoName != "." {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, repoName)
						}
						ui.Spacer(c)
						if wm.Loading || wm.Busy {
							uikit.RenderLoadingDots(c, "git-wt-load", p.Accent, 3)
						}
						if uikit.RenderPrimaryAction(c, p, "git-wt-new-toggle", uikit.IconPlus, i18n.T("t_git_wt_btn_new")) {
							wm.CreateOpen = !wm.CreateOpen
							wm.ErrMsg = ""
						}
						if uikit.RenderPillButton(c, p, "git-wt-open-rev", uikit.IconDiff, i18n.T("t_git_wt_btn_review"), false) {
							target := firstNonEmpty(wm.RepoRoot, wm.FolderPath)
							wm.Open = false
							m.OpenGitReviewModal(target)
						}
						if uikit.RenderPillButton(c, p, "git-wt-refresh", uikit.IconRefresh, i18n.T("t_git_wt_btn_refresh"), false) {
							m.refreshWorktreeListAsync(wm.FolderPath)
						}
						if uikit.RenderIconButton(c, p, "git-wt-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !wm.Busy {
							wm.Open = false
						}
					})

					// 2. Body
					ui.Scroll(c).Grow(1).MinHeight(240).FillWidth().Children(func() {
						ui.Column(c).FillWidth().Padding(14, 16).Gap(12).Children(func() {
							if wm.CreateOpen {
								m.renderWorktreeCreateForm(c, p, wm)
							}
							if wm.ErrMsg != "" {
								ui.Row(c).FillWidth().Padding(8, 10).Radius(8).Background(p.DangerSoft).Gap(7).AlignItems(ui.Center).Children(func() {
									ui.Icon(c, uikit.IconAlert).Size(13.5, 13.5).TextColor(p.Danger).Shrink(0)
									ui.Text(c, wm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
								})
							}
							if wm.LastMerge != nil {
								m.renderWorktreeMergeBanner(c, p, wm)
							}
							if len(wm.Worktrees) == 0 && !wm.Loading {
								ui.Column(c).FillWidth().Padding(28, 16).Center().Gap(8).Children(func() {
									ui.Icon(c, uikit.IconLayers).Size(26, 26).TextColor(p.TextMuted)
									ui.Text(c, i18n.T("t_git_wt_empty_title")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
									ui.Text(c, i18n.T("t_git_wt_empty_desc")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
								})
							} else {
								for i := range wm.Worktrees {
									m.renderWorktreeCard(c, p, wm, wm.Worktrees[i])
								}
							}
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderWorktreeCreateForm(c *ui.Context, p uikit.Palette, wm *gitWorktreeManagerState) {
	ui.Column(c.Key("git-wt-create-form")).FillWidth().Padding(12, 14).Gap(10).Radius(10).
		Background(p.SurfaceSub).Border(1, p.AccentBorder).Children(func() {
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).Grow(2).MinWidth(0).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_git_wt_create_branch_label"), "")
				ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
					uikit.RenderStyledInput(c, p, "git-wt-new-branch", &wm.NewBranch, i18n.T("t_git_wt_create_branch_placeholder"), i18n.T("t_git_wt_create_branch_a11y"), false)
				})
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_git_wt_create_base_label"), "")
				ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
					uikit.RenderStyledInput(c, p, "git-wt-new-base", &wm.NewBaseRef, i18n.T("t_git_wt_create_base_placeholder"), i18n.T("t_git_wt_create_base_a11y"), false)
				})
			})
		})

		previewBranch := firstNonEmpty(gitops.SanitizeBranchName(wm.NewBranch), "feat_branch")
		if wtPreview, _, err := gitops.ComputeWorktreePath(firstNonEmpty(wm.RepoRoot, wm.FolderPath), previewBranch); err == nil && wtPreview != "" {
			ui.Text(c, i18n.Tf("t_git_wt_create_path_preview", i18n.Args{"path": wtPreview})).
				FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
		}

		ui.Row(c).FillWidth().Gap(14).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Switch(c.Key("git-wt-copy-env"), &wm.NewCopyEnv).Label(i18n.T("t_git_wt_create_copy_env"))
				ui.Text(c, i18n.T("t_git_wt_create_copy_env")).FontSize(p.FS(11.5)).TextColor(p.Text)
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("t_git_wt_create_port_offset")).FontSize(p.FS(11.5)).TextColor(p.Text)
				ui.Row(c).Width(64).Height(26).Padding(0, 7).Radius(6).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
					ui.TextInputBase(c.Key("git-wt-port-off"), &wm.NewPortOffsetStr).Grow(1).MinWidth(0).
						Font(p.Mono()).FontSize(p.FS(11.5)).TextColor(p.Text).Placeholder("10").Label(i18n.T("t_git_wt_create_port_a11y"))
				})
			})
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "git-wt-do-create", uikit.IconCheck, i18n.T("t_git_wt_btn_create"), false) && !wm.Busy {
				m.createWorktreeFromModalAsync(false)
			}
			if uikit.RenderPrimaryAction(c, p, "git-wt-do-create-term", uikit.IconTerminal, i18n.T("t_git_wt_btn_create_and_term")) && !wm.Busy {
				m.createWorktreeFromModalAsync(true)
			}
		})
	})
}

func (m *Module) renderWorktreeMergeBanner(c *ui.Context, p uikit.Palette, wm *gitWorktreeManagerState) {
	mr := wm.LastMerge
	if mr == nil {
		return
	}
	if mr.Merged && wm.LastMergeErr == "" {
		ui.Row(c).FillWidth().Padding(8, 12).Radius(8).Background(p.SuccessSoft).Border(1, p.Success.Alpha(0.35)).
			Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, uikit.IconCheck).Size(14, 14).TextColor(p.Success).Shrink(0)
			ui.Text(c, i18n.Tf("t_git_wt_merge_ok_banner", i18n.Args{
				"source": mr.SourceBranch,
				"target": mr.TargetBranch,
			})).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Success).Grow(1)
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
	ui.Row(c).FillWidth().Padding(8, 12).Radius(8).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).
		Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Danger).Shrink(0)
		ui.Text(c, bannerText).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
		if uikit.RenderPillButton(c, p, "git-wt-conf-rev", uikit.IconDiff, i18n.T("t_git_wt_btn_review"), false) {
			target := firstNonEmpty(wm.RepoRoot, wm.FolderPath)
			wm.Open = false
			m.OpenGitReviewModal(target)
		}
	})
}

func (m *Module) renderWorktreeCard(c *ui.Context, p uikit.Palette, wm *gitWorktreeManagerState, wt gitops.WorktreeInfo) {
	activeTerms := m.activeTerminalCountForWorktree(wt)
	cardBorder := p.Border
	if wt.IsMain {
		cardBorder = p.AccentBorder
	} else if activeTerms > 0 {
		cardBorder = p.Success.Alpha(0.45)
	}

	ui.Column(c.Key("git-wt-card-"+wt.Path)).FillWidth().Padding(11, 13).Gap(8).Radius(10).
		Background(p.Card).Border(1, cardBorder).Children(func() {
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Icon(c, uikit.IconLayers).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, firstNonEmpty(wt.Branch, "(detached)")).FontSize(p.FS(13)).Font(p.Mono()).FontWeight(p.MonoFW(700)).
				TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
			if wt.IsMain {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_git_wt_badge_main"))
			}
			if wt.HeadSHA != "" {
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, wt.HeadSHA)
			}
			if activeTerms > 0 {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_git_wt_badge_terms", i18n.Args{"count": activeTerms}))
			}
			ui.Spacer(c)

			if wt.Clean {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_git_wt_badge_clean"))
			} else {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_git_wt_badge_dirty", i18n.Args{"count": wt.ChangedFiles}))
				if wt.AddedLines > 0 || wt.RemovedLines > 0 {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Direction(ui.LeftToRight).Shrink(0).Children(func() {
						ui.Textf(c, "+%d", wt.AddedLines).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Success)
						ui.Textf(c, "-%d", wt.RemovedLines).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Danger)
					})
				}
			}
		})

		ui.Text(c, wt.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
			TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()

		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			if uikit.RenderPillButton(c, p, "wt-rev-"+wt.Path, uikit.IconDiff, i18n.T("t_git_wt_btn_review"), false) {
				wm.Open = false
				m.OpenGitReviewModal(wt.Path)
			}
			if uikit.RenderPillButton(c, p, "wt-term-"+wt.Path, uikit.IconTerminal, i18n.T("t_git_wt_btn_open_term"), false) {
				m.openWorktreeInTerminal(wt, 0, nil)
			}
			if !wt.IsMain {
				if uikit.RenderPrimaryAction(c, p, "wt-merge-"+wt.Path, uikit.IconSwitch, i18n.T("t_git_wt_btn_merge")) && !wm.Busy {
					m.mergeWorktreeBranchAsync(wt)
				}
				ui.Spacer(c)
				if uikit.RenderDangerAction(c, p, "wt-rm-"+wt.Path, uikit.IconTrash, i18n.T("t_git_wt_btn_remove")) && !wm.Busy {
					m.confirmAndRemoveWorktree(wt, true)
				}
			}
		})
	})
}
