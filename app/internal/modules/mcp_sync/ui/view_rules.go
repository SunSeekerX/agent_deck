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
	"agent_deck/internal/kit/uistore"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	s "github.com/egoist/mygo/style"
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
	ctrl.rulesRev.Bump()
	ctrl.skillsRev.Bump()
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

func (ctrl *Controller) renderRulesEnvFilterRow(p uikit.Palette) {
	total := ctrl.rulesActiveTabCountInEnv("all")
	ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

		ui.Text(i18n.T("t_agents_sysfilter_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
		ctrl.renderSystemFilterChip(p, "rules-sys-all", "all",
			i18n.Tf("t_agents_sysfilter_all", i18n.Args{"count": total}), ctrl.rulesEnvFilter == "all", func() {
				ctrl.setRulesEnvFilter("all")
			})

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
			ctrl.renderSystemFilterChip(p, "rules-sys-win", winID, winLbl, winActive, func() {
				ctrl.setRulesEnvFilter(winID)
			})
		}

		if len(wslList) == 1 {
			we := wslList[0]
			cnt := ctrl.rulesActiveTabCountInEnv(we.ID)
			lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
			active := ctrl.rulesEnvFilter == we.ID || ctrl.rulesEnvFilter == "wsl"
			ctrl.renderSystemFilterChip(p, "rules-sys-"+we.ID, we.ID, lbl, active, func() {
				ctrl.setRulesEnvFilter(we.ID)
			})
		} else if len(wslList) > 1 {
			wslTotal := ctrl.rulesActiveTabCountInEnv("wsl")
			ctrl.renderSystemFilterChip(p, "rules-sys-wsl-all", "wsl",
				i18n.Tf("t_agents_sysfilter_all_wsl", i18n.Args{"count": wslTotal}), ctrl.rulesEnvFilter == "wsl", func() {
					ctrl.setRulesEnvFilter("wsl")
				})
			for _, we := range wslList {
				weCopy := we
				cnt := ctrl.rulesActiveTabCountInEnv(weCopy.ID)
				if cnt == 0 && ctrl.rulesEnvFilter != weCopy.ID {
					continue
				}
				lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(weCopy), cnt)
				ctrl.renderSystemFilterChip(p, "rules-sys-"+weCopy.ID, weCopy.ID, lbl, ctrl.rulesEnvFilter == weCopy.ID, func() {
					ctrl.setRulesEnvFilter(weCopy.ID)
				})
			}
		}

		if len(sshList) > 0 || ctrl.rulesActiveTabCountInEnv("ssh") > 0 {
			sshCnt := ctrl.rulesActiveTabCountInEnv("ssh")
			sshActive := ctrl.rulesEnvFilter == "ssh" || strings.HasPrefix(strings.ToLower(ctrl.rulesEnvFilter), "ssh:")
			ctrl.renderSystemFilterChip(p, "rules-sys-ssh", "ssh",
				i18n.Tf("t_agents_sysfilter_ssh", i18n.Args{"count": sshCnt}), sshActive, func() {
					ctrl.setRulesEnvFilter("ssh")
				})
		}
	})
}

func (ctrl *Controller) renderRulesModule(p uikit.Palette) {
	type rulesTopKey struct {
		tab         int
		envFilter   string
		ruleCount   int
		skillCount  int
		folderCount int
		envCount    int
		locale      string
		privacyMask bool
	}
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.DynamicOn(func() rulesTopKey {
			ctrl.rulesRev.Track()
			ctrl.skillsRev.Track()
			ctrl.assetsRev.Track()
			return rulesTopKey{
				tab:         ctrl.rulesTab,
				envFilter:   ctrl.rulesEnvFilter,
				ruleCount:   ctrl.ruleCountInEnv(ctrl.rulesEnvFilter),
				skillCount:  ctrl.skillCountInEnv(ctrl.rulesEnvFilter),
				folderCount: len(ctrl.folders),
				envCount:    len(ctrl.environments()),
				locale:      i18n.Active(),
				privacyMask: ctrl.privacyMask(),
			}
		}, func(tk rulesTopKey) {
			ui.Column().Style(s.Padding(10, 16, 8, 16), s.Gap(8), s.Background(p.TopBar), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true)).Children(func() {
					uikit.RenderSegmented(p, uikit.BindInt(&ctrl.rulesTab, func(v int) {
						switch v {
						case 2:
							ctrl.ensureProjectAssetsLoaded(false)
						case 3:
							ctrl.ensureSecurityConfigLoaded(false)
						}
						ctrl.rulesRev.Bump()
					}),
						i18n.Tf("t_rules_tab_rules", i18n.Args{"count": tk.ruleCount}),
						i18n.Tf("t_rules_tab_skills", i18n.Args{"count": tk.skillCount}),
						i18n.Tf("t_rules_tab_project_assets", i18n.Args{"count": tk.folderCount}),
						i18n.T("t_rules_tab_security"),
					).Key("rules-subtab")

					ui.Spacer()
					uikit.RenderPrivacyToggleButton(p, "rules-privacy", tk.privacyMask, true, func() {
						ctrl.togglePrivacyMask()
					})
					if tk.tab == 1 {
						uikit.RenderPrimaryAction(p, "skills-new-top", uikit.IconPlus, i18n.T("t_rules_skill_btn_new"), func() {
							ctrl.openNewSkillModal()
						})
					}
					uikit.RenderPillButton(p, "rules-refresh", uikit.IconRefresh, i18n.T("t_rules_btn_rescan"), false, func() {
						switch ctrl.rulesTab {
						case 2:
							ctrl.ensureProjectAssetsLoaded(true)
							ctrl.assetsRev.Bump()
						case 3:
							ctrl.ensureSecurityConfigLoaded(true)
							ctrl.secRev.Bump()
						default:
							if ctrl.host != nil {
								ctrl.host.RefreshAll()
							}
							ctrl.refreshLocalDiscoveryAsync()
							ctrl.rulesRev.Bump()
						}
					})
				})
				if tk.tab == 0 || tk.tab == 1 {
					ctrl.renderRulesEnvFilterRow(p)
				}
			})
		})

		ui.DynamicOn(func() struct {
			tab    int
			locale string
		} {
			ctrl.rulesRev.Track()
			return struct {
				tab    int
				locale string
			}{ctrl.rulesTab, i18n.Active()}
		}, func(tk struct {
			tab    int
			locale string
		}) {
			switch tk.tab {
			case 0:
				ctrl.renderRulesEditorSplit(p)
			case 1:
				ctrl.renderSkillsBrowserSplit(p)
			case 2:
				ctrl.renderProjectAssetsTab(p)
			case 3:
				ctrl.renderHooksSecurityTab(p)
			default:
				ctrl.renderRulesEditorSplit(p)
			}
		})
	})
}

type ruleHeaderKey struct {
	ruleID      string
	envFilter   string
	editVer     uint64
	syncOpen    bool
	syncBusy    bool
	syncSelCnt  int
	ruleDirty   bool
	secFindings int
	locale      string
	privacyMask bool
}

type ruleEditorMountKey struct {
	ruleID string
	ed     *editor.State
}

