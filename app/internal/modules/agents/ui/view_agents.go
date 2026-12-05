package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

func matchesAgentFormFilter(ag registry.DiscoveredAgent, form string) bool {
	k := ag.EffectiveInstallKind()
	switch strings.ToLower(strings.TrimSpace(form)) {
	case "", "all":
		return true
	case "app":
		return k == registry.InstallKindDesktop || k == registry.InstallKindIDE || k == registry.InstallKindHybrid
	case "cli":
		return k == registry.InstallKindCLI || k == registry.InstallKindHybrid
	case "ext":
		return k == registry.InstallKindExtension
	default:
		return true
	}
}

func (m *Module) resetAgentFilters() {
	m.agentEnvFilter = "all"
	m.agentFilter = "all"
	m.agentFormFilter = "all"
	m.agentCoreOnly = false
	m.agentRunningOnly = false
	m.agentUpdatableOnly = false
	m.setQuery("")
}

func (m *Module) hasActiveAgentFilters() bool {
	return m.agentEnvFilter != "all" ||
		(m.agentFormFilter != "" && m.agentFormFilter != "all") ||
		m.agentCoreOnly ||
		m.agentRunningOnly ||
		m.agentUpdatableOnly ||
		(m.agentFilter != "" && m.agentFilter != "all") ||
		strings.TrimSpace(m.query()) != ""
}

