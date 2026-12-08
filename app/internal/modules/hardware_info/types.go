package hardwareinfo

import (
	"context"
	"time"
)

// OSInfo 描述宿主操作系统、启动模式与虚拟化安全状态。
type OSInfo struct {
	ProductName    string `json:"productName"`
	DisplayVersion string `json:"displayVersion,omitempty"`
	Build          string `json:"build,omitempty"`
	Arch           string `json:"arch"`
	UptimeSec      uint64 `json:"uptimeSec"`
	BootMode       string `json:"bootMode,omitempty"` // UEFI | Legacy | Unknown
	SecureBoot     string `json:"secureBoot,omitempty"` // enabled | disabled | unsupported | unknown
	Virtualization bool   `json:"virtualization"`
	IsAdmin        bool   `json:"isAdmin"`
}

// SystemBoardInfo 描述整机型号、主板与 BIOS/UEFI 固件信息（来源 SMBIOS Type 0/1/2/3）。
type SystemBoardInfo struct {
	Manufacturer string `json:"manufacturer,omitempty"`
	Model        string `json:"model,omitempty"`
	ChassisType  string `json:"chassisType,omitempty"`
	BoardVendor  string `json:"boardVendor,omitempty"`
	BoardModel   string `json:"boardModel,omitempty"`
	BoardVersion string `json:"boardVersion,omitempty"`
	BIOSVendor   string `json:"biosVendor,omitempty"`
	BIOSVersion  string `json:"biosVersion,omitempty"`
	BIOSDate     string `json:"biosDate,omitempty"`
}

// CPUInfo 描述处理器型号、核心拓扑、频率、各级缓存与关键指令集。
type CPUInfo struct {
	Name          string   `json:"name"`
	Vendor        string   `json:"vendor,omitempty"`
	Socket        string   `json:"socket,omitempty"`
	Architecture  string   `json:"architecture,omitempty"`
	PhysicalCores int      `json:"physicalCores"`
	LogicalCores  int      `json:"logicalCores"`
	PerfCores     int      `json:"perfCores,omitempty"`
	EffCores      int      `json:"effCores,omitempty"`
	BaseClockMHz  int      `json:"baseClockMhz,omitempty"`
	MaxClockMHz   int      `json:"maxClockMhz,omitempty"`
	L1CacheKB     int      `json:"l1CacheKb,omitempty"`
	L2CacheKB     int      `json:"l2CacheKb,omitempty"`
	L3CacheKB     int      `json:"l3CacheKb,omitempty"`
	Features      []string `json:"features,omitempty"`
}

// MemoryModule 描述单根物理内存条（SMBIOS Type 17）。
type MemoryModule struct {
	Slot          string `json:"slot"`
	Bank          string `json:"bank,omitempty"`
	SizeBytes     uint64 `json:"sizeBytes"`
	Type          string `json:"type,omitempty"`          // DDR5 | DDR4 | LPDDR5X ...
	SpeedMTs      int    `json:"speedMts,omitempty"`      // 标称速率 MT/s
	ConfiguredMTs int    `json:"configuredMts,omitempty"` // 实际运行速率 MT/s
	Manufacturer  string `json:"manufacturer,omitempty"`
	PartNumber    string `json:"partNumber,omitempty"`
	FormFactor    string `json:"formFactor,omitempty"` // DIMM | SODIMM
	VoltageMV     int    `json:"voltageMv,omitempty"`
}

// MemoryInfo 汇总系统总内存、实时使用与全部内存插槽明细。
type MemoryInfo struct {
	TotalBytes     uint64         `json:"totalBytes"`
	AvailBytes     uint64         `json:"availBytes"`
	UsedBytes      uint64         `json:"usedBytes"`
	UsagePercent   float64        `json:"usagePercent"`
	TotalSlots     int            `json:"totalSlots,omitempty"`
	PopulatedSlots int            `json:"populatedSlots,omitempty"`
	MemoryType     string         `json:"memoryType,omitempty"`
	MaxSpeedMTs    int            `json:"maxSpeedMts,omitempty"`
	Modules        []MemoryModule `json:"modules,omitempty"`
}