func (ctrl *Controller) renderRulesEditorSplit(p uikit.Palette) {
	type ruleListKey struct {
		count       int
		firstID     string
		lastID      string
		envFilter   string
		query       string
		locale      string
		privacyMask bool
	}
	ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
		ui.Column().Style(s.Width(290), s.NoShrink(true), s.Height(s.Fill), s.Background(p.Rail), s.BorderColor(p.Divider), s.BorderWidth(s.Pad(0, 1, 0, 0).Logical())).Children(func() {
			ui.ScrollView().Key("rules-list-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.DynamicOn(func() ruleListKey {
					ctrl.rulesRev.Track()
					uikit.TrackQuery()
					q := ""
					if ctrl.host != nil && ctrl.host.ActiveModule() == host.ModuleRules {
						q = strings.ToLower(strings.TrimSpace(ctrl.host.Query()))
					}
					var firstID, lastID string
					if n := len(ctrl.ruleFiles); n > 0 {
						firstID = ctrl.ruleFiles[0].ID
						lastID = ctrl.ruleFiles[n-1].ID
					}
					return ruleListKey{
						count:       len(ctrl.ruleFiles),
						firstID:     firstID,
						lastID:      lastID,
						envFilter:   ctrl.rulesEnvFilter,
						query:       q,
						locale:      i18n.Active(),
						privacyMask: ctrl.privacyMask(),
					}
				}, func(lk ruleListKey) {
					ui.Column().Style(s.Padding(10, 8), s.Gap(6)).Children(func() {
						for _, rf := range ctrl.ruleFiles {
							if !matchesEnvFilter(rf.EnvID, lk.envFilter) {
								continue
							}
							if lk.query != "" && !strings.Contains(strings.ToLower(rf.Title+" "+rf.Path+" "+rf.AgentName), lk.query) {
								continue
							}
							rfCopy := rf
							rfID := rfCopy.ID
							btn := ui.ButtonBase().Key("rf-"+rfID).Style(
								s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Cursor(s.CursorPointer),
								s.BorderWidth(1),
								s.Background(func() s.Color {
									ctrl.rulesRev.Track()
									if ctrl.selectedRuleID == rfID {
										return p.CardSelected
									}
									return p.Card
								}),
								s.BorderColor(func() s.Color {
									ctrl.rulesRev.Track()
									if ctrl.selectedRuleID == rfID {
										return p.BorderAccent
									}
									return p.Border
								}),
								s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
							).Label(rfCopy.Title)
							btn.Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
										uikit.RenderAgentIcon(p, rfCopy.AgentID, 20)
										ui.Text(rfCopy.Title).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
									})
									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										ui.Text(ctrl.maskEnvLabel(rfCopy.EnvLabel)).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
										if rfCopy.Exists {
											ui.Text(uikit.FormatBytes(rfCopy.Size)).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary))
										} else {
											uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_new"))
										}
									})
								})
							})
							btn.OnClick(uikit.Action(func() {
								ctrl.selectRuleFile(rfCopy)
								ctrl.rulesRev.Bump()
							}))
						}
					})
				})
			})
		})

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(func() ruleHeaderKey {
				ctrl.rulesRev.Track()
				var ver uint64
				if ctrl.ruleEditor != nil {
					ver = ctrl.ruleEditor.Version()
				}
				rf, _, ok := ctrl.findSelectedRule()
				if ok && !matchesEnvFilter(rf.EnvID, ctrl.rulesEnvFilter) {
					ctrl.reconcileRulesSelection()
					rf, _, ok = ctrl.findSelectedRule()
				}
				dirty := false
				secCount := 0
				if ok {
					if d := ctrl.ruleDrafts[rf.ID]; d != nil {
						dirty = d.modified()
					}
					secCount = len(ctrl.cachedRuleSecurityReport(rf).Findings)
				}
				syncSel := 0
				for _, on := range ctrl.ruleSyncTargets {
					if on {
						syncSel++
					}
				}
				return ruleHeaderKey{
					ruleID:      rf.ID,
					envFilter:   ctrl.rulesEnvFilter,
					editVer:     ver,
					syncOpen:    ctrl.ruleSyncOpen,
					syncBusy:    ctrl.ruleSyncBusy,
					syncSelCnt:  syncSel,
					ruleDirty:   dirty,
					secFindings: secCount,
					locale:      i18n.Active(),
					privacyMask: ctrl.privacyMask(),
				}
			}, func(_ ruleHeaderKey) {
				rf, idx, ok := ctrl.findSelectedRule()
				if ok && !matchesEnvFilter(rf.EnvID, ctrl.rulesEnvFilter) {
					ctrl.reconcileRulesSelection()
					rf, idx, ok = ctrl.findSelectedRule()
				}

				if !ok || !matchesEnvFilter(rf.EnvID, ctrl.rulesEnvFilter) || ctrl.ruleEditor == nil {
					ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text(i18n.T("t_rules_editor_empty")).Style(s.FontSize(p.FS(13)), s.TextColor(p.TextMuted))
					})
					return
				}

				ui.Row().Selectable().Style(s.Padding(10, 14), s.Gap(9), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
					uikit.RenderAgentIcon(p, rf.AgentID, 26)
					ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(1)).Children(func() {
						ui.Text(rf.Title).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
						ui.Text(ctrl.maskPath(rf.Path)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
					})
					if d := ctrl.ruleDrafts[rf.ID]; d != nil && d.modified() {
						uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_agents_raw_modified"))
					}
					if ctrl.ruleSyncSourceID != rf.ID {
						ctrl.ruleSyncSourceID = rf.ID
						ctrl.ruleSyncTargets = map[string]bool{}
					}
					uikit.RenderCopyIconButton(p, "rf-copy-path", i18n.T("t_rules_copy_rule_path"), rf.Path, ctrl.copyToClipboard)
					uikit.RenderPillButton(p, "rf-sync-toggle", uikit.IconSwitch, i18n.T("t_rules_sync_open_btn"), ctrl.ruleSyncOpen, func() {
						ctrl.ruleSyncOpen = !ctrl.ruleSyncOpen
						ctrl.rulesRev.Bump()
					})
					uikit.RenderPrimaryAction(p, "rf-save", uikit.IconCheck, i18n.T("t_rules_btn_save"), func() {
						ctrl.saveSelectedRule(idx, rf)
						ctrl.rulesRev.Bump()
					})
				})

				if ctrl.ruleSyncOpen {
					ctrl.renderRuleSyncInlinePanel(p, rf)
				}

				ruleSec := ctrl.cachedRuleSecurityReport(rf)
				ctrl.renderContentSecurityBanner(p, "rf-sec-"+rf.ID, ruleSec, func() {
					ctrl.stripInvisibleInCurrentRule(rf)
				})
			})

			ui.DynamicOn(func() ruleEditorMountKey {
				ctrl.rulesRev.Track()
				rf, _, ok := ctrl.findSelectedRule()
				if ok && !matchesEnvFilter(rf.EnvID, ctrl.rulesEnvFilter) {
					ctrl.reconcileRulesSelection()
					rf, _, ok = ctrl.findSelectedRule()
				}
				if !ok || !matchesEnvFilter(rf.EnvID, ctrl.rulesEnvFilter) || ctrl.ruleEditor == nil {
					return ruleEditorMountKey{}
				}
				return ruleEditorMountKey{ruleID: rf.ID, ed: ctrl.ruleEditor}
			}, func(k ruleEditorMountKey) {
				if k.ed == nil {
					return
				}
				uikit.RenderEditorWithMinimap(k.ed, p, uikit.EditorMinimapOptions{
					Key: "rules-ed-" + k.ruleID,
				})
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

func (ctrl *Controller) renderRuleSyncInlinePanel(p uikit.Palette, src syncmgr.RuleFile) {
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

	ui.Column().Key("rf-sync-panel").Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconSwitch).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(1)).Children(func() {

				ui.Text(i18n.T("t_rules_sync_panel_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))

				ui.Text(i18n.T("t_rules_sync_panel_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
			})
			if len(candidates) > 0 {
				uikit.RenderPillButton(p, "rf-sync-all", nil, i18n.T("t_rules_sync_select_all"), len(selectedTargets) == len(candidates), func() {
					for _, cand := range candidates {
						ctrl.ruleSyncTargets[cand.ID] = true
					}
					ctrl.rulesRev.Bump()
				})

				if len(selectedTargets) > 0 {
					uikit.RenderPillButton(p, "rf-sync-clear", nil, i18n.T("t_rules_sync_clear"), false, func() {
						ctrl.ruleSyncTargets = map[string]bool{}
						ctrl.rulesRev.Bump()
					})
				}
			}
			uikit.RenderIconButton(p, "rf-sync-close", uikit.IconClose, i18n.T("t_common_close"), false, func() {
				ctrl.ruleSyncOpen = false
				ctrl.rulesRev.Bump()
			})

		})

		if len(candidates) == 0 {

			ui.Text(i18n.T("t_rules_sync_no_targets")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
			return
		}

		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {

			for _, cand := range candidates {
				candCopy := cand
				checked := ctrl.ruleSyncTargets[candCopy.ID]
				candStyle := s.Of(
					s.Background(p.Card),
					s.BorderWidth(1),
					s.BorderColor(p.Border),
					s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
				)
				if checked {
					candStyle = s.Of(s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder))
				}
				btn := ui.ButtonBase().Key("rf-synctgt-"+candCopy.ID).Style(s.MinHeight(28), s.Padding(3, 9), s.Radius(7), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer), s.NoShrink(true), candStyle).Label(candCopy.Title)
				btn.Children(func() {
					boxCol := p.Card
					boxBorder := p.BorderStrong
					if checked {
						boxCol = p.Accent
						boxBorder = p.Accent
					}

					ui.Box().Style(uikit.SizeAttr(14, 14), s.Radius(4), s.Background(boxCol), s.BorderWidth(1), s.BorderColor(boxBorder), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						if checked {

							ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(9, 9), s.TextColor(p.AccentText))
						}
					})
					uikit.RenderAgentIcon(p, candCopy.AgentID, 15)
					fg := p.TextSecondary
					if checked {
						fg = p.Accent
					}

					ui.Text(candCopy.Title).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
					if !candCopy.Exists {
						uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_new"))
					}
				})
				btn.OnClick(uikit.Action(func() {
					if !ctrl.ruleSyncBusy {
						ctrl.ruleSyncTargets[candCopy.ID] = !checked
						ctrl.rulesRev.Bump()
					}
				}))
			}
		})

		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

			ui.Text(i18n.Tf("t_rules_sync_selected_count", i18n.Args{"count": len(selectedTargets)})).
				Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary))
			ui.Spacer()
			uikit.RenderPillButton(p, "rf-sync-cancel", nil, i18n.T("t_rules_sync_cancel"), false, func() {
				ctrl.ruleSyncOpen = false
				ctrl.rulesRev.Bump()
			})

			confirmLbl := i18n.Tf("t_rules_sync_confirm_btn", i18n.Args{"count": len(selectedTargets)})
			if ctrl.ruleSyncBusy {
				confirmLbl = i18n.T("t_rules_sync_busy")
			}
			if len(selectedTargets) > 0 && !ctrl.ruleSyncBusy {
				uikit.RenderPrimaryAction(p, "rf-sync-go", uikit.IconCheck, confirmLbl, func() {
					ruleText := src.Content
					if ctrl.ruleBuf != nil {
						ruleText = ctrl.ruleBuf.String()
					}
					ruleSec := syncmgr.ScanRuleContent(src.Title, ruleText)
					if ruleSec.HasFindings() {
						detail := ruleSec.Findings[0].Detail
						targetsCopy := append([]syncmgr.RuleFile(nil), selectedTargets...)
						srcCopy := src
						ctrl.confirm(host.ConfirmSpec{
							Title: i18n.T("t_rules_sec_sync_confirm_title"),
							Message: i18n.Tf("t_rules_sec_sync_confirm_msg", i18n.Args{
								"name":   srcCopy.Title,
								"count":  len(ruleSec.Findings),
								"detail": detail,
							}),
							ConfirmLabel: i18n.T("t_mcp_sec_sync_confirm_btn"),
							Danger:       true,
							OnConfirm: func() {
								ctrl.syncSelectedRuleToTargets(srcCopy, targetsCopy)
								ctrl.rulesRev.Bump()
							},
						})
					} else {
						ctrl.syncSelectedRuleToTargets(src, selectedTargets)
						ctrl.rulesRev.Bump()
					}
				})

			} else {
				_ = uikit.RenderPillButton(p, "rf-sync-go-dis", uikit.IconCheck, confirmLbl, false)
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

func renderMCPBoundInputSig(p uikit.Palette, key string, val *string, placeholder, a11yLabel string) *ui.Signal[string] {
	sig := uikit.BindString(val)
	box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
	uikit.StyleInputBox(box, p, false)
	box.Children(func() {
		ui.TextInputBase(sig).Placeholder(placeholder).Key(key).Label(a11yLabel).
			Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
	})
	return sig
}

func (ctrl *Controller) resolveSelectedSkill() *syncmgr.SkillEntry {
	for i := range ctrl.skills {
		if ctrl.skills[i].ID == ctrl.selectedSkillID && matchesEnvFilter(ctrl.skills[i].EnvID, ctrl.rulesEnvFilter) {
			return &ctrl.skills[i]
		}
	}
	for i := range ctrl.skills {
		if matchesEnvFilter(ctrl.skills[i].EnvID, ctrl.rulesEnvFilter) {
			ctrl.selectedSkillID = ctrl.skills[i].ID
			return &ctrl.skills[i]
		}
	}
	return nil
}

func (ctrl *Controller) renderSkillsBrowserSplit(p uikit.Palette) {
	type skillListKey struct {
		count     int
		firstID   string
		lastID    string
		envFilter string
		query     string
		locale    string
	}
	type skillHeadKey struct {
		skillID     string
		targetEnv   string
		envCount    int
		preferLink  bool
		copyTarget  string
		targetCount int
		secFindings int
		secScanning bool
		locale      string
		privacyMask bool
	}
	type skillBodyKey struct {
		skillID    string
		contentLen int
		locale     string
	}

	ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
		// 左侧 Skill 列表 ScrollView 固定挂载在 DynamicOn 外，点击切换不滚回顶部
		ui.Column().Style(s.Width(310), s.NoShrink(true), s.Height(s.Fill), s.Background(p.Rail), s.BorderColor(p.Divider), s.BorderWidth(s.Pad(0, 1, 0, 0).Logical())).Children(func() {
			ui.ScrollView().Key("skills-list-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.DynamicOn(func() skillListKey {
					ctrl.skillsRev.Track()
					ctrl.rulesRev.Track()
					uikit.TrackQuery()
					q := ""
					if ctrl.host != nil && ctrl.host.ActiveModule() == host.ModuleRules {
						q = strings.ToLower(strings.TrimSpace(ctrl.host.Query()))
					}
					var firstID, lastID string
					if n := len(ctrl.skills); n > 0 {
						firstID = ctrl.skills[0].ID
						lastID = ctrl.skills[n-1].ID
					}
					return skillListKey{
						count:     len(ctrl.skills),
						firstID:   firstID,
						lastID:    lastID,
						envFilter: ctrl.rulesEnvFilter,
						query:     q,
						locale:    i18n.Active(),
					}
				}, func(lk skillListKey) {
					ui.Column().Style(s.Padding(10, 8), s.Gap(6)).Children(func() {
						for _, sk := range ctrl.skills {
							if !matchesEnvFilter(sk.EnvID, lk.envFilter) {
								continue
							}
							if lk.query != "" && !strings.Contains(strings.ToLower(sk.Name+" "+sk.Description+" "+sk.AgentName+" "+sk.EnvLabel), lk.query) {
								continue
							}
							skCopy := sk
							skID := skCopy.ID
							btn := ui.ButtonBase().Key("sk-"+skID).Style(
								s.Width(s.Fill), s.Padding(9, 10), s.Radius(8), s.Cursor(s.CursorPointer),
								s.BorderWidth(1),
								s.Background(func() s.Color {
									ctrl.skillsRev.Track()
									if ctrl.selectedSkillID == skID {
										return p.CardSelected
									}
									return p.Card
								}),
								s.BorderColor(func() s.Color {
									ctrl.skillsRev.Track()
									if ctrl.selectedSkillID == skID {
										return p.BorderAccent
									}
									return p.Border
								}),
								s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
							).Label(skCopy.Name)
							btn.Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
										uikit.RenderAgentIcon(p, skCopy.AgentID, 20)
										ui.Text(skCopy.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
										if skCopy.ReadOnly {
											uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_readonly"))
										}
									})
									if skCopy.Description != "" {
										ui.Text(uikit.TruncateText(skCopy.Description, 60)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
									}
									if skCopy.EnvLabel != "" {
										ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
											uikit.RenderOSIcon(p, ctrl.resolveEnvOSFamily(skCopy.EnvID, skCopy.EnvLabel), 11, p.TextMuted)
											ui.Text(ctrl.maskEnvLabel(skCopy.EnvLabel)).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
										})
									}
								})
							})
							btn.OnClick(uikit.Action(func() {
								ctrl.selectedSkillID = skID
								ctrl.skillsRev.Bump()
							}))
						}
					})
				})
			})
		})

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			ui.Show(func() bool {
				ctrl.skillsRev.Track()
				ctrl.rulesRev.Track()
				return ctrl.resolveSelectedSkill() == nil
			}, func() {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					ui.Text(i18n.T("t_rules_skills_empty")).Style(s.FontSize(p.FS(13)), s.TextColor(p.TextMuted))
					uikit.RenderPrimaryAction(p, "skills-empty-new", uikit.IconPlus, i18n.T("t_rules_skill_btn_new"), func() {
						ctrl.openNewSkillModal()
					})
				})
			})

			ui.Show(func() bool {
				ctrl.skillsRev.Track()
				ctrl.rulesRev.Track()
				return ctrl.resolveSelectedSkill() != nil
			}, func() {
				ui.DynamicOn(func() skillHeadKey {
					ctrl.skillsRev.Track()
					ctrl.rulesRev.Track()
					cur := ctrl.resolveSelectedSkill()
					if cur == nil {
						return skillHeadKey{locale: i18n.Active()}
					}
					st := ctrl.ensureMCPSecUI()
					rep := ctrl.skillSecurityReportForRender(*cur)
					return skillHeadKey{
						skillID:     cur.ID,
						targetEnv:   ctrl.skillSelectedTargetEnv(cur.EnvID).ID,
						envCount:    len(ctrl.localSelectableEnvs()),
						preferLink:  st.SkillPreferLink,
						copyTarget:  ctrl.skillCopyTarget,
						targetCount: len(ctrl.skillTargetOptions()),
						secFindings: len(rep.Findings),
						secScanning: st.SkillRenderScanning,
						locale:      i18n.Active(),
						privacyMask: ctrl.privacyMask(),
					}
				}, func(_ skillHeadKey) {
					cur := ctrl.resolveSelectedSkill()
					if cur == nil {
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

					ui.Column().Selectable().Style(s.Padding(12, 16), s.Gap(8), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
							uikit.RenderAgentIcon(p, sk.AgentID, 26)
							ui.Text(sk.Name).Style(s.FontSize(p.FS(15)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							if sk.ReadOnly {
								uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_readonly"))
							}
							uikit.RenderCopyIconButton(p, "sk-copy-path", i18n.T("t_rules_copy_skill_path"), sk.DirPath, ctrl.copyToClipboard)
							uikit.RenderPillButton(p, "sk-dir", uikit.IconFolder, i18n.T("t_rules_btn_open_skill_dir"), false, func() {
								_ = registry.OpenInExplorer(sk.DirPath)
								uikit.MarkScopedUpdate()
							})
							if !isBuiltinSys {
								uikit.RenderPillButton(p, "sk-del", uikit.IconTrash, i18n.T("t_rules_skill_btn_delete"), false, func() {
									ctrl.confirmDeleteSkill(sk)
									uikit.MarkScopedUpdate()
								})
							}
						})

						ui.Text(ctrl.maskPath(sk.DirPath)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)

						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
							ui.Text(i18n.T("t_rules_skill_target_env")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
							for _, env := range selectableEnvs {
								envCopy := env
								ctrl.renderSystemFilterChip(p, "sk-env-"+envCopy.ID, envCopy.ID, shortEnvChipLabel(envCopy), envCopy.ID == targetEnv.ID, func() {
									st.SkillTargetEnvID = envCopy.ID
									ctrl.skillsRev.Bump()
								})
							}
							linkLbl := i18n.T("t_rules_skill_prefer_link")
							uikit.RenderToggleChip(p, "sk-link-mode", linkLbl, st.SkillPreferLink, func() {
								st.SkillPreferLink = !st.SkillPreferLink
								ctrl.skillsRev.Bump()
							})
						})

						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
							ui.Text(i18n.T("t_rules_skills_copy_to")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
							for _, target := range ctrl.skillTargetOptions() {
								tgtCopy := target
								lbl := shortAgentName(tgtCopy)
								if tgtCopy == "agents" {
									lbl = i18n.T("t_rules_skill_ssot_short")
								}
								uikit.RenderAgentChip(p, "skt-"+tgtCopy, tgtCopy, lbl, ctrl.skillCopyTarget == tgtCopy, func() {
									ctrl.skillCopyTarget = tgtCopy
									ctrl.skillsRev.Bump()
								})
							}
							uikit.RenderPrimaryAction(p, "sk-copy", uikit.IconCopy, i18n.T("t_rules_skill_btn_distribute"), func() {
								ctrl.guardedDistributeSkill(sk, ctrl.skillCopyTarget, targetEnv, st.SkillPreferLink)
								uikit.MarkScopedUpdate()
							})
						})
					})
					skillSec := ctrl.skillSecurityReportForRender(sk)
					var onStripSkill func()
					if !syncmgr.IsSkillReadOnly(sk) {
						onStripSkill = func() {
							ctrl.stripInvisibleInSkill(sk, skillSec)
							ctrl.skillsRev.Bump()
						}
					}
					ctrl.renderContentSecurityBanner(p, "sk-sec-"+sk.ID, skillSec, onStripSkill)
				})

				// Markdown 预览区 ScrollView 固定挂载在 DynamicOn 外，点击分发目标/软链开关不滚回顶部
				ui.ScrollView().Key("skills-md-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.DynamicOn(func() skillBodyKey {
						ctrl.skillsRev.Track()
						ctrl.rulesRev.Track()
						cur := ctrl.resolveSelectedSkill()
						if cur == nil {
							return skillBodyKey{locale: i18n.Active()}
						}
						return skillBodyKey{
							skillID:    cur.ID,
							contentLen: len(cur.Content),
							locale:     i18n.Active(),
						}
					}, func(_ skillBodyKey) {
						cur := ctrl.resolveSelectedSkill()
						if cur == nil {
							return
						}
						ui.Column().Style(s.Padding(16, 20)).Children(func() {
							markdown.View(cur.Content, ctrl.markdownOptions(p))
						})
					})
				})
			})
		})
	})
}

