package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/winopt"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type wtAdvisorKey struct {
	rev         uint64
	loaded      bool
	scanning    bool
	applying    bool
	rollingBack bool
	includeBB   bool
	subTab      int
	tierFilter  string
	score       int
	checkedSig  uint64
	hasCompare  bool
	hasBackup   bool
	errMsg      string
	locale      string
}

func advisorCheckedSig(mp map[winopt.ActionID]bool) uint64 {
	if len(mp) == 0 {
		return 0
	}
	strMap := make(map[string]bool, len(mp))
	for k, v := range mp {
		strMap[string(k)] = v
	}
	return wtBoolMapSig(strMap)
}

func (m *Module) renderWinTweakAdvisorTab(p uikit.Palette) {
	st := m.ensureAdvisorUI()
	if !st.Loaded && !st.Scanning {
		ui.Current().After(0, m.ensureAdvisorLoaded)
	}

	advKey := func() wtAdvisorKey {
		m.advisorRev.Track()
		return wtAdvisorKey{
			rev:         m.advisorRev.Peek(),
			loaded:      st.Loaded,
			scanning:    st.Scanning,
			applying:    st.Applying,
			rollingBack: st.RollingBack,
			includeBB:   st.IncludeBufferbloat,
			subTab:      st.SubTabSig.Get(),
			tierFilter:  st.StartupTierFilter,
			score:       st.Report.Score,
			checkedSig:  advisorCheckedSig(st.Checked),
			hasCompare:  st.Comparison != nil,
			hasBackup:   st.LastApply != nil && st.LastApply.Backup.BackupDir != "",
			errMsg:      st.ErrMsg,
			locale:      i18n.Active(),
		}
	}

	ui.ScrollView().Key("wt-scroll-advisor").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(10), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(advKey, func(k wtAdvisorKey) {
				rep := st.Report
				selIDs := m.selectedAdvisorActionIDs()
				busy := k.scanning || k.applying || k.rollingBack

				// 1. 单行紧凑操作工具条（去啰嗦、零重复标题卡）
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(10), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
					uikit.RenderPillButton(p, "adv-scan", uikit.IconRefresh, i18n.T("t_winopt_btn_scan"), k.scanning, func() {
						m.ScanAdvisorAsync(true, false)
					})
					uikit.RenderPillButton(p, "adv-bb-toggle", uikit.IconNetwork, i18n.T("t_winopt_btn_with_bufferbloat"), k.includeBB, func() {
						st.IncludeBufferbloat = !st.IncludeBufferbloat
						m.bumpAdvisor()
					})
					if k.loaded && len(selIDs) > 0 {
						uikit.RenderPrimaryAction(p, "adv-apply", uikit.IconShield, i18n.Tf("t_winopt_btn_apply_selected", i18n.Args{"count": len(selIDs)}), func() {
							m.RequestApplyCheckedAdvisorActions()
						})
					}
					if k.loaded && st.Baseline != nil && !busy {
						uikit.RenderPillButton(p, "adv-rebench", uikit.IconDiff, i18n.T("t_winopt_btn_rebench"), false, func() {
							m.ScanAdvisorAsync(true, true)
						})
					}
					if k.hasBackup && !busy {
						uikit.RenderDangerAction(p, "adv-rollback", uikit.IconHistory, i18n.T("t_winopt_btn_rollback_all"), func() {
							m.RequestRollbackAdvisorBackup(false)
						})
					}
					if k.loaded {
						uikit.RenderPillButton(p, "adv-copy-md", uikit.IconCopy, i18n.T("t_winopt_btn_copy_md"), false, func() {
							m.copyAdvisorMarkdownReport()
						})
					}
					ui.Box().Style(s.Grow(1))
					if k.scanning {
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_winopt_status_scanning"))
					} else if k.applying {
						uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_winopt_status_applying"))
					} else if k.rollingBack {
						uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_winopt_status_rolling_back"))
					} else if k.loaded {
						uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_wintweak_ui_scanned_ms", i18n.Args{"ms": rep.ElapsedMs}))
					}
				})

				if k.errMsg != "" {
					ui.Row().Style(s.Width(s.Fill), s.Padding(7, 11), s.Gap(7), s.Radius(8), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
						ui.Text(k.errMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
					})
				}

				if !k.loaded {
					ui.Column().Style(s.Width(s.Fill), s.Padding(28, 16), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(28, 28), s.TextColor(p.Accent))
						ui.Text(i18n.T("t_winopt_status_scanning")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					})
					return
				}

				// 2. 顶部 4 枚精简 KPI 概览卡
				scoreCol := p.Success
				if rep.Score < 70 {
					scoreCol = p.Warning
				} else if rep.Score < 85 {
					scoreCol = p.Accent
				}
				reclaimGB := 0.0
				for _, act := range rep.Recommendations {
					reclaimGB += act.EstimatedReclaimGB
				}
				bbVal := rep.Network.Bufferbloat.Grade
				if bbVal == "" || bbVal == "-" {
					bbVal = fmt.Sprintf("%.1f ms", rep.Network.IdlePingPublic.AvgMs)
				}
				bbSub := fmt.Sprintf("Ping %.1f ms · %s", rep.Network.IdlePingPublic.AvgMs, rep.Network.LinkSpeedText)

				ui.Row().Style(s.Gap(9), s.Width(s.Fill)).Children(func() {
					uikit.RenderMetricTile(p, i18n.T("t_winopt_kpi_score"), fmt.Sprintf("%d / 100", rep.Score), string(rep.Platform.FormFactor), scoreCol)
					uikit.RenderMetricTile(p, i18n.T("t_winopt_kpi_actions"), fmt.Sprintf("%d / %d", len(selIDs), len(rep.Recommendations)), i18n.T("t_winopt_kpi_actions_sub"), p.Accent)
					uikit.RenderMetricTile(p, i18n.T("t_winopt_kpi_reclaim"), fmt.Sprintf("%.1f GB", reclaimGB), i18n.T("t_winopt_kpi_reclaim_sub"), p.Cyan)
					uikit.RenderMetricTile(p, i18n.T("t_winopt_kpi_network"), bbVal, uikit.TruncateText(bbSub, 28), p.Success)
				})

				// 3. 平台画像与自动生效的安全保护锁芯片行
				ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(6), s.Radius(9), s.Align(s.Center), s.Wrap(true), s.Background(p.SurfaceSub)).Children(func() {
					ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Success), s.NoShrink(true))
					ui.Text(i18n.T("t_winopt_guards_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					for _, g := range rep.Platform.Guardrails {
						bg, fg := p.SuccessSoft, p.Success
						if g.Severity == "caution" {
							bg, fg = p.WarningSoft, p.Warning
						} else if g.Severity == "info" {
							bg, fg = p.AccentSoft, p.Accent
						}
						txt := i18n.T(g.TitleKey)
						if g.DetailArg != "" {
							txt += " (" + uikit.TruncateText(g.DetailArg, 22) + ")"
						}
						uikit.RenderTinyTag(p, bg, fg, txt)
					}
				})

				// 4. 分段视图切换器（优化建议 / 6 维体检 / 启动项三分类 / 前后对比）
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					uikit.RenderSegmented(p, st.SubTabSig,
						i18n.T("t_winopt_subtab_actions"),
						i18n.T("t_winopt_subtab_details"),
						i18n.T("t_winopt_subtab_startup"),
						i18n.T("t_winopt_subtab_compare"),
					)
				})

				// 5. 子视图内容区
				switch k.subTab {
				case advisorSubTabActions:
					m.renderAdvisorActionsView(p, st, rep)
				case advisorSubTabDetails:
					m.renderAdvisorDetailsView(p, rep)
				case advisorSubTabStartup:
					m.renderAdvisorStartupView(p, st, rep)
				default:
					m.renderAdvisorCompareView(p, st)
				}
			})
		})
	})
}

