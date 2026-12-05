package ui

import (
	"fmt"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	syncmgr "agent_deck/internal/modules/mcp_sync"
	"github.com/egoist/mygo/ui"
)

func (ctrl *Controller) renderMCPModule(c *ui.Context, p uikit.Palette) {
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		// Sub-tab switcher: MCP Servers | Hooks & Permissions Security
		ui.Row(c).Padding(10, 16, 8, 16).Gap(10).AlignItems(ui.Center).Wrap().
			Background(p.TopBar).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Segmented(c.Key("mcp-subtab"), &ctrl.mcpTab,
				i18n.T("t_mcp_header_title"),
				i18n.T("t_rules_tab_security"),
			)
			ui.Spacer(c)
			if ctrl.mcpTab == 1 {
				if uikit.RenderPillButton(c, p, "mcp-sec-refresh", uikit.IconRefresh, i18n.T("t_rules_btn_rescan"), false) {
					ctrl.ensureSecurityConfigLoaded(true)
				}
			}
		})

		if ctrl.mcpTab == 1 {
			ctrl.renderHooksSecurityTab(c, p)
			return
		}
		ctrl.renderMCPServersTab(c, p)
	})
}

func (ctrl *Controller) renderMCPServersTab(c *ui.Context, p uikit.Palette) {
	q := ""
	if ctrl.host != nil && ctrl.host.ActiveModule() == host.ModuleMCP {
		q = strings.ToLower(strings.TrimSpace(ctrl.host.Query()))
	}
	st := ctrl.ensureMCPSecUI()
	supportedAgents := syncmgr.SupportedMCPAgents()
	targetEnv := ctrl.mcpSelectedTargetEnv()
	selectableEnvs := ctrl.localSelectableEnvs()

	ui.Column(c).Grow(1).MinHeight(0).Padding(12, 16).Gap(10).Children(func() {
		ui.Row(c).Selectable().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(200).Gap(2).Children(func() {
				ui.Text(c, i18n.T("t_mcp_header_title")).FontSize(p.FS(15)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_mcp_header_subtitle")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			})
			if uikit.RenderPillButton(c, p, "mcp-paste-json", uikit.IconCode, i18n.T("t_mcp_btn_paste_json"), false) {
				ctrl.OpenPasteMCPModal()
			}
			if uikit.RenderPillButton(c, p, "mcp-templates", uikit.IconSparkle, i18n.T("t_mcp_btn_templates"), false) {
				ctrl.OpenTemplateMCPModal()
			}
			auditLbl := i18n.T("t_mcp_btn_audit_all")
			if st.AuditAllBusy {
				auditLbl = i18n.T("t_mcp_btn_auditing")
			}
			if uikit.RenderPillButton(c, p, "mcp-audit-all", uikit.IconBolt, auditLbl, st.AuditAllBusy) && !st.AuditAllBusy {
				ctrl.auditAllMCPAsync()
			}
			if uikit.RenderPillButton(c, p, "mcp-import", uikit.IconUpload, i18n.T("t_mcp_btn_import"), false) {
				ctrl.importMCPAsync()
			}
			if uikit.RenderPillButton(c, p, "mcp-sync-all", uikit.IconRefresh, i18n.T("t_mcp_btn_sync_all"), false) {
				ctrl.syncAllMCPAsync()
			}
			if uikit.RenderPillButton(c, p, "mcp-sec-quick", uikit.IconShield, i18n.T("t_rules_tab_security"), false) {
				ctrl.OpenHooksSecurityModal()
			}
			if uikit.RenderPrimaryAction(c, p, "mcp-add", uikit.IconPlus, i18n.T("t_mcp_btn_add")) {
				ctrl.OpenAddMCPModal()
			}
		})

		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Padding(6, 10).Radius(9).
			Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
			ui.Text(c, i18n.T("t_mcp_target_env_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
			for _, env := range selectableEnvs {
				envCopy := env
				active := envCopy.ID == targetEnv.ID
				if ctrl.renderSystemFilterChip(c, p, "mcp-env-"+envCopy.ID, envCopy.ID, shortEnvChipLabel(envCopy), active) {
					st.MCPTargetEnvID = envCopy.ID
				}
			}
			ui.Spacer(c)
			ui.Text(c, i18n.Tf("t_mcp_supported_count", i18n.Args{"count": len(supportedAgents)})).
				FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0)
		})

		if len(ctrl.mcpServers) == 0 {
			ui.Column(c).Selectable().Grow(1).Center().Gap(10).Children(func() {
				if ctrl.scanning {
					ui.Icon(c, uikit.IconRefresh).Size(28, 28).TextColor(p.Accent)
					ui.Text(c, i18n.T("t_mcp_empty_scanning")).FontSize(p.FS(13.5)).FontWeight(p.FW(600)).TextColor(p.Text)
					return
				}
				ui.Icon(c, uikit.IconMCP).Size(28, 28).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_mcp_empty_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(600)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_mcp_empty_hint")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				ui.Row(c).Gap(8).Wrap().Center().Children(func() {
					if uikit.RenderPillButton(c, p, "mcp-empty-paste", uikit.IconCode, i18n.T("t_mcp_btn_paste_json"), false) {
						ctrl.OpenPasteMCPModal()
					}
					if uikit.RenderPrimaryAction(c, p, "mcp-empty-tpl", uikit.IconSparkle, i18n.T("t_mcp_btn_templates")) {
						ctrl.OpenTemplateMCPModal()
					}
				})
			})
			return
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Gap(10).Padding(0, 2, 12, 0).Children(func() {
				for idx := range ctrl.mcpServers {
					srv := ctrl.mcpServers[idx]
					if q != "" {
						hay := strings.ToLower(srv.Name + " " + srv.Command + " " + srv.URL + " " + strings.Join(srv.Args, " "))
						if !strings.Contains(hay, q) {
							continue
						}
					}
					ctrl.renderMCPServerCard(c, p, idx, supportedAgents, targetEnv)
				}
			})
		})
	})
}

