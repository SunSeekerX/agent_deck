package ui

import (
	"context"
	"fmt"

	"path/filepath"
	"slices"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) openRulesModal() {
	md := &m.ensureState().Modal
	md.Open = true
	md.Kind = modalRules
	md.ErrMsg = ""
	md.InfoMsg = ""
	m.modalRev.Bump()
}

func (m *Module) openReportModal() {
	md := &m.ensureState().Modal
	md.Open = true
	md.Kind = modalReport
	md.ErrMsg = ""
	md.InfoMsg = ""
	if md.ReportFormat == "" || md.ReportFormat == compare.ReportPatch && !supportsPatch(m.activeTab()) {
		md.ReportFormat = compare.ReportHTML
	}
	m.refreshReport()
	m.modalRev.Bump()
}

func (m *Module) openScriptModal() {
	st := m.ensureState()
	md := &st.Modal
	md.Open = true
	md.Kind = modalScript
	md.ErrMsg = ""
	md.InfoMsg = ""
	if strings.TrimSpace(md.ScriptText) == "" && len(st.Store.SavedScripts) > 0 {
		md.ScriptText = st.Store.SavedScripts[0].Content
	}
	m.modalRev.Bump()
}

func (m *Module) openBatchRenameModal(tab *compareTab, side string, paths []string) {
	md := &m.ensureState().Modal
	md.Open = true
	md.Kind = modalBatchRename
	md.ErrMsg = ""
	md.RenameSide = side
	if md.RenameRule.CaseMode == "" {
		md.RenameRule.CaseMode = "keep"
	}
	md.RenameRevision++
	md.RenamePreview = nil
	md.PreviewRule = md.RenameRule
	prev, err := compare.PreviewBatchRename(paths, md.RenameRule)
	if err != nil {
		md.ErrMsg = err.Error()
	} else {
		md.RenamePreview = prev
	}
	if tab != nil {
		md.PreviewTab = tab.ID
		md.PreviewEpoch = tab.epoch
	}
	m.modalRev.Bump()
}

func (m *Module) openFormatsModal() {
	md := &m.ensureState().Modal
	md.Open = true
	md.Kind = modalFormats
	md.ErrMsg = ""
	m.modalRev.Bump()
}

func (m *Module) openSaveSessionModal() {
	tab := m.activeTab()
	if tab == nil {
		m.notifyToast(i18n.T("t_compare_no_active_tab"), "", "info")
		return
	}
	md := &m.ensureState().Modal
	md.Open = true
	md.Kind = modalSaveSession
	md.ErrMsg = ""
	md.SaveName = tab.Title
	m.modalRev.Bump()
}

func (m *Module) openSnapshotModal(tab *compareTab) {
	md := &m.ensureState().Modal
	md.Open = true
	md.Kind = modalSnapshot
	md.ErrMsg = ""
	md.SnapSide = "left"
	md.SnapCRC32 = true
	if tab != nil && tab.LeftPath != "" {
		md.SnapOutPath = filepath.Join(filepath.Dir(tab.LeftPath), shortEndpointBase(tab.LeftPath)+".adsnap.json.gz")
	}
	m.modalRev.Bump()
}

func (m *Module) openSFTPPickerModal(side string) {
	m.refreshSSHHosts()
	md := &m.ensureState().Modal
	md.Open = true
	md.Kind = modalSFTPPicker
	md.ErrMsg = ""
	md.PickerSide = side
	md.PickerHostID = ""
	if t := m.activeTab(); t != nil {
		md.PickerHostID = t.LeftHostID
		md.PickerPath = t.LeftPath
		if side == "right" {
			md.PickerHostID = t.RightHostID
			md.PickerPath = t.RightPath
		}
		if md.PickerHostID == "" {
			md.PickerPath = "/"
		}
	}
	if md.PickerPath == "" {
		md.PickerPath = "/"
	}
	m.modalRev.Bump()
}

