package winopt

import "time"

const (
	// OpApplyPlan 是注册到 winelev 的白名单提权操作：按已确认计划先备份再执行安全优化。
	OpApplyPlan = "winopt.apply_plan"
	// OpRunRollback 是注册到 winelev 的白名单提权操作：运行已校验备份目录中的脱机还原脚本。
	OpRunRollback = "winopt.run_rollback"
)

// FormFactor 区分台式机与笔记本形态，用于决定电源/网卡优化策略。
type FormFactor string

const (
	FormDesktop FormFactor = "desktop"
	FormLaptop  FormFactor = "laptop"
	FormUnknown FormFactor = "unknown"
)

// CPUArchHint 标识处理器调度特性，避免误推不安全或不适用的调优。
type CPUArchHint string

const (
	CPUStandard    CPUArchHint = "standard"
	CPUIntelHybrid CPUArchHint = "intel_hybrid"
	CPUIntelES     CPUArchHint = "intel_es_hybrid"
	CPUAMDX3D      CPUArchHint = "amd_x3d"
)

// StartupTier 划分开机启动项、计划任务与第三方服务的三分类建议。
type StartupTier string

const (
	TierKeep    StartupTier = "keep"
	TierConfirm StartupTier = "confirm"
	TierDisable StartupTier = "disable"
)

// ActionID 标识受安全闸门保护的内置白名单优化动作。
type ActionID string

const (
	ActionDisableUSBPower        ActionID = "usb_power"
	ActionDisableMouseAccel      ActionID = "mouse_accel"
	ActionRestartRunawayLogi     ActionID = "restart_logi_agent"
	ActionDisableNICPowerSave    ActionID = "nic_powersave"
	ActionDisableRedundantItems  ActionID = "startup_disable_safe"
	ActionDisableOptionalNonDev  ActionID = "startup_disable_optional"
	ActionCapPagefile            ActionID = "pagefile_cap"
	ActionCleanTempSafe          ActionID = "clean_temp_safe"
	ActionCleanUpdaterCaches     ActionID = "clean_updater_caches"
	ActionEmptyRecycleBin        ActionID = "empty_recycle_bin"
)

// SafetyGuardrail 记录在当前设备上自动生效的只读安全保护锁。
type SafetyGuardrail struct {
	ID        string `json:"id"`
	Severity  string `json:"severity"` // locked | caution | info
	TitleKey  string `json:"titleKey"`
	DetailKey string `json:"detailKey"`
	DetailArg string `json:"detailArg,omitempty"`
}

// PlatformProfile 汇总硬件形态、CPU 特性、魔改驱动与透明代理安全画像。
type PlatformProfile struct {
	FormFactor               FormFactor        `json:"formFactor"`
	Manufacturer             string            `json:"manufacturer"`
	Model                    string            `json:"model"`
	BaseBoard                string            `json:"baseBoard"`
	BIOSVersion              string            `json:"biosVersion"`
	HasBattery               bool              `json:"hasBattery"`
	BatteryWearPct           float64           `json:"batteryWearPct,omitempty"`
	CPUName                  string            `json:"cpuName"`
	CPUCores                 int               `json:"cpuCores"`
	CPULogical               int               `json:"cpuLogical"`
	CPUHint                  CPUArchHint       `json:"cpuHint"`
	GPUName                  string            `json:"gpuName"`
	GPUDriverVersion         string            `json:"gpuDriverVersion"`
	GPUModdedDriver          bool              `json:"gpuModdedDriver"`
	FlightSigningEnabled     bool              `json:"flightSigningEnabled"`
	TestSigningEnabled       bool              `json:"testSigningEnabled"`
	SecureBootEnabled        bool              `json:"secureBootEnabled"`
	VirtualDisplayCount      int               `json:"virtualDisplayCount"`
	TransparentProxyDetected bool              `json:"transparentProxyDetected"`
	PrimaryGateway           string            `json:"primaryGateway"`
	PrimaryDNS               string            `json:"primaryDns"`
	Guardrails               []SafetyGuardrail `json:"guardrails"`
}