func (ctrl *Controller) skillTargetOptions() []string {
	base := []string{
		"agents",
		"claude",
		"codex",
		"gemini",
		"antigravity",
		"kiro",
		"cursor",
		"grokbuild",
		"opencode",
	}
	seen := make(map[string]bool, len(base)+12)
	out := make([]string, 0, len(base)+12)
	for _, id := range base {
		seen[id] = true
		out = append(out, id)
	}

	detected := make(map[string]bool, 16)
	for _, sk := range ctrl.skills {
		if norm := syncmgr.NormalizeAgentID(sk.AgentID); norm != "" {
			detected[norm] = true
		}
	}
	for _, rf := range ctrl.ruleFiles {
		if rf.Exists {
			if norm := syncmgr.NormalizeAgentID(rf.AgentID); norm != "" {
				detected[norm] = true
			}
		}
	}
	if port, ok := ctrl.agentRuntime(); ok && port != nil {
		for _, ag := range port.Agents() {
			if ag.Installed {
				if norm := syncmgr.NormalizeAgentID(ag.Spec.ID); norm != "" {
					detected[norm] = true
				}
			}
		}
	}
	if norm := syncmgr.NormalizeAgentID(ctrl.skillCopyTarget); norm != "" {
		detected[norm] = true
	}
	if ctrl.secUI != nil {
		if norm := syncmgr.NormalizeAgentID(ctrl.secUI.NewSkillAgent); norm != "" {
			detected[norm] = true
		}
	}

	for _, agID := range syncmgr.SupportedSkillAgents() {
		if seen[agID] || !detected[agID] {
			continue
		}
		seen[agID] = true
		out = append(out, agID)
	}
	return out
}

