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
		return
	}
	if ctrl.host != nil {
		ctrl.host.SetQuery("")
		ctrl.host.Navigate(host.ModuleRules, nil)
	}
	ctrl.rulesTab = 0
	ctrl.rulesEnvFilter = drafts[0].File.EnvID
	ctrl.selectRuleFile(drafts[0].File)
}

func (ctrl *Controller) renderRuleDraftQuitModal(c *ui.Context, p uikit.Palette) {
	if !ctrl.rulesQuitOpen {
		return
	}
	drafts := ctrl.unsavedRuleDrafts()
	if len(drafts) == 0 && !ctrl.rulesQuitBusy {
		ctrl.rulesQuitOpen = false
		return
	}
	saving := false
	for _, draft := range drafts {
		saving = saving || draft.Saving.Load()
	}
	ui.Overlay(c, func() {
		ui.Box(c.Key("rules-quit-layer")).Absolute().Left(0).Right(0).Top(0).Bottom(0).ZIndex(49).Background(p.Backdrop).Center().Children(func() {
			panel := ui.Column(c).Width(ctrl.coreModalWidth(c, 560, 60)).Padding(20).Gap(12).Modal().Role(ui.RoleDialog).Label(i18n.T("t_rules_quit_title"))
			uikit.StyleFloatingPanel(panel, p, 13, false)
			panel.Children(func() {
				ui.Text(c, i18n.T("t_rules_quit_title")).FontSize(p.FS(16)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.Tf("t_rules_quit_message", i18n.Args{"count": len(drafts)})).FontSize(p.FS(13)).TextColor(p.TextSecondary)
				ui.Scroll(c).MaxHeight(220).Children(func() {
					ui.Column(c).Gap(6).Children(func() {
						for _, d := range drafts {
							ui.Column(c).Gap(2).Children(func() {
								ui.Text(c, d.File.EnvLabel+" · "+d.File.Title).FontSize(p.FS(12)).TextColor(p.Text)
								ui.Text(c, d.File.Path).Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
							})
						}
					})
				})
				if ctrl.rulesQuitBusy || saving {
					ui.Text(c, i18n.T("t_config_exit_busy")).FontSize(p.FS(13)).TextColor(p.TextSecondary)
					if !ctrl.rulesQuitBusy && uikit.RenderPillButton(c, p, "rules-quit-cancel", nil, i18n.T("t_rules_quit_cancel"), false) {
						ctrl.returnToRuleDrafts()
					}
					return
				}
				if ctrl.rulesQuitError != "" {
					ui.Text(c, ctrl.rulesQuitError).TextColor(p.Danger)
				}
				ui.Row(c).Gap(8).Wrap().Children(func() {
					if uikit.RenderPrimaryAction(c, p, "rules-quit-save", uikit.IconCheck, i18n.T("t_rules_quit_save")) {
						ctrl.saveRuleDraftsAndQuit()
					}
					if uikit.RenderPillButton(c, p, "rules-quit-cancel", nil, i18n.T("t_rules_quit_cancel"), false) {
						ctrl.returnToRuleDrafts()
					}
					if uikit.RenderDangerAction(c, p, "rules-quit-discard", uikit.IconClose, i18n.T("t_rules_quit_discard")) {
						ctrl.discardAllRuleDrafts()
						if ctrl.host != nil {
							ctrl.host.RequestQuitForRelaunch()
						}
					}
				})
			})
		})
	})
}