func (m *Module) renderCompareModal(p uikit.Palette) {
	c := ui.Current()
	st := m.ensureState()
	md := &st.Modal

	ui.Show(func() bool {
		m.modalRev.Track()
		return md.Open
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("cmp-modal", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return md.Busy
				},
				OnClose: m.modalRev.Action(func() {
					md.Open = false
				}),
			})
			back := ui.Box().Key("cmp-modal-back").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop), s.ZIndex(47), uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 47)

			safeTop := uikit.OverlaySafeTop(c)
			wrap := ui.Column().Key("cmp-modal-wrap").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(safeTop), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve),
				s.Align(s.Center), s.Justify(s.Center), s.Padding(12, 16), s.ZIndex(48),
				uikit.ModalMotion,
			).PassThrough(true)
			wrap.Children(func() {
				title := m.modalTitle(md.Kind)
				modalW := float32(620)
				if md.Kind == modalReport || md.Kind == modalScript || md.Kind == modalRules {
					modalW = 760
				}
				panel := ui.Column().Key("cmp-modal-panel").Selectable().Style(
					s.Width(modalW), s.MaxWidth(920), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 620, 24)),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(title)
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					// Header
					ui.Row().Unselectable().Style(
						s.Padding(11, 16), s.Gap(8), s.Align(s.Center),
						s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0), s.NoShrink(true),
					).Children(func() {
						ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "cmp-md-close", uikit.IconClose, i18n.T("t_common_close"), false, func() {
							if !md.Busy {
								md.Open = false
								m.modalRev.Bump()
							}
						})
					})

					// Body
					sv := ui.ScrollView().Key("cmp-md-sv").Style(s.Grow(1), s.MinHeight(0))
					uikit.AttachResponsiveWheelScroll(sv, nil)
					sv.Children(func() {
						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							ui.DynamicOn(func() string {
								m.modalRev.Track()
								ruleSig := ""
								if t := m.activeTab(); t != nil {
									ruleSig = fmt.Sprintf("%v%v%v%v%v%v%s%v%v%v%v%v%v%v|%d|%d|%d",
										t.FolderCriteria.CompareTimestamp, t.FolderCriteria.CompareSize,
										t.FolderCriteria.IgnoreDST, t.FolderCriteria.IgnoreTimezone,
										t.FolderCriteria.CompareVersion, t.FolderCriteria.CompareAttributes,
										t.FolderCriteria.ContentMode, t.FilterConfig.ExcludeEmptyDirs,
										t.TextRules.IgnoreLeadingWS, t.TextRules.IgnoreTrailingWS,
										t.TextRules.IgnoreBlankLines, t.TextRules.IgnoreLineEndings,
										t.TextRules.IgnoreStrings, t.TextRules.SortLines,
										len(t.TextRules.Replacements), len(t.TextRules.CustomUnimportantRe), len(t.FilterConfig.AlignmentOverride))
								}
								return fmt.Sprintf("%s|%v|%s|%s|%v|%d|%d|%d|%s|%v|%s|%v|%v|%d|%s|%s",
									md.Kind, md.Busy, md.ErrMsg, md.ReportFormat, md.ReportOnlyDiffs,
									md.ReportRevision, len(md.ScriptLogs), md.RenameRevision,
									md.RenameSide, md.RenameRule.Regex, md.SnapSide, md.SnapCRC32, md.SnapSHA256,
									len(st.Store.CustomFormats), md.PickerHostID, ruleSig+fmt.Sprint(len(m.listSSHHosts())))
							}, func(_ string) {
								if md.ErrMsg != "" {
									uikit.RenderStripBanner(p, "cmp-md-err", p.DangerSoft, p.Danger.Alpha(0.35), p.Danger, uikit.IconAlert, md.ErrMsg)
								}
								switch md.Kind {
								case modalRules:
									m.renderRulesModalBody(p)
								case modalReport:
									m.renderReportModalBody(p)
								case modalScript:
									m.renderScriptModalBody(p)
								case modalBatchRename:
									m.renderBatchRenameModalBody(p)
								case modalFormats:
									m.renderFormatsModalBody(p)
								case modalSaveSession:
									m.renderSaveSessionModalBody(p)
								case modalSnapshot:
									m.renderSnapshotModalBody(p)
								case modalSFTPPicker:
									m.renderSFTPPickerModalBody(p)
								}
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) modalTitle(k compareModalKind) string {
	switch k {
	case modalRules:
		return i18n.T("t_compare_modal_rules_title")
	case modalReport:
		return i18n.T("t_compare_modal_report_title")
	case modalScript:
		return i18n.T("t_compare_modal_script_title")
	case modalBatchRename:
		return i18n.T("t_compare_act_batch_rename")
	case modalFormats:
		return i18n.T("t_compare_btn_formats")
	case modalSaveSession:
		return i18n.T("t_compare_btn_save_session")
	case modalSnapshot:
		return i18n.T("t_compare_btn_snapshot")
	case modalSFTPPicker:
		return i18n.T("t_compare_modal_sftp_title")
	default:
		return i18n.T("t_nav_module_compare")
	}
}

func (m *Module) renderRulesModalBody(p uikit.Palette) {
	tab := m.activeTab()
	if tab == nil {
		ui.Text(i18n.T("t_compare_no_active_tab")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
		return
	}
	// Folder comparison criteria section
	ui.Text(i18n.T("t_compare_rules_folder_sec")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
	ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
		uikit.RenderToggleChip(p, "rl-ts", i18n.T("t_compare_crit_timestamp"), tab.FolderCriteria.CompareTimestamp, func() {
			tab.FolderCriteria.CompareTimestamp = !tab.FolderCriteria.CompareTimestamp
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-sz", i18n.T("t_compare_crit_size"), tab.FolderCriteria.CompareSize, func() {
			tab.FolderCriteria.CompareSize = !tab.FolderCriteria.CompareSize
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-dst", i18n.T("t_compare_crit_ignore_dst"), tab.FolderCriteria.IgnoreDST, func() {
			tab.FolderCriteria.IgnoreDST = !tab.FolderCriteria.IgnoreDST
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-tz", i18n.T("t_compare_crit_ignore_tz"), tab.FolderCriteria.IgnoreTimezone, func() {
			tab.FolderCriteria.IgnoreTimezone = !tab.FolderCriteria.IgnoreTimezone
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-ver", i18n.T("t_compare_crit_version"), tab.FolderCriteria.CompareVersion, func() {
			tab.FolderCriteria.CompareVersion = !tab.FolderCriteria.CompareVersion
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-attr", i18n.T("t_compare_crit_attrib"), tab.FolderCriteria.CompareAttributes, func() {
			tab.FolderCriteria.CompareAttributes = !tab.FolderCriteria.CompareAttributes
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-crc", "CRC32", tab.FolderCriteria.ContentMode == compare.ContentCRC32, func() {
			tab.FolderCriteria.ContentMode = compare.ContentCRC32
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-sha", "SHA256", tab.FolderCriteria.ContentMode == compare.ContentSHA256, func() {
			tab.FolderCriteria.ContentMode = compare.ContentSHA256
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-empty", i18n.T("t_compare_flt_exclude_empty"), tab.FilterConfig.ExcludeEmptyDirs, func() {
			tab.FilterConfig.ExcludeEmptyDirs = !tab.FilterConfig.ExcludeEmptyDirs
			m.modalRev.Bump()
		})
	})

	// Text importance & encoding rules
	ui.Text(i18n.T("t_compare_rules_text_sec")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Margin(6, 0, 0, 0))
	ui.Row().Style(s.Wrap(true), s.Gap(6)).Children(func() {
		uikit.RenderToggleChip(p, "rl-lws", i18n.T("t_compare_rule_lead_ws"), tab.TextRules.IgnoreLeadingWS, func() {
			tab.TextRules.IgnoreLeadingWS = !tab.TextRules.IgnoreLeadingWS
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-tws", i18n.T("t_compare_rule_trail_ws"), tab.TextRules.IgnoreTrailingWS, func() {
			tab.TextRules.IgnoreTrailingWS = !tab.TextRules.IgnoreTrailingWS
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-blnk", i18n.T("t_compare_rule_blank_lines"), tab.TextRules.IgnoreBlankLines, func() {
			tab.TextRules.IgnoreBlankLines = !tab.TextRules.IgnoreBlankLines
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-eol", i18n.T("t_compare_rule_ignore_eol"), tab.TextRules.IgnoreLineEndings, func() {
			tab.TextRules.IgnoreLineEndings = !tab.TextRules.IgnoreLineEndings
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-str", i18n.T("t_compare_rule_ignore_strings"), tab.TextRules.IgnoreStrings, func() {
			tab.TextRules.IgnoreStrings = !tab.TextRules.IgnoreStrings
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "rl-sort", i18n.T("t_compare_rule_sort_lines"), tab.TextRules.SortLines, func() {
			tab.TextRules.SortLines = !tab.TextRules.SortLines
			m.modalRev.Bump()
		})
	})

	md := &m.ensureState().Modal

	// Text Replacements (Find -> Replace equivalence rules)
	ui.Text(i18n.T("t_compare_rules_replacements_sec")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Margin(6, 0, 0, 0))
	for i, rp := range tab.TextRules.Replacements {
		idx := i
		ui.Row().Style(s.Padding(3, 8), s.Radius(6), s.Background(p.Card), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(fmt.Sprintf("%s  →  %s", rp.Find, rp.Replace)).Direction(ui.LeftToRight).Style(s.Grow(1), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
			uikit.RenderPillButton(p, fmt.Sprintf("rl-rep-del-%d", idx), uikit.IconTrash, i18n.T("t_common_delete"), false, func() {
				tab.TextRules.Replacements = append(tab.TextRules.Replacements[:idx], tab.TextRules.Replacements[idx+1:]...)
				m.modalRev.Bump()
			})
		})
	}
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Grow(1)).Children(func() {
			uikit.RenderStyledInput(p, "rl-rf", &md.NewReplaceFind, i18n.T("t_compare_rename_find"), "Find", false)
		})
		ui.Box().Style(s.Grow(1)).Children(func() {
			uikit.RenderStyledInput(p, "rl-rw", &md.NewReplaceWith, i18n.T("t_compare_rename_replace"), "Replace", false)
		})
		uikit.RenderPillButton(p, "rl-radd", uikit.IconPlus, i18n.T("t_common_add"), false, func() {
			if strings.TrimSpace(md.NewReplaceFind) == "" {
				return
			}
			tab.TextRules.Replacements = append(tab.TextRules.Replacements, compare.TextReplacement{
				Find:        md.NewReplaceFind,
				Replace:     md.NewReplaceWith,
				Unimportant: true,
				Enabled:     true,
			})
			md.NewReplaceFind, md.NewReplaceWith = "", ""
			m.modalRev.Bump()
		})
	})

	// Custom Unimportant Regex patterns
	ui.Text(i18n.T("t_compare_rules_unimp_re_sec")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Margin(6, 0, 0, 0))
	for i, pat := range tab.TextRules.CustomUnimportantRe {
		idx := i
		ui.Row().Style(s.Padding(3, 8), s.Radius(6), s.Background(p.Card), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(pat).Direction(ui.LeftToRight).Style(s.Grow(1), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
			uikit.RenderPillButton(p, fmt.Sprintf("rl-re-del-%d", idx), uikit.IconTrash, i18n.T("t_common_delete"), false, func() {
				tab.TextRules.CustomUnimportantRe = append(tab.TextRules.CustomUnimportantRe[:idx], tab.TextRules.CustomUnimportantRe[idx+1:]...)
				m.modalRev.Bump()
			})
		})
	}
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Grow(1)).Children(func() {
			uikit.RenderStyledInput(p, "rl-ure", &md.NewUnimpRegex, `\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}`, "Regex", false)
		})
		uikit.RenderPillButton(p, "rl-readd", uikit.IconPlus, i18n.T("t_common_add"), false, func() {
			if strings.TrimSpace(md.NewUnimpRegex) == "" {
				return
			}
			tab.TextRules.CustomUnimportantRe = append(tab.TextRules.CustomUnimportantRe, strings.TrimSpace(md.NewUnimpRegex))
			md.NewUnimpRegex = ""
			m.modalRev.Bump()
		})
	})

	// Folder Alignment Overrides (*.bak -> *.txt)
	ui.Text(i18n.T("t_compare_rules_align_sec")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Margin(6, 0, 0, 0))
	for i, ao := range tab.FilterConfig.AlignmentOverride {
		idx := i
		ui.Row().Style(s.Padding(3, 8), s.Radius(6), s.Background(p.Card), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(fmt.Sprintf("%s  →  %s", ao.Pattern, ao.Replacement)).Direction(ui.LeftToRight).Style(s.Grow(1), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
			uikit.RenderPillButton(p, fmt.Sprintf("rl-ao-del-%d", idx), uikit.IconTrash, i18n.T("t_common_delete"), false, func() {
				tab.FilterConfig.AlignmentOverride = append(tab.FilterConfig.AlignmentOverride[:idx], tab.FilterConfig.AlignmentOverride[idx+1:]...)
				m.modalRev.Bump()
			})
		})
	}
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Grow(1)).Children(func() { uikit.RenderStyledInput(p, "rl-aop", &md.NewAlignPattern, "*.bak", "Left Pattern", false) })
		ui.Box().Style(s.Grow(1)).Children(func() { uikit.RenderStyledInput(p, "rl-aor", &md.NewAlignReplace, "*.txt", "Right Match", false) })
		uikit.RenderPillButton(p, "rl-aoadd", uikit.IconPlus, i18n.T("t_common_add"), false, func() {
			if strings.TrimSpace(md.NewAlignPattern) == "" || strings.TrimSpace(md.NewAlignReplace) == "" {
				return
			}
			tab.FilterConfig.AlignmentOverride = append(tab.FilterConfig.AlignmentOverride, compare.AlignmentOverride{
				Pattern:     strings.TrimSpace(md.NewAlignPattern),
				Replacement: strings.TrimSpace(md.NewAlignReplace),
				Enabled:     true,
			})
			md.NewAlignPattern, md.NewAlignReplace = "", ""
			m.modalRev.Bump()
		})
	})

	ui.Row().Style(s.Gap(8), s.Justify(s.End), s.Margin(8, 0, 0, 0)).Children(func() {
		uikit.RenderPrimaryAction(p, "rl-apply", uikit.IconCheck, i18n.T("t_compare_btn_apply_recompare"), func() {
			m.ensureState().Modal.Open = false
			m.modalRev.Bump()
			if tab.Kind == compare.SessionText && tab.LeftPath == "" && tab.RightPath == "" {
				tab.recomputeTextDiff()
				m.contentRev.Bump()
			} else {
				m.runTabCompare(tab)
			}
		})
	})
}

