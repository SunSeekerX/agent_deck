package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	hw "agent_deck/internal/modules/hardware_info"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderOverviewTab 以双列超紧凑 Bento 硬件配置单在一屏内完整呈现全部 8 大类本机规格。
func (m *Module) renderOverviewTab(p uikit.Palette, q string) {
	snap := m.ws.Snapshot

	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Start)).Children(func() {
		// 左列：计算与核心平台（CPU / 显卡 / 内存 / 主板与系统）
		ui.Column().Style(s.Grow(1), s.MinWidth(380), s.Gap(5)).Children(func() {
			// 1. 处理器 (CPU)
			if hwMatchesQuery(q, snap.CPU.Name, snap.CPU.Vendor, snap.CPU.Socket, strings.Join(snap.CPU.Features, " "), "cpu") {
				m.renderCompactSpecCard(p, "hw-ov-cpu", uikit.IconEnv, i18n.T("t_hw_sec_cpu"),
					formatCoreSummary(snap.CPU), p.AccentSoft, p.Accent,
					formatClockRange(snap.CPU), "", nil, nil, func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
							m.renderInlineCopyText(p, i18n.T("t_hw_sec_cpu"), firstNonEmptyUI(snap.CPU.Name), 12.5, 700, p.Text, false, true)
							if snap.CPU.Socket != "" {
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, snap.CPU.Socket)
							}
						})
						var metaParts []string
						if cacheStr := formatCacheTriple(snap.CPU); cacheStr != "-" {
							metaParts = append(metaParts, "L1/L2/L3 "+cacheStr)
						}
						if len(snap.CPU.Features) > 0 {
							metaParts = append(metaParts, strings.Join(snap.CPU.Features, " · "))
						}
						if len(metaParts) > 0 {
							ui.Text(strings.Join(metaParts, "  |  ")).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
						}
					})
			}

			// 2. 显卡 (GPU)
			gpuMatch := q == "" || hwMatchesQuery(q, "gpu", "vram")
			for _, g := range snap.GPUs {
				if hwMatchesQuery(q, g.Name, g.Vendor, g.DriverVersion, g.SubVendor) {
					gpuMatch = true
				}
			}
			if gpuMatch {
				gpuBadge := fmt.Sprintf("%d", len(snap.GPUs))
				if len(snap.GPUs) > 0 && snap.GPUs[0].VRAMBytes > 0 {
					gpuBadge = hw.FormatBytesIEC(snap.GPUs[0].VRAMBytes)
				}
				m.renderCompactSpecCard(p, "hw-ov-gpu", uikit.IconMonitor, i18n.T("t_hw_sec_gpu"),
					gpuBadge, p.AccentSoft, p.Accent, "",
					i18n.T("t_hw_link_drivers"), uikit.IconDriver, func() { m.navigateTo(host.ModuleDrivers) }, func() {
						if len(snap.GPUs) == 0 {
							ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
							return
						}
						for i, g := range snap.GPUs {
							m.renderCompactGPURow(p, i, g)
						}
					})
			}

			// 3. 内存 (RAM)
			memMatch := q == "" || hwMatchesQuery(q, snap.Memory.MemoryType, "ram", "memory", "ddr")
			for _, mod := range snap.Memory.Modules {
				if hwMatchesQuery(q, mod.Manufacturer, mod.PartNumber, mod.Slot, mod.Type) {
					memMatch = true
				}
			}
			if memMatch {
				memBadge := hw.FormatBytesIEC(snap.Memory.TotalBytes)
				if snap.Memory.MemoryType != "" {
					memBadge += " " + snap.Memory.MemoryType
				}
				var memMeta []string
				if snap.Memory.TotalSlots > 0 {
					memMeta = append(memMeta, fmt.Sprintf("%d/%d", snap.Memory.PopulatedSlots, snap.Memory.TotalSlots))
				}
				if snap.Memory.MaxSpeedMTs > 0 {
					memMeta = append(memMeta, fmt.Sprintf("%d MT/s", snap.Memory.MaxSpeedMTs))
				}
				m.renderCompactSpecCard(p, "hw-ov-mem", uikit.IconLayers, i18n.T("t_hw_sec_memory"),
					memBadge, p.SuccessSoft, p.Success, strings.Join(memMeta, " · "), "", nil, nil, func() {
						if len(snap.Memory.Modules) == 0 {
							ui.Text(i18n.T("t_hw_mem_no_smbios")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
							return
						}
						// DIMM 紧凑单行或双列网格展示（超过 2 根时双列铺开节省垂直高度）
						if len(snap.Memory.Modules) > 2 {
							ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Wrap(true)).Children(func() {
								for _, mod := range snap.Memory.Modules {
									m.renderCompactDIMMChip(p, mod, true)
								}
							})
						} else {
							for _, mod := range snap.Memory.Modules {
								m.renderCompactDIMMChip(p, mod, false)
							}
						}
					})
			}

			// 4. 主板、BIOS 与系统
			if hwMatchesQuery(q, snap.System.BoardVendor, snap.System.BoardModel, snap.System.BIOSVendor, snap.System.BIOSVersion, snap.System.Model, snap.OS.ProductName, snap.OS.Build, "bios", "board", "windows") {
				boardModel := strings.TrimSpace(snap.System.BoardVendor + " " + snap.System.BoardModel)
				if boardModel == "" {
					boardModel = strings.TrimSpace(snap.System.Manufacturer + " " + snap.System.Model)
				}
				biosLine := strings.TrimSpace(snap.System.BIOSVendor + " " + snap.System.BIOSVersion)
				if snap.System.BIOSDate != "" {
					biosLine += " (" + snap.System.BIOSDate + ")"
				}
				sbKey := "t_hw_badge_disabled"
				if snap.OS.SecureBoot == "enabled" {
					sbKey = "t_hw_badge_enabled"
				}
				osText := strings.TrimSpace(snap.OS.ProductName + " " + snap.OS.DisplayVersion)
				if snap.OS.Build != "" {
					osText += " (" + snap.OS.Build + ")"
				}
				virtKey := "t_hw_badge_disabled"
				if snap.OS.Virtualization {
					virtKey = "t_hw_badge_enabled"
				}
				bootMeta := snap.OS.BootMode
				if snap.System.ChassisType != "" {
					bootMeta = snap.System.ChassisType + " · " + bootMeta
				}
				m.renderCompactSpecCard(p, "hw-ov-board", uikit.IconHardware, i18n.T("t_hw_sec_board"),
					bootMeta, p.SurfaceSub, p.TextSecondary, "",
					i18n.T("t_hw_link_wintweak"), uikit.IconSliders, func() { m.navigateTo(host.ModuleWinTweak) }, func() {
						m.renderCompactKVRow(p, i18n.T("t_hw_field_board"), boardModel, false, true)
						m.renderCompactKVRow(p, i18n.T("t_hw_field_bios"), biosLine+" · "+i18n.T("t_hw_field_boot")+" "+i18n.T(sbKey), true, true)
						m.renderCompactKVRow(p, i18n.T("t_hw_field_os"), osText+" · "+i18n.T("t_hw_field_virt")+" "+i18n.T(virtKey), false, true)
					})
			}
		})

		// 右列：存储分区 / 显示器 / 网络适配器 / 音频外设
		ui.Column().Style(s.Grow(1), s.MinWidth(380), s.Gap(5)).Children(func() {
			// 5. 存储硬盘与逻辑分区
			diskMatch := q == "" || hwMatchesQuery(q, "disk", "ssd", "nvme", "hdd", "storage")
			for _, d := range snap.Disks {
				if hwMatchesQuery(q, d.Model, d.Vendor, d.BusType, d.MediaType, d.Firmware) {
					diskMatch = true
				}
			}
			for _, v := range snap.Volumes {
				if hwMatchesQuery(q, v.Drive, v.Label, v.FileSystem) {
					diskMatch = true
				}
			}
			if diskMatch {
				var totalCap uint64
				for _, d := range snap.Disks {
					totalCap += d.SizeBytes
				}
				m.renderCompactSpecCard(p, "hw-ov-disk", uikit.IconDisk, i18n.T("t_hw_sec_storage"),
					hw.FormatStorageCapacity(totalCap), p.AccentSoft, p.Accent,
					fmt.Sprintf("%d", len(snap.Disks)),
					i18n.T("t_hw_link_disk"), uikit.IconDisk, func() { m.navigateTo(host.ModuleDisk) }, func() {
						if len(snap.Disks) == 0 {
							ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
						} else {
							for _, d := range snap.Disks {
								ui.Row().Style(s.Width(s.Fill), s.Padding(2, 5), s.Radius(5), s.Background(p.SurfaceSub.Alpha(0.5)), s.Gap(5), s.Align(s.Center)).Children(func() {
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, firstNonEmptyUI(d.MediaType, d.BusType))
									m.renderInlineCopyText(p, i18n.T("t_hw_sec_storage"), d.Model, 11, 600, p.Text, false, true)
									ui.Text(hw.FormatStorageCapacity(d.SizeBytes)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.NoShrink(true))
								})
							}
						}
						// 逻辑分区紧凑双列进度网格（一屏看清全部盘符余量）
						if len(snap.Volumes) > 0 {
							ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Wrap(true), s.Padding(1, 0, 0, 0)).Children(func() {
								for _, v := range snap.Volumes {
									m.renderCompactVolumeCell(p, v)
								}
							})
						}
					})
			}

			// 6. 显示器
			dispMatch := q == "" || hwMatchesQuery(q, "display", "monitor")
			for _, d := range snap.Displays {
				if hwMatchesQuery(q, d.Manufacturer, d.Model, d.DeviceName, d.PNPCode) {
					dispMatch = true
				}
			}
			if dispMatch {
				m.renderCompactSpecCard(p, "hw-ov-disp", uikit.IconDisplay, i18n.T("t_hw_sec_displays"),
					fmt.Sprintf("%d", len(snap.Displays)), p.SurfaceSub, p.TextSecondary, "", "", nil, nil, func() {
						if len(snap.Displays) == 0 {
							ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
							return
						}
						for _, d := range snap.Displays {
							name := strings.TrimSpace(d.Manufacturer + " " + d.Model)
							if name == "" {
								name = d.DeviceName
							}
							spec := fmt.Sprintf("%d×%d", d.Width, d.Height)
							if d.RefreshHz > 0 {
								spec += fmt.Sprintf(" @ %dHz", d.RefreshHz)
							}
							if d.DiagonalInch > 0 {
								spec += fmt.Sprintf(" · %.1f\"", d.DiagonalInch)
							}
							ui.Row().Style(s.Width(s.Fill), s.Padding(2, 5), s.Radius(5), s.Background(p.SurfaceSub.Alpha(0.5)), s.Gap(5), s.Align(s.Center)).Children(func() {
								if d.Primary {
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_hw_badge_primary"))
								}
								m.renderInlineCopyText(p, i18n.T("t_hw_sec_displays"), name, 11, 600, p.Text, false, true)
								ui.Text(spec).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.NoShrink(true))
							})
						}
					})
			}

			// 7. 网络适配器（优先展示在线与物理网卡，超出 4 条一键进详细页）
			nicMatch := q == "" || hwMatchesQuery(q, "network", "nic", "wifi", "ethernet", "lan", "ip")
			for _, n := range snap.Networks {
				if hwMatchesQuery(q, n.Name, n.Description, n.MAC, strings.Join(n.IPv4, " ")) {
					nicMatch = true
				}
			}
			if nicMatch {
				upCount := 0
				for _, n := range snap.Networks {
					if n.Status == "up" {
						upCount++
					}
				}
				visibleNICs := selectCompactNICs(snap.Networks, q, 3)
				nicBadge := fmt.Sprintf("%d/%d", upCount, len(snap.Networks))
				m.renderCompactSpecCard(p, "hw-ov-nic", uikit.IconNetwork, i18n.T("t_hw_sec_networks"),
					nicBadge, p.SuccessSoft, p.Success, "",
					i18n.T("t_hw_link_network"), uikit.IconNetwork, func() { m.navigateTo(host.ModuleNetwork) }, func() {
						if len(visibleNICs) == 0 {
							ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
							return
						}
						for _, n := range visibleNICs {
							stKey := "t_hw_badge_down"
							stBg, stFg := p.SurfaceSub, p.TextMuted
							if n.Status == "up" {
								stKey = "t_hw_badge_up"
								stBg, stFg = p.SuccessSoft, p.Success
							}
							var rightMeta []string
							if n.SpeedMbps > 0 && n.Status == "up" {
								rightMeta = append(rightMeta, hw.FormatLinkSpeedMbps(n.SpeedMbps))
							}
							if len(n.IPv4) > 0 {
								rightMeta = append(rightMeta, m.maskIP(n.IPv4[0]))
							}
							name := firstNonEmptyUI(n.Description, n.Name)
							ui.Row().Style(s.Width(s.Fill), s.Padding(2, 5), s.Radius(5), s.Background(p.SurfaceSub.Alpha(0.5)), s.Gap(5), s.Align(s.Center)).Children(func() {
								uikit.RenderTinyTag(p, stBg, stFg, i18n.T(stKey))
								m.renderInlineCopyText(p, i18n.T("t_hw_sec_networks"), name, 11, 600, p.Text, false, true)
								if len(rightMeta) > 0 {
									ui.Text(strings.Join(rightMeta, " · ")).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.NoShrink(true))
								}
							})
						}
					})
			}

			// 8. 音频设备
			audioMatch := q == "" || hwMatchesQuery(q, "audio", "sound", "realtek", "speaker")
			for _, a := range snap.Audio {
				if hwMatchesQuery(q, a.Name, a.Vendor, a.DriverVersion) {
					audioMatch = true
				}
			}
			if audioMatch {
				m.renderCompactSpecCard(p, "hw-ov-audio", uikit.IconDriver, i18n.T("t_hw_sec_audio"),
					fmt.Sprintf("%d", len(snap.Audio)), p.SurfaceSub, p.TextSecondary, "", "", nil, nil, func() {
						if len(snap.Audio) == 0 {
							ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
							return
						}
						shown := 0
						for _, a := range snap.Audio {
							if q != "" && !hwMatchesQuery(q, a.Name, a.Vendor, a.DriverVersion) {
								continue
							}
							if shown >= 3 {
								break
							}
							shown++
							ui.Row().Style(s.Width(s.Fill), s.Padding(2, 5), s.Radius(5), s.Background(p.SurfaceSub.Alpha(0.5)), s.Gap(5), s.Align(s.Center)).Children(func() {
								m.renderInlineCopyText(p, i18n.T("t_hw_sec_audio"), a.Name, 11, 500, p.Text, false, true)
								meta := firstNonEmptyUI(a.Vendor)
								if a.DriverVersion != "" {
									meta += " · " + a.DriverVersion
								}
								ui.Text(meta).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.NoShrink(true), s.SingleLine(true))
							})
						}
						if shown == 0 {
							ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
						}
					})
			}
		})
	})
}

