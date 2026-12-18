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
	s "github.com/egoist/mygo/style"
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
	m.bumpList()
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

func (m *Module) renderSystemFilterChip(p uikit.Palette, key, envID, label string, active bool, onClick func()) {
	attrs := []s.Attr{
		s.Height(26), s.Padding(0, 9), s.Radius(99), s.Align(s.Center), s.Gap(5),
		s.Cursor(s.CursorPointer), s.NoShrink(true), s.BorderWidth(1),
	}
	if active {
		attrs = append(attrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder.Alpha(0.55)))
	} else {
		attrs = append(attrs,
			s.Background(p.SurfaceSub.Alpha(0.72)), s.BorderColor(s.Transparent),
			s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.Border)),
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
			uikit.RenderOSIcon(p, m.resolveEnvOSFamily(envID, label), 12, fg)
		}
		ui.Text(label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(weight))), s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(m.listRev.Action(onClick))
	}
}

type agentsHeaderKey struct {
	listRev        uint64
	versionRev     uint64
	envFilter      string
	agentFilter    string
	formFilter     string
	coreOnly       bool
	runningOnly    bool
	updatableOnly  bool
	query          string
	viewMode       appcfg.ViewMode
	scanning       bool
	verChecking    bool
	agentCount     int
	reloadBannerID string
	privacyMask    bool
}

type agentsBodyKey struct {
	listRev       uint64
	versionRev    uint64
	envFilter     string
	agentFilter   string
	formFilter    string
	coreOnly      bool
	runningOnly   bool
	updatableOnly bool
	query         string
	viewMode      appcfg.ViewMode
	cols          int
	tableTier     int
	agentCount    int
	privacyMask   bool
}