func (m *Module) renderReportModalBody(p uikit.Palette) {
	md := &m.ensureState().Modal
	ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
		for _, rf := range []struct {
			f compare.ReportFormat
			l string
		}{
			{compare.ReportHTML, "HTML"},
			{compare.ReportText, "Text"},
			{compare.ReportPatch, "Unified Patch"},
			{compare.ReportCSV, "CSV"},
			{compare.ReportJSON, "JSON"},
		} {
			if rf.f == compare.ReportPatch && !supportsPatch(m.activeTab()) {
				continue
			}
			item := rf
			uikit.RenderToggleChip(p, "rep-"+string(item.f), item.l, md.ReportFormat == item.f, func() {
				md.ReportFormat = item.f
				m.refreshReport()
				m.modalRev.Bump()
			})
		}
		uikit.RenderToggleChip(p, "rep-onlydiff", i18n.T("t_compare_flt_diffs"), md.ReportOnlyDiffs, func() {
			md.ReportOnlyDiffs = !md.ReportOnlyDiffs
			m.refreshReport()
			m.modalRev.Bump()
		})
	})

	if md.ReportLoading {
		uikit.RenderIndeterminateBar(p, "cmp-report-bar", p.Accent, 3)
		return
	}
	if md.ReportPreview == "" {
		ui.Text(i18n.T("t_compare_report_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
		return
	}
	preview := md.ReportPreview
	if len(preview) > 12000 {
		preview = preview[:12000] + "\n..."
	}
	box := ui.Column().Style(s.Padding(10, 12), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.MaxHeight(300))
	box.Children(func() {
		ui.Text(preview).Direction(ui.LeftToRight).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text))
	})

	ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
		uikit.RenderPillButton(p, "rep-copy", uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
			if m.host != nil {
				m.host.CopyToClipboard(md.ReportPreview)
			}
			m.notifyToast(i18n.T("t_common_copied"), "", "success")
		})
		uikit.RenderPrimaryAction(p, "rep-save", uikit.IconDownload, i18n.T("t_compare_btn_save_report"), func() {
			m.saveReportFileAsync(md.ReportFormat, md.ReportPreview)
		})
	})
}

