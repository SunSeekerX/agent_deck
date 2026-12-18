package appcfg

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// AppearanceMode 控制应用日夜外观模式
type AppearanceMode string

const (
	AppearanceSystem AppearanceMode = "system"
	AppearanceLight  AppearanceMode = "light"
	AppearanceDark   AppearanceMode = "dark"
)

// 主题亮度、显示缩放、界面字号与启动窗口尺寸安全区间
const (
	MinThemeBrightness     = 70
	MaxThemeBrightness     = 130
	DefaultThemeBrightness = 100

	MinUIScale     = 75
	MaxUIScale     = 150
	DefaultUIScale = 100

	MinFontSize             = 11
	MaxFontSize             = 20
	DefaultFontSize         = 14
	MinEditorFontSize       = 10
	MaxEditorFontSize       = 28
	DefaultEditorFontSize   = 13
	DefaultTerminalFontSize = 12

	MinFontWeight     = 100
	MaxFontWeight     = 900
	DefaultFontWeight = 400

	MinWindowWidth      = 1080
	MaxWindowWidth      = 3840
	DefaultWindowWidth  = 1280
	MinWindowHeight     = 680
	MaxWindowHeight     = 2160
	DefaultWindowHeight = 800
)

// FontStyle 控制界面中文字体风格（与 browser_launcher 护眼字体栈对齐）
type FontStyle string

const (
	FontRounded  FontStyle = "rounded"
	FontGenSen   FontStyle = "gensen"
	FontWenKai   FontStyle = "wenkai"
	FontHarmony  FontStyle = "harmony"
	FontSarasa   FontStyle = "sarasa"
	FontPingFang FontStyle = "pingfang"
	FontYaHei    FontStyle = "yahei"
	FontSystem   FontStyle = "system"
)

// ViewMode 控制主列表展示密度
type ViewMode string

const (
	ViewGrid ViewMode = "grid"
	ViewList ViewMode = "list"
)

// RouteMode 控制某个 Agent 的网关接入模式
type RouteMode string

const (
	RouteDirect      RouteMode = "direct"
	RouteRouting     RouteMode = "routing"
	RouteAggregation RouteMode = "aggregation"
)

// Protocol 定义官方对齐的上游/下游协议标识
type Protocol string

const (
	ProtocolAnthropicMessages Protocol = "anthropic_messages"
	ProtocolOpenAIResponses   Protocol = "openai_responses"
	ProtocolOpenAIChat        Protocol = "openai_chat"
	ProtocolGemini            Protocol = "gemini"
	ProtocolGrokResponses     Protocol = "grok_responses"
	ProtocolKiroEventStream   Protocol = "kiro_eventstream"
)

// GatewayUpstream 定义本地路由/聚合网关的一条上游通道
type GatewayUpstream struct {
	ID           string            `toml:"id" json:"id"`
	Name         string            `toml:"name" json:"name"`
	Protocol     Protocol          `toml:"protocol" json:"protocol"`
	BaseURL      string            `toml:"base_url" json:"baseUrl"`
	APIKey       string            `toml:"api_key" json:"apiKey"`
	DefaultModel string            `toml:"default_model" json:"defaultModel"`
	Models       []string          `toml:"models" json:"models"`
	ModelMap     map[string]string `toml:"model_map" json:"modelMap,omitempty"`
	Priority     int               `toml:"priority" json:"priority"`
	Weight       int               `toml:"weight" json:"weight,omitempty"`
	Enabled      bool              `toml:"enabled" json:"enabled"`
	AgentScope   string            `toml:"agent_scope" json:"agentScope,omitempty"`
	ExtraHeaders map[string]string `toml:"extra_headers" json:"extraHeaders,omitempty"`
}

// DirectEndpointBackup 保存某 Agent 切换入本地网关前的原始直连配置，切回 Direct 时无损还原
type DirectEndpointBackup struct {
	BaseURL string `toml:"base_url" json:"baseUrl,omitempty"`
	APIKey  string `toml:"api_key" json:"apiKey,omitempty"`
}

// GatewayConfig 控制本地协议转换与聚合代理网关
type GatewayConfig struct {
	Enabled            bool                            `toml:"enabled" json:"enabled"`
	ListenAddr         string                          `toml:"listen_addr" json:"listenAddr"`
	RequireAuth        bool                            `toml:"require_auth" json:"requireAuth,omitempty"`
	AuthToken          string                          `toml:"auth_token" json:"authToken,omitempty"`
	DefaultTimeoutSec  int                             `toml:"default_timeout_sec" json:"defaultTimeoutSec"`
	EnableFailover     bool                            `toml:"enable_failover" json:"enableFailover"`
	LogBodies          bool                            `toml:"log_bodies" json:"logBodies"`
	OAuthPoolEnabled   bool                            `toml:"oauth_pool_enabled" json:"oauthPoolEnabled,omitempty"`
	OAuthPoolAgents    []string                        `toml:"oauth_pool_agents" json:"oauthPoolAgents,omitempty"`
	BreakerThreshold           int                             `toml:"breaker_threshold" json:"breakerThreshold,omitempty"`
	BreakerCooldownSec         int                             `toml:"breaker_cooldown_sec" json:"breakerCooldownSec,omitempty"`
	AllowedOrigins             []string                        `toml:"allowed_origins,omitempty" json:"allowedOrigins,omitempty"`
	LoopGuardEnabled           bool                            `toml:"loop_guard_enabled,omitempty" json:"loopGuardEnabled,omitempty"`
	LoopMaxRepeats             int                             `toml:"loop_max_repeats,omitempty" json:"loopMaxRepeats,omitempty"`
	LoopMaxRPM                 int                             `toml:"loop_max_rpm,omitempty" json:"loopMaxRpm,omitempty"`
	LoopBurstTokens            int64                           `toml:"loop_burst_tokens,omitempty" json:"loopBurstTokens,omitempty"`
	RelayLeakGuard             string                          `toml:"relay_leak_guard,omitempty" json:"relayLeakGuard,omitempty"` // warn | redact | block | off
	DisableModelDowngradeAlert bool                            `toml:"disable_model_downgrade_alert,omitempty" json:"disableModelDowngradeAlert,omitempty"`
	AgentModes                 map[string]string               `toml:"agent_modes" json:"agentModes,omitempty"`
	DirectBackups      map[string]DirectEndpointBackup `toml:"direct_backups" json:"directBackups,omitempty"`
	ModelRoutes        map[string]string               `toml:"model_routes" json:"modelRoutes,omitempty"`
	AgentModelMaps     map[string]map[string]string    `toml:"agent_model_maps,omitempty" json:"agentModelMaps,omitempty"`
	Upstreams          []GatewayUpstream               `toml:"upstreams" json:"upstreams,omitempty"`
}

// ProviderProfile 保存某个 Agent 可一键切换的供应商配置方案
type ProviderProfile struct {
	ID          string            `toml:"id" json:"id"`
	AgentID     string            `toml:"agent_id" json:"agentId"`
	Name        string            `toml:"name" json:"name"`
	Description string            `toml:"description" json:"description,omitempty"`
	Protocol    Protocol          `toml:"protocol" json:"protocol"`
	BaseURL     string            `toml:"base_url" json:"baseUrl"`
	APIKey      string            `toml:"api_key" json:"apiKey"`
	Model       string            `toml:"model" json:"model"`
	FastModel   string            `toml:"fast_model" json:"fastModel,omitempty"`
	WireAPI     string            `toml:"wire_api" json:"wireApi,omitempty"`
	Official    bool              `toml:"official" json:"official,omitempty"`
	Env         map[string]string `toml:"env" json:"env,omitempty"`
	UpdatedAt   string            `toml:"updated_at" json:"updatedAt,omitempty"`
}

// MCPServerConfig 定义跨 Agent 统一同步的 MCP 服务器条目
type MCPServerConfig struct {
	ID            string            `toml:"id" json:"id"`
	Name          string            `toml:"name" json:"name"`
	Transport     string            `toml:"transport" json:"transport"` // stdio | http | sse
	Command       string            `toml:"command" json:"command,omitempty"`
	Args          []string          `toml:"args" json:"args,omitempty"`
	URL           string            `toml:"url" json:"url,omitempty"`
	Env           map[string]string `toml:"env" json:"env,omitempty"`
	Headers       map[string]string `toml:"headers" json:"headers,omitempty"`
	EnabledAgents map[string]bool   `toml:"enabled_agents" json:"enabledAgents,omitempty"`
	Disabled      bool              `toml:"disabled" json:"disabled,omitempty"`
}

// CustomConfigEntry 允许用户纳管任意自定义配置文件
type CustomConfigEntry struct {
	ID            string `toml:"id" json:"id"`
	Name          string `toml:"name" json:"name"`
	Group         string `toml:"group" json:"group,omitempty"`
	Path          string `toml:"path" json:"path"`
	Format        string `toml:"format" json:"format,omitempty"`
	ReloadCommand string `toml:"reload_command" json:"reloadCommand,omitempty"`
	EnvironmentID string `toml:"environment_id" json:"environmentId,omitempty"`
	Notes         string `toml:"notes" json:"notes,omitempty"`
}

// RemoteTargetConfig 为后续集合工作台（终端/SSH/SFTP）预留的远程主机目标定义
type RemoteTargetConfig struct {
	ID      string   `toml:"id" json:"id"`
	Name    string   `toml:"name" json:"name"`
	Host    string   `toml:"host" json:"host"`
	Port    int      `toml:"port" json:"port"`
	User    string   `toml:"user" json:"user"`
	KeyPath string   `toml:"key_path" json:"keyPath,omitempty"`
	Tags    []string `toml:"tags" json:"tags,omitempty"`
}

// TerminalKeybinding 描述一条用户自定义终端快捷键映射（兼容 Windows Terminal actions/keybindings 模型）。
type TerminalKeybinding struct {
	ID       string   `toml:"id" json:"id"`
	Keys     string   `toml:"keys" json:"keys"`
	Action   string   `toml:"action" json:"action"`
	Input    string   `toml:"input,omitempty" json:"input,omitempty"`
	Actions  []string `toml:"actions,omitempty" json:"actions,omitempty"`
	Label    string   `toml:"label,omitempty" json:"label,omitempty"`
	Disabled bool     `toml:"disabled,omitempty" json:"disabled,omitempty"`
}

// DefaultTerminalKeybindings 返回开箱即用的终端快捷键默认集合：
// 默认将 Shift+Enter 映射为智能插入换行（insert_newline）：在 Codex / Claude Code / Gemini CLI 等 TUI 中
// 发送 \x1b\r，在空闲 Windows PowerShell 提示符下发送原生 Win32 Shift+Enter，实现全场景换行不提交。
func DefaultTerminalKeybindings() []TerminalKeybinding {
	return []TerminalKeybinding{
		{
			ID:     "builtin_shift_enter_newline",
			Keys:   "shift+enter",
			Action: "insert_newline",
		},
	}
}

