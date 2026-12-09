package winopt

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// 硬编码安全保护关键字：任何情况下都禁止停用安全防护、系统更新、硬件核心或开发核心启动项。
var (
	protectedSecurityTokens = []string{
		"windefend", "defender", "securityhealth", "mpssvc", "wuauserv", "usosvc",
		"waasmedic", "wdnis", "sense", "zhudongfangyu", "360safe", "360tray",
		"360sd", "huorong", "sysdiag", "hipstray", "kaspersky", "bitdefender",
		"esets", "norton", "malwarebytes", "secure-boot-update", "updateorchestrator",
		"installservice", "microsoftedgeupdate", "googleupdater", "edgeupdate",
	}
	protectedHardwareTokens = []string{
		"nvdisplay", "nvidia", "amdkmdag", "igfx", "throttlestop", "realtek",
		"audioendpointbuilder", "audiosrv", "wmiregistrationservice", "jhi_service",
		"platformlicensemanager", "sppsvc", "clicktorunsvc", "directxdatabaseupdater",
		"createexplorershellunelevatedtask", "optionsplusupdaterservice",
	}
	protectedDevTokens = []string{
		"wslservice", "wsl", "vmms", "hyper-v", "docker", "everything",
		"npcap", "visualstudio", "vscode", "code - insiders", "claude",
		"coworkvm", "codex", "antigravity", "cursor", "kiro", "jetbrains",
		"winrust", "ldplayersvr", "gameviewer", "rustdesk", "ditto", "rocketdock",
		"groupy", "rtaskmgr", "argus",
	}
	safeDisableTokens = []string{
		"asrappshop", "alibabaprotect", "aliproctectupdate", "qiyiservice",
		"quarkupdater", "logilda", "logitech download assistant",
		"qihoogetwordsearchfatch", "runplatformexperiencehelper",
		"intelgraphicsexperience", "firefox background update",
		"firefox default browser agent", "firefox developer edition",
		"zen default browser agent", "office performance monitor",
		"office feature updates", "xblgamesavetask", "updatelibrary",
		"adobearm", "ccxprocess", "wpscloudsvr", "baiduyundetect",
	}
	optionalNonDevTokens = []string{
		"ecloud", "123synccloud", "figma agent", "figma_agent",
		"whatsapp", "lghubupdater", "ovpnhelper", "agent_ovpnconnect",
		"onedrive", "teams", "spotify", "discord", "steam",
	}
)

// ClassifyCPUArch 根据处理器型号、核数与线程数判断架构特征（Intel 大小核/ES、AMD X3D 等）。
func ClassifyCPUArch(name string, cores, logical int) CPUArchHint {
	low := strings.ToLower(strings.TrimSpace(name))
	if strings.Contains(low, "x3d") {
		return CPUAMDX3D
	}
	if strings.Contains(low, "genuine intel(r) 0000") || strings.Contains(low, "0000") && strings.Contains(low, "intel") {
		return CPUIntelES
	}
	// 物理核心数 > 逻辑核心数/2 且核数 >= 10 通常为 Intel P+E 异构大小核
	if strings.Contains(low, "intel") && cores >= 10 && logical > cores && logical < cores*2 {
		return CPUIntelHybrid
	}
	return CPUStandard
}