func (m *Module) saveReportFileAsync(format compare.ReportFormat, content string) {
	if m.isDemo() || content == "" {
		m.notifyToast(i18n.T("t_compare_report_empty"), "", "warning")
		return
	}
	ext := string(format)
	if format == compare.ReportText {
		ext = "txt"
	}
	m.exportFile(func(ctx context.Context) error {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:             i18n.T("t_compare_btn_save_report"),
			DefaultPath:       "compare_report." + ext,
			CreateDirectories: true,
		})
		if err != nil {
			return err
		}
		if dst == "" {
			return context.Canceled
		}
		return compare.SaveLocalFile(ctx, dst, strings.NewReader(content), false)
	})
}

func (m *Module) renderScriptModalBody(p uikit.Palette) {
	st := m.ensureState()
	md := &st.Modal

	// Preset selector chips
	ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
		for _, sc := range st.Store.SavedScripts {
			item := sc
			uikit.RenderPillButton(p, "scp-"+item.ID, uikit.IconScript, item.Name, false, func() {
				md.ScriptText = item.Content
				if md.scriptSig != nil {
					md.scriptSig.Set(item.Content)
				}
				m.modalRev.Bump()
			})
		}
	})

	// Script editor textarea (multi-line TextAreaBase)
	sig := uikit.BindString(&md.ScriptText)
	md.scriptSig = sig
	box := ui.Column().Style(s.Width(s.Fill), s.MinHeight(140), s.Padding(8, 10))
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		inp := ui.TextAreaBase(sig).Placeholder("load \"%1\" \"%2\"\nfolder-report layout:side-by-side output-to:\"%3\" output-options:html-color")
		inp.Key("cmp-script-edit").Label(i18n.T("t_compare_modal_script_title")).Direction(ui.LeftToRight).
			Style(s.Width(s.Fill), s.MinHeight(130), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text))
	})

	// Positional args %1, %2, %3
	ui.Row().Style(s.Gap(6)).Children(func() {
		ui.Box().Style(s.Grow(1)).Children(func() { uikit.RenderStyledInput(p, "sca1", &md.ScriptArg1, "%1 (Left)", "%1", false) })
		ui.Box().Style(s.Grow(1)).Children(func() { uikit.RenderStyledInput(p, "sca2", &md.ScriptArg2, "%2 (Right)", "%2", false) })
		ui.Box().Style(s.Grow(1)).Children(func() { uikit.RenderStyledInput(p, "sca3", &md.ScriptArg3, "%3 (Output)", "%3", false) })
	})

	ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
		uikit.RenderPrimaryAction(p, "sc-run", uikit.IconPlay, i18n.T("t_compare_btn_run_script"), func() {
			m.runScriptFromModal()
		})
	})

	if len(md.ScriptLogs) > 0 {
		logBox := ui.Column().Style(s.Padding(8, 10), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Gap(2))
		logBox.Children(func() {
			for _, lg := range md.ScriptLogs {
				col := p.TextSecondary
				if lg.Level == "error" {
					col = p.Danger
				} else if lg.Level == "ok" {
					col = p.Success
				} else if lg.Level == "warn" {
					col = p.Warning
				}
				ui.Text(fmt.Sprintf("[%s] %s", lg.Time.Format("15:04:05"), lg.Message)).Direction(ui.LeftToRight).
					Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(col))
			}
		})
	}
}