func (m *Module) renderAgentsModule(p uikit.Palette) {
	winSize := ui.Current().Size()

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(12, 16), s.Gap(10)).Children(func() {
		// 顶部待重载横幅 + 双行正交筛选栏（仅本模块状态或搜索词变动时刷新，无关 BumpUI 零重建）
		ui.DynamicOn(func() agentsHeaderKey {
			m.listRev.Track()
			m.versionRev.Track()
			uikit.TrackQuery()
			bannerID := ""
			if m.pendingReloadPlan != nil && (m.pendingReloadPlan.RequiredBlockingCount() > 0 || len(m.pendingReloadPlan.ProbeErrors) > 0) {
				bannerID = m.pendingReloadPlan.AgentID + ":" + fmt.Sprintf("%d:%d", m.pendingReloadPlan.RequiredBlockingCount(), len(m.pendingReloadPlan.ProbeErrors))
			}
			return agentsHeaderKey{
				listRev:        m.listRev.Peek(),
				versionRev:     m.versionRev.Peek(),
				envFilter:      m.agentEnvFilter,
				agentFilter:    m.agentFilter,
				formFilter:     m.agentFormFilter,
				coreOnly:       m.agentCoreOnly,
				runningOnly:    m.agentRunningOnly,
				updatableOnly:  m.agentUpdatableOnly,
				query:          m.query(),
				viewMode:       m.cfg().NormalizedViewMode(),
				scanning:       m.scanning,
				verChecking:    m.agentVersionChecking,
				agentCount:     len(m.agents),
				reloadBannerID: bannerID,
				privacyMask:    m.privacyMask(),
			}
		}, func(hk agentsHeaderKey) {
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

			ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.NoShrink(true)).Children(func() {
				m.renderPendingReloadBanner(p)
				ui.Column().Style(s.Gap(6)).Children(func() {
					// 第 1 行：系统/环境筛选 + 版本检查 + 自定义配置 + 支持的 Agent 目录入口
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_agents_sysfilter_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
						m.renderSystemFilterChip(p, "sys-all", "all",
							i18n.Tf("t_agents_sysfilter_all", i18n.Args{"count": installedTotal}), m.agentEnvFilter == "all", func() {
								m.agentEnvFilter = "all"
								m.agentFilter = "all"
								m.trackFeature(telemetry.CategoryClick, "agents.filter.system", string(host.ModuleAgents), map[string]string{"env": "all"})
							})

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
							m.renderSystemFilterChip(p, "sys-win", winID, winLbl, winActive, func() {
								m.agentEnvFilter = winID
								m.agentFilter = "all"
								m.trackFeature(telemetry.CategoryClick, "agents.filter.system", string(host.ModuleAgents), map[string]string{"env": "windows"})
							})
						}

						if len(wslList) == 1 {
							we := wslList[0]
							cnt := m.agentCountInEnv(we.ID)
							lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(we), cnt)
							active := m.agentEnvFilter == we.ID || m.agentEnvFilter == "wsl"
							m.renderSystemFilterChip(p, "sys-"+we.ID, we.ID, lbl, active, func() {
								m.agentEnvFilter = we.ID
								m.agentFilter = "all"
								m.trackFeature(telemetry.CategoryClick, "agents.filter.system", string(host.ModuleAgents), map[string]string{"env": "wsl"})
							})
						} else if len(wslList) > 1 {
							wslTotal := m.agentCountInEnv("wsl")
							m.renderSystemFilterChip(p, "sys-wsl-all", "wsl",
								i18n.Tf("t_agents_sysfilter_all_wsl", i18n.Args{"count": wslTotal}), m.agentEnvFilter == "wsl", func() {
									m.agentEnvFilter = "wsl"
									m.agentFilter = "all"
								})
							shown := 0
							for _, we := range wslList {
								weCopy := we
								cnt := m.agentCountInEnv(weCopy.ID)
								if cnt == 0 && m.agentEnvFilter != weCopy.ID {
									continue
								}
								if shown >= 3 && m.agentEnvFilter != weCopy.ID {
									continue
								}
								shown++
								lbl := fmt.Sprintf("%s (%d)", shortEnvChipLabel(weCopy), cnt)
								m.renderSystemFilterChip(p, "sys-"+weCopy.ID, weCopy.ID, lbl, m.agentEnvFilter == weCopy.ID, func() {
									m.agentEnvFilter = weCopy.ID
									m.agentFilter = "all"
								})
							}
						}

						if len(sshList) > 0 || m.agentCountInEnv("ssh") > 0 {
							sshCnt := m.agentCountInEnv("ssh")
							sshActive := m.agentEnvFilter == "ssh" || strings.HasPrefix(strings.ToLower(m.agentEnvFilter), "ssh:")
							m.renderSystemFilterChip(p, "sys-ssh", "ssh",
								i18n.Tf("t_agents_sysfilter_ssh", i18n.Args{"count": sshCnt}), sshActive, func() {
									m.agentEnvFilter = "ssh"
									m.agentFilter = "all"
								})
						}

						ui.Spacer()

						ui.Text(i18n.Tn("t_agents_showing_count", len(items), nil)).Style(s.FontSize(p.FS(11.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
						uikit.RenderPrivacyToggleButton(p, "agents-privacy", hk.privacyMask, true, func() {
							m.togglePrivacyMask()
						})
						verBtnLbl := i18n.T("t_agents_ver_check_btn")
						if m.agentVersionChecking {
							verBtnLbl = i18n.T("t_agents_ver_checking")
						}
						uikit.RenderPillButton(p, "agents-check-ver", uikit.IconRefresh, verBtnLbl, m.agentVersionChecking, func() {
							m.checkAgentVersionsAsync(true, false)
							m.bumpVersions()
						})

						uikit.RenderPillButton(p, "agents-local-tpl", uikit.IconBolt, i18n.T("t_local_tpl_open_btn"), false, func() {
							m.OpenLocalTemplatesModal("", "")
						})

						uikit.RenderPillButton(p, "agents-custom-cfg", uikit.IconSliders, i18n.T("t_custom_cfg_modal_title"), false, func() {
							m.OpenCustomConfigModal(-1)
							m.bumpModal()
						})

						uikit.RenderPillButton(p, "goto-supported", uikit.IconLayers, i18n.Tf("t_agents_action_supported_catalog", i18n.Args{"count": registry.CatalogCount()}), false, func() {
							if m.host != nil {
								m.host.Navigate(host.ModuleSupported, nil)
							}
							uikit.MarkScopedUpdate()
						})
					})

					// 第 2 行：安装形态 + 主力/运行中/可更新正交筛选
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_agents_formfilter_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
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
							fcCopy := fc
							uikit.RenderToggleChip(p, "ff-"+fcCopy.id, fcCopy.label, curForm == fcCopy.id, func() {
								m.agentFormFilter = fcCopy.id
								m.trackFeature(telemetry.CategoryClick, "agents.filter.form", string(host.ModuleAgents), map[string]string{"form": fcCopy.id})
								m.bumpList()
							})
						}

						ui.Box().Style(s.Width(1), s.Height(14), s.Background(p.Divider), s.NoShrink(true))

						uikit.RenderToggleChip(p, "ft-core",
							i18n.Tf("t_agents_formfilter_core", i18n.Args{"count": inEnvCore}), m.agentCoreOnly, func() {
								m.agentCoreOnly = !m.agentCoreOnly
								m.bumpList()
							})

						uikit.RenderToggleChip(p, "ft-run",
							i18n.Tf("t_agents_formfilter_running", i18n.Args{"count": inEnvRunning}), m.agentRunningOnly, func() {
								m.agentRunningOnly = !m.agentRunningOnly
								m.bumpList()
							})

						if inEnvUpdatable > 0 || m.agentUpdatableOnly {
							uikit.RenderToggleChip(p, "ft-upd",
								i18n.Tf("t_agents_ver_filter_updatable", i18n.Args{"count": inEnvUpdatable}), m.agentUpdatableOnly, func() {
									m.agentUpdatableOnly = !m.agentUpdatableOnly
									m.bumpList()
								})
						}
						if m.hasActiveAgentFilters() {
							uikit.RenderPillButton(p, "ft-reset", uikit.IconRefresh, i18n.T("t_agents_formfilter_reset"), false, func() {
								m.resetAgentFilters()
							})
						}

						ui.Spacer()
						m.renderAgentViewModeSwitcher(p, m.cfg().NormalizedViewMode())
					})
				})
			})
		})

		// 空态 vs 列表（ScrollView 挂载在 DynamicOn 外部只挂载一次，滚距永不弹回顶部）
		ui.Show(func() bool {
			m.listRev.Track()
			m.versionRev.Track()
			uikit.TrackQuery()
			return len(m.FilteredAgents()) == 0
		}, func() {
			ui.DynamicOn(func() [2]string {
				m.listRev.Track()
				scanFlag := ""
				if m.scanning {
					scanFlag = "1:" + m.scanStage
				}
				filterFlag := ""
				if m.hasActiveAgentFilters() {
					filterFlag = "1"
				}
				return [2]string{scanFlag, filterFlag}
			}, func(_ [2]string) {
				ui.Column().Selectable().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					if m.scanning {
						ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(28, 28), s.TextColor(p.Accent))
						ui.Text(i18n.T("t_agents_scanning_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
						ui.Text(firstNonEmpty(m.scanStage, i18n.Tf("t_agents_scanning_desc", i18n.Args{"count": registry.CatalogCount()}))).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
						return
					}
					ui.Icon(uikit.IconAgents).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
					ui.Text(i18n.T("t_agents_empty_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					ui.Text(i18n.Tf("t_agents_empty_desc", i18n.Args{"count": registry.CatalogCount()})).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
					ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
						uikit.RenderPrimaryAction(p, "empty-supported", uikit.IconLayers, i18n.Tf("t_agents_empty_view_supported", i18n.Args{"count": registry.CatalogCount()}), func() {
							if m.host != nil {
								m.host.Navigate(host.ModuleSupported, nil)
							}
							uikit.MarkScopedUpdate()
						})
						if m.hasActiveAgentFilters() {
							uikit.RenderPillButton(p, "empty-reset", uikit.IconRefresh, i18n.T("t_agents_empty_reset_filter"), false, func() {
								m.resetAgentFilters()
							})
						}
					})
				})
			})
		}, func() {
			agentsSV := ui.ScrollView().Key("agents-main-scroll").Style(s.Grow(1), s.MinHeight(0))
			uikit.AttachResponsiveWheelScroll(agentsSV, nil)
			agentsSV.Children(func() {
				ui.DynamicOn(func() agentsBodyKey {
					m.listRev.Track()
					m.versionRev.Track()
					uikit.TrackQuery()
					viewMode := m.cfg().NormalizedViewMode()
					availW := m.mainContentWidthFor(winSize.Get().Width)
					cols := 1
					tableTier := 0
					if viewMode != appcfg.ViewList {
						cols = masonryColumnCount(availW, 300, 10, 4)
					} else {
						tableTier = m.agentTableTierFor(availW)
					}
					return agentsBodyKey{
						listRev:       m.listRev.Peek(),
						versionRev:    m.versionRev.Peek(),
						envFilter:     m.agentEnvFilter,
						agentFilter:   m.agentFilter,
						formFilter:    m.agentFormFilter,
						coreOnly:      m.agentCoreOnly,
						runningOnly:   m.agentRunningOnly,
						updatableOnly: m.agentUpdatableOnly,
						query:         m.query(),
						viewMode:      viewMode,
						cols:          cols,
						tableTier:     tableTier,
						agentCount:    len(m.agents),
						privacyMask:   m.privacyMask(),
					}
				}, func(bk agentsBodyKey) {
					items := m.FilteredAgents()
					if bk.viewMode == appcfg.ViewList {
						layout := agentTableLayoutFor(bk.tableTier)
						ui.Column().Style(s.Gap(6), s.Padding(0, 2, 12, 0)).Children(func() {
							m.renderAgentListHeader(p, layout)
							for _, ag := range items {
								m.renderAgentListRow(p, ag, layout)
							}
						})
						return
					}
					ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 2, 12, 0)).Children(func() {
						for rowStart := 0; rowStart < len(items); rowStart += bk.cols {
							rowIdx := rowStart / bk.cols
							ui.Row().Key(fmt.Sprintf("agents-grid-row-%d", rowIdx)).Style(s.Width(s.Fill), s.Align(s.Stretch), s.Gap(10)).Children(func() {
								for col := 0; col < bk.cols; col++ {
									idx := rowStart + col
									if idx < len(items) {
										m.renderAgentCard(p, items[idx])
									} else {
										ui.Box().Key(fmt.Sprintf("agents-grid-pad-%d-%d", rowIdx, col)).Style(s.Basis(0), s.Grow(1), s.MinWidth(0))
									}
								}
							})
						}
					})
				})
			})
		})
	})
}

