package ui

import (
	"fmt"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/secguard"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (ctrl *Controller) renderMCPModule(p uikit.Palette) {
	mcpTabSig := uikit.BindInt(&ctrl.mcpTab, func(v int) {
		if v == 1 {
			ctrl.ensureSecurityConfigLoaded(false)
		}
		ctrl.mcpRev.Bump()
		ctrl.secRev.Bump()
	})
	ui.Watch(func() uint64 {
		ctrl.mcpRev.Track()
		return ctrl.mcpRev.Peek() ^ uikit.UIRev().Peek()
	}, func(_, _ uint64) {
		if mcpTabSig.Peek() != ctrl.mcpTab {
			mcpTabSig.Set(ctrl.mcpTab)
		}
	})

	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		// Sub-tab switcher: MCP Servers | Hooks & Permissions Security
		ui.Row().Style(s.Padding(10, 16, 8, 16), s.Gap(10), s.Align(s.Center), s.Wrap(true), s.Background(p.TopBar), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			uikit.RenderSegmented(p, mcpTabSig,
				i18n.T("t_mcp_header_title"),
				i18n.T("t_rules_tab_security"),
			).Key("mcp-subtab")

			ui.Spacer()
			ui.DynamicOn(func() bool {
				ctrl.mcpRev.Track()
				return ctrl.privacyMask()
			}, func(pm bool) {
				uikit.RenderPrivacyToggleButton(p, "mcp-privacy", pm, true, func() {
					ctrl.togglePrivacyMask()
				})
			})
			ui.Show(func() bool {
				ctrl.mcpRev.Track()
				return ctrl.mcpTab == 1
			}, func() {
				uikit.RenderPillButton(p, "mcp-sec-refresh", uikit.IconRefresh, i18n.T("t_rules_btn_rescan"), false, func() {
					ctrl.ensureSecurityConfigLoaded(true)
					ctrl.secRev.Bump()
				})
			})
		})

		ui.DynamicOn(func() struct {
			tab    int
			locale string
		} {
			ctrl.mcpRev.Track()
			return struct {
				tab    int
				locale string
			}{ctrl.mcpTab, i18n.Active()}
		}, func(tk struct {
			tab    int
			locale string
		}) {
			if tk.tab == 1 {
				ctrl.renderHooksSecurityTab(p)
				return
			}
			ctrl.renderMCPServersTab(p)
		})
	})
}

type mcpCardsKey struct {
	rev       uint64
	count     int
	disabled  int
	enabledAg int
	auditRes  int
	auditBusy int
	expanded  int
	targetEnv   string
	query       string
	locale      string
	privacyMask bool
}

func (ctrl *Controller) computeMCPCardsKey() mcpCardsKey {
	ctrl.mcpRev.Track()
	uikit.TrackQuery()
	q := ""
	if ctrl.host != nil && ctrl.host.ActiveModule() == host.ModuleMCP {
		q = strings.ToLower(strings.TrimSpace(ctrl.host.Query()))
	}
	st := ctrl.ensureMCPSecUI()
	disabled := 0
	enabledAg := 0
	for _, srv := range ctrl.mcpServers {
		if srv.Disabled {
			disabled++
		}
		for _, on := range srv.EnabledAgents {
			if on {
				enabledAg++
			}
		}
	}
	auditBusy := 0
	for _, b := range st.AuditBusy {
		if b {
			auditBusy++
		}
	}
	expanded := 0
	for _, ex := range st.ExpandedAgents {
		if ex {
			expanded++
		}
	}
	return mcpCardsKey{
		rev:       ctrl.mcpRev.Peek(),
		count:     len(ctrl.mcpServers),
		disabled:  disabled,
		enabledAg: enabledAg,
		auditRes:  len(st.AuditResults),
		auditBusy: auditBusy,
		expanded:  expanded,
		targetEnv:   ctrl.mcpSelectedTargetEnv().ID,
		query:       q,
		locale:      i18n.Active(),
		privacyMask: ctrl.privacyMask(),
	}
}

