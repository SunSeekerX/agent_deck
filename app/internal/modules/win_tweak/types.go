package wintweak

import (
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/kit/i18n"
)

// Category 划分 Windows 11 调优项的功能归属
type Category string

const (
	CatExplorer Category = "explorer"  // 资源管理器
	CatTaskbar  Category = "taskbar"   // 任务栏与桌面
	CatPrivacy  Category = "privacy"   // 隐私与去广告
	CatAIUpdate Category = "ai_update" // AI、Edge 与更新
	CatDevPerf  Category = "dev_perf"  // 开发效率与性能
	CatAdvanced Category = "advanced"  // 系统底层与高风险
)

// AllCategories 保持固定的展示顺序
var AllCategories = []Category{
	CatExplorer,
	CatTaskbar,
	CatPrivacy,
	CatAIUpdate,
	CatDevPerf,
	CatAdvanced,
}

// CategoryLabel 返回分类的当前语言名称
func CategoryLabel(cat Category) string {
	switch cat {
	case CatExplorer:
		return i18n.Lookup("t_wintweak_cat_explorer", "资源管理器")
	case CatTaskbar:
		return i18n.Lookup("t_wintweak_cat_taskbar", "任务栏与桌面")
	case CatPrivacy:
		return i18n.Lookup("t_wintweak_cat_privacy", "隐私与去广告")
	case CatAIUpdate:
		return i18n.Lookup("t_wintweak_cat_ai_update", "AI、Edge 与更新")
	case CatDevPerf:
		return i18n.Lookup("t_wintweak_cat_dev_perf", "开发效率与性能")
	case CatAdvanced:
		return i18n.Lookup("t_wintweak_cat_advanced", "系统底层与安全")
	default:
		return string(cat)
	}
}

// RiskLevel 标识单条调优项的安全与兼容性风险等级（借鉴 O&O ShutUp10++ 与社区避坑共识）
type RiskLevel string

const (
	RiskLow    RiskLevel = "low"    // 安全推荐
	RiskMedium RiskLevel = "medium" // 按需调整
	RiskHigh   RiskLevel = "high"   // 高风险谨慎
)

// RiskLabel 返回风险等级的当前语言标签
func RiskLabel(r RiskLevel) string {
	switch r {
	case RiskLow:
		return i18n.Lookup("t_wintweak_risk_low", "安全推荐")
	case RiskMedium:
		return i18n.Lookup("t_wintweak_risk_medium", "按需调整")
	case RiskHigh:
		return i18n.Lookup("t_wintweak_risk_high", "高风险谨慎")
	default:
		return string(r)
	}
}

// ApplyScope 区分当前用户态与系统级提权范围
type ApplyScope string

const (
	ScopeUser    ApplyScope = "user"    // HKCU 用户态，免管理员权限
	ScopeMachine ApplyScope = "machine" // HKLM / 系统服务 / 命令行，需管理员权限
)

// ScopeLabel 返回权限范围的当前语言标签
func ScopeLabel(s ApplyScope) string {
	if s == ScopeMachine {
		return i18n.Lookup("t_wintweak_scope_machine", "需管理员")
	}
	return i18n.Lookup("t_wintweak_scope_user", "免管理员")
}

// EffectTiming 描述更改后的生效方式
type EffectTiming string

const (
	EffectInstant  EffectTiming = "instant"  // 即时生效
	EffectExplorer EffectTiming = "explorer" // 重启资源管理器生效
	EffectSignOut  EffectTiming = "signout"  // 注销后生效
	EffectReboot   EffectTiming = "reboot"   // 重启电脑生效
)

// EffectLabel 返回生效方式的当前语言标签
func EffectLabel(e EffectTiming) string {
	switch e {
	case EffectInstant:
		return i18n.Lookup("t_wintweak_effect_instant", "即时生效")
	case EffectExplorer:
		return i18n.Lookup("t_wintweak_effect_explorer", "重启资源管理器生效")
	case EffectSignOut:
		return i18n.Lookup("t_wintweak_effect_signout", "注销后生效")
	case EffectReboot:
		return i18n.Lookup("t_wintweak_effect_reboot", "重启电脑生效")
	default:
		return string(e)
	}
}