// DetectPlatformGuardrails 依据采集到的软硬件与网络特征生成当前设备的安全护栏清单。
func DetectPlatformGuardrails(rep *DiagnosticReport) {
	if rep == nil {
		return
	}
	p := &rep.Platform
	p.CPUHint = ClassifyCPUArch(p.CPUName, p.CPUCores, p.CPULogical)

	lowGPU := strings.ToLower(p.GPUName)
	if strings.Contains(lowGPU, "frankenstein") ||
		(p.FormFactor == FormDesktop && strings.Contains(lowGPU, "laptop")) ||
		(p.FlightSigningEnabled && !p.SecureBootEnabled && strings.Contains(lowGPU, "nvidia")) ||
		p.TestSigningEnabled {
		p.GPUModdedDriver = true
	}

	var guards []SafetyGuardrail
	// 1. 永远激活的核心安全锁
	guards = append(guards, SafetyGuardrail{
		ID:        "security_core_locked",
		Severity:  "locked",
		TitleKey:  "t_winopt_guard_security_title",
		DetailKey: "t_winopt_guard_security_desc",
	})
	// 2. 个人数据/Cookie/Web3 钱包保护锁
	guards = append(guards, SafetyGuardrail{
		ID:        "personal_wallet_locked",
		Severity:  "locked",
		TitleKey:  "t_winopt_guard_privacy_title",
		DetailKey: "t_winopt_guard_privacy_desc",
	})
	// 3. 魔改显卡驱动/测试签名保护锁
	if p.GPUModdedDriver {
		guards = append(guards, SafetyGuardrail{
			ID:        "modded_gpu_locked",
			Severity:  "caution",
			TitleKey:  "t_winopt_guard_modded_gpu_title",
			DetailKey: "t_winopt_guard_modded_gpu_desc",
			DetailArg: p.GPUName,
		})
	}
	// 4. 透明代理/旁路由 DNS 锁定保护
	if p.TransparentProxyDetected {
		guards = append(guards, SafetyGuardrail{
			ID:        "transparent_proxy_dns_locked",
			Severity:  "caution",
			TitleKey:  "t_winopt_guard_proxy_dns_title",
			DetailKey: "t_winopt_guard_proxy_dns_desc",
			DetailArg: p.PrimaryDNS,
		})
	}
	// 5. 特殊 CPU 架构提示（Intel 大小核 ES / AMD X3D / 笔记本模式）
	switch p.CPUHint {
	case CPUIntelES, CPUIntelHybrid:
		guards = append(guards, SafetyGuardrail{
			ID:        "cpu_intel_hybrid",
			Severity:  "info",
			TitleKey:  "t_winopt_guard_cpu_hybrid_title",
			DetailKey: "t_winopt_guard_cpu_hybrid_desc",
			DetailArg: p.CPUName,
		})
	case CPUAMDX3D:
		guards = append(guards, SafetyGuardrail{
			ID:        "cpu_amd_x3d",
			Severity:  "info",
			TitleKey:  "t_winopt_guard_cpu_x3d_title",
			DetailKey: "t_winopt_guard_cpu_x3d_desc",
			DetailArg: p.CPUName,
		})
	}
	if p.FormFactor == FormLaptop {
		guards = append(guards, SafetyGuardrail{
			ID:        "laptop_battery_safe",
			Severity:  "info",
			TitleKey:  "t_winopt_guard_laptop_title",
			DetailKey: "t_winopt_guard_laptop_desc",
		})
	}
	p.Guardrails = guards
}

// ClassifyStartupEntry 对开机启动项、计划任务与第三方服务进行确定性三分类（保留/需确认/建议停用）。
func ClassifyStartupEntry(kind, name, command, scope string) (StartupTier, string, bool, string) {
	hay := strings.ToLower(strings.TrimSpace(name + " " + command + " " + scope))

	for _, tok := range protectedSecurityTokens {
		if strings.Contains(hay, tok) {
			return TierKeep, "security", true, "t_winopt_startup_reason_security"
		}
	}
	for _, tok := range safeDisableTokens {
		if strings.Contains(hay, tok) {
			cat := "bloat"
			if strings.Contains(hay, "metrics") || strings.Contains(hay, "experience") || strings.Contains(hay, "telemetry") || strings.Contains(hay, "perfmon") {
				cat = "telemetry"
			}
			return TierDisable, cat, false, "t_winopt_startup_reason_redundant"
		}
	}
	for _, tok := range protectedHardwareTokens {
		if strings.Contains(hay, tok) {
			return TierKeep, "hardware", true, "t_winopt_startup_reason_hardware"
		}
	}
	for _, tok := range protectedDevTokens {
		if strings.Contains(hay, tok) {
			return TierKeep, "dev", true, "t_winopt_startup_reason_dev"
		}
	}
	for _, tok := range optionalNonDevTokens {
		if strings.Contains(hay, tok) {
			return TierConfirm, "user_app", false, "t_winopt_startup_reason_optional"
		}
	}
	return TierConfirm, "user_app", false, "t_winopt_startup_reason_confirm"
}

// RecalculateStartupCounts 统计三分类启动项汇总计数。
func RecalculateStartupCounts(sec *StartupSection) {
	if sec == nil {
		return
	}
	sec.EnabledStartupCnt = 0
	sec.ActiveTaskCnt = 0
	sec.AutoServiceCnt = 0
	sec.KeepCount = 0
	sec.ConfirmCount = 0
	sec.DisableCount = 0
	for i := range sec.Items {
		it := &sec.Items[i]
		if !it.Enabled {
			continue
		}
		switch it.Kind {
		case "startup_run", "startup_uwp":
			sec.EnabledStartupCnt++
		case "sched_task":
			sec.ActiveTaskCnt++
		case "service":
			sec.AutoServiceCnt++
		}
		switch it.Tier {
		case TierKeep:
			sec.KeepCount++
		case TierConfirm:
			sec.ConfirmCount++
		case TierDisable:
			sec.DisableCount++
		}
	}
}

