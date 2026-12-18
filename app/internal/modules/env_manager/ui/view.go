package ui

import (
	"fmt"
	"hash/fnv"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func envBoolMapSig(mp map[string]bool) uint64 {
	if len(mp) == 0 {
		return 0
	}
	var acc uint64
	for k, v := range mp {
		if !v {
			continue
		}
		h := fnv.New64a()
		_, _ = h.Write([]byte(k))
		acc ^= h.Sum64() + 0x9e3779b97f4a7c15
	}
	return acc
}

func envActiveAccentFG(p uikit.Palette) s.Color {
	if p.AccentActiveFG.A > 0 {
		return p.AccentActiveFG
	}
	return p.Accent
}

type envHeaderKey struct {
	rev             uint64
	selectedEnvID   string
	envCnt          int
	hasRep          bool
	elapsedMs       int64
	osArch          string
	scanning        bool
	busy            bool
	busyLabel       string
	dlActive        bool
	dlPct           int
	dlStage         string
	showingInlineDL bool
	netTotal        int
	netPending      int
	netFailed       int
	locale          string
}

type envTabSlotKey struct {
	tab    int
	envID  string
	hasEnv bool
	hasRep bool
	locale string
}

type envPreflightKey struct {
	rev       uint64
	envID     string
	agentID   string
	methodIdx int
	query     string
	scanning  bool
	elapsedMs int64
	docBusy   bool
	docLen    int
	locale    string
}

// Render 实现 host.Feature，渲染开发环境管理主工作台与 7 大子页签
func (m *Module) Render(p uikit.Palette) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(10, 16), s.Gap(9)).Children(func() {
		// 1 & 1.5 顶部环境切换与操作横幅 + 扫描/下载进度卡
		ui.DynamicOn(func() envHeaderKey {
			m.headerRev.Track()
			m.tabRev.Track()
			locals := m.localEnvsForTools()
			curEnv, hasEnv := m.selectedEnvForTools()
			rep, hasRep := m.currentEnvReport()
			isScanning := hasEnv && m.scanning[curEnv.ID]
			showingInlineDL := m.ws.DownloadActive && m.activeTab == 3 && m.ws.VersionsSubTab == 1 && m.ws.SelectedRuntimeID == m.ws.DownloadProgress.RuntimeID
			var elapsed int64
			var osArch string
			if hasRep {
				elapsed = rep.ElapsedMs
				osArch = rep.OSArch
			}
			var netTot, netPend, netFail int
			if netSvc, ok := host.UseService[host.NetworkProbePort](m.host); ok && netSvc != nil {
				netTot, netPend, netFail = netSvc.Summary()
			}
			return envHeaderKey{
				rev:             m.headerRev.Peek(),
				selectedEnvID:   curEnv.ID,
				envCnt:          len(locals),
				hasRep:          hasRep,
				elapsedMs:       elapsed,
				osArch:          osArch,
				scanning:        isScanning,
				busy:            m.ws.Busy,
				busyLabel:       m.ws.BusyLabel,
				dlActive:        m.ws.DownloadActive,
				dlPct:           int(m.ws.DownloadProgress.Percent),
				dlStage:         m.ws.DownloadProgress.Stage,
				showingInlineDL: showingInlineDL,
				netTotal:        netTot,
				netPending:      netPend,
				netFailed:       netFail,
				locale:          i18n.Active(),
			}
		}, func(_ envHeaderKey) {
			locals := m.localEnvsForTools()
			curEnv, hasEnv := m.selectedEnvForTools()
			rep, hasRep := m.currentEnvReport()
			isScanning := hasEnv && m.scanning[curEnv.ID]

			ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(10), s.Radius(11), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_env_header_title")).Style(s.FontSize(p.FS(14.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
						if isScanning {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_env_badge_scanning"))
						} else if hasRep {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_env_badge_scanned", i18n.Args{"ms": rep.ElapsedMs}))
							if rep.OSArch != "" {
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, rep.OSArch)
							}
						}
						m.renderNetworkStatusBadge(p)
					})
					// 多环境切换芯片（Windows 本机 + 各 WSL 发行版）
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_env_label_target_env")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.NoShrink(true))
						for _, env := range locals {
							envItem := env
							active := hasEnv && envItem.ID == curEnv.ID
							bg, borderCol := p.Canvas, p.Border
							fg := p.TextSecondary
							var hoverAttr s.Attr
							if active {
								bg, borderCol = p.AccentSoft, p.AccentBorder
								fg = p.Accent
							} else {
								hoverAttr = s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong))
							}
							btn := ui.ButtonBase().Key("envs-"+envItem.ID).Style(
								s.Height(24), s.Padding(0, 9), s.Radius(99), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.NoShrink(true),
								s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol), hoverAttr,
							).Label(envItem.Label)
							btn.Children(func() {
								uikit.RenderOSIcon(p, m.resolveEnvOSFamily(envItem.ID, envItem.Label), 12, fg)
								ui.Text(envItem.Label).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fg), s.SingleLine(true))
							})
							btn.OnClick(uikit.BatchAction(func() {
								m.relockPrivacy()
								m.selectedEnvID = envItem.ID
								m.ClearPathSelection()
								m.ClearEnvVarSelection()
								m.ensureSelectedEnvScanned()
							}, &m.headerRev, &m.bodyRev))
						}
					})
				})
				ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
					if hasEnv && curEnv.Kind == envscan.KindWindows {
						uikit.RenderPillButton(p, "env-top-refresh-env", uikit.IconBroadcast, i18n.T("t_env_vars_btn_refresh_env"), true, func() {
							m.RefreshWindowsEnvNowAsync()
						})
					}
					uikit.RenderPillButton(p, "env-go-net", uikit.IconNetwork, i18n.T("t_env_btn_network_check"), false, func() {
						if m.host != nil {
							m.host.Navigate(host.ModuleNetwork, nil)
						}
					})
					if hasRep {
						uikit.RenderPillButton(p, "env-copy-rep", uikit.IconCopy, i18n.T("t_env_btn_copy_report"), false, func() {
							m.copyToClipboard(i18n.T("t_env_copy_diag_report"), envmgr.FormatDiagnosticReport(*rep))
						})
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
					uikit.RenderBusyLoadingCard(p, "env-top-dl", i18n.T("t_env_versions_download_title"), "", cmdLine, metrics, pr.Total > 0, float32(pr.Percent), i18n.T("t_env_versions_btn_cancel_dl"), m.CancelRuntimeDownload)
				} else {
					busyTitle := i18n.T("t_env_badge_scanning")
					busyDetail := i18n.T("t_env_tools_scanning")
					if m.ws.BusyLabel != "" {
						busyTitle = m.ws.BusyLabel
						busyDetail = ""
					}
					uikit.RenderBusyLoadingCard(p, "env-top-busy", busyTitle, busyDetail, "", "", false, 0, "", nil)
				}
			}
		})

		// 7 个子视图切换条（永久挂载一次）
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.NoShrink(true)).Children(func() {
			tabs := []struct {
				idx      int
				labelKey string
				icon     *ui.SVG
			}{
				{3, "t_env_tab_versions", uikit.IconLayers},
				{6, "t_env_tab_store", uikit.IconGrid},
				{4, "t_env_tab_env_vars", uikit.IconSliders},
				{5, "t_env_tab_cache_project", uikit.IconArchive},
				{1, "t_env_tab_tools", uikit.IconEnv},
				{2, "t_env_tab_mirror_path", uikit.IconSettings},
				{0, "t_env_tab_preflight", uikit.IconSparkle},
			}
			activeFG := envActiveAccentFG(p)
			for _, tb := range tabs {
				tabIdx := tb.idx
				lblKey := tb.labelKey
				ico := tb.icon
				btn := ui.ButtonBase().Key(fmt.Sprintf("pb-env-tab-%d", tabIdx)).Style(
					s.MinHeight(28),
					s.Padding(4, 10),
					s.Radius(p.ControlRadius),
					s.Align(s.Center),
					s.Gap(5),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.BorderWidth(1),
					s.Background(func() s.Color {
						m.tabRev.Track()
						if m.activeTab == tabIdx {
							return p.AccentSoft
						}
						return p.Card
					}),
					s.BorderColor(func() s.Color {
						m.tabRev.Track()
						if m.activeTab == tabIdx {
							return p.AccentBorder
						}
						return p.Border
					}),
					s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
				).Label(i18n.T(lblKey))
				btn.Children(func() {
					fg := func() s.Color {
						m.tabRev.Track()
						if m.activeTab == tabIdx {
							return activeFG
						}
						return p.TextSecondary
					}
					if ico != nil {
						ui.Icon(ico).Style(uikit.SizeAttr(13, 13), s.TextColor(fg), s.NoShrink(true))
					}
					ui.Text(func() string {
						m.tabRev.Track()
						return i18n.T(lblKey)
					}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fg), s.SingleLine(true))
				})
				btn.OnClick(m.tabRev.Action(func() {
					m.relockPrivacy()
					m.activeTab = tabIdx
				}))
			}

			ui.Show(func() bool {
				m.tabRev.Track()
				m.headerRev.Track()
				rep, hasRep := m.currentEnvReport()
				return m.activeTab == 2 && hasRep && rep.NpmRegistry != ""
			}, func() {
				ui.Spacer()
				ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
					ui.Text(i18n.T("t_env_npm_registry_prefix")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
					ui.Text(func() string {
						m.headerRev.Track()
						if rep, ok := m.currentEnvReport(); ok {
							return rep.NpmRegistry
						}
						return ""
					}).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
				})
			})
		})

		ui.Show(func() bool {
			m.headerRev.Track()
			rep, hasRep := m.currentEnvReport()
			return hasRep && rep.ScanError != ""
		}, func() {
			ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(8), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)), s.Align(s.Center)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
				ui.Text(func() string {
					m.headerRev.Track()
					if rep, ok := m.currentEnvReport(); ok {
						return rep.ScanError
					}
					return ""
				}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
			})
		})

		// 主内容区（按 tab / env 挂载一次，内部 ScrollView 永不因内部操作重建）
		ui.DynamicOn(func() envTabSlotKey {
			m.tabRev.Track()
			m.headerRev.Track()
			curEnv, hasEnv := m.selectedEnvForTools()
			_, hasRep := m.currentEnvReport()
			return envTabSlotKey{
				tab:    m.activeTab,
				envID:  curEnv.ID,
				hasEnv: hasEnv,
				hasRep: hasRep,
				locale: i18n.Active(),
			}
		}, func(tk envTabSlotKey) {
			if !tk.hasEnv {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
					ui.Icon(uikit.IconEnv).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
					ui.Text(i18n.T("t_env_empty_no_env")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
				})
				return
			}
			curEnv, _ := m.selectedEnvForTools()
			rep, _ := m.currentEnvReport()
			isScanning := m.scanning[curEnv.ID]

			switch tk.tab {
			case 0:
				m.renderEnvPreflightTab(p, curEnv, rep, isScanning)
			case 1:
				m.renderEnvToolsTab(p, curEnv, rep, isScanning)
			case 2:
				m.renderEnvPathAndMirrorTab(p, curEnv, rep)
			case 4:
				m.renderEnvVarsAndPathTab(p, curEnv, rep)
			case 5:
				m.renderEnvCacheAndProjectTab(p, curEnv, rep)
			case 6:
				m.renderEnvStoreTab(p, curEnv, rep)
			default:
				m.renderEnvVersionsTab(p, curEnv, rep, isScanning)
			}
		})
	})
}

