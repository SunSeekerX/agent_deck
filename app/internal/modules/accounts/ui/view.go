package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// Render 实现 host.Feature，渲染 OAuth 多账号管理与切号库主视图
func (m *Module) Render(c *ui.Context, p uikit.Palette) {
	liveAgents := m.FilteredOAuthAgents()
	vaultItems := m.FilteredSavedAccounts()
	allSaved := m.savedAccounts()
	envs := m.environments()

	ui.Column(c).Grow(1).MinHeight(0).Padding(12, 16).Gap(12).Children(func() {
		// 顶部总控横幅（含隐私打码开关、加密导入导出、一键收藏全部与刷新）
		banner := ui.Row(c).Selectable().FillWidth().Padding(11, 14).Gap(10).AlignItems(ui.Center).Wrap()
		uikit.StyleCard(banner, p, false, false).Children(func() {
			ui.Column(c).Grow(1).MinWidth(240).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_accounts_banner_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_accounts_banner_signed_in_count", i18n.Args{"count": m.activeOAuthCount()}))
					uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_accounts_banner_vault_count", i18n.Args{"count": len(allSaved)}))
				})
				ui.Text(c, i18n.T("t_accounts_banner_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			})
			ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
				maskLabel := i18n.T("t_accounts_action_privacy_mask")
				if m.privacyMask {
					maskLabel = i18n.T("t_accounts_action_privacy_masked")
				}
				if uikit.RenderPillButton(c, p, "acc-privacy", uikit.IconShield, maskLabel, m.privacyMask) {
					m.TogglePrivacyMask()
				}
				if uikit.RenderPillButton(c, p, "acc-vault-exp", uikit.IconDownload, i18n.T("t_accounts_action_export_vault"), false) {
					m.OpenVaultCryptoModal(0)
				}
				if uikit.RenderPillButton(c, p, "acc-vault-imp", uikit.IconUpload, i18n.T("t_accounts_action_import_vault"), false) {
					m.OpenVaultCryptoModal(1)
				}
				if uikit.RenderPillButton(c, p, "acc-refresh", uikit.IconRefresh, i18n.T("t_accounts_action_rescan"), false) {
					if m.host != nil {
						m.host.RefreshAll()
					}
				}
				if uikit.RenderPrimaryAction(c, p, "acc-capture-all", uikit.IconPlus, i18n.T("t_accounts_action_save_all")) {
					m.captureAllActiveAccountsAsync()
				}
			})
		})

		// 双行正交筛选区：第 1 行系统/环境筛选（Windows / WSL / SSH），第 2 行按 Agent 筛选
		ui.Column(c).Gap(6).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_accounts_sysfilter_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
				curEnv := firstNonEmpty(m.envFilter, "all")
				if m.renderSystemFilterChip(c, p, "accsys-all", "all",
					i18n.Tf("t_accounts_sysfilter_all", i18n.Args{"count": m.oauthAccountCountInEnv("all")}), curEnv == "all") {
					m.envFilter = "all"
				}

				var winEnv *envscan.Environment
				var wslList []envscan.Environment
				var sshList []envscan.Environment
				for i := range envs {
					env := envs[i]
					switch env.Kind {
					case envscan.KindWindows:
						if winEnv == nil {
							cp := env
							winEnv = &cp
						}
					case envscan.KindWSL:
						wslList = append(wslList, env)
					case envscan.KindSSH:
						sshList = append(sshList, env)
					}
				}

				if winEnv != nil || m.oauthAccountCountInEnv("windows") > 0 {
					winCnt := m.oauthAccountCountInEnv("windows")
					winID := "windows"
					winLbl := i18n.Tf("t_accounts_sysfilter_windows", i18n.Args{"count": winCnt})
					if winEnv != nil {
						winID = winEnv.ID
						winLbl = fmt.Sprintf("%s (%d)", shortEnvChipLabel(*winEnv), winCnt)
					}
					winActive := curEnv == "windows" || (winEnv != nil && curEnv == winEnv.ID)
					if m.renderSystemFilterChip(c, p, "accsys-win", winID, winLbl, winActive) {
						m.envFilter = winID
					}
				}

				if len(wslList) == 1 {
					we := wslList[0]
					cnt := m.oauthAccountCountInEnv(we.ID)
					lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
					active := curEnv == we.ID || curEnv == "wsl"
					if m.renderSystemFilterChip(c, p, "accsys-"+we.ID, we.ID, lbl, active) {
						m.envFilter = we.ID
					}
				} else if len(wslList) > 1 {
					wslTotal := m.oauthAccountCountInEnv("wsl")
					if m.renderSystemFilterChip(c, p, "accsys-wsl-all", "wsl",
						i18n.Tf("t_accounts_sysfilter_wsl_all", i18n.Args{"count": wslTotal}), curEnv == "wsl") {
						m.envFilter = "wsl"
					}
					shown := 0
					for _, we := range wslList {
						cnt := m.oauthAccountCountInEnv(we.ID)
						if cnt == 0 && curEnv != we.ID {
							continue
						}
						if shown >= 3 && curEnv != we.ID {
							continue
						}
						shown++
						lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
						if m.renderSystemFilterChip(c, p, "accsys-"+we.ID, we.ID, lbl, curEnv == we.ID) {
							m.envFilter = we.ID
						}
					}
				}

				if len(sshList) > 0 || m.oauthAccountCountInEnv("ssh") > 0 {
					sshCnt := m.oauthAccountCountInEnv("ssh")
					sshActive := curEnv == "ssh" || strings.HasPrefix(strings.ToLower(curEnv), "ssh:")
					if m.renderSystemFilterChip(c, p, "accsys-ssh", "ssh",
						i18n.Tf("t_accounts_sysfilter_ssh", i18n.Args{"count": sshCnt}), sshActive) {
						m.envFilter = "ssh"
					}
				}
			})

			// 按 Agent 维度筛选芯片条
			ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
				chips := []struct{ id, label string }{
					{"all", i18n.T("t_accounts_filter_all_agents")},
					{"claude", "Claude"},
					{"codex", "Codex"},
					{"gemini", "Gemini"},
					{"kiro", "Kiro"},
					{"grokbuild", "Grok"},
					{"opencode", "OpenCode"},
					{"copilot", "Copilot"},
					{"cursor", "Cursor"},
					{"antigravity", "Antigravity"},
				}
				for _, ch := range chips {
					if uikit.RenderAgentChip(c, p, "accf-"+ch.id, ch.id, ch.label, m.agentFilter == ch.id) {
						m.agentFilter = ch.id
					}
				}
				ui.Spacer(c)
				ui.Text(c, i18n.Tf("t_accounts_filter_summary", i18n.Args{"live": len(liveAgents), "saved": len(vaultItems)})).
					FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
			})
		})

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Gap(14).Padding(0, 2, 16, 0).Children(func() {
				renderVaultSection := func() {
					ui.Column(c).Gap(8).Children(func() {
						ui.Row(c).Selectable().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
							ui.Text(c, i18n.T("t_accounts_vault_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tn("t_accounts_vault_count", len(vaultItems), nil))
							ui.Text(c, i18n.T("t_accounts_vault_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
						})
						if len(vaultItems) == 0 {
							ui.Column(c).Selectable().FillWidth().Padding(16, 16).Radius(10).Background(p.Card).Border(1, p.Border).Gap(6).Center().Children(func() {
								ui.Icon(c, uikit.IconSwitch).Size(22, 22).TextColor(p.TextMuted)
								ui.Text(c, i18n.T("t_accounts_vault_empty_title")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
								ui.Text(c, i18n.T("t_accounts_vault_empty_desc")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
							})
						} else {
							ui.Column(c).Gap(7).Children(func() {
								for _, acc := range vaultItems {
									m.renderVaultAccountRow(c, p, acc)
								}
							})
						}
					})
				}

				renderLiveSection := func() {
					ui.Column(c).Gap(8).Children(func() {
						ui.Row(c).Selectable().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, i18n.T("t_accounts_live_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tn("t_accounts_live_count", len(liveAgents), nil))
						})
						if len(liveAgents) == 0 {
							ui.Row(c).Selectable().FillWidth().Padding(14, 16).Radius(10).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Gap(8).Children(func() {
								ui.Icon(c, uikit.IconUser).Size(18, 18).TextColor(p.TextMuted).Shrink(0)
								ui.Text(c, i18n.T("t_accounts_live_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
							})
						} else {
							ui.Row(c).Wrap().Gap(10).Children(func() {
								for _, ag := range liveAgents {
									m.renderLiveOAuthCard(c, p, ag)
								}
							})
						}
					})
				}

				if len(vaultItems) > 0 {
					renderVaultSection()
					renderLiveSection()
				} else {
					renderLiveSection()
					renderVaultSection()
				}
			})
		})
	})
}