func (m *Module) runScriptFromModal() {
	md := &m.ensureState().Modal
	if md.Busy || m.isDemo() || m.host == nil || !m.host.Writable() {
		return
	}
	script := md.ScriptText
	if md.scriptSig != nil {
		script = md.scriptSig.Peek()
	}
	args := [3]string{md.ScriptArg1, md.ScriptArg2, md.ScriptArg3}
	md.Open = false
	m.modalRev.Bump()
	restore := func() { md.Open = true; md.Kind = modalScript; m.modalRev.Bump() }
	m.host.Confirm(host.ConfirmSpec{
		Title: i18n.T("t_compare_btn_run_script"), Message: i18n.T("t_compare_confirm_script"), Details: i18n.T("t_compare_backup_hint"), Danger: true, ConfirmLabel: i18n.T("t_compare_btn_run_script"),
		OnCancel: restore, OnConfirm: func() {
			md.ScriptText = script
			md.ScriptArg1, md.ScriptArg2, md.ScriptArg3 = args[0], args[1], args[2]
			restore()
			m.executeDisplayedScript(script, args)
		},
	})
}

func (m *Module) executeDisplayedScript(script string, params [3]string) {
	md := &m.ensureState().Modal
	if md.ScriptRunning {
		return
	}
	if m.isDemo() || m.host != nil && !m.host.Writable() {
		return
	}
	args := params[:]
	opts := m.vfsOpenOpts()
	md.ErrMsg = ""
	md.ScriptRunning = true
	md.Busy = true
	md.ScriptLogs = nil
	m.modalRev.Bump()

	m.activeOps.Add(1)
	m.writeOps.Add(1)
	m.workers.Add(1)
	go func() {
		defer m.writeOps.Add(-1)
		defer m.workers.Done()
		defer m.activeOps.Add(-1)
		res := compare.RunScript(m.baseContext(), script, args, opts, nil)
		m.updateUI(func() {
			md.ScriptRunning = false
			md.Busy = false
			md.ScriptLogs = res.Logs
			if res.ErrorMessage != "" {
				md.ErrMsg = res.ErrorMessage
			}
			m.modalRev.Bump()
		})
	}()
}

