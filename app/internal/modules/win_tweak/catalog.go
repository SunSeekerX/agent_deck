package wintweak

import (
	"strings"

	"agent_deck/internal/kit/i18n"
)

const (
	// RollbackKindWinTweak 是注册到 appcfg 通用回退系统的处理器标识
	RollbackKindWinTweak = "win_tweak_snapshot"

	// SnapshotBucketTargetPath 统一标识 Windows 调优快照在 snapshots 目录中的虚拟目标路径
	SnapshotBucketTargetPath = `Windows\SystemTweaks`
)

// Catalog 返回全部经官方规范校验的 Windows 10/11 调优项清单（按当前语言本地化深拷贝）
func Catalog() []TweakSpec {
	out := make([]TweakSpec, len(builtinTweaks))
	for i, s := range builtinTweaks {
		out[i] = LocalizeTweakSpec(s)
	}
	return out
}

// FindSpec 按 ID 查找调优项规格（按当前语言本地化）
func FindSpec(id string) (TweakSpec, bool) {
	for _, s := range builtinTweaks {
		if s.ID == id {
			return LocalizeTweakSpec(s), true
		}
	}
	return TweakSpec{}, false
}

// LocalizeTweakSpec 返回按当前全局活跃语言本地化的 TweakSpec 副本
func LocalizeTweakSpec(src TweakSpec) TweakSpec {
	dst := src
	if src.ID != "" {
		p := "t_wintweak_tweak_" + src.ID
		dst.Title = i18n.Lookup(p+"_title", dst.Title)
		dst.Subtitle = i18n.Lookup(p+"_subtitle", dst.Subtitle)
		dst.Description = i18n.Lookup(p+"_desc", dst.Description)
		if dst.Warning != "" {
			dst.Warning = i18n.Lookup(p+"_warning", dst.Warning)
		}
		if dst.SourceRef != "" {
			dst.SourceRef = i18n.Lookup(p+"_source_ref", dst.SourceRef)
		}
		if dst.InspectSummary != "" {
			dst.InspectSummary = i18n.Lookup(p+"_inspect", dst.InspectSummary)
		}
	}
	if len(src.Options) > 0 {
		dst.Options = make([]TweakOption, len(src.Options))
		for i, opt := range src.Options {
			if src.ID != "" {
				opt.Label = i18n.Lookup("t_wintweak_tweak_"+src.ID+"_opt_"+opt.Value, opt.Label)
				if opt.Hint != "" {
					opt.Hint = i18n.Lookup("t_wintweak_tweak_"+src.ID+"_opt_"+opt.Value+"_hint", opt.Hint)
				}
			}
			dst.Options[i] = opt
		}
	}
	return dst
}

// Presets 返回内置的场景一键调优方案（按当前语言本地化）
func Presets() []PresetSpec {
	out := make([]PresetSpec, len(builtinPresets))
	for i, p := range builtinPresets {
		out[i] = LocalizePresetSpec(p)
	}
	return out
}

// FindPreset 按 ID 查找场景预设（按当前语言本地化）
func FindPreset(id string) (PresetSpec, bool) {
	for _, p := range builtinPresets {
		if p.ID == id {
			return LocalizePresetSpec(p), true
		}
	}
	return PresetSpec{}, false
}

// LocalizePresetSpec 返回按当前全局活跃语言本地化的 PresetSpec 副本
func LocalizePresetSpec(src PresetSpec) PresetSpec {
	dst := src
	if len(src.Items) > 0 {
		dst.Items = append([]PresetItem(nil), src.Items...)
	}
	if src.ID != "" {
		p := "t_wintweak_preset_" + src.ID
		dst.Title = i18n.Lookup(p+"_title", dst.Title)
		dst.Subtitle = i18n.Lookup(p+"_subtitle", dst.Subtitle)
		dst.Description = i18n.Lookup(p+"_desc", dst.Description)
		dst.Badge = i18n.Lookup(p+"_badge", dst.Badge)
	}
	return dst
}

// AppXCatalog 返回精选预装应用管理清单（按当前语言本地化）
func AppXCatalog() []AppXApp {
	out := make([]AppXApp, len(builtinAppX))
	for i, a := range builtinAppX {
		out[i] = LocalizeAppXApp(a)
	}
	return out
}

// LocalizeAppXApp 返回按当前全局活跃语言本地化的 AppXApp 副本
func LocalizeAppXApp(src AppXApp) AppXApp {
	dst := src
	if src.ID != "" {
		p := "t_wintweak_appx_" + src.ID
		dst.Name = i18n.Lookup(p+"_name", dst.Name)
		dst.Description = i18n.Lookup(p+"_desc", dst.Description)
	}
	return dst
}

// CuratedSoftwareCatalog 返回基于官方 WinGet 的纯净常用软件清单（按当前语言本地化）
func CuratedSoftwareCatalog() []CuratedSoftware {
	out := make([]CuratedSoftware, len(builtinSoftware))
	for i, sw := range builtinSoftware {
		out[i] = LocalizeCuratedSoftware(sw)
	}
	return out
}

// LocalizeCuratedSoftware 返回按当前全局活跃语言本地化的 CuratedSoftware 副本
func LocalizeCuratedSoftware(src CuratedSoftware) CuratedSoftware {
	dst := src
	if len(src.RegHints) > 0 {
		dst.RegHints = append([]string(nil), src.RegHints...)
	}
	if len(src.RegPublisherHints) > 0 {
		dst.RegPublisherHints = append([]string(nil), src.RegPublisherHints...)
	}
	if src.ID != "" {
		p := "t_wintweak_software_" + src.ID
		dst.Name = i18n.Lookup(p+"_name", dst.Name)
		dst.Description = i18n.Lookup(p+"_desc", dst.Description)
	}
	return dst
}

type installedRegSoftware struct {
	Name      string
	Publisher string
	Version   string
}

func matchCuratedRegHint(value, hint string) bool {
	lv := strings.ToLower(strings.TrimSpace(value))
	lh := strings.ToLower(strings.TrimSpace(hint))
	if lv == "" || lh == "" {
		return false
	}
	if strings.HasPrefix(lh, "=") {
		target := strings.TrimSpace(strings.TrimPrefix(lh, "="))
		if target == "" {
			return false
		}
		if lv == target {
			return true
		}
		if strings.HasPrefix(lv, target+" ") {
			rest := strings.TrimSpace(lv[len(target)+1:])
			if rest == "" {
				return false
			}
			if rest[0] >= '0' && rest[0] <= '9' {
				return true
			}
			if rest[0] == '(' {
				return true
			}
			return (rest[0] == 'v' || rest[0] == 'V') && len(rest) >= 2 && rest[1] >= '0' && rest[1] <= '9'
		}
		return false
	}
	return strings.Contains(lv, lh)
}

func applyInstalledRegSoftwareMatches(list []CuratedSoftware, installed []installedRegSoftware) {
	for i := range list {
		for _, hint := range list[i].RegHints {
			if strings.TrimSpace(hint) == "" {
				continue
			}
			for _, ent := range installed {
				if !matchCuratedRegHint(ent.Name, hint) {
					continue
				}
				if len(list[i].RegPublisherHints) > 0 && strings.TrimSpace(ent.Publisher) != "" {
					pubOK := false
					for _, ph := range list[i].RegPublisherHints {
						if matchCuratedRegHint(ent.Publisher, ph) {
							pubOK = true
							break
						}
					}
					if !pubOK {
						continue
					}
				}
				list[i].Installed = true
				if list[i].Version == "" {
					list[i].Version = ent.Version
				}
				break
			}
			if list[i].Installed {
				break
			}
		}
	}
}

// QuickTools 返回一键直达的系统面板与维护工具（按当前语言本地化）
func QuickTools() []QuickTool {
	out := make([]QuickTool, len(builtinQuickTools))
	for i, t := range builtinQuickTools {
		out[i] = LocalizeQuickTool(t)
	}
	return out
}

// FindQuickTool 按 ID 查找系统快捷工具（按当前语言本地化）
func FindQuickTool(id string) (QuickTool, bool) {
	for _, t := range builtinQuickTools {
		if t.ID == id {
			return LocalizeQuickTool(t), true
		}
	}
	return QuickTool{}, false
}

// CleanupActions 返回 Dism++ 风格的安全空间回收、WinSxS 瘦身与系统健康体检命令清单（按当前语言本地化）
func CleanupActions() []CleanupAction {
	out := make([]CleanupAction, len(builtinCleanupActions))
	for i, c := range builtinCleanupActions {
		p := "t_wintweak_cleanup_" + c.ID
		c.Name = i18n.Lookup(p+"_name", c.Name)
		c.Subtitle = i18n.Lookup(p+"_subtitle", c.Subtitle)
		c.Description = i18n.Lookup(p+"_desc", c.Description)
		if c.Warning != "" {
			c.Warning = i18n.Lookup(p+"_warning", c.Warning)
		}
		out[i] = c
	}
	return out
}

// LocalizeQuickTool 返回按当前全局活跃语言本地化的 QuickTool 副本
func LocalizeQuickTool(src QuickTool) QuickTool {
	dst := src
	if len(src.Args) > 0 {
		dst.Args = append([]string(nil), src.Args...)
	}
	if src.ID != "" {
		p := "t_wintweak_tool_" + src.ID
		dst.Name = i18n.Lookup(p+"_name", dst.Name)
		dst.Description = i18n.Lookup(p+"_desc", dst.Description)
	}
	return dst
}

// AppXUninstallCommand 生成在终端可见执行的预装应用卸载命令
func AppXUninstallCommand(app AppXApp, includeProvisioned bool) string {
	pat := strings.TrimSpace(app.PackagePattern)
	if pat == "" {
		return ""
	}
	if includeProvisioned {
		return "Get-AppxPackage -AllUsers *" + pat + "* | Remove-AppxPackage -ErrorAction SilentlyContinue; Get-AppxProvisionedPackage -Online | Where-Object DisplayName -like '*" + pat + "*' | Remove-AppxProvisionedPackage -Online -ErrorAction SilentlyContinue"
	}
	return "Get-AppxPackage *" + pat + "* | Remove-AppxPackage"
}

// AppXInstallCommand 生成通过官方 WinGet 恢复安装预装应用的命令
func AppXInstallCommand(app AppXApp) string {
	if strings.TrimSpace(app.WingetID) == "" {
		return ""
	}
	return "winget install --id " + app.WingetID + " --accept-source-agreements --accept-package-agreements"
}

// SoftwareInstallCommand 生成官方 WinGet 安装命令
func SoftwareInstallCommand(sw CuratedSoftware) string {
	if strings.TrimSpace(sw.WingetID) == "" {
		return ""
	}
	return "winget install --id " + sw.WingetID + " --exact --accept-source-agreements --accept-package-agreements"
}

// SoftwareUninstallCommand 生成官方 WinGet 卸载命令
func SoftwareUninstallCommand(sw CuratedSoftware) string {
	if strings.TrimSpace(sw.WingetID) == "" {
		return ""
	}
	return "winget uninstall --id " + sw.WingetID + " --exact"
}

