package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

func (ctrl *Controller) ruleCountInEnv(filter string) int {
	n := 0
	for _, rf := range ctrl.ruleFiles {
		if matchesEnvFilter(rf.EnvID, filter) {
			n++
		}
	}
	return n
}

func (ctrl *Controller) skillCountInEnv(filter string) int {
	n := 0
	for _, sk := range ctrl.skills {
		if matchesEnvFilter(sk.EnvID, filter) {
			n++
		}
	}
	return n
}

func (ctrl *Controller) rulesActiveTabCountInEnv(filter string) int {
	if ctrl.rulesTab == 1 {
		return ctrl.skillCountInEnv(filter)
	}
	return ctrl.ruleCountInEnv(filter)
}

func (ctrl *Controller) setRulesEnvFilter(filter string) {
	if filter == "" {
		filter = "all"
	}
	ctrl.rulesEnvFilter = filter
	ctrl.reconcileRulesSelection()
}

func (ctrl *Controller) reconcileRulesSelection() {
	ctrl.rememberCurrentRuleDraft()
	if rf, _, ok := ctrl.findSelectedRule(); !ok || !matchesEnvFilter(rf.EnvID, ctrl.rulesEnvFilter) {
		ctrl.selectedRuleID = ""
		ctrl.ruleBuf = nil
		ctrl.ruleEditor = nil
		for _, item := range ctrl.ruleFiles {
			if matchesEnvFilter(item.EnvID, ctrl.rulesEnvFilter) {
				ctrl.selectRuleFile(item)
				break
			}
		}
	}
	skillMatched := false
	for _, sk := range ctrl.skills {
		if sk.ID == ctrl.selectedSkillID && matchesEnvFilter(sk.EnvID, ctrl.rulesEnvFilter) {
			skillMatched = true
			break
		}
	}
	if !skillMatched {
		ctrl.selectedSkillID = ""
		for _, sk := range ctrl.skills {
			if matchesEnvFilter(sk.EnvID, ctrl.rulesEnvFilter) {
				ctrl.selectedSkillID = sk.ID
				break
			}
		}
	}
}

func (ctrl *Controller) renderRulesEnvFilterRow(c *ui.Context, p uikit.Palette) {
	total := ctrl.rulesActiveTabCountInEnv("all")
	ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
		ui.Text(c, i18n.T("t_agents_sysfilter_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
		if ctrl.renderSystemFilterChip(c, p, "rules-sys-all", "all",
			i18n.Tf("t_agents_sysfilter_all", i18n.Args{"count": total}), ctrl.rulesEnvFilter == "all") {
			ctrl.setRulesEnvFilter("all")
		}

		var winEnv *envscan.Environment
		var wslList []envscan.Environment
		wslSeen := map[string]bool{}
		var sshList []envscan.Environment
		for _, env := range ctrl.environments() {
			switch env.Kind {
			case envscan.KindWindows:
				if winEnv == nil {
					cp := env
					winEnv = &cp
				}
			case envscan.KindWSL:
				if !wslSeen[env.ID] {
					wslSeen[env.ID] = true
					wslList = append(wslList, env)
				}
			case envscan.KindSSH:
				sshList = append(sshList, env)
			}
		}
		addExtraWSL := func(envID, envLabel string) {
			if !isWSLEnvID(envID) || wslSeen[envID] {
				return
			}
			wslSeen[envID] = true
			lbl := strings.TrimSpace(envLabel)
			if lbl == "" {
				lbl = envID
			}
			wslList = append(wslList, envscan.Environment{ID: envID, Kind: envscan.KindWSL, Label: lbl})
		}
		for _, rf := range ctrl.ruleFiles {
			addExtraWSL(rf.EnvID, rf.EnvLabel)
		}
		for _, sk := range ctrl.skills {
			addExtraWSL(sk.EnvID, sk.EnvLabel)
		}

		if winEnv != nil || ctrl.rulesActiveTabCountInEnv("windows") > 0 {
			winCnt := ctrl.rulesActiveTabCountInEnv("windows")
			winID := "windows"
			winLbl := i18n.Tf("t_agents_sysfilter_windows", i18n.Args{"count": winCnt})
			if winEnv != nil {
				winID = winEnv.ID
				winLbl = fmt.Sprintf("%s (%d)", shortEnvChipLabel(*winEnv), winCnt)
			}
			winActive := ctrl.rulesEnvFilter == "windows" || (winEnv != nil && ctrl.rulesEnvFilter == winEnv.ID)
			if ctrl.renderSystemFilterChip(c, p, "rules-sys-win", winID, winLbl, winActive) {
				ctrl.setRulesEnvFilter(winID)
			}
		}

		if len(wslList) == 1 {
			we := wslList[0]
			cnt := ctrl.rulesActiveTabCountInEnv(we.ID)
			lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
			active := ctrl.rulesEnvFilter == we.ID || ctrl.rulesEnvFilter == "wsl"
			if ctrl.renderSystemFilterChip(c, p, "rules-sys-"+we.ID, we.ID, lbl, active) {
				ctrl.setRulesEnvFilter(we.ID)
			}
		} else if len(wslList) > 1 {
			wslTotal := ctrl.rulesActiveTabCountInEnv("wsl")
			if ctrl.renderSystemFilterChip(c, p, "rules-sys-wsl-all", "wsl",
				i18n.Tf("t_agents_sysfilter_all_wsl", i18n.Args{"count": wslTotal}), ctrl.rulesEnvFilter == "wsl") {
				ctrl.setRulesEnvFilter("wsl")
			}
			for _, we := range wslList {
				cnt := ctrl.rulesActiveTabCountInEnv(we.ID)
				if cnt == 0 && ctrl.rulesEnvFilter != we.ID {
					continue
				}
				lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
				if ctrl.renderSystemFilterChip(c, p, "rules-sys-"+we.ID, we.ID, lbl, ctrl.rulesEnvFilter == we.ID) {
					ctrl.setRulesEnvFilter(we.ID)
				}
			}
		}

		if len(sshList) > 0 || ctrl.rulesActiveTabCountInEnv("ssh") > 0 {
			sshCnt := ctrl.rulesActiveTabCountInEnv("ssh")
			sshActive := ctrl.rulesEnvFilter == "ssh" || strings.HasPrefix(strings.ToLower(ctrl.rulesEnvFilter), "ssh:")
			if ctrl.renderSystemFilterChip(c, p, "rules-sys-ssh", "ssh",
				i18n.Tf("t_agents_sysfilter_ssh", i18n.Args{"count": sshCnt}), sshActive) {
				ctrl.setRulesEnvFilter("ssh")
			}
		}
	})
}

