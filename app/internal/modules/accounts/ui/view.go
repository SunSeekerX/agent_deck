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
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type accountsFrameIndex struct {
	allSaved       []registry.SavedOAuthAccount
	liveAgents     []registry.DiscoveredAgent
	vaultItems     []registry.SavedOAuthAccount
	activeOAuthCnt int

	totalUnique    int
	catWindows     int
	catWSL         int
	catSSH         int
	exactEnvCounts map[string]int

	savedByFP      map[string]bool
	savedByAccount map[string]bool
	activeByFP     map[string]bool

	winEnv       *envscan.Environment
	wslList      []envscan.Environment
	sshList      []envscan.Environment
	syncableEnvs []envscan.Environment
	envOSFamily  map[string]string
}

func (idx *accountsFrameIndex) envCount(envFilter string) int {
	f := strings.ToLower(strings.TrimSpace(envFilter))
	switch f {
	case "", "all":
		return idx.totalUnique
	case "windows":
		return idx.catWindows
	case "wsl":
		return idx.catWSL
	case "ssh":
		return idx.catSSH
	default:
		return idx.exactEnvCounts[f]
	}
}

func (idx *accountsFrameIndex) isAgentSaved(ag registry.DiscoveredAgent) bool {
	if ag.OAuth == nil {
		return false
	}
	if ag.OAuth.Fingerprint != "" && idx.savedByFP[ag.Spec.ID+"\x00"+ag.Env.ID+"\x00"+ag.OAuth.Fingerprint] {
		return true
	}
	return idx.savedByAccount[ag.Spec.ID+"\x00"+ag.Env.ID+"\x00"+strings.ToLower(ag.OAuth.Account)]
}

func (idx *accountsFrameIndex) isSavedActive(acc registry.SavedOAuthAccount) bool {
	return acc.Fingerprint != "" && idx.activeByFP[acc.AgentID+"\x00"+acc.EnvID+"\x00"+acc.Fingerprint]
}

func (idx *accountsFrameIndex) osFamily(m *Module, envID, envLabel string) string {
	id := strings.ToLower(strings.TrimSpace(envID))
	if fam, ok := idx.envOSFamily[id]; ok {
		return fam
	}
	return m.resolveEnvOSFamily(envID, envLabel)
}