func (ctrl *Controller) renderMCPServersTab(p uikit.Palette) {
	st := ctrl.ensureMCPSecUI()
	supportedAgents := syncmgr.SupportedMCPAgents()

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(12, 16), s.Gap(10)).Children(func() {
		ui.Row().Selectable().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			uikit.RenderPillButton(p, "mcp-paste-json", uikit.IconCode, i18n.T("t_mcp_btn_paste_json"), false, func() {
				ctrl.OpenPasteMCPModal()
			})

			uikit.RenderPillButton(p, "mcp-templates", uikit.IconSparkle, i18n.T("t_mcp_btn_templates"), false, func() {
				ctrl.OpenTemplateMCPModal()
			})

			ui.DynamicOn(func() struct {
				busy   bool
				locale string
			} {
				ctrl.mcpRev.Track()
				return struct {
					busy   bool
					locale string
				}{st.AuditAllBusy, i18n.Active()}
			}, func(ak struct {
				busy   bool
				locale string
			}) {
				auditLbl := i18n.T("t_mcp_btn_audit_all")
				if ak.busy {
					auditLbl = i18n.T("t_mcp_btn_auditing")
				}
				uikit.RenderPillButton(p, "mcp-audit-all", uikit.IconBolt, auditLbl, ak.busy, func() {
					if !st.AuditAllBusy {
						ctrl.auditAllMCPAsync()
						ctrl.mcpRev.Bump()
					}
				})
			})

			uikit.RenderPillButton(p, "mcp-import", uikit.IconUpload, i18n.T("t_mcp_btn_import"), false, func() {
				ctrl.importMCPAsync()
				uikit.MarkScopedUpdate()
			})

			uikit.RenderPillButton(p, "mcp-sync-all", uikit.IconRefresh, i18n.T("t_mcp_btn_sync_all"), false, func() {
				ctrl.guardedSyncAllMCP()
				uikit.MarkScopedUpdate()
			})

			uikit.RenderPillButton(p, "mcp-sec-quick", uikit.IconShield, i18n.T("t_rules_tab_security"), false, func() {
				ctrl.OpenHooksSecurityModal()
			})

			uikit.RenderPrimaryAction(p, "mcp-add", uikit.IconPlus, i18n.T("t_mcp_btn_add"), func() {
				ctrl.OpenAddMCPModal()
			})
		})

		ui.DynamicOn(func() struct {
			targetEnv string
			envCount  int
			locale    string
		} {
			ctrl.mcpRev.Track()
			return struct {
				targetEnv string
				envCount  int
				locale    string
			}{ctrl.mcpSelectedTargetEnv().ID, len(ctrl.localSelectableEnvs()), i18n.Active()}
		}, func(_ struct {
			targetEnv string
			envCount  int
			locale    string
		}) {
			targetEnv := ctrl.mcpSelectedTargetEnv()
			selectableEnvs := ctrl.localSelectableEnvs()
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.Padding(6, 10), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				ui.Text(i18n.T("t_mcp_target_env_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
				for _, env := range selectableEnvs {
					envCopy := env
					active := envCopy.ID == targetEnv.ID
					ctrl.renderSystemFilterChip(p, "mcp-env-"+envCopy.ID, envCopy.ID, shortEnvChipLabel(envCopy), active, func() {
						st.MCPTargetEnvID = envCopy.ID
						ctrl.mcpRev.Bump()
					})
				}
				ui.Spacer()
				ui.Text(i18n.Tf("t_mcp_supported_count", i18n.Args{"count": len(supportedAgents)})).
					Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.NoShrink(true))
			})
		})

		ui.Show(func() bool {
			ctrl.mcpRev.Track()
			return len(ctrl.mcpServers) == 0
		}, func() {
			ui.DynamicOn(func() struct {
				scanning bool
				locale   string
			} {
				ctrl.mcpRev.Track()
				return struct {
					scanning bool
					locale   string
				}{ctrl.scanning, i18n.Active()}
			}, func(ek struct {
				scanning bool
				locale   string
			}) {
				ui.Column().Selectable().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					if ek.scanning {
						ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(28, 28), s.TextColor(p.Accent))
						ui.Text(i18n.T("t_mcp_empty_scanning")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
						return
					}
					ui.Icon(uikit.IconMCP).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
					ui.Text(i18n.T("t_mcp_empty_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					ui.Text(i18n.T("t_mcp_empty_hint")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
					ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						uikit.RenderPillButton(p, "mcp-empty-paste", uikit.IconCode, i18n.T("t_mcp_btn_paste_json"), false, func() {
							ctrl.OpenPasteMCPModal()
						})
						uikit.RenderPrimaryAction(p, "mcp-empty-tpl", uikit.IconSparkle, i18n.T("t_mcp_btn_templates"), func() {
							ctrl.OpenTemplateMCPModal()
						})
					})
				})
			})
		})

		// 服务器列表 ScrollView 固定挂载在 DynamicOn 外部，点击开关/目标芯片/展开不滚回顶部
		ui.Show(func() bool {
			ctrl.mcpRev.Track()
			return len(ctrl.mcpServers) > 0
		}, func() {
			ui.ScrollView().Key("mcp-servers-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.DynamicOn(ctrl.computeMCPCardsKey, func(k mcpCardsKey) {
					targetEnv := ctrl.mcpSelectedTargetEnv()
					ui.Column().Style(s.Gap(10), s.Padding(0, 2, 12, 0)).Children(func() {
						for idx := range ctrl.mcpServers {
							srv := ctrl.mcpServers[idx]
							if k.query != "" {
								hay := strings.ToLower(srv.Name + " " + srv.Command + " " + srv.URL + " " + strings.Join(srv.Args, " "))
								if !strings.Contains(hay, k.query) {
									continue
								}
							}
							ctrl.renderMCPServerCard(p, idx, supportedAgents, targetEnv)
						}
					})
				})
			})
		})
	})
}