// FilteredAgents 按系统环境、安装形态、主力/运行中/可更新与搜索词返回正交筛选后的已检出 Agent 列表。
func (m *Module) FilteredAgents() []registry.DiscoveredAgent {
	q := strings.ToLower(strings.TrimSpace(m.query()))
	if m.host != nil && m.host.ActiveModule() != host.ModuleAgents {
		q = ""
	}
	out := make([]registry.DiscoveredAgent, 0, len(m.agents))
	for _, ag := range m.agents {
		if !ag.Installed {
			continue
		}
		if !matchesEnvFilter(ag.Env.ID, m.agentEnvFilter) {
			continue
		}
		if !matchesAgentFormFilter(ag, m.agentFormFilter) {
			continue
		}
		if m.agentCoreOnly && ag.Spec.Tier != registry.TierCore {
			continue
		}
		if m.agentRunningOnly && !ag.Running {
			continue
		}
		if m.agentUpdatableOnly {
			if info, ok := m.versionInfoForAgent(ag); !ok || !info.HasUpdate {
				continue
			}
		}
		switch m.agentFilter {
		case "core":
			if ag.Spec.Tier != registry.TierCore {
				continue
			}
		case "running":
			if !ag.Running {
				continue
			}
		case "windows":
			if ag.Env.Kind != envscan.KindWindows {
				continue
			}
		case "wsl":
			if ag.Env.Kind != envscan.KindWSL {
				continue
			}
		case "ssh":
			if ag.Env.Kind != envscan.KindSSH {
				continue
			}
		}
		if q != "" {
			oaText := ""
			if ag.OAuth != nil {
				oaText = " " + ag.OAuth.Provider + " " + ag.OAuth.Account + " " + ag.OAuth.DisplayName + " " + ag.OAuth.Plan
			}
			var fileLabels strings.Builder
			for _, f := range ag.Files {
				fileLabels.WriteByte(' ')
				fileLabels.WriteString(f.Spec.Label)
				fileLabels.WriteByte(' ')
				fileLabels.WriteString(agentsSpecFileLabel(ag.Spec.ID, f.Spec))
			}
			authInfo := m.agentAuthInfoEffective(ag)
			hay := strings.ToLower(ag.Spec.Name + " " + ag.Spec.ID + " " + ag.Spec.Vendor + " " +
				ag.Spec.Description + " " + agentsSpecDesc(ag.Spec) + " " +
				ag.Spec.ReloadHint + " " + agentsSpecReloadHint(ag.Spec) + " " +
				reloadKindShort(ag.Spec.ReloadKind) + " " +
				installKindBadgeText(ag) + " " + string(ag.EffectiveInstallKind()) + " " +
				authInfo.ProtocolCode + " " + authInfo.ProtocolLabel + " " + authInfo.ProtocolWirePath + " " +
				ag.AppDisplayName + " " + ag.ActiveProfile + " " +
				ag.Visual.Model + " " + ag.Visual.BaseURL + " " + ag.PrimaryConfigPath + " " + ag.Env.Label + oaText + fileLabels.String())
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, ag)
	}
	return out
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

func (m *Module) renderAgentsModule(c *ui.Context, p uikit.Palette) {
	items := m.FilteredAgents()
	installedTotal := m.installedAgentCount()

	var inEnvTotal, inEnvApp, inEnvCLI, inEnvExt, inEnvCore, inEnvRunning, inEnvUpdatable int
	for _, ag := range m.agents {
		if !ag.Installed || !matchesEnvFilter(ag.Env.ID, m.agentEnvFilter) {
			continue
		}
		inEnvTotal++
		if matchesAgentFormFilter(ag, "app") {
			inEnvApp++
		}
		if matchesAgentFormFilter(ag, "cli") {
			inEnvCLI++
		}
		if matchesAgentFormFilter(ag, "ext") {
			inEnvExt++
		}
		if ag.Spec.Tier == registry.TierCore {
			inEnvCore++
		}
		if ag.Running {
			inEnvRunning++
		}
		if info, ok := m.versionInfoForAgent(ag); ok && info.HasUpdate {
			inEnvUpdatable++
		}
	}

	ui.Column(c).Grow(1).MinHeight(0).Padding(12, 16).Gap(10).Children(func() {
		m.renderPendingReloadBanner(c, p)
		ui.Column(c).Gap(6).Children(func() {
			// 第 1 行：系统/环境筛选 + 版本检查 + 自定义配置 + 支持的 Agent 目录入口
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_agents_sysfilter_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
				if m.renderSystemFilterChip(c, p, "sys-all", "all",
					i18n.Tf("t_agents_sysfilter_all", i18n.Args{"count": installedTotal}), m.agentEnvFilter == "all") {
					m.agentEnvFilter = "all"
					m.agentFilter = "all"
					m.trackFeature(telemetry.CategoryClick, "agents.filter.system", string(host.ModuleAgents), map[string]string{"env": "all"})
				}

				envs := m.environments()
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

				if winEnv != nil || m.agentCountInEnv("windows") > 0 {
					winCnt := m.agentCountInEnv("windows")
					winID := "windows"
					winLbl := i18n.Tf("t_agents_sysfilter_windows", i18n.Args{"count": winCnt})
					if winEnv != nil {
						winID = winEnv.ID
						winLbl = fmt.Sprintf("%s (%d)", shortEnvChipLabel(*winEnv), winCnt)
					}
					winActive := m.agentEnvFilter == "windows" || (winEnv != nil && m.agentEnvFilter == winEnv.ID)
					if m.renderSystemFilterChip(c, p, "sys-win", winID, winLbl, winActive) {
						m.agentEnvFilter = winID
						m.agentFilter = "all"
						m.trackFeature(telemetry.CategoryClick, "agents.filter.system", string(host.ModuleAgents), map[string]string{"env": "windows"})
					}
				}

				if len(wslList) == 1 {
					we := wslList[0]
					cnt := m.agentCountInEnv(we.ID)
					lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
					active := m.agentEnvFilter == we.ID || m.agentEnvFilter == "wsl"
					if m.renderSystemFilterChip(c, p, "sys-"+we.ID, we.ID, lbl, active) {
						m.agentEnvFilter = we.ID
						m.agentFilter = "all"
						m.trackFeature(telemetry.CategoryClick, "agents.filter.system", string(host.ModuleAgents), map[string]string{"env": "wsl"})
					}
				} else if len(wslList) > 1 {
					wslTotal := m.agentCountInEnv("wsl")
					if m.renderSystemFilterChip(c, p, "sys-wsl-all", "wsl",
						i18n.Tf("t_agents_sysfilter_all_wsl", i18n.Args{"count": wslTotal}), m.agentEnvFilter == "wsl") {
						m.agentEnvFilter = "wsl"
						m.agentFilter = "all"
					}
					shown := 0
					for _, we := range wslList {
						cnt := m.agentCountInEnv(we.ID)
						if cnt == 0 && m.agentEnvFilter != we.ID {
							continue
						}
						if shown >= 3 && m.agentEnvFilter != we.ID {
							continue
						}
						shown++
						lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
						if m.renderSystemFilterChip(c, p, "sys-"+we.ID, we.ID, lbl, m.agentEnvFilter == we.ID) {
							m.agentEnvFilter = we.ID
							m.agentFilter = "all"
						}
					}
				}

				if len(sshList) > 0 || m.agentCountInEnv("ssh") > 0 {
					sshCnt := m.agentCountInEnv("ssh")
					sshActive := m.agentEnvFilter == "ssh" || strings.HasPrefix(strings.ToLower(m.agentEnvFilter), "ssh:")
					if m.renderSystemFilterChip(c, p, "sys-ssh", "ssh",
						i18n.Tf("t_agents_sysfilter_ssh", i18n.Args{"count": sshCnt}), sshActive) {
						m.agentEnvFilter = "ssh"
						m.agentFilter = "all"
					}
				}

				ui.Spacer(c)
				ui.Text(c, i18n.Tn("t_agents_showing_count", len(items), nil)).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
				verBtnLbl := i18n.T("t_agents_ver_check_btn")
				if m.agentVersionChecking {
					verBtnLbl = i18n.T("t_agents_ver_checking")
				}
				if uikit.RenderPillButton(c, p, "agents-check-ver", uikit.IconRefresh, verBtnLbl, m.agentVersionChecking) {
					m.checkAgentVersionsAsync(true, false)
				}
				if uikit.RenderPillButton(c, p, "agents-custom-cfg", uikit.IconSliders, i18n.T("t_custom_cfg_modal_title"), false) {
					m.OpenCustomConfigModal(-1)
				}
				if uikit.RenderPillButton(c, p, "goto-supported", uikit.IconLayers, i18n.Tf("t_agents_action_supported_catalog", i18n.Args{"count": len(registry.Catalog())}), false) {
					if m.host != nil {
						m.host.Navigate(host.ModuleSupported, nil)
					}
				}
			})

			// 第 2 行：安装形态 + 主力/运行中/可更新正交筛选
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_agents_formfilter_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
				formChips := []struct {
					id    string
					label string
				}{
					{"all", i18n.Tf("t_agents_formfilter_all", i18n.Args{"count": inEnvTotal})},
					{"app", i18n.Tf("t_agents_formfilter_app", i18n.Args{"count": inEnvApp})},
					{"cli", i18n.Tf("t_agents_formfilter_cli", i18n.Args{"count": inEnvCLI})},
					{"ext", i18n.Tf("t_agents_formfilter_ext", i18n.Args{"count": inEnvExt})},
				}
				curForm := firstNonEmpty(m.agentFormFilter, "all")
				for _, fc := range formChips {
					if uikit.RenderToggleChip(c, p, "ff-"+fc.id, fc.label, curForm == fc.id) {
						m.agentFormFilter = fc.id
						m.trackFeature(telemetry.CategoryClick, "agents.filter.form", string(host.ModuleAgents), map[string]string{"form": fc.id})
					}
				}

				ui.Box(c).Width(1).Height(14).Background(p.Divider).Shrink(0)

				if uikit.RenderToggleChip(c, p, "ft-core",
					i18n.Tf("t_agents_formfilter_core", i18n.Args{"count": inEnvCore}), m.agentCoreOnly) {
					m.agentCoreOnly = !m.agentCoreOnly
				}
				if uikit.RenderToggleChip(c, p, "ft-run",
					i18n.Tf("t_agents_formfilter_running", i18n.Args{"count": inEnvRunning}), m.agentRunningOnly) {
					m.agentRunningOnly = !m.agentRunningOnly
				}
				if inEnvUpdatable > 0 || m.agentUpdatableOnly {
					if uikit.RenderToggleChip(c, p, "ft-upd",
						i18n.Tf("t_agents_ver_filter_updatable", i18n.Args{"count": inEnvUpdatable}), m.agentUpdatableOnly) {
						m.agentUpdatableOnly = !m.agentUpdatableOnly
					}
				}
				if m.hasActiveAgentFilters() {
					if uikit.RenderPillButton(c, p, "ft-reset", uikit.IconRefresh, i18n.T("t_agents_formfilter_reset"), false) {
						m.resetAgentFilters()
					}
				}
			})
		})

		if len(items) == 0 {
			ui.Column(c).Selectable().Grow(1).Center().Gap(10).Children(func() {
				if m.scanning {
					ui.Icon(c, uikit.IconRefresh).Size(28, 28).TextColor(p.Accent)
					ui.Text(c, i18n.T("t_agents_scanning_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text)
					ui.Text(c, firstNonEmpty(m.scanStage, i18n.Tf("t_agents_scanning_desc", i18n.Args{"count": len(registry.Catalog())}))).FontSize(p.FS(12)).TextColor(p.TextSecondary)
					return
				}
				ui.Icon(c, uikit.IconAgents).Size(28, 28).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_agents_empty_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(600)).TextColor(p.Text)
				ui.Text(c, i18n.Tf("t_agents_empty_desc", i18n.Args{"count": len(registry.Catalog())})).FontSize(p.FS(12)).TextColor(p.TextMuted)
				ui.Row(c).Gap(8).Wrap().Children(func() {
					if uikit.RenderPrimaryAction(c, p, "empty-supported", uikit.IconLayers, i18n.Tf("t_agents_empty_view_supported", i18n.Args{"count": len(registry.Catalog())})) {
						if m.host != nil {
							m.host.Navigate(host.ModuleSupported, nil)
						}
					}
					if m.hasActiveAgentFilters() {
						if uikit.RenderPillButton(c, p, "empty-reset", uikit.IconRefresh, i18n.T("t_agents_empty_reset_filter"), false) {
							m.resetAgentFilters()
						}
					}
				})
			})
			return
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			if m.cfg().NormalizedViewMode() == appcfg.ViewList {
				ui.Column(c).Gap(6).Padding(0, 2, 12, 0).Children(func() {
					for _, ag := range items {
						m.renderAgentListRow(c, p, ag)
					}
				})
			} else {
				cols := masonryColumnCount(m.mainContentWidth(c), 300, 10, 4)
				buckets := distributeMasonry(len(items), cols, func(i int) int {
					return m.estimateAgentCardHeight(items[i])
				})
				ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(10).Padding(0, 2, 12, 0).Children(func() {
					for colIdx := 0; colIdx < cols; colIdx++ {
						idxs := buckets[colIdx]
						ui.Column(c.Key(fmt.Sprintf("agents-mcol-%d", colIdx))).Grow(1).MinWidth(0).Gap(10).Children(func() {
							for _, i := range idxs {
								m.renderAgentCard(c, p, items[i])
							}
						})
					}
				})
			}
		})
	})
}

