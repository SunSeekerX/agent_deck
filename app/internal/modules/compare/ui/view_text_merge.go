package ui

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func (m *Module) renderTextMergeSessionView(p uikit.Palette, tab *compareTab) {
	m.renderEndpointInputRow(p, tab, false, true)

	// 3-Way Merge action toolbar
	ui.Row().Style(
		s.Padding(5, 10), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true),
		s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		ui.DynamicOn(func() string {
			m.contentRev.Track()
			unres := 0
			if tab.TextMerge != nil {
				unres = tab.TextMerge.UnresolvedConflicts()
			}
			return fmt.Sprintf("%d|%d|%v", unres, tab.ActiveConflict, tab.DirtyOut)
		}, func(_ string) {
			unres := 0
			if tab.TextMerge != nil {
				unres = tab.TextMerge.UnresolvedConflicts()
			}
			if unres > 0 {
				uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_compare_merge_unresolved_badge", i18n.Args{"count": unres}))
			} else {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_compare_merge_all_resolved"))
			}

			uikit.RenderPillButton(p, "tm-prevc-"+tab.ID, uikit.IconMoveUp, i18n.T("t_compare_nav_prev_conflict"), false, func() {
				m.jumpDiff(tab, -1)
			})
			uikit.RenderPillButton(p, "tm-nextc-"+tab.ID, uikit.IconMoveDown, i18n.T("t_compare_nav_next_conflict"), false, func() {
				m.jumpDiff(tab, +1)
			})
			uikit.RenderPillButton(p, "tm-all-l-"+tab.ID, nil, i18n.T("t_compare_take_all_left"), false, func() {
				m.resolveAllConflicts(tab, compare.ChoiceLeft)
			})
			uikit.RenderPillButton(p, "tm-all-r-"+tab.ID, nil, i18n.T("t_compare_take_all_right"), false, func() {
				m.resolveAllConflicts(tab, compare.ChoiceRight)
			})
			uikit.RenderPillButton(p, "tm-git-"+tab.ID, uikit.IconGitBranch, i18n.T("t_compare_btn_import_conflict_file"), false, func() {
				m.importGitConflictFileAsync(tab)
			})
			uikit.RenderPrimaryAction(p, "tm-save-"+tab.ID, uikit.IconSave, i18n.T("t_compare_btn_save_output"), func() {
				m.saveMergeOutput(tab)
			})
		})
	})

	// Classic Beyond Compare Pro 4-Pane Layout: Top 3-Way (Left | Center Base | Right) + Bottom Editable Output
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		// Top 3-Way Pane Headers
		ui.Row().Unselectable().Style(
			s.Height(24), s.NoShrink(true), s.Background(p.SurfaceSub.Alpha(0.65)),
			s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Text(i18n.T("t_compare_side_left")).Style(s.Grow(1), s.Padding(3, 10), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Success))
			ui.Text(i18n.T("t_compare_side_base")).Style(s.Grow(1), s.Padding(3, 10), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1))
			ui.Text(i18n.T("t_compare_side_right")).Style(s.Grow(1), s.Padding(3, 10), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Purple))
		})

		// Top 3-Way Chunk List (58% height)
		ui.Column().Style(s.Grow(6), s.MinHeight(120)).Children(func() {
			ui.DynamicOn(func() string {
				m.contentRev.Track()
				n := 0
				if tab.TextMerge != nil {
					n = len(tab.TextMerge.Chunks)
				}
				return fmt.Sprintf("%v|%p|%d|%d|%s|%s|%s", tab.Loading, tab.TextMerge, n, tab.ActiveConflict, tab.OutputText, tab.LeftPath, tab.RightPath)
			}, func(_ string) {
				if tab.TextMerge == nil || len(tab.TextMerge.Chunks) == 0 {
					if tab.Loading {
						m.renderTabLoadingViewport(p, tab)
						return
					}
					m.renderDualPaneEmptyDropCanvas(p, tab, false, uikit.IconMerge, nil)
					return
				}
				list := ui.List(tab.TextMerge.Chunks, func(c *compare.TextMergeChunk) int { return c.Index }, func(c *compare.TextMergeChunk, _ ui.ListRow) {
					ch := c
					m.renderMergeChunkCard(p, tab, ch)
				})
				list.Style(s.Grow(1), s.MinHeight(0))
				if tab.revealMerge {
					tab.revealMerge = false
					list.ScrollTo(tab.ActiveConflict, s.Center)
				}
			})
		})

		// Bottom Editable Output Pane (42% height)
		ui.Column().Style(
			s.Grow(4), s.MinHeight(120),
			s.BorderColor(p.AccentBorder.Alpha(0.6)), s.BorderWidth(2, 0, 0, 0),
		).Children(func() {
			ui.Row().Unselectable().Style(s.Height(26), s.Padding(0, 10), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Icon(uikit.IconEdit).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent))
				ui.Text(i18n.T("t_compare_merge_output_pane")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
				uikit.RenderPillButton(p, "tm-copy-out-"+tab.ID, uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
					if m.host != nil {
						out := tab.OutputText
						if tab.MergeOutEdState != nil && tab.MergeOutEdState.Buffer != nil {
							out = tab.MergeOutEdState.Buffer.String()
						}
						m.host.CopyToClipboard(out)
					}
				})
			})
			ui.DynamicOn(func() string {
				m.contentRev.Track()
				return fmt.Sprintf("%p|%p", tab.MergeOutEdState, tab.TextMerge)
			}, func(_ string) {
				if tab.TextMerge == nil {
					return
				}
				if tab.MergeOutEdState == nil {
					tab.syncMergeOutputBuffer()
				}
				m.watchEditor(tab, tab.MergeOutEdState, "output")
				uikit.AttachEditorFont(tab.MergeOutEdState, p, 0)
				editor.View(tab.MergeOutEdState).Key("cmp-mout-"+tab.ID).Style(s.Grow(1), s.MinHeight(0))
			})
		})
	})
}

