package ui

import (
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/drivers/winclean"
	junkcleaner "agent_deck/internal/modules/junk_cleaner"
)

// LoadDemoData 加载演示模式下的拟真垃圾清理数据（不读写真实系统磁盘）。
func (m *Module) LoadDemoData() {
	now := time.Now()
	items := []junkcleaner.ScannedItem{
		{
			Rule: junkcleaner.CleanRule{
				ID:             "sys_user_temp",
				Category:       winclean.CatSystem,
				Kind:           junkcleaner.KindDirTree,
				Tier:           winclean.TierSafe,
				DefaultChecked: true,
				TitleKey:       "t_cleaner_rule_user_temp",
				WhatKey:        "t_cleaner_exp_user_temp_what",
				WhyKey:         "t_cleaner_exp_user_temp_why",
				EffectKey:      "t_cleaner_exp_no_side_effect",
				OlderThanHours: 24,
			},
			SizeBytes: 642 * (1 << 20),
			FileCount: 1840,
		},
		{
			Rule: junkcleaner.CleanRule{
				ID:             "sys_gpu_shaders",
				Category:       winclean.CatSystem,
				Kind:           junkcleaner.KindDirTree,
				Tier:           winclean.TierSafe,
				DefaultChecked: true,
				TitleKey:       "t_cleaner_rule_gpu_shaders",
				WhatKey:        "t_cleaner_exp_shader_what",
				WhyKey:         "t_cleaner_exp_rebuild_auto",
				EffectKey:      "t_cleaner_exp_shader_effect",
			},
			SizeBytes: 518 * (1 << 20),
			FileCount: 620,
		},
		{
			Rule: junkcleaner.CleanRule{
				ID:                "browser_edge",
				Category:          winclean.CatBrowser,
				Kind:              junkcleaner.KindDirTree,
				Tier:              winclean.TierSafe,
				DefaultChecked:    true,
				TitleKey:          "t_cleaner_rule_edge",
				WhatKey:           "t_cleaner_exp_browser_what",
				WhyKey:            "t_cleaner_exp_rebuild_auto",
				EffectKey:         "t_cleaner_exp_browser_effect",
				ConflictProcesses: []string{"msedge.exe"},
			},
			SizeBytes: 1120 * (1 << 20),
			FileCount: 4102,
		},
		{
			Rule: junkcleaner.CleanRule{
				ID:                "browser_chrome",
				Category:          winclean.CatBrowser,
				Kind:              junkcleaner.KindDirTree,
				Tier:              winclean.TierSafe,
				DefaultChecked:    true,
				TitleKey:          "t_cleaner_rule_chrome",
				WhatKey:           "t_cleaner_exp_browser_what",
				WhyKey:            "t_cleaner_exp_rebuild_auto",
				EffectKey:         "t_cleaner_exp_browser_effect",
				ConflictProcesses: []string{"chrome.exe"},
			},
			SizeBytes:        840 * (1 << 20),
			FileCount:        3210,
			RunningConflicts: []string{"chrome.exe"},
		},
		{
			Rule: junkcleaner.CleanRule{
				ID:             "app_ai_agent_caches",
				Category:       winclean.CatApps,
				Kind:           junkcleaner.KindDirTree,
				Tier:           winclean.TierSafe,
				DefaultChecked: true,
				TitleKey:       "t_cleaner_rule_ai_caches",
				WhatKey:        "t_cleaner_exp_ai_what",
				WhyKey:         "t_cleaner_exp_ai_why",
				EffectKey:      "t_cleaner_exp_ai_effect",
			},
			SizeBytes: 312 * (1 << 20),
			FileCount: 980,
		},
		{
			Rule: junkcleaner.CleanRule{
				ID:             "drv_old_packages",
				Category:       winclean.CatDrivers,
				Kind:           junkcleaner.KindOldDrivers,
				Tier:           winclean.TierReview,
				DefaultChecked: false,
				NeedsAdmin:     true,
				TitleKey:       "t_cleaner_rule_old_drivers",
				WhatKey:        "t_cleaner_exp_olddrv_what",
				WhyKey:         "t_cleaner_exp_olddrv_why",
				EffectKey:      "t_cleaner_exp_olddrv_effect",
			},
			SizeBytes: 1796 * (1 << 20),
			FileCount: 6,
		},
		{
			Rule: junkcleaner.CleanRule{
				ID:             "sys_recycle_bin",
				Category:       winclean.CatSystem,
				Kind:           junkcleaner.KindRecycleBin,
				Tier:           winclean.TierReview,
				DefaultChecked: false,
				TitleKey:       "t_cleaner_rule_recycle_bin",
				WhatKey:        "t_cleaner_exp_recycle_what",
				WhyKey:         "t_cleaner_exp_recycle_why",
				EffectKey:      "t_cleaner_exp_recycle_effect",
			},
			SizeBytes: 2450 * (1 << 20),
			FileCount: 84,
		},
	}

	m.ws.Report = junkcleaner.ScanReport{
		Items:            items,
		SafeTotalBytes:   (642 + 518 + 1120 + 840 + 312) * (1 << 20),
		ReviewTotalBytes: (1796 + 2450) * (1 << 20),
		WinSxSBytes:      1480 * (1 << 20),
		WindowsOldBytes:  0,
		ScannedAt:        now,
		ElapsedMs:        380,
	}
	m.ws.CheckedIDs.Clear()
	for _, it := range items {
		if it.Rule.DefaultChecked && len(it.RunningConflicts) == 0 {
			m.ws.CheckedIDs.Set(it.Rule.ID, true)
		}
	}
	m.ws.ArtifactHits = []winclean.ArtifactHit{
		{
			ID:           "art_demo_web",
			ProjectRoot:  `D:\code\legacy_portal`,
			ProjectName:  "legacy_portal",
			ArtifactPath: `D:\code\legacy_portal\node_modules`,
			ArtifactName: "node_modules",
			Ecosystem:    "node",
			SizeBytes:    940 * (1 << 20),
			FileCount:    34210,
			LastActivity: now.AddDate(0, -3, 0),
			InactiveDays: 92,
			HasHardlinks: true,
			Tier:         winclean.TierReview,
		},
		{
			ID:           "art_demo_rust",
			ProjectRoot:  `D:\code\cli_tool_rs`,
			ProjectName:  "cli_tool_rs",
			ArtifactPath: `D:\code\cli_tool_rs\target`,
			ArtifactName: "target",
			Ecosystem:    "rust",
			SizeBytes:    2380 * (1 << 20),
			FileCount:    8420,
			LastActivity: now.AddDate(0, -2, 0),
			InactiveDays: 64,
			Tier:         winclean.TierReview,
		},
	}
	m.ws.WSLVHDXList = []host.DiskWSLVHDXInfo{
		{Distro: "Ubuntu-24.04", VHDXPath: `C:\Users\dev\AppData\Local\Packages\Ubuntu\ext4.vhdx`, SizeBytes: 18 * (1 << 30)},
	}
	m.ws.cfg.TotalFreedBytes = 14 * (1 << 30)
	m.ws.Scanned = true
	m.ws.ArtifactsLoaded = true
	m.ws.rev.Bump()
	m.bumpAll()
}

// RefreshDemoLocalizedData 在语言热切换时触发视图重绘。
func (m *Module) RefreshDemoLocalizedData() {
	m.ws.rev.Bump()
	m.bumpAll()
}
