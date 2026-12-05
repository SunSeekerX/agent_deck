package ui

import (
	"fmt"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo/ui"
)

// Render 实现 host.Feature，渲染开发环境管理主工作台与 7 大子页签
func (m *Module) Render(c *ui.Context, p uikit.Palette) {
	locals := m.localEnvsForTools()
	curEnv, hasEnv := m.selectedEnvForTools()
	rep, hasRep := m.currentEnvReport()
	isScanning := hasEnv && m.scanning[curEnv.ID]

	ui.Column(c).Grow(1).MinHeight(0).Padding(10, 16).Gap(9).Children(func() {
		// 顶部环境切换与操作横幅
		ui.Row(c).Selectable().FillWidth().Padding(8, 12).Gap(10).Radius(11).AlignItems(ui.Center).Wrap().
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
			ui.Column(c).Grow(1).MinWidth(240).Gap(4).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_env_header_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					if isScanning {
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_env_badge_scanning"))
					} else if hasRep {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_env_badge_scanned", i18n.Args{"ms": rep.ElapsedMs}))
						if rep.OSArch != "" {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, rep.OSArch)
						}
					}
					m.renderNetworkStatusBadge(c, p)
				})
				// 多环境切换芯片（Windows 本机 + 各 WSL 发行版）
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_env_label_target_env")).FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
					for _, env := range locals {
						active := hasEnv && env.ID == curEnv.ID
						btn := ui.ButtonBase(c.Key("envs-"+env.ID)).Height(24).Padding(0, 9).Radius(99).
							AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(env.Label).Shrink(0)
						if active {
							btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
						} else if btn.Hovered() {
							btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
						} else {
							btn.Background(p.Canvas).Border(1, p.Border)
						}
						fg := p.TextSecondary
						if active {
							fg = p.Accent
						}
						btn.Children(func() {
							uikit.RenderOSIcon(c, p, m.resolveEnvOSFamily(env.ID, env.Label), 12, fg)
							ui.Text(c, env.Label).FontSize(p.FS(11.5)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
						})
						if btn.Clicked() {
							m.selectedEnvID = env.ID
							m.ClearPathSelection()
							m.ClearEnvVarSelection()
							m.ensureSelectedEnvScanned()
						}
					}
				})
			})
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
				if hasEnv && curEnv.Kind == envscan.KindWindows {
					if uikit.RenderPillButton(c, p, "env-top-refresh-env", uikit.IconBroadcast, i18n.T("t_env_vars_btn_refresh_env"), true) {
						m.RefreshWindowsEnvNowAsync()
					}
				}
				if uikit.RenderPillButton(c, p, "env-go-net", uikit.IconNetwork, i18n.T("t_env_btn_network_check"), false) {
					if m.host != nil {
						m.host.Navigate(host.ModuleNetwork, nil)
					}
				}
				if hasRep {
					if uikit.RenderPillButton(c, p, "env-copy-rep", uikit.IconCopy, i18n.T("t_env_btn_copy_report"), false) {
						m.copyToClipboard(i18n.T("t_env_copy_diag_report"), envmgr.FormatDiagnosticReport(*rep))
					}
				}
			})
		})

		// 1.5 扫描 / 切版本 / 写环境变量 / 下载 醒目动态 Loading 状态卡
		showingInlineDL := m.ws.DownloadActive && m.activeTab == 3 && m.ws.VersionsSubTab == 1 && m.ws.SelectedRuntimeID == m.ws.DownloadProgress.RuntimeID
		if isScanning || m.ws.Busy || (m.ws.DownloadActive && !showingInlineDL) {
			if m.ws.DownloadActive && !showingInlineDL {
				pr := m.ws.DownloadProgress
				etaPart := ""
				if eta := envmgr.FormatETA(pr.ETASeconds); eta != "" {
					etaPart = i18n.Tf("t_env_versions_dl_eta", i18n.Args{"eta": eta})
				}
				totalStr := "-"
				if pr.Total > 0 {
					totalStr = envmgr.FormatByteSize(pr.Total)
				}
				metrics := i18n.Tf("t_env_versions_dl_progress_rich", i18n.Args{
					"ver":   pr.Version,
					"stage": pr.Stage,
					"pct":   fmt.Sprintf("%.0f", pr.Percent),
					"done":  envmgr.FormatByteSize(pr.Downloaded),
					"total": totalStr,
					"speed": envmgr.FormatSpeed(pr.SpeedBps),
					"eta":   etaPart,
				})
				cmdLine := ""
				if pr.SourceURL != "" {
					cmdLine = "GET " + pr.SourceURL
				}
				uikit.RenderBusyLoadingCard(c, p, "env-top-dl", i18n.T("t_env_versions_download_title"), "", cmdLine, metrics, pr.Total > 0, float32(pr.Percent), i18n.T("t_env_versions_btn_cancel_dl"), m.CancelRuntimeDownload)
			} else {
				busyTitle := i18n.T("t_env_badge_scanning")
				busyDetail := i18n.T("t_env_tools_scanning")
				if m.ws.BusyLabel != "" {
					busyTitle = m.ws.BusyLabel
					busyDetail = ""
				}
				uikit.RenderBusyLoadingCard(c, p, "env-top-busy", busyTitle, busyDetail, "", "", false, 0, "", nil)
			}
		}

		// 7 个子视图切换条
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Shrink(0).Children(func() {
			tabs := []struct {
				idx   int
				label string
				icon  *ui.SVG
			}{
				{3, i18n.T("t_env_tab_versions"), uikit.IconLayers},
				{6, i18n.T("t_env_tab_store"), uikit.IconGrid},
				{4, i18n.T("t_env_tab_env_vars"), uikit.IconSliders},
				{5, i18n.T("t_env_tab_cache_project"), uikit.IconArchive},
				{1, i18n.T("t_env_tab_tools"), uikit.IconEnv},
				{2, i18n.T("t_env_tab_mirror_path"), uikit.IconSettings},
				{0, i18n.T("t_env_tab_preflight"), uikit.IconSparkle},
			}
			for _, tb := range tabs {
				if uikit.RenderPillButton(c, p, fmt.Sprintf("env-tab-%d", tb.idx), tb.icon, tb.label, m.activeTab == tb.idx) {
					m.activeTab = tb.idx
				}
			}
			if m.activeTab == 2 && hasRep && rep.NpmRegistry != "" {
				ui.Spacer(c)
				ui.Row(c).AlignItems(ui.Center).Gap(4).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("t_env_npm_registry_prefix")).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
					ui.Text(c, rep.NpmRegistry).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
				})
			}
		})

		if !hasEnv {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Icon(c, uikit.IconEnv).Size(28, 28).TextColor(p.TextMuted)
				ui.Text(c, i18n.T("t_env_empty_no_env")).FontSize(p.FS(13.5)).FontWeight(p.FW(600)).TextColor(p.Text)
			})
			return
		}

		if hasRep && rep.ScanError != "" {
			ui.Row(c).Selectable().FillWidth().Padding(8, 12).Gap(8).Radius(8).
				Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
				ui.Text(c, rep.ScanError).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
			})
		}

		switch m.activeTab {
		case 0:
			m.renderEnvPreflightTab(c, p, curEnv, rep, isScanning)
		case 1:
			m.renderEnvToolsTab(c, p, curEnv, rep, isScanning)
		case 2:
			m.renderEnvPathAndMirrorTab(c, p, curEnv, rep)
		case 4:
			m.renderEnvVarsAndPathTab(c, p, curEnv, rep)
		case 5:
			m.renderEnvCacheAndProjectTab(c, p, curEnv, rep)
		case 6:
			m.renderEnvStoreTab(c, p, curEnv, rep)
		default:
			m.renderEnvVersionsTab(c, p, curEnv, rep, isScanning)
		}
	})
}

