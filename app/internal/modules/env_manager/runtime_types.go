package envmgr

import "time"

// EnvVarScope 表示环境变量作用域（Windows 用户级 HKCU 或系统级 HKLM，WSL 均为 user）
type EnvVarScope string

const (
	ScopeUser    EnvVarScope = "user"
	ScopeMachine EnvVarScope = "machine"
)

// RuntimeVersion 表示某开发语言/SDK 在本机已安装的一个具体版本实例
type RuntimeVersion struct {
	ID           string            `json:"id"`
	RuntimeID    string            `json:"runtimeId"`
	Version      string            `json:"version"`
	Label        string            `json:"label"`
	Arch         string            `json:"arch,omitempty"`
	Source       string            `json:"source"` // nvm | fnm | volta | rustup | uv | pyenv | conda | system | xampp | dotnet | swift | scoop | winget | managed | custom
	RootDir      string            `json:"rootDir"`
	BinDir       string            `json:"binDir"`
	Executable   string            `json:"executable"`
	Active       bool              `json:"active"`
	InPath       bool              `json:"inPath"`
	CanSwitch    bool              `json:"canSwitch"`
	CanUninstall bool              `json:"canUninstall"`
	NeedsAdmin   bool              `json:"needsAdmin,omitempty"`
	SwitchHint   string            `json:"switchHint,omitempty"`
	EnvVars      map[string]string `json:"envVars,omitempty"`
	DetectedAt   time.Time         `json:"detectedAt,omitempty"`
}

// RemoteVersion 表示官方源或版本管理器支持下载安装的远程版本
type RemoteVersion struct {
	RuntimeID     string `json:"runtimeId"`
	Version       string `json:"version"`
	Label         string `json:"label"`
	Channel       string `json:"channel"` // lts | stable | current | nightly
	ReleaseDate   string `json:"releaseDate,omitempty"`
	DownloadURL   string `json:"downloadUrl,omitempty"`
	InstallMethod string `json:"installMethod"` // direct_zip | nvm | rustup | uv | winget | terminal
	InstallCmd    string `json:"installCmd,omitempty"`
	Installed     bool   `json:"installed"`
	Notes         string `json:"notes,omitempty"`
}

// RuntimeGroup 聚合同一开发语言或工具链的全部已安装版本、激活状态与管理能力
type RuntimeGroup struct {
	ID                string           `json:"id"`
	Name              string           `json:"name"`
	Category          string           `json:"category"` // language | toolchain | platform
	Manager           string           `json:"manager,omitempty"`
	ManagerPath       string           `json:"managerPath,omitempty"`
	ActiveVersion     string           `json:"activeVersion,omitempty"`
	ActivePath        string           `json:"activePath,omitempty"`
	HomeEnvKey        string           `json:"homeEnvKey,omitempty"`
	HomeEnvValue      string           `json:"homeEnvValue,omitempty"`
	Versions          []RuntimeVersion `json:"versions"`
	SupportsRemote    bool             `json:"supportsRemote"`
	CanDirectDownload bool             `json:"canDirectDownload"`
	VerifyCmd         string           `json:"verifyCmd,omitempty"`
	DocsURL           string           `json:"docsUrl,omitempty"`
}

// EnvVarEntry 表示一条持久化的环境变量记录（保留原始未展开形态与展开结果）
type EnvVarEntry struct {
	Name             string      `json:"name"`
	Value            string      `json:"value"`
	Expanded         string      `json:"expanded"`
	Scope            EnvVarScope `json:"scope"`
	RegType          string      `json:"regType"` // REG_SZ | REG_EXPAND_SZ
	IsPathLike       bool        `json:"isPathLike"`
	PathExists       bool        `json:"pathExists"`
	OverriddenByUser bool        `json:"overriddenByUser,omitempty"`
	IsSecret         bool        `json:"isSecret,omitempty"`
}

// PathItem 表示 Windows 用户或系统 PATH 中的单条目录项及其健康诊断状态
type PathItem struct {
	Index       int         `json:"index"`
	Scope       EnvVarScope `json:"scope"`
	Raw         string      `json:"raw"`
	Expanded    string      `json:"expanded"`
	Exists      bool        `json:"exists"`
	Duplicate   bool        `json:"duplicate"`
	DupOfScope  EnvVarScope `json:"dupOfScope,omitempty"`
	RuntimeHint string      `json:"runtimeHint,omitempty"`
}

// CommandShadow 诊断某个命令在当前合并 PATH 中的多版本命中与遮蔽关系
type CommandShadow struct {
	Command       string   `json:"command"`
	ActivePath    string   `json:"activePath"`
	ActiveVersion string   `json:"activeVersion,omitempty"`
	Candidates    []string `json:"candidates"`
	HasConflict   bool     `json:"hasConflict"`
}

// EcoMirrorStatus 描述某个开发生态（npm / Go / pip / uv / Rust）当前镜像配置与快捷预设
type EcoMirrorStatus struct {
	EcoID        string              `json:"ecoId"` // npm | go | pip | uv | cargo
	Name         string              `json:"name"`
	CurrentURL   string              `json:"currentUrl,omitempty"`
	ConfigTarget string              `json:"configTarget"`
	Available    bool                `json:"available"`
	Presets      []NpmRegistryPreset `json:"presets"`
}