func selectCompactNICs(nics []hw.NetworkAdapterInfo, q string, limit int) []hw.NetworkAdapterInfo {
	var matched []hw.NetworkAdapterInfo
	for _, n := range nics {
		if q != "" && !hwMatchesQuery(q, n.Name, n.Description, n.MAC, strings.Join(n.IPv4, " ")) {
			continue
		}
		matched = append(matched, n)
	}
	if len(matched) <= limit {
		return matched
	}
	var out []hw.NetworkAdapterInfo
	// 优先在线物理网卡 -> 在线虚拟网卡 -> 离线物理网卡 -> 其余
	for _, pass := range []func(hw.NetworkAdapterInfo) bool{
		func(n hw.NetworkAdapterInfo) bool { return n.Status == "up" && n.Physical },
		func(n hw.NetworkAdapterInfo) bool { return n.Status == "up" && !n.Physical },
		func(n hw.NetworkAdapterInfo) bool { return n.Status != "up" && n.Physical },
		func(n hw.NetworkAdapterInfo) bool { return n.Status != "up" && !n.Physical },
	} {
		for _, n := range matched {
			if len(out) >= limit {
				return out
			}
			if pass(n) {
				out = append(out, n)
			}
		}
	}
	return out
}

func (m *Module) renderCompactDIMMChip(p uikit.Palette, mod hw.MemoryModule, halfWidth bool) {
	attrs := []s.Attr{
		s.Padding(3, 6), s.Radius(6), s.Background(p.SurfaceSub.Alpha(0.5)),
		s.Gap(5), s.Align(s.Center),
	}
	if halfWidth {
		attrs = append(attrs, s.Grow(1), s.MinWidth(168))
	} else {
		attrs = append(attrs, s.Width(s.Fill))
	}
	desc := fmt.Sprintf("%s %s", hw.FormatBytesIEC(mod.SizeBytes), firstNonEmptyUI(mod.Manufacturer, mod.Type))
	if mod.ConfiguredMTs > 0 {
		desc += fmt.Sprintf(" · %d MT/s", mod.ConfiguredMTs)
	}
	ui.Row().Style(attrs...).Children(func() {
		uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, firstNonEmptyUI(mod.Slot))
		m.renderInlineCopyText(p, mod.Slot, desc, 11, 500, p.Text, true, true)
	})
}