func (m *Module) renderAdvisorActionsView(p uikit.Palette, st *advisorUIState, rep winopt.DiagnosticReport) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		if len(rep.Recommendations) == 0 {
			ui.Row().Style(s.Width(s.Fill), s.Padding(16, 16), s.Gap(8), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
				ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Success))
				ui.Text(i18n.T("t_winopt_all_healthy")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
			})
		} else {
			for idx, act := range rep.Recommendations {
				item := act
				rk := fmt.Sprintf("adv-act-%d-%s", idx, item.ID)
				checked := st.Checked[item.ID]
				ui.Row().Key(rk).Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(10), s.Radius(10), s.Align(s.Center), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
					renderCheckbox(p, rk+"-chk", checked, i18n.T(item.TitleKey), func() {
						st.Checked[item.ID] = !checked
						m.bumpAdvisor()
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
							ui.Text(i18n.T(item.TitleKey)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
							if item.DetailArg != "" {
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, item.DetailArg)
							}
							if item.Risk == "safe" {
								uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_winopt_risk_safe"))
							} else {
								uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_winopt_risk_optional"))
							}
							if item.HasNetworkWatchdog {
								uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_winopt_badge_watchdog"))
							}
							if item.NeedsReboot {
								uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_effect_reboot"))
							}
						})
						ui.Text(i18n.T(item.SummaryKey)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					})
				})
			}
		}

		// 浏览器零风险手动减负提示卡片（严格不触碰 Cookie/登录/Web3 钱包）
		m.renderAdvisorBrowserGuidanceCard(p, rep.Browser)

		// 最近一次脱机备份与还原脚本凭据卡
		if st.LastApply != nil && st.LastApply.Backup.BackupDir != "" {
			m.renderAdvisorBackupCard(p, st.LastApply)
		}
	})
}