func (m *Module) renderBatchRenameModalBody(p uikit.Palette) {
	md := &m.ensureState().Modal
	tab := m.activeTab()
	paths := []string{}
	if tab != nil && tab.FolderResult != nil {
		selected := tab.FolderSelected
		for _, n := range tab.FolderResult.Flat {
			if !selected[n.RelPath] || n.IsDir || n.Status == compare.StatusConflict || n.Status == compare.StatusError {
				continue
			}
			if md.RenameSide == "left" && n.Left != nil || md.RenameSide == "right" && n.Right != nil {
				paths = append(paths, n.SidePath(md.RenameSide == "left"))
			}
		}
	}
	refreshPreview := func() {
		md.RenameRevision++
		md.RenamePreview = nil
		md.PreviewRule = md.RenameRule
		prev, err := compare.PreviewBatchRename(paths, md.RenameRule)
		if err != nil {
			md.ErrMsg = err.Error()
		} else {
			md.ErrMsg = ""
			md.RenamePreview = prev
		}
		m.modalRev.Bump()
	}

	ui.Row().Style(s.Gap(8)).Children(func() {
		ui.Box().Style(s.Grow(1)).Children(func() {
			uikit.RenderStyledInput(p, "br-find", &md.RenameRule.Find, i18n.T("t_compare_rename_find"), i18n.T("t_compare_rename_find"), false)
		})
		ui.Box().Style(s.Grow(1)).Children(func() {
			uikit.RenderStyledInput(p, "br-rep", &md.RenameRule.Replace, i18n.T("t_compare_rename_replace"), i18n.T("t_compare_rename_replace"), false)
		})
	})
	ui.Row().Style(s.Gap(8)).Children(func() {
		ui.Box().Style(s.Grow(1)).Children(func() {
			uikit.RenderStyledInput(p, "br-pre", &md.RenameRule.Prefix, i18n.T("t_compare_rename_prefix"), i18n.T("t_compare_rename_prefix"), false)
		})
		ui.Box().Style(s.Grow(1)).Children(func() {
			uikit.RenderStyledInput(p, "br-suf", &md.RenameRule.Suffix, i18n.T("t_compare_rename_suffix"), i18n.T("t_compare_rename_suffix"), false)
		})
	})
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		uikit.RenderToggleChip(p, "br-re", "Regex", md.RenameRule.Regex, func() {
			md.RenameRule.Regex = !md.RenameRule.Regex
			refreshPreview()
		})
		uikit.RenderToggleChip(p, "br-l", i18n.T("t_compare_side_left"), md.RenameSide == "left", func() {
			md.RenameSide = "left"
			md.RenamePreview = nil
			md.RenameRevision++
			m.modalRev.Bump()
		})
		uikit.RenderToggleChip(p, "br-r", i18n.T("t_compare_side_right"), md.RenameSide == "right", func() {
			md.RenameSide = "right"
			md.RenamePreview = nil
			md.RenameRevision++
			m.modalRev.Bump()
		})
		uikit.RenderPillButton(p, "br-prev", uikit.IconEye, i18n.T("t_compare_btn_preview"), false, refreshPreview)
	})

	for _, it := range md.RenamePreview {
		ui.Text(fmt.Sprintf("%s  →  %s", it.OldRel, it.NewRel)).Direction(ui.LeftToRight).
			Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
	}

	ui.Row().Style(s.Justify(s.End)).Children(func() {
		uikit.RenderPrimaryAction(p, "br-apply", uikit.IconCheck, i18n.T("t_compare_btn_apply_rename"), func() {
			if tab == nil {
				return
			}
			spec := m.endpointFor(tab.LeftPath, tab.LeftHostID)
			if md.RenameSide == "right" {
				spec = m.endpointFor(tab.RightPath, tab.RightHostID)
			}
			if !m.canWrite(tab) || tab.epoch != md.PreviewEpoch || tab.ID != md.PreviewTab {
				return
			}
			fresh, err := compare.PreviewBatchRename(paths, md.RenameRule)
			if err != nil || md.ErrMsg != "" || len(fresh) == 0 || md.PreviewRule != md.RenameRule || !slices.Equal(fresh, md.RenamePreview) {
				refreshPreview()
				return
			}
			opts := m.vfsOpenOpts()
			md.Open = false
			m.modalRev.Bump()
			m.runWrite(tab, func(ctx context.Context, progress progressFn) error {
				v, err := compare.OpenVFS(ctx, spec, opts)
				if err != nil {
					return err
				}
				defer v.Close()
				_, err = compare.ApplyBatchRename(ctx, v, fresh)
				return err
			}, func() { m.runTabCompare(tab) })
		})
	})
}