// renderNetworkStatusBadge 通过 host.NetworkProbePort 窄服务展示全局网络探测状态徽标（禁止跨模块直接读 netReport）
func (m *Module) renderNetworkStatusBadge(c *ui.Context, p uikit.Palette) {
	netSvc, ok := host.UseService[host.NetworkProbePort](m.host)
	if !ok || netSvc == nil {
		return
	}
	total, pending, failed := netSvc.Summary()
	if total <= 0 {
		return
	}
	bg, fg := p.SuccessSoft, p.Success
	lbl := fmt.Sprintf("NET %d/%d", total-failed-pending, total)
	if pending > 0 {
		bg, fg = p.AccentSoft, p.Accent
		lbl = fmt.Sprintf("NET %d/%d", total-pending, total)
	} else if failed > 0 {
		bg, fg = p.WarningSoft, p.Warning
		lbl = fmt.Sprintf("NET %d/%d", total-failed, total)
	}
	btn := ui.ButtonBase(c.Key("env-net-summary")).Padding(2, 7).Radius(99).Background(bg).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Direction(ui.LeftToRight).Label(i18n.T("t_env_btn_network_check")).Shrink(0)
	btn.Children(func() {
		ui.Box(c).Size(5.5, 5.5).Radius(99).Background(fg).Shrink(0)
		ui.Text(c, lbl).FontSize(p.FS(10)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
	if btn.Clicked() && m.host != nil {
		m.host.Navigate(host.ModuleNetwork, nil)
	}
}

// renderAgentNetBadge 通过 host.NetworkProbePort 渲染目标 Agent 官网实时可达性延迟徽标
func (m *Module) renderAgentNetBadge(c *ui.Context, p uikit.Palette, agentID string) {
	netSvc, ok := host.UseService[host.NetworkProbePort](m.host)
	if !ok || netSvc == nil {
		return
	}
	results := netSvc.AgentProbeResults()
	pr, exists := results[agentID]
	if !exists || pr.CheckedAt.IsZero() {
		return
	}
	bg, fg := p.SuccessSoft, p.Success
	label := fmt.Sprintf("%dms", pr.LatencyMs)
	if !pr.OK {
		bg, fg = p.DangerSoft, p.Danger
		label = firstNonEmpty(pr.ErrorCode, i18n.T("t_supported_net_unreachable"))
	} else if pr.LatencyMs > 1200 {
		bg, fg = p.WarningSoft, p.Warning
	}
	btn := ui.ButtonBase(c.Key("env-netb-"+agentID)).Padding(2, 6).Radius(99).Background(bg).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Direction(ui.LeftToRight).Label(i18n.T("t_supported_net_badge_a11y")).Shrink(0)
	btn.Children(func() {
		ui.Box(c).Size(5.5, 5.5).Radius(99).Background(fg).Shrink(0)
		ui.Text(c, label).FontSize(p.FS(10)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(fg).SingleLine()
	})
	if btn.Clicked() && m.host != nil {
		m.host.Navigate(host.ModuleNetwork, "agent_site")
	}
}

// 页签 0：Agent 安装前依赖体检与终端一键安装
func (m *Module) renderEnvPreflightTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport, isScanning bool) {
	catalog := registry.Catalog()
	q := m.moduleQuery()

	ordered := make([]registry.AgentSpec, 0, len(catalog))
	for _, pass := range []int{0, 1, 2} {
		for _, spec := range catalog {
			if spec.Install == nil || len(spec.Install.Methods) == 0 {
				continue
			}
			isCoreCLI := spec.Tier == registry.TierCore && strings.EqualFold(spec.Category, "CLI")
			isOtherCLI := spec.Tier != registry.TierCore && strings.EqualFold(spec.Category, "CLI")
			switch pass {
			case 0:
				if !isCoreCLI {
					continue
				}
			case 1:
				if !isOtherCLI {
					continue
				}
			case 2:
				if isCoreCLI || isOtherCLI {
					continue
				}
			}
			if q != "" {
				hay := strings.ToLower(spec.Name + " " + spec.ID + " " + spec.Vendor + " " + spec.Category + " " +
					spec.CLICommand + " " + spec.Install.Summary + " " + localizedInstallSummary(spec) + " " + localizedAgentDesc(spec))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			ordered = append(ordered, spec)
		}
	}

	var activeSpec registry.AgentSpec
	foundActive := false
	for _, sp := range ordered {
		if sp.ID == m.selectedAgentID {
			activeSpec = sp
			foundActive = true
			break
		}
	}
	if !foundActive && len(ordered) > 0 {
		activeSpec = ordered[0]
		m.selectedAgentID = activeSpec.ID
		foundActive = true
	}

	ui.Row(c).Grow(1).MinHeight(0).Gap(12).AlignItems(ui.Stretch).Children(func() {
		// 左侧：支持体检的 Agent 清单
		ui.Column(c).Width(216).Shrink(0).MinHeight(0).Radius(11).
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Clip().Children(func() {
			ui.Row(c).Padding(8, 10).AlignItems(ui.Center).Gap(6).Background(p.SurfaceSub).Children(func() {
				ui.Text(c, i18n.T("t_env_preflight_select_agent")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
				if isScanning {
					uikit.RenderLoadingDots(c, "pf-list-scan", p.Accent, 3)
				} else {
					ui.Textf(c, "%d", len(ordered)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
				}
			})
			if isScanning {
				uikit.RenderIndeterminateBar(c, p, "pf-list-bar", p.Accent, 1.5)
			} else {
				ui.Box(c).Height(1).FillWidth().Background(p.Divider)
			}
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(6).Gap(4).Children(func() {
					for _, sp := range ordered {
						selected := foundActive && sp.ID == activeSpec.ID
						cliInstalled := false
						cliVer := ""
						if rep != nil {
							if cli, ok := rep.FindAgentCLI(sp.ID); ok && cli.Installed {
								cliInstalled = true
								cliVer = cli.Version
							}
						}
						btn := ui.ButtonBase(c.Key("env-ag-"+sp.ID)).FillWidth().Padding(7, 9).Radius(8).
							AlignItems(ui.Center).Gap(8).Justify(ui.Start).Cursor(ui.CursorPointer).Label(sp.Name)
						if selected {
							btn.Background(p.CardSelected).Border(1, p.BorderAccent)
						} else if btn.Hovered() {
							btn.Background(p.SurfaceSub)
						}
						btn.Children(func() {
							uikit.RenderAgentIcon(c, p, sp.ID, 24)
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(c, sp.Name).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
								sub := sp.Category
								if sp.CLICommand != "" {
									sub = sp.CLICommand
								}
								if cliVer != "" {
									sub += " · v" + cliVer
								}
								ui.Text(c, sub).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
							})
							if cliInstalled {
								uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_tag_installed"))
							} else {
								uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_tag_not_installed"))
							}
						})
						if btn.Clicked() {
							m.selectedAgentID = sp.ID
						}
					}
				})
			})
		})

		// 右侧：前置依赖体检详情与终端安装工作台
		ui.Scroll(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			if !foundActive {
				ui.Column(c).Grow(1).Center().Padding(40).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_env_preflight_no_match")).FontSize(p.FS(13)).TextColor(p.TextMuted)
				})
				return
			}

			cfgDetected := m.hasDiscoveredAgentInEnv(curEnv.ID, activeSpec.ID)
			pf := envmgr.EvaluateAgentPreflight(activeSpec, curEnv, rep, cfgDetected)

			methodIdx := pf.RecommendedIdx
			if savedIdx, ok := m.selectedMethod[activeSpec.ID]; ok && savedIdx >= 0 && savedIdx < len(pf.Methods) {
				methodIdx = savedIdx
			}

			ui.Column(c).Selectable().Gap(8).Padding(0, 2, 14, 0).Children(func() {
				// 1. 目标 Agent 概览与链接卡
				ui.Column(c).Padding(10, 14).Gap(6).Radius(11).
					Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(11).Wrap().Children(func() {
						uikit.RenderAgentIcon(c, p, activeSpec.ID, 38)
						ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
								ui.Text(c, activeSpec.Name).FontSize(p.FS(15)).FontWeight(p.FW(700)).TextColor(p.Text)
								uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, curEnv.Label)
								if pf.CLIInstalled {
									verLbl := i18n.T("t_env_badge_cli_installed")
									if pf.CLIVersion != "" {
										verLbl = "CLI v" + pf.CLIVersion
									}
									uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, verLbl)
								} else {
									uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_env_badge_cli_missing"))
								}
								m.renderAgentNetBadge(c, p, activeSpec.ID)
							})
							ui.Text(c, localizedInstallSummary(activeSpec)).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
						})
						if cfgDetected {
							if uikit.RenderPillButton(c, p, "env-open-cfg-"+activeSpec.ID, uikit.IconEdit, i18n.T("t_env_btn_configure"), true) {
								if m.host != nil {
									m.host.Navigate(host.ModuleAgents, nil)
									if ed := m.host.Editor(); ed != nil {
										_ = ed.OpenAgentConfig(curEnv.ID+":"+activeSpec.ID, 0)
									}
								}
							}
						}
					})

					if pf.CLIPath != "" {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Padding(6, 9).Radius(7).Background(p.SurfaceSub).Children(func() {
							ui.Text(c, i18n.T("t_env_label_executable_path")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
							ui.Text(c, pf.CLIPath).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
							uikit.RenderCopyIconButton(c, p, "env-clipath-"+activeSpec.ID, i18n.T("t_env_copy_cli_path"), pf.CLIPath, m.copyToClipboard)
						})
					}

					// 明文展示官网与开源仓库直达链接
					ui.Column(c).Gap(3).Padding(6, 9).Radius(7).Background(p.SurfaceSub).Children(func() {
						if activeSpec.Homepage != "" {
							m.renderExplicitURLRow(c, p, "env-url-home-"+activeSpec.ID, i18n.T("t_env_url_homepage"), activeSpec.Homepage, i18n.Tf("t_env_url_homepage_title", i18n.Args{"name": activeSpec.Name}))
						}
						if activeSpec.RepoURL != "" && !strings.EqualFold(strings.TrimRight(activeSpec.RepoURL, "/"), strings.TrimRight(activeSpec.Homepage, "/")) {
							m.renderExplicitURLRow(c, p, "env-url-repo-"+activeSpec.ID, i18n.T("t_env_url_repo"), activeSpec.RepoURL, i18n.Tf("t_env_url_repo_title", i18n.Args{"name": activeSpec.Name}))
						}
					})
				})

				// 1.5 安装医生：检测 PowerShell 执行策略与冲突 Agent 环境变量并支持带快照一键修复
				m.renderEnvDoctorCard(c, p, curEnv, activeSpec.ID, rep)

				if len(pf.Methods) == 0 {
					ui.Row(c).Padding(12, 14).Radius(10).Background(p.Card).Border(1, p.Border).Children(func() {
						ui.Text(c, i18n.T("t_env_preflight_no_methods")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
					})
					return
				}

				// 2. 安装方式选择芯片
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_env_label_install_method")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
					for i, mt := range pf.Methods {
						lbl := localizedInstallMethodLabel(activeSpec.ID, mt.Method)
						if mt.Ready {
							lbl += " ✓"
						}
						if uikit.RenderToggleChip(c, p, fmt.Sprintf("env-m-%s-%d", activeSpec.ID, i), lbl, i == methodIdx) {
							m.selectedMethod[activeSpec.ID] = i
							methodIdx = i
						}
					}
				})

				curMethod := pf.Methods[methodIdx]

				// 3. 前置环境依赖体检明细卡
				ui.Column(c).Padding(10, 14).Gap(6).Radius(11).
					Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Text(c, i18n.T("t_env_preflight_deps_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if isScanning {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_env_badge_scanning_short"))
						} else if curMethod.Ready {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_badge_deps_ready"))
						} else {
							uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.Tf("t_env_badge_deps_blocking", i18n.Args{"count": curMethod.MissingCount + curMethod.WarnCount}))
						}
					})

					if len(curMethod.Checks) == 0 {
						ui.Text(c, i18n.T("t_env_preflight_no_deps")).FontSize(p.FS(12)).TextColor(p.Success)
					} else {
						for idx, chk := range curMethod.Checks {
							m.renderRequirementCheckRow(c, p, curEnv, activeSpec.ID, curMethod.Method.ID, fmt.Sprintf("%s-%d-%d", activeSpec.ID, methodIdx, idx), chk)
						}
					}
				})

				// 4. 一键安装 / 升级 / 验证操作卡
				ui.Column(c).Padding(10, 14).Gap(7).Radius(11).
					Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Text(c, i18n.T("t_env_install_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if curMethod.Method.VerifyCmd != "" {
							ui.Row(c).AlignItems(ui.Center).Gap(4).Shrink(0).Children(func() {
								ui.Text(c, i18n.T("t_env_install_verify_prefix")).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
								ui.Text(c, curMethod.Method.VerifyCmd).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
							})
						}
					})

					if notes := localizedInstallMethodNotes(activeSpec.ID, curMethod.Method); notes != "" {
						ui.Text(c, notes).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
					}

					if curMethod.Method.Command != "" {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(9, 11).Radius(8).
							Background(p.CodeBg).Border(1, p.Border).Children(func() {
							ui.Text(c, curMethod.Method.Command).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1)
							uikit.RenderCopyPillButton(c, p, "env-cmd-"+activeSpec.ID, i18n.T("t_env_btn_copy_cmd"), i18n.Tf("t_env_copy_install_cmd", i18n.Args{"name": activeSpec.Name}), curMethod.Method.Command, m.copyToClipboard)
						})

						ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
							actLabel := i18n.T("t_env_btn_install_embedded")
							actCmd := curMethod.Method.Command
							if pf.CLIInstalled && curMethod.Method.UpgradeCmd != "" {
								actLabel = i18n.T("t_env_btn_upgrade_embedded")
								actCmd = curMethod.Method.UpgradeCmd
							}
							if uikit.RenderPrimaryAction(c, p, "env-run-emb-"+activeSpec.ID, uikit.IconTerminal, actLabel) {
								m.runInstallCommandInTerminal(i18n.Tf("t_env_term_install_title", i18n.Args{"name": activeSpec.Name}), actCmd, curEnv, false)
							}
							if uikit.RenderPillButton(c, p, "env-run-ext-"+activeSpec.ID, uikit.IconExternalLink, i18n.T("t_env_btn_install_external"), false) {
								m.runInstallCommandInTerminal(i18n.Tf("t_env_term_install_title", i18n.Args{"name": activeSpec.Name}), actCmd, curEnv, true)
							}
							if pf.CLIInstalled && curMethod.Method.Command != actCmd {
								if uikit.RenderPillButton(c, p, "env-reinst-"+activeSpec.ID, uikit.IconDownload, i18n.T("t_env_btn_reinstall"), false) {
									m.runInstallCommandInTerminal(i18n.Tf("t_env_term_reinstall_title", i18n.Args{"name": activeSpec.Name}), curMethod.Method.Command, curEnv, false)
								}
							}
							if uikit.RenderPillButton(c, p, "env-rescan-"+activeSpec.ID, uikit.IconRefresh, i18n.T("t_env_btn_rescan_after"), false) {
								m.ScanEnvAsync(curEnv, true)
							}
						})
					} else if curMethod.Method.DownloadURL != "" {
						ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
							if uikit.RenderPrimaryAction(c, p, "env-dl-"+activeSpec.ID, uikit.IconDownload, i18n.T("t_env_btn_open_download")) {
								m.openExternalURL(i18n.Tf("t_env_url_download_title", i18n.Args{"name": activeSpec.Name}), curMethod.Method.DownloadURL)
							}
							uikit.RenderCopyPillButton(c, p, "env-dl-cp-"+activeSpec.ID, i18n.T("t_env_btn_copy_download_url"), i18n.Tf("t_env_copy_download_url", i18n.Args{"name": activeSpec.Name}), curMethod.Method.DownloadURL, m.copyToClipboard)
						})
					}
				})
			})
		})
	})
}

