package disklens

import (
	"sync"
	"time"
)

// TargetKind 标识待扫描目标的类型（Windows 逻辑磁盘、自定义目录或 WSL 发行版）
type TargetKind string

const (
	TargetDrive  TargetKind = "drive"
	TargetFolder TargetKind = "folder"
	TargetWSL    TargetKind = "wsl"
)

// ScanEngine 标识本次扫描实际使用的底层引擎
type ScanEngine string

const (
	EngineMFT         ScanEngine = "ntfs_mft"
	EngineWalk        ScanEngine = "win_walk"
	EngineWSLHelper   ScanEngine = "wsl_helper"
	EngineWSLFallback ScanEngine = "wsl_fallback"
	EngineDemo        ScanEngine = "demo"
)

// SafetyLevel 标识目录或文件的删除安全等级
type SafetyLevel string

const (
	SafetyUnknown SafetyLevel = ""
	SafetySafe    SafetyLevel = "safe"    // 缓存/临时/构建产物，可安全清理
	SafetyReauth  SafetyLevel = "reauth"  // 清理后需重新登录或重新下载依赖/模型
	SafetyCaution SafetyLevel = "caution" // 含重要用户数据/聊天记录/配置，删除前须备份
	SafetySystem  SafetyLevel = "system"  // 操作系统核心目录，禁止直接删除
)

// FolderRole 标识目录在软件中的语义角色
type FolderRole string

const (
	RoleOther    FolderRole = "other"
	RoleCache    FolderRole = "cache"
	RoleLogs     FolderRole = "logs"
	RoleTemp     FolderRole = "temp"
	RoleBuild    FolderRole = "build"
	RoleModels   FolderRole = "models"
	RoleUserData FolderRole = "user_data"
	RoleProgram  FolderRole = "program"
	RoleSystem   FolderRole = "system"
	RoleBackup   FolderRole = "backup"
	RoleVHDX     FolderRole = "vhdx"
)

// SortColumn 控制树形列表与汇总视图的排序列
type SortColumn int

const (
	SortByAlloc SortColumn = iota
	SortByLogical
	SortByPercent
	SortByFiles
	SortByModTime
	SortByName
)

// SafetyFilter 控制安全等级快速筛选
type SafetyFilter string

const (
	FilterSafetyAll     SafetyFilter = "all"
	FilterSafetySafe    SafetyFilter = "safe"
	FilterSafetyReauth  SafetyFilter = "reauth"
	FilterSafetyCaution SafetyFilter = "caution"
)

// NodeFlags 紧凑位标志（单 uint16 零指针，保证百万节点零 GC 负担）
const (
	FlagDir        uint16 = 1 << 0
	FlagHidden     uint16 = 1 << 1
	FlagSystem     uint16 = 1 << 2
	FlagCompressed uint16 = 1 << 3
	FlagSparse     uint16 = 1 << 4
	FlagHardlink   uint16 = 1 << 5
	FlagReparse    uint16 = 1 << 6
	FlagDeleted    uint16 = 1 << 7
	FlagReadOnly   uint16 = 1 << 8
	FlagMetadata   uint16 = 1 << 9
)

// Node 为无指针紧凑树节点（56 字节/节点），配合 ScanTree.NameBuf 连续字节池消除 Go GC 扫描开销
type Node struct {
	Parent      uint32
	FirstChild  uint32 // 0 表示无子节点（根节点固定为 0）
	NextSibling uint32 // 0 表示无后续兄弟
	NameOff     uint32
	NameLen     uint16
	Flags       uint16
	ModTime     int64
	LogicalSize int64
	AllocSize   int64
	FileCount   uint32
	DirCount    uint32
	AttrIdx     int32 // 对应 ScanTree.Attributions 下标，-1 表示无归属标注
}

// IsDir 判断节点是否为目录
func (n Node) IsDir() bool { return n.Flags&FlagDir != 0 }

// IsDeleted 判断节点是否已被本轮操作删除
func (n Node) IsDeleted() bool { return n.Flags&FlagDeleted != 0 }