func (m *Module) mainContentWidth(c *ui.Context) float32 {
	winW, _ := c.Size()
	if winW <= 0 {
		return 960
	}
	sideW := float32(0)
	cfg := m.cfg()
	if !cfg.SidebarCollapsed {
		curRailW := float32(204)
		if !m.isCJK() || cfg.EffectiveFontSize() >= 15 {
			curRailW = 224
		}
		sideW = curRailW + 1
	}
	avail := winW - sideW - 36
	if avail < 280 {
		avail = 280
	}
	return avail
}

func masonryColumnCount(availW, minColW, gap float32, maxCols int) int {
	if maxCols < 1 {
		maxCols = 1
	}
	if minColW <= 0 {
		return 1
	}
	cols := int((availW + gap) / (minColW + gap))
	if cols < 1 {
		cols = 1
	}
	if cols > maxCols {
		cols = maxCols
	}
	return cols
}

func distributeMasonry(count, cols int, estimateHeight func(i int) int) [][]int {
	if cols < 1 {
		cols = 1
	}
	buckets := make([][]int, cols)
	if count == 0 {
		return buckets
	}
	if cols == 1 {
		buckets[0] = make([]int, count)
		for i := 0; i < count; i++ {
			buckets[0][i] = i
		}
		return buckets
	}
	heights := make([]int, cols)
	for i := 0; i < count; i++ {
		best := 0
		for col := 1; col < cols; col++ {
			if heights[col] < heights[best] {
				best = col
			}
		}
		buckets[best] = append(buckets[best], i)
		h := 180
		if estimateHeight != nil {
			if est := estimateHeight(i); est > 0 {
				h = est
			}
		}
		heights[best] += h + 10
	}
	return buckets
}