func (m *Module) buildAccountsFrameIndex() accountsFrameIndex {
	allAgents := m.agents()
	allSaved := m.savedAccounts()
	envs := m.environments()
	q := m.activeQuery()

	idx := accountsFrameIndex{
		allSaved:       allSaved,
		exactEnvCounts: make(map[string]int, len(envs)+2),
		savedByFP:      make(map[string]bool, len(allSaved)),
		savedByAccount: make(map[string]bool, len(allSaved)),
		activeByFP:     make(map[string]bool, len(allAgents)),
		envOSFamily:    make(map[string]string, len(envs)+3),
	}

	seen := make(map[string]struct{}, len(allAgents)+len(allSaved))
	recordUnique := func(envID, agentID, fp, account string) {
		normEnv := strings.ToLower(strings.TrimSpace(envID))
		id := strings.ToLower(strings.TrimSpace(fp))
		if id == "" {
			id = strings.ToLower(strings.TrimSpace(account))
		}
		key := normEnv + "|" + strings.ToLower(strings.TrimSpace(agentID)) + "|" + id
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		idx.totalUnique++
		idx.exactEnvCounts[normEnv]++
		switch {
		case strings.HasPrefix(normEnv, "wsl:"):
			idx.catWSL++
		case strings.HasPrefix(normEnv, "ssh:"):
			idx.catSSH++
		default:
			idx.catWindows++
		}
	}

	idx.liveAgents = make([]registry.DiscoveredAgent, 0, len(allAgents))
	for _, ag := range allAgents {
		if ag.OAuth != nil && ag.OAuth.Active {
			if ag.Installed {
				idx.activeOAuthCnt++
			}
			if ag.OAuth.Fingerprint != "" {
				idx.activeByFP[ag.Spec.ID+"\x00"+ag.Env.ID+"\x00"+ag.OAuth.Fingerprint] = true
			}
		}
		if !ag.Installed || ag.OAuth == nil {
			continue
		}
		recordUnique(ag.Env.ID, ag.Spec.ID, ag.OAuth.Fingerprint, ag.OAuth.Account)
		if !matchesEnvFilter(ag.Env.ID, m.envFilter) {
			continue
		}
		if !matchesAccountAgentFilter(ag.Spec.ID, m.agentFilter) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(ag.Spec.Name + " " + ag.Spec.ID + " " + ag.Spec.Description + " " + agentSpecDesc(ag.Spec) + " " + ag.Env.Label + " " +
				ag.OAuth.Provider + " " + ag.OAuth.Account + " " + ag.OAuth.DisplayName + " " + ag.OAuth.Plan + " " + ag.OAuth.SourcePath)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		idx.liveAgents = append(idx.liveAgents, ag)
	}

	idx.vaultItems = make([]registry.SavedOAuthAccount, 0, len(allSaved))
	for _, acc := range allSaved {
		if acc.Fingerprint != "" {
			idx.savedByFP[acc.AgentID+"\x00"+acc.EnvID+"\x00"+acc.Fingerprint] = true
		}
		idx.savedByAccount[acc.AgentID+"\x00"+acc.EnvID+"\x00"+strings.ToLower(acc.Account)] = true
		recordUnique(acc.EnvID, acc.AgentID, acc.Fingerprint, acc.Account)
		if !matchesEnvFilter(acc.EnvID, m.envFilter) {
			continue
		}
		if !matchesAccountAgentFilter(acc.AgentID, m.agentFilter) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(acc.AgentName + " " + acc.AgentID + " " + acc.EnvLabel + " " +
				acc.Provider + " " + acc.Account + " " + acc.DisplayName + " " + acc.Plan + " " + acc.Note)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		idx.vaultItems = append(idx.vaultItems, acc)
	}

	idx.envOSFamily["wsl"] = "linux"
	idx.envOSFamily["ssh"] = "linux"
	winOSFam := ""
	idx.syncableEnvs = make([]envscan.Environment, 0, len(envs))
	for i := range envs {
		env := envs[i]
		fam := env.OSFamily
		if fam == "" {
			fam, _ = envscan.ResolveOSInfo(env.Kind, env.Distro, env.ID, env.Label, envscan.OSReleaseInfo{})
		}
		idx.envOSFamily[strings.ToLower(strings.TrimSpace(env.ID))] = fam
		if env.Kind != envscan.KindSSH && strings.TrimSpace(env.HomeDir) != "" {
			idx.syncableEnvs = append(idx.syncableEnvs, env)
		}
		switch env.Kind {
		case envscan.KindWindows:
			if idx.winEnv == nil {
				cp := env
				idx.winEnv = &cp
			}
			if winOSFam == "" && env.OSFamily != "" {
				winOSFam = env.OSFamily
			}
		case envscan.KindWSL:
			idx.wslList = append(idx.wslList, env)
		case envscan.KindSSH:
			idx.sshList = append(idx.sshList, env)
		}
	}
	if _, exists := idx.envOSFamily["windows"]; !exists {
		if winOSFam != "" {
			idx.envOSFamily["windows"] = winOSFam
		} else {
			idx.envOSFamily["windows"] = "windows10"
		}
	}
	return idx
}

type accountsViewKey struct {
	listRev     uint64
	envFilter   string
	agentFilter string
	privacyMask bool
	query       string
	savedCount  int
	agentCount  int
}

