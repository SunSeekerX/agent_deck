package ui

import (
	"fmt"
	"runtime"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/kit/uistore"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func selectionFingerprint(sel *uistore.SelectionSet, visible []string) uint64 {
	if sel == nil || sel.Count() == 0 {
		return 0
	}
	h := uint64(sel.Count())*0x9e3779b97f4a7c15 ^ 0xcbf29ce484222325
	for i, id := range visible {
		if sel.Has(id) {
			var x uint64 = 14695981039346656037
			for j := 0; j < len(id); j++ {
				x ^= uint64(id[j])
				x *= 1099511628211
			}
			h ^= x + uint64(i+1)*0x517cc1b727220a95
		}
	}
	return h
}

func devProcsFingerprint(list []sysnet.DevProcessStat) uint64 {
	if len(list) == 0 {
		return 0
	}
	limit := len(list)
	if limit > 8 {
		limit = 8
	}
	var h uint64 = uint64(limit)*0x9e3779b97f4a7c15 ^ 0xcbf29ce484222325
	for i := 0; i < limit; i++ {
		dp := list[i]
		for j := 0; j < len(dp.Category); j++ {
			h ^= uint64(dp.Category[j])
			h *= 1099511628211
		}
		h ^= uint64(dp.Count)*0x517cc1b727220a95 ^ uint64(int(dp.MemoryMB/8))*0x94d049bb133111eb
	}
	return h
}

type sysNetPortsToolbarKey struct {
	portsVer    uint64
	portFilter  string
	includeWSL  bool
	scanning    bool
	scannedAtNs int64
	selHash     uint64
	portSearch  string
	query       string
	locale      string
}

type sysNetPortsListKey struct {
	portsVer     uint64
	scanning     bool
	portsLen     int
	portFilter   string
	portSearch   string
	query        string
	selHash      uint64
	killBusyPID  int
	batchKilling bool
	privacyMask  bool
	locale       string
}

type sysNetPortsSelBarKey struct {
	portsVer     uint64
	selCount     int
	selHash      uint64
	batchKilling bool
	portFilter   string
	portSearch   string
	query        string
	locale       string
}

type sysNetHostsHeaderKey struct {
	hostsVer      uint64
	loading       bool
	applying      bool
	addingNew     bool
	dirty         bool
	conflictsLen  int
	lastAppliedNs int64
	hostsErr      string
	hostsPath     string
	locale        string
	privacyMask   bool
}

type sysNetHostsListKey struct {
	hostsVer    uint64
	selectedID  string
	profilesLen int
	baseLen     int
	locale      string
}

type sysNetHostsRightHeaderKey struct {
	hostsVer   uint64
	selectedID string
	dirty      bool
	saving     bool
	locale     string
}

type sysNetHostsParsedKey struct {
	hostsVer     uint64
	selectedID   string
	conflictsLen int
	privacyMask  bool
	locale       string
}

type sysNetProxyHeaderKey struct {
	proxyVer  uint64
	loaded    bool
	loading   bool
	saving    bool
	supported bool
	enabled   bool
	server    string
	locale    string
}

type sysNetAdaptersKey struct {
	adaptersVer uint64
	loading     bool
	toggleBusy  bool
	filter      string
	selHash     uint64
	privacyMask bool
	locale      string
}

// --- Tab 2: 本机端口与开发进程管理器 ---

func (m *Module) renderSysNetPortsTab(p uikit.Palette) {
	m.ensureSysNetPortsLoaded(false)
	st := m.ensureSysNetUI()

	computePortsView := func() (cntAll, cntWin, cntWSL, cntPub int, filtered []sysnet.ListeningPort, selectablePortKeys []string) {
		for _, item := range st.Ports {
			cntAll++
			if item.Env == "wsl" {
				cntWSL++
			} else {
				cntWin++
			}
			if item.ExposedPublic {
				cntPub++
			}
		}

		rawQ := strings.TrimSpace(st.PortSearch)
		if rawQ == "" && m.host != nil && m.host.ActiveModule() == host.ModuleNetwork {
			rawQ = strings.TrimSpace(m.host.Query())
		}
		q := strings.ToLower(rawQ)

		filtered = make([]sysnet.ListeningPort, 0, len(st.Ports))
		selectablePortKeys = make([]string, 0, len(st.Ports))
		for _, item := range st.Ports {
			switch st.PortFilter {
			case "windows":
				if item.Env == "wsl" {
					continue
				}
			case "wsl":
				if item.Env != "wsl" {
					continue
				}
			case "public":
				if !item.ExposedPublic {
					continue
				}
			}
			if q != "" {
				hay := strings.ToLower(fmt.Sprintf("%d :%d %s %s %s %d %s %s %s",
					item.Port, item.Port, item.Protocol, item.Address, item.ProcessName,
					item.PID, item.ExePath, item.Env, item.Distro))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			filtered = append(filtered, item)
			if !item.Protected {
				selectablePortKeys = append(selectablePortKeys, portSelectionKey(item))
			}
		}
		return cntAll, cntWin, cntWSL, cntPub, filtered, selectablePortKeys
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(9)).Children(func() {
		// 1. 本机性能与高占用开发进程概览条（零重建：CPU/内存/GPU 读数与进度条均纯函数绑定）
		m.renderSysNetPerfStrip(p, st)

		// 2. 搜索、筛选与操作控制条（搜索输入框保持独立挂载，实时过滤不丢焦点）
		ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(9, 13), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				// 快速过滤搜索框
				searchBox := ui.Row().Style(s.Grow(1), s.MinWidth(220), s.MaxWidth(420), s.Height(29), s.Padding(0, 9), s.Gap(6), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center))
				searchBox.Children(func() {
					ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(13, 13), s.TextColor(p.TextMuted), s.NoShrink(true))

					searchSig := bindSyncedStringOn(&m.sysnetRev, &st.PortSearch, func(_ string) {
						m.sysnetRev.Bump()
					})
					ui.TextInputBase(searchSig).
						Placeholder(i18n.T("t_sysnet_ports_search_placeholder")).
						Key("sn-port-search").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.TextColor(p.Text)).
						Label(i18n.T("t_sysnet_ports_search_a11y"))

					ui.Show(func() bool {
						m.sysnetRev.Track()
						return st.PortSearch != ""
					}, func() {
						clr := ui.ButtonBase().Key("sn-port-search-clr").Style(
							uikit.SizeAttr(18, 18), s.Radius(99), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
							s.Hover(s.Background(p.SurfaceSub)),
						).Label(i18n.T("t_common_clear"))
						clr.Children(func() {
							ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.TextMuted))
						})
						clr.OnClick(uikit.Action(func() {
							st.PortSearch = ""
							m.sysnetRev.Bump()
						}))
					})
				})

				ui.DynamicOn(func() sysNetPortsToolbarKey {
					m.sysnetRev.Track()
					uikit.TrackQuery()
					_, _, _, _, _, selectablePortKeys := computePortsView()
					q := ""
					if m.host != nil && m.host.ActiveModule() == host.ModuleNetwork {
						q = strings.TrimSpace(m.host.Query())
					}
					return sysNetPortsToolbarKey{
						portsVer:    st.PortsVer,
						portFilter:  st.PortFilter,
						includeWSL:  st.PortsIncludeWSL,
						scanning:    st.PortsScanning,
						scannedAtNs: st.PortsScannedAt.UnixNano(),
						selHash:     selectionFingerprint(&st.SelectedPorts, selectablePortKeys),
						portSearch:  st.PortSearch,
						query:       q,
						locale:      m.effectiveLocale(),
					}
				}, func(k sysNetPortsToolbarKey) {
					cntAll, cntWin, cntWSL, cntPub, _, selectablePortKeys := computePortsView()

					uikit.RenderToggleChip(p, "sn-pf-all", i18n.Tf("t_sysnet_ports_filter_all", i18n.Args{"count": cntAll}), k.portFilter == "all", func() {
						st.PortFilter = "all"
						m.sysnetRev.Bump()
					})

					uikit.RenderToggleChip(p, "sn-pf-win", i18n.Tf("t_sysnet_ports_filter_win", i18n.Args{"count": cntWin}), k.portFilter == "windows", func() {
						st.PortFilter = "windows"
						m.sysnetRev.Bump()
					})

					uikit.RenderToggleChip(p, "sn-pf-wsl", i18n.Tf("t_sysnet_ports_filter_wsl", i18n.Args{"count": cntWSL}), k.portFilter == "wsl", func() {
						st.PortFilter = "wsl"
						m.sysnetRev.Bump()
					})

					uikit.RenderToggleChip(p, "sn-pf-pub", i18n.Tf("t_sysnet_ports_filter_public", i18n.Args{"count": cntPub}), k.portFilter == "public", func() {
						st.PortFilter = "public"
						m.sysnetRev.Bump()
					})

					ui.Spacer()

					uikit.RenderSelectAllChip(p, "sn-ports-sel-all", &st.SelectedPorts, selectablePortKeys)
					uikit.RenderToggleChip(p, "sn-pf-inc-wsl", i18n.T("t_sysnet_ports_toggle_wsl"), k.includeWSL, func() {
						st.PortsIncludeWSL = !st.PortsIncludeWSL
						m.ensureSysNetPortsLoaded(true)
					})

					if !st.PortsScannedAt.IsZero() && !k.scanning {
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_sysnet_updated_at", i18n.Args{"time": m.formatNetworkSnapshotTime(st.PortsScannedAt)}))
					}
					refLbl := i18n.T("t_sysnet_btn_refresh")
					if k.scanning {
						refLbl = i18n.T("t_sysnet_btn_scanning")
					}
					uikit.RenderPrimaryAction(p, "sn-ports-refresh", uikit.IconRefresh, refLbl, func() {
						if !st.PortsScanning {
							m.ensureSysNetPortsLoaded(true)
						} else {
							uikit.MarkScopedUpdate()
						}
					})
				})
			})

			ui.Show(func() bool {
				m.sysnetRev.Track()
				return st.PortsErr != ""
			}, func() {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(func() string {
						m.sysnetRev.Track()
						return st.PortsErr
					}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
			})
		})

		// 3. 监听端口高密度明细列表（ScrollView 挂载在 DynamicOn 外部，永不因刷新或勾选项滚回顶部）
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(func() sysNetPortsListKey {
				m.sysnetRev.Track()
				uikit.TrackQuery()
				_, _, _, _, _, selectablePortKeys := computePortsView()
				q := ""
				if m.host != nil && m.host.ActiveModule() == host.ModuleNetwork {
					q = strings.TrimSpace(m.host.Query())
				}
				return sysNetPortsListKey{
					portsVer:     st.PortsVer,
					scanning:     st.PortsScanning,
					portsLen:     len(st.Ports),
					portFilter:   st.PortFilter,
					portSearch:   st.PortSearch,
					query:        q,
					selHash:      selectionFingerprint(&st.SelectedPorts, selectablePortKeys),
					killBusyPID:  st.KillBusyPID,
					batchKilling: st.PortsBatchKilling,
					privacyMask:  m.privacyMask(),
					locale:       m.effectiveLocale(),
				}
			}, func(k sysNetPortsListKey) {
				_, _, _, _, filtered, _ := computePortsView()

				if k.scanning && k.portsLen == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(36, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(28, 28), s.TextColor(p.Accent))
						ui.Text(i18n.T("t_sysnet_ports_scanning_empty")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					})
					return
				}

				if len(filtered) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.Padding(36, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
						ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
						if k.portsLen == 0 {
							ui.Text(i18n.T("t_sysnet_ports_empty")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
						} else {
							ui.Text(i18n.T("t_sysnet_ports_empty_filtered")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
							uikit.RenderPillButton(p, "sn-ports-reset-filter", uikit.IconRefresh, i18n.T("t_sysnet_ports_btn_reset_filter"), false, func() {
								st.PortFilter = "all"
								st.PortSearch = ""
								m.sysnetRev.Bump()
							})
						}
					})
					return
				}

				ui.Column().Selectable().Style(s.Gap(6), s.Padding(0, 2, 14, 0)).Children(func() {
					for idx, port := range filtered {
						m.renderSysNetPortRow(p, st, idx, port)
					}
				})
			})
		})

		// 批量操作条独立于 ScrollView 底部渲染
		ui.DynamicOn(func() sysNetPortsSelBarKey {
			m.sysnetRev.Track()
			uikit.TrackQuery()
			_, _, _, _, _, selectablePortKeys := computePortsView()
			q := ""
			if m.host != nil && m.host.ActiveModule() == host.ModuleNetwork {
				q = strings.TrimSpace(m.host.Query())
			}
			return sysNetPortsSelBarKey{
				portsVer:     st.PortsVer,
				selCount:     st.SelectedPorts.Count(),
				selHash:      selectionFingerprint(&st.SelectedPorts, selectablePortKeys),
				batchKilling: st.PortsBatchKilling,
				portFilter:   st.PortFilter,
				portSearch:   st.PortSearch,
				query:        q,
				locale:       m.effectiveLocale(),
			}
		}, func(k sysNetPortsSelBarKey) {
			if k.selCount == 0 {
				return
			}
			_, _, _, _, _, selectablePortKeys := computePortsView()
			selPorts := m.selectedPortsList(st)
			uikit.RenderSelectionBar(p, "sn-ports-selbar", &st.SelectedPorts, selectablePortKeys, func() {
				uikit.RenderPillButton(p, "sn-ports-b-copy", uikit.IconCopy, i18n.T("t_sysnet_ports_btn_batch_copy"), false, func() {
					m.copySelectedPortAddrs()
				})

				if len(selPorts) > 0 {
					uikit.RenderDangerAction(p, "sn-ports-b-kill", uikit.IconStop, i18n.Tf("t_sysnet_ports_btn_batch_kill_n", i18n.Args{"count": len(selPorts)}), func() {
						if !st.PortsBatchKilling {
							m.requestKillSelectedPorts()
						} else {
							uikit.MarkScopedUpdate()
						}
					})
				}
			})
		})
	})
}