func (ctrl *Controller) renderRulesModule(c *ui.Context, p uikit.Palette) {
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(10, 16, 8, 16).Gap(8).Background(p.TopBar).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Segmented(c.Key("rules-subtab"), &ctrl.rulesTab,
					i18n.Tf("t_rules_tab_rules", i18n.Args{"count": ctrl.ruleCountInEnv(ctrl.rulesEnvFilter)}),
					i18n.Tf("t_rules_tab_skills", i18n.Args{"count": ctrl.skillCountInEnv(ctrl.rulesEnvFilter)}),
					i18n.Tf("t_rules_tab_project_assets", i18n.Args{"count": len(ctrl.folders)}),
					i18n.T("t_rules_tab_security"),
				)
				ui.Spacer(c)
				if ctrl.rulesTab == 1 {
					if uikit.RenderPrimaryAction(c, p, "skills-new-top", uikit.IconPlus, i18n.T("t_rules_skill_btn_new")) {
						ctrl.openNewSkillModal()
					}
				}
				if uikit.RenderPillButton(c, p, "rules-refresh", uikit.IconRefresh, i18n.T("t_rules_btn_rescan"), false) {
					switch ctrl.rulesTab {
					case 2:
						ctrl.ensureProjectAssetsLoaded(true)
					case 3:
						ctrl.ensureSecurityConfigLoaded(true)
					default:
						if ctrl.host != nil {
							ctrl.host.RefreshAll()
						}
						ctrl.refreshLocalDiscoveryAsync()
					}
				}
			})
			if ctrl.rulesTab == 0 || ctrl.rulesTab == 1 {
				ctrl.renderRulesEnvFilterRow(c, p)
			}
		})

		switch ctrl.rulesTab {
		case 0:
			ctrl.renderRulesEditorSplit(c, p)
		case 1:
			ctrl.renderSkillsBrowserSplit(c, p)
		case 2:
			ctrl.renderProjectAssetsTab(c, p)
		case 3:
			ctrl.renderHooksSecurityTab(c, p)
		default:
			ctrl.renderRulesEditorSplit(c, p)
		}
	})
}

func (ctrl *Controller) renderRulesEditorSplit(c *ui.Context, p uikit.Palette) {
	q := ""
	if ctrl.host != nil && ctrl.host.ActiveModule() == host.ModuleRules {
		q = strings.ToLower(strings.TrimSpace(ctrl.host.Query()))
	}
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Width(290).Shrink(0).FillHeight().Background(p.Rail).
			BorderEndWidth(1).BorderColor(p.Divider).Children(func() {
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(10, 8).Gap(6).Children(func() {
					for _, rf := range ctrl.ruleFiles {
						if !matchesEnvFilter(rf.EnvID, ctrl.rulesEnvFilter) {
							continue
						}
						if q != "" && !strings.Contains(strings.ToLower(rf.Title+" "+rf.Path+" "+rf.AgentName), q) {
							continue
						}
						rfCopy := rf
						sel := ctrl.selectedRuleID == rf.ID
						btn := ui.ButtonBase(c.Key("rf-"+rf.ID)).FillWidth().Padding(8, 10).Radius(8).
							Cursor(ui.CursorPointer).Label(rf.Title)
						if sel {
							btn.Background(p.CardSelected).Border(1, p.BorderAccent)
						} else if btn.Hovered() {
							btn.Background(p.CardHover).Border(1, p.BorderStrong)
						} else {
							btn.Background(p.Card).Border(1, p.Border)
						}
						btn.Children(func() {
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
									uikit.RenderAgentIcon(c, p, rfCopy.AgentID, 20)
									ui.Text(c, rfCopy.Title).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
								})
								ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Text(c, rfCopy.EnvLabel).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Grow(1).SingleLine()
									if rfCopy.Exists {
										ui.Text(c, uikit.FormatBytes(rfCopy.Size)).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextSecondary)
									} else {
										uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_new"))
									}
								})
							})
						})
						if btn.Clicked() {
							ctrl.selectRuleFile(rfCopy)
						}
					}
				})
			})
		})

		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			rf, idx, ok := ctrl.findSelectedRule()
			if ok && !matchesEnvFilter(rf.EnvID, ctrl.rulesEnvFilter) {
				ctrl.reconcileRulesSelection()
				rf, idx, ok = ctrl.findSelectedRule()
			}
			if !ok || !matchesEnvFilter(rf.EnvID, ctrl.rulesEnvFilter) || ctrl.ruleEditor == nil {
				ui.Column(c).Grow(1).Center().Children(func() {
					ui.Text(c, i18n.T("t_rules_editor_empty")).FontSize(p.FS(13)).TextColor(p.TextMuted)
				})
				return
			}
			ui.Row(c).Selectable().Padding(10, 14).Gap(9).AlignItems(ui.Center).Wrap().Background(p.Card).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
				uikit.RenderAgentIcon(c, p, rf.AgentID, 26)
				ui.Column(c).Grow(1).MinWidth(180).Gap(1).Children(func() {
					ui.Text(c, rf.Title).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					ui.Text(c, rf.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
				})
				if d := ctrl.ruleDrafts[rf.ID]; d != nil && d.modified() {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_agents_raw_modified"))
				}
				if ctrl.ruleSyncSourceID != rf.ID {
					ctrl.ruleSyncSourceID = rf.ID
					ctrl.ruleSyncTargets = map[string]bool{}
				}
				uikit.RenderCopyIconButton(c, p, "rf-copy-path", i18n.T("t_rules_copy_rule_path"), rf.Path, ctrl.copyToClipboard)
				if uikit.RenderPillButton(c, p, "rf-sync-toggle", uikit.IconSwitch, i18n.T("t_rules_sync_open_btn"), ctrl.ruleSyncOpen) {
					ctrl.ruleSyncOpen = !ctrl.ruleSyncOpen
				}
				if uikit.RenderPrimaryAction(c, p, "rf-save", uikit.IconCheck, i18n.T("t_rules_btn_save")) {
					ctrl.saveSelectedRule(idx, rf)
				}
			})

			if ctrl.ruleSyncOpen {
				ctrl.renderRuleSyncInlinePanel(c, p, rf)
			}

			ctrl.ruleEditor.Font = ui.Font{Family: p.Mono(), Size: p.FS(13), Weight: p.MonoWeight()}
			ui.Column(c).Grow(1).FillWidth().MinHeight(0).Direction(ui.LeftToRight).Children(func() {
				editor.View(c, ctrl.ruleEditor).Grow(1).FillWidth()
			})
		})
	})
}

func (ctrl *Controller) ruleSyncCandidatesFor(src syncmgr.RuleFile) []syncmgr.RuleFile {
	out := make([]syncmgr.RuleFile, 0, len(ctrl.ruleFiles))
	for _, rf := range ctrl.ruleFiles {
		if rf.ID == src.ID || rf.EnvID != src.EnvID {
			continue
		}
		if _, _, isRemote := parseRemoteURI(rf.Path); isRemote {
			continue
		}
		out = append(out, rf)
	}
	return out
}