func (ctrl *Controller) renderNewSkillModal(p uikit.Palette) {
	ui.Show(func() bool {
		ctrl.modalRev.Track()
		return ctrl.ensureMCPSecUI().NewSkillOpen
	}, func() {
		st := ctrl.ensureMCPSecUI()
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("rules_new_skill_modal", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					st.NewSkillOpen = false
					ctrl.modalRev.Bump()
				}),
			})
			back := ui.Box().Key("new-skill-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(31)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 31)
			ui.Column().Key("new-skill-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(32), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_rules_skill_new_modal_title")

				panel := ui.Column().Key("new-skill-panel").Selectable().Style(s.Width(ctrl.coreModalWidth(540, 48)), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 640, 16)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "ns-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								st.NewSkillOpen = false
								ctrl.modalRev.Bump()
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.ScrollView().Key("new-skill-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Padding(14, 16), s.Gap(9)).Children(func() {
								ui.Show(func() bool {
									ctrl.modalRev.Track()
									return st.NewSkillErr != ""
								}, func() {
									ui.Text(func() string {
										ctrl.modalRev.Track()
										return st.NewSkillErr
									}).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
								})

								ui.DynamicOn(func() struct {
									envID       string
									agent       string
									envCount    int
									targetCount int
									locale      string
								} {
									ctrl.modalRev.Track()
									ctrl.skillsRev.Track()
									return struct {
										envID       string
										agent       string
										envCount    int
										targetCount int
										locale      string
									}{st.NewSkillEnvID, st.NewSkillAgent, len(ctrl.localSelectableEnvs()), len(ctrl.skillTargetOptions()), i18n.Active()}
								}, func(nk struct {
									envID       string
									agent       string
									envCount    int
									targetCount int
									locale      string
								}) {
									ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
										ui.Text(i18n.T("t_rules_skill_new_env")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
										for _, env := range ctrl.localSelectableEnvs() {
											eCopy := env
											ctrl.renderSystemFilterChip(p, "ns-env-"+eCopy.ID, eCopy.ID, shortEnvChipLabel(eCopy), nk.envID == eCopy.ID, func() {
												st.NewSkillEnvID = eCopy.ID
												ctrl.modalRev.Bump()
											})
										}
									})
									ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
										ui.Text(i18n.T("t_rules_skill_new_target")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
										for _, ag := range ctrl.skillTargetOptions() {
											agCopy := ag
											lbl := shortAgentName(agCopy)
											if agCopy == "agents" {
												lbl = i18n.T("t_rules_skill_ssot_short")
											}
											uikit.RenderAgentChip(p, "ns-ag-"+agCopy, agCopy, lbl, nk.agent == agCopy, func() {
												st.NewSkillAgent = agCopy
												ctrl.modalRev.Bump()
											})
										}
									})
								})

								uikit.RenderFieldLabel(p, i18n.T("t_rules_skill_new_dir"), i18n.T("t_rules_skill_new_dir_hint"))
								ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(p, "ns-dir", &st.NewSkillDirName, "code_review_checklist", i18n.T("t_rules_skill_new_dir"), false)
								})
								uikit.RenderFieldLabel(p, i18n.T("t_rules_skill_new_name"), "")
								uikit.RenderStyledInput(p, "ns-name", &st.NewSkillName, i18n.T("t_rules_skill_new_name_ph"), i18n.T("t_rules_skill_new_name"), false)
								uikit.RenderFieldLabel(p, i18n.T("t_rules_skill_new_desc"), "")
								uikit.RenderStyledInput(p, "ns-desc", &st.NewSkillDesc, i18n.T("t_rules_skill_new_desc_ph"), i18n.T("t_rules_skill_new_desc"), false)
								uikit.RenderFieldLabel(p, i18n.T("t_rules_skill_new_body"), "")

								ui.Box().Style(s.Width(s.Fill), s.Height(140), s.Padding(8, 10), s.Radius(8), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Direction(ui.LeftToRight).Children(func() {
									ui.TextAreaBase(uikit.BindString(&st.NewSkillBody)).
										Placeholder(i18n.T("t_rules_skill_new_body_ph")).Key("ns-body").
										Style(s.Width(s.Fill), s.Height(s.Fill), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).Direction(ui.LeftToRight).
										Label(i18n.T("t_rules_skill_new_body"))
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "ns-cancel", nil, i18n.T("t_modals_action_cancel"), false, func() {
								st.NewSkillOpen = false
								ctrl.modalRev.Bump()
							})
							uikit.RenderPrimaryAction(p, "ns-create", uikit.IconCheck, i18n.T("t_rules_skill_btn_create_confirm"), func() {
								ctrl.commitNewSkillModal()
							})
						})
					})
				})
		})
	})
}

