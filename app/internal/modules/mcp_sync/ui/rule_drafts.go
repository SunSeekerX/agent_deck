package ui

import (
	"bytes"
	"fmt"
	"path/filepath"
	"sort"
	"sync/atomic"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type ruleDraftState struct {
	File           syncmgr.RuleFile
	Editor         *editor.State
	BaseText       string
	Saving         atomic.Bool
	checkedVersion uint64
	checked        bool
	dirty          bool
}

func (d *ruleDraftState) modified() bool {
	if d == nil || d.Editor == nil || d.Editor.Buffer == nil {
		return false
	}
	version := d.Editor.Buffer.Version()
	if !d.checked || version != d.checkedVersion {
		var content bytes.Buffer
		_, _ = d.Editor.Buffer.WriteTo(&content)
		d.dirty = content.String() != d.BaseText
		d.checkedVersion, d.checked = version, true
	}
	return d.dirty
}

func (ctrl *Controller) selectRuleFile(rf syncmgr.RuleFile) {
	ctrl.rememberCurrentRuleDraft()
	d := ctrl.ruleDraftForFile(rf)
	ctrl.selectedRuleID = rf.ID
	ctrl.ruleBuf, ctrl.ruleEditor = d.Editor.Buffer, d.Editor
	ctrl.ruleDirty = d.modified()
}

func (ctrl *Controller) findSelectedRule() (syncmgr.RuleFile, int, bool) {
	for i, rf := range ctrl.ruleFiles {
		if rf.ID == ctrl.selectedRuleID {
			return rf, i, true
		}
	}
	if draft := ctrl.ruleDrafts[ctrl.selectedRuleID]; draft != nil && (draft.Saving.Load() || draft.modified()) {
		return draft.File, -1, true
	}
	return syncmgr.RuleFile{}, -1, false
}

func (ctrl *Controller) rememberCurrentRuleDraft() {
	if ctrl.selectedRuleID == "" || ctrl.ruleBuf == nil || ctrl.ruleEditor == nil {
		return
	}
	if ctrl.ruleDrafts == nil {
		ctrl.ruleDrafts = make(map[string]*ruleDraftState)
	}
	d := ctrl.ruleDrafts[ctrl.selectedRuleID]
	if d == nil {
		if rf, _, ok := ctrl.findSelectedRule(); ok {
			d = &ruleDraftState{File: rf, BaseText: rf.Content}
			ctrl.ruleDrafts[rf.ID] = d
		}
	}
	if d != nil {
		if d.Editor != ctrl.ruleEditor || d.Editor == nil || d.Editor.Buffer != ctrl.ruleBuf {
			d.checked = false
		}
		d.Editor = ctrl.ruleEditor
		d.Editor.Buffer = ctrl.ruleBuf
		ctrl.ruleDirty = d.modified()
	}
}

func (ctrl *Controller) ruleDraftForFile(rf syncmgr.RuleFile) *ruleDraftState {
	if ctrl.ruleDrafts == nil {
		ctrl.ruleDrafts = make(map[string]*ruleDraftState)
	}
	if d := ctrl.ruleDrafts[rf.ID]; d != nil {
		if !d.Saving.Load() && !d.modified() && d.File.Content != rf.Content {
			d.Editor.Buffer.Reset(rf.Content)
			d.BaseText, d.checked = rf.Content, false
		}
		if !d.Saving.Load() && !d.modified() {
			d.File = rf
		}
		return d
	}
	buf := editor.NewBuffer(rf.Content)
	buf.SetLanguage(editor.LanguageForText(filepath.Base(rf.Path), rf.Content))
	d := &ruleDraftState{File: rf, BaseText: rf.Content, Editor: &editor.State{Buffer: buf, SoftWrap: true}}
	ctrl.ruleDrafts[rf.ID] = d
	return d
}

func (ctrl *Controller) unsavedRuleDrafts() []*ruleDraftState {
	ctrl.rememberCurrentRuleDraft()
	var drafts []*ruleDraftState
	for _, d := range ctrl.ruleDrafts {
		if d.Saving.Load() || d.modified() {
			drafts = append(drafts, d)
		}
	}
	sort.Slice(drafts, func(i, j int) bool { return drafts[i].File.ID < drafts[j].File.ID })
	return drafts
}

// HasUnsavedDrafts reports whether any edited rule file has unsaved changes or an active save in flight.
func (ctrl *Controller) HasUnsavedDrafts() bool {
	return len(ctrl.unsavedRuleDrafts()) > 0
}

// OpenRuleDraftQuitModal opens the Rule Draft Quit Guard modal.
func (ctrl *Controller) OpenRuleDraftQuitModal() {
	ctrl.rulesQuitOpen = true
	ctrl.rulesQuitError = ""
	ctrl.modalRev.Bump()
}

func (ctrl *Controller) beforeQuitRules(sessionEnding bool) *host.QuitBlocker {
	if ctrl.rulesQuitBypass {
		return nil
	}
	drafts := ctrl.unsavedRuleDrafts()
	if len(drafts) == 0 {
		return nil
	}
	if !sessionEnding {
		ctrl.rulesQuitOpen = true
		ctrl.modalRev.Bump()
	}
	return &host.QuitBlocker{
		ModuleID:   host.ModuleRules,
		Reason:     i18n.Tf("t_rules_quit_message", i18n.Args{"count": len(drafts)}),
		HasUnsaved: true,
		RetrySave: func() error {
			return ctrl.saveAllRuleDraftsSync()
		},
		Discard: func() {
			ctrl.discardAllRuleDrafts()
		},
	}
}

func (ctrl *Controller) discardAllRuleDrafts() {
	for _, d := range ctrl.unsavedRuleDrafts() {
		if !d.Saving.Load() && d.Editor != nil && d.Editor.Buffer != nil {
			d.Editor.Buffer.Reset(d.BaseText)
			d.checked = false
			d.dirty = false
		}
	}
	ctrl.ruleDirty = false
	ctrl.rulesQuitOpen = false
	ctrl.rulesQuitBypass = true
	ctrl.rulesQuitError = ""
	ctrl.modalRev.Bump()
	ctrl.rulesRev.Bump()
}

func (ctrl *Controller) saveAllRuleDraftsSync() error {
	drafts := ctrl.unsavedRuleDrafts()
	for _, d := range drafts {
		if d.Saving.Load() {
			return fmt.Errorf("%s", i18n.T("t_config_exit_busy"))
		}
		var contentBuf bytes.Buffer
		_, _ = d.Editor.Buffer.WriteTo(&contentBuf)
		content := contentBuf.String()
		if ctrl.isDemo() {
			ctrl.completeRuleDraftSave(d, content)
			continue
		}
		if _, _, isRemote := parseRemoteURI(d.File.Path); isRemote {
			return fmt.Errorf("%s", i18n.T("t_rules_toast_remote_unavailable"))
		}
		if err := syncmgr.SaveRuleFile(d.File.AgentID, d.File.Path, content, ctrl.snapDir(), ctrl.cfg().EffectiveMaxSnapshots()); err != nil {
			return err
		}
		ctrl.completeRuleDraftSave(d, content)
	}
	ctrl.rulesQuitOpen = false
	ctrl.rulesQuitBusy = false
	ctrl.rulesQuitError = ""
	ctrl.modalRev.Bump()
	ctrl.rulesRev.Bump()
	return nil
}

func (ctrl *Controller) completeRuleDraftSave(d *ruleDraftState, content string) {
	d.BaseText, d.checked = content, false
	d.File.Content, d.File.Size, d.File.Exists = content, int64(len(content)), true
	for i := range ctrl.ruleFiles {
		if ctrl.ruleFiles[i].ID == d.File.ID && ctrl.ruleFiles[i].Path == d.File.Path {
			ctrl.ruleFiles[i].Content, ctrl.ruleFiles[i].Size, ctrl.ruleFiles[i].Exists = content, int64(len(content)), true
		}
	}
	if ctrl.selectedRuleID == d.File.ID {
		ctrl.ruleDirty = d.modified()
	}
	if !d.modified() {
		d.Editor.Buffer.MarkSaved()
	}
}

func (ctrl *Controller) saveRuleDraft(d *ruleDraftState, done func(error)) {
	if d == nil {
		return
	}
	if !d.Saving.CompareAndSwap(false, true) {
		if done != nil {
			done(fmt.Errorf("%s", i18n.T("t_config_exit_busy")))
		}
		return
	}
	rf := d.File
	var contentBuf bytes.Buffer
	_, _ = d.Editor.Buffer.WriteTo(&contentBuf)
	content := contentBuf.String()
	diff, added, removed := appcfg.BuildCompactDiff(rf.Content, content, 60)
	record := appcfg.ChangeRecord{
		Category:     "rule",
		Action:       i18n.T("t_history_action_rule_save"),
		ActionCode:   "rule_save",
		AgentID:      rf.AgentID,
		AgentName:    rf.AgentName,
		EnvID:        rf.EnvID,
		EnvLabel:     rf.EnvLabel,
		TargetPath:   rf.Path,
		AddedLines:   added,
		RemovedLines: removed,
		DiffPreview:  diff,
		Summary:      i18n.Tf("t_rules_changelog_save_summary", i18n.Args{"title": rf.Title, "add": added, "del": removed}),
	}
	finish := func(err error) {
		d.Saving.Store(false)
		if err == nil {
			ctrl.completeRuleDraftSave(d, content)
		}
		if done != nil {
			done(err)
		} else if err != nil {
			ctrl.toast(i18n.T("t_rules_toast_remote_save_failed"), i18n.FormatError(err), "error")
		} else {
			ctrl.toast(i18n.T("t_rules_toast_saved"), rf.Title, "success")
		}
	}
	if ctrl.isDemo() {
		ctrl.recordChange(record)
		finish(nil)
		return
	}
	if _, _, isRemote := parseRemoteURI(rf.Path); isRemote {
		finish(fmt.Errorf("%s", i18n.T("t_rules_toast_remote_unavailable")))
		return
	}
	snapDir, dataDir, maxSnaps := ctrl.snapDir(), ctrl.dataDir(), ctrl.cfg().EffectiveMaxSnapshots()
	write := func() error { return syncmgr.SaveRuleFile(rf.AgentID, rf.Path, content, snapDir, maxSnaps) }
	var perform func() error
	perform = func() error {
		err := write()
		var saved *appcfg.ChangeRecord
		if err == nil {
			rec := record
			rec.SnapshotPath = appcfg.LatestSnapshotPath(snapDir, rf.AgentID, rf.Path)
			rec.CanRollback = rec.SnapshotPath != ""
			rec, _ = appcfg.AppendChangeLog(dataDir, rec)
			saved = &rec
		}
		ctrl.updateUI(func() {
			if saved != nil {
				ctrl.recordChange(*saved)
			}
			if err != nil && done == nil {
				d.Saving.Store(false)
				ctrl.handlePossibleFileLockError(err, rf.Path, i18n.T("t_rules_op_save_rule"), func() error {
					if !d.Saving.CompareAndSwap(false, true) {
						return fmt.Errorf("%s", i18n.T("t_config_exit_busy"))
					}
					return perform()
				})
				return
			}
			finish(err)
		})
		return err
	}
	go func() { _ = perform() }()
}

func (ctrl *Controller) saveRuleDraftsAndQuit() {
	if ctrl.rulesQuitBusy {
		return
	}
	drafts := ctrl.unsavedRuleDrafts()
	for _, d := range drafts {
		if d.Saving.Load() {
			return
		}
	}
	ctrl.rulesQuitBusy, ctrl.rulesQuitError = true, ""
	var saveNext func(int)
	saveNext = func(i int) {
		if i == len(drafts) {
			ctrl.rulesQuitBusy, ctrl.rulesQuitOpen = false, false
			if ctrl.host != nil {
				ctrl.host.RequestQuitForRelaunch()
			}
			return
		}
		ctrl.saveRuleDraft(drafts[i], func(err error) {
			if err != nil {
				ctrl.rulesQuitBusy = false
				ctrl.rulesQuitError = drafts[i].File.Title + ": " + i18n.FormatError(err)
				return
			}
			saveNext(i + 1)
		})
	}
	saveNext(0)
}

func (ctrl *Controller) returnToRuleDrafts() {
	ctrl.rulesQuitOpen, ctrl.rulesQuitBypass = false, false
	drafts := ctrl.unsavedRuleDrafts()
	if len(drafts) == 0 {
		ctrl.modalRev.Bump()
		return
	}
	if ctrl.host != nil {
		ctrl.host.SetQuery("")
		ctrl.host.Navigate(host.ModuleRules, nil)
	}
	ctrl.rulesTab = 0
	ctrl.rulesEnvFilter = drafts[0].File.EnvID
	ctrl.selectRuleFile(drafts[0].File)
	ctrl.modalRev.Bump()
	ctrl.rulesRev.Bump()
}

func (ctrl *Controller) renderRuleDraftQuitModal(p uikit.Palette) {
	ui.Show(func() bool {
		ctrl.modalRev.Track()
		if !ctrl.rulesQuitOpen {
			return false
		}
		return len(ctrl.unsavedRuleDrafts()) > 0 || ctrl.rulesQuitBusy
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("rules_draft_quit_modal", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("rules-quit-back").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0), s.ZIndex(49), s.Background(p.Backdrop), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 49)
			ui.Column().Key("rules-quit-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(uikit.OverlaySafeTop(c)), s.Bottom(uikit.DialogMaskHintReserve), s.ZIndex(50), s.Align(s.Center), s.Justify(s.Center), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Selectable().Style(s.Width(ctrl.coreModalWidth(560, 60)), s.Padding(20), s.Gap(12)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_rules_quit_title"))
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
				panel.Children(func() {
					ui.Text(i18n.T("t_rules_quit_title")).Style(s.FontSize(p.FS(16)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

					ui.Text(func() string {
						ctrl.modalRev.Track()
						ctrl.rulesRev.Track()
						return i18n.Tf("t_rules_quit_message", i18n.Args{"count": len(ctrl.unsavedRuleDrafts())})
					}).Style(s.FontSize(p.FS(13)), s.TextColor(p.TextSecondary))

					ui.ScrollView().Key("rules-quit-scroll").Style(s.MaxHeight(220)).Children(func() {
						ui.DynamicOn(func() struct {
							count  int
							locale string
						} {
							ctrl.modalRev.Track()
							ctrl.rulesRev.Track()
							return struct {
								count  int
								locale string
							}{len(ctrl.unsavedRuleDrafts()), i18n.Active()}
						}, func(_ struct {
							count  int
							locale string
						}) {
							drafts := ctrl.unsavedRuleDrafts()
							ui.Column().Style(s.Gap(6)).Children(func() {
								for _, d := range drafts {
									ui.Column().Key("rqd-" + d.File.ID).Style(s.Gap(2)).Children(func() {
										ui.Text(d.File.EnvLabel+" · "+d.File.Title).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
										ui.Text(d.File.Path).Style(s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
									})
								}
							})
						})
					})

					type quitFootKey struct {
						busy   bool
						saving bool
						errMsg string
						locale string
					}
					ui.DynamicOn(func() quitFootKey {
						ctrl.modalRev.Track()
						ctrl.rulesRev.Track()
						saving := false
						for _, draft := range ctrl.unsavedRuleDrafts() {
							if draft.Saving.Load() {
								saving = true
								break
							}
						}
						return quitFootKey{
							busy:   ctrl.rulesQuitBusy,
							saving: saving,
							errMsg: ctrl.rulesQuitError,
							locale: i18n.Active(),
						}
					}, func(fk quitFootKey) {
						if fk.busy || fk.saving {
							ui.Text(i18n.T("t_config_exit_busy")).Style(s.FontSize(p.FS(13)), s.TextColor(p.TextSecondary))
							if !fk.busy {
								uikit.RenderPillButton(p, "rules-quit-cancel", nil, i18n.T("t_rules_quit_cancel"), false, func() {
									ctrl.returnToRuleDrafts()
								})
							}
							return
						}

						if fk.errMsg != "" {
							ui.Text(fk.errMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
						}
						ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
							uikit.RenderPrimaryAction(p, "rules-quit-save", uikit.IconCheck, i18n.T("t_rules_quit_save"), func() {
								ctrl.saveRuleDraftsAndQuit()
								ctrl.modalRev.Bump()
							})
							uikit.RenderPillButton(p, "rules-quit-cancel", nil, i18n.T("t_rules_quit_cancel"), false, func() {
								ctrl.returnToRuleDrafts()
							})
							uikit.RenderDangerAction(p, "rules-quit-discard", uikit.IconClose, i18n.T("t_rules_quit_discard"), func() {
								ctrl.discardAllRuleDrafts()
								if ctrl.host != nil {
									ctrl.host.RequestQuitForRelaunch()
								}
							})
						})
					})
				})
			})
		})
	})
}