// DisplayModeInfo 描述单块活动显示器的当前刷新率与最高支持刷新率。
type DisplayModeInfo struct {
	DeviceName  string `json:"deviceName"`
	MonitorName string `json:"monitorName"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	CurrentHz   int    `json:"currentHz"`
	MaxHz       int    `json:"maxHz"`
	BelowMaxHz  bool   `json:"belowMaxHz"`
	IsPrimary   bool   `json:"isPrimary"`
}

// VolumeInfo 描述单个本地分区的容量与满盘警戒状态。
type VolumeInfo struct {
	DriveLetter string  `json:"driveLetter"`
	Label       string  `json:"label"`
	FileSystem  string  `json:"fileSystem"`
	SizeGB      float64 `json:"sizeGb"`
	FreeGB      float64 `json:"freeGb"`
	UsedPct     float64 `json:"usedPct"`
	NearFull    bool    `json:"nearFull"`
}

// PhysicalDiskInfo 描述物理 SSD/HDD 的健康与 SMART 关键指标。
type PhysicalDiskInfo struct {
	Model             string `json:"model"`
	MediaType         string `json:"mediaType"`
	BusType           string `json:"busType"`
	HealthStatus      string `json:"healthStatus"`
	SizeGB            float64 `json:"sizeGb"`
	TemperatureC      int    `json:"temperatureC"`
	TemperatureMaxC   int    `json:"temperatureMaxC"`
	WearPct           int    `json:"wearPct"`
	MaxReadLatencyMs  int    `json:"maxReadLatencyMs"`
	MaxWriteLatencyMs int    `json:"maxWriteLatencyMs"`
	MaxFlushLatencyMs int    `json:"maxFlushLatencyMs"`
}

// ProcessFamilyStat 汇总同名进程族的资源消耗。
type ProcessFamilyStat struct {
	Name           string  `json:"name"`
	Count          int     `json:"count"`
	WorkingSetMB   float64 `json:"workingSetMb"`
	PrivateMB      float64 `json:"privateMb"`
	TotalCPUSec    float64 `json:"totalCpuSec"`
	RecentCPUPct   float64 `json:"recentCpuPct"`
	AnomalousCPU   bool    `json:"anomalousCpu"`
}

// SystemSection 对应第 1 项诊断：电脑状态（CPU/RAM/GPU/显示器/SSD/高占用进程）。
type SystemSection struct {
	OSCaption        string              `json:"osCaption"`
	OSBuild          string              `json:"osBuild"`
	IsAdmin          bool                `json:"isAdmin"`
	UptimeHours      float64             `json:"uptimeHours"`
	PowerPlanName    string              `json:"powerPlanName"`
	PowerPlanGUID    string              `json:"powerPlanGuid"`
	TotalRAMGB       float64             `json:"totalRamGb"`
	UsedRAMGB        float64             `json:"usedRamGb"`
	FreeRAMGB        float64             `json:"freeRamGb"`
	RAMUsedPct       float64             `json:"ramUsedPct"`
	CommittedGB      float64             `json:"committedGb"`
	CommitLimitGB    float64             `json:"commitLimitGb"`
	RAMSpeedMHz      int                 `json:"ramSpeedMhz"`
	RAMSticksCount   int                 `json:"ramSticksCount"`
	GPUTempC         int                 `json:"gpuTempC"`
	GPUVRAMUsedMB    int                 `json:"gpuVramUsedMb"`
	GPUVRAMTotalMB   int                 `json:"gpuVramTotalMb"`
	GPUPState        string              `json:"gpuPState"`
	TrimEnabled      bool                `json:"trimEnabled"`
	TotalProcessCnt  int                 `json:"totalProcessCount"`
	Displays         []DisplayModeInfo   `json:"displays"`
	Volumes          []VolumeInfo        `json:"volumes"`
	PhysicalDisks    []PhysicalDiskInfo  `json:"physicalDisks"`
	TopRAMProcesses  []ProcessFamilyStat `json:"topRamProcesses"`
	TopCPUProcesses  []ProcessFamilyStat `json:"topCpuProcesses"`
	LogiAgentCPUSec  float64             `json:"logiAgentCpuSec"`
	LogiAgentMemMB   float64             `json:"logiAgentMemMb"`
	LogiAgentPID     int                 `json:"logiAgentPid"`
}

// PingSummary 汇总单目标延迟与抖动统计。
type PingSummary struct {
	Target   string  `json:"target"`
	Sent     int     `json:"sent"`
	Received int     `json:"received"`
	LossPct  float64 `json:"lossPct"`
	MinMs    float64 `json:"minMs"`
	AvgMs    float64 `json:"avgMs"`
	P95Ms    float64 `json:"p95Ms"`
	MaxMs    float64 `json:"maxMs"`
	JitterMs float64 `json:"jitterMs"`
}

// BufferbloatSummary 记录并发下载满载时的延迟恶化与链路瓶颈判断。
type BufferbloatSummary struct {
	Tested         bool        `json:"tested"`
	TestURL        string      `json:"testUrl,omitempty"`
	AvgMbps        float64     `json:"avgMbps"`
	PeakMbps       float64     `json:"peakMbps"`
	IdleWanAvgMs   float64     `json:"idleWanAvgMs"`
	LoadedWanAvgMs float64     `json:"loadedWanAvgMs"`
	DeltaMs        float64     `json:"deltaMs"`
	Grade          string      `json:"grade"`          // A+ | A | B | C | D | -
	BottleneckHint string      `json:"bottleneckHint"` // isp_or_router | cable_100m | wifi_limit | healthy
	LoadedGateway  PingSummary `json:"loadedGateway"`
	LoadedWan      PingSummary `json:"loadedWan"`
	Error          string      `json:"error,omitempty"`
}

// NICPowerProp 描述物理网卡单条节能高级属性。
type NICPowerProp struct {
	Keyword      string `json:"keyword"`
	DisplayName  string `json:"displayName"`
	CurrentValue string `json:"currentValue"` // "0" | "1"
	DisplayValue string `json:"displayValue"`
}

// NetworkSection 对应第 2 项诊断：网络（链路/Wi-Fi/Ping/DNS/Bufferbloat/后台带宽）。
type NetworkSection struct {
	AdapterName          string             `json:"adapterName"`
	AdapterDesc          string             `json:"adapterDesc"`
	PnPDeviceID          string             `json:"pnpDeviceId"`
	IsWiFi               bool               `json:"isWifi"`
	LinkSpeedText        string             `json:"linkSpeedText"`
	LinkSpeedMbps        int                `json:"linkSpeedMbps"`
	WiFiSSID             string             `json:"wifiSsid,omitempty"`
	WiFiSignalPct        int                `json:"wifiSignalPct,omitempty"`
	WiFiRadioType        string             `json:"wifiRadioType,omitempty"`
	Gateway              string             `json:"gateway"`
	DNSServers           []string           `json:"dnsServers"`
	AllowPowerOff        bool               `json:"allowPowerOff"`
	EnergySavingProps    []NICPowerProp     `json:"energySavingProps"`
	EnergyEnabledCount   int                `json:"energyEnabledCount"`
	IdlePingGateway      PingSummary        `json:"idlePingGateway"`
	IdlePingPublic       PingSummary        `json:"idlePingPublic"`
	DNSDomesticAvgMs     float64            `json:"dnsDomesticAvgMs"`
	DNSGlobalAvgMs       float64            `json:"dnsGlobalAvgMs"`
	Bufferbloat          BufferbloatSummary `json:"bufferbloat"`
	IdleUploadKBps       float64            `json:"idleUploadKbps"`
	IdleDownloadKBps     float64            `json:"idleDownloadKbps"`
	BandwidthHintApps    []string           `json:"bandwidthHintApps,omitempty"`
}

// BrowserInstanceReport 汇总单个浏览器家族（Chrome 或 Edge）的内存、缓存、设置与扩展体检。
type BrowserInstanceReport struct {
	Name                   string   `json:"name"`
	ProcessCount           int      `json:"processCount"`
	TotalWorkingSetMB      float64  `json:"totalWorkingSetMb"`
	TotalPrivateMB         float64  `json:"totalPrivateMb"`
	TabCount               int      `json:"tabCount"`
	TabPrivateMB           float64  `json:"tabPrivateMb"`
	ExtensionProcCount     int      `json:"extensionProcCount"`
	ExtensionPrivateMB     float64  `json:"extensionPrivateMb"`
	GPUPrivateMB           float64  `json:"gpuPrivateMb"`
	UserDataTotalMB        float64  `json:"userDataTotalMb"`
	CleanableCacheMB       float64  `json:"cleanableCacheMb"`
	CrashpadMB             float64  `json:"crashpadMb"`
	MemorySaverEnabled     bool     `json:"memorySaverEnabled"`
	SleepingTabsEnabled    bool     `json:"sleepingTabsEnabled"`
	BackgroundModeEnabled  bool     `json:"backgroundModeEnabled"`
	StartupBoostEnabled    bool     `json:"startupBoostEnabled"`
	ExtensionsInstalled    int      `json:"extensionsInstalled"`
	ExtensionsEnabled      int      `json:"extensionsEnabled"`
	AllURLsExtCount        int      `json:"allUrlsExtCount"`
	EnabledWalletCount     int      `json:"enabledWalletCount"`
	DuplicateEnabledNames  []string `json:"duplicateEnabledNames,omitempty"`
	BandwidthSharingExts   []string `json:"bandwidthSharingExts,omitempty"`
	OverlappingAdBlockers  []string `json:"overlappingAdBlockers,omitempty"`
}

// BrowserSection 对应第 3 项诊断：浏览器（Chrome/Edge 内存、缓存、设置与扩展）。
type BrowserSection struct {
	Browsers           []BrowserInstanceReport `json:"browsers"`
	TotalPrivateMB     float64                 `json:"totalPrivateMb"`
	TotalWorkingSetMB  float64                 `json:"totalWorkingSetMb"`
	TotalCacheMB       float64                 `json:"totalCacheMb"`
	TotalCrashpadMB    float64                 `json:"totalCrashpadMb"`
	ManualReviewHints  []string                `json:"manualReviewHints,omitempty"`
}

// USBPowerDevice 描述单个支持电源关闭管理的 USB/HID 设备。
type USBPowerDevice struct {
	InstanceName  string `json:"instanceName"`
	DeviceName    string `json:"deviceName"`
	AllowPowerOff bool   `json:"allowPowerOff"`
}

// GPUErrorSummary 聚合近 30 天显卡/硬件/异常重启日志。
type GPUErrorSummary struct {
	Provider  string `json:"provider"`
	EventID   int    `json:"eventId"`
	Count     int    `json:"count"`
	LatestAt  string `json:"latestAt"`
}

// InputGPUSection 对应第 4 项诊断：输入/卡顿（USB 省电、鼠标钩子、覆盖层/音频钩子、GPU 错误日志）。
type InputGPUSection struct {
	USBSelectiveSuspendAC   bool              `json:"usbSelectiveSuspendAc"`
	USBSelectiveSuspendDC   bool              `json:"usbSelectiveSuspendDc"`
	USBPowerOffEnabledCount int               `json:"usbPowerOffEnabledCount"`
	USBPowerOffTotal        int               `json:"usbPowerOffTotal"`
	USBDevices              []USBPowerDevice  `json:"usbDevices"`
	MouseAccelEnabled       bool              `json:"mouseAccelEnabled"`
	MouseSpeed              string            `json:"mouseSpeed"`
	MouseThreshold1         string            `json:"mouseThreshold1"`
	MouseThreshold2         string            `json:"mouseThreshold2"`
	GameDVREnabled          bool              `json:"gameDvrEnabled"`
	HookAndOverlayProcesses []string          `json:"hookAndOverlayProcesses,omitempty"`
	VirtualAudioDevices     []string          `json:"virtualAudioDevices,omitempty"`
	GPUErrorCount30d        int               `json:"gpuErrorCount30d"`
	KernelPower41Count30d   int               `json:"kernelPower41Count30d"`
	LiveKernelReports       []string          `json:"liveKernelReports,omitempty"`
	ErrorSummaries          []GPUErrorSummary `json:"errorSummaries,omitempty"`
}

// ClassifiedEntry 表示已三分类的一条开机启动项、计划任务或第三方自动启动服务。
type ClassifiedEntry struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"`     // startup_run | startup_uwp | sched_task | service
	Name        string      `json:"name"`
	Scope       string      `json:"scope"`    // HKCU | HKLM | UWP | TaskPath | Service
	Command     string      `json:"command"`
	Enabled     bool        `json:"enabled"`
	Running     bool        `json:"running,omitempty"`
	Tier        StartupTier `json:"tier"`     // keep | confirm | disable
	Category    string      `json:"category"` // security | hardware | dev | user_app | bloat | telemetry
	Protected   bool        `json:"protected"`
	ReasonKey   string      `json:"reasonKey"`
	TaskPath    string      `json:"taskPath,omitempty"`
	RegKeyPath  string      `json:"regKeyPath,omitempty"`
}