func (m *Module) renderMergeChunkCard(p uikit.Palette, tab *compareTab, ch *compare.TextMergeChunk) {
	accent := p.TextMuted
	bg := s.Transparent
	switch ch.Kind {
	case compare.MergeChunkConflict:
		accent = p.Danger
		bg = p.DangerSoft.Alpha(0.28)
		if ch.Resolved {
			accent = p.Success
			bg = p.SuccessSoft.Alpha(0.18)
		}
	case compare.MergeChunkLeftOnly:
		accent = p.Success
		bg = p.SuccessSoft.Alpha(0.2)
	case compare.MergeChunkRightOnly:
		accent = p.Purple
		bg = p.PurpleSoft.Alpha(0.2)
	case compare.MergeChunkBothSame:
		accent = p.Accent
		bg = p.AccentSoft.Alpha(0.18)
	}

	ui.Column().Key(fmt.Sprintf("mchk-%d", ch.Index)).Style(
		s.Width(s.Fill), s.Background(bg),
		s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		if ch.Kind != compare.MergeChunkEqual {
			ui.Row().Unselectable().Style(s.Padding(3, 8), s.Gap(5), s.Align(s.Center), s.Background(accent.Alpha(0.10))).Children(func() {
				uikit.RenderBadge(p, accent.Alpha(0.18), accent, mergeChunkKindLabel(ch.Kind))
				applyChoice := func(choice compare.MergeChoice) {
					m.applyMergeChoice(tab, ch.Index, choice)
				}
				uikit.RenderToggleChip(p, fmt.Sprintf("mc-l-%d", ch.Index), i18n.T("t_compare_take_left"), ch.Choice == compare.ChoiceLeft, func() { applyChoice(compare.ChoiceLeft) })
				uikit.RenderToggleChip(p, fmt.Sprintf("mc-b-%d", ch.Index), i18n.T("t_compare_take_base"), ch.Choice == compare.ChoiceBase, func() { applyChoice(compare.ChoiceBase) })
				uikit.RenderToggleChip(p, fmt.Sprintf("mc-r-%d", ch.Index), i18n.T("t_compare_take_right"), ch.Choice == compare.ChoiceRight, func() { applyChoice(compare.ChoiceRight) })
				uikit.RenderToggleChip(p, fmt.Sprintf("mc-lr-%d", ch.Index), "L+R", ch.Choice == compare.ChoiceLeftThenRight, func() { applyChoice(compare.ChoiceLeftThenRight) })
				uikit.RenderToggleChip(p, fmt.Sprintf("mc-rl-%d", ch.Index), "R+L", ch.Choice == compare.ChoiceRightThenLeft, func() { applyChoice(compare.ChoiceRightThenLeft) })
			})
		}
		ui.Row().Selectable().Direction(ui.LeftToRight).Style(s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
			renderSideCol := func(lines []string, borderLR bool) {
				attrs := []s.Attr{s.Grow(1), s.MinWidth(0), s.Padding(4, 8)}
				if borderLR {
					attrs = append(attrs, s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 1))
				}
				ui.Column().Style(attrs...).Children(func() {
					text := strings.Join(lines, "\n")
					if text == "" {
						text = " "
					}
					ui.Text(text).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text))
				})
			}
			renderSideCol(ch.LeftLines, false)
			renderSideCol(ch.BaseLines, true)
			renderSideCol(ch.RightLines, false)
		})
	})
}