// TerminalConfig 控制内置原生 GPU 终端的外观、排版、交互与混合联动偏好
type TerminalConfig struct {
	DefaultProfileID      string  `toml:"default_profile_id" json:"defaultProfileId,omitempty"`
	ThemeMode             string  `toml:"theme_mode" json:"themeMode,omitempty"`                // auto | dark | light | dual | single
	ThemePreset           string  `toml:"theme_preset" json:"themePreset,omitempty"`            // single 模式下主题 ID（auto | auto:dark | auto:light | custom:<id> | <name>）
	LightThemePreset      string  `toml:"light_theme_preset" json:"lightThemePreset,omitempty"` // light / dual 模式日间主题 ID
	DarkThemePreset       string  `toml:"dark_theme_preset" json:"darkThemePreset,omitempty"`   // dark / dual 模式夜间主题 ID
	FontFamily            string  `toml:"font_family" json:"fontFamily,omitempty"`              // 主终端字体名或字体栈
	FallbackFonts         string  `toml:"fallback_fonts" json:"fallbackFonts,omitempty"`        // 中文与 Nerd Font 防缺字回退栈
	FontSize              float32 `toml:"font_size" json:"fontSize,omitempty"`                  // 10.0..24.0
	FontWeight            int     `toml:"font_weight" json:"fontWeight,omitempty"`              // 100..900，默认 400
	LineHeight            float32 `toml:"line_height" json:"lineHeight,omitempty"`              // 0.95..1.80，默认 1.15
	CellWidth             float32 `toml:"cell_width" json:"cellWidth,omitempty"`                // 0.90..1.30，默认 1.00
	DisableLigatures      bool    `toml:"disable_ligatures" json:"disableLigatures,omitempty"`  // false=开启编程连字，true=关闭 calt/liga
	FontFeatures          string  `toml:"font_features" json:"fontFeatures,omitempty"`          // 额外 OpenType 特性（逗号分隔，如 +ss01,+cv05）
	MinimumContrast       float32 `toml:"minimum_contrast" json:"minimumContrast,omitempty"`    // WCAG 最低对比度 1.0..21.0，默认 3.5
	CursorStyle           string  `toml:"cursor_style" json:"cursorStyle,omitempty"`            // bar | block | underline
	CursorNoBlink         bool    `toml:"cursor_no_blink" json:"cursorNoBlink,omitempty"`       // true=光标常亮不闪烁
	PaddingPreset         string  `toml:"padding_preset" json:"paddingPreset,omitempty"`        // compact | comfortable | spacious
	CopyOnSelect          bool    `toml:"copy_on_select" json:"copyOnSelect,omitempty"`         // true=划选文本松手后自动复制
	RightClickAction      string  `toml:"right_click_action" json:"rightClickAction,omitempty"` // menu | copy_or_paste | paste
	SidebarCollapsed      bool    `toml:"sidebar_collapsed" json:"sidebarCollapsed,omitempty"`
	ShowSidebar           bool    `toml:"show_sidebar" json:"showSidebar,omitempty"`                       // true=默认展开左侧终端会话侧栏；false=收起为顶部标签页模式
	SidebarPrefSet        bool    `toml:"sidebar_pref_set,omitempty" json:"sidebarPrefSet,omitempty"`      // true=用户显式切换过侧栏显隐，持久保留其偏好
	SidebarShowGroups     bool    `toml:"sidebar_show_groups" json:"sidebarShowGroups,omitempty"`          // false=默认纯终端会话列表（不展示项目分组/空文件夹）；true=按项目分组展示
	SidebarWidth          float32 `toml:"sidebar_width" json:"sidebarWidth,omitempty"`
	ServiceDrawerPercent  float32 `toml:"service_drawer_percent" json:"serviceDrawerPercent,omitempty"` // 底部服务抽屉高度占比（1..99，默认 34，由 SplitLimits 按窗口像素高度精确限位）
	DefaultAgentPreset    string  `toml:"default_agent_preset" json:"defaultAgentPreset,omitempty"`     // agy | claude | codex | gemini | opencode | shell
	DisableVSCodePathJump bool    `toml:"disable_vscode_path_jump" json:"disableVscodePathJump,omitempty"`
	DisableBellNotify     bool    `toml:"disable_bell_notify" json:"disableBellNotify,omitempty"`         // true=关闭终端响铃/通知轻提醒
	DisableNotifySound    bool    `toml:"disable_notify_sound" json:"disableNotifySound,omitempty"`       // true=关闭终端完成轻提示音
	IdleAttentionFallback bool    `toml:"idle_attention_fallback" json:"idleAttentionFallback,omitempty"` // true=兼容模式：无显式通知时按静默推测待处理（默认关闭，防闲置误变橙）
	FocusMode               bool                 `toml:"focus_mode" json:"focusMode,omitempty"`
	ReuseWTWindow           bool                 `toml:"reuse_wt_window" json:"reuseWtWindow,omitempty"`
	KeybindingsInitialized  bool                 `toml:"keybindings_initialized,omitempty" json:"keybindingsInitialized,omitempty"`
	Keybindings             []TerminalKeybinding `toml:"keybindings,omitempty" json:"keybindings,omitempty"`
	DisableShellIntegration bool                 `toml:"disable_shell_integration,omitempty" json:"disableShellIntegration,omitempty"`
	DisableReloadEnv        bool                 `toml:"disable_reload_env,omitempty" json:"disableReloadEnv,omitempty"`
	SessionRestoreMode      string               `toml:"session_restore_mode,omitempty" json:"sessionRestoreMode,omitempty"` // layout_and_content | layout | off
	CloseOnExit             string               `toml:"close_on_exit,omitempty" json:"closeOnExit,omitempty"`               // never | graceful | always | automatic
	DisableTrimPaste        bool                 `toml:"disable_trim_paste,omitempty" json:"disableTrimPaste,omitempty"`
	MultiLinePasteWarn      string               `toml:"multi_line_paste_warn,omitempty" json:"multiLinePasteWarn,omitempty"` // automatic | always | never
	DisableLargePasteWarn   bool                 `toml:"disable_large_paste_warn,omitempty" json:"disableLargePasteWarn,omitempty"`
	DefaultSanitizedEnv     bool                 `toml:"default_sanitized_env,omitempty" json:"defaultSanitizedEnv,omitempty"`
	SafeURISchemes          []string             `toml:"safe_uri_schemes,omitempty" json:"safeUriSchemes,omitempty"`
	DisableUnfocusedDim     bool                 `toml:"disable_unfocused_dim,omitempty" json:"disableUnfocusedDim,omitempty"`
	ShaderPreset            string               `toml:"shader_preset,omitempty" json:"shaderPreset,omitempty"`                       // none | retro_crt | soft_glow
	WindowVibrancy          string               `toml:"window_vibrancy,omitempty" json:"windowVibrancy,omitempty"`                   // none | mica | acrylic | tabbed
	BackgroundOpacity       int                  `toml:"background_opacity,omitempty" json:"backgroundOpacity,omitempty"`             // 30..100，默认 100
	BackgroundImagePath     string               `toml:"background_image_path,omitempty" json:"backgroundImagePath,omitempty"`        // 终端背景图本地路径
	BackgroundImageOpacity  float32              `toml:"background_image_opacity,omitempty" json:"backgroundImageOpacity,omitempty"`  // 0.05..1.0，默认 0.22
	BackgroundImageStretch  string               `toml:"background_image_stretch,omitempty" json:"backgroundImageStretch,omitempty"`  // cover | contain | fill
	BellVisualFlash         bool                 `toml:"bell_visual_flash,omitempty" json:"bellVisualFlash,omitempty"`
	BellSounds              []string             `toml:"bell_sounds,omitempty" json:"bellSounds,omitempty"`
	QuakeShortcut           string               `toml:"quake_shortcut,omitempty" json:"quakeShortcut,omitempty"`
	QuakeHeightPercent      int                  `toml:"quake_height_percent,omitempty" json:"quakeHeightPercent,omitempty"` // 25..85，默认 50
	DisableQuakeAutoHide    bool                 `toml:"disable_quake_auto_hide,omitempty" json:"disableQuakeAutoHide,omitempty"`
	ScrollMultiplier        float32              `toml:"scroll_multiplier,omitempty" json:"scrollMultiplier,omitempty"`     // 0.25..5.0，默认 1.0
	ClipboardReadMode       string               `toml:"clipboard_read_mode,omitempty" json:"clipboardReadMode,omitempty"`  // ask | allow | deny
	DisableClipboardWrite   bool                 `toml:"disable_clipboard_write,omitempty" json:"disableClipboardWrite,omitempty"`
	DisableWTFragments      bool                 `toml:"disable_wt_fragments,omitempty" json:"disableWtFragments,omitempty"`
	DisableOpenSSHProfiles  bool                 `toml:"disable_openssh_profiles,omitempty" json:"disableOpensshProfiles,omitempty"`
	ExplorerContextMenu     bool                 `toml:"explorer_context_menu,omitempty" json:"explorerContextMenu,omitempty"`
	ScrollbarMode                string `toml:"scrollbar_mode,omitempty" json:"scrollbarMode,omitempty"`                                   // always | hover | hidden，默认 always
	ScrollbarWidth               int    `toml:"scrollbar_width,omitempty" json:"scrollbarWidth,omitempty"`                                 // 4..20 DIP 滑块宽度，默认 10（对应 14px 轨道）
	ScrollbarStyle               string `toml:"scrollbar_style,omitempty" json:"scrollbarStyle,omitempty"`                                 // rounded | square，默认 rounded
	ScrollbarTrack               string `toml:"scrollbar_track,omitempty" json:"scrollbarTrack,omitempty"`                                 // auto | always | hidden，默认 auto
	ScrollbackMB                 int    `toml:"scrollback_mb,omitempty" json:"scrollbackMb,omitempty"`                                     // 单终端回滚缓冲区上限（MiB，0=默认 128MiB 约 4 万行，4..512 可配，-1=关闭）
	DisableStickyScroll          bool   `toml:"disable_sticky_scroll,omitempty" json:"disableStickyScroll,omitempty"`                      // false=默认开启终端命令粘性吸顶与锚点定位
	StickyScrollMaxLines         int    `toml:"sticky_scroll_max_lines,omitempty" json:"stickyScrollMaxLines,omitempty"`                   // 终端命令吸顶最大展示行数（1..5，默认 1）
	DisableScrollbarCommandMarks bool   `toml:"disable_scrollbar_command_marks,omitempty" json:"disableScrollbarCommandMarks,omitempty"`   // false=默认在滚动条轨道绘制命令锚点刻度
}

// 终端回滚缓冲区默认与范围常量（MiB，libghostty 按需惰性分配页面，空终端不预占内存）
const (
	DefaultTerminalScrollbackMB = 128
	MinTerminalScrollbackMB     = 4
	MaxTerminalScrollbackMB     = 512
)

// EffectiveScrollbackMB 返回规范化后的终端回滚缓冲区上限（MiB；0 表示禁用，正数范围 4..512，默认 128）。
func (t TerminalConfig) EffectiveScrollbackMB() int {
	if t.ScrollbackMB < 0 {
		return 0
	}
	if t.ScrollbackMB == 0 {
		return DefaultTerminalScrollbackMB
	}
	if t.ScrollbackMB < MinTerminalScrollbackMB {
		return MinTerminalScrollbackMB
	}
	if t.ScrollbackMB > MaxTerminalScrollbackMB {
		return MaxTerminalScrollbackMB
	}
	return t.ScrollbackMB
}

// ShellIntegrationEnabled 返回是否启用 Shell Integration（OSC 133 命令块标记，默认开启）
func (t TerminalConfig) ShellIntegrationEnabled() bool {
	return !t.DisableShellIntegration
}

// ReloadEnvEnabled 返回是否在新开终端时自动重载最新系统环境变量（默认开启）
func (t TerminalConfig) ReloadEnvEnabled() bool {
	return !t.DisableReloadEnv
}

// NormalizedSessionRestoreMode 返回规范化后的终端会话持久化恢复策略（layout_and_content | layout | off）
func (t TerminalConfig) NormalizedSessionRestoreMode() string {
	switch strings.ToLower(strings.TrimSpace(t.SessionRestoreMode)) {
	case "layout_and_content", "layout", "off":
		return strings.ToLower(strings.TrimSpace(t.SessionRestoreMode))
	default:
		return "layout_and_content"
	}
}

// NormalizedCloseOnExit 返回规范化后的进程退出关闭窗格策略（never | graceful | always | automatic）
func (t TerminalConfig) NormalizedCloseOnExit() string {
	switch strings.ToLower(strings.TrimSpace(t.CloseOnExit)) {
	case "never", "graceful", "always", "automatic":
		return strings.ToLower(strings.TrimSpace(t.CloseOnExit))
	default:
		return "never"
	}
}

// TrimPasteEnabled 返回是否在粘贴时自动裁剪首尾多余空白控制符（默认开启）
func (t TerminalConfig) TrimPasteEnabled() bool {
	return !t.DisableTrimPaste
}

// NormalizedMultiLinePasteWarn 返回规范化后的多行粘贴二次确认策略（automatic | always | never）
func (t TerminalConfig) NormalizedMultiLinePasteWarn() string {
	switch strings.ToLower(strings.TrimSpace(t.MultiLinePasteWarn)) {
	case "automatic", "always", "never":
		return strings.ToLower(strings.TrimSpace(t.MultiLinePasteWarn))
	default:
		return "automatic"
	}
}

// LargePasteWarnEnabled 返回是否启用超大文本粘贴确认提醒（默认开启）
func (t TerminalConfig) LargePasteWarnEnabled() bool {
	return !t.DisableLargePasteWarn
}