// GPUInfo 描述单张显卡的静态规格与（若支持 NVML）实时遥测快照。
type GPUInfo struct {
	Index              int     `json:"index"`
	Name               string  `json:"name"`
	Vendor             string  `json:"vendor,omitempty"`
	VendorID           string  `json:"vendorId,omitempty"`
	DeviceID           string  `json:"deviceId,omitempty"`
	SubVendor          string  `json:"subVendor,omitempty"`
	VRAMBytes          uint64  `json:"vramBytes"`
	DriverVersion      string  `json:"driverVersion,omitempty"`
	DriverDate         string  `json:"driverDate,omitempty"`
	HardwareID         string  `json:"hardwareId,omitempty"`
	Discrete           bool    `json:"discrete"`
	IsNVIDIA           bool    `json:"isNvidia"`
	HasNVMLIndex       bool    `json:"hasNvmlIndex,omitempty"`
	NVMLIndex          int     `json:"nvmlIndex,omitempty"`
	CUDAVersion        string  `json:"cudaVersion,omitempty"`
	TelemetryAvailable bool    `json:"telemetryAvailable,omitempty"`
	UtilizationPct     int     `json:"utilizationPct,omitempty"`
	VRAMUsedBytes      uint64  `json:"vramUsedBytes,omitempty"`
	TempC              int     `json:"tempC,omitempty"`
	PowerW             float64 `json:"powerW,omitempty"`
	PowerLimitW        float64 `json:"powerLimitW,omitempty"`
	FanPct             int     `json:"fanPct,omitempty"`
	GraphicsClockMHz   int     `json:"graphicsClockMhz,omitempty"`
	MemoryClockMHz     int     `json:"memoryClockMhz,omitempty"`
}

// VolumeInfo 描述单个已挂载逻辑分区。
type VolumeInfo struct {
	Drive      string `json:"drive"` // e.g. C:\
	Label      string `json:"label,omitempty"`
	FileSystem string `json:"fileSystem,omitempty"`
	TotalBytes uint64 `json:"totalBytes"`
	UsedBytes  uint64 `json:"usedBytes"`
	FreeBytes  uint64 `json:"freeBytes"`
	Removable  bool   `json:"removable,omitempty"`
}

// DiskInfo 描述一块物理磁盘及其挂载分区。
type DiskInfo struct {
	Index     int          `json:"index"`
	Model     string       `json:"model"`
	Vendor    string       `json:"vendor,omitempty"`
	Serial    string       `json:"serial,omitempty"`
	Firmware  string       `json:"firmware,omitempty"`
	BusType   string       `json:"busType,omitempty"`   // NVMe | SATA | USB | SAS | Virtual
	MediaType string       `json:"mediaType,omitempty"` // NVMe SSD | SSD | HDD
	SizeBytes uint64       `json:"sizeBytes"`
	Volumes   []VolumeInfo `json:"volumes,omitempty"`
}

// DisplayInfo 描述一台已连接显示器（含 EDID 型号与当前分辨率/刷新率）。
type DisplayInfo struct {
	DeviceName      string  `json:"deviceName"`
	Manufacturer    string  `json:"manufacturer,omitempty"`
	PNPCode         string  `json:"pnpCode,omitempty"`
	Model           string  `json:"model,omitempty"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	RefreshHz       int     `json:"refreshHz,omitempty"`
	DiagonalInch    float64 `json:"diagonalInch,omitempty"`
	Primary         bool    `json:"primary,omitempty"`
	ManufactureYear int     `json:"manufactureYear,omitempty"`
}

// NetworkAdapterInfo 描述单个网络适配器（零子进程 iphlpapi/net 采集）。
type NetworkAdapterInfo struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type"`   // ethernet | wifi | virtual | other
	Status      string   `json:"status"` // up | down
	MAC         string   `json:"mac,omitempty"`
	SpeedMbps   uint64   `json:"speedMbps,omitempty"`
	IPv4        []string `json:"ipv4,omitempty"`
	IPv6        []string `json:"ipv6,omitempty"`
	Physical    bool     `json:"physical"`
}

// AudioDeviceInfo 描述本机音频控制器/输出设备。
type AudioDeviceInfo struct {
	Name          string `json:"name"`
	Vendor        string `json:"vendor,omitempty"`
	DriverVersion string `json:"driverVersion,omitempty"`
}

// BatteryInfo 描述笔记本/UPS 电源与电池状态。
type BatteryInfo struct {
	Present      bool `json:"present"`
	ACOnline     bool `json:"acOnline"`
	Percent      int  `json:"percent"`
	Charging     bool `json:"charging"`
	RemainingSec int  `json:"remainingSec,omitempty"`
}

// AIModelFit 描述特定参数规模本地大模型在当前硬件下的运行评估结果。
type AIModelFit struct {
	Scale        string `json:"scale"`        // e.g. "7B–8B (Q4)"
	NeedVRAMGB   int    `json:"needVramGb"`   // 推荐显存 GB
	NeedRAMGB    int    `json:"needRamGb"`    // 回退内存 GB
	Status       string `json:"status"`       // optimal | tight | ram_offload | insufficient
	BackendHint  string `json:"backendHint"`  // gpu | hybrid | cpu | none
	DetailKey    string `json:"detailKey"`    // i18n key
	ExampleNames string `json:"exampleNames"` // e.g. Qwen3-8B / Llama-3.1-8B
}

