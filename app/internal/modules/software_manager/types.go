package softwaremgr

import "time"

// SoftwareSource 标识已安装软件的发现来源与注册表作用域。
type SoftwareSource string

const (
	SourceWin32X64  SoftwareSource = "win32_x64"
	SourceWin32X86  SoftwareSource = "win32_x86"
	SourceWin32User SoftwareSource = "win32_user"
	SourceAppX      SoftwareSource = "appx"
)

// InstallerKind 标识安装/卸载框架类型，用于精准推导静默卸载参数与安全策略（参考 BCUninstaller）。
type InstallerKind string

const (
	InstallerMSI           InstallerKind = "msi"
	InstallerInno          InstallerKind = "inno"
	InstallerNSIS          InstallerKind = "nsis"
	InstallerWiXBurn       InstallerKind = "wix_burn"
	InstallerSquirrel      InstallerKind = "squirrel"
	InstallerInstallShield InstallerKind = "installshield"
	InstallerAppX          InstallerKind = "appx"
	InstallerEXE           InstallerKind = "exe"
	InstallerUnknown       InstallerKind = "unknown"
)

// UninstallMode 标识本次卸载所选择的执行方式。
type UninstallMode string

const (
	UninstallStandard    UninstallMode = "standard"
	UninstallQuiet       UninstallMode = "quiet"
	UninstallWinGet      UninstallMode = "winget"
	UninstallAppX        UninstallMode = "appx"
	UninstallAppXAllUser UninstallMode = "appx_all_users"
)

// LeftoverKind 标识卸载残留条目类别。
type LeftoverKind string

const (
	LeftoverDir         LeftoverKind = "dir"
	LeftoverFile        LeftoverKind = "file"
	LeftoverShortcut    LeftoverKind = "shortcut"
	LeftoverRegistryKey LeftoverKind = "registry_key"
)

// LeftoverConfidence 标识残留检测置信度分级（参考 BCUninstaller ConfidenceGenerator）。
type LeftoverConfidence string

const (
	ConfidenceHigh   LeftoverConfidence = "high"
	ConfidenceMedium LeftoverConfidence = "medium"
	ConfidenceLow    LeftoverConfidence = "low"
)

// ExportFormat 标识已装软件清单导出格式。
type ExportFormat string

const (
	ExportCSV      ExportFormat = "csv"
	ExportJSON     ExportFormat = "json"
	ExportMarkdown ExportFormat = "markdown"
)

// SortField 标识软件列表排序维度。
type SortField string

const (
	SortBySize      SortField = "size"
	SortByName      SortField = "name"
	SortByDate      SortField = "date"
	SortByPublisher SortField = "publisher"
)

