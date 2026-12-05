package envmgr

import (
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/agents"
)

// ToolStatus 表示单个开发工具/运行时的探测健康状态
type ToolStatus string

const (
	ToolStatusOK      ToolStatus = "ok"
	ToolStatusWarn    ToolStatus = "warn"
	ToolStatusMissing ToolStatus = "missing"
	ToolStatusUnknown ToolStatus = "unknown"
)

// ToolInfo 描述某个目标环境中的运行时、包管理器、基础工具或 Agent CLI 探测结果
type ToolInfo struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Category       string     `json:"category"` // runtime | pkgmgr | dev | agent_cli
	AgentID        string     `json:"agentId,omitempty"`
	Command        string     `json:"command"`
	Installed      bool       `json:"installed"`
	InPath         bool       `json:"inPath"`
	Status         ToolStatus `json:"status"`
	Version        string     `json:"version,omitempty"`
	RawVersion     string     `json:"rawVersion,omitempty"`
	Path           string     `json:"path,omitempty"`
	Detail         string     `json:"detail,omitempty"`
	InstallCmdWin  string     `json:"installCmdWin,omitempty"`
	InstallCmdUnix string     `json:"installCmdUnix,omitempty"`
	DownloadURL    string     `json:"downloadUrl,omitempty"`
}

// ProxyConfig 汇总目标环境的代理环境变量与 Windows 系统代理设置
type ProxyConfig struct {
	EnvHTTPProxy     string `json:"envHttpProxy,omitempty"`
	EnvHTTPSProxy    string `json:"envHttpsProxy,omitempty"`
	EnvAllProxy      string `json:"envAllProxy,omitempty"`
	EnvNoProxy       string `json:"envNoProxy,omitempty"`
	SysProxyEnabled  bool   `json:"sysProxyEnabled"`
	SysProxyServer   string `json:"sysProxyServer,omitempty"`
	SysProxyOverride string `json:"sysProxyOverride,omitempty"`
	SysAutoConfigURL string `json:"sysAutoConfigUrl,omitempty"`
	EffectiveProxy   string `json:"effectiveProxy,omitempty"`
	Source           string `json:"source"` // env | windows_system | none
	Warning          string `json:"warning,omitempty"`
}

// PathDiagnostic 检查某个重要工具目录在磁盘与 PATH 中的状态
type PathDiagnostic struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Dir          string `json:"dir"`
	ExistsOnDisk bool   `json:"existsOnDisk"`
	InPath       bool   `json:"inPath"`
	CanAutoFix   bool   `json:"canAutoFix"`
	Hint         string `json:"hint,omitempty"`
}

// LocalizedLabel 返回 PATH 诊断项的本地化标签
func (p PathDiagnostic) LocalizedLabel() string {
	if p.ID == "" {
		return p.Label
	}
	return i18n.Lookup("t_envmgr_path_"+p.ID+"_label", p.Label)
}

// LocalizedHint 返回 PATH 诊断项的本地化提示
func (p PathDiagnostic) LocalizedHint() string {
	if p.ID == "" {
		return p.Hint
	}
	return i18n.Lookup("t_envmgr_path_"+p.ID+"_hint", p.Hint)
}

// EnvReport 表示某运行环境（Windows 本机或特定 WSL 发行版）的完整体检扫描报告
type EnvReport struct {
	Env             envscan.Environment `json:"env"`
	ScannedAt       time.Time           `json:"scannedAt"`
	ElapsedMs       int64               `json:"elapsedMs"`
	OSArch          string              `json:"osArch"`
	Shell           string              `json:"shell,omitempty"`
	Tools           []ToolInfo          `json:"tools"`
	AgentCLIs       []ToolInfo          `json:"agentClis"`
	RuntimeGroups   []RuntimeGroup      `json:"runtimeGroups,omitempty"`
	WinEnv          WinEnvState         `json:"winEnv,omitempty"`
	Shadows         []CommandShadow     `json:"shadows,omitempty"`
	Mirrors         []EcoMirrorStatus   `json:"mirrors,omitempty"`
	Proxy           ProxyConfig         `json:"proxy"`
	NpmRegistry     string              `json:"npmRegistry,omitempty"`
	NpmGlobalPrefix string              `json:"npmGlobalPrefix,omitempty"`
	PathDiags       []PathDiagnostic    `json:"pathDiags"`
	PathEntries     []string            `json:"pathEntries"`
	ScanError       string              `json:"scanError,omitempty"`
}

