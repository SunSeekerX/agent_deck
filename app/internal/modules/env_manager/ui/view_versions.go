package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type envVersionsKey struct {
	rev        uint64
	headerRev  uint64
	selectedID string
	subTab     int
	query      string
	scanning   bool
	remFilter  string
	remCount   int
	remLoading bool
	dlActive   bool
	dlPct      int
	gpMgr      string
	gpFilter   string
	gpCount    int
	gpLoading  bool
	gpSelHash  uint64
	gpExp      string
	scanDirCnt int
	locale     string
}

type envVersionsRightSlotKey struct {
	subTab    int
	runtimeID string
	mgrID     string
	locale    string
}

// 页签 3：多版本运行时与 SDK 统一管理（查看版本与路径、一键切换、在线拉取与下载安装、卸载、自定义扫描目录、全局包）
func (m *Module) renderEnvVersionsTab(p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport, _ bool) {
	if rep == nil {
		ui.DynamicOn(func() struct {
			scanning bool
			locale   string
		} {
			m.headerRev.Track()
			m.bodyRev.Track()
			return struct {
				scanning bool
				locale   string
			}{scanning: m.scanning[curEnv.ID], locale: i18n.Active()}
		}, func(sk struct {
			scanning bool
			locale   string
		}) {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(10)).Children(func() {
				if sk.scanning {
					ui.Box().Style(style.Width(480), style.MaxWidth(640)).Children(func() {
						uikit.RenderBusyLoadingCard(p, "env-ver-scan", i18n.T("t_env_badge_scanning"), i18n.T("t_env_tools_scanning"), "", "", false, 0, "", nil)
					})
				} else {
					uikit.RenderPrimaryAction(p, "env-ver-scan-now", uikit.IconRefresh, i18n.T("t_env_btn_scan_now"), func() {
						m.ScanEnvAsync(curEnv, true)
					})
				}
			})
		})
		return
	}

	resolveGroups := func(q string) (*envmgr.EnvReport, []envmgr.RuntimeGroup, envmgr.RuntimeGroup, bool) {
		curRep, _ := m.currentEnvReport()
		if curRep == nil {
			return nil, nil, envmgr.RuntimeGroup{}, false
		}
		groups := curRep.RuntimeGroups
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
		return curRep, filteredGroups, activeGroup, foundGroup
	}

	verKey := func() envVersionsKey {
		m.bodyRev.Track()
		m.headerRev.Track()
		uikit.TrackQuery()
		q := m.moduleQuery()
		_, _, activeGroup, foundGroup := resolveGroups(q)
		selID := m.ws.SelectedRuntimeID
		if foundGroup {
			selID = activeGroup.ID
		}
		rkActive := envRemoteCacheKey(curEnv.ID, selID)
		activeGlobalMgr := m.activeGlobalPkgManager(selID)
		gpRepKey := globalPkgReportKey(curEnv.ID, activeGlobalMgr)
		return envVersionsKey{
			rev:        m.bodyRev.Peek(),
			headerRev:  m.headerRev.Peek(),
			selectedID: selID,
			subTab:     m.ws.VersionsSubTab,
			query:      q,
			scanning:   m.scanning[curEnv.ID],
			remFilter:  m.ws.RemoteFilter,
			remCount:   len(m.ws.RemoteVersions[rkActive]),
			remLoading: m.ws.RemoteLoading[rkActive],
			dlActive:   m.ws.DownloadActive,
			dlPct:      int(m.ws.DownloadProgress.Percent),
			gpMgr:      activeGlobalMgr,
			gpFilter:   m.ws.GlobalPkgFilter,
			gpCount:    len(m.ws.GlobalPkgReports[gpRepKey].Packages),
			gpLoading:  m.ws.GlobalPkgLoading[gpRepKey] || m.ws.GlobalPkgCheckingUpd[gpRepKey],
			gpSelHash:  envHashBoolMap(m.ws.GlobalPkgSelected),
			gpExp:      m.ws.GlobalPkgVerExpanded,
			scanDirCnt: len(m.cfg().EnvScanDirs),
			locale:     i18n.Active(),
		}
	}

	ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Gap(10), style.Align(style.Stretch)).Children(func() {
		// 左侧紧凑垂直菜单：ScrollView 永久挂载在 DynamicOn 外部
		ui.Column().Style(style.Width(196), style.NoShrink(true), style.MinHeight(0), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), style.Overflow(style.Clip)).Children(func() {
			ui.DynamicOn(verKey, func(vk envVersionsKey) {
				_, filteredGroups, _, _ := resolveGroups(vk.query)
				ui.Row().Style(style.Padding(8, 10), style.Align(style.Center), style.Gap(6), style.Background(p.SurfaceSub)).Children(func() {
					ui.Text(i18n.T("t_env_versions_list_title")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
					if vk.scanning {
						uikit.RenderLoadingDots("rtlist-scan", p.Accent, 3)
					} else {
						ui.Textf("%d", len(filteredGroups)).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
					}
				})
				if vk.scanning {
					uikit.RenderIndeterminateBar(p, "rtlist-bar", p.Accent, 1.5)
				} else {
					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
				}
			})
			ui.ScrollView().Key("env-ver-left-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Padding(5), style.Gap(3)).Children(func() {
					ui.DynamicOn(verKey, func(vk envVersionsKey) {
						_, filteredGroups, activeGroup, foundGroup := resolveGroups(vk.query)
						if len(filteredGroups) == 0 {
							ui.Text(i18n.T("t_env_versions_empty_groups")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted), style.Padding(10))
						}
						for _, g := range filteredGroups {
							grp := g
							sel := foundGroup && grp.ID == activeGroup.ID
							rkItem := envRemoteCacheKey(curEnv.ID, grp.ID)
							itemLoading := m.ws.RemoteLoading[rkItem] || (m.ws.DownloadActive && m.ws.DownloadProgress.RuntimeID == grp.ID)
							var stateStyle style.Attr
							if sel {
								stateStyle = style.Of(style.Background(p.CardSelected), style.BorderWidth(1), style.BorderColor(p.BorderAccent))
							} else {
								stateStyle = style.Of(style.BorderWidth(1), style.BorderColor(style.Transparent), style.Hover(style.Background(p.SurfaceSub)))
							}
							btn := ui.ButtonBase().Key("rtg-"+grp.ID).Style(
								style.Width(style.Fill), style.Padding(6, 8), style.Radius(8), style.Align(style.Center), style.Gap(6), style.Justify(style.Start), style.Cursor(style.CursorPointer),
								stateStyle,
							).Label(grp.Name)
							btn.Children(func() {
								m.renderEnvToolIcon(p, grp.ID, grp.Name, "", "", grp.ActivePath, 22)
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
										ui.Text(grp.Name).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
										if grp.ActiveVersion != "" || len(grp.Versions) > 0 {
											ui.Box().Style(uikit.SizeAttr(5.5, 5.5), style.Radius(99), style.Background(p.Success), style.NoShrink(true))
										}
									})
									sub := i18n.T("t_env_versions_not_installed")
									if grp.ActiveVersion != "" {
										sub = grp.ActiveVersion
									} else if len(grp.Versions) > 0 {
										sub = grp.Versions[0].Version
									}
									if sm := shortRuntimeManagerLabel(grp.Manager); sm != "" && (grp.ActiveVersion != "" || len(grp.Versions) > 0) {
										sub = sub + " · " + sm
									}
									ui.Text(sub).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
								})
								if itemLoading {
									uikit.RenderLoadingDots("rtg-ld-"+grp.ID, p.Accent, 3)
								} else {
									tagBg, tagFg := p.SurfaceSub, p.TextMuted
									if len(grp.Versions) > 1 {
										tagBg, tagFg = p.AccentSoft, p.Accent
									} else if len(grp.Versions) == 1 {
										tagBg, tagFg = p.SuccessSoft, p.Success
									}
									uikit.RenderTinyTag(p, tagBg, tagFg, i18n.Tf("t_env_versions_count_badge", i18n.Args{"count": len(grp.Versions)}))
								}
							})
							btn.OnClick(m.bodyRev.Action(func() {
								m.ws.SelectedRuntimeID = grp.ID
							}))
						}
					})
				})
			})
		})

		// 右侧主区域（概览卡 + 子页签栏 + 独立永久挂载 ScrollView）
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Gap(9)).Children(func() {
			ui.DynamicOn(verKey, func(vk envVersionsKey) {
				curRep, _, activeGroup, foundGroup := resolveGroups(vk.query)
				if !foundGroup {
					ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(40), style.Gap(8)).Children(func() {
						ui.Text(i18n.T("t_env_versions_empty_groups")).Style(style.FontSize(p.FS(13)), style.TextColor(p.TextMuted))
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
				ui.Column().Selectable().Style(style.Padding(10, 14), style.Gap(6), style.Radius(11), style.NoShrink(true), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
						m.renderEnvToolIcon(p, activeGroup.ID, activeGroup.Name, "", "", activeGroup.ActivePath, 26)
						ui.Text(activeGroup.Name).Style(style.FontSize(p.FS(15)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
						if activeGroup.ActiveVersion != "" {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_env_versions_active_badge", i18n.Args{"ver": activeGroup.ActiveVersion}))
						} else {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_versions_not_installed"))
						}
						if activeGroup.Manager != "" {
							ui.Row().Style(style.Padding(2, 8), style.Radius(99), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
								ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(11, 11), style.TextColor(p.Accent), style.NoShrink(true))
								ui.Text(i18n.Tf("t_env_versions_managed_by", i18n.Args{"mgr": activeGroup.Manager})).
									Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
							})
						}
						ui.Spacer()
						if activeGroup.ID == "rust" && activeGroup.ManagerPath != "" {
							uikit.RenderPillButton(p, "rt-rustup-upd", uikit.IconRefresh, "rustup update", false, func() {
								m.runInstallCommandInTerminal("rustup update", "rustup update", curEnv, false)
							})
						}
						if activeGroup.ID == "bun" && activeGroup.ActivePath != "" {
							uikit.RenderPillButton(p, "rt-bun-upd", uikit.IconRefresh, "bun upgrade", false, func() {
								m.runInstallCommandInTerminal("bun upgrade", "bun upgrade", curEnv, false)
							})
						}
						if activeGroup.VerifyCmd != "" {
							uikit.RenderPillButton(p, "rt-verify-"+activeGroup.ID, uikit.IconTerminal, i18n.T("t_env_versions_btn_verify"), false, func() {
								m.runInstallCommandInTerminal(activeGroup.Name+" · Verify", activeGroup.VerifyCmd, curEnv, false)
							})
						}
						if activeGroup.ActivePath != "" && curEnv.Kind == envscan.KindWindows {
							uikit.RenderPillButton(p, "rt-openact-"+activeGroup.ID, uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
								m.openLocalPathInExplorer(activeGroup.ActivePath)
							})
						}
						if activeGroup.DocsURL != "" {
							uikit.RenderIconButton(p, "rt-docs-"+activeGroup.ID, uikit.IconExternalLink, i18n.T("t_env_btn_open_site_tip"), false, func() {
								m.openExternalURL(activeGroup.Name, activeGroup.DocsURL)
							})
						}
					})

					ui.Column().Style(style.Gap(3), style.Padding(6, 9), style.Radius(8), style.Background(p.SurfaceSub)).Children(func() {
						if activeGroup.ActivePath != "" {
							m.renderEnvKVPathRow(p, "rt-actp-"+activeGroup.ID, i18n.T("t_env_versions_active_path"), activeGroup.ActivePath, curEnv.Kind == envscan.KindWindows)
						}
						if activeGroup.ManagerPath != "" {
							m.renderEnvKVPathRow(p, "rt-mgrp-"+activeGroup.ID, i18n.T("t_env_versions_manager_path"), activeGroup.ManagerPath, curEnv.Kind == envscan.KindWindows)
						}
						if activeGroup.HomeEnvKey != "" {
							hv := activeGroup.HomeEnvValue
							if hv == "" {
								hv = i18n.T("t_env_versions_env_unset")
							}
							m.renderEnvKVPathRow(p, "rt-homep-"+activeGroup.ID, activeGroup.HomeEnvKey, hv, curEnv.Kind == envscan.KindWindows && activeGroup.HomeEnvValue != "")
						}
					})

					// 伴生包管理器与关联工具链条
					if companionIDs := envmgr.RuntimeCompanionToolIDs(activeGroup.ID); len(companionIDs) > 0 && curRep != nil {
						toolByID := make(map[string]envmgr.ToolInfo, len(curRep.Tools))
						for _, t := range curRep.Tools {
							toolByID[t.ID] = t
						}
						ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
							ui.Text(i18n.T("t_env_versions_companions_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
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
								bg, borderCol := p.Canvas, p.Border
								var hoverAttr style.Attr
								if ti.Installed {
									bg = p.SurfaceSub
									hoverAttr = style.Hover(style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
								}
								btn := ui.ButtonBase().Key("rt-comp-"+activeGroup.ID+"-"+ti.ID).Style(
									style.Height(24), style.Padding(0, 8), style.Radius(99), style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer), style.NoShrink(true),
									style.Background(bg), style.BorderWidth(1), style.BorderColor(borderCol), hoverAttr,
								).Label(chipLbl)
								btn.Children(func() {
									dCol := p.TextMuted
									tCol := p.TextMuted
									if ti.Installed {
										dCol = p.Success
										tCol = p.Text
									}
									m.renderEnvToolIcon(p, ti.ID, ti.Name, ti.AgentID, "", ti.Path, 14)
									ui.Box().Style(uikit.SizeAttr(5, 5), style.Radius(99), style.Background(dCol), style.NoShrink(true))
									ui.Text(chipLbl).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(tCol), style.SingleLine(true)).Direction(ui.LeftToRight)
								})
								btn.OnClick(uikit.BatchAction(func() {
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
								}, &m.tabRev, &m.bodyRev))
							}
							ui.Spacer()
							uikit.RenderPillButton(p, "rt-goto-tools-"+activeGroup.ID, uikit.IconEnv, i18n.T("t_env_versions_btn_view_toolchain"), false, func() {
								m.activeTab = 1
								m.toolFilter = "all"
								m.tabRev.Bump()
								m.bodyRev.Bump()
							})
						})
					}
				})

				// 2. 首屏固定功能切换条
				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true), style.NoShrink(true)).Children(func() {
					instLbl := fmt.Sprintf("%s (%d)", i18n.T("t_env_versions_installed_title"), len(activeGroup.Versions))
					uikit.RenderPillButton(p, "rt-sub-0", uikit.IconLayers, instLbl, m.ws.VersionsSubTab == 0, func() {
						m.ws.VersionsSubTab = 0
						m.bodyRev.Bump()
					})
					if activeGroup.SupportsRemote {
						dlLbl := i18n.T("t_env_versions_download_title")
						if remCount > 0 {
							dlLbl = fmt.Sprintf("%s (%d)", dlLbl, remCount)
						}
						m.renderEnvSubTabWithLoading(p, "rt-sub-1", uikit.IconDownload, dlLbl, m.ws.VersionsSubTab == 1, remLoading, func() {
							m.ws.VersionsSubTab = 1
							m.bodyRev.Bump()
						})
					}
					if len(globalMgrs) > 0 {
						gpLbl := i18n.T("t_env_gpkg_sub_tab")
						if gpCount > 0 {
							gpLbl = fmt.Sprintf("%s (%d)", gpLbl, gpCount)
						}
						m.renderEnvSubTabWithLoading(p, "rt-sub-3", uikit.IconGrid, gpLbl, m.ws.VersionsSubTab == 3, gpLoading, func() {
							m.ws.VersionsSubTab = 3
							m.EnsureGlobalPackagesLoaded(curEnv, activeGlobalMgr)
							m.bodyRev.Bump()
						})
					}
					if curEnv.Kind == envscan.KindWindows {
						scanLbl := i18n.T("t_env_versions_scan_dirs_title")
						if n := len(m.cfg().EnvScanDirs); n > 0 {
							scanLbl = fmt.Sprintf("%s (%d)", scanLbl, n)
						}
						uikit.RenderPillButton(p, "rt-sub-2", uikit.IconFolderPlus, scanLbl, m.ws.VersionsSubTab == 2, func() {
							m.ws.VersionsSubTab = 2
							m.bodyRev.Bump()
						})
					}
				})
			})

			// 3. 下方独立滚动内容区（ScrollView 永久挂载在 DynamicOn 外部）
			ui.ScrollView().Key("env-ver-right-scroll").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
				ui.Column().Selectable().Style(style.Gap(10), style.Padding(0, 2, 16, 0)).Children(func() {
					ui.DynamicOn(func() envVersionsRightSlotKey {
						m.bodyRev.Track()
						m.headerRev.Track()
						uikit.TrackQuery()
						_, _, activeGroup, foundGroup := resolveGroups(m.moduleQuery())
						if !foundGroup {
							return envVersionsRightSlotKey{subTab: -1, locale: i18n.Active()}
						}
						sub := m.ws.VersionsSubTab
						globalMgrs := envmgr.RuntimeGlobalManagers(activeGroup.ID)
						if sub == 1 && !activeGroup.SupportsRemote {
							sub = 0
						}
						if sub == 2 && curEnv.Kind != envscan.KindWindows {
							sub = 0
						}
						if sub == 3 && len(globalMgrs) == 0 {
							sub = 0
						}
						mgrID := ""
						if sub == 3 {
							mgrID = m.activeGlobalPkgManager(activeGroup.ID)
						}
						return envVersionsRightSlotKey{
							subTab:    sub,
							runtimeID: activeGroup.ID,
							mgrID:     mgrID,
							locale:    i18n.Active(),
						}
					}, func(rk envVersionsRightSlotKey) {
						if rk.subTab < 0 {
							return
						}
						_, _, activeGroup, foundGroup := resolveGroups(m.moduleQuery())
						if !foundGroup {
							return
						}
						switch rk.subTab {
						case 1:
							m.renderRemoteDownloadCard(p, curEnv, activeGroup, verKey)
						case 2:
							m.renderCustomScanDirsCard(p, verKey)
						case 3:
							m.renderRuntimeGlobalPackagesPanel(p, curEnv, activeGroup, verKey)
						default:
							ui.DynamicOn(verKey, func(vk envVersionsKey) {
								_, _, curGroup, ok := resolveGroups(vk.query)
								if !ok {
									return
								}
								ui.Column().Style(style.Padding(12, 15), style.Gap(8), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
										ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent), style.NoShrink(true))
										ui.Text(i18n.T("t_env_versions_installed_title")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
										ui.Text(i18n.Tf("t_env_versions_installed_count", i18n.Args{"count": len(curGroup.Versions)})).Style(style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
									})
									if len(curGroup.Versions) == 0 {
										ui.Text(i18n.T("t_env_versions_none_local")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
									} else {
										for idx, rv := range curGroup.Versions {
											m.renderInstalledVersionRow(p, curEnv, curGroup, rv, idx)
										}
									}
								})
							})
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderEnvSubTabWithLoading(p uikit.Palette, key string, ico *ui.SVG, label string, active bool, loading bool, onClick func()) {
	bg, borderCol := p.Card, p.Border
	fg := p.TextSecondary
	var hoverAttr style.Attr
	if active {
		bg, borderCol = p.AccentSoft, p.AccentBorder
		fg = p.Accent
	} else {
		hoverAttr = style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong))
	}
	btn := ui.ButtonBase().Key(key).Style(
		style.Height(28), style.Padding(0, 10), style.Radius(p.ControlRadius), style.Align(style.Center), style.Gap(6), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Background(bg), style.BorderWidth(1), style.BorderColor(borderCol), hoverAttr,
	).Label(label)
	btn.Children(func() {

		if ico != nil {

			ui.Icon(ico).Style(uikit.SizeAttr(13, 13), style.TextColor(fg), style.NoShrink(true))
		}

		ui.Text(label).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(fg), style.SingleLine(true))
		if loading {
			uikit.RenderLoadingDots(key+"-ld", p.Accent, 3)
		}
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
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

func (m *Module) renderEnvKVPathRow(p uikit.Palette, key, label, value string, canOpen bool) {
	ui.Row().Key(key).Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {

		ui.Text(label).Style(style.Width(m.kvLabelWidth(108, 126)), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))

		ui.Text(value).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
		if canOpen {
			uikit.RenderIconButton(p, key+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
				m.openLocalPathInExplorer(value)
			})

		}
		uikit.RenderCopyIconButton(p, key+"-cp", label, value, m.copyToClipboard)
	})
}

