package contract

// Tier constants distinguishing core vs extended agent drivers.
const (
	TierCore     = 1
	TierExtended = 2
)

// AgentDriver is the minimal core interface every agent driver implements.
type AgentDriver interface {
	ID() string
	DisplayName() string
	Tier() int
}

// AliasProvider optionally declares alternative normalized IDs resolving to a driver
// (for example "grok" -> "grokbuild").
type AliasProvider interface {
	Aliases() []string
}

// FileRef provides a decoupled read-only view of a discovered configuration file.
type FileRef struct {
	Role     string
	RelPath  string
	AbsPath  string
	Format   string
	Exists   bool
	Primary  bool
	Editable bool
}

// AgentDescriptor carries decoupled environment and file context into driver capabilities.
type AgentDescriptor struct {
	ID                string
	Name              string
	Vendor            string
	Category          string
	Tier              int
	Protocol          string
	EnvID             string
	EnvKind           string
	HomeDir           string
	AppDataDir        string
	XDGConfigDir      string
	XDGDataDir        string
	PrimaryConfigPath string
	Files             []FileRef
}

// VisualConfigData carries visual configuration fields across the driver boundary.
type VisualConfigData struct {
	ReplaceProviderAuth  bool
	AutoCompactEdited    bool
	ContextWindowEdited  bool
	BaseURL              string
	APIKey               string
	Model                string
	FastModel            string
	SonnetModel          string
	OpusModel            string
	HaikuModel           string
	SubagentModel        string
	ReasoningModel       string
	ModelContextWindow   string
	AutoCompactThreshold string
	WireAPI              string
	AuthMode             string
	ExtraEnv             map[string]string
	GatewayActive        bool
}

// VisualConfigDriver handles custom agent visual configuration read and patch writes.
type VisualConfigDriver interface {
	AgentDriver
	ReadVisual(desc AgentDescriptor) (VisualConfigData, bool)
	ApplyVisual(desc AgentDescriptor, visual VisualConfigData, snapDir string, maxSnaps int) error
}

// AuthPolicyDriver declares official endpoints, auth modes, and environment credential keys.
type AuthPolicyDriver interface {
	AgentDriver
	DefaultOfficialAuthMode() string
	DefaultAPIKeyAuthMode() string
	OfficialEndpoints() []string
	EnvKeyNames() []string
	AuthHintKeys() []string
}

// ReleaseProbeKind identifies how an upstream official release endpoint is fetched and parsed.
type ReleaseProbeKind string

const (
	ReleaseProbePlainText ReleaseProbeKind = "plain_text"
	ReleaseProbeJSONField ReleaseProbeKind = "json_field"
	ReleaseProbeGitHub    ReleaseProbeKind = "github"
	ReleaseProbeNPM       ReleaseProbeKind = "npm"
	ReleaseProbePyPI      ReleaseProbeKind = "pypi"
)

// ReleaseSourceSpec declares one official upstream version feed (ordered by fallback priority).
type ReleaseSourceSpec struct {
	Kind         ReleaseProbeKind
	URL          string
	LinuxURL     string
	Package      string
	JSONField    string
	TagPrefix    string
	SourceLabel  string
	ReleaseURL   string
	OverrideKey  string
	LinuxOverKey string
}

// UpdateCommandSpec declares one official update channel command or download target.
type UpdateCommandSpec struct {
	Channel        string
	Label          string
	Command        string
	DownloadURL    string
	Platform       string // "" / "all" | "windows" | "wsl"
	DesktopOnly    bool
	CLIOnly        bool
	RequireDesktop bool
}

// ReleaseChannelSpec describes an agent's official version sources and channel-aware update commands.
type ReleaseChannelSpec struct {
	DefaultCLIChannel  string
	SkipDesktopRemote  bool
	DesktopSources     []ReleaseSourceSpec
	Sources            []ReleaseSourceSpec
	UpdateOptions      []UpdateCommandSpec
	UnavailableMessage string
}