// EffectiveSafeURISchemes 返回允许终端直接安全打开的 URI 协议白名单（默认 http/https/mailto）
func (t TerminalConfig) EffectiveSafeURISchemes() []string {
	if len(t.SafeURISchemes) == 0 {
		return []string{"http", "https", "mailto"}
	}
	seen := make(map[string]bool, len(t.SafeURISchemes))
	out := make([]string, 0, len(t.SafeURISchemes))
	for _, raw := range t.SafeURISchemes {
		s := strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), ":"))
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return []string{"http", "https", "mailto"}
	}
	return out
}

// UnfocusedDimEnabled 返回是否启用非活跃终端窗格柔和暗化（默认开启）
func (t TerminalConfig) UnfocusedDimEnabled() bool {
	return !t.DisableUnfocusedDim
}

// NormalizedShaderPreset 返回规范化后的终端 GPU 后处理着色器预设（none | retro_crt | soft_glow）
func (t TerminalConfig) NormalizedShaderPreset() string {
	switch strings.ToLower(strings.TrimSpace(t.ShaderPreset)) {
	case "none", "retro_crt", "soft_glow":
		return strings.ToLower(strings.TrimSpace(t.ShaderPreset))
	default:
		return "none"
	}
}

// NormalizedWindowVibrancy 返回规范化后的窗口背景材质预设（none | mica | acrylic | tabbed）
func (t TerminalConfig) NormalizedWindowVibrancy() string {
	switch strings.ToLower(strings.TrimSpace(t.WindowVibrancy)) {
	case "none", "mica", "acrylic", "tabbed":
		return strings.ToLower(strings.TrimSpace(t.WindowVibrancy))
	default:
		return "none"
	}
}

// EffectiveBackgroundOpacity 返回规范化后的终端背景不透明度百分比（30..100，默认 100）
func (t TerminalConfig) EffectiveBackgroundOpacity() int {
	if t.BackgroundOpacity <= 0 {
		return 100
	}
	if t.BackgroundOpacity < 30 {
		return 30
	}
	if t.BackgroundOpacity > 100 {
		return 100
	}
	return t.BackgroundOpacity
}

// EffectiveBackgroundImageOpacity 返回规范化后的背景图叠加不透明度（0.05..1.0，默认 0.22）
func (t TerminalConfig) EffectiveBackgroundImageOpacity() float32 {
	v := float64(t.BackgroundImageOpacity)
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0.22
	}
	if v < 0.05 {
		return 0.05
	}
	if v > 1.0 {
		return 1.0
	}
	return float32(v)
}

// NormalizedBackgroundImageStretch 返回规范化后的背景图铺展方式（cover | contain | fill，默认 cover）
func (t TerminalConfig) NormalizedBackgroundImageStretch() string {
	switch strings.ToLower(strings.TrimSpace(t.BackgroundImageStretch)) {
	case "cover", "contain", "fill":
		return strings.ToLower(strings.TrimSpace(t.BackgroundImageStretch))
	default:
		return "cover"
	}
}

// EffectiveQuakeHeightPercent 返回规范化后的下拉 Quake 终端高度占比（25..85，默认 50）
func (t TerminalConfig) EffectiveQuakeHeightPercent() int {
	if t.QuakeHeightPercent <= 0 {
		return 50
	}
	if t.QuakeHeightPercent < 25 {
		return 25
	}
	if t.QuakeHeightPercent > 85 {
		return 85
	}
	return t.QuakeHeightPercent
}

// QuakeAutoHideEnabled 返回 Quake 终端失焦后是否自动收起（默认开启）
func (t TerminalConfig) QuakeAutoHideEnabled() bool {
	return !t.DisableQuakeAutoHide
}

// EffectiveScrollMultiplier 返回规范化后的终端滚轮速度倍率（0.25..5.0，默认 1.0）
func (t TerminalConfig) EffectiveScrollMultiplier() float32 {
	v := float64(t.ScrollMultiplier)
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 1.0
	}
	if v < 0.25 {
		return 0.25
	}
	if v > 5.0 {
		return 5.0
	}
	return float32(v)
}

// NormalizedClipboardReadMode 返回规范化后的 OSC 52 剪贴板读取安全策略（ask | allow | deny，默认 ask）
func (t TerminalConfig) NormalizedClipboardReadMode() string {
	switch strings.ToLower(strings.TrimSpace(t.ClipboardReadMode)) {
	case "ask", "allow", "deny":
		return strings.ToLower(strings.TrimSpace(t.ClipboardReadMode))
	default:
		return "ask"
	}
}

// ClipboardWriteEnabled 返回是否允许 OSC 52 写入系统剪贴板（默认开启）
func (t TerminalConfig) ClipboardWriteEnabled() bool {
	return !t.DisableClipboardWrite
}

// WTFragmentsEnabled 返回是否自动发现 Windows Terminal JSON Fragment 扩展配置（默认开启）
func (t TerminalConfig) WTFragmentsEnabled() bool {
	return !t.DisableWTFragments
}

// OpenSSHProfilesEnabled 返回是否自动同步 ~/.ssh/config 主机为终端配置文件（默认开启）
func (t TerminalConfig) OpenSSHProfilesEnabled() bool {
	return !t.DisableOpenSSHProfiles
}

// NormalizedScrollbarMode 返回规范化后的终端滚动条显示策略（always | hover | hidden，默认 always）
func (t TerminalConfig) NormalizedScrollbarMode() string {
	switch strings.ToLower(strings.TrimSpace(t.ScrollbarMode)) {
	case "always", "hover", "hidden":
		return strings.ToLower(strings.TrimSpace(t.ScrollbarMode))
	default:
		return "always"
	}
}

// EffectiveScrollbarWidth 返回规范化后的终端滚动条滑块宽度（4..20 DIP，默认 10）
func (t TerminalConfig) EffectiveScrollbarWidth() int {
	if t.ScrollbarWidth <= 0 {
		return 10
	}
	if t.ScrollbarWidth < 4 {
		return 4
	}
	if t.ScrollbarWidth > 20 {
		return 20
	}
	return t.ScrollbarWidth
}

// NormalizedScrollbarStyle 返回规范化后的终端滚动条外观风格（rounded | square，默认 rounded）
func (t TerminalConfig) NormalizedScrollbarStyle() string {
	switch strings.ToLower(strings.TrimSpace(t.ScrollbarStyle)) {
	case "rounded", "square":
		return strings.ToLower(strings.TrimSpace(t.ScrollbarStyle))
	default:
		return "rounded"
	}
}

// NormalizedScrollbarTrack 返回规范化后的终端滚动条轨道底色策略（auto | always | hidden，默认 auto）
func (t TerminalConfig) NormalizedScrollbarTrack() string {
	switch strings.ToLower(strings.TrimSpace(t.ScrollbarTrack)) {
	case "auto", "always", "hidden":
		return strings.ToLower(strings.TrimSpace(t.ScrollbarTrack))
	default:
		return "auto"
	}
}

// StickyScrollEnabled 返回是否开启终端命令粘性吸顶（默认开启）。
func (t TerminalConfig) StickyScrollEnabled() bool {
	return !t.DisableStickyScroll
}

// EffectiveStickyScrollMaxLines 返回规范化后的终端命令吸顶最大行数（1..5，默认 1）。
func (t TerminalConfig) EffectiveStickyScrollMaxLines() int {
	if t.StickyScrollMaxLines <= 0 {
		return 1
	}
	if t.StickyScrollMaxLines > 5 {
		return 5
	}
	return t.StickyScrollMaxLines
}

// ScrollbarCommandMarksEnabled 返回是否在终端滚动条轨道绘制命令锚点总览刻度（默认开启）。
func (t TerminalConfig) ScrollbarCommandMarksEnabled() bool {
	return !t.DisableScrollbarCommandMarks
}

// ScrollbarFingerprint 返回终端滚动条配置的稳定指纹（供 ui.Themed 缓存复用，避免无关配置变更重建）。
func (t TerminalConfig) ScrollbarFingerprint() string {
	return fmt.Sprintf("%s|%d|%s|%s|%v|%v|%d",
		t.NormalizedScrollbarMode(),
		t.EffectiveScrollbarWidth(),
		t.NormalizedScrollbarStyle(),
		t.NormalizedScrollbarTrack(),
		t.ScrollbarCommandMarksEnabled(),
		t.StickyScrollEnabled(),
		t.EffectiveStickyScrollMaxLines(),
	)
}

// BellNotifyEnabled 返回是否启用终端响铃与完成轻提醒（默认开启）
func (t TerminalConfig) BellNotifyEnabled() bool {
	return !t.DisableBellNotify
}

// NotifySoundEnabled 返回是否在终端完成/响铃轻提醒时播放温和提示音（默认开启）
func (t TerminalConfig) NotifySoundEnabled() bool {
	return !t.DisableNotifySound
}

// NormalizedThemeMode 返回规范化后的终端配色模式（auto / dark / light / dual / single）。
func (t TerminalConfig) NormalizedThemeMode() string {
	switch strings.ToLower(strings.TrimSpace(t.ThemeMode)) {
	case "auto", "dark", "light", "dual", "single":
		return strings.ToLower(strings.TrimSpace(t.ThemeMode))
	default:
		if strings.EqualFold(strings.TrimSpace(t.ThemePreset), "auto") || strings.TrimSpace(t.ThemePreset) == "" {
			return "auto"
		}
		return "single"
	}
}

// ThemeFingerprint 返回终端配色与全局亮度的组合指纹，用于避免无关配置变更触发重复 SetTheme 闪屏。
func (t TerminalConfig) ThemeFingerprint(brightness int) string {
	return fmt.Sprintf("%s|%s|%s|%s|%d",
		t.NormalizedThemeMode(),
		strings.TrimSpace(t.ThemePreset),
		strings.TrimSpace(t.LightThemePreset),
		strings.TrimSpace(t.DarkThemePreset),
		ClampThemeBrightness(brightness),
	)
}

// FontFingerprint 返回终端字体与排版配置指纹，用于仅在排版实际变更时才刷新终端字体。
func (t TerminalConfig) FontFingerprint() string {
	return fmt.Sprintf("%s|%s|%.2f|%d|%.2f|%.2f|%v|%s",
		strings.TrimSpace(t.FontFamily),
		strings.TrimSpace(t.FallbackFonts),
		t.FontSize,
		t.FontWeight,
		t.LineHeight,
		t.CellWidth,
		t.DisableLigatures,
		strings.TrimSpace(t.FontFeatures),
	)
}

// CursorFingerprint 返回终端光标样式与闪烁配置指纹，避免无关配置写入重复发送 DECSCUSR 序列。
func (t TerminalConfig) CursorFingerprint() string {
	return fmt.Sprintf("%s|%v", strings.ToLower(strings.TrimSpace(t.CursorStyle)), t.CursorNoBlink)
}

// InteractionFingerprint 返回终端对比度、划选复制与滚轮速度倍率配置指纹。
func (t TerminalConfig) InteractionFingerprint() string {
	return fmt.Sprintf("%.2f|%v|%08x", t.MinimumContrast, t.CopyOnSelect, math.Float32bits(t.EffectiveScrollMultiplier()))
}

// LoggingConfig 控制结构化日志落盘、轮转归档与崩溃报告保留策略
type LoggingConfig struct {
	Configured       bool   `toml:"configured" json:"configured,omitempty"`
	Level            string `toml:"level,omitempty" json:"level"`               // debug | info | warn | error
	MaxSizeMB        int    `toml:"max_size_mb" json:"maxSizeMb"`               // 单文件轮转上限（MB）
	MaxFiles         int    `toml:"max_files" json:"maxFiles"`                  // 最多保留历史归档份数
	MaxAgeDays       int    `toml:"max_age_days" json:"maxAgeDays"`             // 历史归档保留天数
	Compress         bool   `toml:"compress" json:"compress"`                   // 轮转后 gzip 压缩
	KeepCrashReports int    `toml:"keep_crash_reports" json:"keepCrashReports"` // 最多保留崩溃报告数量
}

// DefaultLoggingConfig 返回面向桌面端可观测性与磁盘安全平衡的最佳实践默认日志策略
func DefaultLoggingConfig() LoggingConfig {
	return LoggingConfig{
		Configured:       false,
		Level:            "info",
		MaxSizeMB:        10,
		MaxFiles:         10,
		MaxAgeDays:       14,
		Compress:         true,
		KeepCrashReports: 30,
	}
}