func (m *Module) mainContentWidth() float32 {
	c := ui.Current()
	return m.mainContentWidthFor(c.Size().Peek().Width)
}

func (m *Module) mainContentWidthFor(winW float32) float32 {
	if winW <= 0 {
		return 960
	}
	sideW := float32(0)
	cfg := m.cfg()
	if !cfg.SidebarCollapsed {
		fs := cfg.EffectiveFontSize()
		curRailW := float32(204)
		if !m.isCJK() {
			switch {
			case fs >= 17:
				curRailW = 244
			case fs >= 15:
				curRailW = 232
			default:
				curRailW = 224
			}
		} else {
			switch {
			case fs >= 17:
				curRailW = 232
			case fs >= 15:
				curRailW = 224
			}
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

func agentFullConfigPaths(ag registry.DiscoveredAgent) string {
	var paths []string
	seen := make(map[string]bool, len(ag.Files)+1)
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		paths = append(paths, p)
	}
	add(ag.PrimaryConfigPath)
	for _, f := range ag.Files {
		add(f.AbsPath)
	}
	return strings.Join(paths, "\n")
}

func renderExpandableCardMetaText(p uikit.Palette, key, compactText, fullText, tooltip string, mono, ltr bool) {
	if strings.TrimSpace(fullText) == "" {
		fullText = compactText
	}
	if strings.TrimSpace(tooltip) == "" {
		tooltip = fullText
	}
	expanded := ui.NewSignal(false)
	wrap := ui.Box().Key(key).Style(s.Grow(1), s.MinWidth(0), s.Cursor(s.CursorPointer)).Tooltip(tooltip)
	wrap.OnClick(func() {
		expanded.Set(!expanded.Peek())
	})
	wrap.Children(func() {
		ui.Show(expanded.Get, func() {
			attrs := []s.Attr{s.FontSize(p.FS(11)), s.TextColor(p.Text), s.Width(s.Fill)}
			if mono {
				attrs = append(attrs, s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())))
			}
			el := ui.Text(fullText).Style(attrs...)
			if ltr {
				el.Direction(ui.LeftToRight)
			}
		}, func() {
			attrs := []s.Attr{s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Width(s.Fill), s.SingleLine(true)}
			if mono {
				attrs = append(attrs, s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())))
			}
			el := ui.Text(compactText).Style(attrs...)
			if ltr {
				el.Direction(ui.LeftToRight)
			}
		})
	})
}