func (m *Module) renderAdvisorBrowserGuidanceCard(p uikit.Palette, br winopt.BrowserSection) {
	if len(br.Browsers) == 0 {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(6), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Cyan), s.NoShrink(true))
			ui.Text(i18n.T("t_winopt_browser_manual_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_winopt_browser_readonly_tag"))
		})
		for _, b := range br.Browsers {
			line := fmt.Sprintf("%s: %d procs · Private %.2f GB (Tabs %.2f GB / Ext %.2f GB / GPU %.2f GB) · Cache %.2f GB · Ext %d/%d",
				b.Name, b.ProcessCount, b.TotalPrivateMB/1024.0, b.TabPrivateMB/1024.0, b.ExtensionPrivateMB/1024.0, b.GPUPrivateMB/1024.0, b.CleanableCacheMB/1024.0, b.ExtensionsEnabled, b.ExtensionsInstalled)
			ui.Text(line).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
			if len(b.DuplicateEnabledNames) > 0 {
				ui.Text(i18n.Tf("t_winopt_browser_dup_hint", i18n.Args{"browser": b.Name, "items": strings.Join(b.DuplicateEnabledNames, ", ")})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning))
			}
			if len(b.BandwidthSharingExts) > 0 {
				ui.Text(i18n.Tf("t_winopt_browser_bw_hint", i18n.Args{"browser": b.Name, "items": strings.Join(b.BandwidthSharingExts, ", ")})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning))
			}
			if len(b.OverlappingAdBlockers) > 1 {
				ui.Text(i18n.Tf("t_winopt_browser_adblock_hint", i18n.Args{"browser": b.Name, "items": strings.Join(b.OverlappingAdBlockers, ", ")})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning))
			}
			if b.EnabledWalletCount >= 4 {
				ui.Text(i18n.Tf("t_winopt_browser_wallet_hint", i18n.Args{"browser": b.Name, "count": b.EnabledWalletCount})).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
			}
		}
	})
}

