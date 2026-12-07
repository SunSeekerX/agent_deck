package ui

import (
	"fmt"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type envCacheProjBarKey struct {
	rev       uint64
	headerRev uint64
	subTab    int
	scanning  bool
	cleaning  bool
	total     int64
	locale    string
}

type envCacheProjSlotKey struct {
	subTab int
	envID  string
	locale string
}

type envEcoCacheKey struct {
	rev        uint64
	scanning   bool
	cleaningID string
	total      int64
	entryCnt   int
	locale     string
}

type envProjPinsKey struct {
	rev        uint64
	pinErr     string
	pinFiles   int
	mismatch   int
	recentCnt  int
	pinSelHash uint64
	locale     string
}

// 页签 5：各生态全局缓存空间统计清理 + 项目级版本绑定识别与安全生成 + WSL2 全生命周期治理中心
func (m *Module) renderEnvCacheAndProjectTab(p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport) {
	m.EnsureEcoCachesScanned(curEnv)
	m.syncDefaultPinDraftsFromReport(rep)

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(9)).Children(func() {
		// 顶部三子页签切换条
		ui.DynamicOn(func() envCacheProjBarKey {
			m.bodyRev.Track()
			m.headerRev.Track()
			cacheRep := m.ws.CacheReports[curEnv.ID]
			return envCacheProjBarKey{
				rev:       m.bodyRev.Peek(),
				headerRev: m.headerRev.Peek(),
				subTab:    m.ws.CacheProjectSubTab,
				scanning:  m.ws.CacheScanning[curEnv.ID],
				cleaning:  m.ws.CacheBatchCleaning,
				total:     cacheRep.TotalBytes,
				locale:    i18n.Active(),
			}
		}, func(bk envCacheProjBarKey) {
			cacheRep, hasCache := m.ws.CacheReports[curEnv.ID]
			cacheScanning := bk.scanning
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.NoShrink(true)).Children(func() {
				cacheLbl := i18n.T("t_env_cache_sub_tab")
				if hasCache && cacheRep.TotalBytes > 0 {
					cacheLbl = i18n.Tf("t_env_cache_sub_tab_size", i18n.Args{"size": envmgr.FormatByteSize(cacheRep.TotalBytes)})
				}
				m.renderEnvSubTabWithLoading(p, "ecp-sub-0", uikit.IconArchive, cacheLbl, m.ws.CacheProjectSubTab == 0, cacheScanning, func() {
					m.ws.CacheProjectSubTab = 0
					m.bodyRev.Bump()
				})
				uikit.RenderPillButton(p, "ecp-sub-1", uikit.IconFile, i18n.T("t_env_proj_sub_tab"), m.ws.CacheProjectSubTab == 1, func() {
					m.ws.CacheProjectSubTab = 1
					m.bodyRev.Bump()
				})
				uikit.RenderPillButton(p, "ecp-sub-2", uikit.IconTerminal, i18n.T("t_sysops_wsl_tab"), m.ws.CacheProjectSubTab == 2, func() {
					m.ws.CacheProjectSubTab = 2
					m.bodyRev.Bump()
				})

				ui.Spacer()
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
							uikit.RenderPrimaryAction(p, "ecp-cache-clean-safe", uikit.IconTrash, clnLbl, func() {
								m.RequestCleanAllSafeEcoCaches(curEnv, cacheRep)
							})
						}
					}
					btnLbl := i18n.T("t_env_cache_btn_rescan")
					if cacheScanning {
						btnLbl = i18n.T("t_env_cache_scanning")
					}
					m.renderEnvSubTabWithLoading(p, "ecp-cache-rescan", uikit.IconRefresh, btnLbl, cacheScanning, cacheScanning, func() {
						m.ScanEcoCachesAsync(curEnv, true)
					})
				}
			})
		})

		ui.DynamicOn(func() envCacheProjSlotKey {
			m.bodyRev.Track()
			return envCacheProjSlotKey{
				subTab: m.ws.CacheProjectSubTab,
				envID:  curEnv.ID,
				locale: i18n.Active(),
			}
		}, func(sk envCacheProjSlotKey) {
			switch sk.subTab {
			case 0:
				m.renderEnvEcoCacheSubTab(p, curEnv)
			case 1:
				m.renderEnvProjectPinsSubTab(p, curEnv)
			default:
				m.renderEnvWSL2GovernorSubTab(p, curEnv)
			}
		})
	})
}