// StartupSection 对应第 5 项诊断：开机启动项、计划任务与第三方自启服务三分类。
type StartupSection struct {
	Items              []ClassifiedEntry `json:"items"`
	EnabledStartupCnt  int               `json:"enabledStartupCount"`
	ActiveTaskCnt      int               `json:"activeTaskCount"`
	AutoServiceCnt     int               `json:"autoServiceCount"`
	KeepCount          int               `json:"keepCount"`
	ConfirmCount       int               `json:"confirmCount"`
	DisableCount       int               `json:"disableCount"`
}

// DirSizeEntry 记录单个可清理缓存目录的占用体积。
type DirSizeEntry struct {
	Name   string  `json:"name"`
	Path   string  `json:"path"`
	SizeMB float64 `json:"sizeMb"`
}

// OrphanSwapFile 描述在非系统盘发现的历史长期未修改页面文件（仅只读提示）。
type OrphanSwapFile struct {
	Path      string  `json:"path"`
	SizeGB    float64 `json:"sizeGb"`
	LastWrite string  `json:"lastWrite"`
}

// StorageSection 对应第 6 项诊断：临时文件、超大缓存与虚拟内存膨胀。
type StorageSection struct {
	UserTempTotalMB       float64          `json:"userTempTotalMb"`
	WSLActiveSwapMB       float64          `json:"wslActiveSwapMb"`
	WSLActiveSwapDir      string           `json:"wslActiveSwapDir,omitempty"`
	UserTempCleanableMB   float64          `json:"userTempCleanableMb"`
	WindowsTempMB         float64          `json:"windowsTempMb"`
	CrashDumpsMB          float64          `json:"crashDumpsMb"`
	BrowserCrashpadMB     float64          `json:"browserCrashpadMb"`
	UpdaterCachesMB       float64          `json:"updaterCachesMb"`
	UpdaterCacheDirs      []DirSizeEntry   `json:"updaterCacheDirs,omitempty"`
	RecycleBinMB          float64          `json:"recycleBinMb"`
	RecycleBinItems       int              `json:"recycleBinItems"`
	PagefileAutoManaged   bool             `json:"pagefileAutoManaged"`
	PagefileActivePath    string           `json:"pagefileActivePath"`
	PagefileAllocatedGB   float64          `json:"pagefileAllocatedGb"`
	PagefileCurrentGB     float64          `json:"pagefileCurrentGb"`
	PagefilePeakGB        float64          `json:"pagefilePeakGb"`
	PagefileInitialMB     int              `json:"pagefileInitialMb"`
	PagefileMaxMB         int              `json:"pagefileMaxMb"`
	PagefileBloated       bool             `json:"pagefileBloated"`
	OrphanSwapFiles       []OrphanSwapFile `json:"orphanSwapFiles,omitempty"`
	HibernationEnabled    bool             `json:"hibernationEnabled"`
}