func (m *Module) renderSysNetPerfStrip(p uikit.Palette, st *sysNetUIState) {
	ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Wrap(true)).Children(func() {
			// 内存占用概览卡（零重建）
			memColFn := func() s.Color {
				m.sysnetRev.Track()
				if st.Perf.MemPercent >= 85 {
					return p.Danger
				}
				if st.Perf.MemPercent >= 70 {
					return p.Warning
				}
				return p.Accent
			}
			m.renderReactiveSysNetPerfGaugeBox(p, i18n.T("t_sysnet_perf_mem_title"),
				func() string {
					m.sysnetRev.Track()
					if st.PerfLoaded && st.Perf.MemTotalMB > 0 {
						return fmt.Sprintf("%.0f%%", st.Perf.MemPercent)
					}
					return "--"
				},
				func() string {
					m.sysnetRev.Track()
					if st.PerfLoaded && st.Perf.MemTotalMB > 0 {
						return fmt.Sprintf("%s / %s", formatMemoryMB(st.Perf.MemUsedMB), formatMemoryMB(st.Perf.MemTotalMB))
					}
					return i18n.T("t_sysnet_perf_collecting")
				},
				func() float32 {
					m.sysnetRev.Track()
					return float32(st.Perf.MemPercent / 100.0)
				},
				p.Accent, memColFn,
			)

			// CPU 与活跃进程概览卡（零重建）
			m.renderReactiveSysNetPerfGaugeBox(p, i18n.T("t_sysnet_perf_cpu_title"),
				func() string {
					m.sysnetRev.Track()
					if st.PerfLoaded {
						return fmt.Sprintf("%.1f%%", st.Perf.CPUPercent)
					}
					return "--"
				},
				func() string {
					m.sysnetRev.Track()
					if st.PerfLoaded {
						return i18n.Tf("t_sysnet_perf_cpu_sub", i18n.Args{
							"cores": st.Perf.CPUCores,
							"procs": st.Perf.TotalProcesses,
						})
					}
					return i18n.T("t_sysnet_perf_collecting")
				},
				func() float32 {
					m.sysnetRev.Track()
					return float32(st.Perf.CPUPercent / 100.0)
				},
				p.Cyan, nil,
			)

			// 可选 NVIDIA GPU 显存概览卡（零重建）
			ui.Show(func() bool {
				m.sysnetRev.Track()
				return st.PerfLoaded && st.Perf.GPU.Available
			}, func() {
				gpuColFn := func() s.Color {
					m.sysnetRev.Track()
					if st.Perf.GPU.TotalMB > 0 && (st.Perf.GPU.UsedMB/st.Perf.GPU.TotalMB)*100.0 >= 85 {
						return p.Danger
					}
					return p.Purple
				}
				m.renderReactiveSysNetPerfGaugeBox(p, i18n.T("t_sysnet_perf_gpu_title"),
					func() string {
						m.sysnetRev.Track()
						return fmt.Sprintf("%s / %s", formatMemoryMB(st.Perf.GPU.UsedMB), formatMemoryMB(st.Perf.GPU.TotalMB))
					},
					func() string {
						m.sysnetRev.Track()
						return fmt.Sprintf("%s · %.0f%% · %d°C", uikit.TruncateText(st.Perf.GPU.Name, 22), st.Perf.GPU.UtilPercent, st.Perf.GPU.TempC)
					},
					func() float32 {
						m.sysnetRev.Track()
						if st.Perf.GPU.TotalMB > 0 {
							return float32(st.Perf.GPU.UsedMB / st.Perf.GPU.TotalMB)
						}
						return 0
					},
					p.Purple, gpuColFn,
				)
			})
		})

		// 高占用开发进程聚合标签栏（仅开发进程指纹或搜索词变化时重建）
		ui.DynamicOn(func() struct {
			hash   uint64
			search string
			locale string
		} {
			m.sysnetRev.Track()
			return struct {
				hash   uint64
				search string
				locale string
			}{
				hash:   devProcsFingerprint(st.Perf.DevProcesses),
				search: strings.ToLower(strings.TrimSpace(st.PortSearch)),
				locale: m.effectiveLocale(),
			}
		}, func(k struct {
			hash   uint64
			search string
			locale string
		}) {
			if k.hash == 0 || len(st.Perf.DevProcesses) == 0 {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_sysnet_perf_dev_procs")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
				limit := len(st.Perf.DevProcesses)
				if limit > 8 {
					limit = 8
				}
				for i := 0; i < limit; i++ {
					dp := st.Perf.DevProcesses[i]
					active := strings.EqualFold(k.search, dp.Category)
					chipLbl := fmt.Sprintf("%s ×%d · %s", dp.Name, dp.Count, formatMemoryMB(dp.MemoryMB))
					uikit.RenderToggleChip(p, "sn-dp-"+dp.Category, chipLbl, active, func() {
						if active {
							st.PortSearch = ""
						} else {
							st.PortSearch = dp.Category
						}
						m.sysnetRev.Bump()
					})
				}
			})
		})
	})
}