func (m *Module) renderExplicitURLRow(c *ui.Context, p uikit.Palette, key, badgeLabel, rawURL, toastTitle string) {
	ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, badgeLabel).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
		linkBtn := ui.ButtonBase(c.Key(key)).Grow(1).MinWidth(0).Height(21).Padding(0, 4).Radius(5).
			Justify(ui.Start).AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).
			Label(i18n.Tf("t_supported_url_open_a11y", i18n.Args{"title": toastTitle, "url": rawURL}))
		if linkBtn.Hovered() {
			linkBtn.Background(p.AccentSoft)
		}
		fg := p.Accent
		if linkBtn.Hovered() {
			fg = p.AccentHover
		}
		linkBtn.Children(func() {
			ui.Text(c, rawURL).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(fg).Direction(ui.LeftToRight).Grow(1).SingleLine()
			ui.Icon(c, uikit.IconExternalLink).Size(9.5, 9.5).TextColor(fg).Shrink(0)
		})
		if linkBtn.Clicked() {
			m.openExternalURL(toastTitle, rawURL)
		}
		uikit.RenderCopyIconButton(c, p, key+"-cp", i18n.Tf("t_supported_copy_link_label", i18n.Args{"title": toastTitle}), rawURL, m.copyToClipboard)
	})
}