func (ctrl *Controller) renderRuleSyncInlinePanel(c *ui.Context, p uikit.Palette, src syncmgr.RuleFile) {
	if ctrl.ruleSyncTargets == nil {
		ctrl.ruleSyncTargets = map[string]bool{}
	}
	candidates := ctrl.ruleSyncCandidatesFor(src)
	selectedTargets := make([]syncmgr.RuleFile, 0, len(candidates))
	for _, cand := range candidates {
		if ctrl.ruleSyncTargets[cand.ID] {
			selectedTargets = append(selectedTargets, cand)
		}
	}

	ui.Column(c.Key("rf-sync-panel")).FillWidth().Padding(10, 14).Gap(8).
		Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconSwitch).Size(13.5, 13.5).TextColor(p.Accent).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(180).Gap(1).Children(func() {
				ui.Text(c, i18n.T("t_rules_sync_panel_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
				ui.Text(c, i18n.T("t_rules_sync_panel_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
			})
			if len(candidates) > 0 {
				if uikit.RenderPillButton(c, p, "rf-sync-all", nil, i18n.T("t_rules_sync_select_all"), len(selectedTargets) == len(candidates)) {
					for _, cand := range candidates {
						ctrl.ruleSyncTargets[cand.ID] = true
					}
				}
				if len(selectedTargets) > 0 {
					if uikit.RenderPillButton(c, p, "rf-sync-clear", nil, i18n.T("t_rules_sync_clear"), false) {
						ctrl.ruleSyncTargets = map[string]bool{}
					}
				}
			}
			if uikit.RenderIconButton(c, p, "rf-sync-close", uikit.IconClose, i18n.T("t_common_close"), false) {
				ctrl.ruleSyncOpen = false
			}
		})

		if len(candidates) == 0 {
			ui.Text(c, i18n.T("t_rules_sync_no_targets")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			return
		}

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			for _, cand := range candidates {
				candCopy := cand
				checked := ctrl.ruleSyncTargets[candCopy.ID]
				btn := ui.ButtonBase(c.Key("rf-synctgt-"+candCopy.ID)).MinHeight(28).Padding(3, 9).Radius(7).
					AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(candCopy.Title).Shrink(0)
				if checked {
					btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
				} else if btn.Hovered() {
					btn.Background(p.CardHover).Border(1, p.BorderStrong)
				} else {
					btn.Background(p.Card).Border(1, p.Border)
				}
				btn.Children(func() {
					boxCol := p.Card
					boxBorder := p.BorderStrong
					if checked {
						boxCol = p.Accent
						boxBorder = p.Accent
					}
					ui.Box(c).Size(14, 14).Radius(4).Background(boxCol).Border(1, boxBorder).Center().Shrink(0).Children(func() {
						if checked {
							ui.Icon(c, uikit.IconCheck).Size(9, 9).TextColor(p.AccentText)
						}
					})
					uikit.RenderAgentIcon(c, p, candCopy.AgentID, 15)
					fg := p.TextSecondary
					if checked {
						fg = p.Accent
					}
					ui.Text(c, candCopy.Title).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
					if !candCopy.Exists {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_new"))
					}
				})
				if btn.Clicked() && !ctrl.ruleSyncBusy {
					ctrl.ruleSyncTargets[candCopy.ID] = !checked
				}
			}
		})

		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Text(c, i18n.Tf("t_rules_sync_selected_count", i18n.Args{"count": len(selectedTargets)})).
				FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary)
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "rf-sync-cancel", nil, i18n.T("t_rules_sync_cancel"), false) {
				ctrl.ruleSyncOpen = false
			}
			confirmLbl := i18n.Tf("t_rules_sync_confirm_btn", i18n.Args{"count": len(selectedTargets)})
			if ctrl.ruleSyncBusy {
				confirmLbl = i18n.T("t_rules_sync_busy")
			}
			if len(selectedTargets) > 0 && !ctrl.ruleSyncBusy {
				if uikit.RenderPrimaryAction(c, p, "rf-sync-go", uikit.IconCheck, confirmLbl) {
					ctrl.syncSelectedRuleToTargets(src, selectedTargets)
				}
			} else {
				_ = uikit.RenderPillButton(c, p, "rf-sync-go-dis", uikit.IconCheck, confirmLbl, false)
			}
		})
	})
}