func (m *Module) renderReactiveSysNetPerfGaugeBox(p uikit.Palette, title string, valueFn, subFn func() string, ratioFn func() float32, staticAccent s.Color, accentFn func() s.Color) {
	ui.Column().Style(s.Grow(1), s.MinWidth(190), s.Padding(8, 10), s.Gap(4), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text(title).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))
			textColAttr := s.TextColor(staticAccent)
			if accentFn != nil {
				textColAttr = s.TextColor(accentFn)
			}
			ui.Text(valueFn).Style(s.FontSize(p.FS(13)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.FontFeatures("tnum"), textColAttr, s.SingleLine(true)).Direction(ui.LeftToRight)
		})

		barBgAttr := s.Background(staticAccent)
		if accentFn != nil {
			barBgAttr = s.Background(accentFn)
		}
		ui.Box().Style(s.Width(s.Fill), s.Height(4.5), s.Radius(99), s.Background(p.Card), s.Overflow(s.Clip)).Children(func() {
			ui.Box().Style(s.Width(func() s.Length {
				return s.Percent(uikit.Clamp01Float32(ratioFn()) * 100)
			}), s.Height(s.Fill), s.Radius(99), barBgAttr)
		})

		ui.Text(subFn).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
	})
}

func (m *Module) renderSysNetPortRow(p uikit.Palette, st *sysNetUIState, idx int, port sysnet.ListeningPort) {
	rowKey := fmt.Sprintf("sn-port-%d-%s-%d-%d", idx, port.Env, port.Port, port.PID)
	selKey := portSelectionKey(port)
	checked := !port.Protected && st.SelectedPorts.Has(selKey)

	borderCol := p.Border
	var hoverAttr s.Attr
	if checked {
		borderCol = p.AccentBorder
	} else {
		hoverAttr = s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong))
	}
	row := ui.Row().Key(rowKey).Style(
		s.Width(s.Fill), s.Padding(8, 12), s.Gap(10), s.Radius(9), s.Align(s.Center),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(borderCol), hoverAttr,
	)
	row.Children(func() {
		uikit.RenderCheckbox(p, rowKey+"-chk", checked, port.Protected || st.PortsBatchKilling, fmt.Sprintf(":%d %s", port.Port, port.ProcessName), func() {
			st.SelectedPorts.Toggle(selKey)
			st.PortsVer++
			m.sysnetRev.Bump()
		})

		// 端口徽标
		portBg, portFg := p.AccentSoft, p.Accent
		if port.ExposedPublic {
			portBg, portFg = p.WarningSoft, p.Warning
		}

		ui.Box().Style(s.MinWidth(68), s.Padding(4, 8), s.Radius(7), s.Background(portBg), s.BorderWidth(1), s.BorderColor(portFg.Alpha(0.28)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {

			ui.Textf(":%d", port.Port).Style(s.FontSize(p.FS(12.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.FontFeatures("tnum"), s.TextColor(portFg), s.SingleLine(true))
		})

		// 协议 + 环境 + 暴露状态标签
		ui.Column().Style(s.Width(155), s.NoShrink(true), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, strings.ToUpper(port.Protocol))
				if port.Env == "wsl" {
					envLbl := "WSL"
					if port.Distro != "" {
						envLbl = "WSL · " + uikit.TruncateText(port.Distro, 12)
					}
					uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, envLbl)
				} else {
					uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "Windows")
				}
			})
			if port.ExposedPublic {
				uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_sysnet_ports_badge_public"))
			} else {
				uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_sysnet_ports_badge_local"))
			}
		})

		// 绑定地址
		dispAddr := m.maskIP(port.Address)
		bindText := fmt.Sprintf("%s:%d", dispAddr, port.Port)
		if strings.Contains(dispAddr, ":") {
			bindText = fmt.Sprintf("[%s]:%d", dispAddr, port.Port)
		}
		ui.Column().Style(s.Width(150), s.NoShrink(true), s.Gap(1)).Children(func() {

			ui.Text(bindText).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontFeatures("tnum"), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
			if port.State != "" {

				ui.Text(port.State).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})

		// 进程名 + PID + 路径
		procName := firstNonEmpty(port.ProcessName, i18n.T("t_sysnet_ports_unknown_proc"))
		ui.Column().Style(s.Grow(1), s.MinWidth(140), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

				ui.Text(procName).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
				ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("PID %d", port.PID))
				})
			})
			if port.ExePath != "" {

				ui.Text(m.maskPath(port.ExePath)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})

		// 操作按钮（全带文字标签）
		ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center)).Children(func() {
			connectAddr := sysnet.BuildConnectAddr(port)
			uikit.RenderPillButton(p, rowKey+"-cp-addr", uikit.IconCopy, i18n.T("t_sysnet_ports_btn_copy_addr"), false, func() {
				m.copyTextToClipboard(i18n.T("t_sysnet_ports_copy_addr_label"), connectAddr)
			})

			killCmd := sysnet.BuildKillCommand(port)
			if killCmd != "" {
				uikit.RenderPillButton(p, rowKey+"-cp-cmd", uikit.IconTerminal, i18n.T("t_sysnet_ports_btn_copy_cmd"), false, func() {
					m.copyTextToClipboard(i18n.T("t_sysnet_ports_copy_cmd_label"), killCmd)
				})

			}
			if port.Protected {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_ports_badge_protected"))
			} else {
				killLbl := i18n.T("t_sysnet_ports_btn_kill")
				if st.KillBusyPID == port.PID {
					killLbl = i18n.T("t_sysnet_ports_btn_killing")
				}
				uikit.RenderDangerAction(p, rowKey+"-kill", uikit.IconStop, killLbl, func() {
					if st.KillBusyPID == 0 && !st.PortsBatchKilling {
						m.requestKillListeningPort(port)
					}
				})
			}
		})
	})
}

// --- Tab 3: 可视化 Hosts 方案管理 ---

type hostsEditorMountKey struct {
	isBase    bool
	profileID string
	editorPtr *editor.State
}