func (m *Module) renderInstalledVersionRow(p uikit.Palette, curEnv envscan.Environment, group envmgr.RuntimeGroup, rv envmgr.RuntimeVersion, idx int) {
	rowKey := fmt.Sprintf("rtv-%s-%d", group.ID, idx)
	bg := p.SurfaceSub
	borderCol := p.Border
	if rv.Active {
		bg = p.SuccessSoft.Alpha(0.45)
		borderCol = p.Success.Alpha(0.38)
	}

	ui.Row().Key(rowKey).Style(style.Width(style.Fill), style.Padding(8, 11), style.Gap(10), style.Radius(9), style.Background(bg), style.BorderWidth(1), style.BorderColor(borderCol), style.Align(style.Center)).Children(func() {
		dotCol := p.TextMuted
		if rv.Active {
			dotCol = p.Success
		} else if rv.InPath {
			dotCol = p.Accent
		}

		ui.Box().Style(uikit.SizeAttr(7.5, 7.5), style.Radius(99), style.Background(dotCol), style.NoShrink(true))

		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

				ui.Text(rv.Label).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text)).Direction(ui.LeftToRight)
				if rv.Active {
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_env_versions_badge_current"))
				}
				if rv.Source != "" {
					uikit.RenderTinyTag(p, p.Card, p.TextSecondary, rv.Source)
				}
				if rv.NeedsAdmin && !rv.Active {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_env_versions_badge_uac"))
				}
			})
			pathStr := firstNonEmpty(rv.Executable, rv.RootDir)

			ui.Text(pathStr).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)

			if rv.RootDir != "" && !strings.EqualFold(rv.RootDir, pathStr) && !strings.EqualFold(rv.RootDir, filepath.Dir(pathStr)) {

				ui.Text(i18n.Tf("t_env_versions_root_dir_line", i18n.Args{"dir": rv.RootDir})).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
			}
			if !rv.Active && rv.CanSwitch && rv.SwitchHint != "" {

				ui.Text("$ "+rv.SwitchHint).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Accent.Alpha(0.85)), style.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})

		ui.Row().Style(style.Gap(6), style.NoShrink(true), style.Align(style.Center)).Children(func() {
			if !rv.Active && rv.CanSwitch {
				uikit.RenderPrimaryAction(p, rowKey+"-use", uikit.IconSwitch, i18n.T("t_env_versions_btn_switch"), func() {
					m.RequestSwitchRuntimeVersion(group, rv)
				})

			}
			if curEnv.Kind == envscan.KindWindows && rv.RootDir != "" {
				uikit.RenderIconButton(p, rowKey+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
					m.openLocalPathInExplorer(rv.RootDir)
				})

			}
			uikit.RenderCopyIconButton(p, rowKey+"-cp", rv.Label, firstNonEmpty(rv.Executable, rv.RootDir), m.copyToClipboard)
			if rv.CanUninstall && !rv.Active {
				uikit.RenderIconButton(p, rowKey+"-del", uikit.IconTrash, i18n.T("t_env_versions_btn_uninstall"), false, func() {
					m.RequestUninstallRuntimeVersion(group, rv)
				})

			}
		})
	})
}