// HasRemoteSources reports whether the spec has at least one official remote feed for the given track.
func (s ReleaseChannelSpec) HasRemoteSources(isDesktopOnly bool) bool {
	if isDesktopOnly && s.SkipDesktopRemote {
		return false
	}
	if isDesktopOnly && len(s.DesktopSources) > 0 {
		return true
	}
	return len(s.Sources) > 0
}

// VersionSourceDriver declares official release feeds and channel-aware update commands.
type VersionSourceDriver interface {
	AgentDriver
	ReleaseChannel() ReleaseChannelSpec
}

// WireProtocolDescriptor describes canonical wire protocol resolution rules for an agent.
type WireProtocolDescriptor struct {
	Code                 string
	Label                string
	WirePath             string
	FixedNative          bool
	AllowVendorRefine    bool
	AllowChatFallback    bool
	GatewayRelayFallback string
	SupportsInteractions bool
	DetectFromConfig     bool
}

// ProtocolProfileDriver declares supported protocols, gateway routing prefix, and wire protocol rules.
type ProtocolProfileDriver interface {
	AgentDriver
	PrimaryProtocol() string
	SupportedProtocols() []string
	GatewayPathPrefix() string
	WireProtocol() WireProtocolDescriptor
}

// OAuthProfileSlot describes one OAuth credential file captured alongside a config profile.
type OAuthProfileSlot struct {
	Role    string
	Label   string
	RelPath string
	BaseDir string // "home" | "xdg_data" | "xdg_config" | "appdata"
	Path    string // Actual file relative path when RelPath is a logical patch slot
	Format  string // "json" | "jsonc"
}

// OAuthAccountDriver declares OAuth credential paths, provider label, and profile capture slots.
type OAuthAccountDriver interface {
	AgentDriver
	OAuthCredentialFiles() []string
	OAuthProviderLabel() string
	ProfileOAuthSlots() []OAuthProfileSlot
}

// QuickstartProtocolRule defines how quickstart onboarding picks the wire protocol for a target.
type QuickstartProtocolRule string

const (
	QSProtocolDefault          QuickstartProtocolRule = ""
	QSProtocolFixed            QuickstartProtocolRule = "fixed"
	QSProtocolAnthropicOnURL   QuickstartProtocolRule = "anthropic_on_url"
	QSProtocolAnthropicNoV1    QuickstartProtocolRule = "anthropic_no_v1"
	QSProtocolAnthropicOrCodex QuickstartProtocolRule = "anthropic_or_codex"
)

// QuickstartProbeURLMode controls how Anthropic BaseURL is normalized for quickstart probing.
type QuickstartProbeURLMode string

const (
	QSProbeStripV1  QuickstartProbeURLMode = ""
	QSProbeKeepRaw  QuickstartProbeURLMode = "raw"
	QSProbeEnsureV1 QuickstartProbeURLMode = "ensure_v1"
)

// QuickstartPathSpec describes a static config path previewed before quickstart writes.
type QuickstartPathSpec struct {
	BaseDir           string // "home" | "xdg_config"
	RelPath           string
	RequireSyncVSCode bool
}

// QuickstartCapability declares quickstart onboarding defaults, protocol rules, and manual guidance.
type QuickstartCapability struct {
	Supported           bool
	ManualOnly          bool
	DefaultModel        string
	ProtocolRule        QuickstartProtocolRule
	FixedProtocol       string
	AnthropicProbeMode  QuickstartProbeURLMode
	ManualMenuPath      string
	ManualStaticSnippet string
	RuntimeAPIKeyEnvVar string
	CopilotBYOKEnv      bool
	PreviewPaths        []QuickstartPathSpec
}

// QuickstartMetaDriver declares quickstart onboarding metadata for an agent.
type QuickstartMetaDriver interface {
	AgentDriver
	QuickstartSpec() QuickstartCapability
}

// MCPFormatDriver declares an agent's MCP configuration file format and top-level container key.
type MCPFormatDriver interface {
	AgentDriver
	MCPConfigFormat() string
	MCPTopKey() string
}