// --- Tab 2: Project Assets ---

func (ctrl *Controller) ensureSelectedProjectDir(st *mcpSecurityUIState) {
	if len(ctrl.folders) == 0 {
		return
	}
	for _, f := range ctrl.folders {
		if f.Path == st.SelectedProjectDir {
			return
		}
	}
	st.SelectedProjectDir = ctrl.folders[0].Path
}

func (ctrl *Controller) renderProjectAssetsTab(p uikit.Palette) {
	ctrl.ensureProjectAssetsLoaded(false)
	st := ctrl.ensureMCPSecUI()

	ui.Show(func() bool {
		ctrl.assetsRev.Track()
		return len(ctrl.folders) == 0
	}, func() {
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(24)).Children(func() {
			ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
			ui.Text(i18n.T("t_proj_assets_empty_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
			ui.Text(i18n.T("t_proj_assets_empty_hint")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
			uikit.RenderPrimaryAction(p, "proj-assets-go-ws", uikit.IconCode, i18n.T("t_proj_assets_btn_open_ws"), func() {
				if ctrl.host != nil {
					ctrl.host.SetSidebarMode("workspace")
				}
			})
		})
	})

	ui.Show(func() bool {
		ctrl.assetsRev.Track()
		return len(ctrl.folders) > 0
	}, func() {
		type paProjListKey struct {
			folderCount int
			reportCount int
			totalAssets int
			locale      string
			privacyMask bool
		}
		type paAssetsKey struct {
			selectedDir string
			busy        bool
			hasRep      bool
			assetCount  int
			existsCount int
			query       string
			locale      string
			privacyMask bool
		}

		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			// 左侧项目列表 ScrollView 固定挂载在 DynamicOn 外
			ui.Column().Style(s.Width(290), s.NoShrink(true), s.Height(s.Fill), s.Background(p.Rail), s.BorderColor(p.Divider), s.BorderWidth(s.Pad(0, 1, 0, 0).Logical())).Children(func() {
				ui.ScrollView().Key("pa-proj-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.DynamicOn(func() paProjListKey {
						ctrl.assetsRev.Track()
						ctrl.ensureSelectedProjectDir(st)
						tot := 0
						for _, rep := range st.ProjectAssets {
							tot += rep.RuleCount + rep.SkillCount
							if rep.HasMCPConfig {
								tot++
							}
						}
						return paProjListKey{
							folderCount: len(ctrl.folders),
							reportCount: len(st.ProjectAssets),
							totalAssets: tot,
							locale:      i18n.Active(),
							privacyMask: ctrl.privacyMask(),
						}
					}, func(_ paProjListKey) {
						ui.Column().Style(s.Padding(10, 8), s.Gap(6)).Children(func() {
							for _, f := range ctrl.folders {
								fCopy := f
								rep := st.ProjectAssets[fCopy.Path]
								projName := firstNonEmpty(fCopy.Name, filepath.Base(fCopy.Path))
								fPath := fCopy.Path
								btn := ui.ButtonBase().Key("pa-proj-"+fCopy.ID).Style(
									s.Width(s.Fill), s.Padding(9, 10), s.Radius(8), s.Cursor(s.CursorPointer),
									s.BorderWidth(1),
									s.Background(func() s.Color {
										ctrl.assetsRev.Track()
										if st.SelectedProjectDir == fPath {
											return p.CardSelected
										}
										return p.Card
									}),
									s.BorderColor(func() s.Color {
										ctrl.assetsRev.Track()
										if st.SelectedProjectDir == fPath {
											return p.BorderAccent
										}
										return p.Border
									}),
									s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
								).Label(projName)
								btn.Children(func() {
									ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
											ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
											ui.Text(projName).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
										})
										ui.Text(ctrl.maskPath(fCopy.Path)).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
										ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
											uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_proj_assets_badge_rules", i18n.Args{"count": rep.RuleCount}))
											uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_proj_assets_badge_skills", i18n.Args{"count": rep.SkillCount}))
											if rep.HasMCPConfig {
												uikit.RenderBadge(p, p.AccentSoft, p.Accent, "MCP")
											}
										})
									})
								})
								btn.OnClick(uikit.Action(func() {
									st.SelectedProjectDir = fPath
									ctrl.assetsRev.Bump()
								}))
							}
						})
					})
				})
			})

			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				ui.DynamicOn(func() struct {
					dir         string
					locale      string
					privacyMask bool
				} {
					ctrl.assetsRev.Track()
					ctrl.ensureSelectedProjectDir(st)
					return struct {
						dir         string
						locale      string
						privacyMask bool
					}{st.SelectedProjectDir, i18n.Active(), ctrl.privacyMask()}
				}, func(hk struct {
					dir         string
					locale      string
					privacyMask bool
				}) {
					projName := filepath.Base(hk.dir)
					for _, f := range ctrl.folders {
						if f.Path == hk.dir {
							projName = firstNonEmpty(f.Name, projName)
							break
						}
					}
					ui.Row().Selectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(18, 18), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(1)).Children(func() {
							ui.Text(projName).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
							ui.Text(ctrl.maskPath(hk.dir)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
						})
						uikit.RenderCopyIconButton(p, "pa-copy-dir", i18n.T("t_proj_assets_copy_dir"), hk.dir, ctrl.copyToClipboard)
						uikit.RenderPillButton(p, "pa-open-dir", uikit.IconFolder, i18n.T("t_proj_assets_btn_open_dir"), false, func() {
							_ = registry.OpenInExplorer(hk.dir)
							uikit.MarkScopedUpdate()
						})
					})
				})

				ui.Show(func() bool {
					ctrl.assetsRev.Track()
					ctrl.ensureSelectedProjectDir(st)
					_, ok := st.ProjectAssets[st.SelectedProjectDir]
					return st.ProjectAssetsBusy && !ok
				}, func() {
					ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
						uikit.RenderLoadingDots("pa-loading", p.Accent, 4)
						ui.Text(i18n.T("t_proj_assets_scanning")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
					})
				})

				// 右侧资产清单 ScrollView 固定挂载在 DynamicOn 外
				ui.Show(func() bool {
					ctrl.assetsRev.Track()
					ctrl.ensureSelectedProjectDir(st)
					_, ok := st.ProjectAssets[st.SelectedProjectDir]
					return !st.ProjectAssetsBusy || ok
				}, func() {
					ui.ScrollView().Key("pa-assets-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.DynamicOn(func() paAssetsKey {
							ctrl.assetsRev.Track()
							uikit.TrackQuery()
							ctrl.ensureSelectedProjectDir(st)
							q := ""
							if ctrl.host != nil && ctrl.host.ActiveModule() == host.ModuleRules {
								q = strings.ToLower(strings.TrimSpace(ctrl.host.Query()))
							}
							rep, ok := st.ProjectAssets[st.SelectedProjectDir]
							ex := 0
							for _, a := range rep.Assets {
								if a.Exists {
									ex++
								}
							}
							return paAssetsKey{
								selectedDir: st.SelectedProjectDir,
								busy:        st.ProjectAssetsBusy,
								hasRep:      ok,
								assetCount:  len(rep.Assets),
								existsCount: ex,
								query:       q,
								locale:      i18n.Active(),
								privacyMask: ctrl.privacyMask(),
							}
						}, func(ak paAssetsKey) {
							rep := st.ProjectAssets[ak.selectedDir]
							ui.Column().Style(s.Padding(12, 16), s.Gap(8)).Children(func() {
								ui.Text(i18n.T("t_proj_assets_section_hint")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
								for _, asset := range rep.Assets {
									if ak.query != "" && !strings.Contains(strings.ToLower(asset.Name+" "+asset.RelPath+" "+asset.Description), ak.query) {
										continue
									}
									assetCopy := asset
									card := ui.Row().Key("pa-item-"+assetCopy.ID).Selectable().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(10), s.Align(s.Center))
									uikit.StyleCard(card, p, false, false).Style(s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong))).Children(func() {
										uikit.RenderAgentIcon(p, assetCopy.AgentID, 24)
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
											ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
												ui.Text(assetCopy.Name).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
												uikit.RenderBadge(p, p.AccentSoft, p.Accent, projectAssetKindLabel(assetCopy.Kind))
												if assetCopy.Exists {
													uikit.RenderBadge(p, p.SuccessSoft, p.Success, uikit.FormatBytes(assetCopy.Size))
												} else {
													uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_new"))
												}
											})
											ui.Text(assetCopy.RelPath).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
											if assetCopy.Description != "" {
												ui.Text(uikit.TruncateText(assetCopy.Description, 90)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
											}
										})
										if assetCopy.Exists {
											uikit.RenderPillButton(p, "pa-dir-"+assetCopy.ID, uikit.IconFolder, i18n.T("t_proj_assets_btn_reveal"), false, func() {
												_ = registry.OpenInExplorer(filepath.Dir(assetCopy.AbsPath))
												uikit.MarkScopedUpdate()
											})
											uikit.RenderPrimaryAction(p, "pa-open-"+assetCopy.ID, uikit.IconCode, i18n.T("t_proj_assets_btn_edit"), func() {
												ctrl.openProjectAssetInEditor(assetCopy.AbsPath)
											})
										} else {
											uikit.RenderPrimaryAction(p, "pa-create-"+assetCopy.ID, uikit.IconPlus, i18n.T("t_proj_assets_btn_create_tpl"), func() {
												ctrl.createProjectAssetAsync(ak.selectedDir, assetCopy.RelPath)
												ctrl.assetsRev.Bump()
											})
										}
									})
								}
							})
						})
					})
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