func (ctrl *Controller) renderMCPServerCard(c *ui.Context, p uikit.Palette, idx int, supportedAgents []string, targetEnv envscan.Environment) {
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

	mcpCard := ui.Column(c.Key("mcp-card-"+srvKey)).Selectable().FillWidth().Padding(12, 14).Gap(9)
	uikit.StyleCard(mcpCard, p, false, mcpCard.Hovered()).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Text(c, srv.Name).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, strings.ToUpper(firstNonEmpty(srv.Transport, "stdio")))
			if srv.Disabled {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_mcp_badge_disabled"))
			}
			if len(srv.Env) > 0 {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_mcp_card_env_count", i18n.Args{"count": len(srv.Env)}))
			}
			if len(srv.Headers) > 0 {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_mcp_card_hdr_count", i18n.Args{"count": len(srv.Headers)}))
			}

			if auditing {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_mcp_btn_auditing"))
			} else if hasAudit {
				if auditRes.Reachable {
					uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_mcp_audit_badge_ok", i18n.Args{"ms": auditRes.LatencyMs}))
					if auditRes.ToolCount > 0 || auditRes.EstimatedContextTokens > 0 {
						if auditRes.HighContextWarning {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_mcp_audit_badge_high_ctx", i18n.Args{
								"tools":  auditRes.ToolCount,
								"tokens": auditRes.EstimatedContextTokens,
							}))
						} else {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_mcp_audit_badge_tools", i18n.Args{
								"tools":  auditRes.ToolCount,
								"tokens": auditRes.EstimatedContextTokens,
							}))
						}
					}
				} else {
					uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_mcp_audit_badge_fail"))
				}
			}

			ui.Spacer(c)
			enabled := !srv.Disabled
			if ui.Switch(c.Key("mcp-sw-"+srvKey), &enabled).Label(i18n.Tf("t_mcp_switch_enable_a11y", i18n.Args{"name": srv.Name})).Changed() {
				srv.Disabled = !enabled
				ctrl.saveMCPServersToConfig()
				ctrl.syncMCPServerAcrossEnabledAsync(*srv, enabled, false)
			}
			if uikit.RenderPillButton(c, p, "mcp-aud-"+srvKey, uikit.IconBolt, i18n.T("t_mcp_btn_audit_single"), auditing) && !auditing {
				ctrl.auditSingleMCPAsync(*srv)
			}
			if uikit.RenderPillButton(c, p, "mcp-ed-"+srvKey, uikit.IconEdit, i18n.T("t_mcp_btn_edit"), false) {
				ctrl.openMCPEditor(idx)
			}
			if uikit.RenderPillButton(c, p, "mcp-del-"+srvKey, uikit.IconTrash, i18n.T("t_mcp_btn_delete"), false) {
				ctrl.confirmDeleteMCPServer(idx)
			}
		})

		targetSummary := srv.URL
		if srv.Transport == "" || srv.Transport == "stdio" {
			targetSummary = strings.TrimSpace(srv.Command + " " + strings.Join(srv.Args, " "))
		}
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, targetSummary).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).Grow(1).SingleLine()
			uikit.RenderCopyIconButton(c, p, "mcp-cmd-"+srvKey, i18n.T("t_mcp_copy_target_label"), targetSummary, ctrl.copyToClipboard)
		})

		if hasAudit && !auditRes.Reachable && auditRes.Error != "" {
			ui.Text(c, uikit.TruncateText(auditRes.Error, 180)).FontSize(p.FS(11)).TextColor(p.Danger)
		} else if hasAudit && auditRes.HighContextWarning {
			ui.Text(c, i18n.Tf("t_mcp_audit_high_ctx_hint", i18n.Args{"tokens": auditRes.EstimatedContextTokens})).FontSize(p.FS(11)).TextColor(p.Warning)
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

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.Tf("t_mcp_card_sync_targets_env", i18n.Args{"env": shortEnvChipLabel(targetEnv)})).FontSize(p.FS(11)).TextColor(p.TextMuted)
			for _, agID := range visibleAgents {
				checked := srv.EnabledAgents[agID]
				if uikit.RenderAgentChip(c, p, fmt.Sprintf("mcpt-%s-%s", srvKey, agID), agID, shortAgentName(agID), checked) {
					next := !checked
					srv.EnabledAgents[agID] = next
					ctrl.saveMCPServersToConfig()
					effectiveEnable := next && !srv.Disabled
					ctrl.syncSingleMCPAsync(*srv, agID, effectiveEnable)
				}
			}
			if !expanded && hiddenCount > 0 {
				if uikit.RenderToggleChip(c, p, "mcp-more-"+srvKey, i18n.Tf("t_mcp_agents_expand_more", i18n.Args{"count": hiddenCount}), false) {
					st.ExpandedAgents[srvKey] = true
				}
			} else if expanded && len(supportedAgents) > 9 {
				if uikit.RenderToggleChip(c, p, "mcp-less-"+srvKey, i18n.T("t_mcp_agents_collapse"), true) {
					st.ExpandedAgents[srvKey] = false
				}
			}
		})
	})
}