func (m *Module) renderRemoteDownloadCard(p uikit.Palette, curEnv envscan.Environment, group envmgr.RuntimeGroup, verKey func() envVersionsKey) {
	m.EnsureRemoteVersionsAutoLoaded(curEnv, group)
	rkCache := envRemoteCacheKey(curEnv.ID, group.ID)

	ui.Column().Style(style.Padding(12, 15), style.Gap(9), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.DynamicOn(verKey, func(_ envVersionsKey) {
			remotes := m.ws.RemoteVersions[rkCache]
			loading := m.ws.RemoteLoading[rkCache]
			fetchProg, hasFetchProg := m.ws.RemoteProgress[rkCache]
			ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
				ui.Icon(uikit.IconDownload).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Cyan), style.NoShrink(true))
				ui.Text(i18n.T("t_env_versions_download_title")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
				uikit.RenderToggleChip(p, "rmf-all", i18n.T("t_env_versions_filter_all"), m.ws.RemoteFilter == "all", func() {
					m.ws.RemoteFilter = "all"
					m.bodyRev.Bump()
				})
				uikit.RenderToggleChip(p, "rmf-lts", i18n.T("t_env_versions_filter_lts"), m.ws.RemoteFilter == "lts", func() {
					m.ws.RemoteFilter = "lts"
					m.bodyRev.Bump()
				})
				fetchLbl := i18n.T("t_env_versions_btn_fetch_remote")
				if loading {
					fetchLbl = i18n.T("t_env_versions_fetching_remote")
				}
				m.renderEnvSubTabWithLoading(p, "rt-fetch-"+group.ID, uikit.IconRefresh, fetchLbl, loading, loading, func() {
					m.FetchRemoteVersionsAsync(group)
				})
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
					p, "rt-fetch-live-"+group.ID,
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
				ui.Column().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(3), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
						ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(12, 12), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_env_versions_fetch_cmd_label")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
						ui.Text(fetchProg.Command).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
						uikit.RenderCopyIconButton(p, "rt-fcmd-"+group.ID, i18n.T("t_env_versions_fetch_cmd_label"), fetchProg.Command, m.copyToClipboard)
					})
					ui.Text(i18n.Tf("t_env_versions_fetch_done", i18n.Args{
						"count": len(remotes),
						"bytes": envmgr.FormatByteSize(fetchProg.BytesRead),
						"speed": envmgr.FormatSpeed(fetchProg.SpeedBps),
						"sec":   secStr,
					})).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
				})
			}
		})

		// 自定义版本号快捷输入安装行（永久挂载不失焦）
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			box := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(30), style.Padding(0, 9), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				ui.TextInputBase(uikit.BindString(&m.ws.CustomInstallVer)).
					Placeholder(i18n.T("t_env_versions_custom_ver_placeholder")).Key("rt-custver-"+group.ID).
					Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).
					Label(i18n.T("t_env_versions_custom_ver_aria"))
			})
			uikit.RenderPillButton(p, "rt-custinst-"+group.ID, uikit.IconDownload, i18n.T("t_env_versions_btn_install_custom"), true, func() {
				m.InstallCustomVersionByInput(group, m.ws.CustomInstallVer, curEnv)
			})
		})

		ui.DynamicOn(verKey, func(_ envVersionsKey) {
			remotes := m.ws.RemoteVersions[rkCache]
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
				uikit.RenderBusyLoadingCard(p, "rt-dl-"+group.ID, group.Name+" "+pr.Version, "", cmdLine, metrics, pr.Total > 0, float32(pr.Percent), i18n.T("t_env_versions_btn_cancel_dl"), m.CancelRuntimeDownload)
			}

			if len(remotes) == 0 {
				ui.Text(i18n.T("t_env_versions_remote_hint")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
				return
			}

			for idx, rv := range remotes {
				if m.ws.RemoteFilter == "lts" && rv.Channel != "lts" && rv.Channel != "stable" {
					continue
				}
				item := rv
				rk := fmt.Sprintf("rmv-%s-%d", group.ID, idx)
				ui.Row().Key(rk).Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(10), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
							ui.Text(item.Label).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text)).Direction(ui.LeftToRight)
							chBg, chFg := p.SurfaceSub, p.TextMuted
							if item.Channel == "lts" {
								chBg, chFg = p.SuccessSoft, p.Success
							} else if item.Channel == "stable" {
								chBg, chFg = p.AccentSoft, p.Accent
							} else if item.Channel == "nightly" {
								chBg, chFg = p.WarningSoft, p.Warning
							}
							uikit.RenderTinyTag(p, chBg, chFg, strings.ToUpper(item.Channel))
							uikit.RenderTinyTag(p, p.Card, p.TextSecondary, item.InstallMethod)
							if item.Installed {
								uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_env_tag_installed"))
							}
							if item.ReleaseDate != "" {
								ui.Text(item.ReleaseDate).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted))
							}
						})
						sub := firstNonEmpty(item.InstallCmd, item.DownloadURL, item.Notes)
						if sub != "" {
							ui.Text(sub).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
						}
					})

					ui.Row().Style(style.Gap(6), style.NoShrink(true), style.Align(style.Center)).Children(func() {
						if item.InstallCmd != "" {
							uikit.RenderCopyIconButton(p, rk+"-cp", item.Label, item.InstallCmd, m.copyToClipboard)
						}
						if !item.Installed {
							btnLbl := i18n.T("t_env_versions_btn_install")
							if item.InstallMethod == "direct_zip" {
								btnLbl = i18n.T("t_env_versions_btn_direct_dl")
							}
							uikit.RenderPrimaryAction(p, rk+"-inst", uikit.IconDownload, btnLbl, func() {
								m.InstallRemoteVersion(group, item, false, curEnv)
							})
						}
					})
				})
			}
		})
	})
}