func (ctrl *Controller) renderMCPServerCard(p uikit.Palette, idx int, supportedAgents []string, targetEnv envscan.Environment) {
	if idx < 0 || idx >= len(ctrl.mcpServers) {
		return
	}
	st := ctrl.ensureMCPSecUI()
	srv := &ctrl.mcpServers[idx]
	if srv.EnabledAgents == nil {
		srv.EnabledAgents = map[string]bool{}
	}
	srvKey := firstNonEmpty(srv.ID, srv.Name)
	auditRes, hasAudit := st.AuditResults[srvKey]
	auditing := st.AuditBusy[srvKey]

	mcpCard := ui.Column().Key("mcp-card-"+srvKey).Selectable().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(9))
	uikit.StyleCard(mcpCard, p, false, false).Style(s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong))).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

			ui.Text(srv.Name).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			uikit.RenderBadge(p, p.AccentSoft, p.Accent, strings.ToUpper(firstNonEmpty(srv.Transport, "stdio")))
			if srv.Disabled {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_mcp_badge_disabled"))
			}
			if len(srv.Env) > 0 {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_mcp_card_env_count", i18n.Args{"count": len(srv.Env)}))
			}
			if len(srv.Headers) > 0 {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_mcp_card_hdr_count", i18n.Args{"count": len(srv.Headers)}))
			}
			if (srv.Transport == "" || srv.Transport == "stdio") && secguard.IsUnpinnedPackageCommand(srv.Command, srv.Args) {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_mcp_sec_badge_unpinned"))
			}

			if auditing {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_mcp_btn_auditing"))
			} else if hasAudit {
				if auditRes.Reachable {
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_mcp_audit_badge_ok", i18n.Args{"ms": auditRes.LatencyMs}))
					if auditRes.ToolCount > 0 || auditRes.EstimatedContextTokens > 0 {
						if auditRes.HighContextWarning {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_mcp_audit_badge_high_ctx", i18n.Args{
								"tools":  auditRes.ToolCount,
								"tokens": auditRes.EstimatedContextTokens,
							}))
						} else {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_mcp_audit_badge_tools", i18n.Args{
								"tools":  auditRes.ToolCount,
								"tokens": auditRes.EstimatedContextTokens,
							}))
						}
					}
				} else {
					uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_mcp_audit_badge_fail"))
				}
				if auditRes.RugPullDetected {
					uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_mcp_sec_badge_rug_pull"))
				} else if syncmgr.HasHighMCPAuditSecurityRisks(auditRes) {
					uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_mcp_sec_badge_poisoning", i18n.Args{"count": len(auditRes.SecurityFindings)}))
				}
			}

			ui.Spacer()
			enabled := !srv.Disabled
			srvIdx := idx
			swSig := uikit.BindBool(&enabled)
			ui.Switch(swSig, "").Key("mcp-sw-" + srvKey).Label(i18n.Tf("t_mcp_switch_enable_a11y", i18n.Args{"name": srv.Name})).OnChange(uikit.Action(func() {
				ctrl.guardedToggleMCPEnabled(srvIdx, swSig.Peek())
			}))
			uikit.RenderPillButton(p, "mcp-aud-"+srvKey, uikit.IconBolt, i18n.T("t_mcp_btn_audit_single"), auditing, func() {
				if !auditing {
					ctrl.auditSingleMCPAsync(*srv)
				}
			})

			uikit.RenderPillButton(p, "mcp-ed-"+srvKey, uikit.IconEdit, i18n.T("t_mcp_btn_edit"), false, func() {
				ctrl.openMCPEditor(idx)
			})

			uikit.RenderPillButton(p, "mcp-del-"+srvKey, uikit.IconTrash, i18n.T("t_mcp_btn_delete"), false, func() {
				ctrl.confirmDeleteMCPServer(idx)
			})

		})

		targetSummary := srv.URL
		displaySummary := ctrl.maskEndpoint(srv.URL)
		if srv.Transport == "" || srv.Transport == "stdio" {
			targetSummary = strings.TrimSpace(srv.Command + " " + strings.Join(srv.Args, " "))
			displaySummary = ctrl.maskConfigText(ctrl.maskPath(targetSummary))
		}
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

			ui.Text(displaySummary).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
			uikit.RenderCopyIconButton(p, "mcp-cmd-"+srvKey, i18n.T("t_mcp_copy_target_label"), targetSummary, ctrl.copyToClipboard)
		})

		if hasAudit && syncmgr.HasHighMCPAuditSecurityRisks(auditRes) {

			ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Radius(7), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger)).Children(func() {

				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))

				ui.Text(uikit.TruncateText(formatMCPAuditRiskSummary(auditRes), 200)).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger), s.Grow(1))
				if auditRes.RugPullDetected {
					uikit.RenderPillButton(p, "mcp-accept-fp-"+srvKey, uikit.IconCheck, i18n.T("t_mcp_sec_btn_accept_fp"), false, func() {
						ctrl.acceptMCPFingerprint(srvKey)
					})

				}
			})
		}

		if hasAudit && !auditRes.Reachable && auditRes.Error != "" {

			ui.Text(uikit.TruncateText(ctrl.maskFreeText(auditRes.Error), 180)).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
		} else if hasAudit && auditRes.HighContextWarning {

			ui.Text(i18n.Tf("t_mcp_audit_high_ctx_hint", i18n.Args{"tokens": auditRes.EstimatedContextTokens})).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning))
		}

		expanded := st.ExpandedAgents[srvKey]
		visibleAgents := make([]string, 0, len(supportedAgents))
		hiddenCount := 0
		for i, agID := range supportedAgents {
			if expanded || i < 9 || srv.EnabledAgents[agID] {
				visibleAgents = append(visibleAgents, agID)
			} else {
				hiddenCount++
			}
		}

		ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {

			ui.Text(i18n.Tf("t_mcp_card_sync_targets_env", i18n.Args{"env": shortEnvChipLabel(targetEnv)})).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
			for _, agID := range visibleAgents {
				checked := srv.EnabledAgents[agID]
				uikit.RenderAgentChip(p, fmt.Sprintf("mcpt-%s-%s", srvKey, agID), agID, shortAgentName(agID), checked, func() {
					ctrl.guardedSyncSingleMCP(idx, agID, !checked)
				})

			}
			if !expanded && hiddenCount > 0 {
				uikit.RenderToggleChip(p, "mcp-more-"+srvKey, i18n.Tf("t_mcp_agents_expand_more", i18n.Args{"count": hiddenCount}), false, func() {
					st.ExpandedAgents[srvKey] = true
					ctrl.mcpRev.Bump()
				})
			} else if expanded && len(supportedAgents) > 9 {
				uikit.RenderToggleChip(p, "mcp-less-"+srvKey, i18n.T("t_mcp_agents_collapse"), true, func() {
					st.ExpandedAgents[srvKey] = false
					ctrl.mcpRev.Bump()
				})
			}
		})
	})
}