// MinBuildLabel 返回可读的最低 Windows 版本要求文案（供低版本系统置灰提示）
func MinBuildLabel(minBuild int) string {
	switch {
	case minBuild >= 26200:
		return i18n.Lookup("t_wintweak_ui_req_win11_25h2", "需 Windows 11 25H2+")
	case minBuild >= 26100:
		return i18n.Lookup("t_wintweak_ui_req_win11_24h2", "需 Windows 11 24H2+")
	case minBuild >= 22631:
		return i18n.Lookup("t_wintweak_ui_req_win11_23h2", "需 Windows 11 23H2+")
	case minBuild >= 22621:
		return i18n.Lookup("t_wintweak_ui_req_win11_22h2", "需 Windows 11 22H2+")
	case minBuild >= 22000:
		return i18n.Lookup("t_wintweak_ui_req_win11", "需 Windows 11")
	case minBuild > 0:
		return i18n.Tf("t_wintweak_ui_badge_unsupported", i18n.Args{"build": minBuild})
	default:
		return i18n.Lookup("t_wintweak_ui_req_unsupported_os", "当前系统不支持")
	}
}

// MaxBuildLabel 返回可读的最高 Windows 版本限制文案（供仅限旧系统项展示）
func MaxBuildLabel(maxBuild int) string {
	if maxBuild > 0 && maxBuild < 22000 {
		return i18n.Lookup("t_wintweak_ui_req_win10_only", "仅限 Windows 10")
	}
	return i18n.Lookup("t_wintweak_ui_req_unsupported_os", "当前系统不支持")
}

// TweakKind 区分二元开关与多档选项
type TweakKind string

const (
	KindToggle TweakKind = "toggle"
	KindChoice TweakKind = "choice"
)

// RegValueKind 定义声明式注册表操作类型
type RegValueKind string

const (
	RegDWORD       RegValueKind = "dword"
	RegSZ          RegValueKind = "sz"
	RegExpandSZ    RegValueKind = "expand_sz"
	RegBinary      RegValueKind = "binary"
	RegRaw         RegValueKind = "raw"
	RegDeleteValue RegValueKind = "delete_value"
	RegDeleteKey   RegValueKind = "delete_key"
	RegCreateKey   RegValueKind = "create_key"
)

// RegOp 描述单条原子注册表操作，供原生读写、UAC 提权脚本与回退快照复用
type RegOp struct {
	Root        string       `json:"root"` // HKCU | HKLM
	Path        string       `json:"path"`
	Name        string       `json:"name"` // "" 表示键默认值
	Kind        RegValueKind `json:"kind"`
	DWORDValue  uint32       `json:"dwordValue,omitempty"`
	StringValue string       `json:"stringValue,omitempty"`
	BinaryValue []byte       `json:"binaryValue,omitempty"`
	RawType     uint32       `json:"rawType,omitempty"`
}

// RegTarget 指定单条注册表读取目标
type RegTarget struct {
	Root string `json:"root"`
	Path string `json:"path"`
	Name string `json:"name"`
}

// RegSnapshotValue 记录某个注册表键/值在修改前的精确状态，用于 100% 可逆回退
type RegSnapshotValue struct {
	Root        string       `json:"root"`
	Path        string       `json:"path"`
	Name        string       `json:"name"`
	KeyExisted  bool         `json:"keyExisted"`
	ValExisted  bool         `json:"valExisted"`
	Kind        RegValueKind `json:"kind,omitempty"`
	DWORDValue  uint32       `json:"dwordValue,omitempty"`
	StringValue string       `json:"stringValue,omitempty"`
	BinaryValue []byte       `json:"binaryValue,omitempty"`
	RawType     uint32       `json:"rawType,omitempty"`
}