func (m *Module) renderCompactVolumeCell(p uikit.Palette, v hw.VolumeInfo) {
	ratio := 0.0
	if v.TotalBytes > 0 {
		ratio = float64(v.UsedBytes) / float64(v.TotalBytes)
	}
	title := v.Drive
	if v.Label != "" {
		title += " " + v.Label
	}
	ui.Column().Style(
		s.Grow(1), s.MinWidth(148), s.Padding(3, 6), s.Gap(2), s.Radius(5),
		s.Background(p.SurfaceSub.Alpha(0.5)),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			ui.Text(fmt.Sprintf("%s / %s", hw.FormatBytesIEC(v.FreeBytes), hw.FormatBytesIEC(v.TotalBytes))).Style(
				s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.NoShrink(true),
			)
		})
		renderThinProgressBar(p, ratio, hwPercentColor(p, ratio*100))
	})
}

func (m *Module) renderCompactGPURow(p uikit.Palette, gpuIdx int, g hw.GPUInfo) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(4, 7), s.Gap(2), s.Radius(6), s.Background(p.SurfaceSub.Alpha(0.5))).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
			tagKey := "t_hw_badge_integrated"
			tagBg, tagFg := p.SurfaceSub, p.TextSecondary
			if g.Discrete {
				tagKey = "t_hw_badge_discrete"
				tagBg, tagFg = p.AccentSoft, p.Accent
			}
			uikit.RenderTinyTag(p, tagBg, tagFg, i18n.T(tagKey))
			m.renderInlineCopyText(p, i18n.T("t_hw_sec_gpu"), g.Name, 11.5, 600, p.Text, false, true)
			if g.VRAMBytes > 0 {
				ui.Text(hw.FormatBytesIEC(g.VRAMBytes)).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.NoShrink(true))
			}
		})
		baseMeta := firstNonEmptyUI(g.Vendor)
		if g.DriverVersion != "" {
			baseMeta += " · " + i18n.T("t_hw_field_driver") + " " + g.DriverVersion
		}
		if g.CUDAVersion != "" {
			baseMeta += " · CUDA " + g.CUDAVersion
		}
		ui.Text(func() string {
			m.liveRev.Track()
			meta := baseMeta
			if gpuIdx >= 0 && gpuIdx < len(m.ws.Snapshot.GPUs) {
				cur := m.ws.Snapshot.GPUs[gpuIdx]
				if cur.TelemetryAvailable && cur.TempC > 0 {
					if meta != "" {
						meta += fmt.Sprintf(" · %d°C", cur.TempC)
					} else {
						meta = fmt.Sprintf("%d°C", cur.TempC)
					}
				}
			}
			return meta
		}).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
	})
}