func (m *Module) renderCustomScanDirsCard(p uikit.Palette, verKey func() envVersionsKey) {
	ui.Column().Style(style.Padding(11, 14), style.Gap(8), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(7)).Children(func() {
			ui.Icon(uikit.IconFolderPlus).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Text(i18n.T("t_env_versions_scan_dirs_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
		})

		ui.Text(i18n.T("t_env_versions_scan_dirs_desc")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			box := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(30), style.Padding(0, 9), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				ui.TextInputBase(uikit.BindString(&m.ws.ScanDirDraft)).
					Placeholder(i18n.T("t_env_versions_scan_dirs_placeholder")).Key("env-scandir-input").
					Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).
					Label(i18n.T("t_env_versions_scan_dirs_aria"))
			})
			uikit.RenderPillButton(p, "env-scandir-add", uikit.IconPlus, i18n.T("t_env_versions_btn_add_dir"), true, func() {
				m.AddCustomEnvScanDir(m.ws.ScanDirDraft)
			})
		})

		ui.DynamicOn(verKey, func(_ envVersionsKey) {
			scanDirs := m.cfg().EnvScanDirs
			if len(scanDirs) > 0 {
				ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
					for idx, dir := range scanDirs {
						d := dir
						ui.Row().Key(fmt.Sprintf("scdir-%d", idx)).Style(style.Padding(4, 8), style.Gap(6), style.Radius(99), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
							ui.Text(d).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).Direction(ui.LeftToRight)
							uikit.RenderIconButton(p, fmt.Sprintf("scdir-rm-%d", idx), uikit.IconClose, i18n.T("t_env_btn_remove"), false, func() {
								m.RemoveCustomEnvScanDir(d)
							})
						})
					}
				})
			}
		})
	})
}