// OptAction 描述一条用户可勾选确认的安全优化动作。
type OptAction struct {
	ID                 ActionID `json:"id"`
	Group              string   `json:"group"` // input | network | startup | storage
	TitleKey           string   `json:"titleKey"`
	SummaryKey         string   `json:"summaryKey"`
	DetailArg          string   `json:"detailArg,omitempty"`
	Risk               string   `json:"risk"` // safe | optional
	DefaultChecked     bool     `json:"defaultChecked"`
	NeedsAdmin         bool     `json:"needsAdmin"`
	NeedsReboot        bool     `json:"needsReboot"`
	HasNetworkWatchdog bool     `json:"hasNetworkWatchdog"`
	EstimatedReclaimGB float64  `json:"estimatedReclaimGb,omitempty"`
	ItemCount          int      `json:"itemCount,omitempty"`
	TargetIDs          []string `json:"targetIds,omitempty"`
}

// DiagnosticReport 聚合 6 项只读体检全量结果、平台安全画像与建议优化清单。
type DiagnosticReport struct {
	ScannedAt       time.Time       `json:"scannedAt"`
	ElapsedMs       int64           `json:"elapsedMs"`
	Demo            bool            `json:"demo,omitempty"`
	Score           int             `json:"score"`
	Platform        PlatformProfile `json:"platform"`
	System          SystemSection   `json:"system"`
	Network         NetworkSection  `json:"network"`
	Browser         BrowserSection  `json:"browser"`
	InputGPU        InputGPUSection `json:"inputGpu"`
	Startup         StartupSection  `json:"startup"`
	Storage         StorageSection  `json:"storage"`
	Recommendations []OptAction     `json:"recommendations"`
	Warnings        []string        `json:"warnings,omitempty"`
}