// renderNetworkStatusBadge 通过 host.NetworkProbePort 窄服务展示全局网络探测状态徽标（禁止跨模块直接读 netReport）
func (m *Module) renderNetworkStatusBadge(p uikit.Palette) {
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

	btn := ui.ButtonBase().Key("env-net-summary").Style(s.Padding(2, 7), s.Radius(99), s.Background(bg), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true)).Direction(ui.LeftToRight).Label(i18n.T("t_env_btn_network_check"))
	btn.Children(func() {

		ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(fg), s.NoShrink(true))

		ui.Text(lbl).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true))
	})
	btn.OnClick(uikit.Action(func() {
		if m.host != nil {
			m.host.Navigate(host.ModuleNetwork, nil)
		}
	}))
}

// renderAgentNetBadge 通过 host.NetworkProbePort 渲染目标 Agent 官网实时可达性延迟徽标
func (m *Module) renderAgentNetBadge(p uikit.Palette, agentID string) {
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

	btn := ui.ButtonBase().Key("env-netb-"+agentID).Style(s.Padding(2, 6), s.Radius(99), s.Background(bg), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true)).Direction(ui.LeftToRight).Label(i18n.T("t_supported_net_badge_a11y"))
	btn.Children(func() {

		ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(fg), s.NoShrink(true))

		ui.Text(label).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true))
	})
	btn.OnClick(uikit.Action(func() {
		if m.host != nil {
			m.host.Navigate(host.ModuleNetwork, "agent_site")
		}
	}))
}