func (m *Module) renderRequirementCheckRow(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, agentID, methodID, key string, chk envmgr.RequirementCheck) {
	bg := p.SurfaceSub
	badgeBg, badgeFg, badgeTxt := p.SuccessSoft, p.Success, i18n.T("t_env_req_satisfied")
	switch chk.Severity {
	case "missing":
		badgeBg, badgeFg, badgeTxt = p.DangerSoft, p.Danger, i18n.T("t_env_req_missing")
	case "warn":
		badgeBg, badgeFg, badgeTxt = p.WarningSoft, p.Warning, i18n.T("t_env_req_warn")
	}
	reqLabel := localizedInstallReqLabel(agentID, methodID, chk.Req)
	reqReason := localizedInstallReqReason(agentID, methodID, chk.Req)

	ui.Row(c.Key("req-"+key)).FillWidth().Padding(6, 10).Gap(9).Radius(8).
		Background(bg).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(7, 7).Radius(99).Background(badgeFg).Shrink(0)
		m.renderEnvToolIcon(c, p, chk.Req.ToolID, reqLabel, "", chk.FixURL, chk.DetectedPath, 20)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, reqLabel).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
				uikit.RenderBadge(c, p, badgeBg, badgeFg, badgeTxt)
				if chk.Req.Optional {
					uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, i18n.T("t_env_req_optional"))
				}
				ui.Text(c, chk.Message).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
			})
			if chk.DetectedPath != "" {
				ui.Text(c, chk.DetectedPath).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			} else if reqReason != "" {
				ui.Text(c, i18n.Tf("t_env_req_reason", i18n.Args{"reason": reqReason})).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
			}
		})

		if !chk.Satisfied {
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
				if chk.FixCommand != "" && !strings.HasPrefix(chk.FixCommand, "ms-windows-store://") {
					if uikit.RenderPillButton(c, p, "fix-run-"+key, uikit.IconTerminal, i18n.T("t_env_btn_term_install"), true) {
						m.runInstallCommandInTerminal(i18n.Tf("t_env_term_install_dep_title", i18n.Args{"name": reqLabel}), chk.FixCommand, curEnv, false)
					}
					uikit.RenderCopyIconButton(c, p, "fix-cp-"+key, i18n.T("t_env_copy_dep_cmd"), chk.FixCommand, m.copyToClipboard)
				}
				if chk.FixURL != "" {
					if uikit.RenderIconButton(c, p, "fix-url-"+key, uikit.IconExternalLink, i18n.T("t_env_btn_open_download"), false) {
						m.openExternalURL(i18n.Tf("t_env_url_homepage_title", i18n.Args{"name": reqLabel}), chk.FixURL)
					}
				}
			})
		}
	})
}