func (m *Module) estimateAgentCardHeight(ag registry.DiscoveredAgent) int {
	h := 236
	if ag.OAuth != nil {
		h += 38
	}
	if !isAgentRemoteSFTP(ag) && len(registry.ProfileTargetFiles(ag)) > 0 {
		h += 38
		if len(m.configProfilesForAgent(ag.Env.ID, ag.Spec.ID)) >= 2 {
			h += 14
		}
	}
	if ag.CanLaunchApp() && ag.CanLaunchCLI() {
		h += 16
	}
	return h
}

func (m *Module) renderAgentCard(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	selected := m.editorDrawer.Open && m.editorDrawer.AgentKey == ag.Key
	authBg, authFg, authLbl := m.agentAuthBadge(ag, p)
	protoBg, protoFg, protoLbl, protoWire := m.agentProtocolBadge(ag, p)
	authInfo := m.agentAuthInfoEffective(ag)
	epDisplay, epCopy := m.agentEffectiveEndpointDisplay(ag)

	card := ui.Column(c.Key("acard-"+ag.Key)).Selectable().FillWidth().MinWidth(0).Padding(12, 14).Gap(8)
	uikit.StyleCard(card, p, selected, card.Hovered())

	card.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(9).Children(func() {
			uikit.RenderAgentIcon(c, p, ag.Spec.ID, 34)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, ag.Spec.Name).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					if ag.Running {
						ui.Box(c).Size(7, 7).Radius(99).Background(p.Success).Shrink(0)
					}
				})
				ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
					uikit.RenderOSIcon(c, p, m.resolveEnvOSFamily(ag.Env.ID, ag.Env.Label), 11.5, p.TextMuted)
					ui.Text(c, shortEnvChipLabel(ag.Env)).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
					m.renderInstallKindBadge(c, p, ag)
					m.renderAgentVersionPill(c, p, "c", ag)
				})
			})
			if ag.Visual.GatewayActive {
				uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, i18n.T("t_agents_badge_gateway"))
			} else if ag.OAuth != nil && ag.OAuth.Active {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_agents_badge_oauth"))
			} else {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_agents_badge_ready"))
			}
		})

		ui.Column(c).Gap(4).Padding(8, 10).Radius(8).Background(p.SurfaceSub).Children(func() {
			modelText := ag.Visual.Model
			if modelText == "" {
				modelText = i18n.T("t_agents_field_model_default")
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_agents_field_model")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				modelEl := ui.Text(c, modelText).FontSize(p.FS(11.5)).FontWeight(p.MonoFW(600)).Font(p.Mono()).TextColor(p.Text).Grow(1).SingleLine()
				if ag.Visual.Model != "" {
					modelEl.Direction(ui.LeftToRight)
				}
			})
			ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_agents_field_auth")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				uikit.RenderTinyTag(c, p, authBg, authFg, authLbl)
				if authInfo.CredentialSource != "" {
					ui.Text(c, uikit.TruncateText(authInfo.CredentialSource, 22)).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
				}
			})
			if protoLbl != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_agents_field_protocol")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					uikit.RenderTinyTag(c, p, protoBg, protoFg, protoLbl)
					if protoWire != "" {
						ui.Text(c, uikit.TruncateText(protoWire, 24)).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
					}
				})
			}
			if ag.OAuth != nil {
				oa := ag.OAuth
				ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
					ui.Text(c, i18n.T("t_agents_field_account")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
					accCol := p.Text
					if !oa.Active {
						accCol = p.TextMuted
					} else if oa.Expired && !oa.HasRefreshToken {
						accCol = p.Danger
					}
					ui.Text(c, m.formatAccountDisplay(oa.Account)).FontSize(p.FS(11)).FontWeight(p.MonoFW(600)).Font(p.Mono()).TextColor(accCol).Direction(ui.LeftToRight).Grow(1).SingleLine()
					if !oa.Active {
						uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, i18n.T("t_agents_oauth_history"))
					} else if oa.Expired && !oa.HasRefreshToken {
						uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_agents_oauth_expired"))
					} else if oa.Plan != "" {
						uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, uikit.TruncateText(oa.Plan, 14))
					} else if oa.Expired && oa.HasRefreshToken {
						uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_agents_oauth_refresh_needed"))
					}
					uikit.RenderCopyIconButton(c, p, "card-oa-"+ag.Key, i18n.T("t_agents_copy_account"), oa.Account, m.copyTextToClipboard)
				})
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_agents_field_endpoint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				epEl := ui.Text(c, uikit.TruncateText(epDisplay, 38)).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Grow(1).SingleLine()
				if epCopy != "" {
					epEl.Direction(ui.LeftToRight)
					uikit.RenderCopyIconButton(c, p, "card-ep-"+ag.Key, i18n.T("t_agents_copy_endpoint"), epCopy, m.copyTextToClipboard)
				}
			})
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, i18n.T("t_agents_field_file")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Shrink(0)
				fileInfo := i18n.Tn("t_agents_field_file_count", len(ag.Files), nil)
				if ag.PrimaryConfigPath != "" {
					fileInfo = filepath.Base(ag.PrimaryConfigPath)
					if len(ag.Files) > 1 {
						fileInfo += fmt.Sprintf(" (+%d)", len(ag.Files)-1)
					}
				}
				fileEl := ui.Text(c, fileInfo).FontSize(p.FS(11)).TextColor(p.TextSecondary).Grow(1).SingleLine()
				if ag.PrimaryConfigPath != "" {
					fileEl.Direction(ui.LeftToRight)
					uikit.RenderCopyIconButton(c, p, "card-fp-"+ag.Key, i18n.T("t_agents_copy_path"), ag.PrimaryConfigPath, m.copyTextToClipboard)
				}
			})
		})

		m.renderAgentCardProfileStrip(c, p, ag)

		ui.Row(c).Gap(5).AlignItems(ui.Center).Wrap().Children(func() {
			m.renderAgentQuickLaunchButtons(c, p, "c", ag, false)
			if uikit.RenderPillButton(c, p, "edit-"+ag.Key, uikit.IconEdit, i18n.T("t_agents_action_edit_visual"), false) {
				m.OpenAgentEditor(ag.Key, 0)
			}
			if uikit.RenderPillButton(c, p, "raw-"+ag.Key, uikit.IconCode, i18n.T("t_agents_action_raw_source"), false) {
				m.OpenAgentEditor(ag.Key, 1)
			}
			if ag.OAuth != nil {
				if uikit.RenderPillButton(c, p, "oa-sw-"+ag.Key, uikit.IconSwitch, i18n.T("t_agents_field_account"), false) {
					if m.host != nil {
						m.host.Navigate(host.ModuleAccounts, ag.Spec.ID)
					}
				}
			}
			if uikit.RenderPillButton(c, p, "dir-"+ag.Key, uikit.IconFolder, i18n.T("t_agents_action_dir_short"), false) {
				if ag.PrimaryConfigPath != "" {
					if !m.openRemoteParentInSFTP(ag.PrimaryConfigPath) {
						_ = registry.OpenInExplorer(ag.PrimaryConfigPath)
					}
				}
			}
			if hasBuiltinCommandGuide(ag.Spec.ID) {
				if uikit.RenderPillButton(c, p, "cmd-"+ag.Key, uikit.IconBook, i18n.T("t_cmdguide_btn_drawer_short"), false) {
					m.openCommandGuideForAgent(ag.Spec.ID)
				}
			}
		})
	})
}