func (ctrl *Controller) syncSelectedRuleToTargets(src syncmgr.RuleFile, targets []syncmgr.RuleFile) {
	if len(targets) == 0 || ctrl.ruleSyncBusy {
		return
	}
	ctrl.rememberCurrentRuleDraft()
	content := src.Content
	if ctrl.ruleBuf != nil {
		content = ctrl.ruleBuf.String()
	}

	if ctrl.isDemo() {
		now := time.Now()
		for _, tgt := range targets {
			before := tgt.Content
			for i := range ctrl.ruleFiles {
				if ctrl.ruleFiles[i].ID == tgt.ID {
					ctrl.ruleFiles[i].Content = content
					ctrl.ruleFiles[i].Exists = true
					ctrl.ruleFiles[i].Size = int64(len(content))
					ctrl.ruleFiles[i].ModTime = now
					if d := ctrl.ruleDrafts[tgt.ID]; d != nil && !d.Saving.Load() {
						d.Editor.Buffer.Reset(content)
						d.BaseText = content
						d.File = ctrl.ruleFiles[i]
						d.checked = false
					}
					break
				}
			}
			diffText, add, del := appcfg.BuildCompactDiff(before, content, 60)
			ctrl.recordChange(appcfg.ChangeRecord{
				Category:     "rule",
				Action:       i18n.T("t_rules_sync_changelog_action"),
				ActionCode:   "rule_sync",
				AgentID:      tgt.AgentID,
				AgentName:    tgt.AgentName,
				EnvID:        tgt.EnvID,
				EnvLabel:     tgt.EnvLabel,
				TargetPath:   tgt.Path,
				Summary:      i18n.Tf("t_rules_sync_changelog_summary", i18n.Args{"from": src.Title, "to": tgt.Title, "added": add, "removed": del}),
				AddedLines:   add,
				RemovedLines: del,
				DiffPreview:  diffText,
				CanRollback:  true,
			})
		}
		ctrl.ruleSyncOpen = false
		ctrl.ruleSyncTargets = map[string]bool{}
		ctrl.toast(
			i18n.T("t_rules_sync_toast_ok_title"),
			i18n.Tf("t_rules_sync_toast_ok_desc", i18n.Args{"count": len(targets)}),
			"success",
		)
		return
	}

	ctrl.ruleSyncBusy = true
	snapDir := ctrl.snapDir()
	dataDir := ctrl.dataDir()
	maxSnaps := ctrl.cfg().EffectiveMaxSnapshots()
	targetsCopy := append([]syncmgr.RuleFile(nil), targets...)
	actionLabel := i18n.T("t_rules_sync_changelog_action")

	go func() {
		beforeMap := make(map[string]string, len(targetsCopy))
		for _, tgt := range targetsCopy {
			if raw, err := os.ReadFile(tgt.Path); err == nil {
				beforeMap[tgt.ID] = string(raw)
			} else {
				beforeMap[tgt.ID] = tgt.Content
			}
		}

		reports := syncmgr.SyncRuleToTargets(content, targetsCopy, snapDir, maxSnaps)
		var records []appcfg.ChangeRecord
		syncedIDs := make(map[string]bool, len(targetsCopy))
		var failMsgs []string

		for i, rep := range reports {
			var tgt syncmgr.RuleFile
			if i < len(targetsCopy) {
				tgt = targetsCopy[i]
			}
			if !rep.Success {
				failMsgs = append(failMsgs, fmt.Sprintf("%s: %s", firstNonEmpty(tgt.Title, filepath.Base(rep.TargetPath)), rep.Error))
				continue
			}
			syncedIDs[tgt.ID] = true
			snapPath := firstNonEmpty(rep.SnapshotPath, appcfg.LatestSnapshotPath(snapDir, rep.AgentID, rep.TargetPath))
			diffText, add, del := appcfg.BuildCompactDiff(beforeMap[tgt.ID], content, 60)
			rec := appcfg.ChangeRecord{
				Category:     "rule",
				Action:       actionLabel,
				ActionCode:   "rule_sync",
				AgentID:      firstNonEmpty(tgt.AgentID, rep.AgentID),
				AgentName:    firstNonEmpty(tgt.AgentName, rep.AgentID),
				EnvID:        firstNonEmpty(tgt.EnvID, rep.EnvID),
				EnvLabel:     tgt.EnvLabel,
				TargetPath:   rep.TargetPath,
				SnapshotPath: snapPath,
				Summary:      i18n.Tf("t_rules_sync_changelog_summary", i18n.Args{"from": src.Title, "to": firstNonEmpty(tgt.Title, filepath.Base(rep.TargetPath)), "added": add, "removed": del}),
				AddedLines:   add,
				RemovedLines: del,
				DiffPreview:  diffText,
				CanRollback:  snapPath != "",
			}
			if persisted, err := appcfg.AppendChangeLog(dataDir, rec); err == nil {
				rec = persisted
			}
			records = append(records, rec)
		}

		ctrl.updateUI(func() {
			ctrl.ruleSyncBusy = false
			now := time.Now()
			for _, rec := range records {
				ctrl.recordChange(rec)
			}
			for i := range ctrl.ruleFiles {
				if syncedIDs[ctrl.ruleFiles[i].ID] {
					ctrl.ruleFiles[i].Content = content
					ctrl.ruleFiles[i].Exists = true
					ctrl.ruleFiles[i].Size = int64(len(content))
					ctrl.ruleFiles[i].ModTime = now
					if d := ctrl.ruleDrafts[ctrl.ruleFiles[i].ID]; d != nil && !d.Saving.Load() {
						d.Editor.Buffer.Reset(content)
						d.BaseText = content
						d.File = ctrl.ruleFiles[i]
						d.checked = false
					}
				}
			}
			if len(records) > 0 && ctrl.host != nil {
				ctrl.host.RefreshAll()
			}
			switch {
			case len(failMsgs) == 0:
				ctrl.ruleSyncOpen = false
				ctrl.ruleSyncTargets = map[string]bool{}
				ctrl.toast(
					i18n.T("t_rules_sync_toast_ok_title"),
					i18n.Tf("t_rules_sync_toast_ok_desc", i18n.Args{"count": len(records)}),
					"success",
				)
			case len(records) > 0:
				ctrl.toast(
					i18n.T("t_rules_sync_toast_partial_title"),
					i18n.Tf("t_rules_sync_toast_partial_desc", i18n.Args{
						"ok":     len(records),
						"failed": len(failMsgs),
						"err":    strings.Join(failMsgs, "; "),
					}),
					"warning",
				)
			default:
				ctrl.toast(
					i18n.T("t_rules_sync_toast_fail_title"),
					strings.Join(failMsgs, "; "),
					"error",
				)
			}
		})
	}()
}

func (ctrl *Controller) saveSelectedRule(_ int, rf syncmgr.RuleFile) {
	ctrl.rememberCurrentRuleDraft()
	ctrl.saveRuleDraft(ctrl.ruleDraftForFile(rf), nil)
}

func (ctrl *Controller) renderSkillsBrowserSplit(c *ui.Context, p uikit.Palette) {
	q := ""
	if ctrl.host != nil && ctrl.host.ActiveModule() == host.ModuleRules {
		q = strings.ToLower(strings.TrimSpace(ctrl.host.Query()))
	}
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Width(310).Shrink(0).FillHeight().Background(p.Rail).
			BorderEndWidth(1).BorderColor(p.Divider).Children(func() {
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(10, 8).Gap(6).Children(func() {
					for _, sk := range ctrl.skills {
						if !matchesEnvFilter(sk.EnvID, ctrl.rulesEnvFilter) {
							continue
						}
						if q != "" && !strings.Contains(strings.ToLower(sk.Name+" "+sk.Description+" "+sk.AgentName+" "+sk.EnvLabel), q) {
							continue
						}
						skCopy := sk
						sel := ctrl.selectedSkillID == sk.ID
						btn := ui.ButtonBase(c.Key("sk-"+sk.ID)).FillWidth().Padding(9, 10).Radius(8).
							Cursor(ui.CursorPointer).Label(sk.Name)
						if sel {
							btn.Background(p.CardSelected).Border(1, p.BorderAccent)
						} else if btn.Hovered() {
							btn.Background(p.CardHover).Border(1, p.BorderStrong)
						} else {
							btn.Background(p.Card).Border(1, p.Border)
						}
						btn.Children(func() {
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
									uikit.RenderAgentIcon(c, p, skCopy.AgentID, 20)
									ui.Text(c, skCopy.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
									if skCopy.ReadOnly {
										uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_readonly"))
									}
								})
								if skCopy.Description != "" {
									ui.Text(c, uikit.TruncateText(skCopy.Description, 60)).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
								}
								if skCopy.EnvLabel != "" {
									ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
										uikit.RenderOSIcon(c, p, ctrl.resolveEnvOSFamily(skCopy.EnvID, skCopy.EnvLabel), 11, p.TextMuted)
										ui.Text(c, skCopy.EnvLabel).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Grow(1).SingleLine()
									})
								}
							})
						})
						if btn.Clicked() {
							ctrl.selectedSkillID = skCopy.ID
						}
					}
				})
			})
		})

		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			var cur *syncmgr.SkillEntry
			for i := range ctrl.skills {
				if ctrl.skills[i].ID == ctrl.selectedSkillID && matchesEnvFilter(ctrl.skills[i].EnvID, ctrl.rulesEnvFilter) {
					cur = &ctrl.skills[i]
					break
				}
			}
			if cur == nil {
				for i := range ctrl.skills {
					if matchesEnvFilter(ctrl.skills[i].EnvID, ctrl.rulesEnvFilter) {
						ctrl.selectedSkillID = ctrl.skills[i].ID
						cur = &ctrl.skills[i]
						break
					}
				}
			}
			if cur == nil {
				ui.Column(c).Grow(1).Center().Gap(10).Children(func() {
					ui.Text(c, i18n.T("t_rules_skills_empty")).FontSize(p.FS(13)).TextColor(p.TextMuted)
					if uikit.RenderPrimaryAction(c, p, "skills-empty-new", uikit.IconPlus, i18n.T("t_rules_skill_btn_new")) {
						ctrl.openNewSkillModal()
					}
				})
				return
			}
			sk := *cur
			st := ctrl.ensureMCPSecUI()
			targetEnv := ctrl.skillSelectedTargetEnv(sk.EnvID)
			selectableEnvs := ctrl.localSelectableEnvs()
			isBuiltinSys := strings.Contains(filepath.ToSlash(sk.DirPath), "/.system/") || strings.Contains(sk.ID, ":.system/")
			if ctrl.skillCopyTarget == "" {
				ctrl.skillCopyTarget = "claude"
			}
			ui.Column(c).Selectable().Padding(12, 16).Gap(8).Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					uikit.RenderAgentIcon(c, p, sk.AgentID, 26)
					ui.Text(c, sk.Name).FontSize(p.FS(15)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
					if sk.ReadOnly {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_readonly"))
					}
					uikit.RenderCopyIconButton(c, p, "sk-copy-path", i18n.T("t_rules_copy_skill_path"), sk.DirPath, ctrl.copyToClipboard)
					if uikit.RenderPillButton(c, p, "sk-dir", uikit.IconFolder, i18n.T("t_rules_btn_open_skill_dir"), false) {
						_ = registry.OpenInExplorer(sk.DirPath)
					}
					if !isBuiltinSys {
						if uikit.RenderPillButton(c, p, "sk-del", uikit.IconTrash, i18n.T("t_rules_skill_btn_delete"), false) {
							ctrl.confirmDeleteSkill(sk)
						}
					}
				})
				ui.Text(c, sk.DirPath).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()

				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_rules_skill_target_env")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
					for _, env := range selectableEnvs {
						envCopy := env
						if ctrl.renderSystemFilterChip(c, p, "sk-env-"+envCopy.ID, envCopy.ID, shortEnvChipLabel(envCopy), envCopy.ID == targetEnv.ID) {
							st.SkillTargetEnvID = envCopy.ID
						}
					}
					linkLbl := i18n.T("t_rules_skill_prefer_link")
					if uikit.RenderToggleChip(c, p, "sk-link-mode", linkLbl, st.SkillPreferLink) {
						st.SkillPreferLink = !st.SkillPreferLink
					}
				})

				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_rules_skills_copy_to")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
					for _, target := range []string{"agents", "claude", "codex", "gemini", "antigravity", "kiro", "cursor", "grokbuild"} {
						lbl := shortAgentName(target)
						if target == "agents" {
							lbl = i18n.T("t_rules_skill_ssot_short")
						}
						if uikit.RenderAgentChip(c, p, "skt-"+target, target, lbl, ctrl.skillCopyTarget == target) {
							ctrl.skillCopyTarget = target
						}
					}
					if uikit.RenderPrimaryAction(c, p, "sk-copy", uikit.IconCopy, i18n.T("t_rules_skill_btn_distribute")) {
						ctrl.distributeSkillAsync(sk, ctrl.skillCopyTarget, targetEnv, st.SkillPreferLink)
					}
				})
			})
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(16, 20).Children(func() {
					markdown.View(c, sk.Content, nil)
				})
			})
		})
	})
}