// 页签 1：核心运行时、包管理器与 Agent CLI 全量扫描列表
func (m *Module) renderEnvToolsTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport, isScanning bool) {
	if rep == nil {
		ui.Column(c).Grow(1).Center().Padding(24).Gap(10).Children(func() {
			if isScanning {
				ui.Box(c).Width(480).MaxWidth(640).Children(func() {
					uikit.RenderBusyLoadingCard(c, p, "env-tools-scan", i18n.T("t_env_badge_scanning"), i18n.T("t_env_tools_scanning"), "", "", false, 0, "", nil)
				})
			} else if uikit.RenderPrimaryAction(c, p, "env-tools-scan-now", uikit.IconRefresh, i18n.T("t_env_btn_scan_now")) {
				m.ScanEnvAsync(curEnv, true)
			}
		})
		return
	}

	allItems := make([]envmgr.ToolInfo, 0, len(rep.Tools)+len(rep.AgentCLIs))
	allItems = append(allItems, rep.Tools...)
	allItems = append(allItems, rep.AgentCLIs...)

	filtered := filterEnvTools(allItems, m.toolFilter, m.moduleQuery())

	ui.Column(c).Grow(1).MinHeight(0).Gap(8).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Shrink(0).Children(func() {
			chips := []struct {
				id, label string
			}{
				{"all", i18n.Tf("t_env_tools_filter_all", i18n.Args{"count": len(allItems)})},
				{"ok", i18n.T("t_env_tools_filter_installed")},
				{"missing", i18n.T("t_env_tools_filter_missing")},
				{"runtime", i18n.T("t_env_cat_runtime")},
				{"pkgmgr", i18n.T("t_env_cat_pkgmgr")},
				{"dev", i18n.T("t_env_cat_dev")},
				{"agent_cli", i18n.T("t_env_cat_agent_cli")},
			}
			for _, ch := range chips {
				if uikit.RenderToggleChip(c, p, "envtf-"+ch.id, ch.label, m.toolFilter == ch.id) {
					m.toolFilter = ch.id
				}
			}
			ui.Spacer(c)
			ui.Text(c, i18n.Tf("t_env_tools_showing_count", i18n.Args{"count": len(filtered)})).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.TextMuted)
		})

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Selectable().Gap(6).Padding(0, 2, 14, 0).Children(func() {
				m.renderEnvDoctorCard(c, p, curEnv, firstNonEmpty(m.selectedAgentID, "claude"), rep)
				for _, t := range filtered {
					m.renderEnvToolRow(c, p, curEnv, rep, t)
				}
			})
		})
	})
}