func (m *Module) renderAgentListRow(c *ui.Context, p uikit.Palette, ag registry.DiscoveredAgent) {
	selected := m.editorDrawer.Open && m.editorDrawer.AgentKey == ag.Key
	authBg, authFg, authLbl := m.agentAuthBadge(ag, p)
	protoBg, protoFg, protoLbl, _ := m.agentProtocolBadge(ag, p)
	epDisplay, epCopy := m.agentEffectiveEndpointDisplay(ag)

	box := ui.Column(c.Key("arow-" + ag.Key)).Selectable().FillWidth().Clip()
	uikit.StyleCard(box, p, selected, box.Hovered())
	box.Children(func() {
		ui.Row(c).FillWidth().Padding(8, 12).Gap(10).AlignItems(ui.Center).Children(func() {
			uikit.RenderAgentIcon(c, p, ag.Spec.ID, 28)
			ui.Column(c).Width(210).Shrink(0).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
					ui.Text(c, ag.Spec.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					if ag.Running {
						ui.Box(c).Size(6, 6).Radius(99).Background(p.Success).Shrink(0)
					}
					m.renderInstallKindBadge(c, p, ag)
				})
				ui.Row(c).AlignItems(ui.Center).Gap(4).Wrap().Children(func() {
					uikit.RenderOSIcon(c, p, m.resolveEnvOSFamily(ag.Env.ID, ag.Env.Label), 11, p.TextMuted)
					ui.Text(c, shortEnvChipLabel(ag.Env)).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
					m.renderAgentVersionPill(c, p, "l", ag)
				})
			})

			modelRowEl := ui.Text(c, firstNonEmpty(ag.Visual.Model, i18n.T("t_agents_field_model_short_default"))).Width(138).Shrink(0).
				FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).SingleLine()
			if ag.Visual.Model != "" {
				modelRowEl.Direction(ui.LeftToRight)
			}

			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
					uikit.RenderTinyTag(c, p, authBg, authFg, authLbl)
					if protoLbl != "" {
						uikit.RenderTinyTag(c, p, protoBg, protoFg, protoLbl)
					}
					if ag.OAuth != nil && ag.OAuth.Active {
						ui.Text(c, uikit.TruncateText(m.formatAccountDisplay(ag.OAuth.Account), 22)).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
					}
				})
				ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
					epRowEl := ui.Text(c, epDisplay).Grow(1).MinWidth(0).
						FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).SingleLine()
					if epCopy != "" {
						epRowEl.Direction(ui.LeftToRight)
						uikit.RenderCopyIconButton(c, p, "l-ep-"+ag.Key, i18n.T("t_agents_copy_endpoint"), epCopy, m.copyTextToClipboard)
					}
				})
			})

			m.renderAgentQuickLaunchButtons(c, p, "l", ag, true)
			if uikit.RenderPillButton(c, p, "l-edit-"+ag.Key, uikit.IconEdit, i18n.T("t_agents_action_edit"), false) {
				m.OpenAgentEditor(ag.Key, 0)
			}
			if uikit.RenderPillButton(c, p, "l-raw-"+ag.Key, uikit.IconCode, i18n.T("t_agents_action_raw_source"), false) {
				m.OpenAgentEditor(ag.Key, 1)
			}
			if uikit.RenderPillButton(c, p, "l-dir-"+ag.Key, uikit.IconFolder, i18n.T("t_agents_action_dir_short"), false) {
				if ag.PrimaryConfigPath != "" {
					if !m.openRemoteParentInSFTP(ag.PrimaryConfigPath) {
						_ = registry.OpenInExplorer(ag.PrimaryConfigPath)
					}
				}
			}
			if hasBuiltinCommandGuide(ag.Spec.ID) {
				if uikit.RenderPillButton(c, p, "l-cmd-"+ag.Key, uikit.IconBook, i18n.T("t_cmdguide_btn_drawer_short"), false) {
					m.openCommandGuideForAgent(ag.Spec.ID)
				}
			}
		})

		m.renderAgentListProfileStrip(c, p, ag)
	})
}