// --- MCP Overlays ---

func (ctrl *Controller) renderMCPModal(c *ui.Context, p uikit.Palette) {
	ctrl.syncMCPModalOnOpen()
	st := ctrl.ensureMCPSecUI()
	ui.Overlay(c, func() {
		ui.Box(c.Key("mcp-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(30).Children(func() {
			if !ctrl.mcpModal.Open {
				return
			}
			back := ui.Box(c.Key("mcp-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				ctrl.mcpModal.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_modals_mcp_title_add")
				if ctrl.mcpModal.EditIndex >= 0 {
					title = i18n.T("t_modals_mcp_title_edit")
				}
				panel := ui.Column(c.Key("mcp-panel")).Width(ctrl.coreModalWidth(c, 540, 44)).MaxHeight(660).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "mcp-m-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							ctrl.mcpModal.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							if ctrl.mcpModal.ErrMsg != "" {
								ui.Text(c, ctrl.mcpModal.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
							}
							uikit.RenderFieldLabel(c, p, i18n.T("t_modals_mcp_name"), i18n.T("t_modals_mcp_name_hint"))
							ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInput(c, p, "mcpm-name", &ctrl.mcpModal.Name, "filesystem", i18n.T("t_modals_mcp_name_aria"), false)
							})

							ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
								ui.Text(c, i18n.T("t_modals_mcp_transport")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
								for _, tr := range []string{"stdio", "http", "sse"} {
									if uikit.RenderToggleChip(c, p, "mcptr-"+tr, strings.ToUpper(tr), ctrl.mcpModal.Transport == tr) {
										ctrl.mcpModal.Transport = tr
									}
								}
							})

							if ctrl.mcpModal.Transport == "stdio" {
								uikit.RenderFieldLabel(c, p, i18n.T("t_modals_mcp_command"), i18n.T("t_modals_mcp_command_hint"))
								ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(c, p, "mcpm-cmd", &ctrl.mcpModal.Command, "npx", i18n.T("t_modals_mcp_command_aria"), false)
								})
								uikit.RenderFieldLabel(c, p, i18n.T("t_modals_mcp_args"), i18n.T("t_modals_mcp_args_hint"))
								ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(c, p, "mcpm-args", &ctrl.mcpModal.ArgsText, `-y @modelcontextprotocol/server-filesystem "D:\my code"`, i18n.T("t_modals_mcp_args_aria"), false)
								})

								hasSensEnv := hasSensitiveMCPKVText(ctrl.mcpModal.EnvText, false)
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_modals_mcp_env_label")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
									ui.Text(c, i18n.T("t_modals_mcp_env_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Grow(1)
									if hasSensEnv {
										uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_modals_mcp_vault_badge"))
									}
									toggleLbl := i18n.T("t_modals_mcp_btn_reveal")
									if st.ModalRevealSecrets {
										toggleLbl = i18n.T("t_modals_mcp_btn_mask")
									}
									if uikit.RenderPillButton(c, p, "mcpm-env-reveal", uikit.IconEye, toggleLbl, st.ModalRevealSecrets) {
										st.ModalRevealSecrets = !st.ModalRevealSecrets
									}
								})
								if !st.ModalRevealSecrets && hasSensEnv {
									ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(8).
										Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
										ui.Text(c, maskedMCPPreviewText(ctrl.mcpModal.EnvText, false)).
											FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
											TextColor(p.TextSecondary).Direction(ui.LeftToRight)
										ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
											ui.Text(c, i18n.T("t_modals_mcp_secret_masked_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Grow(1)
											if uikit.RenderPillButton(c, p, "mcpm-env-unlock", uikit.IconKey, i18n.T("t_modals_mcp_btn_reveal_edit"), false) {
												st.ModalRevealSecrets = true
											}
										})
									})
								} else {
									ui.Box(c).FillWidth().Height(104).Padding(7, 10).Radius(8).
										Background(p.Input).Border(1, p.Border).Clip().Direction(ui.LeftToRight).Children(func() {
										ui.TextAreaBase(c.Key("mcpm-env"), &ctrl.mcpModal.EnvText).
											Fill().Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(11.5)).
											TextColor(p.Text).Direction(ui.LeftToRight).
											Placeholder("GITHUB_PERSONAL_ACCESS_TOKEN=ghp_...\nNODE_ENV=production").
											Label(i18n.T("t_modals_mcp_env_label"))
									})
									if hasSensEnv {
										ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
											ui.Icon(c, uikit.IconShield).Size(12, 12).TextColor(p.Success).Shrink(0)
											ui.Text(c, i18n.T("t_modals_mcp_secret_vault_hint")).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
										})
									}
								}
							} else {
								uikit.RenderFieldLabel(c, p, i18n.T("t_modals_mcp_url"), "")
								ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
									uikit.RenderStyledInput(c, p, "mcpm-url", &ctrl.mcpModal.URL, "https://mcp.example.com/mcp", i18n.T("t_modals_mcp_url_aria"), false)
								})

								hasSensHdr := hasSensitiveMCPKVText(ctrl.mcpModal.HeadersText, true)
								ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
									ui.Text(c, i18n.T("t_modals_mcp_headers_label")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
									ui.Text(c, i18n.T("t_modals_mcp_headers_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Grow(1)
									if hasSensHdr {
										uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_modals_mcp_vault_badge"))
									}
									toggleLbl := i18n.T("t_modals_mcp_btn_reveal")
									if st.ModalRevealSecrets {
										toggleLbl = i18n.T("t_modals_mcp_btn_mask")
									}
									if uikit.RenderPillButton(c, p, "mcpm-hdr-reveal", uikit.IconEye, toggleLbl, st.ModalRevealSecrets) {
										st.ModalRevealSecrets = !st.ModalRevealSecrets
									}
								})
								if !st.ModalRevealSecrets && hasSensHdr {
									ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(8).
										Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
										ui.Text(c, maskedMCPPreviewText(ctrl.mcpModal.HeadersText, true)).
											FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
											TextColor(p.TextSecondary).Direction(ui.LeftToRight)
										ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
											ui.Text(c, i18n.T("t_modals_mcp_secret_masked_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Grow(1)
											if uikit.RenderPillButton(c, p, "mcpm-hdr-unlock", uikit.IconKey, i18n.T("t_modals_mcp_btn_reveal_edit"), false) {
												st.ModalRevealSecrets = true
											}
										})
									})
								} else {
									ui.Box(c).FillWidth().Height(104).Padding(7, 10).Radius(8).
										Background(p.Input).Border(1, p.Border).Clip().Direction(ui.LeftToRight).Children(func() {
										ui.TextAreaBase(c.Key("mcpm-headers"), &ctrl.mcpModal.HeadersText).
											Fill().Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(11.5)).
											TextColor(p.Text).Direction(ui.LeftToRight).
											Placeholder("Authorization: Bearer sk-...\nX-API-Key: ...").
											Label(i18n.T("t_modals_mcp_headers_label"))
									})
									if hasSensHdr {
										ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
											ui.Icon(c, uikit.IconShield).Size(12, 12).TextColor(p.Success).Shrink(0)
											ui.Text(c, i18n.T("t_modals_mcp_secret_vault_hint")).FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
										})
									}
								}
							}
							if ctrl.mcpModal.EditIndex >= 0 && ctrl.mcpModal.EditIndex < len(ctrl.mcpServers) {
								orig := ctrl.mcpServers[ctrl.mcpModal.EditIndex]
								if orig.Disabled {
									ui.Text(c, i18n.Tf("t_modals_mcp_kept_summary", i18n.Args{"items": i18n.T("t_modals_mcp_kept_disabled")})).FontSize(p.FS(11)).TextColor(p.TextMuted)
								}
							}
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Wrap().Shrink(0).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "mcpm-cancel", nil, i18n.T("t_modals_action_cancel"), false) {
							ctrl.mcpModal.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "mcpm-save", uikit.IconCheck, i18n.T("t_modals_action_save_close")) {
							ctrl.commitMCPModal()
						}
					})
				})
			})
		})
	})
}