type RegTreeKey struct {
	Path   string             `json:"path"`
	Values []RegSnapshotValue `json:"values,omitempty"`
}

type RegTreeSnapshot struct {
	Root    string       `json:"root"`
	Path    string       `json:"path"`
	Existed bool         `json:"existed"`
	Keys    []RegTreeKey `json:"keys,omitempty"`
}

// TweakOption 描述一个可选状态（开关的启用/关闭或多档枚举项）
type TweakOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Hint  string `json:"hint,omitempty"`
}

// RegMatchOverride 描述在主规则前按序判定的辅助注册表键/值覆盖项（用于多键组合策略精准读回）
type RegMatchOverride struct {
	Target      RegTarget         `json:"target"`
	Kind        RegValueKind      `json:"kind,omitempty"`
	ValueMap    map[string]string `json:"valueMap,omitempty"`
	MissingVal  string            `json:"missingVal,omitempty"`
	RequireVal  string            `json:"requireVal,omitempty"`
	MismatchVal string            `json:"mismatchVal,omitempty"`
}

// RegMatchRule 描述根据某个注册表键/值反推当前状态值的规则
type RegMatchRule struct {
	Target      RegTarget          `json:"target"`
	Overrides   []RegMatchOverride `json:"overrides,omitempty"`   // 优先于 Target 判定的辅助键规则
	CheckKey    bool               `json:"checkKey,omitempty"`    // true 表示以键是否存在判断状态
	ExistsValue string             `json:"existsValue,omitempty"` // 键存在时映射的值
	AbsentValue string             `json:"absentValue,omitempty"` // 键不存在时映射的值
	Kind        RegValueKind       `json:"kind,omitempty"`
	ValueMap    map[string]string  `json:"valueMap,omitempty"`   // 原始值字符串 -> 选项值
	MissingVal  string             `json:"missingVal,omitempty"` // 键或值不存在时的默认映射
}

// TweakSpec 声明式定义一项 Windows 10/11 调优能力（借鉴 WinUtil + Sophia Script 透明可控设计）
type TweakSpec struct {
	ID               string             `json:"id"`
	Category         Category           `json:"category"`
	Title            string             `json:"title"`
	Subtitle         string             `json:"subtitle"`
	Description      string             `json:"description"`
	Warning          string             `json:"warning,omitempty"`
	SourceRef        string             `json:"sourceRef,omitempty"`
	Kind             TweakKind          `json:"kind"`
	Risk             RiskLevel          `json:"risk"`
	Scope            ApplyScope         `json:"scope"`
	Effect           EffectTiming       `json:"effect"`
	Recommended      bool               `json:"recommended"`
	MinBuild         int                `json:"minBuild,omitempty"`   // 0 表示 Win10/11 通用；22000=Win11+；22621=Win11 22H2+；26100=Win11 24H2+；26200=Win11 25H2+
	MaxBuild         int                `json:"maxBuild,omitempty"`   // 0 表示无上限；21999=仅限 Win10
	RequiresS0       bool               `json:"requiresS0,omitempty"` // true 表示需要设备固件支持 S0 现代待机
	DefaultValue     string             `json:"defaultValue"`
	RecommendedValue string             `json:"recommendedValue"`
	Options          []TweakOption      `json:"options"`
	Detect           *RegMatchRule      `json:"detect,omitempty"`
	ApplyOps         map[string][]RegOp `json:"applyOps,omitempty"`
	SpecialID        string             `json:"specialId,omitempty"`
	InspectSummary   string             `json:"inspectSummary"`
}

// OptionLabel 查找指定值对应的当前语言展示文案
func (s TweakSpec) OptionLabel(val string) string {
	for _, opt := range s.Options {
		if opt.Value == val {
			if s.ID != "" {
				return i18n.Lookup("t_wintweak_tweak_"+s.ID+"_opt_"+opt.Value, opt.Label)
			}
			return opt.Label
		}
	}
	if val == "" {
		return i18n.Lookup("t_wintweak_option_unknown", "未知")
	}
	return val
}