func (m *Module) renderAgentCard(p uikit.Palette, ag registry.DiscoveredAgent) {
	selected := m.editorDrawer.Open && m.editorDrawer.AgentKey == ag.Key
	authBg, authFg, authLbl := m.agentAuthBadge(ag, p)
	protoBg, protoFg, protoLbl, protoWire := m.agentProtocolBadge(ag, p)
	authInfo := m.agentAuthInfoEffective(ag)
	epDisplay, epCopy := m.agentEffectiveEndpointDisplay(ag)

	card := ui.Column().Key("acard-"+ag.Key).Selectable().Style(s.Basis(0), s.Grow(1), s.MinWidth(0), s.Padding(12, 14), s.Gap(8))
	uikit.StyleCard(card, p, selected, false)
	if !selected {
		hoverAttrs := []s.Attr{s.BorderColor(p.BorderStrong)}
		if p.CardBlurRadius == 0 && p.CardGradTop.A == 0 {
			hoverAttrs = append(hoverAttrs, s.Background(p.CardHover))
		}
		card.Style(s.Hover(hoverAttrs...))
	}

	card.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(9)).Children(func() {
			uikit.RenderAgentIcon(p, ag.Spec.ID, 34)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

					ui.Text(ag.Spec.Name).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
					if ag.Running {

						ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(99), s.Background(p.Success), s.NoShrink(true))
					}
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
					uikit.RenderOSIcon(p, m.resolveEnvOSFamily(ag.Env.ID, ag.Env.Label), 11.5, p.TextMuted)

					ui.Text(m.displayEnvChipLabel(ag.Env)).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
					m.renderInstallKindBadge(p, ag)
					m.renderAgentVersionPill(p, "c", ag)
				})
			})
			if ag.Visual.GatewayActive {
				uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.T("t_agents_badge_gateway"))
			} else if ag.OAuth != nil && ag.OAuth.Active {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_agents_badge_oauth"))
			} else {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_agents_badge_ready"))
			}
		})

		ui.Column().Style(s.Gap(4), s.Padding(8, 10), s.Radius(8), s.Background(p.SurfaceSub)).Children(func() {
			modelText := ag.Visual.Model
			if modelText == "" {
				modelText = i18n.T("t_agents_field_model_default")
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

				ui.Text(i18n.T("t_agents_field_model")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))

				modelEl := ui.Text(modelText).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.MonoFW(600))), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Tooltip(modelText)
				if ag.Visual.Model != "" {
					modelEl.Direction(ui.LeftToRight)
				}
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {

				ui.Text(i18n.T("t_agents_field_auth")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
				uikit.RenderTinyTag(p, authBg, authFg, authLbl)

				if authInfo.CredentialSource != "" {
					credSrc := m.maskPath(m.maskFreeText(authInfo.CredentialSource))
					ui.Text(uikit.TruncateText(credSrc, 22)).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight).Tooltip(credSrc)
				}
			})

			if protoLbl != "" {
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {

					ui.Text(i18n.T("t_agents_field_protocol")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
					uikit.RenderTinyTag(p, protoBg, protoFg, protoLbl)
					if protoWire != "" {

						ui.Text(uikit.TruncateText(protoWire, 24)).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight).Tooltip(protoWire)
					}
				})
			}
			if ag.OAuth != nil {
				oa := ag.OAuth
				accDisplay := m.formatAccountDisplay(oa.Account)
				ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {

					ui.Text(i18n.T("t_agents_field_account")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
					accCol := p.Text
					if !oa.Active {
						accCol = p.TextMuted
					} else if oa.Expired && !oa.HasRefreshToken {
						accCol = p.Danger
					}

					ui.Text(accDisplay).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.MonoFW(600))), s.Font(p.Mono()), s.TextColor(accCol), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight).Tooltip(accDisplay)
					if !oa.Active {
						uikit.RenderTinyTag(p, p.Card, p.TextMuted, i18n.T("t_agents_oauth_history"))
					} else if oa.Expired && !oa.HasRefreshToken {
						uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_agents_oauth_expired"))
					} else if oa.Plan != "" {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, uikit.TruncateText(oa.Plan, 14))
					} else if oa.Expired && oa.HasRefreshToken {
						uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_agents_oauth_refresh_needed"))
					}
					uikit.RenderCopyIconButton(p, "card-oa-"+ag.Key, i18n.T("t_agents_copy_account"), oa.Account, m.copyTextToClipboard)
				})
			}
			ui.Row().Style(s.Align(s.Start), s.Gap(6)).Children(func() {

				ui.Text(i18n.T("t_agents_field_endpoint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
				renderExpandableCardMetaText(p, "card-ep-txt-"+ag.Key, epDisplay, epDisplay, epDisplay, true, epCopy != "")
				if epCopy != "" {
					uikit.RenderCopyIconButton(p, "card-ep-"+ag.Key, i18n.T("t_agents_copy_endpoint"), epCopy, m.copyTextToClipboard).Tooltip(epDisplay)
				}
			})
			ui.Row().Style(s.Align(s.Start), s.Gap(6)).Children(func() {

				ui.Text(i18n.T("t_agents_field_file")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
				fileInfo := i18n.Tn("t_agents_field_file_count", len(ag.Files), nil)
				if ag.PrimaryConfigPath != "" {
					fileInfo = filepath.Base(ag.PrimaryConfigPath)
					if len(ag.Files) > 1 {
						fileInfo += fmt.Sprintf(" (+%d)", len(ag.Files)-1)
					}
				}
				fullPaths := m.maskPath(agentFullConfigPaths(ag))
				if fullPaths != "" {
					renderExpandableCardMetaText(p, "card-fp-txt-"+ag.Key, fileInfo, fullPaths, fullPaths, true, true)
					uikit.RenderCopyIconButton(p, "card-fp-"+ag.Key, i18n.T("t_agents_copy_path"), ag.PrimaryConfigPath, m.copyTextToClipboard).Tooltip(m.maskPath(ag.PrimaryConfigPath))
				} else {
					ui.Text(fileInfo).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				}
			})
		})

		ui.Spacer()

		ui.Column().Key("acard-foot-"+ag.Key).Style(s.Width(s.Fill), s.Gap(7), s.NoShrink(true)).Children(func() {
			m.renderAgentCardProfileStrip(p, ag)

			ui.Row().Key("acard-acts-"+ag.Key).Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center), s.Wrap(true)).Children(func() {
				m.renderAgentQuickLaunchButtons(p, "c", ag, false)
				uikit.RenderPillButton(p, "edit-"+ag.Key, uikit.IconEdit, i18n.T("t_agents_action_edit_visual"), false, func() {
					m.OpenAgentEditor(ag.Key, 0)
				})

				uikit.RenderPillButton(p, "raw-"+ag.Key, uikit.IconCode, i18n.T("t_agents_action_raw_source"), false, func() {
					m.OpenAgentEditor(ag.Key, 1)
				})

				m.renderAgentCardMoreMenuButton(p, ag)
			})
		})
	})
}

