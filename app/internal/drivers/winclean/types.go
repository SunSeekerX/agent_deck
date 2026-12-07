package winclean

import "time"

// RiskTier 表示清理项的安全风险等级。
type RiskTier string

const (
	TierSafe   RiskTier = "safe"   // 安全可重建缓存/临时项，默认勾选
	TierReview RiskTier = "review" // 建议人工复核项（回收站/旧安装器/旧驱动/冷构建目录），默认不勾选
	TierHeavy  RiskTier = "heavy"  // 重型系统维护项（WinSxS/Windows.old/WSL VHDX/孤立 MSI），独立卡片+强制确认
)

// CategoryID 表示垃圾清理左侧分组分类。
type CategoryID string

const (
	CatSystem    CategoryID = "system"
	CatBrowser   CategoryID = "browser"
	CatApps      CategoryID = "apps"
	CatDevEco    CategoryID = "dev_eco"
	CatDrivers   CategoryID = "drivers"
	CatArtifacts CategoryID = "artifacts"
	CatHeavy     CategoryID = "heavy"
	CatCommunity CategoryID = "community"
)

// ArtifactHit 描述在开发者项目目录中发现的一处可重建构建/依赖产物目录。
type ArtifactHit struct {
	ID              string    `json:"id"`
	ProjectRoot     string    `json:"projectRoot"`
	ProjectName     string    `json:"projectName"`
	ArtifactPath    string    `json:"artifactPath"`
	ArtifactName    string    `json:"artifactName"`
	Ecosystem       string    `json:"ecosystem"` // node | rust | python | java | dotnet | flutter | cmake | php | swift | zig | unity | unreal | godot | ...
	SizeBytes       int64     `json:"sizeBytes"`
	FileCount       int       `json:"fileCount"`
	LastActivity    time.Time `json:"lastActivity"`
	InactiveDays    int       `json:"inactiveDays"`
	HasHardlinks    bool      `json:"hasHardlinks,omitempty"` // 如 pnpm store 硬链接提示
	Tier            RiskTier  `json:"tier"`
	SensitiveReason string    `json:"sensitiveReason,omitempty"`
}

// MSIOrphanEntry 描述在 C:\Windows\Installer 下经 Fail-Closed 双源校验检出的孤立 .msi/.msp 文件。
type MSIOrphanEntry struct {
	Path        string    `json:"path"`
	FileName    string    `json:"fileName"`
	Kind        string    `json:"kind"` // msi | msp
	SizeBytes   int64     `json:"sizeBytes"`
	ModTime     time.Time `json:"modTime"`
	Reason      string    `json:"reason"`
	Quarantined bool      `json:"quarantined,omitempty"`
}

// MSIOrphanReport 汇总 C:\Windows\Installer 孤立包体检结果或门禁拦截状态。
type MSIOrphanReport struct {
	Blocked     bool             `json:"blocked"`
	BlockReason string           `json:"blockReason,omitempty"`
	Items       []MSIOrphanEntry `json:"items"`
	TotalBytes  int64            `json:"totalBytes"`
	ScannedAt   time.Time        `json:"scannedAt"`
}

// MSIQuarantineItem 记录已移入 <DataDir>/quarantine/msi/ 隔离区的安装包元数据，支持一键还原或清空。
type MSIQuarantineItem struct {
	ID             string    `json:"id"`
	OriginalPath   string    `json:"originalPath"`
	QuarantinePath string    `json:"quarantinePath"`
	FileName       string    `json:"fileName"`
	SizeBytes      int64     `json:"sizeBytes"`
	QuarantinedAt  time.Time `json:"quarantinedAt"`
}

// VolumeCacheResult 描述单个官方 Windows VolumeCaches COM 处理器的空间预估或清理结果。
type VolumeCacheResult struct {
	HandlerName string `json:"handlerName"`
	SizeBytes   int64  `json:"sizeBytes"`
	Available   bool   `json:"available"`
	Error       string `json:"error,omitempty"`
}

// Winapp2FileTarget 描述外部 Winapp2.ini 经严筛后保留的一条纯文件缓存目标。
type Winapp2FileTarget struct {
	Dir        string   `json:"dir"`
	Patterns   []string `json:"patterns"`
	Recurse    bool     `json:"recurse"`
	RemoveSelf bool     `json:"removeSelf"`
}

// Winapp2Rule 描述外部 Winapp2.ini 经安全过滤后的单条纯净缓存规则（零 RegKey、零敏感数据）。
type Winapp2Rule struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Section    string              `json:"section"`
	NeedsAdmin bool                `json:"needsAdmin"`
	Targets    []Winapp2FileTarget `json:"targets"`
}

// Winapp2ImportStats 汇总导入外部 Winapp2.ini 时的过滤统计。
type Winapp2ImportStats struct {
	TotalParsed  int `json:"totalParsed"`
	Accepted     int `json:"accepted"`
	RejectedReg  int `json:"rejectedReg"`
	RejectedRisk int `json:"rejectedRisk"`
	RejectedPath int `json:"rejectedPath"`
}