// NextToggleValue 在二元开关的默认与优化状态间切换
func (s TweakSpec) NextToggleValue(current string) string {
	if len(s.Options) != 2 {
		if current == s.RecommendedValue {
			return s.DefaultValue
		}
		return s.RecommendedValue
	}
	if current == s.Options[0].Value {
		return s.Options[1].Value
	}
	return s.Options[0].Value
}

// TweakState 表示某项调优在当前系统上的真实探测结果
type TweakState struct {
	SpecID       string `json:"specId"`
	CurrentValue string `json:"currentValue"`
	CurrentLabel string `json:"currentLabel"`
	Supported    bool   `json:"supported"`
	Modified     bool   `json:"modified"` // 与 Windows 原厂默认不同
	ReadError    string `json:"readError,omitempty"`
}

// PresetItem 表示场景预设中的一条有序目标值
type PresetItem struct {
	SpecID string `json:"specId"`
	Value  string `json:"value"`
}

// PresetSpec 定义一键场景优化方案
type PresetSpec struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Subtitle    string       `json:"subtitle"`
	Description string       `json:"description"`
	Risk        RiskLevel    `json:"risk"`
	Badge       string       `json:"badge"`
	Items       []PresetItem `json:"items"`
}

// PlannedChange 描述应用前的单条预览差异
type PlannedChange struct {
	Spec        TweakSpec `json:"spec"`
	BeforeValue string    `json:"beforeValue"`
	BeforeLabel string    `json:"beforeLabel"`
	AfterValue  string    `json:"afterValue"`
	AfterLabel  string    `json:"afterLabel"`
	NoOp        bool      `json:"noOp"`
}

// SystemOverview 汇总当前 Windows 系统版本、权限、UCPD/Defender 态势与基本硬件信息
type SystemOverview struct {
	OSName                string    `json:"osName"`
	DisplayVersion        string    `json:"displayVersion"`
	BuildNumber           int       `json:"buildNumber"`
	FullBuild             string    `json:"fullBuild"`
	Arch                  string    `json:"arch"`
	IsWin11               bool      `json:"isWin11"`
	IsAdmin               bool      `json:"isAdmin"`
	CPU                   string    `json:"cpu"`
	MemoryTotalGB         float64   `json:"memoryTotalGb"`
	GPU                   string    `json:"gpu"`
	DiskSummary           string    `json:"diskSummary"`
	UCPDServiceDisabled   bool      `json:"ucpdServiceDisabled"`
	UCPDTaskDisabled      bool      `json:"ucpdTaskDisabled"`
	UCPDStatusLabel       string    `json:"ucpdStatusLabel"`
	DefenderPresent       bool      `json:"defenderPresent"`
	DefenderRunning       bool      `json:"defenderRunning"`
	DefenderRealtime      bool      `json:"defenderRealtime"`
	DefenderTamper        bool      `json:"defenderTamper"`
	DefenderStatusLabel   string    `json:"defenderStatusLabel"`
	WinGetAvailable       bool      `json:"wingetAvailable"`
	WinGetVersion         string    `json:"wingetVersion"`
	PowerShellPath        string    `json:"powerShellPath"`
	SupportsModernStandby bool      `json:"supportsModernStandby"`
	ScannedAt             time.Time `json:"scannedAt"`
	ElapsedMs             int64     `json:"elapsedMs"`
}

// AppXApp 描述 Windows 内置预装 UWP/MSIX 应用项
type AppXApp struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Category        string `json:"category"` // bloat | media | utility | system
	PackagePattern  string `json:"packagePattern"`
	WingetID        string `json:"wingetId,omitempty"`
	Description     string `json:"description"`
	SafeToRemove    bool   `json:"safeToRemove"`
	Protected       bool   `json:"protected"` // 如 Microsoft Store 默认锁定防误卸
	Installed       bool   `json:"installed"`
	PackageFullName string `json:"packageFullName,omitempty"`
	Version         string `json:"version,omitempty"`
}