func (ctrl *Controller) renderMCPPasteModal(c *ui.Context, p uikit.Palette, st *mcpSecurityUIState) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("mcp-paste-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(31).Children(func() {
			if !st.PasteModalOpen {
				return
			}
			back := ui.Box(c.Key("mcp-paste-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				st.PasteModalOpen = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_mcp_paste_modal_title")
				panel := ui.Column(c.Key("mcp-paste-panel")).Width(ctrl.coreModalWidth(c, 560, 48)).MaxHeight(600).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "mcp-paste-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							st.PasteModalOpen = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(9).Grow(1).MinHeight(0).Children(func() {
						ui.Text(c, i18n.T("t_mcp_paste_modal_hint")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
						if st.PasteErrMsg != "" {
							ui.Text(c, st.PasteErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
						}
						ui.Box(c).FillWidth().Height(230).Padding(8, 10).Radius(8).
							Background(p.Input).Border(1, p.BorderStrong).Clip().Direction(ui.LeftToRight).Children(func() {
							ui.TextAreaBase(c.Key("mcp-paste-area"), &st.PasteRawText).
								Fill().Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(11.5)).
								TextColor(p.Text).Direction(ui.LeftToRight).
								Placeholder(`{"mcpServers": {"context7": {"command": "npx", "args": ["-y", "@upstash/context7-mcp"]}}}`).
								Label(title)
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Wrap().Shrink(0).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "mcp-paste-cancel", nil, i18n.T("t_modals_action_cancel"), false) {
							st.PasteModalOpen = false
						}
						if uikit.RenderPrimaryAction(c, p, "mcp-paste-apply", uikit.IconCheck, i18n.T("t_mcp_paste_btn_apply")) {
							ctrl.commitMCPPasteModal()
						}
					})
				})
			})
		})
	})
}