func (m *Module) renderSystemFilterChip(c *ui.Context, p uikit.Palette, key, envID, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(26).Padding(0, 9).Radius(99).
		AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	weight := 500
	if active {
		fg = p.Accent
		weight = 600
	}
	btn.Children(func() {
		if envID == "" || envID == "all" {
			ui.Icon(c, uikit.IconGlobe).Size(12, 12).TextColor(fg).Shrink(0)
		} else {
			uikit.RenderOSIcon(c, p, m.resolveEnvOSFamily(envID, label), 12, fg)
		}
		ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(weight)).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}

func (m *Module) renderLiveOAuthCard(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	oa := ag.OAuth
	if oa == nil {
		return
	}
	alreadySaved := m.isAgentOAuthSaved(ag)

	card := ui.Column(c.Key("live-oa-"+ag.Key)).Selectable().Width(332).Padding(12, 14).Gap(8)
	uikit.StyleCard(card, p, false, card.Hovered())

	card.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(9).Children(func() {
			uikit.RenderAgentIcon(c, p, ag.Spec.ID, 32)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, ag.Spec.Name).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					if oa.Plan != "" {
						uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, oa.Plan)
					}
				})
				ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
					uikit.RenderOSIcon(c, p, m.resolveEnvOSFamily(ag.Env.ID, ag.Env.Label), 11, p.TextMuted)
					ui.Text(c, ag.Env.Label).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
				})
			})
			switch {
			case !oa.Active:
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_accounts_status_history"))
			case oa.Expired:
				uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_accounts_badge_token_expired_red"))
			case !oa.ExpiresAt.IsZero() && time.Until(oa.ExpiresAt) <= 24*time.Hour:
				m.renderAccountExpiryWarningBadge(c, p, oa.ExpiresAt)
			default:
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_accounts_status_active"))
			}
		})

		// 账号详情信息块
		ui.Column(c).Gap(4).Padding(8, 10).Radius(8).Background(p.SurfaceSub).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_accounts_field_account")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, m.FormatAccountDisplay(oa.Account)).FontSize(p.FS(11.5)).FontWeight(p.MonoFW(600)).Font(p.Mono()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
				uikit.RenderCopyIconButton(c, p, "live-acc-"+ag.Key, i18n.T("t_accounts_copy_account"), oa.Account, m.copyToClipboard)
			})
			if oa.DisplayName != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_accounts_field_nickname")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, m.FormatAccountDisplay(oa.DisplayName)).FontSize(p.FS(11)).TextColor(p.TextSecondary).Grow(1).SingleLine()
				})
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_accounts_field_provider")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, oa.Provider).FontSize(p.FS(11)).TextColor(p.TextSecondary).Grow(1).SingleLine()
				if !oa.ExpiresAt.IsZero() {
					expCol := p.Cyan
					if oa.Expired {
						expCol = p.Danger
					}
					ui.Text(c, i18n.Tf("t_accounts_field_expires_short", i18n.Args{"time": m.formatShortTime(oa.ExpiresAt.UnixMilli())})).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(expCol).Shrink(0).SingleLine()
				}
			})
			if oa.SourcePath != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_accounts_field_credential")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, oa.SourcePath).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).Grow(1).SingleLine()
					uikit.RenderCopyIconButton(c, p, "live-path-"+ag.Key, i18n.T("t_accounts_copy_cred_path"), oa.SourcePath, m.copyToClipboard)
				})
			}
		})

		// 底部动作行
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			if oa.Active && oa.CanSwitch {
				lbl := i18n.T("t_accounts_action_save_to_vault")
				if alreadySaved {
					lbl = i18n.T("t_accounts_action_update_snapshot")
				}
				if uikit.RenderPillButton(c, p, "cap-"+ag.Key, uikit.IconPlus, lbl, !alreadySaved) {
					m.captureAgentAccountAsync(ag, "")
				}
			} else {
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_accounts_status_read_only"))
			}
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "oa-cfg-"+ag.Key, uikit.IconEdit, i18n.T("t_accounts_action_config"), false) {
				if m.host != nil && m.host.Editor() != nil {
					_ = m.host.Editor().OpenAgentConfig(ag.Key, 0)
				}
			}
			if oa.SourcePath != "" {
				if uikit.RenderIconButton(c, p, "oa-dir-"+ag.Key, uikit.IconFolder, i18n.T("t_accounts_action_reveal_cred_tip"), false) {
					_ = registry.OpenInExplorer(oa.SourcePath)
				}
			}
		})
	})
}