// BuildRecommendations 根据 6 项只读体检结果生成可勾选、按安全级别默认勾选的优化建议清单。
func BuildRecommendations(rep DiagnosticReport) []OptAction {
	var actions []OptAction
	isLaptop := rep.Platform.FormFactor == FormLaptop

	// A1: USB 省电修复（台式机默认勾选；笔记本仅按可选提供，避免影响离电续航）
	if rep.InputGPU.USBSelectiveSuspendAC || rep.InputGPU.USBPowerOffEnabledCount > 0 {
		actions = append(actions, OptAction{
			ID:             ActionDisableUSBPower,
			Group:          "input",
			TitleKey:       "t_winopt_act_usb_title",
			SummaryKey:     "t_winopt_act_usb_desc",
			DetailArg:      fmt.Sprintf("%d/%d", rep.InputGPU.USBPowerOffEnabledCount, rep.InputGPU.USBPowerOffTotal),
			Risk:           "safe",
			DefaultChecked: !isLaptop,
			NeedsAdmin:     true,
			ItemCount:      rep.InputGPU.USBPowerOffEnabledCount,
		})
	}

	// A2: 关闭 Windows 鼠标加速（默认不强行勾选，尊重个人手感偏好）
	if rep.InputGPU.MouseAccelEnabled {
		actions = append(actions, OptAction{
			ID:             ActionDisableMouseAccel,
			Group:          "input",
			TitleKey:       "t_winopt_act_mouse_title",
			SummaryKey:     "t_winopt_act_mouse_desc",
			Risk:           "optional",
			DefaultChecked: false,
			NeedsAdmin:     false,
		})
	}

	// A3: 检测到罗技代理异常高 CPU 累计消耗（> 3600 秒）
	if rep.System.LogiAgentPID > 0 && rep.System.LogiAgentCPUSec >= 3600 {
		actions = append(actions, OptAction{
			ID:             ActionRestartRunawayLogi,
			Group:          "input",
			TitleKey:       "t_winopt_act_logi_title",
			SummaryKey:     "t_winopt_act_logi_desc",
			DetailArg:      fmt.Sprintf("%.1fh", rep.System.LogiAgentCPUSec/3600.0),
			Risk:           "safe",
			DefaultChecked: true,
			NeedsAdmin:     false,
		})
	}

	// B: 有线网卡去节能（严格保留网关/DNS 不动，配 30 秒断网自动回滚看门狗；笔记本 Wi-Fi 不强推）
	if !rep.Network.IsWiFi && rep.Network.AdapterName != "" && (rep.Network.EnergyEnabledCount > 0 || rep.Network.AllowPowerOff) {
		cnt := rep.Network.EnergyEnabledCount
		if rep.Network.AllowPowerOff {
			cnt++
		}
		actions = append(actions, OptAction{
			ID:                 ActionDisableNICPowerSave,
			Group:              "network",
			TitleKey:           "t_winopt_act_nic_title",
			SummaryKey:         "t_winopt_act_nic_desc",
			DetailArg:          rep.Network.AdapterName,
			Risk:               "safe",
			DefaultChecked:     !isLaptop,
			NeedsAdmin:         true,
			HasNetworkWatchdog: true,
			ItemCount:          cnt,
		})
	}

	// C1: 停用明确冗余的启动项/计划任务/服务（排除一切保护项与开发项）
	var safeIDs []string
	var optIDs []string
	for _, it := range rep.Startup.Items {
		if !it.Enabled || it.Protected {
			continue
		}
		if it.Tier == TierDisable {
			safeIDs = append(safeIDs, it.ID)
		} else if it.Tier == TierConfirm && it.Category == "user_app" {
			// 仅将已知非必需云盘/社媒/字体/冗余外设更新归入可选组
			low := strings.ToLower(it.Name + " " + it.Command)
			for _, tok := range optionalNonDevTokens {
				if strings.Contains(low, tok) {
					optIDs = append(optIDs, it.ID)
					break
				}
			}
		}
	}
	if len(safeIDs) > 0 {
		actions = append(actions, OptAction{
			ID:             ActionDisableRedundantItems,
			Group:          "startup",
			TitleKey:       "t_winopt_act_startup_safe_title",
			SummaryKey:     "t_winopt_act_startup_safe_desc",
			DetailArg:      fmt.Sprintf("%d", len(safeIDs)),
			Risk:           "safe",
			DefaultChecked: true,
			NeedsAdmin:     true,
			ItemCount:      len(safeIDs),
			TargetIDs:      safeIDs,
		})
	}
	if len(optIDs) > 0 {
		actions = append(actions, OptAction{
			ID:             ActionDisableOptionalNonDev,
			Group:          "startup",
			TitleKey:       "t_winopt_act_startup_opt_title",
			SummaryKey:     "t_winopt_act_startup_opt_desc",
			DetailArg:      fmt.Sprintf("%d", len(optIDs)),
			Risk:           "optional",
			DefaultChecked: false,
			NeedsAdmin:     true,
			ItemCount:      len(optIDs),
			TargetIDs:      optIDs,
		})
	}

	// D1: 虚拟内存膨胀控制（仅在实占 > 64GB 且历史峰值 < 38GB 时安全建议收敛到 16~48GB）
	if rep.Storage.PagefileBloated && rep.Storage.PagefileActivePath != "" {
		reclaim := math.Max(0, rep.Storage.PagefileAllocatedGB-48.0)
		actions = append(actions, OptAction{
			ID:                 ActionCapPagefile,
			Group:              "storage",
			TitleKey:           "t_winopt_act_pagefile_title",
			SummaryKey:         "t_winopt_act_pagefile_desc",
			DetailArg:          fmt.Sprintf("%.0f GB", rep.Storage.PagefileAllocatedGB),
			Risk:               "safe",
			DefaultChecked:     true,
			NeedsAdmin:         true,
			NeedsReboot:        true,
			EstimatedReclaimGB: math.Round(reclaim*10) / 10,
		})
	}

	// D2: 安全清理临时文件、崩溃转储与浏览器 Crashpad（严格跳过 WSL2 活跃 swap.vhdx）
	safeCleanMB := rep.Storage.UserTempCleanableMB + rep.Storage.WindowsTempMB + rep.Storage.CrashDumpsMB + rep.Storage.BrowserCrashpadMB
	if safeCleanMB >= 50 {
		actions = append(actions, OptAction{
			ID:                 ActionCleanTempSafe,
			Group:              "storage",
			TitleKey:           "t_winopt_act_temp_title",
			SummaryKey:         "t_winopt_act_temp_desc",
			DetailArg:          fmt.Sprintf("%.2f GB", safeCleanMB/1024.0),
			Risk:               "safe",
			DefaultChecked:     true,
			NeedsAdmin:         true,
			EstimatedReclaimGB: math.Round((safeCleanMB/1024.0)*100) / 100,
		})
	}

	// D3: 可选清理软件旧版更新器安装包缓存（AppData\Local\*-updater）
	if rep.Storage.UpdaterCachesMB >= 50 {
		actions = append(actions, OptAction{
			ID:                 ActionCleanUpdaterCaches,
			Group:              "storage",
			TitleKey:           "t_winopt_act_updater_title",
			SummaryKey:         "t_winopt_act_updater_desc",
			DetailArg:          fmt.Sprintf("%.2f GB", rep.Storage.UpdaterCachesMB/1024.0),
			Risk:               "optional",
			DefaultChecked:     false,
			NeedsAdmin:         false,
			EstimatedReclaimGB: math.Round((rep.Storage.UpdaterCachesMB/1024.0)*100) / 100,
		})
	}

	// D4: 可选清空回收站
	if rep.Storage.RecycleBinMB >= 1 || rep.Storage.RecycleBinItems > 0 {
		actions = append(actions, OptAction{
			ID:                 ActionEmptyRecycleBin,
			Group:              "storage",
			TitleKey:           "t_winopt_act_recycle_title",
			SummaryKey:         "t_winopt_act_recycle_desc",
			DetailArg:          fmt.Sprintf("%.0f MB", rep.Storage.RecycleBinMB),
			Risk:               "optional",
			DefaultChecked:     false,
			NeedsAdmin:         false,
			EstimatedReclaimGB: math.Round((rep.Storage.RecycleBinMB/1024.0)*100) / 100,
		})
	}

	return actions
}