// --- MCP Overlays ---

func (ctrl *Controller) renderMCPModal(p uikit.Palette) {
	ui.Show(func() bool {
		ctrl.modalRev.Track()
		return ctrl.mcpModal.Open
	}, func() {
		ctrl.syncMCPModalOnOpen()
		st := ctrl.ensureMCPSecUI()
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("mcp_editor_modal", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					ctrl.closeMCPModal()
					ctrl.modalRev.Bump()
				}),
			})
			back := ui.Box().Key("mcp-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(30)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 30)
			ui.Column().Key("mcp-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(31), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_modals_mcp_title_add")
				if ctrl.mcpModal.EditIndex >= 0 {
					title = i18n.T("t_modals_mcp_title_edit")
				}

				panel := ui.Column().Key("mcp-panel").Selectable().Style(s.Width(ctrl.coreModalWidth(540, 44)), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 660, 16)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "mcp-m-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								ctrl.closeMCPModal()
								ctrl.modalRev.Bump()
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.ScrollView().Key("mcp-modal-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
								ui.Show(func() bool {
									ctrl.modalRev.Track()
									return ctrl.mcpModal.ErrMsg != ""
								}, func() {
									ui.Text(func() string {
										ctrl.modalRev.Track()
										return ctrl.mcpModal.ErrMsg
									}).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
								})
								uikit.RenderFieldLabel(p, i18n.T("t_modals_mcp_name"), i18n.T("t_modals_mcp_name_hint"))
								ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(p, "mcpm-name", &ctrl.mcpModal.Name, "filesystem", i18n.T("t_modals_mcp_name_aria"), false)
								})

								ui.DynamicOn(func() struct {
									tr     string
									locale string
								} {
									ctrl.modalRev.Track()
									return struct {
										tr     string
										locale string
									}{ctrl.mcpModal.Transport, i18n.Active()}
								}, func(tk struct {
									tr     string
									locale string
								}) {
									ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
										ui.Text(i18n.T("t_modals_mcp_transport")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
										for _, tr := range []string{"stdio", "http", "sse"} {
											trCopy := tr
											uikit.RenderToggleChip(p, "mcptr-"+trCopy, strings.ToUpper(trCopy), tk.tr == trCopy, func() {
												if ctrl.mcpModal.Transport != trCopy {
													st.ModalRevealSecrets = false
												}
												ctrl.mcpModal.Transport = trCopy
												ctrl.modalRev.Bump()
											})
										}
									})
								})

								ui.DynamicOn(func() struct {
									isStdio bool
									locale  string
								} {
									ctrl.modalRev.Track()
									return struct {
										isStdio bool
										locale  string
									}{ctrl.mcpModal.Transport == "stdio", i18n.Active()}
								}, func(tk struct {
									isStdio bool
									locale  string
								}) {
									if tk.isStdio {
										uikit.RenderFieldLabel(p, i18n.T("t_modals_mcp_command"), i18n.T("t_modals_mcp_command_hint"))
										ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
											uikit.RenderStyledInput(p, "mcpm-cmd", &ctrl.mcpModal.Command, "npx", i18n.T("t_modals_mcp_command_aria"), false)
										})
										uikit.RenderFieldLabel(p, i18n.T("t_modals_mcp_args"), i18n.T("t_modals_mcp_args_hint"))
										ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
											uikit.RenderStyledInputDynamicPassword(p, "mcpm-args", &ctrl.mcpModal.ArgsText, `-y @modelcontextprotocol/server-filesystem "D:\my code"`, i18n.T("t_modals_mcp_args_aria"), func() bool {
												ctrl.modalRev.Track()
												if !ctrl.privacyMask() {
													return false
												}
												raw := ctrl.mcpModal.ArgsText
												return privacy.MaskPath(raw) != raw || privacy.RedactConfigText(raw) != raw
											})
										})

										ui.DynamicOn(func() struct {
											reveal      bool
											sens        bool
											locale      string
											privacyMask bool
										} {
											ctrl.modalRev.Track()
											return struct {
												reveal      bool
												sens        bool
												locale      string
												privacyMask bool
											}{
												st.ModalRevealSecrets,
												st.ModalEnvCache.hasSensitiveKV(ctrl.mcpModal.EditIndex, ctrl.mcpModal.EnvText, false),
												i18n.Active(),
												ctrl.privacyMask(),
											}
										}, func(ek struct {
											reveal      bool
											sens        bool
											locale      string
											privacyMask bool
										}) {
											ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
												ui.Text(i18n.T("t_modals_mcp_env_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
												ui.Text(i18n.T("t_modals_mcp_env_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1))
												if ek.sens {
													uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_modals_mcp_vault_badge"))
												}
												toggleLbl := i18n.T("t_modals_mcp_btn_reveal")
												if ek.reveal {
													toggleLbl = i18n.T("t_modals_mcp_btn_mask")
												}
												uikit.RenderPillButton(p, "mcpm-env-reveal", uikit.IconEye, toggleLbl, ek.reveal, func() {
													st.ModalRevealSecrets = !st.ModalRevealSecrets
													ctrl.modalRev.Bump()
												})
											})
											if !ek.reveal && (ek.sens || ek.privacyMask) {
												ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
													ui.Text(ctrl.mcpPreview(&st.ModalEnvCache, ctrl.mcpModal.EnvText, false)).
														Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
													ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
														ui.Text(i18n.T("t_modals_mcp_secret_masked_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1))
														uikit.RenderPillButton(p, "mcpm-env-unlock", uikit.IconKey, i18n.T("t_modals_mcp_btn_reveal_edit"), false, func() {
															st.ModalRevealSecrets = true
															ctrl.modalRev.Bump()
														})
													})
												})
											} else {
												ui.Box().Style(s.Width(s.Fill), s.Height(104), s.Padding(7, 10), s.Radius(8), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Direction(ui.LeftToRight).Children(func() {
													ui.TextAreaBase(uikit.BindString(&ctrl.mcpModal.EnvText)).
														Placeholder("GITHUB_PERSONAL_ACCESS_TOKEN=ghp_...\nNODE_ENV=production").Key("mcpm-env").
														Style(s.Width(s.Fill), s.Height(s.Fill), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).Direction(ui.LeftToRight).
														Label(i18n.T("t_modals_mcp_env_label"))
												})
												if ek.sens {
													ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
														ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Success), s.NoShrink(true))
														ui.Text(i18n.T("t_modals_mcp_secret_vault_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary))
													})
												}
											}
										})
										return
									}

									uikit.RenderFieldLabel(p, i18n.T("t_modals_mcp_url"), "")
									ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
										uikit.RenderStyledInputDynamicPassword(p, "mcpm-url", &ctrl.mcpModal.URL, "https://mcp.example.com/mcp", i18n.T("t_modals_mcp_url_aria"), func() bool {
											ctrl.modalRev.Track()
											return ctrl.privacyMask() && privacy.IsPrivateEndpoint(ctrl.mcpModal.URL)
										})
									})

									ui.DynamicOn(func() struct {
										reveal      bool
										sens        bool
										locale      string
										privacyMask bool
									} {
										ctrl.modalRev.Track()
										return struct {
											reveal      bool
											sens        bool
											locale      string
											privacyMask bool
										}{
											st.ModalRevealSecrets,
											st.ModalHeadersCache.hasSensitiveKV(ctrl.mcpModal.EditIndex, ctrl.mcpModal.HeadersText, true),
											i18n.Active(),
											ctrl.privacyMask(),
										}
									}, func(hk struct {
										reveal      bool
										sens        bool
										locale      string
										privacyMask bool
									}) {
										ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
											ui.Text(i18n.T("t_modals_mcp_headers_label")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
											ui.Text(i18n.T("t_modals_mcp_headers_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1))
											if hk.sens {
												uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_modals_mcp_vault_badge"))
											}
											toggleLbl := i18n.T("t_modals_mcp_btn_reveal")
											if hk.reveal {
												toggleLbl = i18n.T("t_modals_mcp_btn_mask")
											}
											uikit.RenderPillButton(p, "mcpm-hdr-reveal", uikit.IconEye, toggleLbl, hk.reveal, func() {
												st.ModalRevealSecrets = !st.ModalRevealSecrets
												ctrl.modalRev.Bump()
											})
										})
										if !hk.reveal && (hk.sens || hk.privacyMask) {
											ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
												ui.Text(ctrl.mcpPreview(&st.ModalHeadersCache, ctrl.mcpModal.HeadersText, true)).
													Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
												ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
													ui.Text(i18n.T("t_modals_mcp_secret_masked_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1))
													uikit.RenderPillButton(p, "mcpm-hdr-unlock", uikit.IconKey, i18n.T("t_modals_mcp_btn_reveal_edit"), false, func() {
														st.ModalRevealSecrets = true
														ctrl.modalRev.Bump()
													})
												})
											})
										} else {
											ui.Box().Style(s.Width(s.Fill), s.Height(104), s.Padding(7, 10), s.Radius(8), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Direction(ui.LeftToRight).Children(func() {
												ui.TextAreaBase(uikit.BindString(&ctrl.mcpModal.HeadersText)).
													Placeholder("Authorization: Bearer sk-...\nX-API-Key: ...").Key("mcpm-headers").
													Style(s.Width(s.Fill), s.Height(s.Fill), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).Direction(ui.LeftToRight).
													Label(i18n.T("t_modals_mcp_headers_label"))
											})
											if hk.sens {
												ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
													ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Success), s.NoShrink(true))
													ui.Text(i18n.T("t_modals_mcp_secret_vault_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary))
												})
											}
										}
									})
								})

								if ctrl.mcpModal.EditIndex >= 0 && ctrl.mcpModal.EditIndex < len(ctrl.mcpServers) {
									orig := ctrl.mcpServers[ctrl.mcpModal.EditIndex]
									if orig.Disabled {
										ui.Text(i18n.Tf("t_modals_mcp_kept_summary", i18n.Args{"items": i18n.T("t_modals_mcp_kept_disabled")})).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
									}
								}
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "mcpm-cancel", nil, i18n.T("t_modals_action_cancel"), false, func() {
								ctrl.closeMCPModal()
								ctrl.modalRev.Bump()
							})
							uikit.RenderPrimaryAction(p, "mcpm-save", uikit.IconCheck, i18n.T("t_modals_action_save_close"), func() {
								ctrl.commitMCPModal()
							})
						})
					})
				})
		})
	})
}