func filterEnvTools(allItems []envmgr.ToolInfo, filter, query string) []envmgr.ToolInfo {
	q := strings.ToLower(strings.TrimSpace(query))
	filtered := make([]envmgr.ToolInfo, 0, len(allItems))
	for _, t := range allItems {
		switch filter {
		case "ok":
			if !t.Installed {
				continue
			}
		case "missing":
			if t.Installed || t.Status == envmgr.ToolStatusUnknown {
				continue
			}
		case "runtime", "pkgmgr", "dev", "agent_cli":
			if t.Category != filter {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(t.Name + " " + t.ID + " " + t.Command + " " + t.Version + " " + t.Path + " " + envToolCategoryLabel(t.Category))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, t)
	}
	return filtered
}

func (m *Module) renderEnvToolRow(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport, t envmgr.ToolInfo) {
	statusBg, statusFg, statusTxt := p.SurfaceSub, p.TextMuted, i18n.T("t_env_tool_status_missing")
	switch t.Status {
	case envmgr.ToolStatusOK:
		statusBg, statusFg, statusTxt = p.SuccessSoft, p.Success, i18n.T("t_env_tool_status_ok")
	case envmgr.ToolStatusWarn:
		statusBg, statusFg, statusTxt = p.WarningSoft, p.Warning, i18n.T("t_env_tool_status_not_in_path")
	case envmgr.ToolStatusUnknown:
		statusBg, statusFg, statusTxt = p.WarningSoft, p.Warning, i18n.T("t_network_status_unknown")
	}

	installCmd := t.InstallCmdWin
	if curEnv.Kind != envscan.KindWindows {
		installCmd = t.InstallCmdUnix
	}

	row := ui.Row(c.Key("envtool-"+t.ID)).FillWidth().Padding(8, 12).Gap(10).Radius(9).
		AlignItems(ui.Center).Background(p.Card).Border(1, p.Border)
	if row.Hovered() {
		row.Background(p.CardHover).Border(1, p.BorderStrong)
	}
	row.Children(func() {
		ui.Box(c).Size(7, 7).Radius(99).Background(statusFg).Shrink(0)
		m.renderEnvToolIcon(c, p, t.ID, t.Name, t.AgentID, "", t.Path, 24)
		ui.Column(c).Width(m.kvLabelWidth(155, 178)).Shrink(0).Gap(1).Children(func() {
			ui.Text(c, t.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
			ui.Text(c, envToolCategoryLabel(t.Category)+" · "+t.Command).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
		})
		uikit.RenderBadge(c, p, statusBg, statusFg, statusTxt)

		rtJump, gmJump := envmgr.ToolToRuntimeAndManager(t.ID)
		if t.Installed && t.Category == "runtime" && rtJump != "" {
			if mgr := shortRuntimeManagerLabel(runtimeManagerForID(rep, rtJump)); mgr != "" {
				uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_env_versions_managed_by", i18n.Args{"mgr": mgr}))
			}
		}

		verText := "-"
		if t.Version != "" {
			verText = "v" + t.Version
		}
		ui.Text(c, verText).Width(92).Shrink(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()

		pathOrHint := t.Path
		if pathOrHint == "" {
			pathOrHint = firstNonEmpty(t.Detail, installCmd, i18n.T("t_env_tools_no_binary"))
		}
		pathTxt := ui.Text(c, pathOrHint).Grow(1).MinWidth(0).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).SingleLine()
		if t.Path != "" || (t.Detail == "" && installCmd != "") {
			pathTxt.Direction(ui.LeftToRight)
		}

		if t.Path != "" {
			if curEnv.Kind == envscan.KindWindows {
				if uikit.RenderIconButton(c, p, "toolopen-"+t.ID, uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
					m.openLocalPathInExplorer(t.Path)
				}
			}
			uikit.RenderCopyIconButton(c, p, "toolp-"+t.ID, i18n.Tf("t_env_copy_tool_path", i18n.Args{"name": t.Name}), t.Path, m.copyToClipboard)
		}
		if t.Installed && t.Category == "pkgmgr" && gmJump != "" {
			if uikit.RenderPillButton(c, p, "tool-gpkg-"+t.ID, uikit.IconGrid, i18n.T("t_env_gpkg_btn_manage"), false) {
				m.OpenRuntimeGlobalPackages(rtJump, gmJump)
			}
		} else if t.Installed && rtJump != "" {
			if uikit.RenderPillButton(c, p, "tool-rt-"+t.ID, uikit.IconLayers, i18n.T("t_env_tools_btn_manage_versions"), false) {
				m.OpenRuntimeVersions(rtJump)
			}
		}
		if t.AgentID != "" && !t.Installed {
			if uikit.RenderPillButton(c, p, "tool-pf-"+t.ID, uikit.IconSparkle, i18n.T("t_env_btn_preflight"), false) {
				m.OpenAgentDoctor(t.AgentID)
			}
		} else if !t.Installed && t.Status != envmgr.ToolStatusUnknown && installCmd != "" && !strings.HasPrefix(installCmd, "ms-windows-store://") {
			if uikit.RenderPillButton(c, p, "tool-ins-"+t.ID, uikit.IconTerminal, i18n.T("t_env_btn_term_install"), false) {
				m.runInstallCommandInTerminal(i18n.Tf("t_env_term_install_title", i18n.Args{"name": t.Name}), installCmd, curEnv, false)
			}
		}
		if t.DownloadURL != "" {
			if uikit.RenderIconButton(c, p, "tool-url-"+t.ID, uikit.IconExternalLink, i18n.T("t_env_btn_open_site_tip"), false) {
				m.openExternalURL(t.Name, t.DownloadURL)
			}
		}
	})
}

// 页签 2：代理配置、npm/多生态镜像源一键切换与 Windows 用户 PATH 安全修复
func (m *Module) renderEnvPathAndMirrorTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport) {
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(12).Padding(0, 2, 16, 0).Children(func() {
			// 卡片 1：npm 镜像源管理
			ui.Column(c).Padding(13, 16).Gap(9).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					m.renderEnvToolIcon(c, p, "npm", "npm", "", "", "", 20)
					ui.Text(c, i18n.T("t_env_mirror_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					curReg := i18n.T("t_env_mirror_npm_missing")
					hasReg := rep != nil && rep.NpmRegistry != ""
					if hasReg {
						curReg = rep.NpmRegistry
					}
					if hasReg {
						ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, curReg)
						})
					} else {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, curReg)
					}
				})
				ui.Text(c, i18n.T("t_env_mirror_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

				orderedRegs := orderedNpmRegistries(i18n.PreferChineseRegion(m.effectiveLocale()))
				activeHint := ""
				ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					for _, preset := range orderedRegs {
						lbl := i18n.Lookup("t_envmgr_npm_reg_"+preset.ID+"_label", preset.Label)
						hint := i18n.Lookup("t_envmgr_npm_reg_"+preset.ID+"_hint", preset.Hint)
						isCurrent := rep != nil && strings.EqualFold(strings.TrimRight(rep.NpmRegistry, "/"), strings.TrimRight(preset.URL, "/"))
						if isCurrent && hint != "" {
							activeHint = hint
						}
						if uikit.RenderPillButton(c, p, "npmreg-"+preset.ID, uikit.IconSwitch, lbl, isCurrent) {
							m.SwitchNpmRegistryAsync(curEnv, preset.URL, lbl)
						}
					}
				})
				if activeHint == "" && len(orderedRegs) > 0 {
					activeHint = i18n.Lookup("t_envmgr_npm_reg_"+orderedRegs[0].ID+"_hint", orderedRegs[0].Hint)
				}
				if activeHint != "" {
					ui.Text(c, activeHint).FontSize(p.FS(11)).TextColor(p.TextMuted)
				}

				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					box := ui.Row(c).Grow(1).MinWidth(0).Height(30).Padding(0, 9).Radius(7).
						Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
					box.Children(func() {
						ui.TextInputBase(c.Key("env-npmreg-input"), &m.npmRegDraft).
							Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
							Placeholder(i18n.T("t_env_mirror_placeholder")).Label(i18n.T("t_env_mirror_input_a11y"))
					})
					if uikit.RenderPrimaryAction(c, p, "env-npmreg-apply", uikit.IconCheck, i18n.T("t_env_mirror_btn_apply")) {
						m.SwitchNpmRegistryAsync(curEnv, m.npmRegDraft, i18n.T("t_env_mirror_custom_name"))
					}
				})
			})

			// 卡片 1.5：Go / Python pip / uv / Rustup 多生态镜像源一键切换
			if rep != nil && len(rep.Mirrors) > 1 {
				ui.Column(c).Padding(13, 16).Gap(9).Radius(11).
					Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Icon(c, uikit.IconGlobe).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_env_eco_mirror_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					})
					ui.Text(c, i18n.T("t_env_eco_mirror_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

					for _, eco := range rep.Mirrors {
						if eco.EcoID == "npm" {
							continue
						}
						e := eco
						ui.Column(c.Key("eco-"+e.EcoID)).Padding(9, 12).Gap(6).Radius(9).
							Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
								m.renderEnvToolIcon(c, p, e.EcoID, e.Name, "", "", "", 18)
								ui.Text(c, e.Name).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
								if !e.Available {
									uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, i18n.T("t_env_tag_not_installed"))
								}
								cur := e.CurrentURL
								if cur == "" {
									cur = i18n.T("t_env_eco_mirror_default_unset")
								}
								ui.Spacer(c)
								ui.Text(c, cur).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
							})
							ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
								for _, pr := range e.Presets {
									lbl := i18n.Lookup("t_envmgr_eco_mirror_"+pr.ID+"_label", pr.Label)
									isCur := e.CurrentURL != "" && strings.EqualFold(strings.TrimRight(e.CurrentURL, "/"), strings.TrimRight(pr.URL, "/"))
									if uikit.RenderPillButton(c, p, "ecom-"+e.EcoID+"-"+pr.ID, uikit.IconSwitch, lbl, isCur) {
										m.SwitchEcoMirrorAsync(curEnv, e.EcoID, pr.URL, lbl)
									}
								}
							})
						})
					}
				})
			}

			// 卡片 2：代理态势与终端一键注入脚本
			ui.Column(c).Padding(13, 16).Gap(9).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Icon(c, uikit.IconNetwork).Size(15, 15).TextColor(p.Cyan).Shrink(0)
					ui.Text(c, i18n.T("t_env_proxy_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if rep != nil && rep.Proxy.EffectiveProxy != "" {
						ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
							uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, envmgr.RedactProxyURL(rep.Proxy.EffectiveProxy))
						})
					} else {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_proxy_none_badge"))
					}
				})

				if rep != nil && rep.Proxy.Warning != "" {
					ui.Row(c).Padding(8, 10).Gap(7).Radius(7).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.32)).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconAlert).Size(13.5, 13.5).TextColor(p.Warning).Shrink(0)
						ui.Text(c, rep.Proxy.Warning).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
					})
				}

				if m.proxyDraft == "" {
					if rep != nil && rep.Proxy.EffectiveProxy != "" {
						m.proxyDraft = rep.Proxy.EffectiveProxy
					} else {
						m.proxyDraft = "http://127.0.0.1:7897"
					}
				}
				scripts := envmgr.BuildProxyScripts(m.proxyDraft)

				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_env_proxy_target_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
					box := ui.Row(c).Grow(1).MinWidth(200).Height(30).Padding(0, 9).Radius(7).
						Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
					box.Children(func() {
						ui.TextInputBase(c.Key("env-proxy-draft"), &m.proxyDraft).
							Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
							Placeholder(i18n.T("t_env_proxy_placeholder")).Label(i18n.T("t_env_proxy_input_a11y"))
					})
					if uikit.RenderPillButton(c, p, "env-proxy-term", uikit.IconTerminal, i18n.T("t_env_proxy_btn_open_term"), true) {
						cmd := scripts.PowerShellSet
						if curEnv.Kind != envscan.KindWindows {
							cmd = scripts.BashSet
						}
						m.runInstallCommandInTerminal(i18n.Tf("t_env_term_proxy_title", i18n.Args{"url": scripts.ProxyURL}), cmd, curEnv, false)
					}
				})

				m.renderScriptCopyRow(c, p, "ps-set", i18n.T("t_env_proxy_ps_set"), scripts.PowerShellSet)
				m.renderScriptCopyRow(c, p, "ps-unset", i18n.T("t_env_proxy_ps_unset"), scripts.PowerShellUnset)
				m.renderScriptCopyRow(c, p, "bash-set", i18n.T("t_env_proxy_bash_set"), scripts.BashSet)
				m.renderScriptCopyRow(c, p, "cmd-set", i18n.T("t_env_proxy_cmd_set"), scripts.CMDSet)
			})

			// 卡片 3：关键工具目录 PATH 健康体检与 Windows 一键安全写入
			ui.Column(c).Padding(13, 16).Gap(9).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Icon(c, uikit.IconFolder).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_env_path_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if rep != nil {
						ui.Text(c, i18n.Tf("t_env_path_entry_count", i18n.Args{"count": len(rep.PathEntries)})).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
					}
				})
				ui.Text(c, i18n.T("t_env_path_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

				if rep == nil || len(rep.PathDiags) == 0 {
					ui.Text(c, i18n.T("t_env_path_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
				} else {
					for _, pd := range rep.PathDiags {
						m.renderPathDiagRow(c, p, curEnv, pd)
					}
				}
			})
		})
	})
}

