package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo/ui"
)

// 页签 3：多版本运行时与 SDK 统一管理（查看版本与路径、一键切换、在线拉取与下载安装、卸载、自定义扫描目录、全局包）
func (m *Module) renderEnvVersionsTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport, isScanning bool) {
	if rep == nil {
		ui.Column(c).Grow(1).Center().Padding(24).Gap(10).Children(func() {
			if isScanning {
				ui.Box(c).Width(480).MaxWidth(640).Children(func() {
					uikit.RenderBusyLoadingCard(c, p, "env-ver-scan", i18n.T("t_env_badge_scanning"), i18n.T("t_env_tools_scanning"), "", "", false, 0, "", nil)
				})
			} else if uikit.RenderPrimaryAction(c, p, "env-ver-scan-now", uikit.IconRefresh, i18n.T("t_env_btn_scan_now")) {
				m.ScanEnvAsync(curEnv, true)
			}
		})
		return
	}

	groups := rep.RuntimeGroups
	q := m.moduleQuery()
	filteredGroups := make([]envmgr.RuntimeGroup, 0, len(groups))
	for _, g := range groups {
		if q != "" {
			hay := strings.ToLower(g.ID + " " + g.Name + " " + g.Manager + " " + g.ActiveVersion + " " + g.ActivePath)
			matched := strings.Contains(hay, q)
			if !matched {
				for _, v := range g.Versions {
					if strings.Contains(strings.ToLower(v.Label+" "+v.Version+" "+v.RootDir+" "+v.Executable), q) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}
		filteredGroups = append(filteredGroups, g)
	}

	var activeGroup envmgr.RuntimeGroup
	foundGroup := false
	for _, g := range filteredGroups {
		if g.ID == m.ws.SelectedRuntimeID {
			activeGroup = g
			foundGroup = true
			break
		}
	}
	if !foundGroup && len(filteredGroups) > 0 {
		activeGroup = filteredGroups[0]
		m.ws.SelectedRuntimeID = activeGroup.ID
		foundGroup = true
	}

	ui.Row(c).Grow(1).MinHeight(0).Gap(10).AlignItems(ui.Stretch).Children(func() {
		// 左侧紧凑垂直菜单：已发现的多版本开发环境列表
		ui.Column(c).Width(196).Shrink(0).MinHeight(0).Radius(11).
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Clip().Children(func() {
			ui.Row(c).Padding(8, 10).AlignItems(ui.Center).Gap(6).Background(p.SurfaceSub).Children(func() {
				ui.Text(c, i18n.T("t_env_versions_list_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
				if isScanning {
					uikit.RenderLoadingDots(c, "rtlist-scan", p.Accent, 3)
				} else {
					ui.Textf(c, "%d", len(filteredGroups)).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
				}
			})
			if isScanning {
				uikit.RenderIndeterminateBar(c, p, "rtlist-bar", p.Accent, 1.5)
			} else {
				ui.Box(c).Height(1).FillWidth().Background(p.Divider)
			}
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Padding(5).Gap(3).Children(func() {
					if len(filteredGroups) == 0 {
						ui.Text(c, i18n.T("t_env_versions_empty_groups")).FontSize(p.FS(11.5)).TextColor(p.TextMuted).Padding(10)
					}
					for _, g := range filteredGroups {
						sel := foundGroup && g.ID == activeGroup.ID
						rkItem := envRemoteCacheKey(curEnv.ID, g.ID)
						itemLoading := m.ws.RemoteLoading[rkItem] || (m.ws.DownloadActive && m.ws.DownloadProgress.RuntimeID == g.ID)
						btn := ui.ButtonBase(c.Key("rtg-"+g.ID)).FillWidth().Padding(6, 8).Radius(8).
							AlignItems(ui.Center).Gap(6).Justify(ui.Start).Cursor(ui.CursorPointer).Label(g.Name)
						if sel {
							btn.Background(p.CardSelected).Border(1, p.BorderAccent)
						} else if btn.Hovered() {
							btn.Background(p.SurfaceSub)
						}
						btn.Children(func() {
							m.renderEnvToolIcon(c, p, g.ID, g.Name, "", "", g.ActivePath, 22)
							ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
									ui.Text(c, g.Name).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
									if g.ActiveVersion != "" || len(g.Versions) > 0 {
										ui.Box(c).Size(5.5, 5.5).Radius(99).Background(p.Success).Shrink(0)
									}
								})
								sub := i18n.T("t_env_versions_not_installed")
								if g.ActiveVersion != "" {
									sub = g.ActiveVersion
								} else if len(g.Versions) > 0 {
									sub = g.Versions[0].Version
								}
								if sm := shortRuntimeManagerLabel(g.Manager); sm != "" && (g.ActiveVersion != "" || len(g.Versions) > 0) {
									sub = sub + " · " + sm
								}
								ui.Text(c, sub).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
							})
							if itemLoading {
								uikit.RenderLoadingDots(c, "rtg-ld-"+g.ID, p.Accent, 3)
							} else {
								tagBg, tagFg := p.SurfaceSub, p.TextMuted
								if len(g.Versions) > 1 {
									tagBg, tagFg = p.AccentSoft, p.Accent
								} else if len(g.Versions) == 1 {
									tagBg, tagFg = p.SuccessSoft, p.Success
								}
								uikit.RenderTinyTag(c, p, tagBg, tagFg, i18n.Tf("t_env_versions_count_badge", i18n.Args{"count": len(g.Versions)}))
							}
						})
						if btn.Clicked() {
							m.ws.SelectedRuntimeID = g.ID
						}
					}
				})
			})
		})

		// 右侧主区域
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Gap(9).Children(func() {
			if !foundGroup {
				ui.Column(c).Grow(1).Center().Padding(40).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_env_versions_empty_groups")).FontSize(p.FS(13)).TextColor(p.TextMuted)
				})
				return
			}

			if activeGroup.SupportsRemote {
				m.EnsureRemoteVersionsAutoLoaded(curEnv, activeGroup)
			}
			globalMgrs := envmgr.RuntimeGlobalManagers(activeGroup.ID)
			if m.ws.VersionsSubTab == 1 && !activeGroup.SupportsRemote {
				m.ws.VersionsSubTab = 0
			}
			if m.ws.VersionsSubTab == 2 && curEnv.Kind != envscan.KindWindows {
				m.ws.VersionsSubTab = 0
			}
			if m.ws.VersionsSubTab == 3 && len(globalMgrs) == 0 {
				m.ws.VersionsSubTab = 0
			}

			rkActive := envRemoteCacheKey(curEnv.ID, activeGroup.ID)
			remCount := len(m.ws.RemoteVersions[rkActive])
			remLoading := m.ws.RemoteLoading[rkActive]
			activeGlobalMgr := m.activeGlobalPkgManager(activeGroup.ID)
			gpRepKey := globalPkgReportKey(curEnv.ID, activeGlobalMgr)
			gpCount := len(m.ws.GlobalPkgReports[gpRepKey].Packages)
			gpLoading := m.ws.GlobalPkgLoading[gpRepKey] || m.ws.GlobalPkgCheckingUpd[gpRepKey]

			// 1. 紧凑固定概览卡
			ui.Column(c).Selectable().Padding(10, 14).Gap(6).Radius(11).Shrink(0).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					m.renderEnvToolIcon(c, p, activeGroup.ID, activeGroup.Name, "", "", activeGroup.ActivePath, 26)
					ui.Text(c, activeGroup.Name).FontSize(p.FS(15)).FontWeight(p.FW(700)).TextColor(p.Text)
					if activeGroup.ActiveVersion != "" {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_env_versions_active_badge", i18n.Args{"ver": activeGroup.ActiveVersion}))
					} else {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_versions_not_installed"))
					}
					if activeGroup.Manager != "" {
						ui.Row(c).Padding(2, 8).Radius(99).Background(p.AccentSoft).Border(1, p.AccentBorder).AlignItems(ui.Center).Gap(4).Shrink(0).Children(func() {
							ui.Icon(c, uikit.IconShield).Size(11, 11).TextColor(p.Accent).Shrink(0)
							ui.Text(c, i18n.Tf("t_env_versions_managed_by", i18n.Args{"mgr": activeGroup.Manager})).
								FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
						})
					}
					ui.Spacer(c)
					if activeGroup.ID == "rust" && activeGroup.ManagerPath != "" {
						if uikit.RenderPillButton(c, p, "rt-rustup-upd", uikit.IconRefresh, "rustup update", false) {
							m.runInstallCommandInTerminal("rustup update", "rustup update", curEnv, false)
						}
					}
					if activeGroup.ID == "bun" && activeGroup.ActivePath != "" {
						if uikit.RenderPillButton(c, p, "rt-bun-upd", uikit.IconRefresh, "bun upgrade", false) {
							m.runInstallCommandInTerminal("bun upgrade", "bun upgrade", curEnv, false)
						}
					}
					if activeGroup.VerifyCmd != "" {
						if uikit.RenderPillButton(c, p, "rt-verify-"+activeGroup.ID, uikit.IconTerminal, i18n.T("t_env_versions_btn_verify"), false) {
							m.runInstallCommandInTerminal(activeGroup.Name+" · Verify", activeGroup.VerifyCmd, curEnv, false)
						}
					}
					if activeGroup.ActivePath != "" && curEnv.Kind == envscan.KindWindows {
						if uikit.RenderPillButton(c, p, "rt-openact-"+activeGroup.ID, uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
							m.openLocalPathInExplorer(activeGroup.ActivePath)
						}
					}
					if activeGroup.DocsURL != "" {
						if uikit.RenderIconButton(c, p, "rt-docs-"+activeGroup.ID, uikit.IconExternalLink, i18n.T("t_env_btn_open_site_tip"), false) {
							m.openExternalURL(activeGroup.Name, activeGroup.DocsURL)
						}
					}
				})

				ui.Column(c).Gap(3).Padding(6, 9).Radius(8).Background(p.SurfaceSub).Children(func() {
					if activeGroup.ActivePath != "" {
						m.renderEnvKVPathRow(c, p, "rt-actp-"+activeGroup.ID, i18n.T("t_env_versions_active_path"), activeGroup.ActivePath, curEnv.Kind == envscan.KindWindows)
					}
					if activeGroup.ManagerPath != "" {
						m.renderEnvKVPathRow(c, p, "rt-mgrp-"+activeGroup.ID, i18n.T("t_env_versions_manager_path"), activeGroup.ManagerPath, curEnv.Kind == envscan.KindWindows)
					}
					if activeGroup.HomeEnvKey != "" {
						hv := activeGroup.HomeEnvValue
						if hv == "" {
							hv = i18n.T("t_env_versions_env_unset")
						}
						m.renderEnvKVPathRow(c, p, "rt-homep-"+activeGroup.ID, activeGroup.HomeEnvKey, hv, curEnv.Kind == envscan.KindWindows && activeGroup.HomeEnvValue != "")
					}
				})

				// 伴生包管理器与关联工具链条
				if companionIDs := envmgr.RuntimeCompanionToolIDs(activeGroup.ID); len(companionIDs) > 0 && rep != nil {
					toolByID := make(map[string]envmgr.ToolInfo, len(rep.Tools))
					for _, t := range rep.Tools {
						toolByID[t.ID] = t
					}
					ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
						ui.Text(c, i18n.T("t_env_versions_companions_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
						for _, cid := range companionIDs {
							ti, ok := toolByID[cid]
							if !ok {
								continue
							}
							chipLbl := ti.Name
							if ti.Installed && ti.Version != "" {
								chipLbl = fmt.Sprintf("%s v%s", ti.Name, ti.Version)
							} else if !ti.Installed {
								chipLbl = fmt.Sprintf("%s (%s)", ti.Name, i18n.T("t_env_tool_status_missing"))
							}
							rtJump, gmJump := envmgr.ToolToRuntimeAndManager(ti.ID)
							btn := ui.ButtonBase(c.Key("rt-comp-"+activeGroup.ID+"-"+ti.ID)).Height(24).Padding(0, 8).Radius(99).
								AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(chipLbl).Shrink(0)
							if ti.Installed {
								if btn.Hovered() {
									btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
								} else {
									btn.Background(p.SurfaceSub).Border(1, p.Border)
								}
							} else {
								btn.Background(p.Canvas).Border(1, p.Border)
							}
							btn.Children(func() {
								dCol := p.TextMuted
								tCol := p.TextMuted
								if ti.Installed {
									dCol = p.Success
									tCol = p.Text
								}
								m.renderEnvToolIcon(c, p, ti.ID, ti.Name, ti.AgentID, "", ti.Path, 14)
								ui.Box(c).Size(5, 5).Radius(99).Background(dCol).Shrink(0)
								ui.Text(c, chipLbl).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(tCol).Direction(ui.LeftToRight).SingleLine()
							})
							if btn.Clicked() {
								if ti.Installed && gmJump != "" {
									m.OpenRuntimeGlobalPackages(rtJump, gmJump)
								} else if !ti.Installed {
									m.activeTab = 6
									m.ws.StoreCategory = "all"
									m.ws.StoreBundleID = ""
									if m.host != nil {
										m.host.SetQuery(ti.Command)
									}
								} else {
									m.activeTab = 1
									m.toolFilter = "all"
								}
							}
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "rt-goto-tools-"+activeGroup.ID, uikit.IconEnv, i18n.T("t_env_versions_btn_view_toolchain"), false) {
							m.activeTab = 1
							m.toolFilter = "all"
						}
					})
				}
			})

			// 2. 首屏固定功能切换条
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Shrink(0).Children(func() {
				instLbl := fmt.Sprintf("%s (%d)", i18n.T("t_env_versions_installed_title"), len(activeGroup.Versions))
				if uikit.RenderPillButton(c, p, "rt-sub-0", uikit.IconLayers, instLbl, m.ws.VersionsSubTab == 0) {
					m.ws.VersionsSubTab = 0
				}
				if activeGroup.SupportsRemote {
					dlLbl := i18n.T("t_env_versions_download_title")
					if remCount > 0 {
						dlLbl = fmt.Sprintf("%s (%d)", dlLbl, remCount)
					}
					if m.renderEnvSubTabWithLoading(c, p, "rt-sub-1", uikit.IconDownload, dlLbl, m.ws.VersionsSubTab == 1, remLoading) {
						m.ws.VersionsSubTab = 1
					}
				}
				if len(globalMgrs) > 0 {
					gpLbl := i18n.T("t_env_gpkg_sub_tab")
					if gpCount > 0 {
						gpLbl = fmt.Sprintf("%s (%d)", gpLbl, gpCount)
					}
					if m.renderEnvSubTabWithLoading(c, p, "rt-sub-3", uikit.IconGrid, gpLbl, m.ws.VersionsSubTab == 3, gpLoading) {
						m.ws.VersionsSubTab = 3
						m.EnsureGlobalPackagesLoaded(curEnv, activeGlobalMgr)
					}
				}
				if curEnv.Kind == envscan.KindWindows {
					scanLbl := i18n.T("t_env_versions_scan_dirs_title")
					if n := len(m.cfg().EnvScanDirs); n > 0 {
						scanLbl = fmt.Sprintf("%s (%d)", scanLbl, n)
					}
					if uikit.RenderPillButton(c, p, "rt-sub-2", uikit.IconFolderPlus, scanLbl, m.ws.VersionsSubTab == 2) {
						m.ws.VersionsSubTab = 2
					}
				}
			})

			// 3. 下方独立滚动内容区
			ui.Scroll(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				ui.Column(c).Selectable().Gap(10).Padding(0, 2, 16, 0).Children(func() {
					switch m.ws.VersionsSubTab {
					case 1:
						if activeGroup.SupportsRemote {
							m.renderRemoteDownloadCard(c, p, curEnv, activeGroup)
						}
					case 2:
						if curEnv.Kind == envscan.KindWindows {
							m.renderCustomScanDirsCard(c, p)
						}
					case 3:
						if len(globalMgrs) > 0 {
							m.renderRuntimeGlobalPackagesPanel(c, p, curEnv, activeGroup)
						}
					default:
						ui.Column(c).Padding(12, 15).Gap(8).Radius(11).
							Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
								ui.Icon(c, uikit.IconLayers).Size(15, 15).TextColor(p.Accent).Shrink(0)
								ui.Text(c, i18n.T("t_env_versions_installed_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
								ui.Text(c, i18n.Tf("t_env_versions_installed_count", i18n.Args{"count": len(activeGroup.Versions)})).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
							})

							if len(activeGroup.Versions) == 0 {
								ui.Text(c, i18n.T("t_env_versions_none_local")).FontSize(p.FS(12)).TextColor(p.TextMuted)
							} else {
								for idx, rv := range activeGroup.Versions {
									m.renderInstalledVersionRow(c, p, curEnv, activeGroup, rv, idx)
								}
							}
						})
					}
				})
			})
		})
	})
}