// 页签 0：Agent 安装前依赖体检与终端一键安装
func (m *Module) renderEnvPreflightTab(p uikit.Palette, curEnv envscan.Environment, _ *envmgr.EnvReport, _ bool) {
	pfKey := func() envPreflightKey {
		m.bodyRev.Track()
		m.headerRev.Track()
		uikit.TrackQuery()
		rep, _ := m.currentEnvReport()
		var elapsed int64
		if rep != nil {
			elapsed = rep.ElapsedMs
		}
		return envPreflightKey{
			rev:       m.bodyRev.Peek(),
			envID:     curEnv.ID,
			agentID:   m.selectedAgentID,
			methodIdx: m.selectedMethod[m.selectedAgentID],
			query:     m.moduleQuery(),
			scanning:  m.scanning[curEnv.ID],
			elapsedMs: elapsed,
			docBusy:   m.doctor.Busy || m.doctor.Fixing,
			docLen:    len(m.doctor.Report.Checks),
			locale:    i18n.Active(),
		}
	}

	resolveOrdered := func(q string) ([]registry.AgentSpec, registry.AgentSpec, bool) {
		catalog := registry.Catalog()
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
		return ordered, activeSpec, foundActive
	}

	ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Gap(12), s.Align(s.Stretch)).Children(func() {
		// 左侧：支持体检的 Agent 清单（ScrollView 永久挂载在 DynamicOn 外部）
		ui.Column().Style(s.Width(216), s.NoShrink(true), s.MinHeight(0), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(pfKey, func(k envPreflightKey) {
				ordered, _, _ := resolveOrdered(k.query)
				ui.Row().Style(s.Padding(8, 10), s.Align(s.Center), s.Gap(6), s.Background(p.SurfaceSub)).Children(func() {
					ui.Text(i18n.T("t_env_preflight_select_agent")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
					if k.scanning {
						uikit.RenderLoadingDots("pf-list-scan", p.Accent, 3)
					} else {
						ui.Textf("%d", len(ordered)).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))
					}
				})
				if k.scanning {
					uikit.RenderIndeterminateBar(p, "pf-list-bar", p.Accent, 1.5)
				} else {
					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
				}
			})
			ui.ScrollView().Key("env-pf-left-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Padding(6), s.Gap(4)).Children(func() {
					ui.DynamicOn(pfKey, func(k envPreflightKey) {
						rep, _ := m.currentEnvReport()
						ordered, activeSpec, foundActive := resolveOrdered(k.query)
						for _, sp := range ordered {
							spec := sp
							selected := foundActive && spec.ID == activeSpec.ID
							cliInstalled := false
							cliVer := ""
							if rep != nil {
								if cli, ok := rep.FindAgentCLI(spec.ID); ok && cli.Installed {
									cliInstalled = true
									cliVer = cli.Version
								}
							}
							var stateStyle s.Attr
							if selected {
								stateStyle = s.Of(s.Background(p.CardSelected), s.BorderWidth(1), s.BorderColor(p.BorderAccent))
							} else {
								stateStyle = s.Of(s.BorderWidth(1), s.BorderColor(s.Transparent), s.Hover(s.Background(p.SurfaceSub)))
							}
							btn := ui.ButtonBase().Key("env-ag-"+spec.ID).Style(
								s.Width(s.Fill), s.Padding(7, 9), s.Radius(8), s.Align(s.Center), s.Gap(8), s.Justify(s.Start), s.Cursor(s.CursorPointer),
								stateStyle,
							).Label(spec.Name)
							btn.Children(func() {
								uikit.RenderAgentIcon(p, spec.ID, 24)
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									ui.Text(spec.Name).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
									sub := spec.Category
									if spec.CLICommand != "" {
										sub = spec.CLICommand
									}
									if cliVer != "" {
										sub += " · v" + cliVer
									}
									ui.Text(sub).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
								})
								if cliInstalled {
									uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_env_tag_installed"))
								} else {
									uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_tag_not_installed"))
								}
							})
							btn.OnClick(m.bodyRev.Action(func() {
								m.selectedAgentID = spec.ID
							}))
						}
					})
				})
			})
		})

		// 右侧：前置依赖体检详情与终端安装工作台（ScrollView 永久挂载在 DynamicOn 外部）
		ui.ScrollView().Key("env-pf-right-scroll").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(pfKey, func(k envPreflightKey) {
				rep, _ := m.currentEnvReport()
				_, activeSpec, foundActive := resolveOrdered(k.query)
				if !foundActive {
					ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(40), s.Gap(8)).Children(func() {
						ui.Text(i18n.T("t_env_preflight_no_match")).Style(s.FontSize(p.FS(13)), s.TextColor(p.TextMuted))
					})
					return
				}

				cfgDetected := m.hasDiscoveredAgentInEnv(curEnv.ID, activeSpec.ID)
				pf := envmgr.EvaluateAgentPreflight(activeSpec, curEnv, rep, cfgDetected)

				methodIdx := pf.RecommendedIdx
				if savedIdx, ok := m.selectedMethod[activeSpec.ID]; ok && savedIdx >= 0 && savedIdx < len(pf.Methods) {
					methodIdx = savedIdx
				}

				ui.Column().Selectable().Style(s.Gap(8), s.Padding(0, 2, 14, 0)).Children(func() {
				// 1. 目标 Agent 概览与链接卡

				ui.Column().Style(s.Padding(10, 14), s.Gap(6), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(11), s.Wrap(true)).Children(func() {
						uikit.RenderAgentIcon(p, activeSpec.ID, 38)
						ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

								ui.Text(activeSpec.Name).Style(s.FontSize(p.FS(15)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, curEnv.Label)
								if pf.CLIInstalled {
									verLbl := i18n.T("t_env_badge_cli_installed")
									if pf.CLIVersion != "" {
										verLbl = "CLI v" + pf.CLIVersion
									}
									uikit.RenderBadge(p, p.SuccessSoft, p.Success, verLbl)
								} else {
									uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_env_badge_cli_missing"))
								}
								m.renderAgentNetBadge(p, activeSpec.ID)
							})

							ui.Text(localizedInstallSummary(activeSpec)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
						})
						if cfgDetected {
							uikit.RenderPillButton(p, "env-open-cfg-"+activeSpec.ID, uikit.IconEdit, i18n.T("t_env_btn_configure"), true, func() {
								if m.host != nil {
									m.host.Navigate(host.ModuleAgents, nil)
									if ed := m.host.Editor(); ed != nil {
										_ = ed.OpenAgentConfig(curEnv.ID+":"+activeSpec.ID, 0)
									}
								}
							})

						}
					})

					if pf.CLIPath != "" {

						ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Padding(6, 9), s.Radius(7), s.Background(p.SurfaceSub)).Children(func() {

							ui.Text(i18n.T("t_env_label_executable_path")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))

							ui.Text(pf.CLIPath).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
							uikit.RenderCopyIconButton(p, "env-clipath-"+activeSpec.ID, i18n.T("t_env_copy_cli_path"), pf.CLIPath, m.copyToClipboard)
						})
					}

					// 明文展示官网与开源仓库直达链接

					ui.Column().Style(s.Gap(3), s.Padding(6, 9), s.Radius(7), s.Background(p.SurfaceSub)).Children(func() {
						if activeSpec.Homepage != "" {
							m.renderExplicitURLRow(p, "env-url-home-"+activeSpec.ID, i18n.T("t_env_url_homepage"), activeSpec.Homepage, i18n.Tf("t_env_url_homepage_title", i18n.Args{"name": activeSpec.Name}))
						}
						if activeSpec.RepoURL != "" && !strings.EqualFold(strings.TrimRight(activeSpec.RepoURL, "/"), strings.TrimRight(activeSpec.Homepage, "/")) {
							m.renderExplicitURLRow(p, "env-url-repo-"+activeSpec.ID, i18n.T("t_env_url_repo"), activeSpec.RepoURL, i18n.Tf("t_env_url_repo_title", i18n.Args{"name": activeSpec.Name}))
						}
					})
				})

				// 1.5 安装医生：检测 PowerShell 执行策略与冲突 Agent 环境变量并支持带快照一键修复
				m.renderEnvDoctorCard(p, curEnv, activeSpec.ID, rep)

				if len(pf.Methods) == 0 {

					ui.Row().Style(s.Padding(12, 14), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {

						ui.Text(i18n.T("t_env_preflight_no_methods")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
					})
					return
				}

				// 2. 安装方式选择芯片
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

					ui.Text(i18n.T("t_env_label_install_method")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
					for i, mt := range pf.Methods {
						lbl := localizedInstallMethodLabel(activeSpec.ID, mt.Method)
						if mt.Ready {
							lbl += " ✓"
						}
						uikit.RenderToggleChip(p, fmt.Sprintf("env-m-%s-%d", activeSpec.ID, i), lbl, i == methodIdx, func() {
							m.selectedMethod[activeSpec.ID] = i
							m.bodyRev.Bump()
						})

					}
				})

				curMethod := pf.Methods[methodIdx]

				// 3. 前置环境依赖体检明细卡

				ui.Column().Style(s.Padding(10, 14), s.Gap(6), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

						ui.Text(i18n.T("t_env_preflight_deps_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						if k.scanning {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_env_badge_scanning_short"))
						} else if curMethod.Ready {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_env_badge_deps_ready"))
						} else {
							uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_env_badge_deps_blocking", i18n.Args{"count": curMethod.MissingCount + curMethod.WarnCount}))
						}
					})

					if len(curMethod.Checks) == 0 {

						ui.Text(i18n.T("t_env_preflight_no_deps")).Style(s.FontSize(p.FS(12)), s.TextColor(p.Success))
					} else {
						for idx, chk := range curMethod.Checks {
							m.renderRequirementCheckRow(p, curEnv, activeSpec.ID, curMethod.Method.ID, fmt.Sprintf("%s-%d-%d", activeSpec.ID, methodIdx, idx), chk)
						}
					}
				})

				// 4. 一键安装 / 升级 / 验证操作卡

				ui.Column().Style(s.Padding(10, 14), s.Gap(7), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

						ui.Text(i18n.T("t_env_install_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))

						if curMethod.Method.VerifyCmd != "" {
							ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {

								ui.Text(i18n.T("t_env_install_verify_prefix")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))

								ui.Text(curMethod.Method.VerifyCmd).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
							})
						}
					})

					if notes := localizedInstallMethodNotes(activeSpec.ID, curMethod.Method); notes != "" {

						ui.Text(notes).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					}

					if curMethod.Method.Command != "" {

						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(9, 11), s.Radius(8), s.Background(p.CodeBg), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {

							ui.Text(curMethod.Method.Command).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1)).Direction(ui.LeftToRight)
							uikit.RenderCopyPillButton(p, "env-cmd-"+activeSpec.ID, i18n.T("t_env_btn_copy_cmd"), i18n.Tf("t_env_copy_install_cmd", i18n.Args{"name": activeSpec.Name}), curMethod.Method.Command, m.copyToClipboard)
						})

						ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
							actLabel := i18n.T("t_env_btn_install_embedded")
							actCmd := curMethod.Method.Command
							if pf.CLIInstalled && curMethod.Method.UpgradeCmd != "" {
								actLabel = i18n.T("t_env_btn_upgrade_embedded")
								actCmd = curMethod.Method.UpgradeCmd
							}
							uikit.RenderPrimaryAction(p, "env-run-emb-"+activeSpec.ID, uikit.IconTerminal, actLabel, func() {
								m.runInstallCommandInTerminal(i18n.Tf("t_env_term_install_title", i18n.Args{"name": activeSpec.Name}), actCmd, curEnv, false)
							})

							uikit.RenderPillButton(p, "env-run-ext-"+activeSpec.ID, uikit.IconExternalLink, i18n.T("t_env_btn_install_external"), false, func() {
								m.runInstallCommandInTerminal(i18n.Tf("t_env_term_install_title", i18n.Args{"name": activeSpec.Name}), actCmd, curEnv, true)
							})

							if pf.CLIInstalled && curMethod.Method.Command != actCmd {
								uikit.RenderPillButton(p, "env-reinst-"+activeSpec.ID, uikit.IconDownload, i18n.T("t_env_btn_reinstall"), false, func() {
									m.runInstallCommandInTerminal(i18n.Tf("t_env_term_reinstall_title", i18n.Args{"name": activeSpec.Name}), curMethod.Method.Command, curEnv, false)
								})

							}
							uikit.RenderPillButton(p, "env-rescan-"+activeSpec.ID, uikit.IconRefresh, i18n.T("t_env_btn_rescan_after"), false, func() {
								m.ScanEnvAsync(curEnv, true)
							})

						})
					} else if curMethod.Method.DownloadURL != "" {
						ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
							uikit.RenderPrimaryAction(p, "env-dl-"+activeSpec.ID, uikit.IconDownload, i18n.T("t_env_btn_open_download"), func() {
								m.openExternalURL(i18n.Tf("t_env_url_download_title", i18n.Args{"name": activeSpec.Name}), curMethod.Method.DownloadURL)
							})

							uikit.RenderCopyPillButton(p, "env-dl-cp-"+activeSpec.ID, i18n.T("t_env_btn_copy_download_url"), i18n.Tf("t_env_copy_download_url", i18n.Args{"name": activeSpec.Name}), curMethod.Method.DownloadURL, m.copyToClipboard)
						})
					}
				})
			})
			})
		})
	})
}

