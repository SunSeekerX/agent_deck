package declarative

import "agent_deck/internal/drivers/agents/contract"

// Spec defines declarative capability metadata for a tier-2 agent driver.
type Spec struct {
	ID            string
	DisplayName   string
	Tier          int
	Aliases       []string
	OfficialAuth  string
	APIKeyAuth    string
	Endpoints     []string
	EnvKeys       []string
	AuthHints     []string
	Release       contract.ReleaseChannelSpec
	PrimaryProto  string
	SupportProtos []string
	GatewayPrefix string
	WireProto     contract.WireProtocolDescriptor
	OAuthFiles    []string
	OAuthProvider string
	ProfileOAuth  []contract.OAuthProfileSlot
	Quickstart    contract.QuickstartCapability
	MCPFormat     string
	MCPTopKey     string
	AutoCompact   contract.AutoCompactSpec
	Uninstall     contract.UninstallSpec
}

// Driver implements contract capability interfaces backed by a declarative Spec.
type Driver struct {
	spec Spec
}

var (
	_ contract.AgentDriver           = (*Driver)(nil)
	_ contract.AliasProvider         = (*Driver)(nil)
	_ contract.AuthPolicyDriver      = (*Driver)(nil)
	_ contract.VersionSourceDriver   = (*Driver)(nil)
	_ contract.ProtocolProfileDriver = (*Driver)(nil)
	_ contract.OAuthAccountDriver    = (*Driver)(nil)
	_ contract.QuickstartMetaDriver  = (*Driver)(nil)
	_ contract.MCPFormatDriver       = (*Driver)(nil)
	_ contract.AutoCompactDriver     = (*Driver)(nil)
	_ contract.LifecycleSpecDriver   = (*Driver)(nil)
)

// New constructs a declarative driver from a Spec.
func New(spec Spec) *Driver {
	if spec.Tier == 0 {
		spec.Tier = contract.TierExtended
	}
	return &Driver{spec: spec}
}

func (d *Driver) ID() string          { return d.spec.ID }
func (d *Driver) DisplayName() string { return d.spec.DisplayName }
func (d *Driver) Tier() int           { return d.spec.Tier }
func (d *Driver) Aliases() []string   { return append([]string(nil), d.spec.Aliases...) }

func (d *Driver) DefaultOfficialAuthMode() string { return d.spec.OfficialAuth }
func (d *Driver) DefaultAPIKeyAuthMode() string   { return d.spec.APIKeyAuth }
func (d *Driver) OfficialEndpoints() []string     { return append([]string(nil), d.spec.Endpoints...) }
func (d *Driver) EnvKeyNames() []string           { return append([]string(nil), d.spec.EnvKeys...) }
func (d *Driver) AuthHintKeys() []string          { return append([]string(nil), d.spec.AuthHints...) }

func (d *Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	out := d.spec.Release
	if len(d.spec.Release.Sources) > 0 {
		out.Sources = append([]contract.ReleaseSourceSpec(nil), d.spec.Release.Sources...)
	}
	if len(d.spec.Release.DesktopSources) > 0 {
		out.DesktopSources = append([]contract.ReleaseSourceSpec(nil), d.spec.Release.DesktopSources...)
	}
	if len(d.spec.Release.UpdateOptions) > 0 {
		out.UpdateOptions = append([]contract.UpdateCommandSpec(nil), d.spec.Release.UpdateOptions...)
	}
	return out
}

func (d *Driver) PrimaryProtocol() string      { return d.spec.PrimaryProto }
func (d *Driver) SupportedProtocols() []string { return append([]string(nil), d.spec.SupportProtos...) }

func (d *Driver) GatewayPathPrefix() string {
	if d.spec.GatewayPrefix != "" {
		return d.spec.GatewayPrefix
	}
	return "/proxy/" + d.spec.ID
}

func (d *Driver) WireProtocol() contract.WireProtocolDescriptor { return d.spec.WireProto }

func (d *Driver) OAuthCredentialFiles() []string { return append([]string(nil), d.spec.OAuthFiles...) }
func (d *Driver) OAuthProviderLabel() string     { return d.spec.OAuthProvider }

func (d *Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot {
	return append([]contract.OAuthProfileSlot(nil), d.spec.ProfileOAuth...)
}

func (d *Driver) QuickstartSpec() contract.QuickstartCapability {
	out := d.spec.Quickstart
	if len(d.spec.Quickstart.PreviewPaths) > 0 {
		out.PreviewPaths = append([]contract.QuickstartPathSpec(nil), d.spec.Quickstart.PreviewPaths...)
	}
	return out
}

func (d *Driver) MCPConfigFormat() string { return d.spec.MCPFormat }
func (d *Driver) MCPTopKey() string       { return d.spec.MCPTopKey }

func (d *Driver) AutoCompactSpec() contract.AutoCompactSpec {
	out := d.spec.AutoCompact
	if len(d.spec.AutoCompact.Presets) > 0 {
		out.Presets = append([]contract.AutoCompactPreset(nil), d.spec.AutoCompact.Presets...)
	}
	return out
}

func (d *Driver) UninstallSpec() contract.UninstallSpec {
	src := d.spec.Uninstall
	dst := src
	dst.NPMPackages = append([]string(nil), src.NPMPackages...)
	dst.PNPMPackages = append([]string(nil), src.PNPMPackages...)
	dst.BunPackages = append([]string(nil), src.BunPackages...)
	dst.BrewFormulae = append([]string(nil), src.BrewFormulae...)
	dst.BrewCasks = append([]string(nil), src.BrewCasks...)
	dst.WingetIDs = append([]string(nil), src.WingetIDs...)
	dst.MSStoreIDs = append([]string(nil), src.MSStoreIDs...)
	dst.ScoopPackages = append([]string(nil), src.ScoopPackages...)
	dst.UVToolPackages = append([]string(nil), src.UVToolPackages...)
	dst.PipxPackages = append([]string(nil), src.PipxPackages...)
	dst.PipPackages = append([]string(nil), src.PipPackages...)
	dst.VSCodeExtensionIDs = append([]string(nil), src.VSCodeExtensionIDs...)
	dst.SelfUninstallArgs = append([]string(nil), src.SelfUninstallArgs...)
	dst.PreUninstallSvcArgs = append([]string(nil), src.PreUninstallSvcArgs...)
	dst.ExclusiveConfigDirs = append([]string(nil), src.ExclusiveConfigDirs...)
	dst.SiblingAgentIDs = append([]string(nil), src.SiblingAgentIDs...)
	return dst
}

// RegisterAll registers all built-in tier-2 declarative drivers and standalone quickstart targets into reg.
func RegisterAll(reg *contract.Registry) {
	if reg == nil {
		return
	}
	for _, spec := range builtinTier2Specs {
		reg.Register(New(spec))
	}
	for _, spec := range ecosystemTier2Specs {
		reg.Register(New(spec))
	}
	for targetID, qs := range standaloneQuickstartSpecs {
		reg.RegisterQuickstartTarget(targetID, qs)
	}
}

func init() {
	RegisterAll(contract.DefaultRegistry)
}