func (m *Module) renderEnvSubTabWithLoading(c *ui.Context, p uikit.Palette, key string, ico *ui.SVG, label string, active bool, loading bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(28).Padding(0, 10).Radius(p.ControlRadius).
		AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		if ico != nil {
			ui.Icon(c, ico).Size(13, 13).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(p.FS(12)).FontWeight(p.FW(500)).TextColor(fg).SingleLine()
		if loading {
			uikit.RenderLoadingDots(c, key+"-ld", p.Accent, 3)
		}
	})
	return btn.Clicked()
}

func shortRuntimeManagerLabel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	switch {
	case strings.Contains(low, "nvm"):
		return "nvm"
	case strings.Contains(low, "fnm"):
		return "fnm"
	case strings.Contains(low, "volta"):
		return "volta"
	case strings.Contains(low, "rustup"):
		return "rustup"
	case strings.Contains(low, "pyenv"):
		return "pyenv"
	case strings.Contains(low, "uv"):
		return "uv"
	case strings.Contains(low, "java_home"):
		return "JAVA_HOME"
	case strings.Contains(low, "goroot"):
		return "GOROOT"
	case strings.Contains(low, "android_home"):
		return "ANDROID_HOME"
	case strings.Contains(low, "bun"):
		return "bun"
	case strings.Contains(low, "dotnet"):
		return "dotnet"
	case strings.Contains(low, "swift"):
		return "Swift"
	default:
		if idx := strings.IndexAny(s, " +"); idx > 0 {
			return s[:idx]
		}
		return s
	}
}