func agentsSpecDesc(spec registry.AgentSpec) string {
	return i18n.Lookup("t_registry_agent_"+spec.ID+"_desc", spec.Description)
}

func agentsSpecReloadHint(spec registry.AgentSpec) string {
	return i18n.Lookup("t_registry_agent_"+spec.ID+"_reload_hint", spec.ReloadHint)
}

func agentsSpecFileLabel(agentID string, spec registry.ConfigFileSpec) string {
	if spec.Role == "" {
		return spec.Label
	}
	return i18n.Lookup("t_registry_agent_"+agentID+"_file_"+spec.Role, spec.Label)
}

func agentsPresetLabel(pre registry.ProviderPreset) string {
	return i18n.Lookup("t_registry_preset_"+pre.ID+"_name", i18n.Lookup("t_agents_preset_"+pre.ID, pre.Name))
}

func agentsReloadFeedback(rel *registry.ReloadResult, ag registry.DiscoveredAgent) (string, string) {
	if rel == nil {
		return "", ""
	}
	hint := strings.TrimSpace(agentsSpecReloadHint(ag.Spec))
	switch rel.Kind {
	case registry.ReloadHot:
		return i18n.T("t_agents_reload_action_hot"), firstNonEmpty(hint, i18n.T("t_agents_reload_msg_hot_default"))
	case registry.ReloadCLIRestart:
		if ag.Running {
			if hint != "" {
				return i18n.T("t_agents_reload_action_cli_running"), i18n.Tf("t_agents_reload_msg_cli_running_with_hint", i18n.Args{
					"name": ag.Spec.Name,
					"hint": hint,
				})
			}
			return i18n.T("t_agents_reload_action_cli_running"), i18n.Tf("t_agents_reload_msg_cli_running", i18n.Args{"name": ag.Spec.Name})
		}
		return i18n.T("t_agents_reload_action_cli_idle"), firstNonEmpty(hint, i18n.Tf("t_agents_reload_msg_cli_idle_default", i18n.Args{"name": ag.Spec.Name}))
	case registry.ReloadAppRestart:
		if rel.NeedsConfirm {
			return i18n.T("t_agents_reload_action_app_running"), i18n.Tf("t_agents_reload_msg_app_running", i18n.Args{"name": ag.Spec.Name})
		}
		return i18n.T("t_agents_reload_action_app_idle"), firstNonEmpty(hint, i18n.Tf("t_agents_reload_msg_app_idle_default", i18n.Args{"name": ag.Spec.Name}))
	default:
		return i18n.T("t_agents_reload_action_manual"), firstNonEmpty(hint, i18n.T("t_agents_reload_msg_manual_default"))
	}
}

func reloadKindShort(k registry.ReloadKind) string {
	switch k {
	case registry.ReloadHot:
		return i18n.T("t_agents_reload_kind_hot")
	case registry.ReloadCLIRestart:
		return i18n.T("t_agents_reload_kind_cli_restart")
	case registry.ReloadAppRestart:
		return i18n.T("t_agents_reload_kind_app_restart")
	default:
		return i18n.T("t_agents_reload_kind_manual")
	}
}