func (m *Module) renderAgentCardMoreMenuButton(p uikit.Palette, ag registry.DiscoveredAgent) {
	lbl := i18n.T("t_agents_table_more_actions")
	ariaLbl := ag.Spec.Name + " · " + i18n.T("t_agents_table_col_actions") + ": " + lbl
	btn := ui.ButtonBase().Key("c-more-"+ag.Key).Style(
		s.MinHeight(26), s.Padding(3, 8), s.Radius(p.ControlRadius),
		s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.BorderWidth(1), s.Background(p.SurfaceSub.Alpha(0.76)), s.BorderColor(s.Transparent),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.Border)),
	).Label(ariaLbl)
	btn.Children(func() {
		ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextSecondary), s.NoShrink(true))
		ui.Text(lbl).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.TextSecondary), s.SingleLine(true))
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
	})
	btn.Menu(func(menu *ui.Menu) {
		hasPrimaryGroup := false
		if ag.OAuth != nil {
			menu.Item(i18n.T("t_agents_field_account")).Icon(uikit.MenuIconForSVG(uikit.IconSwitch)).OnClick(uikit.Action(func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAccounts, ag.Spec.ID)
				}
			}))
			hasPrimaryGroup = true
		}
		if ag.PrimaryConfigPath != "" {
			menu.Item(i18n.T("t_agents_action_dir_short")).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).OnClick(uikit.Action(func() {
				if !m.openRemoteParentInSFTP(ag.PrimaryConfigPath) {
					_ = registry.OpenInExplorer(ag.PrimaryConfigPath)
				}
			}))
			hasPrimaryGroup = true
		}
		if hasBuiltinCommandGuide(ag.Spec.ID) {
			menu.Item(i18n.T("t_cmdguide_btn_drawer_short")).Icon(uikit.MenuIconForSVG(uikit.IconBook)).OnClick(uikit.Action(func() {
				m.openCommandGuideForAgent(ag.Spec.ID)
			}))
			hasPrimaryGroup = true
		}
		if !isAgentRemoteSFTP(ag) {
			if hasPrimaryGroup {
				menu.Separator()
			}
			menu.Item(i18n.T("t_profiles_menu_clone_local")).Icon(uikit.MenuIconForSVG(uikit.IconBolt)).OnClick(uikit.Action(func() {
				m.OpenLocalTemplatesModal(ag.Key, "")
			}))
			m.appendAgentLifecycleMenuItems(menu, ag)
		}
	})
}