func runtimeManagerForID(rep *envmgr.EnvReport, runtimeID string) string {
	if rep == nil || runtimeID == "" {
		return ""
	}
	for _, g := range rep.RuntimeGroups {
		if g.ID == runtimeID {
			return g.Manager
		}
	}
	return ""
}

func (m *Module) renderEnvKVPathRow(c *ui.Context, p uikit.Palette, key, label, value string, canOpen bool) {
	ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Text(c, label).Width(m.kvLabelWidth(108, 126)).Shrink(0).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
		ui.Text(c, value).Grow(1).MinWidth(0).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
		if canOpen {
			if uikit.RenderIconButton(c, p, key+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
				m.openLocalPathInExplorer(value)
			}
		}
		uikit.RenderCopyIconButton(c, p, key+"-cp", label, value, m.copyToClipboard)
	})
}

func (m *Module) renderInstalledVersionRow(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, group envmgr.RuntimeGroup, rv envmgr.RuntimeVersion, idx int) {
	rowKey := fmt.Sprintf("rtv-%s-%d", group.ID, idx)
	bg := p.SurfaceSub
	borderCol := p.Border
	if rv.Active {
		bg = p.SuccessSoft.Alpha(0.45)
		borderCol = p.Success.Alpha(0.38)
	}

	ui.Row(c.Key(rowKey)).FillWidth().Padding(8, 11).Gap(10).Radius(9).
		Background(bg).Border(1, borderCol).AlignItems(ui.Center).Children(func() {
		dotCol := p.TextMuted
		if rv.Active {
			dotCol = p.Success
		} else if rv.InPath {
			dotCol = p.Accent
		}
		ui.Box(c).Size(7.5, 7.5).Radius(99).Background(dotCol).Shrink(0)

		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, rv.Label).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Direction(ui.LeftToRight)
				if rv.Active {
					uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_versions_badge_current"))
				}
				if rv.Source != "" {
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, rv.Source)
				}
				if rv.NeedsAdmin && !rv.Active {
					uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_env_versions_badge_uac"))
				}
			})
			pathStr := firstNonEmpty(rv.Executable, rv.RootDir)
			ui.Text(c, pathStr).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
			if rv.RootDir != "" && !strings.EqualFold(rv.RootDir, pathStr) && !strings.EqualFold(rv.RootDir, filepath.Dir(pathStr)) {
				ui.Text(c, i18n.Tf("t_env_versions_root_dir_line", i18n.Args{"dir": rv.RootDir})).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			}
			if !rv.Active && rv.CanSwitch && rv.SwitchHint != "" {
				ui.Text(c, "$ "+rv.SwitchHint).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Accent.Alpha(0.85)).Direction(ui.LeftToRight).SingleLine()
			}
		})

		ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
			if !rv.Active && rv.CanSwitch {
				if uikit.RenderPrimaryAction(c, p, rowKey+"-use", uikit.IconSwitch, i18n.T("t_env_versions_btn_switch")) {
					m.RequestSwitchRuntimeVersion(group, rv)
				}
			}
			if curEnv.Kind == envscan.KindWindows && rv.RootDir != "" {
				if uikit.RenderIconButton(c, p, rowKey+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
					m.openLocalPathInExplorer(rv.RootDir)
				}
			}
			uikit.RenderCopyIconButton(c, p, rowKey+"-cp", rv.Label, firstNonEmpty(rv.Executable, rv.RootDir), m.copyToClipboard)
			if rv.CanUninstall && !rv.Active {
				if uikit.RenderIconButton(c, p, rowKey+"-del", uikit.IconTrash, i18n.T("t_env_versions_btn_uninstall"), false) {
					m.RequestUninstallRuntimeVersion(group, rv)
				}
			}
		})
	})
}

