package junkcleaner

import (
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/drivers/winclean"
)

// RuleKind 定义清理规则的底层执行机制（零注册表操作）。
type RuleKind string

const (
	KindDirTree        RuleKind = "dir_tree"        // 目录树安全清理（支持年龄宽限与文件名通配）
	KindVolumeCache    RuleKind = "volume_cache"    // 官方 COM VolumeCaches 白名单处理器
	KindWUDownload     RuleKind = "wu_download"     // SCM 停启 wuauserv/bits 清理 SoftwareDistribution\Download
	KindRecycleBin     RuleKind = "recycle_bin"     // Windows 回收站清空
	KindDownloadsOld   RuleKind = "downloads_old"   // 下载目录超过 30 天旧安装器（不含 .img 与自身 exe）
	KindEcoCache       RuleKind = "eco_cache"       // 联动 env_manager 开发生态缓存
	KindOldDrivers     RuleKind = "old_drivers"     // 联动 L2 windrv 过期 DriverStore 驱动包
	KindWinapp2Rule    RuleKind = "winapp2_rule"    // 经严筛净化后的外部 Winapp2.ini 纯文件缓存规则
)

// TargetDirSpec 描述单条目录清理目标（支持通配文件名与递归选项）。
type TargetDirSpec struct {
	AllowedRoot string
	Path        string
	Patterns    []string // 为空表示全部文件
	Recurse     bool
	KeepRoot    bool
}

// CleanRule 定义一条透明可解释的清理项规格（含 What / Why / Effect 三段式说明）。
type CleanRule struct {
	ID                string              `json:"id"`
	Category          winclean.CategoryID `json:"category"`
	Kind              RuleKind            `json:"kind"`
	Tier              winclean.RiskTier   `json:"tier"`
	DefaultChecked    bool                `json:"defaultChecked"`
	NeedsAdmin        bool                `json:"needsAdmin"`
	TitleKey          string              `json:"titleKey,omitempty"`
	TitleLiteral      string              `json:"titleLiteral,omitempty"` // 供动态生态名或社区规则使用
	WhatKey           string              `json:"whatKey"`
	WhyKey            string              `json:"whyKey"`
	EffectKey         string              `json:"effectKey"`
	OlderThanHours    int                 `json:"olderThanHours,omitempty"`
	ConflictProcesses []string            `json:"conflictProcesses,omitempty"`
	VolumeCacheName   string              `json:"volumeCacheName,omitempty"`
	EcoCacheID        string              `json:"ecoCacheId,omitempty"`
	Targets           []TargetDirSpec     `json:"-"`
}