// Render 实现 host.Feature，渲染 OAuth 多账号管理与切号库主视图
func (m *Module) Render(p uikit.Palette) {
	makeKey := func() accountsViewKey {
		m.listRev.Track()
		uikit.TrackQuery()
		return accountsViewKey{
			listRev:     m.listRev.Peek(),
			envFilter:   m.envFilter,
			agentFilter: m.agentFilter,
			privacyMask: m.privacyMask,
			query:       m.activeQuery(),
			savedCount:  len(m.savedAccounts()),
			agentCount:  len(m.agents()),
		}
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(12, 16), s.Gap(12)).Children(func() {
		// 顶部总控横幅 + 双行正交筛选区（按精确语义 Key 刷新，无关 BumpUI 零重建）
		ui.DynamicOn(makeKey, func(_ accountsViewKey) {
			idx := m.buildAccountsFrameIndex()
			liveAgents := idx.liveAgents
			vaultItems := idx.vaultItems
			allSaved := idx.allSaved

			ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.NoShrink(true)).Children(func() {
				// 顶部总控横幅（含隐私打码开关、加密导入导出、一键收藏全部与刷新）
				banner := ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(10), s.Align(s.Center), s.Wrap(true))
				uikit.StyleCard(banner, p, false, false).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
							ui.Text(i18n.T("t_accounts_banner_title")).Style(s.FontSize(p.FS(14.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_accounts_banner_signed_in_count", i18n.Args{"count": idx.activeOAuthCnt}))
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_accounts_banner_vault_count", i18n.Args{"count": len(allSaved)}))
						})
						ui.Text(i18n.T("t_accounts_banner_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						maskLabel := i18n.T("t_accounts_action_privacy_mask")
						if m.privacyMask {
							maskLabel = i18n.T("t_accounts_action_privacy_masked")
						}
						uikit.RenderPillButton(p, "acc-privacy", uikit.IconShield, maskLabel, m.privacyMask, func() {
							m.TogglePrivacyMask()
						})

						uikit.RenderPillButton(p, "acc-vault-exp", uikit.IconDownload, i18n.T("t_accounts_action_export_vault"), false, func() {
							m.OpenVaultCryptoModal(0)
						})

						uikit.RenderPillButton(p, "acc-vault-imp", uikit.IconUpload, i18n.T("t_accounts_action_import_vault"), false, func() {
							m.OpenVaultCryptoModal(1)
						})

						uikit.RenderPillButton(p, "acc-refresh", uikit.IconRefresh, i18n.T("t_accounts_action_rescan"), false, func() {
							if m.host != nil {
								m.host.RefreshAll()
							}
							uikit.MarkScopedUpdate()
						})

						uikit.RenderPrimaryAction(p, "acc-capture-all", uikit.IconPlus, i18n.T("t_accounts_action_save_all"), func() {
							m.captureAllActiveAccountsAsync()
							m.bumpList()
						})
					})
				})

				// 双行正交筛选区：第 1 行系统/环境筛选（Windows / WSL / SSH），第 2 行按 Agent 筛选
				ui.Column().Style(s.Gap(6)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_accounts_sysfilter_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
						curEnv := firstNonEmpty(m.envFilter, "all")
						m.renderSystemFilterChip(p, &idx, "accsys-all", "all",
							i18n.Tf("t_accounts_sysfilter_all", i18n.Args{"count": idx.envCount("all")}), curEnv == "all", func() {
								m.envFilter = "all"
								m.bumpList()
							})

						winEnv := idx.winEnv
						wslList := idx.wslList
						sshList := idx.sshList

						winCnt := idx.envCount("windows")
						if winEnv != nil || winCnt > 0 {
							winID := "windows"
							winLbl := i18n.Tf("t_accounts_sysfilter_windows", i18n.Args{"count": winCnt})
							if winEnv != nil {
								winID = winEnv.ID
								winLbl = fmt.Sprintf("%s (%d)", shortEnvChipLabel(*winEnv), winCnt)
							}
							winActive := curEnv == "windows" || (winEnv != nil && curEnv == winEnv.ID)
							m.renderSystemFilterChip(p, &idx, "accsys-win", winID, winLbl, winActive, func() {
								m.envFilter = winID
								m.bumpList()
							})
						}

						if len(wslList) == 1 {
							we := wslList[0]
							cnt := idx.envCount(we.ID)
							lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
							active := curEnv == we.ID || curEnv == "wsl"
							m.renderSystemFilterChip(p, &idx, "accsys-"+we.ID, we.ID, lbl, active, func() {
								m.envFilter = we.ID
								m.bumpList()
							})
						} else if len(wslList) > 1 {
							wslTotal := idx.envCount("wsl")
							m.renderSystemFilterChip(p, &idx, "accsys-wsl-all", "wsl",
								i18n.Tf("t_accounts_sysfilter_wsl_all", i18n.Args{"count": wslTotal}), curEnv == "wsl", func() {
									m.envFilter = "wsl"
									m.bumpList()
								})
							shown := 0
							for _, we := range wslList {
								cnt := idx.envCount(we.ID)
								if cnt == 0 && curEnv != we.ID {
									continue
								}
								if shown >= 3 && curEnv != we.ID {
									continue
								}
								shown++
								weID := we.ID
								lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
								m.renderSystemFilterChip(p, &idx, "accsys-"+weID, weID, lbl, curEnv == weID, func() {
									m.envFilter = weID
									m.bumpList()
								})
							}
						}

						sshCnt := idx.envCount("ssh")
						if len(sshList) > 0 || sshCnt > 0 {
							sshActive := curEnv == "ssh" || strings.HasPrefix(strings.ToLower(curEnv), "ssh:")
							m.renderSystemFilterChip(p, &idx, "accsys-ssh", "ssh",
								i18n.Tf("t_accounts_sysfilter_ssh", i18n.Args{"count": sshCnt}), sshActive, func() {
									m.envFilter = "ssh"
									m.bumpList()
								})
						}
					})

					// 按 Agent 维度筛选芯片条
					ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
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
							chCopy := ch
							uikit.RenderAgentChip(p, "accf-"+chCopy.id, chCopy.id, chCopy.label, m.agentFilter == chCopy.id, func() {
								m.agentFilter = chCopy.id
								m.bumpList()
							})
						}
						ui.Spacer()
						ui.Text(i18n.Tf("t_accounts_filter_summary", i18n.Args{"live": len(liveAgents), "saved": len(vaultItems)})).
							Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
					})
				})
			})
		})

		// ScrollView 挂载在 DynamicOn 外部只挂载一次，滚距永不回顶
		ui.ScrollView().Key("accounts-main-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(makeKey, func(_ accountsViewKey) {
				idx := m.buildAccountsFrameIndex()
				liveAgents := idx.liveAgents
				vaultItems := idx.vaultItems

				ui.Column().Style(s.Gap(14), s.Padding(0, 2, 16, 0)).Children(func() {
					renderVaultSection := func() {
						ui.Column().Style(s.Gap(8)).Children(func() {
							ui.Row().Selectable().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
								ui.Text(i18n.T("t_accounts_vault_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tn("t_accounts_vault_count", len(vaultItems), nil))
								ui.Text(i18n.T("t_accounts_vault_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
							})
							if len(vaultItems) == 0 {
								ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(16, 16), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Gap(6), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									ui.Icon(uikit.IconSwitch).Style(uikit.SizeAttr(22, 22), s.TextColor(p.TextMuted))
									ui.Text(i18n.T("t_accounts_vault_empty_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
									ui.Text(i18n.T("t_accounts_vault_empty_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
								})
							} else {
								ui.Column().Style(s.Gap(7)).Children(func() {
									for _, acc := range vaultItems {
										m.renderVaultAccountRow(p, &idx, acc)
									}
								})
							}
						})
					}

					renderLiveSection := func() {
						ui.Column().Style(s.Gap(8)).Children(func() {
							ui.Row().Selectable().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
								ui.Text(i18n.T("t_accounts_live_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tn("t_accounts_live_count", len(liveAgents), nil))
							})
							if len(liveAgents) == 0 {
								ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(14, 16), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Gap(8)).Children(func() {
									ui.Icon(uikit.IconUser).Style(uikit.SizeAttr(18, 18), s.TextColor(p.TextMuted), s.NoShrink(true))
									ui.Text(i18n.T("t_accounts_live_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
								})
							} else {
								ui.Row().Style(s.Wrap(true), s.Gap(10)).Children(func() {
									for _, ag := range liveAgents {
										m.renderLiveOAuthCard(p, &idx, ag)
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
	})
}

func (m *Module) renderSystemFilterChip(p uikit.Palette, idx *accountsFrameIndex, key, envID, label string, active bool, onClick func()) {
	attrs := []s.Attr{
		s.Height(26), s.Padding(0, 9), s.Radius(99), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.BorderWidth(1),
	}
	if active {
		attrs = append(attrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
	} else {
		attrs = append(attrs,
			s.Background(p.Card), s.BorderColor(p.Border),
			s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong)),
		)
	}
	btn := ui.ButtonBase().Key(key).Style(attrs...).Label(label)
	fg := p.TextSecondary
	weight := 500
	if active {
		fg = p.Accent
		weight = 600
	}
	btn.Children(func() {
		if envID == "" || envID == "all" {
			ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(12, 12), s.TextColor(fg), s.NoShrink(true))
		} else {
			uikit.RenderOSIcon(p, idx.osFamily(m, envID, label), 12, fg)
		}

		ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(weight))), s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
}

func (m *Module) renderLiveOAuthCard(p uikit.Palette, idx *accountsFrameIndex, ag registry.DiscoveredAgent) {
	oa := ag.OAuth
	if oa == nil {
		return
	}
	alreadySaved := idx.isAgentSaved(ag)

	card := ui.Column().Key("live-oa-"+ag.Key).Selectable().Style(s.Width(332), s.Padding(12, 14), s.Gap(8))
	uikit.StyleCard(card, p, false, false)
	if p.CardBlurRadius == 0 && p.CardGradTop.A == 0 {
		card.Style(s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)))
	} else {
		card.Style(s.Hover(s.BorderColor(p.BorderStrong)))
	}

	card.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(9)).Children(func() {
			uikit.RenderAgentIcon(p, ag.Spec.ID, 32)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

					ui.Text(ag.Spec.Name).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
					if oa.Plan != "" {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, oa.Plan)
					}
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					uikit.RenderOSIcon(p, idx.osFamily(m, ag.Env.ID, ag.Env.Label), 11, p.TextMuted)

					ui.Text(ag.Env.Label).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
				})
			})
			switch {
			case !oa.Active:
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_accounts_status_history"))
			case oa.Expired:
				uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_accounts_badge_token_expired_red"))
			case !oa.ExpiresAt.IsZero() && time.Until(oa.ExpiresAt) <= 24*time.Hour:
				m.renderAccountExpiryWarningBadge(p, oa.ExpiresAt)
			default:
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_accounts_status_active"))
			}
		})

		// 账号详情信息块

		ui.Column().Style(s.Gap(4), s.Padding(8, 10), s.Radius(8), s.Background(p.SurfaceSub)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

				ui.Text(i18n.T("t_accounts_field_account")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

				ui.Text(m.FormatAccountDisplay(oa.Account)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.MonoFW(600))), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
				uikit.RenderCopyIconButton(p, "live-acc-"+ag.Key, i18n.T("t_accounts_copy_account"), oa.Account, m.copyToClipboard)
			})
			if oa.DisplayName != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

					ui.Text(i18n.T("t_accounts_field_nickname")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

					ui.Text(m.FormatAccountDisplay(oa.DisplayName)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
				})
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

				ui.Text(i18n.T("t_accounts_field_provider")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

				ui.Text(oa.Provider).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
				if !oa.ExpiresAt.IsZero() {
					expCol := p.Cyan
					if oa.Expired {
						expCol = p.Danger
					}

					ui.Text(i18n.Tf("t_accounts_field_expires_short", i18n.Args{"time": m.formatShortTime(oa.ExpiresAt.UnixMilli())})).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(expCol), s.NoShrink(true), s.SingleLine(true))
				}
			})
			if oa.SourcePath != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

					ui.Text(i18n.T("t_accounts_field_credential")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

					ui.Text(oa.SourcePath).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
					uikit.RenderCopyIconButton(p, "live-path-"+ag.Key, i18n.T("t_accounts_copy_cred_path"), oa.SourcePath, m.copyToClipboard)
				})
			}
		})

		// 底部动作行
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			if oa.Active && oa.CanSwitch {
				lbl := i18n.T("t_accounts_action_save_to_vault")
				if alreadySaved {
					lbl = i18n.T("t_accounts_action_update_snapshot")
				}
				uikit.RenderPillButton(p, "cap-"+ag.Key, uikit.IconPlus, lbl, !alreadySaved, func() {
					m.captureAgentAccountAsync(ag, "")
				})

			} else {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_accounts_status_read_only"))
			}
			ui.Spacer()
			uikit.RenderPillButton(p, "oa-cfg-"+ag.Key, uikit.IconEdit, i18n.T("t_accounts_action_config"), false, func() {
				if m.host != nil && m.host.Editor() != nil {
					_ = m.host.Editor().OpenAgentConfig(ag.Key, 0)
				}
			})

			if oa.SourcePath != "" {
				uikit.RenderIconButton(p, "oa-dir-"+ag.Key, uikit.IconFolder, i18n.T("t_accounts_action_reveal_cred_tip"), false, func() {
					_ = registry.OpenInExplorer(oa.SourcePath)
				})

			}
		})
	})
}