func (m *Module) renderExplicitURLRow(p uikit.Palette, key, badgeLabel, rawURL, toastTitle string) {
	ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

		ui.Text(badgeLabel).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
		linkBtn := ui.ButtonBase().Key(key).Group().Style(
			s.Grow(1), s.MinWidth(0), s.Height(21), s.Padding(0, 4), s.Radius(5), s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.AccentSoft)),
		).Label(i18n.Tf("t_supported_url_open_a11y", i18n.Args{"title": toastTitle, "url": rawURL}))
		linkBtn.Children(func() {

			ui.Text(rawURL).Style(
				s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
				s.TextColor(p.Accent), s.GroupHover(s.TextColor(p.AccentHover)),
				s.Grow(1), s.SingleLine(true),
			).Direction(ui.LeftToRight)

			ui.Icon(uikit.IconExternalLink).Style(
				uikit.SizeAttr(9.5, 9.5),
				s.TextColor(p.Accent), s.GroupHover(s.TextColor(p.AccentHover)),
				s.NoShrink(true),
			)
		})
		linkBtn.OnClick(uikit.Action(func() {
			m.openExternalURL(toastTitle, rawURL)
		}))
		uikit.RenderCopyIconButton(p, key+"-cp", i18n.Tf("t_supported_copy_link_label", i18n.Args{"title": toastTitle}), rawURL, m.copyToClipboard)
	})
}