func (m *Module) renderSysNetHostsTab(p uikit.Palette) {
	m.ensureSysNetHostsLoaded(false)
	st := m.ensureSysNetUI()

	resolveHostsSelection := func() (bool, *sysnet.HostsProfile, []sysnet.HostsMapping, string) {
		isBase := st.SelectedProfileID == sysNetHostsSystemBaseID
		var activeProf *sysnet.HostsProfile
		if !isBase {
			if idx := st.findHostsProfileIndex(st.SelectedProfileID); idx >= 0 {
				activeProf = &st.HostsProfiles[idx]
			} else {
				isBase = true
			}
		}
		if isBase {
			return true, nil, sysnet.ParseHostsLines(st.HostsSystemBase, "System Hosts", sysNetHostsSystemBaseID), i18n.T("t_sysnet_hosts_sys_base")
		}
		return false, activeProf, sysnet.ParseHostsLines(activeProf.Content, activeProf.Name, activeProf.ID), activeProf.Name
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(9)).Children(func() {
		// 1. 顶部 Hosts 控制台与一键应用工具栏 + 2. 重复域名冲突警示横幅
		ui.DynamicOn(func() sysNetHostsHeaderKey {
			m.sysnetRev.Track()
			return sysNetHostsHeaderKey{
				hostsVer:      st.HostsVer,
				loading:       st.HostsLoading,
				applying:      st.HostsApplying,
				addingNew:     st.HostsAddingNew,
				dirty:         st.HostsDirty,
				conflictsLen:  len(st.HostsConflicts),
				lastAppliedNs: st.HostsLastAppliedAt.UnixNano(),
				hostsErr:      st.HostsErr,
				hostsPath:     st.HostsPath,
				locale:        m.effectiveLocale(),
				privacyMask:   m.privacyMask(),
			}
		}, func(k sysNetHostsHeaderKey) {
			enabledCount := 0
			for _, prof := range st.HostsProfiles {
				if prof.Enabled {
					enabledCount++
				}
			}

			ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(9, 13), s.Gap(7), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(i18n.T("t_sysnet_hosts_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.NoShrink(true))

					if k.hostsPath != "" {
						ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
							uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, uikit.TruncateText(k.hostsPath, 44))
						})
					}
					uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_sysnet_hosts_badge_active", i18n.Args{"count": enabledCount}))
					if k.dirty {
						uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sysnet_hosts_badge_dirty"))
					}
					if k.conflictsLen > 0 {
						uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_sysnet_hosts_badge_conflicts", i18n.Args{"count": k.conflictsLen}))
					}
					if !st.HostsLastAppliedAt.IsZero() {
						uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.Tf("t_sysnet_hosts_applied_at", i18n.Args{"time": m.formatNetworkSnapshotTime(st.HostsLastAppliedAt)}))
					}

					ui.Spacer()

					uikit.RenderPillButton(p, "sn-hosts-reload", uikit.IconRefresh, i18n.T("t_sysnet_hosts_btn_reload"), false, func() {
						if !st.HostsLoading {
							m.ensureSysNetHostsLoaded(true)
						} else {
							uikit.MarkScopedUpdate()
						}
					})

					uikit.RenderPillButton(p, "sn-hosts-new", uikit.IconPlus, i18n.T("t_sysnet_hosts_btn_new"), k.addingNew, func() {
						st.HostsAddingNew = !st.HostsAddingNew
						m.sysnetRev.Bump()
					})

					uikit.RenderPillButton(p, "sn-hosts-flush", uikit.IconBolt, i18n.T("t_sysnet_hosts_btn_flush_dns"), false, func() {
						m.flushSystemDNSAsync()
					})

					applyLbl := i18n.T("t_sysnet_hosts_btn_apply")
					if k.applying {
						applyLbl = i18n.T("t_sysnet_hosts_btn_applying")
					}
					uikit.RenderPrimaryAction(p, "sn-hosts-apply", uikit.IconCheck, applyLbl, func() {
						if !st.HostsApplying {
							m.applyHostsToSystemAsync()
						} else {
							uikit.MarkScopedUpdate()
						}
					})
				})

				if k.hostsErr != "" {
					ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
						ui.Text(k.hostsErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
					})
				}
			})

			if len(st.HostsConflicts) > 0 {
				ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(5), s.Radius(10), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.38)), s.NoShrink(true)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
						ui.Text(i18n.Tf("t_sysnet_hosts_conflict_title", i18n.Args{"count": len(st.HostsConflicts)})).
							Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Warning))
					})
					limit := len(st.HostsConflicts)
					if limit > 4 {
						limit = 4
					}
					for i := 0; i < limit; i++ {
						cf := st.HostsConflicts[i]
						maskedIPs := make([]string, len(cf.IPs))
						for j, ip := range cf.IPs {
							maskedIPs[j] = m.maskIP(ip)
						}
						maskedSources := make([]string, len(cf.Sources))
						for j, src := range cf.Sources {
							maskedSources[j] = m.maskReportText(src)
						}
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
							uikit.RenderTinyTag(p, p.Card, p.Danger, m.maskEndpoint(cf.Hostname))
							ui.Text(strings.Join(maskedIPs, " / ")).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text))
							ui.Text("("+strings.Join(maskedSources, ", ")+")").Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary))
						})
					}
				})
			}
		})

		// 3. 左右双栏（左：系统基线 + 分组开关；右：原生源码编辑区 + 实时解析摘要）
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.Overflow(s.Clip), s.Align(s.Stretch)).Children(func() {
			// 左侧分组列表
			ui.Column().Style(s.Width(280), s.NoShrink(true), s.Height(s.Fill), s.Background(p.Rail), s.BorderColor(p.Divider), s.BorderWidth(s.Pad(0, 1, 0, 0).Logical())).Children(func() {
				ui.Show(func() bool {
					m.sysnetRev.Track()
					return st.HostsAddingNew
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(9, 10), s.Gap(6), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Text(i18n.T("t_sysnet_hosts_new_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

						box := ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.BorderAccent), s.Align(s.Center))
						box.Children(func() {
							draftSig := bindSyncedStringOn(&m.sysnetRev, &st.HostsNewNameDraft)
							ui.TextInputBase(draftSig).
								Placeholder(i18n.T("t_sysnet_hosts_new_placeholder")).
								OnSubmit(uikit.Action(func() {
									m.createNewHostsProfile()
								})).
								Key("sn-hosts-new-name").
								Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.TextColor(p.Text)).
								Label(i18n.T("t_sysnet_hosts_new_title"))
						})
						ui.Row().Style(s.Gap(6)).Children(func() {
							uikit.RenderPrimaryAction(p, "sn-hosts-create-ok", uikit.IconCheck, i18n.T("t_sysnet_hosts_btn_create"), func() {
								m.createNewHostsProfile()
							})

							uikit.RenderPillButton(p, "sn-hosts-create-cancel", nil, i18n.T("t_sysnet_hosts_btn_cancel"), false, func() {
								st.HostsAddingNew = false
								st.HostsNewNameDraft = ""
								m.sysnetRev.Bump()
							})
						})
					})
				})

				ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.DynamicOn(func() sysNetHostsListKey {
						m.sysnetRev.Track()
						return sysNetHostsListKey{
							hostsVer:    st.HostsVer,
							selectedID:  st.SelectedProfileID,
							profilesLen: len(st.HostsProfiles),
							baseLen:     len(st.HostsSystemBase),
							locale:      m.effectiveLocale(),
						}
					}, func(k sysNetHostsListKey) {
						ui.Column().Style(s.Padding(9, 8), s.Gap(6)).Children(func() {
							// 系统基线只读项
							baseMappings := sysnet.ParseHostsLines(st.HostsSystemBase, "System Hosts", sysNetHostsSystemBaseID)
							baseSel := k.selectedID == sysNetHostsSystemBaseID
							baseBg, baseBorder := p.Card, p.Border
							var baseHover s.Attr
							if baseSel {
								baseBg, baseBorder = p.CardSelected, p.BorderAccent
							} else {
								baseHover = s.Hover(s.Background(p.CardHover))
							}
							baseCard := ui.ButtonBase().Key("sn-hosts-sys-base").Style(
								s.Width(s.Fill), s.Padding(9, 10), s.Radius(8), s.Cursor(s.CursorPointer),
								s.Background(baseBg), s.BorderWidth(1), s.BorderColor(baseBorder), baseHover,
							).Label(i18n.T("t_sysnet_hosts_sys_base"))
							baseCard.Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
									ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
										ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Cyan), s.NoShrink(true))
										ui.Text(i18n.T("t_sysnet_hosts_sys_base")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
										uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_hosts_readonly"))
									})

									ui.Text(i18n.Tf("t_sysnet_hosts_entries_count", i18n.Args{"count": len(baseMappings)})).
										Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
								})
							})
							baseCard.OnClick(uikit.Action(func() {
								m.selectHostsProfile(sysNetHostsSystemBaseID)
							}))

							// 分隔标题：自定义分组方案
							ui.Row().Style(s.Width(s.Fill), s.Padding(6, 4, 2, 4), s.Align(s.Center)).Children(func() {
								ui.Text(i18n.Tf("t_sysnet_hosts_profiles_section", i18n.Args{"count": len(st.HostsProfiles)})).
									Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted))
							})

							if len(st.HostsProfiles) == 0 {
								ui.Column().Style(s.Width(s.Fill), s.Padding(14, 10), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
									ui.Text(i18n.T("t_sysnet_hosts_empty_profiles")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
								})
							}

							for _, prof := range st.HostsProfiles {
								profCopy := prof
								sel := k.selectedID == profCopy.ID
								maps := sysnet.ParseHostsLines(profCopy.Content, profCopy.Name, profCopy.ID)

								cardBg, cardBorder := p.Card, p.Border
								if sel {
									cardBg, cardBorder = p.CardSelected, p.BorderAccent
								}
								card := ui.Column().Key("sn-hp-card-"+profCopy.ID).Style(
									s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Radius(8),
									s.Background(cardBg), s.BorderWidth(1), s.BorderColor(cardBorder),
								)
								card.Children(func() {
									titleBtn := ui.ButtonBase().Key("sn-hp-sel-"+profCopy.ID).Style(s.Width(s.Fill), s.Padding(1, 0), s.Cursor(s.CursorPointer)).Label(profCopy.Name)
									titleBtn.Children(func() {
										ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
											dotCol := p.TextMuted
											if profCopy.Enabled {
												dotCol = p.Success
											}
											ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
											ui.Text(profCopy.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
											uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_sysnet_hosts_entries_count", i18n.Args{"count": len(maps)}))
										})
									})
									titleBtn.OnClick(uikit.Action(func() {
										m.selectHostsProfile(profCopy.ID)
									}))

									ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
										toggleLbl := i18n.T("t_sysnet_hosts_state_off")
										if profCopy.Enabled {
											toggleLbl = i18n.T("t_sysnet_hosts_state_on")
										}
										uikit.RenderToggleChip(p, "sn-hp-en-"+profCopy.ID, toggleLbl, profCopy.Enabled, func() {
											m.toggleHostsProfileEnabled(profCopy.ID)
										})

										ui.Spacer()
										uikit.RenderPillButton(p, "sn-hp-del-"+profCopy.ID, uikit.IconTrash, i18n.T("t_sysnet_hosts_btn_delete"), false, func() {
											m.confirmDeleteHostsProfile(profCopy)
										})
									})
								})
							}
						})
					})
				})
			})

			// 右侧源码编辑区 / 系统基线预览区
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				// 右侧顶部操作头
				ui.DynamicOn(func() sysNetHostsRightHeaderKey {
					m.sysnetRev.Track()
					return sysNetHostsRightHeaderKey{
						hostsVer:   st.HostsVer,
						selectedID: st.SelectedProfileID,
						dirty:      st.HostsDirty,
						saving:     st.HostsSaving,
						locale:     m.effectiveLocale(),
					}
				}, func(k sysNetHostsRightHeaderKey) {
					isBase, activeProf, parsed, headerTitle := resolveHostsSelection()

					ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(9, 13), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Text(headerTitle).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
						if isBase {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_hosts_readonly"))
						} else if activeProf.Enabled {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_sysnet_hosts_state_on"))
						} else {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_hosts_state_off"))
						}
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_sysnet_hosts_entries_count", i18n.Args{"count": len(parsed)}))

						ui.Spacer()

						if !isBase {
							saveLbl := i18n.T("t_sysnet_hosts_btn_save_draft")
							if k.saving {
								saveLbl = i18n.T("t_sysnet_hosts_btn_saving")
							}
							uikit.RenderPillButton(p, "sn-hosts-save-draft", uikit.IconCheck, saveLbl, k.dirty, func() {
								if !st.HostsSaving {
									m.saveHostsProfilesAsync(true)
								} else {
									uikit.MarkScopedUpdate()
								}
							})
						}
						uikit.RenderPillButton(p, "sn-hosts-copy-merged", uikit.IconCopy, i18n.T("t_sysnet_hosts_btn_copy_merged"), false, func() {
							merged, _ := sysnet.MergeHostsContent(st.HostsSystemBase, st.HostsProfiles, runtime.GOOS == "windows")
							m.copyTextToClipboard(i18n.T("t_sysnet_hosts_copy_merged_label"), merged)
						})
					})
				})

				// 系统基线只读预览区（ScrollView 挂载在 DynamicOn 外部，纯函数 Text 绑定避免重建滚回顶部）
				ui.Show(func() bool {
					m.sysnetRev.Track()
					isBase := st.SelectedProfileID == sysNetHostsSystemBaseID
					if !isBase && st.findHostsProfileIndex(st.SelectedProfileID) < 0 {
						isBase = true
					}
					return isBase
				}, func() {
					ui.Row().Style(s.Width(s.Fill), s.Padding(7, 13), s.Gap(7), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.Align(s.Center), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconInfo).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Cyan), s.NoShrink(true))
						ui.Text(i18n.T("t_sysnet_hosts_sys_base_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1))
					})

					ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Background(p.CodeBg)).Children(func() {
						ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
							ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(12, 14)).Direction(ui.LeftToRight).Children(func() {
								ui.Text(func() string {
									m.sysnetRev.Track()
									baseContent := strings.TrimSpace(st.HostsSystemBase)
									if baseContent == "" {
										return i18n.T("t_sysnet_hosts_sys_base_empty")
									}
									return m.maskReportText(baseContent)
								}).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text))
							})
						})
					})
				})

				// 可编辑分组源码区：editor.View 仅在切换方案或重新创建 State 时挂载，避免编辑失焦
				ui.DynamicOn(func() hostsEditorMountKey {
					m.sysnetRev.Track()
					isBase := st.SelectedProfileID == sysNetHostsSystemBaseID
					if !isBase && st.findHostsProfileIndex(st.SelectedProfileID) < 0 {
						isBase = true
					}
					if !isBase {
						st.syncHostsEditorToSelected(false)
					}
					return hostsEditorMountKey{
						isBase:    isBase,
						profileID: st.SelectedProfileID,
						editorPtr: st.HostsEditorState,
					}
				}, func(k hostsEditorMountKey) {
					if k.isBase || k.editorPtr == nil {
						return
					}

					edState := k.editorPtr
					uikit.AttachEditorFont(edState, p, -0.5)
					ui.Watch(edState.Version, func(_, _ uint64) {
						prevConf := len(st.HostsConflicts)
						st.syncHostsEditorBufferBack()
						m.sysnetRev.Bump()
						if len(st.HostsConflicts) != prevConf {
							m.tabRev.Bump()
						}
					})
					ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Direction(ui.LeftToRight).Children(func() {
						editor.View(edState).Style(s.Grow(1), s.Width(s.Fill))
					})
				})

				// 底部实时解析映射摘要条（高亮冲突域名）
				ui.DynamicOn(func() sysNetHostsParsedKey {
					m.sysnetRev.Track()
					return sysNetHostsParsedKey{
						hostsVer:     st.HostsVer,
						selectedID:   st.SelectedProfileID,
						conflictsLen: len(st.HostsConflicts),
						privacyMask:  m.privacyMask(),
						locale:       m.effectiveLocale(),
					}
				}, func(hk sysNetHostsParsedKey) {
					_, _, parsed, _ := resolveHostsSelection()
					if len(parsed) > 0 {
						conflictSet := make(map[string]bool, len(st.HostsConflicts))
						for _, cf := range st.HostsConflicts {
							conflictSet[strings.ToLower(cf.Hostname)] = true
						}

						ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(7, 12), s.Gap(6), s.Wrap(true), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0)).Direction(ui.LeftToRight).Children(func() {
							ui.Text(i18n.T("t_sysnet_hosts_parsed_label")).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
							limit := len(parsed)
							if limit > 6 {
								limit = 6
							}
							for i := 0; i < limit; i++ {
								mp := parsed[i]
								hasConflict := false
								for _, h := range mp.Hostnames {
									if conflictSet[strings.ToLower(h)] {
										hasConflict = true
										break
									}
								}
								bg, fg := p.Card, p.TextSecondary
								if hasConflict {
									bg, fg = p.DangerSoft, p.Danger
								}
								dispHosts := make([]string, len(mp.Hostnames))
								for hi, hn := range mp.Hostnames {
									if hk.privacyMask && !privacy.IsPublicOfficialHost(hn) {
										dispHosts[hi] = privacy.MaskDomain(hn)
									} else {
										dispHosts[hi] = hn
									}
								}
								label := fmt.Sprintf("%s -> %s", m.maskIP(mp.IP), uikit.TruncateText(strings.Join(dispHosts, ", "), 36))
								uikit.RenderTinyTag(p, bg, fg, label)
							}
							if len(parsed) > limit {
								uikit.RenderTinyTag(p, p.Card, p.TextMuted, fmt.Sprintf("+%d", len(parsed)-limit))
							}
						})
					}
				})
			})
		})
	})
}