// RequirementCheck 描述针对单个 Agent 前置依赖的检查结论与修复指引
type RequirementCheck struct {
	Req             registry.ToolRequirement `json:"req"`
	Satisfied       bool                     `json:"satisfied"`
	Severity        string                   `json:"severity"` // ok | warn | missing
	DetectedVersion string                   `json:"detectedVersion,omitempty"`
	DetectedPath    string                   `json:"detectedPath,omitempty"`
	Message         string                   `json:"message"`
	FixCommand      string                   `json:"fixCommand,omitempty"`
	FixURL          string                   `json:"fixUrl,omitempty"`
}

// MethodPreflight 描述某种安装方式在当前目标环境下的就绪度检查明细
type MethodPreflight struct {
	Method       registry.InstallMethod `json:"method"`
	Ready        bool                   `json:"ready"`
	MissingCount int                    `json:"missingCount"`
	WarnCount    int                    `json:"warnCount"`
	Checks       []RequirementCheck     `json:"checks"`
}

// AgentPreflight 汇总某款 Agent 在指定环境下的安装与依赖体检结果
type AgentPreflight struct {
	Spec           registry.AgentSpec  `json:"spec"`
	Env            envscan.Environment `json:"env"`
	CLIInstalled   bool                `json:"cliInstalled"`
	CLIInPath      bool                `json:"cliInPath"`
	CLIVersion     string              `json:"cliVersion,omitempty"`
	CLIPath        string              `json:"cliPath,omitempty"`
	ConfigDetected bool                `json:"configDetected"`
	Methods        []MethodPreflight   `json:"methods"`
	RecommendedIdx int                 `json:"recommendedIdx"`
}

// NpmRegistryPreset 定义常用 npm 镜像源快捷预设
type NpmRegistryPreset struct {
	ID    string
	Label string
	URL   string
	Hint  string
}

// ProxyScriptSet 汇总针对不同终端的一键代理注入与取消命令
type ProxyScriptSet struct {
	ProxyURL        string
	PowerShellSet   string
	PowerShellUnset string
	CMDSet          string
	CMDUnset        string
	BashSet         string
	BashUnset       string
}

// PathUpdateResult 描述一次安全的 Windows 用户 PATH 追加操作及其快照信息
type PathUpdateResult struct {
	Dir        string `json:"dir"`
	BackupPath string `json:"backupPath"`
	BeforePath string `json:"beforePath"`
	AfterPath  string `json:"afterPath"`
	Changed    bool   `json:"changed"`
}

// LocalizedLabel 返回镜像源预设的本地化展示名
func (p NpmRegistryPreset) LocalizedLabel() string {
	if p.ID == "" {
		return p.Label
	}
	return i18n.Lookup("t_envmgr_npm_reg_"+p.ID+"_label", p.Label)
}

// LocalizedHint 返回镜像源预设的本地化说明
func (p NpmRegistryPreset) LocalizedHint() string {
	if p.ID == "" {
		return p.Hint
	}
	return i18n.Lookup("t_envmgr_npm_reg_"+p.ID+"_hint", p.Hint)
}

// BuiltinNpmRegistries 提供官方与国内高速 npm 镜像源预设
var BuiltinNpmRegistries = []NpmRegistryPreset{
	{ID: "official", Label: "npm 官方源", URL: "https://registry.npmjs.org/", Hint: "适合海外或已开代理环境，包更新最及时"},
	{ID: "npmmirror", Label: "阿里 npmmirror", URL: "https://registry.npmmirror.com/", Hint: "国内高速镜像，直连安装 Node CLI 速度更快"},
	{ID: "tencent", Label: "腾讯云镜像", URL: "https://mirrors.cloud.tencent.com/npm/", Hint: "国内备用镜像源"},
}

// OrderedNpmRegistries 按当前语言区域偏好返回本地化后的 npm 镜像源预设列表
// 中文系保持原序，非中文系确保 official 置顶
func OrderedNpmRegistries() []NpmRegistryPreset {
	out := make([]NpmRegistryPreset, 0, len(BuiltinNpmRegistries))
	if i18n.PreferChineseRegion(i18n.Active()) {
		for _, p := range BuiltinNpmRegistries {
			cp := p
			cp.Label = p.LocalizedLabel()
			cp.Hint = p.LocalizedHint()
			out = append(out, cp)
		}
		return out
	}
	for _, p := range BuiltinNpmRegistries {
		if p.ID == "official" {
			cp := p
			cp.Label = p.LocalizedLabel()
			cp.Hint = p.LocalizedHint()
			out = append(out, cp)
		}
	}
	for _, p := range BuiltinNpmRegistries {
		if p.ID != "official" {
			cp := p
			cp.Label = p.LocalizedLabel()
			cp.Hint = p.LocalizedHint()
			out = append(out, cp)
		}
	}
	return out
}