// BuiltinRules 构建 100% 自研 MIT 纯净内置清理规则集（严禁任何注册表清理，严格隔离浏览器登录态与 AI 会话记忆）。
func BuiltinRules() []CleanRule {
	home, _ := os.UserHomeDir()
	localApp := os.Getenv("LOCALAPPDATA")
	if localApp == "" && home != "" {
		localApp = filepath.Join(home, "AppData", "Local")
	}
	roamingApp := os.Getenv("APPDATA")
	if roamingApp == "" && home != "" {
		roamingApp = filepath.Join(home, "AppData", "Roaming")
	}
	localLow := ""
	if home != "" {
		localLow = filepath.Join(home, "AppData", "LocalLow")
	}
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	progData := os.Getenv("ProgramData")
	if progData == "" {
		progData = `C:\ProgramData`
	}
	userTemp := os.TempDir()

	rules := []CleanRule{
		// ==================== 一、系统临时与缓存 ====================
		{
			ID:             "sys_user_temp",
			Category:       winclean.CatSystem,
			Kind:           KindDirTree,
			Tier:           winclean.TierSafe,
			DefaultChecked: true,
			TitleKey:       "t_cleaner_rule_user_temp",
			WhatKey:        "t_cleaner_exp_user_temp_what",
			WhyKey:         "t_cleaner_exp_user_temp_why",
			EffectKey:      "t_cleaner_exp_no_side_effect",
			OlderThanHours: 24,
			Targets:        nonEmptyTargets(TargetDirSpec{AllowedRoot: userTemp, Path: userTemp, Recurse: true, KeepRoot: true}),
		},
		{
			ID:             "sys_win_temp",
			Category:       winclean.CatSystem,
			Kind:           KindDirTree,
			Tier:           winclean.TierSafe,
			DefaultChecked: true,
			NeedsAdmin:     true,
			TitleKey:       "t_cleaner_rule_win_temp",
			WhatKey:        "t_cleaner_exp_win_temp_what",
			WhyKey:         "t_cleaner_exp_user_temp_why",
			EffectKey:      "t_cleaner_exp_no_side_effect",
			OlderThanHours: 24,
			Targets:        nonEmptyTargets(TargetDirSpec{AllowedRoot: filepath.Join(winDir, "Temp"), Path: filepath.Join(winDir, "Temp"), Recurse: true, KeepRoot: true}),
		},
		{
			ID:             "sys_thumb_cache",
			Category:       winclean.CatSystem,
			Kind:           KindDirTree,
			Tier:           winclean.TierSafe,
			DefaultChecked: true,
			TitleKey:       "t_cleaner_rule_thumb_cache",
			WhatKey:        "t_cleaner_exp_thumb_what",
			WhyKey:         "t_cleaner_exp_rebuild_auto",
			EffectKey:      "t_cleaner_exp_thumb_effect",
			Targets: nonEmptyTargets(TargetDirSpec{
				AllowedRoot: filepath.Join(localApp, "Microsoft", "Windows", "Explorer"),
				Path:        filepath.Join(localApp, "Microsoft", "Windows", "Explorer"),
				Patterns:    []string{"thumbcache_*.db", "iconcache_*.db"},
				Recurse:     false,
				KeepRoot:    true,
			}),
		},
		{
			ID:             "sys_gpu_shaders",
			Category:       winclean.CatSystem,
			Kind:           KindDirTree,
			Tier:           winclean.TierSafe,
			DefaultChecked: true,
			TitleKey:       "t_cleaner_rule_gpu_shaders",
			WhatKey:        "t_cleaner_exp_shader_what",
			WhyKey:         "t_cleaner_exp_rebuild_auto",
			EffectKey:      "t_cleaner_exp_shader_effect",
			Targets: nonEmptyTargets(
				keepRootTarget(filepath.Join(localApp, "D3DSCache")),
				keepRootTarget(filepath.Join(localApp, "NVIDIA", "DXCache")),
				keepRootTarget(filepath.Join(localApp, "NVIDIA", "GLCache")),
				keepRootTarget(filepath.Join(localApp, "NVIDIA Corporation", "NV_Cache")),
				keepRootTarget(filepath.Join(roamingApp, "NVIDIA", "ComputeCache")),
				keepRootTarget(filepath.Join(localLow, "NVIDIA", "DXCache")),
				keepRootTarget(filepath.Join(localLow, "NVIDIA", "PerDriverVersion", "DXCache")),
				keepRootTarget(filepath.Join(localApp, "AMD", "DxCache")),
				keepRootTarget(filepath.Join(localApp, "AMD", "DxcCache")),
				keepRootTarget(filepath.Join(localApp, "AMD", "GLCache")),
				keepRootTarget(filepath.Join(localLow, "Intel", "ShaderCache")),
			),
		},
		{
			ID:             "sys_wer_dumps",
			Category:       winclean.CatSystem,
			Kind:           KindDirTree,
			Tier:           winclean.TierSafe,
			DefaultChecked: true,
			TitleKey:       "t_cleaner_rule_wer_dumps",
			WhatKey:        "t_cleaner_exp_wer_what",
			WhyKey:         "t_cleaner_exp_wer_why",
			EffectKey:      "t_cleaner_exp_no_side_effect",
			Targets: nonEmptyTargets(
				keepRootTarget(filepath.Join(localApp, "CrashDumps")),
				keepRootTarget(filepath.Join(localApp, "Microsoft", "Windows", "WER", "ReportArchive")),
				keepRootTarget(filepath.Join(localApp, "Microsoft", "Windows", "WER", "ReportQueue")),
				keepRootTarget(filepath.Join(localApp, "Microsoft", "Windows", "WER", "Temp")),
			),
		},
		{
			ID:             "sys_system_dumps",
			Category:       winclean.CatSystem,
			Kind:           KindDirTree,
			Tier:           winclean.TierSafe,
			DefaultChecked: true,
			NeedsAdmin:     true,
			TitleKey:       "t_cleaner_rule_sys_dumps",
			WhatKey:        "t_cleaner_exp_sysdump_what",
			WhyKey:         "t_cleaner_exp_wer_why",
			EffectKey:      "t_cleaner_exp_no_side_effect",
			Targets: nonEmptyTargets(
				keepRootTarget(filepath.Join(winDir, "Minidump")),
				keepRootTarget(filepath.Join(progData, "Microsoft", "Windows", "WER", "ReportArchive")),
				keepRootTarget(filepath.Join(progData, "Microsoft", "Windows", "WER", "ReportQueue")),
			),
		},
		{
			ID:             "sys_cbs_logs",
			Category:       winclean.CatSystem,
			Kind:           KindDirTree,
			Tier:           winclean.TierSafe,
			DefaultChecked: true,
			NeedsAdmin:     true,
			TitleKey:       "t_cleaner_rule_cbs_logs",
			WhatKey:        "t_cleaner_exp_cbs_what",
			WhyKey:         "t_cleaner_exp_cbs_why",
			EffectKey:      "t_cleaner_exp_no_side_effect",
			OlderThanHours: 168, // 仅清 7 天前归档日志
			Targets: nonEmptyTargets(TargetDirSpec{
				AllowedRoot: filepath.Join(winDir, "Logs", "CBS"),
				Path:        filepath.Join(winDir, "Logs", "CBS"),
				Patterns:    []string{"CbsPersist_*.log", "CbsPersist_*.cab"},
				Recurse:     false,
				KeepRoot:    true,
			}),
		},
		{
			ID:             "sys_wu_download",
			Category:       winclean.CatSystem,
			Kind:           KindWUDownload,
			Tier:           winclean.TierSafe,
			DefaultChecked: true,
			NeedsAdmin:     true,
			TitleKey:       "t_cleaner_rule_wu_download",
			WhatKey:        "t_cleaner_exp_wu_what",
			WhyKey:         "t_cleaner_exp_wu_why",
			EffectKey:      "t_cleaner_exp_wu_effect",
			Targets:        nonEmptyTargets(keepRootTarget(filepath.Join(winDir, "SoftwareDistribution", "Download"))),
		},
		{
			ID:              "sys_delivery_opt",
			Category:        winclean.CatSystem,
			Kind:            KindVolumeCache,
			Tier:            winclean.TierSafe,
			DefaultChecked:  true,
			NeedsAdmin:      true,
			TitleKey:        "t_cleaner_rule_delivery_opt",
			WhatKey:         "t_cleaner_exp_do_what",
			WhyKey:          "t_cleaner_exp_rebuild_auto",
			EffectKey:       "t_cleaner_exp_no_side_effect",
			VolumeCacheName: "Delivery Optimization Files",
		},
		{
			ID:             "sys_recycle_bin",
			Category:       winclean.CatSystem,
			Kind:           KindRecycleBin,
			Tier:           winclean.TierReview,
			DefaultChecked: false,
			TitleKey:       "t_cleaner_rule_recycle_bin",
			WhatKey:        "t_cleaner_exp_recycle_what",
			WhyKey:         "t_cleaner_exp_recycle_why",
			EffectKey:      "t_cleaner_exp_recycle_effect",
		},
		{
			ID:             "sys_downloads_old",
			Category:       winclean.CatSystem,
			Kind:           KindDownloadsOld,
			Tier:           winclean.TierReview,
			DefaultChecked: false,
			TitleKey:       "t_cleaner_rule_dl_installers",
			WhatKey:        "t_cleaner_exp_dl_what",
			WhyKey:         "t_cleaner_exp_dl_why",
			EffectKey:      "t_cleaner_exp_dl_effect",
			OlderThanHours: 30 * 24,
		},
		{
			ID:             "sys_gpu_unpackers",
			Category:       winclean.CatSystem,
			Kind:           KindDirTree,
			Tier:           winclean.TierReview,
			DefaultChecked: false,
			NeedsAdmin:     true,
			TitleKey:       "t_cleaner_rule_gpu_unpackers",
			WhatKey:        "t_cleaner_exp_unpacker_what",
			WhyKey:         "t_cleaner_exp_unpacker_why",
			EffectKey:      "t_cleaner_exp_no_side_effect",
			Targets: nonEmptyTargets(
				keepRootTarget(`C:\NVIDIA`),
				keepRootTarget(`C:\AMD`),
				keepRootTarget(filepath.Join(progData, "NVIDIA Corporation", "Downloader")),
			),
		},

		// ==================== 二、主流浏览器纯缓存（严格零 Cookie / 密码 / 扩展数据） ====================
		{
			ID:                "browser_chrome",
			Category:          winclean.CatBrowser,
			Kind:              KindDirTree,
			Tier:              winclean.TierSafe,
			DefaultChecked:    true,
			TitleKey:          "t_cleaner_rule_chrome",
			WhatKey:           "t_cleaner_exp_browser_what",
			WhyKey:            "t_cleaner_exp_rebuild_auto",
			EffectKey:         "t_cleaner_exp_browser_effect",
			ConflictProcesses: []string{"chrome.exe"},
			Targets:           discoverChromiumCacheTargets(filepath.Join(localApp, "Google", "Chrome", "User Data")),
		},
		{
			ID:                "browser_edge",
			Category:          winclean.CatBrowser,
			Kind:              KindDirTree,
			Tier:              winclean.TierSafe,
			DefaultChecked:    true,
			TitleKey:          "t_cleaner_rule_edge",
			WhatKey:           "t_cleaner_exp_browser_what",
			WhyKey:            "t_cleaner_exp_rebuild_auto",
			EffectKey:         "t_cleaner_exp_browser_effect",
			ConflictProcesses: []string{"msedge.exe"},
			Targets:           discoverChromiumCacheTargets(filepath.Join(localApp, "Microsoft", "Edge", "User Data")),
		},
		{
			ID:                "browser_brave",
			Category:          winclean.CatBrowser,
			Kind:              KindDirTree,
			Tier:              winclean.TierSafe,
			DefaultChecked:    true,
			TitleKey:          "t_cleaner_rule_brave",
			WhatKey:           "t_cleaner_exp_browser_what",
			WhyKey:            "t_cleaner_exp_rebuild_auto",
			EffectKey:         "t_cleaner_exp_browser_effect",
			ConflictProcesses: []string{"brave.exe"},
			Targets:           discoverChromiumCacheTargets(filepath.Join(localApp, "BraveSoftware", "Brave-Browser", "User Data")),
		},
		{
			ID:                "browser_firefox",
			Category:          winclean.CatBrowser,
			Kind:              KindDirTree,
			Tier:              winclean.TierSafe,
			DefaultChecked:    true,
			TitleKey:          "t_cleaner_rule_firefox",
			WhatKey:           "t_cleaner_exp_browser_what",
			WhyKey:            "t_cleaner_exp_rebuild_auto",
			EffectKey:         "t_cleaner_exp_browser_effect",
			ConflictProcesses: []string{"firefox.exe"},
			Targets:           discoverFirefoxCacheTargets(filepath.Join(localApp, "Mozilla", "Firefox", "Profiles")),
		},

		// ==================== 三、常用桌面与 AI 开发者软件纯缓存 ====================
		{
			ID:                "app_vscode",
			Category:          winclean.CatApps,
			Kind:              KindDirTree,
			Tier:              winclean.TierSafe,
			DefaultChecked:    true,
			TitleKey:          "t_cleaner_rule_vscode",
			WhatKey:           "t_cleaner_exp_ide_what",
			WhyKey:            "t_cleaner_exp_rebuild_auto",
			EffectKey:         "t_cleaner_exp_ide_effect",
			ConflictProcesses: []string{"code.exe"},
			Targets:           discoverElectronAppCaches(filepath.Join(roamingApp, "Code")),
		},
		{
			ID:                "app_cursor",
			Category:          winclean.CatApps,
			Kind:              KindDirTree,
			Tier:              winclean.TierSafe,
			DefaultChecked:    true,
			TitleKey:          "t_cleaner_rule_cursor",
			WhatKey:           "t_cleaner_exp_ide_what",
			WhyKey:            "t_cleaner_exp_rebuild_auto",
			EffectKey:         "t_cleaner_exp_ide_effect",
			ConflictProcesses: []string{"cursor.exe"},
			Targets:           discoverElectronAppCaches(filepath.Join(roamingApp, "Cursor")),
		},
		{
			ID:                "app_comm_caches",
			Category:          winclean.CatApps,
			Kind:              KindDirTree,
			Tier:              winclean.TierSafe,
			DefaultChecked:    true,
			TitleKey:          "t_cleaner_rule_comm_apps",
			WhatKey:           "t_cleaner_exp_comm_what",
			WhyKey:            "t_cleaner_exp_rebuild_auto",
			EffectKey:         "t_cleaner_exp_comm_effect",
			ConflictProcesses: []string{"discord.exe", "slack.exe"},
			Targets: append(
				discoverElectronAppCaches(filepath.Join(roamingApp, "discord")),
				discoverElectronAppCaches(filepath.Join(roamingApp, "Slack"))...,
			),
		},
		{
			ID:             "app_ai_agent_caches",
			Category:       winclean.CatApps,
			Kind:           KindDirTree,
			Tier:           winclean.TierSafe,
			DefaultChecked: true,
			TitleKey:       "t_cleaner_rule_ai_caches",
			WhatKey:        "t_cleaner_exp_ai_what",
			WhyKey:         "t_cleaner_exp_ai_why",
			EffectKey:      "t_cleaner_exp_ai_effect",
			Targets: nonEmptyTargets(
				keepRootTarget(filepath.Join(home, ".claude", "cache")),
				keepRootTarget(filepath.Join(home, ".claude", "downloads")),
				keepRootTarget(filepath.Join(home, ".claude", "debug")),
				keepRootTarget(filepath.Join(home, ".claude", "logs")),
				keepRootTarget(filepath.Join(home, ".claude", "shell-snapshots")),
				keepRootTarget(filepath.Join(home, ".codex", "log")),
			),
		},
	}

	return rules
}