func (ctrl *Controller) renderNewSkillModal(c *ui.Context, p uikit.Palette) {
	st := ctrl.ensureMCPSecUI()
	ui.Overlay(c, func() {
		ui.Box(c.Key("new-skill-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(31).Children(func() {
			if !st.NewSkillOpen {
				return
			}
			back := ui.Box(c.Key("new-skill-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				st.NewSkillOpen = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_rules_skill_new_modal_title")
				panel := ui.Column(c.Key("new-skill-panel")).Width(ctrl.coreModalWidth(c, 540, 48)).MaxHeight(640).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "ns-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							st.NewSkillOpen = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(9).Children(func() {
							if st.NewSkillErr != "" {
								ui.Text(c, st.NewSkillErr).FontSize(p.FS(12)).TextColor(p.Danger)
							}
							ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
								ui.Text(c, i18n.T("t_rules_skill_new_env")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
								for _, env := range ctrl.localSelectableEnvs() {
									eCopy := env
									if ctrl.renderSystemFilterChip(c, p, "ns-env-"+eCopy.ID, eCopy.ID, shortEnvChipLabel(eCopy), st.NewSkillEnvID == eCopy.ID) {
										st.NewSkillEnvID = eCopy.ID
									}
								}
							})
							ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
								ui.Text(c, i18n.T("t_rules_skill_new_target")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
								for _, ag := range []string{"agents", "claude", "codex", "gemini", "antigravity", "kiro", "cursor", "grokbuild"} {
									lbl := shortAgentName(ag)
									if ag == "agents" {
										lbl = i18n.T("t_rules_skill_ssot_short")
									}
									if uikit.RenderAgentChip(c, p, "ns-ag-"+ag, ag, lbl, st.NewSkillAgent == ag) {
										st.NewSkillAgent = ag
									}
								}
							})
							uikit.RenderFieldLabel(c, p, i18n.T("t_rules_skill_new_dir"), i18n.T("t_rules_skill_new_dir_hint"))
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "ns-dir", &st.NewSkillDirName, "code_review_checklist", i18n.T("t_rules_skill_new_dir"), false)
							})
							uikit.RenderFieldLabel(c, p, i18n.T("t_rules_skill_new_name"), "")
							uikit.RenderStyledInput(c, p, "ns-name", &st.NewSkillName, i18n.T("t_rules_skill_new_name_ph"), i18n.T("t_rules_skill_new_name"), false)
							uikit.RenderFieldLabel(c, p, i18n.T("t_rules_skill_new_desc"), "")
							uikit.RenderStyledInput(c, p, "ns-desc", &st.NewSkillDesc, i18n.T("t_rules_skill_new_desc_ph"), i18n.T("t_rules_skill_new_desc"), false)
							uikit.RenderFieldLabel(c, p, i18n.T("t_rules_skill_new_body"), "")
							ui.Box(c).FillWidth().Height(140).Padding(8, 10).Radius(8).
								Background(p.Input).Border(1, p.Border).Clip().Direction(ui.LeftToRight).Children(func() {
								ui.TextAreaBase(c.Key("ns-body"), &st.NewSkillBody).
									Fill().Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(11.5)).
									TextColor(p.Text).Direction(ui.LeftToRight).
									Placeholder(i18n.T("t_rules_skill_new_body_ph")).
									Label(i18n.T("t_rules_skill_new_body"))
							})
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Wrap().Shrink(0).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "ns-cancel", nil, i18n.T("t_modals_action_cancel"), false) {
							st.NewSkillOpen = false
						}
						if uikit.RenderPrimaryAction(c, p, "ns-create", uikit.IconCheck, i18n.T("t_rules_skill_btn_create_confirm")) {
							ctrl.commitNewSkillModal()
						}
					})
				})
			})
		})
	})
}

// --- Tab 2: Project Assets ---