// ComputeHealthScore 综合 6 项指标计算 0..100 健康评分。
func ComputeHealthScore(rep DiagnosticReport) int {
	score := 100
	// 1. 硬件/磁盘满盘/刷新率
	for _, d := range rep.System.Displays {
		if d.BelowMaxHz {
			score -= 6
		}
	}
	for _, v := range rep.System.Volumes {
		if v.UsedPct >= 90 {
			score -= 8
		}
	}
	if rep.System.RAMUsedPct >= 85 {
		score -= 5
	}
	if rep.System.LogiAgentCPUSec >= 3600 {
		score -= 5
	}
	// 2. 网络与 Bufferbloat
	if rep.Network.EnergyEnabledCount > 0 || rep.Network.AllowPowerOff {
		score -= 4
	}
	if rep.Network.Bufferbloat.Tested {
		if rep.Network.Bufferbloat.DeltaMs >= 100 {
			score -= 10
		} else if rep.Network.Bufferbloat.DeltaMs >= 30 {
			score -= 5
		}
	}
	// 3. 浏览器重复/高开销扩展
	for _, b := range rep.Browser.Browsers {
		if len(b.DuplicateEnabledNames) > 0 || len(b.BandwidthSharingExts) > 0 {
			score -= 4
		}
		if len(b.OverlappingAdBlockers) > 1 {
			score -= 3
		}
	}
	// 4. 输入 USB 省电与 GPU 错误日志
	if rep.InputGPU.USBSelectiveSuspendAC || rep.InputGPU.USBPowerOffEnabledCount > 0 {
		score -= 8
	}
	if rep.InputGPU.GPUErrorCount30d > 0 {
		score -= 6
	}
	// 5. 冗余开机启动项
	if rep.Startup.DisableCount >= 10 {
		score -= 8
	} else if rep.Startup.DisableCount > 0 {
		score -= 4
	}
	// 6. 容量与虚拟内存膨胀
	if rep.Storage.PagefileBloated {
		score -= 10
	}
	if rep.Storage.UserTempCleanableMB+rep.Storage.CrashDumpsMB >= 1024 {
		score -= 6
	}
	if score < 15 {
		score = 15
	}
	return score
}