// --- Tab 4: Windows WinINet 系统代理与高级网络工具箱 ---

func (m *Module) renderSysNetToolsTab(p uikit.Palette) {
	m.ensureSysNetToolsLoaded(false)
	st := m.ensureSysNetUI()

	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 2, 16, 0)).Children(func() {
			// 上半区：WinINet 系统代理实时读写面板
			m.renderSysNetProxyCard(p, st)

			// 下半区：高级网络诊断工具箱（左右响应式分栏）
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Start), s.Wrap(true)).Children(func() {
				// 左栏：多 DNS 对比 + TLS 证书体检 + ICMP Ping + 多端口检测 + CIDR 子网计算
				ui.Column().Style(s.Grow(1), s.MinWidth(380), s.Gap(10)).Children(func() {
					m.renderSysNetDNSCard(p, st)
					m.renderSysNetTLSCard(p, st)
					m.renderSysNetPingCard(p, st)
					m.renderSysNetPortCheckCard(p, st)
					m.renderSysNetSubnetCard(p, st)
				})

				// 右栏：连续 TCPing + 本机网卡一览 + 路由追踪 Traceroute + Wake-on-LAN 唤醒
				ui.Column().Style(s.Grow(1), s.MinWidth(380), s.Gap(10)).Children(func() {
					m.renderSysNetTCPingCard(p, st)
					m.renderSysNetAdaptersCard(p, st)
					m.renderSysNetTracerouteCard(p, st)
					m.renderSysNetWoLCard(p, st)
				})
			})
		})
	})
}

func (m *Module) renderSysNetProxyCard(p uikit.Palette, st *sysNetUIState) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		// 标题栏 + 状态徽章 + 读写按钮 + 开关芯片与常见本地代理端口快填预设
		ui.DynamicOn(func() sysNetProxyHeaderKey {
			m.sysnetRev.Track()
			return sysNetProxyHeaderKey{
				proxyVer:  st.ProxyVer,
				loaded:    st.ProxyLoaded,
				loading:   st.ProxyLoading,
				saving:    st.ProxySaving,
				supported: st.ProxySupported,
				enabled:   st.ProxyEnabled,
				server:    strings.ToLower(strings.TrimSpace(st.ProxyServer)),
				locale:    m.effectiveLocale(),
			}
		}, func(k sysNetProxyHeaderKey) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(i18n.T("t_sysnet_proxy_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				if !k.supported && k.loaded {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_sysnet_proxy_badge_unsupported"))
				} else if k.enabled {
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_sysnet_proxy_badge_on"))
				} else {
					uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_proxy_badge_off"))
				}

				ui.Text(i18n.T("t_sysnet_proxy_instant_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
				ui.Spacer()

				readLbl := i18n.T("t_sysnet_proxy_btn_read")
				if k.loading {
					readLbl = i18n.T("t_sysnet_btn_scanning")
				}
				uikit.RenderPillButton(p, "sn-proxy-read", uikit.IconRefresh, readLbl, false, func() {
					if !st.ProxyLoading {
						m.loadSystemProxyAsync()
					} else {
						uikit.MarkScopedUpdate()
					}
				})

				applyLbl := i18n.T("t_sysnet_proxy_btn_apply")
				if k.saving {
					applyLbl = i18n.T("t_sysnet_proxy_btn_applying")
				}
				uikit.RenderPrimaryAction(p, "sn-proxy-apply", uikit.IconCheck, applyLbl, func() {
					if !st.ProxySaving {
						m.applySystemProxyAsync()
					} else {
						uikit.MarkScopedUpdate()
					}
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				uikit.RenderToggleChip(p, "sn-proxy-on", i18n.T("t_sysnet_proxy_state_on"), k.enabled, func() {
					st.ProxyEnabled = true
					st.ProxyVer++
					m.sysnetRev.Bump()
				})

				uikit.RenderToggleChip(p, "sn-proxy-off", i18n.T("t_sysnet_proxy_state_off"), !k.enabled, func() {
					st.ProxyEnabled = false
					st.ProxyVer++
					m.sysnetRev.Bump()
				})

				ui.Box().Style(s.Width(1), s.Height(16), s.Background(p.Divider), s.NoShrink(true))
				ui.Text(i18n.T("t_sysnet_proxy_presets_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))

				presets := []struct {
					id   string
					addr string
					name string
				}{
					{"clash", "127.0.0.1:7890", "Clash 7890"},
					{"verge", "127.0.0.1:7897", "Verge 7897"},
					{"v2ray", "127.0.0.1:10809", "v2rayN 10809"},
					{"socks", "socks=127.0.0.1:10808", "SOCKS 10808"},
				}
				for _, pr := range presets {
					prItem := pr
					uikit.RenderToggleChip(p, "sn-pp-"+prItem.id, prItem.name, strings.EqualFold(k.server, prItem.addr), func() {
						st.ProxyServer = prItem.addr
						st.ProxyEnabled = true
						if strings.TrimSpace(st.ProxyOverride) == "" {
							st.ProxyOverride = sysnet.DefaultSystemProxyOverride
						}
						st.ProxyVer++
						m.sysnetRev.Bump()
					})
				}
				uikit.RenderPillButton(p, "sn-pp-clear", nil, i18n.T("t_sysnet_proxy_preset_clear"), false, func() {
					st.ProxyEnabled = false
					st.ProxyServer = ""
					st.ProxyPAC = ""
					st.ProxyVer++
					m.sysnetRev.Bump()
				})
			})
		})

		// 代理服务器与 PAC 地址输入行（独立挂载，输入不丢焦点）
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(3)).Children(func() {
				ui.Text(i18n.T("t_sysnet_proxy_label_server")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
				box := ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
				box.Children(func() {
					serverSig := bindSyncedStringOn(&m.sysnetRev, &st.ProxyServer, func(_ string) {
						st.ProxyVer++
						m.sysnetRev.Bump()
					})
					ui.TextInputBase(serverSig).
						Placeholder("127.0.0.1:7890").
						Password(func() bool {
							m.sysnetRev.Track()
							return m.privacyMask() && privacy.IsPrivateEndpoint(st.ProxyServer)
						}).
						Key("sn-proxy-server").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
						Label(i18n.T("t_sysnet_proxy_label_server"))
				})
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(3)).Children(func() {
				ui.Text(i18n.T("t_sysnet_proxy_label_pac")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
				box := ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
				box.Children(func() {
					pacSig := bindSyncedStringOn(&m.sysnetRev, &st.ProxyPAC)
					ui.TextInputBase(pacSig).
						Placeholder("http://127.0.0.1:7890/pac").
						Password(func() bool {
							m.sysnetRev.Track()
							return m.privacyMask() && privacy.IsPrivateEndpoint(st.ProxyPAC)
						}).
						Key("sn-proxy-pac").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
						Label(i18n.T("t_sysnet_proxy_label_pac"))
				})
			})
		})

		// 绕过例外地址输入行
		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			ui.Text(i18n.T("t_sysnet_proxy_label_override")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
				box := ui.Row().Style(s.Grow(1), s.MinWidth(260), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
				box.Children(func() {
					overrideSig := bindSyncedStringOn(&m.sysnetRev, &st.ProxyOverride)
					ui.TextInputBase(overrideSig).
						Placeholder(sysnet.DefaultSystemProxyOverride).
						Key("sn-proxy-override").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
						Label(i18n.T("t_sysnet_proxy_label_override"))
				})
				uikit.RenderPillButton(p, "sn-proxy-def-bypass", nil, i18n.T("t_sysnet_proxy_btn_default_bypass"), false, func() {
					st.ProxyOverride = sysnet.DefaultSystemProxyOverride
					st.ProxyVer++
					m.sysnetRev.Bump()
				})
			})
		})

		ui.Show(func() bool {
			m.sysnetRev.Track()
			return st.ProxyErr != ""
		}, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
				ui.Text(func() string {
					m.sysnetRev.Track()
					return st.ProxyErr
				}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
			})
		})
	})
}