func (m *Module) renderComputeTab(p uikit.Palette, q string) {
	snap := m.ws.Snapshot

	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
		m.renderSectionCard(p, "hw-cmp-cpu", uikit.IconEnv, i18n.T("t_hw_sec_cpu"), snap.CPU.Architecture, p.AccentSoft, p.Accent, "", nil, nil, func() {
			m.renderKVRow(p, i18n.T("t_hw_field_model"), snap.CPU.Name, false, true)
			m.renderKVRow(p, i18n.T("t_hw_field_vendor"), snap.CPU.Vendor, false, false)
			m.renderKVRow(p, i18n.T("t_hw_field_socket"), snap.CPU.Socket, true, false)
			m.renderKVRow(p, i18n.T("t_hw_field_topology"), formatCoreSummary(snap.CPU), true, false)
			m.renderKVRow(p, i18n.T("t_hw_field_clocks"), formatClockRange(snap.CPU), true, false)
			m.renderKVRow(p, i18n.T("t_hw_field_cache"), formatCacheTriple(snap.CPU), true, false)
			m.renderKVRow(p, i18n.T("t_hw_field_features"), strings.Join(snap.CPU.Features, " · "), true, false)
		})

		m.renderSectionCard(p, "hw-cmp-board", uikit.IconHardware, i18n.T("t_hw_sec_board"), snap.OS.BootMode, p.SurfaceSub, p.TextSecondary, "", nil, nil, func() {
			m.renderKVRow(p, i18n.T("t_hw_field_vendor"), firstNonEmptyUI(snap.System.BoardVendor, snap.System.Manufacturer), false, true)
			m.renderKVRow(p, i18n.T("t_hw_field_board"), firstNonEmptyUI(snap.System.BoardModel, snap.System.Model), false, true)
			m.renderKVRow(p, i18n.T("t_hw_field_chassis"), snap.System.ChassisType, false, false)
			m.renderKVRow(p, i18n.T("t_hw_field_bios"), strings.TrimSpace(snap.System.BIOSVendor+" "+snap.System.BIOSVersion+" "+snap.System.BIOSDate), true, true)
			osText := strings.TrimSpace(snap.OS.ProductName + " " + snap.OS.DisplayVersion)
			if snap.OS.Build != "" {
				osText += " (Build " + snap.OS.Build + ")"
			}
			m.renderKVRow(p, i18n.T("t_hw_field_os"), osText, false, true)
		})
	})

	// 逐条物理内存 DIMM 详细卡片表
	slotTitle := i18n.Tf("t_hw_mem_slot_header", i18n.Args{
		"used":  snap.Memory.PopulatedSlots,
		"total": snap.Memory.TotalSlots,
	})
	m.renderSectionCard(p, "hw-cmp-mem", uikit.IconLayers, slotTitle, hw.FormatBytesIEC(snap.Memory.TotalBytes), p.SuccessSoft, p.Success, "", nil, nil, func() {
		if len(snap.Memory.Modules) == 0 {
			ui.Text(i18n.T("t_hw_mem_no_smbios")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
			return
		}
		rendered := 0
		for i, mod := range snap.Memory.Modules {
			if !hwMatchesQuery(q, mod.Slot, mod.Manufacturer, mod.PartNumber, mod.Type, mod.FormFactor) {
				continue
			}
			rendered++
			ui.Row().Key(fmt.Sprintf("hw-dimm-%d", i)).Style(
				s.Width(s.Fill), s.Padding(6, 9), s.Gap(8), s.Radius(7),
				s.Align(s.Center), s.Wrap(true), s.Background(p.SurfaceSub.Alpha(0.55)),
				s.BorderWidth(1), s.BorderColor(p.Border.Alpha(0.6)),
			).Children(func() {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, mod.Slot)
				ui.Text(hw.FormatBytesIEC(mod.SizeBytes)).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.Text), s.NoShrink(true))
				if mod.Type != "" {
					uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, mod.Type)
				}
				if mod.ConfiguredMTs > 0 {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.Text, fmt.Sprintf("%d MT/s", mod.ConfiguredMTs))
				}
				if mod.FormFactor != "" {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, mod.FormFactor)
				}
				ui.Spacer()
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(firstNonEmptyUI(mod.Manufacturer)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
					if mod.PartNumber != "" {
						ui.Text(mod.PartNumber).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
					}
				})
			})
		}
		if rendered == 0 {
			ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
		}
	})
}