// CuratedSoftware 描述基于官方 WinGet 的纯净常用装机与开发软件
type CuratedSoftware struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Category          string   `json:"category"` // runtime | dev | utility | media | comm
	WingetID          string   `json:"wingetId"`
	Homepage          string   `json:"homepage"`
	Description       string   `json:"description"`
	RegHints          []string `json:"regHints,omitempty"`
	RegPublisherHints []string `json:"regPublisherHints,omitempty"`
	Installed         bool     `json:"installed"`
	Version           string   `json:"version,omitempty"`
}

// QuickTool 描述一键直达的经典 Windows 系统面板或维护入口
type QuickTool struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    string   `json:"category"` // system | network | maintenance | security
	Description string   `json:"description"`
	Command     string   `json:"command"`
	Args        []string `json:"args,omitempty"`
	NeedsAdmin  bool     `json:"needsAdmin"`
}

// CleanupAction 描述 Dism++ 风格的安全空间回收、组件瘦身与系统健康修复命令（全部在内置终端透明执行）
type CleanupAction struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Subtitle    string    `json:"subtitle"`
	Description string    `json:"description"`
	Warning     string    `json:"warning,omitempty"`
	Command     string    `json:"command"`
	Risk        RiskLevel `json:"risk"`
	NeedsAdmin  bool      `json:"needsAdmin"`
}

// ScanReport 聚合整个「Win11 轻松设置」模块的当前状态快照
type ScanReport struct {
	System    SystemOverview        `json:"system"`
	States    map[string]TweakState `json:"states"`
	AppX      []AppXApp             `json:"appx"`
	Software  []CuratedSoftware     `json:"software"`
	ScannedAt time.Time             `json:"scannedAt"`
	ElapsedMs int64                 `json:"elapsedMs"`
	ScanError string                `json:"scanError,omitempty"`
}

// SnapshotPayload 保存单次调优变更前可用于 100% 精确回退的完整状态数据
type SnapshotPayload struct {
	SchemaVersion int                `json:"schemaVersion"`
	CreatedAt     time.Time          `json:"createdAt"`
	ActionTitle   string             `json:"actionTitle"`
	SystemBuild   string             `json:"systemBuild"`
	Changes       []SnapshotChange   `json:"changes"`
	RegSnapshots  []RegSnapshotValue `json:"regSnapshots,omitempty"`
	RegTrees      []RegTreeSnapshot  `json:"regTrees,omitempty"`
	SpecialBefore map[string]string  `json:"specialBefore,omitempty"`
}

// SnapshotChange 记录快照中某项调优的前后对比信息
type SnapshotChange struct {
	SpecID      string       `json:"specId"`
	Title       string       `json:"title"`
	BeforeValue string       `json:"beforeValue"`
	BeforeLabel string       `json:"beforeLabel"`
	AfterValue  string       `json:"afterValue"`
	AfterLabel  string       `json:"afterLabel"`
	Scope       ApplyScope   `json:"scope"`
	Effect      EffectTiming `json:"effect"`
}

// ApplyResult 返回单次或批量应用调优后的执行结果与回退凭据
type ApplyResult struct {
	ActionTitle     string           `json:"actionTitle"`
	AppliedCount    int              `json:"appliedCount"`
	SkippedCount    int              `json:"skippedCount"`
	UsedElevation   bool             `json:"usedElevation"`
	NeedsExplorer   bool             `json:"needsExplorer"`
	NeedsSignOut    bool             `json:"needsSignOut"`
	NeedsReboot     bool             `json:"needsReboot"`
	SnapshotPath    string           `json:"snapshotPath,omitempty"`
	BaselineCreated bool             `json:"baselineCreated"`
	ChangeRecordID  string           `json:"changeRecordId,omitempty"`
	DiffPreview     string           `json:"diffPreview"`
	AppliedChanges  []SnapshotChange `json:"appliedChanges"`
}