func (ctrl *Controller) renderProjectAssetsTab(c *ui.Context, p uikit.Palette) {
	ctrl.ensureProjectAssetsLoaded(false)
	st := ctrl.ensureMCPSecUI()
	folders := ctrl.folders

	if len(folders) == 0 {
		ui.Column(c).Grow(1).Center().Gap(10).Padding(24).Children(func() {
			ui.Icon(c, uikit.IconFolder).Size(28, 28).TextColor(p.TextMuted)
			ui.Text(c, i18n.T("t_proj_assets_empty_title")).FontSize(p.FS(14)).FontWeight(p.FW(600)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_proj_assets_empty_hint")).FontSize(p.FS(12)).TextColor(p.TextMuted)
			if uikit.RenderPrimaryAction(c, p, "proj-assets-go-ws", uikit.IconCode, i18n.T("t_proj_assets_btn_open_ws")) {
				if ctrl.host != nil {
					ctrl.host.SetSidebarMode("workspace")
				}
			}
		})
		return
	}

	selectedExists := false
	for _, f := range folders {
		if f.Path == st.SelectedProjectDir {
			selectedExists = true
			break
		}
	}
	if !selectedExists {
		st.SelectedProjectDir = folders[0].Path
	}

	q := ""
	if ctrl.host != nil && ctrl.host.ActiveModule() == host.ModuleRules {
		q = strings.ToLower(strings.TrimSpace(ctrl.host.Query()))
	}

	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Width(290).Shrink(0).FillHeight().Background(p.Rail).
			BorderEndWidth(1).BorderColor(p.Divider).Children(func() {
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(10, 8).Gap(6).Children(func() {
					for _, f := range folders {
						fCopy := f
						rep := st.ProjectAssets[fCopy.Path]
						projName := firstNonEmpty(fCopy.Name, filepath.Base(fCopy.Path))
						sel := st.SelectedProjectDir == fCopy.Path
						btn := ui.ButtonBase(c.Key("pa-proj-"+fCopy.ID)).FillWidth().Padding(9, 10).Radius(8).
							Cursor(ui.CursorPointer).Label(projName)
						if sel {
							btn.Background(p.CardSelected).Border(1, p.BorderAccent)
						} else if btn.Hovered() {
							btn.Background(p.CardHover).Border(1, p.BorderStrong)
						} else {
							btn.Background(p.Card).Border(1, p.Border)
						}
						btn.Children(func() {
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Icon(c, uikit.IconFolder).Size(14, 14).TextColor(p.Accent).Shrink(0)
									ui.Text(c, projName).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
								})
								ui.Text(c, fCopy.Path).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
								ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
									uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_proj_assets_badge_rules", i18n.Args{"count": rep.RuleCount}))
									uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_proj_assets_badge_skills", i18n.Args{"count": rep.SkillCount}))
									if rep.HasMCPConfig {
										uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, "MCP")
									}
								})
							})
						})
						if btn.Clicked() {
							st.SelectedProjectDir = fCopy.Path
						}
					}
				})
			})
		})

		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			rep, ok := st.ProjectAssets[st.SelectedProjectDir]
			projName := filepath.Base(st.SelectedProjectDir)
			for _, f := range folders {
				if f.Path == st.SelectedProjectDir {
					projName = firstNonEmpty(f.Name, projName)
					break
				}
			}

			ui.Row(c).Selectable().Padding(12, 16).Gap(8).AlignItems(ui.Center).Wrap().
				Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconFolder).Size(18, 18).TextColor(p.Accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(180).Gap(1).Children(func() {
					ui.Text(c, projName).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					ui.Text(c, st.SelectedProjectDir).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
				})
				uikit.RenderCopyIconButton(c, p, "pa-copy-dir", i18n.T("t_proj_assets_copy_dir"), st.SelectedProjectDir, ctrl.copyToClipboard)
				if uikit.RenderPillButton(c, p, "pa-open-dir", uikit.IconFolder, i18n.T("t_proj_assets_btn_open_dir"), false) {
					_ = registry.OpenInExplorer(st.SelectedProjectDir)
				}
			})

			if st.ProjectAssetsBusy && !ok {
				ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
					uikit.RenderLoadingDots(c, "pa-loading", p.Accent, 4)
					ui.Text(c, i18n.T("t_proj_assets_scanning")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
				})
				return
			}

			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_proj_assets_section_hint")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
					for _, asset := range rep.Assets {
						if q != "" && !strings.Contains(strings.ToLower(asset.Name+" "+asset.RelPath+" "+asset.Description), q) {
							continue
						}
						assetCopy := asset
						card := ui.Row(c.Key("pa-item-"+assetCopy.ID)).Selectable().FillWidth().Padding(10, 12).Gap(10).AlignItems(ui.Center)
						uikit.StyleCard(card, p, false, card.Hovered()).Children(func() {
							uikit.RenderAgentIcon(c, p, assetCopy.AgentID, 24)
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, assetCopy.Name).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
									uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, projectAssetKindLabel(assetCopy.Kind))
									if assetCopy.Exists {
										uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, uikit.FormatBytes(assetCopy.Size))
									} else {
										uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_new"))
									}
								})
								ui.Text(c, assetCopy.RelPath).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
								if assetCopy.Description != "" {
									ui.Text(c, uikit.TruncateText(assetCopy.Description, 90)).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
								}
							})
							if assetCopy.Exists {
								if uikit.RenderPillButton(c, p, "pa-dir-"+assetCopy.ID, uikit.IconFolder, i18n.T("t_proj_assets_btn_reveal"), false) {
									_ = registry.OpenInExplorer(filepath.Dir(assetCopy.AbsPath))
								}
								if uikit.RenderPrimaryAction(c, p, "pa-open-"+assetCopy.ID, uikit.IconCode, i18n.T("t_proj_assets_btn_edit")) {
									ctrl.openProjectAssetInEditor(assetCopy.AbsPath)
								}
							} else {
								if uikit.RenderPrimaryAction(c, p, "pa-create-"+assetCopy.ID, uikit.IconPlus, i18n.T("t_proj_assets_btn_create_tpl")) {
									ctrl.createProjectAssetAsync(st.SelectedProjectDir, assetCopy.RelPath)
								}
							}
						})
					}
				})
			})
		})
	})
}

func projectAssetKindLabel(kind string) string {
	switch kind {
	case "rule":
		return i18n.T("t_proj_assets_kind_rule")
	case "cursor_rule":
		return i18n.T("t_proj_assets_kind_cursor")
	case "mcp":
		return i18n.T("t_proj_assets_kind_mcp")
	case "skill":
		return i18n.T("t_proj_assets_kind_skill")
	default:
		return kind
	}
}

// --- Tab 3 / Shared View: Hooks & Permissions Security Center ---