func (m *Module) renderGraphicsTab(p uikit.Palette, q string) {
	snap := m.ws.Snapshot

	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
		// 显卡详单
		m.renderSectionCard(p, "hw-gfx-gpus", uikit.IconMonitor, i18n.T("t_hw_sec_gpu"), fmt.Sprintf("%d", len(snap.GPUs)), p.AccentSoft, p.Accent,
			i18n.T("t_hw_link_drivers"), uikit.IconDriver, func() { m.navigateTo(host.ModuleDrivers) }, func() {
				rendered := 0
				for i, g := range snap.GPUs {
					if !hwMatchesQuery(q, g.Name, g.Vendor, g.SubVendor, g.DriverVersion, g.HardwareID) {
						continue
					}
					rendered++
					ui.Column().Key(fmt.Sprintf("hw-gpu-card-%d", i)).Style(
						s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Radius(8),
						s.Background(p.SurfaceSub.Alpha(0.55)), s.BorderWidth(1), s.BorderColor(p.Border.Alpha(0.7)),
					).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
							tagKey := "t_hw_badge_integrated"
							tagBg, tagFg := p.SurfaceSub, p.TextSecondary
							if g.Discrete {
								tagKey = "t_hw_badge_discrete"
								tagBg, tagFg = p.AccentSoft, p.Accent
							}
							uikit.RenderTinyTag(p, tagBg, tagFg, i18n.T(tagKey))
							ui.Text(g.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							if g.VRAMBytes > 0 {
								uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, hw.FormatBytesIEC(g.VRAMBytes))
							}
						})
						m.renderKVRow(p, i18n.T("t_hw_field_vendor"), firstNonEmptyUI(g.SubVendor, g.Vendor), false, false)
						drvText := firstNonEmptyUI(g.DriverVersion)
						if g.DriverDate != "" {
							drvText += " (" + g.DriverDate + ")"
						}
						m.renderKVRow(p, i18n.T("t_hw_field_driver"), drvText, true, true)
						if g.CUDAVersion != "" {
							m.renderKVRow(p, i18n.T("t_hw_field_cuda"), "CUDA "+g.CUDAVersion, true, false)
						}
						gpuIdx := i
						ui.DynamicOn(func() uint64 {
							m.liveRev.Track()
							return m.liveRev.Peek()
						}, func(_ uint64) {
							if gpuIdx >= len(m.ws.Snapshot.GPUs) {
								return
							}
							cur := m.ws.Snapshot.GPUs[gpuIdx]
							if !cur.TelemetryAvailable {
								return
							}
							telemetryLine := fmt.Sprintf("GPU %d%% · %d°C", cur.UtilizationPct, cur.TempC)
							if cur.PowerW > 0 {
								telemetryLine += fmt.Sprintf(" · %.1fW", cur.PowerW)
								if cur.PowerLimitW > 0 {
									telemetryLine += fmt.Sprintf(" / %.0fW", cur.PowerLimitW)
								}
							}
							if cur.GraphicsClockMHz > 0 {
								telemetryLine += fmt.Sprintf(" · %d MHz", cur.GraphicsClockMHz)
							}
							if cur.FanPct > 0 {
								telemetryLine += fmt.Sprintf(" · Fan %d%%", cur.FanPct)
							}
							m.renderKVRow(p, i18n.T("t_hw_badge_live_on"), telemetryLine, true, false)
							if cur.VRAMBytes > 0 {
								renderProgressBar(p, float64(cur.VRAMUsedBytes)/float64(cur.VRAMBytes), hwPercentColor(p, float64(cur.VRAMUsedBytes)/float64(cur.VRAMBytes)*100))
							}
						})
					})
				}
				if rendered == 0 {
					ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
				}
			})

		// 显示器 EDID 详单
		m.renderSectionCard(p, "hw-gfx-displays", uikit.IconDisplay, i18n.T("t_hw_sec_displays"), fmt.Sprintf("%d", len(snap.Displays)), p.SurfaceSub, p.TextSecondary, "", nil, nil, func() {
			rendered := 0
			for i, d := range snap.Displays {
				if !hwMatchesQuery(q, d.Manufacturer, d.Model, d.DeviceName, d.PNPCode) {
					continue
				}
				rendered++
				ui.Column().Key(fmt.Sprintf("hw-disp-card-%d", i)).Style(
					s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Radius(8),
					s.Background(p.SurfaceSub.Alpha(0.55)), s.BorderWidth(1), s.BorderColor(p.Border.Alpha(0.7)),
				).Children(func() {
					title := strings.TrimSpace(d.Manufacturer + " " + d.Model)
					if title == "" {
						title = d.DeviceName
					}
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						if d.Primary {
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_hw_badge_primary"))
						}
						ui.Text(title).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						if d.PNPCode != "" {
							uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, d.PNPCode)
						}
					})
					res := fmt.Sprintf("%d × %d", d.Width, d.Height)
					if d.RefreshHz > 0 {
						res += fmt.Sprintf(" @ %d Hz", d.RefreshHz)
					}
					m.renderKVRow(p, i18n.T("t_hw_field_resolution"), res, true, true)
					var panelParts []string
					if d.DiagonalInch > 0 {
						panelParts = append(panelParts, fmt.Sprintf("%.1f\"", d.DiagonalInch))
					}
					if d.ManufactureYear > 0 {
						panelParts = append(panelParts, fmt.Sprintf("%d", d.ManufactureYear))
					}
					panelParts = append(panelParts, d.DeviceName)
					m.renderKVRow(p, i18n.T("t_hw_field_panel"), strings.Join(panelParts, " · "), true, false)
				})
			}
			if rendered == 0 {
				ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
			}
		})
	})
}