func (ctrl *Controller) renderHooksSecurityTab(p uikit.Palette) {
	ctrl.ensureSecurityConfigLoaded(false)
	st := ctrl.ensureMCPSecUI()

	// 外层 ScrollView 固定挂载在所有 DynamicOn 外部，增删权限/Hooks/切换沙盒策略绝不滚回顶部
	ui.ScrollView().Key("sec-tab-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Padding(12, 16, 20, 16), s.Gap(12)).Children(func() {
			type secTopKey struct {
				envID       string
				envCount    int
				scopeProj   string
				folderCount int
				loading     bool
				errMsg      string
				locale      string
			}
			ui.DynamicOn(func() secTopKey {
				ctrl.secRev.Track()
				ctrl.assetsRev.Track()
				return secTopKey{
					envID:       ctrl.secSelectedTargetEnv().ID,
					envCount:    len(ctrl.localSelectableEnvs()),
					scopeProj:   st.SecScopeProject,
					folderCount: len(ctrl.folders),
					loading:     st.SecLoading,
					errMsg:      st.SecLoadErr,
					locale:      i18n.Active(),
				}
			}, func(tk secTopKey) {
				selectableEnvs := ctrl.localSelectableEnvs()
				ui.Column().Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Radius(10), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_sec_header_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
						ui.Text(i18n.T("t_sec_header_subtitle")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
						if tk.loading {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_sec_loading"))
						}
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_sec_env_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
						for _, e := range selectableEnvs {
							eCopy := e
							ctrl.renderSystemFilterChip(p, "sec-env-"+eCopy.ID, eCopy.ID, shortEnvChipLabel(eCopy), eCopy.ID == tk.envID, func() {
								st.SecEnvID = eCopy.ID
								ctrl.ensureSecurityConfigLoaded(true)
								ctrl.secRev.Bump()
							})
						}

						ui.Text(i18n.T("t_sec_scope_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.MarginStart(8))
						uikit.RenderToggleChip(p, "sec-scope-global", i18n.T("t_sec_scope_global"), tk.scopeProj == "", func() {
							st.SecScopeProject = ""
							ctrl.ensureSecurityConfigLoaded(true)
							ctrl.secRev.Bump()
						})

						for _, f := range ctrl.folders {
							fCopy := f
							lbl := firstNonEmpty(fCopy.Name, filepath.Base(fCopy.Path))
							uikit.RenderToggleChip(p, "sec-scope-"+fCopy.ID, lbl, tk.scopeProj == fCopy.Path, func() {
								st.SecScopeProject = fCopy.Path
								ctrl.ensureSecurityConfigLoaded(true)
								ctrl.secRev.Bump()
							})
						}
					})

					if tk.errMsg != "" {
						ui.Row().Style(s.Padding(7, 10), s.Gap(6), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Danger), s.NoShrink(true))
							ui.Text(tk.errMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
						})
					}
				})
			})

			ctrl.renderSecurityPresetsSection(p, st)
			ctrl.renderClaudePermissionsSection(p, st)
			ctrl.renderClaudeHooksSection(p, st)
			ctrl.renderCodexSandboxSection(p, st)
		})
	})
}

func (ctrl *Controller) renderSecurityPresetsSection(p uikit.Palette, st *mcpSecurityUIState) {
	section := ui.Column().Key("sec-presets-card").Selectable().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(9))
	uikit.StyleCard(section, p, false, false).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.T("t_sec_presets_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			ui.Text(i18n.T("t_sec_presets_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.Grow(1))
		})
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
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

				card := ui.Column().Key("sec-pr-"+pr.ID).Style(s.MinWidth(260), s.Grow(1), s.Padding(10, 12), s.Gap(6), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border))
				card.Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						uikit.RenderAgentIcon(p, pr.Target, 18)
						ui.Text(title).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, shortAgentName(pr.Target))
					})
					ui.Text(desc).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
					ui.Row().Style(s.Align(s.Center)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "sec-pr-apply-"+pr.ID, uikit.IconBolt, i18n.T("t_sec_preset_btn_apply"), false, func() {
							if !st.SecSaving {
								ctrl.applySecurityPreset(pr)
								ctrl.secRev.Bump()
							}
						})
					})
				})
			}
		})
	})
}

func firstAndLastStr(items []string) (string, string) {
	if len(items) == 0 {
		return "", ""
	}
	return items[0], items[len(items)-1]
}