func (ctrl *Controller) renderMCPPasteModal(p uikit.Palette, st *mcpSecurityUIState) {
	ui.Show(func() bool {
		ctrl.modalRev.Track()
		return st.PasteModalOpen
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("mcp_paste_modal", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					st.PasteModalOpen = false
					ctrl.modalRev.Bump()
				}),
			})
			back := ui.Box().Key("mcp-paste-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(31)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 31)
			ui.Column().Key("mcp-paste-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(32), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_mcp_paste_modal_title")

				panel := ui.Column().Key("mcp-paste-panel").Selectable().Style(s.Width(ctrl.coreModalWidth(560, 48)), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 600, 16)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "mcp-paste-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								st.PasteModalOpen = false
								ctrl.modalRev.Bump()
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Column().Style(s.Padding(14, 16), s.Gap(9), s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Text(i18n.T("t_mcp_paste_modal_hint")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

							ui.Show(func() bool {
								ctrl.modalRev.Track()
								return st.PasteErrMsg != ""
							}, func() {
								ui.Text(func() string {
									ctrl.modalRev.Track()
									return st.PasteErrMsg
								}).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
							})

							ui.Box().Style(s.Width(s.Fill), s.Height(230), s.Padding(8, 10), s.Radius(8), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Overflow(s.Clip)).Direction(ui.LeftToRight).Children(func() {
								ui.TextAreaBase(uikit.BindString(&st.PasteRawText)).
									Placeholder(`{"mcpServers": {"context7": {"command": "npx", "args": ["-y", "@upstash/context7-mcp"]}}}`).Key("mcp-paste-area").
									Style(s.Width(s.Fill), s.Height(s.Fill), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).Direction(ui.LeftToRight).
									Label(title)
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Wrap(true), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "mcp-paste-cancel", nil, i18n.T("t_modals_action_cancel"), false, func() {
								st.PasteModalOpen = false
								ctrl.modalRev.Bump()
							})
							uikit.RenderPrimaryAction(p, "mcp-paste-apply", uikit.IconCheck, i18n.T("t_mcp_paste_btn_apply"), func() {
								ctrl.commitMCPPasteModal()
							})
						})
					})
				})
		})
	})
}