// AIReadinessReport 汇总基于本机 GPU 显存、系统内存、CPU 与磁盘剩余空间的本地 AI 算力评估。
type AIReadinessReport struct {
	Tier                   string       `json:"tier"` // flagship | workstation | capable | entry | cpu_only
	Score                  int          `json:"score"`
	TotalDiscreteVRAMBytes uint64       `json:"totalDiscreteVramBytes"`
	TotalSystemRAMBytes    uint64       `json:"totalSystemRamBytes"`
	MaxDiskFreeBytes       uint64       `json:"maxDiskFreeBytes"`
	RecommendedBackend     string       `json:"recommendedBackend"`
	RecommendedMaxParams   string       `json:"recommendedMaxParams"`
	RecommendedQuant       string       `json:"recommendedQuant"`
	SummaryKey             string       `json:"summaryKey"`
	ModelTiers             []AIModelFit `json:"modelTiers"`
}

// HardwareSnapshot 是单次完整只读硬件配置扫描的结构化快照。
type HardwareSnapshot struct {
	ScannedAt   time.Time            `json:"scannedAt"`
	ElapsedMs   int64                `json:"elapsedMs"`
	HostName    string               `json:"hostName"`
	Platform    string               `json:"platform"`
	OS          OSInfo               `json:"os"`
	System      SystemBoardInfo      `json:"system"`
	CPU         CPUInfo              `json:"cpu"`
	Memory      MemoryInfo           `json:"memory"`
	GPUs        []GPUInfo            `json:"gpus"`
	Disks       []DiskInfo           `json:"disks"`
	Volumes     []VolumeInfo         `json:"volumes"`
	Displays    []DisplayInfo        `json:"displays"`
	Networks    []NetworkAdapterInfo `json:"networks"`
	Audio       []AudioDeviceInfo    `json:"audio"`
	Battery     BatteryInfo          `json:"battery"`
	AIReadiness AIReadinessReport    `json:"aiReadiness"`
}

// GPULiveSample 是单张 GPU 的实时轻监控样本。
type GPULiveSample struct {
	Index            int     `json:"index"`
	Name             string  `json:"name"`
	UtilizationPct   int     `json:"utilizationPct"`
	VRAMUsedBytes    uint64  `json:"vramUsedBytes"`
	VRAMTotalBytes   uint64  `json:"vramTotalBytes"`
	TempC            int     `json:"tempC"`
	PowerW           float64 `json:"powerW"`
	PowerLimitW      float64 `json:"powerLimitW"`
	FanPct           int     `json:"fanPct"`
	GraphicsClockMHz int     `json:"graphicsClockMhz"`
	MemoryClockMHz   int     `json:"memoryClockMhz"`
	Available        bool    `json:"available"`
}

// LiveTelemetry 是 2 秒级低开销实时轻监控快照（仅在页面活跃时按需采样）。
type LiveTelemetry struct {
	SampledAt     time.Time       `json:"sampledAt"`
	CPUPercent    float64         `json:"cpuPercent"`
	MemUsedBytes  uint64          `json:"memUsedBytes"`
	MemTotalBytes uint64          `json:"memTotalBytes"`
	MemPercent    float64         `json:"memPercent"`
	UptimeSec     uint64          `json:"uptimeSec"`
	Battery       BatteryInfo     `json:"battery"`
	GPUs          []GPULiveSample `json:"gpus,omitempty"`
}

// Service 是硬件配置垂直业务域纯逻辑服务（零 UI 依赖，可供 GUI/CLI/单测复用）。
type Service struct {
	prober platformProber
}

type platformProber interface {
	Scan(ctx context.Context) (HardwareSnapshot, error)
	SampleLive(ctx context.Context) LiveTelemetry
}

// NewService 创建硬件扫描与实时轻监控服务实例。
func NewService() *Service {
	return &Service{prober: newPlatformProber()}
}

// Scan 执行完整本机硬件配置扫描（含 SMBIOS / EDID / 显卡 / 磁盘 / 网卡 / 音频 / AI 算力评估）。
func (s *Service) Scan(ctx context.Context) (HardwareSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	snap, err := s.prober.Scan(ctx)
	if err != nil {
		return HardwareSnapshot{}, err
	}
	if snap.ScannedAt.IsZero() {
		snap.ScannedAt = time.Now()
	}
	if snap.ElapsedMs <= 0 {
		snap.ElapsedMs = time.Since(start).Milliseconds()
		if snap.ElapsedMs <= 0 {
			snap.ElapsedMs = 1
		}
	}
	snap.AIReadiness = EvaluateAIReadiness(snap)
	return snap, nil
}

// SampleLive 采集一次低开销实时遥测样本（CPU / 内存 / GPU / 电源）。
func (s *Service) SampleLive(ctx context.Context) LiveTelemetry {
	if ctx == nil {
		ctx = context.Background()
	}
	return s.prober.SampleLive(ctx)
}
