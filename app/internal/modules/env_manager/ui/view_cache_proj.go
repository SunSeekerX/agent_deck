package ui

import (
	"fmt"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo/ui"
)

// 页签 5：各生态全局缓存空间统计清理 + 项目级版本绑定识别与安全生成 + WSL2 全生命周期治理中心
func (m *Module) renderEnvCacheAndProjectTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport) {
	m.EnsureEcoCachesScanned(curEnv)
	m.syncDefaultPinDraftsFromReport(rep)

	cacheRep, hasCache := m.ws.CacheReports[curEnv.ID]
	cacheScanning := m.ws.CacheScanning[curEnv.ID]

	ui.Column(c).Grow(1).MinHeight(0).Gap(9).Children(func() {
		// 顶部三子页签切换条
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Shrink(0).Children(func() {
			cacheLbl := i18n.T("t_env_cache_sub_tab")
			if hasCache && cacheRep.TotalBytes > 0 {
				cacheLbl = i18n.Tf("t_env_cache_sub_tab_size", i18n.Args{"size": envmgr.FormatByteSize(cacheRep.TotalBytes)})
			}
			if m.renderEnvSubTabWithLoading(c, p, "ecp-sub-0", uikit.IconArchive, cacheLbl, m.ws.CacheProjectSubTab == 0, cacheScanning) {
				m.ws.CacheProjectSubTab = 0
			}
			if uikit.RenderPillButton(c, p, "ecp-sub-1", uikit.IconFile, i18n.T("t_env_proj_sub_tab"), m.ws.CacheProjectSubTab == 1) {
				m.ws.CacheProjectSubTab = 1
			}
			if uikit.RenderPillButton(c, p, "ecp-sub-2", uikit.IconTerminal, i18n.T("t_sysops_wsl_tab"), m.ws.CacheProjectSubTab == 2) {
				m.ws.CacheProjectSubTab = 2
			}
			ui.Spacer(c)
			if m.ws.CacheProjectSubTab == 0 {
				if hasCache && !cacheScanning {
					safeList := envmgr.FilterSafeCleanableCaches(cacheRep.Entries)
					var safeBytes int64
					safeCnt := 0
					for _, se := range safeList {
						if se.SizeBytes > 0 {
							safeCnt++
							safeBytes += se.SizeBytes
						}
					}
					if safeCnt > 0 {
						clnLbl := i18n.Tf("t_sysops_cache_btn_clean_safe", i18n.Args{
							"count": safeCnt,
							"size":  envmgr.FormatByteSize(safeBytes),
						})
						if m.ws.CacheBatchCleaning {
							clnLbl = i18n.T("t_sysops_cache_cleaning_safe")
						}
						if uikit.RenderPrimaryAction(c, p, "ecp-cache-clean-safe", uikit.IconTrash, clnLbl) {
							m.RequestCleanAllSafeEcoCaches(curEnv, cacheRep)
						}
					}
				}
				btnLbl := i18n.T("t_env_cache_btn_rescan")
				if cacheScanning {
					btnLbl = i18n.T("t_env_cache_scanning")
				}
				if m.renderEnvSubTabWithLoading(c, p, "ecp-cache-rescan", uikit.IconRefresh, btnLbl, cacheScanning, cacheScanning) {
					m.ScanEcoCachesAsync(curEnv, true)
				}
			}
		})

		switch m.ws.CacheProjectSubTab {
		case 0:
			m.renderEnvEcoCacheSubTab(c, p, curEnv, cacheRep, hasCache, cacheScanning)
		case 1:
			m.renderEnvProjectPinsSubTab(c, p, curEnv, rep)
		default:
			m.renderEnvWSL2GovernorSubTab(c, p, curEnv)
		}
	})
}

func (m *Module) renderEnvEcoCacheSubTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep envmgr.EcoCacheReport, hasRep bool, scanning bool) {
	isWin := curEnv.Kind == envscan.KindWindows
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(10).Padding(0, 2, 16, 0).Children(func() {
			// 总占用概览条
			ui.Row(c).FillWidth().Padding(11, 15).Gap(12).Radius(11).AlignItems(ui.Center).Wrap().
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Icon(c, uikit.IconArchive).Size(18, 18).TextColor(p.Accent).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Text(c, i18n.T("t_env_cache_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text)
						if scanning {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_env_cache_scanning"))
						} else if hasRep {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_env_cache_total_badge", i18n.Args{"size": envmgr.FormatByteSize(rep.TotalBytes)}))
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_env_cache_count_badge", i18n.Args{"count": len(rep.Entries), "ms": rep.ElapsedMs}))
						}
					})
					ui.Text(c, i18n.T("t_env_cache_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				})
			})

			if scanning {
				uikit.RenderBusyLoadingCard(c, p, "ecache-scan-card", i18n.T("t_env_cache_scanning"), i18n.T("t_env_cache_scanning_detail"), "", "", false, 0, "", nil)
				if !hasRep {
					return
				}
			}
			if !hasRep || len(rep.Entries) == 0 {
				ui.Column(c).Center().Padding(32).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_env_cache_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
				})
				return
			}

			var maxBytes int64 = 1
			for _, ent := range rep.Entries {
				if ent.SizeBytes > maxBytes {
					maxBytes = ent.SizeBytes
				}
			}

			for _, ent := range rep.Entries {
				e := ent
				rk := "ecache-" + e.ID
				cleaning := m.ws.CacheCleaningID == e.ID
				ui.Column(c.Key(rk)).FillWidth().Padding(10, 13).Gap(7).Radius(10).
					Background(p.Card).Border(1, p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						m.renderEnvToolIcon(c, p, e.ID, e.Name, "", "", "", 22)
						ui.Text(c, e.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
						uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, e.Ecosystem)
						if e.Caution {
							uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_env_cache_caution_tag"))
						}
						if e.Truncated {
							uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_cache_estimated_tag"))
						}
						ui.Spacer(c)
						sizeCol := p.Text
						if e.SizeBytes >= 1024*1024*1024 {
							sizeCol = p.Warning
						} else if e.SizeBytes == 0 {
							sizeCol = p.TextMuted
						}
						ui.Text(c, envmgr.FormatByteSize(e.SizeBytes)).Shrink(0).
							FontSize(p.FS(13)).Font(p.Mono()).FontWeight(p.MonoFW(700)).FontFeatures("tnum").TextColor(sizeCol).Direction(ui.LeftToRight)
					})

					if e.SizeBytes > 0 {
						pct := float32(float64(e.SizeBytes) * 100.0 / float64(maxBytes))
						if pct < 2 {
							pct = 2
						}
						if pct > 100 {
							pct = 100
						}
						barCol := p.Accent
						if e.SizeBytes >= 10*1024*1024*1024 {
							barCol = p.Warning
						}
						ui.Box(c).FillWidth().Height(4).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
							ui.Box(c).WidthPercent(pct).Height(4).Radius(99).Background(barCol)
						})
					}

					ui.Row(c).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
						ui.Column(c).Grow(1).MinWidth(240).Gap(2).Children(func() {
							ui.Text(c, e.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
							ui.Text(c, "$ "+e.CleanCmd).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Accent.Alpha(0.85)).Direction(ui.LeftToRight).SingleLine()
						})

						ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
							if isWin && e.Exists {
								if uikit.RenderPillButton(c, p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
									m.openLocalPathInExplorer(e.Path)
								}
							}
							uikit.RenderCopyPillButton(c, p, rk+"-cp", i18n.T("t_env_btn_copy"), e.Name, e.Path, m.copyToClipboard)
							if !strings.HasPrefix(e.CleanCmd, "clean ") && e.CleanCmd != "" {
								if uikit.RenderPillButton(c, p, rk+"-term", uikit.IconTerminal, i18n.T("t_env_cache_btn_term"), false) {
									m.runInstallCommandInTerminal(e.Name, e.CleanCmd, curEnv, false)
								}
							}
							if e.CanDirectClean && e.SizeBytes > 0 {
								btnLbl := i18n.T("t_env_cache_btn_clean")
								if cleaning {
									btnLbl = i18n.T("t_env_cache_cleaning")
								}
								if e.Caution {
									if uikit.RenderPillButton(c, p, rk+"-cln", uikit.IconTrash, btnLbl, cleaning) {
										m.RequestCleanEcoCache(curEnv, e)
									}
								} else {
									if uikit.RenderPrimaryAction(c, p, rk+"-cln", uikit.IconTrash, btnLbl) {
										m.RequestCleanEcoCache(curEnv, e)
									}
								}
							}
						})
					})
				})
			}
		})
	})
}

func (m *Module) renderEnvProjectPinsSubTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, _ *envmgr.EnvReport) {
	isWin := curEnv.Kind == envscan.KindWindows
	recentDirs := m.cfg().EnvProjectDirs

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(11).Padding(0, 2, 16, 0).Children(func() {
			// 卡片 1：项目目录选择与快捷历史
			ui.Column(c).Padding(12, 15).Gap(8).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Icon(c, uikit.IconFolder).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_env_proj_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
				})
				ui.Text(c, i18n.T("t_env_proj_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					box := ui.Row(c).Grow(1).MinWidth(0).Height(32).Padding(0, 10).Radius(8).
						Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
					box.Children(func() {
						ui.TextInputBase(c.Key("env-proj-dir-input"), &m.ws.ProjectDirDraft).
							Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
							Placeholder(i18n.T("t_env_proj_dir_placeholder")).Label(i18n.T("t_env_proj_dir_aria"))
					})
					if uikit.RenderPrimaryAction(c, p, "env-proj-inspect", uikit.IconSearch, i18n.T("t_env_proj_btn_inspect")) {
						m.InspectProjectPinsNow(m.ws.ProjectDirDraft)
					}
					if isWin && strings.TrimSpace(m.ws.ProjectDirDraft) != "" {
						if uikit.RenderPillButton(c, p, "env-proj-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
							m.openLocalPathInExplorer(m.ws.ProjectDirDraft)
						}
					}
				})

				if m.ws.ProjectPinErr != "" {
					ui.Text(c, m.ws.ProjectPinErr).FontSize(p.FS(11.5)).TextColor(p.Danger)
				}

				if len(recentDirs) > 0 {
					ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_env_proj_recent")).FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
						for idx, dir := range recentDirs {
							d := dir
							active := strings.EqualFold(strings.TrimSpace(m.ws.ProjectDirDraft), d)
							if uikit.RenderToggleChip(c, p, fmt.Sprintf("projrec-%d", idx), d, active) {
								m.InspectProjectPinsNow(d)
							}
						}
					})
				}
			})

			// 卡片 2：已识别的项目版本绑定文件与一键同步本机版本
			if m.ws.ProjectPin != nil {
				insp := m.ws.ProjectPin
				ui.Column(c).Padding(12, 15).Gap(8).Radius(11).
					Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Icon(c, uikit.IconFile).Size(15, 15).TextColor(p.Cyan).Shrink(0)
						ui.Text(c, i18n.T("t_env_proj_detected_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if insp.MismatchCount == 0 && len(insp.Files) > 0 {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_proj_all_matched"))
						} else if insp.MismatchCount > 0 {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_env_proj_mismatch_badge", i18n.Args{"count": insp.MismatchCount}))
						}
					})

					if len(insp.Files) == 0 {
						ui.Text(c, i18n.T("t_env_proj_no_files")).FontSize(p.FS(12)).TextColor(p.TextMuted)
					} else {
						for idx, pf := range insp.Files {
							item := pf
							rk := fmt.Sprintf("pf-%d", idx)
							bg := p.SurfaceSub
							bCol := p.Border
							if !item.Matched {
								bg = p.WarningSoft.Alpha(0.28)
								bCol = p.Warning.Alpha(0.35)
							}
							ui.Row(c.Key(rk)).FillWidth().Padding(8, 11).Gap(10).Radius(8).
								Background(bg).Border(1, bCol).AlignItems(ui.Center).Children(func() {
								m.renderEnvToolIcon(c, p, item.RuntimeID, item.RuntimeName, "", "", "", 22)
								ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
										ui.Text(c, item.FileName).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoFW(700)).TextColor(p.Text).Direction(ui.LeftToRight)
										uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, item.RuntimeName)
										if item.ReadOnly {
											uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_proj_readonly_tag"))
										}
										if item.Matched {
											uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_proj_status_match"))
										} else {
											uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_env_proj_status_mismatch"))
										}
									})
									curVer := firstNonEmpty(item.CurrentVersion, "-")
									ui.Text(c, i18n.Tf("t_env_proj_compare_line", i18n.Args{
										"pin": item.PinnedVersion,
										"cur": curVer,
									})).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
								})

								ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
									if item.CanSwitchLocal && item.LocalTarget != nil {
										if uikit.RenderPrimaryAction(c, p, rk+"-sw", uikit.IconSwitch, i18n.T("t_env_proj_btn_switch_local")) {
											m.SwitchLocalFromProjectPin(item)
										}
									}
									if isWin {
										if uikit.RenderPillButton(c, p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
											m.openLocalPathInExplorer(item.FilePath)
										}
									}
								})
							})
						}
					}
				})
			}

			// 卡片 3：一键生成 / 更新项目版本绑定文件
			ui.Column(c).Padding(12, 15).Gap(9).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Icon(c, uikit.IconSparkle).Size(15, 15).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_env_proj_gen_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if uikit.RenderPrimaryAction(c, p, "env-proj-gen-btn", uikit.IconCheck, i18n.T("t_env_proj_btn_generate")) {
						m.GenerateSelectedProjectPinFiles()
					}
				})
				ui.Text(c, i18n.T("t_env_proj_gen_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

				fileDefs := []struct{ kind, label string }{
					{"nvmrc", ".nvmrc (Node)"},
					{"python_version", ".python-version"},
					{"java_version", ".java-version"},
					{"global_json", "global.json (.NET)"},
					{"rust_toolchain", "rust-toolchain.toml"},
					{"tool_versions", ".tool-versions (asdf)"},
					{"mise_toml", "mise.toml"},
				}
				ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					for _, fd := range fileDefs {
						k := fd.kind
						if uikit.RenderToggleChip(c, p, "pinsel-"+k, fd.label, m.ws.PinSelected[k]) {
							m.ws.PinSelected[k] = !m.ws.PinSelected[k]
						}
					}
				})

				rtInputs := []struct{ id, label, ph string }{
					{"node", "Node.js", "22.14.0"},
					{"python", "Python", "3.12.10"},
					{"java", "Java (JDK)", "21"},
					{"go", "Go", "1.27.4"},
					{"rust", "Rust", "stable"},
					{"dotnet", ".NET SDK", "9.0.304"},
				}
				ui.Column(c).Gap(6).Children(func() {
					for _, ri := range rtInputs {
						id := ri.id
						val := m.ws.PinVerDrafts[id]
						ui.Row(c.Key("pinver-" + id)).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, ri.label).Width(104).Shrink(0).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
							box := ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 9).Radius(7).
								Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
							box.Children(func() {
								ui.TextInputBase(c.Key("pinver-in-"+id), &val).
									Grow(1).MinWidth(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
									Placeholder(ri.ph).Label(ri.label)
							})
							m.ws.PinVerDrafts[id] = val
						})
					}
				})
			})
		})
	})
}