// WinEnvState 汇总 Windows 用户与系统级环境变量、PATH 条目、长度与快照信息
type WinEnvState struct {
	IsAdmin         bool          `json:"isAdmin"`
	Vars            []EnvVarEntry `json:"vars"`
	PathItems       []PathItem    `json:"pathItems"`
	UserPathRaw     string        `json:"userPathRaw,omitempty"`
	MachinePathRaw  string        `json:"machinePathRaw,omitempty"`
	UserPathLen     int           `json:"userPathLen"`
	MachinePathLen  int           `json:"machinePathLen"`
	InvalidPathCnt  int           `json:"invalidPathCnt"`
	DupPathCnt      int           `json:"dupPathCnt"`
	PowerShellSync  string        `json:"powershellSync,omitempty"`
	CMDSyncHint     string        `json:"cmdSyncHint,omitempty"`
}

// EnvMutationResult 描述一次环境变量/PATH/版本切换修改的快照与变更结果
type EnvMutationResult struct {
	Summary      string `json:"summary"`
	TargetPath   string `json:"targetPath"`
	BackupPath   string `json:"backupPath,omitempty"`
	Changed      bool   `json:"changed"`
	UsedElevated bool   `json:"usedElevated,omitempty"`
	Refreshed    bool   `json:"refreshed,omitempty"`
	Detail       string `json:"detail,omitempty"`
}

// EnvSnapshotSummary 描述一份已保存的环境变量/PATH 回滚快照
type EnvSnapshotSummary struct {
	Path      string    `json:"path"`
	FileName  string    `json:"fileName"`
	Timestamp time.Time `json:"timestamp"`
	Summary   string    `json:"summary"`
	Scope     string    `json:"scope"`
}

// DownloadProgress 描述内置下载器安装运行时版本的实时进度（含命令/来源、实时网速与剩余时间）
type DownloadProgress struct {
	RuntimeID  string  `json:"runtimeId"`
	Version    string  `json:"version"`
	SourceURL  string  `json:"sourceUrl,omitempty"`
	Stage      string  `json:"stage"` // downloading | extracting | registering | done
	Downloaded int64   `json:"downloaded"`
	Total      int64   `json:"total"`
	SpeedBps   float64 `json:"speedBps"`
	Percent    float64 `json:"percent"`
	ETASeconds int     `json:"etaSeconds,omitempty"`
}

// RemoteFetchProgress 描述在线拉取远程版本列表时的实时执行命令、已接收字节、网速与耗时
type RemoteFetchProgress struct {
	RuntimeID  string  `json:"runtimeId"`
	Active     bool    `json:"active"`
	Command    string  `json:"command,omitempty"`
	SourceURL  string  `json:"sourceUrl,omitempty"`
	BytesRead  int64   `json:"bytesRead"`
	TotalBytes int64   `json:"totalBytes,omitempty"`
	SpeedBps   float64 `json:"speedBps"`
	ElapsedMs  int64   `json:"elapsedMs"`
	ResultCnt  int     `json:"resultCnt,omitempty"`
	ErrText    string  `json:"errText,omitempty"`
}

// FormatSpeed 将字节/秒格式化为易读速率（弱网下精准显示 KB/s，避免显示 0.0 MB/s）
func FormatSpeed(bps float64) string {
	if bps <= 0 {
		return "0 B/s"
	}
	const (
		kb = 1024.0
		mb = 1024.0 * 1024.0
		gb = 1024.0 * 1024.0 * 1024.0
	)
	switch {
	case bps >= gb:
		return formatFloat1(bps/gb) + " GB/s"
	case bps >= mb:
		return formatFloat1(bps/mb) + " MB/s"
	case bps >= kb:
		return formatFloat1(bps/kb) + " KB/s"
	default:
		return formatInt64(int64(bps)) + " B/s"
	}
}

// FormatETA 将剩余秒数格式化为 mm:ss 或 hh:mm:ss
func FormatETA(sec int) string {
	if sec <= 0 {
		return ""
	}
	if sec < 60 {
		return formatInt64(int64(sec)) + "s"
	}
	m := sec / 60
	s := sec % 60
	if m < 60 {
		return formatTwoDigit(m) + ":" + formatTwoDigit(s)
	}
	h := m / 60
	m = m % 60
	return formatInt64(int64(h)) + ":" + formatTwoDigit(m) + ":" + formatTwoDigit(s)
}

func formatFloat1(v float64) string {
	n := int64(v*10 + 0.5)
	return formatInt64(n/10) + "." + formatInt64(n%10)
}

func formatTwoDigit(v int) string {
	if v < 10 {
		return "0" + formatInt64(int64(v))
	}
	return formatInt64(int64(v))
}

func formatInt64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// ScanOptions 控制环境扫描的扩展选项（如自定义扫描目录）
type ScanOptions struct {
	ExtraScanDirs []string
}