// FormatSystemReport 生成适合一键复制分享的本机系统与调优概览文本（按当前语言输出）
func FormatSystemReport(rep ScanReport) string {
	s := rep.System
	var b strings.Builder
	b.WriteString(i18n.Lookup("t_wintweak_report_header", "=== AgentDeck · Windows 11 系统与调优体检报告 ===") + "\n")
	if s.OSName != "" {
		b.WriteString(i18n.Lookupf("t_wintweak_report_os", "操作系统: {os} {ver} (Build {build} · {arch})", i18n.Args{
			"os":    s.OSName,
			"ver":   s.DisplayVersion,
			"build": s.FullBuild,
			"arch":  s.Arch,
		}) + "\n")
	}
	adminTxt := i18n.Lookup("t_wintweak_report_admin_standard", "标准用户（按需触发 UAC 提权）")
	if s.IsAdmin {
		adminTxt = i18n.Lookup("t_wintweak_report_admin_elevated", "管理员权限运行中")
	}
	b.WriteString(i18n.Lookupf("t_wintweak_report_privilege", "当前权限: {level}", i18n.Args{"level": adminTxt}) + "\n")
	if s.CPU != "" {
		b.WriteString(i18n.Lookupf("t_wintweak_report_cpu", "处理器: {cpu}", i18n.Args{"cpu": s.CPU}) + "\n")
	}
	if s.MemoryTotalGB > 0 {
		b.WriteString(i18n.Lookupf("t_wintweak_report_memory", "物理内存: {gb} GB", i18n.Args{"gb": fmt.Sprintf("%.1f", s.MemoryTotalGB)}) + "\n")
	}
	if s.GPU != "" {
		b.WriteString(i18n.Lookupf("t_wintweak_report_gpu", "显卡: {gpu}", i18n.Args{"gpu": s.GPU}) + "\n")
	}
	if s.DiskSummary != "" {
		b.WriteString(i18n.Lookupf("t_wintweak_report_disk", "磁盘: {disk}", i18n.Args{"disk": s.DiskSummary}) + "\n")
	}
	b.WriteString(i18n.Lookupf("t_wintweak_report_ucpd", "UCPD 驱动保护: {status}", i18n.Args{"status": s.UCPDStatusLabel}) + "\n")
	b.WriteString(i18n.Lookupf("t_wintweak_report_defender", "Windows Defender: {status}", i18n.Args{"status": s.DefenderStatusLabel}) + "\n")
	if s.WinGetAvailable {
		b.WriteString(i18n.Lookupf("t_wintweak_report_winget_ready", "WinGet: 已就绪 ({version})", i18n.Args{"version": s.WinGetVersion}) + "\n")
	} else {
		b.WriteString(i18n.Lookup("t_wintweak_report_winget_missing", "WinGet: 未检测到") + "\n")
	}

	modified := 0
	for _, st := range rep.States {
		if st.Modified {
			modified++
		}
	}
	b.WriteString("\n" + i18n.Lookupf("t_wintweak_report_tweaks_summary", "已调优项: {modified} / {total}", i18n.Args{
		"modified": modified,
		"total":    len(rep.States),
	}) + "\n")
	for _, spec := range Catalog() {
		st, ok := rep.States[spec.ID]
		if !ok || !st.Modified {
			continue
		}
		curLabel := st.CurrentLabel
		if st.CurrentValue != "" {
			curLabel = spec.OptionLabel(st.CurrentValue)
		}
		b.WriteString(i18n.Lookupf("t_wintweak_report_tweak_item", "  - [{category}] {title}: {current} (原厂默认: {default})", i18n.Args{
			"category": CategoryLabel(spec.Category),
			"title":    spec.Title,
			"current":  curLabel,
			"default":  spec.OptionLabel(spec.DefaultValue),
		}) + "\n")
	}
	return b.String()
}