// IsHardlink 判断节点是否为去重后的次级硬链接（不计入重复物理占用）
func (n Node) IsHardlink() bool { return n.Flags&FlagHardlink != 0 }

// Attribution 描述某个文件夹或大文件的软件归属、安全等级与图标线索
type Attribution struct {
	RuleID      string            `json:"rule_id,omitempty"`
	AppID       string            `json:"app_id"`
	AppName     string            `json:"app_name"`
	AppNames    map[string]string `json:"app_names,omitempty"`
	Vendor      string            `json:"vendor,omitempty"`
	Category    string            `json:"category,omitempty"`
	IconID      string            `json:"icon_id,omitempty"`
	ExeIconPath string            `json:"exe_icon_path,omitempty"`
	Role        FolderRole        `json:"role"`
	Safety      SafetyLevel       `json:"safety"`
	Note        string            `json:"note,omitempty"`
	Notes       map[string]string `json:"notes,omitempty"`
	Source      string            `json:"source"` // builtin | online | user | agent | local_app | heuristic
	IsLeftover  bool              `json:"is_leftover,omitempty"`
	Evidence    string            `json:"evidence,omitempty"`
}

// LocalizedName 根据当前 UI 语言返回软件显示名
func (a Attribution) LocalizedName(locale string) string {
	if s := pickLocaleString(a.AppNames, locale); s != "" {
		return s
	}
	return a.AppName
}

// LocalizedNote 根据当前 UI 语言返回目录用途与清理建议说明
func (a Attribution) LocalizedNote(locale string) string {
	if s := pickLocaleString(a.Notes, locale); s != "" {
		return s
	}
	return a.Note
}

// ScanTarget 描述一个可扫描的磁盘、目录或 WSL 发行版目标
type ScanTarget struct {
	ID              string     `json:"id"`
	Kind            TargetKind `json:"kind"`
	Label           string     `json:"label"`
	Path            string     `json:"path"`          // Windows 如 C:\ 或 D:\code，WSL 如 /
	Distro          string     `json:"distro"`        // 仅 WSL 有效
	OSFamily        string     `json:"os_family"`     // windows11 | ubuntu | debian | ...
	FileSystem      string     `json:"file_system"`   // NTFS | ReFS | exFAT | ext4
	TotalBytes      int64      `json:"total_bytes"`   // 卷总容量
	FreeBytes       int64      `json:"free_bytes"`    // 卷剩余容量
	UsedBytes       int64      `json:"used_bytes"`    // 卷已用容量
	VHDXPath        string     `json:"vhdx_path"`     // 仅 WSL2 有效：宿主机 ext4.vhdx 路径
	VHDXPhysical    int64      `json:"vhdx_physical"` // 仅 WSL2 有效：ext4.vhdx 当前物理文件大小
	SupportsMFT     bool       `json:"supports_mft"`  // 是否为本地 NTFS 卷支持 MFT 极速扫描
	IsSystemDrive   bool       `json:"is_system_drive"`
	IsDockerManaged bool       `json:"is_docker_managed"`
}

// ScanOptions 控制单次扫描行为
type ScanOptions struct {
	PreferMFT      bool // Windows 本地 NTFS 卷优先走 MFT 直读（若未提权且 AllowElevate=true 则按需提权）
	AllowElevate   bool // 允许拉起独立提权 Helper 读取 $MFT
	ExcludeWSLMnt  bool // WSL 扫描时默认跳过 /mnt/<drive> 避免重复统计 Windows 盘
	Workers        int  // 并发遍历协程数，0 表示自动按 CPU 核心数决定
	OnProgress     func(ScanProgress)
	KnownHardlinks map[FileIdentity]struct{}
}

type FileIdentity struct {
	Device uint64
	File   uint64
}

// ScanProgress 描述扫描过程中的实时流式进度
type ScanProgress struct {
	Stage        string
	Engine       ScanEngine
	FilesScanned uint64
	DirsScanned  uint64
	BytesScanned int64
	Percent      float32 // 0..1，未知总量时为 0
	ElapsedMs    int64
}