func (m *Module) renderVaultAccountRow(c *ui.Context, p uikit.Palette, acc registry.SavedOAuthAccount) {
	isCurrent := m.isSavedAccountCurrentlyActive(acc)
	syncTargets := m.syncTargetEnvsForAccount(acc)

	row := ui.Row(c.Key("vacc-"+acc.ID)).Selectable().FillWidth().Padding(10, 14).Gap(10).AlignItems(ui.Center).Wrap()
	uikit.StyleCard(row, p, isCurrent, row.Hovered())

	row.Children(func() {
		uikit.RenderAgentIcon(c, p, acc.AgentID, 30)
		ui.Column(c).Grow(1).MinWidth(220).Gap(3).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
				ui.Text(c, m.FormatAccountDisplay(acc.Account)).FontSize(p.FS(13)).FontWeight(p.MonoFW(700)).Font(p.Mono()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
				uikit.RenderCopyIconButton(c, p, "vacc-cp-"+acc.ID, i18n.T("t_accounts_copy_account"), acc.Account, m.copyToClipboard)
				if acc.Note != "" {
					uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, acc.Note)
				}
				if acc.Plan != "" {
					uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, acc.Plan)
				}
				if isCurrent {
					uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_accounts_status_current_active"))
				}
				m.renderAccountExpiryWarningBadge(c, p, acc.ExpiresAt)
			})
			ui.Row(c).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
				ui.Text(c, firstNonEmpty(acc.AgentName, acc.AgentID)).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
				ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
					uikit.RenderOSIcon(c, p, m.resolveEnvOSFamily(acc.EnvID, acc.EnvLabel), 11, p.TextMuted)
					ui.Text(c, firstNonEmpty(acc.EnvLabel, acc.EnvID)).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
				})
				ui.Text(c, acc.Provider).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
				if !acc.ExpiresAt.IsZero() {
					ui.Text(c, i18n.Tf("t_accounts_vault_expires_at", i18n.Args{"time": m.formatDateTimeWithTZ(acc.ExpiresAt)})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
				}
				if !acc.LastUsedAt.IsZero() {
					ui.Text(c, i18n.Tf("t_accounts_vault_last_used", i18n.Args{"time": m.formatShortTime(acc.LastUsedAt.UnixMilli())})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
				}
			})
		})

		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			if isCurrent {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_accounts_status_activated"))
			} else {
				if uikit.RenderPrimaryAction(c, p, "sw-"+acc.ID, uikit.IconSwitch, i18n.T("t_accounts_action_switch_now")) {
					accCopy := acc
					m.OpenAccountSwitchGuardModal(accCopy)
				}
			}
			for _, tEnv := range syncTargets[:min(len(syncTargets), 2)] {
				envCopy := tEnv
				syncLbl := i18n.Tf("t_accounts_action_sync_to_env", i18n.Args{"env": shortEnvChipLabel(envCopy)})
				if uikit.RenderPillButton(c, p, "sync-"+acc.ID+"-"+envCopy.ID, uikit.IconSwitch, syncLbl, false) {
					m.syncAccountToEnvAsync(acc, envCopy)
				}
			}
			if uikit.RenderPillButton(c, p, "note-"+acc.ID, uikit.IconEdit, i18n.T("t_accounts_action_note"), false) {
				m.OpenAccountNoteModal(acc)
			}
			if uikit.RenderIconButton(c, p, "del-acc-"+acc.ID, uikit.IconTrash, i18n.T("t_accounts_action_remove_tip"), false) {
				accCopy := acc
				m.confirm(host.ConfirmSpec{
					Title: i18n.T("t_accounts_confirm_remove_title"),
					Message: i18n.Tf("t_accounts_confirm_remove_msg", i18n.Args{
						"agent":   accCopy.AgentName,
						"account": m.FormatAccountDisplay(accCopy.Account),
					}),
					ConfirmLabel: i18n.T("t_accounts_confirm_remove_ok"),
					Danger:       true,
					OnConfirm: func() {
						m.deleteSavedAccountAsync(accCopy)
					},
				})
			}
		})
	})
}

// renderAccountExpiryWarningBadge 渲染 Token 到期预警徽标（已过期红色、24h 内到期琥珀色）
func (m *Module) renderAccountExpiryWarningBadge(c *ui.Context, p uikit.Palette, expiresAt time.Time) {
	if expiresAt.IsZero() {
		return
	}
	now := time.Now().UTC()
	if now.After(expiresAt) {
		uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_accounts_badge_token_expired_red"))
		return
	}
	rem := expiresAt.Sub(now)
	if rem <= 24*time.Hour {
		hours := int(math.Ceil(rem.Hours()))
		if hours < 1 {
			hours = 1
		}
		uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_accounts_badge_token_expiring_24h", i18n.Args{"hours": hours}))
	}
}