// Normalize 规范化日志配置边界并确保老版本配置升级无缝继承最佳实践默认值
func (l *LoggingConfig) Normalize() {
	if !l.Configured && strings.TrimSpace(l.Level) == "" && l.MaxSizeMB == 0 && l.MaxFiles == 0 && l.MaxAgeDays == 0 && l.KeepCrashReports == 0 {
		*l = DefaultLoggingConfig()
		return
	}
	switch strings.ToLower(strings.TrimSpace(l.Level)) {
	case "debug", "info", "warn", "error":
		l.Level = strings.ToLower(strings.TrimSpace(l.Level))
		if l.Level != "info" {
			l.Configured = true
		}
	default:
		l.Level = "info"
	}
	if l.MaxSizeMB < 1 || l.MaxSizeMB > 100 {
		l.MaxSizeMB = 10
	}
	if l.MaxFiles < 1 || l.MaxFiles > 50 {
		l.MaxFiles = 10
	}
	if l.MaxAgeDays < 1 || l.MaxAgeDays > 90 {
		l.MaxAgeDays = 14
	}
	if l.KeepCrashReports < 5 || l.KeepCrashReports > 200 {
		l.KeepCrashReports = 30
	}
}

// EffectiveLevel preserves explicit preferences while enabling useful development logs.
func (l LoggingConfig) EffectiveLevel(dev bool, override string) string {
	if value := strings.TrimSpace(override); value != "" {
		return value
	}
	if dev && !l.Configured {
		return "debug"
	}
	return l.Level
}

// StorageConfig 控制本地五层高性能数据引擎参数
type StorageConfig struct {
	HotCacheMB        int  `toml:"hot_cache_mb" json:"hotCacheMb"`
	ArchiveAfterDays  int  `toml:"archive_after_days" json:"archiveAfterDays"`
	MaxBackups        int  `toml:"max_backups" json:"maxBackups"`
	EnableZvec        bool `toml:"enable_zvec" json:"enableZvec"`
	EnableDetailCache bool `toml:"enable_detail_cache" json:"enableDetailCache"`
}

// UpdaterConfig 控制应用内检查更新、后台自动下载与升级前备份策略
type UpdaterConfig struct {
	AutoCheck           bool   `toml:"auto_check" json:"autoCheck"`
	AutoDownload        *bool  `toml:"auto_download,omitempty" json:"autoDownload,omitempty"`
	IgnoredVersion      string `toml:"ignored_version,omitempty" json:"ignoredVersion,omitempty"`
	Channel             string `toml:"channel" json:"channel"` // stable | beta
	GitHubRepo          string `toml:"github_repo" json:"githubRepo,omitempty"`
	FeedURL             string `toml:"feed_url" json:"feedUrl,omitempty"`
	BackupBeforeUpgrade bool   `toml:"backup_before_upgrade" json:"backupBeforeUpgrade"`
}

// EffectiveAutoDownload 返回是否允许发现新版后静默后台下载校验（未显式配置时默认开启，对齐 VS Code / Cursor 体验）。
func (u UpdaterConfig) EffectiveAutoDownload() bool {
	if u.AutoDownload == nil {
		return true
	}
	return *u.AutoDownload
}

// SetAutoDownload 显式设置后台自动下载更新开关。
func (u *UpdaterConfig) SetAutoDownload(v bool) {
	b := v
	u.AutoDownload = &b
}

// TelemetryConfig 控制本地功能热力图采集与可选的后台分析服务端批量上报
type TelemetryConfig struct {
	Enabled        bool   `toml:"enabled" json:"enabled"`
	UploadEnabled  bool   `toml:"upload_enabled" json:"uploadEnabled"`
	UploadEndpoint string `toml:"upload_endpoint" json:"uploadEndpoint,omitempty"`
	UploadToken    string `toml:"upload_token" json:"uploadToken,omitempty"`
	BatchSize      int    `toml:"batch_size" json:"batchSize"`
	IntervalSec    int    `toml:"interval_sec" json:"intervalSec"`
}

// DiskLensConfig 控制空间分析模块的规则源地址与 WSL 挂载过滤偏好
type DiskLensConfig struct {
	RulesFeedURL  string `toml:"rules_feed_url" json:"rulesFeedUrl,omitempty"`
	ExcludeWSLMnt bool   `toml:"exclude_wsl_mnt" json:"excludeWslMnt"`
}

// RelayDirConfig 控制新手快速引导内置中转站目录的在线同步地址
type RelayDirConfig struct {
	FeedURL string `toml:"feed_url" json:"feedUrl,omitempty"`
}

// SSHConfig 控制内置 SSH 客户端连接默认值、终端外观交互与底部 MobaXterm 风格实时监控条
type SSHConfig struct {
	Configured            bool    `toml:"configured" json:"configured,omitempty"`
	FontSize              float32 `toml:"font_size" json:"fontSize,omitempty"`
	ThemePreset           string  `toml:"theme_preset" json:"themePreset,omitempty"`
	CursorStyle           string  `toml:"cursor_style" json:"cursorStyle,omitempty"`
	CursorBlink           bool    `toml:"cursor_blink" json:"cursorBlink"`
	ScrollbackLines       int     `toml:"scrollback_lines" json:"scrollbackLines,omitempty"`
	TermType              string  `toml:"term_type" json:"termType,omitempty"`
	CopyOnSelect          bool    `toml:"copy_on_select" json:"copyOnSelect"`
	RightClickPaste       bool    `toml:"right_click_paste" json:"rightClickPaste"`
	BackspaceMode         string  `toml:"backspace_mode" json:"backspaceMode,omitempty"`
	ConnectTimeoutSec     int     `toml:"connect_timeout_sec" json:"connectTimeoutSec,omitempty"`
	KeepAliveSec          int     `toml:"keep_alive_sec" json:"keepAliveSec"`
	AutoReconnect         bool    `toml:"auto_reconnect" json:"autoReconnect"`
	LogHighlightEnabled   bool    `toml:"log_highlight_enabled" json:"logHighlightEnabled"`
	ConfirmUnknownHostKey bool    `toml:"confirm_unknown_host_key" json:"confirmUnknownHostKey"`
	DangerGuardMode       string  `toml:"danger_guard_mode" json:"dangerGuardMode,omitempty"` // prod_and_broadcast | all | off
	AutoRecordLog         bool    `toml:"auto_record_log" json:"autoRecordLog"`
	LogDir                string  `toml:"log_dir" json:"logDir,omitempty"`
	AutoFollowSFTP        bool    `toml:"auto_follow_sftp" json:"autoFollowSftp"`
	AutoSyncRemoteAgents  bool    `toml:"auto_sync_remote_agents" json:"autoSyncRemoteAgents"`
	BottomMonitorEnabled  bool    `toml:"bottom_monitor_enabled" json:"bottomMonitorEnabled"`
	MonitorIntervalSec    int     `toml:"monitor_interval_sec" json:"monitorIntervalSec,omitempty"`
	TreeSortMode          string  `toml:"tree_sort_mode" json:"treeSortMode,omitempty"` // manual | name_asc | name_desc | recent | online
	WatchLocalSSHConfig   bool    `toml:"watch_local_ssh_config" json:"watchLocalSshConfig"`
	SharedSessionsPath    string  `toml:"shared_sessions_path" json:"sharedSessionsPath,omitempty"`
	ShowLineTimestamps    bool    `toml:"show_line_timestamps" json:"showLineTimestamps"`
	HighlightProfile      string  `toml:"highlight_profile" json:"highlightProfile,omitempty"` // general | nginx | k8s | dev | sql | network
	WordSeparators        string  `toml:"word_separators" json:"wordSeparators,omitempty"`
	ConfirmMultilinePaste bool    `toml:"confirm_multiline_paste" json:"confirmMultilinePaste"`
	MiddleClickPaste      bool    `toml:"middle_click_paste" json:"middleClickPaste"`
	SFTPConflictPolicy    string  `toml:"sftp_conflict_policy" json:"sftpConflictPolicy,omitempty"` // overwrite | skip | rename | overwrite_newer
	SFTPResumeEnabled     bool    `toml:"sftp_resume_enabled" json:"sftpResumeEnabled"`
	SFTPPackSmallFiles    bool    `toml:"sftp_pack_small_files" json:"sftpPackSmallFiles"`
	SFTPExternalEditor    string  `toml:"sftp_external_editor" json:"sftpExternalEditor,omitempty"`
	IndexLogsToFTS        bool    `toml:"index_logs_to_fts" json:"indexLogsToFts"`
	ExtV2Initialized      bool    `toml:"ext_v2_initialized" json:"extV2Initialized,omitempty"`
}

// DefaultSSHConfig 返回高性能、零干扰的 SSH 终端与监控默认配置
func DefaultSSHConfig() SSHConfig {
	return SSHConfig{
		Configured:            true,
		FontSize:              DefaultTerminalFontSize,
		ThemePreset:           "auto",
		CursorStyle:           "block",
		CursorBlink:           true,
		ScrollbackLines:       10000,
		TermType:              "xterm-256color",
		CopyOnSelect:          false,
		RightClickPaste:       true,
		BackspaceMode:         "del",
		ConnectTimeoutSec:     15,
		KeepAliveSec:          30,
		AutoReconnect:         true,
		LogHighlightEnabled:   true,
		ConfirmUnknownHostKey: false,
		DangerGuardMode:       "prod_and_broadcast",
		AutoRecordLog:         false,
		LogDir:                "",
		AutoFollowSFTP:        true,
		AutoSyncRemoteAgents:  false,
		BottomMonitorEnabled:  true,
		MonitorIntervalSec:    2,
		TreeSortMode:          "manual",
		WatchLocalSSHConfig:   true,
		SharedSessionsPath:    "",
		ShowLineTimestamps:    false,
		HighlightProfile:      "general",
		WordSeparators:        " \t\"'()[]{}<>,;=",
		ConfirmMultilinePaste: true,
		MiddleClickPaste:      true,
		SFTPConflictPolicy:    "overwrite",
		SFTPResumeEnabled:     true,
		SFTPPackSmallFiles:    true,
		SFTPExternalEditor:    "",
		IndexLogsToFTS:        true,
		ExtV2Initialized:      true,
	}
}

// WebDAVSyncConfig 控制配置加密云同步（WebDAV）参数，密码统一由 secretvault 托管
type WebDAVSyncConfig struct {
	Enabled    bool   `toml:"enabled" json:"enabled,omitempty"`
	URL        string `toml:"url" json:"url,omitempty"`
	Username   string `toml:"username" json:"username,omitempty"`
	RemotePath string `toml:"remote_path" json:"remotePath,omitempty"`
}

// 系统防休眠模式与 MCP 服务默认监听地址常量
const (
	AwakeModeOff               = "off"
	AwakeModeSmart             = "smart"
	AwakeModeAlways            = "always"
	DefaultMCPServerListenAddr = "127.0.0.1:18788"
	DefaultUpdaterGitHubRepo   = "SunSeekerX/agent_deck"
	DefaultUpdaterFeedURL      = "https://ossacc.itssx.com/releases/agent_deck/update-windows-amd64.json"
)