func (m *Module) renderRemoteDownloadCard(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, group envmgr.RuntimeGroup) {
	m.EnsureRemoteVersionsAutoLoaded(curEnv, group)
	rkCache := envRemoteCacheKey(curEnv.ID, group.ID)
	remotes := m.ws.RemoteVersions[rkCache]
	loading := m.ws.RemoteLoading[rkCache]
	fetchProg, hasFetchProg := m.ws.RemoteProgress[rkCache]

	ui.Column(c).Padding(12, 15).Gap(9).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconDownload).Size(15, 15).TextColor(p.Cyan).Shrink(0)
			ui.Text(c, i18n.T("t_env_versions_download_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
			if uikit.RenderToggleChip(c, p, "rmf-all", i18n.T("t_env_versions_filter_all"), m.ws.RemoteFilter == "all") {
				m.ws.RemoteFilter = "all"
			}
			if uikit.RenderToggleChip(c, p, "rmf-lts", i18n.T("t_env_versions_filter_lts"), m.ws.RemoteFilter == "lts") {
				m.ws.RemoteFilter = "lts"
			}
			fetchLbl := i18n.T("t_env_versions_btn_fetch_remote")
			if loading {
				fetchLbl = i18n.T("t_env_versions_fetching_remote")
			}
			if m.renderEnvSubTabWithLoading(c, p, "rt-fetch-"+group.ID, uikit.IconRefresh, fetchLbl, loading, loading) {
				m.FetchRemoteVersionsAsync(group)
			}
		})

		if loading {
			secStr := fmt.Sprintf("%.1f", float64(fetchProg.ElapsedMs)/1000.0)
			metrics := i18n.Tf("t_env_versions_fetch_running", i18n.Args{
				"sec":   secStr,
				"bytes": envmgr.FormatByteSize(fetchProg.BytesRead),
				"speed": envmgr.FormatSpeed(fetchProg.SpeedBps),
			})
			cmdLine := firstNonEmpty(fetchProg.Command, defaultRemoteFetchHint(curEnv, group))
			det := fetchProg.TotalBytes > 0 && fetchProg.BytesRead > 0
			pct := float32(0)
			if det {
				pct = float32(float64(fetchProg.BytesRead) * 100.0 / float64(fetchProg.TotalBytes))
			}
			uikit.RenderBusyLoadingCard(
				c, p, "rt-fetch-live-"+group.ID,
				i18n.T("t_env_versions_fetching_remote"),
				"",
				"$ "+cmdLine,
				metrics,
				det, pct,
				i18n.T("t_env_versions_btn_cancel_fetch"),
				func() { m.CancelRemoteFetch(curEnv, group.ID) },
			)
		} else if hasFetchProg && fetchProg.Command != "" {
			secStr := fmt.Sprintf("%.1f", float64(fetchProg.ElapsedMs)/1000.0)
			ui.Column(c).FillWidth().Padding(7, 10).Gap(3).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, uikit.IconTerminal).Size(12, 12).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_env_versions_fetch_cmd_label")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, fetchProg.Command).Grow(1).MinWidth(0).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
					uikit.RenderCopyIconButton(c, p, "rt-fcmd-"+group.ID, i18n.T("t_env_versions_fetch_cmd_label"), fetchProg.Command, m.copyToClipboard)
				})
				ui.Text(c, i18n.Tf("t_env_versions_fetch_done", i18n.Args{
					"count": len(remotes),
					"bytes": envmgr.FormatByteSize(fetchProg.BytesRead),
					"speed": envmgr.FormatSpeed(fetchProg.SpeedBps),
					"sec":   secStr,
				})).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight)
			})
		}

		// 自定义版本号快捷输入安装行
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			box := ui.Row(c).Grow(1).MinWidth(0).Height(30).Padding(0, 9).Radius(7).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
			box.Children(func() {
				ui.TextInputBase(c.Key("rt-custver-"+group.ID), &m.ws.CustomInstallVer).
					Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
					Placeholder(i18n.T("t_env_versions_custom_ver_placeholder")).Label(i18n.T("t_env_versions_custom_ver_aria"))
			})
			if uikit.RenderPillButton(c, p, "rt-custinst-"+group.ID, uikit.IconDownload, i18n.T("t_env_versions_btn_install_custom"), true) {
				m.InstallCustomVersionByInput(group, m.ws.CustomInstallVer, curEnv)
			}
		})

		// 内置直下实时进度条
		if m.ws.DownloadActive && m.ws.DownloadProgress.RuntimeID == group.ID {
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
			uikit.RenderBusyLoadingCard(c, p, "rt-dl-"+group.ID, group.Name+" "+pr.Version, "", cmdLine, metrics, pr.Total > 0, float32(pr.Percent), i18n.T("t_env_versions_btn_cancel_dl"), m.CancelRuntimeDownload)
		}

		if len(remotes) == 0 {
			ui.Text(c, i18n.T("t_env_versions_remote_hint")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			return
		}

		for idx, rv := range remotes {
			if m.ws.RemoteFilter == "lts" && rv.Channel != "lts" && rv.Channel != "stable" {
				continue
			}
			rk := fmt.Sprintf("rmv-%s-%d", group.ID, idx)
			ui.Row(c.Key(rk)).FillWidth().Padding(7, 10).Gap(10).Radius(8).
				Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
						ui.Text(c, rv.Label).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Direction(ui.LeftToRight)
						chBg, chFg := p.SurfaceSub, p.TextMuted
						if rv.Channel == "lts" {
							chBg, chFg = p.SuccessSoft, p.Success
						} else if rv.Channel == "stable" {
							chBg, chFg = p.AccentSoft, p.Accent
						} else if rv.Channel == "nightly" {
							chBg, chFg = p.WarningSoft, p.Warning
						}
						uikit.RenderTinyTag(c, p, chBg, chFg, strings.ToUpper(rv.Channel))
						uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, rv.InstallMethod)
						if rv.Installed {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_tag_installed"))
						}
						if rv.ReleaseDate != "" {
							ui.Text(c, rv.ReleaseDate).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted)
						}
					})
					sub := firstNonEmpty(rv.InstallCmd, rv.DownloadURL, rv.Notes)
					if sub != "" {
						ui.Text(c, sub).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
					}
				})

				ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
					if rv.InstallCmd != "" {
						uikit.RenderCopyIconButton(c, p, rk+"-cp", rv.Label, rv.InstallCmd, m.copyToClipboard)
					}
					if !rv.Installed {
						btnLbl := i18n.T("t_env_versions_btn_install")
						if rv.InstallMethod == "direct_zip" {
							btnLbl = i18n.T("t_env_versions_btn_direct_dl")
						}
						if uikit.RenderPrimaryAction(c, p, rk+"-inst", uikit.IconDownload, btnLbl) {
							m.InstallRemoteVersion(group, rv, false, curEnv)
						}
					}
				})
			})
		}
	})
}