func (m *Module) appendAgentLifecycleMenuItems(menu *ui.Menu, ag registry.DiscoveredAgent) {
	if isAgentRemoteSFTP(ag) {
		return
	}
	isCustom := strings.HasPrefix(ag.Spec.ID, "custom:")
	if !isCustom {
		menu.Item(i18n.T("t_agents_inst_menu_ver_update")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(uikit.Action(func() {
			m.OpenAgentUpdateModal(ag)
		}))
		if ag.Spec.Install != nil && len(ag.Spec.Install.Methods) > 0 {
			menu.Item(i18n.T("t_agents_inst_menu_reinstall")).Icon(uikit.MenuIconForSVG(uikit.IconDownload)).OnClick(uikit.Action(func() {
				m.OpenAgentInstallModal(ag.Spec, ag.Env.ID)
			}))
		}
	}
	menu.Separator()
	uninstLbl := i18n.T("t_agents_uninst_menu_item")
	if isCustom {
		uninstLbl = i18n.T("t_agents_uninst_remove_custom_menu")
	}
	menu.Item(uninstLbl).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
		m.OpenAgentUninstallModal(ag)
	}))
}

func (m *Module) setAgentViewMode(mode appcfg.ViewMode) {
	if mode != appcfg.ViewList {
		mode = appcfg.ViewGrid
	}
	if m.cfg().NormalizedViewMode() == mode {
		return
	}
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			cfg.ViewMode = string(mode)
		})
	}
	m.trackFeature(telemetry.CategoryClick, "agents.view_mode", string(host.ModuleAgents), map[string]string{"mode": string(mode)})
	m.bumpList()
}

func (m *Module) renderAgentViewModeSwitcher(p uikit.Palette, cur appcfg.ViewMode) {
	ui.Row().Key("agents-view-switcher").Style(
		s.Align(s.Center), s.Gap(2), s.Padding(2), s.Radius(8),
		s.Background(p.SurfaceSub.Alpha(0.85)), s.NoShrink(true),
	).Children(func() {
		opts := []struct {
			mode  appcfg.ViewMode
			key   string
			icon  *ui.SVG
			label string
		}{
			{appcfg.ViewGrid, "agents-view-grid", uikit.IconGrid, i18n.T("t_agents_topbar_view_grid_short")},
			{appcfg.ViewList, "agents-view-list", uikit.IconList, i18n.T("t_agents_view_mode_table")},
		}
		for _, opt := range opts {
			optCopy := opt
			active := cur == optCopy.mode
			attrs := []s.Attr{
				s.Height(24), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Gap(4),
				s.Cursor(s.CursorPointer), s.NoShrink(true),
			}
			fg := p.TextSecondary
			weight := 500
			if active {
				attrs = append(attrs, s.Background(p.Card), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Color: p.ShadowCard}))
				fg = p.Accent
				weight = 600
			} else {
				attrs = append(attrs, s.Hover(s.Background(p.CardHover.Alpha(0.7))))
			}
			btn := ui.ButtonBase().Key(optCopy.key).Style(attrs...).Label(optCopy.label)
			btn.Children(func() {
				ui.Icon(optCopy.icon).Style(uikit.SizeAttr(12, 12), s.TextColor(fg), s.NoShrink(true))
				ui.Text(optCopy.label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(weight))), s.TextColor(fg), s.SingleLine(true))
			})
			btn.OnClick(m.listRev.Action(func() {
				m.setAgentViewMode(optCopy.mode)
			}))
		}
	})
}

type agentTableLayout struct {
	tier           int
	agentW         float32
	modelW         float32
	authMinW       float32
	profileW       float32
	actionsHdrW    float32
	showLaunchBtn  bool
	showRawBtn     bool
}

func (m *Module) agentTableTierFor(availW float32) int {
	t1 := float32(1020)
	t2 := float32(1280)
	if !m.isCJK() {
		t1 += 80
		t2 += 80
	}
	if availW >= t2 {
		return 2
	}
	if availW >= t1 {
		return 1
	}
	return 0
}