// Config 为 AgentDeck 应用自身持久化配置（存放在 <DataRoot>/config/config.toml）
type Config struct {
	Language             string                    `toml:"language"`
	TimeZone             string                    `toml:"timezone"`
	Theme                string                    `toml:"theme"`
	ThemePreset          string                    `toml:"theme_preset"`
	ThemeBrightness      int                       `toml:"theme_brightness"`
	UIScale              int                       `toml:"ui_scale"`
	FontSize             int                       `toml:"font_size"`
	EditorFontSize       int                       `toml:"editor_font_size"`
	EditorMinimap        *bool                     `toml:"editor_minimap,omitempty"`
	FontWeight           int                       `toml:"font_weight"`
	FontStyle            string                    `toml:"font_style"`
	CustomFontFamily     string                    `toml:"custom_font_family"`
	MonoFontFamily       string                    `toml:"mono_font_family"`
	MonoFontWeight       int                       `toml:"mono_font_weight"`
	WindowWidth          int                       `toml:"window_width"`
	WindowHeight         int                       `toml:"window_height"`
	StartMaximized       bool                      `toml:"start_maximized"`
	RememberWindowBounds bool                      `toml:"remember_window_bounds"`
	LastWindowWidth      int                       `toml:"last_window_width,omitempty"`
	LastWindowHeight     int                       `toml:"last_window_height,omitempty"`
	LastWindowX          int                       `toml:"last_window_x,omitempty"`
	LastWindowY          int                       `toml:"last_window_y,omitempty"`
	HasLastWindowPos     bool                      `toml:"has_last_window_pos,omitempty"`
	LastWindowMaximized  bool                      `toml:"last_window_maximized,omitempty"`
	ViewMode             string                    `toml:"view_mode"`
	SidebarCollapsed     bool                      `toml:"sidebar_collapsed"`
	SidebarMode          string                    `toml:"sidebar_mode"`    // console | workspace
	SettingsLayout       string                    `toml:"settings_layout"` // page | drawer
	FileIconTheme        string                    `toml:"file_icon_theme"` // material | catppuccin
	UserRole             string                    `toml:"user_role"`       // "" | ai_coder | config_manager | devops_ssh | explorer
	OnboardingDone       bool                      `toml:"onboarding_done"` // 是否已完成或跳过首次角色选择
	IncludeWSL           bool                      `toml:"include_wsl"`
	EnableTray           bool                      `toml:"enable_tray"`
	CloseToTray            bool                      `toml:"close_to_tray"`
	PrivacyMask            bool                      `toml:"privacy_mask"`
	PrivacyMaskInitialized bool                      `toml:"privacy_mask_initialized,omitempty"`
	AutoStartOnLogin       bool                      `toml:"auto_start_on_login"`
	NotifyDesktop        bool                      `toml:"notify_desktop"`
	AwakeMode            string                    `toml:"awake_mode"` // off | smart | always
	WorktreeCopyEnv      bool                      `toml:"worktree_copy_env"`
	WorktreePortOffset   bool                      `toml:"worktree_port_offset"`
	MCPServerEnabled      bool                      `toml:"mcp_server_enabled"`
	MCPServerListenAddr   string                    `toml:"mcp_server_listen_addr"`
	MCPServerAuthToken    string                    `toml:"mcp_server_auth_token,omitempty"`
	SecurityAdvisoriesURL string                    `toml:"security_advisories_url,omitempty"`
	BudgetDailyUSD       float64                   `toml:"budget_daily_usd"`
	BudgetMonthlyUSD     float64                   `toml:"budget_monthly_usd"`
	GlobalShortcut       string                    `toml:"global_shortcut"`
	MaxSnapshots         int                       `toml:"max_snapshots"`
	WatchIntervalSec     int                       `toml:"watch_interval_sec"`
	TerminalProfile      string                    `toml:"terminal_profile"` // embedded | auto | wt | pwsh | cmd
	ActiveModule         string                    `toml:"active_module"`
	AgentPathOverrides   map[string]string         `toml:"agent_path_overrides"`
	EnvScanDirs          []string                  `toml:"env_scan_dirs,omitempty"`
	EnvProjectDirs       []string                  `toml:"env_project_dirs,omitempty"`
	IgnoredDoctorEnvVars []string                  `toml:"ignored_doctor_env_vars,omitempty"`
	Terminal             TerminalConfig            `toml:"terminal"`
	Editor               EditorConfig              `toml:"editor"`
	Gateway              GatewayConfig             `toml:"gateway"`
	Storage              StorageConfig             `toml:"storage"`
	Logging              LoggingConfig             `toml:"logging"`
	Updater              UpdaterConfig             `toml:"updater"`
	Telemetry            TelemetryConfig           `toml:"telemetry"`
	DiskLens             DiskLensConfig            `toml:"disk_lens"`
	RelayDir             RelayDirConfig            `toml:"relay_dir"`
	SSH                  SSHConfig                 `toml:"ssh"`
	WebDAVSync           WebDAVSyncConfig          `toml:"webdav_sync"`
	Profiles             []ProviderProfile         `toml:"profiles"`
	MCPServers           []MCPServerConfig         `toml:"mcp_servers"`
	CustomConfigs        []CustomConfigEntry       `toml:"custom_configs"`
	RemoteTargets        []RemoteTargetConfig      `toml:"remote_targets"`
	Modules              map[string]map[string]any `toml:"modules,omitempty" json:"modules,omitempty"`
}

// DefaultConfig 返回符合护眼、高效与安全策略的默认应用配置
func DefaultConfig() Config {
	return Config{
		Language:             "auto",
		TimeZone:             "local",
		Theme:                string(AppearanceSystem),
		ThemePreset:          "default",
		ThemeBrightness:      DefaultThemeBrightness,
		UIScale:              DefaultUIScale,
		FontSize:             DefaultFontSize,
		EditorFontSize:       DefaultEditorFontSize,
		FontWeight:           DefaultFontWeight,
		FontStyle:            string(FontRounded),
		CustomFontFamily:     "",
		MonoFontFamily:       "",
		MonoFontWeight:       DefaultFontWeight,
		WindowWidth:          DefaultWindowWidth,
		WindowHeight:         DefaultWindowHeight,
		StartMaximized:       false,
		RememberWindowBounds: true,
		ViewMode:             string(ViewGrid),
		SidebarCollapsed:     false,
		SidebarMode:          "console",
		SettingsLayout:       SettingsLayoutPage,
		FileIconTheme:        "material",
		IncludeWSL:           true,
		EnableTray:           true,
		CloseToTray:            true,
		PrivacyMask:            true,
		PrivacyMaskInitialized: true,
		AutoStartOnLogin:       false,
		NotifyDesktop:        true,
		AwakeMode:            AwakeModeSmart,
		WorktreeCopyEnv:      true,
		WorktreePortOffset:   false,
		MCPServerEnabled:     false,
		MCPServerListenAddr:  DefaultMCPServerListenAddr,
		BudgetDailyUSD:       0,
		BudgetMonthlyUSD:     0,
		GlobalShortcut:       "",
		MaxSnapshots:         30,
		WatchIntervalSec:     4,
		TerminalProfile:      "embedded",
		ActiveModule:         "agents",
		AgentPathOverrides:   map[string]string{},
		Terminal: TerminalConfig{
			ThemeMode:            "auto",
			ThemePreset:          "auto",
			LightThemePreset:     "auto",
			DarkThemePreset:      "auto",
			FontFamily:           "Maple Mono NF CN",
			FallbackFonts:        "Cascadia Code, Consolas, Microsoft YaHei UI, monospace",
			FontSize:             DefaultTerminalFontSize,
			FontWeight:           400,
			LineHeight:           1.15,
			CellWidth:            1.00,
			DisableLigatures:     false,
			MinimumContrast:      3.5,
			CursorStyle:          "bar",
			CursorNoBlink:        false,
			PaddingPreset:        "comfortable",
			CopyOnSelect:         false,
			RightClickAction:     "menu",
			SidebarCollapsed:     false,
			ShowSidebar:          true,
			SidebarShowGroups:    false,
			SidebarWidth:         252,
			ServiceDrawerPercent: 34,
			DefaultAgentPreset:   "agy",
			FocusMode:              false,
			ReuseWTWindow:          true,
			KeybindingsInitialized: true,
			Keybindings:            DefaultTerminalKeybindings(),
			SessionRestoreMode:     "layout_and_content",
			CloseOnExit:            "never",
			MultiLinePasteWarn:     "automatic",
			SafeURISchemes:         []string{"http", "https", "mailto"},
			ShaderPreset:           "none",
			WindowVibrancy:         "none",
			BackgroundOpacity:      100,
			BackgroundImageOpacity: 0.22,
			BackgroundImageStretch: "cover",
			QuakeHeightPercent:     50,
			ScrollMultiplier:       1.0,
			ClipboardReadMode:      "ask",
			ScrollbarMode:          "always",
			ScrollbarWidth:         10,
			ScrollbarStyle:         "rounded",
			ScrollbarTrack:         "auto",
		},
		Editor: DefaultEditorConfig(),
		Gateway: GatewayConfig{
			Enabled:            false,
			ListenAddr:         "127.0.0.1:18787",
			DefaultTimeoutSec:  180,
			EnableFailover:     true,
			LogBodies:          false,
			OAuthPoolEnabled:   false,
			BreakerThreshold:   3,
			BreakerCooldownSec: 30,
			LoopGuardEnabled:   false,
			LoopMaxRepeats:     8,
			LoopMaxRPM:         60,
			LoopBurstTokens:    250000,
			RelayLeakGuard:     "warn",
			AgentModes:         map[string]string{},
			DirectBackups:      map[string]DirectEndpointBackup{},
			ModelRoutes:        map[string]string{},
			AgentModelMaps:     map[string]map[string]string{},
		},
		Storage: StorageConfig{
			HotCacheMB:        64,
			ArchiveAfterDays:  30,
			MaxBackups:        10,
			EnableZvec:        true,
			EnableDetailCache: true,
		},
		Logging: DefaultLoggingConfig(),
		Updater: UpdaterConfig{
			AutoCheck:           true,
			Channel:             "stable",
			GitHubRepo:          DefaultUpdaterGitHubRepo,
			FeedURL:             DefaultUpdaterFeedURL,
			BackupBeforeUpgrade: true,
		},
		Telemetry: TelemetryConfig{
			Enabled:       true,
			UploadEnabled: false,
			BatchSize:     200,
			IntervalSec:   300,
		},
		DiskLens: DiskLensConfig{
			ExcludeWSLMnt: true,
		},
		SSH: DefaultSSHConfig(),
	}
}

// ParseAppearance 解析外观模式，兼容简写与大小写
func ParseAppearance(raw string) AppearanceMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "light", "day":
		return AppearanceLight
	case "dark", "night":
		return AppearanceDark
	default:
		return AppearanceSystem
	}
}

// Appearance 返回规范化的外观模式
func (c Config) Appearance() AppearanceMode {
	return ParseAppearance(c.Theme)
}

// NormalizedThemePreset 返回规范化的主题风格预设 ID（兼容 llysc 驼峰与连字符别名）
func (c Config) NormalizedThemePreset() string {
	switch strings.ToLower(strings.TrimSpace(c.ThemePreset)) {
	case "", "soft", "obsidian":
		return "default"
	case "neonhk", "neon-hk":
		return "neon_hk"
	case "liquidglass", "liquid-glass":
		return "liquid_glass"
	default:
		return strings.ToLower(strings.TrimSpace(c.ThemePreset))
	}
}

// ClampThemeBrightness 将主题亮度百分比收敛到可读安全区间 [70, 130]
func ClampThemeBrightness(v int) int {
	if v <= 0 {
		return DefaultThemeBrightness
	}
	if v < MinThemeBrightness {
		return MinThemeBrightness
	}
	if v > MaxThemeBrightness {
		return MaxThemeBrightness
	}
	return v
}

// 偏好设置展示形态常量：默认主内容区展示，可配置切回右侧抽屉
const (
	SettingsLayoutPage   = "page"
	SettingsLayoutDrawer = "drawer"
)

// NormalizedSettingsLayout 返回规范化的偏好设置展示形态（"page" 或 "drawer"，默认 "page"）
func (c Config) NormalizedSettingsLayout() string {
	if strings.EqualFold(strings.TrimSpace(c.SettingsLayout), SettingsLayoutDrawer) {
		return SettingsLayoutDrawer
	}
	return SettingsLayoutPage
}

// EffectiveThemeBrightness 返回规范化的主题亮度百分比（70..130，默认 100）
func (c Config) EffectiveThemeBrightness() int {
	return ClampThemeBrightness(c.ThemeBrightness)
}

// ClampUIScale 将界面显示缩放百分比限制在 [75, 150] 内
func ClampUIScale(v int) int {
	if v <= 0 {
		return DefaultUIScale
	}
	if v < MinUIScale {
		return MinUIScale
	}
	if v > MaxUIScale {
		return MaxUIScale
	}
	return v
}

// EffectiveUIScale 返回规范化的显示缩放百分比（75..150，默认 100）
func (c Config) EffectiveUIScale() int {
	return ClampUIScale(c.UIScale)
}

// EffectiveUIScaleFactor 返回传给 MyGo ui.Context.SetZoom 的缩放倍率（0.75..1.50）
func (c Config) EffectiveUIScaleFactor() float32 {
	return float32(c.EffectiveUIScale()) / 100.0
}