func (ctrl *Controller) renderMCPTemplateModal(p uikit.Palette, st *mcpSecurityUIState) {
	ui.Show(func() bool {
		ctrl.modalRev.Track()
		return st.TemplateModalOpen
	}, func() {
		ui.Overlay(func() {
			back := ui.Box().Key("mcp-tpl-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(31)).Style(uikit.BackdropMotion)
			back.OnClick(uikit.Action(func() {
				st.TemplateModalOpen = false
				ctrl.modalRev.Bump()
			}))
			ui.Column().Key("mcp-tpl-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(32), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_mcp_tpl_modal_title")

				panel := ui.Column().Key("mcp-tpl-panel").Selectable().Style(s.Width(ctrl.coreModalWidth(620, 56)), s.MaxHeight(620), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
					uikit.StyleFloatingPanel(panel, p, 13, false)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
								ui.Text(i18n.T("t_mcp_tpl_modal_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
							})
							uikit.RenderIconButton(p, "mcp-tpl-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								st.TemplateModalOpen = false
								ctrl.modalRev.Bump()
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.ScrollView().Key("mcp-tpl-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Padding(12, 16), s.Gap(8)).Children(func() {
								for _, tpl := range syncmgr.BuiltinMCPTemplates() {
									tplCopy := tpl
									card := ui.Row().Key("mcptpl-"+tplCopy.ID).Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(10), s.Align(s.Center))
									uikit.StyleCard(card, p, false, false).Style(s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong))).Children(func() {
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
											ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
												ui.Text(tplCopy.Name).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
												uikit.RenderBadge(p, p.AccentSoft, p.Accent, strings.ToUpper(tplCopy.Category))
												if len(tplCopy.RequiredEnv) > 0 {
													uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_mcp_tpl_badge_needs_env"))
												}
											})
											desc := i18n.T(tplCopy.DescKey)
											if desc == "" || desc == tplCopy.DescKey {
												desc = tplCopy.DefaultDesc
											}
											ui.Text(desc).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
											cmdLine := strings.TrimSpace(tplCopy.Server.Command + " " + strings.Join(tplCopy.Server.Args, " "))
											ui.Text(cmdLine).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
										})
										uikit.RenderPrimaryAction(p, "mcptpl-add-"+tplCopy.ID, uikit.IconPlus, i18n.T("t_mcp_tpl_btn_add"), func() {
											ctrl.addMCPFromTemplate(tplCopy)
										})
									})
								}
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.NoShrink(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "mcp-tpl-dismiss", nil, i18n.T("t_modals_action_close"), false, func() {
								st.TemplateModalOpen = false
								ctrl.modalRev.Bump()
							})
						})
					})
				})
		})
	})
}

