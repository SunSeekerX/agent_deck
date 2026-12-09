package winopt

import (
	"time"
)

// BuildDemoReport 构造用于 --demo 模式与无头 UI 回归测试的完整 6 维演示诊断快照（零主机副作用）。
func BuildDemoReport() DiagnosticReport {
	now := time.Now()
	rep := DiagnosticReport{
		ScannedAt: now,
		ElapsedMs: 1240,
		Demo:      true,
		Platform: PlatformProfile{
			FormFactor:               FormDesktop,
			Manufacturer:             "Maxsun",
			Model:                    "MS-Terminator B760ITX D4",
			BaseBoard:                "Maxsun MS-Terminator B760ITX D4",
			BIOSVersion:              "E2.3D",
			CPUName:                  "Intel Core i9-14900K (Demo Hybrid)",
			CPUCores:                 24,
			CPULogical:               32,
			GPUName:                  "NVIDIA GeForce RTX 3060 Frankenstein (Demo)",
			GPUDriverVersion:         "576.88",
			FlightSigningEnabled:     true,
			SecureBootEnabled:        false,
			VirtualDisplayCount:      2,
			TransparentProxyDetected: true,
			PrimaryGateway:           "192.168.123.3",
			PrimaryDNS:               "192.168.123.3",
		},
		System: SystemSection{
			OSCaption:       "Windows 11 Pro (Demo)",
			OSBuild:         "26100",
			IsAdmin:         true,
			UptimeHours:     54.2,
			PowerPlanName:   "High Performance",
			PowerPlanGUID:   "8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c",
			TotalRAMGB:      64.0,
			UsedRAMGB:       44.5,
			FreeRAMGB:       19.5,
			RAMUsedPct:      69.5,
			CommittedGB:     86.2,
			CommitLimitGB:   184.0,
			RAMSpeedMHz:     3200,
			RAMSticksCount:  2,
			GPUTempC:        41,
			GPUVRAMUsedMB:   3120,
			GPUVRAMTotalMB:  12288,
			GPUPState:       "P0",
			TrimEnabled:     true,
			TotalProcessCnt: 412,
			LogiAgentPID:    8704,
			LogiAgentCPUSec: 42800,
			LogiAgentMemMB:  310.5,
			Displays: []DisplayModeInfo{
				{DeviceName: `\\.\DISPLAY1`, MonitorName: "AOC U34G2G4R3", Width: 3440, Height: 1440, CurrentHz: 144, MaxHz: 144, IsPrimary: true},
			},
			Volumes: []VolumeInfo{
				{DriveLetter: "C", Label: "os", FileSystem: "NTFS", SizeGB: 500, FreeGB: 179.4, UsedPct: 64.1},
				{DriveLetter: "D", Label: "data", FileSystem: "NTFS", SizeGB: 3315, FreeGB: 230.8, UsedPct: 93.0, NearFull: true},
			},
			PhysicalDisks: []PhysicalDiskInfo{
				{Model: "KIOXIA NVMe 4TB SSD", MediaType: "SSD", BusType: "NVMe", HealthStatus: "Healthy", SizeGB: 3815, TemperatureC: 54, TemperatureMaxC: 83, WearPct: 0, MaxReadLatencyMs: 2140, MaxWriteLatencyMs: 1420},
			},
			TopRAMProcesses: []ProcessFamilyStat{
				{Name: "msedge", Count: 96, WorkingSetMB: 9800, PrivateMB: 16200, TotalCPUSec: 8420},
				{Name: "chrome", Count: 42, WorkingSetMB: 6200, PrivateMB: 8900, TotalCPUSec: 9120},
				{Name: "vmmem", Count: 1, WorkingSetMB: 4800, PrivateMB: 8200, TotalCPUSec: 65000},
				{Name: "logioptionsplus_agent", Count: 1, WorkingSetMB: 120, PrivateMB: 310.5, TotalCPUSec: 42800, AnomalousCPU: true},
			},
		},
		Network: NetworkSection{
			AdapterName:        "Ethernet 3",
			AdapterDesc:        "Realtek Gaming 2.5GbE Family Controller",
			PnPDeviceID:        `PCI\VEN_10EC&DEV_8125\DEMO`,
			IsWiFi:             false,
			LinkSpeedText:      "1 Gbps",
			LinkSpeedMbps:      1000,
			Gateway:            "192.168.123.3",
			DNSServers:         []string{"192.168.123.3"},
			AllowPowerOff:      true,
			EnergyEnabledCount: 3,
			EnergySavingProps: []NICPowerProp{
				{Keyword: "EnableGreenEthernet", DisplayName: "Green Ethernet", CurrentValue: "1", DisplayValue: "Enabled"},
				{Keyword: "PowerSavingMode", DisplayName: "Power Saving Mode", CurrentValue: "1", DisplayValue: "Enabled"},
				{Keyword: "GigaLite", DisplayName: "Gigabit Lite", CurrentValue: "1", DisplayValue: "Enabled"},
			},
			IdlePingGateway:  PingSummary{Target: "192.168.123.3", Sent: 10, Received: 10, AvgMs: 0.4, MaxMs: 1.0, JitterMs: 0.2},
			IdlePingPublic:   PingSummary{Target: "223.5.5.5", Sent: 10, Received: 10, AvgMs: 8.5, P95Ms: 9.0, MaxMs: 9.0, JitterMs: 0.55},
			DNSDomesticAvgMs: 1.45,
			DNSGlobalAvgMs:   11.2,
			Bufferbloat: BufferbloatSummary{
				Tested:         true,
				AvgMbps:        151.0,
				PeakMbps:       156.4,
				IdleWanAvgMs:   8.5,
				LoadedWanAvgMs: 8.3,
				DeltaMs:        0,
				Grade:          "A+",
				BottleneckHint: "isp_or_router",
			},
			BandwidthHintApps: []string{"AudioShare", "RustDesk"},
		},
		Browser: BrowserSection{
			TotalPrivateMB:    25100,
			TotalWorkingSetMB: 16000,
			TotalCacheMB:      2480,
			TotalCrashpadMB:   135,
			Browsers: []BrowserInstanceReport{
				{
					Name: "Edge", ProcessCount: 96, TotalWorkingSetMB: 9800, TotalPrivateMB: 16200,
					TabCount: 74, TabPrivateMB: 12900, ExtensionProcCount: 12, ExtensionPrivateMB: 1520, GPUPrivateMB: 1120,
					UserDataTotalMB: 3930, CleanableCacheMB: 1410, CrashpadMB: 18,
					SleepingTabsEnabled: true, BackgroundModeEnabled: false, StartupBoostEnabled: false,
					ExtensionsInstalled: 52, ExtensionsEnabled: 19, AllURLsExtCount: 11, EnabledWalletCount: 6,
					DuplicateEnabledNames: []string{"BookmarkHub"},
					BandwidthSharingExts:  []string{"Grass Lite Node"},
				},
				{
					Name: "Chrome", ProcessCount: 42, TotalWorkingSetMB: 6200, TotalPrivateMB: 8900,
					TabCount: 24, TabPrivateMB: 6100, ExtensionProcCount: 11, ExtensionPrivateMB: 1380, GPUPrivateMB: 780,
					UserDataTotalMB: 2380, CleanableCacheMB: 1070, CrashpadMB: 117,
					MemorySaverEnabled: true,
					ExtensionsInstalled: 21, ExtensionsEnabled: 18, AllURLsExtCount: 14, EnabledWalletCount: 10,
					OverlappingAdBlockers: []string{"DuckDuckGo Search & Tracker Protection", "Stands AdBlocker"},
				},
			},
		},
		InputGPU: InputGPUSection{
			USBSelectiveSuspendAC:   true,
			USBSelectiveSuspendDC:   true,
			USBPowerOffEnabledCount: 12,
			USBPowerOffTotal:        12,
			USBDevices: []USBPowerDevice{
				{InstanceName: `USB\ROOT_HUB30\DEMO_0`, DeviceName: "USB Root Hub (USB 3.0)", AllowPowerOff: true},
				{InstanceName: `USB\VID_046D&PID_C53F\DEMO_1`, DeviceName: "Logitech Lightspeed Receiver", AllowPowerOff: true},
				{InstanceName: `USB\VID_3434&PID_0210\DEMO_2`, DeviceName: "Keychron Mechanical Keyboard", AllowPowerOff: true},
			},
			MouseAccelEnabled:       true,
			MouseSpeed:              "1",
			MouseThreshold1:         "6",
			MouseThreshold2:         "10",
			HookAndOverlayProcesses: []string{"logioptionsplus_agent", "GroupyCtrl", "Ditto", "RustDesk"},
			VirtualAudioDevices:     []string{"Steam Streaming Speakers", "VB-Audio Virtual Cable"},
			GPUErrorCount30d:        4,
			KernelPower41Count30d:   2,
			LiveKernelReports:       []string{"USBHUB3-20261130-1545.dmp"},
			ErrorSummaries: []GPUErrorSummary{
				{Provider: "nvlddmkm", EventID: 153, Count: 4, LatestAt: "2026-12-08 01:38"},
				{Provider: "Microsoft-Windows-Kernel-Power", EventID: 41, Count: 2, LatestAt: "2026-12-02 18:23"},
			},
		},
		Startup: StartupSection{
			Items: []ClassifiedEntry{
				{ID: "svc:WinDefend", Kind: "service", Name: "Windows Defender", Scope: "Service", Enabled: true, Running: true, Tier: TierKeep, Category: "security", Protected: true, ReasonKey: "t_winopt_startup_reason_security"},
				{ID: "task:\\ThrottleStop", Kind: "sched_task", Name: "ThrottleStop", Scope: `\`, TaskPath: `\`, Enabled: true, Tier: TierKeep, Category: "hardware", Protected: true, ReasonKey: "t_winopt_startup_reason_hardware"},
				{ID: "svc:WSLService", Kind: "service", Name: "WSLService", Scope: "Service", Enabled: true, Running: true, Tier: TierKeep, Category: "dev", Protected: true, ReasonKey: "t_winopt_startup_reason_dev"},
				{ID: "run:HKCU:Docker Desktop", Kind: "startup_run", Name: "Docker Desktop", Scope: "HKCU", Enabled: true, Tier: TierKeep, Category: "dev", Protected: true, ReasonKey: "t_winopt_startup_reason_dev"},
				{ID: "run:HKCU:eCloud", Kind: "startup_run", Name: "eCloud", Scope: "HKCU", Enabled: true, Tier: TierConfirm, Category: "user_app", Protected: false, ReasonKey: "t_winopt_startup_reason_optional"},
				{ID: "run:HKCU:Figma Agent", Kind: "startup_run", Name: "Figma Agent", Scope: "HKCU", Enabled: true, Tier: TierConfirm, Category: "user_app", Protected: false, ReasonKey: "t_winopt_startup_reason_optional"},
				{ID: "run:HKLM:Logitech Download Assistant", Kind: "startup_run", Name: "Logitech Download Assistant", Scope: "HKLM", Enabled: true, Tier: TierDisable, Category: "bloat", Protected: false, ReasonKey: "t_winopt_startup_reason_redundant"},
				{ID: "task:\\AsrAPPShop", Kind: "sched_task", Name: "AsrAPPShop", Scope: `\`, TaskPath: `\`, Enabled: true, Tier: TierDisable, Category: "bloat", Protected: false, ReasonKey: "t_winopt_startup_reason_redundant"},
				{ID: "svc:AlibabaProtect", Kind: "service", Name: "AlibabaProtect", Scope: "Service", Enabled: true, Running: true, Tier: TierDisable, Category: "bloat", Protected: false, ReasonKey: "t_winopt_startup_reason_redundant"},
				{ID: "svc:QiyiService", Kind: "service", Name: "QiyiService", Scope: "Service", Enabled: true, Running: true, Tier: TierDisable, Category: "bloat", Protected: false, ReasonKey: "t_winopt_startup_reason_redundant"},
			},
		},
		Storage: StorageSection{
			UserTempTotalMB:     12496,
			WSLActiveSwapMB:     8228,
			WSLActiveSwapDir:    "FF253ABA-DEMO",
			UserTempCleanableMB: 4268,
			WindowsTempMB:       80,
			CrashDumpsMB:        598,
			BrowserCrashpadMB:   135,
			UpdaterCachesMB:     2436,
			UpdaterCacheDirs: []DirSizeEntry{
				{Name: "orca-updater", Path: `C:\Users\demo\AppData\Local\orca-updater`, SizeMB: 422},
				{Name: "kirocrew-desktop-updater", Path: `C:\Users\demo\AppData\Local\kirocrew-desktop-updater`, SizeMB: 758},
			},
			RecycleBinMB:        183,
			RecycleBinItems:     13,
			PagefileAutoManaged: false,
			PagefileActivePath:  `D:\pagefile.sys`,
			PagefileAllocatedGB: 120,
			PagefileCurrentGB:   15.1,
			PagefilePeakGB:      26.7,
			PagefileInitialMB:   0,
			PagefileMaxMB:       0,
			PagefileBloated:     true,
		},
	}
	RecalculateStartupCounts(&rep.Startup)
	DetectPlatformGuardrails(&rep)
	rep.Score = ComputeHealthScore(rep)
	rep.Recommendations = BuildRecommendations(rep)
	return rep
}

// SimulateDemoApply 在 Demo 模式或单测中零副作用模拟应用所选动作并生成优化后快照与对比结果。
func SimulateDemoApply(baseline DiagnosticReport, actionIDs []ActionID) (ApplyResult, DiagnosticReport, error) {
	req := ApplyRequest{ActionIDs: actionIDs, Baseline: baseline}
	if err := ValidateApplyRequest(req); err != nil {
		return ApplyResult{}, DiagnosticReport{}, err
	}
	after := baseline
	after.ScannedAt = time.Now()
	// 深拷贝切片避免修改 baseline
	after.System.Volumes = append([]VolumeInfo(nil), baseline.System.Volumes...)
	after.InputGPU.USBDevices = append([]USBPowerDevice(nil), baseline.InputGPU.USBDevices...)
	after.Network.EnergySavingProps = append([]NICPowerProp(nil), baseline.Network.EnergySavingProps...)
	after.Startup.Items = append([]ClassifiedEntry(nil), baseline.Startup.Items...)

	now := time.Now()
	res := ApplyResult{
		ExecutedAt: now,
		Backup: BackupArtifact{
			CreatedAt:         now,
			BackupDir:         `demo://WinOpt_Backup_Demo`,
			ManifestPath:      `demo://WinOpt_Backup_Demo/backup_manifest.json`,
			RollbackAllScript: `demo://WinOpt_Backup_Demo/rollback_all.ps1`,
			RollbackNetScript: `demo://WinOpt_Backup_Demo/rollback_network.ps1`,
			ReadmePath:        `demo://WinOpt_Backup_Demo/README_RESTORE.txt`,
			FileCount:         5,
		},
	}

	set := map[ActionID]bool{}
	for _, id := range actionIDs {
		set[id] = true
	}

	if set[ActionDisableUSBPower] {
		after.InputGPU.USBSelectiveSuspendAC = false
		after.InputGPU.USBSelectiveSuspendDC = false
		after.InputGPU.USBPowerOffEnabledCount = 0
		for i := range after.InputGPU.USBDevices {
			after.InputGPU.USBDevices[i].AllowPowerOff = false
		}
		res.Results = append(res.Results, ActionExecResult{ID: ActionDisableUSBPower, Success: true})
	}
	if set[ActionDisableMouseAccel] {
		after.InputGPU.MouseAccelEnabled = false
		after.InputGPU.MouseSpeed = "0"
		after.InputGPU.MouseThreshold1 = "0"
		after.InputGPU.MouseThreshold2 = "0"
		res.Results = append(res.Results, ActionExecResult{ID: ActionDisableMouseAccel, Success: true})
	}
	if set[ActionRestartRunawayLogi] {
		after.System.LogiAgentCPUSec = 12.4
		after.System.LogiAgentMemMB = 88.0
		after.System.FreeRAMGB = round2(after.System.FreeRAMGB + 0.25)
		res.Results = append(res.Results, ActionExecResult{ID: ActionRestartRunawayLogi, Success: true})
	}
	if set[ActionDisableNICPowerSave] {
		after.Network.AllowPowerOff = false
		after.Network.EnergyEnabledCount = 0
		for i := range after.Network.EnergySavingProps {
			after.Network.EnergySavingProps[i].CurrentValue = "0"
			after.Network.EnergySavingProps[i].DisplayValue = "Disabled"
		}
		after.Network.IdlePingPublic.JitterMs = 0.35
		res.WatchdogLog = "CONFIRMED_OK: Gateway=True WAN=True. Exiting cleanly."
		res.Results = append(res.Results, ActionExecResult{ID: ActionDisableNICPowerSave, Success: true})
	}
	if set[ActionDisableRedundantItems] || set[ActionDisableOptionalNonDev] {
		for i := range after.Startup.Items {
			it := &after.Startup.Items[i]
			if it.Protected {
				continue
			}
			if set[ActionDisableRedundantItems] && it.Tier == TierDisable {
				it.Enabled = false
				it.Running = false
			}
			if set[ActionDisableOptionalNonDev] && it.Tier == TierConfirm && it.Category == "user_app" {
				it.Enabled = false
				it.Running = false
			}
		}
		after.System.FreeRAMGB = round2(after.System.FreeRAMGB + 1.8)
		res.Results = append(res.Results, ActionExecResult{ID: ActionDisableRedundantItems, Success: true})
	}
	if set[ActionCapPagefile] {
		after.Storage.PagefileInitialMB = 16384
		after.Storage.PagefileMaxMB = 49152
		after.Storage.PagefileBloated = false
		res.NeedsReboot = true
		res.Results = append(res.Results, ActionExecResult{ID: ActionCapPagefile, Success: true, NeedsReboot: true})
	}
	if set[ActionCleanTempSafe] {
		freed := after.Storage.UserTempCleanableMB*0.92 + after.Storage.WindowsTempMB + after.Storage.CrashDumpsMB + after.Storage.BrowserCrashpadMB
		after.Storage.UserTempCleanableMB = round2(after.Storage.UserTempCleanableMB * 0.08)
		after.Storage.WindowsTempMB = 1
		after.Storage.CrashDumpsMB = 0
		after.Storage.BrowserCrashpadMB = 0
		res.ImmediateFreedMB = round2(res.ImmediateFreedMB + freed)
		res.Results = append(res.Results, ActionExecResult{ID: ActionCleanTempSafe, Success: true, FreedMB: round2(freed)})
	}
	if set[ActionCleanUpdaterCaches] {
		freed := after.Storage.UpdaterCachesMB
		after.Storage.UpdaterCachesMB = 0
		after.Storage.UpdaterCacheDirs = nil
		res.ImmediateFreedMB = round2(res.ImmediateFreedMB + freed)
		res.Results = append(res.Results, ActionExecResult{ID: ActionCleanUpdaterCaches, Success: true, FreedMB: round2(freed)})
	}
	if set[ActionEmptyRecycleBin] {
		freed := after.Storage.RecycleBinMB
		after.Storage.RecycleBinMB = 0
		after.Storage.RecycleBinItems = 0
		res.ImmediateFreedMB = round2(res.ImmediateFreedMB + freed)
		res.Results = append(res.Results, ActionExecResult{ID: ActionEmptyRecycleBin, Success: true, FreedMB: round2(freed)})
	}

	if res.ImmediateFreedMB > 0 {
		for i := range after.System.Volumes {
			if after.System.Volumes[i].DriveLetter == "C" {
				after.System.Volumes[i].FreeGB = round2(after.System.Volumes[i].FreeGB + res.ImmediateFreedMB/1024.0)
			}
		}
	}

	res.AppliedCount = len(res.Results)
	RecalculateStartupCounts(&after.Startup)
	DetectPlatformGuardrails(&after)
	after.Score = ComputeHealthScore(after)
	after.Recommendations = BuildRecommendations(after)
	return res, after, nil
}