func (ctrl *Controller) renderClaudePermissionsSection(p uikit.Palette, st *mcpSecurityUIState) {
	type permHeadKey struct {
		dirty  bool
		exists bool
		path   string
		saving bool
		locale string
	}
	type permColsKey struct {
		allowN, askN, denyN       int
		allowA, allowZ            string
		askA, askZ                string
		denyA, denyZ              string
		locale                    string
	}
	section := ui.Column().Key("sec-claude-perm-card").Selectable().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(10))
	uikit.StyleCard(section, p, false, false).Children(func() {
		ui.DynamicOn(func() permHeadKey {
			ctrl.secRev.Track()
			return permHeadKey{
				dirty:  st.ClaudeDirty,
				exists: st.ClaudeSec.Exists,
				path:   st.ClaudeSec.Path,
				saving: st.SecSaving,
				locale: i18n.Active(),
			}
		}, func(hk permHeadKey) {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				uikit.RenderAgentIcon(p, "claude", 22)
				ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(1)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_sec_perm_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
						if hk.dirty {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sec_badge_unsaved"))
						}
						if !hk.exists {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_rules_badge_new"))
						}
					})
					ui.Text(hk.path).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
				})
				uikit.RenderCopyIconButton(p, "sec-cl-copy-path", i18n.T("t_sec_copy_path"), hk.path, ctrl.copyToClipboard)
				saveLbl := i18n.T("t_sec_btn_save_claude")
				if hk.saving {
					saveLbl = i18n.T("t_sec_saving")
				}
				uikit.RenderPrimaryAction(p, "sec-cl-save-perm", uikit.IconCheck, saveLbl, func() {
					if !st.SecSaving {
						ctrl.saveClaudeSecurityAsync()
						ctrl.secRev.Bump()
					}
				})
			})
		})

		// 输入框固定挂载在 DynamicOn 外
		var permInpSig *ui.Signal[string]
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			ui.DynamicOn(func() struct {
				bucket string
				locale string
			} {
				ctrl.secRev.Track()
				return struct {
					bucket string
					locale string
				}{st.PermBucket, i18n.Active()}
			}, func(bk struct {
				bucket string
				locale string
			}) {
				for _, b := range []struct {
					id  string
					key string
				}{
					{"allow", "t_sec_perm_allow"},
					{"ask", "t_sec_perm_ask"},
					{"deny", "t_sec_perm_deny"},
				} {
					bID := b.id
					uikit.RenderToggleChip(p, "sec-pb-"+bID, i18n.T(b.key), bk.bucket == bID, func() {
						st.PermBucket = bID
						ctrl.secRev.Bump()
					})
				}
			})
			ui.Box().Style(s.Grow(1), s.MinWidth(220)).Direction(ui.LeftToRight).Children(func() {
				permInpSig = renderMCPBoundInputSig(p, "sec-perm-input", &st.PermRuleInput, "Bash(rm -rf *) / Read / Edit", i18n.T("t_sec_perm_input_aria"))
			})
			uikit.RenderPillButton(p, "sec-perm-add", uikit.IconPlus, i18n.T("t_sec_perm_btn_add"), false, func() {
				if syncmgr.AddClaudePermissionRule(&st.ClaudeSec, st.PermBucket, st.PermRuleInput) {
					st.PermRuleInput = ""
					if permInpSig != nil {
						permInpSig.Set("")
					}
					st.ClaudeDirty = true
					ctrl.secRev.Bump()
				}
			})
		})

		ui.DynamicOn(func() permColsKey {
			ctrl.secRev.Track()
			aA, aZ := firstAndLastStr(st.ClaudeSec.Permissions.Allow)
			kA, kZ := firstAndLastStr(st.ClaudeSec.Permissions.Ask)
			dA, dZ := firstAndLastStr(st.ClaudeSec.Permissions.Deny)
			return permColsKey{
				allowN: len(st.ClaudeSec.Permissions.Allow),
				askN:   len(st.ClaudeSec.Permissions.Ask),
				denyN:  len(st.ClaudeSec.Permissions.Deny),
				allowA: aA, allowZ: aZ,
				askA: kA, askZ: kZ,
				denyA: dA, denyZ: dZ,
				locale: i18n.Active(),
			}
		}, func(_ permColsKey) {
			ui.Row().Style(s.Gap(10), s.Wrap(true), s.Align(s.Start)).Children(func() {
				ctrl.renderPermBucketColumn(p, st, "allow", i18n.T("t_sec_perm_allow"), st.ClaudeSec.Permissions.Allow, p.SuccessSoft, p.Success)
				ctrl.renderPermBucketColumn(p, st, "ask", i18n.T("t_sec_perm_ask"), st.ClaudeSec.Permissions.Ask, p.WarningSoft, p.Warning)
				ctrl.renderPermBucketColumn(p, st, "deny", i18n.T("t_sec_perm_deny"), st.ClaudeSec.Permissions.Deny, p.DangerSoft, p.Danger)
			})
		})
	})
}

func (ctrl *Controller) renderPermBucketColumn(p uikit.Palette, st *mcpSecurityUIState, bucket, label string, items []string, badgeBg, badgeFg s.Color) {
	ui.Column().Key("sec-col-"+bucket).Style(s.Grow(1), s.MinWidth(240), s.Padding(9, 10), s.Gap(6), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			uikit.RenderBadge(p, badgeBg, badgeFg, label)
			ui.Textf("%d", len(items)).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))
		})
		if len(items) == 0 {
			ui.Text(i18n.T("t_sec_perm_empty")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
			return
		}
		for idx, rule := range items {
			idxCopy := idx
			rCopy := rule
			ui.Row().Key(fmt.Sprintf("sec-r-%s-%d", bucket, idx)).Style(s.Width(s.Fill), s.Padding(5, 8), s.Gap(6), s.Radius(6), s.Align(s.Center), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				ui.Text(rCopy).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
				uikit.RenderPillButton(p, fmt.Sprintf("sec-rdel-%s-%d", bucket, idx), uikit.IconTrash, i18n.T("t_sec_btn_remove"), false, func() {
					if syncmgr.RemoveClaudePermissionRule(&st.ClaudeSec, bucket, idxCopy) {
						st.ClaudeDirty = true
						ctrl.secRev.Bump()
					}
				})
			})
		}
	})
}