func (ctrl *Controller) renderHooksSecurityModal(p uikit.Palette) {
	ui.Show(func() bool {
		ctrl.modalRev.Track()
		return ctrl.secModal
	}, func() {
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("mcp_hooks_security_modal", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					ctrl.secModal = false
					ctrl.modalRev.Bump()
				}),
			})
			back := ui.Box().Key("mcp-sec-modal-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(33)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 33)
			ui.Column().Key("mcp-sec-modal-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(34), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_sec_header_title")

				panel := ui.Column().Key("mcp-sec-modal-panel").Selectable().Style(s.Width(ctrl.coreModalWidth(820, 80)), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 680, 16)), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "mcp-sec-modal-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								ctrl.secModal = false
								ctrl.modalRev.Bump()
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ctrl.renderHooksSecurityTab(p)
					})
				})
		})
	})
}

func (ctrl *Controller) renderSystemFilterChip(p uikit.Palette, key, envID, label string, active bool, onClick func()) {
	isWSL := envID == "wsl" || isWSLEnvID(envID)
	var stateStyle s.Attr
	if active {
		if isWSL {
			stateStyle = s.Of(s.Background(p.CyanSoft), s.BorderWidth(1), s.BorderColor(p.Cyan.Alpha(0.45)))
		} else {
			stateStyle = s.Of(s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder))
		}
	} else {
		stateStyle = s.Of(
			s.Background(p.Card),
			s.BorderWidth(1),
			s.BorderColor(p.Border),
			s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong)),
		)
	}
	btn := ui.ButtonBase().Key("sysf-"+key).Style(s.Height(25), s.Padding(0, 8), s.Radius(99), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true), stateStyle).Label(label)
	fg := p.TextSecondary
	if active {
		if isWSL {
			fg = p.Cyan
		} else {
			fg = p.Accent
		}
	}
	btn.Children(func() {
		if envID == "all" {

			ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(fg), s.NoShrink(true))
		} else {
			uikit.RenderOSIcon(p, ctrl.resolveEnvOSFamily(envID, label), 12, fg)
		}

		ui.Text(label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
}

func (ctrl *Controller) mcpPreview(cache *mcpModalPreviewCache, raw string, headers bool) string {
	if !ctrl.privacyMask() {
		return cache.maskedPreview(ctrl.mcpModal.EditIndex, raw, headers)
	}
	// 自定义键名无法说明值是否敏感。只展示键，不解密或回显任意值。
	sep := "="
	if headers {
		sep = ":"
	}
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		key, _, ok := strings.Cut(line, sep)
		if ok && strings.TrimSpace(key) != "" {
			out = append(out, privacy.MaskFreeText(strings.TrimSpace(key))+sep+privacy.MaskPlaceholder)
		}
	}
	return strings.Join(out, "\n")
}