// AutoCompactStorageKind describes where an agent persists its auto-compaction threshold.
type AutoCompactStorageKind string

const (
	AutoCompactStorageEnv        AutoCompactStorageKind = "env"
	AutoCompactStorageConfigFile AutoCompactStorageKind = "config_file"
)

// AutoCompactPreset defines one recommended preset tier for an agent's auto-compaction threshold.
type AutoCompactPreset struct {
	ID          string
	Value       string
	LabelKey    string
	HintKey     string
	Recommended bool
}

// AutoCompactSpec declares official auto-compaction threshold metadata and presets for an agent.
type AutoCompactSpec struct {
	Supported       bool
	StorageKind     AutoCompactStorageKind
	KeyName         string
	FormatKind      string // "agy_override" | "percent_int" | "tokens_int"
	Placeholder     string
	DefaultLabelKey string
	NoteKey         string
	Presets         []AutoCompactPreset
}

// AutoCompactDriver declares native auto-compaction threshold support and recommended preset tiers.
type AutoCompactDriver interface {
	AgentDriver
	AutoCompactSpec() AutoCompactSpec
}

// UninstallSpec declares verified package, extension, native layout, and sibling-sharing metadata
// used to plan safe multi-installation agent uninstallation and optional exclusive config cleanup.
type UninstallSpec struct {
	NPMPackages          []string
	PNPMPackages         []string
	BunPackages          []string
	BrewFormulae         []string
	BrewCasks            []string
	WingetIDs            []string
	MSStoreIDs           []string
	ScoopPackages        []string
	UVToolPackages       []string
	PipxPackages         []string
	PipPackages          []string
	VSCodeExtensionIDs   []string
	SelfUninstallArgs    []string // Official CLI self-uninstall args run against the verified binary (e.g. ["uninstall", "--yes"] for hermes)
	PreUninstallSvcArgs  []string // Official pre-uninstall service stop/remove args that must succeed first (e.g. ["uninstall", "--service", "--yes", "--non-interactive"] for openclaw)
	NativeLayoutKind     string   // Official native installer layout identifier (claude | codex | grok | opencode | kiro_cli | cursor_cli | antigravity_cli | omp)
	ExclusiveConfigDirs  []string // Optional exclusive config/cache dirs ("home:.claude", "appdata:Cursor", "localappdata:Kiro-Cli", "xdg_config:opencode", "xdg_data:opencode")
	SiblingAgentIDs      []string // Sibling agents that share config directories (locked against deletion while sibling remains installed)
	SoftwareManagerQuery string   // Search hint when handing off a Windows Desktop/IDE app to ModuleSoftware
}

// IsEmpty reports whether the UninstallSpec declares no lifecycle uninstall metadata.
func (u UninstallSpec) IsEmpty() bool {
	return len(u.NPMPackages) == 0 &&
		len(u.PNPMPackages) == 0 &&
		len(u.BunPackages) == 0 &&
		len(u.BrewFormulae) == 0 &&
		len(u.BrewCasks) == 0 &&
		len(u.WingetIDs) == 0 &&
		len(u.MSStoreIDs) == 0 &&
		len(u.ScoopPackages) == 0 &&
		len(u.UVToolPackages) == 0 &&
		len(u.PipxPackages) == 0 &&
		len(u.PipPackages) == 0 &&
		len(u.VSCodeExtensionIDs) == 0 &&
		len(u.SelfUninstallArgs) == 0 &&
		len(u.PreUninstallSvcArgs) == 0 &&
		u.NativeLayoutKind == "" &&
		len(u.ExclusiveConfigDirs) == 0 &&
		len(u.SiblingAgentIDs) == 0 &&
		u.SoftwareManagerQuery == ""
}

// LifecycleSpecDriver declares official uninstall ownership and cleanup metadata for an agent.
type LifecycleSpecDriver interface {
	AgentDriver
	UninstallSpec() UninstallSpec
}