func (m *Module) resolveAllConflicts(tab *compareTab, choice compare.MergeChoice) {
	if tab == nil || tab.TextMerge == nil {
		return
	}
	m.applyMergeChoice(tab, -1, choice)
}

func (m *Module) applyMergeChoice(tab *compareTab, index int, choice compare.MergeChoice) {
	if tab.TextMerge == nil || tab.SyncRunning {
		return
	}
	previous := tab.TextMerge.BuildOutput()
	edited := previous
	if tab.MergeOutEdState != nil {
		edited = bufferText(tab.MergeOutEdState.Buffer)
	}
	next := *tab.TextMerge
	next.Chunks = append([]*compare.TextMergeChunk(nil), tab.TextMerge.Chunks...)
	for i, ch := range next.Chunks {
		if i != index && (index >= 0 || ch.Kind != compare.MergeChunkConflict || ch.Resolved) {
			continue
		}
		cp := *ch
		next.Chunks[i] = &cp
		next.ResolveChunk(i, choice, "")
	}
	out := next.BuildOutput()
	if edited != previous {
		combined := compare.MergeText3Way(edited, previous, out, compare.DefaultTextRuleConfig())
		if combined.UnresolvedConflicts() != 0 {
			m.notifyToast(i18n.T("t_compare_manual_conflict"), "", "warning")
			return
		}
		out = combined.BuildOutput()
	}
	tab.TextMerge = &next
	tab.OutputText = out
	tab.DirtyOut = true
	tab.syncMergeOutputBuffer()
	m.contentRev.Bump()
	m.shellRev.Bump()
}

func (m *Module) importGitConflictFileAsync(tab *compareTab) {
	if tab == nil || m.isDemo() {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: i18n.T("t_compare_btn_import_conflict_file")})
		if err != nil || len(paths) == 0 {
			return
		}
		raw, rerr := os.ReadFile(paths[0])
		if rerr != nil {
			m.updateUI(func() { m.notifyToast(i18n.T("t_compare_op_failed"), rerr.Error(), "error") })
			return
		}
		text, enc := compare.DecodeTextWithEncoding(raw, "auto")
		l, b, r, merge := compare.ParseGitConflictMerge(text)
		digest := sha256.Sum256(raw)
		m.updateUI(func() {
			if m.findTabByID(tab.ID) != tab {
				return
			}
			if merge == nil {
				m.notifyToast(i18n.T("t_compare_no_conflicts"), "", "warning")
				return
			}
			m.guardReplace(tab, func() {
				m.invalidate(tab)
				tab.setLeftPath("")
				tab.setRightPath("")
				tab.setBasePath("")
				tab.LeftHostID = ""
				tab.RightHostID = ""
				tab.mergeEncoding = enc
				tab.LeftText = l
				tab.BaseText = b
				tab.RightText = r
				tab.setOutputPath(paths[0])
				tab.accepted = tab.input()
				tab.mergeSource, tab.mergeDigest = paths[0], digest
				tab.TextMerge = merge
				tab.OutputText = tab.TextMerge.BuildOutput()
				tab.syncMergeOutputBuffer()
				tab.DirtyOut = true
				m.contentRev.Bump()
				m.shellRev.Bump()
			})
		})
	}()
}

func mergeChunkKindLabel(k compare.MergeChunkKind) string {
	switch k {
	case compare.MergeChunkConflict:
		return i18n.T("t_compare_st_conflict")
	case compare.MergeChunkLeftOnly:
		return i18n.T("t_compare_st_left_changed")
	case compare.MergeChunkRightOnly:
		return i18n.T("t_compare_st_right_changed")
	case compare.MergeChunkBothSame:
		return i18n.T("t_compare_st_both_changed")
	default:
		return i18n.T("t_compare_st_same")
	}
}