func (m *Module) renderRequirementCheckRow(p uikit.Palette, curEnv envscan.Environment, agentID, methodID, key string, chk envmgr.RequirementCheck) {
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

	ui.Row().Key("req-"+key).Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(9), s.Radius(8), s.Background(bg), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {

		ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(99), s.Background(badgeFg), s.NoShrink(true))
		m.renderEnvToolIcon(p, chk.Req.ToolID, reqLabel, "", chk.FixURL, chk.DetectedPath, 20)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

				ui.Text(reqLabel).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
				uikit.RenderBadge(p, badgeBg, badgeFg, badgeTxt)
				if chk.Req.Optional {
					uikit.RenderTinyTag(p, p.Card, p.TextMuted, i18n.T("t_env_req_optional"))
				}

				ui.Text(chk.Message).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
			})

			if chk.DetectedPath != "" {

				ui.Text(chk.DetectedPath).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
			} else if reqReason != "" {

				ui.Text(i18n.Tf("t_env_req_reason", i18n.Args{"reason": reqReason})).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
			}
		})

		if !chk.Satisfied {
			ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center)).Children(func() {
				if chk.FixCommand != "" && !strings.HasPrefix(chk.FixCommand, "ms-windows-store://") {
					uikit.RenderPillButton(p, "fix-run-"+key, uikit.IconTerminal, i18n.T("t_env_btn_term_install"), true, func() {
						m.runInstallCommandInTerminal(i18n.Tf("t_env_term_install_dep_title", i18n.Args{"name": reqLabel}), chk.FixCommand, curEnv, false)
					})

					uikit.RenderCopyIconButton(p, "fix-cp-"+key, i18n.T("t_env_copy_dep_cmd"), chk.FixCommand, m.copyToClipboard)
				}
				if chk.FixURL != "" {
					uikit.RenderIconButton(p, "fix-url-"+key, uikit.IconExternalLink, i18n.T("t_env_btn_open_download"), false, func() {
						m.openExternalURL(i18n.Tf("t_env_url_homepage_title", i18n.Args{"name": reqLabel}), chk.FixURL)
					})

				}
			})
		}
	})
}

type envToolsKey struct {
	rev       uint64
	filter    string
	query     string
	scanning  bool
	toolCount int
	cliCount  int
	docBusy   bool
	docLen    int
	locale    string
}