func (m *Module) renderStorageTab(p uikit.Palette, q string) {
	snap := m.ws.Snapshot

	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
		// 1. 物理硬盘卡片
		m.renderSectionCard(p, "hw-st-disks", uikit.IconDisk, i18n.T("t_hw_sec_storage"), fmt.Sprintf("%d", len(snap.Disks)), p.AccentSoft, p.Accent,
			i18n.T("t_hw_link_disk"), uikit.IconDisk, func() { m.navigateTo(host.ModuleDisk) }, func() {
				rendered := 0
				for i, d := range snap.Disks {
					if !hwMatchesQuery(q, d.Model, d.Vendor, d.Serial, d.Firmware, d.BusType, d.MediaType) {
						continue
					}
					rendered++
					ui.Column().Key(fmt.Sprintf("hw-disk-%d", i)).Style(
						s.Width(s.Fill), s.Padding(7, 9), s.Gap(4), s.Radius(8),
						s.Background(p.SurfaceSub.Alpha(0.55)), s.BorderWidth(1), s.BorderColor(p.Border.Alpha(0.7)),
					).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, firstNonEmptyUI(d.MediaType, d.BusType))
							ui.Text(d.Model).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							ui.Text(hw.FormatStorageCapacity(d.SizeBytes)).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.NoShrink(true))
						})
						m.renderKVRow(p, i18n.T("t_hw_field_bus"), fmt.Sprintf("%s / %s", firstNonEmptyUI(d.BusType), firstNonEmptyUI(d.MediaType)), true, false)
						if d.Firmware != "" || d.Serial != "" {
							m.renderKVRow(p, i18n.T("t_hw_field_firmware"), fmt.Sprintf("FW %s · SN %s", firstNonEmptyUI(d.Firmware), firstNonEmptyUI(m.maskSerial(d.Serial))), true, true)
						}
						for _, v := range d.Volumes {
							m.renderVolumeBarRow(p, v)
						}
					})
				}
				if rendered == 0 {
					ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
				}
			})

		// 2. 逻辑分区卡片
		if len(snap.Volumes) > 0 {
			m.renderSectionCard(p, "hw-st-vols", uikit.IconFolderOpen, i18n.T("t_hw_sec_volumes"), fmt.Sprintf("%d", len(snap.Volumes)), p.SurfaceSub, p.TextSecondary, "", nil, nil, func() {
				for _, v := range snap.Volumes {
					if !hwMatchesQuery(q, v.Drive, v.Label, v.FileSystem) {
						continue
					}
					m.renderVolumeBarRow(p, v)
				}
			})
		}
	})

	// 3. 网卡与音频双列卡片
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
		m.renderSectionCard(p, "hw-st-nics", uikit.IconNetwork, i18n.T("t_hw_sec_networks"), fmt.Sprintf("%d", len(snap.Networks)), p.AccentSoft, p.Accent,
			i18n.T("t_hw_link_network"), uikit.IconNetwork, func() { m.navigateTo(host.ModuleNetwork) }, func() {
				rendered := 0
				for i, n := range snap.Networks {
					if !hwMatchesQuery(q, n.Name, n.Description, n.MAC, strings.Join(n.IPv4, " ")) {
						continue
					}
					rendered++
					ui.Column().Key(fmt.Sprintf("hw-nic-%d", i)).Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(2), s.Radius(7), s.Background(p.SurfaceSub.Alpha(0.55))).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
							stKey := "t_hw_badge_down"
							stBg, stFg := p.SurfaceSub, p.TextMuted
							if n.Status == "up" {
								stKey = "t_hw_badge_up"
								stBg, stFg = p.SuccessSoft, p.Success
							}
							uikit.RenderTinyTag(p, stBg, stFg, i18n.T(stKey))
							kindKey := "t_hw_badge_virtual"
							if n.Physical {
								kindKey = "t_hw_badge_physical"
							}
							uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.T(kindKey))
							ui.Text(firstNonEmptyUI(n.Name, n.Description)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							if n.SpeedMbps > 0 && n.Status == "up" {
								ui.Text(hw.FormatLinkSpeedMbps(n.SpeedMbps)).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.Accent), s.NoShrink(true))
							}
						})
						if n.Description != "" && n.Description != n.Name {
							ui.Text(n.Description).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
						}
						var meta []string
						if len(n.IPv4) > 0 {
							ips := make([]string, len(n.IPv4))
							for ii, rawIP := range n.IPv4 {
								ips[ii] = m.maskIP(rawIP)
							}
							meta = append(meta, strings.Join(ips, ", "))
						}
						if n.MAC != "" {
							meta = append(meta, m.maskMAC(n.MAC))
						}
						if len(meta) > 0 {
							ui.Text(strings.Join(meta, " · ")).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
						}
					})
				}
				if rendered == 0 {
					ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
				}
			})

		m.renderSectionCard(p, "hw-st-audio", uikit.IconDriver, i18n.T("t_hw_sec_audio"), fmt.Sprintf("%d", len(snap.Audio)), p.SurfaceSub, p.TextSecondary,
			i18n.T("t_hw_link_drivers"), uikit.IconDriver, func() { m.navigateTo(host.ModuleDrivers) }, func() {
				rendered := 0
				for i, a := range snap.Audio {
					if !hwMatchesQuery(q, a.Name, a.Vendor, a.DriverVersion) {
						continue
					}
					rendered++
					ui.Column().Key(fmt.Sprintf("hw-aud-%d", i)).Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(2), s.Radius(7), s.Background(p.SurfaceSub.Alpha(0.55))).Children(func() {
						ui.Text(a.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
						sub := firstNonEmptyUI(a.Vendor)
						if a.DriverVersion != "" {
							sub += " · " + a.DriverVersion
						}
						ui.Text(sub).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
					})
				}
				if rendered == 0 {
					ui.Text(i18n.T("t_hw_empty_section")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
				}
			})
	})
}