func agentTableLayoutFor(tier int) agentTableLayout {
	switch tier {
	case 2:
		return agentTableLayout{
			tier:          2,
			agentW:        210,
			modelW:        126,
			authMinW:      110,
			profileW:      164,
			actionsHdrW:   268,
			showLaunchBtn: true,
			showRawBtn:    true,
		}
	case 1:
		return agentTableLayout{
			tier:          1,
			agentW:        194,
			modelW:        114,
			authMinW:      88,
			profileW:      148,
			actionsHdrW:   204,
			showLaunchBtn: true,
			showRawBtn:    false,
		}
	default:
		return agentTableLayout{
			tier:          0,
			agentW:        180,
			modelW:        104,
			authMinW:      60,
			profileW:      134,
			actionsHdrW:   136,
			showLaunchBtn: false,
			showRawBtn:    false,
		}
	}
}

func (m *Module) renderAgentListHeader(p uikit.Palette, layout agentTableLayout) {
	hdrStyle := func(extra ...s.Attr) []s.Attr {
		base := []s.Attr{
			s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))),
			s.TextColor(p.TextMuted), s.SingleLine(true),
		}
		return append(base, extra...)
	}
	ui.Row().Key("agents-list-header").Style(
		s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Align(s.Center),
		s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
	).Children(func() {
		ui.Text(i18n.T("t_agents_table_col_agent")).Style(hdrStyle(s.Width(layout.agentW), s.NoShrink(true))...)
		ui.Text(i18n.T("t_agents_field_model")).Style(hdrStyle(s.Width(layout.modelW), s.NoShrink(true))...)
		ui.Text(i18n.T("t_agents_table_col_auth_ep")).Style(hdrStyle(s.Grow(1), s.MinWidth(layout.authMinW))...)
		ui.Text(i18n.T("t_agents_table_col_profile")).Style(hdrStyle(s.Width(layout.profileW), s.NoShrink(true))...)
		ui.Text(i18n.T("t_agents_table_col_actions")).Style(hdrStyle(s.Width(layout.actionsHdrW), s.NoShrink(true), s.TextAlign(s.End))...)
	})
}

func (m *Module) renderAgentTableMoreMenuButton(p uikit.Palette, ag registry.DiscoveredAgent, layout agentTableLayout) {
	lbl := i18n.T("t_agents_table_more_actions")
	ariaLbl := ag.Spec.Name + " · " + i18n.T("t_agents_table_col_actions") + ": " + lbl
	btn := ui.ButtonBase().Key("l-more-"+ag.Key).Style(
		s.MinHeight(28), s.Padding(4, 8), s.Radius(p.ControlRadius),
		s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true),
		s.BorderWidth(1), s.Background(p.SurfaceSub.Alpha(0.76)), s.BorderColor(s.Transparent),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.Border)),
	).Label(ariaLbl)
	btn.Children(func() {
		ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.TextSecondary), s.NoShrink(true))
		ui.Text(lbl).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.TextSecondary), s.SingleLine(true))
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
	})
	btn.Menu(func(menu *ui.Menu) {
		target, ico, launchLbl, canLaunch := m.primaryLaunchButtonInfo(ag, false)
		hasLaunchItems := false
		if canLaunch && !layout.showLaunchBtn {
			menu.Item(launchLbl).Icon(uikit.MenuIconForSVG(ico)).OnClick(uikit.Action(func() {
				m.launchAgentQuick(ag, target)
			}))
			hasLaunchItems = true
		}
		if canLaunch && target == "app" && ag.CanLaunchCLI() {
			menu.Item(i18n.T("t_agents_kind_cli")).Icon(uikit.MenuIconForSVG(uikit.IconTerminal)).OnClick(uikit.Action(func() {
				m.launchAgentQuick(ag, "cli")
			}))
			hasLaunchItems = true
		}
		if hasLaunchItems {
			menu.Separator()
		}
		if !layout.showRawBtn {
			menu.Item(i18n.T("t_agents_action_raw_source")).Icon(uikit.MenuIconForSVG(uikit.IconCode)).OnClick(uikit.Action(func() {
				m.OpenAgentEditor(ag.Key, 1)
			}))
		}
		if ag.PrimaryConfigPath != "" {
			menu.Item(i18n.T("t_agents_action_dir_short")).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).OnClick(uikit.Action(func() {
				if !m.openRemoteParentInSFTP(ag.PrimaryConfigPath) {
					_ = registry.OpenInExplorer(ag.PrimaryConfigPath)
				}
			}))
		}
		if hasBuiltinCommandGuide(ag.Spec.ID) {
			menu.Item(i18n.T("t_cmdguide_btn_drawer_short")).Icon(uikit.MenuIconForSVG(uikit.IconBook)).OnClick(uikit.Action(func() {
				m.openCommandGuideForAgent(ag.Spec.ID)
			}))
		}
		if ag.OAuth != nil {
			menu.Item(i18n.T("t_agents_field_account")).Icon(uikit.MenuIconForSVG(uikit.IconSwitch)).OnClick(uikit.Action(func() {
				if m.host != nil {
					m.host.Navigate(host.ModuleAccounts, ag.Spec.ID)
				}
			}))
		}
		if !isAgentRemoteSFTP(ag) {
			menu.Separator()
			menu.Item(i18n.T("t_profiles_menu_clone_local")).Icon(uikit.MenuIconForSVG(uikit.IconBolt)).OnClick(uikit.Action(func() {
				m.OpenLocalTemplatesModal(ag.Key, "")
			}))
			m.appendAgentLifecycleMenuItems(menu, ag)
		}
	})
}