func keepRootTarget(dir string) TargetDirSpec {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" || clean == "." {
		return TargetDirSpec{}
	}
	return TargetDirSpec{
		AllowedRoot: clean,
		Path:        clean,
		Recurse:     true,
		KeepRoot:    true,
	}
}

func nonEmptyTargets(specs ...TargetDirSpec) []TargetDirSpec {
	out := make([]TargetDirSpec, 0, len(specs))
	for _, s := range specs {
		if strings.TrimSpace(s.Path) == "" || strings.TrimSpace(s.AllowedRoot) == "" {
			continue
		}
		if winclean.IsProtectedCleanPath(s.Path) && !s.KeepRoot {
			continue
		}
		out = append(out, s)
	}
	return out
}

// discoverChromiumCacheTargets 严格仅收录纯缓存子目录，100% 物理避开 Network\Cookies、Login Data、IndexedDB 与 Service Worker。
func discoverChromiumCacheTargets(userDataDir string) []TargetDirSpec {
	if strings.TrimSpace(userDataDir) == "" {
		return nil
	}
	fi, err := os.Stat(userDataDir)
	if err != nil || !fi.IsDir() {
		return nil
	}
	var out []TargetDirSpec
	topCaches := []string{"ShaderCache", "GrShaderCache", "GraphiteDawnCache", "GPUPersistentCache", "Crashpad", "component_crx_cache", "extensions_crx_cache"}
	for _, sub := range topCaches {
		p := filepath.Join(userDataDir, sub)
		if _, serr := os.Stat(p); serr == nil {
			out = append(out, keepRootTarget(p))
		}
	}
	entries, err := os.ReadDir(userDataDir)
	if err != nil {
		return out
	}
	profCaches := []string{"Cache", "Code Cache", "GPUCache", "Media Cache", "DawnGraphiteCache", "DawnWebGPUCache"}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.EqualFold(name, "Default") && !strings.HasPrefix(strings.ToLower(name), "profile ") {
			continue
		}
		for _, sub := range profCaches {
			p := filepath.Join(userDataDir, name, sub)
			if _, serr := os.Stat(p); serr == nil {
				out = append(out, keepRootTarget(p))
			}
		}
	}
	return out
}