// ScanOptions 控制只读扫描深度。
type ScanOptions struct {
	IncludeBufferbloat bool `json:"includeBufferbloat"`
}

// ApplyRequest 承载经用户明确确认后提交的优化计划请求。
type ApplyRequest struct {
	BackupBaseDir string           `json:"backupBaseDir"`
	ActionIDs     []ActionID       `json:"actionIds"`
	Baseline      DiagnosticReport `json:"baseline"`
}

// BackupArtifact 记录本次变更前生成的脱机备份目录与一键还原脚本路径。
type BackupArtifact struct {
	CreatedAt         time.Time `json:"createdAt"`
	BackupDir         string    `json:"backupDir"`
	ManifestPath      string    `json:"manifestPath"`
	RollbackAllScript string    `json:"rollbackAllScript"`
	RollbackNetScript string    `json:"rollbackNetScript"`
	ReadmePath        string    `json:"readmePath"`
	FileCount         int       `json:"fileCount"`
	RestorePointNote  string    `json:"restorePointNote,omitempty"`
}

// ActionExecResult 记录单条优化动作的执行状态。
type ActionExecResult struct {
	ID          ActionID `json:"id"`
	Success     bool     `json:"success"`
	FreedMB     float64  `json:"freedMb,omitempty"`
	NeedsReboot bool     `json:"needsReboot,omitempty"`
	Detail      string   `json:"detail,omitempty"`
	Error       string   `json:"error,omitempty"`
}