func (ctrl *Controller) renderMCPTemplateModal(c *ui.Context, p uikit.Palette, st *mcpSecurityUIState) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("mcp-tpl-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(31).Children(func() {
			if !st.TemplateModalOpen {
				return
			}
			back := ui.Box(c.Key("mcp-tpl-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				st.TemplateModalOpen = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_mcp_tpl_modal_title")
				panel := ui.Column(c.Key("mcp-tpl-panel")).Width(ctrl.coreModalWidth(c, 620, 56)).MaxHeight(620).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text)
							ui.Text(c, i18n.T("t_mcp_tpl_modal_hint")).FontSize(p.FS(11)).TextColor(p.TextSecondary)
						})
						if uikit.RenderIconButton(c, p, "mcp-tpl-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							st.TemplateModalOpen = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(12, 16).Gap(8).Children(func() {
							for _, tpl := range syncmgr.BuiltinMCPTemplates() {
								tplCopy := tpl
								card := ui.Row(c.Key("mcptpl-"+tplCopy.ID)).FillWidth().Padding(10, 12).Gap(10).AlignItems(ui.Center)
								uikit.StyleCard(card, p, false, card.Hovered()).Children(func() {
									ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
										ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
											ui.Text(c, tplCopy.Name).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
											uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, strings.ToUpper(tplCopy.Category))
											if len(tplCopy.RequiredEnv) > 0 {
												uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_mcp_tpl_badge_needs_env"))
											}
										})
										desc := i18n.T(tplCopy.DescKey)
										if desc == "" || desc == tplCopy.DescKey {
											desc = tplCopy.DefaultDesc
										}
										ui.Text(c, desc).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
										cmdLine := strings.TrimSpace(tplCopy.Server.Command + " " + strings.Join(tplCopy.Server.Args, " "))
										ui.Text(c, cmdLine).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
									})
									if uikit.RenderPrimaryAction(c, p, "mcptpl-add-"+tplCopy.ID, uikit.IconPlus, i18n.T("t_mcp_tpl_btn_add")) {
										ctrl.addMCPFromTemplate(tplCopy)
									}
								})
							}
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Shrink(0).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "mcp-tpl-dismiss", nil, i18n.T("t_modals_action_close"), false) {
							st.TemplateModalOpen = false
						}
					})
				})
			})
		})
	})
}