// 页签 1：核心运行时、包管理器与 Agent CLI 全量扫描列表
func (m *Module) renderEnvToolsTab(p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport, _ bool) {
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
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(10)).Children(func() {
				if sk.scanning {
					ui.Box().Style(s.Width(480), s.MaxWidth(640)).Children(func() {
						uikit.RenderBusyLoadingCard(p, "env-tools-scan", i18n.T("t_env_badge_scanning"), i18n.T("t_env_tools_scanning"), "", "", false, 0, "", nil)
					})
				} else {
					uikit.RenderPrimaryAction(p, "env-tools-scan-now", uikit.IconRefresh, i18n.T("t_env_btn_scan_now"), func() {
						m.ScanEnvAsync(curEnv, true)
					})
				}
			})
		})
		return
	}

	toolsKey := func() envToolsKey {
		m.bodyRev.Track()
		m.headerRev.Track()
		uikit.TrackQuery()
		curRep, _ := m.currentEnvReport()
		tc, cc := 0, 0
		if curRep != nil {
			tc = len(curRep.Tools)
			cc = len(curRep.AgentCLIs)
		}
		return envToolsKey{
			rev:       m.bodyRev.Peek(),
			filter:    m.toolFilter,
			query:     m.moduleQuery(),
			scanning:  m.scanning[curEnv.ID],
			toolCount: tc,
			cliCount:  cc,
			docBusy:   m.doctor.Busy || m.doctor.Fixing,
			docLen:    len(m.doctor.Report.Checks),
			locale:    i18n.Active(),
		}
	}

	collectItems := func(filter, q string) (*envmgr.EnvReport, []envmgr.ToolInfo, []envmgr.ToolInfo) {
		curRep, _ := m.currentEnvReport()
		if curRep == nil {
			return nil, nil, nil
		}
		allItems := make([]envmgr.ToolInfo, 0, len(curRep.Tools)+len(curRep.AgentCLIs))
		allItems = append(allItems, curRep.Tools...)
		allItems = append(allItems, curRep.AgentCLIs...)
		return curRep, allItems, filterEnvTools(allItems, filter, q)
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		ui.DynamicOn(toolsKey, func(tk envToolsKey) {
			_, allItems, filtered := collectItems(tk.filter, tk.query)
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.NoShrink(true)).Children(func() {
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
					chID := ch.id
					uikit.RenderToggleChip(p, "envtf-"+chID, ch.label, m.toolFilter == chID, func() {
						m.toolFilter = chID
						m.bodyRev.Bump()
					})
				}
				ui.Spacer()
				ui.Text(i18n.Tf("t_env_tools_showing_count", i18n.Args{"count": len(filtered)})).Style(s.FontSize(p.FS(11.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))
			})
		})

		// ScrollView 永久挂载在 DynamicOn 外部，筛选/刷新不重置滚动位置
		ui.ScrollView().Key("env-tools-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Selectable().Style(s.Gap(6), s.Padding(0, 2, 14, 0)).Children(func() {
				ui.DynamicOn(toolsKey, func(tk envToolsKey) {
					curRep, _, filtered := collectItems(tk.filter, tk.query)
					if curRep == nil {
						return
					}
					m.renderEnvDoctorCard(p, curEnv, firstNonEmpty(m.selectedAgentID, "claude"), curRep)
					for _, t := range filtered {
						m.renderEnvToolRow(p, curEnv, curRep, t)
					}
				})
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

func (m *Module) renderEnvToolRow(p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport, t envmgr.ToolInfo) {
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

	row := ui.Row().Key("envtool-"+t.ID).Style(
		s.Width(s.Fill), s.Padding(8, 12), s.Gap(10), s.Radius(9), s.Align(s.Center),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
	)
	row.Children(func() {

		ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(99), s.Background(statusFg), s.NoShrink(true))
		m.renderEnvToolIcon(p, t.ID, t.Name, t.AgentID, "", t.Path, 24)

		ui.Column().Style(s.Width(m.kvLabelWidth(155, 178)), s.NoShrink(true), s.Gap(1)).Children(func() {

			ui.Text(t.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))

			ui.Text(envToolCategoryLabel(t.Category)+" · "+t.Command).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
		})
		uikit.RenderBadge(p, statusBg, statusFg, statusTxt)

		rtJump, gmJump := envmgr.ToolToRuntimeAndManager(t.ID)
		if t.Installed && t.Category == "runtime" && rtJump != "" {
			if mgr := shortRuntimeManagerLabel(runtimeManagerForID(rep, rtJump)); mgr != "" {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_env_versions_managed_by", i18n.Args{"mgr": mgr}))
			}
		}

		verText := "-"
		if t.Version != "" {
			verText = "v" + t.Version
		}

		ui.Text(verText).Style(s.Width(92), s.NoShrink(true), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)

		pathOrHint := t.Path
		if pathOrHint == "" {
			pathOrHint = firstNonEmpty(t.Detail, installCmd, i18n.T("t_env_tools_no_binary"))
		}

		pathTxt := ui.Text(pathOrHint).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true))
		if t.Path != "" || (t.Detail == "" && installCmd != "") {
			pathTxt.Direction(ui.LeftToRight)
		}

		if t.Path != "" {
			if curEnv.Kind == envscan.KindWindows {
				uikit.RenderIconButton(p, "toolopen-"+t.ID, uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
					m.openLocalPathInExplorer(t.Path)
				})

			}
			uikit.RenderCopyIconButton(p, "toolp-"+t.ID, i18n.Tf("t_env_copy_tool_path", i18n.Args{"name": t.Name}), t.Path, m.copyToClipboard)
		}
		if t.Installed && t.Category == "pkgmgr" && gmJump != "" {
			uikit.RenderPillButton(p, "tool-gpkg-"+t.ID, uikit.IconGrid, i18n.T("t_env_gpkg_btn_manage"), false, func() {
				m.OpenRuntimeGlobalPackages(rtJump, gmJump)
			})

		} else if t.Installed && rtJump != "" {
			uikit.RenderPillButton(p, "tool-rt-"+t.ID, uikit.IconLayers, i18n.T("t_env_tools_btn_manage_versions"), false, func() {
				m.OpenRuntimeVersions(rtJump)
			})

		}
		if t.AgentID != "" && !t.Installed {
			uikit.RenderPillButton(p, "tool-pf-"+t.ID, uikit.IconSparkle, i18n.T("t_env_btn_preflight"), false, func() {
				m.OpenAgentDoctor(t.AgentID)
			})

		} else if !t.Installed && t.Status != envmgr.ToolStatusUnknown && installCmd != "" && !strings.HasPrefix(installCmd, "ms-windows-store://") {
			uikit.RenderPillButton(p, "tool-ins-"+t.ID, uikit.IconTerminal, i18n.T("t_env_btn_term_install"), false, func() {
				m.runInstallCommandInTerminal(i18n.Tf("t_env_term_install_title", i18n.Args{"name": t.Name}), installCmd, curEnv, false)
			})

		}
		if t.DownloadURL != "" {
			uikit.RenderIconButton(p, "tool-url-"+t.ID, uikit.IconExternalLink, i18n.T("t_env_btn_open_site_tip"), false, func() {
				m.openExternalURL(t.Name, t.DownloadURL)
			})

		}
	})
}