func (ctrl *Controller) renderHooksSecurityTab(c *ui.Context, p uikit.Palette) {
	ctrl.ensureSecurityConfigLoaded(false)
	st := ctrl.ensureMCPSecUI()
	env := ctrl.secSelectedTargetEnv()
	selectableEnvs := ctrl.localSelectableEnvs()

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(12, 16, 20, 16).Gap(12).Children(func() {
			ui.Column(c).FillWidth().Padding(10, 14).Gap(8).Radius(10).
				Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Icon(c, uikit.IconShield).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_sec_header_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					ui.Text(c, i18n.T("t_sec_header_subtitle")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Grow(1)
					if st.SecLoading {
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_sec_loading"))
					}
				})
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_sec_env_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted)
					for _, e := range selectableEnvs {
						eCopy := e
						if ctrl.renderSystemFilterChip(c, p, "sec-env-"+eCopy.ID, eCopy.ID, shortEnvChipLabel(eCopy), eCopy.ID == env.ID) {
							st.SecEnvID = eCopy.ID
							ctrl.ensureSecurityConfigLoaded(true)
						}
					}
					ui.Text(c, i18n.T("t_sec_scope_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).MarginStart(8)
					if uikit.RenderToggleChip(c, p, "sec-scope-global", i18n.T("t_sec_scope_global"), st.SecScopeProject == "") {
						st.SecScopeProject = ""
						ctrl.ensureSecurityConfigLoaded(true)
					}
					for _, f := range ctrl.folders {
						fCopy := f
						lbl := firstNonEmpty(fCopy.Name, filepath.Base(fCopy.Path))
						if uikit.RenderToggleChip(c, p, "sec-scope-"+fCopy.ID, lbl, st.SecScopeProject == fCopy.Path) {
							st.SecScopeProject = fCopy.Path
							ctrl.ensureSecurityConfigLoaded(true)
						}
					}
				})
				if st.SecLoadErr != "" {
					ui.Row(c).Padding(7, 10).Gap(6).Radius(7).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Danger).Shrink(0)
						ui.Text(c, st.SecLoadErr).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
					})
				}
			})

			ctrl.renderSecurityPresetsSection(c, p, st)
			ctrl.renderClaudePermissionsSection(c, p, st)
			ctrl.renderClaudeHooksSection(c, p, st)
			ctrl.renderCodexSandboxSection(c, p, st)
		})
	})
}

func (ctrl *Controller) renderSecurityPresetsSection(c *ui.Context, p uikit.Palette, st *mcpSecurityUIState) {
	section := ui.Column(c.Key("sec-presets-card")).Selectable().FillWidth().Padding(12, 14).Gap(9)
	uikit.StyleCard(section, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconSparkle).Size(15, 15).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_sec_presets_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_sec_presets_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted).Grow(1)
		})
		ui.Row(c).Gap(8).Wrap().Children(func() {
			for _, preset := range syncmgr.BuiltinSecurityPresets() {
				pr := preset
				title := i18n.T(pr.TitleKey)
				if title == "" || title == pr.TitleKey {
					title = pr.DefaultTitle
				}
				desc := i18n.T(pr.DescKey)
				if desc == "" || desc == pr.DescKey {
					desc = pr.DefaultDesc
				}
				card := ui.Column(c.Key("sec-pr-"+pr.ID)).MinWidth(260).Grow(1).Padding(10, 12).Gap(6).Radius(9).
					Background(p.SurfaceSub).Border(1, p.Border)
				card.Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						uikit.RenderAgentIcon(c, p, pr.Target, 18)
						ui.Text(c, title).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, shortAgentName(pr.Target))
					})
					ui.Text(c, desc).FontSize(p.FS(11)).TextColor(p.TextSecondary)
					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sec-pr-apply-"+pr.ID, uikit.IconBolt, i18n.T("t_sec_preset_btn_apply"), false) && !st.SecSaving {
							ctrl.applySecurityPreset(pr)
						}
					})
				})
			}
		})
	})
}

func (ctrl *Controller) renderClaudePermissionsSection(c *ui.Context, p uikit.Palette, st *mcpSecurityUIState) {
	section := ui.Column(c.Key("sec-claude-perm-card")).Selectable().FillWidth().Padding(12, 14).Gap(10)
	uikit.StyleCard(section, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			uikit.RenderAgentIcon(c, p, "claude", 22)
			ui.Column(c).Grow(1).MinWidth(180).Gap(1).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_sec_perm_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					if st.ClaudeDirty {
						uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_sec_badge_unsaved"))
					}
					if !st.ClaudeSec.Exists {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_new"))
					}
				})
				ui.Text(c, st.ClaudeSec.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			})
			uikit.RenderCopyIconButton(c, p, "sec-cl-copy-path", i18n.T("t_sec_copy_path"), st.ClaudeSec.Path, ctrl.copyToClipboard)
			saveLbl := i18n.T("t_sec_btn_save_claude")
			if st.SecSaving {
				saveLbl = i18n.T("t_sec_saving")
			}
			if uikit.RenderPrimaryAction(c, p, "sec-cl-save-perm", uikit.IconCheck, saveLbl) && !st.SecSaving {
				ctrl.saveClaudeSecurityAsync()
			}
		})

		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			for _, b := range []struct {
				id  string
				key string
			}{
				{"allow", "t_sec_perm_allow"},
				{"ask", "t_sec_perm_ask"},
				{"deny", "t_sec_perm_deny"},
			} {
				if uikit.RenderToggleChip(c, p, "sec-pb-"+b.id, i18n.T(b.key), st.PermBucket == b.id) {
					st.PermBucket = b.id
				}
			}
			ui.Box(c).Grow(1).MinWidth(220).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(c, p, "sec-perm-input", &st.PermRuleInput, "Bash(rm -rf *) / Read / Edit", i18n.T("t_sec_perm_input_aria"), false)
			})
			if uikit.RenderPillButton(c, p, "sec-perm-add", uikit.IconPlus, i18n.T("t_sec_perm_btn_add"), false) {
				if syncmgr.AddClaudePermissionRule(&st.ClaudeSec, st.PermBucket, st.PermRuleInput) {
					st.PermRuleInput = ""
					st.ClaudeDirty = true
				}
			}
		})

		ui.Row(c).Gap(10).Wrap().AlignItems(ui.Start).Children(func() {
			ctrl.renderPermBucketColumn(c, p, st, "allow", i18n.T("t_sec_perm_allow"), st.ClaudeSec.Permissions.Allow, p.SuccessSoft, p.Success)
			ctrl.renderPermBucketColumn(c, p, st, "ask", i18n.T("t_sec_perm_ask"), st.ClaudeSec.Permissions.Ask, p.WarningSoft, p.Warning)
			ctrl.renderPermBucketColumn(c, p, st, "deny", i18n.T("t_sec_perm_deny"), st.ClaudeSec.Permissions.Deny, p.DangerSoft, p.Danger)
		})
	})
}

func (ctrl *Controller) renderPermBucketColumn(c *ui.Context, p uikit.Palette, st *mcpSecurityUIState, bucket, label string, items []string, badgeBg, badgeFg ui.Color) {
	ui.Column(c.Key("sec-col-"+bucket)).Grow(1).MinWidth(240).Padding(9, 10).Gap(6).Radius(9).
		Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			uikit.RenderBadge(c, p, badgeBg, badgeFg, label)
			ui.Text(c, fmt.Sprintf("%d", len(items))).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
		})
		if len(items) == 0 {
			ui.Text(c, i18n.T("t_sec_perm_empty")).FontSize(p.FS(11)).TextColor(p.TextMuted)
			return
		}
		removeIdx := -1
		for idx, rule := range items {
			rCopy := rule
			ui.Row(c.Key(fmt.Sprintf("sec-r-%s-%d", bucket, idx))).FillWidth().Padding(5, 8).Gap(6).Radius(6).
				AlignItems(ui.Center).Background(p.Card).Border(1, p.Border).Children(func() {
				ui.Text(c, rCopy).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
				if uikit.RenderPillButton(c, p, fmt.Sprintf("sec-rdel-%s-%d", bucket, idx), uikit.IconTrash, i18n.T("t_sec_btn_remove"), false) {
					removeIdx = idx
				}
			})
		}
		if removeIdx >= 0 {
			if syncmgr.RemoveClaudePermissionRule(&st.ClaudeSec, bucket, removeIdx) {
				st.ClaudeDirty = true
			}
		}
	})
}