func (m *Module) renderEnvEcoCacheSubTab(p uikit.Palette, curEnv envscan.Environment) {
	isWin := curEnv.Kind == envscan.KindWindows
	ui.ScrollView().Key("env-cache-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(10), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() envEcoCacheKey {
				m.bodyRev.Track()
				rep := m.ws.CacheReports[curEnv.ID]
				return envEcoCacheKey{
					rev:        m.bodyRev.Peek(),
					scanning:   m.ws.CacheScanning[curEnv.ID],
					cleaningID: m.ws.CacheCleaningID,
					total:      rep.TotalBytes,
					entryCnt:   len(rep.Entries),
					locale:     i18n.Active(),
				}
			}, func(ck envEcoCacheKey) {
				rep, hasRep := m.ws.CacheReports[curEnv.ID]
				scanning := ck.scanning
				// 总占用概览条
				ui.Row().Style(s.Width(s.Fill), s.Padding(11, 15), s.Gap(12), s.Radius(11), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Icon(uikit.IconArchive).Style(uikit.SizeAttr(18, 18), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
							ui.Text(i18n.T("t_env_cache_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							if scanning {
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_env_cache_scanning"))
							} else if hasRep {
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_env_cache_total_badge", i18n.Args{"size": envmgr.FormatByteSize(rep.TotalBytes)}))
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_env_cache_count_badge", i18n.Args{"count": len(rep.Entries), "ms": rep.ElapsedMs}))
							}
						})
						ui.Text(i18n.T("t_env_cache_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					})
				})

				if scanning {
					uikit.RenderBusyLoadingCard(p, "ecache-scan-card", i18n.T("t_env_cache_scanning"), i18n.T("t_env_cache_scanning_detail"), "", "", false, 0, "", nil)
					if !hasRep {
						return
					}
				}
				if !hasRep || len(rep.Entries) == 0 {
					ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(8)).Children(func() {
						ui.Text(i18n.T("t_env_cache_empty")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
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

					ui.Column().Key(rk).Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(7), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
							m.renderEnvToolIcon(p, e.ID, e.Name, "", "", "", 22)
							ui.Text(e.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, e.Ecosystem)
							if e.Caution {
								uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_env_cache_caution_tag"))
							}
							if e.Truncated {
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_cache_estimated_tag"))
							}
							ui.Spacer()
							sizeCol := p.Text
							if e.SizeBytes >= 1024*1024*1024 {
								sizeCol = p.Warning
							} else if e.SizeBytes == 0 {
								sizeCol = p.TextMuted
							}
							ui.Text(envmgr.FormatByteSize(e.SizeBytes)).Style(s.NoShrink(true), s.FontSize(p.FS(13)), s.Font(p.Mono()), s.FontWeight(s.Weight(
								p.MonoFW(700))), s.FontFeatures("tnum"), s.TextColor(sizeCol)).Direction(ui.LeftToRight)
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
							ui.Box().Style(s.Width(s.Fill), s.Height(4), s.Radius(99), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {
								ui.Box().Style(s.Width(s.Percent(pct)), s.Height(4), s.Radius(99), s.Background(barCol))
							})
						}

						ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(2)).Children(func() {
								ui.Text(e.Path).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text("$ "+e.CleanCmd).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Accent.Alpha(0.85)), s.SingleLine(true)).Direction(ui.LeftToRight)
							})

							ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
								if isWin && e.Exists {
									uikit.RenderPillButton(p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
										m.openLocalPathInExplorer(e.Path)
									})
								}
								uikit.RenderCopyPillButton(p, rk+"-cp", i18n.T("t_env_btn_copy"), e.Name, e.Path, m.copyToClipboard)
								if !strings.HasPrefix(e.CleanCmd, "clean ") && e.CleanCmd != "" {
									uikit.RenderPillButton(p, rk+"-term", uikit.IconTerminal, i18n.T("t_env_cache_btn_term"), false, func() {
										m.runInstallCommandInTerminal(e.Name, e.CleanCmd, curEnv, false)
									})
								}
								if e.CanDirectClean && e.SizeBytes > 0 {
									btnLbl := i18n.T("t_env_cache_btn_clean")
									if cleaning {
										btnLbl = i18n.T("t_env_cache_cleaning")
									}
									if e.Caution {
										uikit.RenderPillButton(p, rk+"-cln", uikit.IconTrash, btnLbl, cleaning, func() {
											m.RequestCleanEcoCache(curEnv, e)
										})
									} else {
										uikit.RenderPrimaryAction(p, rk+"-cln", uikit.IconTrash, btnLbl, func() {
											m.RequestCleanEcoCache(curEnv, e)
										})
									}
								}
							})
						})
					})
				}
			})
		})
	})
}