// FlatRow 表示虚拟列表中的一行可见节点
type FlatRow struct {
	NodeIdx       uint32
	Depth         int
	Expanded      bool
	HasChildren   bool
	ParentPercent float64 // 占父目录物理空间比例 (0..1)
	RootPercent   float64 // 占本次扫描根节点总空间比例 (0..1)
}

// TopFileEntry 表示全盘大文件 Top 榜条目
type TopFileEntry struct {
	NodeIdx     uint32
	Name        string
	Path        string
	AllocSize   int64
	LogicalSize int64
	ModTime     int64
	RootPercent float64
	AttrIdx     int32
}

// AppAggregate 表示按软件归属合并统计后的总占用条目
type AppAggregate struct {
	AppID       string
	Attr        Attribution
	TotalAlloc  int64
	TotalLogic  int64
	FolderCount int
	FileCount   uint64
	RootPercent float64
	TopPaths    []uint32 // 占用最大的前若干个目录节点下标
	HasLeftover bool
}

// LeftoverEntry 表示疑似已卸载软件的残留目录条目
type LeftoverEntry struct {
	NodeIdx     uint32
	Path        string
	AllocSize   int64
	LogicalSize int64
	FileCount   uint32
	ModTime     int64
	Attr        Attribution
}

// VHDXSummary 描述 WSL2 虚拟磁盘实际占用与宿主机膨胀差值
type VHDXSummary struct {
	Distro           string
	VHDXPath         string
	PhysicalBytes    int64 // Windows 侧 ext4.vhdx 文件大小
	LogicalUsedBytes int64 // WSL 内部实际文件总占用
	ReclaimableBytes int64 // 预估可回收膨胀空间
	WSLTotalBytes    int64 // WSL 根文件系统总配额
	WSLFreeBytes     int64 // WSL 根文件系统剩余空间
}

// ScanTree 承载单次完整扫描结果（Arena 内存布局，低内存、零 GC 抖动）
type ScanTree struct {
	mu              sync.RWMutex
	ScanGen         uint64
	Revision        uint64
	Target          ScanTarget
	Engine          ScanEngine
	PathSep         byte // '\\' (Windows) 或 '/' (WSL)
	RootPrefix      string
	Nodes           []Node
	NameBuf         []byte
	Attributions    []Attribution
	AttributedNodes []uint32 // 仅记录有归属标注的节点下标，使聚合与残留计算从 300 万节点降为 ~9000 节点 (<1ms)
	ElapsedMs       int64
	ScannedAt       time.Time
	SkippedDirs     uint32
	Warnings        []string
	VHDX            *VHDXSummary

	// 派生视图缓存（可在归属标注或删除扣减后增量刷新）
	TopFiles             []TopFileEntry
	AppAggregates        []AppAggregate
	Leftovers            []LeftoverEntry
	SafeReclaimableBytes int64                   // 预计算可安全清理总物理占用（供 UI 120fps O(1) 读取）
	HardlinkGroups       map[uint32][]uint32     // 仅记录存在 >=2 条硬链接的同 inode 节点组（用于删除主链接时过户物理占用）
	HardlinkKeys         map[uint32]FileIdentity // 组首节点对应的文件身份，局部刷新时连接仍在扫描范围外的链接
}

// RLock 获取扫描树读锁，保护后台统计/搜索/导出与主线程原位变更并发安全。
func (t *ScanTree) RLock() {
	if t != nil {
		t.mu.RLock()
	}
}

// RUnlock 释放扫描树读锁。
func (t *ScanTree) RUnlock() {
	if t != nil {
		t.mu.RUnlock()
	}
}

// Lock 获取扫描树写锁，在修改节点标志/结构/派生缓存前串行化后台只读遍历。
func (t *ScanTree) Lock() {
	if t != nil {
		t.mu.Lock()
	}
}

// Unlock 释放扫描树写锁。
func (t *ScanTree) Unlock() {
	if t != nil {
		t.mu.Unlock()
	}
}