// ValidateApplyRequest 在执行任何系统更改前执行硬编码安全闸门检查。
func ValidateApplyRequest(req ApplyRequest) error {
	if len(req.ActionIDs) == 0 {
		return errors.New("no optimization actions selected")
	}
	allowed := map[ActionID]bool{
		ActionDisableUSBPower:       true,
		ActionDisableMouseAccel:     true,
		ActionRestartRunawayLogi:    true,
		ActionDisableNICPowerSave:   true,
		ActionDisableRedundantItems: true,
		ActionDisableOptionalNonDev: true,
		ActionCapPagefile:           true,
		ActionCleanTempSafe:         true,
		ActionCleanUpdaterCaches:    true,
		ActionEmptyRecycleBin:       true,
	}
	for _, id := range req.ActionIDs {
		if !allowed[id] {
			return fmt.Errorf("blocked unknown or unsafe action: %s", id)
		}
	}
	// 双重校验启动项列表：确保不会触碰任何 Protected 项
	for _, it := range req.Baseline.Startup.Items {
		if it.Protected && it.Tier == TierDisable {
			return fmt.Errorf("safety lock violation: protected entry marked disable (%s)", it.Name)
		}
	}
	return nil
}

// CompareReports 对优化前后的两份同条件只读扫描结果生成精准数值对比表。
func CompareReports(before, after DiagnosticReport) BeforeAfterComparison {
	var rows []MetricDelta

	rows = append(rows, MetricDelta{
		DimensionKey: "t_winopt_dim_overall",
		MetricKey:    "t_winopt_cmp_score",
		Before:       fmt.Sprintf("%d / 100", before.Score),
		After:        fmt.Sprintf("%d / 100", after.Score),
		Delta:        fmt.Sprintf("%+d", after.Score-before.Score),
		Improved:     after.Score > before.Score,
	})

	rows = append(rows, MetricDelta{
		DimensionKey: "t_winopt_dim_input",
		MetricKey:    "t_winopt_cmp_usb_power",
		Before:       fmt.Sprintf("%d / %d", before.InputGPU.USBPowerOffEnabledCount, before.InputGPU.USBPowerOffTotal),
		After:        fmt.Sprintf("%d / %d", after.InputGPU.USBPowerOffEnabledCount, after.InputGPU.USBPowerOffTotal),
		Delta:        fmt.Sprintf("%+d", after.InputGPU.USBPowerOffEnabledCount-before.InputGPU.USBPowerOffEnabledCount),
		Improved:     after.InputGPU.USBPowerOffEnabledCount < before.InputGPU.USBPowerOffEnabledCount,
	})

	bMouse := "OFF"
	if before.InputGPU.MouseAccelEnabled {
		bMouse = "ON"
	}
	aMouse := "OFF"
	if after.InputGPU.MouseAccelEnabled {
		aMouse = "ON"
	}
	rows = append(rows, MetricDelta{
		DimensionKey: "t_winopt_dim_input",
		MetricKey:    "t_winopt_cmp_mouse_accel",
		Before:       bMouse,
		After:        aMouse,
		Delta:        fmt.Sprintf("%s -> %s", bMouse, aMouse),
		Improved:     before.InputGPU.MouseAccelEnabled && !after.InputGPU.MouseAccelEnabled,
	})

	bNicCnt := before.Network.EnergyEnabledCount
	if before.Network.AllowPowerOff {
		bNicCnt++
	}
	aNicCnt := after.Network.EnergyEnabledCount
	if after.Network.AllowPowerOff {
		aNicCnt++
	}
	rows = append(rows, MetricDelta{
		DimensionKey: "t_winopt_dim_network",
		MetricKey:    "t_winopt_cmp_nic_energy",
		Before:       fmt.Sprintf("%d", bNicCnt),
		After:        fmt.Sprintf("%d", aNicCnt),
		Delta:        fmt.Sprintf("%+d", aNicCnt-bNicCnt),
		Improved:     aNicCnt < bNicCnt,
	})

	if before.Network.IdlePingPublic.Sent > 0 || after.Network.IdlePingPublic.Sent > 0 {
		rows = append(rows, MetricDelta{
			DimensionKey: "t_winopt_dim_network",
			MetricKey:    "t_winopt_cmp_ping",
			Before:       fmt.Sprintf("%.2f ms (%.2f ms)", before.Network.IdlePingPublic.AvgMs, before.Network.IdlePingPublic.JitterMs),
			After:        fmt.Sprintf("%.2f ms (%.2f ms)", after.Network.IdlePingPublic.AvgMs, after.Network.IdlePingPublic.JitterMs),
			Delta:        fmt.Sprintf("%+.2f ms", after.Network.IdlePingPublic.AvgMs-before.Network.IdlePingPublic.AvgMs),
			Improved:     after.Network.IdlePingPublic.JitterMs <= before.Network.IdlePingPublic.JitterMs,
		})
	}

	if before.Network.Bufferbloat.Tested && after.Network.Bufferbloat.Tested {
		rows = append(rows, MetricDelta{
			DimensionKey: "t_winopt_dim_network",
			MetricKey:    "t_winopt_cmp_bufferbloat",
			Before:       fmt.Sprintf("%s (%+.1f ms / %.0f Mbps)", before.Network.Bufferbloat.Grade, before.Network.Bufferbloat.DeltaMs, before.Network.Bufferbloat.AvgMbps),
			After:        fmt.Sprintf("%s (%+.1f ms / %.0f Mbps)", after.Network.Bufferbloat.Grade, after.Network.Bufferbloat.DeltaMs, after.Network.Bufferbloat.AvgMbps),
			Delta:        fmt.Sprintf("%+.1f ms", after.Network.Bufferbloat.DeltaMs-before.Network.Bufferbloat.DeltaMs),
			Improved:     after.Network.Bufferbloat.DeltaMs <= before.Network.Bufferbloat.DeltaMs,
		})
	}

	bStartupTot := before.Startup.EnabledStartupCnt + before.Startup.ActiveTaskCnt + before.Startup.AutoServiceCnt
	aStartupTot := after.Startup.EnabledStartupCnt + after.Startup.ActiveTaskCnt + after.Startup.AutoServiceCnt
	rows = append(rows, MetricDelta{
		DimensionKey: "t_winopt_dim_startup",
		MetricKey:    "t_winopt_cmp_startup_total",
		Before:       fmt.Sprintf("%d (%d/%d/%d)", bStartupTot, before.Startup.EnabledStartupCnt, before.Startup.ActiveTaskCnt, before.Startup.AutoServiceCnt),
		After:        fmt.Sprintf("%d (%d/%d/%d)", aStartupTot, after.Startup.EnabledStartupCnt, after.Startup.ActiveTaskCnt, after.Startup.AutoServiceCnt),
		Delta:        fmt.Sprintf("%+d", aStartupTot-bStartupTot),
		Improved:     aStartupTot < bStartupTot,
	})

	rows = append(rows, MetricDelta{
		DimensionKey: "t_winopt_dim_system",
		MetricKey:    "t_winopt_cmp_free_ram",
		Before:       fmt.Sprintf("%.2f GB", before.System.FreeRAMGB),
		After:        fmt.Sprintf("%.2f GB", after.System.FreeRAMGB),
		Delta:        fmt.Sprintf("%+.2f GB", after.System.FreeRAMGB-before.System.FreeRAMGB),
		Improved:     after.System.FreeRAMGB > before.System.FreeRAMGB,
	})

	bCFree, aCFree := volumeFreeGB(before.System.Volumes, "C"), volumeFreeGB(after.System.Volumes, "C")
	rows = append(rows, MetricDelta{
		DimensionKey: "t_winopt_dim_storage",
		MetricKey:    "t_winopt_cmp_c_free",
		Before:       fmt.Sprintf("%.2f GB", bCFree),
		After:        fmt.Sprintf("%.2f GB", aCFree),
		Delta:        fmt.Sprintf("%+.2f GB", aCFree-bCFree),
		Improved:     aCFree > bCFree,
	})

	bJunkGB := (before.Storage.UserTempCleanableMB + before.Storage.WindowsTempMB + before.Storage.CrashDumpsMB + before.Storage.UpdaterCachesMB + before.Storage.BrowserCrashpadMB + before.Storage.RecycleBinMB) / 1024.0
	aJunkGB := (after.Storage.UserTempCleanableMB + after.Storage.WindowsTempMB + after.Storage.CrashDumpsMB + after.Storage.UpdaterCachesMB + after.Storage.BrowserCrashpadMB + after.Storage.RecycleBinMB) / 1024.0
	rows = append(rows, MetricDelta{
		DimensionKey: "t_winopt_dim_storage",
		MetricKey:    "t_winopt_cmp_junk_mb",
		Before:       fmt.Sprintf("%.2f GB", bJunkGB),
		After:        fmt.Sprintf("%.2f GB", aJunkGB),
		Delta:        fmt.Sprintf("%+.2f GB", aJunkGB-bJunkGB),
		Improved:     aJunkGB < bJunkGB,
	})

	rows = append(rows, MetricDelta{
		DimensionKey: "t_winopt_dim_storage",
		MetricKey:    "t_winopt_cmp_pagefile",
		Before:       fmt.Sprintf("%.0f GB (%d..%d MB)", before.Storage.PagefileAllocatedGB, before.Storage.PagefileInitialMB, before.Storage.PagefileMaxMB),
		After:        fmt.Sprintf("%.0f GB (%d..%d MB)", after.Storage.PagefileAllocatedGB, after.Storage.PagefileInitialMB, after.Storage.PagefileMaxMB),
		Delta:        fmt.Sprintf("%d..%d MB", after.Storage.PagefileInitialMB, after.Storage.PagefileMaxMB),
		Improved:     after.Storage.PagefileMaxMB > 0 && (before.Storage.PagefileMaxMB == 0 || after.Storage.PagefileMaxMB < before.Storage.PagefileMaxMB),
	})

	return BeforeAfterComparison{
		BeforeAt: before.ScannedAt,
		AfterAt:  after.ScannedAt,
		Rows:     rows,
	}
}