func (m *Module) renderSysNetDNSCard(p uikit.Palette, st *sysNetUIState) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Cyan), s.NoShrink(true))
			ui.Text(i18n.T("t_sysnet_dns_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			ui.Text(i18n.T("t_sysnet_dns_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
			box := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				domainSig := bindSyncedStringOn(&m.sysnetRev, &st.DNSDomain, func(_ string) {
					m.sysnetRev.Bump()
				})
				ui.TextInputBase(domainSig).
					Placeholder("github.com").
					OnSubmit(uikit.Action(func() {
						if !st.DNSRunning {
							m.runDNSCompareAsync()
						} else {
							uikit.MarkScopedUpdate()
						}
					})).
					Key("sn-dns-domain").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_dns_title"))
			})
			ui.DynamicOn(func() struct {
				running bool
				locale  string
			} {
				m.sysnetRev.Track()
				return struct {
					running bool
					locale  string
				}{running: st.DNSRunning, locale: m.effectiveLocale()}
			}, func(k struct {
				running bool
				locale  string
			}) {
				btnLbl := i18n.T("t_sysnet_dns_btn_run")
				if k.running {
					btnLbl = i18n.T("t_sysnet_dns_btn_running")
				}
				uikit.RenderPrimaryAction(p, "sn-dns-go", uikit.IconGlobe, btnLbl, func() {
					if !st.DNSRunning {
						m.runDNSCompareAsync()
					} else {
						uikit.MarkScopedUpdate()
					}
				})
			})
		})

		ui.DynamicOn(func() struct {
			ver         uint64
			domain      string
			privacyMask bool
			locale      string
		} {
			m.sysnetRev.Track()
			return struct {
				ver         uint64
				domain      string
				privacyMask bool
				locale      string
			}{ver: st.DNSVer, domain: strings.ToLower(strings.TrimSpace(st.DNSDomain)), privacyMask: m.privacyMask(), locale: m.effectiveLocale()}
		}, func(k struct {
			ver         uint64
			domain      string
			privacyMask bool
			locale      string
		}) {
			// 快捷域名芯片
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
				for _, dom := range []string{"github.com", "api.openai.com", "registry.npmjs.org", "claude.ai"} {
					domVal := dom
					uikit.RenderToggleChip(p, "sn-dns-q-"+domVal, domVal, strings.EqualFold(k.domain, domVal), func() {
						st.DNSDomain = domVal
						m.runDNSCompareAsync()
					})
				}
			})

			if len(st.DNSResults) == 0 {
				ui.Text(i18n.T("t_sysnet_dns_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(4, 0))
				return
			}

			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				for _, r := range st.DNSResults {
					rCopy := r
					serverLbl := rCopy.ServerName
					if rCopy.ServerID == "system" {
						serverLbl = i18n.T("t_sysnet_dns_server_system")
					}

					ui.Row().Key("sn-dns-r-"+rCopy.ServerID).Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
						ui.Column().Style(s.Width(m.kvLabelWidth(118, 134)), s.NoShrink(true), s.Gap(1)).Children(func() {
							ui.Text(serverLbl).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
							if rCopy.ServerAddr != "" {
								srvDisp := rCopy.ServerAddr
								if k.privacyMask && rCopy.ServerID == "system" {
									srvDisp = m.maskIP(srvDisp)
								}
								ui.Text(srvDisp).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
							}
						})

						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Direction(ui.LeftToRight).Children(func() {
							if rCopy.Error != "" {
								ui.Text(m.maskReportText(rCopy.Error)).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger), s.SingleLine(true))
							} else if len(rCopy.IPs) == 0 {
								ui.Text("--").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
							} else {
								dispIPs := make([]string, len(rCopy.IPs))
								for ii, rawIP := range rCopy.IPs {
									dispIPs[ii] = m.maskIP(rawIP)
								}
								ui.Text(strings.Join(dispIPs, ", ")).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.SingleLine(true))
							}
						})

						ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
							uikit.RenderTinyTag(p, p.Card, p.TextSecondary, fmt.Sprintf("%d ms", rCopy.LatencyMs))
						})

						if rCopy.Error != "" {
							uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_sysnet_dns_badge_err"))
						} else if rCopy.Suspicious {
							uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_sysnet_dns_badge_suspicious"))
						} else if rCopy.Differs {
							uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_sysnet_dns_badge_diff"))
						} else {
							uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_sysnet_dns_badge_ok"))
						}

						if len(rCopy.IPs) > 0 {
							uikit.RenderPillButton(p, "sn-dns-cp-"+rCopy.ServerID, uikit.IconCopy, i18n.T("t_sysnet_btn_copy"), false, func() {
								m.copyTextToClipboard(serverLbl, strings.Join(rCopy.IPs, "\n"))
							})
						}
					})
				}
			})
		})
	})
}

func (m *Module) renderSysNetTCPingCard(p uikit.Palette, st *sysNetUIState) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.T("t_sysnet_tcping_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			ui.Text(i18n.T("t_sysnet_tcping_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Wrap(true)).Children(func() {
			box := ui.Row().Style(s.Grow(1), s.MinWidth(160), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				tcpingSig := bindSyncedStringOn(&m.sysnetRev, &st.TCPingTarget)
				ui.TextInputBase(tcpingSig).
					Placeholder("1.1.1.1:443").
					OnSubmit(uikit.Action(func() {
						if !st.TCPingRunning {
							m.startTCPingAsync()
						} else {
							uikit.MarkScopedUpdate()
						}
					})).
					Key("sn-tcping-target").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_tcping_title"))
			})
			ui.DynamicOn(func() struct {
				rounds  int
				running bool
				locale  string
			} {
				m.sysnetRev.Track()
				return struct {
					rounds  int
					running bool
					locale  string
				}{rounds: st.TCPingRounds, running: st.TCPingRunning, locale: m.effectiveLocale()}
			}, func(k struct {
				rounds  int
				running bool
				locale  string
			}) {
				for _, rnd := range []int{4, 6, 10} {
					rndVal := rnd
					uikit.RenderToggleChip(p, fmt.Sprintf("sn-tcp-r-%d", rndVal), i18n.Tf("t_sysnet_tcping_rounds", i18n.Args{"n": rndVal}), k.rounds == rndVal, func() {
						if !st.TCPingRunning {
							st.TCPingRounds = rndVal
							m.sysnetRev.Bump()
						} else {
							uikit.MarkScopedUpdate()
						}
					})
				}
				if k.running {
					uikit.RenderDangerAction(p, "sn-tcping-stop", uikit.IconStop, i18n.T("t_sysnet_tcping_btn_stop"), func() {
						m.stopTCPing()
					})
				} else {
					uikit.RenderPrimaryAction(p, "sn-tcping-start", uikit.IconPlay, i18n.T("t_sysnet_tcping_btn_start"), func() {
						m.startTCPingAsync()
					})
				}
			})
		})

		ui.DynamicOn(func() struct {
			ver    uint64
			locale string
		} {
			m.sysnetRev.Track()
			return struct {
				ver    uint64
				locale string
			}{ver: st.TCPingVer, locale: m.effectiveLocale()}
		}, func(_ struct {
			ver    uint64
			locale string
		}) {
			if st.TCPingSummary.Sent == 0 {
				ui.Text(i18n.T("t_sysnet_tcping_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(4, 0))
				return
			}

			// 统计摘要条
			sum := st.TCPingSummary
			lossCol := p.Success
			if sum.LossPct > 0 {
				lossCol = p.Danger
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_recv"), fmt.Sprintf("%d/%d", sum.Received, sum.Sent), p.Text)
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_loss"), fmt.Sprintf("%.0f%%", sum.LossPct), lossCol)
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_min"), fmt.Sprintf("%.1f ms", sum.MinMs), p.Success)
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_avg"), fmt.Sprintf("%.1f ms", sum.AvgMs), p.Accent)
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_max"), fmt.Sprintf("%.1f ms", sum.MaxMs), p.Warning)
			})

			// 逐轮采样延迟条
			maxBarMs := sum.MaxMs
			if maxBarMs < 30 {
				maxBarMs = 30
			}
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				for _, smp := range st.TCPingSamples {
					ui.Row().Key(fmt.Sprintf("sn-tcping-s-%d", smp.Seq)).Style(s.Width(s.Fill), s.Padding(5, 9), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Direction(ui.LeftToRight).Children(func() {
						ui.Textf("#%d", smp.Seq).Style(s.Width(26), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
						if smp.Reachable {
							ratio := uikit.Clamp01Float32(float32(smp.LatencyMs / maxBarMs))
							if ratio < 0.06 {
								ratio = 0.06
							}
							barCol := p.Success
							if smp.LatencyMs > 250 {
								barCol = p.Danger
							} else if smp.LatencyMs > 120 {
								barCol = p.Warning
							}

							ui.Box().Style(s.Grow(1), s.MinWidth(40), s.Height(7), s.Radius(99), s.Background(p.Card), s.Overflow(s.Clip)).Children(func() {
								ui.Box().Style(s.Width(s.Percent(ratio*100)), s.Height(s.Fill), s.Radius(99), s.Background(barCol))
							})

							ui.Textf("%.1f ms", smp.LatencyMs).Style(s.Width(66), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.FontFeatures("tnum"), s.TextColor(barCol), s.NoShrink(true))
						} else {
							ui.Text(firstNonEmpty(smp.Error, "timeout")).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger), s.Grow(1), s.SingleLine(true))
							uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_sysnet_tcping_fail"))
						}
					})
				}
			})
		})
	})
}