type envMirrorKey struct {
	rev        uint64
	headerRev  uint64
	npmReg     string
	mirrorCnt  int
	proxyEff   string
	proxyWarn  string
	pathCount  int
	diagCount  int
	locale     string
}

// 页签 2：代理配置、npm/多生态镜像源一键切换与 Windows 用户 PATH 安全修复
func (m *Module) renderEnvPathAndMirrorTab(p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport) {
	if m.proxyDraft == "" {
		if rep != nil && rep.Proxy.EffectiveProxy != "" {
			m.proxyDraft = rep.Proxy.EffectiveProxy
		} else {
			m.proxyDraft = "http://127.0.0.1:7897"
		}
	}
	mirrorKey := func() envMirrorKey {
		m.bodyRev.Track()
		m.headerRev.Track()
		curRep, _ := m.currentEnvReport()
		k := envMirrorKey{
			rev:       m.bodyRev.Peek(),
			headerRev: m.headerRev.Peek(),
			locale:    i18n.Active(),
		}
		if curRep != nil {
			k.npmReg = curRep.NpmRegistry
			k.mirrorCnt = len(curRep.Mirrors)
			k.proxyEff = curRep.Proxy.EffectiveProxy
			k.proxyWarn = curRep.Proxy.Warning
			k.pathCount = len(curRep.PathEntries)
			k.diagCount = len(curRep.PathDiags)
		}
		return k
	}

	ui.ScrollView().Key("env-mirror-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(12), s.Padding(0, 2, 16, 0)).Children(func() {
			// 卡片 1：npm 镜像源管理（输入框永久挂载在 DynamicOn 外部）
			ui.Column().Style(s.Padding(13, 16), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.DynamicOn(mirrorKey, func(mk envMirrorKey) {
					curRep, _ := m.currentEnvReport()
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						m.renderEnvToolIcon(p, "npm", "npm", "", "", "", 20)
						ui.Text(i18n.T("t_env_mirror_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						curReg := i18n.T("t_env_mirror_npm_missing")
						hasReg := curRep != nil && curRep.NpmRegistry != ""
						if hasReg {
							curReg = curRep.NpmRegistry
						}
						if hasReg {
							ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, curReg)
							})
						} else {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, curReg)
						}
					})

					ui.Text(i18n.T("t_env_mirror_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

					orderedRegs := orderedNpmRegistries(i18n.PreferChineseRegion(m.effectiveLocale()))
					activeHint := ""
					ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
						for _, preset := range orderedRegs {
							pr := preset
							lbl := i18n.Lookup("t_envmgr_npm_reg_"+pr.ID+"_label", pr.Label)
							hint := i18n.Lookup("t_envmgr_npm_reg_"+pr.ID+"_hint", pr.Hint)
							isCurrent := curRep != nil && strings.EqualFold(strings.TrimRight(curRep.NpmRegistry, "/"), strings.TrimRight(pr.URL, "/"))
							if isCurrent && hint != "" {
								activeHint = hint
							}
							uikit.RenderPillButton(p, "npmreg-"+pr.ID, uikit.IconSwitch, lbl, isCurrent, func() {
								m.SwitchNpmRegistryAsync(curEnv, pr.URL, lbl)
							})
						}
					})
					if activeHint == "" && len(orderedRegs) > 0 {
						activeHint = i18n.Lookup("t_envmgr_npm_reg_"+orderedRegs[0].ID+"_hint", orderedRegs[0].Hint)
					}
					if activeHint != "" {
						ui.Text(activeHint).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
					}
				})

				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					box := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
					box.Children(func() {
						ui.TextInputBase(uikit.BindString(&m.npmRegDraft)).
							Placeholder(i18n.T("t_env_mirror_placeholder")).Key("env-npmreg-input").
							Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
							Label(i18n.T("t_env_mirror_input_a11y"))
					})
					uikit.RenderPrimaryAction(p, "env-npmreg-apply", uikit.IconCheck, i18n.T("t_env_mirror_btn_apply"), func() {
						m.SwitchNpmRegistryAsync(curEnv, m.npmRegDraft, i18n.T("t_env_mirror_custom_name"))
					})
				})
			})

			// 卡片 1.5：Go / Python pip / uv / Rustup 多生态镜像源一键切换
			ui.DynamicOn(mirrorKey, func(mk envMirrorKey) {
				curRep, _ := m.currentEnvReport()
				if curRep == nil || len(curRep.Mirrors) <= 1 {
					return
				}
				ui.Column().Style(s.Padding(13, 16), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_env_eco_mirror_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
					})

					ui.Text(i18n.T("t_env_eco_mirror_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

					for _, eco := range curRep.Mirrors {
						if eco.EcoID == "npm" {
							continue
						}
						e := eco
						ui.Column().Key("eco-"+e.EcoID).Style(s.Padding(9, 12), s.Gap(6), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
								m.renderEnvToolIcon(p, e.EcoID, e.Name, "", "", "", 18)
								ui.Text(e.Name).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
								if !e.Available {
									uikit.RenderTinyTag(p, p.Card, p.TextMuted, i18n.T("t_env_tag_not_installed"))
								}
								cur := e.CurrentURL
								if cur == "" {
									cur = i18n.T("t_env_eco_mirror_default_unset")
								}
								ui.Spacer()
								ui.Text(cur).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
							})
							ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
								for _, pr := range e.Presets {
									preset := pr
									lbl := i18n.Lookup("t_envmgr_eco_mirror_"+preset.ID+"_label", preset.Label)
									isCur := e.CurrentURL != "" && strings.EqualFold(strings.TrimRight(e.CurrentURL, "/"), strings.TrimRight(preset.URL, "/"))
									uikit.RenderPillButton(p, "ecom-"+e.EcoID+"-"+preset.ID, uikit.IconSwitch, lbl, isCur, func() {
										m.SwitchEcoMirrorAsync(curEnv, e.EcoID, preset.URL, lbl)
									})
								}
							})
						})
					}
				})
			})

			// 卡片 2：代理态势与终端一键注入脚本（输入框永久挂载在 DynamicOn 外部）
			ui.Column().Style(s.Padding(13, 16), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.DynamicOn(mirrorKey, func(mk envMirrorKey) {
					curRep, _ := m.currentEnvReport()
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconNetwork).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Cyan), s.NoShrink(true))
						ui.Text(i18n.T("t_env_proxy_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						if curRep != nil && curRep.Proxy.EffectiveProxy != "" {
							ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
								uikit.RenderBadge(p, p.CyanSoft, p.Cyan, envmgr.RedactProxyURL(curRep.Proxy.EffectiveProxy))
							})
						} else {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_env_proxy_none_badge"))
						}
					})

					if curRep != nil && curRep.Proxy.Warning != "" {
						ui.Row().Style(s.Padding(8, 10), s.Gap(7), s.Radius(7), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.32)), s.Align(s.Center)).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Warning), s.NoShrink(true))
							ui.Text(curRep.Proxy.Warning).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
						})
					}
				})

				proxySig := uikit.BindString(&m.proxyDraft)
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_env_proxy_target_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
					box := ui.Row().Style(s.Grow(1), s.MinWidth(200), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
					box.Children(func() {
						ui.TextInputBase(proxySig).
							Placeholder(i18n.T("t_env_proxy_placeholder")).Key("env-proxy-draft").
							Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
							Label(i18n.T("t_env_proxy_input_a11y"))
					})
					uikit.RenderPillButton(p, "env-proxy-term", uikit.IconTerminal, i18n.T("t_env_proxy_btn_open_term"), true, func() {
						scripts := envmgr.BuildProxyScripts(m.proxyDraft)
						cmd := scripts.PowerShellSet
						if curEnv.Kind != envscan.KindWindows {
							cmd = scripts.BashSet
						}
						m.runInstallCommandInTerminal(i18n.Tf("t_env_term_proxy_title", i18n.Args{"url": scripts.ProxyURL}), cmd, curEnv, false)
					})
				})

				ui.DynamicOn(proxySig.Get, func(draft string) {
					scripts := envmgr.BuildProxyScripts(draft)
					m.renderScriptCopyRow(p, "ps-set", i18n.T("t_env_proxy_ps_set"), scripts.PowerShellSet)
					m.renderScriptCopyRow(p, "ps-unset", i18n.T("t_env_proxy_ps_unset"), scripts.PowerShellUnset)
					m.renderScriptCopyRow(p, "bash-set", i18n.T("t_env_proxy_bash_set"), scripts.BashSet)
					m.renderScriptCopyRow(p, "cmd-set", i18n.T("t_env_proxy_cmd_set"), scripts.CMDSet)
				})
			})

			// 卡片 3：关键工具目录 PATH 健康体检与 Windows 一键安全写入
			ui.DynamicOn(mirrorKey, func(mk envMirrorKey) {
				curRep, _ := m.currentEnvReport()
				ui.Column().Style(s.Padding(13, 16), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(i18n.T("t_env_path_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						if curRep != nil {
							ui.Text(i18n.Tf("t_env_path_entry_count", i18n.Args{"count": len(curRep.PathEntries)})).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))
						}
					})

					ui.Text(i18n.T("t_env_path_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

					if curRep == nil || len(curRep.PathDiags) == 0 {
						ui.Text(i18n.T("t_env_path_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
					} else {
						for _, pd := range curRep.PathDiags {
							m.renderPathDiagRow(p, curEnv, pd)
						}
					}
				})
			})
		})
	})
}