func (m *Module) renderScriptCopyRow(c *ui.Context, p uikit.Palette, key, label, cmd string) {
	ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(6, 9).Radius(7).Background(p.SurfaceSub).Children(func() {
		ui.Text(c, label).Width(m.kvLabelWidth(138, 168)).Shrink(0).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
		ui.Text(c, cmd).Grow(1).MinWidth(0).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
		uikit.RenderCopyPillButton(c, p, "pscr-"+key, i18n.T("t_env_btn_copy"), label, cmd, m.copyToClipboard)
	})
}

func (m *Module) renderPathDiagRow(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, pd envmgr.PathDiagnostic) {
	badgeBg, badgeFg, badgeTxt := p.SurfaceSub, p.TextMuted, i18n.T("t_env_path_status_missing_dir")
	if pd.ExistsOnDisk && pd.InPath {
		badgeBg, badgeFg, badgeTxt = p.SuccessSoft, p.Success, i18n.T("t_env_path_status_in_path")
	} else if pd.ExistsOnDisk && !pd.InPath {
		badgeBg, badgeFg, badgeTxt = p.WarningSoft, p.Warning, i18n.T("t_env_path_status_not_in_path")
	} else if pd.InPath {
		badgeBg, badgeFg, badgeTxt = p.AccentSoft, p.Accent, i18n.T("t_env_path_status_configured")
	}
	pdLabel := i18n.Lookup("t_envmgr_path_"+pd.ID+"_label", i18n.Lookup("t_env_path_preset_"+pd.ID+"_label", pd.Label))
	pdHint := i18n.Lookup("t_envmgr_path_"+pd.ID+"_hint", i18n.Lookup("t_env_path_preset_"+pd.ID+"_hint", pd.Hint))

	ui.Row(c.Key("pdiag-"+pd.ID)).FillWidth().Padding(8, 10).Gap(10).Radius(8).
		Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(7, 7).Radius(99).Background(badgeFg).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, pdLabel).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
				uikit.RenderBadge(c, p, badgeBg, badgeFg, badgeTxt)
			})
			ui.Text(c, pd.Dir).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
			if pdHint != "" {
				ui.Text(c, pdHint).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
			}
		})
		uikit.RenderCopyIconButton(c, p, "pdiag-cp-"+pd.ID, i18n.T("t_env_copy_dir_path"), pd.Dir, m.copyToClipboard)
		if curEnv.Kind == envscan.KindWindows && pd.CanAutoFix {
			if uikit.RenderPrimaryAction(c, p, "pdiag-fix-"+pd.ID, uikit.IconPlus, i18n.T("t_env_path_btn_append")) {
				m.RequestAppendUserPath(pd.Dir, pdLabel)
			}
		}
	})
}