func (m *Module) renderFormatsModalBody(p uikit.Palette) {
	st := m.ensureState()
	md := &st.Modal
	all := append(append([]compare.FileFormatSpec(nil), st.Store.CustomFormats...), compare.BuiltInFileFormats()...)
	for _, f := range all {
		ui.Row().Style(s.Padding(5, 8), s.Radius(6), s.Background(p.Card), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(f.Name).Style(s.Width(200), s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
			ui.Text(strings.Join(f.Masks, ", ")).Direction(ui.LeftToRight).Style(s.Grow(1), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.SingleLine(true))
			uikit.RenderBadge(p, p.AccentSoft, p.Accent, string(f.Kind))
		})
	}
	ui.Row().Style(s.Gap(6), s.Margin(8, 0, 0, 0)).Children(func() {
		ui.Box().Style(s.Grow(1)).Children(func() {
			uikit.RenderStyledInput(p, "nf-name", &md.NewFmtName, i18n.T("t_compare_fmt_name_ph"), "Format Name", false)
		})
		ui.Box().Style(s.Grow(1)).Children(func() { uikit.RenderStyledInput(p, "nf-mask", &md.NewFmtMasks, "*.proto;*.idl", "Masks", false) })
		ui.Box().Style(s.Width(90)).Children(func() { uikit.RenderStyledInput(p, "nf-cmt", &md.NewFmtLineComment, "//", "Comment", false) })
		uikit.RenderPrimaryAction(p, "nf-add", uikit.IconPlus, i18n.T("t_common_add"), func() {
			if strings.TrimSpace(md.NewFmtName) == "" || strings.TrimSpace(md.NewFmtMasks) == "" {
				return
			}
			masks := strings.FieldsFunc(md.NewFmtMasks, func(r rune) bool { return r == ';' || r == ',' })
			st.Store.CustomFormats = append(st.Store.CustomFormats, compare.FileFormatSpec{
				ID:          "custom_" + strings.ToLower(strings.ReplaceAll(md.NewFmtName, " ", "_")),
				Name:        strings.TrimSpace(md.NewFmtName),
				Kind:        compare.SessionText,
				Masks:       masks,
				LineComment: strings.TrimSpace(md.NewFmtLineComment),
			})
			md.NewFmtName, md.NewFmtMasks, md.NewFmtLineComment = "", "", ""
			m.scheduleSaveStore()
			m.modalRev.Bump()
		})
	})
}

