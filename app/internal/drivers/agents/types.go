package registry

import (
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

// InstallKind 描述本机/目标环境中检出的 Agent 真实安装形态
type InstallKind string

const (
	InstallKindUnknown   InstallKind = ""
	InstallKindCLI       InstallKind = "cli"
	InstallKindDesktop   InstallKind = "desktop"
	InstallKindIDE       InstallKind = "ide"
	InstallKindHybrid    InstallKind = "hybrid"
	InstallKindExtension InstallKind = "extension"
)

// Tier 定义 Agent 梯队级别
type Tier int

const (
	TierCore     Tier = 1
	TierExtended Tier = 2
	TierCustom   Tier = 3
)

// ReloadKind 描述配置保存后的客户端生效方式
type ReloadKind string

const (
	ReloadHot        ReloadKind = "hot"
	ReloadCLIRestart ReloadKind = "cli_restart"
	ReloadAppRestart ReloadKind = "app_restart"
	ReloadManual     ReloadKind = "manual"
)

// ConfigFileSpec 描述单个官方配置文件的定位与权限属性
type ConfigFileSpec struct {
	Role                string         `json:"role"`
	Label               string         `json:"label"`
	RelPath             string         `json:"relPath"`
	BaseDir             string         `json:"baseDir"`
	AltRelPaths         []string       `json:"altRelPaths,omitempty"`
	Format              formats.Format `json:"format"`
	Editable            bool           `json:"editable"`
	ContainsSecrets     bool           `json:"containsSecrets"`
	Primary             bool           `json:"primary"`
	SharedWithSibling   bool           `json:"sharedWithSibling,omitempty"`
	PreserveOnUninstall bool           `json:"preserveOnUninstall,omitempty"`
}

// ToolRequirement 描述安装或运行某 Agent 所需的单个前置工具/运行时依赖
type ToolRequirement struct {
	ToolID     string `json:"toolId"`               // node | npm | pnpm | bun | git | git_bash | python | uv | pipx | winget | scoop | choco | curl | pwsh | wsl | cargo | go
	Label      string `json:"label"`                // 展示名，如 "Node.js (>= 20)"
	MinVersion string `json:"minVersion,omitempty"` // 最低版本约束，如 "20.0.0"
	Optional   bool   `json:"optional,omitempty"`   // true 表示推荐项而非硬性阻塞项
	Platforms  string `json:"platforms,omitempty"`  // ""=通用, "windows", "unix"
	Reason     string `json:"reason,omitempty"`     // 依赖用途说明
}

// InstallMethod 描述某 Agent 的一种官方安装途径与依赖要求
type InstallMethod struct {
	ID          string            `json:"id"`
	Label       string            `json:"label"`
	Platform    string            `json:"platform"` // "all" | "windows" | "unix"
	Command     string            `json:"command,omitempty"`
	UpgradeCmd  string            `json:"upgradeCmd,omitempty"`
	VerifyCmd   string            `json:"verifyCmd,omitempty"`
	DownloadURL string            `json:"downloadUrl,omitempty"`
	Recommended bool              `json:"recommended,omitempty"`
	Notes       string            `json:"notes,omitempty"`
	Requires    []ToolRequirement `json:"requires,omitempty"`
}

// InstallSpec 汇总某 Agent 的官方安装方式与摘要说明
type InstallSpec struct {
	Summary string          `json:"summary,omitempty"`
	Methods []InstallMethod `json:"methods,omitempty"`
}

// AgentSpec 描述单个 AI Agent 的静态规格与文件映射
type AgentSpec struct {
	ID                string           `json:"id"`
	Name              string           `json:"name"`
	Vendor            string           `json:"vendor"`
	Category          string           `json:"category"`
	Tier              Tier             `json:"tier"`
	Protocol          appcfg.Protocol  `json:"protocol"`
	ReloadKind        ReloadKind       `json:"reloadKind"`
	ReloadHint        string           `json:"reloadHint"`
	ProcessNames      []string         `json:"processNames,omitempty"`
	CLICommand        string           `json:"cliCommand,omitempty"`
	CLICommandAliases []string         `json:"cliCommandAliases,omitempty"`
	ResumeTemplate    string           `json:"resumeTemplate,omitempty"`
	Description       string           `json:"description,omitempty"`
	Homepage          string           `json:"homepage,omitempty"`
	RepoURL           string           `json:"repoUrl,omitempty"`
	DocsURL           string           `json:"docsUrl,omitempty"`
	Install           *InstallSpec     `json:"install,omitempty"`
	ConfigFiles       []ConfigFileSpec `json:"configFiles"`
	RulesPath         string           `json:"rulesPath,omitempty"`
	SkillsRelPath     string           `json:"skillsRelPath,omitempty"`
	MCPTarget         bool             `json:"mcpTarget"`
}

// DiscoveredFile 描述特定环境下扫描到的具体配置文件状态
type DiscoveredFile struct {
	Spec      ConfigFileSpec `json:"spec"`
	AbsPath   string         `json:"absPath"`
	Exists    bool           `json:"exists"`
	Size      int64          `json:"size"`
	ModTime   time.Time      `json:"modTime"`
	Format    formats.Format `json:"format"`
	ReadError string         `json:"readError,omitempty"`
}

// VisualConfig 抽象可视化表单、模型档位映射与网关路由所需的通用配置字段
type VisualConfig struct {
	ReplaceProviderAuth     bool              `json:"-"`
	AutoCompactEdited       bool              `json:"-"`
	ContextWindowEdited     bool              `json:"-"`
	CodexCatalogURL         string            `json:"-"` // 经在线探测确认支持 Codex 原生目录（models[] schema）时的有效 model_catalog_url
	UseOnlineCatalog        bool              `json:"-"`
	CodexCatalogUnsupported bool              `json:"-"` // 经在线探测确认上游仅返回普通 OpenAI 列表（data[]），禁止写入 model_catalog_url
	BaseURL                 string            `json:"baseUrl"`
	APIKey                  string            `json:"apiKey"`
	Model                   string            `json:"model"`
	FastModel               string            `json:"fastModel,omitempty"`
	SonnetModel             string            `json:"sonnetModel,omitempty"`    // Claude Code: ANTHROPIC_DEFAULT_SONNET_MODEL
	OpusModel               string            `json:"opusModel,omitempty"`      // Claude Code: ANTHROPIC_DEFAULT_OPUS_MODEL
	HaikuModel              string            `json:"haikuModel,omitempty"`     // Claude Code: ANTHROPIC_DEFAULT_HAIKU_MODEL
	SubagentModel           string            `json:"subagentModel,omitempty"`  // Claude Code: CLAUDE_CODE_SUBAGENT_MODEL
	ReasoningModel          string            `json:"reasoningModel,omitempty"` // Claude Code: ANTHROPIC_REASONING_MODEL
	ModelContextWindow      string            `json:"modelContextWindow,omitempty"`
	AutoCompactThreshold    string            `json:"autoCompactThreshold,omitempty"`
	WireAPI                 string            `json:"wireApi,omitempty"`
	AuthMode                string            `json:"authMode,omitempty"`
	ExtraEnv                map[string]string `json:"extraEnv,omitempty"`
	GatewayActive           bool              `json:"gatewayActive"`
}

// AuthKind 归类 Agent 当前真实生效的认证与端点形态
type AuthKind string

const (
	AuthKindUnknown         AuthKind = ""
	AuthKindOfficialOAuth   AuthKind = "official_oauth"
	AuthKindOfficialAPIKey  AuthKind = "official_api_key"
	AuthKindOfficialToken   AuthKind = "official_auth_token"
	AuthKindOfficialEnvKey  AuthKind = "official_env_key"
	AuthKindOfficialHelper  AuthKind = "official_helper"
	AuthKindCloudBedrock    AuthKind = "cloud_bedrock"
	AuthKindCloudVertex     AuthKind = "cloud_vertex"
	AuthKindCloudFoundry    AuthKind = "cloud_foundry"
	AuthKindLocalProvider   AuthKind = "local_provider"
	AuthKindGateway         AuthKind = "gateway"
	AuthKindRelay           AuthKind = "relay"
	AuthKindOfficialDefault AuthKind = "official_default"
	AuthKindUnauthenticated AuthKind = "unauthenticated"
)

// EndpointAuthInfo 描述 Agent 当前真实生效的上游端点、传输协议与认证/登录方式（严格只读、绝不输出明文密钥）
type EndpointAuthInfo struct {
	EnvironmentUnknown bool     `json:"environmentUnknown,omitempty"`
	Kind               AuthKind `json:"kind"`
	IsOfficial         bool     `json:"isOfficial"`
	ProviderLabel      string   `json:"providerLabel,omitempty"`
	MethodCode         string   `json:"methodCode,omitempty"`
	MethodDetail       string   `json:"methodDetail,omitempty"`
	EffectiveEndpoint  string   `json:"effectiveEndpoint,omitempty"`
	CredentialSource   string   `json:"credentialSource,omitempty"`
	MaskedCredential   string   `json:"maskedCredential,omitempty"`
	AccountLabel       string   `json:"accountLabel,omitempty"`
	KeyPresent         bool     `json:"keyPresent,omitempty"`
	HasEnvOverride     bool     `json:"hasEnvOverride,omitempty"`
	ProtocolCode       string   `json:"protocolCode,omitempty"`     // 对齐 llysc canonical 协议码（如 claude_messages / openai_responses / grok_responses / gemini_generate / kiro / cursor / antigravity_ccpa）
	ProtocolLabel      string   `json:"protocolLabel,omitempty"`    // 界面展示短名（如 Claude Messages / OpenAI Responses / Grok Responses / Amazon Kiro）
	ProtocolWirePath   string   `json:"protocolWirePath,omitempty"` // 线格式路径或传输层（如 /v1/messages / /v1/responses / /v1/chat/completions / AWS EventStream）
}

// UpdateOption 描述单个官方更新通道及其精确命令或下载链接
type UpdateOption struct {
	Channel     string `json:"channel"`
	Label       string `json:"label"`
	Command     string `json:"command,omitempty"`
	DownloadURL string `json:"downloadUrl,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// AgentVersionInfo 描述单个已安装 Agent 的本机版本、官方最新版本与通道感知更新计划
type AgentVersionInfo struct {
	AgentKey         string                 `json:"agentKey"`
	InstalledVersion string                 `json:"installedVersion,omitempty"`
	RawInstalled     string                 `json:"rawInstalled,omitempty"`
	LatestVersion    string                 `json:"latestVersion,omitempty"`
	LatestSource     string                 `json:"latestSource,omitempty"`
	ReleaseURL       string                 `json:"releaseUrl,omitempty"`
	InstallChannel   string                 `json:"installChannel,omitempty"`
	HasUpdate        bool                   `json:"hasUpdate,omitempty"`
	Checking         bool                   `json:"checking,omitempty"`
	CheckedAt        time.Time              `json:"checkedAt,omitempty"`
	Error            string                 `json:"error,omitempty"`
	SecurityAdvisory *SecurityAdvisoryMatch `json:"securityAdvisory,omitempty"`
	Options          []UpdateOption         `json:"options,omitempty"`
}

// OAuthAccount 描述本机检出的 Agent OAuth 登录账号元信息（绝不在展示层暴露明文 Token）
type OAuthAccount struct {
	Provider        string    `json:"provider"`                  // 如 Anthropic / OpenAI ChatGPT / Google / Kiro (Google) / xAI / GitHub / Cursor
	Account         string    `json:"account"`                   // 主标识（邮箱、用户名或 Provider 标识）
	DisplayName     string    `json:"displayName,omitempty"`     // 昵称或组织名
	Plan            string    `json:"plan,omitempty"`            // 订阅档位，如 Max 20x / Pro / ChatGPT Plus / Team
	AuthMethod      string    `json:"authMethod,omitempty"`      // oauth / chatgpt / oidc / social / IdC / cli-sqlite
	ExpiresAt       time.Time `json:"expiresAt,omitempty"`       // Token 过期时间（UTC）
	Expired         bool      `json:"expired,omitempty"`         // 访问令牌是否已过期
	HasRefreshToken bool      `json:"hasRefreshToken,omitempty"` // 是否持有刷新令牌（访问令牌过期时客户端会自动续期）
	Active          bool      `json:"active"`                    // 当前是否处于激活登录态
	SourcePath      string    `json:"sourcePath,omitempty"`      // 主凭证文件路径
	Fingerprint     string    `json:"fingerprint,omitempty"`     // 凭证非敏感指纹（SHA-256 前 12 位）
	CanSwitch       bool      `json:"canSwitch,omitempty"`       // 是否支持多账号收藏与一键切换
	SwitchHint      string    `json:"switchHint,omitempty"`      // 切号生效提示
}

// SavedOAuthFile 保存单份可安全切换的本地 OAuth 凭证文件内容或结构化补丁
type SavedOAuthFile struct {
	RelKey  string `json:"relKey"`  // 逻辑槽位，如 claude_credentials / claude_oauth_patch / codex_auth / kiro_token / kiro_client_reg / kiro_cli_sqlite
	Name    string `json:"name"`    // 文件名（如 kiro-auth-token.json 或 <hash>.json）
	Content string `json:"content"` // 原始内容（仅保存在本机 0600 账号库文件内）
}

// SavedOAuthAccount 表示收藏在本机 OAuth 多账号库中的单个可切换账号快照
type SavedOAuthAccount struct {
	ID          string           `json:"id"`
	AgentID     string           `json:"agentId"`
	AgentName   string           `json:"agentName"`
	EnvID       string           `json:"envId"`
	EnvLabel    string           `json:"envLabel"`
	Provider    string           `json:"provider"`
	Account     string           `json:"account"`
	DisplayName string           `json:"displayName,omitempty"`
	Plan        string           `json:"plan,omitempty"`
	AuthMethod  string           `json:"authMethod,omitempty"`
	Note        string           `json:"note,omitempty"`
	ExpiresAt   time.Time        `json:"expiresAt,omitempty"`
	Fingerprint string           `json:"fingerprint"`
	SavedAt     time.Time        `json:"savedAt"`
	LastUsedAt  time.Time        `json:"lastUsedAt,omitempty"`
	Files       []SavedOAuthFile `json:"files"`
}

// SwitchAccountResult 描述一次一键切号操作的结果与生效指引
type SwitchAccountResult struct {
	WrittenPaths   []string      `json:"writtenPaths"`
	BackupPaths    []string      `json:"backupPaths,omitempty"`
	UpdatedOAuth   *OAuthAccount `json:"updatedOAuth,omitempty"`
	ReloadHint     string        `json:"reloadHint,omitempty"`
	CLISynced      bool          `json:"cliSynced,omitempty"`
	PrunedRegFiles int           `json:"prunedRegFiles,omitempty"`
}

// ConfigProfileFile 保存单个配置方案内的一份完整配置文件快照（含存在性以支持官方默认缺省文件还原）
type ConfigProfileFile struct {
	Role    string         `json:"role"`
	Label   string         `json:"label,omitempty"`
	RelPath string         `json:"relPath,omitempty"`
	Format  formats.Format `json:"format,omitempty"`
	Exists  bool           `json:"exists"`
	Content string         `json:"content,omitempty"`
}

// ConfigProfile 表示针对某个 (Env, Agent) 保存的一整套可一键切换的配置文件方案
type ConfigProfile struct {
	ID          string              `json:"id"`
	AgentID     string              `json:"agentId"`
	AgentName   string              `json:"agentName"`
	EnvID       string              `json:"envId"`
	EnvLabel    string              `json:"envLabel"`
	Name        string              `json:"name"`
	Note        string              `json:"note,omitempty"`
	Kind        string              `json:"kind,omitempty"` // official | gateway | custom
	Model       string              `json:"model,omitempty"`
	BaseURL     string              `json:"baseUrl,omitempty"`
	AuthSummary string              `json:"authSummary,omitempty"`
	Fingerprint string              `json:"fingerprint"`
	SortOrder   int                 `json:"sortOrder,omitempty"` // 用户手动排序序号（正整数升序；确保切换方案时标签位置稳定不乱跳）
	SavedAt     time.Time           `json:"savedAt"`
	UpdatedAt   time.Time           `json:"updatedAt,omitempty"`
	LastUsedAt  time.Time           `json:"lastUsedAt,omitempty"`
	Files       []ConfigProfileFile `json:"files"`
	FileHashes  map[string]string   `json:"-"`
}

// SwitchConfigProfileResult 描述一次一键切换配置方案的执行结果与可回退明细
type SwitchConfigProfileResult struct {
	Profile       ConfigProfile              `json:"profile"`
	WrittenPaths  []string                   `json:"writtenPaths,omitempty"`
	RemovedPaths  []string                   `json:"removedPaths,omitempty"`
	BackupPaths   []string                   `json:"backupPaths,omitempty"`
	RollbackFiles []appcfg.RollbackFileEntry `json:"rollbackFiles,omitempty"`
	ReloadHint    string                     `json:"reloadHint,omitempty"`
}

// DiscoveredAgent 表示在某个目标环境中扫描得到的 Agent 实时状态
type DiscoveredAgent struct {
	Key                    string                    `json:"key"`
	Spec                   AgentSpec                 `json:"spec"`
	Env                    envscan.Environment       `json:"env"`
	Installed              bool                      `json:"installed"`
	InstallKind            InstallKind               `json:"installKind,omitempty"`
	HasDesktopApp          bool                      `json:"hasDesktopApp,omitempty"`
	AppExePath             string                    `json:"appExePath,omitempty"`
	AppDisplayName         string                    `json:"appDisplayName,omitempty"`
	AppVersion             string                    `json:"appVersion,omitempty"`
	HasCLI                 bool                      `json:"hasCli,omitempty"`
	CLIPath                string                    `json:"cliPath,omitempty"`
	Running                bool                      `json:"running"`
	RunningPIDs            []int                     `json:"runningPids,omitempty"`
	ActiveProfile          string                    `json:"activeProfile,omitempty"`
	ActiveProfileID        string                    `json:"activeProfileId,omitempty"`
	ConfigFileFingerprints map[string]string         `json:"-"`
	ConfigFingerprint      string                    `json:"configFingerprint,omitempty"`
	Visual                 VisualConfig              `json:"visual"`
	AuthInfo               EndpointAuthInfo          `json:"authInfo"`
	OAuth                  *OAuthAccount             `json:"oauth,omitempty"`
	Files                  []DiscoveredFile          `json:"files"`
	PrimaryConfigPath      string                    `json:"primaryConfigPath"`
	CustomEntry            *appcfg.CustomConfigEntry `json:"customEntry,omitempty"`
	configDraft            *ConfigDraft
}

// EffectiveInstallKind 返回规范化的安装形态（未显式探测时按规格类别安全回退）
func (a DiscoveredAgent) EffectiveInstallKind() InstallKind {
	if a.InstallKind != InstallKindUnknown {
		return a.InstallKind
	}
	return classifyInstallKind(a.Spec, a.HasDesktopApp, a.HasCLI)
}

// CanLaunchApp 判断当前 Agent 是否可直接启动桌面软件 / IDE 或插件宿主 IDE
func (a DiscoveredAgent) CanLaunchApp() bool {
	return strings.TrimSpace(a.AppExePath) != ""
}

// CanLaunchCLI 判断当前 Agent 是否支持在终端中一键启动 CLI 命令
func (a DiscoveredAgent) CanLaunchCLI() bool {
	if strings.TrimSpace(a.Spec.CLICommand) == "" {
		return false
	}
	if a.HasCLI {
		return true
	}
	if a.Env.Kind == envscan.KindWSL || a.Env.Kind == envscan.KindSSH {
		return true
	}
	k := a.EffectiveInstallKind()
	return k == InstallKindCLI || k == InstallKindHybrid
}

// ProviderPreset 定义内置可快速套用的供应商预设模板
type ProviderPreset struct {
	ID            string                     `json:"id"`
	Name          string                     `json:"name"`
	Vendor        string                     `json:"vendor"`
	Description   string                     `json:"description"`
	Protocols     []appcfg.Protocol          `json:"protocols"`
	BaseURLs      map[appcfg.Protocol]string `json:"baseUrls"`
	DefaultModels map[appcfg.Protocol]string `json:"defaultModels"`
	FastModels    map[appcfg.Protocol]string `json:"fastModels,omitempty"`
	WireAPI       string                     `json:"wireApi,omitempty"`
	Official      bool                       `json:"official"`
	Tags          []string                   `json:"tags,omitempty"`
}

// ReloadResult 描述配置更新后的重载建议与触发动作
type ReloadResult struct {
	Kind         ReloadKind        `json:"kind"`
	ActionLabel  string            `json:"actionLabel"`
	Message      string            `json:"message"`
	Command      string            `json:"command,omitempty"`
	NeedsConfirm bool              `json:"needsConfirm"`
	Plan         *ClientReloadPlan `json:"plan,omitempty"`
}

// FileByRole 按角色查找 Agent 关联的已扫描配置文件
func (a DiscoveredAgent) FileByRole(role string) (DiscoveredFile, bool) {
	for _, f := range a.Files {
		if f.Spec.Role == role {
			return f, true
		}
	}
	return DiscoveredFile{}, false
}

// PrimaryFile 返回 Agent 的主配置文件条目
func (a DiscoveredAgent) PrimaryFile() (DiscoveredFile, bool) {
	for _, f := range a.Files {
		if f.Spec.Primary {
			return f, true
		}
	}
	if len(a.Files) > 0 {
		return a.Files[0], true
	}
	return DiscoveredFile{}, false
}