// discoverFirefoxCacheTargets 严格仅扫描 %LOCALAPPDATA%\Mozilla\Firefox\Profiles 侧，物理隔离 %APPDATA% 登录/书签/cert9.db。
func discoverFirefoxCacheTargets(profilesDir string) []TargetDirSpec {
	entries, err := os.ReadDir(profilesDir)
	if err != nil {
		return nil
	}
	var out []TargetDirSpec
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		for _, sub := range []string{"cache2", "startupCache", "thumbnails", "jumpListCache"} {
			p := filepath.Join(profilesDir, e.Name(), sub)
			if _, serr := os.Stat(p); serr == nil {
				out = append(out, keepRootTarget(p))
			}
		}
	}
	return out
}

// discoverElectronAppCaches 仅收录 Electron/IDE 纯缓存与日志子目录，绝不碰 User/globalStorage/workspaceStorage。
func discoverElectronAppCaches(appDir string) []TargetDirSpec {
	if _, err := os.Stat(appDir); err != nil {
		return nil
	}
	var out []TargetDirSpec
	for _, sub := range []string{"Cache", "CachedData", "Code Cache", "GPUCache", "CachedExtensionVSIXs", "Crashpad", "logs"} {
		p := filepath.Join(appDir, sub)
		if _, serr := os.Stat(p); serr == nil {
			out = append(out, keepRootTarget(p))
		}
	}
	return out
}