// ClampFontSize 将界面基准字号限制在 [11, 20] px 内
func ClampFontSize(v int) int {
	if v <= 0 {
		return DefaultFontSize
	}
	if v < MinFontSize {
		return MinFontSize
	}
	if v > MaxFontSize {
		return MaxFontSize
	}
	return v
}

// EffectiveFontSize 返回规范化的界面基准字号（11..20px，默认 14）
func (c Config) EffectiveFontSize() int {
	return ClampFontSize(c.FontSize)
}

// EffectiveFontScale 返回相对默认 14px 字号的等比缩放系数
func (c Config) EffectiveFontScale() float32 {
	return float32(c.EffectiveFontSize()) / float32(DefaultFontSize)
}

// ClampEditorFontSize 将文本/代码编辑器字号限制在 [10, 28] px 内
func ClampEditorFontSize(v int) int {
	if v <= 0 {
		return DefaultEditorFontSize
	}
	if v < MinEditorFontSize {
		return MinEditorFontSize
	}
	if v > MaxEditorFontSize {
		return MaxEditorFontSize
	}
	return v
}

// EffectiveEditorFontSize 返回规范化的编辑器字号（10..28px，默认 13）
func (c Config) EffectiveEditorFontSize() int {
	return ClampEditorFontSize(c.EditorFontSize)
}

// EditorMinimapEnabled 返回编辑器右侧文件小地图是否启用（未配置时默认开启）
func (c Config) EditorMinimapEnabled() bool {
	if c.EditorMinimap == nil {
		return true
	}
	return *c.EditorMinimap
}

// SetEditorMinimapEnabled 显式设置编辑器文件小地图开关
func (c *Config) SetEditorMinimapEnabled(v bool) {
	b := v
	c.EditorMinimap = &b
}

// SetPrivacyMask 显式设置全局隐私保护（截图安全打码）开关并标记已初始化。
func (c *Config) SetPrivacyMask(v bool) {
	c.PrivacyMask = v
	c.PrivacyMaskInitialized = true
}

// ClampFontWeight 将字重限制在 DirectWrite/OpenType 标准区间 [100, 900] 内（未设置时返回默认 400）
func ClampFontWeight(v int) int {
	if v <= 0 {
		return DefaultFontWeight
	}
	if v < MinFontWeight {
		return MinFontWeight
	}
	if v > MaxFontWeight {
		return MaxFontWeight
	}
	return v
}

// EffectiveFontWeight 返回规范化的界面基准字重（100..900，默认 400）
func (c Config) EffectiveFontWeight() int {
	return ClampFontWeight(c.FontWeight)
}

// EffectiveMonoFontWeight 返回规范化的代码与等宽显示字重（100..900，默认 400）
func (c Config) EffectiveMonoFontWeight() int {
	return ClampFontWeight(c.MonoFontWeight)
}

// ClampWindowSize 将启动窗口宽高限制在安全可用范围内
func ClampWindowSize(w, h int) (int, int) {
	if w <= 0 {
		w = DefaultWindowWidth
	} else if w < MinWindowWidth {
		w = MinWindowWidth
	} else if w > MaxWindowWidth {
		w = MaxWindowWidth
	}
	if h <= 0 {
		h = DefaultWindowHeight
	} else if h < MinWindowHeight {
		h = MinWindowHeight
	} else if h > MaxWindowHeight {
		h = MaxWindowHeight
	}
	return w, h
}

// EffectiveWindowWidth 返回规范化的启动窗口宽度（DIP）
func (c Config) EffectiveWindowWidth() int {
	w, _ := ClampWindowSize(c.WindowWidth, c.WindowHeight)
	return w
}

// EffectiveWindowHeight 返回规范化的启动窗口高度（DIP）
func (c Config) EffectiveWindowHeight() int {
	_, h := ClampWindowSize(c.WindowWidth, c.WindowHeight)
	return h
}

// EffectiveMinWindowSize 返回在给定界面缩放百分比下保证首页、顶栏与筛选区不发生错位的最小窗口尺寸（DIP）。
// 缩放高于 100% 时按比例温和抬升下限（上限封顶 1440×900，再由调用方按当前显示器工作区裁剪）。
func EffectiveMinWindowSize(uiScale int) (int, int) {
	scale := ClampUIScale(uiScale)
	if scale <= DefaultUIScale {
		return MinWindowWidth, MinWindowHeight
	}
	w := int(math.Round(float64(MinWindowWidth) * float64(scale) / 100.0))
	h := int(math.Round(float64(MinWindowHeight) * float64(scale) / 100.0))
	if w > 1440 {
		w = 1440
	}
	if h > 900 {
		h = 900
	}
	if w < MinWindowWidth {
		w = MinWindowWidth
	}
	if h < MinWindowHeight {
		h = MinWindowHeight
	}
	return w, h
}

// EffectiveStartupWindowBounds 返回最终用于创建主窗口的启动尺寸、位置与最大化状态：
// 开启 RememberWindowBounds 且存在已记录尺寸时优先还原上次关闭状态（过小历史尺寸自动向上夹紧至最小安全下限），否则严格使用预设启动尺寸。
func (c Config) EffectiveStartupWindowBounds() (width, height, x, y int, hasPos bool, maximized bool) {
	minW, minH := EffectiveMinWindowSize(c.EffectiveUIScale())
	enforceMin := func(w, h int) (int, int) {
		w, h = ClampWindowSize(w, h)
		if w < minW {
			w = minW
		}
		if h < minH {
			h = minH
		}
		return w, h
	}
	if c.RememberWindowBounds && (c.LastWindowMaximized || (c.LastWindowWidth > 0 && c.LastWindowHeight > 0)) {
		w, h := enforceMin(c.LastWindowWidth, c.LastWindowHeight)
		if c.LastWindowWidth <= 0 || c.LastWindowHeight <= 0 {
			w, h = enforceMin(c.WindowWidth, c.WindowHeight)
		}
		return w, h, c.LastWindowX, c.LastWindowY, c.HasLastWindowPos, c.LastWindowMaximized
	}
	w, h := enforceMin(c.WindowWidth, c.WindowHeight)
	return w, h, 0, 0, false, c.StartMaximized
}

// Clone 深拷贝 Config 中的全部嵌套 map 与 slice，确保后台异步落盘快照与 UI 可变状态完全隔离。
func (c Config) Clone() Config {
	out := c
	if c.AgentPathOverrides != nil {
		out.AgentPathOverrides = make(map[string]string, len(c.AgentPathOverrides))
		for k, v := range c.AgentPathOverrides {
			out.AgentPathOverrides[k] = v
		}
	}
	if c.EnvScanDirs != nil {
		out.EnvScanDirs = append([]string(nil), c.EnvScanDirs...)
	}
	if c.EnvProjectDirs != nil {
		out.EnvProjectDirs = append([]string(nil), c.EnvProjectDirs...)
	}
	if c.IgnoredDoctorEnvVars != nil {
		out.IgnoredDoctorEnvVars = append([]string(nil), c.IgnoredDoctorEnvVars...)
	}
	if c.Terminal.Keybindings != nil {
		out.Terminal.Keybindings = make([]TerminalKeybinding, len(c.Terminal.Keybindings))
		for i, kb := range c.Terminal.Keybindings {
			ckb := kb
			if kb.Actions != nil {
				ckb.Actions = append([]string(nil), kb.Actions...)
			}
			out.Terminal.Keybindings[i] = ckb
		}
	}
	if c.Terminal.SafeURISchemes != nil {
		out.Terminal.SafeURISchemes = append([]string(nil), c.Terminal.SafeURISchemes...)
	}
	if c.Terminal.BellSounds != nil {
		out.Terminal.BellSounds = append([]string(nil), c.Terminal.BellSounds...)
	}
	if c.Gateway.OAuthPoolAgents != nil {
		out.Gateway.OAuthPoolAgents = append([]string(nil), c.Gateway.OAuthPoolAgents...)
	}
	if c.Gateway.AllowedOrigins != nil {
		out.Gateway.AllowedOrigins = append([]string(nil), c.Gateway.AllowedOrigins...)
	}
	if c.Gateway.AgentModes != nil {
		out.Gateway.AgentModes = make(map[string]string, len(c.Gateway.AgentModes))
		for k, v := range c.Gateway.AgentModes {
			out.Gateway.AgentModes[k] = v
		}
	}
	if c.Gateway.DirectBackups != nil {
		out.Gateway.DirectBackups = make(map[string]DirectEndpointBackup, len(c.Gateway.DirectBackups))
		for k, v := range c.Gateway.DirectBackups {
			out.Gateway.DirectBackups[k] = v
		}
	}
	if c.Gateway.ModelRoutes != nil {
		out.Gateway.ModelRoutes = make(map[string]string, len(c.Gateway.ModelRoutes))
		for k, v := range c.Gateway.ModelRoutes {
			out.Gateway.ModelRoutes[k] = v
		}
	}
	if c.Gateway.AgentModelMaps != nil {
		out.Gateway.AgentModelMaps = make(map[string]map[string]string, len(c.Gateway.AgentModelMaps))
		for ak, rules := range c.Gateway.AgentModelMaps {
			cp := make(map[string]string, len(rules))
			for mk, mv := range rules {
				cp[mk] = mv
			}
			out.Gateway.AgentModelMaps[ak] = cp
		}
	}
	if c.Gateway.Upstreams != nil {
		out.Gateway.Upstreams = make([]GatewayUpstream, len(c.Gateway.Upstreams))
		for i, u := range c.Gateway.Upstreams {
			cu := u
			if u.Models != nil {
				cu.Models = append([]string(nil), u.Models...)
			}
			if u.ModelMap != nil {
				cu.ModelMap = make(map[string]string, len(u.ModelMap))
				for k, v := range u.ModelMap {
					cu.ModelMap[k] = v
				}
			}
			if u.ExtraHeaders != nil {
				cu.ExtraHeaders = make(map[string]string, len(u.ExtraHeaders))
				for k, v := range u.ExtraHeaders {
					cu.ExtraHeaders[k] = v
				}
			}
			out.Gateway.Upstreams[i] = cu
		}
	}
	if c.Profiles != nil {
		out.Profiles = make([]ProviderProfile, len(c.Profiles))
		for i, pr := range c.Profiles {
			cp := pr
			if pr.Env != nil {
				cp.Env = make(map[string]string, len(pr.Env))
				for k, v := range pr.Env {
					cp.Env[k] = v
				}
			}
			out.Profiles[i] = cp
		}
	}
	out.MCPServers = CloneMCPServers(c.MCPServers)
	if c.CustomConfigs != nil {
		out.CustomConfigs = append([]CustomConfigEntry(nil), c.CustomConfigs...)
	}
	if c.RemoteTargets != nil {
		out.RemoteTargets = make([]RemoteTargetConfig, len(c.RemoteTargets))
		for i, rt := range c.RemoteTargets {
			cr := rt
			if rt.Tags != nil {
				cr.Tags = append([]string(nil), rt.Tags...)
			}
			out.RemoteTargets[i] = cr
		}
	}
	if c.Modules != nil {
		out.Modules = cloneModuleSections(c.Modules)
	}
	return out
}

// CloneMCPServers 深拷贝 MCP 服务器配置切片及其内部 Args/Env/Headers/EnabledAgents 集合。
func CloneMCPServers(src []MCPServerConfig) []MCPServerConfig {
	if src == nil {
		return nil
	}
	out := make([]MCPServerConfig, len(src))
	for i, s := range src {
		cs := s
		if s.Args != nil {
			cs.Args = append([]string(nil), s.Args...)
		}
		if s.Env != nil {
			cs.Env = make(map[string]string, len(s.Env))
			for k, v := range s.Env {
				cs.Env[k] = v
			}
		}
		if s.Headers != nil {
			cs.Headers = make(map[string]string, len(s.Headers))
			for k, v := range s.Headers {
				cs.Headers[k] = v
			}
		}
		if s.EnabledAgents != nil {
			cs.EnabledAgents = make(map[string]bool, len(s.EnabledAgents))
			for k, v := range s.EnabledAgents {
				cs.EnabledAgents[k] = v
			}
		}
		out[i] = cs
	}
	return out
}