// ApplyResult 汇总整批安全优化执行结果、备份路径与看门狗日志。
type ApplyResult struct {
	ExecutedAt       time.Time          `json:"executedAt"`
	Backup           BackupArtifact     `json:"backup"`
	Results          []ActionExecResult `json:"results"`
	AppliedCount     int                `json:"appliedCount"`
	FailedCount      int                `json:"failedCount"`
	ImmediateFreedMB float64            `json:"immediateFreedMb"`
	NeedsReboot      bool               `json:"needsReboot"`
	WatchdogLog      string             `json:"watchdogLog,omitempty"`
}

// RollbackRequest 承载通过白名单提权执行脱机还原脚本的请求。
type RollbackRequest struct {
	BackupDir   string `json:"backupDir"`
	NetworkOnly bool   `json:"networkOnly"`
}

// MetricDelta 描述同条件复测下单项数值的优化前后对比。
type MetricDelta struct {
	DimensionKey string `json:"dimensionKey"`
	MetricKey    string `json:"metricKey"`
	Before       string `json:"before"`
	After        string `json:"after"`
	Delta        string `json:"delta"`
	Improved     bool   `json:"improved"`
}

// BeforeAfterComparison 汇总优化前后同条件数值对比表。
type BeforeAfterComparison struct {
	BeforeAt time.Time     `json:"beforeAt"`
	AfterAt  time.Time     `json:"afterAt"`
	Rows     []MetricDelta `json:"rows"`
}