func (m *Module) renderVaultAccountRow(p uikit.Palette, idx *accountsFrameIndex, acc registry.SavedOAuthAccount) {
	isCurrent := idx.isSavedActive(acc)

	row := ui.Row().Key("vacc-"+acc.ID).Selectable().Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(10), s.Align(s.Center), s.Wrap(true))
	uikit.StyleCard(row, p, isCurrent, false)
	if !isCurrent {
		if p.CardBlurRadius == 0 && p.CardGradTop.A == 0 {
			row.Style(s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)))
		} else {
			row.Style(s.Hover(s.BorderColor(p.BorderStrong)))
		}
	}

	row.Children(func() {
		uikit.RenderAgentIcon(p, acc.AgentID, 30)
		ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

				ui.Text(m.FormatAccountDisplay(acc.Account)).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.MonoFW(700))), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
				uikit.RenderCopyIconButton(p, "vacc-cp-"+acc.ID, i18n.T("t_accounts_copy_account"), acc.Account, m.copyToClipboard)
				if acc.Note != "" {
					uikit.RenderBadge(p, p.AccentSoft, p.Accent, acc.Note)
				}
				if acc.Plan != "" {
					uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, acc.Plan)
				}
				if isCurrent {
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_accounts_status_current_active"))
				}
				m.renderAccountExpiryWarningBadge(p, acc.ExpiresAt)
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {

				ui.Text(firstNonEmpty(acc.AgentName, acc.AgentID)).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.SingleLine(true))
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					uikit.RenderOSIcon(p, idx.osFamily(m, acc.EnvID, acc.EnvLabel), 11, p.TextMuted)

					ui.Text(firstNonEmpty(acc.EnvLabel, acc.EnvID)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
				})

				ui.Text(acc.Provider).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
				if !acc.ExpiresAt.IsZero() {

					ui.Text(i18n.Tf("t_accounts_vault_expires_at", i18n.Args{"time": m.formatDateTimeWithTZ(acc.ExpiresAt)})).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
				}
				if !acc.LastUsedAt.IsZero() {

					ui.Text(i18n.Tf("t_accounts_vault_last_used", i18n.Args{"time": m.formatShortTime(acc.LastUsedAt.UnixMilli())})).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
				}
			})
		})

		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			if isCurrent {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_accounts_status_activated"))
			} else {
				uikit.RenderPrimaryAction(p, "sw-"+acc.ID, uikit.IconSwitch, i18n.T("t_accounts_action_switch_now"), func() {
					accCopy := acc
					m.OpenAccountSwitchGuardModal(accCopy)
				})

			}
			syncShown := 0
			accEnvTrim := strings.TrimSpace(acc.EnvID)
			for _, tEnv := range idx.syncableEnvs {
				if strings.EqualFold(strings.TrimSpace(tEnv.ID), accEnvTrim) {
					continue
				}
				envCopy := tEnv
				syncLbl := i18n.Tf("t_accounts_action_sync_to_env", i18n.Args{"env": shortEnvChipLabel(envCopy)})
				uikit.RenderPillButton(p, "sync-"+acc.ID+"-"+envCopy.ID, uikit.IconSwitch, syncLbl, false, func() {
					m.syncAccountToEnvAsync(acc, envCopy)
				})

				syncShown++
				if syncShown >= 2 {
					break
				}
			}
			uikit.RenderPillButton(p, "note-"+acc.ID, uikit.IconEdit, i18n.T("t_accounts_action_note"), false, func() {
				m.OpenAccountNoteModal(acc)
			})

			uikit.RenderIconButton(p, "del-acc-"+acc.ID, uikit.IconTrash, i18n.T("t_accounts_action_remove_tip"), false, func() {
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
			})

		})
	})
}

// renderAccountExpiryWarningBadge 渲染 Token 到期预警徽标（已过期红色、24h 内到期琥珀色）
func (m *Module) renderAccountExpiryWarningBadge(p uikit.Palette, expiresAt time.Time) {
	if expiresAt.IsZero() {
		return
	}
	now := time.Now().UTC()
	if now.After(expiresAt) {
		uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_accounts_badge_token_expired_red"))
		return
	}
	rem := expiresAt.Sub(now)
	if rem <= 24*time.Hour {
		hours := int(math.Ceil(rem.Hours()))
		if hours < 1 {
			hours = 1
		}
		uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_accounts_badge_token_expiring_24h", i18n.Args{"hours": hours}))
	}
}