func (m *Module) renderSysNetMiniStat(p uikit.Palette, label, value string, fg s.Color) {
	ui.Column().Style(s.Grow(1), s.MinWidth(68), s.Padding(6, 8), s.Gap(1), s.Radius(7), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Text(label).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))
		ui.Text(value).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.FontFeatures("tnum"), s.TextColor(fg), s.SingleLine(true)).Direction(ui.LeftToRight)
	})
}

func (m *Module) renderSysNetTLSCard(p uikit.Palette, st *sysNetUIState) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Success), s.NoShrink(true))
			ui.Text(i18n.T("t_sysnet_tls_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			ui.Text(i18n.T("t_sysnet_tls_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
			box := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				tlsSig := bindSyncedStringOn(&m.sysnetRev, &st.TLSTarget, func(_ string) {
					m.sysnetRev.Bump()
				})
				ui.TextInputBase(tlsSig).
					Placeholder("api.openai.com:443").
					OnSubmit(uikit.Action(func() {
						if !st.TLSRunning {
							m.inspectTLSCertAsync()
						} else {
							uikit.MarkScopedUpdate()
						}
					})).
					Key("sn-tls-target").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_tls_title"))
			})
			ui.DynamicOn(func() struct {
				running bool
				locale  string
			} {
				m.sysnetRev.Track()
				return struct {
					running bool
					locale  string
				}{running: st.TLSRunning, locale: m.effectiveLocale()}
			}, func(k struct {
				running bool
				locale  string
			}) {
				btnLbl := i18n.T("t_sysnet_tls_btn_run")
				if k.running {
					btnLbl = i18n.T("t_sysnet_tls_btn_running")
				}
				uikit.RenderPrimaryAction(p, "sn-tls-go", uikit.IconShield, btnLbl, func() {
					if !st.TLSRunning {
						m.inspectTLSCertAsync()
					} else {
						uikit.MarkScopedUpdate()
					}
				})
			})
		})

		ui.DynamicOn(func() struct {
			ver    uint64
			target string
			locale string
		} {
			m.sysnetRev.Track()
			return struct {
				ver    uint64
				target string
				locale string
			}{ver: st.TLSVer, target: strings.ToLower(strings.TrimSpace(st.TLSTarget)), locale: m.effectiveLocale()}
		}, func(k struct {
			ver    uint64
			target string
			locale string
		}) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
				for _, tgt := range []string{"api.openai.com:443", "api.anthropic.com:443", "github.com:443"} {
					tgtVal := tgt
					uikit.RenderToggleChip(p, "sn-tls-q-"+tgtVal, tgtVal, strings.EqualFold(k.target, tgtVal), func() {
						st.TLSTarget = tgtVal
						m.inspectTLSCertAsync()
					})
				}
			})

			if st.TLSErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(st.TLSErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
				return
			}

			info := st.TLSResult
			if info == nil {
				ui.Text(i18n.T("t_sysnet_tls_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(4, 0))
				return
			}

			// 证书有效期与验证状态横幅
			statusBg, statusFg := p.SuccessSoft, p.Success
			daysLbl := i18n.Tf("t_sysnet_tls_days_ok", i18n.Args{"days": info.DaysRemaining})
			if info.Expired {
				statusBg, statusFg = p.DangerSoft, p.Danger
				daysLbl = i18n.T("t_sysnet_tls_expired")
			} else if info.ExpiringSoon {
				statusBg, statusFg = p.WarningSoft, p.Warning
				daysLbl = i18n.Tf("t_sysnet_tls_expiring_soon", i18n.Args{"days": info.DaysRemaining})
			}

			ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(7), s.Radius(8), s.Background(statusBg), s.BorderWidth(1), s.BorderColor(statusFg.Alpha(0.32)), s.Align(s.Center), s.Wrap(true)).Children(func() {
				uikit.RenderBadge(p, p.Card, statusFg, daysLbl)
				if info.Verified {
					uikit.RenderBadge(p, p.Card, p.Success, i18n.T("t_sysnet_tls_verified"))
				} else {
					uikit.RenderBadge(p, p.Card, p.Danger, i18n.T("t_sysnet_tls_unverified"))
				}
				ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
					uikit.RenderTinyTag(p, p.Card, p.TextSecondary, info.TLSVersion)
				})
				ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
					uikit.RenderTinyTag(p, p.Card, p.TextMuted, fmt.Sprintf("%d ms", info.HandshakeMs))
				})
			})

			if !info.Verified && info.VerifyError != "" {
				ui.Text(info.VerifyError).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
			}

			// 证书核心字段详情
			ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_tls_field_subject"), info.Subject)
				m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_tls_field_issuer"), info.Issuer)
				validRange := fmt.Sprintf("%s  ->  %s", info.NotBefore.Format("2006-01-02"), info.NotAfter.Format("2006-01-02"))
				m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_tls_field_validity"), validRange)
				if info.CipherSuite != "" {
					m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_tls_field_cipher"), info.CipherSuite)
				}

				if len(info.SANs) > 0 {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Start)).Children(func() {
						ui.Text(i18n.T("t_sysnet_tls_field_sans")).Style(s.Width(m.kvLabelWidth(82, 112)), s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.NoShrink(true))
						ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
							limit := len(info.SANs)
							if limit > 8 {
								limit = 8
							}
							for i := 0; i < limit; i++ {
								uikit.RenderTinyTag(p, p.Card, p.TextSecondary, info.SANs[i])
							}
							if len(info.SANs) > limit {
								uikit.RenderTinyTag(p, p.Card, p.TextMuted, fmt.Sprintf("+%d", len(info.SANs)-limit))
							}
						})
					})
				}

				if info.Fingerprint != "" {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T("t_sysnet_tls_field_sha256")).Style(s.Width(m.kvLabelWidth(82, 112)), s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.NoShrink(true))
						ui.Text(uikit.TruncateText(info.Fingerprint, 44)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
						uikit.RenderPillButton(p, "sn-tls-cp-fp", uikit.IconCopy, i18n.T("t_sysnet_btn_copy"), false, func() {
							m.copyTextToClipboard(i18n.T("t_sysnet_tls_field_sha256"), info.Fingerprint)
						})
					})
				}
			})

			// 证书链摘要
			if len(info.Chain) > 0 {
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					ui.Text(i18n.Tf("t_sysnet_tls_chain_title", i18n.Args{"count": len(info.Chain)})).
						Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
					for idx, ce := range info.Chain {
						ui.Row().Key(fmt.Sprintf("sn-tls-ch-%d", idx)).Style(s.Width(s.Fill), s.Padding(5, 9), s.Gap(7), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Direction(ui.LeftToRight).Children(func() {
							role := "Leaf"
							bg, fg := p.AccentSoft, p.Accent
							if ce.IsCA {
								role = "CA"
								bg, fg = p.SurfaceSub, p.TextSecondary
							}
							uikit.RenderTinyTag(p, bg, fg, fmt.Sprintf("#%d %s", idx+1, role))
							ui.Text(ce.Subject).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							ui.Text(ce.NotAfter.Format("2006-01-02")).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.NoShrink(true))
						})
					}
				})
			}
		})
	})
}

func (m *Module) renderSysNetTLSKVRow(p uikit.Palette, label, value string) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.Width(m.kvLabelWidth(82, 112)), s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.NoShrink(true), s.SingleLine(true))
		ui.Text(value).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
	})
}