// SoftwareEntry 表示本机发现的一款已安装软件或商店应用。
type SoftwareEntry struct {
	ID                   string         `json:"id"`
	DisplayName          string         `json:"display_name"`
	Version              string         `json:"version"`
	Publisher            string         `json:"publisher"`
	InstallDate          string         `json:"install_date"` // YYYY-MM-DD
	InstallDateRaw       string         `json:"install_date_raw,omitempty"`
	SizeBytes            int64          `json:"size_bytes"`
	SizeExact            bool           `json:"size_exact,omitempty"`
	Source               SoftwareSource `json:"source"`
	Arch                 string         `json:"arch"`  // x64 | x86 | arm64 | neutral
	Scope                string         `json:"scope"` // machine | user
	InstallerKind        InstallerKind  `json:"installer_kind"`
	InstallLocation      string         `json:"install_location,omitempty"`
	DisplayIcon          string         `json:"display_icon,omitempty"`
	AppXLogoRel          string         `json:"appx_logo_rel,omitempty"`
	ExePath              string         `json:"exe_path,omitempty"`
	UninstallString      string         `json:"uninstall_string,omitempty"`
	QuietUninstallString string         `json:"quiet_uninstall_string,omitempty"`
	ModifyPath           string         `json:"modify_path,omitempty"`
	RegistryRoot         string         `json:"registry_root,omitempty"` // HKLM | HKCU
	RegistryKeyPath      string         `json:"registry_key_path,omitempty"`
	RegistrySubKey       string         `json:"registry_sub_key,omitempty"`
	PackageFullName      string         `json:"package_full_name,omitempty"`
	PackageFamilyName    string         `json:"package_family_name,omitempty"`
	WingetID             string         `json:"winget_id,omitempty"`
	WingetVersion        string         `json:"winget_version,omitempty"`
	WingetAvailable      string         `json:"winget_available,omitempty"`
	IsSystemComponent    bool           `json:"is_system_component,omitempty"`
	IsUpdate             bool           `json:"is_update,omitempty"`
	IsOrphaned           bool           `json:"is_orphaned,omitempty"`
	IsProtected          bool           `json:"is_protected,omitempty"`
	ProtectedReason      string         `json:"protected_reason,omitempty"`
	HelpLink             string         `json:"help_link,omitempty"`
	URLInfoAbout         string         `json:"url_info_about,omitempty"`
	Comments             string         `json:"comments,omitempty"`
	WindowsInstaller     bool           `json:"windows_installer,omitempty"`
	BundleCachePath      string         `json:"bundle_cache_path,omitempty"`
	InnoHint             string         `json:"inno_hint,omitempty"`
}

// HasWin32Registry 判断条目是否来自 Win32 卸载注册表。
func (e SoftwareEntry) HasWin32Registry() bool {
	return e.RegistryRoot != "" && e.RegistryKeyPath != ""
}