func (m *Module) renderAdvisorDetailsView(p uikit.Palette, rep winopt.DiagnosticReport) {
	card := func(icon *ui.SVG, titleKey string, rows [][2]string) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(6), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
				ui.Icon(icon).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(i18n.T(titleKey)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			})
			for _, kv := range rows {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(kv[0]).Style(s.Width(s.Px(140)), s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.NoShrink(true))
					ui.Text(kv[1]).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text))
				})
			}
		})
	}

	dispText := "-"
	if len(rep.System.Displays) > 0 {
		d := rep.System.Displays[0]
		dispText = fmt.Sprintf("%s · %dx%d @ %d Hz (Max %d Hz)", d.MonitorName, d.Width, d.Height, d.CurrentHz, d.MaxHz)
	}
	diskParts := make([]string, 0, len(rep.System.Volumes))
	for _, v := range rep.System.Volumes {
		diskParts = append(diskParts, fmt.Sprintf("%s: %.1f/%.0fGB (%.0f%%)", v.DriveLetter, v.FreeGB, v.SizeGB, v.UsedPct))
	}
	smartParts := make([]string, 0, len(rep.System.PhysicalDisks))
	for _, d := range rep.System.PhysicalDisks {
		smartParts = append(smartParts, fmt.Sprintf("%s [%s %dC Wear:%d%% R:%dms]", d.Model, d.HealthStatus, d.TemperatureC, d.WearPct, d.MaxReadLatencyMs))
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(9)).Children(func() {
		card(uikit.IconHardware, "t_winopt_dim_system", [][2]string{
			{"Platform / CPU", fmt.Sprintf("%s · %s (%dC/%dT · %s)", rep.Platform.Model, rep.Platform.CPUName, rep.Platform.CPUCores, rep.Platform.CPULogical, rep.Platform.CPUHint)},
			{"RAM / Commit", fmt.Sprintf("%.1f / %.1f GB (%.1f%%) · Commit %.1f / %.1f GB · %d MHz", rep.System.UsedRAMGB, rep.System.TotalRAMGB, rep.System.RAMUsedPct, rep.System.CommittedGB, rep.System.CommitLimitGB, rep.System.RAMSpeedMHz)},
			{"GPU / Display", fmt.Sprintf("%s (Drv %s · %dC · %d/%d MiB · %s) | %s", rep.Platform.GPUName, rep.Platform.GPUDriverVersion, rep.System.GPUTempC, rep.System.GPUVRAMUsedMB, rep.System.GPUVRAMTotalMB, rep.System.GPUPState, dispText)},
			{"Volumes", strings.Join(diskParts, " · ")},
			{"SSD SMART", strings.Join(smartParts, " ; ")},
		})

		bbSummary := "-"
		if rep.Network.Bufferbloat.Tested {
			bbSummary = fmt.Sprintf("Grade %s · Avg %.1f / Peak %.1f Mbps · Loaded %.2f ms (Delta %+.2f ms) · %s",
				rep.Network.Bufferbloat.Grade, rep.Network.Bufferbloat.AvgMbps, rep.Network.Bufferbloat.PeakMbps, rep.Network.Bufferbloat.LoadedWanAvgMs, rep.Network.Bufferbloat.DeltaMs, rep.Network.Bufferbloat.BottleneckHint)
		}
		card(uikit.IconNetwork, "t_winopt_dim_network", [][2]string{
			{"Adapter / Link", fmt.Sprintf("%s (%s) · %s · GW %s · DNS %s", rep.Network.AdapterName, rep.Network.AdapterDesc, rep.Network.LinkSpeedText, rep.Network.Gateway, strings.Join(rep.Network.DNSServers, ","))},
			{"Ping / DNS", fmt.Sprintf("GW %.2f ms · WAN %.2f ms (Jitter %.2f ms, Loss %.1f%%) · DNS %.2f ms / %.2f ms", rep.Network.IdlePingGateway.AvgMs, rep.Network.IdlePingPublic.AvgMs, rep.Network.IdlePingPublic.JitterMs, rep.Network.IdlePingPublic.LossPct, rep.Network.DNSDomesticAvgMs, rep.Network.DNSGlobalAvgMs)},
			{"Bufferbloat", bbSummary},
			{"NIC Energy / Apps", fmt.Sprintf("EnergyProps=%d · AllowOff=%v · Apps: %s", rep.Network.EnergyEnabledCount, rep.Network.AllowPowerOff, strings.Join(rep.Network.BandwidthHintApps, ", "))},
		})

		errParts := make([]string, 0, len(rep.InputGPU.ErrorSummaries))
		for _, es := range rep.InputGPU.ErrorSummaries {
			errParts = append(errParts, fmt.Sprintf("%s#%d x%d (%s)", es.Provider, es.EventID, es.Count, es.LatestAt))
		}
		card(uikit.IconBolt, "t_winopt_dim_input", [][2]string{
			{"USB Power", fmt.Sprintf("Suspend AC=%v DC=%v · Devices AllowOff=%d/%d", rep.InputGPU.USBSelectiveSuspendAC, rep.InputGPU.USBSelectiveSuspendDC, rep.InputGPU.USBPowerOffEnabledCount, rep.InputGPU.USBPowerOffTotal)},
			{"Mouse / Hooks", fmt.Sprintf("MouseAccel=%v (%s/%s/%s) · Hooks: %s", rep.InputGPU.MouseAccelEnabled, rep.InputGPU.MouseSpeed, rep.InputGPU.MouseThreshold1, rep.InputGPU.MouseThreshold2, strings.Join(rep.InputGPU.HookAndOverlayProcesses, ", "))},
			{"Virtual Audio", strings.Join(rep.InputGPU.VirtualAudioDevices, ", ")},
			{"GPU / Crash 30d", fmt.Sprintf("GPU=%d · KP41=%d · %s", rep.InputGPU.GPUErrorCount30d, rep.InputGPU.KernelPower41Count30d, strings.Join(errParts, " ; "))},
		})

		orphanTxt := "-"
		if len(rep.Storage.OrphanSwapFiles) > 0 {
			parts := make([]string, 0, len(rep.Storage.OrphanSwapFiles))
			for _, o := range rep.Storage.OrphanSwapFiles {
				parts = append(parts, fmt.Sprintf("%s (%.1f GB, %s)", o.Path, o.SizeGB, o.LastWrite))
			}
			orphanTxt = strings.Join(parts, " ; ")
		}
		card(uikit.IconDisk, "t_winopt_dim_storage", [][2]string{
			{"Temp / CrashDumps", fmt.Sprintf("Cleanable Temp %.2f GB (WSL swap excluded %.2f GB) · WinTemp %.0f MB · CrashDumps %.0f MB", rep.Storage.UserTempCleanableMB/1024.0, rep.Storage.WSLActiveSwapMB/1024.0, rep.Storage.WindowsTempMB, rep.Storage.CrashDumpsMB)},
			{"Updaters / Bin", fmt.Sprintf("Updaters %.2f GB (%d dirs) · RecycleBin %.0f MB (%d items) · Crashpad %.0f MB", rep.Storage.UpdaterCachesMB/1024.0, len(rep.Storage.UpdaterCacheDirs), rep.Storage.RecycleBinMB, rep.Storage.RecycleBinItems, rep.Storage.BrowserCrashpadMB)},
			{"Pagefile", fmt.Sprintf("%s · Alloc %.0f GB / Peak %.1f GB · Setting %d..%d MB (Bloated=%v)", rep.Storage.PagefileActivePath, rep.Storage.PagefileAllocatedGB, rep.Storage.PagefilePeakGB, rep.Storage.PagefileInitialMB, rep.Storage.PagefileMaxMB, rep.Storage.PagefileBloated)},
			{"Orphan Swap", orphanTxt},
		})
	})
}