func (m *Module) renderSysNetAdaptersCard(p uikit.Palette, st *sysNetUIState) {
	filterAdapters := func() ([]sysnet.LocalAdapterInfo, []string) {
		filtered := make([]sysnet.LocalAdapterInfo, 0, len(st.Adapters))
		toggleableNames := make([]string, 0, len(st.Adapters))
		for _, ad := range st.Adapters {
			switch st.AdapterFilter {
			case "up":
				if !ad.Up || ad.AdminDisabled {
					continue
				}
			case "virtual":
				if ad.Kind == sysnet.AdapterPhysical || ad.Kind == sysnet.AdapterLoopback {
					continue
				}
			case "disabled":
				if !ad.AdminDisabled {
					continue
				}
			}
			filtered = append(filtered, ad)
			if ad.CanToggle {
				toggleableNames = append(toggleableNames, ad.Name)
			}
		}
		return filtered, toggleableNames
	}

	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.DynamicOn(func() sysNetAdaptersKey {
			m.sysnetRev.Track()
			_, toggleableNames := filterAdapters()
			return sysNetAdaptersKey{
				adaptersVer: st.AdaptersVer,
				loading:     st.AdaptersLoading,
				toggleBusy:  st.AdapterToggleBusy,
				filter:      st.AdapterFilter,
				selHash:     selectionFingerprint(&st.SelectedAdapters, toggleableNames),
				privacyMask: m.privacyMask(),
				locale:      m.effectiveLocale(),
			}
		}, func(k sysNetAdaptersKey) {
			filtered, toggleableNames := filterAdapters()

			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
				ui.Icon(uikit.IconNetwork).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Purple), s.NoShrink(true))
				ui.Text(i18n.T("t_sysnet_adapters_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d", len(filtered)))
				ui.Spacer()
				refLbl := i18n.T("t_sysnet_btn_refresh")
				if k.loading {
					refLbl = i18n.T("t_sysnet_btn_scanning")
				}
				uikit.RenderPillButton(p, "sn-ad-refresh", uikit.IconRefresh, refLbl, false, func() {
					if !st.AdaptersLoading {
						m.loadLocalAdaptersAsync()
					} else {
						uikit.MarkScopedUpdate()
					}
				})
			})

			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
				uikit.RenderToggleChip(p, "sn-adf-all", i18n.T("t_sysnet_adapters_filter_all"), k.filter == "all", func() {
					st.AdapterFilter = "all"
					m.sysnetRev.Bump()
				})

				uikit.RenderToggleChip(p, "sn-adf-up", i18n.T("t_sysnet_adapters_filter_up"), k.filter == "up", func() {
					st.AdapterFilter = "up"
					m.sysnetRev.Bump()
				})

				uikit.RenderToggleChip(p, "sn-adf-virt", i18n.T("t_sysnet_adapters_filter_virtual"), k.filter == "virtual", func() {
					st.AdapterFilter = "virtual"
					m.sysnetRev.Bump()
				})

				uikit.RenderToggleChip(p, "sn-adf-dis", i18n.T("t_sysnet_adapters_filter_disabled"), k.filter == "disabled", func() {
					st.AdapterFilter = "disabled"
					m.sysnetRev.Bump()
				})

				ui.Spacer()
				uikit.RenderSelectAllChip(p, "sn-ad-sel-all", &st.SelectedAdapters, toggleableNames)
			})

			if st.SelectedAdapters.Count() > 0 {
				enCnt, disCnt := 0, 0
				for _, ad := range st.Adapters {
					if !ad.CanToggle || !st.SelectedAdapters.Has(ad.Name) {
						continue
					}
					if ad.AdminDisabled {
						disCnt++
					} else {
						enCnt++
					}
				}
				uikit.RenderSelectionBar(p, "sn-ad-selbar", &st.SelectedAdapters, toggleableNames, func() {
					if disCnt > 0 {
						uikit.RenderPrimaryAction(p, "sn-ad-b-en", uikit.IconPlay, i18n.Tf("t_sysnet_adapters_btn_batch_enable_n", i18n.Args{"count": disCnt}), func() {
							if !st.AdapterToggleBusy {
								m.requestToggleSelectedAdapters(true)
							} else {
								uikit.MarkScopedUpdate()
							}
						})
					}
					if enCnt > 0 {
						uikit.RenderDangerAction(p, "sn-ad-b-dis", uikit.IconStop, i18n.Tf("t_sysnet_adapters_btn_batch_disable_n", i18n.Args{"count": enCnt}), func() {
							if !st.AdapterToggleBusy {
								m.requestToggleSelectedAdapters(false)
							} else {
								uikit.MarkScopedUpdate()
							}
						})
					}
				})
			}

			if len(filtered) == 0 {
				ui.Text(i18n.T("t_sysnet_adapters_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(4, 0))
				return
			}

			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				for idx, ad := range filtered {
					adCopy := ad
					kindBg, kindFg, kindLbl := adapterKindStyle(p, adCopy.Kind, adCopy.KindTag)
					checked := adCopy.CanToggle && st.SelectedAdapters.Has(adCopy.Name)
					rowBorder := p.Border
					if checked {
						rowBorder = p.AccentBorder
					}

					ui.Column().Key(fmt.Sprintf("sn-ad-%d-%d", adCopy.Index, idx)).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(rowBorder)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7)).Children(func() {
							uikit.RenderCheckbox(p, fmt.Sprintf("sn-ad-chk-%d-%d", adCopy.Index, idx), checked, !adCopy.CanToggle || k.toggleBusy, adCopy.Name, func() {
								st.SelectedAdapters.Toggle(adCopy.Name)
								st.AdaptersVer++
								m.sysnetRev.Bump()
							})

							dotCol := p.TextMuted
							if adCopy.AdminDisabled {
								dotCol = p.Danger
							} else if adCopy.Up {
								dotCol = p.Success
							}

							ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(99), s.Background(dotCol), s.NoShrink(true))

							ui.Text(adCopy.Name).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
							uikit.RenderTinyTag(p, kindBg, kindFg, kindLbl)
							if adCopy.AdminDisabled {
								uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_sysnet_adapters_badge_disabled"))
							} else if adCopy.Up {
								uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, "UP")
							} else {
								uikit.RenderTinyTag(p, p.Card, p.TextMuted, "DOWN")
							}
							if adCopy.CanToggle {
								if adCopy.AdminDisabled {
									uikit.RenderPrimaryAction(p, fmt.Sprintf("sn-ad-en-%d-%d", adCopy.Index, idx), uikit.IconPlay, i18n.T("t_sysnet_adapters_btn_enable"), func() {
										if !st.AdapterToggleBusy {
											m.requestToggleAdapters([]string{adCopy.Name}, true)
										}
									})
								} else {
									uikit.RenderDangerAction(p, fmt.Sprintf("sn-ad-dis-%d-%d", adCopy.Index, idx), uikit.IconStop, i18n.T("t_sysnet_adapters_btn_disable"), func() {
										if !st.AdapterToggleBusy {
											m.requestToggleAdapters([]string{adCopy.Name}, false)
										}
									})
								}
							}
						})

						if adCopy.InterfaceDesc != "" {
							ui.Text(adCopy.InterfaceDesc).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
						}

						if len(adCopy.IPv4Addrs) > 0 || len(adCopy.IPv6Addrs) > 0 {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
								for _, ip4 := range adCopy.IPv4Addrs {
									uikit.RenderTinyTag(p, p.Card, p.Accent, m.maskCIDR(ip4))
								}
								for _, ip6 := range adCopy.IPv6Addrs {
									uikit.RenderTinyTag(p, p.Card, p.TextSecondary, uikit.TruncateText(m.maskCIDR(ip6), 32))
								}
								ui.Spacer()
								copyTarget := ""
								if len(adCopy.IPv4Addrs) > 0 {
									copyTarget = strings.Split(adCopy.IPv4Addrs[0], "/")[0]
								} else if len(adCopy.IPv6Addrs) > 0 {
									copyTarget = strings.Split(adCopy.IPv6Addrs[0], "/")[0]
								}
								if copyTarget != "" {
									uikit.RenderPillButton(p, fmt.Sprintf("sn-ad-cp-%d-%d", adCopy.Index, idx), uikit.IconCopy, i18n.T("t_sysnet_adapters_btn_copy_ip"), false, func() {
										m.copyTextToClipboard(adCopy.Name, copyTarget)
									})
								}
							})
						}

						meta := fmt.Sprintf("MTU %d", adCopy.MTU)
						if adCopy.MAC != "" {
							meta = fmt.Sprintf("MAC %s · MTU %d", m.maskMAC(adCopy.MAC), adCopy.MTU)
						}

						ui.Text(meta).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
					})
				}
			})
		})
	})
}

func adapterKindStyle(p uikit.Palette, kind sysnet.AdapterKind, tag string) (s.Color, s.Color, string) {
	switch kind {
	case sysnet.AdapterProxyTUN:
		return p.PurpleSoft, p.Purple, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_tun"))
	case sysnet.AdapterVPN:
		return p.CyanSoft, p.Cyan, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_vpn"))
	case sysnet.AdapterWSLHyperV:
		return p.AccentSoft, p.Accent, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_wsl"))
	case sysnet.AdapterDocker:
		return p.WarningSoft, p.Warning, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_docker"))
	case sysnet.AdapterPhysical:
		return p.SuccessSoft, p.Success, i18n.T("t_sysnet_adapter_kind_physical")
	case sysnet.AdapterLoopback:
		return p.Card, p.TextMuted, i18n.T("t_sysnet_adapter_kind_loopback")
	default:
		return p.Card, p.TextSecondary, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_virtual"))
	}
}