// FullRegistryPath 返回完整的 Windows 注册表路径（如 HKEY_LOCAL_MACHINE\SOFTWARE\...）。
func (e SoftwareEntry) FullRegistryPath() string {
	if e.RegistryRoot == "" || e.RegistryKeyPath == "" {
		return ""
	}
	root := e.RegistryRoot
	switch root {
	case "HKLM":
		root = "HKEY_LOCAL_MACHINE"
	case "HKCU":
		root = "HKEY_CURRENT_USER"
	}
	return root + `\` + e.RegistryKeyPath
}

// IconSpec 返回供 winicon.ExtractIconPNG 提取的最佳图标路径规格。
func (e SoftwareEntry) IconSpec() string {
	if e.DisplayIcon != "" {
		return e.DisplayIcon
	}
	return e.ExePath
}

// WebsiteURL 返回最适合打开的官网或帮助链接。
func (e SoftwareEntry) WebsiteURL() string {
	if e.URLInfoAbout != "" {
		return e.URLInfoAbout
	}
	return e.HelpLink
}

// ScanSummary 汇总本机已安装软件的统计指标。
type ScanSummary struct {
	TotalCount       int   `json:"total_count"`
	VisibleCount     int   `json:"visible_count"`
	Win32Count       int   `json:"win32_count"`
	AppXCount        int   `json:"appx_count"`
	WinGetCount      int   `json:"winget_count"`
	SystemCount      int   `json:"system_count"`
	OrphanCount      int   `json:"orphan_count"`
	TotalSizeBytes   int64 `json:"total_size_bytes"`
	VisibleSizeBytes int64 `json:"visible_size_bytes"`
}

// ScanReport 描述一次软件清单扫描结果。
type ScanReport struct {
	Entries       []SoftwareEntry `json:"entries"`
	Summary       ScanSummary     `json:"summary"`
	IsAdmin       bool            `json:"is_admin"`
	AppXLoaded    bool            `json:"appx_loaded"`
	AppXWarning   string          `json:"appx_warning,omitempty"`
	WinGetLoaded  bool            `json:"winget_loaded"`
	WinGetWarning string          `json:"winget_warning,omitempty"`
	ScannedAt     time.Time       `json:"scanned_at"`
	ElapsedMs     int64           `json:"elapsed_ms"`
}

// UninstallPlan 描述某一卸载模式的可执行计划与权限需求。
type UninstallPlan struct {
	Mode              UninstallMode `json:"mode"`
	Executable        string        `json:"executable"`
	Arguments         string        `json:"arguments"`
	DisplayCommand    string        `json:"display_command"`
	RequiresElevation bool          `json:"requires_elevation"`
	QuietSupported    bool          `json:"quiet_supported"`
	QuietInferred     bool          `json:"quiet_inferred"`
	Supported         bool          `json:"supported"`
	UnsupportedReason string        `json:"unsupported_reason,omitempty"`
}

// UninstallResult 描述单次软件卸载执行结果。
type UninstallResult struct {
	AppID           string        `json:"app_id"`
	AppName         string        `json:"app_name"`
	Mode            UninstallMode `json:"mode"`
	Command         string        `json:"command"`
	ExitCode        int           `json:"exit_code"`
	StillRegistered bool          `json:"still_registered"`
	Cancelled       bool          `json:"cancelled"`
	ElapsedMs       int64         `json:"elapsed_ms"`
	Output          string        `json:"output,omitempty"`
	Error           string        `json:"error,omitempty"`
}

// LeftoverItem 描述一条卸载后或当前软件关联的磁盘/快捷方式/注册表残留。
type LeftoverItem struct {
	Owner        *SoftwareEntry     `json:"-"`
	ID           string             `json:"id"`
	Kind         LeftoverKind       `json:"kind"`
	Path         string             `json:"path"`
	RegistryRoot string             `json:"registry_root,omitempty"`
	RegistryPath string             `json:"registry_path,omitempty"`
	SizeBytes    int64              `json:"size_bytes"`
	FileCount    int                `json:"file_count"`
	Confidence   LeftoverConfidence `json:"confidence"`
	ReasonCode   string             `json:"reason_code"` // install_dir | appdata_exact | appdata_compact | appx_package | shortcut_broken | reg_uninstall | reg_software_exact | reg_software_vendor
	Protected    bool               `json:"protected,omitempty"`
	Selected     bool               `json:"selected"`
}

// LeftoverScanResult 描述针对指定软件的深度残留扫描结果。
type LeftoverScanResult struct {
	AppID                string         `json:"app_id"`
	AppName              string         `json:"app_name"`
	TargetStillInstalled bool           `json:"target_still_installed,omitempty"`
	Error                string         `json:"error,omitempty"`
	Items                []LeftoverItem `json:"items"`
	TotalBytes           int64          `json:"total_bytes"`
	HighCount            int            `json:"high_count"`
	MediumCount          int            `json:"medium_count"`
	LowCount             int            `json:"low_count"`
	ScannedAt            time.Time      `json:"scanned_at"`
	ElapsedMs            int64          `json:"elapsed_ms"`
}

// CleanupResult 描述残留安全清理执行结果。
type CleanupResult struct {
	RemovedCount    int               `json:"removed_count"`
	FailedCount     int               `json:"failed_count"`
	SkippedCount    int               `json:"skipped_count"`
	ReclaimedBytes  int64             `json:"reclaimed_bytes"`
	RemovedIDs      []string          `json:"removed_ids,omitempty"`
	FailedIDs       map[string]string `json:"failed_ids,omitempty"`
	RegistryBackups []string          `json:"registry_backups,omitempty"`
	LockedPaths     []string          `json:"locked_paths,omitempty"`
	Errors          []string          `json:"errors,omitempty"`
}

// WinGetMatch 表示通过 winget list 匹配到的包元数据。
type WinGetMatch struct {
	Name      string
	ID        string
	Version   string
	Available string
	Source    string
}

// FilterCriteria 描述软件列表的多维正交筛选与排序条件。
type FilterCriteria struct {
	SourceFilter string // all | win32 | appx | winget | orphan
	ShowSystem   bool
	Query        string
	SortBy       SortField
	SortAsc      bool
}