func volumeFreeGB(vols []VolumeInfo, letter string) float64 {
	for _, v := range vols {
		if strings.EqualFold(v.DriveLetter, letter) {
			return v.FreeGB
		}
	}
	return 0
}

// FormatMarkdownReport 导出完整的只读体检/前后对比/备份还原 Markdown 报告，便于复制存档。
func FormatMarkdownReport(rep DiagnosticReport, cmp *BeforeAfterComparison, backup *BackupArtifact) string {
	var b strings.Builder
	b.WriteString("# " + i18n.T("t_winopt_md_title") + "\n\n")
	b.WriteString(fmt.Sprintf("- **Score**: %d / 100 | **Platform**: %s (%s) | **CPU**: %s (%dC/%dT, %s)\n",
		rep.Score, rep.Platform.FormFactor, rep.Platform.Model, rep.Platform.CPUName, rep.Platform.CPUCores, rep.Platform.CPULogical, rep.Platform.CPUHint))
	b.WriteString(fmt.Sprintf("- **GPU**: %s (Driver %s, Modded=%v) | **RAM**: %.1f / %.1f GB (%.1f%%)\n",
		rep.Platform.GPUName, rep.Platform.GPUDriverVersion, rep.Platform.GPUModdedDriver, rep.System.UsedRAMGB, rep.System.TotalRAMGB, rep.System.RAMUsedPct))
	b.WriteString(fmt.Sprintf("- **Network**: %s (%s, GW=%s, DNS=%s, TransparentProxy=%v, Bufferbloat=%s)\n",
		rep.Network.AdapterName, rep.Network.LinkSpeedText, rep.Network.Gateway, strings.Join(rep.Network.DNSServers, ","), rep.Platform.TransparentProxyDetected, rep.Network.Bufferbloat.Grade))
	b.WriteString(fmt.Sprintf("- **Input/GPU**: USB PowerOff %d/%d | MouseAccel=%v | GPU Errors(30d)=%d | KernelPower41(30d)=%d\n",
		rep.InputGPU.USBPowerOffEnabledCount, rep.InputGPU.USBPowerOffTotal, rep.InputGPU.MouseAccelEnabled, rep.InputGPU.GPUErrorCount30d, rep.InputGPU.KernelPower41Count30d))
	b.WriteString(fmt.Sprintf("- **Startup**: Keep=%d / Confirm=%d / Disable=%d\n",
		rep.Startup.KeepCount, rep.Startup.ConfirmCount, rep.Startup.DisableCount))
	b.WriteString(fmt.Sprintf("- **Storage**: Cleanable Temp=%.2f GB (WSL swap excluded=%.2f GB) | CrashDumps=%.0f MB | Pagefile=%.0f GB (Peak %.1f GB)\n\n",
		rep.Storage.UserTempCleanableMB/1024.0, rep.Storage.WSLActiveSwapMB/1024.0, rep.Storage.CrashDumpsMB, rep.Storage.PagefileAllocatedGB, rep.Storage.PagefilePeakGB))

	if len(rep.Browser.Browsers) > 0 {
		b.WriteString("## " + i18n.T("t_winopt_dim_browser") + "\n")
		for _, br := range rep.Browser.Browsers {
			b.WriteString(fmt.Sprintf("- **%s**: %d procs, Private %.2f GB (Tabs %.2f GB, Ext %.2f GB, GPU %.2f GB), Cache %.2f GB, Enabled Ext %d/%d",
				br.Name, br.ProcessCount, br.TotalPrivateMB/1024.0, br.TabPrivateMB/1024.0, br.ExtensionPrivateMB/1024.0, br.GPUPrivateMB/1024.0, br.CleanableCacheMB/1024.0, br.ExtensionsEnabled, br.ExtensionsInstalled))
			if len(br.DuplicateEnabledNames) > 0 {
				b.WriteString(" | Dup: " + strings.Join(br.DuplicateEnabledNames, ", "))
			}
			if len(br.BandwidthSharingExts) > 0 {
				b.WriteString(" | BW-Share: " + strings.Join(br.BandwidthSharingExts, ", "))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	if cmp != nil && len(cmp.Rows) > 0 {
		b.WriteString("## " + i18n.T("t_winopt_subtab_compare") + "\n\n")
		b.WriteString("| Metric | Before | After | Delta |\n|---|---|---|---|\n")
		for _, r := range cmp.Rows {
			b.WriteString(fmt.Sprintf("| %s | %s | %s | %s |\n", i18n.T(r.MetricKey), r.Before, r.After, r.Delta))
		}
		b.WriteString("\n")
	}

	if backup != nil && backup.RollbackAllScript != "" {
		b.WriteString("## " + i18n.T("t_winopt_restore_title") + "\n")
		b.WriteString(fmt.Sprintf("- Backup Dir: `%s`\n", backup.BackupDir))
		b.WriteString(fmt.Sprintf("- Full Rollback: `pwsh.exe -NoProfile -ExecutionPolicy Bypass -File \"%s\"`\n", backup.RollbackAllScript))
		b.WriteString(fmt.Sprintf("- Network Rollback: `pwsh.exe -NoProfile -ExecutionPolicy Bypass -File \"%s\"`\n", backup.RollbackNetScript))
	}
	return b.String()
}