// formatCommandArgs serializes command args preserving spaces and Windows trailing backslashes.
func formatCommandArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "" || strings.ContainsAny(arg, " \t\n\r\"'") {
			var b strings.Builder
			b.WriteByte('"')
			bs := 0
			for _, r := range arg {
				switch r {
				case '\\':
					bs++
				case '"':
					for j := 0; j < bs*2; j++ {
						b.WriteByte('\\')
					}
					b.WriteString(`\"`)
					bs = 0
				default:
					for j := 0; j < bs; j++ {
						b.WriteByte('\\')
					}
					b.WriteRune(r)
					bs = 0
				}
			}
			for j := 0; j < bs*2; j++ {
				b.WriteByte('\\')
			}
			b.WriteByte('"')
			out = append(out, b.String())
		} else {
			out = append(out, arg)
		}
	}
	return strings.Join(out, " ")
}

// splitCommandArgs parses double/single-quoted command arguments using Windows CommandLineToArgvW rules.
func splitCommandArgs(input string) []string {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune
	runes := []rune(input)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quote != 0 {
			if r == quote {
				quote = 0
				continue
			}
			if quote == '"' && r == '\\' {
				j := i
				for j < len(runes) && runes[j] == '\\' {
					j++
				}
				bs := j - i
				if j < len(runes) && runes[j] == '"' {
					for k := 0; k < bs/2; k++ {
						cur.WriteRune('\\')
					}
					if bs%2 == 1 {
						cur.WriteRune('"')
					} else {
						quote = 0
					}
					i = j
					continue
				}
				for k := 0; k < bs; k++ {
					cur.WriteRune('\\')
				}
				i = j - 1
				continue
			}
			cur.WriteRune(r)
			continue
		}
		switch r {
		case '"', '\'':
			quote = r
			inToken = true
		case ' ', '\t', '\r', '\n':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

func shortAgentName(id string) string {
	norm := syncmgr.NormalizeAgentID(id)
	switch norm {
	case "claude":
		return "Claude"
	case "claude_desktop":
		return "Claude Desk"
	case "codex":
		return "Codex"
	case "gemini":
		return "Gemini"
	case "grokbuild":
		return "Grok"
	case "opencode":
		return "OpenCode"
	case "cursor":
		return "Cursor"
	case "kiro":
		return "Kiro"
	case "antigravity":
		return "Antigravity"
	case "copilot":
		return "Copilot"
	case "vscode_copilot":
		return "VS Code"
	case "cline":
		return "Cline"
	case "cline_cli":
		return "Cline CLI"
	case "roo":
		return "Roo Code"
	case "kilocode":
		return "Kilo Code"
	case "kilo_cli":
		return "Kilo CLI"
	case "windsurf":
		return "Windsurf"
	case "zed":
		return "Zed"
	case "hermes":
		return "Hermes"
	case "omp":
		return "OMP"
	case "pi":
		return "Pi"
	case "kimi":
		return "Kimi"
	case "openclaw":
		return "OpenClaw"
	case "goose":
		return "Goose"
	case "continue":
		return "Continue"
	case "workbuddy":
		return "WorkBuddy"
	case "codebuddy":
		return "CodeBuddy"
	case "zcode":
		return "ZCode"
	case "mcode":
		return "MCode"
	case "dsh":
		return "DSH"
	case "amazon_q":
		return "Amazon Q"
	case "aider":
		return "Aider"
	case "cody":
		return "Cody"
	case "droid":
		return "Droid"
	case "qwen_code":
		return "Qwen"
	case "forge":
		return "Forge"
	case "kode":
		return "Kode"
	case "trae":
		return "Trae"
	case "trae_cli":
		return "Trae CLI"
	case "qoder":
		return "Qoder"
	case "jetbrains":
		return "JetBrains"
	case "warp":
		return "Warp"
	case "auggie":
		return "Auggie"
	case "junie":
		return "Junie"
	case "comate":
		return "Comate"
	case "codebuff":
		return "Codebuff"
	case "void":
		return "Void"
	case "nanocoder":
		return "Nanocoder"
	case "jcode":
		return "JCode"
	case "claw_code":
		return "Claw Code"
	case "codewhale":
		return "CodeWhale"
	case "ante":
		return "Ante"
	case "fx":
		return "FX"
	case "crush":
		return "Crush"
	case "mimo_code":
		return "MiMo"
	case "amp":
		return "Amp"
	case "openharness":
		return "OpenHarness"
	case "nanobot":
		return "Nanobot"
	case "openinterpreter":
		return "OpenInterp"
	case "every_code":
		return "Every Code"
	case "zeroclaw":
		return "ZeroClaw"
	case "mistral_vibe":
		return "Vibe"
	case "gptme":
		return "gptme"
	case "agents", "shared":
		return "SSOT"
	default:
		if spec, ok := registry.FindSpec(id); ok && strings.TrimSpace(spec.Name) != "" {
			return spec.Name
		}
		if norm != "" && norm != id {
			if spec, ok := registry.FindSpec(norm); ok && strings.TrimSpace(spec.Name) != "" {
				return spec.Name
			}
		}
		return id
	}
}
