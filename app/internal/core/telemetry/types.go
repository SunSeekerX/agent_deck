package telemetry

import "time"

const (
	SchemaVersion      = "1.0"
	MaxPendingEvents   = 10000
	DefaultBatchSize   = 200
	DefaultFlushPeriod = 5 * time.Second
)

// EventCategory 描述功能行为热力事件的语义大类（严格禁止采集路径/账号/代码/密钥等敏感信息）
type EventCategory string

const (
	CategoryNav       EventCategory = "nav"
	CategoryClick     EventCategory = "click"
	CategorySwitch    EventCategory = "switch"
	CategoryLaunch    EventCategory = "launch"
	CategoryWorkspace EventCategory = "workspace"
	CategoryShortcut  EventCategory = "shortcut"
)

// Event 是单条脱敏后的功能交互行为记录，支持本地热力聚合与后续批量上传至分析服务端
type Event struct {
	ID         string            `json:"id"`
	Timestamp  time.Time         `json:"timestamp"`
	SessionID  string            `json:"sessionId"`
	Category   EventCategory     `json:"category"`
	TargetID   string            `json:"targetId"`
	Module     string            `json:"module,omitempty"`
	UserRole   string            `json:"userRole,omitempty"`
	DurationMs int64             `json:"durationMs,omitempty"`
	Meta       map[string]string `json:"meta,omitempty"`
}

// FeatureHeatStat 汇总单个功能点的点击/切换热度指标
type FeatureHeatStat struct {
	TargetID     string        `json:"targetId"`
	Category     EventCategory `json:"category"`
	Module       string        `json:"module,omitempty"`
	TotalCount   int64         `json:"totalCount"`
	Last7dCount  int64         `json:"last7dCount"`
	LastAt       time.Time     `json:"lastAt"`
	RecentDays   map[string]int64 `json:"recentDays,omitempty"` // YYYY-MM-DD (UTC) -> count (保留近 30 天)
}

// HeatmapSummary 保存持久化于本地的功能热力全量聚合快照
type HeatmapSummary struct {
	SchemaVersion  string                      `json:"schemaVersion"`
	InstallID      string                      `json:"installId"`
	UserRole       string                      `json:"userRole,omitempty"`
	UpdatedAt      time.Time                   `json:"updatedAt"`
	TotalEvents    int64                       `json:"totalEvents"`
	HourlyUTC      [24]int64                   `json:"hourlyUtc"`
	ModuleDwellSec map[string]int64            `json:"moduleDwellSec,omitempty"`
	RoleCounts     map[string]int64            `json:"roleCounts,omitempty"`
	Features       map[string]*FeatureHeatStat `json:"features,omitempty"`
}

// Snapshot 是供 UI 线程无锁读取的不可变热力视图快照
type Snapshot struct {
	InstallID       string
	UserRole        string
	UpdatedAt       time.Time
	TotalEvents     int64
	TodayEvents     int64
	PendingQueueLen int
	LastUploadAt    time.Time
	LastUploadErr   string
	LastUploadCount int
	HourlyUTC       [24]int64
	ModuleDwellSec  map[string]int64
	RoleCounts      map[string]int64
	Features        []FeatureHeatStat // 已按 TotalCount 倒序排列
}

// UploadConfig 控制后期向后台分析服务端批量上报的配置参数
type UploadConfig struct {
	Enabled     bool   `json:"enabled"`
	Endpoint    string `json:"endpoint"`
	AuthToken   string `json:"authToken,omitempty"`
	BatchSize   int    `json:"batchSize,omitempty"`
	IntervalSec int    `json:"intervalSec,omitempty"`
}

// UploadBatchPayload 是发往分析服务端的标准 JSON 协议载荷（支持 gzip 传输与 event.id 幂等去重）
type UploadBatchPayload struct {
	SchemaVersion  string            `json:"schemaVersion"`
	AppVersion     string            `json:"appVersion"`
	InstallID      string            `json:"installId"`
	UserRole       string            `json:"userRole,omitempty"`
	Platform       string            `json:"platform"`
	SentAt         time.Time         `json:"sentAt"`
	Events         []Event           `json:"events"`
	Summary        []FeatureHeatStat `json:"summary,omitempty"`
	ModuleDwellSec map[string]int64  `json:"moduleDwellSec,omitempty"`
}

// UploadResult 描述一次手动或定时上报的结果
type UploadResult struct {
	Uploaded  int
	Remaining int
	Status    int
	Skipped   bool
	Message   string
}