func (m *Module) renderCustomScanDirsCard(c *ui.Context, p uikit.Palette) {
	scanDirs := m.cfg().EnvScanDirs
	ui.Column(c).Padding(11, 14).Gap(8).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
			ui.Icon(c, uikit.IconFolderPlus).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_env_versions_scan_dirs_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
		})
		ui.Text(c, i18n.T("t_env_versions_scan_dirs_desc")).FontSize(p.FS(11)).TextColor(p.TextSecondary)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			box := ui.Row(c).Grow(1).MinWidth(0).Height(30).Padding(0, 9).Radius(7).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
			box.Children(func() {
				ui.TextInputBase(c.Key("env-scandir-input"), &m.ws.ScanDirDraft).
					Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
					Placeholder(i18n.T("t_env_versions_scan_dirs_placeholder")).Label(i18n.T("t_env_versions_scan_dirs_aria"))
			})
			if uikit.RenderPillButton(c, p, "env-scandir-add", uikit.IconPlus, i18n.T("t_env_versions_btn_add_dir"), true) {
				m.AddCustomEnvScanDir(m.ws.ScanDirDraft)
			}
		})
		if len(scanDirs) > 0 {
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for idx, dir := range scanDirs {
					d := dir
					ui.Row(c.Key(fmt.Sprintf("scdir-%d", idx))).Padding(4, 8).Gap(6).Radius(99).
						Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
						ui.Text(c, d).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
						if uikit.RenderIconButton(c, p, fmt.Sprintf("scdir-rm-%d", idx), uikit.IconClose, i18n.T("t_env_btn_remove"), false) {
							m.RemoveCustomEnvScanDir(d)
						}
					})
				}
			})
		}
	})
}