func (ctrl *Controller) renderClaudeHooksSection(c *ui.Context, p uikit.Palette, st *mcpSecurityUIState) {
	if st.HookActiveEvent == "" {
		st.HookActiveEvent = "PreToolUse"
	}
	section := ui.Column(c.Key("sec-claude-hooks-card")).Selectable().FillWidth().Padding(12, 14).Gap(10)
	uikit.StyleCard(section, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconBolt).Size(15, 15).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_sec_hooks_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_sec_hooks_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted).Grow(1)
			if st.ClaudeDirty {
				if uikit.RenderPrimaryAction(c, p, "sec-cl-save-hooks", uikit.IconCheck, i18n.T("t_sec_btn_save_claude")) && !st.SecSaving {
					ctrl.saveClaudeSecurityAsync()
				}
			}
		})

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			for _, ev := range syncmgr.ClaudeHookEvents {
				cnt := 0
				for _, m := range st.ClaudeSec.Hooks[ev] {
					cnt += len(m.Hooks)
				}
				lbl := fmt.Sprintf("%s (%d)", ev, cnt)
				if uikit.RenderToggleChip(c, p, "sec-hev-"+ev, lbl, st.HookActiveEvent == ev) {
					st.HookActiveEvent = ev
				}
			}
		})

		matchers := st.ClaudeSec.Hooks[st.HookActiveEvent]
		if len(matchers) == 0 {
			ui.Text(c, i18n.Tf("t_sec_hooks_empty", i18n.Args{"event": st.HookActiveEvent})).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
		} else {
			delMatcher, delHook := -1, -1
			for mi, m := range matchers {
				mCopy := m
				for hi, h := range mCopy.Hooks {
					hCopy := h
					ui.Row(c.Key(fmt.Sprintf("sec-hk-%s-%d-%d", st.HookActiveEvent, mi, hi))).FillWidth().Padding(8, 10).Gap(8).Radius(8).
						AlignItems(ui.Center).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						matcherLabel := firstNonEmpty(mCopy.Matcher, "*")
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, matcherLabel)
						if hCopy.Timeout > 0 {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%ds", hCopy.Timeout))
						}
						ui.Text(c, hCopy.Command).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
						if uikit.RenderPillButton(c, p, fmt.Sprintf("sec-hk-del-%s-%d-%d", st.HookActiveEvent, mi, hi), uikit.IconTrash, i18n.T("t_sec_btn_remove"), false) {
							delMatcher = mi
							delHook = hi
						}
					})
				}
			}
			if delMatcher >= 0 && delHook >= 0 {
				if syncmgr.RemoveClaudeHookEntry(&st.ClaudeSec, st.HookActiveEvent, delMatcher, delHook) {
					st.ClaudeDirty = true
				}
			}
		}

		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(160).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(c, p, "sec-hk-matcher", &st.HookMatcherInput, i18n.T("t_sec_hooks_matcher_ph"), i18n.T("t_sec_hooks_matcher_aria"), false)
			})
			ui.Box(c).Grow(1).MinWidth(240).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(c, p, "sec-hk-cmd", &st.HookCommandInput, i18n.T("t_sec_hooks_cmd_ph"), i18n.T("t_sec_hooks_cmd_aria"), false)
			})
			ui.Box(c).Width(76).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(c, p, "sec-hk-timeout", &st.HookTimeoutInput, "15", i18n.T("t_sec_hooks_timeout_aria"), false)
			})
			if uikit.RenderPillButton(c, p, "sec-hk-add", uikit.IconPlus, i18n.T("t_sec_hooks_btn_add"), false) {
				if syncmgr.AddClaudeHookEntry(&st.ClaudeSec, st.HookActiveEvent, st.HookMatcherInput, st.HookCommandInput, parsePositiveTimeout(st.HookTimeoutInput)) {
					st.HookCommandInput = ""
					st.ClaudeDirty = true
				}
			}
		})
	})
}

func (ctrl *Controller) renderCodexSandboxSection(c *ui.Context, p uikit.Palette, st *mcpSecurityUIState) {
	section := ui.Column(c.Key("sec-codex-card")).Selectable().FillWidth().Padding(12, 14).Gap(10)
	uikit.StyleCard(section, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			uikit.RenderAgentIcon(c, p, "codex", 22)
			ui.Column(c).Grow(1).MinWidth(180).Gap(1).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_sec_codex_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					if st.CodexDirty {
						uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_sec_badge_unsaved"))
					}
					if st.CodexSec.SandboxMode == "danger-full-access" {
						uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_sec_codex_danger_badge"))
					}
				})
				ui.Text(c, st.CodexSec.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			})
			uikit.RenderCopyIconButton(c, p, "sec-cx-copy-path", i18n.T("t_sec_copy_path"), st.CodexSec.Path, ctrl.copyToClipboard)
			saveLbl := i18n.T("t_sec_btn_save_codex")
			if st.SecSaving {
				saveLbl = i18n.T("t_sec_saving")
			}
			if uikit.RenderPrimaryAction(c, p, "sec-cx-save", uikit.IconCheck, saveLbl) && !st.SecSaving {
				ctrl.saveCodexSecurityAsync()
			}
		})

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_sec_codex_approval_label")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
			for _, opt := range syncmgr.CodexApprovalPolicies {
				lbl := opt
				if lbl == "" {
					lbl = i18n.T("t_sec_codex_opt_default")
				}
				if uikit.RenderToggleChip(c, p, "sec-cx-ap-"+firstNonEmpty(opt, "default"), lbl, st.CodexSec.ApprovalPolicy == opt) {
					if st.CodexSec.ApprovalPolicy != opt {
						st.CodexSec.ApprovalPolicy = opt
						st.CodexDirty = true
					}
				}
			}
		})

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_sec_codex_sandbox_label")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
			for _, opt := range syncmgr.CodexSandboxModes {
				lbl := opt
				if lbl == "" {
					lbl = i18n.T("t_sec_codex_opt_default")
				}
				if uikit.RenderToggleChip(c, p, "sec-cx-sb-"+firstNonEmpty(opt, "default"), lbl, st.CodexSec.SandboxMode == opt) {
					if st.CodexSec.SandboxMode != opt {
						st.CodexSec.SandboxMode = opt
						st.CodexDirty = true
					}
				}
			}
		})

		ui.Text(c, i18n.T("t_sec_codex_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
	})
}