func (m *Module) renderEnvProjectPinsSubTab(p uikit.Palette, curEnv envscan.Environment) {
	isWin := curEnv.Kind == envscan.KindWindows
	projKey := func() envProjPinsKey {
		m.bodyRev.Track()
		files, mismatch := 0, 0
		if m.ws.ProjectPin != nil {
			files = len(m.ws.ProjectPin.Files)
			mismatch = m.ws.ProjectPin.MismatchCount
		}
		return envProjPinsKey{
			rev:        m.bodyRev.Peek(),
			pinErr:     m.ws.ProjectPinErr,
			pinFiles:   files,
			mismatch:   mismatch,
			recentCnt:  len(m.cfg().EnvProjectDirs),
			pinSelHash: envHashBoolMap(m.ws.PinSelected),
			locale:     i18n.Active(),
		}
	}

	ui.ScrollView().Key("env-proj-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(11), s.Padding(0, 2, 16, 0)).Children(func() {
			// 卡片 1：项目目录选择与快捷历史（输入框永久挂载在 DynamicOn 外部）
			ui.Column().Style(s.Padding(12, 15), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(i18n.T("t_env_proj_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
				})
				ui.Text(i18n.T("t_env_proj_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

				projDirSig := uikit.BindString(&m.ws.ProjectDirDraft)
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					box := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(32), s.Padding(0, 10), s.Radius(8), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
					box.Children(func() {
						ui.TextInputBase(projDirSig).
							Placeholder(i18n.T("t_env_proj_dir_placeholder")).Key("env-proj-dir-input").
							Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
							Label(i18n.T("t_env_proj_dir_aria"))
					})
					uikit.RenderPrimaryAction(p, "env-proj-inspect", uikit.IconSearch, i18n.T("t_env_proj_btn_inspect"), func() {
						m.InspectProjectPinsNow(m.ws.ProjectDirDraft)
						m.bodyRev.Bump()
					})
					ui.Show(func() bool { return isWin && strings.TrimSpace(projDirSig.Get()) != "" }, func() {
						uikit.RenderPillButton(p, "env-proj-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
							m.openLocalPathInExplorer(m.ws.ProjectDirDraft)
						})
					})
				})

				ui.DynamicOn(projKey, func(pk envProjPinsKey) {
					if pk.pinErr != "" {
						ui.Text(pk.pinErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
					}
					recentDirs := m.cfg().EnvProjectDirs
					if len(recentDirs) > 0 {
						ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
							ui.Text(i18n.T("t_env_proj_recent")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.NoShrink(true))
							for idx, dir := range recentDirs {
								d := dir
								active := strings.EqualFold(strings.TrimSpace(m.ws.ProjectDirDraft), d)
								uikit.RenderToggleChip(p, fmt.Sprintf("projrec-%d", idx), d, active, func() {
									projDirSig.Set(d)
									m.InspectProjectPinsNow(d)
									m.bodyRev.Bump()
								})
							}
						})
					}
				})
			})

			// 卡片 2：已识别的项目版本绑定文件与一键同步本机版本
			ui.DynamicOn(projKey, func(_ envProjPinsKey) {
				if m.ws.ProjectPin == nil {
					return
				}
				insp := m.ws.ProjectPin
				ui.Column().Style(s.Padding(12, 15), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Cyan), s.NoShrink(true))
						ui.Text(i18n.T("t_env_proj_detected_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						if insp.MismatchCount == 0 && len(insp.Files) > 0 {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_env_proj_all_matched"))
						} else if insp.MismatchCount > 0 {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_env_proj_mismatch_badge", i18n.Args{"count": insp.MismatchCount}))
						}
					})

					if len(insp.Files) == 0 {
						ui.Text(i18n.T("t_env_proj_no_files")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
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
							ui.Row().Key(rk).Style(s.Width(s.Fill), s.Padding(8, 11), s.Gap(10), s.Radius(8), s.Background(bg), s.BorderWidth(1), s.BorderColor(bCol), s.Align(s.Center)).Children(func() {
								m.renderEnvToolIcon(p, item.RuntimeID, item.RuntimeName, "", "", "", 22)
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
										ui.Text(item.FileName).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(p.Text)).Direction(ui.LeftToRight)
										uikit.RenderTinyTag(p, p.Card, p.TextSecondary, item.RuntimeName)
										if item.ReadOnly {
											uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_proj_readonly_tag"))
										}
										if item.Matched {
											uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_env_proj_status_match"))
										} else {
											uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_env_proj_status_mismatch"))
										}
									})
									curVer := firstNonEmpty(item.CurrentVersion, "-")
									ui.Text(i18n.Tf("t_env_proj_compare_line", i18n.Args{
										"pin": item.PinnedVersion,
										"cur": curVer,
									})).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
								})
								ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center)).Children(func() {
									if item.CanSwitchLocal && item.LocalTarget != nil {
										uikit.RenderPrimaryAction(p, rk+"-sw", uikit.IconSwitch, i18n.T("t_env_proj_btn_switch_local"), func() {
											m.SwitchLocalFromProjectPin(item)
										})
									}
									if isWin {
										uikit.RenderPillButton(p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
											m.openLocalPathInExplorer(item.FilePath)
										})
									}
								})
							})
						}
					}
				})
			})

			// 卡片 3：一键生成 / 更新项目版本绑定文件（输入框永久挂载在 DynamicOn 外部）
			ui.Column().Style(s.Padding(12, 15), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(i18n.T("t_env_proj_gen_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
					uikit.RenderPrimaryAction(p, "env-proj-gen-btn", uikit.IconCheck, i18n.T("t_env_proj_btn_generate"), func() {
						m.GenerateSelectedProjectPinFiles()
						m.bodyRev.Bump()
					})
				})

				ui.Text(i18n.T("t_env_proj_gen_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

				fileDefs := []struct{ kind, label string }{
					{"nvmrc", ".nvmrc (Node)"},
					{"python_version", ".python-version"},
					{"java_version", ".java-version"},
					{"global_json", "global.json (.NET)"},
					{"rust_toolchain", "rust-toolchain.toml"},
					{"tool_versions", ".tool-versions (asdf)"},
					{"mise_toml", "mise.toml"},
				}
				ui.DynamicOn(projKey, func(_ envProjPinsKey) {
					ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
						for _, fd := range fileDefs {
							k := fd.kind
							uikit.RenderToggleChip(p, "pinsel-"+k, fd.label, m.ws.PinSelected[k], func() {
								m.ws.PinSelected[k] = !m.ws.PinSelected[k]
								m.bodyRev.Bump()
							})
						}
					})
				})

				rtInputs := []struct{ id, label, ph string }{
					{"node", "Node.js", "22.14.0"},
					{"python", "Python", "3.12.10"},
					{"java", "Java (JDK)", "21"},
					{"go", "Go", "1.27.4"},
					{"rust", "Rust", "stable"},
					{"dotnet", ".NET SDK", "9.0.304"},
				}
				ui.Column().Style(s.Gap(6)).Children(func() {
					for _, ri := range rtInputs {
						id := ri.id
						val := m.ws.PinVerDrafts[id]
						ui.Row().Key("pinver-"+id).Style(s.Align(s.Center), s.Gap(8)).Children(func() {
							ui.Text(ri.label).Style(s.Width(104), s.NoShrink(true), s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
							box := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(28), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
							box.Children(func() {
								pinSig := uikit.BindString(&val, func(v string) {
									if m.ws.PinVerDrafts == nil {
										m.ws.PinVerDrafts = map[string]string{}
									}
									m.ws.PinVerDrafts[id] = v
								})
								ui.TextInputBase(pinSig).
									Placeholder(ri.ph).Key("pinver-in-"+id).
									Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
									Label(ri.label)
							})
						})
					}
				})
			})
		})
	})
}