func orderedNpmRegistries(preferCN bool) []envmgr.NpmRegistryPreset {
	src := envmgr.BuiltinNpmRegistries
	out := make([]envmgr.NpmRegistryPreset, 0, len(src))
	if preferCN {
		for _, r := range src {
			if r.ID != "official" {
				out = append(out, r)
			}
		}
		for _, r := range src {
			if r.ID == "official" {
				out = append(out, r)
			}
		}
		return out
	}
	for _, r := range src {
		if r.ID == "official" {
			out = append(out, r)
		}
	}
	for _, r := range src {
		if r.ID != "official" {
			out = append(out, r)
		}
	}
	return out
}

func envToolCategoryLabel(cat string) string {
	switch cat {
	case "runtime":
		return i18n.T("t_env_cat_runtime")
	case "pkgmgr":
		return i18n.T("t_env_cat_pkgmgr")
	case "dev":
		return i18n.T("t_env_cat_dev")
	case "agent_cli":
		return i18n.T("t_env_cat_agent_cli")
	default:
		return cat
	}
}

func localizedAgentDesc(spec registry.AgentSpec) string {
	desc := strings.TrimSpace(i18n.Lookup("t_registry_agent_"+spec.ID+"_desc", spec.Description))
	if desc == "" {
		desc = i18n.Lookup("t_registry_agent_"+spec.ID+"_reload_hint", spec.ReloadHint)
	}
	return desc
}

func localizedInstallSummary(spec registry.AgentSpec) string {
	if spec.Install == nil {
		return ""
	}
	return i18n.Lookup("t_registry_install_"+spec.ID+"_summary", spec.Install.Summary)
}

func localizedInstallMethodLabel(agentID string, mt registry.InstallMethod) string {
	return i18n.Lookup("t_registry_install_"+agentID+"_"+mt.ID+"_label", mt.Label)
}

func localizedInstallMethodNotes(agentID string, mt registry.InstallMethod) string {
	return i18n.Lookup("t_registry_install_"+agentID+"_"+mt.ID+"_notes", mt.Notes)
}

func localizedInstallReqLabel(agentID, methodID string, r registry.ToolRequirement) string {
	return i18n.Lookup("t_registry_install_"+agentID+"_"+methodID+"_req_"+r.ToolID+"_label", r.Label)
}

func localizedInstallReqReason(agentID, methodID string, r registry.ToolRequirement) string {
	return i18n.Lookup("t_registry_install_"+agentID+"_"+methodID+"_req_"+r.ToolID+"_reason", r.Reason)
}