func (m *Module) renderVolumeBarRow(p uikit.Palette, v hw.VolumeInfo) {
	ratio := 0.0
	if v.TotalBytes > 0 {
		ratio = float64(v.UsedBytes) / float64(v.TotalBytes)
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(2), s.Padding(3, 0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			title := v.Drive
			if v.Label != "" {
				title += " (" + v.Label + ")"
			}
			ui.Text(title).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
			if v.FileSystem != "" {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, v.FileSystem)
			}
			ui.Spacer()
			ui.Text(i18n.Tf("t_hw_free_of_total", i18n.Args{
				"free":  hw.FormatBytesIEC(v.FreeBytes),
				"total": hw.FormatBytesIEC(v.TotalBytes),
			})).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.NoShrink(true))
		})
		renderProgressBar(p, ratio, hwPercentColor(p, ratio*100))
	})
}

func (m *Module) renderAITab(p uikit.Palette) {
	ai := m.ws.Snapshot.AIReadiness
	scoreBg, scoreFg := p.AccentSoft, p.Accent
	if ai.Score >= 80 {
		scoreBg, scoreFg = p.SuccessSoft, p.Success
	} else if ai.Score < 45 {
		scoreBg, scoreFg = p.WarningSoft, p.Warning
	}

	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Stretch)).Children(func() {
		m.renderSectionCard(p, "hw-ai-summary", uikit.IconSparkle, i18n.T("t_hw_ai_title"),
			i18n.Tf("t_hw_ai_score_badge", i18n.Args{"score": ai.Score}), scoreBg, scoreFg, "", nil, nil, func() {
				ui.Text(i18n.T(ai.SummaryKey)).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
				renderProgressBar(p, float64(ai.Score)/100.0, scoreFg)
				m.renderKVRow(p, i18n.T("t_hw_ai_field_backend"), ai.RecommendedBackend, true, true)
				m.renderKVRow(p, i18n.T("t_hw_ai_field_max_scale"), ai.RecommendedMaxParams, true, false)
				m.renderKVRow(p, i18n.T("t_hw_ai_field_quant"), ai.RecommendedQuant, true, false)
				m.renderKVRow(p, i18n.T("t_hw_ai_field_headroom"), i18n.Tf("t_hw_ai_headroom_val", i18n.Args{
					"vram": hw.FormatBytesIEC(ai.TotalDiscreteVRAMBytes),
					"ram":  hw.FormatBytesIEC(ai.TotalSystemRAMBytes),
					"disk": hw.FormatBytesIEC(ai.MaxDiskFreeBytes),
				}), true, false)
			})

		m.renderSectionCard(p, "hw-ai-matrix", uikit.IconLayers, i18n.T("t_hw_ai_matrix_title"), "", p.SurfaceSub, p.TextSecondary, "", nil, nil, func() {
			for i, fit := range ai.ModelTiers {
				stKey, stBg, stFg := "t_hw_ai_status_insufficient", p.DangerSoft, p.Danger
				switch fit.Status {
				case "optimal":
					stKey, stBg, stFg = "t_hw_ai_status_optimal", p.SuccessSoft, p.Success
				case "tight":
					stKey, stBg, stFg = "t_hw_ai_status_tight", p.AccentSoft, p.Accent
				case "ram_offload":
					stKey, stBg, stFg = "t_hw_ai_status_offload", p.WarningSoft, p.Warning
				}
				ui.Column().Key(fmt.Sprintf("hw-ai-fit-%d", i)).Style(
					s.Width(s.Fill), s.Padding(7, 9), s.Gap(3), s.Radius(8),
					s.Background(p.SurfaceSub.Alpha(0.55)), s.BorderWidth(1), s.BorderColor(p.Border.Alpha(0.7)),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
						ui.Text(fit.Scale).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.Font(p.Mono()), s.TextColor(p.Text), s.NoShrink(true))
						uikit.RenderTinyTag(p, stBg, stFg, i18n.T(stKey))
						ui.Spacer()
						ui.Text(i18n.Tf("t_hw_ai_need_hint", i18n.Args{"vram": fit.NeedVRAMGB, "ram": fit.NeedRAMGB})).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.NoShrink(true))
					})
					ui.Text(i18n.T(fit.DetailKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
					ui.Text(fit.ExampleNames).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
				})
			}
		})
	})
}