func (m *Module) renderAgentListRow(p uikit.Palette, ag registry.DiscoveredAgent, layout agentTableLayout) {
	selected := m.editorDrawer.Open && m.editorDrawer.AgentKey == ag.Key
	authBg, authFg, authLbl := m.agentAuthBadge(ag, p)
	protoBg, protoFg, protoLbl, _ := m.agentProtocolBadge(ag, p)
	epDisplay, epCopy := m.agentEffectiveEndpointDisplay(ag)

	box := ui.Column().Key("arow-"+ag.Key).Selectable().Style(s.Width(s.Fill), s.Overflow(s.Clip))
	uikit.StyleCard(box, p, selected, false)
	if !selected {
		hoverAttrs := []s.Attr{s.BorderColor(p.BorderStrong)}
		if p.CardBlurRadius == 0 && p.CardGradTop.A == 0 {
			hoverAttrs = append(hoverAttrs, s.Background(p.CardHover))
		}
		box.Style(s.Hover(hoverAttrs...))
	}
	box.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Width(layout.agentW), s.NoShrink(true), s.Gap(7), s.Align(s.Center)).Children(func() {
				uikit.RenderAgentIcon(p, ag.Spec.ID, 24)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Text(ag.Spec.Name).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
						if ag.Running {
							ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(p.Success), s.NoShrink(true))
						}
						if layout.tier >= 1 {
							m.renderInstallKindBadge(p, ag)
						}
					})
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						uikit.RenderOSIcon(p, m.resolveEnvOSFamily(ag.Env.ID, ag.Env.Label), 11, p.TextMuted)
						ui.Text(m.displayEnvChipLabel(ag.Env)).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
						m.renderAgentVersionPill(p, "l", ag)
					})
				})
			})

			modelRowTxt := firstNonEmpty(ag.Visual.Model, i18n.T("t_agents_field_model_short_default"))
			modelRowEl := ui.Text(modelRowTxt).Style(s.Width(layout.modelW), s.NoShrink(true), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(
				p.MonoWeight())), s.TextColor(p.Text), s.SingleLine(true)).Tooltip(modelRowTxt)
			if ag.Visual.Model != "" {
				modelRowEl.Direction(ui.LeftToRight)
			}

			ui.Column().Style(s.Grow(1), s.MinWidth(layout.authMinW), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
					uikit.RenderTinyTag(p, authBg, authFg, authLbl)
					if protoLbl != "" {
						uikit.RenderTinyTag(p, protoBg, protoFg, protoLbl)
					}
					if ag.OAuth != nil && ag.OAuth.Active && layout.tier >= 1 {
						ui.Text(uikit.TruncateText(m.formatAccountDisplay(ag.OAuth.Account), 20)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
					}
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					epRowEl := ui.Text(epDisplay).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(
						p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Tooltip(epDisplay)
					if epCopy != "" {
						epRowEl.Direction(ui.LeftToRight)
						uikit.RenderCopyIconButton(p, "l-ep-"+ag.Key, i18n.T("t_agents_copy_endpoint"), epCopy, m.copyTextToClipboard).Tooltip(epDisplay)
					}
				})
			})

			ui.Row().Style(s.Width(layout.profileW), s.NoShrink(true), s.Align(s.Center)).Children(func() {
				if !isAgentRemoteSFTP(ag) && len(registry.ProfileTargetFiles(ag)) > 0 {
					m.renderAgentProfileMenuButton(p, "l-profmenu-"+ag.Key, ag, true)
				} else {
					ui.Text("—").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
				}
			})

			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true)).Children(func() {
				if layout.showLaunchBtn {
					if target, ico, label, ok := m.primaryLaunchButtonInfo(ag, true); ok {
						uikit.RenderPillButton(p, "l-open-"+ag.Key, ico, label, true, func() {
							m.launchAgentQuick(ag, target)
						})
					}
				}
				uikit.RenderPillButton(p, "l-edit-"+ag.Key, uikit.IconEdit, i18n.T("t_agents_action_edit"), false, func() {
					m.OpenAgentEditor(ag.Key, 0)
				})
				if layout.showRawBtn {
					uikit.RenderPillButton(p, "l-raw-"+ag.Key, uikit.IconCode, i18n.T("t_agents_action_raw_source"), false, func() {
						m.OpenAgentEditor(ag.Key, 1)
					})
				}
				m.renderAgentTableMoreMenuButton(p, ag, layout)
			})
		})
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