// NormalizedFontStyle 返回规范化的字体风格
func (c Config) NormalizedFontStyle() FontStyle {
	switch FontStyle(strings.ToLower(strings.TrimSpace(c.FontStyle))) {
	case FontGenSen:
		return FontGenSen
	case FontWenKai:
		return FontWenKai
	case FontHarmony:
		return FontHarmony
	case FontSarasa:
		return FontSarasa
	case FontPingFang:
		return FontPingFang
	case FontYaHei:
		return FontYaHei
	case FontSystem:
		return FontSystem
	default:
		return FontRounded
	}
}

// NormalizedViewMode 返回规范化的视图模式
func (c Config) NormalizedViewMode() ViewMode {
	if strings.EqualFold(strings.TrimSpace(c.ViewMode), string(ViewList)) {
		return ViewList
	}
	return ViewGrid
}

// EffectiveGatewayAddr 返回规范化的网关监听地址
func (c Config) EffectiveGatewayAddr() string {
	addr := strings.TrimSpace(c.Gateway.ListenAddr)
	if addr == "" {
		return "127.0.0.1:18787"
	}
	return addr
}

// EffectiveGatewayClientAddr 返回供本机 Agent 客户端连接的网关地址（将 0.0.0.0 / [::] 映射为 127.0.0.1）
func (c Config) EffectiveGatewayClientAddr() string {
	addr := c.EffectiveGatewayAddr()
	switch {
	case strings.HasPrefix(addr, "0.0.0.0:"):
		return "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	case strings.HasPrefix(addr, "[::]:"):
		return "127.0.0.1:" + strings.TrimPrefix(addr, "[::]:")
	case strings.HasPrefix(addr, ":::"):
		return "127.0.0.1:" + strings.TrimPrefix(addr, ":::")
	case strings.HasPrefix(addr, ":"):
		return "127.0.0.1" + addr
	default:
		return addr
	}
}

// IsGatewayExposedAddr 判断当前监听地址是否对外暴露（非本机回环地址）
func (c Config) IsGatewayExposedAddr() bool {
	addr := strings.ToLower(strings.TrimSpace(c.EffectiveGatewayAddr()))
	host := addr
	if strings.HasPrefix(addr, "[") {
		if idx := strings.IndexByte(addr, ']'); idx > 1 {
			host = addr[1:idx]
		}
	} else if idx := strings.LastIndexByte(addr, ':'); idx >= 0 {
		host = addr[:idx]
	}
	host = strings.TrimSpace(host)
	return host != "127.0.0.1" && host != "localhost" && host != "::1"
}

// EffectiveMaxSnapshots 返回单文件快照保留上限
func (c Config) EffectiveMaxSnapshots() int {
	if c.MaxSnapshots <= 0 {
		return 30
	}
	return c.MaxSnapshots
}

// NormalizedAwakeMode 返回规范化的防休眠策略（"off" | "smart" | "always"，默认 "smart"）
func (c Config) NormalizedAwakeMode() string {
	switch strings.ToLower(strings.TrimSpace(c.AwakeMode)) {
	case AwakeModeOff:
		return AwakeModeOff
	case AwakeModeAlways:
		return AwakeModeAlways
	default:
		return AwakeModeSmart
	}
}

// EffectiveMCPServerAddr 返回规范化的本地 MCP Server 监听地址
func (c Config) EffectiveMCPServerAddr() string {
	addr := strings.TrimSpace(c.MCPServerListenAddr)
	if addr == "" {
		return DefaultMCPServerListenAddr
	}
	return addr
}

// PreferEmbeddedTerminal 判断是否默认在软件内嵌原生终端打开会话与命令
func (c Config) PreferEmbeddedTerminal() bool {
	p := strings.ToLower(strings.TrimSpace(c.TerminalProfile))
	return p == "" || p == "auto" || p == "embedded"
}

// Normalized 确保 map/默认值完整，便于安全修改
func (c *Config) Normalize() {
	c.Language = c.NormalizedLanguage()
	c.TimeZone = c.NormalizedTimeZone()
	if !c.PrivacyMaskInitialized {
		c.PrivacyMask = true
		c.PrivacyMaskInitialized = true
	}
	if c.Theme == "" {
		c.Theme = string(AppearanceSystem)
	}
	c.ThemePreset = c.NormalizedThemePreset()
	c.ThemeBrightness = c.EffectiveThemeBrightness()
	c.UIScale = c.EffectiveUIScale()
	c.FontSize = c.EffectiveFontSize()
	c.EditorFontSize = c.EffectiveEditorFontSize()
	c.FontWeight = c.EffectiveFontWeight()
	c.MonoFontWeight = c.EffectiveMonoFontWeight()
	c.WindowWidth, c.WindowHeight = ClampWindowSize(c.WindowWidth, c.WindowHeight)
	c.CustomFontFamily = strings.TrimSpace(c.CustomFontFamily)
	c.MonoFontFamily = strings.TrimSpace(c.MonoFontFamily)
	if c.FontStyle == "" {
		c.FontStyle = string(FontRounded)
	}
	if c.ViewMode == "" {
		c.ViewMode = string(ViewGrid)
	}
	if c.MaxSnapshots <= 0 {
		c.MaxSnapshots = 30
	}
	if c.WatchIntervalSec <= 0 {
		c.WatchIntervalSec = 4
	}
	if c.TerminalProfile == "" {
		c.TerminalProfile = "embedded"
	}
	if c.ActiveModule == "" {
		c.ActiveModule = "agents"
	}
	if c.AgentPathOverrides == nil {
		c.AgentPathOverrides = map[string]string{}
	}
	if strings.TrimSpace(c.Terminal.ThemePreset) == "" {
		c.Terminal.ThemePreset = "auto"
	}
	tm := strings.ToLower(strings.TrimSpace(c.Terminal.ThemeMode))
	switch tm {
	case "auto", "dark", "light", "dual", "single":
		c.Terminal.ThemeMode = tm
	default:
		if strings.EqualFold(strings.TrimSpace(c.Terminal.ThemePreset), "auto") {
			c.Terminal.ThemeMode = "auto"
		} else {
			c.Terminal.ThemeMode = "single"
		}
	}
	if strings.TrimSpace(c.Terminal.LightThemePreset) == "" {
		c.Terminal.LightThemePreset = "auto:light"
	}
	if strings.TrimSpace(c.Terminal.DarkThemePreset) == "" {
		c.Terminal.DarkThemePreset = "auto:dark"
	}
	if strings.TrimSpace(c.Terminal.FontFamily) == "" {
		c.Terminal.FontFamily = "Maple Mono NF CN"
	}
	if strings.TrimSpace(c.Terminal.FallbackFonts) == "" {
		c.Terminal.FallbackFonts = "Cascadia Code, Consolas, Microsoft YaHei UI, monospace"
	}
	if c.Terminal.FontSize < 10 || c.Terminal.FontSize > 24 {
		c.Terminal.FontSize = DefaultTerminalFontSize
	}
	if c.Terminal.FontWeight < 100 || c.Terminal.FontWeight > 900 {
		c.Terminal.FontWeight = 400
	}
	if c.Terminal.LineHeight < 0.95 || c.Terminal.LineHeight > 1.80 {
		c.Terminal.LineHeight = 1.15
	}
	if c.Terminal.CellWidth < 0.90 || c.Terminal.CellWidth > 1.30 {
		c.Terminal.CellWidth = 1.00
	}
	if c.Terminal.MinimumContrast < 1.0 || c.Terminal.MinimumContrast > 21.0 {
		c.Terminal.MinimumContrast = 3.5
	}
	switch strings.ToLower(strings.TrimSpace(c.Terminal.CursorStyle)) {
	case "bar", "block", "underline":
		c.Terminal.CursorStyle = strings.ToLower(strings.TrimSpace(c.Terminal.CursorStyle))
	default:
		c.Terminal.CursorStyle = "bar"
	}
	switch strings.ToLower(strings.TrimSpace(c.Terminal.PaddingPreset)) {
	case "compact", "comfortable", "spacious":
		c.Terminal.PaddingPreset = strings.ToLower(strings.TrimSpace(c.Terminal.PaddingPreset))
	default:
		c.Terminal.PaddingPreset = "comfortable"
	}
	switch strings.ToLower(strings.TrimSpace(c.Terminal.RightClickAction)) {
	case "menu", "copy_or_paste", "paste":
		c.Terminal.RightClickAction = strings.ToLower(strings.TrimSpace(c.Terminal.RightClickAction))
	default:
		c.Terminal.RightClickAction = "menu"
	}
	if !c.Terminal.SidebarPrefSet && !c.Terminal.ShowSidebar {
		c.Terminal.ShowSidebar = true
		c.Terminal.SidebarCollapsed = false
	}
	if !c.Terminal.KeybindingsInitialized && len(c.Terminal.Keybindings) == 0 {
		c.Terminal.Keybindings = DefaultTerminalKeybindings()
		c.Terminal.KeybindingsInitialized = true
	} else if len(c.Terminal.Keybindings) > 0 {
		c.Terminal.KeybindingsInitialized = true
		cleaned := make([]TerminalKeybinding, 0, len(c.Terminal.Keybindings))
		for idx, kb := range c.Terminal.Keybindings {
			kb.ID = strings.TrimSpace(kb.ID)
			kb.Keys = strings.ToLower(strings.TrimSpace(kb.Keys))
			kb.Action = strings.ToLower(strings.TrimSpace(kb.Action))
			if kb.Keys == "" || kb.Action == "" {
				continue
			}
			if kb.ID == "" {
				kb.ID = fmt.Sprintf("kb_%d", idx+1)
			}
			// 自动升级旧版内置/WT 导入的 shift+enter -> \n 规则为智能换行 insert_newline，
			// 修复 Codex CLI（WSL 与 Windows 版）忽略裸 0x0a 无法换行的问题。
			if kb.Keys == "shift+enter" && kb.Action == "send_input" && (kb.Input == `\n` || kb.Input == "\n") &&
				(kb.ID == "builtin_shift_enter_newline" || strings.HasPrefix(strings.ToLower(kb.ID), "wt_") || strings.HasPrefix(strings.ToLower(kb.ID), "user.sendinput.")) {
				kb.Action = "insert_newline"
				kb.Input = ""
			}
			if len(kb.Actions) > 0 {
				var acts []string
				for _, a := range kb.Actions {
					if tr := strings.TrimSpace(a); tr != "" {
						acts = append(acts, tr)
					}
				}
				kb.Actions = acts
			}
			cleaned = append(cleaned, kb)
		}
		c.Terminal.Keybindings = cleaned
	}
	c.Terminal.SessionRestoreMode = c.Terminal.NormalizedSessionRestoreMode()
	c.Terminal.CloseOnExit = c.Terminal.NormalizedCloseOnExit()
	c.Terminal.MultiLinePasteWarn = c.Terminal.NormalizedMultiLinePasteWarn()
	c.Terminal.SafeURISchemes = c.Terminal.EffectiveSafeURISchemes()
	c.Terminal.ShaderPreset = c.Terminal.NormalizedShaderPreset()
	c.Terminal.WindowVibrancy = c.Terminal.NormalizedWindowVibrancy()
	c.Terminal.BackgroundOpacity = c.Terminal.EffectiveBackgroundOpacity()
	c.Terminal.BackgroundImagePath = strings.TrimSpace(c.Terminal.BackgroundImagePath)
	c.Terminal.BackgroundImageOpacity = c.Terminal.EffectiveBackgroundImageOpacity()
	c.Terminal.BackgroundImageStretch = c.Terminal.NormalizedBackgroundImageStretch()
	if len(c.Terminal.BellSounds) > 0 {
		var sounds []string
		for _, s := range c.Terminal.BellSounds {
			if tr := strings.TrimSpace(s); tr != "" {
				sounds = append(sounds, tr)
			}
		}
		c.Terminal.BellSounds = sounds
	}
	c.Terminal.QuakeShortcut = strings.TrimSpace(c.Terminal.QuakeShortcut)
	c.Terminal.QuakeHeightPercent = c.Terminal.EffectiveQuakeHeightPercent()
	c.Terminal.ScrollMultiplier = c.Terminal.EffectiveScrollMultiplier()
	c.Terminal.ClipboardReadMode = c.Terminal.NormalizedClipboardReadMode()
	c.Terminal.ScrollbarMode = c.Terminal.NormalizedScrollbarMode()
	c.Terminal.ScrollbarWidth = c.Terminal.EffectiveScrollbarWidth()
	c.Terminal.ScrollbarStyle = c.Terminal.NormalizedScrollbarStyle()
	c.Terminal.ScrollbarTrack = c.Terminal.NormalizedScrollbarTrack()
	if c.Terminal.SidebarWidth < 190 || c.Terminal.SidebarWidth > 420 {
		c.Terminal.SidebarWidth = 252
	}
	if !(c.Terminal.ServiceDrawerPercent > 0) {
		c.Terminal.ServiceDrawerPercent = 34
	} else if c.Terminal.ServiceDrawerPercent < 1 {
		c.Terminal.ServiceDrawerPercent = 1
	} else if c.Terminal.ServiceDrawerPercent > 99 {
		c.Terminal.ServiceDrawerPercent = 99
	}
	if strings.TrimSpace(c.Terminal.DefaultAgentPreset) == "" {
		c.Terminal.DefaultAgentPreset = "agy"
	}
	if c.Gateway.ListenAddr == "" {
		c.Gateway.ListenAddr = "127.0.0.1:18787"
	}
	if c.Gateway.DefaultTimeoutSec <= 0 {
		c.Gateway.DefaultTimeoutSec = 180
	}
	if c.Gateway.BreakerThreshold <= 0 {
		c.Gateway.BreakerThreshold = 3
	}
	if c.Gateway.BreakerCooldownSec <= 0 {
		c.Gateway.BreakerCooldownSec = 30
	}
	if c.Gateway.LoopMaxRepeats <= 0 {
		c.Gateway.LoopMaxRepeats = 8
	}
	if c.Gateway.LoopMaxRPM <= 0 {
		c.Gateway.LoopMaxRPM = 60
	}
	if c.Gateway.LoopBurstTokens <= 0 {
		c.Gateway.LoopBurstTokens = 250000
	}
	switch strings.ToLower(strings.TrimSpace(c.Gateway.RelayLeakGuard)) {
	case "warn", "redact", "block", "off":
		c.Gateway.RelayLeakGuard = strings.ToLower(strings.TrimSpace(c.Gateway.RelayLeakGuard))
	default:
		c.Gateway.RelayLeakGuard = "warn"
	}
	if len(c.Gateway.AllowedOrigins) > 0 {
		clean := make([]string, 0, len(c.Gateway.AllowedOrigins))
		for _, orig := range c.Gateway.AllowedOrigins {
			if t := strings.TrimSpace(orig); t != "" {
				clean = append(clean, t)
			}
		}
		c.Gateway.AllowedOrigins = clean
	}
	c.MCPServerAuthToken = strings.TrimSpace(c.MCPServerAuthToken)
	c.SecurityAdvisoriesURL = strings.TrimSpace(c.SecurityAdvisoriesURL)
	if c.Gateway.AgentModes == nil {
		c.Gateway.AgentModes = map[string]string{}
	}
	if c.Gateway.DirectBackups == nil {
		c.Gateway.DirectBackups = map[string]DirectEndpointBackup{}
	}
	if c.Gateway.ModelRoutes == nil {
		c.Gateway.ModelRoutes = map[string]string{}
	}
	if c.Gateway.AgentModelMaps == nil {
		c.Gateway.AgentModelMaps = map[string]map[string]string{}
	}
	if c.Storage.HotCacheMB < 16 || c.Storage.HotCacheMB > 1024 {
		c.Storage.HotCacheMB = 64
	}
	if c.Storage.ArchiveAfterDays <= 0 {
		c.Storage.ArchiveAfterDays = 30
	}
	if c.Storage.MaxBackups <= 0 {
		c.Storage.MaxBackups = 10
	}
	ch := strings.ToLower(strings.TrimSpace(c.Updater.Channel))
	if ch != "beta" {
		ch = "stable"
	}
	c.Updater.Channel = ch
	c.Updater.GitHubRepo = strings.TrimSpace(c.Updater.GitHubRepo)
	c.Updater.FeedURL = strings.TrimSpace(c.Updater.FeedURL)
	c.SidebarMode = c.NormalizedSidebarMode()
	c.FileIconTheme = c.NormalizedFileIconTheme()
	c.UserRole = c.NormalizedUserRole()
	c.Editor.Normalize()
	c.Telemetry.UploadEndpoint = strings.TrimSpace(c.Telemetry.UploadEndpoint)
	c.Telemetry.UploadToken = strings.TrimSpace(c.Telemetry.UploadToken)
	if c.Telemetry.BatchSize <= 0 || c.Telemetry.BatchSize > 1000 {
		c.Telemetry.BatchSize = 200
	}
	if c.Telemetry.IntervalSec < 30 || c.Telemetry.IntervalSec > 86400 {
		c.Telemetry.IntervalSec = 300
	}
	c.AwakeMode = c.NormalizedAwakeMode()
	c.MCPServerListenAddr = c.EffectiveMCPServerAddr()
	if c.BudgetDailyUSD < 0 {
		c.BudgetDailyUSD = 0
	}
	if c.BudgetMonthlyUSD < 0 {
		c.BudgetMonthlyUSD = 0
	}
	c.WebDAVSync.URL = strings.TrimSpace(c.WebDAVSync.URL)
	c.WebDAVSync.Username = strings.TrimSpace(c.WebDAVSync.Username)
	c.WebDAVSync.RemotePath = strings.TrimSpace(c.WebDAVSync.RemotePath)
	c.DiskLens.RulesFeedURL = strings.TrimSpace(c.DiskLens.RulesFeedURL)
	c.Logging.Normalize()
	c.SSH.Normalize()
}