func (m *Module) renderSaveSessionModalBody(p uikit.Palette) {
	md := &m.ensureState().Modal
	uikit.RenderStyledInput(p, "ss-name", &md.SaveName, i18n.T("t_compare_save_name_ph"), i18n.T("t_compare_save_name_ph"), false)
	uikit.RenderStyledInput(p, "ss-folder", &md.SaveFolder, i18n.T("t_compare_save_folder_ph"), i18n.T("t_compare_save_folder_ph"), false)
	ui.Row().Style(s.Justify(s.End)).Children(func() {
		uikit.RenderPrimaryAction(p, "ss-ok", uikit.IconSave, i18n.T("t_common_save"), func() {
			m.saveCurrentTabAsSession(md.SaveName, md.SaveFolder)
			md.Open = false
			m.modalRev.Bump()
		})
	})
}

func (m *Module) renderSnapshotModalBody(p uikit.Palette) {
	md := &m.ensureState().Modal
	tab := m.activeTab()
	ui.Row().Style(s.Gap(6)).Children(func() {
		uikit.RenderToggleChip(p, "sn-l", i18n.T("t_compare_side_left"), md.SnapSide == "left", func() { md.SnapSide = "left"; m.modalRev.Bump() })
		uikit.RenderToggleChip(p, "sn-r", i18n.T("t_compare_side_right"), md.SnapSide == "right", func() { md.SnapSide = "right"; m.modalRev.Bump() })
		uikit.RenderToggleChip(p, "sn-crc", "CRC32", md.SnapCRC32, func() { md.SnapCRC32 = !md.SnapCRC32; m.modalRev.Bump() })
		uikit.RenderToggleChip(p, "sn-sha", "SHA256", md.SnapSHA256, func() { md.SnapSHA256 = !md.SnapSHA256; m.modalRev.Bump() })
	})
	uikit.RenderStyledInput(p, "sn-out", &md.SnapOutPath, "snapshot.adsnap.json.gz", "Output Path", false)
	ui.Row().Style(s.Justify(s.End)).Children(func() {
		uikit.RenderPrimaryAction(p, "sn-create", uikit.IconSnapshot, i18n.T("t_compare_btn_create_snapshot"), func() {
			if m.isDemo() || md.Busy || tab == nil || strings.TrimSpace(md.SnapOutPath) == "" {
				return
			}
			spec := m.endpointFor(tab.LeftPath, tab.LeftHostID)
			if md.SnapSide == "right" {
				spec = m.endpointFor(tab.RightPath, tab.RightHostID)
			}
			out := md.SnapOutPath
			crcFlag, shaFlag := md.SnapCRC32, md.SnapSHA256
			filter := tab.FilterConfig
			filter.AlignmentOverride = append([]compare.AlignmentOverride(nil), filter.AlignmentOverride...)
			opts := m.vfsOpenOpts()
			md.Busy = true
			m.modalRev.Bump()
			m.activeOps.Add(1)
			m.writeOps.Add(1)
			m.workers.Add(1)
			go func() {
				defer m.writeOps.Add(-1)
				defer m.workers.Done()
				defer m.activeOps.Add(-1)
				v, err := compare.OpenVFS(m.baseContext(), spec, opts)
				if err == nil {
					defer v.Close()
					_, err = compare.CreateFolderSnapshot(m.baseContext(), v, out, compare.SnapshotOptions{
						Filter: filter, ComputeCRC32: crcFlag, ComputeSHA256: shaFlag,
					})
				}
				m.updateUI(func() {
					md.Busy = false
					if err != nil {
						md.ErrMsg = err.Error()
					} else {
						md.Open = false
						m.notifyToast(i18n.T("t_compare_saved_title"), out, "success")
					}
					m.modalRev.Bump()
				})
			}()
		})
	})
}

func (m *Module) renderSFTPPickerModalBody(p uikit.Palette) {
	md := &m.ensureState().Modal
	hosts := m.listSSHHosts()
	if len(hosts) == 0 {
		ui.Text(i18n.T("t_compare_sftp_no_hosts")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
		return
	}
	for _, h := range hosts {
		hp := h
		active := md.PickerHostID == hp.ID
		uikit.RenderPillButton(p, "sh-"+hp.ID, uikit.IconSSH, fmt.Sprintf("%s (%s@%s)", hp.Name, hp.User, hp.Host), active, func() {
			md.PickerHostID = hp.ID
			m.modalRev.Bump()
		})
	}
	uikit.RenderStyledInput(p, "sh-path", &md.PickerPath, "/var/www/app", "Remote Path", false)
	ui.Row().Style(s.Justify(s.End)).Children(func() {
		uikit.RenderPrimaryAction(p, "sh-ok", uikit.IconCheck, i18n.T("t_common_confirm"), func() {
			tab := m.activeTab()
			if tab != nil && md.PickerHostID != "" {
				m.changePath(tab, md.PickerSide, []string{md.PickerPath}, md.PickerHostID, true)
				md.Open = false
				m.modalRev.Bump()
			}
		})
	})
}

func supportsPatch(tab *compareTab) bool {
	return tab != nil && (tab.Kind == compare.SessionText || tab.Kind == compare.SessionTextMerge || tab.Kind == compare.SessionPatch)
}