func (ctrl *Controller) renderHooksSecurityModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("mcp-sec-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(33).Children(func() {
			if !ctrl.secModal {
				return
			}
			back := ui.Box(c.Key("mcp-sec-modal-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				ctrl.secModal = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_sec_header_title")
				panel := ui.Column(c.Key("mcp-sec-modal-panel")).Width(ctrl.coreModalWidth(c, 820, 80)).MaxHeight(680).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconShield).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "mcp-sec-modal-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							ctrl.secModal = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ctrl.renderHooksSecurityTab(c, p)
				})
			})
		})
	})
}

func (ctrl *Controller) renderSystemFilterChip(c *ui.Context, p uikit.Palette, key, envID, label string, active bool) bool {
	isWSL := envID == "wsl" || isWSLEnvID(envID)
	btn := ui.ButtonBase(c.Key("sysf-"+key)).Height(25).Padding(0, 8).Radius(99).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if active {
		if isWSL {
			btn.Background(p.CyanSoft).Border(1, p.Cyan.Alpha(0.45))
		} else {
			btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
		}
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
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
			ui.Icon(c, uikit.IconGlobe).Size(11.5, 11.5).TextColor(fg).Shrink(0)
		} else {
			uikit.RenderOSIcon(c, p, ctrl.resolveEnvOSFamily(envID, label), 12, fg)
		}
		ui.Text(c, label).FontSize(p.FS(11)).FontWeight(p.FW(500)).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
	return btn.Clicked()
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
	switch id {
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
	case "roo":
		return "Roo Code"
	case "kilocode":
		return "Kilo Code"
	case "windsurf":
		return "Windsurf"
	case "zed":
		return "Zed"
	case "hermes":
		return "Hermes"
	case "omp":
		return "OMP"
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
	case "agents", "shared":
		return "SSOT"
	default:
		return id
	}
}