// Normalize 规整 SSH 全局配置，确保老版本升级无缝继承最佳实践默认值
func (s *SSHConfig) Normalize() {
	if !s.Configured && s.FontSize == 0 && strings.TrimSpace(s.ThemePreset) == "" && strings.TrimSpace(s.TermType) == "" && s.ConnectTimeoutSec == 0 {
		*s = DefaultSSHConfig()
		return
	}
	s.Configured = true
	if s.FontSize < 10 || s.FontSize > 24 {
		s.FontSize = DefaultTerminalFontSize
	}
	switch strings.ToLower(strings.TrimSpace(s.ThemePreset)) {
	case "auto", "obsidian", "tokyonight", "dracula", "catppuccin", "light_slate":
		s.ThemePreset = strings.ToLower(strings.TrimSpace(s.ThemePreset))
	default:
		s.ThemePreset = "auto"
	}
	switch strings.ToLower(strings.TrimSpace(s.CursorStyle)) {
	case "block", "underline", "bar":
		s.CursorStyle = strings.ToLower(strings.TrimSpace(s.CursorStyle))
	default:
		s.CursorStyle = "block"
	}
	if s.ScrollbackLines < 1000 || s.ScrollbackLines > 200000 {
		s.ScrollbackLines = 10000
	}
	switch strings.TrimSpace(s.TermType) {
	case "xterm-256color", "xterm", "screen-256color", "vt100":
		s.TermType = strings.TrimSpace(s.TermType)
	default:
		s.TermType = "xterm-256color"
	}
	switch strings.ToLower(strings.TrimSpace(s.BackspaceMode)) {
	case "del", "ctrl_h":
		s.BackspaceMode = strings.ToLower(strings.TrimSpace(s.BackspaceMode))
	default:
		s.BackspaceMode = "del"
	}
	if s.ConnectTimeoutSec < 5 || s.ConnectTimeoutSec > 60 {
		s.ConnectTimeoutSec = 15
	}
	if s.KeepAliveSec < 0 || s.KeepAliveSec > 300 {
		s.KeepAliveSec = 30
	}
	if s.MonitorIntervalSec != 2 && s.MonitorIntervalSec != 3 && s.MonitorIntervalSec != 5 {
		s.MonitorIntervalSec = 2
	}
	switch strings.ToLower(strings.TrimSpace(s.DangerGuardMode)) {
	case "prod_and_broadcast", "all", "off":
		s.DangerGuardMode = strings.ToLower(strings.TrimSpace(s.DangerGuardMode))
	default:
		// 从旧版 SSHConfig 升级时同步开启推荐的自动重连、日志高亮与生产护栏默认值
		s.DangerGuardMode = "prod_and_broadcast"
		s.AutoReconnect = true
		s.LogHighlightEnabled = true
	}
	s.LogDir = strings.TrimSpace(s.LogDir)
	if !s.ExtV2Initialized {
		s.ExtV2Initialized = true
		s.WatchLocalSSHConfig = true
		s.ConfirmMultilinePaste = true
		s.MiddleClickPaste = true
		s.SFTPResumeEnabled = true
		s.SFTPPackSmallFiles = true
		s.IndexLogsToFTS = true
	}
	switch strings.ToLower(strings.TrimSpace(s.TreeSortMode)) {
	case "manual", "name_asc", "name_desc", "recent", "online":
		s.TreeSortMode = strings.ToLower(strings.TrimSpace(s.TreeSortMode))
	default:
		s.TreeSortMode = "manual"
	}
	switch strings.ToLower(strings.TrimSpace(s.HighlightProfile)) {
	case "general", "nginx", "k8s", "dev", "sql", "network":
		s.HighlightProfile = strings.ToLower(strings.TrimSpace(s.HighlightProfile))
	default:
		s.HighlightProfile = "general"
	}
	if s.WordSeparators == "" {
		s.WordSeparators = " \t\"'()[]{}<>,;="
	}
	switch strings.ToLower(strings.TrimSpace(s.SFTPConflictPolicy)) {
	case "overwrite", "skip", "rename", "overwrite_newer":
		s.SFTPConflictPolicy = strings.ToLower(strings.TrimSpace(s.SFTPConflictPolicy))
	default:
		s.SFTPConflictPolicy = "overwrite"
	}
	s.SharedSessionsPath = strings.TrimSpace(s.SharedSessionsPath)
	s.SFTPExternalEditor = strings.TrimSpace(s.SFTPExternalEditor)
}

// NormalizedSidebarMode 返回规范化的左侧栏主视角（"workspace" 代码工作台 | "console" 配置控制台）
func (c Config) NormalizedSidebarMode() string {
	if strings.EqualFold(strings.TrimSpace(c.SidebarMode), "workspace") {
		return "workspace"
	}
	return "console"
}

// NormalizedFileIconTheme 返回规范化的工作台文件/文件夹图标风格（"material" | "catppuccin"）
func (c Config) NormalizedFileIconTheme() string {
	if strings.EqualFold(strings.TrimSpace(c.FileIconTheme), "catppuccin") {
		return "catppuccin"
	}
	return "material"
}

// NormalizedUserRole 返回规范化的用户角色画像 ID（空表示未选择）
func (c Config) NormalizedUserRole() string {
	switch strings.ToLower(strings.TrimSpace(c.UserRole)) {
	case "ai_coder", "config_manager", "devops_ssh", "explorer":
		return strings.ToLower(strings.TrimSpace(c.UserRole))
	default:
		return ""
	}
}

// NormalizedLanguage 返回规范化的界面语言配置（"auto" 表示跟随操作系统语言）
func (c Config) NormalizedLanguage() string {
	s := strings.TrimSpace(c.Language)
	if s == "" || strings.EqualFold(s, "auto") || strings.EqualFold(s, "system") {
		return "auto"
	}
	return s
}

// NormalizedTimeZone 返回规范化的时区偏好（"local" | "Asia/Shanghai" | "UTC"）
func (c Config) NormalizedTimeZone() string {
	switch strings.ToLower(strings.TrimSpace(c.TimeZone)) {
	case "asia/shanghai", "beijing", "cst", "utc+8":
		return "Asia/Shanghai"
	case "utc", "gmt", "z":
		return "UTC"
	default:
		return "local"
	}
}

var beijingFixedLoc = time.FixedZone("CST", 8*3600)

// EffectiveLocation 返回当前时区设置对应的 *time.Location
func (c Config) EffectiveLocation() *time.Location {
	switch c.NormalizedTimeZone() {
	case "Asia/Shanghai":
		return beijingFixedLoc
	case "UTC":
		return time.UTC
	default:
		return time.Local
	}
}

// NowTimestamp 返回标准 RFC3339 时间戳字符串（UTC 落盘，展示时按用户时区配置格式化）
func NowTimestamp() string {
	return time.Now().UTC().Format(time.RFC3339)
}