var builtinTweaks = []TweakSpec{
	// =========================================================================
	// 一、资源管理器 (CatExplorer)
	// =========================================================================
	{
		ID:               "classic_context_menu",
		Category:         CatExplorer,
		Title:            "Win10 经典完整右键菜单",
		Subtitle:         "免去每次多点「显示更多选项」，直接展开全部右键项",
		Description:      "通过注册用户级 CLSID 空处理器，恢复 Windows 10 风格的完整右键菜单，同时完全保留撤销回 Win11 现代菜单的能力。",
		SourceRef:        "Win11轻松设置 / WinUtil / Sophia",
		Kind:             KindChoice,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectExplorer,
		Recommended:      true,
		MinBuild:         22000,
		DefaultValue:     "modern",
		RecommendedValue: "classic",
		Options: []TweakOption{
			{Value: "modern", Label: "Win11 现代菜单"},
			{Value: "classic", Label: "Win10 经典菜单"},
		},
		Detect: &RegMatchRule{
			Target:      RegTarget{Root: "HKCU", Path: `Software\Classes\CLSID\{86ca1aa0-34aa-4e8b-a509-50c905bae2a2}\InprocServer32`},
			CheckKey:    true,
			ExistsValue: "classic",
			AbsentValue: "modern",
		},
		ApplyOps: map[string][]RegOp{
			"classic": {
				{Root: "HKCU", Path: `Software\Classes\CLSID\{86ca1aa0-34aa-4e8b-a509-50c905bae2a2}\InprocServer32`, Name: "", Kind: RegSZ, StringValue: ""},
			},
			"modern": {
				{Root: "HKCU", Path: `Software\Classes\CLSID\{86ca1aa0-34aa-4e8b-a509-50c905bae2a2}`, Kind: RegDeleteKey},
			},
		},
		InspectSummary: `HKCU\Software\Classes\CLSID\{86ca1aa0-34aa-4e8b-a509-50c905bae2a2}\InprocServer32`,
	},
	{
		ID:               "explorer_launch_to",
		Category:         CatExplorer,
		Title:            "打开资源管理器默认进入",
		Subtitle:         "决定按 Win+E 打开窗口时的初始视图",
		Description:      "默认进入「此电脑」可直接查看磁盘分区，避免加载云端推荐与最近使用列表带来的额外卡顿。",
		SourceRef:        "Win11轻松设置 / Sophia",
		Kind:             KindChoice,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "home",
		RecommendedValue: "this_pc",
		Options: []TweakOption{
			{Value: "home", Label: "主文件夹 (默认)"},
			{Value: "this_pc", Label: "此电脑"},
			{Value: "downloads", Label: "下载"},
			{Value: "onedrive", Label: "OneDrive"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "LaunchTo"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "this_pc", "2": "home", "3": "downloads", "4": "onedrive"},
			MissingVal: "home",
		},
		ApplyOps: map[string][]RegOp{
			"this_pc":   {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "LaunchTo", Kind: RegDWORD, DWORDValue: 1}},
			"home":      {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "LaunchTo", Kind: RegDWORD, DWORDValue: 2}},
			"downloads": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "LaunchTo", Kind: RegDWORD, DWORDValue: 3}},
			"onedrive":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "LaunchTo", Kind: RegDWORD, DWORDValue: 4}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\LaunchTo (1=此电脑, 2=主文件夹, 3=下载, 4=OneDrive)`,
	},
	{
		ID:               "show_file_ext",
		Category:         CatExplorer,
		Title:            "显示所有文件的文件扩展名",
		Subtitle:         "始终显示 .json / .toml / .exe / .ps1 等完整后缀",
		Description:      "既方便开发调试与改名，也能有效识别伪装成文档的可执行钓鱼文件。",
		SourceRef:        "Win11轻松设置 / WinUtil",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已显示"},
			{Value: "disabled", Label: "系统默认(隐藏)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "HideFileExt"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "HideFileExt", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "HideFileExt", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\HideFileExt (0=显示, 1=隐藏)`,
	},
	{
		ID:               "show_hidden_files",
		Category:         CatExplorer,
		Title:            "显示隐藏的文件、文件夹和驱动器",
		Subtitle:         "直观查看 AppData、.git、.claude、.codex 等隐藏目录",
		Description:      "开启后可在文件资源管理器中直接浏览隐藏目录（仍保持受保护的系统核心文件隐藏，防止误删）。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已显示"},
			{Value: "disabled", Label: "系统默认(隐藏)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Hidden"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "2": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Hidden", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Hidden", Kind: RegDWORD, DWORDValue: 2}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\Hidden (1=显示, 2=隐藏)`,
	},
	{
		ID:               "show_full_path_title",
		Category:         CatExplorer,
		Title:            "在标题栏中显示完整路径",
		Subtitle:         "资源管理器窗口顶部展示完整目录路径而非仅末级文件夹名",
		Description:      "多项目切换时可一眼分辨同名子目录（例如多个 repos 下的 app 或 src 目录）。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已开启"},
			{Value: "disabled", Label: "默认"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\CabinetState`, Name: "FullPath"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\CabinetState`, Name: "FullPath", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\CabinetState`, Name: "FullPath", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKCU\...\Explorer\CabinetState\FullPath (1=开启)`,
	},
	{
		ID:               "clean_quick_access",
		Category:         CatExplorer,
		Title:            "快速访问关闭最近文件与云文件记录",
		Subtitle:         "不展示最近使用的文件、常用文件夹和 Office.com 云端文件",
		Description:      "同时关闭 ShowRecent、ShowFrequent 与 ShowCloudFilesInQuickAccess，减少侧栏杂乱并保护隐私。",
		SourceRef:        "Win11轻松设置 / Sophia",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已关闭记录"},
			{Value: "disabled", Label: "默认显示"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "ShowRecent"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "ShowRecent", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "ShowFrequent", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "ShowCloudFilesInQuickAccess", Kind: RegDWORD, DWORDValue: 0},
			},
			"disabled": {
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "ShowRecent", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "ShowFrequent", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "ShowCloudFilesInQuickAccess", Kind: RegDWORD, DWORDValue: 1},
			},
		},
		InspectSummary: `HKCU\...\Explorer\{ShowRecent,ShowFrequent,ShowCloudFilesInQuickAccess}`,
	},
	{
		ID:               "no_shortcut_suffix",
		Category:         CatExplorer,
		Title:            "创建快捷方式时不加「快捷方式」文字",
		Subtitle:         "新建快捷方式保持干净原名，不追加冗长后缀",
		Description:      "将 HKCU\\...\\Explorer\\link 设为 00 00 00 00，重启资源管理器后生效；恢复默认时直接删除该键值。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectExplorer,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已去除后缀"},
			{Value: "disabled", Label: "系统默认"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "link"},
			Kind:       RegBinary,
			ValueMap:   map[string]string{"00000000": "enabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "link", Kind: RegBinary, BinaryValue: []byte{0, 0, 0, 0}}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "link", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKCU\...\Explorer\link = 00 00 00 00`,
	},
	{
		ID:               "disable_onedrive_sync",
		Category:         CatExplorer,
		Title:            "禁止使用 OneDrive 同步",
		Subtitle:         "通过组策略彻底停用 OneDrive 后台同步与弹窗",
		Description:      "若你不使用 OneDrive 云盘，禁用后可消除后台同步占用与桌面文件夹重定向干扰；如常使用 OneDrive 请保持关闭。",
		Warning:          "启用禁止后即使已安装 OneDrive 也将无法使用，且部分依赖 OneDrive 存储的商店应用会受影响。",
		SourceRef:        "Win11轻松设置 / WinUtil",
		Kind:             KindToggle,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      false,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁止"},
			{Value: "disabled", Label: "允许使用(默认)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\OneDrive`, Name: "DisableFileSyncNGSC"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\OneDrive`, Name: "DisableFileSyncNGSC", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\OneDrive`, Name: "DisableFileSyncNGSC", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\Windows\OneDrive\DisableFileSyncNGSC`,
	},
	{
		ID:               "win10_explorer_style",
		Category:         CatExplorer,
		Title:            "使用 Win10 经典资源管理器界面",
		Subtitle:         "打开速度更快、占用更低，但会取消多标签页功能",
		Description:      "将 Win11 22H2+ 的 XAML Island 资源管理器切回经典 Win10 样式。适合老旧硬件或偏爱传统功能区的用户。",
		Warning:          "开启后资源管理器将不再具备多标签页；部分 24H2/25H2 累积更新可能改变该 CLSID 行为，随时可一键切回默认。",
		SourceRef:        "Win11轻松设置 V1.09+",
		Kind:             KindToggle,
		Risk:             RiskMedium,
		Scope:            ScopeUser,
		Effect:           EffectExplorer,
		Recommended:      false,
		MinBuild:         22621,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "Win10 经典界面"},
			{Value: "disabled", Label: "Win11 默认(多标签)"},
		},
		Detect: &RegMatchRule{
			Target:      RegTarget{Root: "HKCU", Path: `Software\Classes\CLSID\{2aa9162e-c906-4dd9-ad0b-3d24a8eef5a0}\InProcServer32`},
			CheckKey:    true,
			ExistsValue: "enabled",
			AbsentValue: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKCU", Path: `Software\Classes\CLSID\{2aa9162e-c906-4dd9-ad0b-3d24a8eef5a0}`, Name: "", Kind: RegSZ, StringValue: "CLSID_ItemsViewAdapter"},
				{Root: "HKCU", Path: `Software\Classes\CLSID\{2aa9162e-c906-4dd9-ad0b-3d24a8eef5a0}\InProcServer32`, Name: "", Kind: RegSZ, StringValue: `C:\Windows\System32\Windows.UI.FileExplorer.dll_`},
				{Root: "HKCU", Path: `Software\Classes\CLSID\{2aa9162e-c906-4dd9-ad0b-3d24a8eef5a0}\InProcServer32`, Name: "ThreadingModel", Kind: RegSZ, StringValue: "Apartment"},
				{Root: "HKCU", Path: `Software\Classes\CLSID\{6480100b-5a83-4d1e-9f69-8ae5a88e9a33}`, Name: "", Kind: RegSZ, StringValue: "File Explorer Xaml Island View Adapter"},
				{Root: "HKCU", Path: `Software\Classes\CLSID\{6480100b-5a83-4d1e-9f69-8ae5a88e9a33}\InProcServer32`, Name: "", Kind: RegSZ, StringValue: `C:\Windows\System32\Windows.UI.FileExplorer.dll_`},
				{Root: "HKCU", Path: `Software\Classes\CLSID\{6480100b-5a83-4d1e-9f69-8ae5a88e9a33}\InProcServer32`, Name: "ThreadingModel", Kind: RegSZ, StringValue: "Apartment"},
			},
			"disabled": {
				{Root: "HKCU", Path: `Software\Classes\CLSID\{2aa9162e-c906-4dd9-ad0b-3d24a8eef5a0}`, Kind: RegDeleteKey},
				{Root: "HKCU", Path: `Software\Classes\CLSID\{6480100b-5a83-4d1e-9f69-8ae5a88e9a33}`, Kind: RegDeleteKey},
			},
		},
		InspectSummary: `HKCU\Software\Classes\CLSID\{2aa9162e-...} & {6480100b-...}`,
	},

	// =========================================================================
	// 二、任务栏与桌面 (CatTaskbar)
	// =========================================================================
	{
		ID:               "taskbar_end_task",
		Category:         CatTaskbar,
		Title:            "任务栏右键直接「结束任务」",
		Subtitle:         "无需打开任务管理器即可强杀卡死应用",
		Description:      "开启系统原生开发者任务栏选项后，右键点击任务栏上任意无响应的程序图标即可看到「结束任务」。",
		SourceRef:        "Windows 11 24H2 / WinUtil",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		MinBuild:         22631,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已开启"},
			{Value: "disabled", Label: "默认关闭"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced\TaskbarDeveloperSettings`, Name: "TaskbarEndTask"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced\TaskbarDeveloperSettings`, Name: "TaskbarEndTask", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced\TaskbarDeveloperSettings`, Name: "TaskbarEndTask", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\TaskbarDeveloperSettings\TaskbarEndTask`,
	},
	{
		ID:               "taskbar_align",
		Category:         CatTaskbar,
		Title:            "任务栏图标对齐方式",
		Subtitle:         "按个人肌肉记忆切换「靠左」或「居中」",
		Description:      "更改即刻反映到主副屏任务栏，无需重启资源管理器。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindChoice,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      false,
		MinBuild:         22000,
		DefaultValue:     "center",
		RecommendedValue: "left",
		Options: []TweakOption{
			{Value: "left", Label: "靠左"},
			{Value: "center", Label: "居中(默认)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "TaskbarAl"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "left", "1": "center"},
			MissingVal: "center",
		},
		ApplyOps: map[string][]RegOp{
			"left":   {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "TaskbarAl", Kind: RegDWORD, DWORDValue: 0}},
			"center": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "TaskbarAl", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\TaskbarAl (0=靠左, 1=居中)`,
	},
	{
		ID:               "taskbar_combine",
		Category:         CatTaskbar,
		Title:            "任务栏按钮合并方式",
		Subtitle:         "多窗口开发时可选「从不合并」或「已满时合并」",
		Description:      "支持 Win11 23H2 及以上版本的任务栏不合并与窗口标题直显特性。",
		SourceRef:        "Win11轻松设置 V1.06+",
		Kind:             KindChoice,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "always",
		RecommendedValue: "never",
		Options: []TweakOption{
			{Value: "always", Label: "始终合并"},
			{Value: "when_full", Label: "已满时合并"},
			{Value: "never", Label: "从不合并"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "TaskbarGlomLevel"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "always", "1": "when_full", "2": "never"},
			MissingVal: "always",
		},
		ApplyOps: map[string][]RegOp{
			"always":    {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "TaskbarGlomLevel", Kind: RegDWORD, DWORDValue: 0}},
			"when_full": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "TaskbarGlomLevel", Kind: RegDWORD, DWORDValue: 1}},
			"never":     {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "TaskbarGlomLevel", Kind: RegDWORD, DWORDValue: 2}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\TaskbarGlomLevel (0/1/2)`,
	},
	{
		ID:               "taskbar_search_mode",
		Category:         CatTaskbar,
		Title:            "任务栏搜索按钮样式",
		Subtitle:         "隐藏搜索框释放任务栏空间（仍可按 Win 键直接输入搜索）",
		Description:      "调整任务栏左下/中部的搜索框展现形态。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindChoice,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "box",
		RecommendedValue: "icon",
		Options: []TweakOption{
			{Value: "hidden", Label: "隐藏"},
			{Value: "icon", Label: "仅图标"},
			{Value: "box", Label: "搜索框"},
			{Value: "icon_label", Label: "图标和标签"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Search`, Name: "SearchboxTaskbarMode"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "hidden", "1": "icon", "2": "box", "3": "icon_label"},
			MissingVal: "box",
		},
		ApplyOps: map[string][]RegOp{
			"hidden":     {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Search`, Name: "SearchboxTaskbarMode", Kind: RegDWORD, DWORDValue: 0}},
			"icon":       {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Search`, Name: "SearchboxTaskbarMode", Kind: RegDWORD, DWORDValue: 1}},
			"box":        {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Search`, Name: "SearchboxTaskbarMode", Kind: RegDWORD, DWORDValue: 2}},
			"icon_label": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Search`, Name: "SearchboxTaskbarMode", Kind: RegDWORD, DWORDValue: 3}},
		},
		InspectSummary: `HKCU\...\Search\SearchboxTaskbarMode (0~3)`,
	},
	{
		ID:               "taskbar_clock_seconds",
		Category:         CatTaskbar,
		Title:            "系统托盘时钟显示秒",
		Subtitle:         "右下角时间精确到秒，方便核对日志时间戳",
		Description:      "适用于 Windows 11 22H2 (Moment 3) 及以上版本，官方原生支持。",
		SourceRef:        "Win11轻松设置 / Sophia",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "显示秒"},
			{Value: "disabled", Label: "仅时分(默认)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "ShowSecondsInSystemClock"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "ShowSecondsInSystemClock", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "ShowSecondsInSystemClock", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\ShowSecondsInSystemClock`,
	},
	{
		ID:               "hide_task_view",
		Category:         CatTaskbar,
		Title:            "隐藏任务栏「任务视图」按钮",
		Subtitle:         "精简任务栏冗余图标（快捷键 Win+Tab 仍可用）",
		Description:      "隐藏任务栏上的多桌面图标，保持快捷键功能不受影响。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已隐藏"},
			{Value: "disabled", Label: "显示(默认)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "ShowTaskViewButton"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "ShowTaskViewButton", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "ShowTaskViewButton", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\ShowTaskViewButton (0=隐藏)`,
	},
	{
		ID:               "disable_search_highlights",
		Category:         CatTaskbar,
		Title:            "关闭任务栏搜索热点图标与资讯弹窗",
		Subtitle:         "去除搜索框右侧每日插画小图标与热搜卡片",
		Description:      "关闭搜索框的动态内容推送，防止鼠标悬停误触弹出新闻卡片。",
		SourceRef:        "Win11轻松设置 / Sophia",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已关闭热点"},
			{Value: "disabled", Label: "默认显示"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsDynamicSearchBoxEnabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsDynamicSearchBoxEnabled", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsDynamicSearchBoxEnabled", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKCU\...\SearchSettings\IsDynamicSearchBoxEnabled (0=关闭)`,
	},
	{
		ID:               "disable_widgets",
		Category:         CatTaskbar,
		Title:            "禁用任务栏小组件与资讯流 (Widgets)",
		Subtitle:         "采用官方组策略关闭小组件后台进程，不受 UCPD 限制",
		Description:      "通过 HKLM\\SOFTWARE\\Policies\\Microsoft\\Dsh\\AllowNewsAndInterests=0 官方组策略彻底关闭小组件，减少 WebView2 后台常驻内存占用。",
		SourceRef:        "Win11轻松设置 / Sophia",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectSignOut,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁用"},
			{Value: "disabled", Label: "允许(默认)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Dsh`, Name: "AllowNewsAndInterests"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Dsh`, Name: "AllowNewsAndInterests", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Dsh`, Name: "AllowNewsAndInterests", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\Dsh\AllowNewsAndInterests = 0`,
	},
	{
		ID:               "remove_shortcut_arrow",
		Category:         CatTaskbar,
		Title:            "去除桌面快捷方式小箭头",
		Subtitle:         "完整呈现应用图标原貌（使用系统透明占位图标）",
		Description:      "设置 Shell Icons\\29 为 imageres.dll,197 透明图标，比旧版空字符串方案更安全，不会导致右键菜单失效。",
		Warning:          "隐藏后将无法单凭图标外观区分文件本体与快捷方式，按个人审美选择。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectExplorer,
		Recommended:      false,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已去除"},
			{Value: "disabled", Label: "默认显示"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\Shell Icons`, Name: "29"},
			Kind:       RegSZ,
			ValueMap:   map[string]string{`%systemroot%\system32\imageres.dll,197`: "enabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\Shell Icons`, Name: "29", Kind: RegSZ, StringValue: `%systemroot%\system32\imageres.dll,197`}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\Shell Icons`, Name: "29", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKLM\...\Explorer\Shell Icons\29 = %systemroot%\system32\imageres.dll,197`,
	},

	// =========================================================================
	// 三、隐私与去广告 (CatPrivacy)
	// =========================================================================
	{
		ID:               "disable_bing_web_search",
		Category:         CatPrivacy,
		Title:            "禁止开始菜单与搜索框必应 Web 搜索",
		Subtitle:         "本地搜索不再弹出 Bing 网页建议，按键响应提速明显",
		Description:      "在当前用户策略下关闭 DisableSearchBoxSuggestions 与 BingSearchEnabled，开始菜单只搜索本机应用与文件，不影响浏览器本身。",
		SourceRef:        "Win11轻松设置 / Sophia",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectExplorer,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁止 Web 搜索"},
			{Value: "disabled", Label: "默认允许"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\Explorer`, Name: "DisableSearchBoxSuggestions"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\Explorer`, Name: "DisableSearchBoxSuggestions", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Search`, Name: "BingSearchEnabled", Kind: RegDWORD, DWORDValue: 0},
			},
			"disabled": {
				{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\Explorer`, Name: "DisableSearchBoxSuggestions", Kind: RegDeleteValue},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Search`, Name: "BingSearchEnabled", Kind: RegDeleteValue},
			},
		},
		InspectSummary: `HKCU\Software\Policies\Microsoft\Windows\Explorer\DisableSearchBoxSuggestions = 1`,
	},
	{
		ID:               "disable_cloud_search",
		Category:         CatPrivacy,
		Title:            "禁止搜索界面云内容搜索",
		Subtitle:         "停止从微软账户/OneDrive/SharePoint 联网拉取搜索结果",
		Description:      "在当前用户搜索设置中禁用个人与工作账户云端内容检索，减少打字卡顿与隐私外传。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁止云搜索"},
			{Value: "disabled", Label: "默认允许"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsMSACloudSearchEnabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsMSACloudSearchEnabled", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsAADCloudSearchEnabled", Kind: RegDWORD, DWORDValue: 0},
			},
			"disabled": {
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsMSACloudSearchEnabled", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsAADCloudSearchEnabled", Kind: RegDWORD, DWORDValue: 1},
			},
		},
		InspectSummary: `HKCU\...\SearchSettings\{IsMSACloudSearchEnabled,IsAADCloudSearchEnabled} = 0`,
	},
	{
		ID:               "disable_search_history",
		Category:         CatPrivacy,
		Title:            "禁止本地存储搜索历史记录",
		Subtitle:         "不再保留 Windows 搜索框的历史输入痕迹",
		Description:      "仅作用于当前用户，修改后立即生效。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁止"},
			{Value: "disabled", Label: "默认记录"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsDeviceSearchHistoryEnabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsDeviceSearchHistoryEnabled", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\SearchSettings`, Name: "IsDeviceSearchHistoryEnabled", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKCU\...\SearchSettings\IsDeviceSearchHistoryEnabled = 0`,
	},
	{
		ID:               "disable_advertising_id",
		Category:         CatPrivacy,
		Title:            "关闭应用广告 ID 跨应用追踪",
		Subtitle:         "禁止应用通过 Windows 广告 ID 投放个性化广告",
		Description:      "对应系统「隐私和安全性 -> 常规」首项开关，安全无副作用。",
		SourceRef:        "Win11轻松设置 / O&O ShutUp10++",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已关闭追踪"},
			{Value: "disabled", Label: "默认允许"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\AdvertisingInfo`, Name: "Enabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\AdvertisingInfo`, Name: "Enabled", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\AdvertisingInfo`, Name: "Enabled", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKCU\...\AdvertisingInfo\Enabled = 0`,
	},
	{
		ID:               "disable_settings_ads",
		Category:         CatPrivacy,
		Title:            "屏蔽设置页、锁屏与开始菜单推广建议",
		Subtitle:         "关闭 Microsoft 365 横幅、提示技巧与静默应用推荐",
		Description:      "集中关闭 ContentDeliveryManager 中 6 项推广建议键值，让设置应用与桌面保持纯净无打扰。",
		SourceRef:        "Win11轻松设置 / CrapFixer",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已屏蔽推广"},
			{Value: "disabled", Label: "默认展示"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SubscribedContent-338393Enabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SubscribedContent-338393Enabled", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SubscribedContent-353694Enabled", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SubscribedContent-353696Enabled", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SubscribedContent-338389Enabled", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SystemPaneSuggestionsEnabled", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SoftLandingEnabled", Kind: RegDWORD, DWORDValue: 0},
			},
			"disabled": {
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SubscribedContent-338393Enabled", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SubscribedContent-353694Enabled", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SubscribedContent-353696Enabled", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SubscribedContent-338389Enabled", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SystemPaneSuggestionsEnabled", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\ContentDeliveryManager`, Name: "SoftLandingEnabled", Kind: RegDWORD, DWORDValue: 1},
			},
		},
		InspectSummary: `HKCU\...\ContentDeliveryManager\{SubscribedContent-*,SystemPaneSuggestionsEnabled,SoftLandingEnabled}`,
	},
	{
		ID:               "disable_app_launch_track",
		Category:         CatPrivacy,
		Title:            "禁止跟踪应用启动记录",
		Subtitle:         "不向开始菜单和搜索统计高频启动应用",
		Description:      "关闭 Start_TrackProgs 后 Windows 不再记录你的程序启动习惯。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁止"},
			{Value: "disabled", Label: "默认允许"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Start_TrackProgs"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Start_TrackProgs", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Start_TrackProgs", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\Start_TrackProgs = 0`,
	},
	{
		ID:               "disable_ink_dict",
		Category:         CatPrivacy,
		Title:            "关闭自定义墨迹书写与键入词典",
		Subtitle:         "停止本地收集输入习惯用于云端个性词库",
		Description:      "对应「隐私和安全性 -> 墨迹书写和键入个性化」开关。",
		SourceRef:        "Win11轻松设置 V1.06+",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已关闭"},
			{Value: "disabled", Label: "默认开启"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Personalization\Settings`, Name: "AcceptedPrivacyPolicy"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Software\Microsoft\Personalization\Settings`, Name: "AcceptedPrivacyPolicy", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKCU", Path: `Software\Microsoft\Personalization\Settings`, Name: "AcceptedPrivacyPolicy", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKCU\Software\Microsoft\Personalization\Settings\AcceptedPrivacyPolicy = 0`,
	},
	{
		ID:               "disable_lang_list_access",
		Category:         CatPrivacy,
		Title:            "禁止网站读取系统语言列表",
		Subtitle:         "降低浏览器/系统应用指纹识别与区域广告推送",
		Description:      "将 HttpAcceptLanguageOptOut 置为 1，保护系统语言偏好隐私。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁止"},
			{Value: "disabled", Label: "默认允许"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Control Panel\International\User Profile`, Name: "HttpAcceptLanguageOptOut"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKCU", Path: `Control Panel\International\User Profile`, Name: "HttpAcceptLanguageOptOut", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKCU", Path: `Control Panel\International\User Profile`, Name: "HttpAcceptLanguageOptOut", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKCU\Control Panel\International\User Profile\HttpAcceptLanguageOptOut = 1`,
	},
	{
		ID:               "start_layout_mode",
		Category:         CatPrivacy,
		Title:            "开始菜单推荐区行数布局",
		Subtitle:         "压缩底部「推荐的项目」空间，为已固定应用腾出更多位置",
		Description:      "调整 Windows 11 开始菜单中「更多固定项 (一行推荐)」/「默认 (三行)」/「更多推荐 (四行)」。",
		SourceRef:        "Win11轻松设置 V1.06+ / Sophia",
		Kind:             KindChoice,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		Recommended:      true,
		MinBuild:         22000,
		DefaultValue:     "default",
		RecommendedValue: "more_pins",
		Options: []TweakOption{
			{Value: "more_pins", Label: "更多固定(最少推荐)"},
			{Value: "default", Label: "默认布局"},
			{Value: "more_recs", Label: "更多推荐"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Start_Layout"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "more_pins", "0": "default", "2": "more_recs"},
			MissingVal: "default",
		},
		ApplyOps: map[string][]RegOp{
			"more_pins": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Start_Layout", Kind: RegDWORD, DWORDValue: 1}},
			"default":   {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Start_Layout", Kind: RegDWORD, DWORDValue: 0}},
			"more_recs": {{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "Start_Layout", Kind: RegDWORD, DWORDValue: 2}},
		},
		InspectSummary: `HKCU\...\Explorer\Advanced\Start_Layout (1=更多固定, 0=默认, 2=更多推荐)`,
	},
	{
		ID:               "disable_ceip_telemetry",
		Category:         CatPrivacy,
		Title:            "关闭微软客户体验计划与消费者推广 (CEIP)",
		Subtitle:         "将遥测降至最低并阻止后台自动推送预装赞助应用",
		Description:      "应用标准企业组策略 CEIPEnable=0、AllowTelemetry=0 与 DisableWindowsConsumerFeatures=1，不破坏系统诊断服务稳定性。",
		SourceRef:        "Win11轻松设置 / Sophia / WinUtil",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已关闭"},
			{Value: "disabled", Label: "系统默认"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\SQMClient\Windows`, Name: "CEIPEnable"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\SQMClient\Windows`, Name: "CEIPEnable", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\DataCollection`, Name: "AllowTelemetry", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\CloudContent`, Name: "DisableWindowsConsumerFeatures", Kind: RegDWORD, DWORDValue: 1},
			},
			"disabled": {
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\SQMClient\Windows`, Name: "CEIPEnable", Kind: RegDeleteValue},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\DataCollection`, Name: "AllowTelemetry", Kind: RegDeleteValue},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\CloudContent`, Name: "DisableWindowsConsumerFeatures", Kind: RegDeleteValue},
			},
		},
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\{SQMClient,DataCollection,CloudContent}`,
	},
	{
		ID:               "disable_telemetry_tasks",
		Category:         CatPrivacy,
		Title:            "禁用微软遥测与兼容性评估计划任务",
		Subtitle:         "停用后台高频吃 CPU/磁盘的 Compatibility Appraiser 等 5 项遥测任务",
		Description:      "精准禁用 Compatibility Appraiser、ProgramDataUpdater、Consolidator、UsbCeip 与 QueueReporting 计划任务，绝不触碰更新、安全中心或驱动维护任务，随时可一键恢复。",
		SourceRef:        "Sophia / 社区精简共识",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁用遥测任务"},
			{Value: "disabled", Label: "系统默认"},
		},
		SpecialID:      "telemetry_tasks",
		InspectSummary: `Scheduled Tasks: Application Experience / CEIP / ErrorReporting (5 项)`,
	},
	{
		ID:               "disable_device_metadata",
		Category:         CatPrivacy,
		Title:            "禁止外设自动联网安装厂商配套应用",
		Subtitle:         "防止插入鼠标、键盘或显示器时后台自动安装臃肿厂商控制中心",
		Description:      "设置 Device Metadata\\PreventDeviceMetadataFromNetwork=1，保持纯驱动干净运行。",
		SourceRef:        "Win11轻松设置 / 社区精简避坑",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁止自动推送"},
			{Value: "disabled", Label: "系统默认"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Device Metadata`, Name: "PreventDeviceMetadataFromNetwork"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Device Metadata`, Name: "PreventDeviceMetadataFromNetwork", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Device Metadata`, Name: "PreventDeviceMetadataFromNetwork", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKLM\...\CurrentVersion\Device Metadata\PreventDeviceMetadataFromNetwork = 1`,
	},
	{
		ID:               "disable_delivery_opt",
		Category:         CatPrivacy,
		Title:            "禁止 Windows 更新 P2P 传递优化",
		Subtitle:         "防止系统在后台悄悄向局域网或互联网上传更新缓存占用宽带",
		Description:      "通过官方策略 DODownloadMode=0 仅允许从微软官方 HTTP 服务器直连下载，彻底杜绝后台偷跑上行带宽。",
		SourceRef:        "Win11轻松设置 / WinUtil / Sophia",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁止 P2P"},
			{Value: "disabled", Label: "系统默认"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\DeliveryOptimization`, Name: "DODownloadMode"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\DeliveryOptimization`, Name: "DODownloadMode", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\DeliveryOptimization`, Name: "DODownloadMode", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\Windows\DeliveryOptimization\DODownloadMode = 0`,
	},

	// =========================================================================
	// 四、AI、Edge 与更新控制 (CatAIUpdate)
	// =========================================================================
	{
		ID:               "disable_copilot",
		Category:         CatAIUpdate,
		Title:            "禁用 Windows Copilot 侧栏与任务栏按钮",
		Subtitle:         "关闭系统自带 Copilot 入口与常驻钩子",
		Description:      "在当前用户下写入官方组策略 TurnOffWindowsCopilot=1 并隐藏任务栏按钮，不影响你使用的 Claude/Codex/Gemini 等 AI 编程工具。",
		SourceRef:        "Win11轻松设置 V1.06+",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectExplorer,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁用"},
			{Value: "disabled", Label: "系统默认"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\WindowsCopilot`, Name: "TurnOffWindowsCopilot"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\WindowsCopilot`, Name: "TurnOffWindowsCopilot", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "ShowCopilotButton", Kind: RegDWORD, DWORDValue: 0},
			},
			"disabled": {
				{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\WindowsCopilot`, Name: "TurnOffWindowsCopilot", Kind: RegDeleteValue},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer\Advanced`, Name: "ShowCopilotButton", Kind: RegDWORD, DWORDValue: 1},
			},
		},
		InspectSummary: `HKCU\Software\Policies\Microsoft\Windows\WindowsCopilot\TurnOffWindowsCopilot = 1`,
	},
	{
		ID:               "disable_recall",
		Category:         CatAIUpdate,
		Title:            "禁用 Windows Recall 屏幕快照与 AI 数据分析",
		Subtitle:         "阻止 24H2/25H2 系统后台定时截屏与本地行为索引",
		Description:      "通过官方 WindowsAI 组策略关闭 AllowRecallEnablement 与 DisableAIDataAnalysis，保护代码、密钥与敏感屏幕内容不被自动快照采集。",
		SourceRef:        "Sophia / Microsoft Docs",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      true,
		MinBuild:         22621,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁用 Recall"},
			{Value: "disabled", Label: "系统默认"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsAI`, Name: "AllowRecallEnablement"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsAI`, Name: "AllowRecallEnablement", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsAI`, Name: "DisableAIDataAnalysis", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsAI`, Name: "TurnOffSavingSnapshots", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsAI`, Name: "DisableClickToDo", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\WindowsAI`, Name: "DisableAIDataAnalysis", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\WindowsAI`, Name: "DisableClickToDo", Kind: RegDWORD, DWORDValue: 1},
			},
			"disabled": {
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsAI`, Name: "AllowRecallEnablement", Kind: RegDeleteValue},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsAI`, Name: "DisableAIDataAnalysis", Kind: RegDeleteValue},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsAI`, Name: "TurnOffSavingSnapshots", Kind: RegDeleteValue},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsAI`, Name: "DisableClickToDo", Kind: RegDeleteValue},
				{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\WindowsAI`, Name: "DisableAIDataAnalysis", Kind: RegDeleteValue},
				{Root: "HKCU", Path: `Software\Policies\Microsoft\Windows\WindowsAI`, Name: "DisableClickToDo", Kind: RegDeleteValue},
			},
		},
		InspectSummary: `HKLM/HKCU\...\WindowsAI\{AllowRecallEnablement,DisableAIDataAnalysis,TurnOffSavingSnapshots,DisableClickToDo}`,
	},
	{
		ID:               "disable_edge_boost",
		Category:         CatAIUpdate,
		Title:            "禁止 Edge 启动增强与后台常驻进程",
		Subtitle:         "关闭浏览器后彻底释放 Edge 后台内存与开机自启",
		Description:      "通过微软官方 Edge 组策略关闭 StartupBoostEnabled 与 BackgroundModeEnabled，既保留 Edge 与 WebView2 完整兼容性，又彻底消除偷跑内存。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁止后台常驻"},
			{Value: "disabled", Label: "Edge 默认"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Edge`, Name: "StartupBoostEnabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Edge`, Name: "StartupBoostEnabled", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Edge`, Name: "BackgroundModeEnabled", Kind: RegDWORD, DWORDValue: 0},
			},
			"disabled": {
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Edge`, Name: "StartupBoostEnabled", Kind: RegDeleteValue},
				{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Edge`, Name: "BackgroundModeEnabled", Kind: RegDeleteValue},
			},
		},
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\Edge\{StartupBoostEnabled,BackgroundModeEnabled} = 0`,
	},
	{
		ID:               "disable_edge_sidebar",
		Category:         CatAIUpdate,
		Title:            "隐藏 Edge 侧边栏与内置 Copilot 图标",
		Subtitle:         "还 Edge 浏览器清爽极简界面",
		Description:      "通过官方策略 HubsSidebarEnabled=0 隐藏 Edge 右侧侧栏与 Discover 图标。",
		SourceRef:        "CrapFixer",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已隐藏侧栏"},
			{Value: "disabled", Label: "Edge 默认"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Edge`, Name: "HubsSidebarEnabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Edge`, Name: "HubsSidebarEnabled", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Edge`, Name: "HubsSidebarEnabled", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\Edge\HubsSidebarEnabled = 0`,
	},
	{
		ID:               "lock_feature_release",
		Category:         CatAIUpdate,
		Title:            "锁定当前 Windows 大版本（防强制跨代更新）",
		Subtitle:         "继续正常接收每月安全补丁，但阻止自动跨代升级（如 23H2 -> 24H2 / 25H2）",
		Description:      "相比直接暂停全部更新，社区与运维专家最推荐该官方策略：将 TargetReleaseVersionInfo 锁定为你当前的 DisplayVersion，既保安全又不踩新大版本 Bug。",
		SourceRef:        "Win11轻松设置 V1.10+ / WinUtil / r/sysadmin 推荐",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已锁定当前大版本"},
			{Value: "disabled", Label: "允许跨代升级(默认)"},
		},
		SpecialID:      "win_target_release",
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\TargetReleaseVersion`,
	},
	{
		ID:               "pause_windows_update",
		Category:         CatAIUpdate,
		Title:            "暂停 Windows 自动更新（至 2042 年）",
		Subtitle:         "通过微软官方 UX 暂停机制延长暂停期限，不破坏更新服务组件",
		Description:      "写入官方 WindowsUpdate\\UX\\Settings 暂停到期时间，随时可一键恢复且不会破坏 Microsoft Store 与后续手动更新。",
		Warning:          "长期暂停将无法自动接收零日安全补丁，建议优先使用「锁定当前大版本」，或在需要时手动恢复更新。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已暂停更新"},
			{Value: "disabled", Label: "正常更新(默认)"},
		},
		SpecialID:      "win_update_pause",
		InspectSummary: `HKLM\SOFTWARE\Microsoft\WindowsUpdate\UX\Settings\PauseUpdatesExpiryTime`,
	},
	{
		ID:               "exclude_wu_drivers",
		Category:         CatAIUpdate,
		Title:            "Windows 更新不包含硬件驱动",
		Subtitle:         "防止系统更新覆盖手动安装的显卡、声卡或网卡驱动",
		Description:      "开启官方组策略 ExcludeWUDriversInQualityUpdate=1，解决常见显卡驱动被自动降级问题。",
		SourceRef:        "Win11轻松设置 / WinUtil",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已排除驱动"},
			{Value: "disabled", Label: "自动更新驱动(默认)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate`, Name: "ExcludeWUDriversInQualityUpdate"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate`, Name: "ExcludeWUDriversInQualityUpdate", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate`, Name: "ExcludeWUDriversInQualityUpdate", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\ExcludeWUDriversInQualityUpdate = 1`,
	},
	{
		ID:               "exclude_wu_mrt",
		Category:         CatAIUpdate,
		Title:            "Windows 更新不包含恶意软件删除工具 (MRT)",
		Subtitle:         "减少每月重复推送大型 MRT 扫描包",
		Description:      "通过官方策略 DontOfferThroughWUAU=1 跳过月度 MRT 推送。",
		SourceRef:        "Win11轻松设置 V1.06+",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已排除 MRT"},
			{Value: "disabled", Label: "默认包含"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\MRT`, Name: "DontOfferThroughWUAU"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\MRT`, Name: "DontOfferThroughWUAU", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\MRT`, Name: "DontOfferThroughWUAU", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\MRT\DontOfferThroughWUAU = 1`,
	},

	// =========================================================================
	// 五、开发效率与性能 (CatDevPerf)
	// =========================================================================
	{
		ID:               "enable_long_paths",
		Category:         CatDevPerf,
		Title:            "启用 Win32 长路径支持（解除 260 字符限制）",
		Subtitle:         "彻底告别 node_modules / Git / Rust / Python 深目录路径超长报错",
		Description:      "将 FileSystem\\LongPathsEnabled 设为 1，将路径上限从 260 字符扩展至 32,767 字符，AI 编程与现代前端/后端开发必备。",
		SourceRef:        "Windows 开发者最佳实践 / Microsoft Docs",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已启用长路径"},
			{Value: "disabled", Label: "传统 260 字符限制"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\FileSystem`, Name: "LongPathsEnabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\FileSystem`, Name: "LongPathsEnabled", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\FileSystem`, Name: "LongPathsEnabled", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKLM\SYSTEM\CurrentControlSet\Control\FileSystem\LongPathsEnabled = 1`,
	},
	{
		ID:               "enable_dev_mode",
		Category:         CatDevPerf,
		Title:            "启用 Windows 开发者模式",
		Subtitle:         "允许免管理员创建符号链接 (Symlink)，加速 pnpm / Git / WSL 协作",
		Description:      "对应系统「系统 -> 开发者选项 -> 开发人员模式」，开启后构建工具与包管理器可直接创建符号链接。",
		SourceRef:        "Windows 开发者最佳实践",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已开启"},
			{Value: "disabled", Label: "关闭(默认)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock`, Name: "AllowDevelopmentWithoutDevLicense"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock`, Name: "AllowDevelopmentWithoutDevLicense", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock`, Name: "AllowDevelopmentWithoutDevLicense", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKLM\...\AppModelUnlock\AllowDevelopmentWithoutDevLicense = 1`,
	},
	{
		ID:               "enable_win_sudo",
		Category:         CatDevPerf,
		Title:            "Windows 11 原生 sudo 命令模式",
		Subtitle:         "在普通终端里直接执行 sudo <命令> 提权，无需另开管理员窗口",
		Description:      "适用于 Windows 11 24H2 及以上版本，推荐选择「内联模式」以获得接近 Linux/macOS 的终端体验。",
		SourceRef:        "Windows 11 24H2 官方特性",
		Kind:             KindChoice,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      true,
		MinBuild:         26100,
		DefaultValue:     "disabled",
		RecommendedValue: "inline",
		Options: []TweakOption{
			{Value: "disabled", Label: "关闭"},
			{Value: "new_window", Label: "新窗口"},
			{Value: "inline", Label: "内联模式(推荐)"},
		},
		SpecialID:      "win_sudo",
		InspectSummary: `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Sudo\Enabled (0/1/3)`,
	},
	{
		ID:               "disable_game_dvr",
		Category:         CatDevPerf,
		Title:            "关闭 Xbox GameDVR 后台录屏钩子",
		Subtitle:         "减少全屏应用与游戏时的后台录制开销与偶发掉帧",
		Description:      "关闭 GameDVR_Enabled 与 AppCaptureEnabled，不影响正常游玩 Steam 或其他 PC 游戏。",
		SourceRef:        "WinUtil / Optimizer",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectSignOut,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已关闭录屏"},
			{Value: "disabled", Label: "默认开启"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKCU", Path: `System\GameConfigStore`, Name: "GameDVR_Enabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled": {
				{Root: "HKCU", Path: `System\GameConfigStore`, Name: "GameDVR_Enabled", Kind: RegDWORD, DWORDValue: 0},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\GameDVR`, Name: "AppCaptureEnabled", Kind: RegDWORD, DWORDValue: 0},
			},
			"disabled": {
				{Root: "HKCU", Path: `System\GameConfigStore`, Name: "GameDVR_Enabled", Kind: RegDWORD, DWORDValue: 1},
				{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\GameDVR`, Name: "AppCaptureEnabled", Kind: RegDWORD, DWORDValue: 1},
			},
		},
		InspectSummary: `HKCU\System\GameConfigStore\GameDVR_Enabled = 0`,
	},
	{
		ID:               "hibernation_mode",
		Category:         CatDevPerf,
		Title:            "系统休眠开关 (hiberfil.sys)",
		Subtitle:         "台式机关闭休眠可立刻释放数 GB ~ 数十 GB C 盘空间",
		Description:      "调用系统原生 powercfg /h on|off 控制休眠功能；笔记本电脑依赖合盖休眠续航则建议保持开启。",
		Warning:          "关闭休眠会同时禁用「快速启动」；台式机推荐关闭，笔记本请按续航习惯决定。",
		SourceRef:        "Win11轻松设置 / WinUtil",
		Kind:             KindChoice,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "disabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已开启"},
			{Value: "disabled", Label: "已关闭(省 C 盘)"},
		},
		SpecialID:      "hibernate",
		InspectSummary: `powercfg /h on | off (C:\hiberfil.sys)`,
	},
	{
		ID:               "fast_startup",
		Category:         CatDevPerf,
		Title:            "快速启动 (HiberbootEnabled)",
		Subtitle:         "双系统用户或排查驱动/外设唤醒异常时建议关闭",
		Description:      "关闭后每次关机执行完整内核卸载，避免 Linux/Windows 双系统分区锁定与长期运行内核累积状态异常。",
		SourceRef:        "Win11轻松设置 / Sophia",
		Kind:             KindChoice,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "disabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "开启(默认)"},
			{Value: "disabled", Label: "关闭"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\Session Manager\Power`, Name: "HiberbootEnabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "enabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\Session Manager\Power`, Name: "HiberbootEnabled", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\Session Manager\Power`, Name: "HiberbootEnabled", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKLM\SYSTEM\CurrentControlSet\Control\Session Manager\Power\HiberbootEnabled`,
	},
	{
		ID:               "reserved_storage",
		Category:         CatDevPerf,
		Title:            "Windows 系统保留存储空间",
		Subtitle:         "禁用后可回收约 7 GB 系统盘保留空间",
		Description:      "通过官方 DISM /Online /Set-ReservedStorageState 管理 Windows 为更新预留的磁盘空间。",
		Warning:          "磁盘剩余空间紧张时若关闭保留存储，未来安装大型累积更新需自行保证 C 盘有足够可用空间。",
		SourceRef:        "Win11轻松设置 / Sophia",
		Kind:             KindChoice,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "disabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "开启(默认)"},
			{Value: "disabled", Label: "已禁用"},
		},
		SpecialID:      "reserved_storage",
		InspectSummary: `DISM /Online /Set-ReservedStorageState /State:Enabled|Disabled`,
	},
	{
		ID:               "enable_rdp",
		Category:         CatDevPerf,
		Title:            "远程桌面服务 (RDP)",
		Subtitle:         "快速开关本机远程桌面连接入口（默认端口 3389）",
		Description:      "局域网远程办公或跨设备连回开发机时开启；公网暴露或不用时建议关闭。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindChoice,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "disabled", Label: "禁用(默认)"},
			{Value: "enabled", Label: "已启用"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\Terminal Server`, Name: "fDenyTSConnections"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\Terminal Server`, Name: "fDenyTSConnections", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\Terminal Server`, Name: "fDenyTSConnections", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKLM\SYSTEM\CurrentControlSet\Control\Terminal Server\fDenyTSConnections`,
	},
	{
		ID:               "disable_remote_assist",
		Category:         CatDevPerf,
		Title:            "关闭远程协助入口",
		Subtitle:         "减少不必要的远程控制攻击面",
		Description:      "将 Remote Assistance\\fAllowToGetHelp 设为 0。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      true,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已关闭协助"},
			{Value: "disabled", Label: "默认允许"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\Remote Assistance`, Name: "fAllowToGetHelp"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "enabled", "1": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\Remote Assistance`, Name: "fAllowToGetHelp", Kind: RegDWORD, DWORDValue: 0}},
			"disabled": {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\Remote Assistance`, Name: "fAllowToGetHelp", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKLM\SYSTEM\CurrentControlSet\Control\Remote Assistance\fAllowToGetHelp = 0`,
	},
	{
		ID:               "disable_mpo",
		Category:         CatDevPerf,
		Title:            "禁用 MPO 多平面叠加（修复多屏/高刷闪屏掉帧）",
		Subtitle:         "解决 NVIDIA/AMD 显卡多屏异刷切窗闪烁、黑屏或视频卡顿大坑",
		Description:      "写入官方 DWM 调试键值 OverlayTestMode=5 关闭硬件多平面叠加（MPO），社区广泛用于根治 Win10/11 浏览器硬件加速闪屏与游戏切窗掉帧；恢复时直接删除该键值。",
		SourceRef:        "NVIDIA 官方修复建议 / 社区显示避坑共识",
		Kind:             KindToggle,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      false,
		DefaultValue:     "disabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已禁用 MPO"},
			{Value: "disabled", Label: "系统默认(启用)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\DWM`, Name: "OverlayTestMode"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"5": "enabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\DWM`, Name: "OverlayTestMode", Kind: RegDWORD, DWORDValue: 5}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\DWM`, Name: "OverlayTestMode", Kind: RegDeleteValue}},
		},
		InspectSummary: `HKLM\SOFTWARE\Microsoft\Windows\DWM\OverlayTestMode = 5`,
	},
	{
		ID:               "ultimate_power_plan",
		Category:         CatDevPerf,
		Title:            "解锁并启用「卓越性能」电源计划",
		Subtitle:         "消除桌面端与插电工作站的微卡顿与激进降频延迟",
		Description:      "通过 powercfg 解锁隐藏的 Ultimate Performance 电源计划并设为当前活动方案；轻薄本用电池续航时建议保持「平衡模式」。",
		SourceRef:        "Windows 专业工作站特性 / 社区性能调优",
		Kind:             KindChoice,
		Risk:             RiskLow,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "balanced",
		RecommendedValue: "ultimate",
		Options: []TweakOption{
			{Value: "balanced", Label: "平衡模式(默认)"},
			{Value: "ultimate", Label: "卓越性能"},
		},
		SpecialID:      "ultimate_power",
		InspectSummary: `powercfg -duplicatescheme e9a42b02-d5df-448d-aa00-03f14749eb61`,
	},
	{
		ID:               "tcp_bbr2",
		Category:         CatDevPerf,
		Title:            "TCP 网络拥塞控制算法 (CUBIC / BBR2)",
		Subtitle:         "试验性切换 BBR2 提升高丢包/长距离吞吐（含 24H2 避坑保护）",
		Description:      "通过 netsh int tcp set supplemental 切换 Internet/InternetCustom 模板的拥塞控制算法，并可随时一键恢复默认 CUBIC。",
		Warning:          "社区与 Win11轻松设置 共同提醒：Win11 24H2/25H2 开启 BBR2 可能导致本机回环流量（本地代理网关、ADB、Steam）偶发卡死；如遇异常请立刻切回默认 CUBIC。",
		SourceRef:        "Win11轻松设置 / 社区网络调优实测",
		Kind:             KindChoice,
		Risk:             RiskHigh,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		MinBuild:         22621,
		DefaultValue:     "cubic",
		RecommendedValue: "cubic",
		Options: []TweakOption{
			{Value: "cubic", Label: "CUBIC (系统默认推荐)"},
			{Value: "bbr2", Label: "BBR2 (24H2 慎用)"},
		},
		SpecialID:      "bbr2",
		InspectSummary: `netsh int tcp set supplemental template=Internet congestionprovider=bbr2|cubic`,
	},

	// =========================================================================
	// 六、系统底层与高风险安全项 (CatAdvanced)
	// =========================================================================
	{
		ID:               "disable_ucpd",
		Category:         CatAdvanced,
		Title:            "禁用 UCPD 注册表保护驱动 (V1.12 核心适配)",
		Subtitle:         "解除 Win11 24H2/25H2/26H1 对受保护注册表的「无权限」锁定",
		Description:      "对标《Windows11轻松设置 V1.12 正式版》最新核心能力：同步禁用 UCPD 内核服务（Start=4）与自愈计划任务 \\Microsoft\\Windows\\AppxDeploymentClient\\UCPD velocity，重启后生效，随时可一键恢复。",
		Warning:          "UCPD 用于防止恶意软件静默篡改默认浏览器与文件关联。仅在遇到注册表修改报「拒绝访问」时按需关闭，改完后可随时恢复启用。",
		SourceRef:        "Win11轻松设置 V1.12 正式版 (2025-12-07)",
		Kind:             KindChoice,
		Risk:             RiskHigh,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "disabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已启用(系统默认)"},
			{Value: "disabled", Label: "已禁用(解除锁定)"},
		},
		SpecialID:      "ucpd",
		InspectSummary: `HKLM\SYSTEM\CurrentControlSet\Services\UCPD\Start=4 + 停用计划任务 UCPD velocity`,
	},
	{
		ID:               "hvci_memory_integrity",
		Category:         CatAdvanced,
		Title:            "内核隔离：内存完整性 (HVCI)",
		Subtitle:         "解决旧版 VMware 虚拟化冲突或追求极限游戏帧率时按需关闭",
		Description:      "控制 HypervisorEnforcedCodeIntegrity 启用状态。普通办公环境建议保持开启以防范内核级恶意驱动。",
		Warning:          "关闭会降低内核代码完整性防护等级；仅在 VMware 兼容性受阻或专业性能调优时关闭，重启电脑后生效。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindChoice,
		Risk:             RiskHigh,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "开启(安全推荐)"},
			{Value: "disabled", Label: "关闭"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\DeviceGuard\Scenarios\HypervisorEnforcedCodeIntegrity`, Name: "Enabled"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\DeviceGuard\Scenarios\HypervisorEnforcedCodeIntegrity`, Name: "Enabled", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\DeviceGuard\Scenarios\HypervisorEnforcedCodeIntegrity`, Name: "Enabled", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKLM\...\DeviceGuard\Scenarios\HypervisorEnforcedCodeIntegrity\Enabled`,
	},
	{
		ID:               "vbs_security",
		Category:         CatAdvanced,
		Title:            "基于虚拟化的安全性 (VBS)",
		Subtitle:         "运行旧版 VMware Workstation 或低延迟内核调优时可关闭",
		Description:      "控制 DeviceGuard\\EnableVirtualizationBasedSecurity。关闭可减少虚拟化层开销，但会降低凭证与内核隔离强度。",
		Warning:          "高风险安全降级项：无明确虚拟机冲突或性能实测需求建议保持开启，重启生效。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindChoice,
		Risk:             RiskHigh,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "开启(默认)"},
			{Value: "disabled", Label: "关闭"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\DeviceGuard`, Name: "EnableVirtualizationBasedSecurity"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "enabled", "0": "disabled"},
			MissingVal: "disabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\DeviceGuard`, Name: "EnableVirtualizationBasedSecurity", Kind: RegDWORD, DWORDValue: 1}},
			"disabled": {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\DeviceGuard`, Name: "EnableVirtualizationBasedSecurity", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKLM\SYSTEM\CurrentControlSet\Control\DeviceGuard\EnableVirtualizationBasedSecurity`,
	},
	{
		ID:               "wdac_smart_app_control",
		Category:         CatAdvanced,
		Title:            "智能应用控制 (WDAC / SAC)",
		Subtitle:         "关闭 22H2+ 默认评估模式可缓解部分大型程序冷启动卡顿",
		Description:      "读取并管理 Control\\CI\\Policy\\VerifiedAndReputablePolicyState（0=关闭, 2=评估, 1=强制）。",
		Warning:          "注意：Windows 规范中一旦彻底关闭智能应用控制，重新打开强制模式可能需要重置系统，请谨慎评估。",
		SourceRef:        "Win11轻松设置 V1.04+",
		Kind:             KindChoice,
		Risk:             RiskHigh,
		Scope:            ScopeMachine,
		Effect:           EffectReboot,
		Recommended:      false,
		MinBuild:         22621,
		DefaultValue:     "eval",
		RecommendedValue: "off",
		Options: []TweakOption{
			{Value: "eval", Label: "评估模式"},
			{Value: "on", Label: "强制开启"},
			{Value: "off", Label: "关闭"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\CI\Policy`, Name: "VerifiedAndReputablePolicyState"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"0": "off", "1": "on", "2": "eval"},
			MissingVal: "off",
		},
		ApplyOps: map[string][]RegOp{
			"off":  {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\CI\Policy`, Name: "VerifiedAndReputablePolicyState", Kind: RegDWORD, DWORDValue: 0}},
			"on":   {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\CI\Policy`, Name: "VerifiedAndReputablePolicyState", Kind: RegDWORD, DWORDValue: 1}},
			"eval": {{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\CI\Policy`, Name: "VerifiedAndReputablePolicyState", Kind: RegDWORD, DWORDValue: 2}},
		},
		InspectSummary: `HKLM\SYSTEM\CurrentControlSet\Control\CI\Policy\VerifiedAndReputablePolicyState`,
	},
	{
		ID:               "system_restore_policy",
		Category:         CatAdvanced,
		Title:            "系统还原功能策略",
		Subtitle:         "建议保持允许状态，以便在大规模系统调整前创建还原点",
		Description:      "控制 Policies\\Microsoft\\Windows NT\\SystemRestore\\DisableSR。",
		Warning:          "社区强烈建议保留系统还原功能作为兜底防线，仅在极小空间设备或有完整镜像备份时禁用。",
		SourceRef:        "Win11轻松设置 / 社区安全共识",
		Kind:             KindChoice,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "允许(推荐)"},
			{Value: "disabled", Label: "策略禁用"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows NT\SystemRestore`, Name: "DisableSR"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"1": "disabled", "0": "enabled"},
			MissingVal: "enabled",
		},
		ApplyOps: map[string][]RegOp{
			"enabled":  {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows NT\SystemRestore`, Name: "DisableSR", Kind: RegDeleteValue}},
			"disabled": {{Root: "HKLM", Path: `SOFTWARE\Policies\Microsoft\Windows NT\SystemRestore`, Name: "DisableSR", Kind: RegDWORD, DWORDValue: 1}},
		},
		InspectSummary: `HKLM\SOFTWARE\Policies\Microsoft\Windows NT\SystemRestore\DisableSR`,
	},
	{
		ID:               "service_pcasvc",
		Category:         CatAdvanced,
		Title:            "程序兼容性助手服务 (PcaSvc)",
		Subtitle:         "监测旧软件兼容性并弹出兼容提示，关闭可略微减负",
		Description:      "停用后不再后台记录程序兼容性遥测；若运行极老旧程序遇兼容问题可随时一键恢复。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindChoice,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "disabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已启用(默认)"},
			{Value: "disabled", Label: "已禁用"},
		},
		SpecialID:      "service_pcasvc",
		InspectSummary: `Windows Service: PcaSvc (auto / disabled)`,
	},
	{
		ID:               "service_dps",
		Category:         CatAdvanced,
		Title:            "诊断策略服务 (DPS)",
		Subtitle:         "Windows 内置疑难解答后台服务",
		Description:      "平时不使用系统自带疑难解答向导时可按需禁用，排查网络或音频故障时可一键恢复。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindChoice,
		Risk:             RiskMedium,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "disabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "已启用(默认)"},
			{Value: "disabled", Label: "已禁用"},
		},
		SpecialID:      "service_dps",
		InspectSummary: `Windows Service: DPS (auto / disabled)`,
	},
	{
		ID:               "service_sysmain",
		Category:         CatAdvanced,
		Title:            "SysMain (SuperFetch) 服务",
		Subtitle:         "负责应用预加载与内存压缩（社区强烈建议现代 SSD 保持默认开启）",
		Description:      "控制 SysMain 服务启停状态。仅在机械硬盘高占用或大内存极客特定测试下考虑关闭。",
		Warning:          "社区避坑提示：禁用 SysMain 会连带关闭 Windows 内存压缩 (MemoryCompression)，绝大多数电脑保持开启反而更流畅。",
		SourceRef:        "Win11轻松设置 / r/Windows11 避坑共识",
		Kind:             KindChoice,
		Risk:             RiskHigh,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "开启(推荐默认)"},
			{Value: "disabled", Label: "禁用"},
		},
		SpecialID:      "service_sysmain",
		InspectSummary: `Windows Service: SysMain (auto / disabled)`,
	},
	{
		ID:               "service_wsearch",
		Category:         CatAdvanced,
		Title:            "Windows Search 索引服务 (WSearch)",
		Subtitle:         "实时索引磁盘文件（配合 Everything 的高级用户可按需禁用）",
		Description:      "管理 WSearch 后台索引服务。若磁盘有百万级源码文件且全用 Everything/ripgrep，关闭可消除后台磁盘索引占用。",
		Warning:          "社区避坑提示：禁用 WSearch 会导致开始菜单应用搜索、设置页搜索和 Outlook 搜索变慢或失效，不熟悉请保持开启。",
		SourceRef:        "Win11轻松设置 / 社区讨论共识",
		Kind:             KindChoice,
		Risk:             RiskHigh,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "enabled",
		RecommendedValue: "enabled",
		Options: []TweakOption{
			{Value: "enabled", Label: "开启(推荐默认)"},
			{Value: "disabled", Label: "禁用"},
		},
		SpecialID:      "service_wsearch",
		InspectSummary: `Windows Service: WSearch (delayed-auto / disabled)`,
	},
	{
		ID:               "uac_level",
		Category:         CatAdvanced,
		Title:            "用户账户控制 (UAC) 提权提示级别",
		Subtitle:         "调节管理员提权弹窗频率（绝不建议完全静默放行）",
		Description:      "调整 ConsentPromptBehaviorAdmin，保留 UAC 保护隔离的同时按需控制弹窗严格度。",
		Warning:          "安全警告：设为「不通知直接提权」会导致任意后台脚本无需确认即获管理员权限，仅限明确受控测试环境。",
		SourceRef:        "Win11轻松设置",
		Kind:             KindChoice,
		Risk:             RiskHigh,
		Scope:            ScopeMachine,
		Effect:           EffectInstant,
		Recommended:      false,
		DefaultValue:     "default",
		RecommendedValue: "default",
		Options: []TweakOption{
			{Value: "always", Label: "始终通知(最严)"},
			{Value: "default", Label: "默认(推荐)"},
			{Value: "never", Label: "不通知(高风险)"},
		},
		Detect: &RegMatchRule{
			Target:     RegTarget{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, Name: "ConsentPromptBehaviorAdmin"},
			Kind:       RegDWORD,
			ValueMap:   map[string]string{"2": "always", "5": "default", "0": "never"},
			MissingVal: "default",
		},
		ApplyOps: map[string][]RegOp{
			"always":  {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, Name: "ConsentPromptBehaviorAdmin", Kind: RegDWORD, DWORDValue: 2}},
			"default": {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, Name: "ConsentPromptBehaviorAdmin", Kind: RegDWORD, DWORDValue: 5}},
			"never":   {{Root: "HKLM", Path: `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, Name: "ConsentPromptBehaviorAdmin", Kind: RegDWORD, DWORDValue: 0}},
		},
		InspectSummary: `HKLM\...\Policies\System\ConsentPromptBehaviorAdmin (2/5/0)`,
	},
}

var builtinPresets = []PresetSpec{
	{
		ID:          "recommended_safe",
		Title:       "安全体验推荐",
		Subtitle:    "零管理员要求 · 纯用户态 · 100% 随时可回退",
		Description: "只修改 HKCU 当前用户注册表，不触碰系统核心服务与安全基线：恢复 Win10 经典右键菜单、显示扩展名、默认打开此电脑、开启任务栏右键结束任务、关闭搜索热点与必应 Web 搜索、关闭广告 ID 与设置页推广、禁用 Copilot。",
		Risk:        RiskLow,
		Badge:       "首选推荐",
		Items: []PresetItem{
			{SpecID: "classic_context_menu", Value: "classic"},
			{SpecID: "explorer_launch_to", Value: "this_pc"},
			{SpecID: "show_file_ext", Value: "enabled"},
			{SpecID: "show_full_path_title", Value: "enabled"},
			{SpecID: "no_shortcut_suffix", Value: "enabled"},
			{SpecID: "taskbar_end_task", Value: "enabled"},
			{SpecID: "taskbar_search_mode", Value: "icon"},
			{SpecID: "hide_task_view", Value: "enabled"},
			{SpecID: "disable_search_highlights", Value: "enabled"},
			{SpecID: "disable_bing_web_search", Value: "enabled"},
			{SpecID: "disable_cloud_search", Value: "enabled"},
			{SpecID: "disable_advertising_id", Value: "enabled"},
			{SpecID: "disable_settings_ads", Value: "enabled"},
			{SpecID: "start_layout_mode", Value: "more_pins"},
			{SpecID: "disable_copilot", Value: "enabled"},
			{SpecID: "disable_game_dvr", Value: "enabled"},
			{SpecID: "disable_ime_toggle_hotkeys", Value: "enabled"},
			{SpecID: "disable_mspinyin_cht_switch", Value: "enabled"},
		},
	},
	{
		ID:          "dev_power",
		Title:       "AI 开发者极客套件",
		Subtitle:    "融合 Win11 24H2 开发者效率与纯净体验（含少量需 UAC 项）",
		Description: "专为 AI 编程与多仓库开发者打造：开启 Win32 长路径支持、Windows 开发者模式、原生 sudo 内联模式、显示隐藏文件与扩展名、经典右键菜单、任务栏结束任务、禁用 Edge 启动增强与 Recall/Copilot、锁定当前 Windows 大版本且排除驱动自动覆盖。",
		Risk:        RiskLow,
		Badge:       "开发者专享",
		Items: []PresetItem{
			{SpecID: "classic_context_menu", Value: "classic"},
			{SpecID: "explorer_launch_to", Value: "this_pc"},
			{SpecID: "show_file_ext", Value: "enabled"},
			{SpecID: "show_hidden_files", Value: "enabled"},
			{SpecID: "show_full_path_title", Value: "enabled"},
			{SpecID: "taskbar_end_task", Value: "enabled"},
			{SpecID: "disable_search_highlights", Value: "enabled"},
			{SpecID: "disable_bing_web_search", Value: "enabled"},
			{SpecID: "disable_copilot", Value: "enabled"},
			{SpecID: "disable_recall", Value: "enabled"},
			{SpecID: "disable_edge_boost", Value: "enabled"},
			{SpecID: "lock_feature_release", Value: "enabled"},
			{SpecID: "exclude_wu_drivers", Value: "enabled"},
			{SpecID: "enable_long_paths", Value: "enabled"},
			{SpecID: "enable_dev_mode", Value: "enabled"},
			{SpecID: "enable_win_sudo", Value: "inline"},
			{SpecID: "disable_game_dvr", Value: "enabled"},
			{SpecID: "disable_ime_toggle_hotkeys", Value: "enabled"},
			{SpecID: "disable_mspinyin_cht_switch", Value: "enabled"},
		},
	},
	{
		ID:          "privacy_clean",
		Title:       "纯净隐私去广告",
		Subtitle:    "彻底切断广告推送、云搜索、P2P 偷跑流量与 AI 截屏采集",
		Description: "基于 Sophia Script 安全清单，在保持 Windows Update / Defender / Store 完好可用的前提下，全面关闭推广、遥测、小组件、Edge 后台常驻、Recall 与 Copilot。",
		Risk:        RiskLow,
		Badge:       "隐私净化",
		Items: []PresetItem{
			{SpecID: "clean_quick_access", Value: "enabled"},
			{SpecID: "disable_search_highlights", Value: "enabled"},
			{SpecID: "disable_widgets", Value: "enabled"},
			{SpecID: "disable_bing_web_search", Value: "enabled"},
			{SpecID: "disable_cloud_search", Value: "enabled"},
			{SpecID: "disable_search_history", Value: "enabled"},
			{SpecID: "disable_advertising_id", Value: "enabled"},
			{SpecID: "disable_settings_ads", Value: "enabled"},
			{SpecID: "disable_app_launch_track", Value: "enabled"},
			{SpecID: "disable_ink_dict", Value: "enabled"},
			{SpecID: "disable_lang_list_access", Value: "enabled"},
			{SpecID: "start_layout_mode", Value: "more_pins"},
			{SpecID: "disable_ceip_telemetry", Value: "enabled"},
			{SpecID: "disable_telemetry_tasks", Value: "enabled"},
			{SpecID: "disable_device_metadata", Value: "enabled"},
			{SpecID: "disable_delivery_opt", Value: "enabled"},
			{SpecID: "disable_copilot", Value: "enabled"},
			{SpecID: "disable_recall", Value: "enabled"},
			{SpecID: "disable_edge_boost", Value: "enabled"},
			{SpecID: "disable_edge_sidebar", Value: "enabled"},
			{SpecID: "disable_remote_assist", Value: "enabled"},
		},
	},
	{
		ID:          "stock_safe_reset",
		Title:       "恢复安全项为 Windows 默认",
		Subtitle:    "将所有低风险界面、隐私与 AI 策略一键还原为系统出厂默认",
		Description: "不会触动系统还原或高风险内核项，把所有用户态与常用组策略项干净还原回微软出厂状态，同时操作前仍会自动生成可撤销快照。",
		Risk:        RiskMedium,
		Badge:       "一键还原",
		Items: []PresetItem{
			{SpecID: "classic_context_menu", Value: "modern"},
			{SpecID: "explorer_launch_to", Value: "home"},
			{SpecID: "show_file_ext", Value: "disabled"},
			{SpecID: "show_hidden_files", Value: "disabled"},
			{SpecID: "show_full_path_title", Value: "disabled"},
			{SpecID: "clean_quick_access", Value: "disabled"},
			{SpecID: "no_shortcut_suffix", Value: "disabled"},
			{SpecID: "taskbar_end_task", Value: "disabled"},
			{SpecID: "taskbar_align", Value: "center"},
			{SpecID: "taskbar_combine", Value: "always"},
			{SpecID: "taskbar_search_mode", Value: "box"},
			{SpecID: "hide_task_view", Value: "disabled"},
			{SpecID: "disable_search_highlights", Value: "disabled"},
			{SpecID: "disable_bing_web_search", Value: "disabled"},
			{SpecID: "disable_cloud_search", Value: "disabled"},
			{SpecID: "disable_advertising_id", Value: "disabled"},
			{SpecID: "disable_settings_ads", Value: "disabled"},
			{SpecID: "start_layout_mode", Value: "default"},
			{SpecID: "disable_copilot", Value: "disabled"},
			{SpecID: "disable_game_dvr", Value: "disabled"},
			{SpecID: "disable_ime_toggle_hotkeys", Value: "disabled"},
			{SpecID: "disable_mspinyin_cht_switch", Value: "disabled"},
		},
	},
}

var builtinAppX = []AppXApp{
	{ID: "clipchamp", Name: "Clipchamp 视频剪辑", Category: "bloat", PackagePattern: "Clipchamp.Clipchamp", WingetID: "9P1J8S7CCWWT", Description: "微软自带在线视频剪辑器，不用可安全卸载。", SafeToRemove: true},
	{ID: "bing_news", Name: "Microsoft 资讯 (News)", Category: "bloat", PackagePattern: "Microsoft.BingNews", WingetID: "9WZDNCRFHVFW", Description: "推送热点新闻资讯的内置应用。", SafeToRemove: true},
	{ID: "bing_weather", Name: "Microsoft 天气", Category: "bloat", PackagePattern: "Microsoft.BingWeather", WingetID: "9WZDNCRFJ3Q2", Description: "天气预报内置应用。", SafeToRemove: true},
	{ID: "solitaire", Name: "Solitaire 纸牌合集", Category: "bloat", PackagePattern: "Microsoft.MicrosoftSolitaireCollection", WingetID: "9WZDNCRFHWD2", Description: "预装休闲纸牌游戏合集。", SafeToRemove: true},
	{ID: "get_started", Name: "使用技巧 (Tips)", Category: "bloat", PackagePattern: "Microsoft.Getstarted", Description: "Windows 新手引导提示应用。", SafeToRemove: true},
	{ID: "feedback_hub", Name: "反馈中心", Category: "bloat", PackagePattern: "Microsoft.WindowsFeedbackHub", WingetID: "9NBLGGH4R32N", Description: "微软问题反馈工具。", SafeToRemove: true},
	{ID: "get_help", Name: "获取帮助", Category: "bloat", PackagePattern: "Microsoft.GetHelp", WingetID: "9PKDZBMV1H3T", Description: "微软在线客服与引导工具。", SafeToRemove: true},
	{ID: "cortana", Name: "Cortana 微软小娜", Category: "bloat", PackagePattern: "Microsoft.549981C3F5F10", Description: "已停服的旧版语音助手残留包。", SafeToRemove: true},
	{ID: "office_hub", Name: "Microsoft 365 (Office Hub)", Category: "bloat", PackagePattern: "Microsoft.MicrosoftOfficeHub", WingetID: "9WZDNCRD29V9", Description: "网页版 Microsoft 365 引导推广壳应用。", SafeToRemove: true},
	{ID: "outlook_new", Name: "新版 Outlook (WebView)", Category: "bloat", PackagePattern: "Microsoft.OutlookForWindows", WingetID: "9NRX63209R7B", Description: "基于 WebView2 的新版邮件客户端。", SafeToRemove: true},
	{ID: "teams_personal", Name: "Microsoft Teams (个人版)", Category: "bloat", PackagePattern: "MSTeams", WingetID: "Microsoft.Teams", Description: "系统自带 Teams 聊天客户端。", SafeToRemove: true},
	{ID: "maps", Name: "Windows 地图", Category: "bloat", PackagePattern: "Microsoft.WindowsMaps", WingetID: "9WZDNCRDTBVB", Description: "系统预装离线/在线地图。", SafeToRemove: true},
	{ID: "power_automate", Name: "Power Automate Desktop", Category: "bloat", PackagePattern: "Microsoft.PowerAutomateDesktop", WingetID: "9NFTCH6J7FHV", Description: "微软桌面 RPA 自动化工具。", SafeToRemove: true},
	{ID: "family_safety", Name: "Microsoft 家庭安全", Category: "bloat", PackagePattern: "MicrosoftCorporationII.MicrosoftFamily", Description: "家长控制与家庭组管理应用。", SafeToRemove: true},
	{ID: "dev_home", Name: "Dev Home (开发人员主页)", Category: "utility", PackagePattern: "Microsoft.Windows.DevHome", WingetID: "Microsoft.DevHome", Description: "微软已逐步退役的开发者仪表盘，可按需卸载。", SafeToRemove: true},
	{ID: "phone_link", Name: "手机连接 (Phone Link)", Category: "utility", PackagePattern: "Microsoft.YourPhone", WingetID: "9NMPJ99VJBWV", Description: "连接 Android/iPhone 同步短信与通知，不用手机互联可卸载。", SafeToRemove: false},
	{ID: "xbox_app", Name: "Xbox 游戏应用", Category: "media", PackagePattern: "Microsoft.GamingApp", WingetID: "9MV0B5HZVK9Z", Description: "PC Game Pass 与 Xbox 好友面板，不玩 Xbox 游戏可卸。", SafeToRemove: false},
	{ID: "ms_store", Name: "Microsoft Store (受保护)", Category: "system", PackagePattern: "Microsoft.WindowsStore", Description: "系统核心应用商店与依赖分发入口。AgentDeck 默认锁定防止误卸导致依赖损坏。", SafeToRemove: false, Protected: true},
}

var builtinSoftware = []CuratedSoftware{
	{ID: "vcredist", Name: "Visual C++ 2015-2022 运行库", Category: "runtime", WingetID: "Microsoft.VCRedist.2015+.x64", Homepage: "https://learn.microsoft.com/cpp/windows/latest-supported-vc-redist", Description: "装机必备 C++ 运行库，解决绝大多数桌面程序与游戏缺少 VCRUNTIME140.dll 报错。", RegHints: []string{"Microsoft Visual C++ 2015-2022", "Microsoft Visual C++ 2022"}},
	{ID: "powertoys", Name: "Microsoft PowerToys", Category: "utility", WingetID: "Microsoft.PowerToys", Homepage: "https://github.com/microsoft/PowerToys", Description: "微软官方开源神器：窗口分屏、全局快捷键搜索、取色器、文本提取、Hosts 编辑器。", RegHints: []string{"PowerToys"}},
	{ID: "nanazip", Name: "NanaZip (原生 Win11 压缩)", Category: "utility", WingetID: "M2Team.NanaZip", Homepage: "https://github.com/M2Team/NanaZip", Description: "基于 7-Zip 的开源现代化压缩软件，原生支持 Win11 现代右键菜单。", RegHints: []string{"NanaZip"}},
	{ID: "7zip", Name: "7-Zip", Category: "utility", WingetID: "7zip.7zip", Homepage: "https://www.7-zip.org/", Description: "极致轻巧、开源无广告的经典压缩与解压工具。", RegHints: []string{"7-Zip"}},
	{ID: "everything", Name: "Everything 极速文件搜索", Category: "utility", WingetID: "voidtools.Everything", Homepage: "https://www.voidtools.com/", Description: "毫秒级 NTFS 全盘文件名检索工具，Windows Search 的最佳替代品。", RegHints: []string{"Everything"}},
	{ID: "argus", Name: "Argus 现代任务管理器", Category: "utility", WingetID: "Ray-lea.Argus", Homepage: "https://argustask.com/", Description: "Rust + GPUI 打造的极速开源 Windows 任务管理器替代品，集成进程、硬件监控、文件占用与本地 MCP 诊断。", RegHints: []string{"=Argus"}, RegPublisherHints: []string{"Argus contributors", "Ray-lea", "=Argus"}},
	{ID: "notepad3", Name: "Notepad3 轻量文本编辑器", Category: "dev", WingetID: "Rizonesoft.Notepad3", Homepage: "https://www.rizonesoft.com/downloads/notepad3/", Description: "启动飞快、支持语法高亮的开源记事本替代品。", RegHints: []string{"Notepad3"}},
	{ID: "vscode", Name: "Visual Studio Code", Category: "dev", WingetID: "Microsoft.VisualStudioCode", Homepage: "https://code.visualstudio.com/", Description: "微软开源代码编辑器，深度集成 WSL 与各类 AI 编程扩展。", RegHints: []string{"Visual Studio Code"}},
	{ID: "git", Name: "Git for Windows", Category: "dev", WingetID: "Git.Git", Homepage: "https://git-scm.com/", Description: "分布式版本控制与 Git Bash 环境，AI 编码 Agent 必备依赖。", RegHints: []string{"Git"}},
	{ID: "wt", Name: "Windows Terminal", Category: "dev", WingetID: "Microsoft.WindowsTerminal", Homepage: "https://github.com/microsoft/terminal", Description: "微软官方现代多标签 GPU 终端，与 AgentDeck 内嵌终端双向联动。", RegHints: []string{"Windows Terminal"}},
	{ID: "potplayer", Name: "PotPlayer 媒体播放器", Category: "media", WingetID: "Daum.PotPlayer", Homepage: "https://potplayer.daum.net/", Description: "硬解能力极强、格式覆盖最全的 Windows 本地视频播放器。", RegHints: []string{"PotPlayer"}},
	{ID: "xnviewmp", Name: "XnView MP 看图软件", Category: "media", WingetID: "XnSoft.XnViewMP", Homepage: "https://www.xnview.com/", Description: "支持 500+ 图像格式的高速看图与批量处理工具。", RegHints: []string{"XnView MP"}},
	{ID: "snipaste", Name: "Snipaste 截图贴图", Category: "utility", WingetID: "liule.Snipaste", Homepage: "https://www.snipaste.com/", Description: "极客必备的截图、标注与屏幕置顶贴图工具。", RegHints: []string{"Snipaste"}},
	{ID: "translucenttb", Name: "TranslucentTB 任务栏透明", Category: "utility", WingetID: "CharlesMilette.TranslucentTB", Homepage: "https://github.com/TranslucentTB/TranslucentTB", Description: "极低内存占用的开源任务栏透明/亚克力美化工具。", RegHints: []string{"TranslucentTB"}},
	{ID: "windhawk", Name: "Windhawk (开源 UI 定制引擎)", Category: "utility", WingetID: "RamenSoftware.Windhawk", Homepage: "https://windhawk.net/", Description: "社区口碑最佳的模块化 Windows 界面定制平台，不修改系统磁盘 DLL。", RegHints: []string{"Windhawk"}},
	{ID: "wechat", Name: "微信电脑版 (WeChat)", Category: "comm", WingetID: "Tencent.WeChat.Universal", Homepage: "https://pc.weixin.qq.com/", Description: "腾讯微信桌面端官方最新版（4.0 架构）。", RegHints: []string{"微信", "WeChat", "Weixin"}},
	{ID: "qq", Name: "腾讯 QQ (NT 架构)", Category: "comm", WingetID: "Tencent.QQ.NT", Homepage: "https://im.qq.com/", Description: "腾讯 QQ 全新跨平台 NT 桌面版。", RegHints: []string{"QQ"}},
}

var builtinQuickTools = []QuickTool{
	{ID: "settings", Name: "Windows 系统设置", Category: "system", Description: "打开新版 Windows 设置面板", Command: "ms-settings:"},
	{ID: "defender_ui", Name: "安全中心 · 病毒和威胁防护", Category: "security", Description: "直达官方 Windows Defender 保护设置与排除项管理", Command: "windowsdefender://Threatsettings"},
	{ID: "control", Name: "传统控制面板", Category: "system", Description: "打开经典 Windows 控制面板", Command: "control.exe"},
	{ID: "devmgmt", Name: "设备管理器", Category: "system", Description: "查看与管理本机硬件驱动程序", Command: "mmc.exe", Args: []string{"devmgmt.msc"}},
	{ID: "diskmgmt", Name: "磁盘管理", Category: "system", Description: "分区扩容、盘符分配与磁盘健康查看", Command: "mmc.exe", Args: []string{"diskmgmt.msc"}},
	{ID: "services", Name: "系统服务管理", Category: "system", Description: "查看与排查所有 Windows 后台服务状态", Command: "mmc.exe", Args: []string{"services.msc"}},
	{ID: "gpedit", Name: "本地组策略编辑器", Category: "system", Description: "适用于 Pro/Enterprise 版的组策略深度管理", Command: "mmc.exe", Args: []string{"gpedit.msc"}},
	{ID: "regedit", Name: "注册表编辑器", Category: "system", Description: "以图形界面直接核查注册表键值", Command: "regedit.exe", NeedsAdmin: true},
	{ID: "appwiz", Name: "程序和功能", Category: "system", Description: "传统桌面软件卸载与更改列表", Command: "control.exe", Args: []string{"appwiz.cpl"}},
	{ID: "perf", Name: "性能选项（视觉与虚拟内存）", Category: "system", Description: "调整动画特效与页面文件虚拟内存大小", Command: "SystemPropertiesPerformance.exe"},
	{ID: "power", Name: "电源选项", Category: "system", Description: "切换高性能/平衡/卓越性能电源计划", Command: "control.exe", Args: []string{"powercfg.cpl"}},
	{ID: "desk_icons", Name: "桌面图标设置", Category: "system", Description: "勾选桌面显示此电脑、回收站、控制面板图标", Command: "rundll32.exe", Args: []string{"shell32.dll,Control_RunDLL", "desk.cpl,,0"}},
	{ID: "ncpa", Name: "网络连接适配器", Category: "network", Description: "配置网卡、静态 IP 与 DNS 服务器", Command: "control.exe", Args: []string{"ncpa.cpl"}},
	{ID: "firewall", Name: "高级安全 Windows 防火墙", Category: "security", Description: "查看与配置入站/出站防火墙规则", Command: "mmc.exe", Args: []string{"wf.msc"}},
	{ID: "eventvwr", Name: "事件查看器", Category: "maintenance", Description: "排查蓝屏、应用崩溃与系统错误日志", Command: "mmc.exe", Args: []string{"eventvwr.msc"}},
	{ID: "godmode", Name: "上帝模式（全部控制面板项）", Category: "system", Description: "单窗口列出 Windows 200+ 项传统管理入口", Command: "explorer.exe", Args: []string{`shell:::{ED7BA470-8E54-465E-825C-99712043E01C}`}},
}

var builtinCleanupActions = []CleanupAction{
	{
		ID:          "winsxs_safe",
		Name:        "WinSxS 组件存储安全清理",
		Subtitle:    "官方 DISM 无副作用瘦身（等同 Dism++ 空间回收核心）",
		Description: "清理 WinSxS 中已被新补丁取代的过期组件，不破坏系统完整性，且不影响后续累积更新。",
		Command:     "Dism.exe /Online /Cleanup-Image /StartComponentCleanup",
		Risk:        RiskLow,
		NeedsAdmin:  true,
	},
	{
		ID:          "winsxs_resetbase",
		Name:        "WinSxS 深度清理 (/ResetBase)",
		Subtitle:    "极致释放数 GB ~ 十几 GB 系统盘空间",
		Description: "彻底清除所有历史累积更新的回滚备份组件，将当前已装补丁固化为基础映像。",
		Warning:     "执行后将无法卸载此前已安装的 Windows 累积更新；请确认当前系统运行稳定后再执行。",
		Command:     "Dism.exe /Online /Cleanup-Image /StartComponentCleanup /ResetBase",
		Risk:        RiskMedium,
		NeedsAdmin:  true,
	},
	{
		ID:          "system_health_repair",
		Name:        "系统映像与系统文件体检修复 (DISM + SFC)",
		Subtitle:    "排查卡顿、更新失败或系统组件损坏的官方标准修复链",
		Description: "先通过 DISM RestoreHealth 修复组件存储，再运行 sfc /scannow 校验并还原受保护的系统文件。",
		Command:     "Dism.exe /Online /Cleanup-Image /RestoreHealth; sfc.exe /scannow",
		Risk:        RiskLow,
		NeedsAdmin:  true,
	},
	{
		ID:          "optional_capabilities_audit",
		Name:        "巡检已安装系统可选功能 (Optional Capabilities)",
		Subtitle:    "列出步骤记录器、数学识别、快速助手等可精简传统组件",
		Description: "只读列出当前系统已安装的可选功能清单及精确名称，方便你按需选择性移除冗余组件。",
		Command:     "Get-WindowsCapability -Online | Where-Object State -eq Installed | Select-Object Name, State | Format-Table -AutoSize",
		Risk:        RiskLow,
		NeedsAdmin:  true,
	},
	{
		ID:          "clean_legacy_capabilities",
		Name:        "精简冗余旧版可选组件（步骤记录器 / 数学识别 / 快速助手）",
		Subtitle:    "官方 DISM 安全移除几乎用不到的历史遗留内置组件",
		Description: "仅移除 App.StepsRecorder、MathRecognizer 与 App.Support.QuickAssist 三项低频可选包，绝不触碰打印、字体或核心运行库。",
		Warning:     "如你平时需要用 Windows 自带「快速助手」远程协助家人，请勿执行此项（或事后可通过 Add-WindowsCapability 重新装回）。",
		Command:     "foreach ($cap in @('App.StepsRecorder~~~~0.0.1.0','MathRecognizer~~~~0.0.1.0','App.Support.QuickAssist~~~~0.0.1.0')) { Remove-WindowsCapability -Online -Name $cap -ErrorAction SilentlyContinue }",
		Risk:        RiskMedium,
		NeedsAdmin:  true,
	},
	{
		ID:          "disk_cleanup_c",
		Name:        "打开 Windows 官方磁盘清理（C 盘系统文件）",
		Subtitle:    "安全清理更新缓存、传递优化文件、着色器缓存与回收站",
		Description: "拉起系统原生 cleanmgr.exe 界面供可视化勾选需要清理的缓存分类。",
		Command:     "cleanmgr.exe /d C",
		Risk:        RiskLow,
		NeedsAdmin:  false,
	},
}