func (m *Module) renderAdvisorStartupView(p uikit.Palette, st *advisorUIState, rep winopt.DiagnosticReport) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			for _, f := range []struct {
				id  string
				lbl string
			}{
				{"all", i18n.Tf("t_winopt_tier_all", i18n.Args{"count": rep.Startup.KeepCount + rep.Startup.ConfirmCount + rep.Startup.DisableCount})},
				{"disable", i18n.Tf("t_winopt_tier_disable", i18n.Args{"count": rep.Startup.DisableCount})},
				{"confirm", i18n.Tf("t_winopt_tier_confirm", i18n.Args{"count": rep.Startup.ConfirmCount})},
				{"keep", i18n.Tf("t_winopt_tier_keep", i18n.Args{"count": rep.Startup.KeepCount})},
			} {
				fid := f.id
				uikit.RenderPillButton(p, "adv-tier-"+fid, nil, f.lbl, st.StartupTierFilter == fid, func() {
					st.StartupTierFilter = fid
					m.bumpAdvisor()
				})
			}
		})

		shown := 0
		for idx, it := range rep.Startup.Items {
			if !it.Enabled {
				continue
			}
			if st.StartupTierFilter != "all" && string(it.Tier) != st.StartupTierFilter {
				continue
			}
			shown++
			if shown > 60 {
				break
			}
			bg, fg, lblKey := p.SuccessSoft, p.Success, "t_winopt_tier_badge_keep"
			if it.Tier == winopt.TierDisable {
				bg, fg, lblKey = p.WarningSoft, p.Warning, "t_winopt_tier_badge_disable"
			} else if it.Tier == winopt.TierConfirm {
				bg, fg, lblKey = p.AccentSoft, p.Accent, "t_winopt_tier_badge_confirm"
			}
			ui.Row().Key(fmt.Sprintf("adv-st-%d", idx)).Style(s.Width(s.Fill), s.Padding(7, 11), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				uikit.RenderTinyTag(p, bg, fg, i18n.T(lblKey))
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, it.Kind)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(it.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
					if it.Command != "" {
						ui.Text(uikit.TruncateText(it.Command, 96)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
					}
				})
				ui.Text(i18n.T(it.ReasonKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.NoShrink(true))
			})
		}
	})
}