func (m *Module) renderScriptCopyRow(p uikit.Palette, key, label, cmd string) {

	ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Padding(6, 9), s.Radius(7), s.Background(p.SurfaceSub)).Children(func() {

		ui.Text(label).Style(s.Width(m.kvLabelWidth(138, 168)), s.NoShrink(true), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.SingleLine(true))

		ui.Text(cmd).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
		uikit.RenderCopyPillButton(p, "pscr-"+key, i18n.T("t_env_btn_copy"), label, cmd, m.copyToClipboard)
	})
}

func (m *Module) renderPathDiagRow(p uikit.Palette, curEnv envscan.Environment, pd envmgr.PathDiagnostic) {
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

	ui.Row().Key("pdiag-"+pd.ID).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(10), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {

		ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(99), s.Background(badgeFg), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

				ui.Text(pdLabel).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
				uikit.RenderBadge(p, badgeBg, badgeFg, badgeTxt)
			})

			ui.Text(pd.Dir).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
			if pdHint != "" {

				ui.Text(pdHint).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
			}
		})
		uikit.RenderCopyIconButton(p, "pdiag-cp-"+pd.ID, i18n.T("t_env_copy_dir_path"), pd.Dir, m.copyToClipboard)
		if curEnv.Kind == envscan.KindWindows && pd.CanAutoFix {
			uikit.RenderPrimaryAction(p, "pdiag-fix-"+pd.ID, uikit.IconPlus, i18n.T("t_env_path_btn_append"), func() {
				m.RequestAppendUserPath(pd.Dir, pdLabel)
			})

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