func formatClockRange(cpu hw.CPUInfo) string {
	switch {
	case cpu.BaseClockMHz > 0 && cpu.MaxClockMHz > cpu.BaseClockMHz:
		return fmt.Sprintf("%.2f GHz / %.2f GHz", float64(cpu.BaseClockMHz)/1000.0, float64(cpu.MaxClockMHz)/1000.0)
	case cpu.MaxClockMHz > 0:
		return fmt.Sprintf("%.2f GHz", float64(cpu.MaxClockMHz)/1000.0)
	case cpu.BaseClockMHz > 0:
		return fmt.Sprintf("%.2f GHz", float64(cpu.BaseClockMHz)/1000.0)
	default:
		return "-"
	}
}

func formatCacheTriple(cpu hw.CPUInfo) string {
	if cpu.L1CacheKB == 0 && cpu.L2CacheKB == 0 && cpu.L3CacheKB == 0 {
		return "-"
	}
	fmtKB := func(kb int) string {
		if kb == 0 {
			return "-"
		}
		if kb >= 1024 && kb%1024 == 0 {
			return fmt.Sprintf("%d MB", kb/1024)
		}
		if kb >= 1024 {
			return fmt.Sprintf("%.1f MB", float64(kb)/1024.0)
		}
		return fmt.Sprintf("%d KB", kb)
	}
	return fmt.Sprintf("%s / %s / %s", fmtKB(cpu.L1CacheKB), fmtKB(cpu.L2CacheKB), fmtKB(cpu.L3CacheKB))
}