func (m *Module) renderAdvisorCompareView(p uikit.Palette, st *advisorUIState) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(9)).Children(func() {
		if st.Comparison == nil || len(st.Comparison.Rows) == 0 {
			ui.Row().Style(s.Width(s.Fill), s.Padding(16, 16), s.Gap(8), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
				ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(16, 16), s.TextColor(p.TextMuted))
				ui.Text(i18n.T("t_winopt_compare_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
			})
		} else {
			ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(6), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(4, 6), s.Gap(8)).Children(func() {
					ui.Text(i18n.T("t_winopt_cmp_col_metric")).Style(s.Grow(1), s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted))
					ui.Text(i18n.T("t_winopt_cmp_col_before")).Style(s.Width(s.Px(165)), s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted))
					ui.Text(i18n.T("t_winopt_cmp_col_after")).Style(s.Width(s.Px(165)), s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted))
					ui.Text(i18n.T("t_winopt_cmp_col_delta")).Style(s.Width(s.Px(120)), s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted))
				})
				for idx, r := range st.Comparison.Rows {
					deltaCol := p.TextSecondary
					if r.Improved {
						deltaCol = p.Success
					}
					ui.Row().Key(fmt.Sprintf("adv-cmp-%d", idx)).Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T(r.MetricKey)).Style(s.Grow(1), s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
						ui.Text(r.Before).Style(s.Width(s.Px(165)), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
						ui.Text(r.After).Style(s.Width(s.Px(165)), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text))
						ui.Text(r.Delta).Style(s.Width(s.Px(120)), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(deltaCol))
					})
				}
			})
		}

		if st.LastApply != nil && st.LastApply.Backup.BackupDir != "" {
			m.renderAdvisorBackupCard(p, st.LastApply)
		}
	})
}

func (m *Module) renderAdvisorBackupCard(p uikit.Palette, applyRes *winopt.ApplyResult) {
	bk := applyRes.Backup
	restoreCmd := fmt.Sprintf(`pwsh.exe -NoProfile -ExecutionPolicy Bypass -File "%s"`, bk.RollbackAllScript)
	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(6), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Success), s.NoShrink(true))
			ui.Text(i18n.T("t_winopt_restore_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
			uikit.RenderCopyPillButton(p, "adv-cp-restore", i18n.T("t_winopt_btn_copy_restore"), i18n.T("t_winopt_btn_copy_restore"), restoreCmd, m.copyText)
			uikit.RenderPillButton(p, "adv-rb-net", uikit.IconNetwork, i18n.T("t_winopt_btn_rollback_net"), false, func() {
				m.RequestRollbackAdvisorBackup(true)
			})
		})
		ui.Text(bk.BackupDir).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
		ui.Text(restoreCmd).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text))
		if applyRes.WatchdogLog != "" {
			ui.Text(applyRes.WatchdogLog).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Success))
		}
	})
}