func (ctrl *Controller) renderClaudeHooksSection(p uikit.Palette, st *mcpSecurityUIState) {
	if st.HookActiveEvent == "" {
		st.HookActiveEvent = "PreToolUse"
	}
	type hooksKey struct {
		activeEv   string
		dirty      bool
		saving     bool
		totalHooks int
		activeCnt  int
		firstCmd   string
		locale     string
	}
	section := ui.Column().Key("sec-claude-hooks-card").Selectable().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(10))
	uikit.StyleCard(section, p, false, false).Children(func() {
		ui.DynamicOn(func() hooksKey {
			ctrl.secRev.Track()
			ev := st.HookActiveEvent
			if ev == "" {
				ev = "PreToolUse"
			}
			total := 0
			for _, mList := range st.ClaudeSec.Hooks {
				for _, m := range mList {
					total += len(m.Hooks)
				}
			}
			activeCnt := 0
			firstCmd := ""
			for _, m := range st.ClaudeSec.Hooks[ev] {
				activeCnt += len(m.Hooks)
				if firstCmd == "" && len(m.Hooks) > 0 {
					firstCmd = m.Hooks[0].Command
				}
			}
			return hooksKey{
				activeEv:   ev,
				dirty:      st.ClaudeDirty,
				saving:     st.SecSaving,
				totalHooks: total,
				activeCnt:  activeCnt,
				firstCmd:   firstCmd,
				locale:     i18n.Active(),
			}
		}, func(hk hooksKey) {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(i18n.T("t_sec_hooks_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				ui.Text(i18n.T("t_sec_hooks_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.Grow(1))
				if hk.dirty {
					uikit.RenderPrimaryAction(p, "sec-cl-save-hooks", uikit.IconCheck, i18n.T("t_sec_btn_save_claude"), func() {
						if !st.SecSaving {
							ctrl.saveClaudeSecurityAsync()
							ctrl.secRev.Bump()
						}
					})
				}
			})

			ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
				for _, ev := range syncmgr.ClaudeHookEvents {
					evCopy := ev
					cnt := 0
					for _, m := range st.ClaudeSec.Hooks[evCopy] {
						cnt += len(m.Hooks)
					}
					lbl := fmt.Sprintf("%s (%d)", evCopy, cnt)
					uikit.RenderToggleChip(p, "sec-hev-"+evCopy, lbl, hk.activeEv == evCopy, func() {
						st.HookActiveEvent = evCopy
						ctrl.secRev.Bump()
					})
				}
			})

			matchers := st.ClaudeSec.Hooks[hk.activeEv]
			if len(matchers) == 0 {
				ui.Text(i18n.Tf("t_sec_hooks_empty", i18n.Args{"event": hk.activeEv})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
			} else {
				activeEv := hk.activeEv
				for mi, m := range matchers {
					miCopy := mi
					mCopy := m
					for hi, h := range mCopy.Hooks {
						hiCopy := hi
						hCopy := h
						ui.Row().Key(fmt.Sprintf("sec-hk-%s-%d-%d", activeEv, mi, hi)).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							matcherLabel := firstNonEmpty(mCopy.Matcher, "*")
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, matcherLabel)
							if hCopy.Timeout > 0 {
								uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%ds", hCopy.Timeout))
							}
							ui.Text(hCopy.Command).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
							uikit.RenderPillButton(p, fmt.Sprintf("sec-hk-del-%s-%d-%d", activeEv, mi, hi), uikit.IconTrash, i18n.T("t_sec_btn_remove"), false, func() {
								if syncmgr.RemoveClaudeHookEntry(&st.ClaudeSec, activeEv, miCopy, hiCopy) {
									st.ClaudeDirty = true
									ctrl.secRev.Bump()
								}
							})
						})
					}
				}
			}
		})

		// Hook 输入行固定挂载在 DynamicOn 外
		var hkCmdSig *ui.Signal[string]
		ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(160)).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(p, "sec-hk-matcher", &st.HookMatcherInput, i18n.T("t_sec_hooks_matcher_ph"), i18n.T("t_sec_hooks_matcher_aria"), false)
			})
			ui.Box().Style(s.Grow(1), s.MinWidth(240)).Direction(ui.LeftToRight).Children(func() {
				hkCmdSig = renderMCPBoundInputSig(p, "sec-hk-cmd", &st.HookCommandInput, i18n.T("t_sec_hooks_cmd_ph"), i18n.T("t_sec_hooks_cmd_aria"))
			})
			ui.Box().Style(s.Width(76)).Direction(ui.LeftToRight).Children(func() {
				uikit.RenderStyledInput(p, "sec-hk-timeout", &st.HookTimeoutInput, "15", i18n.T("t_sec_hooks_timeout_aria"), false)
			})
			uikit.RenderPillButton(p, "sec-hk-add", uikit.IconPlus, i18n.T("t_sec_hooks_btn_add"), false, func() {
				if syncmgr.AddClaudeHookEntry(&st.ClaudeSec, st.HookActiveEvent, st.HookMatcherInput, st.HookCommandInput, parsePositiveTimeout(st.HookTimeoutInput)) {
					st.HookCommandInput = ""
					if hkCmdSig != nil {
						hkCmdSig.Set("")
					}
					st.ClaudeDirty = true
					ctrl.secRev.Bump()
				}
			})
		})
	})
}

func (ctrl *Controller) renderCodexSandboxSection(p uikit.Palette, st *mcpSecurityUIState) {
	type codexKey struct {
		dirty      bool
		saving     bool
		path       string
		approval   string
		sandbox    string
		winSandbox string
		locale     string
	}
	ui.DynamicOn(func() codexKey {
		ctrl.secRev.Track()
		return codexKey{
			dirty:      st.CodexDirty,
			saving:     st.SecSaving,
			path:       st.CodexSec.Path,
			approval:   st.CodexSec.ApprovalPolicy,
			sandbox:    st.CodexSec.SandboxMode,
			winSandbox: st.CodexSec.WindowsSandbox,
			locale:     i18n.Active(),
		}
	}, func(ck codexKey) {
		section := ui.Column().Key("sec-codex-card").Selectable().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(10))
		uikit.StyleCard(section, p, false, false).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				uikit.RenderAgentIcon(p, "codex", 22)
				ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(1)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_sec_codex_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
						if ck.dirty {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sec_badge_unsaved"))
						}
						if ck.sandbox == "danger-full-access" {
							uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_sec_codex_danger_badge"))
						}
						if ck.winSandbox == "elevated" {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sec_codex_win_elevated_badge"))
						}
					})
					ui.Text(ck.path).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
				})
				uikit.RenderCopyIconButton(p, "sec-cx-copy-path", i18n.T("t_sec_copy_path"), ck.path, ctrl.copyToClipboard)
				saveLbl := i18n.T("t_sec_btn_save_codex")
				if ck.saving {
					saveLbl = i18n.T("t_sec_saving")
				}
				uikit.RenderPrimaryAction(p, "sec-cx-save", uikit.IconCheck, saveLbl, func() {
					if !st.SecSaving {
						ctrl.saveCodexSecurityAsync()
						ctrl.secRev.Bump()
					}
				})
			})

			ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_sec_codex_approval_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
				for _, opt := range syncmgr.CodexApprovalPolicies {
					optCopy := opt
					lbl := optCopy
					if lbl == "" {
						lbl = i18n.T("t_sec_codex_opt_default")
					}
					uikit.RenderToggleChip(p, "sec-cx-ap-"+firstNonEmpty(optCopy, "default"), lbl, ck.approval == optCopy, func() {
						if st.CodexSec.ApprovalPolicy != optCopy {
							st.CodexSec.ApprovalPolicy = optCopy
							st.CodexDirty = true
							ctrl.secRev.Bump()
						}
					})
				}
			})

			ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_sec_codex_sandbox_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
				for _, opt := range syncmgr.CodexSandboxModes {
					optCopy := opt
					lbl := optCopy
					if lbl == "" {
						lbl = i18n.T("t_sec_codex_opt_default")
					}
					uikit.RenderToggleChip(p, "sec-cx-sb-"+firstNonEmpty(optCopy, "default"), lbl, ck.sandbox == optCopy, func() {
						if st.CodexSec.SandboxMode != optCopy {
							st.CodexSec.SandboxMode = optCopy
							st.CodexDirty = true
							ctrl.secRev.Bump()
						}
					})
				}
			})

			ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.T("t_sec_codex_win_sandbox_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
				for _, opt := range syncmgr.CodexWindowsSandboxModes {
					optCopy := opt
					lbl := optCopy
					if lbl == "" {
						lbl = i18n.T("t_sec_codex_opt_default")
					}
					uikit.RenderToggleChip(p, "sec-cx-wsb-"+firstNonEmpty(optCopy, "default"), lbl, ck.winSandbox == optCopy, func() {
						if st.CodexSec.WindowsSandbox != optCopy {
							st.CodexSec.WindowsSandbox = optCopy
							st.CodexDirty = true
							ctrl.secRev.Bump()
						}
					})
				}
			})

			ui.Text(i18n.T("t_sec_codex_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
			winHintColor := p.TextMuted
			if ck.winSandbox == "elevated" {
				winHintColor = p.Warning
			}
			ui.Text(i18n.T("t_sec_codex_win_sandbox_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(winHintColor))
		})
	})
}

func (ctrl *Controller) markdownOptions(p uikit.Palette) *markdown.Options {
	return uikit.MarkdownOptions(p, uikit.MarkdownCodeLabels{
		Copy:            i18n.T("t_md_code_copy"),
		Copied:          i18n.T("t_md_code_copied"),
		PasteToTerminal: i18n.T("t_md_code_paste_terminal"),
		RunInTerminal:   i18n.T("t_md_code_run_terminal"),
	}, uikit.MarkdownCodeCallbacks{
		OnPaste: ctrl.pasteMarkdownCodeToTerminal,
		OnRun:   ctrl.runMarkdownCodeInTerminal,
	})
}

func (ctrl *Controller) pasteMarkdownCodeToTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || ctrl.host == nil {
		return
	}
	if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](ctrl.host.Services()); ok && dp != nil {
		if dp.PasteIntoActiveTerminal(clean) {
			return
		}
	}
	if bus := ctrl.host.Events(); bus != nil {
		uistore.Publish(bus, host.TerminalPasteRequestEvent{Text: clean})
	}
}

func (ctrl *Controller) runMarkdownCodeInTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || ctrl.host == nil {
		return
	}
	if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](ctrl.host.Services()); ok && dp != nil {
		if dp.RunInNewTerminal(clean) {
			return
		}
	}
	req := host.TerminalLaunchRequest{
		Title:   uikit.TruncateText(strings.Join(strings.Fields(clean), " "), 36),
		Command: clean,
	}
	if tp, ok := host.LookupService[host.TerminalPort](ctrl.host.Services()); ok && tp != nil {
		if err := tp.Open(req); err == nil {
			return
		}
	}
	if tp := ctrl.host.Terminal(); tp != nil {
		_ = tp.Open(req)
	}
}
